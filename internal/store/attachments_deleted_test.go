package store

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// Decode the proposed filter contract so the pre-implementation run can fail
// on behavior rather than failing to compile on the new fields.
func deletedFilters(t *testing.T, cutoff time.Time) AttachmentListFilters {
	t.Helper()
	b, err := json.Marshal(map[string]any{"Deleted": true, "DeletedSince": cutoff})
	if err != nil {
		t.Fatal(err)
	}
	var f AttachmentListFilters
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func deletedFixture(t *testing.T) (*Store, string, string, string) {
	t.Helper()
	s := testStore(t)
	ws, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "Deleted"})
	if err != nil {
		t.Fatal(err)
	}
	col, err := s.CreateCollection(ws.ID, models.CollectionCreate{Name: "Tasks", Schema: `{"fields":[]}`})
	if err != nil {
		t.Fatal(err)
	}
	item, err := s.CreateItem(ws.ID, col.ID, models.ItemCreate{Title: "Parent", Fields: `{}`})
	if err != nil {
		t.Fatal(err)
	}
	return s, ws.ID, col.ID, item.ID
}

func seedDeletedAttachment(t *testing.T, s *Store, ws string, item, parent *string, stamp time.Time) string {
	t.Helper()
	a := &models.Attachment{WorkspaceID: ws, ItemID: item, ParentID: parent, UploadedBy: "system", StorageKey: "fs:test", ContentHash: "test", MimeType: "text/plain", SizeBytes: 1, Filename: "same.txt"}
	if err := s.CreateAttachment(a); err != nil {
		t.Fatal(err)
	}
	if !stamp.IsZero() {
		if _, err := s.db.Exec(s.q(`UPDATE attachments SET deleted_at = ? WHERE id = ?`), stamp.UTC().Format(time.RFC3339), a.ID); err != nil {
			t.Fatal(err)
		}
	}
	return a.ID
}

func assertDeletedIDs(t *testing.T, s *Store, ws string, f AttachmentListFilters, want ...string) {
	t.Helper()
	rows, total, err := s.WorkspaceAttachments(ws, f)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, row := range rows {
		got = append(got, row.ID)
	}
	sort.Strings(got)
	sort.Strings(want)
	if total != len(want) || !reflect.DeepEqual(got, want) {
		t.Fatalf("ids=%v total=%d; want %v", got, total, want)
	}
}

func TestWorkspaceAttachments_DeletedMode_Window(t *testing.T) {
	t.Parallel()
	s, ws, _, item := deletedFixture(t)
	cutoff := time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("offset", 3600))
	live := seedDeletedAttachment(t, s, ws, &item, nil, time.Time{})
	inside := seedDeletedAttachment(t, s, ws, &item, nil, cutoff)
	seedDeletedAttachment(t, s, ws, &item, nil, cutoff.Add(-time.Second))
	seedDeletedAttachment(t, s, ws, &item, &inside, cutoff.Add(time.Second))
	assertDeletedIDs(t, s, ws, deletedFilters(t, cutoff), inside)
	assertDeletedIDs(t, s, ws, AttachmentListFilters{}, live)
}

func TestWorkspaceAttachments_DeletedMode_ExcludesForeignAndGoneParents(t *testing.T) {
	t.Parallel()
	s, ws, _, item := deletedFixture(t)
	other, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	col, err := s.CreateCollection(other.ID, models.CollectionCreate{Name: "Other", Schema: `{"fields":[]}`})
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := s.CreateItem(other.ID, col.ID, models.ItemCreate{Title: "Foreign", Fields: `{}`})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := s.db.Exec(s.q(`UPDATE items SET deleted_at = ? WHERE id = ?`), now.Format(time.RFC3339), item); err != nil {
		t.Fatal(err)
	}
	gone := "missing-item"
	seedDeletedAttachment(t, s, ws, &foreign.ID, nil, now)
	seedDeletedAttachment(t, s, ws, &gone, nil, now)
	orphan := seedDeletedAttachment(t, s, ws, nil, nil, now)
	archived := seedDeletedAttachment(t, s, ws, &item, nil, now)
	assertDeletedIDs(t, s, ws, deletedFilters(t, now.Add(-time.Hour)), orphan, archived)
}

