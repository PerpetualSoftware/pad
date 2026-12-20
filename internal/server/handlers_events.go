package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/PerpetualSoftware/pad/internal/events"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

// sseKeepaliveInterval is how often we write a comment line to an
// otherwise-idle SSE stream so (a) intermediate proxies/LBs don't
// idle the connection out, and (b) the kernel-level TCP keep-alive
// has traffic to ride. Must land well inside the http.Server's
// IdleTimeout (httpIdleTimeout in server.go) — the init() guard
// below enforces 3 × keepalive < IdleTimeout so a couple of dropped
// writes don't slip past the deadline.
//
// Bumping this past httpIdleTimeout / 3 without bumping
// httpIdleTimeout in lockstep is a programming error caught at
// process start, not at runtime. BUG-1532.
const sseKeepaliveInterval = 30 * time.Second

func init() {
	if 3*sseKeepaliveInterval >= httpIdleTimeout {
		panic(fmt.Sprintf(
			"invariant violated: 3 × sseKeepaliveInterval (%s) must be < httpIdleTimeout (%s); "+
				"bump httpIdleTimeout in server.go or reduce sseKeepaliveInterval. BUG-1532.",
			3*sseKeepaliveInterval, httpIdleTimeout))
	}
}

// handleSSE streams Server-Sent Events for a workspace.
// GET /api/v1/events?workspace=<slug>
//
// Supports Last-Event-ID: when a client reconnects with a Last-Event-ID header
// (set automatically by the browser's EventSource), the server replays any
// missed events from its in-memory replay buffer before entering the live
// stream.
//
// When this instance CANNOT VOUCH for the span the client is asking about it
// sends a "sync_required" event instead, and clears the client's cursor along
// with it so the next reconnect starts fresh. Since BUG-2731 that covers more
// than the historical evicted-buffer case: a buffer whose coverage starts
// above the cursor, no buffer at all (a cold start, a restart, a scale-up, or
// simply the first connection to this workspace on this instance), a workspace
// whose subscription was stopped or reconnected, and a cursor this handler
// could not parse. pad_event_resume_gaps_total counts them; the bus decides
// most, and from here they are one answer.
//
// An ID-space reset reaches the same answer since BUG-2736: the Redis bus
// carries a generation, so a restarted counter is detected and every buffer
// dropped. What stays silent is narrower — a phase-1 publisher, whose messages
// carry no generation at all.
//
// Since BUG-2730 a client can also be told sync_required MID-STREAM, on a
// connection that never reconnected. That population is separate:
// pad_event_midstream_resyncs_total, not the counter named above.
func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	// SSE requires the event bus
	if s.events == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "Event streaming is not available")
		return
	}

	// Resolve workspace
	slug := r.URL.Query().Get("workspace")
	// TASK-2197: a client that asks for it gets each keepalive as a named
	// `heartbeat` event instead of a comment. EventSource never surfaces a
	// comment, so without this a client cannot tell a quiet stream from a
	// silently dead one. Opt-in, because `pad project watch` reads this same
	// stream and an older CLI would report an event kind it does not know;
	// without the parameter the bytes are unchanged.
	heartbeatEvents := r.URL.Query().Get("heartbeat") == "1"
	if slug == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "workspace query parameter is required")
		return
	}

	// A workspace-pinned token streams its own workspace only (BUG-3982),
	// refused before the name is resolved so the answer is the same for a
	// workspace that does not exist, one the user is not in, and one they
	// are in.
	if pin := tokenPinFrom(r.Context()); pin != nil && !s.pinAdmitsWorkspaceRef(pin, slug) {
		writeTokenWorkspaceDenied(w, r)
		return
	}

	ws, err := s.resolveWorkspace(slug, currentUser(r), isBearerAuth(r))
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if ws == nil {
		writeWorkspaceNotFound(w, "Workspace not found")
		return
	}

	// Verify workspace access for legacy API tokens (no user context).
	// User-based access is checked by resolveWorkspace above, but
	// legacy tokens store the workspace ID in context — verify it matches.
	if currentUser(r) == nil {
		tokenWsID := tokenWorkspaceID(r)
		if tokenWsID != "" && tokenWsID != ws.ID {
			// Indistinguishable from a missing workspace (BUG-3353).
			writeWorkspaceNotFound(w, "Workspace not found")
			return
		}
	}

	// Entry check for every signed-in user: membership first (membership wins),
	// then bearer-admin refusal (membership-only), then open support view for
	// cookie admins (wins over shares), then ordinary shares.
	var supportGrant *models.SupportAccessGrant
	if u := currentUser(r); u != nil {
		member, err := s.store.GetWorkspaceMember(ws.ID, u.ID)
		if err != nil {
			writeStoreErrorR(w, r, err, http.StatusInternalServerError, "internal_error", "Failed to check workspace access")
			return
		}
		if member == nil {
			if u.Role == "admin" && isBearerAuth(r) {
				s.recordMCPAuthzDenial(r, "not_a_member")
				writeError(w, http.StatusForbidden, "forbidden", "You are not a member of this workspace")
				return
			}
			grant, svErr := s.supportViewQ(s.store.Q(), r, ws.ID)
			if svErr != nil {
				writeStoreErrorR(w, r, svErr, http.StatusInternalServerError, "internal_error", "Failed to check workspace access")
				return
			}
			if grant != nil {
				supportGrant = grant
			} else {
				hasGrants, grantErr := s.store.UserHasGrantsInWorkspace(ws.ID, u.ID)
				if grantErr != nil {
					writeStoreErrorR(w, r, grantErr, http.StatusInternalServerError, "internal_error", "Failed to check workspace access")
					return
				}
				if !hasGrants {
					s.recordMCPAuthzDenial(r, "not_a_member")
					writeWorkspaceNotFound(w, "Workspace not found")
					return
				}
			}
		}
	}

	// The pin compared by resolved ID too, so the check above does not rest
	// on slugs being unique (BUG-3982).
	if pin := tokenPinFrom(r.Context()); pin != nil && pin.ID != ws.ID {
		writeTokenWorkspaceDenied(w, r)
		return
	}

	if supportGrant != nil {
		if recErr := s.recordSupportUse(r, supportGrant, models.SupportAccessKindList, "", ""); recErr != nil {
			slog.Warn("SSE: failed to record support access use", "workspace_id", ws.ID, "grant_id", supportGrant.ID, "error", recErr)
			writeSupportAccessUnavailable(w)
			return
		}
	}
	isSupportView := supportGrant != nil

	// Verify streaming support
	if _, ok := w.(http.Flusher); !ok {
		// 500: ResponseWriter cannot flush; no store call
		writeError(w, http.StatusInternalServerError, "internal_error", "Streaming not supported")
		return
	}
	// Every write from here on, refusals included, goes through the stream,
	// so no frame can block past sseWriteTimeout (BUG-3637).
	stream, err := s.openSSEStream(w)
	if err != nil {
		slog.Error("SSE: refusing to stream", "error", err)
		// 500: openSSEStream refused (writer cannot stream); no store call
		writeError(w, http.StatusInternalServerError, "internal_error", "Streaming not supported")
		return
	}
	w = stream
	flusher := stream

	// EVERY REFUSAL PATH BEFORE THE SSE HEADERS, so a 429 is an ordinary
	// JSON error response. Setting Content-Type: text/event-stream first
	// makes a refusal carry the JSON error envelope under an SSE content
	// type — a different contract from the sibling endpoint's for the
	// same refusal. The headers go out only once nothing can refuse.
	//
	// The bounds here are the PER-INSTANCE and PER-PRINCIPAL ones, from
	// the process-wide gate that also covers /api/v1/events/stream
	// (BUG-2726). Both endpoints hold the same kind of connection, so one
	// budget covers them; see streamAdmission for why this cannot live on
	// either bus.
	principal := streamPrincipal(r, ws.ID)
	release, refusal := s.admission().acquire(principal)
	if refusal != admissionRefusalNone {
		total, perUser := s.admission().counts(principal)
		slog.Warn("SSE connection limit reached", "workspace", ws.Slug, "refused_by", string(refusal),
			"instance_current", total, "instance_max", s.sseMaxConnections,
			"principal_current", perUser, "principal_max", s.sseMaxPerUser)
		writeStreamLimitExceeded(w)
		return
	}
	defer release()

	// Then the per-WORKSPACE bound, still atomic with the subscribe so two
	// concurrent requests cannot both pass a check for the last slot. The
	// bus no longer takes a global limit at all — the gate above owns that
	// bound (BUG-2726), and leaving a second one here would mean two
	// counters enforcing one configured number and refusing at different
	// points.
	//
	// Note for anyone reading the SSE limit tests in this package: since
	// that change they exercise the ADMISSION GATE, not the bus, even
	// though their names have not changed.
	// THE CURSOR IS PARSED BEFORE THE SUBSCRIBE, and that ordering is the fix
	// for the duplicate window BUG-2730 owns. Reading Last-Event-ID here lets
	// the resuming case subscribe and capture its replay in ONE call, under
	// the bus's own lock, so an event published between the two can no longer
	// land in both the replay set and the live channel.
	//
	// unreadableCursor: sending the header at all means the client believes it
	// has a position, so a value we cannot read is a cursor we cannot serve —
	// NOT a fresh connection (BUG-2731). Treating it as fresh
	// silently drops everything published before this subscription. A
	// genuinely fresh client sends no header and leaves both of these zero.
	var lastID int64
	var unreadableCursor bool
	if lastIDStr := r.Header.Get("Last-Event-ID"); lastIDStr != "" {
		parsed, parseErr := strconv.ParseInt(lastIDStr, 10, 64)
		if parseErr != nil || parsed <= 0 {
			unreadableCursor = true
			slog.Info("SSE resume carried an unreadable Last-Event-ID, sending sync_required",
				"workspace", ws.Slug, "last_event_id", lastIDStr)
			// NOT counted here. This runs before the admission check below,
			// and a connection refused with 429 is never sent the
			// sync_required this counter's population is defined as. The
			// increment lives at the emission site instead — which is also
			// where it was before the cursor parse moved above the subscribe.
		} else {
			lastID = parsed
		}
	}

	// THE REQUEST'S CONTEXT GOES INTO THE SUBSCRIBE, so a client that hangs up
	// during establishment stops holding the admission slot acquired above
	// (BUG-2749). Establishing a workspace's Redis subscription dials and then
	// waits for the acknowledgement, and both used to run to completion for a
	// connection that was already gone.
	var ch chan events.Event
	var missed []events.Event
	var gaps <-chan struct{}
	var outcome events.SubscribeOutcome
	if lastID > 0 {
		ch, missed, gaps, outcome = s.events.SubscribeAndReplaySince(r.Context(), ws.ID, lastID, s.sseMaxPerWorkspace)
	} else {
		ch, gaps, outcome = s.events.SubscribeIfAllowed(r.Context(), ws.ID, s.sseMaxPerWorkspace)
	}
	switch outcome {
	case events.SubscribeOK:
	case events.SubscribeWorkspaceLimit:
		slog.Warn("SSE connection limit reached", "workspace", ws.Slug, "refused_by", "per_workspace",
			"ws_current", s.events.WorkspaceSubscriberCount(ws.ID), "ws_max", s.sseMaxPerWorkspace)
		writeStreamLimitExceeded(w)
		return
	case events.SubscribeCancelled:
		// NOT a refusal, and deliberately not written to as one. There is
		// nobody left to read a 429, the connection was never established, and
		// counting a departure against the per-workspace limit would put a
		// client that simply left into the one signal used to tune that limit.
		// The deferred admission release above is the whole point of the path.
		slog.Debug("SSE client disconnected during subscription establishment",
			"workspace", ws.Slug)
		return
	case events.SubscribeFailed:
		// This instance could not open the workspace's Redis subscription
		// (BUG-2764), or is shutting down — either bus, after Close
		// (BUG-2737): the stream would carry nothing,
		// so refuse it and let the client reconnect rather than hold a
		// connection that looks live. A Redis failure is logged by the bus
		// with its error; a shutdown is quiet by design.
		slog.Warn("SSE subscribe refused: no Redis subscription could be established", "workspace", ws.Slug)
		w.Header().Set("Retry-After", "5")
		writeError(w, http.StatusServiceUnavailable, "subscription_failed", "Event subscription could not be established; retry shortly")
		return
	default:
		slog.Error("SSE subscribe returned an unknown outcome; refusing rather than guessing",
			"workspace", ws.Slug, "outcome", outcome.String())
		// 500: SSE subscribe outcome is an unknown enum value; no store call
		writeError(w, http.StatusInternalServerError, "internal_error", "Subscription failed")
		return
	}
	defer s.events.Unsubscribe(ch)

	// Set SSE headers. Nothing below this line refuses the connection.
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // Disable nginx buffering

	// Log warning at 80% global capacity. Reads the ADMISSION gate's total
	// rather than this bus's subscriber count, which since BUG-2726 is only
	// part of the budget — reporting one endpoint's share against a
	// two-endpoint limit would keep the warning quiet right up to a refusal.
	if s.sseMaxConnections > 0 {
		total, _ := s.admission().counts("")
		if total >= s.sseMaxConnections*80/100 {
			slog.Warn("SSE connections approaching this instance's limit", "current", total, "max", s.sseMaxConnections)
		}
	}

	// Compute initial visibility. The filter maps are recomputed on every
	// membership revalidation tick so that permission-tightening changes
	// (role downgrade, collection-access narrowed to "specific", item
	// grants revoked) take effect mid-stream — otherwise a connection
	// established when the user was an editor would keep emitting events
	// from collections they no longer see even after access was tightened.
	vis := s.computeSSEVisibility(r, ws.ID)
	// The epoch the next revalidation tick compares against. Advanced only by
	// a snapshot that resolved cleanly (sseAccessEpochAdvance, BUG-3347). A
	// stream that connects during a fault starts from that snapshot's epoch,
	// so recovery announces one change, and the client's resync then reads the
	// doors' real value.
	accessEpoch := vis.accessEpoch()

	sseUserID := currentUserID(r)

	// sseEventVisible checks if an event should be sent to this client.
	// Reads from the current `vis` snapshot so recomputes on each
	// revalidation tick take effect immediately for the next event.
	sseEventVisible := func(event events.Event) bool {
		return sseEventVisibleFor(vis, sseUserID, event)
	}

	// Before connected: the client fetches a delta on connected, and must not
	// save it.
	if supportGrant != nil {
		if err := writeSSESupportViewEvent(w, supportGrant); err != nil {
			slog.Debug("SSE: initial support_view write failed, closing",
				"workspace", ws.Slug, "error", err)
			return
		}
	}

	// Send initial connected event. If even this first write fails the
	// client is already gone — bail before subscribing to anything
	// else. BUG-1532.
	if err := writeSSEEvent(w, "connected", 0, map[string]string{
		"workspace_id": ws.ID,
		"workspace":    ws.Slug,
	}); err != nil {
		slog.Debug("SSE: initial connected write failed, closing",
			"workspace", ws.Slug, "error", err)
		return
	}
	flusher.Flush()

	// Replay is already captured — SubscribeAndReplaySince did it above,
	// atomically with the subscribe. What is left here is writing it out.
	//
	// The two-step subscribe-then-read this used to do was BUG-2730's
	// duplicate window: an event published between the two landed in BOTH the
	// replay set and the live channel, so the client processed it twice.
	// internal/watchevents closed the same window the same way; this bus now
	// matches it.
	if unreadableCursor {
		s.countResumeGap(true)
		if err := writeSSEResetCursorEvent(w, "sync_required", map[string]string{
			"reason": "Your last event ID could not be read. Full sync required.",
		}); err != nil {
			slog.Debug("SSE: sync_required write failed, closing",
				"workspace", ws.Slug, "error", err)
			return
		}
		flusher.Flush()
	} else if lastID > 0 {
		if missed == nil {
			// This instance cannot vouch for the span the client is asking
			// about, so it is told to re-fetch rather than left believing it
			// is current. Several causes reach here — eviction, coverage
			// starting above the cursor, no buffer at all (a cold start, a
			// restart, a scale-up, or simply the first connection to this
			// workspace on this instance), and an ID-space reset. The bus
			// decides which; from here they are one answer, and
			// pad_event_resume_gaps_total is where the mix is visible.
			slog.Info("SSE resume could not be served from this instance's view, sending sync_required",
				"workspace", ws.Slug, "last_event_id", lastID)
			if err := writeSSEResetCursorEvent(w, "sync_required", map[string]string{
				// The client dispatches its delta sync on the event NAME and
				// never reads this string, which is precisely why correcting
				// it is free — the earlier decision to keep "Event buffer
				// exceeded" as a deliberate non-change had it backwards.
				// Eviction is now one of several reasons
				// this fires, so the old text named the rarest of them.
				"reason": "This instance cannot vouch for events since your last ID. Full sync required.",
			}); err != nil {
				slog.Debug("SSE: sync_required write failed, closing",
					"workspace", ws.Slug, "error", err)
				return
			}
			flusher.Flush()
		} else if len(missed) > 0 {
			slog.Info("SSE replaying missed events",
				"workspace", ws.Slug, "last_event_id", lastID, "count", len(missed))
			for _, event := range missed {
				if sseEventVisible(event) {
					if err := writeSSEEvent(w, event.Type, event.ID, sseWireEvent(sseUserID, event)); err != nil {
						slog.Debug("SSE: replay write failed, closing",
							"workspace", ws.Slug, "error", err)
						return
					}
					flusher.Flush()
				}
			}
		}
		// If len(missed) == 0: client is caught up, nothing to replay.
	}

	// Keepalive ticker — see sseKeepaliveInterval doc for why the
	// interval is linked to httpIdleTimeout.
	keepaliveEvery := sseKeepaliveInterval
	if s.sseKeepaliveOverride > 0 {
		keepaliveEvery = s.sseKeepaliveOverride
	}
	keepalive := time.NewTicker(keepaliveEvery)
	defer keepalive.Stop()

	// Membership revalidation timer. The initial subscribe only checked
	// access ONCE; without this, an owner who revokes a user's workspace
	// membership (member removed, collection access tightened, guest
	// grants revoked) would leak events to the now-unauthorized session
	// for as long as the browser keeps the EventSource open — typically
	// forever. Re-check at a modest cadence so we catch revocation
	// within a minute without hammering the DB.
	//
	// We use a Timer (rather than a Ticker) so the FIRST fire can be
	// jittered into a random [0, revalInterval) window. Without jitter,
	// a wave of connections made in the same second — a post-deploy
	// reconnect storm, a login wave, a cron-driven dashboard — would
	// all land their revalidation DB reads on the same :00 / :60 tick
	// and spike load once a minute forever after. After the first fire
	// we reset to the regular interval for a steady cadence.
	revalInterval := sseMembershipRevalInterval
	firstDelay := revalFirstDelay(revalInterval)
	membershipCheck := time.NewTimer(firstDelay)
	defer membershipCheck.Stop()

	// TASK-3365: a kick runs the membership check NOW (an access or
	// credential change was published for this user or workspace) by firing
	// its timer at once; the timer stays as the backstop for a dropped kick.
	// A legacy workspace-token stream has no user and is reached through the
	// workspace.
	var kickUserID string
	if u := currentUser(r); u != nil {
		kickUserID = u.ID
	}
	kick, unregisterKick := s.accessKicks().register(kickUserID, ws.ID)
	defer unregisterKick()

	// Bounds how often this connection can be told mid-stream that it has a
	// hole — see gapAnnouncer for why a slow subscriber needs bounding and
	// why nothing is dropped to achieve it.
	gapAnn := newGapAnnouncer(s.gapCooldown())
	defer gapAnn.stop()

	// announceGap writes the mid-stream signal. Returns false when the write
	// failed, which means the client is gone and the handler must return.
	announceGap := func() bool {
		slog.Info("SSE: live subscriber missed events, sending sync_required mid-stream",
			"workspace", ws.Slug, "user_id", sseUserID)
		s.countMidStreamResync(true)
		if err := writeSSEResetCursorEvent(w, "sync_required", map[string]string{
			"reason": "This stream missed events it cannot replay. Full sync required.",
		}); err != nil {
			slog.Debug("SSE: mid-stream sync_required write failed, closing",
				"workspace", ws.Slug, "error", err)
			return false
		}
		flusher.Flush()
		return true
	}

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			// Client disconnected
			return

		case <-stream.Dead():
			// A write or flush failed or overran its deadline: the client is
			// gone or not reading. Leave now, releasing the admission slot.
			slog.Debug("SSE: stream write failed, closing", "workspace", ws.Slug, "error", stream.Err())
			return

		case event, ok := <-ch:
			if !ok {
				// Channel closed (unsubscribed)
				return
			}
			if sseEventVisible(event) {
				// Broken-pipe / EOF on the live event path means the
				// client has gone away. Exit the handler so the bus
				// subscription is released (the deferred Unsubscribe
				// runs) and we stop pulling events off the channel for
				// a peer that can't receive them. ctx.Done() will fire
				// on the next iteration anyway in most cases, but
				// surfacing the write error closes the gap where the
				// client TCP went away but the cancellation hasn't
				// propagated yet. BUG-1532.
				if err := writeSSEEvent(w, event.Type, event.ID, sseWireEvent(sseUserID, event)); err != nil {
					slog.Debug("SSE: event write failed, closing",
						"workspace", ws.Slug, "event_type", event.Type, "error", err)
					return
				}
				flusher.Flush()
			}

		case <-gaps:
			// THIS SUBSCRIBER HAS A HOLE (BUG-2730). The bus raised the flag
			// because it could not hand this connection an event — its
			// channel was full — or because this instance's coverage of the
			// workspace ended under it (a pub/sub flap, an undecodable
			// message, an ID-space reset). Either way the promise a held-open
			// stream makes, "you will see everything from your cursor
			// forward", has already been broken, and until this fix the
			// client was never told: a later delivered event advanced its
			// Last-Event-ID past the missing IDs, after which no replica
			// would ever replay them.
			//
			// The answer is the same signal a resume we cannot serve gets,
			// emitted mid-stream. The client acts on it identically — the web
			// client runs an incremental /changes delta, not a full refresh
			// (web/src/lib/services/sync.svelte.ts) — so no new client
			// vocabulary is needed for a distinction it would act on the same
			// way. The cursor is retired with the empty `id:` for the same
			// reason the resume path retires it: the position we would be
			// confirming is one we have just said we cannot vouch for.
			//
			// Rate-limited per connection, and nothing is lost by it: a gap
			// inside the cooldown is latched and announced when the window
			// closes. See gapAnnouncer for the feedback loop that makes the
			// bound necessary — the escape hatch if it proves insufficient is
			// named on BUG-2730 (replay from the buffer rather than resync;
			// the dropped events are still in it, 1024 deep against the
			// channel's 64).
			// ORDERING AGAINST QUEUED EVENTS IS DELIBERATELY NOT GUARANTEED.
			// This and the event channel are two arms of one select, so with
			// both ready Go picks at random: a client can receive
			// sync_required and then events that were queued BEFORE the hole,
			// whose IDs re-establish the cursor this frame just retired, at a
			// position below the hole.
			//
			// That is bounded and self-correcting — the client was told to
			// reconcile, and a later reconnect from a below-the-hole cursor
			// is refused by the coverage check and told again. A barrier that
			// held the announcement until the pre-hole events had drained was
			// built and REMOVED: every version of it could defer the
			// announcement indefinitely under a producer that refills faster
			// than a slow client drains, and an unbounded silence is a worse
			// failure than a redundant resync. Documented in
			// docs/deployment.md rather than left for a reader to discover.
			if !gapAnn.observe() {
				continue
			}
			if !announceGap() {
				return
			}

		case <-gapAnn.cool():
			if gapAnn.flush() && !announceGap() {
				return
			}

		case <-keepalive.C:
			// Send keepalive comment to prevent proxy/LB timeouts.
			// Write error → client gone → exit. Same rationale as the
			// event-write path above. BUG-1532.
			keepaliveFrame := ": keepalive\n\n"
			if heartbeatEvents {
				keepaliveFrame = "event: heartbeat\ndata: {}\n\n"
			}
			if _, err := fmt.Fprint(w, keepaliveFrame); err != nil {
				slog.Debug("SSE: keepalive write failed, closing",
					"workspace", ws.Slug, "error", err)
				return
			}
			flusher.Flush()

		case <-kick:
			if !membershipCheck.Stop() {
				select {
				case <-membershipCheck.C:
				default:
				}
			}
			membershipCheck.Reset(0)
		case <-membershipCheck.C:
			// The CREDENTIAL first (BUG-3007). The access check below asks
			// whether this USER may still see this workspace, and a sign-out
			// does not change the answer — the user is still a member, so this
			// stream ran on for as long as the client held it open. Measured at
			// 165s past a logout whose `/auth/me` answered 401, and 64s past a
			// PAT revocation. Ordered before the access check because it is the
			// cheaper question and the more fundamental one: there is no point
			// asking what a principal may see once the credential that named
			// them is gone.
			switch s.credentialLiveness(r) {
			case credentialInvalid:
				slog.Info("SSE: credential invalidated mid-stream, closing connection",
					"workspace", ws.Slug, "user_id", sseUserID)
				if err := writeSSEEvent(w, "unauthorized", 0, map[string]string{
					"reason": "Your session has ended.",
					"scope":  "session",
				}); err != nil {
					slog.Debug("SSE: unauthorized write failed (client likely already gone)",
						"workspace", ws.Slug, "error", err)
				} else {
					flusher.Flush()
				}
				return
			case credentialUnknown:
				if isSupportView {
					// Support views must never stay open when credential
					// liveness cannot be verified.
					slog.Warn("SSE: credential re-check failed for support view; closing connection",
						"workspace", ws.Slug, "user_id", sseUserID)
					if err := writeSSEEvent(w, "unauthorized", 0, map[string]string{
						"reason": "Support access could not be verified.",
						"scope":  "session",
					}); err != nil {
						slog.Debug("SSE: unauthorized write failed (client likely already gone)",
							"workspace", ws.Slug, "error", err)
					} else {
						flusher.Flush()
					}
					return
				}
				// One tick of extra staleness, bounded by the store recovering.
				// Closing on a transient store error would disconnect every
				// member's open tab during a brief DB blip.
				slog.Warn("SSE: credential re-check failed, keeping the connection until the next tick",
					"workspace", ws.Slug, "auth_kind", authKind(r))
			}
			// Re-verify access and compute visibility from one read-only
			// snapshot (sseRevalRead says why), released before any write.
			stillOK, revalGrant, nextVis := s.sseRevalRead(r, ws.ID, isSupportView)
			if stillOK && revalGrant != nil {
				if recErr := s.recordSupportUse(r, revalGrant, models.SupportAccessKindList, "", ""); recErr != nil {
					slog.Warn("SSE: failed to record support use on revalidation; closing connection",
						"workspace", ws.Slug, "user_id", sseUserID, "grant_id", revalGrant.ID, "error", recErr)
					stillOK = false
				}
			}
			if !stillOK {
				slog.Info("SSE: subscriber access revoked mid-stream, closing connection",
					"workspace", ws.Slug, "user_id", sseUserID)
				// Tell the client why — the frontend's EventSource handler
				// can use this to redirect to login / dismiss the workspace
				// instead of reconnecting in a tight loop. Best-effort:
				// if the write fails the client is already gone, which
				// is operationally equivalent to "they got the message"
				// — either way we exit.
				if err := writeSSEEvent(w, "unauthorized", 0, map[string]string{
					"reason": "Your access to this workspace was revoked.",
					"scope":  "workspace",
				}); err != nil {
					slog.Debug("SSE: unauthorized write failed (client likely already gone)",
						"workspace", ws.Slug, "error", err)
				} else {
					flusher.Flush()
				}
				return
			}
			// The stream just became a support view. Because both decisions
			// above came from one snapshot, this frame always precedes any
			// sync_required caused by the support view, so the client saves
			// nothing it then fetches.
			if revalGrant != nil && !isSupportView {
				if err := writeSSESupportViewEvent(w, revalGrant); err != nil {
					slog.Debug("SSE: support_view write failed, closing",
						"workspace", ws.Slug, "error", err)
					return
				}
				flusher.Flush()
			}
			isSupportView = revalGrant != nil
			// Apply the filter set computed from the same snapshot so the next
			// event dispatched reflects any permission narrowing (role
			// downgrade, collection access tightened to "specific", or revoked
			// item grants).
			vis = nextVis
			// IDEA-2898. Rebuilding the filter set stops the LEAK — no further
			// event for a revoked collection is dispatched — but it says
			// nothing to the client, whose local index is still holding the
			// rows it was sent before the revocation. A revocation writes no
			// item, so no delta will ever carry an eviction for them.
			//
			// The existing sync_required is exactly the right signal: it means
			// "your view may be behind, go reconcile", and reconciling is what
			// evicts. No new event type, and no extra query — both epochs come
			// from visibility sets this tick already computed.
			//
			// Deliberately NOT writeSSEResetCursorEvent: that form blanks the
			// client's Last-Event-ID because the STREAM has a hole. This stream
			// has none. The caller's scope changed, which is a different fact,
			// and clearing a healthy resume cursor would cost a full replay on
			// the next reconnect for nothing.
			var accessChanged bool
			accessEpoch, accessChanged = sseAccessEpochAdvance(accessEpoch, vis)
			if accessChanged {
				slog.Info("SSE: subscriber access scope changed mid-stream, sending sync_required",
					"workspace", ws.Slug, "user_id", sseUserID)
				if err := writeSSEEvent(w, "sync_required", 0, map[string]string{
					"reason": "Your access to this workspace changed. Full sync required.",
				}); err != nil {
					slog.Debug("SSE: access-change sync_required write failed, closing",
						"workspace", ws.Slug, "error", err)
					return
				}
				flusher.Flush()
			}
			// Re-arm the timer at the regular cadence. The first fire was
			// jittered; subsequent fires can be evenly spaced without
			// introducing a stampede because connect-time variance has
			// already spread the clients.
			membershipCheck.Reset(revalInterval)
		}
	}
}

