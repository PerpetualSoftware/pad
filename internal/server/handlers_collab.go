package server

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/PerpetualSoftware/pad/internal/collab"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
)

// collabMembershipRevalInterval is how often an active collab WS
// re-runs authorizeCollabAccess to catch a mid-stream revocation
// (member removed, role demoted, item-grant revoked, etc.) AND — since
// BUG-3007 — re-checks that the credential which opened the connection
// is still valid at all. The two are different questions: the access
// check asks what the principal captured at upgrade may do, and a
// logout or a PAT revocation changes none of it. 60s
// matches the SSE membership-revalidation cadence and trades
// "promptness of revocation visibility" against "per-conn DB
// load". Exposed as a package var so tests can shrink it without
// waiting a real minute.
var collabMembershipRevalInterval = 60 * time.Second

// collabUpgrader is the gorilla/websocket Upgrader used by handleCollab.
//
// CheckOrigin defaults: gorilla returns true when the Origin header is
// absent OR when Origin's host equals Request.Host. The pad web UI is
// served by this Go binary, so production traffic is always
// same-origin and the default policy is exactly what we want — no
// extra CORS-style allow-list to keep in sync with the SSE handler.
//
// Buffer sizes left at 4 KiB (gorilla's default) — Yjs binary updates
// produced by typical keystroke-rate edits fit comfortably; large
// initial sync messages (full-document state) get fragmented across
// reads automatically.
var collabUpgrader = websocket.Upgrader{}

// collabMaxMessageBytes caps the size of a single WebSocket message the
// server will accept on a collab connection. Without a cap, an
// authenticated client could send an arbitrarily large frame and force
// the server to buffer it before ReadMessage returns — the auth
// middleware's HTTP body limit no longer applies once the connection
// is upgraded.
//
// 1 MiB is generous for everyday Yjs ops (keystroke-rate updates are
// in the tens-of-bytes range) and still big enough to absorb a full
// initial-sync state for a typical document. If a future workload
// needs more headroom (e.g. very large Y.Doc snapshots), bump this
// alongside any matching CLAUDE.md note.
const collabMaxMessageBytes = 1 << 20 // 1 MiB

