package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// TASK-5111: /search takes non_terminal=true, with the item list's meaning
// (BUG-2001): an item whose done field holds one of ITS collection's
// terminal values is left out, so one query works across collections whose
// status words differ. It ANDs with every other filter, on every query leg
// (ref, number, FTS, comment), and in the total and facets.

const (
	t5111LaunchesSchema = `{"fields":[{"key":"status","label":"Status","type":"select",
		"options":["planned","shipped","scrapped"],"terminal_options":["shipped","scrapped"],
		"abandoned_options":["scrapped"],"default":"planned"}]}`
	t5111NotesSchema = `{"fields":[{"key":"topic","label":"Topic","type":"text"}]}`
)

type t5111Env struct {
	srv       *Server
	wsA, wsB  string
	doneTask  models.Item
	openTask  models.Item
	commented models.Item // a done task matched only by a comment
}

func t5111Collection(t *testing.T, srv *Server, ws, name, schema string) {
	t.Helper()
	rr := doRequest(srv, "POST", "/api/v1/workspaces/"+ws+"/collections", map[string]any{"name": name, "schema": schema})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create collection %s: %d %s", name, rr.Code, rr.Body.String())
	}
}

func t5111Item(t *testing.T, srv *Server, ws, coll, title, fields string) models.Item {
	t.Helper()
	body := map[string]any{"title": title}
	if fields != "" {
		body["fields"] = fields
	}
	return createItem(t, srv, ws, coll, body)
}