// sseMembershipRevalInterval is the cadence at which an active SSE
// connection re-verifies the subscriber's access to the workspace and
// recomputes the per-event visibility filter set. 60s is a compromise
// between "revocation and role-downgrade are visible quickly" and
// "don't hammer the DB for every open tab". Exposed as a package-level
// var so tests can shrink it without waiting a real minute.
var sseMembershipRevalInterval = 60 * time.Second

// sseRevalRead runs one revalidation tick's reads: the access check, then,
// while access holds, the visibility snapshot. Both read from one read-only
// snapshot, so they see the same instant of membership and support grant.
// Read separately, a removal committed between them could move the access
// epoch while the access check still saw a member, and the tick would send
// sync_required with no support_view before it. The snapshot is rolled back
// before this returns, so the caller holds no connection across its write
// (recordSupportUse) or the stream writes.
//
// Every read here goes through the snapshot: a pool read inside it needs a
// second connection while the snapshot holds one, which stalls once enough
// ticks hold the pool.
//
// When the snapshot cannot be opened the tick reads nothing. A support view
// closes, as on any store error. Any other stream stays open with every event
// denied and the epoch not compared until a later tick reads again: unrelated
// pool reads could widen visibility without the access check having seen why.
func (s *Server) sseRevalRead(r *http.Request, workspaceID string, wasSupportView bool) (bool, *models.SupportAccessGrant, sseVisibility) {
	tx, err := s.beginSSERevalSnapshot(r.Context())
	if err != nil {
		if wasSupportView {
			slog.Warn("SSE revalidation: read snapshot failed for support view; closing connection",
				"workspace_id", workspaceID, "error", err)
			return false, nil, sseVisibility{}
		}
		slog.Warn("SSE revalidation: read snapshot failed; denying all events this tick",
			"workspace_id", workspaceID, "error", err)
		return true, nil, sseVisibility{visibleSlugSet: make(map[string]bool), isGuest: true, degraded: true}
	}
	defer func() { _ = tx.Rollback() }()
	ok, grant := s.sseSubscriberAccessCheckQ(tx, r, workspaceID, wasSupportView)
	if !ok {
		return false, grant, sseVisibility{}
	}
	s.runSSERevalReadHook("after_access_check")
	return true, grant, s.computeSSEVisibilityQ(tx, r, workspaceID)
}

