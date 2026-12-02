package server

import (
	"crypto/sha256"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
)

// MCP session tracker (PLAN-943 TASK-1120).
//
// Replaces the naive "+1 on initialize, -1 on HTTP DELETE" gauge
// accounting that TASK-961 shipped. The naive scheme drifted up over
// time because clients that crash, lose network, or restart mid-
// session never emit the spec'd DELETE — the gauge was monotonically
// non-decreasing under real-world failures.
//
// The legacy tracker keeps an in-memory map keyed by the SHA-256 digest
// of the `Mcp-Session-Id` header (set by mcp-go's StreamableHTTPServer on
// every initialize response and echoed by the client on every
// subsequent legacy request). Every legacy request carrying a session-id
// touches the entry's lastSeen; explicit DELETE evicts; and a
// periodic sweeper evicts entries older than the configured TTL.
// A second instance tracks modern callers by user, token and client name;
// both instances use the same TTL and sweep interval.
//
// Gauge semantics:
//
//   - Each tracker's Prometheus gauge is set to len(sessions)
//     by the onChange callback on every state-changing op. Set
//     (not Inc/Dec) so concurrent observers always see a value
//     consistent with the post-op map state — no possibility of
//     gauge ≠ map size after a sweep evicts N at once.
//   - onChange fires only when the size actually changes, so a
//     touch on an existing entry doesn't churn the gauge.
//
// Bounds:
//
//   - Two trackers per Server (legacy sessions and stateless callers), wired by
//     startMCPSessionTracker. Cross-process aggregation is not in scope.
//   - Both trackers key entries by fixed-size SHA-256 digests (of
//     Mcp-Session-Id for legacy sessions and caller identity for stateless
//     callers), capped at 32 entries per user. Expired entries are removed
//     within TTL + sweep interval.

const (
	// Over-cap legacy sessions are simply not counted: the gauge undercounts rather than growing.
	mcpSessionsPerUser         = 32
	mcpStatelessCallersPerUser = 32

	// defaultMCPSessionTTL is the default eviction window. Conservative
	// enough that a long-idle agent session (Claude Desktop sitting
	// open overnight while the user is in meetings) doesn't get
	// double-counted, but tight enough that a crashed client clears
	// within an hour. Override via PAD_MCP_SESSION_TTL.
	defaultMCPSessionTTL = 30 * time.Minute

	// defaultMCPSessionSweepInterval is how often the sweeper walks
	// the map. Smaller than the TTL so a crashed session is evicted
	// within ttl + sweep_interval at worst. Override via
	// PAD_MCP_SESSION_SWEEP_INTERVAL.
	defaultMCPSessionSweepInterval = 5 * time.Minute
)

// mcpSessionTracker is the session lifecycle bookkeeper described
// above. Field-level concurrency: mu guards sessions and group accounting; ttl is
// immutable post-construction; stop is signalled-once via stopped.
type mcpSessionTracker struct {
	mu       sync.Mutex
	sessions map[string]time.Time

	// Optional per-group cap, configured via newCappedMCPSessionTracker.
	maxPerGroup int
	groups      map[string]string
	groupCounts map[string]int

	ttl      time.Duration
	stop     chan struct{}
	stopped  sync.Once
	onChange func(count int)
}

// newMCPSessionTracker constructs a tracker with no per-group cap, the given
// TTL, and optional onChange callback. ttl <= 0 falls back to the default;
// onChange may be nil (the tracker still works, just without gauge
// updates — useful in tests).
func newMCPSessionTracker(ttl time.Duration, onChange func(count int)) *mcpSessionTracker {
	return newCappedMCPSessionTracker(ttl, onChange, 0)
}