// handleCollab is the WebSocket entry point for real-time collab on a
// single item.
//
//	GET /api/v1/collab/{itemID}
//
// Auth + access checks run BEFORE the protocol upgrade (they need to
// be able to write a JSON error response). Once upgraded, this
// handler is intentionally bare — the room manager (TASK-1255) is the
// piece that wires reads + the OpBus together. For now the handler
// just spins up the connection, logs it, drains incoming frames, and
// closes cleanly when the client disconnects. That's enough surface
// area to validate the auth path end-to-end without coupling to
// in-flight room-manager work.
//
// Authorisation re-creates the workspace-access logic from
// RequireWorkspaceAccess but keyed on the item's workspace ID rather
// than a {slug} path param — the WebSocket URL takes only itemID. We
// also re-check freshness of the user (via store.GetUser) so a
// mid-session admin demotion or member removal closes the upgrade
// path immediately, mirroring sseSubscriberStillHasAccess. The
// periodic per-connection revalidation lives in TASK-1256, and since
// BUG-3007 it also ends the connection when the credential that opened
// it is destroyed — which the access checks above cannot notice,
// because they are about the principal and not about the credential.
func (s *Server) handleCollab(w http.ResponseWriter, r *http.Request) {
	itemID := chi.URLParam(r, "itemID")
	if itemID == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "itemID is required")
		return
	}

	if err := s.collabPrincipalGate(r); err != nil {
		writeCollabAccessError(w, err)
		return
	}

	item, err := s.store.GetItem(itemID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if item == nil {
		// 404 — same surface as any other item-not-found path.
		writeError(w, http.StatusNotFound, "not_found", "Item not found")
		return
	}

	access, err := s.authorizeCollabAccess(r, item)
	if err != nil {
		writeCollabAccessError(w, err)
		return
	}
	if access.supportGrant != nil {
		if recErr := s.recordSupportUse(r, access.supportGrant, models.SupportAccessKindItem, item.ID, itemRefOrSlug(*item)); recErr != nil {
			slog.Warn("collab: failed to record support access use", "item_id", itemID, "grant_id", access.supportGrant.ID, "error", recErr)
			writeSupportAccessUnavailable(w)
			return
		}
	}

	// Upgrade. After this returns successfully w/r are hijacked — we
	// MUST NOT touch them; only conn.WriteMessage / conn.Close.
	if s.collab == nil {
		// RoomManager wiring is optional — a self-host build that
		// doesn't enable collab still exposes the route but should
		// fail loud rather than silently accepting the upgrade and
		// dropping every byte. 503 mirrors the SSE handler's
		// "events bus not configured" path.
		writeError(w, http.StatusServiceUnavailable, "unavailable",
			"Collaboration is not available on this server")
		return
	}

	// Schema-version handshake (TASK-1268, PLAN-1248). The client
	// announces its SCHEMA_VERSION via `?schema_version=...`; if it
	// doesn't match the server's current value we reject the upgrade
	// outright. Admitting a mismatched client and silently letting it
	// stamp old (or future) ops onto the op-log would corrupt the
	// rebuild flow's ability to detect mismatches — the server's
	// stamp is supposed to mark the era of every persisted row.
	//
	// The empty-query path is treated as legacy-compatible "version
	// 1" rather than a hard error so older bundles served from a
	// browser cache during a deploy don't fail with cryptic 400s
	// before the user has a chance to refresh. The compatibility
	// shim only covers v1 — once we ever bump past it, missing
	// schema_version is rejected.
	clientSchemaVersion := r.URL.Query().Get("schema_version")
	if clientSchemaVersion == "" {
		clientSchemaVersion = "1"
	}
	if clientSchemaVersion != s.collab.SchemaVersion() {
		writeError(w, http.StatusBadRequest, "schema_mismatch",
			"This editor is incompatible with the server. Please refresh the page.")
		return
	}

	// `?since=<id>` is the resume-cursor announce (TASK-1319). The
	// client tells us the highest item_yjs_updates.id its local
	// Y.Doc has applied; if that id is below the current MIN, the
	// expected suffix has been pruned and the room manager sends a
	// `force_refresh` JSON control frame after the upgrade (we need
	// the conn to write the JSON, hence post-upgrade). Empty / blank
	// / unparseable values are tolerated as 0 (treat as fresh
	// client) so older bundles served from a browser cache during a
	// deploy still get a working session.
	var sinceID int64
	if raw := r.URL.Query().Get("since"); raw != "" {
		if v, perr := strconv.ParseInt(raw, 10, 64); perr == nil && v > 0 {
			sinceID = v
		}
	}

	// `?content_seq=<seq>` is the items.content generation the client's Y.Doc
	// was SEEDED from (BUG-2264). If it predates the item's most recent restore,
	// Join force_refreshes the client before its on-open Y.encodeStateAsUpdate
	// can re-push the stale pre-restore document. Empty / blank / unparseable
	// values are tolerated as 0 (older bundles that don't announce it fall
	// through to the legacy resume-cursor behaviour with no regression).
	var contentSeq int64
	if raw := r.URL.Query().Get("content_seq"); raw != "" {
		if v, perr := strconv.ParseInt(raw, 10, 64); perr == nil && v > 0 {
			contentSeq = v
		}
	}

	// `?applier_bracket=1` announces that this client sends the applier_apply_start
	// bracket (BUG-2276 residual 2). Only bracket-capable conns can have their applier
	// outcome durably confirmed against a concurrent version restore; the manager
	// prefers them when electing and fails a legacy round-trip SAFE (retryable) rather
	// than risk a clobber. Absent/other value = legacy (false).
	bracketCapable := r.URL.Query().Get("applier_bracket") == "1"

	// Per-principal open-socket bound (BUG-1308), taken before the upgrade so
	// a refusal can still answer in JSON, and held for the socket's life:
	// Join returns only when the connection ends, and the deferred release
	// runs after it.
	principal := streamPrincipal(r, item.WorkspaceID)
	release, refusal := s.collabAdmission().acquire(principal)
	if refusal != admissionRefusalNone {
		_, held := s.collabAdmission().counts(principal)
		slog.Warn("collab: connection limit reached",
			"item_id", itemID, "principal", principal, "held", held, "limit", s.collabMaxPerUser)
		writeCollabLimitExceeded(w)
		return
	}
	defer release()

	conn, err := collabUpgrader.Upgrade(w, r, nil)
	if err != nil {
		// Upgrade itself emits the right HTTP status (e.g. 400 on
		// missing Sec-WebSocket-Key). Just log and bail.
		slog.Warn("collab: websocket upgrade failed",
			"item_id", itemID,
			"error", err,
		)
		return
	}
	defer conn.Close()

	// Cap incoming message size before any read to bound server-side
	// memory pressure from a misbehaving / malicious peer. ReadMessage
	// returns an error when this is exceeded, which our loop handles
	// like any other read error (close the connection cleanly).
	conn.SetReadLimit(collabMaxMessageBytes)

	// Identify the connecting principal in logs. currentUser is nil
	// for legacy workspace-scoped API tokens, fresh-install setups,
	// and similar non-user callers — leave the field empty in that
	// case so log readers can tell the connection came in via a
	// non-user path.
	var userID string
	if u := currentUser(r); u != nil {
		userID = u.ID
	}

	slog.Info("collab: websocket connected",
		"item_id", itemID,
		"workspace_id", item.WorkspaceID,
		"user_id", userID,
		"remote_addr", r.RemoteAddr,
	)
	defer slog.Info("collab: websocket disconnected",
		"item_id", itemID,
		"user_id", userID,
	)

	// Periodic auth revalidation: catch member-removed /
	// role-demoted / grant-revoked mid-stream and force-close the
	// WS. Mirrors handlers_events.go's sseSubscriberStillHasAccess
	// pattern but routed through the room manager so the close
	// frame goes out under writeMu (no concurrent-write panics
	// against the room's writeLoop / replay path).
	//
	// The loop is gated on `registered` — closed by Join once the conn
	// is in the room's conn map — so the first tick's SetConnWritable
	// can't race Join's setup and no-op against an unregistered conn,
	// which would strand a startup-window demotion (a viewer able to
	// write) until a later tick. If Join bails before registering
	// (schema/force-refresh/closed), revalDone unblocks the wait so the
	// goroutine exits without leaking. Per TASK-265.
	revalDone := make(chan struct{})
	defer close(revalDone)
	registered := make(chan struct{})
	go func() {
		select {
		case <-registered:
			s.collabRevalidationLoop(r, item, conn, itemID, userID, access.supportGrant != nil, revalDone)
		case <-revalDone:
		}
	}()

	// Hand the connection to the RoomManager. It owns the
	// op-log replay, fan-out, and lifecycle bookkeeping (lazy create
	// + grace-TTL reclaim). Returns when the WS closes for any reason.
	// access.canWrite gates whether the room persists+rebroadcasts
	// this peer's inbound sync frames — a read-only participant
	// (viewer / view-only guest) still receives broadcasts but its
	// own frames are dropped (TASK-265). The onRegistered callback
	// (closes `registered`) fires once the conn is in the room, so
	// revalidation only starts after SetConnWritable can find it.
	// PLAN-3578 step 2: a client that applies content-anchored patches says
	// so; only such a conn is ever sent one.
	patchCapable := r.URL.Query().Get("patch_capable") == "1"
	onRegistered := func() {
		if patchCapable {
			s.collab.SetConnPatchCapable(itemID, conn)
		}
		close(registered)
	}
	if err := s.collab.Join(itemID, conn, sinceID, contentSeq, access.canWrite, bracketCapable, onRegistered); err != nil {
		// ErrForceRefreshSent is the protocol's normal close-after-
		// notify path — the JSON frame is already on the wire and
		// the client knows what to do. Don't warn.
		if errors.Is(err, collab.ErrForceRefreshSent) {
			return
		}
		// ErrStaleSeedFenceUnavailable is an expected, retryable close (the
		// durable stale-seed boundary read failed, so we fail closed without
		// admitting the peer; Join already logged it at warn). The deferred
		// conn.Close closes the WS so the client reconnects with backoff,
		// Y.Doc intact. Don't double-warn. Per BUG-2264.
		if errors.Is(err, collab.ErrStaleSeedFenceUnavailable) {
			return
		}
		// Normal closure paths surface here as websocket.CloseError
		// values that aren't worth logging. Anything unexpected
		// (transport failure, room manager hard error) gets a warn.
		if websocket.IsUnexpectedCloseError(err,
			websocket.CloseNormalClosure,
			websocket.CloseGoingAway,
			websocket.CloseNoStatusReceived,
		) {
			slog.Warn("collab: websocket session ended unexpectedly",
				"item_id", itemID,
				"user_id", userID,
				"error", err,
			)
		}
	}
}

