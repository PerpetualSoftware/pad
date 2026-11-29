package store

import (
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/PerpetualSoftware/pad/internal/artifact"
	"github.com/PerpetualSoftware/pad/internal/collections"
	"github.com/PerpetualSoftware/pad/internal/models"
)

const startSlotMigrationMarker = "start_slot_migration_v1"

type MigrateStartSlotResult struct {
	WorkspacesScanned int
	FieldsAdded       int
	ItemsMarked       int
	Raced             int
	// SkippedIncompatible counts workspaces whose playbooks already declare
	// a start field that is not the run/offer select.
	SkippedIncompatible int
}

// MigrateStartSlot adopts active legacy session-start playbooks once per instance.
// A conditional write that loses a race leaves the marker unset for the next boot.
func (s *Store) MigrateStartSlot() (*MigrateStartSlotResult, error) {
	res := &MigrateStartSlotResult{}
	marker, err := s.GetPlatformSetting(startSlotMigrationMarker)
	if err != nil {
		return res, err
	}
	if marker != "" {
		return res, nil
	}
	rows, err := s.db.Query(s.q(`SELECT id FROM workspaces WHERE deleted_at IS NULL ORDER BY id`))
	if err != nil {
		return res, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return res, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return res, err
	}
	for _, wsID := range ids {
		res.WorkspacesScanned++
		traited, err := s.ListTraitedCollections(wsID)
		if err != nil {
			return res, err
		}
		pb := collections.FindByArtifactKind(traited, string(artifact.KindPlaybook))
		if pb == nil {
			continue
		}
		coll, err := s.GetCollection(pb.ID)
		if err != nil {
			return res, err
		}
		if coll == nil {
			res.Raced++
			continue
		}
		var schema models.CollectionSchema
		if err := json.Unmarshal([]byte(coll.Schema), &schema); err != nil {
			return res, err
		}
		found, compatible := false, false
		for _, f := range schema.Fields {
			if f.Key == "start" {
				found = true
				compatible = isStartSlotField(f)
				break
			}
		}
		if found && !compatible {
			// A workspace-defined start field of its own: its values are the
			// owner data, so neither the schema nor any item is touched.
			slog.Warn("start slot migration skipped: playbooks already define an unrelated start field", "workspace_id", wsID, "collection_id", coll.ID)
			res.SkippedIncompatible++
			continue
		}
		if !found {
			schema.Fields = append(schema.Fields, collections.PlaybookStartField())
			raw, err := json.Marshal(schema)
			if err != nil {
				return res, err
			}
			// Compare the schema itself so a concurrent schema edit is never overwritten.
			expr := "schema"
			if s.dialect.Driver() == DriverPostgres {
				expr = "schema::text"
			}
			r, err := s.db.Exec(s.q(`UPDATE collections SET schema = ?, updated_at = ? WHERE id = ? AND `+expr+` = ? AND deleted_at IS NULL`), string(raw), nowNano(), coll.ID, coll.Schema)
			if err != nil {
				return res, err
			}
			n, err := r.RowsAffected()
			if err != nil {
				return res, err
			}
			if n != 1 {
				res.Raced++
				continue
			}
			res.FieldsAdded++
		}
		items, err := s.ListItems(wsID, models.ItemListParams{ScopeCollectionID: coll.ID})
		if err != nil {
			return res, err
		}
		var refs []string
		for _, it := range items {
			var fields map[string]any
			if err := models.DecodeJSONKeepingNumbers([]byte(it.Fields), &fields); err != nil {
				return res, err
			}
			if fields["trigger"] != "on-session-start" || fields["status"] != "active" || (fields["start"] != nil && fields["start"] != "") {
				continue
			}
			fields["start"] = "offer"
			raw, err := json.Marshal(fields)
			if err != nil {
				return res, err
			}
			changed, already, err := s.migrateStartItem(it, string(raw))
			if err != nil {
				return res, fmt.Errorf("start slot migration: %s: %w", it.ID, err)
			}
			if already {
				continue
			}
			if !changed {
				res.Raced++
				continue
			}
			res.ItemsMarked++
			refs = append(refs, it.Ref)
		}
		if len(refs) > 1 {
			slog.Warn("multiple legacy start playbooks marked", "workspace_id", wsID, "refs", refs)
		}
	}
	if res.Raced == 0 {
		err = s.SetPlatformSetting(startSlotMigrationMarker, "done")
	}
	return res, err
}

// migrateStartItem reports already=true for an item an earlier, unfinished
// run of this migration marked. The marker is written only after a run with
// no lost race, so a rerun must not re-mark an item whose owner has since
// cleared start: its own activity entry is the per-item record.
func (s *Store) migrateStartItem(it models.Item, fields string) (changed, already bool, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, false, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.acquireWorkspaceSeqLock(tx, it.WorkspaceID); err != nil {
		return false, false, err
	}
	metaExpr := "metadata"
	if s.dialect.Driver() == DriverPostgres {
		metaExpr = "metadata::text"
	}
	var prior int
	if err := tx.QueryRow(s.q(`SELECT COUNT(*) FROM activities WHERE document_id = ? AND actor = 'system' AND `+metaExpr+` LIKE ?`), it.ID, "%"+startSlotMigrationMarker+"%").Scan(&prior); err != nil {
		return false, false, err
	}
	if prior > 0 {
		return false, true, nil
	}
	r, err := tx.Exec(s.q(`UPDATE items SET fields = ?, seq = `+nextWorkspaceSeqSubquery+`, updated_at = ? WHERE id = ? AND workspace_id = ? AND seq = ? AND deleted_at IS NULL`), fields, it.WorkspaceID, now(), it.ID, it.WorkspaceID, it.Seq)
	if err != nil {
		return false, false, err
	}
	n, err := r.RowsAffected()
	if err != nil || n != 1 {
		return false, false, err
	}
	var seq int64
	if err := tx.QueryRow(s.q(`SELECT seq FROM items WHERE id = ?`), it.ID).Scan(&seq); err != nil {
		return false, false, err
	}
	meta, _ := json.Marshal(map[string]any{"changes": "start: — → offer", "migration": startSlotMigrationMarker, ActivityMetaPrevSeq: it.Seq, ActivityMetaSeq: seq})
	if _, err := s.createActivityQ(tx, models.Activity{WorkspaceID: it.WorkspaceID, DocumentID: it.ID, Action: "updated", Actor: "system", Source: "system", Metadata: string(meta)}); err != nil {
		return false, false, err
	}
	if err := tx.Commit(); err != nil {
		return false, false, err
	}
	return true, false, nil
}

// isStartSlotField reports whether a declared start field is the session
// start select: type select offering both run and offer.
func isStartSlotField(f models.FieldDef) bool {
	if f.Type != "select" {
		return false
	}
	var run, offer bool
	for _, o := range f.Options {
		run = run || o == "run"
		offer = offer || o == "offer"
	}
	return run && offer
}
