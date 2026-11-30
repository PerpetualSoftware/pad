package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/mcp"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

const unclaimedHint = "This account is unclaimed: an agent signed it up and no person holds it yet. " +
	"Ask your human to claim it with the claim link from the signup. Content writes in its workspace still work."

// unclaimedMCPCall sends one tools/call over the remote /mcp transport and
// returns whether it errored and the structured content.
func unclaimedMCPCall(t *testing.T, f *capFixture, token, tool string, args map[string]any) (bool, json.RawMessage) {
	t.Helper()
	const proto = "2025-11-25"
	call := func(id int, method string, params map[string]any) []byte {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
		req := httptest.NewRequest("POST", "/mcp", bytes.NewReader(body))
		req.Host = f.host
		req.RemoteAddr = "192.0.2.10:4242"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("MCP-Protocol-Version", proto)
		req.Header.Set("Authorization", "Bearer "+token)
		rr := newMCPRecorder()
		f.srv.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", method, rr.Code, rr.Body.String())
		}
		return rr.Body.Bytes()
	}
	call(1, "initialize", map[string]any{
		"protocolVersion": proto, "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "unclaimed", "version": "1"},
	})
	out := call(2, "tools/call", map[string]any{"name": tool, "arguments": args})
	var rpc struct {
		Result struct {
			IsError           bool            `json:"isError"`
			StructuredContent json.RawMessage `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out, &rpc); err != nil {
		t.Fatalf("decode tools/call: %v: %s", err, out)
	}
	return rpc.Result.IsError, rpc.Result.StructuredContent
}

// TestUnclaimedGate_MCP: over both transports an unclaimed account's content
// write lands (in cloud mode, where it is unverified: the email gate steps
// aside for it), and a refused write reports permission_denied with reason
// account_unclaimed and the same hint.
func TestUnclaimedGate_MCP(t *testing.T) {
	f := newCapFixture(t, cfgHTTP, true, nil, "true")
	if err := f.store.SeedCollectionsFromTemplate(f.ws.ID, "startup"); err != nil {
		t.Fatal(err)
	}
	agent, err := f.store.CreateUnclaimedUser("Agent", time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.AddWorkspaceMember(f.ws.ID, agent.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	tok, err := f.store.CreateAPIToken(agent.ID, models.APITokenCreate{Name: "Agent signup", WorkspaceID: f.ws.ID}, 0, 0,
		store.WithTokenExpiresAt(time.Now().UTC().Add(time.Hour)))
	if err != nil {
		t.Fatal(err)
	}

	isErr, body := unclaimedMCPCall(t, f, tok.Token, "pad_item", map[string]any{
		"workspace": f.ws.Slug, "action": "create", "collection": "tasks", "title": "agent write",
	})
	if isErr {
		t.Fatalf("remote content write refused: %s", body)
	}

	want := bug3864Want{mcp.ErrPermissionDenied, "account_unclaimed", unclaimedHint}
	var remote, stdio mcp.ErrorEnvelope
	t.Run("remote", func(t *testing.T) {
		isErr, body := unclaimedMCPCall(t, f, tok.Token, "pad_workspace", map[string]any{
			"workspace": f.ws.Slug, "action": "invite", "email": "friend@example.com", "role": "editor",
		})
		if !isErr {
			t.Fatalf("remote invite was not refused: %s", body)
		}
		if err := json.Unmarshal(body, &remote); err != nil {
			t.Fatal(err)
		}
		bug3864Check(t, remote, want)
	})
	t.Run("stdio", func(t *testing.T) {
		stdio = bug3864Stdio(t, f, tok.Token, bug3864Op{
			cmdPath: []string{"workspace", "invite"},
			argv:    []string{"--role", "editor", "--", "friend@example.com"},
		})
		bug3864Check(t, stdio, want)
	})
	bug3864Same(t, "unclaimed invite", remote, stdio)
	if n := countInvites(t, f); n != 0 {
		t.Errorf("%d invitations written", n)
	}
}

func countInvites(t *testing.T, f *capFixture) int {
	t.Helper()
	var n int
	if err := f.store.DB().QueryRow(`SELECT COUNT(*) FROM workspace_invitations`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
