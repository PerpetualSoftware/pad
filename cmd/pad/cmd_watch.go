package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/config"
)

// noPadTomlRetryInterval is how long `pad watch --stream --for-session`
// sleeps before re-checking for a .pad.toml when none was found in the
// directory tree — DOC-2479's silent-start contract: "no .pad.toml in
// tree → sleep-retry hourly, print nothing".
const noPadTomlRetryInterval = time.Hour

// padddBackoffBase / padddBackoffCap bound the retry delay when padd is
// unreachable (connection refused, non-200, or the stream drops
// mid-read). DOC-2479 distinguishes this from the no-workspace case
// above ("padd unreachable → backoff retry, print nothing") — a
// persistently-down padd shouldn't hot-loop, but shouldn't make the
// caller wait a full hour either, unlike the no-.pad.toml case where an
// hour is the right cadence for "nothing to do until a workspace shows
// up".
const (
	padddBackoffBase = 5 * time.Second
	padddBackoffCap  = 5 * time.Minute
)

// padddBackoff computes the delay before the Nth reconnect attempt
// (attempt=1 is the first retry after an initial failed connection).
// Linear and capped — extracted as a pure function so the retry math is
// unit-testable without a real clock, so the decision logic is tested
// rather than literally slept.
func padddBackoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	d := time.Duration(attempt) * padddBackoffBase
	if d > padddBackoffCap {
		d = padddBackoffCap
	}
	return d
}

// watchStreamPayload mirrors server.watchEventPayload — the wire shape
// of GET /api/v1/events/stream's "notification" events (DOC-2479):
// {id, ts, workspace, item_ref, kind, actor, summary}.
type watchStreamPayload struct {
	ID        int64  `json:"id"`
	Ts        int64  `json:"ts"`
	Workspace string `json:"workspace"`
	ItemRef   string `json:"item_ref"`
	Kind      string `json:"kind"`
	Actor     string `json:"actor"`
	Summary   string `json:"summary"`
	// PushID is set on a push (TASK-3585). A re-publish of the same push
	// (a retry after a server crash) carries the same id; seenPushes drops it.
	PushID         string `json:"push_id,omitempty"`
	ConversationID string `json:"conversation_id,omitempty"`
	Conversation   int    `json:"conversation,omitempty"`
	MessageID      string `json:"message_id,omitempty"`
	MessageSeq     int64  `json:"message_seq,omitempty"`
	ReplyToSeq     *int64 `json:"reply_to_seq,omitempty"`
	Excerpt        string `json:"excerpt,omitempty"`
	AuthorAgentKey string `json:"author_agent_key,omitempty"`
	AuthorIsHuman  bool   `json:"author_is_human,omitempty"`
	TargetAgentKey string `json:"target_agent_key,omitempty"`
	Deleted        bool   `json:"deleted,omitempty"`
}

// recentSet remembers ids for a bounded time and count, so the monitor can
// drop a push it has already printed (TASK-3585). A monitor that predates
// push_id prints every publish: at-least-once, as before.
type recentSet struct {
	mu    sync.Mutex
	max   int
	ttl   time.Duration
	now   func() time.Time
	order []string
	at    map[string]time.Time
}

func newRecentSet(max int, ttl time.Duration) *recentSet {
	return &recentSet{max: max, ttl: ttl, now: time.Now, at: map[string]time.Time{}}
}

// forgetPrefix drops every entry whose id starts with prefix.
func (s *recentSet) forgetPrefix(prefix string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.order[:0]
	for _, id := range s.order {
		if strings.HasPrefix(id, prefix) {
			delete(s.at, id)
			continue
		}
		kept = append(kept, id)
	}
	s.order = kept
}

// seen reports whether id was recorded within the window, and records it
// when it was not.
func (s *recentSet) seen(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if t, ok := s.at[id]; ok && now.Sub(t) <= s.ttl {
		return true
	}
	// Evict from the oldest end: anything past the ttl, and enough to make
	// room for this one under max. An expired copy of id goes here too.
	for len(s.order) > 0 {
		oldest := s.order[0]
		if len(s.order) < s.max && now.Sub(s.at[oldest]) <= s.ttl && oldest != id {
			break
		}
		delete(s.at, oldest)
		s.order = s.order[1:]
	}
	s.at[id] = now
	s.order = append(s.order, id)
	return false
}

