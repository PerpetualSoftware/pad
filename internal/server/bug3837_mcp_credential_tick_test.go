package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/oauth"
	"github.com/mark3labs/mcp-go/mcp"
)

// BUG-3837: a long-lived MCP stream ends with its credential. The transport
// here is a stub that commits an event stream and then holds it until its
// context ends, which is how mcp-go's GET and listen loops leave.

type bug3837Fixture struct {
	srv      *Server
	user     *models.User
	pat      *models.APITokenWithSecret
	access   string
	refresh  string
	clientID string
	reqID    chan string // OAuth request ids seen by the transport
	// emit makes the transport write notification frames until its context
	// ends, one Write per frame, as mcp-go's writeSSEEvent does.
	emit atomic.Bool
}

func newBug3837Fixture(t *testing.T, accessLifespan time.Duration) *bug3837Fixture {
	t.Helper()
	srv := testServer(t)
	srv.SetCloudMode("test-secret")
	srv.mcpCredentialRevalOverride = 5 * time.Millisecond
	f := &bug3837Fixture{srv: srv, reqID: make(chan string, 16)}
	srv.SetMCPTransport(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if kind, ref := MCPTokenIdentityFromContext(r.Context()); kind == "oauth" {
			f.reqID <- ref
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		for f.emit.Load() {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(time.Millisecond):
			}
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", `{"jsonrpc":"2.0","method":"notifications/message"}`)
			w.(http.Flusher).Flush()
		}
		<-r.Context().Done()
	}), testCanonicalAudience, testAuthServerURL, nil)
	o, err := oauth.NewServer(oauth.Config{
		Store:               srv.store,
		HMACSecret:          bytes32ForTest(),
		AllowedAudience:     testCanonicalAudience,
		AccessTokenLifespan: accessLifespan,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.SetOAuthServer(o)

	user, sessionToken := loginTestUser(t, srv)
	f.user = user
	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "BUG-3837"})
	if err != nil {
		t.Fatal(err)
	}
	f.pat, err = srv.store.CreateAPIToken(user.ID, models.APITokenCreate{Name: "bug3837", WorkspaceID: ws.ID}, 30, 0)
	if err != nil {
		t.Fatal(err)
	}
	csrfTok := readCSRFFromCookie(t, srv, sessionToken)
	clientID := registerTestClient(t, srv, "https://app.test/cb")
	// Minted last, so a short lifespan is not spent on the setup above.
	tokens := runAuthCodeFlow(t, srv, sessionToken, csrfTok, clientID,
		"verifier-bug3837-quick-brown-fox-jumps-over-lazy-dog-12")
	f.clientID = clientID
	f.access, _ = tokens["access_token"].(string)
	f.refresh, _ = tokens["refresh_token"].(string)
	if f.access == "" || f.refresh == "" {
		t.Fatalf("missing access or refresh token: %v", tokens)
	}
	return f
}

// open starts a long-lived MCP request (a GET stream, or a listen POST) and
// returns a channel closed when its handler returns.
func (f *bug3837Fixture) open(t *testing.T, bearer string, listen bool) <-chan struct{} {
	t.Helper()
	return f.openAs(t, "Bearer", bearer, listen)
}

func (f *bug3837Fixture) openWithScheme(t *testing.T, scheme, bearer string) <-chan struct{} {
	t.Helper()
	return f.openAs(t, scheme, bearer, false)
}

func (f *bug3837Fixture) openAs(t *testing.T, scheme, bearer string, listen bool) <-chan struct{} {
	t.Helper()
	done, _ := f.openRecorded(t, scheme, bearer, listen)
	return done
}