func (s *Server) beginSSERevalSnapshot(ctx context.Context) (*sql.Tx, error) {
	if fn := s.sseRevalSnapshotFault.Load(); fn != nil && *fn != nil {
		if err := (*fn)(); err != nil {
			return nil, err
		}
	}
	return s.store.BeginReadSnapshot(ctx)
}

func (s *Server) runSSERevalReadHook(stage string) {
	if fn := s.sseRevalReadHook.Load(); fn != nil && *fn != nil {
		(*fn)(stage)
	}
}

// sseWireEvent returns the copy of e written to one subscriber: it tells the
// subscriber whether they performed the action and strips the actor's id.
func sseWireEvent(sseUserID string, e events.Event) events.Event {
	e.ActorIsViewer = sseUserID != "" && e.ActorUserID == sseUserID
	e.ActorUserID = ""
	return e
}

// sseVisibility is the per-connection event-filter state. All four
// fields are rebuilt atomically on each revalidation tick so that
// permission-tightening changes take effect for the very next event
// without tearing down and rebuilding the stream.
// sseEventVisibleFor decides whether a single event should be delivered
// to a subscriber with the given visibility snapshot. Extracted from the
// per-connection closure so the rule matrix is unit-testable in
// isolation (the live handler just binds `vis` + `sseUserID`).
func sseEventVisibleFor(vis sseVisibility, sseUserID string, event events.Event) bool {
	// User-scoped events (e.g. star/unstar) only go to the triggering user.
	if event.UserID != "" && event.UserID != sseUserID {
		return false
	}
	collection := event.Collection
	itemID := event.ItemID
	if vis.visibleSlugSet == nil {
		return true // all access
	}
	// collection_updated (BUG-2265) matches on the STABLE collection ID, not the
	// mutable slug. Slugs are reusable and events replay, so a stale rename
	// event's OLD slug could be re-owned by a DIFFERENT collection and pass a
	// slug-based check for a collection this subscriber can't actually see
	// (misroute + leak of the new slug). Matching by ID closes that. The event
	// is sanitized (no per-item data), so any subscriber who can see the
	// collection — full OR item-grant access — receives it and reconciles.
	// (Legacy events without a CollectionID fall through to slug matching.)
	if event.Type == events.CollectionUpdated && event.CollectionID != "" {
		return vis.visibleCollIDSet[event.CollectionID]
	}
	if collection == "" && itemID != "" {
		// An ITEM event that lost its collection (the post-write lookup
		// raced a concurrent archive, BUG-3343) is not workspace-level: it
		// names one item and its title. This subscriber's access is
		// restricted (the unrestricted case returned above), and with no
		// collection there is no way to confirm the item is visible to
		// them, so it is not delivered.
		return false
	}
	if collection == "" {
		// Events without a collection (workspace-level, legacy docs) are
		// only sent to actual members, not guests — they may contain
		// operational metadata like member invites, role changes, etc.
		if vis.isGuest {
			return false
		}
		return true
	}
	// Determine which slug this subscriber can actually see. For a rename
	// (NewSlug set, BUG-2265) the event is ROUTED by the OLD slug, but a
	// subscriber that reconnected / revalidated AFTER the rename only has the
	// NEW slug in its visibleSlugSet — accept EITHER so the client still learns
	// the rename mapping. Non-rename events have NewSlug == "", so this
	// reduces to the old single-slug check.
	visibleColl := ""
	if vis.visibleSlugSet[collection] {
		visibleColl = collection
	} else if event.NewSlug != "" && vis.visibleSlugSet[event.NewSlug] {
		visibleColl = event.NewSlug
	}
	if visibleColl == "" {
		return false
	}
	// For subscribers filtered to item-level grants in this collection
	// (no full-collection access):
	if vis.grantedItemSet != nil && !vis.fullCollSet[visibleColl] {
		// Item-scoped events: gate on the specific granted item.
		if itemID != "" {
			return vis.grantedItemSet[itemID]
		}
		// collection.updated (BUG-2265) is itemless but carries ONLY the
		// collection slug(s) — no per-item op/count/timing — and the collection
		// is already confirmed visible above, so it's safe to deliver to
		// item-grant subscribers. They need it to converge their ItemDetail's
		// schema/settings snapshot for the items they CAN see.
		if event.Type == events.CollectionUpdated {
			return true
		}
		// Other itemless collection-scoped events (e.g. the items_bulk_updated
		// batch event, TASK-1668) can't be item-grant-filtered — they'd
		// otherwise leak op/count/timing for items the subscriber can't
		// see. Suppress; these subscribers reconcile their granted items
		// via the next resume/reconnect /items-changes sync instead.
		return false
	}
	return true
}

