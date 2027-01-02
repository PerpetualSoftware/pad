package server

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/PerpetualSoftware/pad/internal/accesskick"
	"github.com/PerpetualSoftware/pad/internal/attachments"
	"github.com/PerpetualSoftware/pad/internal/billing"
	"github.com/PerpetualSoftware/pad/internal/collab"
	"github.com/PerpetualSoftware/pad/internal/config"
	"github.com/PerpetualSoftware/pad/internal/email"
	"github.com/PerpetualSoftware/pad/internal/events"
	"github.com/PerpetualSoftware/pad/internal/homehint"
	"github.com/PerpetualSoftware/pad/internal/metrics"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/needs"
	"github.com/PerpetualSoftware/pad/internal/notify"
	"github.com/PerpetualSoftware/pad/internal/oauth"
	"github.com/PerpetualSoftware/pad/internal/secret"
	"github.com/PerpetualSoftware/pad/internal/store"
	"github.com/PerpetualSoftware/pad/internal/textguard"
	"github.com/PerpetualSoftware/pad/internal/watchevents"
	"github.com/PerpetualSoftware/pad/internal/webhooks"
)

type Server struct {
	// enqueueCommitmentRefusal is a test-only replacement for notice delivery.
	enqueueCommitmentRefusal     func(string, models.LinkedMoveInput) error
	enqueueCommitmentLinkRefusal func(string, *models.ScheduleLinkCreate, string, *models.ScheduleLinkUpdate) error
	// calendarPageOverride, when non-zero, replaces calendarPageSize for this
	// server's calendar reads. Tests only.
	calendarPageOverride int
	// agendaClock, when set, replaces time.Now for agenda and needs reads.
	// Tests use it to fix occurrence times and budget deadlines.
	agendaClock func() time.Time
	// calendarFeedHook injects feed panics in tests; nil in production.
	calendarFeedHook func()
	// agendaScanLimit, when positive, lowers the request-wide schedule scan cap.
	agendaScanLimit int
	// agendaCountsLimit, when positive, lowers the rows the counts series may read.
	agendaCountsLimit int

	// sseKeepaliveOverride, when non-zero, replaces sseKeepaliveInterval for
	// this server's SSE streams, and watchEventsKeepaliveInterval for the
	// watch stream's (BUG-3637). Tests only (TASK-2197): the real interval is
	// 30s.
	sseKeepaliveOverride time.Duration

	// sseWriteTimeoutOverride, when non-zero, replaces sseWriteTimeout for
	// this server's SSE streams. Tests only (BUG-3637).
	sseWriteTimeoutOverride time.Duration

	// sseStreamFailedForTesting, when set, is called with the error that
	// failed an event stream (its first failed write or flush). A TEST-ONLY
	// seam, nil in production: it is how a test sees that a flush failure
	// reached the stream through the middleware chain (BUG-3827), which
	// otherwise looks the same from outside as the request's context ending.
	sseStreamFailedForTesting func(err error)

	// missedWarned rate-limits the schedule view's "missed count failed" warning
	// (TASK-4103 C2b-4): schedule_id -> the updated_at it last warned at. An
	// edit changes updated_at and so logs once more. A read whose count
	// succeeds, and a schedule DELETE, remove the entry, so it holds the
	// schedules capped now. The residue keeps its entry for the process
	// lifetime: a capped schedule removed by an item hard-delete or purge
	// cascade, which never reaches this server's handler, and one whose entry
	// an in-flight read of an older broken snapshot re-adds after the DELETE
	// evicted it (TASK-4103 C2b-i, declined: bounded, and log-only). Per
	// server so tests do not share it.
	missedWarned sync.Map

	// responseWriteTimeoutOverride, when non-zero, replaces
	// responseWriteTimeout for this server's bounded responses. Tests only
	// (BUG-3821).
	responseWriteTimeoutOverride time.Duration

	// accountExportHooks, when set, replace the account export's deadline and
	// its two mid-stream store reads. Tests only (BUG-3626). Per server, not
	// package variables: the export's read runs on its own goroutine, and a
	// package variable restored at test cleanup raced with it.
	accountExportHooks accountExportHooks

	// clientWrites orders one browser tab's content writes to an item
	// (BUG-3080). Nil disables it — a write is then applied exactly as it was
	// before this existed.
	clientWrites *clientWriteMarks
	// afterClientWriteCheck is a TEST-ONLY seam, nil in production, in the
	// afterItemPreRead tradition: called once a stamped write has PASSED its
	// order check and before it writes, with the (item, tab) entry held. It is
	// how a test holds the older of two writes inside that window and shows the
	// newer one waits rather than overtaking it (BUG-3080).
	afterClientWriteCheck func(itemID string, n int64)

	// afterItemPreRead is a TEST-ONLY seam, nil in production. When set, the
	// item-update handler calls it after loading its own copy of the item and
	// before handing the write to the store — the window in which another
	// writer can commit a change this request did not make (BUG-2776). A hook
	// makes that interleaving deterministic; two real goroutines produce it
	// only sometimes, and a test that reproduces a race sometimes is a
	// detector with an unknown rate rather than a regression test.
	//
	// Set it only while no other request is in flight against this Server: it
	// is read on a request path with no synchronisation.
	//
	// It fires once per item-update REQUEST, so a hook that issues its own
	// update must nil the field for the duration of that nested call or it
	// recurses without end. Every test here does exactly that; the pattern is
	// load-bearing, not incidental.
	afterItemPreRead func(itemID string)

	// resourceMissingLast is when noteResourceMissing last logged each
	// client (TASK-3363); resourceMissingNow is a test clock, nil in
	// production.
	resourceMissingMu   sync.Mutex
	resourceMissingLast map[string]time.Time
	resourceMissingNow  func() time.Time

	// adminAPITokensAllowed is PAD_ADMIN_API_TOKENS=allow, read at startup
	// (BUG-3361). See adminAcceptsAPITokens.
	adminAPITokensAllowed bool

	// visibleCollectionIDsFault is a TEST-ONLY seam, nil in production
	// (BUG-3334). When set, visibleCollectionIDsOn, which visibleCollectionIDs
	// and the account export's preflight both read through, calls it first and
	// returns its error. Every handler that resolves visibility through
	// visibleCollectionIDs has already passed requireItemVisible, which runs
	// the same store query, so a fault that persists cannot reach the
	// handler's own error handling: only a fault between the two queries can,
	// and this makes that one deterministic.
	// TestVisibleCollectionIDsFaultIsNilInProduction holds New to leaving it
	// nil. Same synchronisation rule as afterItemPreRead.
	visibleCollectionIDsFault func() error
	// itemHintFault is a TEST-ONLY seam, nil in production. When set,
	// itemElsewhereHint consults it before the candidate query ("candidates")
	// and before each GetItem ("get_item") so tests can verify that store
	// errors degrade cleanly to a plain 404 without a hint.
	itemHintFault func(stage string) error
	// nextHintFault is a TEST-ONLY seam, nil in production. When set,
	// computeListNextSteps and computeShowNextSteps consult it before each
	// hint lookup so tests can verify fault isolation.
	nextHintFault func(stage string) error
	// needsScorers are the importance and simplicity scorers GET /me/needs
	// runs per workspace (TASK-3920). New registers the two real ones
	// (TASK-3959); tests replace the slice.
	needsScorers []needs.Scorer
	// meAgentsQueryerOverride is a TEST-ONLY seam, nil in production: when set,
	// handleMeAgents routes all store reads through the returned Queryer.
	meAgentsQueryerOverride func(r *http.Request) store.Queryer
	// homeHintCoalesceForTesting is a TEST-ONLY seam, nil in production: when
	// set, publishHomeChanged uses its window/timer or bypasses coalescing.
	homeHintCoalesceForTesting *homeHintCoalesceConfig
	homeHintMu                 sync.Mutex
	homeHintEntries            map[string]*homeHintEntry
	homeHintStopped            bool
	homeHintWG                 sync.WaitGroup
	// needsMemoLoad is a TEST-ONLY seam, nil in production: the scorers' shared
	// memo calls it with the name of each batch read it actually performs, so a
	// test can hold a request to one read of each kind (TASK-3959).
	needsMemoLoad func(read string)
	// itemDoorAfterRowsHook is a TEST-ONLY seam, nil in production: the item
	// doors (/items-index, /items-changes) call it right after their row
	// query, so a test can commit a write between the rows and the access
	// epoch the response pairs them with (BUG-3428 phase 2).
	itemDoorAfterRowsHook func()
	// appstoreState holds the one appstore the app API uses (SPEC-6 U6a).
	appstoreState appStoreState
	// serverIdentityState caches the deployment identity key and derivation error.
	serverIdentityState serverIdentityState
	// appAfterHandler is a TEST-ONLY seam, nil in production: it runs after
	// an app handler and before its response is re-validated and sent.
	appAfterHandler func()
	// appBeforeHandler is a TEST-ONLY seam, nil in production: it runs after
	// the app middleware admitted a request and before its handler.
	appBeforeHandler func()
	// appAfterWriteReadmit is a TEST-ONLY seam, nil in production: it runs
	// at the end of a write's pre-write re-admission, in the gap before its
	// fenced transaction.
	appAfterWriteReadmit func()
	// appBeforeFirstByte is a TEST-ONLY seam, nil in production: it runs in
	// an app download after the blob is open and before the re-admission
	// gate that precedes the first byte.
	appBeforeFirstByte func()
	// appAfterRechecks is a TEST-ONLY seam, nil in production: it runs in
	// appRevalidate after the resource re-checks, before the final
	// credential step.
	appAfterRechecks func()
	// appStreamDone is a TEST-ONLY seam, nil in production: it runs when an
	// app download handler returns.
	appStreamDone func()

	// userCountFault is a TEST-ONLY seam, nil in production (BUG-3334). When
	// set, userCount calls it first and returns its error. The fresh-install
	// checks it feeds sit behind a workspace lookup that also reads the users
	// table, so a real fault on that table stops the request at the lookup:
	// only a fault on the count alone reaches them. Held nil by
	// TestUserCountFaultIsNilInProduction.
	userCountFault func() error

	store           *store.Store
	router          *chi.Mux
	routerOnce      sync.Once         // ensures setupRouter runs once, after all config
	admitOnce       sync.Once         // lazily builds streamAdmit for servers that never call SetSSELimits
	streamGaugeFor  *metrics.Metrics  // the metrics instance pad_stream_connections_active is registered on (BUG-2726)
	httpServer      *http.Server      // underlying HTTP server (set during ListenAndServe)
	webFS           fs.FS             // embedded web UI static files (optional)
	webIdentity     *webBuildIdentity // what webFS is, computed once in SetWebUI (TASK-3233)
	events          events.EventBus   // real-time event bus (optional)
	publishFailures publishFailureLog // rate-bounds publishActivityEvent's failure log (BUG-2732)
	watchEvents     watchevents.Bus   // watch/nudge notification bus (optional, TASK-2533)
	// accessKick indexes live connections for immediate revalidation
	// (TASK-3365); created on first use by accessKicks().
	accessKickOnce        sync.Once
	accessKick            *accessKicker
	accessKickMu          sync.Mutex
	accessKickTransport   accesskick.Transport
	accessKickStop        func()
	accessKickWorker      *kickPublisher
	homeHintOnce          sync.Once
	homeHint              *homeHintHub
	homeHintTransportMu   sync.Mutex
	homeHintTransport     homehint.Transport
	homeHintStop          func()
	homeHintWorker        *homeHintPublisher
	sessionPresence       SessionPresence      // live event-stream connections per user (optional, PLAN-2558 S1)
	redisHealth           *RedisHealth         // cached Redis reachability, reported by /api/v1/health/ready and pad_redis_up (optional, BUG-2727)
	collab                *collab.RoomManager  // Yjs collab room manager (PLAN-1248); optional
	webhooks              *webhooks.Dispatcher // webhook dispatcher (optional)
	email                 *email.Sender        // transactional email sender (optional)
	emailAPIKey           secret.Secret        // Maileroo API key (used for unsubscribe HMAC)
	emailEnvConfigured    bool                 // email was wired from env vars (SetEmailSender); reconfigureEmail must not tear this down when platform settings clear the key
	rateLimiters          *RateLimiters        // per-endpoint rate limiters
	baseURL               string               // public base URL for generating links (e.g. invite URLs)
	passkeyRPID           string               // PAD_PASSKEY_RP_ID; "" derives it from baseURL
	passkeyRP             *passkeyRP           // who passkeys are made for; nil = passkeys are off (passkey_rp.go)
	agentSignupAllowed    bool                 // PAD_AGENT_SIGNUP=on: the self-hosted operator allows agent signup (TASK-4930)
	corsOrigins           string               // comma-separated CORS origins (empty = localhost defaults)
	secureCookies         bool                 // set Secure flag on cookies (for TLS deployments)
	metrics               *metrics.Metrics     // Prometheus metrics (optional)
	metricsToken          secret.Secret        // shared bearer token for /metrics scrapes ("" = loopback-only)
	trustedProxyCIDRs     []*net.IPNet         // CIDRs allowed to set X-Forwarded-For (nil = proxy headers untrusted)
	ipChangeEnforceStrict bool                 // when true, revoke+reject sessions whose client IP OR User-Agent hash differs from the one recorded at session creation
	sseMaxConnections     int                  // global SSE connection limit (0 = unlimited)
	sseMaxPerWorkspace    int                  // per-workspace SSE connection limit (0 = unlimited)
	// midStreamGapCooldownOverride shortens the mid-stream gap rate limit.
	// Zero (production) means midStreamGapCooldown. Tests only; set before
	// serving, read per connection.
	midStreamGapCooldownOverride time.Duration
	sseMaxPerUser                int              // per-user streaming connection limit across both SSE endpoints and MCP's long-lived streams (0 = unlimited, BUG-2726, BUG-3835)
	streamAdmit                  *streamAdmission // shared admission gate for both stream endpoints (BUG-2726)
	collabAdmitOnce              sync.Once        // lazily builds collabAdmit for servers that never call SetCollabLimits
	collabAdmit                  *streamAdmission // per-user open collab WebSocket bound (BUG-1308)
	collabMaxPerUser             int              // per-user open collab WebSocket limit (0 or less = unlimited, BUG-1308)
	cloudMode                    bool             // true when running as Pad Cloud (PAD_CLOUD=true or PAD_MODE=cloud)
	cloudSecrets                 []secret.Secret  // shared secrets for sidecar ↔ pad communication (supports rotation)
	cloudSidecar                 CloudSidecar     // reverse pad → pad-cloud client (e.g. Stripe cancel on account delete); nil = not configured
	billingMode                  string           // PAD_BILLING: billing.ModeAuto or billing.ModeOff; "" reads as off (TASK-3577)
	billingOffer                 BillingOffer     // the sidecar's billing config, cached; nil = never offered (TASK-3577)
	version                      string           // release version (e.g. "dev", "1.2.3")
	commit                       string           // git commit hash
	buildTime                    string           // build timestamp
	twoFAChallengeSecret         []byte           // HMAC key for 2FA challenge tokens

	// Attachments storage. Wired via SetAttachments at startup; nil-checked
	// by handlers so a server constructed for a test that doesn't need
	// uploads still compiles and serves every other endpoint.
	attachments        *attachments.Registry
	attachmentMaxBytes int64 // per-file upload cap; 0 = use defaultAttachmentMaxBytes

	// Image processor used by the upload handler to derive thumbnail
	// variants (TASK-878) and by the editor's rotate / crop tools
	// (TASK-879/880). Wired via SetImageProcessor; nil-checked by
	// callers so a server without image processing — e.g. a self-host
	// build that doesn't want the dependency — still serves every
	// other endpoint and stores originals untouched.
	imageProcessor attachments.Processor
	// decodeSem bounds process-wide concurrent full-image decodes across
	// thumbnail derivation and attachment transforms (BUG-4834).
	decodeSem chan struct{}
	// importGate bounds how many workspace imports hold a database connection
	// at once (TASK-4431). nil means no limit.
	importGate *importGate
	// appFetchTLS is the TLS config app manifest/artifact fetches use; nil
	// (the system roots) in production, set by tests (SetAppFetchTLS).
	appFetchTLS *tls.Config
	// appPosters caches the app webhook Poster (TASK-3408 U10b).
	appPosters appPosterCache
	// appRate is the per-install app webhook rate cap (TASK-3408 U10c).
	appRate appRateLimiter
	// webhookCancel ends the dispatcher's context at Stop, so backoff waits
	// and app attempts do not outlive the server (TASK-3408 U10b).
	webhookCancel context.CancelFunc

	// MCP Streamable HTTP transport (PLAN-943 TASK-950). Wired via
	// SetMCPTransport at startup on every install (PLAN-2310 DR-4); nil
	// only on a server nothing wired (tests). Requests reach it only while
	// mcpAvailable. See handlers_mcp.go.
	mcpTransport http.Handler
	// mcpCallNameKnown bounds the MCP metrics tool label (BUG-2817): a
	// name it does not know is recorded as "unknown". Nil records every
	// name as "unknown", so an unwired server cannot mint caller-chosen
	// series. Set by SetMCPTransport.
	mcpCallNameKnown func(string) bool
	// mcpCallNeedsWrite says which /mcp tool calls need a write scope, for
	// MCPInsufficientScope's 403 (TASK-2308). Nil turns that check off.
	// Set by SetMCPWriteCallClassifier.
	mcpCallNeedsWrite func(tool, action string) bool

	// The ChatGPT catalog's mount (TASK-3321 U2b, handlers_chatgpt_mcp.go).
	chatGPTTransport http.Handler
	chatGPTResource  string
	chatGPTEnabled   bool
	mcpPublicURL     string // canonical public URL of the MCP vhost (e.g. https://mcp.getpad.dev)
	mcpAuthServerURL string // canonical URL of the OAuth auth server (e.g. https://app.getpad.dev), TASK-951

	// MCP tool-surface descriptor source (PLAN-1888 / TASK-1891). Wired
	// via SetToolSurfaceHandler at startup from mcp.ToolSurfaceJSON. The
	// injection mirrors SetMCPTransport and exists for the same reason:
	// internal/mcp imports internal/server (dispatch_http.go), so this
	// package CANNOT import internal/mcp to build the catalog JSON
	// itself. cmd/pad/main.go imports both and injects the serializer.
	// nil → GET /api/v1/mcp/tool-surface returns 404 (handler not wired).
	toolSurfaceJSON func() ([]byte, error)

	// OAuth 2.1 authorization server (PLAN-943 TASK-1024 sub-PR B,
	// HTTP handlers in TASK-1025 sub-PR C). Wired via SetOAuthServer
	// at startup whenever the resolved auth-server URL is https
	// (PLAN-2310 DR-4). nil disables the OAuth surface: oauthAvailable
	// is false and every OAuth route answers 404. See handlers_oauth.go.
	oauthServer *oauth.Server

	// claimSecret is the HMAC key for stateless 6-digit claim codes
	// (PLAN-1519 / TASK-1521 / IDEA-1517 §4). Wired by SetClaimSecret
	// at startup — production reuses the deployment's 32-byte
	// encryption key (cfg.EncryptionKey) since both are server-
	// stable secrets with equivalent rotation cadence. Set wherever
	// OAuth is constructed. nil/short → the claim handlers return 412
	// "claim_disabled" rather than accept forgeable codes; with OAuth
	// unavailable the routes answer 404 before reaching them.
	claimSecret []byte

	// shareAssetSecret keys the short-lived signatures on a protected
	// share link's image refs (handlers_share_attachments.go). It is the
	// same deployment key as claimSecret, but a separate field, so what
	// wires one never moves the other: the claim secret follows OAuth
	// construction (PLAN-2310 U2), and this one is set on every install at
	// startup (BUG-3305). nil (a Server that never had it set, as in tests)
	// → protected refs are omitted and the page shows its placeholder.
	shareAssetSecret []byte

	// oauthMetricsWired records whether wireOAuthMetricsObserver has
	// already attached the active-tokens callback collector. Re-
	// registering would panic via prometheus.MustRegister, so the flag
	// guards the one-shot registration. The TTL observer side is
	// idempotent (just a function-pointer set) and runs unconditionally.
	oauthMetricsWired bool

	// MCP audit log async writer (PLAN-943 TASK-960). Spawned by
	// startMCPAuditWriter at startup when MCP is wired; shut down
	// from Server.Stop. nil-safe: every audit-emitting code path
	// nil-checks so MCP-less builds + tests that don't start the
	// writer still work. See middleware_mcp_audit.go.
	mcpAudit *mcpAuditWriter

	// MCP session and stateless-caller trackers (PLAN-943 TASK-1120). Replace the naive
	// +1/-1 active-sessions accounting from TASK-961. Wired by
	// startMCPSessionTracker (called from SetMCPTransport in cloud
	// mode); shut down from Server.Stop alongside the audit writer.
	// nil-safe: both tracking hooks and gauge-update paths
	// nil-check so non-cloud builds + tests run without the tracker.
	// See middleware_mcp_session.go.
	mcpSessions             *mcpSessionTracker
	mcpStatelessCallers     *mcpSessionTracker
	mcpSessionTTL           time.Duration // 0 → defaultMCPSessionTTL
	mcpSessionSweepInterval time.Duration // 0 → defaultMCPSessionSweepInterval

	// storageInfoCache memoizes per-workspace storage usage summaries
	// behind a short TTL (storageInfoTTL). Reduces DB load on the
	// Settings → Storage page and quota-aware UI surfaces. Initialized
	// in newServer; never nil so handlers can call get/set without
	// guarding.
	storageInfoCache *storageInfoCache

	// copyItemFn indirects Store.CopyItemAcrossWorkspaces for the
	// cross-workspace copy endpoint (PLAN-2357 / TASK-2365).
	//
	// It exists because DR-13 forbids the endpoint from ever transparently
	// retrying a mutating copy — a KEYLESS retry after a post-commit failure
	// duplicates the item (a keyed one replays, TASK-3585) — and the only
	// falsifiable way to assert "called exactly once" is to count the calls.
	// Several tests also use it to inject the store's typed errors and to
	// land a concurrent mutation deterministically between the handler's
	// authorization and the store call. See handleCopyItem and
	// TestCopyEndpoint_DoesNotRetryOnAmbiguousError.
	//
	// It is nil on every production path — nothing outside package server can
	// set it, no constructor or setter assigns it, and only _test.go files do
	// (it is compiled into the binary, so "test-only" describes
	// the convention, not a compiler-enforced guarantee).
	copyItemFn func(store.CrossWorkspaceCopyRequest) (*store.CrossWorkspaceCopyResult, error)

	// importBundleMaxBytes caps a single workspace import bundle.
	// 0 → defaultImportBundleMaxBytes (2 GiB). Set via
	// SetImportBundleMaxBytes from cmd/pad/cmd_server.go using the
	// PAD_IMPORT_BUNDLE_MAX_BYTES env var so operators with larger
	// exports can opt in without recompiling.
	importBundleMaxBytes int64

	// importBundleMaxEntriesOverride and importBundleMaxHeaderBlocksOverride,
	// when positive, replace importBundleMaxEntries and
	// importBundleMaxHeaderBlocks for both bundle import and bundle export
	// (TASK-4844). Tests only; 0 uses the package constants.
	importBundleMaxEntriesOverride      int
	importBundleMaxHeaderBlocksOverride int64

	// exportMetadataMaxBytes is the shared cap for workspace export metadata
	// (pad-export.json and attachments/manifest.json) on both export and
	// import (TASK-4839). 0 → defaultExportMetadataMaxBytes (100 MiB).
	exportMetadataMaxBytes int64

	// exportSpoolPath is the directory for temporary workspace export spool
	// files (TASK-4839). Empty → os.TempDir().
	exportSpoolPath string

	// importReadIdle and importReadCeiling bound reading a workspace import's
	// body in place of the server-wide ReadTimeout (BUG-3184); see
	// withImportReadDeadline. 0 → defaultImportReadIdle (60s) and
	// defaultImportReadCeiling (1h). Only tests set them.
	importReadIdle    time.Duration
	importReadCeiling time.Duration

	// importOutcomes records what became of each keyed import attempt, for
	// GET /workspaces/import-status (BUG-3475). Built on first use.
	importOutcomes     *importOutcomeRegistry
	importOutcomesOnce sync.Once

	// importArtifactMaxBytes caps a single playbook/convention artifact
	// import (POST /workspaces/{ws}/import-artifact). 0 →
	// defaultImportArtifactMaxBytes (1 MiB). A single artifact is tiny;
	// the cap is the first line of defense against an oversized body
	// being materialized before the YAML-bomb guard runs. Set via
	// SetImportArtifactMaxBytes from cmd/pad/main.go.
	importArtifactMaxBytes int64

	// orphanGC holds the periodic-sweep config + lifecycle for the
	// attachment orphan garbage collector (TASK-886). Configured via
	// SetOrphanGCConfig and started via StartOrphanGC. Stop() signals
	// the loop to exit and waits for it via the bg WaitGroup.
	orphanGC orphanGCConfig

	// opLogGC holds the periodic-sweep config + lifecycle for the
	// Yjs op-log prune sweeper (TASK-1309). Mirrors orphanGC's
	// pattern. Configured via SetOpLogGCConfig + started via
	// StartOpLogGC; Stop() signals the loop via stopOpLogGC.
	opLogGC opLogGCConfig
	// opLogCompactor turns dormancy compaction on (TASK-3531,
	// PAD_OPLOG_COMPACT=on); nil keeps the sweep deleting as before.
	opLogCompactor OpLogCompactor
	// compactBackoff holds the retry state of items whose compaction snapshot
	// failed (TASK-3574 (3)), guarded by compactBackoffMu.
	compactBackoffMu sync.Mutex
	compactBackoff   map[string]compactBackoffState

	// materializeRecovery is the op-log recovery worker (TASK-2198 U4): it
	// rebuilds items.content from an item's collaborative op-log after the tab
	// holding those edits went away without flushing them. Nil until
	// SetMaterializer; started by StartMaterializeRecovery; Stop() stops it.
	materializeRecovery *materializeRecovery

	// tokenReaper holds the periodic-sweep config + lifecycle for the
	// short-lived-credential reaper (PLAN-1933 DR-5 / TASK-1936).
	// Mirrors orphanGC/opLogGC. Configured via SetTokenReaperConfig +
	// started via StartTokenReaper; Stop() signals the loop via
	// stopTokenReaper.
	tokenReaper tokenReaperConfig

	// workspacePurge tracks the sweep that purges soft-deleted workspaces
	// after 28 days by default to meet the 30-day privacy promise.
	workspacePurge workspacePurgeConfig

	// importRecovery tracks the bundle imports running in this process and
	// the sweep that finishes those a stopped server left behind (BUG-5592).
	importRecovery importRecovery

	// outboxDrain holds the periodic config + lifecycle for the SPEC-3 event
	// outbox drain (TASK-2714). Mirrors orphanGC. Configured via
	// SetOutboxDrainConfig + started via StartOutboxDrain; Stop() signals the
	// loop via stopOutboxDrain.
	outboxDrain outboxDrainConfig

	// pushDispatch holds the push dispatcher's config and lifecycle
	// (TASK-3939). Stop() signals the loop via stopPushDispatch.
	pushDispatch pushDispatchConfig

	// reminderTick holds the periodic config + lifecycle for the item-reminder
	// scheduler (IDEA-2641). Mirrors outboxDrain. Configured via
	// SetReminderTickConfig + started via StartReminderTick; Stop() signals
	// the loop via stopReminderTick.
	reminderTick reminderTickConfig

	// appPendingSweep deletes expired pending app installs and their staged
	// bytes (TASK-3397). Started via StartAppPendingSweep.
	appPendingSweep appPendingSweepConfig

	// analytics accumulates daily admin analytics counters in memory between
	// maintenance flushes, admin reads, and shutdown.
	analytics analyticsRecorder

	// supportAccessSweep expires open support grants past expires_at once a
	// minute and records support_access.expired audit rows.
	supportAccessSweep supportAccessSweepConfig
	// Optional test hooks for deterministic support-access timing and fault injection.
	clock                 atomic.Pointer[func() time.Time]
	supportUseRecordFault atomic.Pointer[func() error]
	supportViewFault      atomic.Pointer[func() error]
	sessionLivenessFault  atomic.Pointer[func() error]
	// sseRevalReadHook exists only so tests can commit a write inside the
	// SSE revalidation tick's read window.
	sseRevalReadHook atomic.Pointer[func(stage string)]
	// sseRevalSnapshotFault, when set by a test, makes the SSE revalidation
	// tick's read snapshot fail to open.
	sseRevalSnapshotFault atomic.Pointer[func() error]

	// decisionTick holds the typed-decision runner and its evaluation loop
	// (TASK-3117). Same shape as reminderTick; started via StartDecisionTick
	// and stopped by Stop() via stopDecisionTick.
	decisionTick decisionTickConfig

	// decisionSettings holds the decision provider's config-file source and
	// question sets, and serialises reconfiguration (TASK-3121).
	decisionSettings decisionSettingsState

	// mcpEndpoints and mcpEnabledEnv are the MCP capability's addressing and
	// the PAD_MCP_ENABLED override (PLAN-2310), set once at startup by
	// SetMCPConfig. See handlers_admin_mcp.go.
	mcpEndpoints config.MCPEndpoints
	// mcpMisdirected rate-limits the WARN for Host-allowlist refusals
	// (PLAN-2310 DR-6, middleware_mcp_host.go).
	mcpMisdirected warnOncePerKey
	// mcpPreAuthLimited rate-limits the WARN for an address exhausting
	// the pre-auth /mcp bucket (PLAN-2310 DR-9, middleware_ratelimit.go).
	mcpPreAuthLimited warnOncePerKey
	mcpEnabledEnv     *bool

	// inFlightUploadHashes tracks content_hash values for uploads
	// that have called AttachmentStore.Put but not yet inserted the
	// attachments row. Without this, the orphan GC could delete a
	// blob between Put and CreateAttachment, leaving a live row that
	// references a missing blob (PR #307).
	//
	// A plain map + mutex rather than sync.Map: counters need
	// atomic-with-delete semantics (decrement-then-delete-if-zero
	// must be one critical section, not two — sync.Map.CompareAndDelete
	// addresses the entry but not the inc/dec interleaving). A sync.Map
	// version raced on release-vs-reload of the same hash.
	inFlight attachments.InFlight
	// workspaceReclaimMu serializes every reclaim-blobs-then-purge sequence in
	// this process: the retention sweeper's per-candidate step and
	// removeUnusableWorkspace's (BUG-3094). The reclaimer's
	// dedupe guard counts OTHER workspaces' rows for a storage_key and skips the
	// delete when any exist, which is correct only if no two sequences
	// interleave — two rejected imports carrying the same blob would each see
	// the other's rows, both skip the delete, and both purge, leaving a blob no
	// row can ever find. The sweeper used to be the only caller and ran as one
	// goroutine; the door made it two. Held across list → reclaim → purge.
	workspaceReclaimMu sync.Mutex

	// agentSignupMu serializes agent signup from its net and hourly cap
	// counts through the InsertAgentSignup row those counts read (or the
	// rollback), so a concurrent burst cannot all pass the same counts and
	// overshoot either cap. Pad Cloud runs a single pad process; a
	// multi-process deployment would need a DB-level reservation instead.
	agentSignupMu sync.Mutex

	// rowlessNoListerOnce gates the once-per-process notice that a
	// registered attachment backend lacks the Lister capability, leaving
	// the rowless-blob sweep (BUG-2406) inert for it. Logged rather than
	// silently skipped so an operator can tell the leak class is
	// unguarded on that backend; once, so a 24h-cadence sweep doesn't
	// turn it into log spam.
	rowlessNoListerOnce sync.Once

	// rowlessPreDeleteHook, when non-nil, runs inside the rowless
	// sweep's in-flight critical section immediately BEFORE the
	// delete-time row re-check. Test seam only (injectedStageFailure
	// precedent): it lets a test commit a row for the hash at exactly
	// the point that distinguishes the batched subtraction from the
	// re-check, making the TOCTOU leg deterministic.
	rowlessPreDeleteHook func(hash string)

	// orphanPostCountHook and purgePostCountHook, when non-nil, run in the
	// row-driven orphan sweep and in the workspace purge after the
	// reference count and BEFORE the in-flight lock is taken (TASK-4279).
	// Test seams only (rowlessPreDeleteHook precedent): a test commits a
	// row for the hash at exactly the point a fully completed writer can
	// land between the count and the lock.
	orphanPostCountHook func(hash string)
	purgePostCountHook  func(hash string)

	// planLimitAdmittedHook, when non-nil, runs in enforcePlanLimit and
	// enforceUserPlanLimit immediately after a limit check ADMITS a request,
	// before the handler goes on to write. Test seam only (rowlessPreDeleteHook
	// precedent): it lets a test land a competing row inside the window
	// between the count and the insert (BUG-2808).
	planLimitAdmittedHook func(feature, scopeID string)

	// autoAddPreInsertHook, when non-nil, runs in
	// maybeAutoAddCreatorConnection after the OAuth identity has been
	// resolved and immediately BEFORE the allow-list write. Test seam only
	// (rowlessPreDeleteHook precedent): it lets a test revoke the
	// connection's creation power at exactly the point a separate
	// read-then-insert would race (BUG-2792).
	autoAddPreInsertHook func(requestID, workspaceID string)

	// registerInvitationPreClaimHook, when non-nil, runs in handleRegister
	// after the invitation was read and validated and before the signup
	// claims it (BUG-3438). Test seam only (rowlessPreDeleteHook precedent):
	// it lets a test decline, cancel or replace the invitation inside that
	// window.
	registerInvitationPreClaimHook func(invitationID string)

	// signupRollbackDelete, when non-nil, replaces DeleteAccountAtomic in
	// rollbackSignup (BUG-3438). Test seam only: it lets a test make the
	// rollback fail.
	signupRollbackDelete func(userID string) error

	// bg tracks fire-and-forget goroutines spawned by request handlers
	// (TouchUserActivity in middleware_auth, async email sends, etc.) so
	// the server can drain them before shutdown / test cleanup. Without
	// this, tests using t.TempDir() race the still-running goroutine's
	// SQLite WAL write against TempDir RemoveAll, leaving "directory not
	// empty" cleanup errors in CI. See BUG-842.
	bg sync.WaitGroup

	// First-run bootstrap token (TASK-1167 / PLAN-1166). When non-empty,
	// handleBootstrap accepts the value via the X-Bootstrap-Token header
	// from non-loopback peers (self-host mode only — cloud mode never
	// loads or honors a token, D2/D10). Wired at startup via
	// SetBootstrapToken; cleared by consumeBootstrapToken after the first
	// admin is created.
	//
	// The mutex protects the token field AND the entire validate-token →
	// check-UserCount → CreateUser → consume sequence in handleBootstrap.
	// Two simultaneous valid-token requests with different emails would
	// otherwise create two admins from one token (F5). Bootstrap happens
	// once per install, so the contention window is irrelevant.
	bootstrapMu        sync.Mutex
	bootstrapToken     secret.Secret
	bootstrapTokenPath string

	// bypassSetupToken, when true, allows the first-admin bootstrap POST to
	// succeed from any IP without an X-Bootstrap-Token header — i.e. the
	// /setup form on the web UI works directly, without the operator having
	// to copy a token out of `docker logs`. Wired from PAD_BYPASS_SETUP_TOKEN
	// at startup via SetBypassSetupToken (cmd/pad/main.go).
	//
	// Self-host only — cloud mode IGNORES this flag entirely (D2/D10 from
	// the original logs-token design: cloud bootstrap stays loopback-only).
	// The UserCount==0 gate in handleBootstrap is unchanged: once the first
	// admin exists, the bootstrap endpoint returns 409 "already initialized"
	// regardless of bypass. This matches the operator's mental model — the
	// flag opens up the *first-run* surface, not registration in general.
	//
	// Operators on trusted networks (Unraid LAN, Tailscale-only deployments,
	// homelabs behind a firewall) typically prefer this; operators with
	// public exposure should leave it off and use the logs-token path.
	bypassSetupToken bool

	// pushGatewayURL is PAD_PUSH_GATEWAY_URL (TASK-3938); empty means this
	// server offers no push. Set once at startup by SetPushGateway.
	pushGatewayURL string
	// pushGateway is the client behind pushGatewayURL (TASK-3939); nil when
	// push is not configured.
	pushGateway *notify.Gateway

	// restoreAckFault is a TEST SEAM (always nil in production). When non-nil,
	// handleRestoreItemVersion's collab commit closure invokes it AFTER the restore
	// transaction has durably committed; a non-nil return simulates a Postgres commit
	// whose acknowledgement was lost at the connection boundary (the tx landed, but
	// the driver surfaces an error), exercising BUG-2276 residual 1's commit-outcome
	// reconciliation end-to-end through the real handler.
	restoreAckFault func() error

	// directWritePruneFault is a TEST SEAM (always nil in production, BUG-2994).
	// When non-nil, composePruneWithPrecheck invokes it in place of the op-log
	// prune; a non-nil return is an untyped store error raised INSIDE the direct
	// write's transaction, so the transaction rolls back and nothing is written.
	//
	// It exists because that error shape is the one the removed fall-through was
	// WORST for and the one no other injection reaches: an honest rollback, no
	// double write, but a second attempt that does NOT carry the prune — so the
	// replay set items.content while the per-item op-log still held the ops the
	// prune existed to remove. The ack-loss seam cannot produce it, and a test
	// built only on that seam stays green if someone re-opens the fall-through
	// for "non-commit" errors.
	directWritePruneFault func() error

	// importBundleAfterMintHook is a TEST SEAM (always nil in production,
	// BUG-3191): importBundle calls it right after pad-export.json has minted
	// the workspace, so a test can panic there. A panic mid-import has no
	// natural trigger, so without the seam the recover that sends it to the
	// keep door could not be driven by a test.
	importBundleAfterMintHook func()

	// verificationBeforeInsertHook is a TEST SEAM (always nil in production,
	// TASK-3617): handleCreateItemVerifications calls it with the attempt
	// number just before each insert, so a test can move the item between
	// the criteria read and the write and drive the retry, which has no
	// natural trigger on SQLite.
	verificationBeforeInsertHook func(attempt int)

	// importBundleRemapFault is a TEST SEAM (always nil in production,
	// BUG-3656): when non-nil, importBundle's final reference remap returns
	// its error instead of running. The remap is one store transaction with
	// no natural way to fail on demand.
	importBundleRemapFault func() error

	// membershipCheck is a TEST SEAM (always nil in production, BUG-3026). When
	// non-nil, autoCreateWorkspace's reconcile calls it instead of
	// store.IsWorkspaceMember.
	//
	// It exists for the two arms with no natural trigger: UNREADABLE (a single-row
	// SELECT over the primary key has no failure this test could provoke) and
	// WRONG-ROLE. Both carry safety properties a later simplification would drop
	// silently — collapsing the error case back into "absent" restores the
	// deletion, and collapsing the role check back into existence restores the
	// silent-success this reconcile was corrected to avoid.
	membershipCheck func(workspaceID, userID string) (*models.WorkspaceMember, error)

	// watchPredicatesLoadFault is a TEST SEAM (always nil in production,
	// TASK-2533). When non-nil, loadWatchPredicates calls it before
	// touching the store; a non-nil return short-circuits the real
	// ListWatchesForUser call and is returned as the reload error —
	// exercising GET /api/v1/events/stream's reval-tick error path
	// (a watch-list reload failure must not also skip
	// the identity/visibility refresh) deterministically, without
	// needing to actually break the DB connection mid-test.
	//
	// atomic.Pointer, not a plain func field:
	// unlike restoreAckFault — set once, synchronously, before the single
	// HTTP request that will read it, so goroutine-creation's own
	// happens-before edge makes a plain field safe there — this seam is
	// set by a test AFTER the SSE stream's background goroutine is
	// already running and reading it on every reval tick. A plain field
	// written from the test's goroutine while that goroutine reads it
	// concurrently is a genuine, if timing-dependent, data race
	// (verified: restoreAckFault's OWN usage doesn't share this flaw,
	// since it's never touched after the goroutine that reads it starts,
	// so it was intentionally left as a plain field rather than changed
	// too).
	watchPredicatesLoadFault atomic.Pointer[func() error]

	// watchRevalTickOverride is a TEST SEAM (always nil in production,
	// BUG-2570). When non-nil, GET /api/v1/events/stream selects reval
	// ticks from this channel instead of the interval ticker, letting a
	// test drive each revalidation tick explicitly. That is the only way
	// to pin assertions to a SPECIFIC tick: with a free-running ticker,
	// no test ordering can guarantee that an unwanted extra tick doesn't
	// fire between two test steps — an extra SUCCESSFUL tick resets the
	// visibility cache and reloads the watch list, masking exactly the
	// reset-skipped-on-fault regression the reval-fault test guards, and
	// enough extra FAULTING ticks clear the watch set (both observed
	// during a first fix attempt on BUG-2570).
	//
	// Same atomic.Pointer rationale as watchPredicatesLoadFault above:
	// read by the stream's background goroutine (once, at stream setup)
	// while tests may write it. Tests must set it BEFORE connecting the
	// stream they want to drive — a write after setup is not observed.
	watchRevalTickOverride atomic.Pointer[chan time.Time]

	// mcpCredentialRevalOverride is a TEST SEAM (zero in production): the
	// interval of a long-lived MCP stream's credential tick (BUG-3837).
	// Set before the server serves.
	mcpCredentialRevalOverride time.Duration

	// credentialRevokeFloor is the least time POST /api/v1/credentials/revoke
	// takes to answer (TASK-3868). Zero means credentialRevokeDefaultFloor;
	// tests set a shorter one before serving.
	credentialRevokeFloor time.Duration

	githubScanKeys githubScanKeyCache
	githubScanHTTP *http.Client

	// In-app tutorials (TASK-3452): the catalog and posters fetched from
	// getpad.dev on Pad Cloud, and the client tests swap in.
	tutorials     tutorialsCache
	tutorialsHTTP *http.Client
}

