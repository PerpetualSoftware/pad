package store

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func aliasCollection(t *testing.T, s *Store, ws, prefix string) *models.Collection {
	t.Helper()
	c, err := s.CreateCollection(ws, models.CollectionCreate{Name: prefix, Prefix: prefix})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func aliasRename(t *testing.T, s *Store, c *models.Collection, prefix string) {
	t.Helper()
	if _, err := s.UpdateCollection(c.ID, models.CollectionUpdate{Prefix: &prefix}); err != nil {
		t.Fatal(err)
	}
}

// Check the four identity doors independently, including the concrete wiki transaction.
func assertAliasDoors(t *testing.T, s *Store, ws, prefix string, number int, want string) {
	t.Helper()
	check := func(door string, got *models.Item, err error) {
		t.Helper()
		id := ""
		if got != nil {
			id = got.ID
		}
		if err != nil || id != want {
			t.Errorf("%s %s-%d: id=%q err=%v, want %q", door, prefix, number, id, err, want)
		}
	}
	got, err := s.GetItemByRef(ws, prefix, number)
	check("GetItemByRef", got, err)
	got, err = s.ResolveItem(ws, fmt.Sprintf("%s-%d", prefix, number))
	check("ResolveItem", got, err)
	got, err = s.itemByRefQ(s.db, ws, prefix, number)
	check("relation", got, err)
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	wiki := resolveRefTx(tx, s, ws, prefix, number, linkScope{})
	if wiki.String != want || wiki.Valid != (want != "") {
		t.Errorf("wiki %s-%d: %v, want %q", prefix, number, wiki, want)
	}
}

func TestItemRefAliasesPrefixChange(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Aliases")
	c := aliasCollection(t, s, ws.ID, "TASK")
	one := createTestItem(t, s, ws.ID, c.ID, "One", "")
	two := createTestItem(t, s, ws.ID, c.ID, "Two", "")
	if err := s.DeleteItem(two.ID); err != nil {
		t.Fatal(err)
	}
	aliasRename(t, s, c, "WORK")
	assertAliasDoors(t, s, ws.ID, "TASK", *one.ItemNumber, one.ID)
	assertAliasDoors(t, s, ws.ID, "TASK", *two.ItemNumber, "")
	// Include-deleted uses allowMoves=false, so old refs miss just as moved deleted refs do.
	got, err := s.ResolveItemIncludeDeleted(ws.ID, two.Ref)
	if err != nil || got != nil {
		t.Fatalf("old deleted ref: %v, %v", got, err)
	}
	got, err = s.ResolveItemIncludeDeleted(ws.ID, fmt.Sprintf("WORK-%d", *two.ItemNumber))
	if err != nil || got == nil || got.ID != two.ID {
		t.Fatalf("current deleted ref: %v, %v", got, err)
	}
	if n := s.countRows(t, `SELECT COUNT(*) FROM item_ref_aliases WHERE item_id = ? AND provenance = 'prefix_change'`, two.ID); n != 1 {
		t.Errorf("deleted item aliases=%d", n)
	}
	// Lowercase identifiers retain the current-ref-only policy.
	got, err = s.ResolveItem(ws.ID, strings.ToLower(one.Ref))
	if err != nil || got != nil {
		t.Errorf("lowercase old ref: %v, %v", got, err)
	}
}

func TestItemRefAliasesMoveThenRename(t *testing.T) {
	t.Parallel()
	for _, chain := range []bool{false, true} {
		t.Run(fmt.Sprintf("chain=%t", chain), func(t *testing.T) {
			s := testStore(t)
			ws := createTestWorkspace(t, s, "Moves")
			a := aliasCollection(t, s, ws.ID, "A")
			b := aliasCollection(t, s, ws.ID, "B")
			it := createTestItem(t, s, ws.ID, a.ID, "Moved", "")
			if _, err := s.MoveItem(it.ID, b.ID, `{}`); err != nil {
				t.Fatal(err)
			}
			if chain {
				c := aliasCollection(t, s, ws.ID, "C")
				if _, err := s.MoveItem(it.ID, c.ID, `{}`); err != nil {
					t.Fatal(err)
				}
				aliasRename(t, s, b, "Y")
			}
			aliasRename(t, s, a, "Z")
			assertAliasDoors(t, s, ws.ID, "A", *it.ItemNumber, it.ID)
			if chain {
				assertAliasDoors(t, s, ws.ID, "B", *it.ItemNumber, it.ID)
			}
		})
	}
}

func TestItemRefAliasesPrefixReuse(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Reuse")
	c := aliasCollection(t, s, ws.ID, "TASK")
	old := createTestItem(t, s, ws.ID, c.ID, "Original", "")
	aliasRename(t, s, c, "WORK")
	reused := aliasCollection(t, s, ws.ID, "TASK")
	fresh := createTestItem(t, s, ws.ID, reused.ID, "New", "")
	assertAliasDoors(t, s, ws.ID, "TASK", *old.ItemNumber, old.ID)
	assertAliasDoors(t, s, ws.ID, "TASK", *fresh.ItemNumber, fresh.ID)
}

func TestItemRefAliasesUnknownPrefix(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Unknown")
	c := aliasCollection(t, s, ws.ID, "CONVE")
	it := createTestItem(t, s, ws.ID, c.ID, "Known", "")
	before := s.countRows(t, `SELECT COUNT(*) FROM items`)
	assertAliasDoors(t, s, ws.ID, "IDENT", *it.ItemNumber, "")
	if got := s.countRows(t, `SELECT COUNT(*) FROM items`); got != before {
		t.Errorf("items changed: %d to %d", before, got)
	}
	if n := s.countRows(t, `SELECT COUNT(*) FROM item_ref_aliases`); n != 0 {
		t.Errorf("unknown ref wrote %d aliases", n)
	}
}

func TestItemRefAliasesConflictRollback(t *testing.T) {
	t.Parallel()
	for _, move := range []bool{false, true} {
		t.Run(fmt.Sprintf("move=%t", move), func(t *testing.T) {
			s := testStore(t)
			ws := createTestWorkspace(t, s, "Conflict")
			a := aliasCollection(t, s, ws.ID, "TASK")
			b := aliasCollection(t, s, ws.ID, "WORK")
			it := createTestItem(t, s, ws.ID, a.ID, "Victim", "")
			other := createTestItem(t, s, ws.ID, a.ID, "Owner", "")
			s.mustExec(t, `INSERT INTO item_ref_aliases (workspace_id, prefix, item_number, item_id, provenance, created_at) VALUES (?, ?, ?, ?, 'move', ?)`, ws.ID, a.Prefix, *it.ItemNumber, other.ID, now())
			before, err := s.GetItem(it.ID)
			if err != nil {
				t.Fatal(err)
			}
			if move {
				_, err = s.MoveItem(it.ID, b.ID, `{}`)
			} else {
				p := "NEW"
				_, err = s.UpdateCollection(a.ID, models.CollectionUpdate{Prefix: &p})
			}
			if err == nil {
				t.Fatal("conflicting alias must refuse mutation")
			}
			after, err := s.GetItem(it.ID)
			if err != nil {
				t.Fatal(err)
			}
			if after.CollectionID != before.CollectionID || after.Seq != before.Seq {
				t.Errorf("item changed on rollback")
			}
			col, err := s.GetCollection(a.ID)
			if err != nil {
				t.Fatal(err)
			}
			if col.Prefix != a.Prefix || !col.UpdatedAt.Equal(a.UpdatedAt) {
				t.Errorf("collection changed on rollback")
			}
			if n := s.countRows(t, `SELECT COUNT(*) FROM item_collection_moves`); n != 0 {
				t.Errorf("move log rows=%d", n)
			}
			if n := s.countRows(t, `SELECT COUNT(*) FROM item_ref_aliases`); n != 1 {
				t.Errorf("alias rows=%d", n)
			}
			if n := s.countRows(t, `SELECT COUNT(*) FROM item_ref_aliases WHERE item_id = ?`, other.ID); n != 1 {
				t.Errorf("alias ownership transferred")
			}
		})
	}
}

func TestItemRefAliasesWorkspaceIsolationAndCopy(t *testing.T) {
	t.Parallel()
	f := newCopyFixture(t)
	src := createTestItem(t, f.s, f.wsA.ID, f.colA.ID, "Source", "")
	dst := createTestItem(t, f.s, f.wsB.ID, f.colB.ID, "Destination", "")
	f.s.mustExec(t, `INSERT INTO item_ref_aliases (workspace_id, prefix, item_number, item_id, provenance, created_at) VALUES (?, 'OLD', ?, ?, 'move', ?)`, f.wsA.ID, *src.ItemNumber, src.ID, now())
	assertAliasDoors(t, f.s, f.wsA.ID, "OLD", *src.ItemNumber, src.ID)
	assertAliasDoors(t, f.s, f.wsB.ID, "OLD", *dst.ItemNumber, "")
	req := f.req()
	req.SourceItemID = src.ID
	copied := f.copy(t, req)
	assertAliasDoors(t, f.s, f.wsB.ID, f.colB.Prefix, *copied.Item.ItemNumber, copied.Item.ID)
	if n := f.s.countRows(t, `SELECT COUNT(*) FROM item_ref_aliases`); n != 1 {
		t.Errorf("copy wrote alias: count=%d", n)
	}
}

func TestItemRefAliasesBackfill(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Backfill")
	a := aliasCollection(t, s, ws.ID, "A")
	b := aliasCollection(t, s, ws.ID, "B")
	it := createTestItem(t, s, ws.ID, b.ID, "Previously moved", "")
	deleted := createTestItem(t, s, ws.ID, b.ID, "Deleted", "")
	if err := s.DeleteItem(deleted.ID); err != nil {
		t.Fatal(err)
	}
	for _, item := range []*models.Item{it, deleted} {
		// Duplicate move evidence must collapse, including soft-deleted items.
		for range 2 {
			s.mustExec(t, `INSERT INTO item_collection_moves (id, workspace_id, item_id, from_collection_id, to_collection_id, seq, created_at) VALUES (?, ?, ?, ?, ?, 1, ?)`, newID(), ws.ID, item.ID, a.ID, b.ID, now())
		}
		// A move back to the current prefix needs no self alias.
		s.mustExec(t, `INSERT INTO item_collection_moves (id, workspace_id, item_id, from_collection_id, to_collection_id, seq, created_at) VALUES (?, ?, ?, ?, ?, 1, ?)`, newID(), ws.ID, item.ID, b.ID, a.ID, now())
	}
	path := "migrations/201_item_ref_aliases.sql"
	if s.dialect.Driver() == DriverPostgres {
		path = "pgmigrations/157_item_ref_aliases.sql"
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Recreate the pre-migration state after seeding move rows directly.
	s.mustExec(t, `DROP TABLE item_ref_aliases`)
	s.mustExec(t, `UPDATE collections SET deleted_at = ? WHERE id = ?`, now(), a.ID)
	for range 2 {
		for _, stmt := range strings.Split(string(raw), ";") {
			if strings.TrimSpace(stmt) != "" {
				s.mustExec(t, stmt)
			}
		}
	}
	if n := s.countRows(t, `SELECT COUNT(*) FROM item_ref_aliases WHERE provenance = 'move_log_backfill'`); n != 2 {
		t.Errorf("backfilled aliases=%d, want 2", n)
	}
	s.mustExec(t, `UPDATE collections SET deleted_at = NULL WHERE id = ?`, a.ID)
	aliasRename(t, s, a, "Z")
	assertAliasDoors(t, s, ws.ID, "A", *it.ItemNumber, it.ID)
}

func TestItemRefAliasesCrossWorkspaceBacklink(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	target := createTestWorkspace(t, s, "Target")
	source := createTestWorkspace(t, s, "Source")
	a := aliasCollection(t, s, target.ID, "TASK")
	b := aliasCollection(t, s, source.ID, "NOTE")
	it := createTestItem(t, s, target.ID, a.ID, "Target", "")
	link := createTestItem(t, s, source.ID, b.ID, "Link", "")
	s.mustExec(t, `INSERT INTO item_wiki_links (source_item_id, target_kind, target_workspace_id, target_ref, position) VALUES (?, 'workspace_ref', ?, ?, 0)`, link.ID, target.ID, it.Ref)
	aliasRename(t, s, a, "WORK")
	got, err := s.queryCrossWorkspaceBacklinksForWorkspace(target.ID, fmt.Sprintf("WORK-%d", *it.ItemNumber), *source, true, nil, nil, 50)
	if err != nil || len(got) != 1 || got[0].SourceItemID != link.ID {
		t.Fatalf("backlinks=%v err=%v", got, err)
	}
}

func TestItemRefAliasesReservation(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Reservation")
	c := aliasCollection(t, s, ws.ID, "TASK")
	it := createTestItem(t, s, ws.ID, c.ID, "Owner", "")
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	// Current refs need no alias, even when the supplied prefix is lowercase.
	if err := s.insertItemRefAliasTx(tx, ws.ID, "task", *it.ItemNumber, it.ID, "move"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.insertItemRefAliasTx(tx, ws.ID, "old", *it.ItemNumber, it.ID, "move"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.insertItemRefAliasTx(tx, ws.ID, "OLD", *it.ItemNumber, newID(), "prefix_change"); err == nil {
		t.Fatal("different owner accepted")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if n := s.countRows(t, `SELECT COUNT(*) FROM item_ref_aliases`); n != 1 {
		t.Fatalf("alias rows=%d", n)
	}
	if n := s.countRows(t, `SELECT COUNT(*) FROM item_ref_aliases WHERE prefix = 'OLD' AND provenance = 'move'`); n != 1 {
		t.Fatal("alias not canonical or idempotent")
	}
	s.mustExec(t, `DELETE FROM items WHERE id = ?`, it.ID)
	if n := s.countRows(t, `SELECT COUNT(*) FROM item_ref_aliases WHERE item_id = ?`, it.ID); n != 1 {
		t.Fatal("hard delete lost reservation")
	}
	assertAliasDoors(t, s, ws.ID, "OLD", *it.ItemNumber, "")
}