// accessEpoch fingerprints this snapshot's effective visible set, so two
// revalidation ticks can be compared without re-querying anything (IDEA-2898).
//
// It reuses the same function the item doors use (effectiveAccessEpoch, which
// hashes the set they FILTER BY, BUG-3347), for one reason worth stating:
// the client compares the epoch it got from /items-changes against the one it
// stored, and this signal only tells it to go and do that. If the two sides
// disagreed about what "the same set" means, this tick would announce changes
// that the delta then declared unchanged, or stay silent on ones it did not.
// They are separate values on separate wires; they must be one definition.
func (v sseVisibility) accessEpoch() string {
	if v.visibleSlugSet == nil {
		// No filtering at all: the "all" sentinel over the live collection
		// set, as the item doors compute it.
		return effectiveAccessEpoch(nil, nil, nil, v.liveCollIDs)
	}
	collIDs := make([]string, 0, len(v.visibleCollIDSet))
	for id := range v.visibleCollIDSet {
		collIDs = append(collIDs, id)
	}
	itemIDs := make([]string, 0, len(v.grantedItemSet))
	for id := range v.grantedItemSet {
		itemIDs = append(itemIDs, id)
	}
	fullIDs := make([]string, 0, len(v.fullCollIDSet))
	for id := range v.fullCollIDSet {
		fullIDs = append(fullIDs, id)
	}
	// Map iteration order is randomized; computeAccessEpoch sorts, which is
	// what makes this comparable across ticks at all.
	return effectiveAccessEpoch(collIDs, fullIDs, itemIDs, v.liveCollIDs)
}