// goAsync spawns fn in a goroutine that's tracked by s.bg, so Stop() can
// wait for in-flight background work to finish. Use this for any
// fire-and-forget work that touches the database, filesystem, or external
// services from inside a request handler — never bare `go func() {...}()`.
func (s *Server) goAsync(fn func()) {
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		// Recover from panics in fn so a single bad background task
		// (e.g. deriveThumbnails hitting a Go image-decoder panic on a
		// crafted upload, or an email send) can't crash the whole
		// single-binary server for every tenant. chi's Recoverer only
		// covers request goroutines, not these detached ones. The
		// deferred Done() above still fires because recover() keeps the
		// goroutine from unwinding past this point.
		defer func() {
			if r := recover(); r != nil {
				slog.Error("background task panicked",
					"panic", r,
					"stack", string(debug.Stack()))
			}
		}()
		fn()
	}()
}

// recoverSweeper is the panic firewall for the long-running background
// sweeper loops (orphan GC, op-log GC, token reaper, workspace purge).
// Each of those manages its own s.bg.Add/Done + stop-channel lifecycle,
// so — unlike fire-and-forget work — they can't just route through
// goAsync without breaking their shutdown handling or double-counting
// s.bg. Instead each spawns `defer s.recoverSweeper("<name>")` as a
// deferred call INSIDE its goroutine (BUG-2071): a panic in the loop
// body is logged with a stack (matching goAsync's style) and unwinds
// cleanly, the goroutine's own deferred s.bg.Done() still fires because
// recover() stops the unwind here, and Stop() still returns. Without it a
// panic in any sweeper takes down the whole single-binary server for
// every tenant. Must be `defer`-called directly in the goroutine for
// recover() to catch the panic.
func (s *Server) recoverSweeper(name string) {
	if r := recover(); r != nil {
		slog.Error("background sweeper panicked",
			"sweeper", name,
			"panic", r,
			"stack", string(debug.Stack()))
	}
}

// Stop waits for all background goroutines started via goAsync to finish
// AND drains the rate-limiter cleanup goroutines spawned at construction
// time (BUG-851). Safe to call multiple times. Should be called before
// Store.Close() so in-flight DB writes don't race a closed connection
// (or worse, the SQLite -wal/-shm file removal in t.TempDir cleanup).
func (s *Server) Stop() {
	// Signal long-running background loops (orphan GC, etc.) to exit.
	// Each loop registers itself on s.bg, so the Wait() below blocks
	// until they actually finish and any in-flight goroutines drain.
	// End pending webhook backoff waits and app attempts first, so the
	// outbox drain's in-flight delivery returns promptly (TASK-3408 U10b).
	if s.webhookCancel != nil {
		s.webhookCancel()
	}
	s.stopOrphanGC()
	// Yjs op-log prune sweeper (TASK-1309). Same lifecycle pattern;
	// signals BEFORE Wait() so the goroutine sees the close and exits.
	s.stopOpLogGC()
	// Op-log recovery worker (TASK-2198 U4). Signalled BEFORE collab.Close and
	// bg.Wait: cancelling its context kills a job in flight (the supervisor
	// kills the worker process), so the goroutine drains promptly.
	s.stopMaterializeRecovery()
	// Short-lived-credential reaper (PLAN-1933 DR-5 / TASK-1936). Same
	// lifecycle pattern; signal BEFORE Wait() so the goroutine exits.
	s.stopTokenReaper()
	// Soft-deleted-workspace hard-purge sweeper (TASK-1966). Same
	// lifecycle pattern; signal BEFORE Wait() so the goroutine exits.
	s.stopWorkspacePurgeSweeper()
	s.stopImportRecovery()
	// SPEC-3 event outbox drain (TASK-2714). Same lifecycle pattern; an
	// in-flight delivery is tracked on s.bg and awaited below.
	s.stopOutboxDrain()
	s.stopPushDispatch()
	// Item reminder tick (IDEA-2641). Same lifecycle pattern; an in-flight
	// pass is tracked on s.bg and awaited below.
	s.stopReminderTick()
	s.stopAppPendingSweep()
	s.stopSupportAccessSweep()
	s.stopDecisionTick()
	// MCP audit writer / sweeper run on s.bg too. Signal first so
	// the workers see the close BEFORE Wait() blocks; without the
	// signal Wait would hang forever on the writer's blocking
	// queue receive.
	s.stopMCPAuditWriter()
	// MCP session tracker (TASK-1120) runs its sweeper on s.bg too.
	// Order with the audit writer doesn't matter — both are
	// independent goroutines; we just need the close BEFORE Wait().
	s.stopMCPSessionTracker()
	// Close the collab room manager BEFORE bg.Wait() so any in-flight
	// op-log GC sweep (TASK-1309) blocked on a per-item lock behind
	// an active Join can drain. collab.Close() tears down the Joins
	// (their WS readLoops return, runConn unwinds, itemLocks
	// release), which unblocks the GC's per-item PruneItemOpLogIfDormantBefore
	// call. Without this ordering, Stop() can deadlock: GC waits on
	// itemLock; Join holds itemLock until WS closes; WS only closes
	// when collab.Close() runs; collab.Close() only runs after
	// bg.Wait(); bg.Wait() never returns because GC is stuck.
	// See TASK-1309. nil-safe: collab is optional.
	if s.collab != nil {
		s.collab.Close()
	}
	s.bg.Wait()
	// Flush buffered analytics after background sweepers have exited and before
	// the store closes.
	s.flushAnalytics()
	// The worker PROCESS goes after bg.Wait, when nothing can hand it a job.
	s.closeMaterializer()
	// Stop any pending home_changed coalescing timers and cross-instance hint
	// transport before closing the watch bus.
	s.stopHomeHintCoalescer()
	s.SetHomeHintTransport(nil)
	// Watch/nudge bus (BUG-2651). Closed AFTER bg.Wait() so a background
	// producer cannot publish into a bus that is already tearing down; both
	// implementations are safe if one does anyway (MemoryBus finds no
	// subscribers, RedisBus finds a cancelled context and fails closed).
	//
	// This matters more than it did for MemoryBus, whose Close only dropped
	// channels: RedisBus holds a receive goroutine and a Redis subscription
	// from construction, so skipping it leaks both for the process's life.
	// Closing also closes every subscriber channel, which
	// is how a still-open SSE stream learns to unwind.
	if s.watchEvents != nil {
		s.watchEvents.Close()
	}
	s.rateLimiters.Stop() // nil-safe via the RateLimiters receiver guard
}

func New(s *store.Store) *Server {
	// An account claim regenerates the claimed account's username
	// (TASK-3351); it must pass the same rules a chosen one does, reserved
	// names included.
	if s != nil {
		s.SetUsernameValidator(ValidateUsername)
	}
	// PAD_DISABLE_RATE_LIMITS turns off ALL HTTP rate limiting when set to a
	// truthy value. It exists ONLY for the E2E harness (BUG-2089): every
	// Playwright test shares one loopback IP (127.0.0.1), so the auth limiter
	// (5 logins/min/IP) trips the moment a spec logs in a couple of browser
	// clients — collab-persistence.spec.ts logs in two per test. A nil
	// rateLimiters makes RateLimit() a pass-through (see middleware_ratelimit.go
	// line 379), and Stop() + the MCP path are already nil-safe. The limiters
	// are only built when enabled: each starts a cleanup goroutine that only
	// Stop() ends, so building and then dropping them leaked those goroutines
	// (BUG-5096). Never set this in production or self-host; it's an explicit
	// opt-in so it can't flip on by accident.
	var rl *RateLimiters
	if disabled, _ := strconv.ParseBool(os.Getenv("PAD_DISABLE_RATE_LIMITS")); !disabled {
		rl = NewRateLimiters()
	}
	// PAD_ADMIN_API_TOKENS=allow is the self-host escape hatch for operators
	// who script platform administration with a PAT (BUG-3361). Off by
	// default, never honoured in cloud mode, and loud when on.
	adminTokens := os.Getenv("PAD_ADMIN_API_TOKENS") == "allow"
	if adminTokens {
		slog.Warn("PAD_ADMIN_API_TOKENS=allow: platform administration accepts API tokens. " +
			"A leaked admin token can then administer the instance; prefer a CLI session (`pad auth login`). " +
			"Ignored in cloud mode.")
	}
	srv := &Server{
		store:                 s,
		rateLimiters:          rl,
		storageInfoCache:      newStorageInfoCache(storageInfoTTL),
		clientWrites:          newClientWriteMarks(),
		adminAPITokensAllowed: adminTokens,
		decodeSem:             make(chan struct{}, maxConcurrentImageDecodes),
		importGate:            newImportGate(maxConcurrentImports, maxConcurrentImportsPerOwner, importSlotWait),
	}
	srv.needsScorers = srv.newNeedsScorers()
	return srv
}

// adminAcceptsAPITokens reports whether platform administration accepts an
// API token: only when the operator opted in, and never on Pad Cloud.
func (s *Server) adminAcceptsAPITokens() bool {
	return s.adminAPITokensAllowed && !s.cloudMode
}

