package store

import (
	"fmt"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// Right after a large import the Postgres tables have no planner statistics.
// The batched child lookups must stay fast there. PopulateHasChildren is
// best-effort, so a query canceled by the statement timeout shows up as
// missing flags.
func TestBatchedChildLookups_WithoutTableStatistics(t *testing.T) {
	t.Parallel()
	s := pgOnly(t)
	// One connection, so the statement timeout below covers every query.
	s.db.SetMaxOpenConns(1)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(query, args...); err != nil {
			t.Fatalf("exec %q: %v", query, err)
		}
	}
	for _, table := range []string{"items", "item_links", "collections"} {
		exec("ALTER TABLE " + table + " SET (autovacuum_enabled = false)")
	}

	ws := createTestWorkspace(t, s, "No statistics")
	coll := createTestCollection(t, s, ws.ID, "Tasks")
	parent := createTestItem(t, s, ws.ID, coll.ID, "Parent", "")
	child := createTestItem(t, s, ws.ID, coll.ID, "Child", "")
	if _, err := s.CreateItemLink(ws.ID, models.ItemLinkCreate{TargetID: parent.ID, LinkType: "parent"}, child.ID); err != nil {
		t.Fatalf("link: %v", err)
	}

	const n = 1000
	// clone copies the child and its link count times, as prefix1..prefixN.
	// targetExpr is the SQL for the parent of copy g.
	clone := func(prefix string, base, count int, targetExpr string) {
		t.Helper()
		exec(`INSERT INTO items
			SELECT (jsonb_populate_record(i, jsonb_build_object(
				'id', $1::text||g, 'slug', $1::text||g, 'item_number', $2::int+g, 'seq', $2::int+g))).*
			FROM items i, generate_series(1, $3::int) g WHERE i.id = $4`, prefix, base, count, child.ID)
		exec(`INSERT INTO item_links
			SELECT (jsonb_populate_record(l, jsonb_build_object(
				'id', 'l'||$1::text||g, 'source_id', $1::text||g, 'target_id', `+targetExpr+`))).*
			FROM item_links l, generate_series(1, $2::int) g WHERE l.source_id = $3`, prefix, count, child.ID)
	}
	clone("c", 100000, n, "l.target_id")
	clone("g", 200000, n-1, "'c'||g") // every child but the last has one child

	exec("SET statement_timeout = '10s'")
	children := make([]models.Item, n)
	ids := make([]string, n)
	for i := range children {
		ids[i] = fmt.Sprintf("c%d", i+1)
		children[i].ID = ids[i]
	}
	s.PopulateHasChildren(children)

	flagged := 0
	for _, c := range children[:n-1] {
		if c.HasChildren {
			flagged++
		}
	}
	if flagged != n-1 {
		t.Errorf("%d of %d children with a child are flagged", flagged, n-1)
	}
	if children[n-1].HasChildren {
		t.Error("the last child has no children but is flagged")
	}

	byParent, err := s.GetChildItemsForParents(ids)
	if err != nil {
		t.Fatal(err)
	}
	if len(byParent) != n-1 {
		t.Errorf("children found for %d parents, want %d", len(byParent), n-1)
	}
}
