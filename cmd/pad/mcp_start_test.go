package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/cmdhelp"
	mcpserver "github.com/PerpetualSoftware/pad/internal/mcp"
	"github.com/PerpetualSoftware/pad/internal/models"
	padserver "github.com/PerpetualSoftware/pad/internal/server"
	"github.com/PerpetualSoftware/pad/internal/store/storetest"
)

func TestMCPStartPendingClearsOnPlaybookGet(t *testing.T) {
	s := storetest.NewSQLite(t)
	api := padserver.New(s)
	t.Cleanup(api.Stop)
	api.SetSessionPresence(padserver.NewMemorySessionPresence())
	u, err := s.CreateUser(models.UserCreate{Email: "start@example.com", Name: "Start", Password: "correct-horse-battery-staple"})
	if err != nil {
		t.Fatal(err)
	}
	ws, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "Start MCP", OwnerID: u.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddWorkspaceMember(ws.ID, u.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	if err := s.SeedCollectionsFromTemplate(ws.ID, ""); err != nil {
		t.Fatal(err)
	}
	coll, err := s.GetCollectionBySlug(ws.ID, "playbooks")
	if err != nil {
		t.Fatal(err)
	}
	role, err := s.CreateAgentRole(ws.ID, models.AgentRoleCreate{Name: "Reviewer", Slug: "reviewer"})
	if err != nil {
		t.Fatal(err)
	}

	it, err := s.CreateItem(ws.ID, coll.ID, models.ItemCreate{Title: "Begin", AgentRoleID: &role.ID, Fields: `{"start":"run","status":"active","invocation_slug":"begin"}`})
	if err != nil {
		t.Fatal(err)
	}
	clients := mcpserver.NewClientRegistry()
	ms := mcpserver.NewServer(mcpserver.Options{Version: fullVersion(), Clients: clients})
	root := newRootCmd()
	doc := cmdhelp.Build(root, root, cmdhelp.Options{Binary: "pad", Version: fullVersion(), MaxDepth: -1})
	d := &mcpserver.HTTPHandlerDispatcher{Handler: api, Clients: clients, UserResolver: func(context.Context) *models.User { return u }}
	if err := registerRemoteMCP(ms, doc, d); err != nil {
		t.Fatal(err)
	}
	transport := mcpserver.NewRemoteTransport(ms.MCP(), &padMCPGenerateOnlySessionIDManager{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		transport.ServeHTTP(w, r.WithContext(padserver.WithCurrentUser(r.Context(), u)))
	}))
	t.Cleanup(ts.Close)
	session := ""
	post := func(body string) []byte {
		t.Helper()
		req, err := http.NewRequest("POST", ts.URL, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if session != "" {
			req.Header.Set("Mcp-Session-Id", session)
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode/100 != 2 {
			t.Fatalf("MCP %d: %s", resp.StatusCode, raw)
		}
		if v := resp.Header.Get("Mcp-Session-Id"); v != "" {
			session = v
		}
		if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
			for _, l := range strings.Split(string(raw), "\n") {
				if strings.HasPrefix(l, "data: ") {
					raw = []byte(strings.TrimPrefix(l, "data: "))
				}
			}
		}
		return raw
	}
	post(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":` + goldenClientInfo + `}`)
	if session == "" {
		t.Fatal("no MCP session")
	}
	post(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	call := func(tool, action string, extra map[string]any) map[string]any {
		t.Helper()
		args := map[string]any{"workspace": ws.Slug, "action": action}
		for k, v := range extra {
			args[k] = v
		}
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
		raw := post(string(body))
		var env struct {
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := json.Unmarshal(raw, &env); err != nil || env.Result.IsError || len(env.Result.Content) == 0 {
			t.Fatalf("call: %s (%v)", raw, err)
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(env.Result.Content[0].Text), &out); err != nil {
			t.Fatalf("result: %s: %v", raw, err)
		}
		return out
	}
	pending := func(want bool) {
		t.Helper()
		b := call("pad_meta", "bootstrap", map[string]any{"role": "reviewer"})
		start, ok := b["start"].(map[string]any)
		if !ok || start["session_tracked"] != true || start["pending"] != want || start["ref"] != it.Ref {
			t.Fatalf("start: %v, want pending %v", b["start"], want)
		}
	}
	pending(true)
	call("pad_playbook", "get", map[string]any{"ref": it.Ref})
	pending(false)
}