// refuseAPITokenForAdmin guards every /api/v1/admin route (BUG-3361). An
// admin's PAT carries their identity, not their platform authority: one used
// to be enough to register an account, promote it to admin, sign in as it,
// and reset any password. A browser or `pad auth login` CLI session is
// required, the line BUG-2890 drew for token minting. The cloud sidecar
// authenticates with the cloud secret, never a PAT, so it is unaffected.
func (s *Server) refuseAPITokenForAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isAPITokenAuth(r) && !s.adminAcceptsAPITokens() {
			writeError(w, http.StatusForbidden, "session_required",
				"Platform administration requires an interactive session, not an API token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Init2FASecret loads the 2FA challenge signing key stored encrypted in platform_settings.
// If no key exists (first run), a new random key is generated and persisted.
// This must be called before the server handles requests so that challenge
// tokens survive process restarts and work across multiple instances.
func (s *Server) Init2FASecret() error {
	const settingKey = "2fa_challenge_secret"

	existing, err := s.store.GetSecretPlatformSetting(settingKey)
	if err != nil {
		return fmt.Errorf("load 2FA secret: %w", err)
	}

	if existing != "" {
		decoded, err := base64.StdEncoding.DecodeString(existing)
		if err != nil {
			return fmt.Errorf("decode 2FA secret: %w", err)
		}
		s.twoFAChallengeSecret = decoded
		return nil
	}

	// First run — generate and persist a new secret.
	// Multiple instances may race here on a fresh database; after persisting,
	// re-read the winning value so all instances converge on the same key.
	secret, err := generateTwoFASecret()
	if err != nil {
		return err
	}
	encoded := base64.StdEncoding.EncodeToString(secret)
	if err := s.store.SetSecretPlatformSetting(settingKey, encoded); err != nil {
		return fmt.Errorf("persist 2FA secret: %w", err)
	}

	// Re-read to pick up whichever instance won the race (upsert may have
	// been overwritten by a concurrent instance between our check and write).
	final, err := s.store.GetSecretPlatformSetting(settingKey)
	if err != nil {
		return fmt.Errorf("re-read 2FA secret: %w", err)
	}
	decoded, err := base64.StdEncoding.DecodeString(final)
	if err != nil {
		return fmt.Errorf("decode 2FA secret after re-read: %w", err)
	}
	s.twoFAChallengeSecret = decoded
	slog.Info("initialized 2FA challenge signing key")
	return nil
}

// SetCloudMode enables cloud mode with the shared sidecar secret(s).
// Accepts a comma-separated list of secrets for rotation support:
// "new-key,old-key" — both are accepted for INBOUND calls from pad-cloud.
// The OUTBOUND direction (pad → pad-cloud, see SetCloudSidecar) is
// configured separately via PAD_CLOUD_OUTBOUND_SECRET or derived from the
// last entry of this list — see cmd/pad/main.go for the resolution order.
func (s *Server) SetCloudMode(secrets string) {
	s.cloudMode = true
	for _, k := range strings.Split(secrets, ",") {
		k = strings.TrimSpace(k)
		if k != "" {
			s.cloudSecrets = append(s.cloudSecrets, secret.New(k))
		}
	}
	// Propagate to the email sender so transactional emails carry the
	// getpad.dev marketing footer (docs/brand.md §7) on Cloud installs.
	// Self-hosted deployments leave cloudMode false on the sender, keeping
	// outgoing mail neutral so operators can ship under their own brand.
	if s.email != nil {
		s.email.SetCloudMode(true)
	}
}

// CloudSidecar is the reverse pad → pad-cloud client interface. Concrete
// implementation lives in internal/billing so server has no direct Stripe
// dependency. Kept as an interface so tests can inject fakes without
// spinning up a real HTTP server or touching Stripe.
type CloudSidecar interface {
	// CancelCustomer asks pad-cloud to cancel every active Stripe subscription
	// for customerID and then delete the Stripe customer object. Used by
	// handleDeleteAccount to cascade account deletion through to Stripe billing
	// (TASK-690).
	//
	// Failure contract: any non-nil error means the caller MUST abort the
	// local delete. pad-cloud normalizes Stripe's "already gone" cases to a
	// 200 on its side (see pad-cloud stripe.go isStripeAlreadyGone), so
	// every error we see here is a real failure — transport, 4xx (ops
	// misconfig), or 5xx (upstream breakage). Continuing after an error
	// would wipe the user's StripeCustomerID while leaving the subscription
	// billing, which is exactly the regression TASK-690 exists to prevent.
	CancelCustomer(customerID, userID string) error

	// GetBillingMetrics fetches an aggregated Stripe-derived snapshot from
	// pad-cloud's /admin/metrics/billing endpoint (active subs, MRR, ARR,
	// churn, cancellations). Used by handleAdminBillingStats to power the
	// admin Billing dashboard (TASK-827 / PLAN-825).
	//
	// Failure contract: returns an error on transport failure or non-200
	// status. The admin handler treats any error as "degrade to local-only"
	// and surfaces the distinction in its response via cloud_unreachable —
	// it never propagates the upstream failure to the operator's browser.
	GetBillingMetrics() (*billing.BillingMetricsResponse, error)
}

// SetCloudSidecar installs the reverse pad → pad-cloud client. Called from
// cmd/pad/main.go when PAD_CLOUD_SIDECAR_URL + PAD_CLOUD_SECRET are set.
// When unset, handleDeleteAccount skips the Stripe cancel step (self-hosted
// deploys that don't run a Stripe-backed sidecar have nothing to cascade).
func (s *Server) SetCloudSidecar(c CloudSidecar) {
	s.cloudSidecar = c
}

// BillingOffer is the cached billing config the sidecar serves (TASK-3577);
// *billing.OfferCache satisfies it. Current must fail closed: unavailable
// until the sidecar has answered, and whenever it cannot.
type BillingOffer interface {
	Current() billing.BillingConfig
}

// SetBilling installs the billing mode (PAD_BILLING) and the offer source.
// Called from cmd/pad when the server starts. Billing is offered only in
// cloud mode, with mode auto, and while the offer says available; anything
// else shows "Pro — coming soon" rather than dead-ending at checkout.
func (s *Server) SetBilling(mode string, offer BillingOffer) {
	s.billingMode = mode
	s.billingOffer = offer
}

// billingNow is what the session advertises: whether Pad Pro can be bought,
// and the offer when it can (nil otherwise).
func (s *Server) billingNow() (bool, *billing.BillingConfig) {
	if !s.cloudMode || s.billingMode != billing.ModeAuto || s.billingOffer == nil {
		return false, nil
	}
	cur := s.billingOffer.Current()
	if !cur.Available || len(cur.Intervals) == 0 {
		return false, nil
	}
	return true, &cur
}

// IsCloud reports whether the server is running in cloud mode.
func (s *Server) IsCloud() bool {
	return s.cloudMode
}

// SetVersion stores the build version info for the health endpoint.
func (s *Server) SetVersion(version, commit, buildTime string) {
	s.version = version
	s.commit = commit
	s.buildTime = buildTime
}

// SetBaseURL sets the public base URL used for generating shareable links.
//
// If the supplied URL has an unspecified bind-all host ("0.0.0.0", "::",
// "[::]"), this logs a WARN: such a URL is the right thing to *bind* to
// but the wrong thing to *send* to a recipient (their browser cannot
// resolve 0.0.0.0 / :: as a connect target). Callers shipping email
// links from such a deployment should set PAD_URL or PUBLIC_URL to the
// real public hostname (e.g. https://app.getpad.dev). See BUG-899.
//
// It also settles who passkeys are made for (passkey_rp.go).
func (s *Server) SetBaseURL(rawURL string) {
	s.baseURL = strings.TrimRight(rawURL, "/")
	s.passkeyRP = newPasskeyRP(s.baseURL, s.passkeyRPID)
	if s.baseURL == "" {
		return
	}
	if u, err := url.Parse(s.baseURL); err == nil {
		switch u.Hostname() {
		case "", "0.0.0.0", "::":
			slog.Warn("server base URL has an unspecified host; emailed links (password reset, invites, share links) will not be reachable. Set PAD_URL or PUBLIC_URL to the deployment's public URL (e.g. https://app.getpad.dev).", "base_url", s.baseURL)
		}
	}
}

// specialUseTLDs is the (finite) set of reserved top-level names from the IANA
// Special-Use Domain Names registry + related RFCs that never resolve to a
// public web host, so an emailed link using one is undeliverable. Matched on
// the final label so example.com (public) is allowed while foo.example /
// foo.test / bar.internal / pad.home.arpa / x.onion / y.alt (non-public) are
// rejected. Sources: RFC 6761 (localhost/invalid/test/example), RFC 6762
// (local), RFC 8375 (home.arpa) + the "arpa" infrastructure TLD, RFC 7686
// (onion), RFC 9476 (alt), and ICANN-reserved "internal".
var specialUseTLDs = map[string]bool{
	"localhost": true, "local": true, "internal": true,
	"invalid": true, "test": true, "example": true, "arpa": true,
	"onion": true, "alt": true,
}

// hasUsableBaseURL reports whether s.baseURL is a URL a verification-email
// recipient on the public internet can actually reach. It supersets the
// unreachable-host warning in SetBaseURL (BUG-899): the bind-all hosts
// 0.0.0.0 / :: are the right thing to bind() to but the wrong thing to email,
// and so is every other host an external recipient can't resolve or route to.
//
// This gates the cloud self-serve signup path (PLAN-1933 DR-6): creating an
// UNVERIFIED user whose only way out of the write-lock is an emailed link we
// can't deliver would strand them permanently. So "usable" is conservative —
// anything not clearly a public web endpoint disqualifies self-serve signup:
//
//   - scheme must be http/https (a browser can't follow ftp://, file://, …);
//   - no query/fragment (the link is built by concatenation, so either would
//     push the /verify-email/<token> route into the query/fragment);
//   - a present port must be a valid TCP port (1–65535);
//   - the host must be a valid public DNS FQDN, NOT a literal IP. A real cloud
//     verification endpoint is a hostname (Pad Cloud is app.getpad.dev);
//     bare-IP base URLs aren't used for emailed links, and exhaustively
//     enumerating every non-public IP range (loopback / private / CGNAT /
//     TEST-NET / 6to4 / benchmarking / reserved / … across IPv4 and IPv6) is a
//     losing game — so we require a hostname and fail closed on any IP literal.
//
// No usable base URL → no self-serve signup (registration stays closed rather
// than minting a write-locked user). Self-host and admin/invitation signup are
// unaffected either way.
func (s *Server) hasUsableBaseURL() bool {
	if s.baseURL == "" {
		return false
	}
	u, err := url.Parse(s.baseURL)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	// The verification link is built by concatenation (baseURL +
	// "/verify-email/" + token), so a base URL carrying a query or fragment
	// would push the route into the query/fragment and break the link.
	if u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	host := u.Hostname()
	if host == "" {
		return false
	}
	// A present port must be a valid TCP port (1–65535); url.Parse accepts
	// out-of-range numeric ports that no client can actually connect to.
	if p := u.Port(); p != "" {
		n, perr := strconv.Atoi(p)
		if perr != nil || n < 1 || n > 65535 {
			return false
		}
	}

	// Reject literal IPs outright — a usable public verification endpoint is a
	// DNS hostname, and "is this IP publicly reachable" is not decidable from a
	// finite denylist. Fail closed on any IP.
	if _, aerr := netip.ParseAddr(host); aerr == nil {
		return false
	}

	// The host must be a syntactically-valid, multi-label public FQDN (rejects
	// malformed hosts like ".com", "foo..com", "-a.com" and special-use TLDs).
	return isPublicDNSName(host)
}

// isPublicDNSName reports whether host is a syntactically-valid public FQDN
// (RFC 1123 labels) whose TLD is neither a special-use reserved name nor
// all-numeric. Empty labels, over-length labels, and invalid characters are
// rejected. Assumes host is not an IP literal (that's handled before this is
// called). Punycode/IDN TLDs (xn--…) are accepted since they aren't all-digit.
func isPublicDNSName(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" || len(host) > 253 {
		return false
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if !isValidDNSLabel(l) {
			return false
		}
	}
	tld := labels[len(labels)-1]
	if specialUseTLDs[tld] || isAllDigits(tld) {
		return false
	}
	return true
}

// isValidDNSLabel reports whether l is a valid RFC 1123 hostname label:
// 1–63 chars of [a-z0-9-], not starting or ending with a hyphen.
func isValidDNSLabel(l string) bool {
	if len(l) == 0 || len(l) > 63 {
		return false
	}
	if l[0] == '-' || l[len(l)-1] == '-' {
		return false
	}
	for i := 0; i < len(l); i++ {
		c := l[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
			return false
		}
	}
	return true
}

// isAllDigits reports whether s is non-empty and entirely ASCII digits. A
// public TLD is never all-numeric (RFC 3696), so an all-digit final label
// signals a malformed host rather than a reachable name.
func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// emailConfigured reports whether this instance can actually SEND an emailed
// link — a sender is wired AND the public base URL is usable. This is the
// DR-6 gate for cloud email self-registration: the sender-only check (s.email
// != nil) is insufficient because link generation also needs a reachable
// public base URL (see handleRegister's verification email + BUG-899).
func (s *Server) emailConfigured() bool {
	return s.email != nil && s.hasUsableBaseURL()
}

// SetEventBus attaches an event bus for real-time SSE streaming.
func (s *Server) SetEventBus(bus events.EventBus) {
	s.events = bus
}

// SetWatchEventsBus attaches the watch/nudge notification bus consumed by
// GET /api/v1/events/stream (TASK-2533). Nil-checked by every producer and
// by the stream handler, so a server constructed without one (e.g. a test
// that doesn't exercise watches) still serves every other endpoint.
func (s *Server) SetWatchEventsBus(bus watchevents.Bus) {
	s.watchEvents = bus
}

// SetSessionPresence attaches the live-session registry read by
// GET /api/v1/sessions and written by GET /api/v1/events/stream
// (PLAN-2558 S1). Nil-checked at both ends, so a server constructed
// without one still streams events — it just can't answer "who is
// listening?", and says so with a 503 rather than an empty list (see
// handleListSessions).
func (s *Server) SetSessionPresence(p SessionPresence) {
	s.sessionPresence = p
}

// SetRedisHealth attaches the Redis reachability prober (BUG-2727). Nil
// on a deployment with no Redis, in which case /api/v1/health/ready reports no
// redis block at all — the honest shape, since "no Redis configured" and
// "Redis configured and down" are different states and a `false` would
// merge them.
//
// It does NOT make readiness depend on Redis; see RedisHealth's doc
// comment for why that is deliberate.
func (s *Server) SetRedisHealth(h *RedisHealth) {
	s.redisHealth = h
}

// SetCollabRoomManager attaches a Yjs collab RoomManager (PLAN-1248).
// When set, the /api/v1/collab/{itemID} WebSocket endpoint hands new
// connections to the manager for op-log replay + fan-out. When nil,
// the endpoint exists but answers 503 — that's intentional so a
// self-host build that wants the editor without collab can leave
// this unwired without surfacing surprise behaviour.
func (s *Server) SetCollabRoomManager(rm *collab.RoomManager) {
	s.collab = rm
}

// SetWebhookDispatcher attaches a webhook dispatcher for outgoing
// notifications. Delivery goroutines are routed through s.goAsync so they're
// tracked on s.bg — Server.Stop() waits for in-flight deliveries (closing the
// BUG-842 shutdown race where a detached delivery writes to a closed store)
// and inherits goAsync's panic recovery (BUG-2011).
func (s *Server) SetWebhookDispatcher(d *webhooks.Dispatcher) {
	if d != nil {
		d.SetSpawn(s.goAsync)
		ctx, cancel := context.WithCancel(context.Background())
		d.SetContext(ctx)
		if s.webhookCancel != nil {
			s.webhookCancel()
		}
		s.webhookCancel = cancel
	}
	s.webhooks = d
}

// SetEmailSender attaches a transactional email sender.
// The apiKey is stored separately for deriving the unsubscribe HMAC secret.
//
// If the server is already in cloud mode when this is called (i.e.
// SetCloudMode ran before email config arrived from main.go), propagate
// the flag so the new sender adds the getpad.dev marketing footer to
// outgoing emails. Without this, the cloud-mode flag would silently
// fail to take effect when callers wired email and cloud mode in
// either order.
func (s *Server) SetEmailSender(e *email.Sender, apiKey ...string) {
	s.email = e
	// A sender wired here comes from an out-of-band source (env vars at startup).
	// Mark it so reconfigureEmail leaves it in place when platform settings carry
	// no key — env is the deployment baseline, not something the admin UI disables.
	s.emailEnvConfigured = e != nil
	if len(apiKey) > 0 {
		s.emailAPIKey = secret.New(apiKey[0])
	}
	if s.cloudMode && s.email != nil {
		s.email.SetCloudMode(true)
	}
}

// SetCORSOrigins configures allowed CORS origins (comma-separated).
func (s *Server) SetCORSOrigins(origins string) {
	s.corsOrigins = origins
}

// SetAttachments wires the attachment storage Registry that the upload
// and download handlers use. Pass maxBytes = 0 to keep the
// defaultAttachmentMaxBytes ceiling (25 MiB).
func (s *Server) SetAttachments(reg *attachments.Registry, maxBytes int64) {
	s.attachments = reg
	s.attachmentMaxBytes = maxBytes
}

// SetImageProcessor wires the image processor that the upload handler
// uses to derive thumbnail variants (TASK-878). Optional — without it
// uploads still succeed but no thumbnails are generated; the
// download handler's variant fallback path returns the original blob.
// The capabilities endpoint reflects whichever processor is wired.
func (s *Server) SetImageProcessor(p attachments.Processor) {
	s.imageProcessor = p
}

// markUploadInFlight increments the in-flight counter for a content
// hash. Returns a release func the caller MUST defer; the release
// decrements and removes the entry once it hits zero. Used by the
// upload handler to fence Put + CreateAttachment against orphan-GC
// blob deletions of the same hash. The counter is attachments.InFlight,
// shared with the app store (TASK-3396); its doc carries the locking
// rationale (PR #307).
func (s *Server) markUploadInFlight(hash string) func() {
	return s.inFlight.Mark(hash)
}

// uploadInFlight reports whether any upload is currently materializing
// a blob with the given hash. The orphan GC consults this before
// deleting a blob — if an upload just finished Put but hasn't
// inserted the row yet, GC must NOT reclaim the blob.
func (s *Server) uploadInFlight(hash string) bool {
	return s.inFlight.Active(hash)
}

// UploadInFlight is the process's upload hash guard, shared with the app
// store so an app upload fences against the same orphan-GC sweep the human
// uploads do (TASK-3396).
func (s *Server) UploadInFlight() *attachments.InFlight {
	return &s.inFlight
}

// SetImportBundleMaxBytes overrides the default 2 GiB cap on a
// single workspace import bundle. Set to 0 to fall back to the
// default. Wired from PAD_IMPORT_BUNDLE_MAX_BYTES in cmd/pad/main.go
// so operators with workspaces over 2 GiB can opt in without
// recompiling. Larger caps trade memory headroom (one blob in
// flight at a time, ≤25 MiB) for a longer import wall-clock.
func (s *Server) SetImportBundleMaxBytes(n int64) {
	s.importBundleMaxBytes = n
}

// SetImportArtifactMaxBytes overrides the default 1 MiB cap on a single
// playbook/convention artifact import. Set to 0 to fall back to the
// default. Wired from PAD_IMPORT_ARTIFACT_MAX_BYTES in cmd/pad/main.go.
func (s *Server) SetImportArtifactMaxBytes(n int64) {
	s.importArtifactMaxBytes = n
}

// SetSecureCookies enables the Secure flag on all cookies.
func (s *Server) SetSecureCookies(secure bool) {
	s.secureCookies = secure
}

// countResumeGap records a resume this instance refused to serve, for the gaps
// the BUS never sees (BUG-2731).
//
// The buses count their own coverage-based refusals, which is where most of
// them happen. A cursor we could not even PARSE never reaches a bus, so
// without this the counters undercount exactly the resyncs an operator is most
// likely to be asked about — a client stuck in a resync loop because it keeps
// sending a cursor nobody can read. No double counting: these paths return
// before any bus call.
//
// Split by stream, matching the two counters' separate identities.
func (s *Server) countResumeGap(activity bool) {
	if s.metrics == nil {
		return
	}
	if activity {
		s.metrics.EventResumeGapsTotal.Inc()
		return
	}
	s.metrics.WatchResumeGapsTotal.Inc()
}

// countMidStreamResync records a client told MID-STREAM that it missed
// events, on a connection that stayed open (BUG-2730).
//
// Deliberately NOT countResumeGap: that counter's population is resumes this
// instance could not serve, and existing alerts are written against it.
// Widening it in place would have changed what those alerts measure without
// changing their name, and a mixed-version fleet would report two populations
// under one metric for the length of a rollout.
func (s *Server) countMidStreamResync(activity bool) {
	if s.metrics == nil {
		return
	}
	if activity {
		s.metrics.EventMidstreamResyncsTotal.Inc()
		return
	}
	s.metrics.WatchMidstreamResyncsTotal.Inc()
}

// SetMetrics attaches Prometheus metrics to the server.
// Must be called before the first request is served.
//
// Side effect (TASK-961): when both metrics AND the OAuth server are
// wired, this also attaches the OAuth-active-tokens callback collector
// and the revocation TTL observer. Order-independent — both
// SetMetrics and SetOAuthServer call wireOAuthMetricsObserver, which
// no-ops until both prerequisites are present.
func (s *Server) SetMetrics(m *metrics.Metrics) {
	s.metrics = m
	if m != nil && m.DBDeadlockRetriesTotal != nil {
		s.store.SetDeadlockRetryObserver(func(site string) { m.DBDeadlockRetriesTotal.WithLabelValues(site).Inc() })
	}
	s.wireOAuthMetricsObserver()
	s.wireStreamGauge()
	s.wireMCPSessionGauges()
}

// wireOAuthMetricsObserver attaches the OAuth metrics that need both
// the metrics registry AND the OAuth server: the active-tokens
// callback collector (reads via the store) and the per-revocation
// TTL observer (fires from internal/oauth/storage.go on every
// access-token family revocation).
//
// Idempotent — re-registering the same collector would panic via
// prometheus.MustRegister, so we guard with a flag. Setting the
// observer multiple times is harmless (just replaces the function
// pointer).
//
// Why this lives on Server rather than in cmd/pad: it composes two
// optional Server fields whose set-order isn't guaranteed by the
// boot sequence, and centralizing the wiring here keeps the cmd/pad
// startup path declarative ("set X, set Y") without an explicit
// "now wire the cross-cut" call.
func (s *Server) wireOAuthMetricsObserver() {
	if s.metrics == nil || s.oauthServer == nil {
		return
	}
	if !s.oauthMetricsWired {
		s.metrics.RegisterOAuthActiveTokensCollector(s.store.CountActiveOAuthAccessTokens)
		s.oauthMetricsWired = true
	}
	s.oauthServer.Storage().SetRevocationObserver(func(kind string, ttl time.Duration) {
		s.metrics.OAuthTokenRevocationsTotal.WithLabelValues(kind).Inc()
		s.metrics.OAuthTokenTTLSeconds.Observe(ttl.Seconds())
	})
}

// SetMetricsToken configures the static bearer token required to scrape
// /metrics. When empty (the default), /metrics is exposed only to loopback
// callers so a self-hosted Prometheus on the same host keeps working
// without config — but LAN/internet scrapes are refused. A non-empty
// token requires "Authorization: Bearer <token>" regardless of source.
func (s *Server) SetMetricsToken(token string) {
	s.metricsToken = secret.New(strings.TrimSpace(token))
}

// metricsAuth gates the /metrics endpoint. See SetMetricsToken for the
// policy. Uses constant-time comparison to avoid leaking the configured
// token via response timing.
func (s *Server) metricsAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.metricsToken.IsZero() {
			// No token configured → loopback-only access.
			if !requestIsLoopback(r) {
				writeError(w, http.StatusForbidden, "forbidden",
					"/metrics is restricted to loopback when PAD_METRICS_TOKEN is unset")
				return
			}
			next.ServeHTTP(w, r)
			return
		}

		given, ok := bearerToken(r)
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer realm="metrics"`)
			writeError(w, http.StatusUnauthorized, "unauthorized",
				"Missing Bearer token for /metrics")
			return
		}
		// The token is non-empty here (IsZero above), so an empty given
		// cannot match it.
		if !s.metricsToken.Equal(given.Reveal()) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="metrics"`)
			writeError(w, http.StatusUnauthorized, "unauthorized",
				"Invalid Bearer token for /metrics")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// SetCollabLimits bounds how many collab WebSockets (/api/v1/collab/{itemID})
// one principal may hold open at once (BUG-1308). 0 or less means unlimited,
// as with the SSE limits. Per user
// only: the instance-wide bound SSE has was not asked for, since an open
// collab socket is one per open item pane and the dial bucket already paces
// how fast a user can open them. Config-time, like SetSSELimits.
func (s *Server) SetCollabLimits(perUser int) {
	s.collabMaxPerUser = perUser
	s.collabAdmission().setLimits(0, perUser)
}

// collabAdmission returns the collab socket gate, built unbounded on first use
// so a Server that never calls SetCollabLimits still has a working gate. The
// same streamAdmission type as the SSE gate, with no global bound.
func (s *Server) collabAdmission() *streamAdmission {
	s.collabAdmitOnce.Do(func() {
		if s.collabAdmit == nil {
			s.collabAdmit = newStreamAdmission(0, s.collabMaxPerUser)
		}
	})
	return s.collabAdmit
}

// SetSSELimits configures the streaming connection limits. A value of 0
// means unlimited for any of them.
//
// `global` and `perUser` bound BOTH stream endpoints together —
// /api/v1/events and /api/v1/events/stream — through one admission gate,
// because a held connection costs the same process resources whichever
// one opened it (BUG-2726). `perWorkspace` bounds only /api/v1/events,
// which is the only workspace-scoped one.
func (s *Server) SetSSELimits(global, perWorkspace, perUser int) {
	s.sseMaxConnections = global
	s.sseMaxPerWorkspace = perWorkspace
	s.sseMaxPerUser = perUser
	// Updates the EXISTING gate rather than replacing it — see setLimits
	// for why replacing strands held slots and drifts the gauge.
	// admission() builds one on first use with the values just stored.
	s.admission().setLimits(global, perUser)
	s.wireStreamGauge()
}