// collabRevalidationLoop ticks every collabMembershipRevalInterval
// while the WebSocket is open and re-runs authorizeCollabAccess. On
// access loss it sends a close frame with ClosePolicyViolation +
// "Your access to this item was revoked." and closes the conn,
// which propagates through the room manager's read loop and tears
// the session down cleanly.
//
// First fire is jittered across [0, interval) so a fleet of clients
// that all reconnected after a deploy don't synchronise their reval
// ticks and storm the auth path together.
//
// Stops when stop is closed (handler returning), so a finished
// session doesn't leak the goroutine + a long-lived ticker.
func (s *Server) collabRevalidationLoop(
	r *http.Request,
	item *models.Item,
	conn *websocket.Conn,
	itemID string,
	userID string,
	initialSupportView bool,
	stop <-chan struct{},
) {
	interval := collabMembershipRevalInterval
	supportView := initialSupportView

	// First-fire jitter: rand.Int63n is fine for spread purposes —
	// the security argument doesn't depend on unpredictability.
	first := revalFirstDelay(interval)
	timer := time.NewTimer(first)
	defer timer.Stop()

	// TASK-3365: a kick runs this same tick NOW (an access or credential
	// change was published for this user or workspace). It drains the timer
	// and fires it at once, so the tick body below is the only revalidation
	// there is; the ticker stays as the backstop for a dropped kick.
	kick, unregister := s.accessKicks().register(userID, item.WorkspaceID)
	defer unregister()

	for {
		select {
		case <-stop:
			return
		case <-kick:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(0)
		case <-timer.C:
			// The CREDENTIAL first (BUG-3007). Everything below asks what
			// the principal captured at UPGRADE time may do — `currentUser(r)`
			// — and a logout or a PAT revocation changes none of it. This is
			// the connection with WRITE access: measured still open 150s past
			// a logout and 100s past a revocation, with `/auth/me` on that
			// credential answering 401 and a control leg confirming the
			// upgrade really is authenticated (no header -> 401, bogus token
			// -> 401).
			//
			// `CloseConn` with a policy violation, matching the
			// item-disappeared branch below rather than inventing a fourth way
			// to end a collab connection.
			switch s.credentialLiveness(r) {
			case credentialInvalid:
				slog.Info("collab: credential invalidated mid-stream, closing connection",
					"item_id", itemID,
					"user_id", userID,
				)
				s.collab.CloseConn(
					itemID, conn,
					websocket.ClosePolicyViolation,
					"Your session has ended.",
				)
				return
			case credentialUnknown:
				if supportView {
					slog.Warn("collab: revalidation credential check failed for support view; closing connection",
						"item_id", itemID,
						"user_id", userID,
					)
					s.collab.CloseConn(
						itemID, conn,
						websocket.ClosePolicyViolation,
						"Support access could not be verified.",
					)
					return
				}
				// The re-check itself failed (a store error). Not a
				// revocation, so the conn stays open, but it is an errored
				// tick, so it goes READ-ONLY and skips authorization until a
				// tick succeeds (BUG-3474: this used to read as
				// valid, and the tick went on to set write from the role).
				s.collab.SuspendConnWrites(itemID, conn)
				slog.Warn("collab: revalidation credential check failed; keeping connection open, read-only",
					"item_id", itemID,
					"user_id", userID,
				)
				timer.Reset(interval)
				continue
			}
			// Re-fetch the item every tick so a mid-session move
			// (item collection changed to one the user can't see)
			// or hard-delete is honoured as an access change. The
			// snapshot captured at upgrade time isn't enough.
			fresh, ferr := s.store.GetItem(itemID)
			if ferr != nil {
				if supportView {
					slog.Warn("collab: revalidation GetItem failed for support view; closing connection",
						"item_id", itemID,
						"user_id", userID,
						"error", ferr,
					)
					s.collab.CloseConn(
						itemID, conn,
						websocket.ClosePolicyViolation,
						"Support access could not be verified.",
					)
					return
				}
				// FAIL CLOSED ON WRITE (BUG-3474): kept open, made read-only
				// until a clean tick; see the default branch below.
				s.collab.SuspendConnWrites(itemID, conn)
				slog.Warn("collab: revalidation GetItem failed; keeping connection open, read-only",
					"item_id", itemID,
					"user_id", userID,
					"error", ferr,
				)
				timer.Reset(interval)
				continue
			}
			if fresh == nil {
				slog.Info("collab: item disappeared mid-stream, closing connection",
					"item_id", itemID,
					"user_id", userID,
				)
				s.collab.CloseConn(
					itemID, conn,
					websocket.ClosePolicyViolation,
					"This item is no longer available.",
				)
				return
			}

			access, err := s.authorizeCollabAccess(r, fresh)
			switch {
			case err == nil:
				supportView = access.supportGrant != nil
				if access.supportGrant != nil {
					if recErr := s.recordSupportUse(r, access.supportGrant, models.SupportAccessKindItem, fresh.ID, itemRefOrSlug(*fresh)); recErr != nil {
						slog.Warn("collab: revalidation failed to record support use; closing connection",
							"item_id", itemID,
							"user_id", userID,
							"grant_id", access.supportGrant.ID,
							"error", recErr,
						)
						s.collab.CloseConn(
							itemID, conn,
							websocket.ClosePolicyViolation,
							"Support access could not be verified.",
						)
						return
					}
				}
				// Still authorised. Push any write-permission change
				// to the live connection so the room's per-frame gate
				// reflects the current role without a reconnect — e.g.
				// an editor demoted to viewer becomes read-only
				// (TASK-265), or a viewer promoted to editor gains
				// write. This complements the CloseConn path below,
				// which only fires when access is lost entirely.
				s.collab.SetConnWritable(itemID, conn, access.canWrite)
				// Re-arm at the regular cadence; the connect-time
				// jitter has already spread the fleet so subsequent
				// fires can be evenly spaced.
				timer.Reset(interval)

			case isAccessDenial(err):
				// Real revocation — close the conn.
				slog.Info("collab: access revoked mid-stream, closing connection",
					"item_id", itemID,
					"user_id", userID,
				)
				s.collab.CloseConn(
					itemID, conn,
					websocket.ClosePolicyViolation,
					"Your access to this item was revoked.",
				)
				return

			default:
				if supportView {
					// Support views must never stay open on a failed grant read.
					slog.Warn("collab: revalidation error for support view; closing connection",
						"item_id", itemID,
						"user_id", userID,
						"error", err,
					)
					s.collab.CloseConn(
						itemID, conn,
						websocket.ClosePolicyViolation,
						"Support access could not be verified.",
					)
					return
				}
				// Transient internal error (DB blip on GetUser /
				// grant lookup, etc.). Logging at warn so an
				// operator notices a sustained pattern, but we
				// MUST NOT close the conn — a single failed
				// query shouldn't punt every active editor.
				//
				// FAIL CLOSED ON WRITE (BUG-3474): the conn
				// stays open but goes READ-ONLY until a tick succeeds. It
				// used to keep the write permission it last had, so an
				// editor demoted while the store was failing kept writing
				// until the first clean tick. The next successful tick
				// restores write through SetConnWritable above if the role
				// still allows it. The cost is an editor briefly read-only
				// during a DB blip, which is cheaper than a demoted editor
				// writing through one. Suspended rather than demoted
				// (BUG-5364): what the editor types meanwhile is reported
				// lost at the next successful tick that finds it may still
				// write, and its tab resends it. If the tick finds it demoted,
				// the tab gets no answer and keeps the text (BUG-5524).
				s.collab.SuspendConnWrites(itemID, conn)
				// Re-arm and try again on the next tick.
				slog.Warn("collab: revalidation error; keeping connection open, read-only",
					"item_id", itemID,
					"user_id", userID,
					"error", err,
				)
				timer.Reset(interval)
			}
		}
	}
}

