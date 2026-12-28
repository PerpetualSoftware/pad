package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	protocol "github.com/mark3labs/mcp-go/mcp"

	"github.com/PerpetualSoftware/pad/internal/bodypatch"
	"github.com/PerpetualSoftware/pad/internal/hints"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/server"
	"github.com/PerpetualSoftware/pad/internal/store/storetest"
)

func mustEncodedNext(t *testing.T, ns hints.NextSet) string {
	t.Helper()
	s, ok := hints.EncodeHeader(ns)
	if !ok {
		t.Fatalf("EncodeHeader(%+v) failed", ns)
	}
	return s
}

func TestExecDispatcher_ParsesPadNext(t *testing.T) {
	hdr := mustEncodedNext(t, hints.NextSet{
		WS: "acme",
		Next: []hints.Next{
			{Action: hints.ActionDeps, Count: 2, Args: map[string]string{"ref": "TASK-5", "scope": "list"}},
			{Action: hints.ActionAssign, Count: 4},
		},
	})
	d := &ExecDispatcher{Binary: "/bin/sh"}
	// Verify PAD_HINTS_EMIT=json is set in the child environment, and only the LAST pad-next: line is used.
	script := `if [ "$PAD_HINTS_EMIT" != "json" ]; then echo "missing env" >&2; exit 2; fi
echo '[{"ref":"TASK-5","title":"One"}]'
echo 'pad-next: {"ws":"acme","next":[{"action":"comments","count":9,"args":{"ref":"TASK-9"}}]}' >&2
echo 'pad-next: ` + hdr + `' >&2`

	res, err := d.Dispatch(t.Context(), []string{"-c"}, []string{script})
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected error result: %+v", res)
	}
	obj, ok := res.StructuredContent.(map[string]any)
	if !ok {
		t.Fatalf("StructuredContent type = %T, want map[string]any", res.StructuredContent)
	}
	steps, ok := obj["next_steps"].([]string)
	if !ok {
		t.Fatalf("next_steps = %#v, want []string", obj["next_steps"])
	}
	want := []string{
		"2 blocked; first: pad_item action=deps workspace=acme ref=TASK-5",
		"4 unassigned (action: assign)",
	}
	if len(steps) != len(want) || steps[0] != want[0] || steps[1] != want[1] {
		t.Fatalf("next_steps = %#v, want %#v", steps, want)
	}
}

func TestExecDispatcher_IgnoresUnprefixedAndMalformed(t *testing.T) {
	d := &ExecDispatcher{Binary: "/bin/sh"}
	for _, tc := range []struct {
		name   string
		stderr string
	}{
		{"unprefixed stderr", `echo 'Next: 2 blocked; first: pad item deps TASK-1' >&2`},
		{"malformed pad-next", `echo 'pad-next: {not json' >&2`},
		{"bad ws slug in pad-next", `echo 'pad-next: {"ws":"bad ws","next":[{"action":"assign","count":1}]}' >&2`},
		{"raw stderr never passed through", `echo 'warning: something happened' >&2`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := `echo '[{"ref":"TASK-1"}]'; ` + tc.stderr
			res, err := d.Dispatch(t.Context(), []string{"-c"}, []string{script})
			if err != nil {
				t.Fatalf("Dispatch: %v", err)
			}
			if res.IsError {
				t.Fatalf("unexpected IsError: %+v", res)
			}
			obj, ok := res.StructuredContent.(map[string]any)
			if !ok {
				t.Fatalf("StructuredContent = %T", res.StructuredContent)
			}
			if _, exists := obj["next_steps"]; exists {
				t.Errorf("expected no next_steps for %s, got %#v", tc.name, obj["next_steps"])
			}
		})
	}
}