// wireStreamGauge registers pad_stream_connections_active as a
// scrape-time collector over the admission gate's total. Called from both
// SetSSELimits and SetMetrics because either can land first.
//
// Registered ONCE PER METRICS INSTANCE. MustRegister panics on a
// duplicate and both callers can fire, so it cannot register every time;
// a once-per-SERVER guard would be wrong in the other direction, since
// SetMetrics can install a different registry and would leave it
// silently missing the series.
//
// The closure reads s.admission() at scrape time rather than capturing
// the gate, so it stays correct if the gate is ever rebuilt.
func (s *Server) wireStreamGauge() {
	if s.metrics == nil || s.streamGaugeFor == s.metrics {
		return
	}
	s.streamGaugeFor = s.metrics
	s.metrics.RegisterStreamConnectionsCollector(func() int {
		return s.admission().heldTotal()
	})
}

// admission returns the shared stream admission gate, constructing an
// unbounded one on first use so a Server built without SetSSELimits (every
// test that does not care about limits) still has a working gate rather
// than a nil check at each call site.
//
// SetSSELimits reconfigures this gate in place rather than replacing it,
// so a late call neither strands held slots nor over-grants capacity.
//
// That is damage limitation, NOT a live-reconfiguration feature.
// SetSSELimits also writes plain Server fields that request
// handlers read — sseMaxPerWorkspace among them — so calling it while
// requests are in flight is a data race regardless of how careful this
// gate is. It is config-time: call it before ListenAndServe. The in-place
// update exists so that a test, or an embedder that does call it late,
// does not silently blow past its own limit.
func (s *Server) admission() *streamAdmission {
	s.admitOnce.Do(func() {
		if s.streamAdmit == nil {
			s.streamAdmit = newStreamAdmission(s.sseMaxConnections, s.sseMaxPerUser)
			// The lazily-built gate needs the gauge too, or a server
			// wired with metrics but never given explicit limits would
			// export a permanently-zero pad_stream_connections_active
			// while serving streams — the same shape of lie as an
			// unregistered metric reporting 0.
			s.wireStreamGauge()
		}
	})
	return s.streamAdmit
}

// SetTrustedProxies configures which direct TCP peers are allowed to set
// X-Real-IP / X-Forwarded-For on incoming requests. Accepts a comma-
// separated list of CIDRs or bare IPs (e.g. "10.0.0.0/8, 172.16.0.0/12").
// When empty (the default), proxy headers are ignored entirely — the
// actual TCP peer address is used for rate limiting, the bootstrap
// loopback check, and audit logging.
func (s *Server) SetTrustedProxies(spec string) {
	s.trustedProxyCIDRs = ParseTrustedProxyCIDRs(spec)
}

// SetIPChangeEnforce controls how the auth middleware reacts when a
// session's binding (client IP OR User-Agent hash) changes mid-lifetime:
//   - mode == "strict": revoke the session and reject the request (the token
//     is treated as possibly stolen). Covers BOTH the IP and the UA signal —
//     one flag arms the whole session-binding enforcement.
//   - anything else (default): log to the audit log, update the stored IP,
//     and let the request through. Strict mode breaks legitimate mobility
//     (mobile roaming, VPN toggles for IP; browser/WebView updates for UA) so
//     it is opt-in for high-sensitivity deployments via the
//     PAD_IP_CHANGE_ENFORCE env var. See handleSessionIPChange /
//     handleSessionUAChange for the per-signal semantics.
func (s *Server) SetIPChangeEnforce(mode string) {
	s.ipChangeEnforceStrict = strings.EqualFold(strings.TrimSpace(mode), "strict")
}

// reconfigureEmail reads email settings from the platform_settings table
// and updates (or creates) the email sender. Called after admin settings change.
func (s *Server) reconfigureEmail() {
	apiKey, err := s.store.GetSecretPlatformSetting(settingMailerooAPIKey)
	if err != nil {
		slog.Error("email: stored Maileroo API key could not be read; email settings left unchanged", "error", err)
		return
	}
	fromAddr, _ := s.store.GetPlatformSetting(settingEmailFrom)
	fromName, _ := s.store.GetPlatformSetting(settingEmailFromName)

	if apiKey == "" {
		// No platform-settings key. If email was wired from env vars, leave that
		// sender in place — env is the deployment baseline. Otherwise the admin
		// cleared the only email config (e.g. selecting provider "None"), so tear
		// down the live sender: clearing the DB key alone left the running process
		// sending mail until restart (BUG-1890).
		if !s.emailEnvConfigured {
			s.email = nil
			s.emailAPIKey = secret.Secret{}
		}
		return
	}

	s.emailAPIKey = secret.New(apiKey)
	if s.email == nil {
		// Create a new sender from platform settings
		s.email = email.NewSender(apiKey, fromAddr, fromName, s.baseURL)
	} else {
		// Update existing sender
		s.email.Configure(apiKey, fromAddr, fromName, s.baseURL)
	}
	// Propagate cloud mode whichever way email was wired — see SetEmailSender
	// for the matching note. Configure() preserves cloudMode on existing
	// senders since SetCloudMode is independent; this branch covers the
	// fresh-NewSender path.
	if s.cloudMode {
		s.email.SetCloudMode(true)
	}
}

// InitEmailFromSettings loads email config from platform settings on startup,
// merging with any env-var-based sender that was already attached.
func (s *Server) InitEmailFromSettings() {
	s.reconfigureEmail()
}

