package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	padserver "github.com/PerpetualSoftware/pad/internal/server"
)

// Remote MCP caller identity (BUG-2772, IDEA-2791 Tier B).
//
// A remote /mcp write used to reach the handlers with no X-Pad-Agent, so it
// was recorded as the human. The client's own declaration, MCP clientInfo, is
// now the agent name:
//
//  1. a MODERN request carries clientInfo in its own _meta (stateless; nothing
//     to remember, and it works across instances);
//  2. a LEGACY client sends clientInfo once, at initialize, and echoes the
//     Mcp-Session-Id pad issued on every later request (measured: Claude Code
//     2.1.294), so ClientRegistry remembers it by that id. mcp-go's own session
//     state does not survive pad's stateless transport: a later POST gets an
//     ephemeral session that never saw initialize;
//  3. otherwise no name, and the write is STILL an agent write (an app acting
//     for the user), never the human and never a guessed name.
//
// Self-declared, recorded verbatim, like the CLI's X-Pad-Agent.

const (
	// clientRegistryTTL matches the active-sessions tracker's idle window
	// (TASK-1120): a session unused this long is forgotten.
	clientRegistryTTL = 30 * time.Minute
	// clientRegistryMax bounds memory; past it the stalest entry goes.
	clientRegistryMax = 10000
	// maxClientNameRunes bounds cleaned client names and versions.
	maxClientNameRunes = 128
	// remoteAgentFallback names a remote caller in its lease holder when it
	// declared nothing. Never stored as the agent name.
	remoteAgentFallback = "mcp-client"
)

// ClientRegistry remembers each legacy session's clientInfo by the
// Mcp-Session-Id pad issued at initialize AND the user who initialized it.
// Per instance and in memory: a request that lands on another instance, or
// after a restart, falls back to the nameless agent write.
//
// The user is part of the key because the transport accepts any incoming
// Mcp-Session-Id: keyed on the id alone, a caller who learned another
// session's id could send it and have its own writes carry that session's
// declared name. Keyed on (user, id), the only name a caller can reach is
// one its own account declared.
type ClientRegistry struct {
	mu      sync.Mutex
	entries map[string]*clientEntry
	now     func() time.Time
	// owner returns the authenticated user's id from a request's context,
	// "" when there is none (then nothing is recorded or looked up).
	owner func(context.Context) string
}

type clientEntry struct {
	name string
	seen time.Time
}

// NewClientRegistry returns an empty registry.
func NewClientRegistry() *ClientRegistry {
	return &ClientRegistry{entries: map[string]*clientEntry{}, now: time.Now, owner: currentUserID}
}

// currentUserID is the id of the user the /mcp auth middleware put on the
// request's context.
func currentUserID(ctx context.Context) string {
	if u, ok := padserver.CurrentUserFromContext(ctx); ok && u != nil {
		return u.ID
	}
	return ""
}

// registryKey binds a session id to the user who presented it; "" when
// either is missing, which records and finds nothing.
func registryKey(userID, sessionID string) string {
	if userID == "" || sessionID == "" {
		return ""
	}
	return userID + "\x00" + sessionID
}

// record stores a session's client name, evicting expired and, past the
// bound, the stalest entries.
func (r *ClientRegistry) record(key, name string) {
	if r == nil || key == "" || name == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	if len(r.entries) >= clientRegistryMax {
		var oldestID string
		var oldest time.Time
		for id, e := range r.entries {
			if now.Sub(e.seen) > clientRegistryTTL {
				delete(r.entries, id)
				continue
			}
			if oldestID == "" || e.seen.Before(oldest) {
				oldestID, oldest = id, e.seen
			}
		}
		if len(r.entries) >= clientRegistryMax && oldestID != "" {
			delete(r.entries, oldestID)
		}
	}
	r.entries[key] = &clientEntry{name: name, seen: now}
}

