package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/metrics"
	"github.com/PerpetualSoftware/pad/internal/models"
	dto "github.com/prometheus/client_model/go"
)

// TASK-5221: an agent's body write that does not say which version it was
// based on is refused with 428 content_write_unguarded, and nothing lands.

// writeCaller is one way a request can arrive.
type writeCaller struct {
	headers map[string]string
	remote  bool // a remote MCP call
	chatGPT bool // through the ChatGPT catalog, which is a remote MCP call too
}

var (
	callerAgentCLI      = writeCaller{headers: map[string]string{"X-Pad-Client": "cli", "X-Pad-Agent": "helper"}}
	callerPersonCLI     = writeCaller{headers: map[string]string{"X-Pad-Client": "cli"}}
	callerUnnamedRemote = writeCaller{remote: true}
	callerChatGPT       = writeCaller{remote: true, chatGPT: true}
	callerWeb           = writeCaller{}
)

func (f bug3133Fixture) send(t *testing.T, c writeCaller, method, path string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	ctx := req.Context()
	if c.remote {
		ctx = WithRemoteMCPCaller(ctx, RemoteMCPCaller{})
	}
	if c.chatGPT {
		ctx = WithChatGPTSurface(ctx)
	}
	rr := httptest.NewRecorder()
	f.srv.ServeHTTP(rr, req.WithContext(ctx))
	return rr
}

func (f bug3133Fixture) current(t *testing.T) *models.Item {
	t.Helper()
	it, err := f.srv.store.GetItem(f.item.ID)
	if err != nil || it == nil {
		t.Fatalf("GetItem: %v", err)
	}
	return it
}

// footprint is everything a refused write must leave as it was.
func (f bug3133Fixture) footprint(t *testing.T) string {
	t.Helper()
	it := f.current(t)
	count := func(query string) int {
		t.Helper()
		var n int
		if err := f.srv.store.DB().QueryRow(query, f.item.ID).Scan(&n); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return n
	}
	var keys int
	if err := f.srv.store.DB().QueryRow(`SELECT COUNT(*) FROM idempotency_keys`).Scan(&keys); err != nil {
		t.Fatal(err)
	}
	parent, err := f.srv.store.GetParentForItem(f.item.ID)
	if err != nil {
		t.Fatal(err)
	}
	parentID := ""
	if parent != nil {
		parentID = parent.TargetID
	}
	lease, err := f.srv.store.GetItemLease(f.item.ID)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("title=%q content=%q fields=%s seq=%d updated=%s by=%s parent=%s lease=%v versions=%d activities=%d comments=%d oplog=%d keys=%d",
		it.Title, it.Content, it.Fields, it.Seq, it.UpdatedAt, it.LastModifiedBy, parentID, lease != nil,
		count(`SELECT COUNT(*) FROM item_versions WHERE item_id = ?`),
		count(`SELECT COUNT(*) FROM activities WHERE document_id = ?`),
		count(`SELECT COUNT(*) FROM comments WHERE item_id = ?`),
		count(`SELECT COUNT(*) FROM item_yjs_updates WHERE item_id = ?`), keys)
}

