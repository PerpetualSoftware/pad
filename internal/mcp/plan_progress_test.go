package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/server"

	"github.com/PerpetualSoftware/pad/internal/models"
	padserver "github.com/PerpetualSoftware/pad/internal/server"
)

const planTestSchema = `{"fields":[{"key":"status","type":"select","options":["active","completed"],"terminal_options":["completed"]}]}`

// planFixture is a board fixture with a plan in its own collection. Every call
// goes through the fan-out handler and the real REST doors.
type planFixture struct {
	*boardFixture
	plans *models.Collection
	plan  *models.Item
	doors *planDoors
}

// planDoors sits in front of the API router. It records each request and can
// replace an answer, for states the store will not write.
type planDoors struct {
	next    http.Handler
	calls   []string
	rewrite func(path string, status int, body []byte) (int, []byte)
}

func (p *planDoors) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.calls = append(p.calls, r.Method+" "+r.URL.RequestURI())
	rec := httptest.NewRecorder()
	p.next.ServeHTTP(rec, r)
	status, body := rec.Code, rec.Body.Bytes()
	if p.rewrite != nil {
		status, body = p.rewrite(r.URL.Path, status, body)
	}
	for k, v := range rec.Header() {
		w.Header()[k] = v
	}
	w.Header().Del("Content-Length")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func newPlanFixture(t *testing.T) *planFixture {
	t.Helper()
	b := newBoardFixture(t)
	plans, err := b.st.CreateCollection(b.ws.ID, models.CollectionCreate{Name: "Plans", Slug: "plans", Prefix: "PLAN", Schema: planTestSchema})
	if err != nil {
		t.Fatal(err)
	}
	doors := &planDoors{next: b.d.Handler}
	b.d.Handler = doors
	f := &planFixture{boardFixture: b, plans: plans, doors: doors}
	f.plan = f.add(t, plans, "Offline sync", `{"status":"active"}`)
	return f
}

// add creates an item with the given fields, outside the plan.
func (f *planFixture) add(t *testing.T, col *models.Collection, title, fields string) *models.Item {
	t.Helper()
	it, err := f.st.CreateItem(f.ws.ID, col.ID, models.ItemCreate{Title: title, Content: "secret body", Fields: fields})
	if err != nil {
		t.Fatal(err)
	}
	return it
}

// child creates an item with a status, under the plan.
func (f *planFixture) child(t *testing.T, col *models.Collection, title, status string) *models.Item {
	t.Helper()
	it := f.add(t, col, title, fmt.Sprintf(`{"status":%q}`, status))
	f.under(t, it)
	return it
}

func (f *planFixture) under(t *testing.T, it *models.Item) {
	t.Helper()
	if _, err := f.st.SetParentLink(f.ws.ID, it.ID, f.plan.ID, "test"); err != nil {
		t.Fatal(err)
	}
}

func (f *planFixture) link(t *testing.T, source, target *models.Item, linkType string) {
	t.Helper()
	if _, err := f.st.CreateItemLink(f.ws.ID, models.ItemLinkCreate{TargetID: target.ID, LinkType: linkType}, source.ID); err != nil {
		t.Fatal(err)
	}
}

func (f *planFixture) blocks(t *testing.T, blocker, blocked *models.Item) {
	t.Helper()
	f.link(t, blocker, blocked, "blocks")
}