// openRecorded is openAs, and also returns the response recorder. Read its
// body only after done is closed.
func (f *bug3837Fixture) openRecorded(t *testing.T, scheme, bearer string, listen bool) (<-chan struct{}, *deadlineRecorder) {
	t.Helper()
	rec := newDeadlineRecorder()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req := httptest.NewRequest("GET", "/mcp", nil)
	if listen {
		// A modern-era listen, the only kind admission counts (BUG-3835).
		req = httptest.NewRequest("POST", "/mcp",
			strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"subscriptions/listen","params":{"_meta":{"`+
				mcp.MetaKeyProtocolVersion+`":"`+mcp.ProtocolVersion20260728+`"}}}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set(mcp.HeaderProtocolVersion, mcp.ProtocolVersion20260728)
		req.Header.Set(mcp.HeaderMethod, string(mcp.MethodSubscriptionsListen))
	}
	req.Header.Set("Authorization", scheme+" "+bearer)
	req.RemoteAddr = "192.0.2.1:1234"
	req = req.WithContext(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.srv.ServeHTTP(rec, req)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for f.srv.admission().heldTotal() == 0 {
		select {
		case <-done:
			t.Fatal("the stream ended before it took a slot")
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the stream never took a slot")
		}
		time.Sleep(time.Millisecond)
	}
	return done, rec
}

func (f *bug3837Fixture) assertEnds(t *testing.T, done <-chan struct{}, why string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s: the stream is still open", why)
	}
	if held := f.srv.admission().heldTotal(); held != 0 {
		t.Fatalf("%s: slots held after the stream ended = %d, want 0", why, held)
	}
}

func (f *bug3837Fixture) assertStaysOpen(t *testing.T, done <-chan struct{}, ticks int) {
	t.Helper()
	select {
	case <-done:
		t.Fatalf("a live credential's stream ended within %d ticks", ticks)
	case <-time.After(time.Duration(ticks) * f.srv.mcpCredentialRevalOverride):
	}
}

func TestMCP_BUG3837_RevokedPATEndsGETAndListen(t *testing.T) {
	for _, listen := range []bool{false, true} {
		name := map[bool]string{false: "GET", true: "listen"}[listen]
		t.Run(name, func(t *testing.T) {
			f := newBug3837Fixture(t, 0)
			done := f.open(t, f.pat.Token, listen)
			f.assertStaysOpen(t, done, 20)
			if _, err := f.srv.store.DeleteAPITokenScoped(f.pat.ID, f.pat.WorkspaceID); err != nil {
				t.Fatal(err)
			}
			f.assertEnds(t, done, "PAT revoked")
		})
	}
}

func TestMCP_BUG3837_RevokedOAuthGrantEndsGETAndListen(t *testing.T) {
	for _, listen := range []bool{false, true} {
		name := map[bool]string{false: "GET", true: "listen"}[listen]
		t.Run(name, func(t *testing.T) {
			f := newBug3837Fixture(t, 0)
			done := f.open(t, f.access, listen)
			// A live OAuth stream survives its ticks: without the OAuth
			// door it reached the no-kind branch and closed on the first.
			f.assertStaysOpen(t, done, 20)
			if err := f.srv.store.RevokeOAuthGrant(<-f.reqID); err != nil {
				t.Fatal(err)
			}
			f.assertEnds(t, done, "OAuth grant revoked")
		})
	}
}

// The lifespan leaves the fixture's setup seconds of margin before the token
// expires; the stream must be admitted on a live token.
func TestMCP_BUG3837_ExpiredOAuthTokenEndsTheStream(t *testing.T) {
	f := newBug3837Fixture(t, 5*time.Second)
	done := f.open(t, f.access, false)
	f.assertStaysOpen(t, done, 20)
	f.assertEnds(t, done, "OAuth access token expired")
}

// OAuth, because the PAT door already refuses a disabled user's token and
// fosite's introspection does not look at the user at all.
func TestMCP_BUG3837_DisabledUserEndsTheStream(t *testing.T) {
	f := newBug3837Fixture(t, 0)
	done := f.open(t, f.access, false)
	f.assertStaysOpen(t, done, 20)
	// Disabled directly, with the credential left live, so only the user
	// re-check can end the stream.
	if _, err := f.srv.store.DB().Exec(`UPDATE users SET disabled_at = ? WHERE id = ?`,
		time.Now().UTC().Format(time.RFC3339), f.user.ID); err != nil {
		t.Fatal(err)
	}
	f.assertEnds(t, done, "user disabled")
}

// A tick that cannot ask (a storage failure under fosite, which it wraps in
// the same outer error as a revoked token) keeps the stream, as the session
// and PAT doors do: closing every OAuth stream on a database blip would be an
// outage, not a revocation.
func TestMCP_BUG3837_OAuthStoreFailureKeepsTheStream(t *testing.T) {
	f := newBug3837Fixture(t, 0)
	done := f.open(t, f.access, false)
	exec := func(q string) {
		t.Helper()
		if _, err := f.srv.store.DB().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`ALTER TABLE oauth_access_tokens RENAME TO oauth_access_tokens_bug3837`)
	f.assertStaysOpen(t, done, 20)
	exec(`ALTER TABLE oauth_access_tokens_bug3837 RENAME TO oauth_access_tokens`)
	if err := f.srv.store.RevokeOAuthGrant(<-f.reqID); err != nil {
		t.Fatal(err)
	}
	f.assertEnds(t, done, "OAuth grant revoked after the store recovered")
}

// A deleted token row (fosite ErrNotFound) ends the stream.
func TestMCP_BUG3837_DeletedOAuthTokenEndsTheStream(t *testing.T) {
	f := newBug3837Fixture(t, 0)
	done := f.open(t, f.access, false)
	f.assertStaysOpen(t, done, 20)
	if _, err := f.srv.store.DB().Exec(`DELETE FROM oauth_access_tokens WHERE request_id = ?`, <-f.reqID); err != nil {
		t.Fatal(err)
	}
	f.assertEnds(t, done, "OAuth access token row deleted")
}

// The bearer scheme is case-insensitive (RFC 6750), and admission accepts
// "bearer <tok>". The tick must read the token the same way. A
// case-sensitive read fails one of two ways: the PAT door finds no token and
// closes a live stream, and fosite rejects the whole header as a malformed
// token, which is "could not ask", so a REVOKED OAuth stream stays open. Each
// subtest therefore checks both halves: open across ticks, then ended by a
// revocation.
func TestMCP_BUG3837_LowercaseBearerIsReadLikeAdmission(t *testing.T) {
	t.Run("pat", func(t *testing.T) {
		f := newBug3837Fixture(t, 0)
		done := f.openWithScheme(t, "bearer", f.pat.Token)
		f.assertStaysOpen(t, done, 20)
		if _, err := f.srv.store.DeleteAPITokenScoped(f.pat.ID, f.pat.WorkspaceID); err != nil {
			t.Fatal(err)
		}
		f.assertEnds(t, done, "PAT revoked")
	})
	t.Run("oauth", func(t *testing.T) {
		f := newBug3837Fixture(t, 0)
		done := f.openWithScheme(t, "bearer", f.access)
		f.assertStaysOpen(t, done, 20)
		if err := f.srv.store.RevokeOAuthGrant(<-f.reqID); err != nil {
			t.Fatal(err)
		}
		f.assertEnds(t, done, "OAuth grant revoked")
	})
}

// A deleted user ends the stream, not "could not ask": GetUser reports a
// missing row as (nil, nil), and the tick reads nil as gone. Driven directly,
// because deleting a user cascades to its tokens, so the credential door
// would end the stream first and hide this branch. The user row is deleted on
// one connection with foreign keys off, so the PAT survives and still names
// the stream's user: the credential door stays live and only the user
// re-check can end the stream.
func TestMCP_BUG3837_DeletedUserIsNotStillValid(t *testing.T) {
	f := newBug3837Fixture(t, 0)
	owner := f.pat.UserID
	conn, err := f.srv.store.DB().Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{`PRAGMA foreign_keys = OFF`, `DELETE FROM users WHERE id = '` + owner + `'`, `PRAGMA foreign_keys = ON`} {
		if _, err := conn.ExecContext(context.Background(), stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	conn.Close()
	if u, err := f.srv.store.GetUser(owner); err != nil || u != nil {
		t.Fatalf("GetUser(deleted) = %v, %v; want nil, nil (the premise)", u, err)
	}
	req := httptest.NewRequest("GET", "/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+f.pat.Token)
	ctx := WithCurrentUser(req.Context(), &models.User{ID: owner})
	ctx = context.WithValue(ctx, ctxAuthKind, authKindAPIToken)
	ctx = WithTokenScopes(ctx, f.pat.Scopes)
	req = req.WithContext(ctx)
	if !f.srv.streamCredentialStillValid(req) {
		t.Fatal("instrument: the PAT itself must still be live")
	}
	if f.srv.mcpStreamPrincipalStillValid(req) {
		t.Fatal("a stream whose user no longer exists is still valid")
	}
}

// A PAT whose owner is not the stream's user ends the stream at the
// credential door: an agent token moved to a claimer must not keep a stream
// opened as the unclaimed account.
func TestMCP_StreamTokenOwnerMismatchIsInvalid(t *testing.T) {
	f := newBug3837Fixture(t, 0)
	req := httptest.NewRequest("GET", "/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+f.pat.Token)
	ctx := WithCurrentUser(req.Context(), &models.User{ID: "another-user"})
	ctx = context.WithValue(ctx, ctxAuthKind, authKindAPIToken)
	ctx = WithTokenScopes(ctx, f.pat.Scopes)
	req = req.WithContext(ctx)
	if f.srv.streamCredentialStillValid(req) {
		t.Fatal("a PAT owned by another user than the stream's is still valid")
	}
}

// Rotation ends the stream (BUG-3837): a refresh rotation flips
// the old access token inactive, so a live stream opened with it ends at its
// next tick, even though the grant is live. Pinned with its three conditions:
// it ends at about the next tick after the rotation, it ends between frames
// (the tick only cancels the context, and the transport sees that between
// writes), and the rotated-in token opens a fresh stream that stays open.
func TestMCP_BUG3837_RefreshRotationEndsTheStreamAndTheNewTokenOpensOne(t *testing.T) {
	f := newBug3837Fixture(t, 0)
	// A tick long enough to measure "within one" against, short enough to run.
	const tick = 400 * time.Millisecond
	f.srv.mcpCredentialRevalOverride = tick
	f.emit.Store(true)
	done, rec := f.openRecorded(t, "Bearer", f.access, false)
	// Past the jittered first tick, so the next one is at most a tick away.
	f.assertStaysOpen(t, done, 2)

	code, body := bug3678Refresh(f.srv, f.clientID, f.refresh)
	rotated := time.Now()
	if code != http.StatusOK {
		t.Fatalf("refresh: status %d: %v", code, body)
	}
	newAccess, _ := body["access_token"].(string)
	if newAccess == "" || newAccess == f.access {
		t.Fatalf("refresh minted no new access token: %v", body)
	}
	f.assertEnds(t, done, "access token rotated out by a refresh")
	// The next tick is at most one interval away; the bound is two plus
	// slack, so it catches the override being ignored (the 60s production
	// interval), not scheduling noise under -race.
	if took := time.Since(rotated); took > 2*tick+2*time.Second {
		t.Fatalf("the stream ended %v after the rotation, want within about one tick (%v)", took, tick)
	}

	// The transport writes whole frames, one Write each, so these checks hold
	// as long as ending the stream never writes to it: the tick only cancels
	// the context. They are red on an end that writes to the stream (M12).
	frames := rec.Body.String()
	if n := strings.Count(frames, "event: message\n"); n == 0 {
		t.Fatal("instrument: the transport wrote no frames before the stream ended")
	}
	if !strings.HasSuffix(frames, "\n\n") {
		t.Fatalf("the stream ended mid-frame: body ends %q", frames[max(0, len(frames)-80):])
	}
	for _, frame := range strings.Split(strings.TrimSuffix(frames, "\n\n"), "\n\n") {
		if frame != `event: message`+"\n"+`data: {"jsonrpc":"2.0","method":"notifications/message"}` &&
			!strings.HasPrefix(frame, ":") {
			t.Fatalf("a half-written or foreign frame on the stream: %q", frame)
		}
	}

	f.emit.Store(false)
	fresh := f.open(t, newAccess, false)
	f.assertStaysOpen(t, fresh, 3)
}

// The tick runs only on the long-lived doors (where admitMCPStream took a
// slot). A tool call is an ordinary request: its credential was checked at
// admission, and it ends with its response, so a revocation mid-call must not
// cancel it.
func TestMCP_BUG3837_ToolCallIsNotTicked(t *testing.T) {
	f := newBug3837Fixture(t, 0)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest("POST", "/mcp",
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+f.pat.Token)
	req.RemoteAddr = "192.0.2.1:1234"
	req = req.WithContext(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.srv.ServeHTTP(newDeadlineRecorder(), req)
	}()
	f.assertStaysOpen(t, done, 5)
	if held := f.srv.admission().heldTotal(); held != 0 {
		t.Fatalf("instrument: a tool call took a stream slot (%d)", held)
	}
	if _, err := f.srv.store.DeleteAPITokenScoped(f.pat.ID, f.pat.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	f.assertStaysOpen(t, done, 20)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the tool call did not end with its client")
	}
}

// A user re-check that cannot ask (a storage failure reading the user) keeps
// the stream, as a credential door's store error does. OAuth, because fosite's
// introspection does not read the users table and the PAT door joins it.
func TestMCP_BUG3837_UserReadFailureKeepsTheStream(t *testing.T) {
	f := newBug3837Fixture(t, 0)
	done := f.open(t, f.access, false)
	exec := func(q string) {
		t.Helper()
		if _, err := f.srv.store.DB().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`ALTER TABLE users RENAME TO users_bug3837`)
	if _, err := f.srv.store.GetUser(f.user.ID); err == nil {
		exec(`ALTER TABLE users_bug3837 RENAME TO users`)
		t.Fatal("instrument: GetUser still succeeds with the users table renamed")
	}
	f.assertStaysOpen(t, done, 20)
	exec(`ALTER TABLE users_bug3837 RENAME TO users`)
	if err := f.srv.store.RevokeOAuthGrant(<-f.reqID); err != nil {
		t.Fatal(err)
	}
	f.assertEnds(t, done, "OAuth grant revoked after the store recovered")
}

// The OAuth door classifies by the error fosite returns, and fosite's
// introspection tries the access token, then falls back to reading it as a
// refresh token. In fosite v0.49.0 the fallback's error is scoped to its
// else-if (handler/oauth2/introspector.go), so the ACCESS lookup's error is
// the one returned: a store failure stays "could not ask" even when the
// fallback answers not found. Reading that as "could not ask" rests on that, and
// a fosite bump could flip it silently, so it is pinned against real fosite.
// The control is the same fallback after a definitive access answer.
func TestMCP_BUG3837_TransientAccessErrorIsNotReadAsRevocation(t *testing.T) {
	f := newBug3837Fixture(t, 0)
	ctx := context.Background()
	exec := func(q string) {
		t.Helper()
		if _, err := f.srv.store.DB().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	// The fallback reads the token with the strategy fosite uses, and must
	// find nothing, in both halves.
	refreshFindsNothing := func(why string) {
		t.Helper()
		owner, err := f.srv.oauthServer.GrantOwner(ctx, "refresh_token", f.access)
		if err != nil || owner != "" {
			t.Fatalf("instrument (%s): the refresh lookup of the access token = (%q, %v), want not found", why, owner, err)
		}
	}
	if got := f.srv.oauthLiveness(ctx, f.access); got != credentialValid {
		t.Fatalf("live token = %v, want valid", got)
	}

	exec(`ALTER TABLE oauth_access_tokens RENAME TO oauth_access_tokens_bug3837`)
	if _, err := f.srv.store.DB().Exec(`SELECT 1 FROM oauth_access_tokens`); err == nil {
		t.Fatal("instrument: the access lookup still succeeds with its table renamed")
	}
	refreshFindsNothing("access store failing")
	got := f.srv.oauthLiveness(ctx, f.access)
	exec(`ALTER TABLE oauth_access_tokens_bug3837 RENAME TO oauth_access_tokens`)
	if got != credentialUnknown {
		t.Fatalf("access store failing, refresh fallback not found = %v, want unknown (the stream is kept)", got)
	}

	// Control: the access row is gone, so the access lookup itself answers
	// not found, and the same fallback ends the stream.
	exec(`DELETE FROM oauth_access_tokens`)
	refreshFindsNothing("access row deleted")
	if got := f.srv.oauthLiveness(ctx, f.access); got != credentialInvalid {
		t.Fatalf("access row deleted, refresh fallback not found = %v, want invalid (the stream ends)", got)
	}
}