// sseAccessEpochAdvance decides whether a recomputed snapshot announces an
// access change, and returns the epoch the next tick compares against.
//
// A DEGRADED snapshot (a store read failed while resolving it) is fail-closed
// as a filter, but its epoch describes the fault rather than the caller's
// access. Comparing it would send sync_required when the fault starts and again
// when it clears, with no access change either time, and the resync it asks for
// would hit the same failing store. So it neither announces nor moves the base
// (BUG-3347: the epoch's collection half came to depend on a
// lookup whose error used to be swallowed).
func sseAccessEpochAdvance(last string, v sseVisibility) (next string, changed bool) {
	if v.degraded {
		return last, false
	}
	e := v.accessEpoch()
	return e, e != last
}

type sseVisibility struct {
	// visibleSlugSet == nil → user has unrestricted access (owner /
	// editor with no collection scope / open support view). A non-nil empty map
	// means deny all collection-scoped events (fail-closed on grant-resolution errors).
	visibleSlugSet map[string]bool
	// visibleCollIDSet mirrors visibleSlugSet keyed by STABLE collection ID.
	// collection_updated events (BUG-2265) match on this, not the mutable slug,
	// so a replayed rename event whose OLD slug was re-owned by a DIFFERENT
	// collection can't pass visibility for a collection the subscriber can't
	// actually see. nil when visibleSlugSet is nil (no filtering).
	visibleCollIDSet map[string]bool
	// grantedItemSet is populated for users whose effective access is
	// item-level (guests, restricted members). nil = no item filtering
	// needed beyond visibleSlugSet.
	grantedItemSet map[string]bool
	// fullCollSet carries the collection slugs where a guest/restricted
	// member has FULL access; grantedItemSet still gates narrower
	// collection accesses.
	fullCollSet map[string]bool
	// fullCollIDSet is fullCollSet keyed by collection ID. It is the
	// collection half of the set the item doors filter by when the caller
	// holds item grants, so accessEpoch hashes it then (BUG-3347).
	fullCollIDSet map[string]bool
	// liveCollIDs is the workspace's live collection set, which every
	// caller's epoch fingerprints (BUG-3428 phase 2).
	liveCollIDs []string
	// degraded is true when a store read failed while resolving this
	// snapshot. The filter above is then fail-closed; the epoch is not
	// compared (sseAccessEpochAdvance).
	degraded bool
	// isGuest is true when the user is not a direct workspace member —
	// they only reach the SSE stream via per-collection / per-item grants.
	// Used to hide workspace-level events that have no collection attached.
	isGuest bool
}

