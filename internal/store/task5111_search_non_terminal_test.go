package store

import (
	"sort"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// TASK-5111: Search{NonTerminal: true} keeps only the items that are not in
// their own collection's terminal state (the item list's BUG-2001 rule),
// across workspaces whose collections use different terminal words. It ANDs
// with a field filter. Runs on Postgres too (CI's Go (PostgreSQL) job).
func TestTASK5111_SearchNonTerminal(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	wsA := createTestWorkspace(t, s, "NonTerminalSearchA")
	wsB := createTestWorkspace(t, s, "NonTerminalSearchB")

	tasks, err := s.CreateCollection(wsA.ID, models.CollectionCreate{
		Name:   "Chores",
		Schema: `{"fields":[{"key":"status","label":"Status","type":"select","options":["todo","done"],"terminal_options":["done"],"default":"todo"}]}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	launches, err := s.CreateCollection(wsB.ID, models.CollectionCreate{
		Name:   "Launches",
		Schema: `{"fields":[{"key":"status","label":"Status","type":"select","options":["planned","done","shipped"],"terminal_options":["shipped"],"default":"planned"}]}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	seed := []struct {
		ws, coll, title, fields string
	}{
		{wsA.ID, tasks.ID, "Harrier todo", `{"status":"todo"}`},
		{wsA.ID, tasks.ID, "Harrier done", `{"status":"done"}`},
		{wsB.ID, launches.ID, "Harrier planned", `{"status":"planned"}`},
		{wsB.ID, launches.ID, "Harrier shipped", `{"status":"shipped"}`},
		// "done" is not terminal in this collection, so it stays open here.
		{wsB.ID, launches.ID, "Harrier launch done", `{"status":"done"}`},
	}
	for _, sd := range seed {
		if _, err := s.CreateItem(sd.ws, sd.coll, models.ItemCreate{Title: sd.title, Fields: sd.fields}); err != nil {
			t.Fatalf("create %s: %v", sd.title, err)
		}
	}

	search := func(p SearchParams) ([]string, int) {
		t.Helper()
		p.Query = "harrier"
		p.WorkspaceIDs = []string{wsA.ID, wsB.ID}
		p.Unrestricted = true
		resp, err := s.Search(p)
		if err != nil {
			t.Fatalf("search: %v", err)
		}
		out := []string{}
		for _, r := range resp.Results {
			out = append(out, r.Item.Title)
		}
		sort.Strings(out)
		return out, resp.Total
	}
	same := func(got, want []string) bool {
		sort.Strings(want)
		if len(got) != len(want) {
			return false
		}
		for i := range got {
			if got[i] != want[i] {
				return false
			}
		}
		return true
	}

	if got, total := search(SearchParams{}); len(got) != 5 || total != 5 {
		t.Fatalf("premise: %v total %d", got, total)
	}
	want := []string{"Harrier todo", "Harrier planned", "Harrier launch done"}
	if got, total := search(SearchParams{NonTerminal: true}); !same(got, want) || total != len(want) {
		t.Errorf("non_terminal: %v total %d, want %v", got, total, want)
	}
	want = []string{"Harrier launch done"}
	if got, total := search(SearchParams{NonTerminal: true, FieldFilters: map[string]string{"status": "done"}}); !same(got, want) || total != 1 {
		t.Errorf("non_terminal + status=done: %v total %d, want %v", got, total, want)
	}
	if got, total := search(SearchParams{NonTerminal: true, FieldFilters: map[string]string{"status": "shipped"}}); len(got) != 0 || total != 0 {
		t.Errorf("non_terminal + status=shipped: %v total %d, want none", got, total)
	}
}
