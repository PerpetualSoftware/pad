package mcp

// `item history` over the HTTP transport (BUG-2304). Real server +
// store, same rationale as the item-list summary tests directly above
// it in spirit: the claim is about the shape an agent actually
// receives, and the versions endpoint genuinely returns full content
// bodies — only driving the real handler proves the projection
// happens (a stub could encode a shape the endpoint never produces).

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/server"
	"github.com/PerpetualSoftware/pad/internal/store/storetest"
)

func TestBUG4877_BacklinksHasMoreHTTP(t *testing.T) {
	var queries []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/workspaces/docapp/items/TASK-5/backlinks", func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		switch len(queries) {
		case 1:
			if r.URL.Query().Get("limit") != "2" || r.URL.Query().Get("offset") != "20" {
				t.Errorf("first page query: %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`[{"source_ref":"TASK-20"},{"source_ref":"TASK-21"}]`))
		case 2:
			if r.URL.Query().Get("limit") != "1" || r.URL.Query().Get("offset") != "22" {
				t.Errorf("probe query: %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`[{"source_ref":"TASK-22"}]`))
		default:
			t.Errorf("unexpected extra request: %s", r.URL)
		}
	})
	d := &HTTPHandlerDispatcher{Handler: mux, UserResolver: fixedUserResolver(&models.User{ID: "u"})}
	env := ActionEnv{Doc: liveCmdhelpDoc(t), Workspace: NewWorkspaceState("docapp"), Dispatcher: d}
	res, err := actionItemBacklinks(context.Background(), map[string]any{"ref": "TASK-5", "limit": float64(2), "offset": float64(20)}, env)
	if err != nil || res == nil || res.IsError {
		t.Fatalf("actionItemBacklinks: %v %v", res, err)
	}
	obj := res.StructuredContent.(map[string]any)
	if len(queries) != 2 || obj["has_more"] != true || obj["next_offset"] != 22 || len(obj["items"].([]any)) != 2 || len(res.Content) != 2 {
		t.Fatalf("queries %v, result %+v", queries, res)
	}
}

// historyContentMarker must appear in version rows only when the
// caller opted into full=true.
const historyContentMarker = "HISTORY-FULL-BODY-MARKER: summaries must not carry this"

func newHistoryFixture(t *testing.T) *HTTPHandlerDispatcher {
	t.Helper()
	s := storetest.NewSQLite(t)
	srv := server.New(s)
	t.Cleanup(srv.Stop)

	owner, err := s.CreateUser(models.UserCreate{
		Email:    "owner@example.com",
		Name:     "Owner",
		Password: "correct-horse-battery-staple",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	ws, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "Hist WS", Slug: "hist-ws", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	if err := s.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
		t.Fatalf("AddWorkspaceMember: %v", err)
	}
	coll, err := s.CreateCollection(ws.ID, models.CollectionCreate{
		Name:   "Tasks",
		Slug:   "tasks",
		Prefix: "TASK",
		Schema: `{"fields":[{"key":"status","type":"select","options":["open","done"],"default":"open"}]}`,
	})
	if err != nil {
		t.Fatalf("CreateCollection: %v", err)
	}
	// Creating with content records the initial item_versions row
	// (store.CreateItem), so history has something to list.
	if _, err := s.CreateItem(ws.ID, coll.ID, models.ItemCreate{
		Title:   "Versioned item",
		Content: historyContentMarker,
	}); err != nil {
		t.Fatalf("CreateItem: %v", err)
	}

	return &HTTPHandlerDispatcher{
		Handler:      srv,
		UserResolver: func(context.Context) *models.User { return owner },
	}
}

func dispatchHistory(t *testing.T, d *HTTPHandlerDispatcher, input map[string]any) string {
	t.Helper()
	ctx := WithDispatchInput(context.Background(), input)
	res, err := d.Dispatch(ctx, []string{"item", "history"}, nil)
	if err != nil {
		t.Fatalf("Dispatch(item history): %v", err)
	}
	if res.IsError {
		t.Fatalf("Dispatch(item history) returned an error result: %s", textOf(res))
	}
	return textOf(res)
}

// TestDispatchItemHistory_SummaryShape pins BOTH halves of the fix:
// the action dispatches at all over HTTP (it previously answered "not
// yet implemented over HTTP transport"), and its default shape is the
// CLI's token-light itemVersionSummary projection — metadata present,
// content absent.
func TestDispatchItemHistory_SummaryShape(t *testing.T) {
	t.Parallel()
	d := newHistoryFixture(t)

	text := dispatchHistory(t, d, map[string]any{"workspace": "hist-ws", "ref": "TASK-1"})

	if strings.Contains(text, historyContentMarker) {
		t.Errorf("default history leaked version content over HTTP transport:\n%s", text)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(text), &rows); err != nil {
		t.Fatalf("decode summary payload: %v\n%s", err, text)
	}
	if len(rows) != 1 {
		t.Fatalf("expected exactly 1 version row, got %d\n%s", len(rows), text)
	}
	row := rows[0]
	for _, key := range []string{"id", "created_at", "created_by", "source"} {
		if v, _ := row[key].(string); v == "" {
			t.Errorf("summary row missing %q: %v", key, row)
		}
	}
	// The projection must drop content STRUCTURALLY, not just happen to
	// be empty — mirror of the CLI's itemVersionSummary field set.
	if _, present := row["content"]; present {
		t.Errorf("summary row carries a content key: %v", row)
	}
}

// TestDispatchItemHistory_FullIncludesContent pins the full=true escape
// hatch — the same opt-in the stdio path forwards as the CLI's --full.
func TestDispatchItemHistory_FullIncludesContent(t *testing.T) {
	t.Parallel()
	d := newHistoryFixture(t)

	text := dispatchHistory(t, d, map[string]any{"workspace": "hist-ws", "ref": "TASK-1", "full": true})

	if !strings.Contains(text, historyContentMarker) {
		t.Errorf("full=true history should include version content:\n%s", text)
	}
}

// TestDispatch_BacklinksAndReport_RouteToRealEndpoints smoke-drives
// the two new routeSpec entries (BUG-2304) through the real server —
// a mapper unit test can't catch a pathTemplate that doesn't match the
// server's actual route registration.
func TestDispatch_BacklinksAndReport_RouteToRealEndpoints(t *testing.T) {
	t.Parallel()
	d := newHistoryFixture(t)

	for _, tc := range []struct {
		cmdPath []string
		input   map[string]any
	}{
		{[]string{"item", "backlinks"}, map[string]any{"workspace": "hist-ws", "ref": "TASK-1"}},
		{[]string{"project", "report"}, map[string]any{"workspace": "hist-ws", "window": "week"}},
	} {
		ctx := WithDispatchInput(context.Background(), tc.input)
		res, err := d.Dispatch(ctx, tc.cmdPath, nil)
		if err != nil {
			t.Fatalf("Dispatch(%v): %v", tc.cmdPath, err)
		}
		if res.IsError {
			t.Errorf("Dispatch(%v) returned an error result: %s", tc.cmdPath, textOf(res))
		}
	}
}

// TestDispatchItemHistory_UnknownItemIsNotFound pins the error
// envelope in BOTH modes: a missing item must classify as the
// kind-aware item_not_found (with the ref echoed), and full=true must
// not degrade it back to the legacy ResourceUnknown envelope (the modes share
// one request path precisely for this).
func TestDispatchItemHistory_UnknownItemIsNotFound(t *testing.T) {
	t.Parallel()
	d := newHistoryFixture(t)
	for _, input := range []map[string]any{
		{"workspace": "hist-ws", "ref": "TASK-999"},
		{"workspace": "hist-ws", "ref": "TASK-999", "full": true},
	} {
		ctx := WithDispatchInput(context.Background(), input)
		res, err := d.Dispatch(ctx, []string{"item", "history"}, nil)
		if err != nil {
			t.Fatalf("Dispatch(%v): %v", input, err)
		}
		if !res.IsError {
			t.Fatalf("expected error result for unknown item (%v), got: %s", input, textOf(res))
		}
		if !strings.Contains(textOf(res), "item_not_found") {
			t.Errorf("expected structured item_not_found envelope (%v), got: %s", input, textOf(res))
		}
		if !strings.Contains(textOf(res), "TASK-999") {
			t.Errorf("expected the missing ref in the error payload (%v), got: %s", input, textOf(res))
		}
	}
}

// TASK-3321 (ToolSurface 0.63): a summary row names WHO made the change, the
// display name the server joins on read. It said only "user" or "agent".
func TestDispatchItemHistory_SummaryNamesTheEditor(t *testing.T) {
	t.Parallel()
	s := storetest.NewSQLite(t)
	srv := server.New(s)
	t.Cleanup(srv.Stop)
	owner, err := s.CreateUser(models.UserCreate{Email: "owner@example.com", Name: "Olivia Owner", Password: "correct-horse-battery-staple"})
	if err != nil {
		t.Fatal(err)
	}
	ws, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "Hist WS", Slug: "hist-ws", OwnerID: owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	coll, err := s.CreateCollection(ws.ID, models.CollectionCreate{Name: "Tasks", Slug: "tasks", Prefix: "TASK", Schema: `{"fields":[]}`})
	if err != nil {
		t.Fatal(err)
	}
	it, err := s.CreateItem(ws.ID, coll.ID, models.ItemCreate{Title: "Versioned", Content: "first body"})
	if err != nil {
		t.Fatal(err)
	}
	next := "second body"
	if _, err := s.UpdateItem(it.ID, models.ItemUpdate{Content: &next, LastModifiedBy: "user", VersionSource: "web", ActorUserID: owner.ID, ForceVersion: true}); err != nil {
		t.Fatal(err)
	}
	d := &HTTPHandlerDispatcher{Handler: srv, UserResolver: func(context.Context) *models.User { return owner }}
	text := dispatchHistory(t, d, map[string]any{"workspace": "hist-ws", "ref": it.Ref})
	var rows []map[string]any
	if err := json.Unmarshal([]byte(text), &rows); err != nil {
		t.Fatalf("decode: %v\n%s", err, text)
	}
	if len(rows) == 0 || rows[0]["actor_name"] != "Olivia Owner" {
		t.Fatalf("newest row does not name the editor: %s", text)
	}
}