func TestHTTPDispatcher_ItemListNextSteps(t *testing.T) {
	var gotHintsHeader string
	hdr := mustEncodedNext(t, hints.NextSet{
		WS: "acme",
		Next: []hints.Next{
			{Action: hints.ActionListStatus, Count: 3, Args: map[string]string{"collection": "tasks", "status": "in-progress"}},
		},
	})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHintsHeader = r.Header.Get("X-Pad-Hints")
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Pad-Has-More", "false")
		w.Header().Set("X-Pad-Next-Steps", hdr)
		_, _ = w.Write([]byte(`[{"id":"i1","ref":"TASK-1","title":"One","collection_slug":"tasks","fields":"{\"status\":\"in-progress\"}"}]`))
	})

	d := &HTTPHandlerDispatcher{
		Handler:      handler,
		UserResolver: fixedUserResolver(&models.User{ID: "u1", Email: "u@example.com"}),
	}
	res, err := d.Dispatch(WithDispatchInput(t.Context(), map[string]any{
		"workspace":  "acme",
		"collection": "tasks",
	}), []string{"item", "list"}, nil)
	if err != nil {
		t.Fatalf("DispatchInput: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected error: %+v", res)
	}
	if gotHintsHeader != "next" {
		t.Errorf("request X-Pad-Hints = %q, want \"next\"", gotHintsHeader)
	}
	obj, ok := res.StructuredContent.(map[string]any)
	if !ok {
		t.Fatalf("StructuredContent = %T", res.StructuredContent)
	}
	steps, ok := obj["next_steps"].([]string)
	if !ok || len(steps) != 1 {
		t.Fatalf("next_steps = %#v, want 1 step", obj["next_steps"])
	}
	want := "3 in-progress: pad_item action=list workspace=acme collection=tasks status=in-progress"
	if steps[0] != want {
		t.Errorf("steps[0] = %q, want %q", steps[0], want)
	}
}

func TestMCPNextSteps_UnknownActionAndBadValueDropped(t *testing.T) {
	rawPayload := `{"ws":"acme","next":[{"action":"delete","args":{"ref":"TASK-1"}},{"action":"deps","count":1,"args":{"ref":"T;rm","scope":"list"}},{"action":"comments","count":2,"args":{"ref":"TASK-5"}}]}`

	// 1. Stdio path (ExecDispatcher)
	execDisp := &ExecDispatcher{Binary: "/bin/sh"}
	execRes, err := execDisp.Dispatch(t.Context(), []string{"-c"}, []string{
		`echo '{"ref":"TASK-5","title":"Item"}'; echo 'pad-next: ` + rawPayload + `' >&2`,
	})
	if err != nil {
		t.Fatalf("exec Dispatch: %v", err)
	}
	execSteps := execRes.StructuredContent.(map[string]any)["next_steps"].([]string)

	// 2. Remote path (HTTPHandlerDispatcher)
	httpDisp := &HTTPHandlerDispatcher{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Pad-Next-Steps", rawPayload)
			_, _ = w.Write([]byte(`{"ref":"TASK-5","title":"Item"}`))
		}),
		UserResolver: fixedUserResolver(&models.User{ID: "u1", Email: "u@example.com"}),
	}
	httpRes, err := httpDisp.Dispatch(WithDispatchInput(t.Context(), map[string]any{
		"workspace": "acme",
		"ref":       "TASK-5",
	}), []string{"item", "show"}, nil)
	if err != nil {
		t.Fatalf("http DispatchInput: %v", err)
	}
	httpSteps := httpRes.StructuredContent.(map[string]any)["next_steps"].([]string)

	want := "2 comments: pad_item action=list-comments workspace=acme ref=TASK-5"
	if len(execSteps) != 1 || execSteps[0] != want {
		t.Errorf("stdio next_steps = %#v, want [%q]", execSteps, want)
	}
	if len(httpSteps) != 1 || httpSteps[0] != want {
		t.Errorf("remote next_steps = %#v, want [%q]", httpSteps, want)
	}
}