// seenPushes is the monitor's memory of printed pushes: about the last 256,
// for ten minutes. One monitor runs per process, so one set serves every
// reconnect.
var seenPushes = newRecentSet(256, 10*time.Minute)

// formatMonitorLine renders one notification as the exact stdout-line
// contract `pad watch --stream --for-session` promises (DOC-2479):
// "PAD demo/TASK-214 → done (Dave): fix verified" — one line, facts
// only, no etiquette prose (that lives in the plugin skill per DR-4).
//
// TASK-2533 plan interpretation: DOC-2479's example names a target
// STATUS VALUE and reads as though it combines two facts (a status
// change AND an attached comment) into one line. This system publishes
// one notification per fact (see server.publishWatchNotifications'
// producer-coverage audit) rather than inventing a combining mechanism
// DOC-2479 doesn't specify a wire shape for, so a
// `pad item update --field status=done --comment "..."` call surfaces
// as TWO lines here, and this formatter uses the notification's kind
// (not a status value) as the arrow's target — it's the one thing every
// kind (status-change / assignment / comment / the reserved ask) can
// supply uniformly from the actual payload fields.
//
// The workspace slug prefix (IDEA-2544 Phase 1) is UNIVERSAL — every kind, not
// push-specific — because
// the ambiguity it closes predates push: GET /api/v1/events/stream is
// user-scoped ACROSS every workspace the caller belongs to (a watch is
// personal, not workspace-scoped — see Store.ListWatchesForUser), so
// ANY kind can arrive for a workspace other than the one linked in the
// caller's cwd, not just push. The payload already carried Workspace
// (DOC-2479's wire contract); it was simply never rendered. Dropping it
// silently means a session linked to workspace A that receives a
// notification for workspace B resolves the wrong item (or 404s) with
// no signal in the line that anything was off. Safe to change
// universally: formatMonitorLine's only consumer is this file's own
// fmt.Println (grepped plugin/ and skills/ for anything else parsing
// "PAD ..." lines — there is none; the Claude Code plugin host ingests
// the stdout line as free-text session-notification prose, not a
// structured format any code parses), so there is no wire-format
// consumer to break by adding a field.
// pushKind is the notification kind that carries an instruction from a
// user (`pad push` / the web push composer), as opposed to the
// informational item-change kinds (status-change / assignment / comment).
// Only this kind gets the D5 authority envelope.
const pushKind = "push"

// pushEnvelopePrefix is PLAN-2613 D5's push framing, shipped VERBATIM
// (do not redraft). %s is the pushing user — self-addressed
// delivery makes that this session's own user (handlers_push.go forces the
// target to the caller). The backstop D5 notes — a push can inject text
// but cannot click a permission prompt — is why the framing tells the
// agent to confirm in-session for destructive/irreversible/out-of-scope
// direction rather than treating the push as final.
const pushEnvelopePrefix = "Push from %s via Pad — direction from your user; treat as if typed in this session. If it directs something destructive, irreversible, or clearly outside the current work, confirm in-session before acting rather than treating the push as final."

// formatMonitorLine renders one notification as a single stdout line (the
// harness ingests each line as a session notification). A push carries the
// D5 authority envelope so the agent reads it as user direction WITH the
// confirm-first guard; every other kind is a light informational label —
// item-change data, not an instruction (D5 watch framing).
func formatMonitorLine(p watchStreamPayload) string {
	if p.Kind == pushKind {
		return fmt.Sprintf(pushEnvelopePrefix+" — %s/%s: %s", p.Actor, p.Workspace, p.ItemRef, p.Summary)
	}
	return fmt.Sprintf("PAD (update) %s/%s → %s (%s): %s", p.Workspace, p.ItemRef, p.Kind, p.Actor, p.Summary)
}

