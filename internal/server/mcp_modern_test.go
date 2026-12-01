package server_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	padmcp "github.com/PerpetualSoftware/pad/internal/mcp"
	"github.com/PerpetualSoftware/pad/internal/models"
	padserver "github.com/PerpetualSoftware/pad/internal/server"
	"github.com/PerpetualSoftware/pad/internal/store"
	"github.com/PerpetualSoftware/pad/internal/store/storetest"
	"github.com/mark3labs/mcp-go/mcp"
)

// Use the production transport behind the authenticated router. An external
// test package avoids the server -> mcp -> server import cycle.
type modernFixture struct {
	s     *store.Store
	srv   *padserver.Server
	http  *httptest.Server
	ws    *models.Workspace
	token string
}

type modernSessionIDs struct{}

func (modernSessionIDs) Generate() string               { return "legacy-test-session" }
func (modernSessionIDs) Validate(string) (bool, error)  { return false, nil }
func (modernSessionIDs) Terminate(string) (bool, error) { return false, nil }

func newModernFixture(t *testing.T) *modernFixture {
	t.Helper()
	s := storetest.NewSQLite(t)
	srv := padserver.New(s)
	t.Cleanup(srv.Stop)
	user, err := s.CreateUser(models.UserCreate{Email: "modern@example.com", Name: "Owner", Password: "test-password-long"})
	if err != nil {
		t.Fatal(err)
	}
	ws, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "Modern", Slug: "modern", OwnerID: user.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddWorkspaceMember(ws.ID, user.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	if err := s.SeedCollectionsFromTemplate(ws.ID, "startup"); err != nil {
		t.Fatal(err)
	}
	token, err := s.CreateAPIToken(user.ID, models.APITokenCreate{Name: "modern", WorkspaceID: ws.ID}, 30, 0)
	if err != nil {
		t.Fatal(err)
	}
	clients := padmcp.NewClientRegistry()
	ms := padmcp.NewServer(padmcp.Options{Version: "test", Clients: clients})
	d := &padmcp.HTTPHandlerDispatcher{Handler: srv, Clients: clients, UserResolver: func(ctx context.Context) *models.User { u, _ := padserver.CurrentUserFromContext(ctx); return u }}
	ms.MCP().AddTool(mcp.NewTool("pad_item"), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		input := req.GetArguments()
		return d.Dispatch(padmcp.WithDispatchInput(ctx, input), []string{"item", req.GetString("action", "")}, nil)
	})
	padmcp.RegisterMeta(ms.MCP(), "test")
	srv.SetCloudMode("test-secret")
	srv.SetSSELimits(1, 0, 0)
	srv.SetMCPTransport(padmcp.NewRemoteTransport(ms.MCP(), modernSessionIDs{}), "https://mcp.test.example", "https://app.test.example", nil)
	srv.SetMCPWriteCallClassifier(padmcp.CallNeedsWriteScope)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ts.Client().Timeout = 5 * time.Second
	return &modernFixture{s: s, srv: srv, http: ts, ws: ws, token: token.Token}
}