func TestNextSteps_TransportParity(t *testing.T) {
	// Spin up a real in-process server with items, blockers, and comments so
	// remote HTTP and a stdio stand-in emitting the exact same server header
	// produce identical structured next_steps and trailing Next: text lines.
	st := storetest.NewSQLite(t)
	srv := server.New(st)

	owner, err := st.CreateUser(models.UserCreate{Email: "parity@example.com", Name: "Parity", Password: "pw-test-12345"})
	if err != nil {
		t.Fatal(err)
	}
	ws, err := st.CreateWorkspace(models.WorkspaceCreate{Name: "Parity", OwnerID: owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	// Schema-less collections default to reference (tracks_work false); this
	// one holds work, like a real Tasks collection.
	work := true
	tasks, err := st.CreateCollection(ws.ID, models.CollectionCreate{Name: "Tasks", Prefix: "TASK", TracksWork: &work})
	if err != nil {
		t.Fatal(err)
	}
	blocker, err := st.CreateItem(ws.ID, tasks.ID, models.ItemCreate{Title: "Blocker", Fields: `{"status":"in-progress"}`})
	if err != nil {
		t.Fatal(err)
	}
	target, err := st.CreateItem(ws.ID, tasks.ID, models.ItemCreate{Title: "Blocked", Fields: `{"status":"open"}`})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateItemLink(ws.ID, models.ItemLinkCreate{TargetID: target.ID, LinkType: models.ItemLinkTypeBlocks}, blocker.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateComment(ws.ID, target.ID, owner.ID, models.CommentCreate{Body: "note"}); err != nil {
		t.Fatal(err)
	}

	var lastListHeader, lastShowHeader string
	capture := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv.ServeHTTP(w, r)
		if hdr := w.Header().Get("X-Pad-Next-Steps"); hdr != "" {
			if strings.Contains(r.URL.Path, "/items/"+target.Ref) {
				lastShowHeader = hdr
			} else {
				lastListHeader = hdr
			}
		}
	})

	httpDisp := &HTTPHandlerDispatcher{
		Handler:      capture,
		UserResolver: fixedUserResolver(owner),
	}
	remoteEnv := ActionEnv{
		Doc:        fixtureDoc(),
		Workspace:  NewWorkspaceState(ws.Slug),
		Dispatcher: httpDisp,
	}

	// List parity
	remoteList, err := actionItemList(t.Context(), map[string]any{"workspace": ws.Slug, "collection": "tasks"}, remoteEnv)
	if err != nil || remoteList.IsError {
		t.Fatalf("remote list: err=%v res=%+v", err, remoteList)
	}
	if lastListHeader == "" {
		t.Fatal("server did not emit X-Pad-Next-Steps for list")
	}

	stdioDisp := &ExecDispatcher{Binary: "/bin/sh"}
	stdioListEnv := ActionEnv{
		Doc:       fixtureDoc(),
		Workspace: NewWorkspaceState(ws.Slug),
		Dispatcher: dispatchFunc(func(ctx context.Context, _ []string, _ []string) (*CallToolResult, error) {
			return stdioDisp.Dispatch(ctx, []string{"-c"}, []string{
				`echo '[{"ref":"TASK-1"},{"ref":"TASK-2"}]'; echo 'pad-next: ` + lastListHeader + `' >&2`,
			})
		}),
	}
	stdioList, err := actionItemList(t.Context(), map[string]any{"workspace": ws.Slug, "collection": "tasks"}, stdioListEnv)
	if err != nil || stdioList.IsError {
		t.Fatalf("stdio list: err=%v res=%+v", err, stdioList)
	}
	assertSameNextSteps(t, "list", remoteList, stdioList)

	// Show parity
	remoteShow, err := actionItemGet(t.Context(), map[string]any{"workspace": ws.Slug, "ref": target.Ref}, remoteEnv)
	if err != nil || remoteShow.IsError {
		t.Fatalf("remote show: err=%v res=%+v", err, remoteShow)
	}
	if lastShowHeader == "" {
		t.Fatal("server did not emit X-Pad-Next-Steps for show")
	}

	stdioShowEnv := ActionEnv{
		Doc:       fixtureDoc(),
		Workspace: NewWorkspaceState(ws.Slug),
		Dispatcher: dispatchFunc(func(ctx context.Context, _ []string, _ []string) (*CallToolResult, error) {
			return stdioDisp.Dispatch(ctx, []string{"-c"}, []string{
				`echo '{"ref":"` + target.Ref + `","title":"Blocked"}'; echo 'pad-next: ` + lastShowHeader + `' >&2`,
			})
		}),
	}
	stdioShow, err := actionItemGet(t.Context(), map[string]any{"workspace": ws.Slug, "ref": target.Ref}, stdioShowEnv)
	if err != nil || stdioShow.IsError {
		t.Fatalf("stdio show: err=%v res=%+v", err, stdioShow)
	}
	assertSameNextSteps(t, "show", remoteShow, stdioShow)
}

type dispatchFunc func(ctx context.Context, cmdPath, cliArgs []string) (*CallToolResult, error)

func (f dispatchFunc) Dispatch(ctx context.Context, cmdPath, cliArgs []string) (*CallToolResult, error) {
	return f(ctx, cmdPath, cliArgs)
}

func assertSameNextSteps(t *testing.T, label string, remote, stdio *CallToolResult) {
	t.Helper()
	rSteps, _ := remote.StructuredContent.(map[string]any)["next_steps"].([]string)
	sSteps, _ := stdio.StructuredContent.(map[string]any)["next_steps"].([]string)
	if len(rSteps) == 0 {
		t.Fatalf("%s: remote next_steps is empty", label)
	}
	rJSON, _ := json.Marshal(rSteps)
	sJSON, _ := json.Marshal(sSteps)
	if string(rJSON) != string(sJSON) {
		t.Fatalf("%s: next_steps mismatch\nremote: %s\nstdio:  %s", label, rJSON, sJSON)
	}
	rLast := lastTextContent(remote)
	sLast := lastTextContent(stdio)
	wantLine := "Next: " + strings.Join(rSteps, " | ")
	if rLast != wantLine || sLast != wantLine {
		t.Fatalf("%s: trailing Next text mismatch\nremote: %q\nstdio:  %q\nwant:   %q", label, rLast, sLast, wantLine)
	}
}

func lastTextContent(res *CallToolResult) string {
	for i := len(res.Content) - 1; i >= 0; i-- {
		if tc, ok := res.Content[i].(protocol.TextContent); ok {
			return tc.Text
		}
	}
	return ""
}

func TestTruncation_KeepsNextSteps(t *testing.T) {
	// Dispatch returns 3 rows for limit=2 (limit+1 probe) along with next_steps.
	steps := []string{"2+ blocked; first: pad_item action=deps workspace=acme ref=TASK-1"}
	res, err := actionItemList(t.Context(), map[string]any{"workspace": "acme", "limit": float64(2)}, ActionEnv{
		Doc:       fixtureDoc(),
		Workspace: NewWorkspaceState("acme"),
		Dispatcher: dispatchFunc(func(_ context.Context, _ []string, _ []string) (*CallToolResult, error) {
			return structuredResult(map[string]any{
				"items":      []any{map[string]any{"ref": "TASK-1"}, map[string]any{"ref": "TASK-2"}, map[string]any{"ref": "TASK-3"}},
				"next_steps": steps,
			}, `[{"ref":"TASK-1"},{"ref":"TASK-2"},{"ref":"TASK-3"}]`), nil
		}),
	})
	if err != nil || res.IsError {
		t.Fatalf("actionItemList: err=%v res=%+v", err, res)
	}
	obj := res.StructuredContent.(map[string]any)
	if obj["has_more"] != true {
		t.Errorf("has_more = %v, want true", obj["has_more"])
	}
	rows := obj["items"].([]any)
	if len(rows) != 2 {
		t.Errorf("len(items) = %d, want 2", len(rows))
	}
	gotSteps, _ := obj["next_steps"].([]string)
	if len(gotSteps) != 1 || gotSteps[0] != steps[0] {
		t.Errorf("next_steps = %#v, want %#v", gotSteps, steps)
	}
	if last := lastTextContent(res); last != "Next: "+steps[0] {
		t.Errorf("last text content = %q, want %q", last, "Next: "+steps[0])
	}
}

func TestGetLines_DropsNextSteps(t *testing.T) {
	steps := []string{"2 comments: pad_item action=list-comments workspace=acme ref=TASK-5"}
	res, err := actionItemGet(t.Context(), map[string]any{"workspace": "acme", "ref": "TASK-5", "lines": "1-2"}, ActionEnv{
		Doc:       fixtureDoc(),
		Workspace: NewWorkspaceState("acme"),
		Dispatcher: dispatchFunc(func(_ context.Context, _ []string, _ []string) (*CallToolResult, error) {
			return structuredResult(map[string]any{
				"ref":        "TASK-5",
				"seq":        float64(7),
				"content":    "line one\nline two\nline three",
				"next_steps": steps,
			}, `{}`), nil
		}),
	})
	if err != nil || res.IsError {
		t.Fatalf("actionItemGet(lines): err=%v res=%+v", err, res)
	}
	b, _ := json.Marshal(res.StructuredContent)
	if strings.Contains(string(b), "next_steps") {
		t.Errorf("lines view must drop next_steps, got %s", string(b))
	}
	for _, c := range res.Content {
		if tc, ok := c.(protocol.TextContent); ok && strings.HasPrefix(tc.Text, "Next:") {
			t.Errorf("lines view must not include Next: text line, got %q", tc.Text)
		}
	}
}

func TestFloorNextStepCounts(t *testing.T) {
	got := floorNextStepCounts([]string{"3 unassigned (action: assign)", "2+ blocked; first: x", "parent: y", "10 in-progress: z"})
	want := []string{"3+ unassigned (action: assign)", "2+ blocked; first: x", "parent: y", "10+ in-progress: z"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("step %d = %q, want %q", i, got[i], want[i])
		}
	}
	// Every list action rendered on a non-empty page starts with its count,
	// which is what lets floorNextStepCounts mark it.
	for _, n := range []hints.Next{
		{Action: hints.ActionDeps, Count: 3, Args: map[string]string{"ref": "TASK-1", "scope": "list"}},
		{Action: hints.ActionListStatus, Count: 4, Args: map[string]string{"collection": "tasks", "status": "open"}},
		{Action: hints.ActionAssign, Count: 5},
	} {
		r := hints.RenderMCP(n, "acme")
		if r == "" || r[0] < '0' || r[0] > '9' {
			t.Errorf("RenderMCP(%s) = %q, want a leading count", n.Action, r)
		}
	}
}