// newCappedMCPSessionTracker constructs a tracker with an optional per-group
// cap. maxPerGroup <= 0 disables the per-group cap; positive values initialize
// the group accounting maps alongside maxPerGroup.
func newCappedMCPSessionTracker(ttl time.Duration, onChange func(count int), maxPerGroup int) *mcpSessionTracker {
	if ttl <= 0 {
		ttl = defaultMCPSessionTTL
	}
	t := &mcpSessionTracker{
		sessions: make(map[string]time.Time),
		ttl:      ttl,
		stop:     make(chan struct{}),
		onChange: onChange,
	}
	if maxPerGroup > 0 {
		t.maxPerGroup = maxPerGroup
		t.groups = make(map[string]string)
		t.groupCounts = make(map[string]int)
	}
	return t
}

// touch inserts or refreshes an entry. No-op on empty id (defensive:
// callers pre-filter, but a missing header should never bump anything).
// Fires onChange only when the size actually changes (insert, not
// refresh) so the gauge doesn't churn on every per-session tool call.
//
// Critical: onChange is called WHILE holding mu, not after the
// unlock. Releasing the
// lock before the callback lets two concurrent inserts compute
// (n=1, n=2) under the lock, then race to write Set(1) and Set(2)
// on the gauge. Last writer wins on the gauge, but the map state
// is "2 sessions" — gauge would permanently disagree with size.
// Holding the lock serializes the (compute n, observe n) pair so
// every onChange invocation reflects a consistent map snapshot.
//
// Safety: onChange is the gauge.Set closure wired by
// wireMCPSessionGauges; it doesn't reach back into the tracker so
// there's no re-entrancy risk. If a future caller wires an onChange
// that DID re-enter (e.g. calls touch from the callback), this will
// deadlock — that's a deliberate trade-off (correctness over
// re-entrancy) and the deadlock is a clear failure mode rather than
// silent metric corruption.
func (t *mcpSessionTracker) touch(id string) {
	t.touchGrouped("", id)
}

// touchGrouped applies the optional group cap to new entries. Existing entries
// always refresh, including when the group is full. See touch for onChange's
// lock-held callback contract.
func (t *mcpSessionTracker) touchGrouped(group, id string) {
	if id == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	_, existed := t.sessions[id]
	if !existed && t.maxPerGroup > 0 {
		if t.groupCounts[group] >= t.maxPerGroup {
			return
		}
		t.groups[id] = group
		t.groupCounts[group]++
	}
	t.sessions[id] = time.Now().UTC()
	if !existed && t.onChange != nil {
		t.onChange(len(t.sessions))
	}
}

// setOnChange replaces the size callback and reports the current size
// through it, so a gauge wired after entries exist starts from the real count.
// Runs under mu, like every other onChange call.
func (t *mcpSessionTracker) setOnChange(fn func(count int)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.onChange = fn
	if fn != nil {
		fn(len(t.sessions))
	}
}

// evict removes an entry. No-op on empty id or unknown id. Fires
// onChange only when an entry was actually removed. See touch's
// comment for why onChange runs under the lock.
func (t *mcpSessionTracker) evict(id string) {
	if id == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	_, existed := t.sessions[id]
	if existed {
		t.removeLocked(id)
	}
	if existed && t.onChange != nil {
		t.onChange(len(t.sessions))
	}
}

// removeLocked removes an existing entry and frees its group slot. mu must be held.
func (t *mcpSessionTracker) removeLocked(id string) {
	delete(t.sessions, id)
	if t.maxPerGroup > 0 {
		group := t.groups[id]
		delete(t.groups, id)
		t.groupCounts[group]--
		if t.groupCounts[group] == 0 {
			delete(t.groupCounts, group)
		}
	}
}

// sweep walks the map, evicts entries older than ttl, and returns
// the eviction count. onChange fires once at the end with the new
// total — single observation regardless of how many were evicted,
// which avoids spurious gauge oscillation on a large sweep. Same
// lock-held-across-callback contract as touch / evict.
func (t *mcpSessionTracker) sweep() int {
	cutoff := time.Now().UTC().Add(-t.ttl)
	t.mu.Lock()
	defer t.mu.Unlock()
	var evicted int
	for id, last := range t.sessions {
		if last.Before(cutoff) {
			t.removeLocked(id)
			evicted++
		}
	}
	if evicted > 0 && t.onChange != nil {
		t.onChange(len(t.sessions))
	}
	return evicted
}