func (s *Server) setupRouter() {
	r := chi.NewRouter()

	// Infrastructure middleware (applies to all routes including /metrics)
	// CapturePeerAddr MUST run before TrustedProxyRealIP so downstream code
	// that needs to verify the real TCP peer (e.g. the bootstrap loopback
	// check) can read the untampered value from request context even on
	// deployments with a trusted reverse proxy in front.
	// withRequestStart is first so the request clock starts at arrival in this
	// process, before anything else can spend time: the account-deletion
	// deadline counts from it (TASK-4278).
	r.Use(withRequestStart)
	r.Use(CapturePeerAddr)
	// RealIP is gated on PAD_TRUSTED_PROXIES. When unset (the default), proxy
	// headers are ignored and the real TCP peer address is used everywhere.
	// This prevents X-Forwarded-For spoofing from bypassing rate limits, the
	// bootstrap loopback check, or audit logs on direct-exposed deployments.
	r.Use(TrustedProxyRealIP(s.trustedProxyCIDRs))
	r.Use(chimiddleware.RequestID)
	r.Use(StructuredLogger)
	if s.metrics != nil {
		r.Use(MetricsMiddleware(s.metrics))
	}
	r.Use(chimiddleware.Recoverer)
	// A rolling deadline on every response write, except routes that bound
	// their own (BUG-3821; see middleware_write_deadline.go). It MUST come
	// before CompressResponses, so its writer sits beneath the compressor.
	r.Use(s.boundResponseWrites)
	// gzip what the client accepts, except streams, upgrades, ranges and
	// credential responses (TASK-2225; see middleware_compress.go).
	r.Use(CompressResponses)

	// Security headers (applies to all routes)
	r.Use(SecurityHeaders)
	if s.secureCookies {
		r.Use(StrictTransportSecurity)
	}

	// One CORS handler, shared. The /api/v1 group mounts it as ordinary
	// middleware; ValidatePath serves its REJECTION through the same
	// instance, because that rejection short-circuits above the group and
	// would otherwise answer a cross-origin caller without the CORS
	// headers its siblings carry — see the middleware's doc comment.
	corsMW := cors.Handler(cors.Options{
		AllowedOrigins: parseCORSOrigins(s.corsOrigins),
		AllowedMethods: []string{"GET", "POST", "PATCH", "PUT", "DELETE", "OPTIONS"},
		AllowedHeaders: []string{"Accept", "Authorization", "Content-Type", "X-CSRF-Token", "X-Share-Password", "X-Bootstrap-Token"},
		// Credentials flag is gated on an operator explicitly listing
		// PAD_CORS_ORIGINS. The CLI uses Bearer tokens so the default
		// "no CORS_ORIGINS set" path doesn't need credential sharing;
		// leaving it off by default prevents cross-origin fetches from
		// a browser on a different site from piggy-backing cookies
		// on the victim's session.
		AllowCredentials: corsAllowCredentials(s.corsOrigins),
		MaxAge:           300,
	})

	// Reject a request whose decoded path is not valid UTF-8 (or contains a
	// NUL) before anything routes it, so no handler can hand such a segment
	// to the store (BUG-2782). Placed at the END of the infrastructure block
	// deliberately: after StructuredLogger and MetricsMiddleware so a
	// rejection is still logged with a request id and still counted (as
	// route "unmatched", status 400) rather than being invisible to an
	// operator watching for a flood, and after SecurityHeaders so the 400
	// carries them like every other response.
	r.Use(ValidatePath(corsMW))

	// The query-string half of the same rule (BUG-2784). Separate middleware
	// rather than one combined check so the two rejections carry distinct
	// error codes; ordered after ValidatePath so a request that is bad in
	// both places is answered for its path, which is the more specific fault.
	r.Use(ValidateQuery(corsMW))

	// MCP Streamable HTTP transport + OAuth discovery endpoints
	// (PLAN-943 TASK-950). Mounted outside the standard /api/v1
	// auth-required group because:
	//
	//   - /mcp uses Bearer auth via its own MCPBearerAuth middleware,
	//     producing the spec-shape 401 + WWW-Authenticate that MCP
	//     clients expect (the API-stack 401 envelope is JSON-only and
	//     would fail Claude Desktop's discovery handshake).
	//   - /.well-known/oauth-protected-resource and
	//     /.well-known/oauth-authorization-server are public discovery
	//     documents (RFC 9728 / RFC 8414); routing them through
	//     TokenAuth+SessionAuth+RequireAuth would 401 unauth probes.
	//
	// Mounted on every install and gated per request (PLAN-2310 DR-5) —
	// see registerMCPRoutes.
	s.registerMCPRoutes(r)
	// The installed-app API (SPEC-6 U6a): its own router, outside TokenAuth
	// and RequireAuth, like the MCP mount above.
	s.registerAppAPIRoutes(r)
	s.registerChatGPTMCPRoutes(r)

	// OAuth 2.1 authorization-server flow endpoints (PLAN-943
	// TASK-1025 sub-PR C). /oauth/{register,authorize,token,
	// authorize/decide} mounted alongside /mcp + /.well-known/*,
	// outside /api/v1's auth-required group. CSRF middleware runs
	// only on /api/* paths so /oauth/* is naturally exempt; the
	// consent-decision endpoint adds its own form-token check
	// using the existing __Host-pad_csrf cookie.
	//
	// SessionAuth runs in this group so /oauth/authorize can detect
	// whether the user is logged in via the __Host-pad_session
	// cookie. SessionAuth falls through gracefully when no cookie
	// is present (handlers see currentUser(r)==nil and redirect to
	// /login). RequireAuth is intentionally NOT used — /oauth/authorize
	// must be reachable anonymously to trigger the login redirect.
	//
	// RateLimit gates /oauth/register specifically (the DCR endpoint
	// is open by RFC 7591 design,
	// but unlimited writes to oauth_clients are an obvious DoS
	// surface). The middleware short-circuits other /oauth/* paths
	// because they're either session-bound or PKCE-bound; explicit
	// per-endpoint limits arrive with TASK-959.
	//
	// Mounted on every install; requireOAuthAvailable gates each request
	// before SessionAuth or RateLimit runs (PLAN-2310 DR-5).
	r.Group(func(r chi.Router) {
		r.Use(s.requireOAuthRoutesAvailable)
		// PLAN-2310 DR-6: off cloud, refuse an unconfigured Host (421)
		// before SessionAuth or RateLimit run.
		r.Use(s.requireConfiguredHost)
		r.Use(s.SessionAuth)
		r.Use(s.RateLimit)
		s.registerOAuthRoutes(r)
	})

	// Prometheus scrape endpoint — exempt from the standard auth/CSRF stack
	// (Prometheus can't present a session cookie or pass a CSRF header), but
	// gated by a dedicated static bearer token. Without the gate, any
	// unauthenticated caller on the network can read workspace counts, API
	// usage patterns, and — via label enumeration — user/workspace IDs.
	//
	// The gate runs in three layers:
	//   1. No PAD_METRICS_TOKEN → endpoint is open ONLY to loopback. Safe
	//      default for self-hosters running Prometheus on the same box.
	//   2. PAD_METRICS_TOKEN set → "Authorization: Bearer <token>" required.
	//      Compared in constant time; empty/missing header → 401.
	//   3. In either case the SecurityHeaders / rate-limit / logging chain
	//      already wraps this group from the outer r.Use() calls above.
	if s.metrics != nil {
		r.Group(func(r chi.Router) {
			r.Use(s.metricsAuth)
			r.Handle("/metrics", promhttp.HandlerFor(s.metrics.Registry, promhttp.HandlerOpts{}))
		})
	}

	// App install-code redeem (SPEC-6 U8b, TASK-3397). Mounted alone,
	// outside every auth middleware and with no workspace in the path: the
	// install code IS the credential. The handler applies its own body cap
	// and its own limiters (AppRedeemAddr, AppRedeemInstall), and answers
	// every refusal with one indistinguishable 400.
	r.Post("/api/app/v1/install/redeem", s.handleRedeemAppInstallCode)

	// Identity proofs precede credentials and bypass the auth and CORS stack.
	r.Get("/api/v1/server/identity", s.handleServerIdentity)

	// Exposed-key revocation (TASK-3868): the posted pad_ key is the only
	// authority, so the route bypasses CORS and every auth middleware and
	// reads no credential of the caller's. The handler caps its own body
	// and charges its own limiters (CredentialRevokeAddr, CredentialRevokeKeys).
	r.Post("/api/v1/credentials/revoke", s.handleCredentialRevoke)
	// GitHub authenticates the raw body with a signature, independently of Pad credentials.
	r.Post(githubScanPath, s.handleGitHubSecretScanning)

	// Public feed URLs authenticate with their path credential alone.
	r.Group(func(r chi.Router) {
		r.Use(calendarFeedRecoverer)
		r.Use(s.RateLimit)
		r.Get("/api/v1/feeds/ics/{token}", s.handleICSFeed)
	})

	// All other routes — full middleware stack
	r.Group(func(r chi.Router) {
		r.Use(corsMW)
		r.Use(s.requireActivateWebSession)
		r.Use(s.TokenAuth)
		r.Use(s.SessionAuth)
		r.Use(s.RateLimit)
		r.Use(s.CSRFProtect)
		// TASK-4930: an unclaimed account (an agent's own signup) may
		// write content in its workspace and nothing else. Keyed on the
		// user, so the pinned token and synthesized MCP requests pass the
		// same check, and it runs in every mode. Before RequireAuth, whose
		// pinned-token refusal would otherwise answer first.
		r.Use(s.RequireClaimedAccount)
		r.Use(s.RequireAuth)
		// PLAN-1933 DR-4: block content-mutating requests from an
		// authenticated cloud user whose email is unverified. Mounted
		// AFTER RequireAuth so currentUser is already resolved; a no-op
		// on self-host and for verified / unauthenticated callers. The
		// method gate here covers the /api/v1 surface (session + PAT);
		// the collab GET-upgrade, the OAuth-provider flow, and the MCP
		// write path are gated at their own out-of-band mounts.
		r.Use(s.RequireVerifiedEmail)
		r.Use(jsonContentType)

		// SSE endpoint (outside jsonContentType middleware — but inherits auth)
		r.Get("/api/v1/events", s.handleSSE)

		// User-scoped watch/nudge event stream (TASK-2533, DOC-2479).
		// Unlike /api/v1/events above, this is NOT workspace-scoped — a
		// caller's watches and addressed pushes can span
		// every workspace they belong to. Lives alongside the other SSE
		// endpoint for the same "outside jsonContentType, inherits auth"
		// reason.
		r.Get("/api/v1/events/stream", s.handleWatchEventsStream)

		// Live-session presence (PLAN-2558 S1) — the READ side of the
		// registry the stream above writes. Mounted here beside the
		// endpoint it reports on rather than in the /api/v1 Route block
		// below: the two are one feature, and a reader asking "what
		// fills this list?" should find the answer on the adjacent
		// line. Self-scoped; see handleListSessions on why there is
		// deliberately no admin view.
		r.Get("/api/v1/sessions", s.handleListSessions)
		r.Post("/api/v1/sessions/activity", s.handleSessionActivity)

		// WebSocket endpoint for Yjs-based collaborative editing on a
		// single item (PLAN-1248). Lives outside jsonContentType for
		// the same reason as SSE: the response is a WS upgrade, not
		// JSON. Inherits the auth middleware chain — handleCollab
		// then re-checks workspace access keyed on the item's
		// workspace ID (the URL only carries itemID).
		r.Get("/api/v1/collab/{itemID}", s.handleCollab)

		// API routes
		r.Route("/api/v1", func(r chi.Router) {
			r.Post("/activate/lookup", s.handleActivate)
			r.Post("/activate/claim", s.handleActivateClaim)
			r.Post("/agent-signup/claim-link", s.handleAgentSignupClaimLink)
			r.Post("/activate/approve", s.handleActivate)
			r.Post("/activate/deny", s.handleActivate)
			r.Get("/health", s.handleHealth)
			r.Get("/health/live", s.handleHealthLive)
			r.Get("/health/ready", s.handleHealthReady)
			r.Get("/plan-limits", s.handleGetPlanLimits) // Public: billing page reads plan limits
			// Agent signup (TASK-4930): public, and 404 unless switched on.
			r.Get("/agent-signup", s.handleAgentSignupInfo)
			r.Post("/agent-signup", s.handleAgentSignup)
			// Public: email opt-out (HMAC-signed). GET shows a button, POST opts out.
			r.Get("/unsubscribe", s.handleUnsubscribe)
			r.Post("/unsubscribe", s.handleUnsubscribe)

			// Server capabilities — public so the editor can fetch it
			// pre-login and gate per-format rotate / crop UI on the
			// processor's reach (TASK-878). The response is static for
			// the lifetime of the binary; clients can cache freely.
			r.Get("/server/capabilities", s.handleServerCapabilities)

			// Auth endpoints (exempt from auth middleware)
			r.Route("/auth", func(r chi.Router) {
				r.Get("/session", s.handleSessionCheck)
				r.Post("/bootstrap", s.handleBootstrap)
				r.Post("/register", s.handleRegister)
				r.Get("/check-username", s.handleCheckUsername)
				r.Post("/login", s.handleLogin)
				r.Post("/logout", s.handleLogout)
				r.Get("/me", s.handleGetCurrentUser)
				r.Patch("/me", s.handleUpdateCurrentUser)

				// Password reset
				r.Post("/forgot-password", s.handleForgotPassword)
				r.Post("/reset-password", s.handleResetPassword)
				// Localhost-only recovery escape hatch (self-host, non-cloud).
				r.Post("/local-reset", s.handleLocalReset)

				// Email verification (PLAN-1933 Wave 3b). Both are
				// enumeration-safe and rate-limited (middleware_ratelimit.go
				// reuses the PasswordReset bucket) and are already in
				// RequireVerifiedEmail's exempt list so an unverified user
				// can reach them to clear their own unverified state.
				r.Post("/verify-email", s.handleVerifyEmail)
				// BUG-3382: the mailbox owner claims a never-verified
				// account someone else registered with their address.
				r.Post("/verify-email/claim", s.handleClaimByVerification)
				r.Post("/resend-verification", s.handleResendVerification)

				// Two-factor authentication
				r.Post("/2fa/setup", s.handleTOTPSetup)
				r.Post("/2fa/verify", s.handleTOTPVerify)
				r.Post("/2fa/disable", s.handleTOTPDisable)
				r.Post("/2fa/disable-email", s.handleTOTPDisableEmail)
				r.Post("/2fa/login-verify", s.handleTOTPLoginVerify)
				r.Post("/2fa/passkey-options", s.handlePasskeyLoginOptions)

				// Passkeys, a second factor beside the code (TASK-5609)
				r.Get("/passkeys", s.handleListPasskeys)
				r.Post("/passkeys", s.handleAddPasskey)
				r.Post("/passkeys/options", s.handlePasskeyAddOptions)
				r.Post("/passkeys/verify-options", s.handlePasskeyVerifyOptions)
				r.Post("/passkeys/decline-offer", s.handleDeclinePasskeyOffer)
				r.Patch("/passkeys/{passkeyID}", s.handleRenamePasskey)
				r.Delete("/passkeys/{passkeyID}", s.handleDeletePasskey)

				// Account management (GDPR)
				r.Post("/delete-account", s.handleDeleteAccount)
				r.Get("/export", s.handleExportAccount)

				// Step-up verification for sensitive key edits (sudo mode)
				r.Get("/step-up", s.handleStepUpStatus)
				r.Post("/step-up/email", s.handleStepUpEmail)
				r.Post("/step-up/verify", s.handleStepUpVerify)

				// User-scoped API tokens
				r.Patch("/tokens/{tokenID}", s.handleUpdateUserToken)
				r.Get("/tokens", s.handleListUserTokens)
				r.Post("/tokens", s.handleCreateUserToken)
				r.Delete("/tokens/{tokenID}", s.handleDeleteUserToken)
				r.Post("/tokens/{tokenID}/rotate", s.handleRotateUserToken)

				// The app's WebView session on an http connection, minted from
				// its web session sent as a bearer (TASK-4454).
				r.Post("/webview-session", s.handleCreateWebViewSession)

				// Cloud: OAuth login/linking (called by pad-cloud sidecar, protected
				// by cloud secret). Cloud mode only (TASK-3351): a self-hosted
				// install that carries a secret must not create accounts or mint
				// sessions on a caller's word about an email.
				r.With(s.requireCloudMode).Post("/oauth-login", s.handleOAuthLogin)
				r.With(s.requireCloudMode).Post("/oauth-link", s.handleOAuthLink)
				r.With(s.requireCloudMode).Post("/oauth-unlink", s.handleOAuthUnlink)
				// TASK-4745: what login clients need to offer a pending
				// provider link (GET reads the browser cookie; POST reads the
				// JSON body for native clients).
				r.With(s.requireCloudMode).Get("/pending-link", s.handlePendingLink)
				r.With(s.requireCloudMode).Post("/pending-link", s.handlePendingLinkPost)

				// CLI browser-based auth flow
				r.Post("/cli/sessions", s.handleCreateCLIAuthSession)
				r.Get("/cli/sessions/{code}", s.handlePollCLIAuthSession)
				r.Post("/cli/sessions/{code}/approve", s.handleApproveCLIAuthSession)
				r.Post("/cli/sessions/{code}/deny", s.handleDenyCLIAuthSession)
			})

			// Effective provider: authenticated, any role, no workspace scope.
			r.Get("/server/decision-provider", s.handleGetDecisionProvider)

			// Admin endpoints (admin-only, handlers check role internally)
			r.Route("/admin", func(r chi.Router) {
				r.Use(s.refuseAPITokenForAdmin)
				r.Get("/settings", s.handleGetPlatformSettings)
				r.Patch("/settings", s.handleUpdatePlatformSettings)
				r.Get("/decision-provider", s.handleGetDecisionSettings)
				r.Put("/decision-provider", s.handleUpdateDecisionSettings)
				r.Get("/mcp", s.handleGetMCPSettings)
				r.Put("/mcp", s.handleUpdateMCPSettings)
				r.Get("/apps", s.handleGetAppsSettings)
				r.Put("/apps", s.handleUpdateAppsSettings)
				r.Get("/legal-notice", s.handleAdminGetLegalNotice)
				r.Put("/legal-notice", s.handleAdminPutLegalNotice)
				r.Delete("/legal-notice", s.handleAdminDeleteLegalNotice)
				r.Post("/test-email", s.handleTestEmail)

				// Cloud sidecar endpoints — only exist in cloud mode. requireCloudMode
				// returns 404 outside cloud mode so a self-hosted deployment doesn't
				// expose "Cloud mode not configured" to unauthenticated probes.
				r.Group(func(r chi.Router) {
					r.Use(s.requireCloudMode)
					r.Post("/plan", s.handleSetPlan)                                // Cloud: sidecar sets user plans; also accessible to admins
					r.Post("/stripe-customer-id", s.handleSetStripeCustomerID)      // Cloud: sidecar stores Stripe customer ID after checkout
					r.Get("/user-by-customer", s.handleGetUserByCustomerID)         // Cloud: sidecar looks up user by Stripe customer ID
					r.Get("/user-by-id", s.handleGetUserByID)                       // Cloud: sidecar reads a user's stored Stripe customer (TASK-3549)
					r.Get("/billing-users", s.handleListBillingUsers)               // Cloud: sidecar reconcile sweep pages billing users (TASK-3564)
					r.Post("/stripe-event-processed", s.handleStripeEventProcessed) // Cloud: sidecar webhook idempotency (TASK-696)
					r.Post("/stripe-event-unmark", s.handleStripeEventUnmark)       // Cloud: sidecar handler-failure rollback (TASK-736)
					r.Post("/stripe-event-complete", s.handleStripeEventComplete)   // Cloud: sidecar reports a claimed event handled (BUG-3561)
					r.Post("/payment-failed", s.handlePaymentFailed)                // Cloud: sidecar forwards invoice.payment_failed to trigger email (TASK-712)
					r.Post("/app-code-redeem", s.handleAppCodeRedeem)               // Cloud: sidecar single-use native-app sign-in code redemption

					// Admin Billing dashboard data (TASK-827 / PLAN-825). Proxies
					// pad-cloud's /admin/metrics/billing for Stripe-derived stats
					// (active subs, MRR, ARR, churn) and merges with local
					// users-table aggregates (customers_by_plan, new_signups_30d).
					// Always returns 200; degraded states (sidecar unreachable,
					// Stripe not configured) are surfaced as flags in the body.
					r.Get("/billing-stats", s.handleAdminBillingStats)
				})

				// User management
				r.Get("/users", s.handleAdminListUsers)
				// An installed app's bot is not in the admin user list, and
				// every per-user route answers it as an unknown user: its
				// lifecycle belongs to its install (TASK-3392).
				r.Route("/users/{userID}", func(r chi.Router) {
					r.Use(s.adminRefuseAppPrincipal)
					r.Get("/", s.handleAdminGetUser)
					r.Patch("/", s.handleAdminUpdateUser)
					r.Post("/reset-password", s.handleAdminResetPassword)
					r.Get("/workspaces", s.handleAdminGetUserWorkspaces)
					r.Get("/detail", s.handleAdminGetUserDetail)
					r.Get("/activity", s.handleAdminGetUserActivity)
					r.Get("/metrics", s.handleAdminGetUserMetrics)
					r.Post("/disable", s.handleAdminDisableUser)
					r.Post("/enable", s.handleAdminEnableUser)
					r.Post("/verify-email", s.handleAdminVerifyEmail)
				})

				// Invitations
				r.Get("/invitations", s.handleAdminListInvitations)
				r.Post("/invitations/{invID}/resend", s.handleAdminResendInvitation)
				r.Delete("/invitations/{invID}", s.handleAdminDeleteInvitation)

				// Plan limits
				r.Get("/limits", s.handleAdminGetLimits)
				r.Patch("/limits", s.handleAdminUpdateLimits)

				// Platform stats
				r.Get("/stats", s.handleAdminStats)
				r.Get("/analytics", s.handleAdminAnalytics)

				// MCP audit log — admin-only full-table view (TASK-960).
				// Powers /settings/admin/mcp-audit. Per-connection
				// drilldown that users see for their own connections
				// lives at /api/v1/connected-apps/{id}/audit (registered
				// outside the admin group so non-admin users can read
				// their own).
				r.Get("/mcp-audit", s.handleAdminMCPAudit)

				// Open support access grants across live workspaces (admin cookie session only).
				r.Get("/support-access", s.handleAdminListSupportAccess)
			})

			// Audit log (admin-only)
			r.Get("/audit-log", s.handleAuditLog)

			// MCP per-connection audit (TASK-960). Owner-only via the
			// store query (user_id is one of the WHERE clauses);
			// returns the requesting user's own MCP activity for one
			// connection. The handler runs inside the standard
			// /api/v1 auth-required group, so unauthenticated callers
			// 401 here just like every other API endpoint.
			r.Get("/connected-apps/{id}/audit", s.handleMCPConnectionAudit)

			// Connected-apps management (TASK-954). Lists every
			// active OAuth grant chain the user has authorized
			// (Claude Desktop, Cursor, …) and lets them revoke one.
			// Gated on oauthAvailable (PLAN-2310 DR-5): with no
			// OAuth there are no grants to manage. The audit route
			// above is deliberately outside the gate: it is history
			// of a connection the caller owns.
			// The list and the revoke also serve the grants people gave
			// installed apps, so they are open when either OAuth or apps
			// are (TASK-3399); with OAuth off they show and revoke app
			// grants only.
			r.Group(func(r chi.Router) {
				r.Use(s.requireOAuthOrAppsAvailable)
				r.Get("/connected-apps", s.handleListConnectedApps)
				r.Delete("/connected-apps/{id}", s.handleRevokeConnectedApp)
			})
			r.Group(func(r chi.Router) {
				r.Use(s.requireOAuthAvailable)
				// PLAN-1519 / TASK-1524 / IDEA-1517 §3: mutation
				// endpoints for the connections-page UI. Per-field
				// patches rather than a general PATCH for cleaner
				// error envelopes + audit shape.
				r.Patch("/connected-apps/{id}/name", s.handleRenameConnectedApp)
				r.Patch("/connected-apps/{id}/flags", s.handleUpdateConnectedAppFlags)
				r.Post("/connected-apps/{id}/limit-to-current", s.handleLimitConnectedAppToCurrent)
				r.Post("/connected-apps/{id}/workspaces", s.handleAddConnectedAppWorkspace)
				r.Delete("/connected-apps/{id}/workspaces/{slug}", s.handleRemoveConnectedAppWorkspace)
			})

			// Templates
			r.Get("/templates", s.handleListTemplates)

			// Convention Library
			r.Get("/convention-library", s.handleConventionLibrary)

			// Playbook Library
			r.Get("/playbook-library", s.handlePlaybookLibrary)

			// Single library entry by title (conventions first, then playbooks).
			// TASK-1561 / PLAN-1560.
			r.Get("/library/entry", s.handleLibraryEntry)

			// URL import — fetch a remote page and return markdown.
			// Side-effect-free; the client decides what to do with the
			// markdown. See PLAN-1467 / TASK-1472 / internal/urlimport.
			r.Post("/import/url", s.handleImportURL)

			// Invitations (outside workspace scope)
			r.Post("/invitations/{code}/accept", s.handleAcceptInvitation)
			r.Post("/invitations/{code}/decline", s.handleDeclineInvitation)

			// Non-consuming invitation preview (BUG-1934). Public/pre-auth
			// (exempted in isPublicAPIPath) so the logged-out /join page can
			// prefill the invited email read-only and pick register-vs-login
			// mode. Always HTTP 200 + rate limited (see middleware_ratelimit.go)
			// so it can't be used to enumerate invite codes.
			r.Get("/invitations/{code}/preview", s.handlePreviewInvitation)

			// OAuth client public-info (PLAN-943 TASK-1027 sub-PR E).
			// Read-only consent-screen support for OAuth clients
			// registered via /oauth/register. Auth-required (inherits
			// RequireAuth from the parent group); gated on
			// oauthAvailable (PLAN-2310 DR-5) so a deployment without
			// OAuth does not expose a hollow endpoint. Returns four non-sensitive
			// fields (client_id, client_name, logo_uri, redirect_uris)
			// — see handlers_oauth_clients.go for the full leak-surface
			// rationale.
			r.Group(func(r chi.Router) {
				r.Use(s.requireOAuthAvailable)
				r.Get("/oauth/clients/{id}/public-info", s.handleOAuthClientPublicInfo)
			})

			// Share link resolution (outside workspace scope, no auth required)
			r.Get("/s/{token}", s.handleResolveShareLink)
			// Share-link asset bytes (BUG-2389 2b / TASK-2637): rendered image
			// VARIANTS for attachments embedded in the shared content. Same
			// public/no-auth group; protected links gate on a short-lived
			// signed ref minted by handleResolveShareLink. Originals and
			// file downloads are out of scope by authorization.
			r.Get("/s/{token}/attachments/{attachmentID}", s.handleGetShareLinkAttachment)

			// Claim-code redemption (PLAN-1519 / TASK-1521 / IDEA-1517 §4).
			// POST /api/v1/oauth/claim with body {workspace, code} grants
			// the calling OAuth connection access to one workspace via a
			// stateless 6-digit HMAC code the user generated in the web
			// UI's "Connect project" modal. Auth: standard /api/v1 chain
			// (TokenAuth + RequireAuth); the handler itself short-circuits
			// the side effect when the caller isn't an OAuth grant (PAT /
			// CLI session). Gated on oauthAvailable (PLAN-2310 DR-5): a
			// claim grants an OAuth connection, so with no OAuth it is
			// 404, where it used to be 412 claim_disabled.
			r.With(s.requireOAuthAvailable).Post("/oauth/claim", s.handleOAuthClaim)

			r.Post("/me/calendar-feeds", s.handleCreateCalendarFeed)
			r.Get("/me/calendar-feeds", s.handleListCalendarFeeds)
			r.Delete("/me/calendar-feeds/{id}", s.handleDeleteCalendarFeed)
			r.Get("/me/workspace-groups", s.handleListWorkspaceGroups)
			r.Post("/me/workspace-groups", s.handleCreateWorkspaceGroup)
			r.Get("/me/workspace-groups/{id}", s.handleGetWorkspaceGroup)
			r.Patch("/me/workspace-groups/{id}", s.handleUpdateWorkspaceGroup)
			r.Delete("/me/workspace-groups/{id}", s.handleDeleteWorkspaceGroup)

			// The caller's open set of workspace tabs (PLAN-3002 U1 /
			// TASK-3256). User-scoped, outside the /{slug} access subrouter;
			// each handler checks the workspace against the caller's own
			// visible set. Web client only.
			r.Route("/me/workspace-tabs", func(r chi.Router) {
				r.Get("/", s.handleListWorkspaceTabs)
				r.Post("/", s.handleOpenWorkspaceTab)
				r.Put("/", s.handleReorderWorkspaceTabs)
				r.Delete("/{slug}", s.handleCloseWorkspaceTab)
				r.Patch("/{slug}", s.handleUpdateWorkspaceTab)
			})

			// The caller's recently viewed items (TASK-5110). Browser session
			// only, and under /me so that recording a view is not a workspace
			// write. Web client only.
			r.Get("/me/recent-items", s.handleListRecentItems)
			r.Post("/me/recent-items", s.handleRecordRecentItems)
			r.Delete("/me/recent-items", s.handleClearRecentItems)

			r.Get("/me/security-log", s.handleSecurityLog)

			// Operator-published privacy policy and terms notice. Browser session only. Web client only.
			r.Get("/me/legal-notice", s.handleGetLegalNotice)
			r.Post("/me/legal-notice/seen", s.handleMarkLegalNoticeSeen)

			// Pending invitations addressed to the caller's verified email,
			// and accepting one by id (PLAN-3002 U4b / TASK-3277). Web
			// client only.
			// One-time UI suggestions the caller dismissed (TASK-3452), and
			// the in-app tutorial catalog, Pad Cloud only (404 self-hosted;
			// the client links out to getpad.dev/learn). Web client only.
			// The cross-workspace needs-you inbox (TASK-3920): outside the
			// /{slug} subrouter, so the handler admits each workspace itself.
			r.Get("/me/needs", s.handleMeNeeds)
			r.Get("/me/agents", s.handleMeAgents)
			r.Get("/me/agenda", s.handleMeAgenda)
			r.Get("/me/completed", s.handleMeCompleted)
			// Push device registration (session-only) and the account's push
			// settings (TASK-3938).
			r.Put("/me/push-devices/{connection_id}", s.handlePutPushDevice)
			r.Delete("/me/push-devices/{connection_id}", s.handleDeletePushDevice)
			r.Get("/me/notification-settings", s.handleGetNotificationSettings)
			r.Put("/me/notification-settings", s.handlePutNotificationSettings)
			// What a push's id resolves to (TASK-3939 B2b).
			r.Get("/me/notifications/{id}", s.handleGetMyNotification)
			r.Get("/me/ui-dismissals", s.handleListUIDismissals)
			r.Put("/me/ui-dismissals/{key}", s.handleDismissUI)
			r.Get("/tutorials", s.handleListTutorials)
			r.Get("/tutorials/posters/{slug}", s.handleTutorialPoster)

			r.Get("/me/invitations", s.handleListMyInvitations)
			r.Post("/me/invitations/{id}/accept", s.handleAcceptMyInvitation)
			r.Post("/me/invitations/{id}/decline", s.handleDeclineMyInvitation)

			// TASK-4039: global, membership-only, no workspace check, not for apps.
			r.Get("/me/conversations", s.handleListChatConversations)
			r.Post("/me/conversations", s.handleEnsureChatConversation)
			r.Get("/me/conversations/{n}", s.handleGetChatConversation)
			r.Get("/me/conversations/{n}/messages", s.handleListChatMessages)
			r.Post("/me/conversations/{n}/messages", s.handleSendChatMessage)
			r.Delete("/me/conversations/{n}/messages/{seq}", s.handleDeleteChatMessage)
			r.Post("/me/conversations/{n}/read", s.handleMarkChatRead)
			r.Post("/me/conversations/{n}/delivered", s.handleMarkChatDelivered)
			r.Get("/me/chat/unread", s.handleChatUnread)

			// Workspaces
			r.Route("/workspaces", func(r chi.Router) {
				r.Get("/", s.handleListWorkspaces)
				r.Post("/", s.handleCreateWorkspace)
				r.Post("/import", s.handleImportWorkspace)
				r.Get("/import-status", s.handleImportStatus)
				r.Put("/reorder", s.handleReorderWorkspaces)

				// Soft-delete recovery (PLAN-1969 / TASK-1970). Both live
				// OUTSIDE the /{slug} RequireWorkspaceAccess subrouter
				// because that middleware resolves only LIVE workspaces
				// (deleted_at IS NULL) and would 404 a soft-deleted one
				// before the handler ran. The static "/deleted" segment is
				// registered before the /{slug} param route so chi matches
				// it exactly (static beats param); it lists the caller's own
				// deleted-but-restorable workspaces. "/{slug}/restore"
				// resolves the soft-deleted row itself and enforces
				// owner-only authz inside the handler.
				r.Get("/deleted", s.handleListDeletedWorkspaces)
				r.Post("/{slug}/restore", s.handleRestoreWorkspace)

				r.Route("/{slug}", func(r chi.Router) {
					r.Use(s.RequireWorkspaceAccess)

					r.Patch("/commitment-links/{linkID}", s.handleUpdateCommitmentLink)
					r.Delete("/commitment-links/{linkID}", s.handleDeleteCommitmentLink)
					r.Delete("/commitment-gates/{gateID}", s.handleDeleteCommitmentGate)
					r.Get("/", s.handleGetWorkspace)
					r.Patch("/", s.handleUpdateWorkspace)
					r.Patch("/slug", s.handleRenameWorkspace)
					r.Delete("/", s.handleDeleteWorkspace)
					r.Get("/export", s.handleExportWorkspace)
					// Import a single playbook/convention artifact (Markdown
					// + YAML frontmatter) into this workspace. Editor+ gate
					// is enforced inside the handler against the destination
					// collection.
					r.Post("/import-artifact", s.handleImportArtifact)
					// Activate a convention or playbook library entry: create
					// it server-side and record its built-in origin
					// (TASK-3462). Editor+ gate inside, as for import-artifact.
					r.Post("/library/activate", s.handleActivateLibraryEntry)
					// Every item made from a built-in, with its state, for
					// the library page (TASK-3462).
					r.Get("/builtins", s.handleListWorkspaceBuiltins)

					// Activity (workspace level)
					r.Get("/activity", s.handleListWorkspaceActivity)

					// Claim-code generation + smart suppression (PLAN-1519
					// / TASK-1525 / IDEA-1517 §4). Inherits
					// RequireWorkspaceAccess so any member can pull a code
					// for any workspace they belong to — membership IS
					// the consent. See handlers_claim_code.go. Gated
					// on oauthAvailable like the redemption route.
					r.With(s.requireOAuthAvailable).Get("/claim-code", s.handleWorkspaceClaimCode)

					// Documents (v1 — will be replaced by items in Phase 2)
					r.Route("/documents", func(r chi.Router) {
						r.Get("/", s.handleListDocuments)
						r.Post("/", s.handleCreateDocument)

						r.Route("/{docID}", func(r chi.Router) {
							r.Get("/", s.handleGetDocument)
							r.Patch("/", s.handleUpdateDocument)
							r.Delete("/", s.handleDeleteDocument)
							r.Post("/restore", s.handleRestoreDocument)

							// Versions
							r.Get("/versions", s.handleListVersions)
							r.Get("/versions/{versionID}", s.handleGetVersion)

							// Activity (document level)
							r.Get("/activity", s.handleListDocumentActivity)
						})
					})

					// Collections (v2)
					// Archived collections (TASK-2189): list and restore. A
					// sibling of /collections rather than inside it, because
					// /collections/{collSlug} resolves LIVE collections only
					// and a collection could itself be slugged "archived".
					r.Get("/archived-collections", s.handleListArchivedCollections)
					r.Post("/archived-collections/{collRef}/restore", s.handleRestoreCollection)

					r.Route("/collections", func(r chi.Router) {
						r.Get("/", s.handleListCollections)
						r.Post("/", s.handleCreateCollection)
						r.Route("/{collSlug}", func(r chi.Router) {
							r.Get("/", s.handleGetCollection)
							r.Patch("/", s.handleUpdateCollection)
							r.Delete("/", s.handleDeleteCollection)
							// What items hold per field and option, for a schema edit that
							// removes one (TASK-2188). Same gates as the PATCH above.
							r.Get("/field-usage", s.handleCollectionFieldUsage)
							// Items within collection
							r.Get("/items", s.handleListCollectionItems)
							r.Post("/items", s.handleCreateItem)
							// Pairs with /items-index — server-side checkbox
							// progress so the collection page can render
							// list/board/table progress badges without
							// fetching item content (TASK-1349).
							r.Get("/checkbox-progress", s.handleCollectionCheckboxProgress)
							// Child-item completion progress for any collection
							// (BUG-1509). Same visibility/guest-grant semantics
							// as /plans-progress but collection-generic.
							r.Get("/child-progress", s.handleCollectionChildrenProgress)
							// Collection grants
							r.Get("/grants", s.handleListCollectionGrants)
							r.Post("/grants", s.handleCreateCollectionGrant)
							r.Delete("/grants/{grantID}", s.handleDeleteCollectionGrant)
							r.Get("/share-links", s.handleListCollectionShareLinks)
							r.Post("/share-links", s.handleCreateCollectionShareLink)
							// The collection's items on a calendar, plus their schedules
							// (TASK-4239). Read access follows the item list.
							r.Get("/calendar", s.handleGetCalendar)
							// Saved views within collection
							r.Get("/views", s.handleListViews)
							r.Post("/views", s.handleCreateView)
							r.Route("/views/{viewID}", func(r chi.Router) {
								r.Patch("/", s.handleUpdateView)
								r.Delete("/", s.handleDeleteView)
							})
						})
					})

					// Plans progress
					r.Get("/plans-progress", s.handlePlansProgress)

					// Skinny-projection cross-collection items list for the
					// local-first read model bootstrap (PLAN-1343 / TASK-1344).
					// Lives at workspace level — sibling to /plans-progress
					// and /starred — so the path can't ever collide with an
					// item slug under /items/{itemSlug}.
					r.Get("/items-index", s.handleListItemsIndex)

					// Delta-fetch sibling of /items-index: returns rows
					// where seq > since, including tombstones, so a
					// local-first read-model client can resume without
					// re-downloading the whole index (PLAN-1343 / TASK-1354).
					r.Get("/items-changes", s.handleListItemsChanges)

					// User grants (all grants for a specific user in this workspace)
					r.Get("/users/{userID}/grants", s.handleListUserGrants)

					// Starred items
					r.Get("/starred", s.handleListStarredItems)

					// Distinct tags across the workspace (with item counts)
					r.Get("/tags", s.handleListTags)

					// Items (cross-collection, v2)
					r.Get("/items", s.handleListItems)
					// Bulk mutation (TASK-1668). Static segment must be
					// registered before the /items/{itemSlug} param route
					// so "bulk" isn't captured as an item slug.
					r.Post("/items/bulk", s.handleBulkItems)
					// All-or-nothing reorder (TASK-3517); before /items/{itemSlug} so
					// "sort-order" is never read as a slug.
					r.Put("/items/sort-order", s.handleItemsSortOrder)
					r.Route("/items/{itemSlug}", func(r chi.Router) {
						r.Get("/", s.handleGetItem)
						r.Patch("/", s.handleUpdateItem)
						// PLAN-3578: content-anchored patch writes.
						r.Post("/patch", s.handlePatchItem)
						r.Post("/redact", s.handleRedactItem)
						r.Delete("/", s.handleDeleteItem)
						r.Post("/restore", s.handleRestoreItem)
						r.Post("/move", s.handleMoveItem)
						// Built-in origin (TASK-3462): what Pad's current
						// text offers this item, and the opt-in update.
						r.Get("/builtin", s.handleGetItemBuiltin)
						r.Post("/builtin/update", s.handleBuiltinUpdate)
						// SPEC-6 U11 (TASK-3414): app item actions for the
						// item pane, and the link-out's context-code mint.
						r.Get("/app-actions", s.handleListItemAppActions)
						r.Post("/app-actions/{installID}/{actionKey}", s.handleMintItemAppAction)
						// Content-free flush-watermark stamp from a caught-up
						// tab (BUG-3124 unit B). Web-client only; no CLI/MCP.
						r.Post("/collab-watermark", s.handleStampCollabWatermark)
						// Edits a collab schema-version rebuild set aside
						// (BUG-3244): read them as raw updates, or discard
						// them. CLI: pad item set-aside. Not on MCP.
						r.Get("/collab-set-aside", s.handleListCollabSetAside)
						r.Delete("/collab-set-aside", s.handleDiscardCollabSetAside)
						// Cross-workspace copy PREFLIGHT (PLAN-2357 /
						// TASK-2364). Reports what a copy into another
						// workspace would carry, drop and need, and
						// leaves no trace a copy would have left — see
						// handlers_items_copy_preflight.go for the exact
						// scope of that guarantee. POST because the
						// request carries a body (destination + override
						// map), not because it mutates. The mutating
						// sibling lands at /copy in TASK-2365.
						r.Post("/copy/preflight", s.handleCopyItemPreflight)
						// Cross-workspace copy, the MUTATION (PLAN-2357 /
						// TASK-2365). Same request shape as the preflight
						// above; with archive_source it is the move. Post-
						// commit fanout is asymmetric — see
						// handlers_items_copy.go. Registered after the more
						// specific /copy/preflight, though chi's trie makes
						// the order immaterial.
						r.Post("/copy", s.handleCopyItem)
						// Export a single playbook/convention item as a
						// portable artifact (Markdown + YAML frontmatter).
						// Gated by per-item visibility, not the workspace-
						// export owner gate — a viewer who can see the item
						// may export it.
						r.Get("/export", s.handleExportItemArtifact)
						r.Get("/versions", s.handleListItemVersions)
						r.Get("/versions/{versionID}", s.handleGetItemVersion)
						r.Get("/versions/{versionID}/diff", s.handleGetItemVersionDiff)
						r.Post("/versions/{versionID}/restore", s.handleRestoreItemVersion)
						r.Get("/activity", s.handleListItemActivity)
						r.Get("/links", s.handleGetItemLinks)
						r.Post("/links", s.handleCreateItemLink)
						r.Get("/comments", s.handleListComments)
						r.Post("/comments", s.handleCreateComment)
						r.Patch("/comments/{commentID}", s.itemScopedComment(s.handleUpdateComment))
						r.Delete("/comments/{commentID}", s.itemScopedComment(s.handleDeleteComment))
						r.Get("/timeline", s.handleListItemTimeline)
						r.Get("/children", s.handleGetItemChildren)
						r.Get("/progress", s.handleGetItemProgress)
						r.Get("/backlinks", s.handleGetItemBacklinks)
						r.Get("/relation-backlinks", s.handleGetItemRelationBacklinks)
						r.Get("/tasks", s.handleGetItemChildren) // deprecated alias
						r.Get("/grants", s.handleListItemGrants)
						r.Post("/grants", s.handleCreateItemGrant)
						r.Delete("/grants/{grantID}", s.handleDeleteItemGrant)
						r.Get("/share-links", s.handleListItemShareLinks)
						r.Post("/share-links", s.handleCreateItemShareLink)
						// Stars
						r.Get("/star", s.handleGetItemStarStatus)
						r.Post("/star", s.handleStarItem)
						r.Delete("/star", s.handleUnstarItem)
						// Execution lease (#1221): atomic claim/checkout so
						// concurrent pollers can't both "start" an item.
						r.Post("/claim", s.handleClaimItem)
						r.Post("/release", s.handleReleaseItem)
						// Watches (TASK-2533): durable per-item subscriptions
						// for the padd event-stream / plugin-monitor nudge
						// pipeline. `pad watch <ref>` / `pad watch remove <ref>`.
						r.Post("/watch", s.handleCreateWatch)
						r.Delete("/watch", s.handleDeleteWatch)
						// Needs-you snooze (TASK-3918): the caller's own
						// dismiss/defer, so viewers and guests may too.
						r.Put("/needs/snooze", s.handleSnoozeNeedsItem)
						r.Delete("/needs/snooze", s.handleUnsnoozeNeedsItem)
						// Needs-you "not mine" (TASK-4643): per user, like
						// the snooze, and replacing it.
						r.Put("/needs/not-mine", s.handleNotMineNeedsItem)
						r.Delete("/needs/not-mine", s.handleUnNotMineNeedsItem)
						// Push (IDEA-2544 Phase 1): transient, self-addressed
						// human→harness dispatch over the SAME watch-events
						// bus/stream — no durable row, see handlePushToItem's
						// doc comment. `pad push <ref> -m "message"`.
						r.Post("/push", s.handlePushToItem)
						// Reminders (IDEA-2641 / GitHub #1010): the
						// fire-at-an-instant primitive. Arming lives under
						// the item because a reminder is meaningless without
						// one; the lifecycle verbs live at the workspace
						// level below, addressed by reminder id, because an
						// acknowledgement is about the reminder rather than
						// about the item it names.
						r.Get("/reminders", s.handleListItemReminders)
						r.Post("/reminders", s.handleCreateItemReminder)
						r.Post("/reminders/ack", s.handleAckItemReminder)
						// Item schedules (TASK-4102): the time trigger whose
						// outstanding occurrence is a managed reminder row.
						r.Get("/commitment/links", s.handleListCommitmentLinks)
						r.Post("/commitment/links", s.handleCreateCommitmentLink)
						r.Post("/commitment/move-preview", s.handlePreviewCommitmentMove)
						r.Post("/commitment/move", s.handleMoveCommitment)
						r.Get("/commitment/gates", s.handleGetCommitmentGates)
						r.Post("/commitment/gates", s.handleCreateCommitmentGate)
						r.Get("/commitment", s.handleGetItemCommitment)
						r.Post("/commitment", s.handleCreateItemCommitment)
						r.Patch("/commitment", s.handleUpdateItemCommitment)
						r.Delete("/commitment", s.handleDeleteItemCommitment)
						r.Post("/commitment/resolve", s.handleResolveItemCommitment)
						r.Post("/commitment/reopen", s.handleReopenItemCommitment)
						r.Post("/commitment/dismiss-ended", s.handleDismissEndedCommitment)
						r.Post("/commitment/renegotiate", s.handleRenegotiateItemCommitment)
						r.Put("/commitment/forecast", s.handlePutCommitmentForecast)
						r.Delete("/commitment/forecast", s.handleDeleteCommitmentForecast)
						r.Put("/commitment/children/{childRef}", s.handlePutMilestoneChild)
						r.Delete("/commitment/children/{childRef}", s.handleDeleteMilestoneChild)
						// Verifications (TASK-3617): per-criterion verdicts
						// on the item that carries the acceptance criteria,
						// judged against its present text at read time.
						r.Get("/verifications", s.handleListItemVerifications)
						r.Post("/verifications", s.handleCreateItemVerifications)
						// Typed decisions (TASK-3117): the item's latest
						// answer per question, each marked current or not.
						// Read-only; evaluation happens off the write path.
						r.Get("/decisions", s.handleListItemDecisions)
						r.Get("/context", s.handleGetItemContext)
					})

					// Links (v2)
					r.Delete("/links/{linkID}", s.handleDeleteItemLink)

					// Share links (workspace-scoped management)
					r.Delete("/share-links/{linkID}", s.handleDeleteShareLink)
					r.Get("/share-links/{linkID}/views", s.handleShareLinkViews)

					// Comments (v2)
					r.Route("/comments/{commentID}", func(r chi.Router) {
						r.Patch("/", s.handleUpdateComment)
						r.Delete("/", s.handleDeleteComment)
						r.Post("/replies", s.handleCreateReply)
						r.Post("/reactions", s.handleAddReaction)
						r.Delete("/reactions/{emoji}", s.handleRemoveReaction)
					})

					// Role Board (cross-collection role-based view)
					r.Get("/roles/board", s.handleRoleBoard)
					r.Put("/roles/board/reorder", s.handleRoleBoardReorder)
					r.Put("/roles/board/lane-order", s.handleRoleBoardLaneReorder)

					// Agent Roles
					r.Route("/agent-roles", func(r chi.Router) {
						r.Get("/", s.handleListAgentRoles)
						r.Post("/", s.handleCreateAgentRole)
						r.Route("/{roleID}", func(r chi.Router) {
							r.Get("/", s.handleGetAgentRole)
							r.Patch("/", s.handleUpdateAgentRole)
							r.Delete("/", s.handleDeleteAgentRole)
							r.Get("/queue", s.handleGetRoleQueue)
							r.Put("/park", s.handleSetRolePark)
							r.Delete("/park", s.handleClearRolePark)
						})
					})

					// Attachments
					//   POST   /attachments                          — upload (TASK-871)
					//   GET    /attachments                          — live metadata list
					//   GET    /deleted-attachments                  — restorable deleted metadata list
					//   GET    /attachments/{attachmentID}           — serve blob (TASK-872, supports ?variant=)
					//   HEAD   /attachments/{attachmentID}           — metadata only (TASK-877 file-chip enrichment)
					//   PATCH  /attachments/{attachmentID}           — rename an original (TASK-5342)
					//   POST   /attachments/{attachmentID}/transform — server-side rotate/crop (TASK-879/880)
					//   POST   /attachments/{attachmentID}/attach    — bind an unattached attachment to an item (TASK-2247)
					//   POST   /attachments/{attachmentID}/restore   — undo a delete within the restore window (TASK-4937)
					//
					// chi does not auto-route HEAD to the GET handler, so the
					// editor's HEAD probe for size + MIME has to be registered
					// explicitly. The handler short-circuits the streaming
					// path on HEAD; http.ServeContent already strips the body
					// on the seekable path.
					r.Post("/attachments", s.handleUploadAttachment)
					r.Get("/attachments", s.handleListWorkspaceAttachments)
					r.Get("/deleted-attachments", s.handleListDeletedAttachments)
					r.Get("/attachments/{attachmentID}", s.handleGetAttachment)
					r.Head("/attachments/{attachmentID}", s.handleGetAttachment)
					r.Post("/attachments/{attachmentID}/transform", s.handleTransformAttachment)
					r.Post("/attachments/{attachmentID}/attach", s.handleAttachAttachment)
					r.Delete("/attachments/{attachmentID}", s.handleDeleteWorkspaceAttachment)
					r.Patch("/attachments/{attachmentID}", s.handleRenameAttachment)
					r.Post("/attachments/{attachmentID}/restore", s.handleRestoreWorkspaceAttachment)

					// Storage usage summary for Settings → Storage and other
					// quota-aware UI surfaces (TASK-881). Cached behind a
					// short TTL — see handleGetWorkspaceStorageUsage.
					r.Get("/storage/usage", s.handleGetWorkspaceStorageUsage)

					// App install staging (SPEC-6 U8a, TASK-3397). Owner-only and
					// gated on appsAvailable inside each handler. The doors below
					// that grant an app access or credentials also refuse a
					// collection-restricted owner (requireAppsGrantOwner, BUG-3768).
					r.Route("/apps/install", func(r chi.Router) {
						r.Post("/preview", s.handleAppInstallPreview)
						r.Get("/pending/{pendingID}", s.handleGetAppInstallPending)
						r.Delete("/pending/{pendingID}", s.handleDeleteAppInstallPending)
						// U8b: provision the staged install the owner reviewed.
						r.Post("/pending/{pendingID}/confirm", s.handleConfirmAppInstall)
					})
					// U8b: a new install code for an active install, the
					// recovery when the app lost its redeem response.
					r.Post("/apps/{installID}/install-code", s.handleIssueAppInstallCode)
					// U9a: the workspace's installs, for the owner's Apps page.
					r.Get("/apps", s.handleListAppInstalls)
					// U10a: the install's state and its webhook's status.
					r.Get("/apps/{installID}", s.handleGetAppInstall)
					// U8c: two-phase disable and rotate, re-enable, uninstall.
					r.Post("/apps/{installID}/disable", s.handleDisableAppInstall)
					r.Post("/apps/{installID}/enable", s.handleEnableAppInstall)
					r.Post("/apps/{installID}/rotate", s.handleRotateAppInstall)
					r.Post("/apps/{installID}/uninstall", s.handleUninstallAppInstall)
					// U8b2: upgrade an install.
					r.Post("/apps/{installID}/upgrade/preview", s.handleAppUpgradePreview)
					r.Post("/apps/{installID}/upgrade/confirm", s.handleAppUpgradeConfirm)

					// Webhooks
					r.Route("/webhooks", func(r chi.Router) {
						r.Get("/", s.handleListWebhooks)
						r.Post("/", s.handleCreateWebhook)
						r.Route("/{webhookID}", func(r chi.Router) {
							r.Delete("/", s.handleDeleteWebhook)
							r.Post("/test", s.handleTestWebhook)
						})
					})

					// API Tokens
					r.Route("/tokens", func(r chi.Router) {
						r.Get("/", s.handleListTokens)
						r.Post("/", s.handleCreateToken)
						r.Delete("/{tokenID}", s.handleDeleteToken)
					})

					// Members
					r.Route("/members", func(r chi.Router) {
						r.Get("/", s.handleListMembers)
						r.Post("/invite", s.handleInviteMember)
						r.Delete("/invitations/{invID}", s.handleCancelInvitation)
						r.Delete("/{userID}", s.handleRemoveMember)
						r.Patch("/{userID}", s.handleUpdateMemberRole)
						r.Get("/{userID}/collection-access", s.handleGetMemberCollectionAccess)
						r.Put("/{userID}/collection-access", s.handleSetMemberCollectionAccess)
					})

					// Me — current user's effective workspace context (role,
					// collection access, grants). Open to any principal admitted
					// by RequireWorkspaceAccess (members + guests).
					r.Get("/me", s.handleGetMe)

					// Dashboard (v2)
					// Compatibility lifecycle aliases address the commitment alarm
					// by its stable reminder ID. Permission belongs to the item.
					r.Patch("/reminders/{reminderID}", s.handleRearmReminder)
					r.Post("/reminders/{reminderID}/ack", s.handleAckReminder)
					r.Delete("/reminders/{reminderID}", s.handleDeleteReminder)
					r.Get("/dashboard", s.handleGetDashboard)
					r.Get("/agent-activity", s.handleGetAgentActivity)
					r.Get("/agenda", s.handleGetAgenda) // TASK-4104: schedules + dated items in a window

					// Workspace graph — {nodes, edges} for the 3D
					// graph view (PLAN-1730 / TASK-1731). Active
					// items by default; ?include_terminal=true for
					// the full history.
					r.Get("/graph", s.handleGetWorkspaceGraph)

					// Project report — windowed throughput/flow/status
					// stats (PLAN-1628 / TASK-1630).
					r.Get("/report", s.handleGetReport)
					// Per-user Insights layout prefs (PLAN-1628 / TASK-1634).
					r.Get("/report/layout", s.handleGetReportLayout)
					r.Put("/report/layout", s.handleSaveReportLayout)

					// Per-user "catch me up" digest and its cursor
					// (TASK-3615). The GET never writes; only PUT
					// /me/seen creates or moves the cursor.
					r.Get("/catch-up", s.handleGetCatchUp)
					r.Put("/me/seen", s.handleMarkCaughtUp)

					// Project intelligence reads — next/standup/changelog
					// (PLAN-1888 / TASK-1894). How the CLI relates to
					// each is in handlers_project_intel.go's doc comments.
					// The MCP HTTP transport's dispatchProjectNext/Standup/
					// Changelog (internal/mcp/dispatch_http_project.go)
					// proxy directly to these three handlers (TASK-1916),
					// so they need no separate sync-keeping.
					r.Get("/next", s.handleGetProjectNext)
					r.Get("/standup", s.handleGetProjectStandup)
					r.Get("/changelog", s.handleGetProjectChangelog)

					// Agent bootstrap (PLAN-1377 / TASK-1379) — single
					// round-trip that returns workspace + user +
					// collections + always-on conventions + roles +
					// playbook metadata + dashboard + recent activity.
					// Replaces the four /pad context-loading calls the
					// skill used to make. Same shape via the MCP
					// surfaces in TASK-1380.
					r.Get("/agent/bootstrap", s.handleGetBootstrap)

					// Playbook surface (PLAN-1377 / TASK-1382) — list /
					// show / run for first-class invokable procedures.
					// run is side-effect-free: it parses args per the
					// playbook's declared spec and returns the body +
					// bound args. The agent (skill or MCP-driven)
					// executes the body; the server does not.
					r.Get("/playbooks", s.handleListPlaybooks)
					r.Post("/playbooks/match", s.handleMatchPlaybook)
					r.Get("/playbooks/{ref}", s.handleShowPlaybook)
					r.Post("/playbooks/{ref}/run", s.handleRunPlaybook)

					// Incremental sync — returns items changed since a timestamp
					r.Get("/changes", s.handleGetChanges)

					// Support access grant management (workspace owner, browser cookie session only)
					r.Get("/support-access", s.handleGetSupportAccess)
					r.Post("/support-access", s.handleCreateSupportAccess)
					r.Delete("/support-access", s.handleDeleteSupportAccess)
				})
			})

			// Search
			r.Get("/search", s.handleSearch)

			// My watches (TASK-2533), cross-workspace — mirrors
			// /auth/tokens' shape for a user-scoped-not-workspace-scoped
			// resource. `pad watch list`. Create/delete are per-item and
			// live under /workspaces/{ws}/items/{itemSlug}/watch instead
			// (they need the item's workspace context to resolve the
			// ref/slug the CLI's positional arg names).
			r.Get("/watches", s.handleListWatches)

			// MCP tool-surface descriptor (PLAN-1888 / TASK-1891). Serves
			// the catalog JSON (the nine env.Catalog tools + per-action
			// read_only flags) for the browser-side WebMCP layer to build
			// tool descriptors. Inside the authed group so it inherits
			// TokenAuth/SessionAuth/CSRFProtect/RequireAuth — same-origin
			// session/token only, NOT the bearer-gated /mcp infra path.
			// The handler nil-checks toolSurfaceJSON: 404 when the
			// serializer hasn't been injected (mirrors the SetMCPTransport
			// gating). Exposes only catalog descriptors — no route table,
			// handler internals, or other server state.
			r.Get("/mcp/tool-surface", s.handleMCPToolSurface)
		})

		// Cross-workspace wiki-link resolver (IDEA-1492). Resolves
		// `[[workspace::REF]]` links emitted by the markdown renderer to
		// the canonical item URL via a 302 redirect. Lives outside /api/v1
		// because rendered HTML hrefs target user-facing paths, not API
		// endpoints. Registered at the outer group level so chi matches
		// these URLs ahead of the catch-all SPA handler. ACL check matches
		// existing workspace-access semantics — 404 (not 403) on no-access
		// so we don't leak whether a workspace exists.
		//
		// URL shape: `/-/r/{workspace}/{ref}` — the leading `-/r/` prefix
		// is structurally impossible to collide with any user-namespace
		// URL because username slugs require a leading letter (slugify
		// rule), so no existing or future page route under
		// /{username}/... can shadow this resolver, and no collection
		// slug under /{u}/{ws}/{coll}/... can intercept it
		// (slug grammar also requires letter-led). This replaces the
		// earlier `/{username}/{workspace}/ref/{ref}` shape that risked
		// collision with collection slugs named "ref" on pre-existing
		// data (picked Option B over a migration
		// because the feature is unshipped, the new shape is more
		// defensive, and the only cost is a frontend emit-shape change).
		r.Get("/-/r/{workspace}/{ref}", s.handleResolveCrossWorkspaceRef)
	}) // end r.Group (full middleware stack)

	s.router = r
}