// The probe row is counted by the server, so a trimmed list's counts are floors.
func TestTruncation_FloorsNextSteps(t *testing.T) {
	steps := []string{"3 unassigned (action: assign)"}
	res, err := actionItemList(t.Context(), map[string]any{"workspace": "acme", "limit": float64(2)}, ActionEnv{
		Doc:       fixtureDoc(),
		Workspace: NewWorkspaceState("acme"),
		Dispatcher: dispatchFunc(func(_ context.Context, _ []string, _ []string) (*CallToolResult, error) {
			return structuredResult(map[string]any{
				"items":      []any{map[string]any{"ref": "TASK-1"}, map[string]any{"ref": "TASK-2"}, map[string]any{"ref": "TASK-3"}},
				"next_steps": steps,
			}, `[{"ref":"TASK-1"},{"ref":"TASK-2"},{"ref":"TASK-3"}]`), nil
		}),
	})
	if err != nil || res.IsError {
		t.Fatalf("actionItemList: err=%v res=%+v", err, res)
	}
	obj := res.StructuredContent.(map[string]any)
	got, _ := obj["next_steps"].([]string)
	if len(got) != 1 || got[0] != "3+ unassigned (action: assign)" {
		t.Errorf("next_steps = %#v, want the count marked as a floor", got)
	}
	if last := lastTextContent(res); last != "Next: 3+ unassigned (action: assign)" {
		t.Errorf("last text content = %q", last)
	}
}