// size returns the current entry count. Used by tests and by
// startMCPSessionTracker's initial gauge prime.
func (t *mcpSessionTracker) size() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.sessions)
}

// run drives the periodic sweeper at the given interval. Exits on
// stop. Tracked via Server.bg so Stop() can drain in-flight sweeps
// before the process exits.
func (t *mcpSessionTracker) run(interval time.Duration) {
	if interval <= 0 {
		interval = defaultMCPSessionSweepInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-t.stop:
			return
		case <-ticker.C:
			if n := t.sweep(); n > 0 {
				slog.Debug("mcp session sweep evicted stale entries", "evicted", n, "remaining", t.size())
			}
		}
	}
}

// shutdown signals the sweeper to exit. Idempotent — safe to call
// from Server.Stop alongside other shutdown paths that may have
// already fired during a test that exercises shutdown twice.
func (t *mcpSessionTracker) shutdown() {
	t.stopped.Do(func() {
		close(t.stop)
	})
}

// SetMCPSessionTrackerConfig stashes ttl + sweep-interval overrides
// for both trackers before they are started. Either may be 0 to
// keep the package default. Must be called before SetMCPTransport
// (which spawns the trackers via startMCPSessionTracker); calling
// after has no effect because the trackers read these fields once
// at construction time.
//
// Wired by cmd/pad from PAD_MCP_SESSION_TTL /
// PAD_MCP_SESSION_SWEEP_INTERVAL so operators can tune both gauges'
// staleness floor without recompiling.
func (s *Server) SetMCPSessionTrackerConfig(ttl, sweepInterval time.Duration) {
	s.mcpSessionTTL = ttl
	s.mcpSessionSweepInterval = sweepInterval
}

// startMCPSessionTracker constructs both trackers and spawns their sweep
// goroutines. Called once at startup from SetMCPTransport (alongside
// startMCPAuditWriter). No-op if already started — supports the
// test pattern where multiple Server instances over a shared store
// would otherwise double-spawn.
//
// Reads ttl + sweep interval from the Server fields populated by
// SetMCPSessionTrackerConfig. Zero values fall back to the package
// defaults.
func (s *Server) startMCPSessionTracker() {
	if s.mcpSessions != nil {
		return
	}
	s.mcpSessions = newCappedMCPSessionTracker(s.mcpSessionTTL, nil, mcpSessionsPerUser)
	s.mcpStatelessCallers = newCappedMCPSessionTracker(s.mcpSessionTTL, nil, mcpStatelessCallersPerUser)
	s.wireMCPSessionGauges()
	sweepInterval := s.mcpSessionSweepInterval
	s.goAsync(func() {
		s.mcpSessions.run(sweepInterval)
	})
	s.goAsync(func() {
		s.mcpStatelessCallers.run(sweepInterval)
	})
}

// wireMCPSessionGauges points both trackers at their gauges once both the
// trackers and the metrics registry exist. Order-independent: called from
// startMCPSessionTracker and from SetMetrics, because the server binary starts
// the MCP transport before it sets metrics.
func (s *Server) wireMCPSessionGauges() {
	if s.metrics == nil || s.mcpSessions == nil || s.mcpStatelessCallers == nil {
		return
	}
	sessions := s.metrics.MCPActiveSessions
	s.mcpSessions.setOnChange(func(n int) {
		sessions.Set(float64(n))
	})
	callers := s.metrics.MCPActiveStatelessCallers
	s.mcpStatelessCallers.setOnChange(func(n int) {
		callers.Set(float64(n))
	})
}