// computeSSEVisibility resolves the caller's current visibility snapshot.
// Safe to call repeatedly on a live SSE connection — each call fetches
// the latest state from the store so revoked grants or narrowed roles
// stop leaking on the next event dispatch.
//
// Unlike the request-scoped helpers (visibleCollectionIDs)
// this function re-fetches the authenticated user
// from the store so mid-stream role changes (admin demotion,
// user.disabled flips) take effect on the next tick. The cached
// currentUser(r) snapshot is only used to look up which user to
// refresh.
func (s *Server) computeSSEVisibility(r *http.Request, workspaceID string) sseVisibility {
	return s.computeSSEVisibilityQ(s.store.Q(), r, workspaceID)
}

// computeSSEVisibilityQ is computeSSEVisibility against a caller-supplied
// queryer so a revalidation tick can read access and visibility from one
// consistent read snapshot.
func (s *Server) computeSSEVisibilityQ(q store.Queryer, r *http.Request, workspaceID string) sseVisibility {
	var v sseVisibility

	// The live collection set every epoch fingerprints (BUG-3428 phase 2).
	// It filters no event, so a failed read only marks the snapshot
	// degraded: the tick then neither announces nor moves its base.
	if live, err := s.store.LiveCollectionIDsQ(q, workspaceID); err != nil {
		slog.Warn("SSE: failed to resolve live collections; epoch not compared this tick", "error", err)
		v.degraded = true
	} else {
		v.liveCollIDs = live
	}

	// Resolve the current user fresh from the store. A user row that cannot
	// be read (or is gone) denies every event until a later recompute reads
	// it (BUG-3334). The cached snapshot is as old as the connection, so
	// filtering by it would keep a demoted admin's support view, or a disabled
	// user's access, through the fault. The stream itself stays open
	// (sseSubscriberStillHasAccess keeps it on a store error, BUG-3007);
	// this filter is the fail-closed line.
	var user *models.User
	if cached := currentUser(r); cached != nil {
		fresh, err := s.store.GetUserQ(q, cached.ID)
		if err != nil || fresh == nil {
			if err != nil {
				slog.Warn("SSE: GetUser failed during visibility recompute; denying all events",
					"user_id", cached.ID, "error", err)
				v.degraded = true
			}
			v.visibleSlugSet = make(map[string]bool)
			v.isGuest = true
			return v
		}
		user = fresh
	}

	// Collection-level visibility first. Mirrors visibleCollectionIDs
	// with a freshly-fetched user. Support views receive unfiltered read
	// visibility (nil visibleSlugSet, isGuest false); otherwise membership
	// and shares decide.
	if user == nil {
		return v
	}

	if ferr := s.checkSupportViewFault(); ferr != nil {
		slog.Warn("SSE: support view check failed during visibility recompute; denying all events", "error", ferr)
		v.visibleSlugSet = make(map[string]bool)
		v.isGuest = true
		v.degraded = true
		return v
	}
	if grant, svErr := s.store.SupportViewQ(q, workspaceID, user, isBearerAuth(r), s.now()); svErr != nil {
		slog.Warn("SSE: support view check failed during visibility recompute; denying all events", "error", svErr)
		v.visibleSlugSet = make(map[string]bool)
		v.isGuest = true
		v.degraded = true
		return v
	} else if grant != nil {
		return v
	}
	s.runSSERevalReadHook("after_support_view_read")

	visibleIDs, err := s.store.VisibleCollectionIDsQ(q, workspaceID, user.ID)
	if err != nil {
		// Fail closed: if we can't determine visibility, deny all
		// collection-scoped events rather than leaking hidden data.
		slog.Warn("SSE: failed to resolve visible collections, denying all", "error", err)
		v.visibleSlugSet = make(map[string]bool) // empty = deny
		v.degraded = true
	} else if visibleIDs != nil {
		v.visibleSlugSet = make(map[string]bool, len(visibleIDs))
		v.visibleCollIDSet = make(map[string]bool, len(visibleIDs))
		for _, id := range visibleIDs {
			v.visibleCollIDSet[id] = true
			coll, _ := s.store.GetCollectionQ(q, id)
			if coll != nil {
				v.visibleSlugSet[coll.Slug] = true
			}
		}
	}

	member, merr := s.store.GetWorkspaceMemberQ(q, workspaceID, user.ID)
	if merr != nil {
		// Filtered as a guest, as before (the most restricted reading);
		// only the epoch learns it was a fault.
		v.degraded = true
	}
	if member == nil {
		v.isGuest = true
	}

	// Determine whether this caller actually needs item-level filtering:
	// - guests always do
	// - restricted members ("specific" collection access) do iff they have
	//   item-level grants, otherwise they're filtered by visibleSlugSet alone
	needsItemFilter := member == nil
	if member != nil && member.CollectionAccess == "specific" {
		// An unreadable grant set needs the filter (BUG-3334): skipping it
		// would let item-grant-anchored collections through whole. The
		// lookup below runs again and fails closed on its own error.
		_, itemGrants, gerr := s.store.GuestVisibleResourcesQ(q, workspaceID, user.ID)
		needsItemFilter = gerr != nil || len(itemGrants) > 0
		if gerr != nil {
			v.degraded = true
		}
	}
	if !needsItemFilter {
		return v
	}

	fullCollIDs, grantedItemIDs, grantErr := s.store.GuestVisibleResourcesQ(q, workspaceID, user.ID)
	if grantErr != nil {
		// Fail closed: if we can't resolve grants, install an empty item
		// filter so no collection-scoped events leak through.
		slog.Warn("SSE: failed to resolve item grants, denying item-scoped events", "error", grantErr)
		v.degraded = true
		v.grantedItemSet = make(map[string]bool)
		v.fullCollSet = make(map[string]bool)
		return v
	}
	if len(grantedItemIDs) == 0 {
		return v
	}

	v.grantedItemSet = make(map[string]bool, len(grantedItemIDs))
	for _, id := range grantedItemIDs {
		v.grantedItemSet[id] = true
	}

	fullCollIDSet := make(map[string]bool)
	for _, id := range fullCollIDs {
		fullCollIDSet[id] = true
	}
	if member != nil {
		memberColls, mcErr := s.store.GetMemberCollectionAccessQ(q, workspaceID, user.ID)
		if mcErr != nil {
			// The filter stays as narrow as before: those collections are
			// then gated item by item. The epoch would hash an incomplete
			// full-access set, so it is not compared.
			v.degraded = true
		}
		for _, id := range memberColls {
			fullCollIDSet[id] = true
		}
	}
	v.fullCollIDSet = fullCollIDSet
	v.fullCollSet = make(map[string]bool, len(fullCollIDSet))
	for id := range fullCollIDSet {
		coll, _ := s.store.GetCollectionQ(q, id)
		if coll != nil {
			v.fullCollSet[coll.Slug] = true
		}
	}
	return v
}