// isAccessDenial reports whether the given error from
// authorizeCollabAccess represents a real authorization decision
// (member removed, role demoted, item-grant revoked) versus an
// internal / transient error (DB blip on a lookup). Only access
// denials should close the live WebSocket; transient errors must
// fall through so a single failed query doesn't punt every active
// editor in the workspace.
//
// authorizeCollabAccess returns *statusError for every "we
// know they don't have access" branch, and a plain error (without
// the statusError wrap) for store / internal errors. errors.As is
// the canonical way to discriminate.
func isAccessDenial(err error) bool {
	var sErr *statusError
	return errors.As(err, &sErr)
}

// The write-first-apply-second router in handlers_items_content_route.go replaced the
// helper chain that used to live here (applyContentViaCollab / applyContentViaCollabOnce
// / directWriteFn / applyContentMaxRetries / isDeterministicWriteFailure), removed in
// PLAN-2975 unit 2.
//
// It is worth saying WHY rather than leaving a gap: that chain retried
// ErrRoomActiveDuringPrune internally and re-called ApplyExternalContent, which could
// succeed through a freshly joined applier and return nil — after which the handler's
// row write ran last, which is BUG-2840 half A. The retry budget now sits in
// settleContentRoute, above the write, where a re-decision cannot leave content in the
// document ahead of a refusal. isDeterministicWriteFailure's job — classifying the
// typed, permanent refusals — is writeTypedItemRefusal's now, and it carries that
// function's closed-set warning with it.