// docs creates a reference collection (tracks_work false).
func (f *planFixture) docs(t *testing.T) *models.Collection {
	t.Helper()
	reference := false
	col, err := f.st.CreateCollection(f.ws.ID, models.CollectionCreate{
		Name: "Docs", Slug: "docs", Prefix: "DOC", TracksWork: &reference,
		Schema: `{"fields":[{"key":"status","type":"select","options":["draft","published"],"terminal_options":["published"]}]}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	return col
}

func planProgressDef(t *testing.T) ToolDef {
	t.Helper()
	for _, def := range AppCatalog {
		if def.Name == "pad_plan_progress" {
			return def
		}
	}
	t.Fatal("pad_plan_progress is not in AppCatalog")
	return ToolDef{}
}

// show calls the tool the way a client does: fan-out handler, then dispatch.
// A nil value in extra removes that argument.
func (f *planFixture) show(t *testing.T, ctx context.Context, extra map[string]any) *CallToolResult {
	t.Helper()
	def := planProgressDef(t)
	in := map[string]any{"action": "show", "workspace": f.ws.Slug, "ref": f.plan.Ref}
	for k, v := range extra {
		if v == nil {
			delete(in, k)
			continue
		}
		in[k] = v
	}
	env := ActionEnv{Doc: fixtureDoc(), Workspace: NewSharedWorkspaceState(), Dispatcher: f.d, Catalog: AppCatalog}
	res, err := makeFanOutHandler(def, env)(ctx, callToolRequest(in))
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (f *planFixture) result(t *testing.T) map[string]any {
	t.Helper()
	return boardJSON(t, f.show(t, context.Background(), nil))
}

// door reads the plan's /progress door as the fixture's user.
func (f *planFixture) progressDoor(t *testing.T) (done, total float64) {
	t.Helper()
	res, err := f.d.executeRequest(context.Background(), "test", f.user, http.MethodGet, "/api/v1/workspaces/"+f.ws.Slug+"/items/"+f.plan.Ref+"/progress", nil)
	if err != nil {
		t.Fatal(err)
	}
	out := boardJSON(t, res)
	return out["done"].(float64), out["total"].(float64)
}

func (f *planFixture) limitTo(t *testing.T, cols ...*models.Collection) {
	t.Helper()
	u, err := f.st.CreateUser(models.UserCreate{Email: "limited@example.com", Name: "Limited", Password: "irrelevant"})
	if err != nil {
		t.Fatal(err)
	}
	if err = f.st.AddWorkspaceMember(f.ws.ID, u.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(cols))
	for _, c := range cols {
		ids = append(ids, c.ID)
	}
	if err = f.st.SetMemberCollectionAccess(f.ws.ID, u.ID, "specific", ids); err != nil {
		t.Fatal(err)
	}
	f.user = u
	f.d.UserResolver = fixedUserResolver(u)
}

func planRows(v any) []map[string]any {
	rows := []map[string]any{}
	for _, r := range v.([]any) {
		rows = append(rows, r.(map[string]any))
	}
	return rows
}

func childRow(t *testing.T, out map[string]any, it *models.Item) map[string]any {
	t.Helper()
	for _, row := range planRows(out["children"]) {
		if row["id"] == it.ID {
			return row
		}
	}
	t.Fatalf("%s is not in children: %v", it.Ref, out["children"])
	return nil
}

func planWaveOf(t *testing.T, out map[string]any, it *models.Item) int {
	t.Helper()
	return int(childRow(t, out, it)["wave"].(float64))
}

// mustJSONValue decodes a literal, so expected and actual compare as JSON.
func mustJSONValue(t *testing.T, raw string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatalf("%v in %s", err, raw)
	}
	return v
}

// sampleProject is the plan the docs and the text example use.
func (f *planFixture) sampleProject(t *testing.T) (schema, queue, retry, cache, doc *models.Item) {
	t.Helper()
	schema = f.child(t, f.col, "Schema", "done")
	queue = f.add(t, f.col, "Write queue", `{"status":"open","priority":"high","kind":"build","complexity":"deep"}`)
	f.under(t, queue)
	retry = f.child(t, f.col, "Retry logic", "open")
	cache = f.child(t, f.col, "Old cache", "cancelled")
	doc = f.child(t, f.docs(t), "Sync protocol", "draft")
	f.blocks(t, schema, queue)
	f.blocks(t, queue, retry)
	ada, err := f.st.CreateUser(models.UserCreate{Email: "ada@example.com", Name: "Ada Lovelace", Password: "irrelevant"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.AddWorkspaceMember(f.ws.ID, ada.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.UpdateItem(queue.ID, models.ItemUpdate{AssignedUserID: &ada.ID}); err != nil {
		t.Fatal(err)
	}
	return schema, queue, retry, cache, doc
}

// The whole document is compared, so an extra or a missing key fails: only
// built-in fields leave the tool, even when the item carries others.
func TestPlanProgress_ShowShape(t *testing.T) {
	f := newPlanFixture(t)
	schema, queue, retry, cache, doc := f.sampleProject(t)
	res := f.show(t, context.Background(), nil)
	got := boardJSON(t, res)
	want := mustJSONValue(t, fmt.Sprintf(`{
	  "workspace": %q,
	  "plan": {"ref": %q, "title": "Offline sync", "status": "active", "terminal": false, "archived": false},
	  "progress": {"done": 1, "total": 3},
	  "counts": [
	    {"status": "open", "terminal": false, "abandoned": false, "count": 2},
	    {"status": "done", "terminal": true, "abandoned": false, "count": 1},
	    {"status": "cancelled", "terminal": true, "abandoned": true, "count": 1}
	  ],
	  "children": [
	    {"id": %q, "ref": %q, "title": "Schema", "status": "done", "terminal": true, "abandoned": false, "assignee": "", "wave": 1, "blockers": []},
	    {"id": %q, "ref": %q, "title": "Old cache", "status": "cancelled", "terminal": true, "abandoned": true, "assignee": "", "wave": 1, "blockers": []},
	    {"id": %q, "ref": %q, "title": "Write queue", "status": "open", "terminal": false, "abandoned": false, "assignee": "Ada Lovelace", "wave": 2,
	     "blockers": [{"ref": %q, "title": "Schema", "status": "done", "terminal": true, "in_plan": true}]},
	    {"id": %q, "ref": %q, "title": "Retry logic", "status": "open", "terminal": false, "abandoned": false, "assignee": "", "wave": 3,
	     "blockers": [{"ref": %q, "title": "Write queue", "status": "open", "terminal": false, "in_plan": true}]}
	  ],
	  "references": [{"id": %q, "ref": %q, "title": "Sync protocol", "status": "draft"}],
	  "has_cycle": false,
	  "truncated": false
	}`, f.ws.Slug, f.plan.Ref, schema.ID, schema.Ref, cache.ID, cache.Ref, queue.ID, queue.Ref, schema.Ref,
		retry.ID, retry.Ref, queue.Ref, doc.ID, doc.Ref))
	gotRaw, _ := json.MarshalIndent(got, "", "  ")
	if !reflect.DeepEqual(any(got), want) {
		wantRaw, _ := json.MarshalIndent(want, "", "  ")
		t.Fatalf("structured content:\n%s\nwant:\n%s", gotRaw, wantRaw)
	}
	t.Logf("structuredContent sample:\n%s", gotRaw)
	raw, _ := json.Marshal(res)
	for _, leak := range []string{"secret body", "kind", "complexity", "priority"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("result carries %q: %s", leak, raw)
		}
	}
}

// The item door answers for an archived item, so the flag is what tells the
// view and the model that the plan is not live. The live answer's flag is
// pinned false by TestPlanProgress_ShowShape.
func TestPlanProgress_ArchivedPlan(t *testing.T) {
	f := newPlanFixture(t)
	f.sampleProject(t)
	if err := f.st.DeleteItem(f.plan.ID); err != nil {
		t.Fatal(err)
	}
	res := f.show(t, context.Background(), nil)
	plan := boardJSON(t, res)["plan"].(map[string]any)
	if plan["archived"] != true {
		t.Fatalf("plan %v, want archived true", plan)
	}
	if want := "\nPlan status: active (archived). 1/3 done.\n"; !strings.Contains(textOf(res), want) {
		t.Fatalf("text:\n%s\nwant line %q", textOf(res), want)
	}
}

// The graph query has no order, so the tool sorts blockers by ref: shorter
// first, then by bytes, which puts TASK-9 before TASK-10.
func TestPlanProgress_BlockersInRefOrder(t *testing.T) {
	f := newPlanFixture(t)
	blocked := f.child(t, f.col, "Blocked", "open")
	var blockers []*models.Item
	var want []string
	for i := range 11 {
		it := f.add(t, f.col, fmt.Sprintf("Blocker %d", i), `{"status":"open"}`)
		blockers = append(blockers, it)
		want = append(want, it.Ref)
	}
	// Both comparisons need pairs to decide.
	lengths := map[int]int{}
	for _, ref := range want {
		lengths[len(ref)]++
	}
	if len(lengths) != 2 || lengths[len(want[0])] < 2 || lengths[len(want[10])] < 2 {
		t.Fatalf("refs %v do not cover two lengths with two refs each", want)
	}
	// Linked out of order, so that link order cannot pass for ref order.
	for _, i := range []int{7, 2, 10, 0, 5, 9, 1, 8, 3, 6, 4} {
		f.blocks(t, blockers[i], blocked)
	}
	// The graph door may answer in ref order already, which would pass for a
	// sort here. Hand the tool its edges backwards so it has to sort them.
	f.doors.rewrite = func(path string, status int, body []byte) (int, []byte) {
		if !strings.HasSuffix(path, "/graph") {
			return status, body
		}
		var graph map[string]any
		if err := json.Unmarshal(body, &graph); err != nil {
			t.Errorf("graph answer: %v", err)
			return status, body
		}
		edges, _ := graph["edges"].([]any)
		if len(edges) < len(want) {
			t.Errorf("graph edges: %d, want at least %d", len(edges), len(want))
		}
		slices.Reverse(edges)
		reversed, err := json.Marshal(graph)
		if err != nil {
			t.Errorf("graph answer: %v", err)
			return status, body
		}
		return status, reversed
	}
	var got []string
	for _, b := range planRows(childRow(t, f.result(t), blocked)["blockers"]) {
		got = append(got, b["ref"].(string))
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("blockers %v, want %v", got, want)
	}
}

func TestPlanProgress_Waves(t *testing.T) {
	cases := map[string]struct {
		edges [][2]int
		want  []int
	}{
		"independent":            {nil, []int{1, 1, 1, 1}},
		"chain":                  {[][2]int{{0, 1}, {1, 2}, {2, 3}}, []int{1, 2, 3, 4}},
		"chain against order":    {[][2]int{{3, 2}, {2, 1}, {1, 0}}, []int{4, 3, 2, 1}},
		"diamond":                {[][2]int{{0, 1}, {0, 2}, {1, 3}, {2, 3}}, []int{1, 2, 2, 3}},
		"after the last blocker": {[][2]int{{0, 1}, {1, 2}, {0, 3}, {2, 3}}, []int{1, 2, 3, 4}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newPlanFixture(t)
			items := make([]*models.Item, 4)
			for i := range items {
				items[i] = f.child(t, f.col, fmt.Sprintf("Task %d", i), "open")
			}
			for _, e := range tc.edges {
				f.blocks(t, items[e[0]], items[e[1]])
			}
			out := f.result(t)
			got := make([]int, len(items))
			for i, it := range items {
				got[i] = planWaveOf(t, out, it)
			}
			if !reflect.DeepEqual(got, tc.want) || out["has_cycle"] != false {
				t.Fatalf("waves %v (has_cycle %v), want %v", got, out["has_cycle"], tc.want)
			}
			last := 0
			for _, row := range planRows(out["children"]) {
				if w := int(row["wave"].(float64)); w < last {
					t.Fatalf("children are not sorted by wave: %v", out["children"])
				} else {
					last = w
				}
			}
		})
	}
}

// Closed work keeps its place, so waves do not renumber as a plan proceeds.
func TestPlanProgress_ClosedBlockersKeepWaves(t *testing.T) {
	f := newPlanFixture(t)
	done, cancelled := f.child(t, f.col, "Done", "done"), f.child(t, f.col, "Cancelled", "cancelled")
	afterDone, afterCancelled := f.child(t, f.col, "A", "open"), f.child(t, f.col, "B", "open")
	f.blocks(t, done, afterDone)
	f.blocks(t, cancelled, afterCancelled)
	out := f.result(t)
	for _, it := range []*models.Item{afterDone, afterCancelled} {
		if w := planWaveOf(t, out, it); w != 2 {
			t.Fatalf("%s wave = %d, want 2", it.Title, w)
		}
		b := planRows(childRow(t, out, it)["blockers"])
		if len(b) != 1 || b[0]["terminal"] != true {
			t.Fatalf("%s blockers: %v", it.Title, b)
		}
	}
}

func TestPlanProgress_BlockerOutsidePlan(t *testing.T) {
	f := newPlanFixture(t)
	outside := f.add(t, f.other, "Outside", `{"status":"open"}`)
	blocked := f.child(t, f.col, "Blocked", "open")
	f.blocks(t, outside, blocked)
	out := f.result(t)
	want := mustJSONValue(t, fmt.Sprintf(`[{"ref":%q,"title":"Outside","status":"open","terminal":false,"in_plan":false}]`, outside.Ref))
	if row := childRow(t, out, blocked); !reflect.DeepEqual(row["blockers"], want) || row["wave"] != float64(1) {
		t.Fatalf("row: %v, want blockers %v in wave 1", row, want)
	}
	if n := len(planRows(out["children"])); n != 1 {
		t.Fatalf("children: %d, want 1", n)
	}
	// The outside blocker has no row of its own, so the text says what it is.
	text := textOf(f.show(t, context.Background(), nil))
	if want := fmt.Sprintf("(blocked by %s (outside this plan: open, Outside))", outside.Ref); !strings.Contains(text, want) {
		t.Fatalf("text:\n%s\nwant %q", text, want)
	}
}

func TestPlanProgress_CycleEnds(t *testing.T) {
	f := newPlanFixture(t)
	free := f.child(t, f.col, "Free", "open")
	a, b, behind := f.child(t, f.col, "A", "open"), f.child(t, f.col, "B", "open"), f.child(t, f.col, "Behind", "open")
	f.blocks(t, a, b)
	f.blocks(t, b, a)
	f.blocks(t, b, behind)
	out := f.result(t)
	if out["has_cycle"] != true {
		t.Fatalf("has_cycle: %v", out["has_cycle"])
	}
	for it, want := range map[*models.Item]int{free: 1, a: 2, b: 2, behind: 2} {
		if got := planWaveOf(t, out, it); got != want {
			t.Errorf("%s wave = %d, want %d", it.Title, got, want)
		}
	}
}

// A closed task holds nothing up, so a cycle needs open tasks all the way round,
// and open work behind a closed cycle is not moved to the last wave.
func TestPlanProgress_ClosedCycleIsNotReported(t *testing.T) {
	f := newPlanFixture(t)
	a, b := f.child(t, f.col, "A", "done"), f.child(t, f.col, "B", "done")
	open, closed := f.child(t, f.col, "Open", "open"), f.child(t, f.col, "Closed", "cancelled")
	f.blocks(t, a, b)
	f.blocks(t, b, a)
	f.blocks(t, open, closed)
	f.blocks(t, closed, open)
	behind := f.child(t, f.col, "Behind", "open")
	f.blocks(t, a, behind)
	x, y, z := f.child(t, f.col, "X", "open"), f.child(t, f.col, "Y", "open"), f.child(t, f.col, "Z", "open")
	f.blocks(t, x, y)
	f.blocks(t, y, z)
	res := f.show(t, context.Background(), nil)
	out := boardJSON(t, res)
	if out["has_cycle"] != false || strings.Contains(textOf(res), "cycle") {
		t.Fatalf("has_cycle %v, text:\n%s", out["has_cycle"], textOf(res))
	}
	for it, want := range map[*models.Item]int{a: 1, b: 1, closed: 1, open: 2, behind: 2, x: 1, y: 2, z: 3} {
		if w := planWaveOf(t, out, it); w != want {
			t.Errorf("%s wave = %d, want %d", it.Title, w, want)
		}
	}
}

// The plan itself is not outside the plan, and a cut list changes nothing
// about that.
func TestPlanProgress_TextPlanAsBlocker(t *testing.T) {
	f := newPlanFixture(t)
	held := f.child(t, f.col, "Held", "open")
	f.blocks(t, f.plan, held)
	want := fmt.Sprintf("[open] Held (blocked by %s (this plan: active, Offline sync))", f.plan.Ref)
	if got := f.text(t); !strings.Contains(got, want) {
		t.Fatalf("text:\n%s\nwant %q", got, want)
	}
	raw, err := json.Marshal(f.result(t))
	if err != nil {
		t.Fatal(err)
	}
	var cut planProgressResult
	if err := json.Unmarshal(raw, &cut); err != nil {
		t.Fatal(err)
	}
	cut.Truncated = true
	if got := planProgressText(cut); !strings.Contains(got, want) {
		t.Fatalf("cut list:\n%s\nwant %q", got, want)
	}
}

// The store refuses a self-link and a duplicate, but an imported or older row
// could still carry one.
func TestPlanProgress_SelfAndRepeatedLinksIgnored(t *testing.T) {
	f := newPlanFixture(t)
	first, second := f.child(t, f.col, "First", "open"), f.child(t, f.col, "Second", "open")
	f.blocks(t, first, second)
	f.doors.rewrite = func(path string, status int, body []byte) (int, []byte) {
		if !strings.HasSuffix(path, "/graph") {
			return status, body
		}
		extra := fmt.Sprintf(`"edges":[{"source":%q,"target":%q,"type":"blocks"},{"source":%q,"target":%q,"type":"blocks"},`, first.Ref, first.Ref, first.Ref, second.Ref)
		return status, []byte(strings.Replace(string(body), `"edges":[`, extra, 1))
	}
	out := f.result(t)
	if out["has_cycle"] != false || planWaveOf(t, out, first) != 1 || planWaveOf(t, out, second) != 2 {
		t.Fatalf("waves: %v", out)
	}
	if b := planRows(childRow(t, out, first)["blockers"]); len(b) != 0 {
		t.Fatalf("self-link listed: %v", b)
	}
	if b := planRows(childRow(t, out, second)["blockers"]); len(b) != 1 {
		t.Fatalf("repeated link listed twice: %v", b)
	}
}

// Only blocks links make a blocker.
func TestPlanProgress_OtherLinksDoNotBlock(t *testing.T) {
	f := newPlanFixture(t)
	a, b := f.child(t, f.col, "A", "open"), f.child(t, f.col, "B", "open")
	f.link(t, a, b, "related")
	out := f.result(t)
	for _, it := range []*models.Item{a, b} {
		if row := childRow(t, out, it); row["wave"] != float64(1) || len(row["blockers"].([]any)) != 0 {
			t.Fatalf("related link blocks: %v", row)
		}
	}
}

func TestPlanProgress_ImplementsAndSecondCollection(t *testing.T) {
	f := newPlanFixture(t)
	impl := f.add(t, f.col, "Implements", `{"status":"open"}`)
	f.link(t, impl, f.plan, "implements")
	other := f.child(t, f.other, "Second collection", "done")
	out := f.result(t)
	childRow(t, out, impl)
	childRow(t, out, other)
	if n := len(planRows(out["children"])); n != 2 {
		t.Fatalf("children: %d, want 2", n)
	}
}

// counts leaves nothing out and nothing in: without its abandoned entries it
// adds up to progress, and progress is the door's own number.
func TestPlanProgress_ProgressAndCounts(t *testing.T) {
	type tally struct{ total, done, gap float64 }
	cases := map[string]struct {
		build  func(t *testing.T, f *planFixture)
		want   tally
		counts string
	}{
		"cancelled child": {
			build: func(t *testing.T, f *planFixture) {
				f.child(t, f.col, "Cancelled", "cancelled")
				f.child(t, f.col, "Done", "done")
				f.child(t, f.col, "Open", "open")
			},
			want: tally{total: 2, done: 1},
			counts: `[{"status":"open","terminal":false,"abandoned":false,"count":1},
				{"status":"done","terminal":true,"abandoned":false,"count":1},
				{"status":"cancelled","terminal":true,"abandoned":true,"count":1}]`,
		},
		"all cancelled": {
			build: func(t *testing.T, f *planFixture) {
				f.child(t, f.col, "One", "cancelled")
				f.child(t, f.col, "Two", "cancelled")
			},
			want:   tally{},
			counts: `[{"status":"cancelled","terminal":true,"abandoned":true,"count":2}]`,
		},
		"declared abandoned options": {
			build: func(t *testing.T, f *planFixture) {
				schema := strings.Replace(boardTestSchema, `"terminal_options":["done","cancelled"]`, `"terminal_options":["done","cancelled"],"abandoned_options":["done"]`, 1)
				if _, err := f.st.UpdateCollection(f.col.ID, models.CollectionUpdate{Schema: &schema}); err != nil {
					t.Fatal(err)
				}
				f.child(t, f.col, "Done", "done")
				f.child(t, f.col, "Cancelled", "cancelled")
			},
			want: tally{total: 1, done: 1},
			counts: `[{"status":"cancelled","terminal":true,"abandoned":false,"count":1},
				{"status":"done","terminal":true,"abandoned":true,"count":1}]`,
		},
		"closes on another field": {
			build: func(t *testing.T, f *planFixture) { f.stagedChildren(t) },
			want:  tally{total: 2, done: 1},
			counts: `[{"status":"open","terminal":false,"abandoned":false,"count":1},
				{"status":"open","terminal":true,"abandoned":false,"count":1},
				{"status":"open","terminal":true,"abandoned":true,"count":1}]`,
		},
		"child linked twice": {
			// GetItemProgress counts a child once per link. The tool passes
			// that number on, so it matches every other pad screen.
			build: func(t *testing.T, f *planFixture) {
				f.child(t, f.col, "Done", "done")
				f.link(t, f.child(t, f.col, "Twice", "open"), f.plan, "implements")
			},
			want: tally{total: 3, done: 1, gap: 1},
			counts: `[{"status":"open","terminal":false,"abandoned":false,"count":1},
				{"status":"done","terminal":true,"abandoned":false,"count":1}]`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newPlanFixture(t)
			tc.build(t, f)
			out := f.result(t)
			done, total := f.progressDoor(t)
			progress := out["progress"].(map[string]any)
			if !reflect.DeepEqual(progress, map[string]any{"done": done, "total": total}) || total != tc.want.total || done != tc.want.done {
				t.Fatalf("progress %v, door %v/%v, want %v/%v", progress, done, total, tc.want.done, tc.want.total)
			}
			if want := mustJSONValue(t, tc.counts); !reflect.DeepEqual(out["counts"], want) {
				t.Fatalf("counts %v, want %v", out["counts"], want)
			}
			var sum, closed, all float64
			for _, c := range planRows(out["counts"]) {
				n := c["count"].(float64)
				all += n
				if c["abandoned"] == true {
					continue
				}
				sum += n
				if c["terminal"] == true {
					closed += n
				}
			}
			if sum != total-tc.want.gap || closed != done || int(all) != len(planRows(out["children"])) {
				t.Fatalf("counts add up to %v/%v over %v children, progress %v/%v", closed, sum, all, done, total)
			}
		})
	}
}

// stagedChildren adds three children whose collection closes on "stage", so
// status alone does not say which of them are closed.
func (f *planFixture) stagedChildren(t *testing.T) {
	t.Helper()
	col, err := f.st.CreateCollection(f.ws.ID, models.CollectionCreate{
		Name: "Features", Slug: "features", Prefix: "FEAT", Settings: `{"board_group_by":"stage"}`,
		Schema: `{"fields":[{"key":"status","type":"select","options":["open"]},{"key":"stage","type":"select","options":["building","shipped","dropped"],"terminal_options":["shipped","dropped"],"abandoned_options":["dropped"]}]}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, stage := range []string{"dropped", "shipped", "building"} {
		f.under(t, f.add(t, col, stage, fmt.Sprintf(`{"status":"open","stage":%q}`, stage)))
	}
}

func TestPlanProgress_EmptyPlan(t *testing.T) {
	f := newPlanFixture(t)
	completed := `{"status":"completed"}`
	if _, err := f.st.UpdateItem(f.plan.ID, models.ItemUpdate{Fields: &completed}); err != nil {
		t.Fatal(err)
	}
	want := mustJSONValue(t, fmt.Sprintf(`{"workspace":%q,"plan":{"ref":%q,"title":"Offline sync","status":"completed","terminal":true,"archived":false},
		"progress":{"done":0,"total":0},"counts":[],"children":[],"references":[],"has_cycle":false,"truncated":false}`, f.ws.Slug, f.plan.Ref))
	if got := f.result(t); !reflect.DeepEqual(any(got), want) {
		t.Fatalf("empty plan: %v, want %v", got, want)
	}
}

// Any item can be asked for: which collection holds plans is the workspace's
// own choice.
func TestPlanProgress_RefThatIsNotAPlan(t *testing.T) {
	f := newPlanFixture(t)
	task := f.add(t, f.col, "Just a task", `{"status":"open"}`)
	out := boardJSON(t, f.show(t, context.Background(), map[string]any{"ref": task.Ref}))
	if plan := out["plan"].(map[string]any); plan["ref"] != task.Ref || len(out["children"].([]any)) != 0 {
		t.Fatalf("task without children: %v", out)
	}
	sub := f.add(t, f.col, "Subtask", `{"status":"open"}`)
	if _, err := f.st.SetParentLink(f.ws.ID, sub.ID, task.ID, "test"); err != nil {
		t.Fatal(err)
	}
	childRow(t, boardJSON(t, f.show(t, context.Background(), map[string]any{"ref": task.Ref})), sub)
}

func TestPlanProgress_RequiredArguments(t *testing.T) {
	f := newPlanFixture(t)
	cases := map[string]struct {
		extra map[string]any
		code  ErrorCode
	}{
		"no ref":         {map[string]any{"ref": nil}, ErrValidationFailed},
		"empty ref":      {map[string]any{"ref": ""}, ErrValidationFailed},
		"blank ref":      {map[string]any{"ref": "  "}, ErrValidationFailed},
		"ref not string": {map[string]any{"ref": float64(7)}, ErrValidationFailed},
		"no workspace":   {map[string]any{"workspace": nil}, ErrNoWorkspace},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f.doors.calls = nil
			res := f.show(t, context.Background(), tc.extra)
			if !res.IsError || !containsToolText(res, string(tc.code)) {
				t.Fatalf("result: %+v, want %s", res, tc.code)
			}
			if len(f.doors.calls) != 0 {
				t.Fatalf("refused call still read %v", f.doors.calls)
			}
		})
	}
}

func TestPlanProgress_CutsAt300(t *testing.T) {
	f := newPlanFixture(t)
	items := make([]*models.Item, 300, 302)
	for i := range items {
		status := "open"
		if i == 5 {
			status = "done"
		}
		items[i] = f.child(t, f.col, fmt.Sprintf("Task %d", i), status)
	}
	closed := items[5]
	listed := func(out map[string]any) []string {
		ids := []string{}
		for _, row := range planRows(out["children"]) {
			ids = append(ids, row["id"].(string))
		}
		return ids
	}
	// Nothing is cut: every child, closed ones too, in the plan's own order.
	all := []string{}
	for _, it := range items {
		all = append(all, it.ID)
	}
	if out := f.result(t); !slices.Equal(listed(out), all) || out["truncated"] != false {
		t.Fatalf("300 children: %d, truncated %v", len(listed(out)), out["truncated"])
	}
	// Open work comes before closed work, so an open task past 300 stays and
	// the closed one is cut, though it is earlier in the plan.
	items = append(items, f.child(t, f.col, "Task 300", "open"))
	out := f.result(t)
	if ids := listed(out); len(ids) != 300 || out["truncated"] != true || ids[299] != items[300].ID || slices.Contains(ids, closed.ID) {
		t.Fatalf("301 children: %d, truncated %v, closed task listed %v", len(ids), out["truncated"], slices.Contains(ids, closed.ID))
	}
	// With more than 300 open tasks the last open one is cut too.
	items = append(items, f.child(t, f.col, "Task 301", "open"))
	f.blocks(t, items[301], items[0])
	res := f.show(t, context.Background(), nil)
	out = boardJSON(t, res)
	if ids := listed(out); len(ids) != 300 || out["truncated"] != true || slices.Contains(ids, items[301].ID) {
		t.Fatalf("302 children: %d, truncated %v", len(ids), out["truncated"])
	}
	// The cut child is no longer in the list, so its link moves no wave.
	row := childRow(t, out, items[0])
	if b := planRows(row["blockers"]); row["wave"] != float64(1) || len(b) != 1 || b[0]["in_plan"] != false {
		t.Fatalf("blocked by the cut child: %v", row)
	}
	if out["progress"].(map[string]any)["total"] != float64(302) {
		t.Fatalf("progress: %v", out["progress"])
	}
	text := textOf(res)
	if !strings.Contains(text, "Only 300 children are listed, open work first.") {
		t.Fatalf("text does not say the list was cut: %.200s", text)
	}
	// The cut blocker has no row either. The text must not place it outside the plan.
	if want := fmt.Sprintf("(blocked by %s (not in the 300 listed: open, Task 301))", items[301].Ref); !strings.Contains(text, want) || strings.Contains(text, "outside") {
		t.Fatalf("cut blocker in text, want %q and no \"outside\": %.300s", want, text)
	}
}

// Each of these callers may see the plan and its visible child, and neither the
// hidden child nor the hidden blocker.
func TestPlanProgress_LimitedCallersSeeNothingHidden(t *testing.T) {
	guest := func(t *testing.T, f *planFixture, grant func(userID string) error) {
		t.Helper()
		u, err := f.st.CreateUser(models.UserCreate{Email: "guest@example.com", Name: "Guest", Password: "irrelevant"})
		if err != nil {
			t.Fatal(err)
		}
		if err := grant(u.ID); err != nil {
			t.Fatal(err)
		}
		f.user = u
		f.d.UserResolver = fixedUserResolver(u)
	}
	for name, limit := range map[string]func(t *testing.T, f *planFixture, visible *models.Item){
		"restricted member": func(t *testing.T, f *planFixture, _ *models.Item) { f.limitTo(t, f.plans, f.col) },
		"guest with item grants": func(t *testing.T, f *planFixture, visible *models.Item) {
			owner := f.user.ID
			guest(t, f, func(userID string) error {
				for _, it := range []*models.Item{f.plan, visible} {
					if _, err := f.st.CreateItemGrant(f.ws.ID, it.ID, userID, "view", owner); err != nil {
						return err
					}
				}
				return nil
			})
		},
		"guest with collection grants": func(t *testing.T, f *planFixture, _ *models.Item) {
			owner := f.user.ID
			guest(t, f, func(userID string) error {
				for _, col := range []*models.Collection{f.plans, f.col} {
					if _, err := f.st.CreateCollectionGrant(f.ws.ID, col.ID, userID, "view", owner); err != nil {
						return err
					}
				}
				return nil
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newPlanFixture(t)
			hiddenChild := f.child(t, f.other, "Hidden child", "open")
			hiddenBlocker := f.add(t, f.other, "Hidden blocker", `{"status":"open"}`)
			visible := f.child(t, f.col, "Visible", "open")
			f.blocks(t, hiddenChild, visible)
			f.blocks(t, hiddenBlocker, visible)
			if full, _ := json.Marshal(f.show(t, context.Background(), nil)); !strings.Contains(string(full), hiddenBlocker.Ref) {
				t.Fatalf("a full member must see the blocker: %s", full)
			}
			limit(t, f, visible)
			res := f.show(t, context.Background(), nil)
			out := boardJSON(t, res)
			raw, _ := json.Marshal(res)
			for _, it := range []*models.Item{hiddenChild, hiddenBlocker} {
				if strings.Contains(string(raw), it.Ref) || strings.Contains(string(raw), it.Title) || strings.Contains(string(raw), it.ID) {
					t.Fatalf("%s leaks: %s", it.Title, raw)
				}
			}
			if row := childRow(t, out, visible); row["wave"] != float64(1) || len(row["blockers"].([]any)) != 0 {
				t.Fatalf("visible child: %v", row)
			}
			done, total := f.progressDoor(t)
			if total != 1 || !reflect.DeepEqual(out["progress"], any(map[string]any{"done": done, "total": total})) {
				t.Fatalf("progress %v, door %v/%v", out["progress"], done, total)
			}
		})
	}
}

func TestPlanProgress_HiddenAndMissingPlanAnswerAlike(t *testing.T) {
	f := newPlanFixture(t)
	f.limitTo(t, f.col)
	hidden := f.show(t, context.Background(), nil)
	missing := f.show(t, context.Background(), map[string]any{"ref": "PLAN-999"})
	if !hidden.IsError || !missing.IsError {
		t.Fatalf("hidden %+v, missing %+v", hidden, missing)
	}
	code := func(res *CallToolResult) any {
		t.Helper()
		raw, _ := json.Marshal(res.StructuredContent)
		var env struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(raw, &env); err != nil || env.Error.Code == "" {
			t.Fatalf("no error code in %s", raw)
		}
		return env.Error.Code
	}
	if a, b := code(hidden), code(missing); a != "item_not_found" || b != "item_not_found" {
		t.Fatalf("hidden plan answers %v, missing plan %v; want item_not_found for both", a, b)
	}
	if containsToolText(hidden, f.plan.Title) {
		t.Fatalf("hidden plan's title leaks: %+v", hidden)
	}
}

func TestPlanProgress_TokenLimits(t *testing.T) {
	f := newPlanFixture(t)
	f.child(t, f.col, "Task", "open")
	refused := f.show(t, padserver.WithTokenAllowedWorkspaces(context.Background(), []string{"elsewhere"}), nil)
	if !refused.IsError || containsToolText(refused, f.plan.Title) {
		t.Fatalf("token for another workspace: %+v", refused)
	}
	if CallNeedsWriteScope("pad_plan_progress", "show") {
		t.Fatal("show asks for write scope")
	}
	boardJSON(t, f.show(t, padserver.WithTokenScopes(context.Background(), `["pad:read"]`), nil))
}

// The guard in dispatch_http_allowlist_guard_test.go sees only the first
// request, because its stand-in answer does not decode as an item. This pins
// all five.
func TestPlanProgress_ReadsFiveDoorsInOrder(t *testing.T) {
	f := newPlanFixture(t)
	f.child(t, f.col, "Task", "open")
	f.doors.calls = nil
	asked := strings.ToLower(f.plan.Ref)
	boardJSON(t, f.show(t, context.Background(), map[string]any{"ref": asked}))
	base := "GET /api/v1/workspaces/" + f.ws.Slug
	want := []string{
		base + "/items/" + asked,
		// From here on the plan's ID: its ref changes if it moves to another
		// collection between two reads.
		base + "/items/" + f.plan.ID + "/progress",
		base + "/graph?include_terminal=true&blocking_children_of=" + f.plan.ID,
		base + "/items/" + f.plan.ID + "/children?summary=true&limit=1000",
		base + "/collections",
	}
	if !reflect.DeepEqual(f.doors.calls, want) {
		t.Fatalf("requests:\n%s\nwant:\n%s", strings.Join(f.doors.calls, "\n"), strings.Join(want, "\n"))
	}
	for _, call := range f.doors.calls {
		if !pathIsWorkspaceScoped(strings.TrimPrefix(call, "GET ")) {
			t.Errorf("%s runs outside the workspace middleware", call)
		}
	}
}

// A failed door's own error comes back, and no half-built plan.
func TestPlanProgress_DoorErrorsPassThrough(t *testing.T) {
	f := newPlanFixture(t)
	for i, suffix := range []string{"/items/" + f.plan.Ref, "/progress", "/graph", "/children", "/collections"} {
		t.Run(strings.TrimPrefix(suffix, "/"), func(t *testing.T) {
			f.doors.calls = nil
			f.doors.rewrite = func(path string, status int, body []byte) (int, []byte) {
				if strings.HasSuffix(path, suffix) {
					return http.StatusForbidden, []byte(`{"error":{"code":"forbidden","message":"door says no"}}`)
				}
				return status, body
			}
			res := f.show(t, context.Background(), nil)
			if !res.IsError || !containsToolText(res, "door says no") {
				t.Fatalf("result: %+v", res)
			}
			if len(f.doors.calls) != i+1 {
				t.Fatalf("read on after the error: %v", f.doors.calls)
			}
		})
	}
}

// The graph and the children are separate reads. When a task changes between
// them, a blocker that is also a child shows the child's own state.
func TestPlanProgress_BlockerUsesChildState(t *testing.T) {
	f := newPlanFixture(t)
	first, second := f.child(t, f.col, "First", "done"), f.child(t, f.col, "Second", "open")
	f.blocks(t, first, second)
	f.doors.rewrite = func(path string, status int, body []byte) (int, []byte) {
		if strings.HasSuffix(path, "/graph") {
			body = []byte(strings.Replace(string(body), `"status":"done","is_terminal":true`, `"status":"open","is_terminal":false`, 1))
			if !strings.Contains(string(body), `"title":"First"`) || strings.Contains(string(body), `"status":"done"`) {
				t.Errorf("the stale graph was not set up: %s", body)
			}
		}
		return status, body
	}
	b := planRows(childRow(t, f.result(t), second)["blockers"])
	if len(b) != 1 || b[0]["status"] != "done" || b[0]["terminal"] != true {
		t.Fatalf("blockers: %v", b)
	}
}

// A collection created between the reads is missing from the last one. Its
// items count as work and close on the default statuses, as in /progress.
func TestPlanProgress_UnknownCollectionFallsBack(t *testing.T) {
	f := newPlanFixture(t)
	open, done, cancelled := f.child(t, f.other, "Open", "open"), f.child(t, f.other, "Done", "done"), f.child(t, f.other, "Cancelled", "cancelled")
	f.doors.rewrite = func(path string, status int, body []byte) (int, []byte) {
		if strings.HasSuffix(path, "/collections") {
			return status, []byte(`[]`)
		}
		return status, body
	}
	out := f.result(t)
	for it, want := range map[*models.Item][2]bool{open: {false, false}, done: {true, false}, cancelled: {true, true}} {
		if row := childRow(t, out, it); row["terminal"] != want[0] || row["abandoned"] != want[1] {
			t.Errorf("%s: %v, want terminal, abandoned = %v", it.Title, row, want)
		}
	}
}

func TestPlanProgress_StdioRefuses(t *testing.T) {
	res, err := (&ExecDispatcher{}).Dispatch(context.Background(), []string{"plan-progress", "show"}, nil)
	if err != nil || !res.IsError || !containsToolText(res, "pad_plan_progress requires the remote HTTP MCP transport") {
		t.Fatalf("stdio must refuse plan-progress show: %v %v", res, err)
	}
}

func TestPlanProgress_Registration(t *testing.T) {
	const uri = "ui://pad/plan-progress"
	for _, enabled := range []bool{true, false} {
		t.Run(fmt.Sprintf("apps=%v", enabled), func(t *testing.T) {
			srv := appsTestServer(t, enabled)
			var tool, resource map[string]any
			for _, v := range appsWireResult(t, srv, "tools/list", nil)["tools"].([]any) {
				if m := v.(map[string]any); m["name"] == "pad_plan_progress" {
					tool = m
				}
			}
			for _, v := range appsWireResult(t, srv, "resources/list", nil)["resources"].([]any) {
				if m := v.(map[string]any); m["uri"] == uri {
					resource = m
				}
			}
			if (tool != nil) != enabled || (resource != nil) != enabled {
				t.Fatalf("tool %v, resource %v, want registered=%v", tool, resource, enabled)
			}
			if !enabled {
				return
			}
			if want := mustJSONValue(t, `{"ui":{"resourceUri":"ui://pad/plan-progress"},"ui/resourceUri":"ui://pad/plan-progress"}`); !reflect.DeepEqual(tool["_meta"], want) {
				t.Fatalf("tool meta: %v", tool["_meta"])
			}
			if want := mustJSONValue(t, `{"title":"Pad plan progress","readOnlyHint":true,"destructiveHint":false,"idempotentHint":true,"openWorldHint":false}`); !reflect.DeepEqual(tool["annotations"], want) {
				t.Fatalf("annotations: %v", tool["annotations"])
			}
			props := []string{}
			for k := range tool["inputSchema"].(map[string]any)["properties"].(map[string]any) {
				props = append(props, k)
			}
			sort.Strings(props)
			if !reflect.DeepEqual(props, []string{"action", "ref", "workspace"}) {
				t.Fatalf("parameters: %v", props)
			}
			if resource["name"] != "Pad plan progress" || resource["mimeType"] != "text/html;profile=mcp-app" {
				t.Fatalf("resource: %v", resource)
			}
			c := appsWireResult(t, srv, "resources/read", map[string]any{"uri": uri})["contents"].([]any)[0].(map[string]any)
			if want := mustJSONValue(t, `{"ui":{"preferredDisplayMode":"fullscreen"}}`); c["uri"] != uri || c["mimeType"] != "text/html;profile=mcp-app" || !reflect.DeepEqual(c["_meta"], want) {
				t.Fatalf("contents: %v", c)
			}
		})
	}
}

// Each view gets its own file.
func TestPlanProgress_ResourceServesItsHTML(t *testing.T) {
	srv := server.NewMCPServer("test", "1", server.WithResourceCapabilities(false, false))
	RegisterAppResources(srv, AppUI{ItemCardHTML: []byte("card"), BoardHTML: []byte("board"), PlanProgressHTML: []byte("plan progress")})
	for uri, want := range map[string]string{ItemCardURI: "card", BoardURI: "board", PlanProgressURI: "plan progress"} {
		c := appsWireResult(t, srv, "resources/read", map[string]any{"uri": uri})["contents"].([]any)[0].(map[string]any)
		if c["text"] != want {
			t.Errorf("%s serves %q, want %q", uri, c["text"], want)
		}
	}
}

func (f *planFixture) text(t *testing.T) string {
	t.Helper()
	res := f.show(t, context.Background(), nil)
	if res.IsError {
		t.Fatalf("show failed: %+v", res)
	}
	return textOf(res)
}

func TestPlanProgress_Text(t *testing.T) {
	f := newPlanFixture(t)
	schema, queue, retry, cache, doc := f.sampleProject(t)
	want := strings.Join([]string{
		f.plan.Ref + " (" + f.ws.Slug + "): Offline sync",
		"Plan status: active. 1/3 done.",
		"By status: open 2, done 1, cancelled 1 (not counted).",
		"Wave 1:",
		"  " + schema.Ref + " [done] Schema",
		"  " + cache.Ref + " [cancelled] Old cache",
		"Wave 2:",
		// Schema is done, so it no longer holds this task up.
		"  " + queue.Ref + " [open] Write queue, Ada Lovelace",
		"Wave 3:",
		"  " + retry.Ref + " [open] Retry logic (blocked by " + queue.Ref + ")",
		"References (1):",
		"  " + doc.Ref + " [draft] Sync protocol",
	}, "\n")
	if got := f.text(t); got != want {
		t.Fatalf("text:\n%s\nwant:\n%s", got, want)
	}
}

func TestPlanProgress_TextCycleAndNoStatus(t *testing.T) {
	f := newPlanFixture(t)
	none := `{}`
	if _, err := f.st.UpdateItem(f.plan.ID, models.ItemUpdate{Fields: &none}); err != nil {
		t.Fatal(err)
	}
	a := f.add(t, f.col, "A", `{}`)
	f.under(t, a)
	b := f.child(t, f.col, "B", "open")
	f.blocks(t, a, b)
	f.blocks(t, b, a)
	want := strings.Join([]string{
		f.plan.Ref + " (" + f.ws.Slug + "): Offline sync",
		"Plan status: no status. 0/2 done.",
		"By status: open 1, no status 1.",
		"Some tasks block each other in a cycle. The last wave holds them and the tasks behind them.",
		"Wave 1:",
		"  " + a.Ref + " [no status] A (blocked by " + b.Ref + ")",
		"  " + b.Ref + " [open] B (blocked by " + a.Ref + ")",
	}, "\n")
	if got := f.text(t); got != want {
		t.Fatalf("text:\n%s\nwant:\n%s", got, want)
	}
}

func TestPlanProgress_TextNoWork(t *testing.T) {
	f := newPlanFixture(t)
	head := f.plan.Ref + " (" + f.ws.Slug + "): Offline sync\nPlan status: active. No work to count."
	if got := f.text(t); got != head {
		t.Fatalf("empty plan:\n%s\nwant:\n%s", got, head)
	}
	gone := f.child(t, f.col, "Gone", "cancelled")
	want := head + "\nBy status: cancelled 1 (not counted).\nWave 1:\n  " + gone.Ref + " [cancelled] Gone"
	if got := f.text(t); got != want {
		t.Fatalf("cancelled only:\n%s\nwant:\n%s", got, want)
	}
}

// A cancelled blocker holds nothing up. One outside the plan does.
func TestPlanProgress_TextOpenBlockersOnly(t *testing.T) {
	f := newPlanFixture(t)
	cancelled := f.child(t, f.col, "Cancelled", "cancelled")
	free, held := f.child(t, f.col, "Free", "open"), f.child(t, f.col, "Held", "open")
	outside := f.add(t, f.other, "Outside", `{"status":"open"}`)
	f.blocks(t, cancelled, free)
	f.blocks(t, cancelled, held)
	f.blocks(t, outside, held)
	// A closed task waits for nothing, though its blocker is still open.
	done, dropped := f.child(t, f.col, "Shipped", "done"), f.child(t, f.col, "Dropped", "cancelled")
	f.blocks(t, outside, done)
	f.blocks(t, outside, dropped)
	got := f.text(t) + "\n"
	for _, want := range []string{"  " + done.Ref + " [done] Shipped\n", "  " + dropped.Ref + " [cancelled] Dropped\n", "  " + free.Ref + " [open] Free\n", "  " + held.Ref + " [open] Held (blocked by " + outside.Ref + " (outside this plan: open, Outside))"} {
		if !strings.Contains(got, want) {
			t.Fatalf("text:\n%s\nwant a line %q", got, want)
		}
	}
}

// Two counts can share a status when the collection closes on another field.
func TestPlanProgress_TextMarksClosedTwin(t *testing.T) {
	f := newPlanFixture(t)
	f.stagedChildren(t)
	want := "By status: open 1, open (closed) 1, open (closed) 1 (not counted)."
	if got := f.text(t); !strings.Contains(got, want) {
		t.Fatalf("text:\n%s\nwant %q", got, want)
	}
}

// statusColumns lists the counts as "status" or "status!" (terminal), in the
// order the tool returns them.
func statusColumns(out map[string]any) []string {
	got := []string{}
	for _, c := range planRows(out["counts"]) {
		label := c["status"].(string)
		if c["terminal"] == true {
			label += "!"
		}
		got = append(got, label)
	}
	return got
}

func (f *planFixture) flow(t *testing.T, name, prefix, options string) *models.Collection {
	t.Helper()
	col, err := f.st.CreateCollection(f.ws.ID, models.CollectionCreate{
		Name: name, Slug: strings.ToLower(name), Prefix: prefix,
		Schema: fmt.Sprintf(`{"fields":[{"key":"status","type":"select","options":%s,"terminal_options":["shipped"]}]}`, options),
	})
	if err != nil {
		t.Fatal(err)
	}
	return col
}

func (f *planFixture) wantColumns(t *testing.T, want ...string) {
	t.Helper()
	if got := statusColumns(f.result(t)); !slices.Equal(got, want) {
		t.Fatalf("counts in order %q, want %q", got, want)
	}
}

// The view draws the bar and legend in this order, so a status must keep its
// place as tasks change status: the schema's order, never that of the first task.
func TestPlanProgress_OpenCountsInSchemaOrder(t *testing.T) {
	f := newPlanFixture(t)
	col := f.flow(t, "Flow", "FLOW", `["triage","ready","in-progress","review","shipped"]`)
	// Neither the schema's order nor the alphabet's.
	for _, status := range []string{"review", "shipped", "in-progress", "triage", "ready"} {
		f.child(t, col, status, status)
	}
	f.wantColumns(t, "triage", "ready", "in-progress", "review", "shipped!")
}

// Two collections: their status lists follow each other in the order
// /collections returns them, and a name keeps its first place. A collection
// counts as soon as it has a task in the plan, whatever that task's status.
func TestPlanProgress_OpenCountsAcrossCollections(t *testing.T) {
	f := newPlanFixture(t)
	// Has no task in the plan, so its order does not count. It is listed before
	// the other two (made first, and first by name), so counting it would show.
	f.flow(t, "Aside", "NONE", `["draft","building","ready","shipped"]`)
	first := f.flow(t, "First", "ONE", `["ready","building","shipped"]`)
	second := f.flow(t, "Second", "TWO", `["draft","building","ready","shipped"]`)
	f.child(t, second, "Draft", "draft")
	f.child(t, second, "Building", "building")
	only := f.child(t, first, "Only", "shipped")
	f.wantColumns(t, "building", "draft", "shipped!")

	fields := `{"status":"ready"}`
	if _, err := f.st.UpdateItem(only.ID, models.ItemUpdate{Fields: &fields}); err != nil {
		t.Fatal(err)
	}
	f.wantColumns(t, "ready", "building", "draft")
}

// Delivered and abandoned entries follow the schema's order too, each in its
// own group, so their legend places hold as tasks move.
func TestPlanProgress_ClosedCountsInSchemaOrder(t *testing.T) {
	f := newPlanFixture(t)
	col, err := f.st.CreateCollection(f.ws.ID, models.CollectionCreate{
		Name: "Flow", Slug: "flow", Prefix: "FLOW",
		Schema: `{"fields":[{"key":"status","type":"select","options":["open","verified","released","dropped","cancelled"],"terminal_options":["verified","released","dropped","cancelled"],"abandoned_options":["dropped","cancelled"]}]}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Each group first appears in the reverse of the schema's order.
	for _, status := range []string{"cancelled", "released", "open", "dropped", "verified"} {
		f.child(t, col, status, status)
	}
	f.wantColumns(t, "open", "verified!", "released!", "dropped!", "cancelled!")
}

func TestPlanProgress_UnlistedStatusesAfterListedByName(t *testing.T) {
	f := newPlanFixture(t)
	col := f.flow(t, "Flow", "FLOW", `["triage","ready","shipped"]`)
	for _, status := range []string{"zebra", "ready", "apple", "triage"} {
		f.child(t, col, status, status)
	}
	f.wantColumns(t, "triage", "ready", "apple", "zebra")
}

func TestPlanProgress_ReferenceChildren(t *testing.T) {
	f := newPlanFixture(t)
	docs := f.docs(t)
	task := f.child(t, f.col, "Task", "open")
	before := f.result(t)
	draft, published := f.child(t, docs, "Draft", "draft"), f.child(t, docs, "Published", "published")
	f.blocks(t, draft, task)

	out := f.result(t)
	want := mustJSONValue(t, fmt.Sprintf(`[{"id":%q,"ref":%q,"title":"Draft","status":"draft"},{"id":%q,"ref":%q,"title":"Published","status":"published"}]`,
		draft.ID, draft.Ref, published.ID, published.Ref))
	if !reflect.DeepEqual(out["references"], want) {
		t.Fatalf("references %v, want %v", out["references"], want)
	}
	if !reflect.DeepEqual(out["counts"], before["counts"]) || !reflect.DeepEqual(out["progress"], before["progress"]) {
		t.Fatalf("references moved the numbers: %v %v, were %v %v", out["counts"], out["progress"], before["counts"], before["progress"])
	}
	if n := len(planRows(out["children"])); n != 1 {
		t.Fatalf("children: %d, want 1", n)
	}
	row := childRow(t, out, task)
	if b := planRows(row["blockers"]); row["wave"] != float64(1) || len(b) != 1 || b[0]["ref"] != draft.Ref || b[0]["in_plan"] != true {
		t.Fatalf("task blocked by a reference: %v", row)
	}

	work := true
	if _, err := f.st.UpdateCollection(docs.ID, models.CollectionUpdate{TracksWork: &work}); err != nil {
		t.Fatal(err)
	}
	out = f.result(t)
	if len(out["references"].([]any)) != 0 || planWaveOf(t, out, draft) != 1 || planWaveOf(t, out, task) != 2 {
		t.Fatalf("tracks_work on: %v", out)
	}
	if out["progress"].(map[string]any)["total"] != float64(3) {
		t.Fatalf("tracks_work on, progress: %v", out["progress"])
	}
}

// A title may hold a line break. In the text it must not start a line of its
// own, where it could pass for another task.
func TestPlanProgress_TextKeepsTitlesOnOneLine(t *testing.T) {
	f := newPlanFixture(t)
	it := f.child(t, f.col, "Real\n  TASK-999 [done] Forged", "open")
	got := f.text(t)
	if want := "  " + it.Ref + " [open] Real TASK-999 [done] Forged"; !strings.HasSuffix(got, want) {
		t.Fatalf("text:\n%s\nwant it to end with %q", got, want)
	}
}