// refusal asserts the 428 answer's status, code and details, and that its
// message offers no seq to resend with. It returns the item and the message.
func (f bug3133Fixture) refusal(t *testing.T, rr *httptest.ResponseRecorder) (*models.Item, string) {
	t.Helper()
	if rr.Code != http.StatusPreconditionRequired {
		t.Fatalf("want 428, got %d: %s", rr.Code, rr.Body.String())
	}
	var env struct {
		Error struct {
			Code    string         `json:"code"`
			Message string         `json:"message"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	parseJSON(t, rr, &env)
	it := f.current(t)
	if env.Error.Code != "content_write_unguarded" {
		t.Fatalf("code = %q", env.Error.Code)
	}
	d := env.Error.Details
	if len(d) != 3 || d["ref"] != it.Ref || d["content_write"] != true || d["actual_seq"] != float64(it.Seq) {
		t.Fatalf("details = %v, want ref %s, content_write true, actual_seq %d", d, it.Ref, it.Seq)
	}
	if rest := strings.ReplaceAll(env.Error.Message, it.Ref, ""); strings.Contains(rest, "actual_seq") || strings.ContainsAny(rest, "0123456789") {
		t.Errorf("the message offers the current seq, which would guard nothing: %s", env.Error.Message)
	}
	return it, env.Error.Message
}

// wantRefused asserts the whole 428 answer of every door but ChatGPT's.
func (f bug3133Fixture) wantRefused(t *testing.T, rr *httptest.ResponseRecorder) {
	t.Helper()
	it, message := f.refusal(t, rr)
	want := it.Ref + ": this body write was refused and nothing was written, because it did not say which version of the item it was based on. " +
		"Read the item, apply your edit to the CURRENT body, and send that with expected_seq (CLI: --expected-seq) set to the seq you just read. " +
		"To overwrite the body on purpose, send replace true (CLI: --replace) instead."
	if message != want {
		t.Errorf("message = %q\nwant      %q", message, want)
	}
}

// wantChatGPTRefused asserts the same answer worded for the ChatGPT catalog,
// whose update_item takes no replace and which has no CLI.
func (f bug3133Fixture) wantChatGPTRefused(t *testing.T, rr *httptest.ResponseRecorder) {
	t.Helper()
	it, message := f.refusal(t, rr)
	for _, want := range []string{it.Ref, "refused", "nothing was written", "get_item", "CURRENT content", "update_item", "expected_seq"} {
		if !strings.Contains(message, want) {
			t.Errorf("message lacks %q: %s", want, message)
		}
	}
	for _, banned := range []string{"replace", "--", "CLI"} {
		if strings.Contains(message, banned) {
			t.Errorf("message names %q, which the ChatGPT tool does not have: %s", banned, message)
		}
	}
}

func wantFlagged(t *testing.T, rr *httptest.ResponseRecorder, want bool) {
	t.Helper()
	if rr.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", rr.Code, rr.Body.String())
	}
	got := decodeWrite(t, rr)
	if flagged := got.Warnings != nil && got.Warnings.UnguardedContentWrite; flagged != want {
		t.Fatalf("warnings.unguarded_content_write = %v, want %v: %s", flagged, want, rr.Body.String())
	}
}

func TestTASK5221_AgentUnguardedContentWriteRefused(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]writeCaller{
		"agent CLI":          callerAgentCLI,
		"unnamed remote MCP": callerUnnamedRemote,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, pat, _ := newBug3558AuthedFixture(t)
			// The token alone is the api door, which is not refused: the CLI
			// header and the MCP context have to win over it.
			headers := map[string]string{"Authorization": "Bearer " + pat}
			for k, v := range tc.headers {
				headers[k] = v
			}
			tc.headers = headers
			before := f.footprint(t)
			f.wantRefused(t, f.send(t, tc, "PATCH", f.path, map[string]any{"content": "agent body"}))
			// The flag of a collab-snapshot flush is ignored on these doors.
			f.wantRefused(t, f.send(t, tc, "PATCH", f.path+"?source=collab-snapshot", map[string]any{"content": "agent body", "op_log_cursor": 0}))
			// Clearing the body replaces it too.
			f.wantRefused(t, f.send(t, tc, "PATCH", f.path, map[string]any{"content": ""}))
			if after := f.footprint(t); after != before {
				t.Fatalf("a refused write changed the item:\n before %s\n after  %s", before, after)
			}

			// The way out the message names.
			rr := f.send(t, tc, "PATCH", f.path, map[string]any{"content": "agent body", "expected_seq": f.current(t).Seq})
			wantFlagged(t, rr, false)
			if got := f.current(t).Content; got != "agent body" {
				t.Fatalf("content = %q", got)
			}
		})
	}
}

// With a tab open the body would go to the tab, not to the row: the refusal
// must come before that too.
func TestTASK5221_RefusedBeforeTheOpenTabSeesIt(t *testing.T) {
	f := newBug3133Fixture(t)
	ts := httptest.NewServer(f.srv)
	t.Cleanup(ts.Close)
	conn, _, err := dialCollab(t, ts.URL, f.item.ID, nil, "")
	if err != nil {
		t.Fatalf("dialCollab: %v", err)
	}
	t.Cleanup(applierEcho(t, conn))
	waitForApplierPath(t, f.srv, f.slug, f.item.Slug, f.item.ID)

	before := f.footprint(t)
	f.wantRefused(t, f.send(t, callerAgentCLI, "PATCH", f.path, map[string]any{"content": "agent body"}))
	if after := f.footprint(t); after != before {
		t.Fatalf("a refused write reached the item or its document:\n before %s\n after  %s", before, after)
	}

	// Premise: the same write with a version does take the applier path.
	rr := f.send(t, callerAgentCLI, "PATCH", f.path, map[string]any{"content": "agent body", "expected_seq": f.current(t).Seq})
	wantFlagged(t, rr, false)
	if got := decodeWrite(t, rr); got.Warnings == nil || got.Warnings.ContentOutcome != contentOutcomeAppliedPendingFlush {
		t.Fatalf("premise: the guarded write did not go through the open tab: %s", rr.Body.String())
	}
}

func TestTASK5221_RefusedWriteLandsNothingElse(t *testing.T) {
	t.Parallel()
	f := newBug3133Fixture(t)
	parent := createTaskWithFields(t, f.srv, f.slug, "Parent", `{"status":"open"}`)
	before := f.footprint(t)
	for name, extra := range map[string]map[string]any{
		"fields_patch":   {"fields_patch": map[string]any{"status": "in-progress"}},
		"full fields":    {"fields": `{"status":"in-progress"}`},
		"title and tags": {"title": "Renamed", "tags": `["a"]`},
		"comment":        {"comment": "why"},
		"parent":         {"fields_patch": map[string]any{"parent": parent.ID}},
		"note":           {"append_implementation_note": map[string]any{"summary": "a note"}},
	} {
		extra["content"] = "agent body"
		f.wantRefused(t, f.send(t, callerAgentCLI, "PATCH", f.path, extra))
		if after := f.footprint(t); after != before {
			t.Fatalf("%s landed with a refused body:\n before %s\n after  %s", name, before, after)
		}
	}
}

// A body write takes no idempotency key, so there is none a refusal could
// leave behind; the resend with a version goes through.
func TestTASK5221_RefusalLeavesNoKeyOrTabMark(t *testing.T) {
	t.Parallel()
	f := newBug3133Fixture(t)
	before := f.footprint(t)
	rr := f.send(t, callerAgentCLI, "PATCH", f.path, map[string]any{"content": "agent body", "op_key": "k-5221"})
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "idempotency key") {
		t.Fatalf("content with an op_key: %d %s", rr.Code, rr.Body.String())
	}
	// The mark a tab's write leaves is not left by a refused one either.
	f.wantRefused(t, f.send(t, callerAgentCLI, "PATCH", f.path, map[string]any{"content": "agent body", "client_write": map[string]any{"tab": "t1", "n": 5}}))
	if after := f.footprint(t); after != before {
		t.Fatalf("a refusal left something behind:\n before %s\n after  %s", before, after)
	}
	rr = f.send(t, callerAgentCLI, "PATCH", f.path, map[string]any{
		"content": "agent body", "expected_seq": f.current(t).Seq, "client_write": map[string]any{"tab": "t1", "n": 4},
	})
	wantFlagged(t, rr, false)
	// The key was never claimed, so an append can still use it.
	rr = f.send(t, callerAgentCLI, "PATCH", f.path, map[string]any{"append_implementation_note": map[string]any{"summary": "a note"}, "op_key": "k-5221"})
	if rr.Code != http.StatusOK {
		t.Fatalf("append with the same key: %d %s", rr.Code, rr.Body.String())
	}
}

func TestTASK5221_GuardedAndDeliberateWritesPass(t *testing.T) {
	t.Parallel()
	for _, c := range []writeCaller{callerAgentCLI, callerUnnamedRemote} {
		f := newBug3133Fixture(t)
		for name, token := range map[string]func(*models.Item) (string, any){
			"expected_seq": func(it *models.Item) (string, any) { return "expected_seq", it.Seq },
			"expected_updated_at": func(it *models.Item) (string, any) {
				return "expected_updated_at", it.UpdatedAt.UTC().Format("2006-01-02T15:04:05Z")
			},
			"replace": func(*models.Item) (string, any) { return "replace", true },
		} {
			key, value := token(f.current(t))
			rr := f.send(t, c, "PATCH", f.path, map[string]any{"content": "with " + name, key: value})
			wantFlagged(t, rr, false)
			if got := f.current(t).Content; got != "with "+name {
				t.Fatalf("%s: content = %q", name, got)
			}
		}
	}
}

// Writes that need no version, each sent with none.
func TestTASK5221_NeverRefused(t *testing.T) {
	t.Parallel()
	f := newBug3133Fixture(t)
	agent := callerAgentCLI

	wantFlagged(t, f.send(t, callerWeb, "PATCH", f.path, map[string]any{"content": "from the browser"}), false)
	// An agent driving the browser session is still the web door.
	wantFlagged(t, f.send(t, writeCaller{headers: map[string]string{"X-Pad-Agent": "helper"}}, "PATCH", f.path, map[string]any{"content": "alpha beta"}), false)
	wantFlagged(t, f.send(t, callerWeb, "PATCH", f.path+"?source=collab-snapshot", map[string]any{"content": "alpha beta", "op_log_cursor": 0}), false)

	rr := f.send(t, agent, "POST", f.path+"/patch", map[string]any{"edits": []map[string]any{{"old": "beta", "new": "gamma"}}})
	if rr.Code != http.StatusOK || f.current(t).Content != "alpha gamma" {
		t.Fatalf("patch: %d %s", rr.Code, rr.Body.String())
	}
	wantFlagged(t, f.send(t, agent, "PATCH", f.path, map[string]any{"append_implementation_note": map[string]any{"summary": "a note"}}), false)
	wantFlagged(t, f.send(t, agent, "PATCH", f.path, map[string]any{"comment": "just a comment"}), false)
	wantFlagged(t, f.send(t, agent, "PATCH", f.path, map[string]any{"fields_patch": map[string]any{"status": "in-progress"}}), false)
}

// A built-in update writes a body the server supplied.
func TestTASK5221_BuiltinUpdatePasses(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug, _ := task3462Workspace(t, srv, "Builtin 5221", "startup")
	ship := task3462ItemByTitle(t, srv, slug, "playbooks", "Ship tasks")
	stageOldSeed(t, srv, ship, "playbook/ship", "the old ship body", nil)
	st := task3462GetState(t, srv, slug, ship.Slug)
	rr := doRequestWithHeaders(srv, "POST", "/api/v1/workspaces/"+slug+"/items/"+ship.Slug+"/builtin/update",
		map[string]any{"expected_seq": st.Seq}, callerAgentCLI.headers)
	if rr.Code != http.StatusOK {
		t.Fatalf("built-in update: %d %s", rr.Code, rr.Body.String())
	}
}

// An agent at the plain API is warned, not refused: a CLI older than 0.18.0
// arrives there too. A version it does send is still checked.
func TestTASK5221_AgentAtTheAPIDoorKeepsTheWarning(t *testing.T) {
	t.Parallel()
	f, pat, _ := newBug3558AuthedFixture(t)
	c := writeCaller{headers: map[string]string{"Authorization": "Bearer " + pat, "X-Pad-Agent": "helper"}}
	read := f.current(t).Seq

	wantFlagged(t, f.send(t, c, "PATCH", f.path, map[string]any{"content": "agent body"}), true)
	if got := f.current(t).Content; got != "agent body" {
		t.Fatalf("content = %q", got)
	}

	before := f.footprint(t)
	rr := f.send(t, c, "PATCH", f.path, map[string]any{"content": "stale", "expected_seq": read})
	if rr.Code != http.StatusConflict {
		t.Fatalf("stale seq: want 409, got %d: %s", rr.Code, rr.Body.String())
	}
	if after := f.footprint(t); after != before {
		t.Fatalf("a stale write changed the item:\n before %s\n after  %s", before, after)
	}
	wantFlagged(t, f.send(t, c, "PATCH", f.path, map[string]any{"content": "current", "expected_seq": f.current(t).Seq}), false)
}

// A caller that is not an agent keeps the 200 and the warning.
func TestTASK5221_PeopleKeepTheWarning(t *testing.T) {
	t.Parallel()
	f, pat, _ := newBug3558AuthedFixture(t)
	auth := "Bearer " + pat
	for name, c := range map[string]writeCaller{
		"CLI person":          {headers: map[string]string{"Authorization": auth, "X-Pad-Client": "cli"}},
		"token with no agent": {headers: map[string]string{"Authorization": auth}},
	} {
		wantFlagged(t, f.send(t, c, "PATCH", f.path, map[string]any{"content": "from " + name}), true)
		if got := f.current(t).Content; got != "from "+name {
			t.Fatalf("%s: content = %q", name, got)
		}
	}
}

// TASK-5281: a ChatGPT body change is an agent's, whether or not the client
// gave a name, so it needs a version like any other; other changes do not.
func TestTASK5281_ChatGPTUnguardedContentWriteRefused(t *testing.T) {
	t.Parallel()
	for name, agent := range map[string]string{"unnamed": "", "client named": "chatgpt"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, pat, _ := newBug3558AuthedFixture(t)
			c := writeCaller{headers: map[string]string{"Authorization": "Bearer " + pat}, remote: true, chatGPT: true}
			if agent != "" {
				c.headers["X-Pad-Agent"] = agent
			}
			before := f.footprint(t)
			f.wantChatGPTRefused(t, f.send(t, c, "PATCH", f.path, map[string]any{"content": "from ChatGPT"}))
			f.wantChatGPTRefused(t, f.send(t, c, "PATCH", f.path, map[string]any{"content": ""}))
			f.wantChatGPTRefused(t, f.send(t, c, "PATCH", f.path, map[string]any{
				"content": "from ChatGPT", "title": "Renamed", "fields_patch": map[string]any{"status": "in-progress"},
			}))
			if after := f.footprint(t); after != before {
				t.Fatalf("a refused write changed the item:\n before %s\n after  %s", before, after)
			}
		})
	}
}

func TestTASK5281_ChatGPTGuardedAndFieldWrites(t *testing.T) {
	t.Parallel()
	f := newBug3133Fixture(t)
	c := callerChatGPT

	// Two within the version throttle: each saves the body it replaces.
	read := f.current(t).Seq
	for i, body := range []string{"first", "second"} {
		replaced := f.current(t).Content
		wantFlagged(t, f.send(t, c, "PATCH", f.path, map[string]any{"content": body, "expected_seq": f.current(t).Seq}), false)
		if got := f.current(t).Content; got != body {
			t.Fatalf("content = %q, want %q", got, body)
		}
		vs, err := f.srv.store.ListItemVersionsResolved(f.item.ID, f.current(t).Content)
		if err != nil {
			t.Fatal(err)
		}
		if len(vs) != i+1 || vs[0].Source != models.VersionSourceChatGPT || vs[0].Content != replaced {
			t.Fatalf("after %q: versions = %+v, want the replaced body %q newest, source chatgpt", body, vs, replaced)
		}
	}

	before := f.footprint(t)
	rr := f.send(t, c, "PATCH", f.path, map[string]any{"content": "stale", "expected_seq": read})
	if rr.Code != http.StatusConflict {
		t.Fatalf("stale seq: want 409, got %d: %s", rr.Code, rr.Body.String())
	}
	if code, _ := decodeErrorCode(t, rr); code != "update_conflict" {
		t.Fatalf("stale seq: code = %q", code)
	}
	if after := f.footprint(t); after != before {
		t.Fatalf("a stale write changed the item:\n before %s\n after  %s", before, after)
	}

	wantFlagged(t, f.send(t, c, "PATCH", f.path, map[string]any{"fields_patch": map[string]any{"status": "in-progress"}}), false)
	if got := extractFieldString(f.current(t).Fields, "status"); got != "in-progress" {
		t.Fatalf("status = %q", got)
	}
}

// Refused and warned writes are both counted and logged, told apart.
func TestTASK5221_RefusedWritesAreCountedAndLogged(t *testing.T) {
	f := newBug3133Fixture(t)
	m := metrics.New()
	f.srv.SetMetrics(m)
	logs := captureLogs(t)

	f.wantRefused(t, f.send(t, callerAgentCLI, "PATCH", f.path, map[string]any{"content": "refused"}))
	wantFlagged(t, f.send(t, callerPersonCLI, "PATCH", f.path, map[string]any{"content": "warned"}), true)
	f.wantChatGPTRefused(t, f.send(t, callerChatGPT, "PATCH", f.path, map[string]any{"content": "refused"}))
	wantFlagged(t, f.send(t, callerAgentCLI, "PATCH", f.path, map[string]any{"fields_patch": map[string]any{"status": "in-progress"}}), false)

	for _, want := range []struct {
		door, kind, refused string
		n                   float64
	}{
		{"cli", "content", "true", 1},
		{"cli", "content", "false", 1},
		{"chatgpt", "content", "true", 1},
		{"chatgpt", "content", "false", 0},
		{"cli", "fields", "false", 1},
	} {
		var out dto.Metric
		if err := m.ContentWritesUnguardedTotal.WithLabelValues(want.door, want.kind, want.refused).Write(&out); err != nil {
			t.Fatal(err)
		}
		if got := out.GetCounter().GetValue(); got != want.n {
			t.Errorf("%s/%s refused=%s: %v, want %v", want.door, want.kind, want.refused, got, want.n)
		}
	}

	var lines []string
	for _, l := range strings.Split(logs.String(), "\n") {
		if strings.Contains(l, `msg="content write unguarded"`) {
			lines = append(lines, l+" ")
		}
	}
	wants := []string{
		"door=cli kind=content actor_kind=agent refused=true",
		"door=cli kind=content actor_kind=user refused=false",
		"door=chatgpt kind=content actor_kind=agent refused=true",
		"door=cli kind=fields actor_kind=agent refused=false",
	}
	if len(lines) != len(wants) {
		t.Fatalf("logged %d lines, want %d:\n%s", len(lines), len(wants), logs.String())
	}
	for i, want := range wants {
		for _, attr := range strings.Fields(want) {
			if !strings.Contains(lines[i], " "+attr+" ") {
				t.Errorf("line %d lacks %s: %s", i, attr, lines[i])
			}
		}
	}
}
