package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/mark3labs/mcp-go/mcp"
	mcpgo "github.com/mark3labs/mcp-go/server"
)

// BUG-3835: the MCP transport's long-lived streams get a comment keepalive
// and take a slot in the shared stream admission gate. Built on BUG-3808's
// fixture: a real mcp-go transport behind the real router, over real TCP.

func (f *mcpStallFixture) userID(t *testing.T) string {
	t.Helper()
	u, err := f.srv.store.GetUserByEmail("mcp-stall@example.com")
	if err != nil || u == nil {
		t.Fatalf("fixture user: %v", err)
	}
	return u.ID
}

func waitHeld(t *testing.T, srv *Server, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for srv.admission().heldTotal() != want {
		if time.Now().After(deadline) {
			t.Fatalf("admission slots held = %d, want %d", srv.admission().heldTotal(), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// An IDLE GET stream whose client stopped reading ends, and frees its slot.
// Nothing is pumped: only the keepalive writes, so without it no write ever
// happens and #2182's deadline never fires (the bug). Release on
// write-deadline death. The stall is detected only because
// stalledStreamServer shrinks the send buffer and the keepalive interval;
// with default buffers a live non-reader is bounded by the budget instead
// (see mcp_stream_keepalive.go).
func TestMCP_BUG3835_IdleStalledGETEndsAndReleasesItsSlot(t *testing.T) {
	f := newMCPStallFixture(t)
	ts, wf := stalledStreamServer(t, f.srv)
	f.openGET(t, ts.URL, true, wf)
	assertSlotReleased(t, f.srv, wf)
	if f.unregistered.Load() == 0 {
		t.Fatal("the slot was released but the GET stream's session is still registered")
	}
}

// CONTROL: a reading client on an idle stream receives the comment, keeps
// its stream, and frees the slot when it closes the connection. Release on
// client close.
func TestMCP_BUG3835_ReadingIdleClientGetsKeepalives(t *testing.T) {
	f := newMCPStallFixture(t)
	f.srv.sseKeepaliveOverride = 20 * time.Millisecond
	ts := httptest.NewServer(f.srv)
	t.Cleanup(ts.Close)
	conn, br := f.openGET(t, ts.URL, false, nil)
	waitHeld(t, f.srv, 1)

	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	got := 0
	for got < 3 {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("read: %v (after %d keepalives)", err, got)
		}
		if line == ": keepalive\n" {
			got++
		}
	}
	if n := f.unregistered.Load(); n != 0 {
		t.Fatalf("a reading client's idle stream ended (unregistered=%d)", n)
	}
	conn.Close()
	waitHeld(t, f.srv, 0)
}

// Over the budget, a GET is a plain 429 sent before any SSE byte, and the
// transport never runs: no session is registered.
func TestMCP_BUG3835_GETOverTheBudgetIsAPlain429(t *testing.T) {
	f := newMCPStallFixture(t)
	f.srv.admission().setLimits(0, 1)
	ts := httptest.NewServer(f.srv)
	t.Cleanup(ts.Close)
	f.openGET(t, ts.URL, false, nil)
	waitHeld(t, f.srv, 1)

	req, _ := http.NewRequest("GET", ts.URL+"/mcp", nil)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+f.token)
	resp, body := doRefusable(t, req)
	assertPlainStreamRefusal(t, resp, body)
	if n := f.registered.Load(); n != 1 {
		t.Errorf("sessions registered = %d, want 1: the refused GET reached the transport", n)
	}
}

// doRefusable sends a request that should be refused. A response that is not
// a refusal may be a live event stream, which never reaches EOF, so its body
// is not read: the test fails at once instead of hanging.
func doRefusable(t *testing.T, req *http.Request) (*http.Response, []byte) {
	t.Helper()
	resp, err := isolatedTestClientWithTimeout(10 * time.Second).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status %d (Content-Type %q), want 429: the stream was served", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

func assertPlainStreamRefusal(t *testing.T, resp *http.Response, body []byte) {
	t.Helper()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status %d, want 429; body %s", resp.StatusCode, body)
	}
	if ra := resp.Header.Get("Retry-After"); ra != "5" {
		t.Errorf("Retry-After %q, want 5", ra)
	}
	if ct := resp.Header.Get("Content-Type"); isEventStream(ct) {
		t.Errorf("Content-Type %q: the refusal was committed as an event stream", ct)
	}
	var e struct {
		Error struct{ Code string } `json:"error"`
	}
	if err := json.Unmarshal(body, &e); err != nil || e.Error.Code != "sse_limit_exceeded" {
		t.Errorf("body %q, want a JSON error with code sse_limit_exceeded", body)
	}
}

// A subscriptions/listen POST over the budget is refused the same way, before
// the transport runs, so it leaves no session, subscription or goroutine. The
// listen carries a modern Mcp-Protocol-Version header and a matching
// Mcp-Method, which mcp-go requires before it serves one: such a listen IS
// still counted
// (an always-false header gate turns this red).
func TestMCP_BUG3835_RefusedListenLeavesNothing(t *testing.T) {
	f := newMCPStallFixture(t)
	f.srv.admission().setLimits(0, 1)
	release, refusal := f.srv.admission().acquire(f.userID(t))
	if refusal != admissionRefusalNone {
		t.Fatal(refusal)
	}
	defer release()
	ts := httptest.NewServer(f.srv)
	t.Cleanup(ts.Close)

	req, _ := http.NewRequest("POST", ts.URL+"/mcp", strings.NewReader(
		`{"jsonrpc":"2.0","id":7,"method":"subscriptions/listen","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"`+mcp.ProtocolVersion20260728+`"}}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+f.token)
	req.Header.Set(mcp.HeaderProtocolVersion, mcp.ProtocolVersion20260728)
	req.Header.Set(mcp.HeaderMethod, string(mcp.MethodSubscriptionsListen))
	resp, body := doRefusable(t, req)
	assertPlainStreamRefusal(t, resp, body)
	if n := f.registered.Load(); n != 0 {
		t.Errorf("sessions registered = %d, want 0", n)
	}
	if held := f.srv.admission().heldTotal(); held != 1 {
		t.Errorf("slots held = %d, want 1 (only the test's own)", held)
	}
}

// On a served modern POST, admission decides from the Mcp-Method header alone
// and never reads the body, so a modern request is not buffered a second time
// ahead of the transport. Every method other than subscriptions/listen, and a
// missing header, is not counted.
func TestMCP_BUG3835_ModernListenIsDetectedFromTheMethodHeader(t *testing.T) {
	cases := []struct {
		method string
		want   bool
	}{
		{string(mcp.MethodSubscriptionsListen), true},
		{string(mcp.MethodToolsCall), false},
		{"SUBSCRIPTIONS/LISTEN", false},
		{"", false},
	}
	for _, c := range cases {
		body := &bug3835CountingBody{Reader: strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"subscriptions/listen"}`)}
		r := httptest.NewRequest("POST", "/mcp", nil)
		r.Body = body
		r.Header.Set(mcp.HeaderProtocolVersion, mcp.ProtocolVersion20260728)
		if c.method != "" {
			r.Header.Set(mcp.HeaderMethod, c.method)
		}
		if got := mcpLongLivedRequest(r, func(string) bool { return true }); got != c.want {
			t.Errorf("Mcp-Method %q: counted = %v, want %v", c.method, got, c.want)
		}
		if body.reads != 0 {
			t.Errorf("Mcp-Method %q: admission read the body %d times", c.method, body.reads)
		}
		if r.Body != io.ReadCloser(body) {
			t.Errorf("Mcp-Method %q: admission replaced the body", c.method)
		}
	}
}

// The header decision's premise, pinned against mcp-go rather than read from
// it: a modern listen body is served as a listen ONLY when Mcp-Method names it
// too, so a POST the gate skips is never a held listen. The control shows this
// fixture's transport serves a modern listen whose header matches. A later
// mcp-go that dispatched on the body without checking the header would turn
// this red.
func TestMCP_BUG3835_ListenWithoutAMatchingMethodHeaderIsNeverServed(t *testing.T) {
	f := newMCPStallFixture(t)
	ts := httptest.NewServer(f.srv)
	t.Cleanup(ts.Close)
	body := `{"jsonrpc":"2.0","id":7,"method":"subscriptions/listen","params":{"_meta":{"` +
		mcp.MetaKeyProtocolVersion + `":"` + mcp.ProtocolVersion20260728 + `",` +
		`"io.modelcontextprotocol/clientInfo":{"name":"t","version":"0"},` +
		`"io.modelcontextprotocol/clientCapabilities":{}}}}`
	listen := func(method string) (*http.Response, context.CancelFunc) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		req, _ := http.NewRequestWithContext(ctx, "POST", ts.URL+"/mcp", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer "+f.token)
		req.Header.Set(mcp.HeaderProtocolVersion, mcp.ProtocolVersion20260728)
		if method != "" {
			req.Header.Set(mcp.HeaderMethod, method)
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			cancel()
			t.Fatalf("Mcp-Method %q: %v", method, err)
		}
		return resp, cancel
	}

	resp, cancel := listen(string(mcp.MethodSubscriptionsListen))
	served := resp.StatusCode == http.StatusOK && isEventStream(resp.Header.Get("Content-Type"))
	cancel()
	resp.Body.Close()
	if !served {
		t.Fatalf("instrument: this transport did not serve a modern listen (%d %s)", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	for _, method := range []string{"", string(mcp.MethodToolsCall)} {
		resp, cancel := listen(method)
		got, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		cancel()
		if resp.StatusCode != http.StatusBadRequest || isEventStream(resp.Header.Get("Content-Type")) {
			t.Errorf("Mcp-Method %q: a listen body was not refused by mcp-go: %d %s", method, resp.StatusCode, got)
		}
	}
}

// A POST without a modern Mcp-Protocol-Version header is never a listen
// mcp-go serves (it answers a legacy-era listen METHOD_NOT_FOUND, and refuses
// a modern-era POST without the header), so admission does not read its body
// at all: legacy traffic pays no second buffer.
// Through the router too: with the
// user's budget full, a legacy listen reaches the transport rather than being
// refused 429.
func TestMCP_BUG3835_LegacyPOSTIsNotReadForAdmission(t *testing.T) {
	for _, header := range []string{"", "2025-06-18", "2025-11-25"} {
		body := &bug3835CountingBody{Reader: strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"subscriptions/listen"}`)}
		r := httptest.NewRequest("POST", "/mcp", nil)
		r.Body = body
		if header != "" {
			r.Header.Set(mcp.HeaderProtocolVersion, header)
		}
		if mcpLongLivedRequest(r, func(string) bool { return true }) {
			t.Errorf("header %q: a legacy POST was counted as a listen", header)
		}
		if body.reads != 0 {
			t.Errorf("header %q: admission read the body %d times", header, body.reads)
		}
		if r.Body != io.ReadCloser(body) {
			t.Errorf("header %q: admission replaced the body", header)
		}
	}

	f := newMCPStallFixture(t)
	f.srv.admission().setLimits(0, 1)
	release, refusal := f.srv.admission().acquire(f.userID(t))
	if refusal != admissionRefusalNone {
		t.Fatal(refusal)
	}
	defer release()
	ts := httptest.NewServer(f.srv)
	t.Cleanup(ts.Close)
	req, _ := http.NewRequest("POST", ts.URL+"/mcp", strings.NewReader(
		`{"jsonrpc":"2.0","id":7,"method":"subscriptions/listen","params":{}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+f.token)
	resp, err := isolatedTestClientWithTimeout(5 * time.Second).Do(req)
	if err != nil {
		t.Fatalf("a legacy listen was held open (or failed): %v", err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		t.Fatalf("a legacy listen was refused by admission: %s", got)
	}
	if resp.StatusCode == http.StatusOK && isEventStream(resp.Header.Get("Content-Type")) {
		t.Fatalf("mcp-go served a legacy-era listen: %d %s", resp.StatusCode, got)
	}
}

// The gate's premise, pinned against mcp-go rather than read from it: a listen whose _meta is modern is served
// ONLY when the header
// is modern too, so a POST the gate skips is never a held listen. The control
// shows this fixture's transport does serve a modern listen, so the refusals
// are about the header and not an unsupported version. A later mcp-go that
// served a listen on _meta alone would turn this red.
func TestMCP_BUG3835_ListenWithoutAModernHeaderIsNeverServed(t *testing.T) {
	f := newMCPStallFixture(t)
	ts := httptest.NewServer(f.srv)
	t.Cleanup(ts.Close)
	// A well-formed modern listen: client identity and capabilities travel in
	// _meta, and the method is mirrored in Mcp-Method.
	body := `{"jsonrpc":"2.0","id":7,"method":"subscriptions/listen","params":{"_meta":{"` +
		mcp.MetaKeyProtocolVersion + `":"` + mcp.ProtocolVersion20260728 + `",` +
		`"io.modelcontextprotocol/clientInfo":{"name":"t","version":"0"},` +
		`"io.modelcontextprotocol/clientCapabilities":{}}}}`
	listen := func(header string) (*http.Response, context.CancelFunc) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		req, _ := http.NewRequestWithContext(ctx, "POST", ts.URL+"/mcp", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer "+f.token)
		req.Header.Set(mcp.HeaderMethod, string(mcp.MethodSubscriptionsListen))
		if header != "" {
			req.Header.Set(mcp.HeaderProtocolVersion, header)
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			cancel()
			t.Fatalf("header %q: %v", header, err)
		}
		return resp, cancel
	}

	resp, cancel := listen(mcp.ProtocolVersion20260728)
	served := resp.StatusCode == http.StatusOK && isEventStream(resp.Header.Get("Content-Type"))
	cancel()
	resp.Body.Close()
	if !served {
		t.Fatalf("instrument: this transport did not serve a modern listen (%d %s)", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	for _, header := range []string{"", "2025-06-18"} {
		resp, cancel := listen(header)
		got, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		cancel()
		if resp.StatusCode == http.StatusOK && isEventStream(resp.Header.Get("Content-Type")) {
			t.Errorf("header %q: mcp-go served a modern-_meta listen the gate does not count: %s", header, got)
		}
	}
}

// A modern header the transport does NOT serve is never a listen either: the
// body is not read, and at a full budget the request reaches mcp-go, whose
// unsupported-version 400 is what tells a modern client to fall back. A 429
// there would leave a probing client retrying forever. This fixture deliberately
// restricts the transport to legacy revisions to exercise the unserved path.
func TestMCP_BUG3835_UnservedModernVersionIsNotCounted(t *testing.T) {
	body := &bug3835CountingBody{Reader: strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"subscriptions/listen"}`)}
	r := httptest.NewRequest("POST", "/mcp", nil)
	r.Body = body
	r.Header.Set(mcp.HeaderProtocolVersion, mcp.ProtocolVersion20260728)
	if mcpLongLivedRequest(r, func(string) bool { return false }) || body.reads != 0 {
		t.Fatalf("an unserved modern version was read (%d reads) or counted", body.reads)
	}

	f := newMCPStallFixture(t, mcpgo.WithStreamableHTTPProtocolVersions(mcp.LegacyProtocolVersions()...))
	f.srv.admission().setLimits(0, 1)
	release, refusal := f.srv.admission().acquire(f.userID(t))
	if refusal != admissionRefusalNone {
		t.Fatal(refusal)
	}
	defer release()
	ts := httptest.NewServer(f.srv)
	t.Cleanup(ts.Close)
	req, _ := http.NewRequest("POST", ts.URL+"/mcp", strings.NewReader(
		`{"jsonrpc":"2.0","id":7,"method":"subscriptions/listen","params":{"_meta":{"`+
			mcp.MetaKeyProtocolVersion+`":"`+mcp.ProtocolVersion20260728+`"}}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+f.token)
	req.Header.Set(mcp.HeaderProtocolVersion, mcp.ProtocolVersion20260728)
	resp, err := isolatedTestClientWithTimeout(5 * time.Second).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("an unserved modern listen at a full budget: %d %s, want mcp-go's 400", resp.StatusCode, got)
	}
}

type bug3835CountingBody struct {
	io.Reader
	reads int
}

func (b *bug3835CountingBody) Read(p []byte) (int, error) { b.reads++; return b.Reader.Read(p) }
func (b *bug3835CountingBody) Close() error               { return nil }

// An array body is not counted, which is safe only because mcp-go refuses it
// outright: nothing is served and no stream is held.
func TestMCP_BUG3835_ArrayBodyIsRejectedByTheTransport(t *testing.T) {
	f := newMCPStallFixture(t)
	ts := httptest.NewServer(f.srv)
	t.Cleanup(ts.Close)
	req, _ := http.NewRequest("POST", ts.URL+"/mcp", strings.NewReader(
		`[{"jsonrpc":"2.0","id":1,"method":"subscriptions/listen"}]`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+f.token)
	client := isolatedTestClientWithTimeout(5 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("the array body was held open (or failed): %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK || isEventStream(resp.Header.Get("Content-Type")) {
		t.Fatalf("mcp-go served an array body: %d %s %s", resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}
	if n := f.registered.Load(); n != 0 {
		t.Errorf("sessions registered = %d, want 0", n)
	}
}

// Every credential /mcp accepts yields a non-empty principal: an empty one
// would skip the per-user bound. /mcp accepts a PAT or an OAuth access token
// (MCPBearerAuth); a session is not a bearer it takes, and an app principal's
// credential is refused as unknown. With the user's one slot held, each must
// be refused per user; once released, each is served.
func TestMCP_BUG3835_EveryAuthPathHasAPrincipal(t *testing.T) {
	srv, transport := mcpAndOAuthEnabledTestServer(t)
	srv.admission().setLimits(0, 1)
	user, sessionToken := loginTestUser(t, srv)
	csrfTok := readCSRFFromCookie(t, srv, sessionToken)
	clientID := registerTestClient(t, srv, "https://app.test/cb")
	tokens := runAuthCodeFlow(t, srv, sessionToken, csrfTok, clientID,
		"verifier-bug3835-quick-brown-fox-jumps-over-lazy-dog-12")
	access, _ := tokens["access_token"].(string)
	if access == "" {
		t.Fatalf("missing access token: %v", tokens)
	}
	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "BUG-3835"})
	if err != nil {
		t.Fatal(err)
	}
	pat, err := srv.store.CreateAPIToken(user.ID, models.APITokenCreate{Name: "bug3835", WorkspaceID: ws.ID}, 30, 0)
	if err != nil {
		t.Fatal(err)
	}

	for name, bearer := range map[string]string{"pat": pat.Token, "oauth": access} {
		t.Run(name, func(t *testing.T) {
			get := func() *deadlineRecorder {
				req := httptest.NewRequest("GET", "/mcp", nil)
				req.Header.Set("Authorization", "Bearer "+bearer)
				req.RemoteAddr = "192.0.2.1:1234"
				rr := newDeadlineRecorder()
				srv.ServeHTTP(rr, req)
				return rr
			}
			release, refusal := srv.admission().acquire(user.ID)
			if refusal != admissionRefusalNone {
				t.Fatal(refusal)
			}
			transport.Called = false
			if rr := get(); rr.Code != http.StatusTooManyRequests {
				t.Fatalf("with the user's slot held: %d %s, want 429 per user: the principal was not the user", rr.Code, rr.Body.String())
			}
			if transport.Called {
				t.Fatal("the refused GET reached the transport")
			}
			release()
			if rr := get(); rr.Code != http.StatusOK || !transport.Called {
				t.Fatalf("with the slot free: %d %s, want the transport served", rr.Code, rr.Body.String())
			}
			// Released on handler exit.
			if held := srv.admission().heldTotal(); held != 0 {
				t.Fatalf("slots held after the handler returned = %d, want 0", held)
			}
		})
	}
}

// A tools/call POST that mcp-go upgrades to SSE mid-call takes no slot, gets
// keepalives while the call runs, and nothing follows its final event.
func TestMCP_BUG3835_ToolCallSSEUpgradeEndsWithItsResponse(t *testing.T) {
	f := newMCPStallFixture(t)
	f.srv.sseKeepaliveOverride = 5 * time.Millisecond
	f.srv.admission().setLimits(0, 1)
	heldDuringCall := make(chan int, 1)
	f.mcp.AddTool(mcp.NewTool("slow"), func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		_ = mcpgo.ServerFromContext(ctx).SendNotificationToClient(ctx, "notifications/message", map[string]any{"data": "working"})
		time.Sleep(100 * time.Millisecond)
		heldDuringCall <- f.srv.admission().heldTotal()
		return mcp.NewToolResultText("done"), nil
	})
	ts := httptest.NewServer(f.srv)
	t.Cleanup(ts.Close)

	post := func(sid, body string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest("POST", ts.URL+"/mcp", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer "+f.token)
		if sid != "" {
			req.Header.Set("Mcp-Session-Id", sid)
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	init := post("", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
	io.Copy(io.Discard, init.Body)
	init.Body.Close()
	sid := init.Header.Get("Mcp-Session-Id")
	if sid == "" {
		t.Fatalf("initialize gave no session id (%d)", init.StatusCode)
	}
	ack := post(sid, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	io.Copy(io.Discard, ack.Body)
	ack.Body.Close()

	resp := post(sid, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"slow"}}`)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !isEventStream(resp.Header.Get("Content-Type")) {
		t.Fatalf("instrument: the tool call was not upgraded to SSE (%s): %s", resp.Header.Get("Content-Type"), body)
	}
	if held := <-heldDuringCall; held != 0 {
		t.Errorf("slots held during an SSE-upgraded tool call = %d, want 0", held)
	}
	if !strings.Contains(string(body), ": keepalive\n\n") {
		t.Errorf("instrument: no keepalive during a 100ms call at a 5ms cadence: %s", body)
	}
	// The last frame is the response; no keepalive after it.
	frames := strings.Split(strings.TrimSuffix(string(body), "\n\n"), "\n\n")
	last := frames[len(frames)-1]
	if !strings.HasPrefix(last, "event: message\ndata: ") || !strings.Contains(last, `"id":2`) {
		t.Fatalf("the stream's last frame is %q, want the tool call's response", last)
	}
	// The writer recognises that frame, exactly as the real transport wrote
	// it, as the stream's final event. The no-keepalive-after check above
	// cannot see this: the gap before the handler returns is microseconds.
	if !isFinalSSEEvent([]byte(last + "\n\n")) {
		t.Fatalf("isFinalSSEEvent does not recognise the real transport's response frame %q", last)
	}
}

// Unit: the writer never sends a keepalive before the response is committed
// as an event stream, after a final event, or after the handler returned.
func TestMCP_BUG3835_KeepaliveOnlyInsideALiveEventStream(t *testing.T) {
	srv := testServer(t)
	open := func(contentType string) (*mcpStreamWriter, *deadlineRecorder) {
		rr := newDeadlineRecorder()
		stream, err := srv.openSSEStream(rr)
		if err != nil {
			t.Fatal(err)
		}
		mw := newMCPStreamWriter(stream)
		mw.Header().Set("Content-Type", contentType)
		return mw, rr
	}

	// A JSON response is never an event stream.
	mw, _ := open("application/json")
	mw.WriteHeader(http.StatusOK)
	select {
	case <-mw.committed:
		t.Fatal("a JSON response was treated as an event stream")
	default:
	}

	// After the final event: nothing.
	mw, rr := open("text/event-stream")
	mw.WriteHeader(http.StatusOK)
	if !mw.keepalive() {
		t.Fatal("a live event stream refused a keepalive")
	}
	_, _ = mw.Write([]byte("event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/message\"}\n\n"))
	if !mw.keepalive() {
		t.Fatal("a notification ended the stream")
	}
	_, _ = mw.Write([]byte("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{}}\n\n"))
	before := rr.Body.Len()
	if mw.keepalive() || rr.Body.Len() != before {
		t.Fatal("a keepalive followed the final event")
	}

	// After the handler returned: nothing.
	mw, rr = open("text/event-stream")
	mw.WriteHeader(http.StatusOK)
	mw.end()
	before = rr.Body.Len()
	if mw.keepalive() || rr.Body.Len() != before {
		t.Fatal("a keepalive followed the handler's return")
	}
}

// A transport that panics after committing an event stream still stops the
// keepalive before mcpBoundWrites unwinds: chi's Recoverer
// swallows the panic, so a keepalive left running would write to a response
// whose handler has returned.
func TestMCP_BUG3835_PanickingTransportStopsTheKeepalive(t *testing.T) {
	srv := testServer(t)
	srv.sseKeepaliveOverride = time.Millisecond
	rr := newDeadlineRecorder()
	h := srv.mcpBoundWrites(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		// Wait for a keepalive rather than sleeping a fixed time:
		// the body is read under the writer's mutex, which every keepalive
		// write takes, so the read neither races nor depends on scheduling.
		mw := w.(*mcpStreamWriter)
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			mw.mu.Lock()
			seen := strings.Contains(rr.Body.String(), ": keepalive")
			mw.mu.Unlock()
			if seen {
				break
			}
		}
		panic(http.ErrAbortHandler)
	}))
	func() {
		defer func() { _ = recover() }()
		h.ServeHTTP(rr, httptest.NewRequest("DELETE", "/mcp", nil))
	}()
	if !strings.Contains(rr.Body.String(), ": keepalive") {
		t.Fatal("instrument: no keepalive was written before the panic")
	}
	n := rr.Body.Len()
	time.Sleep(20 * time.Millisecond)
	if rr.Body.Len() != n {
		t.Fatal("a keepalive was written after the panicking handler unwound")
	}
}

func isolatedTestClientWithTimeout(timeout time.Duration) *http.Client {
	client := isolatedTestClient()
	client.Timeout = timeout
	return client
}