func TestWorkspaceAttachments_DeletedMode_ZeroCutoffErrors(t *testing.T) {
	t.Parallel()
	s, ws, _, _ := deletedFixture(t)
	if _, _, err := s.WorkspaceAttachments(ws, deletedFilters(t, time.Time{})); err == nil {
		t.Fatal("deleted mode accepted a zero cutoff")
	}
}

func TestWorkspaceAttachments_DeletedMode_SameSecondTieBreak(t *testing.T) {
	t.Parallel()
	s, ws, _, item := deletedFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	ids := []string{}
	for i := 0; i < 7; i++ {
		ids = append(ids, seedDeletedAttachment(t, s, ws, &item, nil, now))
	}
	sort.Strings(ids)
	for _, order := range []string{"", "deleted_at", "deleted_at_desc", "size", "size_desc", "filename", "filename_desc", "created_at", "created_at_desc"} {
		t.Run(fmt.Sprintf("sort=%s", order), func(t *testing.T) {
			// Pin every sortable value to one second, including creation time.
			if _, err := s.db.Exec(s.q(`UPDATE attachments SET created_at = ? WHERE workspace_id = ?`), now.Format(time.RFC3339), ws); err != nil {
				t.Fatal(err)
			}
			want := append([]string{}, ids...)
			if order == "" || strings.HasSuffix(order, "_desc") {
				sort.Sort(sort.Reverse(sort.StringSlice(want)))
			}
			got := []string{}
			for offset := 0; offset < 7; offset += 2 {
				f := deletedFilters(t, now.Add(-time.Hour))
				f.Sort = order
				f.Limit = 2
				f.Offset = offset
				rows, total, err := s.WorkspaceAttachments(ws, f)
				if err != nil {
					t.Fatal(err)
				}
				if total != 7 {
					t.Fatalf("total=%d", total)
				}
				for _, row := range rows {
					got = append(got, row.ID)
				}
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("pages=%v want=%v", got, want)
			}
		})
	}
}

func TestWorkspaceAttachments_DeletedMode_Restricted(t *testing.T) {
	t.Parallel()
	s, ws, col, item := deletedFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	visible := seedDeletedAttachment(t, s, ws, &item, nil, now)
	seedDeletedAttachment(t, s, ws, nil, nil, now)
	hiddenCol, err := s.CreateCollection(ws, models.CollectionCreate{Name: "Hidden", Schema: `{"fields":[]}`})
	if err != nil {
		t.Fatal(err)
	}
	hidden, err := s.CreateItem(ws, hiddenCol.ID, models.ItemCreate{Title: "Hidden", Fields: `{}`})
	if err != nil {
		t.Fatal(err)
	}
	seedDeletedAttachment(t, s, ws, &hidden.ID, nil, now)
	f := deletedFilters(t, now.Add(-time.Hour))
	f.Restricted = true
	f.FullCollectionIDs = []string{col}
	assertDeletedIDs(t, s, ws, f, visible)
	f.FullCollectionIDs = nil
	f.GrantedItemIDs = []string{item}
	assertDeletedIDs(t, s, ws, f, visible)
}

func TestTombstoneIndexUsed(t *testing.T) {
	t.Parallel()
	s, ws, _, _ := deletedFixture(t)
	plan := explainPlan(t, s, `SELECT a.id FROM attachments a
 LEFT JOIN items i ON i.id = a.item_id AND i.workspace_id = a.workspace_id
 WHERE a.workspace_id = ? AND a.deleted_at IS NOT NULL AND a.deleted_at >= ?
 AND (a.item_id IS NULL OR i.id IS NOT NULL) AND a.parent_id IS NULL
 ORDER BY a.deleted_at DESC, a.id DESC LIMIT ? OFFSET ?`, ws, "2026-01-01T00:00:00Z", 50, 0)
	if !strings.Contains(plan, "idx_attach_tombstones") {
		t.Fatalf("tombstone index absent from plan:\n%s", plan)
	}
}