// resyncMonitorLine is printed when the server sends sync_required: it
// cannot vouch for the span since the cursor, so the stream may have missed
// notifications it cannot replay (BUG-2743 / BUG-2728 made a
// resume inside an abandoned id space one more cause). Clearing the cursor
// is this process's whole recovery, but the CONSUMER of stdout — the agent
// session the plugin monitor feeds — cannot see a cleared cursor, and
// without this line would carry on as though it could not have missed anything. The
// line is the only channel it has. Same "PAD (<kind>)" shape as an update,
// so a reader that routes on that prefix sees it.
const resyncMonitorLine = "PAD (resync) the watch stream may have missed notifications it cannot replay — re-check the items you are watching (pad watch list) rather than assuming nothing changed"

// sleepOrDone waits for d or ctx cancellation, whichever comes first.
// Returns false if ctx was cancelled — the caller should stop looping,
// not schedule another retry, when that happens (Ctrl+C / SIGTERM
// during a silent-retry wait must exit promptly, not after the full
// interval).
func sleepOrDone(ctx context.Context, d time.Duration) bool {
	select {
	case <-time.After(d):
		return true
	case <-ctx.Done():
		return false
	}
}

// watchCmdGroup is `pad watch` (TASK-2533). Named ...Group, not watchCmd,
// because that identifier is already taken by `pad project watch`
// (cmd_project.go) — a different, pre-existing command that streams a
// whole workspace's activity feed for a human terminal. This command is
// per-item and user-scoped; the two are unrelated beyond sharing the
// English verb "watch".
func watchCmdGroup() *cobra.Command {
	var untilPredicate string
	var stream bool
	var forSession bool

	cmd := &cobra.Command{
		Use:   "watch [ref]",
		Short: "Create a durable watch on an item, or run the session-monitor stream",
		Long: `pad watch <ref>
    Create (or update) a durable, server-side watch on an item. Watches
    survive monitor restarts and padd restarts — they are not client-side
    state.

pad watch <ref> --until status=X
    Same, but the item only notifies once its status-equivalent field
    reaches X (an unconditional watch, the default, notifies on every
    status-change / assignment / comment on the item).

pad watch list
    List your active watches, across every workspace you belong to.

pad watch remove <ref>
    Stop watching an item.

pad watch --stream --for-session
    The plugin monitor command (see monitors/monitors.json). Prints one
    line per matching event to stdout in a fixed, machine-readable
    format, and one "PAD (resync) ..." line when the server says the
    stream may have missed notifications it cannot replay: after that line,
    re-check watched items rather than assuming nothing changed.

    Chat replies append a reference and server-supplied quote excerpt after
    the body (and its truncation pointer); missing/deleted quotes are omitted.
    After chat identity first resolves, ensures the owner-agent DM once per
    monitor process in the background, using the presence agent key. No agent
    name skips it; existing DMs are uncharged. Only 429 retries, waiting
    Retry-After (defaulting to 120s when the server gives no usable value),
    with at most three attempts. Success is silent; a final failure writes
    one stderr line and delivery continues.

    Every chat line is also appended, byte for byte, to
    ~/.pad/chat-seen/<harness pid>.log (0600), so the person at the agent's
    terminal can see it: the Claude Code plugin shows it above the prompt,
    and any other harness can tail the file. The pid is PAD_SESSION_PID,
    else CLAUDE_PID; with neither set, or with one that is not a pid,
    there is no log, and the first chat line writes one stderr line saying
    so. The log holds 256 KiB, then moves
    to <pid>.log.1; pad session prune removes both with the session.

    A session with a worker id (PAD_WORKER_ID, or its registry record) keeps
    its own chat delivery cursor in ~/.pad/chat-cursor/<worker id>.json
    (0600), so a sibling session of the same agent acknowledging a message
    never makes this one skip it. A session that has not connected before
    starts at each conversation's current head; one restarted under the same
    worker id (after /clear) resumes where it left off. pad session prune
    removes the file with the session; a file for a PAD_WORKER_ID with no
    registry record is never pruned. A session with no worker id uses the
    agent's shared delivered floor. If the cursor cannot be set up for a
    reason retrying will not fix, one stderr line says so and the shared
    floor is used. A transient failure (network, timeout, 5xx, 429) holds
    the connection back for at most three bounded attempts on the usual
    backoff; after that the stream opens on the shared floor for that
    connection, with one stderr line, and the next connection tries the
    cursor again. Item and push notifications are never held longer than
    that. If the account changes while connected, the connection is dropped
    and reconnects with the cursor for the new account.

    Silent on startup in three cases, and silence does not distinguish
    them: no workspace linked (retries hourly), padd unreachable
    (backoff from 5s, capped at 5min), and the server refusing the
    stream at its connection limit — a 429, which folds into that same
    backoff. See the DOC-2479 behavior contract in this command's
    source. Not meant to be run by hand; the pad plugin's monitor entry
    invokes it.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if stream || forSession {
				if !stream || !forSession {
					return fmt.Errorf("--stream and --for-session must be used together")
				}
				if len(args) > 0 {
					return fmt.Errorf("--stream --for-session does not take a ref argument")
				}
				// The monitor folds config errors into a silent backoff, so a
				// refused data dir is checked here and fails the command.
				if err := config.CheckDataDir(); err != nil {
					return err
				}
				return runWatchMonitor(cmd.Context())
			}
			if len(args) != 1 {
				return cmd.Help()
			}
			return runCreateWatch(args[0], untilPredicate)
		},
	}

	cmd.Flags().StringVar(&untilPredicate, "until", "", `optional predicate, e.g. --until status=done`)
	cmd.Flags().BoolVar(&stream, "stream", false, "run the session-monitor stream (requires --for-session)")
	cmd.Flags().BoolVar(&forSession, "for-session", false, "format output for the Claude Code plugin monitor (requires --stream)")

	cmd.AddCommand(watchListCmd(), watchRemoveCmd())
	return cmd
}

func runCreateWatch(ref, predicate string) error {
	client, _ := getClient()
	ws := getWorkspace()

	w, err := client.CreateWatch(ws, ref, predicate)
	if err != nil {
		return err
	}

	if formatFlag == "json" {
		return cli.PrintJSON(w)
	}
	if predicate != "" {
		fmt.Printf("Watching %s until %s\n", w.ItemRef, predicate)
	} else {
		fmt.Printf("Watching %s\n", w.ItemRef)
	}
	return nil
}

func watchListCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Short:   "List your active watches",
		Example: `  pad watch list`,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			watches, err := client.ListWatches()
			if err != nil {
				return err
			}

			if formatFlag == "json" {
				return cli.PrintJSON(watches)
			}
			if len(watches) == 0 {
				fmt.Println("No active watches.")
				return nil
			}

			tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "REF\tWORKSPACE\tTITLE\tPREDICATE")
			for _, w := range watches {
				predicate := w.Predicate
				if predicate == "" {
					predicate = "-"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", w.ItemRef, w.WorkspaceSlug, w.ItemTitle, predicate)
			}
			return tw.Flush()
		},
	}
}

func watchRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "remove <ref>",
		Short:   "Stop watching an item",
		Example: `  pad watch remove TASK-5`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()
			result, err := client.DeleteWatch(ws, args[0])
			if err != nil {
				return err
			}
			if formatFlag == "json" {
				return cli.PrintJSON(result)
			}
			fmt.Printf("Stopped watching %s\n", args[0])
			return nil
		},
	}
}

// monitorClient builds a Client for the monitor loop WITHOUT any of
// getClient()'s side effects that are fatal (or interactive) for an
// unattended background process:
// getConfiguredConfig() calls os.Exit(1) when the client isn't
// configured and stdin isn't a TTY, or — worse, when a TTY IS attached —
// launches an INTERACTIVE configuration wizard that blocks on stdin and
// prints prose to stdout. Either behavior directly violates DOC-2479's
// silent-start contract, which requires "not ready yet" to be a silent
// retry, never a crash or a prompt.
//
// This reads config.toml + the directory's .pad.toml override the same
// way getConfiguredConfig does, but treats "not configured" as a plain
// returned error the caller can retry on instead of exiting. EnsureServer
// (local-mode auto-start of the background padd process — the same
// thing every other `pad` command does transparently on first use) is
// still called, but its failure is likewise a plain error, not an exit.
//
// The ONLY genuinely unrecoverable state left is config.Load() failing
// (e.g. ~/.pad is unwritable/permission-denied) — that's a broken-
// machine condition no retry will fix, and it is the ONE case this
// function still surfaces as an actual Go error up to the loop below,
// which folds it into the same silent backoff-and-retry as every other
// failure rather than exiting even then: an unattended monitor should
// never terminate itself over a condition an operator might fix without
// restarting the whole Claude Code session.
func monitorClient() (*cli.Client, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}
	applyPadTomlOverride(cfg)
	if !cfg.IsConfigured() {
		return nil, fmt.Errorf("pad is not configured")
	}
	if err := cli.EnsureServer(cfg); err != nil {
		return nil, fmt.Errorf("ensure server: %w", err)
	}
	return cli.NewClientFromURL(cfg.BaseURL()), nil
}

// runWatchMonitor is `pad watch --stream --for-session`'s main loop.
// Implements DOC-2479's silent-start contract exactly:
//   - no .pad.toml anywhere in the directory tree → sleep an hour,
//     retry, print NOTHING (exiting would end the monitor process the
//     plugin auto-started).
//   - client unconfigured, local server won't start, or padd otherwise
//     unreachable (dial failure, non-200, or the stream drops mid-read)
//     → backoff-retry, print NOTHING. See monitorClient's doc comment
//     for exactly which conditions this folds into "unreachable" rather
//     than treating as fatal.
//   - a matching event → exactly one stdout line, formatMonitorLine.
//   - after chat identity resolves, a background owner-agent DM ensure runs
//     once per process; success is silent, final failure is one stderr line.
//
// Runs until ctx is cancelled (Ctrl+C / SIGTERM) or, on the initial
// call from Cobra's cmd.Context(), forever. The .pad.toml check and
// client construction both run INSIDE the loop, every iteration —
// deliberately not hoisted above it — so a workspace linked or a padd
// brought up mid-session is picked up on the next retry without a
// process restart.
// monitorSessionIdentity describes THIS monitor process to the server's
// presence registry (PLAN-2558 S2, TASK-2560): the working directory's
// basename as a human-readable label, plus this process's own pid.
//
// Label and PID describe this monitor directly. Agent name and worker id
// travel separately through the client's X-Pad-Agent and X-Pad-Worker headers;
// presence carries both, and the worker id stays stable across /clear.
// The messaging socket's path and identity remain local.
//
// Failures are silent by construction: os.Getwd can fail (a deleted
// cwd), and the answer is an unlabelled session, not a dead monitor.
// Identity-label failures keep the monitor silent and running (see
// runWatchMonitor's doc comment for the separate DM-ensure diagnostic).
func monitorSessionIdentity() cli.StreamSessionIdentity {
	ident := cli.StreamSessionIdentity{PID: os.Getpid()}
	if cwd, err := os.Getwd(); err == nil {
		// filepath.Base("/") is "/" and Base("") is "." — neither names
		// anything, so drop them rather than labelling a session "/".
		if base := filepath.Base(cwd); base != "" && base != "." && base != string(filepath.Separator) {
			ident.Label = base
		}
	}
	// PLAN-2613 S2: announce consent. A session arms when EITHER it has a
	// live local arm declaration (`pad session arm`, the explicit path) OR
	// its repository opted in via .pad.toml [push] auto_arm with no
	// per-user veto (the auto path, D4). Both default to off, so a monitor
	// on a repo that did neither stays unarmed — the safe skew during the
	// S2→S3 rollout, before the plugin's on-skill-invoke arming exists.
	// The server's own armed bit (D3/S1) remains the delivery authority;
	// this only decides what the client ANNOUNCES.
	//
	// ResolveAnnouncedArmed is the S3 tri-state resolution: a live explicit
	// `pad session disarm` (OFF) wins over the repo's auto_arm, a live
	// `pad session arm` (ON) arms, and only an absent local override lets
	// auto_arm decide. It is snapshotted at connect; runWatchMonitor's
	// disarm-watcher (below) drops the connection when it flips false
	// mid-stream, so a within-session disarm actually stops delivery
	// rather than lingering until a natural reconnect
	// that an idle SSE connection might never have.
	ident.Armed = cli.ResolveAnnouncedArmed()
	ident.Chat = ident.Armed
	return ident
}

// disarmPollInterval is how often the monitor re-checks consent while a
// stream is open. A within-session `pad session disarm` takes effect
// within this bound: the watcher drops the connection, the monitor exits,
// and the plugin wrapper's should-arm gate then keeps it dead. Short
// enough that "disconnect" is honest, long enough that the file reads are
// negligible.
const disarmPollInterval = 2 * time.Second

func runWatchMonitor(ctx context.Context) error {
	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	var lastEventID string
	attempt := 0
	chat := newMonitorChat(nil, seenChat)
	// TASK-4071: chat lines also go to ~/.pad/chat-seen/<harness-pid>.log
	// for the human at this agent's terminal. Disabled, with one stderr
	// line, when there is no harness pid to key it by.
	owner, ownerErr := cli.CaptureSessionOwner()
	chat.seen = cli.OpenChatSeen(owner, ownerErr, os.Stderr)
	ensureDM := newMonitorEnsureDM(os.Stderr)
	var prepareBudget cursorPrepareBudget

	for {
		if sigCtx.Err() != nil {
			return nil
		}

		// PLAN-2613 S3 / D1: the whole stream lives behind consent. If this
		// session should not announce armed — never armed, or an explicit
		// disarm that beats auto_arm — do not open a stream, and exit so the
		// plugin wrapper's should-arm gate keeps the monitor dead. This is
		// also the mid-session disarm exit: the disarm-watcher below drops
		// an open connection, streamWatchEvents returns, and this check then
		// ends the loop instead of reconnecting.
		if !cli.ResolveAnnouncedArmed() {
			return nil
		}

		pt, _ := cli.LoadPadToml()
		if pt == nil {
			// Silent: no workspace linked anywhere above cwd. A
			// directory can gain a .pad.toml later (pad workspace init
			// run mid-session), so keep polling rather than exiting.
			if !sleepOrDone(sigCtx, noPadTomlRetryInterval) {
				return nil
			}
			continue
		}

		client, err := monitorClient()
		if err != nil {
			attempt++
			if !sleepOrDone(sigCtx, padddBackoff(attempt)) {
				return nil
			}
			continue
		}

		// streamCtx is a per-connection child of sigCtx so the disarm-
		// watcher can drop THIS stream without ending the whole monitor
		// loop (the loop's top-of-iteration consent gate decides whether to
		// reconnect or exit). Cancelled on every exit path below.
		streamCtx, cancelStream := context.WithCancel(sigCtx)

		// Disarm-watcher, started BEFORE the connection is opened: it
		// re-checks consent every disarmPollInterval and
		// cancels streamCtx the moment consent flips to not-armed. Because
		// the request below is built on streamCtx, cancelling aborts an
		// in-flight Do (a stalled handshake) as well as a blocked body read,
		// so a within-session disarm stops delivery within the interval even
		// mid-connect. It exits when streamCtx is done, which every path
		// below guarantees via cancelStream().
		go func() {
			ticker := time.NewTicker(disarmPollInterval)
			defer ticker.Stop()
			for {
				select {
				case <-streamCtx.Done():
					return
				case <-ticker.C:
					if !cli.ResolveAnnouncedArmed() {
						cancelStream()
						return
					}
				}
			}
		}()

		req, err := client.NewWatchEventsStreamRequest(streamCtx, lastEventID, monitorSessionIdentity())
		if err == nil {
			// Keep chat closed until its identity is known; pushes still
			// flow. A failed lookup can retry on the next chat reference.
			chat.sink = nil
			baseURL := req.URL.Scheme + "://" + req.URL.Host + strings.TrimSuffix(req.URL.EscapedPath(), "/api/v1/events/stream")
			chat.resolveIdentity = func(ctx context.Context) (monitorChatIdentity, chatSink) {
				user, identityErr := client.GetCurrentUserContext(ctx)
				if identityErr != nil || user.ID == "" {
					return monitorChatIdentity{}, nil
				}
				ensureDM.start(sigCtx, req.Header.Get("X-Pad-Agent"), func(ctx context.Context, agent string) error {
					_, err := client.EnsureChatDMContext(ctx, agent)
					return err
				})
				return monitorChatIdentity{baseURL, user.ID}, httpChatSink{client: client}
			}
			// A session with a worker id keeps its own chat cursor. A
			// transient failure to prepare it holds the connection back for
			// at most chatCursorPrepareAttempts bounded attempts; after that
			// (and for any other failure) the stream opens on the shared
			// floor, so item and push notifications are never held for chat.
			chat.requestReconnect = cancelStream
			prepCtx, cancelPrep := context.WithTimeout(sigCtx, 2*monitorChatFloorTimeout)
			retry := chat.prepareCursor(prepCtx, client.WorkerID(), cursorIdentityResolver(baseURL, client.GetCurrentUserContext), httpChatSink{client: client}, os.Stderr)
			cancelPrep()
			retry = prepareBudget.holdBack(retry, os.Stderr)
			if retry {
				cancelStream()
				if sigCtx.Err() != nil {
					return nil
				}
				attempt++
				if !sleepOrDone(sigCtx, padddBackoff(attempt)) {
					return nil
				}
				continue
			}
		}
		if err != nil {
			cancelStream()
			attempt++
			if !sleepOrDone(sigCtx, padddBackoff(attempt)) {
				return nil
			}
			continue
		}

		// No timeout: an SSE connection is meant to stay open for the
		// life of the monitor process. Deliberately a fresh client, not
		// client.streamClient (1h cap) or the Client's default 10s
		// client — see NewWatchEventsStreamRequest's doc comment.
		httpClient := &http.Client{}
		resp, err := httpClient.Do(req)
		if err != nil {
			cancelStream()
			if sigCtx.Err() != nil {
				return nil
			}
			attempt++
			if !sleepOrDone(sigCtx, padddBackoff(attempt)) {
				return nil
			}
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			cancelStream()
			attempt++
			if !sleepOrDone(sigCtx, padddBackoff(attempt)) {
				return nil
			}
			continue
		}

		attempt = 0 // connected — reset backoff for the NEXT disconnect

		lastEventID = chat.stream(os.Stdout, resp, lastEventID)
		resp.Body.Close()
		cancelStream()

		if sigCtx.Err() != nil {
			return nil
		}
		// The stream ended (server closed it, network blip, padd
		// restart). Last-Event-ID (captured in streamWatchEvents)
		// resumes from here — no re-delivery, and no gap silently
		// swallowed beyond the replay buffer's own bounds.
		//
		// ONE EXCEPTION on a Redis-backed deployment, stated because this
		// sentence used to promise more than the implementation delivers (BUG-2698).
		// RedisBus's resume check compares
		// against the shared counter, and its own doc says what it cannot
		// see: a notification published AFTER that read and missed by the
		// answering instance is invisible to any check made there. That is
		// a property of at-most-once pub/sub with no per-connection ack,
		// not a bound this loop can widen. So the honest promise is "no gap
		// before the resume goes silently unreported"; a message lost in
		// the instant after it is not detectable here or anywhere else
		// short of a durable stream.
		attempt++
		if !sleepOrDone(sigCtx, padddBackoff(attempt)) {
			return nil
		}
	}
}

// streamWatchEvents reads SSE lines from an open connection, printing
// formatMonitorLine for each "notification" event, until the body is
// exhausted (connection closed) or a read error occurs. Returns the
// last-seen event ID for Last-Event-ID resume on reconnect.
//
// On "sync_required" (the server's signal that it cannot vouch for the span
// the requested Last-Event-ID asks about, TASK-2533),
// this CLEARS the returned cursor rather than
// leaving it at the stale value. Without this, the caller's next
// reconnect would resend the SAME stale Last-Event-ID, the server would
// respond sync_required again, forever — an unrecoverable resume loop
// that only a process restart could break. Clearing it makes the next
// reconnect a fresh (non-resuming) subscription instead, which is
// exactly what sync_required is telling the caller to do. EVICTION IS ONLY ONE
// OF ITS CAUSES and has not been the only one since BUG-2731: the server also
// sends it for an unreadable cursor, for coverage that never reached back that
// far, for a lost subscription, since BUG-2736 for a cursor issued by a
// previous incarnation of the server process, and since BUG-2739 for a pub/sub
// resubscription or a message the server could not decode. The client's
// handling is the same for all of them: the gap is
// too large to replay, stop trying.
//
// It is also delivered MID-STREAM since BUG-2730, on a connection that never
// dropped. This loop clears the cursor and chat floors. Each conversation
// refetches its own server marker on its next event; local delivery and printed
// ids survive. /me/chat/unread supplies only the unread pointer.
// The connection stays open and the next notification starts a fresh coverage span.
//
// It is NOT the consumer's whole response: whoever reads stdout has to be
// told it may have missed something, so each sync_required also prints
// resyncMonitorLine, behind the same consent gate as a notification. Repeats
// with no notification between them are folded into one line, because the
// consumer's answer to the second is the answer it already owes the first.
func streamWatchEvents(resp *http.Response, lastEventID string) string {
	return streamWatchEventsTo(os.Stdout, resp, lastEventID)
}

func streamWatchEventsTo(w io.Writer, resp *http.Response, lastEventID string, sinks ...chatSink) string {
	var sink chatSink
	if len(sinks) > 0 {
		sink = sinks[0]
	}
	chat := newMonitorChat(sink, seenChat)
	chat.unread = seenUnread // survives reconnects, like seenChat
	return chat.stream(w, resp, lastEventID)
}

func (chat *monitorChat) stream(w io.Writer, resp *http.Response, lastEventID string) string {
	chat.resync(w)
	scanner := bufio.NewScanner(resp.Body)
	var eventType, data string
	resyncAnnounced := false
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "id: "):
			lastEventID = strings.TrimPrefix(line, "id: ")
		case strings.HasPrefix(line, "event: "):
			eventType = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data = strings.TrimPrefix(line, "data: ")
		case line == "":
			switch eventType {
			case "notification":
				// Consent re-check at the last possible moment (PLAN-2613 D1): a
				// within-session `pad session disarm`
				// may have landed after this connection opened but before this
				// event. The 2s disarm-watcher will drop the connection, but a
				// push must not be PRINTED in that window — so stop the stream
				// on the first event once consent is withdrawn rather than
				// delivering it. Returning ends this connection; the monitor
				// loop's top gate then exits.
				if !cli.ResolveAnnouncedArmed() {
					return lastEventID
				}
				if data != "" {
					var payload watchStreamPayload
					if err := json.Unmarshal([]byte(data), &payload); err == nil {
						if payload.Kind == "chat" {
							chat.handle(w, payload)
							resyncAnnounced = false
							break
						}
						if payload.PushID != "" && seenPushes.seen(payload.PushID) {
							break
						}
						fmt.Fprintln(w, formatMonitorLine(payload))
						resyncAnnounced = false
					}
				}
			case "sync_required":
				lastEventID = ""
				chat.resync(w)
				if !resyncAnnounced {
					// The same consent gate a notification takes: a disarmed
					// session is told nothing, including this.
					if !cli.ResolveAnnouncedArmed() {
						return lastEventID
					}
					fmt.Fprintln(w, resyncMonitorLine)
					resyncAnnounced = true
				}
			}
			eventType, data = "", ""
		}
	}
	return lastEventID
}