// SetWebUI sets the embedded web UI filesystem for serving the SPA.
func (s *Server) SetWebUI(fsys fs.FS) {
	s.webFS = fsys
	s.webIdentity = identifyWebBuild(fsys)
	s.ensureRouter()
	s.router.Handle("/*", s.spaHandler())
}

func (s *Server) publicBaseURL(r *http.Request) string {
	if s.baseURL != "" {
		return strings.TrimRight(s.baseURL, "/")
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// embedFrameSrc lists the hosts allowed in the page CSP frame-src directive.
// These must match IFRAME_HOST_ALLOWLIST in web/src/lib/utils/markdown.ts;
// frames mount only after the viewer presses play (the HTML block embed facade
// and the tutorial player).
const embedFrameSrc = "frame-src https://www.youtube-nocookie.com https://youtube-nocookie.com https://www.youtube.com https://youtube.com https://player.vimeo.com https://www.loom.com https://loom.com https://codesandbox.io;"

func (s *Server) spaHandler() http.Handler {
	fileServer := http.FileServer(http.FS(s.webFS))
	indexHTML, err := fs.ReadFile(s.webFS, "index.html")
	if err != nil {
		// Embedded web UI is missing — fail fast instead of silently
		// serving blank HTML to every request. This indicates a broken
		// build, so the server should refuse to start.
		panic(fmt.Sprintf("spaHandler: failed to read embedded index.html: %v", err))
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if strings.HasPrefix(path, "/api/") {
			http.NotFound(w, r)
			return
		}

		cleanPath := strings.TrimPrefix(path, "/")
		if cleanPath != "" {
			if _, err := fs.Stat(s.webFS, cleanPath); err == nil {
				if strings.Contains(path, "/immutable/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				} else {
					w.Header().Set("Cache-Control", "no-cache")
				}
				fileServer.ServeHTTP(w, r)
				return
			}
		}

		// Generate per-request nonce for inline script CSP
		nonce := generateCSPNonce()

		// Inject nonce into inline <script> tags (SvelteKit bootstrap)
		html := bytes.Replace(indexHTML, []byte("<script>"), []byte(fmt.Sprintf(`<script nonce="%s">`, nonce)), -1)
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			if path, ok := itemShapedPath(r); ok {
				html = injectSpaAppBanner(html, s.publicBaseURL(r)+path)
			}
		}

		// Set nonce-based CSP (overrides the strict default from SecurityHeaders).
		// - 'nonce-<N>' authorizes the SvelteKit bootstrap <script> we inject below.
		// - 'strict-dynamic' lets that trusted script dynamically import() the
		//   SvelteKit runtime chunks without listing every build-hashed path. In
		//   browsers that honor CSP L3, 'strict-dynamic' supersedes the 'self'
		//   host-list, so an XSS gap that injects <script src="//evil.com"> is
		//   rejected even though 'self' is present. 'self' stays as a fallback
		//   for older browsers that don't implement strict-dynamic.
		// - script-src-attr 'none' blocks inline event handlers regardless of the
		//   script-src nonce — per CSP spec, event attributes bypass script-src.
		// - form-action 'self': default-src does not cover form submission, so a
		//   form that reached rendered content could post to any origin (BUG-3669).
		//   Every SPA form submits via fetch, and the OAuth consent page sets its
		//   own policy.
		// - frame-src: allowed third-party embed hosts (matching
		//   IFRAME_HOST_ALLOWLIST in web/src/lib/utils/markdown.ts), sent in
		//   both self-hosted and Pad Cloud modes. Frames mount only after the
		//   viewer presses play (the HTML block embed facade and the tutorial
		//   player).
		w.Header().Set("Content-Security-Policy", fmt.Sprintf(
			"default-src 'self'; script-src 'self' 'nonce-%s' 'strict-dynamic'; script-src-attr 'none'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; form-action 'self'; %s frame-ancestors 'none'",
			nonce, embedFrameSrc))

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		w.WriteHeader(http.StatusOK)
		w.Write(html)
	})
}

// ensureRouter lazily initializes the router on first use, so all Set*
// configuration is applied before the middleware chain is built.
func (s *Server) ensureRouter() {
	s.routerOnce.Do(func() {
		s.setupRouter()
	})
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.ensureRouter()
	s.router.ServeHTTP(w, r)
}

// httpIdleTimeout caps the keep-alive idle window on every HTTP
// connection. Tracked here (not in handlers_events.go) because it
// applies to ALL connections, not just SSE — but it has a hard
// invariant relationship with sseKeepaliveInterval: an idle SSE
// stream is kept alive by periodic comment writes, and those must
// land more frequently than IdleTimeout or the connection will be
// closed mid-stream by the http.Server. The guard in
// handlers_events.go's init() enforces 3 × sseKeepaliveInterval <
// httpIdleTimeout so we tolerate one or two missed/dropped writes
// (network blip, scheduler hiccup) before tripping the deadline.
const httpIdleTimeout = 120 * time.Second

// ListenAndServe binds addr and serves until the server is shut down.
//
// It is Listen followed by Serve; callers that need to act BETWEEN the bind and
// the first request — recording a PID file, say, which must name the process
// that actually owns the port (BUG-2965) — should call the two halves instead.
func (s *Server) ListenAndServe(addr string) error {
	ln, err := s.Listen(addr)
	if err != nil {
		return err
	}
	return s.Serve(ln)
}

// Listen builds the HTTP server and binds addr, returning the listener without
// accepting on it yet. A failure here is the "address already in use" case, and
// separating it from Serve is what lets a caller distinguish "we own this port"
// from "we are about to try".
func (s *Server) Listen(addr string) (net.Listener, error) {
	s.Prepare(addr)
	return net.Listen("tcp", addr)
}

// Prepare builds the HTTP server for addr without binding it, for a caller
// that bound the listener itself. `pad server start` binds before it opens the
// database (TASK-3620), long before the Server exists, and hands that listener
// to Serve.
func (s *Server) Prepare(addr string) {
	s.ensureRouter()

	// ReadTimeout bounds reading the WHOLE request, headers and body, from its
	// start. The workspace import route replaces it with a per-Read deadline
	// once the caller is authorised to mint (withImportReadDeadline, BUG-3184),
	// because it reads its body while it writes and so spends server time
	// between reads.
	s.httpServer = newHTTPServer(addr, s.router)
}

// newHTTPServer builds the HTTP server Prepare serves, without listening, so a
// test can read the timeouts the request path actually runs under (TASK-4278:
// the account-deletion budget must stay below WriteTimeout).
func newHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadTimeout:       15 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       httpIdleTimeout,
		// Cap total header bytes (default 1 MB) to 64 KB — well above any
		// legitimate request (cookies, auth, content-type, a few CSRF/CORS
		// headers) and tight enough to cheaply reject header-flood DoS.
		MaxHeaderBytes: 64 * 1024,
		// WriteTimeout left at 0: the event streams are long-lived. Every
		// other response is bounded per write by boundResponseWrites
		// (BUG-3821); a context deadline cannot unblock a socket write.
	}
}

// Serve accepts connections on ln until the server is shut down. Pair it with
// Listen, or with Prepare for a listener bound elsewhere; ListenAndServe is
// Listen and Serve together.
func (s *Server) Serve(ln net.Listener) error {
	slog.Info("Pad server listening", "addr", ln.Addr().String())
	return s.httpServer.Serve(ln)
}

// Shutdown gracefully drains in-flight requests and stops the HTTP server.
// The provided context controls how long to wait for active connections.
func (s *Server) Shutdown(ctx context.Context) error {
	if s.httpServer == nil {
		return nil
	}
	return s.httpServer.Shutdown(ctx)
}

// Handler returns the configured HTTP handler (router).
// Useful for testing with httptest.NewServer.
func (s *Server) Handler() http.Handler {
	s.ensureRouter()
	return s.router
}

// --- helpers ---

func jsonContentType(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.URL.Path) >= 7 && r.URL.Path[:7] == "/api/v1" {
			w.Header().Set("Content-Type", "application/json")
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Error("failed to encode JSON response", "error", err)
	}
}

// Messages of the retryable "database busy" answer (TASK-4278). A write whose
// transaction definitely rolled back (store.IsDBBusy: the server said so) says
// nothing was saved. A write interrupted on the client side (a deadline or a
// dead connection, store.IsDBOutcomeUnknown) can have been cut off during or
// after COMMIT, so it must NOT claim that.
const (
	busyWriteMessage        = "The server is busy; nothing was saved. Please try again."
	busyUnknownWriteMessage = "The server was busy and may not have finished this request. Check before trying again."
	busyReadMessage         = "The server is busy. Please try again."
)

// writeBusy answers a request the database was too busy for (a statement,
// lock or idle timeout, a deadlock: store.IsDBBusy; or a client-side
// interruption: store.IsDBOutcomeUnknown): 503 with Retry-After (except
// for an outcome-unknown write) and the
// retryable code database_busy. write picks the wording: a write whose
// rollback is certain also says nothing was saved; one whose outcome is
// unknown says it may not have finished. Both classes carry the same code.
func writeBusy(w http.ResponseWriter, err error, write bool) {
	switch {
	case !write:
		writeBusyMessage(w, busyReadMessage)
	case store.IsDBOutcomeUnknown(err):
		writeBusyOutcomeUnknown(w, busyUnknownWriteMessage)
	default:
		writeBusyMessage(w, busyWriteMessage)
	}
}

// writeBusyMessage is writeBusy with a caller-chosen message, for the one
// path whose truth differs (account deletion after Stripe was cancelled).
func writeBusyMessage(w http.ResponseWriter, message string) {
	w.Header().Set("Retry-After", "2")
	writeError(w, http.StatusServiceUnavailable, "database_busy", message)
}

// writeBusyOutcomeUnknown is the 503 for a WRITE that may have committed. Its
// text says to check before trying again, so it carries no Retry-After: that
// header invites an automatic retry the body tells the caller not to make.
// (The web client retries only GETs and the CLI only keyed writes, and both
// read a missing header as "no wait hint".)
func writeBusyOutcomeUnknown(w http.ResponseWriter, message string) {
	writeError(w, http.StatusServiceUnavailable, "database_busy", message)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]interface{}{
		"error": map[string]string{
			"code":    code,
			"message": message,
		},
	})
}

// Values of details.reason on a 403, naming which gate refused (BUG-3864).
// Code and message are unchanged, so the web app and CLI read what they always
// did; MCP reads the reason to tell a caller what to fix, which used to be
// "Insufficient role" whatever the cause. A 403 with no reason is any other
// refusal, and its message is the only account of it.
const (
	forbiddenReasonRole                   = "role"
	forbiddenReasonTokenScope             = "token_scope"
	forbiddenReasonNoAccess               = "no_access"
	forbiddenReasonWorkspaceNotAuthorized = "workspace_not_authorized"
	forbiddenReasonTokenWorkspacePinned   = "token_workspace_pinned"
)

// roleGateReason is the reason for a refusal by a workspace-role gate. A
// guest holds grants, not a role, and a caller with no workspace role at all
// (a platform admin who is not a member) has none to change: no role change
// admits either.
func roleGateReason(r *http.Request) string {
	if role := workspaceRole(r); role == "guest" || role == "" {
		return forbiddenReasonNoAccess
	}
	return forbiddenReasonRole
}

func writeForbidden(w http.ResponseWriter, code, message, reason string) {
	writeError2(w, http.StatusForbidden, code, message, map[string]interface{}{"reason": reason})
}