// sseSubscriberStillHasAccess re-runs the workspace access check for an
// already-subscribed SSE client. Returns false when the caller can no
// longer see this workspace (member removed, grants revoked, token
// re-scoped, support grant ended, or admin role demoted) and the connection
// should be closed.
//
// This mirrors the access logic in RequireWorkspaceAccess but avoids
// writing error responses. Unlike that middleware, we DO NOT trust the
// user struct captured in the request context at connect time — it's a
// snapshot that would not reflect a mid-stream role change (e.g. admin
// demotion). We always GetUser fresh from the store so privilege
// revocation closes streams within one tick.
func (s *Server) sseSubscriberStillHasAccess(r *http.Request, workspaceID string) bool {
	ok, _ := s.sseSubscriberAccessCheck(r, workspaceID, false)
	return ok
}

// sseSubscriberAccessCheck re-runs the workspace access check and returns
// (stillAllowed, activeSupportGrant). For a support view, any store error
// fails closed and ends the stream rather than keeping it open.
func (s *Server) sseSubscriberAccessCheck(r *http.Request, workspaceID string, wasSupportView bool) (bool, *models.SupportAccessGrant) {
	return s.sseSubscriberAccessCheckQ(s.store.Q(), r, workspaceID, wasSupportView)
}

// sseSubscriberAccessCheckQ is sseSubscriberAccessCheck against a
// caller-supplied queryer so a revalidation tick can read access and
// visibility from one consistent read snapshot.
func (s *Server) sseSubscriberAccessCheckQ(q store.Queryer, r *http.Request, workspaceID string, wasSupportView bool) (bool, *models.SupportAccessGrant) {
	// The WORKSPACE first (BUG-3273). A soft delete keeps membership and
	// grant rows so a restore can bring them back, so every principal branch
	// below still answers yes afterwards, while the entry check refuses a
	// deleted workspace to everyone. GetWorkspaceByIDQ reads only live rows:
	// nil means deleted or purged, and ends the stream for every principal,
	// the fresh-install window included. For a member, a store error is not a
	// deletion and keeps the connection, like the checks below.
	live, err := s.store.GetWorkspaceByIDQ(q, workspaceID)
	if err != nil {
		if wasSupportView {
			slog.Warn("SSE revalidation: GetWorkspaceByID failed for support view; closing connection",
				"workspace_id", workspaceID, "error", err)
			return false, nil
		}
		slog.Warn("SSE revalidation: GetWorkspaceByID failed; keeping connection open",
			"workspace_id", workspaceID, "error", err)
		return true, nil
	}
	if live == nil {
		return false, nil
	}

	// Fresh-install escape hatch: no users exist → everyone has access.
	// Matches RequireWorkspaceAccess. Cheap to recheck. A count that cannot
	// be read does not short-circuit to "everyone has access": the principal
	// checks below still decide (BUG-3334).
	if count, err := s.userCountQ(q); err == nil && count == 0 {
		return true, nil
	}

	// Legacy workspace-scoped API token (no user context). The token's
	// scope was baked in at creation time and can only change by token
	// revocation, which nukes the row and fails ValidateToken on the
	// next request — but the SSE connection was already established.
	// We verify the token context is still set + targets this workspace.
	cachedUser := currentUser(r)
	if cachedUser == nil {
		tokenWsID := tokenWorkspaceID(r)
		if tokenWsID == "" {
			return false, nil
		}
		return tokenWsID == workspaceID, nil
	}

	// Re-fetch the user FRESH — the cached snapshot in request context
	// is only as current as session validation. An admin demoted mid-
	// stream should lose support-view access on the next tick.
	user, err := s.store.GetUserQ(q, cachedUser.ID)
	if err != nil {
		if wasSupportView {
			slog.Warn("SSE revalidation: GetUser failed for support view; closing connection",
				"user_id", cachedUser.ID, "error", err)
			return false, nil
		}
		slog.Warn("SSE revalidation: GetUser failed; keeping connection open",
			"user_id", cachedUser.ID, "error", err)
		return true, nil
	}
	if user == nil || user.IsApp() {
		// User deleted, or a bot (TASK-3392) → revoke.
		return false, nil
	}
	// Disabled user → revoke.
	if user.IsDisabled() {
		return false, nil
	}
	// Direct workspace member? Membership always wins.
	member, err := s.store.GetWorkspaceMemberQ(q, workspaceID, user.ID)
	if err != nil {
		if wasSupportView {
			slog.Warn("SSE revalidation: GetWorkspaceMember failed for support view; closing connection",
				"workspace_id", workspaceID, "user_id", user.ID, "error", err)
			return false, nil
		}
		// DB error — err on the side of letting the client stay
		// connected. A persistent failure will be caught on the next
		// HTTP request anyway, and a transient blip shouldn't bounce
		// every open tab.
		slog.Warn("SSE revalidation: GetWorkspaceMember failed; keeping connection open",
			"workspace_id", workspaceID, "user_id", user.ID, "error", err)
		return true, nil
	}
	if member != nil {
		return true, nil
	}
	// Bearer-admin: membership-only stance, no shares and never a support grant.
	isBearer := isBearerAuth(r)
	if user.Role == "admin" && isBearer {
		return false, nil
	}
	// Open support grant (cookie-session non-member admin). A failed grant read
	// MUST close the stream for a support view. An ordinary share keeps its
	// stream, as with the other lookups here: computeSSEVisibilityQ runs next and
	// denies every event while it cannot read the grant.
	var grant *models.SupportAccessGrant
	svErr := s.checkSupportViewFault()
	if svErr == nil {
		grant, svErr = s.store.SupportViewQ(q, workspaceID, user, isBearer, s.now())
	}
	if svErr != nil {
		if wasSupportView {
			slog.Warn("SSE revalidation: support grant read failed for support view; closing connection",
				"workspace_id", workspaceID, "user_id", user.ID, "error", svErr)
			return false, nil
		}
		slog.Warn("SSE revalidation: support grant read failed; keeping connection open",
			"workspace_id", workspaceID, "user_id", user.ID, "error", svErr)
		return true, nil
	}
	if grant != nil {
		return true, grant
	}
	// Not a member and no support grant — check guest shares.
	has, err := s.store.UserHasGrantsInWorkspaceQ(q, workspaceID, user.ID)
	if err != nil {
		if wasSupportView {
			slog.Warn("SSE revalidation: UserHasGrantsInWorkspace failed for support view; closing connection",
				"workspace_id", workspaceID, "user_id", user.ID, "error", err)
			return false, nil
		}
		slog.Warn("SSE revalidation: UserHasGrantsInWorkspace failed; keeping connection open",
			"workspace_id", workspaceID, "user_id", user.ID, "error", err)
		return true, nil
	}
	return has, nil
}