func t5111Setup(t *testing.T) *t5111Env {
	t.Helper()
	srv := testServer(t)
	e := &t5111Env{srv: srv}
	e.wsA = createWSForTest(t, srv)
	rr := doRequest(srv, "POST", "/api/v1/workspaces", map[string]string{"name": "Second"})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create second workspace: %d %s", rr.Code, rr.Body.String())
	}
	var wsB models.Workspace
	parseJSON(t, rr, &wsB)
	e.wsB = wsB.Slug

	t5111Collection(t, srv, e.wsA, "Launches", t5111LaunchesSchema)
	t5111Collection(t, srv, e.wsA, "Notes", t5111NotesSchema)
	t5111Collection(t, srv, e.wsB, "Launches", t5111LaunchesSchema)

	e.openTask = t5111Item(t, srv, e.wsA, "tasks", "Kestrel open task", `{"status":"open"}`)
	e.doneTask = t5111Item(t, srv, e.wsA, "tasks", "Kestrel done task", `{"status":"done"}`)
	t5111Item(t, srv, e.wsA, "tasks", "Kestrel cancelled task", `{"status":"cancelled"}`)
	t5111Item(t, srv, e.wsA, "launches", "Kestrel planned launch", `{"status":"planned"}`)
	t5111Item(t, srv, e.wsA, "launches", "Kestrel shipped launch", `{"status":"shipped"}`)
	t5111Item(t, srv, e.wsA, "launches", "Kestrel scrapped launch", `{"status":"scrapped"}`)
	t5111Item(t, srv, e.wsA, "notes", "Kestrel note", `{"topic":"birds"}`)
	t5111Item(t, srv, e.wsB, "launches", "Kestrel B planned", `{"status":"planned"}`)
	t5111Item(t, srv, e.wsB, "launches", "Kestrel B shipped", `{"status":"shipped"}`)

	// Matched only by its comment: the title and body do not hold the word.
	e.commented = t5111Item(t, srv, e.wsA, "tasks", "Finished chore", `{"status":"done"}`)
	open := t5111Item(t, srv, e.wsA, "tasks", "Pending chore", `{"status":"in-progress"}`)
	for _, it := range []models.Item{e.commented, open} {
		if _, err := srv.store.CreateComment(it.WorkspaceID, it.ID, "", models.CommentCreate{Body: "ospreyfalcon remark"}); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

type t5111Answer struct {
	titles     []string
	total      int
	statuses   map[string]int
	workspaces map[string]int
}

func (e *t5111Env) search(t *testing.T, v url.Values) t5111Answer {
	t.Helper()
	rr := doRequest(e.srv, "GET", "/api/v1/search?"+v.Encode(), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("search %s: %d %s", v.Encode(), rr.Code, rr.Body.String())
	}
	var resp struct {
		Results []struct {
			Item struct {
				Title string `json:"title"`
			} `json:"item"`
		} `json:"results"`
		Total  int `json:"total"`
		Facets *struct {
			Statuses   map[string]int `json:"statuses"`
			Workspaces map[string]int `json:"workspaces"`
		} `json:"facets"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v: %s", err, rr.Body.String())
	}
	out := t5111Answer{titles: []string{}, total: resp.Total}
	for _, r := range resp.Results {
		out.titles = append(out.titles, r.Item.Title)
	}
	sort.Strings(out.titles)
	if resp.Facets != nil {
		out.statuses = resp.Facets.Statuses
		out.workspaces = resp.Facets.Workspaces
	}
	return out
}

func t5111Want(titles ...string) []string {
	out := append([]string{}, titles...)
	sort.Strings(out)
	return out
}

func t5111Same(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func t5111Check(t *testing.T, label string, got t5111Answer, want []string) {
	t.Helper()
	if !t5111Same(got.titles, want) {
		t.Errorf("%s: results %v, want %v", label, got.titles, want)
	}
	if got.total != len(want) {
		t.Errorf("%s: total %d, want %d", label, got.total, len(want))
	}
}

func TestTASK5111_SearchNonTerminal_Workspace(t *testing.T) {
	t.Parallel()
	e := t5111Setup(t)

	all := e.search(t, url.Values{"q": {"kestrel"}, "workspace": {e.wsA}})
	t5111Check(t, "premise without the filter", all, t5111Want(
		"Kestrel open task", "Kestrel done task", "Kestrel cancelled task",
		"Kestrel planned launch", "Kestrel shipped launch", "Kestrel scrapped launch", "Kestrel note"))

	got := e.search(t, url.Values{"q": {"kestrel"}, "workspace": {e.wsA}, "non_terminal": {"true"}})
	t5111Check(t, "non_terminal", got, t5111Want("Kestrel open task", "Kestrel planned launch", "Kestrel note"))
	for _, terminal := range []string{"done", "cancelled", "shipped", "scrapped"} {
		if got.statuses[terminal] != 0 {
			t.Errorf("status facet still counts %q: %v", terminal, got.statuses)
		}
	}
	if got.statuses["open"] != 1 || got.statuses["planned"] != 1 {
		t.Errorf("status facets: %v", got.statuses)
	}
}

func TestTASK5111_SearchNonTerminal_AndStatus(t *testing.T) {
	t.Parallel()
	e := t5111Setup(t)
	base := func(status string) url.Values {
		return url.Values{"q": {"kestrel"}, "workspace": {e.wsA}, "non_terminal": {"true"}, "status": {status}}
	}
	t5111Check(t, "terminal status AND non_terminal", e.search(t, base("done")), []string{})
	t5111Check(t, "custom terminal status AND non_terminal", e.search(t, base("shipped")), []string{})
	t5111Check(t, "open status AND non_terminal", e.search(t, base("open")), t5111Want("Kestrel open task"))
}

func TestTASK5111_SearchNonTerminal_CollectionFilter(t *testing.T) {
	t.Parallel()
	e := t5111Setup(t)
	got := e.search(t, url.Values{"q": {"kestrel"}, "workspace": {e.wsA}, "collection": {"launches"}, "non_terminal": {"true"}})
	t5111Check(t, "workspace + collection", got, t5111Want("Kestrel planned launch"))

	got = e.search(t, url.Values{"q": {"kestrel"}, "collection": {"launches"}, "non_terminal": {"true"}})
	t5111Check(t, "fan-out + collection", got, t5111Want("Kestrel planned launch", "Kestrel B planned"))
}

func TestTASK5111_SearchNonTerminal_FanOut(t *testing.T) {
	t.Parallel()
	e := t5111Setup(t)
	got := e.search(t, url.Values{"q": {"kestrel"}, "non_terminal": {"true"}})
	t5111Check(t, "fan-out", got, t5111Want("Kestrel open task", "Kestrel planned launch", "Kestrel note", "Kestrel B planned"))
	if got.workspaces[e.wsA] != 3 || got.workspaces[e.wsB] != 1 {
		t.Errorf("workspace facets: %v", got.workspaces)
	}
}

func TestTASK5111_SearchNonTerminal_DirectRefAndComment(t *testing.T) {
	t.Parallel()
	e := t5111Setup(t)
	// Premise: the ref finds the done task without the filter.
	if got := e.search(t, url.Values{"q": {e.doneTask.Ref}, "workspace": {e.wsA}}); !t5111Has(got.titles, "Kestrel done task") {
		t.Fatalf("premise: ref %s found %v", e.doneTask.Ref, got.titles)
	}
	got := e.search(t, url.Values{"q": {e.doneTask.Ref}, "workspace": {e.wsA}, "non_terminal": {"true"}})
	if t5111Has(got.titles, "Kestrel done task") || got.total != len(got.titles) {
		t.Errorf("done ref with non_terminal: %v total %d", got.titles, got.total)
	}
	got = e.search(t, url.Values{"q": {e.openTask.Ref}, "workspace": {e.wsA}, "non_terminal": {"true"}})
	if !t5111Has(got.titles, "Kestrel open task") {
		t.Errorf("open ref with non_terminal: %v", got.titles)
	}

	t5111Check(t, "comment premise", e.search(t, url.Values{"q": {"ospreyfalcon"}, "workspace": {e.wsA}}),
		t5111Want("Finished chore", "Pending chore"))
	t5111Check(t, "comment leg", e.search(t, url.Values{"q": {"ospreyfalcon"}, "workspace": {e.wsA}, "non_terminal": {"true"}}),
		t5111Want("Pending chore"))
}

func t5111Has(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func TestTASK5111_SearchNonTerminal_OnlyTrue(t *testing.T) {
	t.Parallel()
	e := t5111Setup(t)
	want := e.search(t, url.Values{"q": {"kestrel"}, "workspace": {e.wsA}})
	for _, v := range []string{"1", "TRUE", "yes", ""} {
		got := e.search(t, url.Values{"q": {"kestrel"}, "workspace": {e.wsA}, "non_terminal": {v}})
		t5111Check(t, "non_terminal="+v, got, want.titles)
	}
}

// The search answer equals the item list's non_terminal answer over the same
// workspace, including the collection with no status field.
func TestTASK5111_SearchNonTerminal_MatchesList(t *testing.T) {
	t.Parallel()
	e := t5111Setup(t)
	rr := doRequest(e.srv, "GET", "/api/v1/workspaces/"+e.wsA+"/items?non_terminal=true", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rr.Code, rr.Body.String())
	}
	var items []models.Item
	parseJSON(t, rr, &items)
	listed := []string{}
	for _, it := range items {
		if strings.Contains(strings.ToLower(it.Title), "kestrel") {
			listed = append(listed, it.Title)
		}
	}
	sort.Strings(listed)
	got := e.search(t, url.Values{"q": {"kestrel"}, "workspace": {e.wsA}, "non_terminal": {"true"}})
	if !t5111Same(got.titles, listed) {
		t.Errorf("search %v, list %v", got.titles, listed)
	}
	if len(listed) != 3 {
		t.Errorf("premise: list non_terminal gave %v", listed)
	}
}