// statusError lets authorizeCollabAccess return a typed error that
// carries the HTTP status + payload pieces handleCollab should write.
// Keeping it private to this file — a separate utility might emerge
// once another WS handler needs the same shape.
type statusError struct {
	code    int
	kind    string
	message string
	// details, when non-nil, is written as the envelope's details object
	// (the workspace-resolution marker, BUG-3069).
	details map[string]interface{}
}

func (e *statusError) Error() string { return e.message }

func writeCollabAccessError(w http.ResponseWriter, err error) {
	var sErr *statusError
	if errors.As(err, &sErr) {
		if sErr.details != nil {
			writeError2(w, sErr.code, sErr.kind, sErr.message, sErr.details)
		} else {
			writeError(w, sErr.code, sErr.kind, sErr.message)
		}
		return
	}
	writeInternalError(w, err)
}

func newStatusError(code int, kind, message string) *statusError {
	return &statusError{code: code, kind: kind, message: message}
}

// collabAccess is the positive outcome of authorizeCollabAccess: the
// caller is admitted to the collab room (read / live-view). canWrite
// reports whether the caller may additionally PERSIST inbound Yjs
// frames — false for a workspace viewer or view-only guest, who is
// admitted as a read-only participant (keeps presence + live view,
// but the room drops its inbound sync frames). Threaded into
// RoomManager.Join and refreshed by the periodic revalidation. Per
// TASK-265.
type collabAccess struct {
	canWrite     bool
	supportGrant *models.SupportAccessGrant
}