// workspaceNotFoundDetails marks a 404 as the WORKSPACE failing to resolve
// for this caller (a non-member, or a deleted workspace), as opposed to a
// sub-resource inside a workspace the caller can read (BUG-3069). The two
// used to be byte-identical, so a client had to infer which from the request
// path, and they demand opposite reactions: the first means stop asking about
// this workspace, the second means one item is gone.
//
// Status, code and message are unchanged, so every existing consumer of
// `not_found` sees what it always saw, and the existence-oracle posture is
// untouched: the caller learns only that the thing refused was the workspace,
// which it already knew it asked about. Every workspace-resolution refusal
// goes through writeWorkspaceNotFound so the marker cannot drift per site.
func workspaceNotFoundDetails() map[string]interface{} {
	return map[string]interface{}{"scope": "workspace"}
}

// writeWorkspaceNotFound writes the workspace-resolution 404 (BUG-3069).
// The message is passed through because two doors have long said
// "Workspace not found." with a period, and the text is not changing.
func writeWorkspaceNotFound(w http.ResponseWriter, message string) {
	writeError2(w, http.StatusNotFound, "not_found", message, workspaceNotFoundDetails())
}

// writeInternalError logs the real error server-side and sends a generic
// message to the client. This prevents leaking SQL errors, file paths,
// and other internal details.
func writeInternalError(w http.ResponseWriter, err error) {
	// A database that was too busy (statement, lock or idle timeout, deadlock,
	// context deadline) is retryable and rolled back: answer it as such, never
	// as a 500 (TASK-4278). First, so no later arm can claim it. This funnel
	// has no request, so it cannot tell a write from a read and uses the
	// neutral wording.
	if store.IsDBRetryable(err) {
		slog.Warn("database busy", "error", err)
		writeBusy(w, err, false)
		return
	}
	// The store's NUL refusal is a DECISION, not a fault, and it is mapped
	// here rather than at each handler for the same reason Layer A lives at
	// the driver: this is the one funnel every 500 already passes through, so
	// mapping it once covers every handler that exists and every one that will
	// (DOC-2823 S1). Enumerating error blocks is what the item-title unit had
	// to do three times in one function before a structural test caught the
	// third.
	//
	// 400, matching what the HTTP gate answers for the SAME value refused at
	// the door. Two statuses for one rule would be the layers disagreeing
	// again, in the response this time instead of in the predicate.
	//
	// The honest residual: a value can reach the store from something the
	// SERVER composed rather than the caller supplied — that is BUG-2814's
	// re-emit population — and for those a 400 tells the caller their request
	// was bad when it was our stored data. It is still the better answer than
	// 500, because the request is understood and will be refused identically
	// on retry, and the log line below keeps the detail. If the re-emit case
	// ever needs its own status, it needs its own error type first.
	if reason, ok := nulRefusalReason(err); ok {
		slog.Warn("write refused: invalid text parameter", "error", err)
		writeError(w, http.StatusBadRequest, "bad_request", reason)
		return
	}
	// The outbox row cap is likewise a decision, not a fault, and is mapped in
	// the same funnel for the same reason (BUG-2827). 413 with a *_too_large
	// code follows the house precedent set by rename_cascade_too_large rather
	// than inventing a second spelling for "this operation produces more than
	// the server will process in one go".
	//
	// The literal reading of 413 is that the REQUEST entity is too large, and
	// here the request is small while the event it derives is not. Taken
	// alone that argues for 422. It loses to consistency: an operator watching
	// for cascade refusals should not have to know which of two size bounds
	// fired to know which status to grep for, and the message says plainly
	// what was actually too big.
	//
	// Composed from the TYPED fields, never by splicing err.Error(), so no
	// wrapper the call path added is published to the caller.
	var oversized *store.OversizedOutboxPayloadError
	if errors.As(err, &oversized) {
		slog.Warn("write refused: outbox payload over the size limit",
			"event_type", oversized.EventType, "bytes", oversized.Bytes, "limit", oversized.Limit)
		// The message names WHAT was measured, because the store refuses on two
		// different measurements — the member content before marshalling, and
		// the row as stored — and a caller told only "%d bytes" for both
		// cannot reconcile two different numbers for one mutation.
		writeError(w, http.StatusRequestEntityTooLarge, "event_payload_too_large",
			fmt.Sprintf("This change would record a %s event larger than the server will store in one "+
				"row: %s is %d bytes, and the limit is %d. Split the change into smaller ones and try again.",
				oversized.EventType, oversized.Measured, oversized.Bytes, oversized.Limit))
		return
	}
	slog.Error("internal server error", "error", err)
	writeError(w, http.StatusInternalServerError, "internal_error", "An internal error occurred")
}

// writeStoreErrorR answers a failed store call with the status, code and
// message the caller chose, unless the database was merely busy (see
// store.IsDBBusy), which is a retryable 503 database_busy instead. The real
// error is logged, and err.Error() is NEVER sent: store errors carry SQL text
// and SQLSTATEs. A busy answer to a write says nothing was saved when the
// server rolled it back (store.IsDBBusy); one cut off client-side (a deadline,
// a dead connection) says it may not have finished; one to a read says neither.
// A request whose context is already cancelled (the client left) gets a
// header-only 503 and no error log: there is nobody to tell. Where no request is in scope, writeInternalError is the
// neutral-wording funnel.
func writeStoreErrorR(w http.ResponseWriter, r *http.Request, err error, status int, code, message string) {
	writeStoreErrorBusyAs(w, r, err, status, code, message, "")
}

