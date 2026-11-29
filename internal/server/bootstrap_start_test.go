package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/artifact"
	"github.com/PerpetualSoftware/pad/internal/models"
)

const startWorkerA = "wk_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const startWorkerB = "wk_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

type startFixture struct {
	srv   *Server
	ws    *models.Workspace
	coll  *models.Collection
	owner *models.User
	token string
}

func newStartFixture(t *testing.T) *startFixture {
	t.Helper()
	s := testServer(t)
	s.SetSessionPresence(NewMemorySessionPresence())
	u := mustUser(t, s, "start@example.com", "startowner", "")
	ws := mustWorkspace(t, s, "Start", u.ID)
	if err := s.store.SeedCollectionsFromTemplate(ws.ID, ""); err != nil {
		t.Fatal(err)
	}
	c, err := s.store.GetCollectionBySlug(ws.ID, "playbooks")
	if err != nil || c == nil {
		t.Fatalf("playbooks: %v", err)
	}
	return &startFixture{s, ws, c, u, startToken(t, s, u)}
}
func startToken(t *testing.T, s *Server, u *models.User) string {
	t.Helper()
	tok, err := s.store.CreateAPIToken(u.ID, models.APITokenCreate{Name: "start-test"}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return tok.Token
}
func (f *startFixture) item(t *testing.T, title, mode, status, role string) *models.Item {
	t.Helper()
	fields, _ := json.Marshal(map[string]any{"start": mode, "status": status, "invocation_slug": strings.ToLower(strings.ReplaceAll(title, " ", "-"))})
	var roleID *string
	if role != "" {
		r, err := f.srv.store.CreateAgentRole(f.ws.ID, models.AgentRoleCreate{Name: role, Slug: role})
		if err != nil {
			t.Fatal(err)
		}
		roleID = &r.ID
	}
	it, err := f.srv.store.CreateItem(f.ws.ID, f.coll.ID, models.ItemCreate{Title: title, Fields: string(fields), AgentRoleID: roleID})
	if err != nil {
		t.Fatal(err)
	}
	return it
}
func (f *startFixture) request(method, path, worker, token string, body any) *httptest.ResponseRecorder {
	return doRequestWithHeaders(f.srv, method, "/api/v1/workspaces/"+f.ws.Slug+path, body, map[string]string{"Authorization": "Bearer " + token, "X-Pad-Worker": worker})
}
func (f *startFixture) bootstrap(t *testing.T, worker, role string) map[string]any {
	t.Helper()
	rr := f.request("GET", "/agent/bootstrap?role="+role, worker, f.token, nil)
	if rr.Code != 200 {
		t.Fatalf("bootstrap: %d %s", rr.Code, rr.Body.String())
	}
	var b map[string]any
	parseJSON(t, rr, &b)
	return b
}
func startBlock(t *testing.T, b map[string]any) map[string]any {
	t.Helper()
	v, ok := b["start"].(map[string]any)
	if !ok {
		t.Fatalf("missing start block")
	}
	return v
}
func assertStartPending(t *testing.T, b map[string]any, want bool) {
	t.Helper()
	s := startBlock(t, b)
	if s["session_tracked"] != true || s["pending"] != want {
		t.Fatalf("start = %v, want pending %v", s, want)
	}
}

func TestStartSlot_Surfaced(t *testing.T) {
	f := newStartFixture(t)
	it := f.item(t, "Begin", "run", "active", "")
	s := startBlock(t, f.bootstrap(t, startWorkerA, ""))
	want := fmt.Sprintf("Before other work in this session, run playbook %s (Begin): CLI `pad playbook show begin --format markdown`; MCP `pad_playbook` get.", it.Ref)
	if s["ref"] != it.Ref || s["title"] != "Begin" || s["mode"] != "run" || s["invocation_slug"] != "begin" || s["directive"] != want {
		t.Fatalf("start: %v", s)
	}
}
func TestStartSlot_DraftIgnored(t *testing.T) {
	f := newStartFixture(t)
	f.item(t, "Draft", "run", "draft", "")
	f.item(t, "Active", "run", "active", "")
	s := startBlock(t, f.bootstrap(t, startWorkerA, ""))
	if s["title"] != "Active" || s["conflicts"] != nil {
		t.Fatalf("start: %v", s)
	}
}
func TestStartSlot_ConflictsLowestNumberWins(t *testing.T) {
	f := newStartFixture(t)
	a := f.item(t, "Z first", "offer", "active", "")
	b := f.item(t, "A second", "run", "active", "")
	s := startBlock(t, f.bootstrap(t, "", ""))
	refs, _ := s["conflicts"].([]any)
	if s["ref"] != a.Ref || len(refs) != 1 || refs[0] != b.Ref {
		t.Fatalf("start: %v", s)
	}
}
func TestStartSlot_RoleOverrideAndUnknownRole(t *testing.T) {
	f := newStartFixture(t)
	a := f.item(t, "Global", "run", "active", "")
	b := f.item(t, "Role", "offer", "active", "reviewer")
	for role, want := range map[string]string{"": a.Ref, "reviewer": b.Ref, "unknown": a.Ref} {
		s := startBlock(t, f.bootstrap(t, "", role))
		if s["ref"] != want || s["conflicts"] != nil {
			t.Fatalf("role %s: %v", role, s)
		}
	}
}
func TestStartSlot_GuestHiddenStartAbsent(t *testing.T) {
	f := newStartFixture(t)
	hidden := f.item(t, "Hidden", "run", "active", "")
	f.item(t, "Hidden conflict", "offer", "active", "")
	startBlock(t, f.bootstrap(t, "", ""))
	tasks, err := f.srv.store.GetCollectionBySlug(f.ws.ID, "tasks")
	if err != nil {
		t.Fatal(err)
	}
	visible := mustItem(t, f.srv, f.ws.ID, tasks.ID, "Granted")
	guest := mustUser(t, f.srv, "guest-start@example.com", "startguest", "")
	if _, err := f.srv.store.CreateItemGrant(f.ws.ID, visible.ID, guest.ID, "view", f.owner.ID); err != nil {
		t.Fatal(err)
	}
	rr := f.request("GET", "/agent/bootstrap", startWorkerA, startToken(t, f.srv, guest), nil)
	var b map[string]any
	parseJSON(t, rr, &b)
	if rr.Code != 200 || b["start"] != nil || strings.Contains(rr.Body.String(), hidden.Ref) {
		t.Fatalf("guest: %d %s", rr.Code, rr.Body.String())
	}
}
func TestStartSlot_PendingUntilFetched(t *testing.T) {
	f := newStartFixture(t)
	it := f.item(t, "Begin", "run", "active", "")
	assertStartPending(t, f.bootstrap(t, startWorkerA, ""), true)
	rr := f.request("GET", "/items/"+it.Ref, startWorkerA, f.token, nil)
	if rr.Code != 200 {
		t.Fatalf("get: %d %s", rr.Code, rr.Body.String())
	}
	assertStartPending(t, f.bootstrap(t, startWorkerA, ""), false)
	assertStartPending(t, f.bootstrap(t, startWorkerB, ""), true)
	other := mustUser(t, f.srv, "other-start@example.com", "startother", "")
	if err := f.srv.store.AddWorkspaceMember(f.ws.ID, other.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	f.token = startToken(t, f.srv, other)
	assertStartPending(t, f.bootstrap(t, startWorkerA, ""), true)
}
func TestStartSlot_OfferClaimedOnce(t *testing.T) {
	f := newStartFixture(t)
	f.item(t, "Offer", "offer", "active", "")
	f.bootstrap(t, "", "") // Build the router before concurrent requests.
	var wg sync.WaitGroup
	results := make(chan map[string]any, 10)
	for range 10 {
		wg.Add(1)
		go func() { defer wg.Done(); results <- f.bootstrap(t, startWorkerA, "") }()
	}
	wg.Wait()
	close(results)
	n := 0
	for b := range results {
		s := startBlock(t, b)
		if s["pending"] == true {
			n++
		}
		if !strings.Contains(s["directive"].(string), "offer to run playbook") {
			t.Error(s)
		}
	}
	if n != 1 {
		t.Fatalf("pending true = %d, want 1", n)
	}
}
func TestStartSlot_Untracked(t *testing.T) {
	f := newStartFixture(t)
	f.item(t, "Begin", "run", "active", "")
	s := startBlock(t, f.bootstrap(t, "", ""))
	if s["session_tracked"] != false {
		t.Fatal(s)
	}
	if _, ok := s["pending"]; ok {
		t.Fatal(s)
	}
}
func TestStartSlot_DesignationChangeRepends(t *testing.T) {
	f := newStartFixture(t)
	a := f.item(t, "First", "run", "active", "")
	b := f.item(t, "Next", "", "active", "")
	f.request("GET", "/items/"+a.Ref, startWorkerA, f.token, nil)
	assertStartPending(t, f.bootstrap(t, startWorkerA, ""), false)
	for _, v := range []struct{ ref, mode string }{{a.Ref, ""}, {b.Ref, "run"}} {
		rr := f.request("PATCH", "/items/"+v.ref, "", f.token, map[string]any{"fields_patch": map[string]any{"start": v.mode}})
		if rr.Code != 200 {
			t.Fatalf("patch: %d %s", rr.Code, rr.Body.String())
		}
	}
	assertStartPending(t, f.bootstrap(t, startWorkerA, ""), true)
}
func TestStartSlot_EditorCannotSetStart(t *testing.T) {
	f := newStartFixture(t)
	it := f.item(t, "Begin", "run", "active", "")
	editor := mustUser(t, f.srv, "editor-start@example.com", "starteditor", "")
	if err := f.srv.store.AddWorkspaceMember(f.ws.ID, editor.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	tok := startToken(t, f.srv, editor)
	role, err := f.srv.store.CreateAgentRole(f.ws.ID, models.AgentRoleCreate{Name: "Review", Slug: "review"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path string
		body         any
	}{{"POST", "/collections/playbooks/items", map[string]any{"title": "Forbidden", "fields": map[string]any{"start": "offer", "status": "active"}}}, {"PATCH", "/items/" + it.Ref, map[string]any{"fields_patch": map[string]any{"start": ""}}}, {"PATCH", "/items/" + it.Ref, map[string]any{"agent_role_id": role.ID}}} {
		rr := f.request(tc.method, tc.path, "", tok, tc.body)
		if rr.Code != 403 || !strings.Contains(rr.Body.String(), "start_owner_only") {
			t.Fatalf("write: %d %s", rr.Code, rr.Body.String())
		}
	}
}
func TestStartSlot_SecondStartRefused409(t *testing.T) {
	f := newStartFixture(t)
	a := f.item(t, "First", "run", "active", "")
	b := f.item(t, "Second", "", "active", "")
	rr := f.request("PATCH", "/items/"+b.Ref, "", f.token, map[string]any{"fields_patch": map[string]any{"start": "offer"}})
	if rr.Code != 409 || !strings.Contains(rr.Body.String(), `"holder_ref":"`+a.Ref+`"`) || !strings.Contains(rr.Body.String(), "start_playbook_taken") {
		t.Fatalf("write: %d %s", rr.Code, rr.Body.String())
	}
}
func TestStartSlot_MoveClearsStart(t *testing.T) {
	f := newStartFixture(t)
	a := f.item(t, "First", "run", "active", "")
	rr := f.request("POST", "/items/"+a.Ref+"/move", "", f.token, map[string]any{"target_collection": "docs"})
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), "start_cleared") {
		t.Fatalf("move: %d %s", rr.Code, rr.Body.String())
	}
	got, err := f.srv.store.GetItem(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	_ = json.Unmarshal([]byte(got.Fields), &fields)
	if _, ok := fields["start"]; ok {
		t.Fatal(fields)
	}
}

func TestStartSlot_EditorCannotMoveStartOut(t *testing.T) {
	f := newStartFixture(t)
	a := f.item(t, "First", "run", "active", "")
	editor := mustUser(t, f.srv, "editor-move@example.com", "moveeditor", "")
	if err := f.srv.store.AddWorkspaceMember(f.ws.ID, editor.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	tok := startToken(t, f.srv, editor)
	if rr := f.request("POST", "/items/"+a.Ref+"/move", "", tok, map[string]any{"target_collection": "docs"}); rr.Code != 403 || !strings.Contains(rr.Body.String(), "start_owner_only") {
		t.Fatalf("editor move: %d %s", rr.Code, rr.Body.String())
	}
	if rr := f.request("POST", "/items/bulk", "", tok, map[string]any{"op": "move", "collection": "docs", "ids": []string{a.ID}}); !strings.Contains(rr.Body.String(), "start_owner_only") {
		t.Fatalf("editor bulk move: %d %s", rr.Code, rr.Body.String())
	}
	got, err := f.srv.store.GetItem(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.CollectionID != f.coll.ID || startMode(got) != "run" {
		t.Fatalf("refused move changed the item: %s %s", got.CollectionID, got.Fields)
	}
}

// Fetching one designated playbook never resets another the same session
// already fetched: run state is kept per playbook.
func TestStartSlot_TwoStartPlaybooksBothStayDone(t *testing.T) {
	f := newStartFixture(t)
	f.item(t, "Begin", "run", "active", "")
	f.item(t, "Review begin", "run", "active", "review")
	for _, path := range []string{"/playbooks/begin", "/playbooks/review-begin"} {
		if rr := f.request("GET", path, startWorkerA, f.token, nil); rr.Code != 200 {
			t.Fatalf("fetch %s: %d %s", path, rr.Code, rr.Body.String())
		}
	}
	assertStartPending(t, f.bootstrap(t, startWorkerA, ""), false)
	assertStartPending(t, f.bootstrap(t, startWorkerA, "review"), false)
}

// A workspace whose playbooks define a start field of their own (here a text
// date) keeps it as ordinary data: no owner rule, no designation, and copies
// keep the value.
func TestStartSlot_UnrelatedStartFieldIsData(t *testing.T) {
	f := newStartFixture(t)
	var schema models.CollectionSchema
	if err := json.Unmarshal([]byte(f.coll.Schema), &schema); err != nil {
		t.Fatal(err)
	}
	fields := schema.Fields[:0]
	for _, fd := range schema.Fields {
		if fd.Key != "start" {
			fields = append(fields, fd)
		}
	}
	schema.Fields = append(fields, models.FieldDef{Key: "start", Label: "Start date", Type: "text"})
	raw, _ := json.Marshal(schema)
	sc := string(raw)
	if _, err := f.srv.store.UpdateCollection(f.coll.ID, models.CollectionUpdate{Schema: &sc}); err != nil {
		t.Fatal(err)
	}
	editor := mustUser(t, f.srv, "editor-date@example.com", "dateeditor", "")
	if err := f.srv.store.AddWorkspaceMember(f.ws.ID, editor.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	tok := startToken(t, f.srv, editor)
	rr := f.request("POST", "/collections/playbooks/items", "", tok, map[string]any{"title": "Dated", "fields": map[string]any{"start": "2026-12-01", "status": "active"}})
	if rr.Code != 201 {
		t.Fatalf("editor create with own start field: %d %s", rr.Code, rr.Body.String())
	}
	var created models.Item
	parseJSON(t, rr, &created)
	if rr := f.request("POST", "/collections/playbooks/items", "", tok, map[string]any{"title": "Dated two", "fields": map[string]any{"start": "2026-12-02", "status": "active"}}); rr.Code != 201 {
		t.Fatalf("second dated playbook: %d %s", rr.Code, rr.Body.String())
	}
	if b := f.bootstrap(t, startWorkerA, ""); b["start"] != nil {
		t.Fatalf("an unrelated start field surfaced as a start block: %v", b["start"])
	}
	rr = f.request("POST", "/items/"+created.Ref+"/copy", "", tok, map[string]any{"target_workspace": f.ws.Slug, "target_collection": "playbooks"})
	if rr.Code != 201 || strings.Contains(rr.Body.String(), "start_cleared") {
		t.Fatalf("copy: %d %s", rr.Code, rr.Body.String())
	}
	var result ItemCopyResult
	parseJSON(t, rr, &result)
	var got map[string]any
	_ = json.Unmarshal([]byte(result.Item.Fields), &got)
	if got["start"] != "2026-12-01" {
		t.Fatalf("copy dropped the workspace's own start value: %v", got)
	}
}

// Fetching a start playbook while it is a draft does not satisfy it: once an
// owner activates it the session is pending.
func TestStartSlot_InactiveFetchDoesNotCount(t *testing.T) {
	f := newStartFixture(t)
	it := f.item(t, "Begin", "run", "draft", "")
	if rr := f.request("GET", "/playbooks/begin", startWorkerA, f.token, nil); rr.Code != 200 {
		t.Fatalf("fetch: %d %s", rr.Code, rr.Body.String())
	}
	if rr := f.request("PATCH", "/items/"+it.Ref, "", f.token, map[string]any{"fields_patch": map[string]any{"status": "active"}}); rr.Code != 200 {
		t.Fatalf("activate: %d %s", rr.Code, rr.Body.String())
	}
	assertStartPending(t, f.bootstrap(t, startWorkerA, ""), true)
}

// The artifact format carries a fixed playbook field set without start, so
// an import (by anyone) can never arrive designated.
func TestStartSlot_ArtifactImportNeverCarriesStart(t *testing.T) {
	f := newStartFixture(t)
	data, err := artifact.Encode(artifact.Artifact{Kind: artifact.KindPlaybook, FormatVersion: artifact.FormatVersion, Title: "Imported", Fields: map[string]any{"status": "active", "start": "run"}, Body: "Steps.\n"})
	if err != nil {
		t.Fatal(err)
	}
	editor := mustUser(t, f.srv, "editor-import@example.com", "importeditor", "")
	if err := f.srv.store.AddWorkspaceMember(f.ws.ID, editor.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/v1/workspaces/"+f.ws.Slug+"/import-artifact", bytes.NewReader(data))
	req.Header.Set("Content-Type", "text/markdown")
	req.Header.Set("Authorization", "Bearer "+startToken(t, f.srv, editor))
	req.RemoteAddr = "192.0.2.1:1234"
	rr := httptest.NewRecorder()
	f.srv.ServeHTTP(rr, req)
	if rr.Code != 201 {
		t.Fatalf("import: %d %s", rr.Code, rr.Body.String())
	}
	var resp struct {
		Ref string `json:"ref"`
	}
	parseJSON(t, rr, &resp)
	it, err := f.srv.store.ResolveItem(f.ws.ID, resp.Ref)
	if err != nil || it == nil {
		t.Fatalf("resolve %s: %v", resp.Ref, err)
	}
	if startMode(it) != "" {
		t.Fatalf("an imported playbook arrived designated: %s", it.Fields)
	}
}

func TestStartSlot_InactiveWarning(t *testing.T) {
	f := newStartFixture(t)
	rr := f.request("POST", "/collections/playbooks/items", "", f.token, map[string]any{"title": "Draft start", "fields": map[string]any{"start": "offer", "status": "draft"}})
	if rr.Code != 201 || !strings.Contains(rr.Body.String(), `"start_inactive":true`) {
		t.Fatalf("create: %d %s", rr.Code, rr.Body.String())
	}
}
func TestStartSlot_CopyClearsStart(t *testing.T) {
	f := newStartFixture(t)
	a := f.item(t, "First", "run", "active", "")
	dest := mustWorkspace(t, f.srv, "Other", f.owner.ID)
	if err := f.srv.store.SeedCollectionsFromTemplate(dest.ID, ""); err != nil {
		t.Fatal(err)
	}
	rr := f.request("POST", "/items/"+a.Ref+"/copy", "", f.token, map[string]any{"target_workspace": dest.Slug, "target_collection": "playbooks"})
	if rr.Code != 201 || !strings.Contains(rr.Body.String(), `"start_cleared":true`) {
		t.Fatalf("copy: %d %s", rr.Code, rr.Body.String())
	}
	var result ItemCopyResult
	parseJSON(t, rr, &result)
	var fields map[string]any
	_ = json.Unmarshal([]byte(result.Item.Fields), &fields)
	if _, ok := fields["start"]; ok {
		t.Fatal(fields)
	}
}
func TestStartSlot_SameWorkspaceCopyClearsStart(t *testing.T) {
	f := newStartFixture(t)
	a := f.item(t, "First", "run", "active", "")
	rr := f.request("POST", "/items/"+a.Ref+"/copy", "", f.token, map[string]any{"target_workspace": f.ws.Slug, "target_collection": "playbooks"})
	if rr.Code != 201 || !strings.Contains(rr.Body.String(), `"start_cleared":true`) {
		t.Fatalf("copy: %d %s", rr.Code, rr.Body.String())
	}
	var result ItemCopyResult
	parseJSON(t, rr, &result)
	var fields map[string]any
	_ = json.Unmarshal([]byte(result.Item.Fields), &fields)
	if _, ok := fields["start"]; ok {
		t.Fatalf("a same-workspace copy kept start, giving the scope two start playbooks: %v", fields)
	}
}
func TestStartSlot_RestoreAppliesStartRules(t *testing.T) {
	f := newStartFixture(t)
	a := f.item(t, "First", "run", "active", "")
	if rr := f.request("DELETE", "/items/"+a.Ref, "", f.token, nil); rr.Code/100 != 2 {
		t.Fatalf("archive: %d %s", rr.Code, rr.Body.String())
	}
	editor := mustUser(t, f.srv, "editor-restore@example.com", "restoreeditor", "")
	if err := f.srv.store.AddWorkspaceMember(f.ws.ID, editor.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	tok := startToken(t, f.srv, editor)
	if rr := f.request("POST", "/items/"+a.Ref+"/restore", "", tok, nil); rr.Code != 403 || !strings.Contains(rr.Body.String(), "start_owner_only") {
		t.Fatalf("editor restore: %d %s", rr.Code, rr.Body.String())
	}
	if rr := f.request("POST", "/items/bulk", "", tok, map[string]any{"op": "restore", "ids": []string{a.ID}}); !strings.Contains(rr.Body.String(), "start_owner_only") {
		t.Fatalf("editor bulk restore: %d %s", rr.Code, rr.Body.String())
	}
	b := f.item(t, "Second", "offer", "active", "")
	if rr := f.request("POST", "/items/"+a.Ref+"/restore", "", f.token, nil); rr.Code != 409 || !strings.Contains(rr.Body.String(), `"holder_ref":"`+b.Ref+`"`) {
		t.Fatalf("owner restore while taken: %d %s", rr.Code, rr.Body.String())
	}
	if rr := f.request("PATCH", "/items/"+b.Ref, "", f.token, map[string]any{"fields_patch": map[string]any{"start": ""}}); rr.Code != 200 {
		t.Fatalf("clear: %d %s", rr.Code, rr.Body.String())
	}
	if rr := f.request("POST", "/items/"+a.Ref+"/restore", "", f.token, nil); rr.Code != 200 {
		t.Fatalf("owner restore: %d %s", rr.Code, rr.Body.String())
	}
}
func TestStartSlot_PlaybookReadsMarkDone(t *testing.T) {
	for _, path := range []string{"/playbooks/begin", "/playbooks/begin/run"} {
		t.Run(path, func(t *testing.T) {
			f := newStartFixture(t)
			f.item(t, "Begin", "run", "active", "")
			assertStartPending(t, f.bootstrap(t, startWorkerA, ""), true)
			method := "GET"
			if strings.HasSuffix(path, "/run") {
				method = "POST"
			}
			rr := f.request(method, path, startWorkerA, f.token, nil)
			if rr.Code != 200 {
				t.Fatalf("read: %d %s", rr.Code, rr.Body.String())
			}
			assertStartPending(t, f.bootstrap(t, startWorkerA, ""), false)
		})
	}
}

type failedStartPresence struct{ SessionPresence }

func (*failedStartPresence) StartDone(string, string, string, string) (bool, error) {
	return false, errors.New("presence unavailable")
}
func (*failedStartPresence) ClaimStartOffer(string, string, string, string) (bool, error) {
	return true, errors.New("presence unavailable")
}
func (*failedStartPresence) MarkStart(string, string, string, string) error {
	return errors.New("presence unavailable")
}
func TestStartSlot_PresenceErrors(t *testing.T) {
	for _, mode := range []string{"run", "offer"} {
		t.Run(mode, func(t *testing.T) {
			f := newStartFixture(t)
			it := f.item(t, "Begin", mode, "active", "")
			f.srv.SetSessionPresence(&failedStartPresence{NewMemorySessionPresence()})
			assertStartPending(t, f.bootstrap(t, startWorkerA, ""), mode == "run")
			rr := f.request("GET", "/items/"+it.Ref, startWorkerA, f.token, nil)
			if rr.Code != 200 {
				t.Fatalf("read: %d %s", rr.Code, rr.Body.String())
			}
		})
	}
}
func TestStartSlot_ConcurrentDesignation(t *testing.T) {
	f := newStartFixture(t)
	f.bootstrap(t, "", "")
	var wg sync.WaitGroup
	results := make(chan int, 2)
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rr := f.request("POST", "/collections/playbooks/items", "", f.token, map[string]any{"title": fmt.Sprintf("Start %d", i), "fields": map[string]any{"start": "run", "status": "active"}})
			results <- rr.Code
		}()
	}
	wg.Wait()
	close(results)
	counts := map[int]int{}
	for status := range results {
		counts[status]++
	}
	if counts[201] != 1 || counts[409] != 1 {
		t.Fatalf("statuses: %v", counts)
	}
}
func TestStartSlot_ResolutionTieAndMissingNumber(t *testing.T) {
	n := 42
	entries := []models.Item{{ID: "no-number", Fields: `{"start":"run","status":"active"}`}, {ID: "b", ItemNumber: &n, Fields: `{"start":"run","status":"active"}`}, {ID: "a", ItemNumber: &n, Fields: `{"start":"offer","status":"active"}`}}
	first, conflicts := resolveStart(entries, "")
	if first == nil || first.ID != "a" || len(conflicts) != 2 || conflicts[0].ID != "b" || conflicts[1].ID != "no-number" {
		t.Fatalf("resolution: %v %v", first, conflicts)
	}
}