// collabTokenWriteScopeAllowed reports whether the request's auth
// principal is permitted to WRITE, mirroring REST's per-method token
// scope gate (TokenAuth → tokenScopeAllows). The collab upgrade is a
// GET, so a read-scoped bearer token passes that method check; this
// re-applies the write-capability half so such a token can't persist
// Yjs mutations over the socket. Cookie / CLI-session and fresh-install
// principals carry no token scopes; tokenScopeAllows treats an empty
// scope string as unrestricted, so they are always allowed. Uses
// http.MethodPost as the representative mutating verb (tokenScopeAllows
// only distinguishes read verbs from write verbs). Per TASK-265.
func (s *Server) collabTokenWriteScopeAllowed(r *http.Request) bool {
	return tokenScopeAllows(TokenScopesFromContext(r.Context()), http.MethodPost, r.URL.Path)
}

// collabPrincipalGate runs item-independent checks before the item lookup so
// their refusals cannot reveal whether an item exists (BUG-4006). Keep these
// checks in authorizeCollabAccess too: open sockets revalidate through it.
func (s *Server) collabPrincipalGate(r *http.Request) error {
	if count, err := s.userCount(); err == nil && count == 0 {
		return nil
	}
	if tokenWorkspaceID(r) != "" && currentUser(r) == nil {
		return nil
	}
	user := currentUser(r)
	if user == nil {
		return newStatusError(http.StatusUnauthorized, "unauthorized", "Authentication required")
	}
	fresh, err := s.store.GetUser(user.ID)
	if err != nil {
		return err
	}
	if fresh == nil || fresh.IsApp() {
		return newStatusError(http.StatusForbidden, "forbidden", "User not found")
	}
	if fresh.IsDisabled() {
		return newStatusError(http.StatusForbidden, "forbidden", "User is disabled")
	}
	if s.emailUnverifiedBlocked(fresh) {
		return newStatusError(http.StatusForbidden, "email_not_verified",
			"Verify your email address to edit content.")
	}
	return nil
}