// stopMCPSessionTracker signals both sweepers to exit. Called from
// Server.Stop. Idempotent.
func (s *Server) stopMCPSessionTracker() {
	if s.mcpSessions != nil {
		s.mcpSessions.shutdown()
	}
	if s.mcpStatelessCallers != nil {
		s.mcpStatelessCallers.shutdown()
	}
}

// trackMCPSession is the per-request hook the audit middleware calls
// after next.ServeHTTP. It pulls the session id from the response
// header (set by mcp-go on initialize responses) or the request
// header (echoed by the client on subsequent requests), hashes it to
// a fixed-size SHA-256 digest, and either touches (capped per user at
// mcpSessionsPerUser) or evicts based on the request method.
//
// Method semantics:
//   - HTTP DELETE on /mcp is the spec'd session-end signal. Evict
//     unconditionally; failed DELETEs don't matter (the client
//     considers the session over either way).
//   - Anything else is a per-message call; touch updates lastSeen.
//
// Status filter: only touch on successful or unknown-status responses
// (httpStatus 0 covers the no-status case from inner handlers that
// never called WriteHeader). A failed initialize doesn't open a
// session — touching anyway would re-introduce the original drift bug
// in a subtler form. classifyMCPResult collapses 0+200 to "ok" for
// the audit row's status, so this matches the audit row's view.
//
// No-op when the tracker isn't wired (selfhost / tests).
//
// Modern requests are excluded from this gauge and counted by the stateless-
// callers gauge using user + token + client name: that era has no per-connection
// value. Two agents on one token with the same client name count once, an
// accepted undercount.
const mcpSessionIDHeader = "Mcp-Session-Id"

func mcpSessionKey(id string) string {
	sum := sha256.Sum256([]byte(id))
	return string(sum[:])
}

func (s *Server) trackMCPSession(reqHeader, respHeader func(string) string, method string, httpStatus int, userID string) {
	if mcp.IsModernProtocol(reqHeader(mcp.HeaderProtocolVersion)) || s.mcpSessions == nil {
		return
	}
	id := respHeader(mcpSessionIDHeader)
	if id == "" {
		id = reqHeader(mcpSessionIDHeader)
	}
	if id == "" {
		return
	}
	key := mcpSessionKey(id)
	if method == "DELETE" {
		s.mcpSessions.evict(key)
		return
	}
	if httpStatus != 0 && (httpStatus < 200 || httpStatus >= 300) {
		return
	}
	s.mcpSessions.touchGrouped(userID, key)
}

// trackMCPStatelessCaller counts successful modern requests by a SHA-256 digest
// of caller identity, with entries capped per user at mcpStatelessCallersPerUser.
// DELETE never creates or evicts a caller; inactivity expires it via the TTL.
func (s *Server) trackMCPStatelessCaller(reqHeader func(string) string, method string, httpStatus int, userID, tokenKind, tokenRef string, body []byte) {
	if s.mcpStatelessCallers == nil || !mcp.IsModernProtocol(reqHeader(mcp.HeaderProtocolVersion)) || method == http.MethodDelete {
		return
	}
	if httpStatus != 0 && (httpStatus < 200 || httpStatus >= 300) {
		return
	}
	key := sha256.Sum256([]byte(userID + "\x00" + tokenKind + "\x00" + tokenRef + "\x00" + mcpStatelessClientName(body)))
	s.mcpStatelessCallers.touchGrouped(userID, string(key[:]))
}

func mcpStatelessClientName(body []byte) string {
	var request struct {
		Params struct {
			Meta map[string]json.RawMessage `json:"_meta"`
		} `json:"params"`
	}
	if json.Unmarshal(body, &request) != nil {
		return ""
	}
	var clientInfo struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(request.Params.Meta[mcp.MetaKeyClientInfo], &clientInfo) != nil {
		return ""
	}
	return clientInfo.Name
}