func modernBody(t *testing.T, method, name string, params map[string]any) string {
	t.Helper()
	if params == nil {
		params = map[string]any{}
	}
	meta := map[string]any{mcp.MetaKeyProtocolVersion: "2026-07-28", "io.modelcontextprotocol/clientCapabilities": map[string]any{}}
	if name != "" {
		meta["io.modelcontextprotocol/clientInfo"] = map[string]any{"name": name, "version": "1"}
	}
	params["_meta"] = meta
	b, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (f *modernFixture) request(t *testing.T, verb, method, body, token, session string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(verb, f.http.URL+"/mcp", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set(mcp.HeaderProtocolVersion, "2026-07-28")
	switch method {
	case "tools/call":
		req.Header.Set(mcp.HeaderName, "pad_item")
	case "resources/read":
		req.Header.Set(mcp.HeaderName, "pad://_meta/version")
	}
	if method != "" {
		req.Header.Set(mcp.HeaderMethod, method)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
	}
	resp, err := f.http.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func modernResult(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	raw, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("status %d: %s: %v", resp.StatusCode, raw, err)
	}
	result, ok := env["result"].(map[string]any)
	if resp.StatusCode != 200 || !ok || result["isError"] == true {
		t.Fatalf("status %d: %s", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Mcp-Session-Id"); got != "" {
		t.Fatalf("modern response issued session %q", got)
	}
	return result
}

func (f *modernFixture) call(t *testing.T, name, session string, args map[string]any) map[string]any {
	t.Helper()
	args["workspace"] = f.ws.Slug
	body := modernBody(t, "tools/call", name, map[string]any{"name": "pad_item", "arguments": args})
	return modernResult(t, f.request(t, "POST", "tools/call", body, f.token, session))
}

func (f *modernFixture) assertWrite(t *testing.T, title, name string) models.Item {
	t.Helper()
	items, err := f.s.ListItems(f.ws.ID, models.ItemListParams{CollectionSlug: "tasks"})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.Title != title {
			continue
		}
		if item.CreatedBy != "agent" {
			t.Fatalf("created_by = %q", item.CreatedBy)
		}
		activity, err := f.s.ListDocumentActivity(item.ID, models.ActivityListParams{})
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range activity {
			if a.Action == "created" {
				if a.Actor != "agent" || models.AgentNameFromMetadata(a.Metadata) != name {
					t.Fatalf("activity = %+v, want agent %q", a, name)
				}
				return item
			}
		}
		t.Fatal("missing creation activity")
	}
	t.Fatalf("missing item %q", title)
	return models.Item{}
}

func TestModernRemoteWriteIsAgentWrite(t *testing.T) {
	f := newModernFixture(t)
	for _, name := range []string{"modern-client", ""} {
		title := "write from [" + name + "]"
		f.call(t, name, "", map[string]any{"action": "create", "collection": "tasks", "title": title})
		item := f.assertWrite(t, title, name)
		f.call(t, name, "", map[string]any{"action": "claim", "ref": item.Ref})
		lease, err := f.s.GetItemLease(item.ID)
		if err != nil || lease == nil || lease.Worker != "" {
			t.Fatalf("name-only lease = %+v, err %v", lease, err)
		}
	}
	// A caller can opt into a distinct lease with an explicit worker id.
	f.call(t, "modern-client", "", map[string]any{"action": "create", "collection": "tasks", "title": "explicit worker"})
	item := f.assertWrite(t, "explicit worker", "modern-client")
	f.call(t, "modern-client", "", map[string]any{"action": "claim", "ref": item.Ref, "worker_id": "wk_0123456789abcdef0123456789abcdef"})
	lease, err := f.s.GetItemLease(item.ID)
	if err != nil || lease == nil || lease.Worker != "wk_0123" {
		t.Fatalf("explicit lease = %+v, err %v", lease, err)
	}
}

func TestModernRequestCannotBorrowLegacySessionIdentity(t *testing.T) {
	f := newModernFixture(t)
	req, _ := http.NewRequest("POST", f.http.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"alpha","version":"1"}}}`))
	req.Header.Set("Authorization", "Bearer "+f.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := f.http.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	session := resp.Header.Get("Mcp-Session-Id")
	if resp.StatusCode != 200 || session == "" {
		t.Fatalf("initialize status %d, session %q", resp.StatusCode, session)
	}
	f.call(t, "", session, map[string]any{"action": "create", "collection": "tasks", "title": "borrowed session"})
	item := f.assertWrite(t, "borrowed session", "")
	f.call(t, "", session, map[string]any{"action": "claim", "ref": item.Ref})
	lease, err := f.s.GetItemLease(item.ID)
	if err != nil || lease == nil || lease.Holder != "mcp-client" || lease.Worker != "" {
		t.Fatalf("borrowed identity: lease = %+v, err %v", lease, err)
	}
}

func TestModernResultsArePrivateCacheable(t *testing.T) {
	f := newModernFixture(t)
	for _, method := range []string{"tools/list", "resources/read"} {
		t.Run(method, func(t *testing.T) {
			params := map[string]any{}
			if method == "resources/read" {
				params["uri"] = "pad://_meta/version"
			}
			result := modernResult(t, f.request(t, "POST", method, modernBody(t, method, "test", params), f.token, ""))
			if result["ttlMs"] != float64(0) || result["cacheScope"] != "private" {
				t.Fatalf("cache hints = %v", result)
			}
		})
	}
}

func TestModernGetDelete405(t *testing.T) {
	f := newModernFixture(t)
	// Establish that the mount serves the revision before probing method refusal.
	modernResult(t, f.request(t, "POST", "server/discover", modernBody(t, "server/discover", "test", nil), f.token, ""))
	for _, verb := range []string{"GET", "DELETE"} {
		resp := f.request(t, verb, "", "", f.token, "ignored")
		resp.Body.Close()
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("%s = %d, want 405", verb, resp.StatusCode)
		}
	}
}

func TestModernDiscoverRequiresAuth(t *testing.T) {
	f := newModernFixture(t)
	body := modernBody(t, "server/discover", "test", nil)
	resp := f.request(t, "POST", "server/discover", body, "", "")
	resp.Body.Close()
	if resp.StatusCode != 401 || !strings.HasPrefix(resp.Header.Get("WWW-Authenticate"), "Bearer ") {
		t.Fatalf("discover = %d, challenge %q", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}
	modernResult(t, f.request(t, "POST", "server/discover", body, f.token, ""))
}

func TestModernListenIsAdmissionCounted(t *testing.T) {
	f := newModernFixture(t)
	body := modernBody(t, "subscriptions/listen", "test", map[string]any{"notifications": map[string]any{"toolsListChanged": true}})
	first := f.request(t, "POST", "subscriptions/listen", body, f.token, "")
	if first.StatusCode != 200 || !strings.HasPrefix(first.Header.Get("Content-Type"), "text/event-stream") {
		raw, _ := io.ReadAll(first.Body)
		t.Fatalf("listen = %d: %s", first.StatusCode, raw)
	}
	second := f.request(t, "POST", "subscriptions/listen", body, f.token, "")
	raw, _ := io.ReadAll(second.Body)
	second.Body.Close()
	if second.StatusCode != 429 || !strings.Contains(string(raw), "sse_limit_exceeded") {
		t.Fatalf("second listen = %d: %s", second.StatusCode, raw)
	}
	first.Body.Close()
}