// writeStoreErrorBusyAs is writeStoreErrorR for the paths where the default
// busy wording would be untrue: a step that runs AFTER the main write
// committed (credentials changed, then the session refresh was busy) cannot
// say "nothing was saved". busyMessage replaces the wording; the status, code
// and Retry-After are unchanged.
func writeStoreErrorBusyAs(w http.ResponseWriter, r *http.Request, err error, status int, code, message, busyMessage string) {
	if errors.Is(r.Context().Err(), context.Canceled) {
		// The client is gone, so the body is moot, but the status is still
		// recorded by logs and middleware: a header-only 503, never an
		// implicit 200 (a store call that failed is not a success).
		slog.Debug("request canceled; store call abandoned", "error", err, "code", code)
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if store.IsDBRetryable(err) {
		slog.Warn("database busy", "error", err, "code", code, "method", r.Method)
		if busyMessage != "" {
			writeBusyMessage(w, busyMessage)
			return
		}
		writeBusy(w, err, isWriteMethod(r.Method))
		return
	}
	slog.Error(message, "error", err, "code", code)
	writeError(w, status, code, message)
}

// importPartiallyRemappedCode is the 500 code of a bundle import whose
// attachment-reference remap stopped between chunks (TASK-4278). The workspace
// is kept and marked partial; the remedy is to delete it and import again.
const importPartiallyRemappedCode = "import_partially_remapped"

// writeStoreErrorNotRetryable answers a failed store call with a 500 and a
// caller-chosen code that must NEVER read as retryable: a busy cause is NOT
// mapped to 503 database_busy and no Retry-After is set, because the request
// already did part of its work and repeating it would duplicate that work (a
// retried import makes a second workspace). The real error is logged; its text
// is never sent, only message, which the caller wrote.
func writeStoreErrorNotRetryable(w http.ResponseWriter, err error, code, message string) {
	slog.Error("request failed after part of its work was kept; not retryable", "error", err, "code", code)
	writeError(w, http.StatusInternalServerError, code, message)
}

func isWriteMethod(m string) bool {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	return true
}

// nulRefusalReason classifies the store's NUL refusal and returns the sentence
// a caller should be given.
//
// ONE classifier, SEVERAL envelopes — and the several is deliberate rather than
// an omission. writeInternalError covers every
// handler that lets an error reach its generic arm, but three paths carry their
// own error shape for their own reasons: createItemChecked returns a typed
// *itemCreateError for its caller to write, a bulk op reports per-item failures
// inside an otherwise successful response, and the cross-workspace copy answers
// with a deliberately retry-DISCOURAGING message because its failure may have
// committed (PLAN-2357 DR-13).
//
// Those envelopes should stay different. What must not differ is the
// CLASSIFICATION and the wording, which is what this function makes shared —
// the same discipline as the item-title unit's writeInvalidItemTitle, learned
// there by getting it wrong in three error blocks of one function.
func nulRefusalReason(err error) (string, bool) {
	var badText *store.InvalidTextParameterError
	if errors.As(err, &badText) {
		return badText.Reason, true
	}
	return "", false
}

// defaultJSONBodyLimit is the default cap applied to JSON request bodies
// by decodeJSON. Every /api/* POST/PATCH is comfortably small in practice
// (items, collections, auth payloads — all well under 100 KB), so the
// 2 MB cap is several orders of magnitude above real traffic while still
// cheap to hold in memory per request. Callers who legitimately need
// more — bulk imports — should call decodeJSONWithLimit explicitly.
const defaultJSONBodyLimit = 2 << 20 // 2 MiB

// decodeJSON reads and unmarshals the JSON body into v. Wraps the body in
// http.MaxBytesReader so an attacker can't exhaust memory by POSTing a
// multi-GB JSON blob — without this, json.NewDecoder.Decode happily
// streams the whole body into a single allocation.
func decodeJSON(r *http.Request, v interface{}) error {
	return decodeJSONWithLimit(r, v, defaultJSONBodyLimit)
}

// decodeJSONWithLimit is the size-configurable variant. Use this for
// endpoints that accept large payloads (e.g. bulk-import) where the
// default cap is too small — but always pass an explicit cap, never
// remove the wrapper.
func decodeJSONWithLimit(r *http.Request, v interface{}, maxBytes int64) error {
	raw, err := readBodyForDecode(r, maxBytes)
	if err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	return decodeJSONBytes(raw, v)
}

// repairBodyNULEscapes repairs a JSON body the way the GATE reads it, and
// returns how many values it changed.
//
// IT MIRRORS bodyDecodesNUL's WALK, and the first version did not — it scanned
// the raw bytes for a live escape, which is right for a value the gate reads at
// the top level and wrong for the one that actually matters. An item's `fields`
// blob travels through an export as a STRING: the stored text
// `{"a":"x\u0000y"}` is marshalled into the body as `"{\"a\":\"x\\u0000y\"}"`,
// with a DOUBLED backslash, which a raw scan must leave alone because at that
// layer it is literal text. The gate refuses it anyway, because it decodes the
// body first and re-parses that string as the document it is. So a raw-byte
// repair left `--repair-nul` unable to fix the single most common carrier in a
// real export, while passing every test whose fixture put the NUL in `content`.
//
// The walk below is therefore the same traversal, with the same classing, one
// verb changed: where bodyDecodesNUL asks textguard whether a value decodes to
// a NUL, this asks textguard to repair it. Two walks of one shape in one
// package is a risk, and the mitigation is that they are measured against the
// same corpus in both directions rather than reviewed for similarity.
//
// A body that is not valid JSON is returned untouched, so its own decode error
// is what the caller reports and a malformed body cannot be made to parse.
// A body with nothing to repair is returned BYTE-IDENTICAL — the re-encode
// happens only when something actually changed.
func repairBodyNULEscapes(raw []byte) (out []byte, replaced int, declined string) {
	if !json.Valid(raw) {
		return raw, 0, ""
	}

	// DUPLICATE MEMBERS ARE A REFUSAL, NOT A REPAIR.
	//
	// The walk below decodes into map[string]any, where a repeated key keeps
	// only the LAST value. The typed decode that follows does not agree: it
	// unmarshals members in order into the same struct field, so two
	// `"workspace"` objects MERGE there and collapse here. Repairing such a
	// body would therefore change what gets imported, which is outside what
	// this flag is allowed to do — the contract is "replace the NULs and
	// nothing else".
	//
	// Refusing to act is the safe half of that: the body is returned untouched
	// and the gate judges it exactly as it would without the flag. A real
	// export cannot contain duplicate members (json.Marshal does not emit
	// them), so this costs nothing an operator will meet by accident. The gate
	// that judges the body next refuses a repeated member of the request's own
	// structure (BUG-2812); one inside caller data (under `fields`, `schema`,
	// ...) is exempt there and stored collapsed (BUG-2896).
	if key, dup := models.FirstDuplicateJSONKey(raw); dup {
		return raw, 0, "the payload repeats the member " + strconv.Quote(key) +
			", and repairing it would change which value is imported"
	}

	// UseNumber, so a number wider than float64 is not silently re-emitted in
	// scientific notation on its way back out.
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var decoded any
	if err := dec.Decode(&decoded); err != nil {
		return raw, 0, ""
	}

	repaired, n := repairDecodedNULs(decoded, false)
	if n == 0 {
		return raw, 0, ""
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(repaired); err != nil {
		// Re-encoding a value that came out of a decode should not fail. If it
		// somehow does, returning the ORIGINAL leaves the gate to refuse it,
		// which is the safe direction.
		return raw, 0, ""
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), n, ""
}

// repairDecodedNULs walks a decoded body, repairing every string the gate would
// refuse, and counts the VALUES it changed.
//
// The count is values rather than escapes because at this layer an escape is
// not a thing that exists any more — the outer decode has already resolved it,
// and a nested document may carry several. "Three values were rewritten" is
// also the sentence an operator can check against the report.
//
// inUserData carries the same meaning as in bodyDecodesNUL: below a
// JSON-encoded field key nothing re-parses the strings, so they are ordinary
// text and only a raw NUL matters.
func repairDecodedNULs(v any, inUserData bool) (any, int) {
	switch t := v.(type) {
	case string:
		// Both arms of the gate check exactly ContainsNUL here, so both repair
		// exactly raw NULs. The escape form is only meaningful one level up,
		// where a string is re-parsed as a document.
		repaired := textguard.Repair(t, false)
		if repaired == t {
			return t, 0
		}
		return repaired, 1

	case map[string]any:
		out := make(map[string]any, len(t))
		count := 0
		for k, sub := range t {
			// KEYS TOO. The gate refuses a NUL in a key, so a repair that only
			// touched values would leave the body refused with nothing to show
			// for it.
			key := textguard.Repair(k, false)
			if key != k {
				count++
			}

			if !inUserData && isJSONEncodedFieldKey(k) {
				if str, isString := sub.(string); isString {
					// The one place the ESCAPE form is repaired: this string is
					// re-parsed as a document, so it gets both checks, exactly
					// as the gate gives it both.
					repaired := textguard.Repair(str, true)
					if repaired != str {
						count++
					}
					out[key] = repaired
					continue
				}
				// The field's natural shape — an object or array the server
				// marshals itself. Everything below is caller data.
				sr, n := repairDecodedNULs(sub, true)
				out[key] = sr
				count += n
				continue
			}

			sr, n := repairDecodedNULs(sub, inUserData)
			out[key] = sr
			count += n
		}
		return out, count

	case []any:
		out := make([]any, len(t))
		count := 0
		for i, sub := range t {
			sr, n := repairDecodedNULs(sub, inUserData)
			out[i] = sr
			count += n
		}
		return out, count

	default:
		// Numbers, booleans, null. json.Number is deliberately carried through
		// untouched so it re-encodes as the literal it arrived as.
		return v, 0
	}
}

// decodeJSONBytes is everything decodeJSONWithLimit does once the body has been
// read: the empty-body contract, the NUL gate, and the unmarshal.
//
// Extracted so the --repair-nul path can insert a repair between the read and
// the gate WITHOUT reimplementing any of the three, which is what keeps the
// gate the single decider.
func decodeJSONBytes(raw []byte, v interface{}) error {
	// An EMPTY (or whitespace-only) body must keep returning a wrapped
	// io.EOF. json.Decoder.Decode answered io.EOF there and at least one
	// caller depends on it — handlers_playbooks.go treats
	// errors.Is(err, io.EOF) as "no arguments supplied" and runs anyway —
	// while json.Unmarshal answers a SyntaxError instead, which that check
	// cannot see. Found by TestPlaybookRunAcceptsEmptyBody, which is exactly
	// the wiring a helper-level change is blind to.
	// Trim only the four bytes JSON itself calls whitespace. bytes.TrimSpace
	// uses unicode.IsSpace, which also strips \v, \f, U+00A0 and friends —
	// none of which encoding/json accepts. With TrimSpace a body of just
	// "\v" looked EMPTY here and returned io.EOF, so an EOF-tolerant caller
	// (playbook run, share links) treated a syntactically invalid body as an
	// ABSENT one and proceeded. Same Go-versus-spec whitespace divergence
	// that bites when a Go trim stands in for another grammar's definition.
	if len(bytes.Trim(raw, " \t\r\n")) == 0 {
		return fmt.Errorf("invalid JSON: %w", io.EOF)
	}
	// Refuse a decoded NUL BEFORE unmarshalling, so the value never exists
	// in a Go string that a handler could hand to the store. See
	// scanRequestBody for why the body needs its own rule and why the check
	// cannot be a substring search. BUG-2803. The same scan refuses a
	// repeated request member (BUG-2812): the typed decode below would merge
	// it or keep the last copy, depending on the destination field's type.
	found := scanRequestBody(raw, repeatFoldFor(v))
	if found.nul {
		return errJSONBodyNUL
	}
	if found.repeat != "" {
		return &models.RepeatedMemberError{Member: found.repeat}
	}
	// json.Unmarshal rather than a Decoder over the buffer: it is the
	// cheaper of the two by ~2x in total allocation (see readBodyForDecode's
	// measurement), and it REFUSES trailing non-whitespace after the JSON
	// value where Decode silently ignores it. That second difference is a
	// deliberate behaviour change in the same direction as this fix —
	// malformed input is refused at the door rather than partly consumed —
	// and it is the only compatibility change in BUG-2803. Trailing
	// whitespace, which real clients do send, is still accepted.
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	return nil
}

// errJSONBodyNUL is returned by decodeJSON when a string in the request body
// decodes to a value containing a NUL. Every decodeJSON caller already turns
// a decode error into a 400, so the refusal reaches the client as a client
// error at every call site without touching any of them.
//
// NOT every caller shows this message, and the earlier version of this
// comment claimed otherwise: many substitute a generic string of their own
// ("Invalid JSON body"). The status is uniform; the wording is not. Where a
// caller's own message would actively mislead — the OAuth registration
// endpoint's "Request body must be JSON", for a body that IS valid JSON —
// that caller distinguishes the two cases explicitly.
//
// The wording avoids writing the escape sequence literally: the message is
// rendered in terminals, logs and a browser, and a literal escape in an error
// string is the kind of thing an intermediate layer transforms.
var errJSONBodyNUL = errors.New(
	"request body contains a NUL character in a JSON string (a u0000 escape); text values cannot contain NUL")

// getWorkspaceID resolves workspace slug/ID from the request.
// If RequireWorkspaceAccess already resolved the workspace, reads from context.
// Otherwise falls back to direct resolution (for unauthenticated paths).
func (s *Server) getWorkspaceID(w http.ResponseWriter, r *http.Request) (string, bool) {
	// Fast path: already resolved by RequireWorkspaceAccess middleware
	if wsID, ok := r.Context().Value(ctxResolvedWorkspaceID).(string); ok && wsID != "" {
		return wsID, true
	}

	// Slow path: resolve directly (should rarely happen — only for routes
	// that don't go through RequireWorkspaceAccess)
	slugOrID := chi.URLParam(r, "slug")
	ws, err := s.resolveWorkspace(slugOrID, currentUser(r), isBearerAuth(r))
	if err != nil {
		writeInternalError(w, err)
		return "", false
	}
	if ws == nil {
		writeWorkspaceNotFound(w, "Workspace not found")
		return "", false
	}
	return ws.ID, true
}

// getWorkspace returns the full workspace object resolved by middleware.
// Falls back to direct resolution for routes without RequireWorkspaceAccess.
func (s *Server) getWorkspace(w http.ResponseWriter, r *http.Request) (*models.Workspace, bool) {
	// Fast path: use middleware-resolved ID
	if wsID, ok := r.Context().Value(ctxResolvedWorkspaceID).(string); ok && wsID != "" {
		ws, err := s.store.GetWorkspaceByID(wsID)
		if err != nil {
			writeInternalError(w, err)
			return nil, false
		}
		if ws != nil {
			return ws, true
		}
	}

	// Slow path: resolve from URL param
	slugOrID := chi.URLParam(r, "slug")
	ws, err := s.resolveWorkspace(slugOrID, currentUser(r), isBearerAuth(r))
	if err != nil {
		writeInternalError(w, err)
		return nil, false
	}
	if ws == nil {
		writeWorkspaceNotFound(w, "Workspace not found")
		return nil, false
	}
	return ws, true
}

// userCount is store.UserCount behind the BUG-3334 test seam. Every
// fresh-install check reads it, and every one of them grants the bypass only
// when it answers zero WITHOUT an error: a count that cannot be read is not
// an empty instance.
func (s *Server) userCount() (int, error) {
	return s.userCountQ(s.store.Q())
}

// userCountQ is userCount on a caller-supplied executor, for a check that
// runs inside a read snapshot and must not take a second pool connection.
func (s *Server) userCountQ(q store.Queryer) (int, error) {
	if s.userCountFault != nil {
		if err := s.userCountFault(); err != nil {
			return 0, err
		}
	}
	return s.store.UserCountQ(q)
}

// visibleCollectionIDs returns the set of collection IDs the current user can
// see in the given workspace. Returns nil if the user has "all" access (no
// filtering needed), or a non-nil slice for "specific" access. Unauthenticated
// users (fresh install) and cookie-session admins viewing a workspace under an
// open support grant get nil (all access). Otherwise the caller's actual
// membership and shares decide.
func (s *Server) visibleCollectionIDs(r *http.Request, workspaceID string) ([]string, error) {
	return s.visibleCollectionIDsOn(r, s.store.Q(), workspaceID)
}

// visibleCollectionIDsOn is visibleCollectionIDs on a caller-supplied
// executor, fault seam included. It is the seam's only caller (BUG-3895).
func (s *Server) visibleCollectionIDsOn(r *http.Request, q store.Queryer, workspaceID string) ([]string, error) {
	if s.visibleCollectionIDsFault != nil {
		if err := s.visibleCollectionIDsFault(); err != nil {
			return nil, err
		}
	}
	return s.visibleCollectionIDsQ(r, q, workspaceID)
}

// visibleCollectionIDsQ is visibleCollectionIDsOn without the fault seam
// (BUG-3659: the account export re-checks access inside the snapshot it reads
// the workspace from).
func (s *Server) visibleCollectionIDsQ(r *http.Request, q store.Queryer, workspaceID string) ([]string, error) {
	return s.visibleCollectionIDsCoreQ(r, q, workspaceID, true)
}

func (s *Server) visibleCollectionIDsClosed(r *http.Request, workspaceID string) ([]string, error) {
	return s.visibleCollectionIDsCoreQ(r, s.store.Q(), workspaceID, false)
}

func (s *Server) visibleCollectionIDsCoreQ(r *http.Request, q store.Queryer, workspaceID string, honorSupport bool) ([]string, error) {
	user := currentUser(r)
	if user == nil {
		return nil, nil // No filtering for unauthenticated / legacy workspace tokens
	}
	if honorSupport {
		grant, err := s.supportViewQ(q, r, workspaceID)
		if err != nil {
			return nil, err
		}
		if grant != nil {
			return nil, nil
		}
	}
	ids, err := s.store.VisibleCollectionIDsQ(q, workspaceID, user.ID)
	if err != nil {
		return nil, err
	}
	// An app request sees no further than its token's ceiling (SPEC-6 U6a),
	// whoever the actor is: the store already ceilings a bot, and a delegated
	// person (TASK-3399) is ceilinged here, from the request.
	if ac := appContextFrom(r); ac != nil {
		return store.IntersectCollectionIDs(ids, ac.ReadCeiling), nil
	}
	return ids, nil
}

// requireCollectionFullyVisible checks that the collection is visible to the
// requesting user under FULL-collection-access semantics (BUG-1920).
// This is deliberately STRICTER than
// handleGetCollection's inline visibleCollectionIDs + isCollectionVisible
// check: VisibleCollectionIDs (workspace_members.go) intentionally folds in
// collections that are visible ONLY via an item-level grant, "so the
// collection appears in navigation" — item-level filtering is left to the
// handlers. That nav-lenient shape is correct for handleGetCollection
// (viewing collection metadata), but WRONG here: this helper's only callers
// are the four handlers that mint or list a collection-wide share link or
// grant, where passing would hand out (or reveal) access to the ENTIRE
// collection — an item grant on a single item inside it must NOT qualify.
//
// Mirrors reportVisibleCollections' fullCollIDs narrowing
// (handlers_reports.go): when the caller holds any item-level grants, the
// acceptable set narrows from the nav-lenient VisibleCollectionIDs set to
// the full-access-only set (guestResourceFilter's fullCollIDs — collection
// grants + member_collection_access + system collections, excluding
// item-grant-only collections).
//
// Writes a 404 and returns false if not visible; callers should invoke this
// immediately after resolving a collection by slug/ID.
func (s *Server) requireCollectionFullyVisible(w http.ResponseWriter, r *http.Request, workspaceID string, coll *models.Collection) bool {
	visible, err := s.checkCollectionFullyVisible(r, workspaceID, coll.ID)
	if err != nil {
		writeInternalError(w, err)
		return false
	}
	if !visible {
		writeError(w, http.StatusNotFound, "not_found", "Collection not found")
		return false
	}
	return true
}

// itemVisibleForRequest reports whether the request may see item in
// workspaceID, enforcing the app read ceiling before delegating to
// checkItemVisible.
func (s *Server) itemVisibleForRequest(r *http.Request, workspaceID string, item *models.Item) (bool, error) {
	// The app ceiling first (SPEC-6 U6a): checkItemVisible reads the store's
	// visibility directly, so a ceiling only in visibleCollectionIDs would
	// not reach it. Same 404 as any invisible item.
	if item != nil && !appCeilingAllows(r, item.CollectionID) {
		return false, nil
	}
	return s.checkItemVisible(workspaceID, item, currentUser(r), workspaceRole(r), isBearerAuth(r))
}

// requireItemVisible checks that the item's collection is visible to the
// requesting user. For guests with item-level grants, also verifies that the
// specific item is granted (not just the collection). Writes a 404 and returns
// false if not. Callers should invoke this immediately after resolving an item
// by slug/ID.
//
// Thin shim over checkItemVisible — see that helper for the rules. This
// wrapper exists for the legacy call-sites that already hold a *http.Request
// pre-populated by RequireWorkspaceAccess; new callers without that middleware
// (e.g. handlers_ref_resolver.go) should use checkItemVisible directly with
// a manually-derived role.
func (s *Server) requireItemVisible(w http.ResponseWriter, r *http.Request, workspaceID string, item *models.Item) bool {
	visible, err := s.itemVisibleForRequest(r, workspaceID, item)
	if err != nil {
		writeInternalError(w, err)
		return false
	}
	if !visible {
		writeError(w, http.StatusNotFound, "not_found", "Item not found")
		return false
	}
	return true
}

// checkItemVisible is the context-free visibility decision. Returns (true,
// nil) when the (user, role) pair can see `item` under the same rules
// `requireItemVisible` enforces. Centralizes the rule set so the
// resolver route (IDEA-1492) and the middleware-gated handlers can't drift.
//
// Inputs:
//
//   - workspaceID — the resolved workspace's UUID.
//   - item — already-loaded item (so the helper doesn't re-resolve and
//     accidentally apply a different lookup path).
//   - user — currentUser(r) at the call site; nil for unauthenticated.
//   - role — workspaceRole(r) at the call site, or the role derived
//     manually by callers operating outside RequireWorkspaceAccess.
//   - isBearer — isBearerAuth(r) at the call site. Passed to SupportViewQ so
//     bearer-authenticated admins never receive a support view.
//
// Rules (in order):
//
//  1. Tokenized-nil-user bypass: when currentUser == nil AND role is one
//     of the synthesized-by-middleware roles ("owner" for fresh-install,
//     "editor" for legacy workspace-scoped API tokens),
//     RequireWorkspaceAccess has already authorized the request — there
//     is no per-user filter to apply, and the user-nil rejection at
//     rule 2 would false-404 these callers. The bypass is SCOPED TO
//     user == nil — real authenticated members with role "owner" /
//     "editor" must still fall through to the per-collection filter,
//     otherwise a restricted editor member would bypass their own
//     collection_access="specific" gate (a regression of an earlier fix).
//  2. nil user past rule 1 → not visible. Anonymous viewers without a
//     tokenized role have no item-read access (share links own the
//     public-read surface via /s/{token}).
//  3. Open support view (cookie-session non-member admin with an open support
//     grant on workspaceID, when honorSupport is true) → visible.
//  4. Otherwise: replay the guestResourceFilterCore + member-collection-
//     access logic that requireItemVisible used to inline.
func (s *Server) checkItemVisible(workspaceID string, item *models.Item, user *models.User, role string, isBearer bool) (bool, error) {
	return s.checkItemVisibleCoreQ(s.store.Q(), workspaceID, item, user, role, isBearer, true)
}

// checkItemVisibleClosed evaluates item visibility without honoring support
// grants, for cross-workspace paths and the cross-workspace ref resolver.
func (s *Server) checkItemVisibleClosed(workspaceID string, item *models.Item, user *models.User, role string, isBearer bool) (bool, error) {
	return s.checkItemVisibleCoreQ(s.store.Q(), workspaceID, item, user, role, isBearer, false)
}

// checkItemVisibleQ is checkItemVisible parameterized over its executor, so
// the cross-workspace copy's attachment authorizer can run the same
// visibility rule on the copy transaction's own connection instead of the
// pool while the transaction holds both workspace advisory locks
// (BUG-2409). Every other caller goes through the pool wrapper above; the
// decision logic is identical by construction — one body, two executors.
func (s *Server) checkItemVisibleQ(q store.Queryer, workspaceID string, item *models.Item, user *models.User, role string, isBearer bool) (bool, error) {
	return s.checkItemVisibleCoreQ(q, workspaceID, item, user, role, isBearer, true)
}

func (s *Server) checkItemVisibleCoreQ(q store.Queryer, workspaceID string, item *models.Item, user *models.User, role string, isBearer bool, honorSupport bool) (bool, error) {
	// An item is visible only in its own workspace. Every caller already
	// pairs the two, and this keeps a future one that does not (a global
	// GetItem, as the role-board reorder had) from passing (BUG-3342).
	if item == nil || item.WorkspaceID != workspaceID {
		return false, nil
	}
	// Tokenized-nil-user bypass. RequireWorkspaceAccess synthesizes
	// "owner" on fresh installs (UserCount == 0, currentUser == nil) and
	// "editor" for legacy workspace-scoped API tokens (currentUser ==
	// nil but tokenWorkspaceID matches). Both are authorized by the
	// middleware already. Real authenticated users with these roles
	// (workspace owners, member.Role=="editor", …) must NOT short-circuit
	// here — they have to walk the per-collection filter so
	// collection_access="specific" + member_collection_access actually
	// gates them (an earlier fix dropped the
	// `user == nil` qualifier and accidentally disabled the gate for
	// every real editor too).
	if user == nil && (role == "owner" || role == "editor") {
		return true, nil
	}
	if user == nil {
		return false, nil
	}
	if honorSupport {
		if err := s.checkSupportViewFault(); err != nil {
			return false, err
		}
		grant, err := s.store.SupportViewQ(q, workspaceID, user, isBearer, s.now())
		if err != nil {
			return false, err
		}
		if grant != nil {
			return true, nil
		}
	}

	// Visibility filter: nil = unrestricted; non-nil = restricted to the slice.
	visibleIDs, err := s.store.VisibleCollectionIDsQ(q, workspaceID, user.ID)
	if err != nil {
		return false, err
	}
	if !isCollectionVisible(item.CollectionID, visibleIDs) {
		return false, nil
	}

	// Replay guestResourceFilterCore's logic without the *http.Request
	// dependency. Member-with-all-access short-circuits to "no item-level
	// filter"; guests + restricted members get the grant filter.
	if role != "guest" {
		member, err := s.store.GetWorkspaceMemberQ(q, workspaceID, user.ID)
		if err != nil {
			return false, err
		}
		if member != nil && (member.CollectionAccess == "all" || member.CollectionAccess == "") {
			// Full collection access — visibleIDs filter already passed.
			return true, nil
		}
	}

	grantCollIDs, grantedItemIDs, err := s.store.GuestVisibleResourcesQ(q, workspaceID, user.ID)
	if err != nil {
		return false, err
	}
	if len(grantedItemIDs) == 0 {
		// No item-level grants in play. visibleCollectionIDs already
		// determined the collection is reachable; visibility stands.
		return true, nil
	}

	// Item-level grants are active. The item is visible when:
	//   a) the collection itself has a full grant (any item passes), OR
	//   b) for restricted members: the collection is in member_collection_access
	//      (the member's explicit collection-access list), OR
	//   c) the specific item is in the granted-items list.
	// System collections get no branch of their own: a restricted member
	// reaches one only through (a) or (b), like any collection (TASK-3376).
	// A per-record reach for conventions and playbooks, if it is built
	// (TASK-3376 phase 2), belongs beside (c), as item-level access.
	for _, id := range grantCollIDs {
		if id == item.CollectionID {
			return true, nil
		}
	}
	if role != "guest" {
		// member_collection_access path — restricted members see their
		// explicit collection-access list as full grants alongside any
		// item-level grants.
		memberColls, err := s.store.GetMemberCollectionAccessQ(q, workspaceID, user.ID)
		if err != nil {
			return false, err
		}
		for _, id := range memberColls {
			if id == item.CollectionID {
				return true, nil
			}
		}
	}
	for _, id := range grantedItemIDs {
		if id == item.ID {
			return true, nil
		}
	}
	return false, nil
}

// isItemVisibleToGuest checks if an item is visible given grant-based access,
// considering both full-collection grants and individual item grants.
// When fullCollIDs and grantedItemIDs are both nil, always returns true (no grant filtering).
func (s *Server) isItemVisibleToGuest(r *http.Request, workspaceID string, item *models.Item, fullCollIDs, grantedItemIDs []string) bool {
	if fullCollIDs == nil && grantedItemIDs == nil {
		return true
	}
	// Full collection grant covers all items in the collection
	for _, id := range fullCollIDs {
		if id == item.CollectionID {
			return true
		}
	}
	// Otherwise, the specific item must be in the granted items list
	for _, id := range grantedItemIDs {
		if id == item.ID {
			return true
		}
	}
	return false
}

// guestResourceFilter returns the full-collection IDs and granted item IDs for
// the current user if they need item-level grant filtering. Returns nil/nil for:
// - unauthenticated users
// - cookie-session admins viewing under an open support grant (when honored)
// - members with "all" collection access (grants should merge, not replace)
// For guests: returns direct collection grants as fullCollIDs + item grants.
// For restricted members: returns member_collection_access + direct
// collection grants as fullCollIDs, plus item grants as grantedItemIDs.
// This ensures item grants are additive to the member's existing access.
func (s *Server) guestResourceFilter(r *http.Request, workspaceID string) (fullCollIDs, grantedItemIDs []string, err error) {
	return s.guestResourceFilterCore(r, workspaceID, false)
}

// guestResourceFilterIncludeDeletedItems is the delta-sync variant
// of guestResourceFilter. It uses GuestVisibleResourcesIncludeDeleted
// under the hood so soft-deleted granted items still surface in the
// resulting ID set. Used by /items-changes (TASK-1354) so a guest /
// restricted member with an item-level grant still receives the
// `deleted:true` row when their granted item is soft-deleted —
// without this variant the grant ID vanishes before the delta
// query runs and the client keeps the stale entry forever (TASK-1354).
func (s *Server) guestResourceFilterIncludeDeletedItems(r *http.Request, workspaceID string) (fullCollIDs, grantedItemIDs []string, err error) {
	return s.guestResourceFilterCore(r, workspaceID, true)
}

// guestResourceFilterCore is the request-scoped wrapper around
// Store.ResolveBacklinksVisibility. Delegates the role-determination
// + merge logic to the store helper so cross-workspace backlinks
// callers can reuse the same code path without a request context
// (PLAN-1593 / TASK-1597).
//
// The wrapper keeps the established `(r *http.Request, workspaceID,
// includeDeleted) → (fullCollIDs, grantedItemIDs, err)` signature across
// handlers and adds request-level support-view handling and app read ceilings.
//
// Platform admins receive no global bypass here. When honorSupport is true
// (the workspace being opened), an open support grant returns unrestricted
// visibility (nil, nil, nil). Otherwise the call falls through to
// Store.ResolveBacklinksVisibilityQ for member and share rules.
//
// The includeDeletedItems flag swaps the underlying grant query.
func (s *Server) guestResourceFilterCore(r *http.Request, workspaceID string, includeDeletedItems bool) (fullCollIDs, grantedItemIDs []string, err error) {
	return s.guestResourceFilterCoreQ(s.store.Q(), r, workspaceID, includeDeletedItems)
}

// guestResourceFilterCoreQ is guestResourceFilterCore parameterized over its
// executor — the cross-workspace copy's attachment authorizer runs it on the
// copy transaction's connection (BUG-2409); everything else uses the pool
// wrapper above.
func (s *Server) guestResourceFilterCoreQ(q store.Queryer, r *http.Request, workspaceID string, includeDeletedItems bool) (fullCollIDs, grantedItemIDs []string, err error) {
	return s.guestResourceFilterCoreInnerQ(q, r, workspaceID, includeDeletedItems, true)
}

func (s *Server) guestResourceFilterClosed(r *http.Request, workspaceID string) (fullCollIDs, grantedItemIDs []string, err error) {
	return s.guestResourceFilterCoreInnerQ(s.store.Q(), r, workspaceID, false, false)
}

func (s *Server) guestResourceFilterCoreInnerQ(q store.Queryer, r *http.Request, workspaceID string, includeDeletedItems bool, honorSupport bool) (fullCollIDs, grantedItemIDs []string, err error) {
	user := currentUser(r)
	if user == nil {
		return nil, nil, nil
	}
	if honorSupport {
		grant, svErr := s.supportViewQ(q, r, workspaceID)
		if svErr != nil {
			return nil, nil, svErr
		}
		if grant != nil {
			return nil, nil, nil
		}
	}
	fullCollIDs, grantedItemIDs, err = s.store.ResolveBacklinksVisibilityQ(q, user.ID, workspaceID, includeDeletedItems)
	if err != nil {
		return nil, nil, err
	}
	return s.appCeilGrantFilter(q, r, fullCollIDs, grantedItemIDs)
}

// appCeilGrantFilter narrows an item-grant filter to an app request's read
// ceiling (BUG-3424), the same ceiling visibleCollectionIDs applies (SPEC-6
// U6a). A caller holding item grants is filtered by this result instead of by
// visibleCollectionIDs, so without it the ceiling would be dropped exactly
// there. Outside the app API (no app context) it changes nothing.
//
// nil/nil stays nil/nil: it means "no grant filtering", and such a caller is
// filtered by visibleCollectionIDs, which already applies the ceiling. A nil
// fullCollIDs beside grants means NO full collections (BUG-3347), so it is
// never widened to the ceiling the way IntersectCollectionIDs would widen it.
func (s *Server) appCeilGrantFilter(q store.Queryer, r *http.Request, fullCollIDs, grantedItemIDs []string) ([]string, []string, error) {
	ac := appContextFrom(r)
	if ac == nil || (fullCollIDs == nil && grantedItemIDs == nil) {
		return fullCollIDs, grantedItemIDs, nil
	}
	ceiled := []string{}
	if fullCollIDs != nil {
		ceiled = store.IntersectCollectionIDs(fullCollIDs, ac.ReadCeiling)
	}
	items, err := s.store.ItemIDsInCollectionsQ(q, grantedItemIDs, ac.ReadCeiling)
	if err != nil {
		return nil, nil, err
	}
	return ceiled, items, nil
}

// isCollectionVisible checks if a collection ID is in the visible set.
// If visibleIDs is nil, all collections are visible.
func isCollectionVisible(collectionID string, visibleIDs []string) bool {
	if visibleIDs == nil {
		return true
	}
	for _, id := range visibleIDs {
		if id == collectionID {
			return true
		}
	}
	return false
}

// filterUserGrantsForCaller narrows collGrants/itemGrants — the TARGET
// user's grants, already loaded by the caller — down to what the CALLER can
// see. Only meaningful when caller != target; handleListUserGrants skips
// calling this for self-queries (a user can always see their own grants).
//
// BUG-1928: handleListUserGrants returned the target's raw grants
// (including collection_id/item_id) to any workspace owner unconditionally.
// A restricted owner (collection_access="specific") could enumerate
// hidden-resource IDs this way — the disclosure half of the primitive
// BUG-1923's handlers fixed the action half of (know-the-ID → operate-on-it).
//
// Reuses the existing guestResourceFilter/isCollectionVisible/
// isItemVisibleToGuest helpers rather than a bespoke visibility pass:
// guestResourceFilter's fullCollIDs is already the STRICT full-access set
// (member_collection_access ∪ direct collection grants, excluding item-grant-only collections) — the same strict set
// requireCollectionFullyVisible narrows to — so collection grants are
// filtered directly against it with no extra narrowing step.
//
// Filtering is pure ID-set membership: no parent collection/item lookup is
// needed to decide visibility, so a grant on a soft- (or even hard-)
// deleted parent is filtered the same as any other grant, matching #798's
// "still revocable/inspectable" precedent for grants on archived resources.
// The one exception is item grants, which only carry an item_id — those are
// resolved to their collection_id via a single bulk GetItemCollectionRefs
// call (state-agnostic; no deleted_at filter) rather than N per-grant
// lookups.
func (s *Server) filterUserGrantsForCaller(r *http.Request, workspaceID string, collGrants []models.CollectionGrant, itemGrants []models.ItemGrant) ([]models.CollectionGrant, []models.ItemGrant, error) {
	fullCollIDs, grantedItemIDs, err := s.guestResourceFilter(r, workspaceID)
	if err != nil {
		return nil, nil, err
	}
	if fullCollIDs == nil && grantedItemIDs == nil {
		// Unrestricted caller (open support view, or a member with
		// full collection access) — no filtering, and no further store
		// calls needed.
		return collGrants, itemGrants, nil
	}

	filteredColl := make([]models.CollectionGrant, 0, len(collGrants))
	for _, g := range collGrants {
		if isCollectionVisible(g.CollectionID, fullCollIDs) {
			filteredColl = append(filteredColl, g)
		}
	}

	filteredItem := make([]models.ItemGrant, 0, len(itemGrants))
	if len(itemGrants) > 0 {
		itemIDs := make([]string, len(itemGrants))
		for i, g := range itemGrants {
			itemIDs[i] = g.ItemID
		}
		refs, err := s.store.GetItemCollectionRefs(workspaceID, itemIDs)
		if err != nil {
			return nil, nil, err
		}
		collByItem := make(map[string]string, len(refs))
		for _, ref := range refs {
			collByItem[ref.ID] = ref.CollectionID
		}
		for _, g := range itemGrants {
			collID, ok := collByItem[g.ItemID]
			if !ok {
				// item_grants.item_id is ON DELETE CASCADE, so a grant
				// row can't outlive its item — this should be
				// unreachable. Exclude defensively rather than show a
				// grant with no resolvable parent.
				continue
			}
			item := &models.Item{ID: g.ItemID, CollectionID: collID}
			if s.isItemVisibleToGuest(r, workspaceID, item, fullCollIDs, grantedItemIDs) {
				filteredItem = append(filteredItem, g)
			}
		}
	}

	return filteredColl, filteredItem, nil
}

// requireEditPermission checks if the user has edit access to the given item.
// For regular members (editor/owner), this uses the standard role check.
// For members with insufficient roles (e.g., viewers), it falls back to
// grant-based permissions so grants can override the base role.
// For guests, it resolves the effective permission from grants directly.
// Returns true if the request should continue, false if it was rejected with a 403.
//
// NEVER call this with a workspace ID other than the one the current
// request's URL resolved to. The `workspaceID` parameter makes it look
// reusable for a second workspace; it is not. The editor/owner fast path
// below reads workspaceRole(r), which RequireWorkspaceAccess populates only
// for the URL's workspace, so passing workspace B's ID applies workspace A's
// role — privilege escalation. Use AuthorizeCrossWorkspaceEdit
// (authz_cross_workspace.go) for any other workspace; it also checks the
// OAuth/MCP consent allow-list, which this helper does not (DR-10 of
// PLAN-2357).
func (s *Server) requireEditPermission(w http.ResponseWriter, r *http.Request, workspaceID string, itemID, collectionID string) bool {
	// The app write rule (SPEC-6 §3 G4), AHEAD of the editor fast path: an
	// installed app writes only into its companion collections. Its bot is an
	// ordinary editor member, possibly with "all" access, so the role check
	// below would otherwise pass it in every collection.
	if !appWriteAllows(r, collectionID) {
		s.writeEditRefusal(w, r, collectionID)
		return false
	}
	ok, err := s.canEditInCollection(r, workspaceID, itemID, collectionID)
	if err != nil {
		writeInternalError(w, err)
		return false
	}
	if !ok {
		s.writeEditRefusal(w, r, collectionID)
		return false
	}
	return true
}

// writeEditRefusal writes requireEditPermission's refusal bytes. The
// commitment write door (requireCommitmentWrite) shares it, so both refuse
// identically.
func (s *Server) writeEditRefusal(w http.ResponseWriter, r *http.Request, collectionID string) {
	if !appWriteAllows(r, collectionID) {
		writeError(w, http.StatusForbidden, "forbidden", "This app may not write here")
		return
	}
	// An editor or owner refused here is outside their collection access,
	// and a guest holds grants, not a role: neither is fixed by a role change.
	reason := roleGateReason(r)
	if requireRole(r, "editor") {
		reason = forbiddenReasonNoAccess
	}
	writeForbidden(w, "forbidden", "Insufficient permissions", reason)
}

// canEditInCollection is requireEditPermission's decision without the
// response, for callers that report per row (bulk) rather than per request.
//
// An editor or owner ROLE applies only inside the collections the member's
// access reaches (TASK-3376, PR #1756). Before it, the role
// short-circuited before the collection was looked at, so a member with
// collection_access='specific' who could SEE an item through a VIEW grant
// could edit it, comment on it and create beside it. Outside their reach the
// grant decides, through ResolveUserPermission, and only 'edit' writes.
func (s *Server) canEditInCollection(r *http.Request, workspaceID, itemID, collectionID string) (bool, error) {
	role := workspaceRole(r)
	if role != "guest" && requireRole(r, "editor") {
		reaches, err := s.editorRoleReaches(r, workspaceID, collectionID)
		if err != nil {
			return false, err
		}
		if reaches {
			return true, nil
		}
	}

	// Guests, viewers, and editors outside their collection access: the
	// grant cascade decides.
	user := currentUser(r)
	if user == nil {
		return false, nil
	}
	perm, err := s.store.ResolveUserPermission(workspaceID, user.ID, itemID, collectionID)
	if err != nil {
		return false, err
	}
	return permissionLevel(perm) >= permissionLevel("edit"), nil
}

// editorRoleReaches reports whether the caller's editor/owner role applies to
// collectionID: always for a member with 'all' collection access, and for a
// restricted member only when the collection is in their
// member_collection_access. A collection or item GRANT is not "reach": it
// carries its own level, which ResolveUserPermission applies.
//
// A user-less legacy workspace token (or fresh-install window, user == nil)
// keeps unconditional reach because it has no per-member access to consult.
// Platform admins get no bypass here; support views are view-only.
func (s *Server) editorRoleReaches(r *http.Request, workspaceID, collectionID string) (bool, error) {
	user := currentUser(r)
	if user == nil {
		return true, nil
	}
	member, err := s.store.GetWorkspaceMember(workspaceID, user.ID)
	if err != nil {
		return false, err
	}
	if member == nil {
		return false, nil
	}
	return s.memberRoleReachesCollection(workspaceID, member, collectionID)
}

// memberRoleReachesCollection is the member half of editorRoleReaches, shared
// with the collab socket's write decision, which has no request context.
//
// The OWNER role always reaches (PR #1756). An
// owner can set any member's collection access, their own included
// (handleSetMemberCollectionAccess is owner-gated with no self exception), so
// a restriction on an owner's writes is one click from undone. It would also
// split the server from the web client, whose canEditItem/canEditCollection
// treat owners as editors everywhere. The collection check binds the EDITOR
// role only.
func (s *Server) memberRoleReachesCollection(workspaceID string, member *models.WorkspaceMember, collectionID string) (bool, error) {
	if member.Role == "owner" {
		return true, nil
	}
	if member.CollectionAccess == "all" || member.CollectionAccess == "" {
		return true, nil
	}
	if collectionID == "" {
		return false, nil
	}
	listed, err := s.store.GetMemberCollectionAccess(workspaceID, member.UserID)
	if err != nil {
		return false, err
	}
	for _, id := range listed {
		if id == collectionID {
			return true, nil
		}
	}
	return false, nil
}

// resolveWorkspace resolves a workspace by slug or UUID, scoped to the
// authenticated user's accessible workspaces when a user context is present.
// When the user-scoped lookup finds nothing, a cookie-session platform admin
// may also resolve a live workspace by slug if an open support grant exists.
// Bearer-authenticated admins never receive the support lookup.
// Returns nil (not an error) if no accessible workspace is found.
func (s *Server) resolveWorkspace(slugOrID string, user *models.User, isBearer bool) (*models.Workspace, error) {
	// 1. Is it a UUID? Try resolving by ID first, then fall back to slug.
	//    A workspace slug could be UUID-shaped (e.g. imported data), so we
	//    can't short-circuit here.
	if isUUID(slugOrID) {
		ws, err := s.store.GetWorkspaceByID(slugOrID)
		if ws != nil || err != nil {
			return ws, err
		}
		// Not found by ID — fall through to slug-based resolution
	}

	// 2. No authenticated user — fall back to global slug lookup
	//    (fresh install, or pre-auth paths)
	if user == nil {
		return s.store.GetWorkspaceBySlug(slugOrID)
	}

	// 3. Auth-scoped slug resolution: find live workspaces where user is owner,
	//    member, or holds a share grant (same lookup for admins and non-admins).
	workspaces, err := s.store.GetWorkspacesBySlugForUser(slugOrID, user.ID)
	if err != nil {
		return nil, err
	}

	if len(workspaces) >= 1 {
		return &workspaces[0], nil
	}

	// 4. Support view lookup (cookie-session platform admins only; never for
	//    bearers or ordinary users): resolve a live workspace by slug only when
	//    an open unexpired support grant admits this admin, so missing and
	//    unreachable slugs answer identically.
	if !isBearer && user.Role == "admin" {
		ws, err := s.store.GetWorkspaceBySlug(slugOrID)
		if err != nil || ws == nil {
			return nil, err
		}
		grant, err := s.store.SupportViewQ(s.store.Q(), ws.ID, user, isBearer, s.now())
		if err != nil {
			return nil, err
		}
		if grant != nil {
			return ws, nil
		}
	}

	return nil, nil
}

// isUUID is defined in handlers_items.go

// getWorkspaceDocument resolves workspace slug and document ID from URL params.
func (s *Server) getWorkspaceDocument(w http.ResponseWriter, r *http.Request) (string, *models.Document, bool) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return "", nil, false
	}

	docID := chi.URLParam(r, "docID")
	doc, err := s.store.GetDocument(docID)
	if err != nil {
		writeInternalError(w, err)
		return "", nil, false
	}
	if doc == nil || doc.WorkspaceID != workspaceID {
		writeError(w, http.StatusNotFound, "not_found", "Document not found")
		return "", nil, false
	}
	return workspaceID, doc, true
}