// lookup returns a live session's client name and refreshes it.
func (r *ClientRegistry) lookup(key string) string {
	if r == nil || key == "" {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[key]
	if !ok {
		return ""
	}
	now := r.now()
	if now.Sub(e.seen) > clientRegistryTTL {
		delete(r.entries, key)
		return ""
	}
	e.seen = now
	return e.name
}

// hooks records legacy initialization and logs the client declared by each
// initialize or server/discover request. Never log tokens or headers.
func (r *ClientRegistry) hooks() *server.Hooks {
	h := &server.Hooks{}
	h.AddAfterInitialize(func(ctx context.Context, _ any, msg *mcp.InitializeRequest, _ *mcp.InitializeResult) {
		if msg == nil {
			return
		}
		info := msg.Params.ClientInfo
		sessionID := ""
		if s := server.ClientSessionFromContext(ctx); s != nil {
			sessionID = s.SessionID()
		}
		slog.Info("mcp client initialized",
			"client_name", cleanClientName(info.Name),
			"client_version", cleanClientName(info.Version),
			"protocol_version", msg.Params.ProtocolVersion,
			"transport", "streamable-http",
			"session_tracked", sessionID != "")
		r.record(registryKey(r.owner(ctx), sessionID), cleanClientName(info.Name))
	})
	h.AddAfterDiscover(func(ctx context.Context, _ any, _ *mcp.DiscoverRequest, _ *mcp.DiscoverResult) {
		var name, version string
		if info := server.RequestProtocolInfoFromContext(ctx); info != nil && info.ClientInfo != nil {
			name = cleanClientName(info.ClientInfo.Name)
			version = cleanClientName(info.ClientInfo.Version)
		}
		slog.Info("mcp client initialized",
			"client_name", name,
			"client_version", version,
			"protocol_version", server.RequestProtocolVersion(ctx),
			"transport", "streamable-http",
			"session_tracked", false)
	})

	return h
}

// cleanClientName trims a client-declared string and drops control
// characters, so a log line or a stored name cannot be forged by it, and
// keeps at most maxClientNameRunes runes, so a declared name cannot grow a
// log line to the request body limit. The server's agentNameFromRequest
// bounds the stored length further.
func cleanClientName(s string) string {
	var b strings.Builder
	n := 0
	for _, c := range strings.TrimSpace(s) {
		if c < 0x20 || c == 0x7f {
			continue
		}
		if n == maxClientNameRunes {
			break
		}
		b.WriteRune(c)
		n++
	}
	return b.String()
}

// RemoteCaller is the identity a remote /mcp request writes under.
type RemoteCaller struct {
	// Name is the declared client name ("claude-code"); empty when the
	// client declared nothing, which still records an agent write.
	Name string
	// LeaseHolder is the default lease holder label: Name, or
	// remoteAgentFallback. Display only (TASK-3613).
	LeaseHolder string
	// WorkerID is the default lease worker id, derived from the account and
	// the MCP session, so two connections of one client do not silently
	// share a lease (BUG-2772's goal, carried by the worker id since
	// TASK-3613). "" for a request with no session, which claims name-only
	// unless it passes worker_id itself.
	WorkerID string
}

// resolveRemoteCaller uses only request metadata for modern callers. Legacy
// callers can fall back to their session's registered identity.
func (r *ClientRegistry) resolveRemoteCaller(ctx context.Context) RemoteCaller {
	name := ""
	if info := server.RequestProtocolInfoFromContext(ctx); info != nil && info.ClientInfo != nil {
		name = cleanClientName(info.ClientInfo.Name)
	}
	sessionID := ""
	if !server.IsModernRequest(ctx) {
		if s := server.ClientSessionFromContext(ctx); s != nil {
			sessionID = s.SessionID()
		}
		if name == "" && r != nil {
			name = r.lookup(registryKey(r.owner(ctx), sessionID))
		}
	}
	base := name
	if base == "" {
		base = remoteAgentFallback
	}
	worker, _ := ctx.Value(explicitWorkerKey{}).(string)
	if worker == "" && r != nil {
		worker = sessionWorkerID(r.owner(ctx), sessionID)
	}
	return RemoteCaller{Name: name, LeaseHolder: base, WorkerID: worker}
}

// sessionWorkerID derives a stable lease worker id from the account and the
// MCP session id (TASK-3613): the same session always gets the same id, so a
// legacy client that re-sends its session id after a reconnect resumes its
// own leases, and two sessions get two ids. The account is in the hash as
// well as in the store's match, so a session id another account presents
// derives a different id. "" without both.
func sessionWorkerID(userID, sessionID string) string {
	if userID == "" || sessionID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("pad-lease-worker\x00" + userID + "\x00" + sessionID))
	return "wk_" + hex.EncodeToString(sum[:16])
}

// explicitWorkerKey carries a call's own `worker_id` param (TASK-3613) from
// the dispatcher to resolveRemoteCaller, ahead of the session-derived id.
type explicitWorkerKey struct{}

func withExplicitWorkerID(ctx context.Context, worker string) context.Context {
	return context.WithValue(ctx, explicitWorkerKey{}, worker)
}
