package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/mark3labs/mcp-go/mcp"
	mcpgo "github.com/mark3labs/mcp-go/server"
)

func TestModernReadOnlyTokenCannotWrite(t *testing.T) {
	srv, _ := scopeTestServer(t)
	session := newOAuthSession(t, srv)
	token, code := mintWithResource(t, srv, session, testCanonicalAudience)
	if code != http.StatusOK {
		t.Fatalf("mint: %d", code)
	}
	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Scope", Slug: "modern-scope"})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.store.SeedCollectionsFromTemplate(ws.ID, "startup"); err != nil {
		t.Fatal(err)
	}
	col, err := srv.store.GetCollectionBySlug(ws.ID, "tasks")
	if err != nil {
		t.Fatal(err)
	}
	ms := mcpgo.NewMCPServer("scope-test", "1")
	ms.AddTool(mcp.NewTool("pad_item"), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		_, err := srv.store.CreateItem(ws.ID, col.ID, models.ItemCreate{Title: "forbidden"})
		return mcp.NewToolResultText("created"), err
	})
	srv.SetMCPTransport(mcpgo.NewStreamableHTTPServer(ms, mcpgo.WithDisableLocalhostProtection(true)), testCanonicalAudience, testAuthServerURL, nil)
	ts := httptest.NewServer(srv)
	defer ts.Close()
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"pad_item","arguments":{"action":"create"},"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`
	for _, nameHeader := range []string{"pad_item", "pad_search"} {
		req, _ := http.NewRequest("POST", ts.URL+"/mcp", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set(mcp.HeaderProtocolVersion, "2026-07-28")
		req.Header.Set(mcp.HeaderMethod, "tools/call")
		req.Header.Set(mcp.HeaderName, nameHeader)
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var result struct{ Error struct{ Code string } }
		err = json.NewDecoder(resp.Body).Decode(&result)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 403 || result.Error.Code != "insufficient_scope" || resp.Header.Get("WWW-Authenticate") != wantInsufficientScopeChallenge {
			t.Fatalf("name header %q: status %d, error %+v, decode %v", nameHeader, resp.StatusCode, result, err)
		}
	}
	items, err := srv.store.ListItems(ws.ID, models.ItemListParams{CollectionSlug: "tasks"})
	if err != nil || len(items) != 0 {
		t.Fatalf("write escaped: %d items, err %v", len(items), err)
	}
}
