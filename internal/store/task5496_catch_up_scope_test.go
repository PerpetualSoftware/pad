package store

import (
	"reflect"
	"testing"
)

// TASK-5496: a scope that holds nothing renders a predicate that is false for
// every row, and only an unrestricted scope renders no filter.
func TestTASK5496_CatchUpScopeClause(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		scope CatchUpScope
		sql   string
		args  []any
	}{
		{"nil and none", CatchUpScope{}, "", nil},
		{"empty and none", CatchUpScope{CollectionIDs: []string{}}, " AND 1=0", nil},
		{"collections only", CatchUpScope{CollectionIDs: []string{"c1", "c2"}}, " AND i.collection_id IN (?,?)", []any{"c1", "c2"}},
		{"nil collections with items", CatchUpScope{ItemIDs: []string{"i1", "i2"}}, " AND i.id IN (?,?)", []any{"i1", "i2"}},
		{"empty collections with items", CatchUpScope{CollectionIDs: []string{}, ItemIDs: []string{"i1"}}, " AND i.id IN (?)", []any{"i1"}},
		{"both", CatchUpScope{CollectionIDs: []string{"c1"}, ItemIDs: []string{"i1"}}, " AND (i.collection_id IN (?) OR i.id IN (?))", []any{"c1", "i1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sql, args := tc.scope.clause("i")
			if sql != tc.sql || !reflect.DeepEqual(args, tc.args) {
				t.Errorf("clause = %q %v, want %q %v", sql, args, tc.sql, tc.args)
			}
		})
	}
}