// writeSSEResetCursorEvent writes an event that also CLEARS the client's
// Last-Event-ID, by carrying an `id:` field with an empty value.
//
// Used for sync_required (BUG-2731). Without it the client
// keeps the cursor that was just declared unservable, so every subsequent
// reconnect on a quiet workspace is answered with sync_required again and
// re-runs a full delta sync — a loop that only ends when a live event happens
// to arrive and refresh the cursor. That was survivable when this response was
// rare (buffer eviction only); the coverage check makes it common, so the
// client's cursor has to be retired along with it.
//
// VERIFIED AGAINST THE SPEC, not remembered (WHATWG HTML, server-sent events).
// Three steps have to hold and all three do:
//
//   - "If the field value does not contain U+0000 NULL, then set the last
//     event ID buffer to the field value" — an empty value qualifies, and the
//     spec's own example says an id field with no value "resets the last event
//     ID to the empty string".
//   - the last event ID string is set from the buffer BEFORE the empty-data
//     check returns, so a frame that dispatches no event still updates it.
//   - on reconnect the header is added only "if the EventSource object's last
//     event ID string is not the empty string".
//
// So the client comes back as a fresh subscriber, which is exactly what it now
// is, having just re-fetched. A client that ignores the empty field is no
// worse off than before this change.
func writeSSEResetCursorEvent(w http.ResponseWriter, eventType string, data interface{}) error {
	jsonData, err := json.Marshal(data)
	if err != nil {
		slog.Error("failed to marshal SSE event", "error", err, "event_type", eventType)
		return nil
	}
	_, err = fmt.Fprintf(w, "id: \nevent: %s\ndata: %s\n\n", eventType, jsonData)
	return err
}

// writeSSESupportViewEvent tells the client that this stream is a support view,
// which it must keep in memory only. A client that does not know it ignores it.
func writeSSESupportViewEvent(w http.ResponseWriter, grant *models.SupportAccessGrant) error {
	return writeSSEEvent(w, "support_view", 0, meSupportView{
		ExpiresAt: grant.ExpiresAt.UTC().Format(time.RFC3339),
	})
}

// writeSSEEvent writes a single SSE event to the response writer.
// If eventID > 0, an "id:" field is included for Last-Event-ID support.
//
// THE "id:" FIELD IS THE ONE A CLIENT MAY USE. The event's JSON body also
// carries the id, as a JSON NUMBER, and since BUG-2736 that number is around
// 1.8e18 — past JavaScript's MAX_SAFE_INTEGER, so a browser that read it out
// of the body would silently get a rounded value. It cannot be removed from
// the body: the Redis bus's phase-1 wire form carries the id there and nowhere
// else. EventSource captures the "id:" field itself and echoes it back as an
// opaque string, so no client needs the body's copy — web's ItemEvent type
// deliberately does not declare one.
//
// Returns nil for both the happy path AND the JSON-marshal failure
// path: a marshal error is local to this event and shouldn't tear
// down a healthy stream. Returns the underlying Fprintf error only
// when the actual network write fails — the caller should treat that
// as "the stream is gone" and exit the handler so the bus
// subscription is released and we don't keep pulling events off the
// channel for a broken peer. BUG-1532.
func writeSSEEvent(w http.ResponseWriter, eventType string, eventID int64, data interface{}) error {
	jsonData, err := json.Marshal(data)
	if err != nil {
		slog.Error("failed to marshal SSE event", "error", err, "event_type", eventType)
		return nil
	}
	if eventID > 0 {
		_, err = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", eventID, eventType, jsonData)
	} else {
		_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventType, jsonData)
	}
	return err
}
