package main

import (
	"database/sql"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
	"github.com/PerpetualSoftware/pad/internal/store/storetest"
)

// migratedAttachmentRow is the stored form of the columns the migration keeps
// or rewrites.
type migratedAttachmentRow struct {
	ItemID, ParentID, Variant, DeletedAt, LastReferencedAt, ViaApp sql.NullString

	WorkspaceID, StorageKey, CreatedAt string
	Imported                           int
}

func migratedAttachmentRows(t *testing.T, s *store.Store) map[string]migratedAttachmentRow {
	t.Helper()
	rows, err := s.DB().Query(`SELECT id, item_id, parent_id, variant, deleted_at, last_referenced_at, via_app,
		workspace_id, storage_key, created_at, imported FROM attachments`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]migratedAttachmentRow{}
	for rows.Next() {
		var id string
		var r migratedAttachmentRow
		if err := rows.Scan(&id, &r.ItemID, &r.ParentID, &r.Variant, &r.DeletedAt, &r.LastReferencedAt, &r.ViaApp,
			&r.WorkspaceID, &r.StorageKey, &r.CreatedAt, &r.Imported); err != nil {
			t.Fatal(err)
		}
		out[id] = r
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestBUG5516_MigrationCarriesAttachments runs the command's per-workspace step
// and checks that each attachment row arrives under its own ID.
func TestBUG5516_MigrationCarriesAttachments(t *testing.T) {
	for _, backend := range []struct {
		name string
		open func(*testing.T) *store.Store
	}{
		{"SQLite", storetest.NewSQLite}, {"Postgres", storetest.NewPostgres},
	} {
		t.Run(backend.name, func(t *testing.T) {
			dst := backend.open(t)
			src := storetest.NewSQLite(t)
			ws, err := src.CreateWorkspace(models.WorkspaceCreate{Name: "Migrate files"})
			if err != nil {
				t.Fatal(err)
			}
			col, err := src.CreateCollection(ws.ID, models.CollectionCreate{Name: "Tasks", Schema: `{"fields":[]}`})
			if err != nil {
				t.Fatal(err)
			}
			const original, thumb, deleted, archived = "bug5516-original", "bug5516-thumb", "bug5516-deleted", "bug5516-archived"
			reference := "![shot](pad-attachment:" + original + ")"
			live, err := src.CreateItem(ws.ID, col.ID, models.ItemCreate{Title: "live", Content: reference})
			if err != nil {
				t.Fatal(err)
			}
			gone, err := src.CreateItem(ws.ID, col.ID, models.ItemCreate{Title: "archived"})
			if err != nil {
				t.Fatal(err)
			}
			created := time.Now().Add(-90 * 24 * time.Hour)
			parent, variant := original, models.AttachmentVariantThumbSm
			for _, a := range []models.Attachment{
				{ID: original, ItemID: &live.ID},
				{ID: thumb, ItemID: &live.ID, ParentID: &parent, Variant: &variant},
				{ID: deleted, ItemID: &live.ID},
				{ID: archived, ItemID: &gone.ID},
			} {
				a.WorkspaceID, a.UploadedBy, a.CreatedAt = ws.ID, "source-user", created
				a.StorageKey, a.ContentHash = "fs:"+a.ID, a.ID
				a.MimeType, a.SizeBytes, a.Filename = "image/png", 3, a.ID+".png"
				if err := src.CreateAttachment(&a); err != nil {
					t.Fatal(err)
				}
			}
			if err := src.SoftDeleteAttachment(ws.ID, deleted); err != nil {
				t.Fatal(err)
			}
			// An old tombstone and a reference stamp, to tell a kept value from a new one.
			old := created.UTC().Format(time.RFC3339)
			if _, err := src.DB().Exec(`UPDATE attachments SET deleted_at = ? WHERE id = ?`, old, deleted); err != nil {
				t.Fatal(err)
			}
			if _, err := src.DB().Exec(`UPDATE attachments SET last_referenced_at = ? WHERE id = ?`, old, original); err != nil {
				t.Fatal(err)
			}
			if err := src.DeleteItem(gone.ID); err != nil {
				t.Fatal(err)
			}
			before := migratedAttachmentRows(t, src)

			snapshot, err := src.BeginSnapshot()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = snapshot.Rollback() }()
			data, err := src.ExportWorkspaceQ(snapshot, ws.Slug)
			if err != nil {
				t.Fatal(err)
			}
			start := time.Now().Add(-time.Minute)
			moved, _, counts, err := migrateWorkspaceWithAttachments(dst, src, snapshot, ws.ID, data, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			if want := (store.MigratedAttachments{Originals: 1, ArchivedItemOriginals: 1}); counts != want {
				t.Errorf("counts = %+v, want %+v", counts, want)
			}

			item, err := dst.GetItemBySlug(moved.ID, live.Slug)
			if err != nil || item == nil {
				t.Fatalf("migrated item: %+v %v", item, err)
			}
			if !strings.Contains(item.Content, reference) {
				t.Errorf("migrated body %q lost its reference", item.Content)
			}

			after := migratedAttachmentRows(t, dst)
			if len(after) != len(before) {
				t.Errorf("destination has %d attachment rows, want %d", len(after), len(before))
			}
			for id, want := range before {
				got, ok := after[id]
				if !ok {
					t.Errorf("%s: no row in the destination", id)
					continue
				}
				want.WorkspaceID, want.Imported = moved.ID, 1
				want.ItemID = sql.NullString{String: item.ID, Valid: true}
				if id == archived {
					want.ItemID = sql.NullString{}
					at, err := time.Parse(time.RFC3339, got.DeletedAt.String)
					if err != nil || at.Before(start) {
						t.Errorf("%s: deleted_at = %+v, want the time of the migration", id, got.DeletedAt)
					}
					want.DeletedAt = got.DeletedAt
				}
				if got != want {
					t.Errorf("%s:\n got %+v\nwant %+v", id, got, want)
				}
			}
		})
	}
}