// get with lines discards hints, so the remote dispatcher must not ask for them.
func TestGetLines_RemoteDoesNotRequestHints(t *testing.T) {
	var gotHintsHeader string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHintsHeader = r.Header.Get("X-Pad-Hints")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"i1","ref":"TASK-1","title":"One","seq":3,"content":"a\nb\nc"}`))
	})
	d := &HTTPHandlerDispatcher{
		Handler:      handler,
		UserResolver: fixedUserResolver(&models.User{ID: "u1", Email: "u@example.com"}),
	}
	input := map[string]any{"workspace": "acme", "ref": "TASK-1", "lines": "1-2"}
	res, err := actionItemGet(WithDispatchInput(t.Context(), input), input, ActionEnv{
		Doc:        fixtureDoc(),
		Workspace:  NewWorkspaceState("acme"),
		Dispatcher: d,
	})
	if err != nil || res == nil || res.IsError {
		t.Fatalf("actionItemGet: err=%v res=%+v", err, res)
	}
	if gotHintsHeader == "next" {
		t.Errorf("request X-Pad-Hints = %q, want no next opt-in for a lines read", gotHintsHeader)
	}
}

// A get with lines tells the subprocess which lines the caller will see. A
// plain get clears any value inherited from the server's own environment.
func TestExecDispatcher_GetPassesBodyLines(t *testing.T) {
	t.Setenv("PAD_MCP_BODY_LINES", "9-9")
	d := &ExecDispatcher{Binary: "/bin/sh"}
	env := ActionEnv{
		Doc:       fixtureDoc(),
		Workspace: NewWorkspaceState("acme"),
		Dispatcher: dispatchFunc(func(ctx context.Context, _ []string, _ []string) (*CallToolResult, error) {
			return d.Dispatch(ctx, []string{"-c"}, []string{
				`echo '{"ref":"TASK-1","seq":3,"content":"['"${PAD_MCP_BODY_LINES-unset}"']"}'`,
			})
		}),
	}
	get := func(input map[string]any) any {
		t.Helper()
		res, err := actionItemGet(t.Context(), input, env)
		if err != nil || res == nil || res.IsError {
			t.Fatalf("actionItemGet: err=%v res=%+v", err, res)
		}
		return res.StructuredContent
	}

	view, ok := get(map[string]any{"ref": "TASK-1", "lines": "1-1"}).(bodypatch.BodyLines)
	if !ok || len(view.Lines) != 1 || view.Lines[0].Text != "[1-1]" {
		t.Errorf("get with lines ran the subprocess with %+v, want [1-1]", view.Lines)
	}
	item, _ := get(map[string]any{"ref": "TASK-1"}).(map[string]any)
	if item["content"] != "[]" {
		t.Errorf("plain get ran the subprocess with %v, want an empty value", item["content"])
	}
}

// ChatGPT tools name only their own tools, so hints naming pad_item must not
// reach them: the handler marks the context, and the list dispatcher then
// does not ask the server for hints.
func TestChatGPT_DoesNotRequestNextSteps(t *testing.T) {
	var suppressed bool
	source := func(ctx context.Context, _ protocol.CallToolRequest) (*CallToolResult, error) {
		suppressed = nextStepsSuppressed(ctx)
		return structuredResult(map[string]any{"items": []any{}}, `[]`), nil
	}
	tool := ChatGPTTool{Name: "list_items", Source: ChatGPTSource{Tool: "pad_item", Action: "list"}, Hints: ChatGPTHints{ReadOnly: true}}
	if _, err := chatGPTHandler(tool, source)(t.Context(), protocol.CallToolRequest{}); err != nil {
		t.Fatalf("chatGPTHandler: %v", err)
	}
	if !suppressed {
		t.Fatal("ChatGPT handler did not mark the context to suppress next steps")
	}

	var gotHintsHeader string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHintsHeader = r.Header.Get("X-Pad-Hints")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	})
	d := &HTTPHandlerDispatcher{
		Handler:      handler,
		UserResolver: fixedUserResolver(&models.User{ID: "u1", Email: "u@example.com"}),
	}
	if _, err := d.Dispatch(withoutNextSteps(WithDispatchInput(t.Context(), map[string]any{"workspace": "acme", "collection": "tasks"})), []string{"item", "list"}, nil); err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if gotHintsHeader == "next" {
		t.Errorf("suppressed list request sent X-Pad-Hints: next")
	}
}