// authorizeCollabAccess mirrors RequireWorkspaceAccess but keyed on
// the item's workspace ID (the WS URL path doesn't carry a workspace
// slug). It checks:
//
//   - Fresh install (no users) → grant.
//   - Legacy workspace-scoped API token → grant if the token's
//     workspace matches the item's workspace.
//   - OAuth token allow-list (TASK-953) → reject when the workspace
//     isn't on the consented list, even for valid members.
//   - Authenticated user → member OR open support grant (cookie admin,
//     view-only) OR has guest grants.
//   - Item-dependent denials → the same 404 as an unknown item.
//   - Principal-only denials → 403 / 401 as appropriate.
//
// On success it returns a collabAccess describing the admission —
// including canWrite, which reports whether the caller may PERSIST
// inbound Yjs frames (mirrors the REST requireEditPermission
// predicate). A non-editor (workspace viewer / view-only guest) is
// admitted read-only (canWrite=false): it keeps live view + presence
// but its sync frames are dropped by the room. On a known denial it
// returns a zero collabAccess + *statusError; store errors surface as
// a non-statusError. TASK-265.
func (s *Server) authorizeCollabAccess(r *http.Request, item *models.Item) (collabAccess, error) {
	wsID := item.WorkspaceID

	// Workspace lookup is needed for the OAuth-allow-list slug compare.
	// GetItem still finds an item whose workspace is soft-deleted, so a
	// missing workspace answers the unknown-item 404 too (BUG-4006).
	ws, err := s.store.GetWorkspaceByID(wsID)
	if err != nil {
		return collabAccess{}, err
	}
	if ws == nil {
		return collabAccess{}, newStatusError(http.StatusNotFound, "not_found", "Item not found")
	}

	// OAuth token allow-list gate.
	if !tokenAllowedWorkspaceMatches(r.Context(), ws.Slug) {
		s.recordMCPAuthzDenial(r, "workspace_not_in_allowlist")
		return collabAccess{}, newStatusError(http.StatusNotFound, "not_found", "Item not found")
	}
	// A pinned token's workspace is compared by ID too (BUG-3982).
	if pin := tokenPinFrom(r.Context()); pin != nil && pin.ID != ws.ID {
		return collabAccess{}, newStatusError(http.StatusNotFound, "not_found", "Item not found")
	}

	// Fresh-install escape hatch. No users yet → no auth at all, so
	// the REST surface treats the caller as owner; grant write too —
	// EXCEPT a legacy workspace token still carries a scope even on a
	// zero-user instance, so a read-scoped token stays read-only here
	// too (collabTokenWriteScopeAllowed returns true for the no-token
	// anonymous setup caller, whose scopes are empty = unrestricted).
	// A count that cannot be read is not an empty instance (BUG-3334).
	if count, err := s.userCount(); err == nil && count == 0 {
		return collabAccess{canWrite: s.collabTokenWriteScopeAllowed(r)}, nil
	}

	// Legacy API token (workspace-scoped, no user context). The REST
	// middleware maps a matching workspace-scoped token to the editor
	// role, so it may write — but only if the token's SCOPE permits
	// writes (a read-scoped token is admitted read-only, mirroring REST).
	if tokenWsID := tokenWorkspaceID(r); tokenWsID != "" && currentUser(r) == nil {
		if tokenWsID == wsID {
			return collabAccess{canWrite: s.collabTokenWriteScopeAllowed(r)}, nil
		}
		// The same answer handleCollab gives a missing item (BUG-3353).
		return collabAccess{}, newStatusError(http.StatusNotFound, "not_found", "Item not found")
	}

	user := currentUser(r)
	if user == nil {
		return collabAccess{}, newStatusError(http.StatusUnauthorized, "unauthorized",
			"Authentication required")
	}

	// Re-fetch the user fresh so a mid-session role demotion is
	// reflected immediately. Mirrors sseSubscriberStillHasAccess.
	fresh, err := s.store.GetUser(user.ID)
	if err != nil {
		return collabAccess{}, err
	}
	// A bot is no collaborator (TASK-3392).
	if fresh == nil || fresh.IsApp() {
		return collabAccess{}, newStatusError(http.StatusForbidden, "forbidden", "User not found")
	}
	if fresh.IsDisabled() {
		return collabAccess{}, newStatusError(http.StatusForbidden, "forbidden", "User is disabled")
	}
	// PLAN-1933 DR-4: the collab upgrade authorizes then persists
	// incoming Yjs frames to item_yjs_updates (room.go) — a content
	// mutation reached over a GET, so the /api/v1 method gate can't
	// catch it. Reject the upgrade for an unverified cloud user before
	// any admin/membership bypass below (the write-lock applies to
	// everyone, including an unverified admin). No-op on self-host and
	// for verified users via emailUnverifiedBlocked. Uses the freshly
	// re-fetched user so an admin force-verify mid-session is honoured.
	if s.emailUnverifiedBlocked(fresh) {
		return collabAccess{}, newStatusError(http.StatusForbidden, "email_not_verified",
			"Verify your email address to edit content.")
	}
	// Workspace-level gate: membership first (membership always wins), then
	// open support grant for cookie admins (view-only: canWrite false), then
	// guest shares. A caller with no access gets the same item 404 as an
	// unknown UUID, so the refusal does not leak whether the item exists.
	isBearer := isBearerAuth(r)
	member, err := s.store.GetWorkspaceMember(wsID, fresh.ID)
	if err != nil {
		return collabAccess{}, err
	}
	hasWorkspaceLevelAccess := member != nil
	if !hasWorkspaceLevelAccess {
		// Bearer-admin (BUG-1616): membership-only stance. Skip support grants
		// and guest-grants fallback.
		if fresh.Role == "admin" && isBearer {
			s.recordMCPAuthzDenial(r, "not_a_member")
			return collabAccess{}, newStatusError(http.StatusNotFound, "not_found", "Item not found")
		}
		if ferr := s.checkSupportViewFault(); ferr != nil {
			return collabAccess{}, ferr
		}
		grant, svErr := s.store.SupportViewQ(s.store.Q(), wsID, fresh, isBearer, s.now())
		if svErr != nil {
			return collabAccess{}, svErr
		}
		if grant != nil {
			return collabAccess{canWrite: false, supportGrant: grant}, nil
		}
		hasGrants, err := s.store.UserHasGrantsInWorkspace(wsID, fresh.ID)
		if err != nil {
			return collabAccess{}, err
		}
		hasWorkspaceLevelAccess = hasGrants
	}
	if !hasWorkspaceLevelAccess {
		s.recordMCPAuthzDenial(r, "not_a_member")
		return collabAccess{}, newStatusError(http.StatusNotFound, "not_found", "Item not found")
	}

	// Compute the write decision ONCE, up front, mirroring the REST
	// edit path (requireEditPermission) EXACTLY. requireEditPermission
	// grants an editor/owner MEMBER by role FIRST — short-circuiting
	// before any grant lookup — and only falls back to
	// ResolveUserPermission for viewers/guests, so that grants can
	// OVERRIDE an insufficient base role. We must preserve that order:
	// ResolveUserPermission resolves item/collection grants BEFORE
	// membership role, so computing canWrite purely from it would let
	// an incidental `view` grant on this item/collection wrongly demote
	// a legitimate editor/owner to read-only. Members are never role
	// "guest" (guests are non-members with grants), so the role check
	// here is the analogue of requireEditPermission's
	// `role != "guest" && requireRole(r, "editor")`. The visibility
	// checks below decide READ admission to the room; canWrite decides
	// whether the admitted conn may persist inbound frames. Per TASK-265.
	//
	// TASK-3376: the role applies only inside
	// the member's collection access, exactly as in requireEditPermission
	// (memberRoleReachesCollection). Outside it, a grant decides, so a view
	// grant that admits a restricted editor to the room does not let them
	// write.
	var canWrite bool
	roleReaches := false
	if member != nil && roleLevel(member.Role) >= roleLevel("editor") {
		reaches, err := s.memberRoleReachesCollection(wsID, member, item.CollectionID)
		if err != nil {
			return collabAccess{}, err
		}
		roleReaches = reaches
	}
	if roleReaches {
		canWrite = true
	} else {
		perm, err := s.store.ResolveUserPermission(wsID, fresh.ID, item.ID, item.CollectionID)
		if err != nil {
			return collabAccess{}, err
		}
		canWrite = permissionLevel(perm) >= permissionLevel("edit")
	}
	// Token write-scope gate (mirror REST): the collab upgrade is a GET,
	// so a read-scoped bearer token (PAT / OAuth) sails past the
	// method-keyed tokenScopeAllows check in TokenAuth — but it must not
	// be able to PERSIST Yjs mutations over the socket. Downgrade to
	// read-only when the caller's token scope doesn't permit writes.
	// Non-token principals (cookie / CLI session) have empty scopes,
	// which map to "unrestricted" → no downgrade. Per TASK-265.
	if canWrite {
		canWrite = s.collabTokenWriteScopeAllowed(r)
	}

	// Item-level visibility check. Mirrors requireItemVisible +
	// guestResourceFilter without depending on middleware-set request
	// context — the WS path doesn't go through RequireWorkspaceAccess.
	//
	// Two-stage check:
	//   1. Coarse: the item's collection must be in the user's
	//      visible set. VisibleCollectionIDs returns nil for "all"
	//      access; that's the easy grant. A non-nil slice may include
	//      collections "anchored" by an item-level grant (so the
	//      collection appears in the nav even though the user only
	//      has access to a single item in it) — that's NOT enough to
	//      grant collab access to other items in the same collection.
	//   2. Strict (only when the user has item-level grants): require
	//      one of (a) full collection grant, (b) member's "specific"
	//      access list including this collection, (c) item grant on
	//      THIS exact item. Otherwise the visible-IDs hit was
	//      anchored by a sibling's grant and we must 404.
	//
	// Without the strict stage, a guest with `item:A` grant could
	// upgrade /api/v1/collab/{B} for a sibling B in the same
	// collection.
	visibleIDs, err := s.store.VisibleCollectionIDs(wsID, fresh.ID)
	if err != nil {
		return collabAccess{}, err
	}
	if visibleIDs == nil {
		return collabAccess{canWrite: canWrite}, nil // "all" access
	}
	collectionIsVisible := false
	for _, id := range visibleIDs {
		if id == item.CollectionID {
			collectionIsVisible = true
			break
		}
	}
	if !collectionIsVisible {
		return collabAccess{}, newStatusError(http.StatusNotFound, "not_found", "Item not found")
	}

	// Visible-set hit. If the user has NO item-level grants, the
	// visibility came from full collection access (member's "specific"
	// access list, or a full collection grant) — grant access to any
	// item in the collection.
	collGrants, itemGrants, err := s.store.ListUserGrants(wsID, fresh.ID)
	if err != nil {
		return collabAccess{}, err
	}
	if len(itemGrants) == 0 {
		return collabAccess{canWrite: canWrite}, nil
	}

	// User has item grants. The visible-set hit may have been anchored
	// by a sibling item's grant, so we need a strict check.

	// (a) Full collection grant on this collection.
	for _, g := range collGrants {
		if g.CollectionID == item.CollectionID {
			return collabAccess{canWrite: canWrite}, nil
		}
	}

	// (b) Member's "specific" access list including this collection.
	// guestResourceFilter only consults this branch for non-guests.
	if member != nil {
		memberColls, err := s.store.GetMemberCollectionAccess(wsID, fresh.ID)
		if err != nil {
			return collabAccess{}, err
		}
		for _, id := range memberColls {
			if id == item.CollectionID {
				return collabAccess{canWrite: canWrite}, nil
			}
		}
	}

	// (c) Item-level grant on this exact item.
	for _, g := range itemGrants {
		if g.ItemID == item.ID {
			return collabAccess{canWrite: canWrite}, nil
		}
	}

	// Visibility was anchored by a sibling grant — 404, mirroring
	// requireItemVisible's "don't leak existence" pattern.
	return collabAccess{}, newStatusError(http.StatusNotFound, "not_found", "Item not found")
}
