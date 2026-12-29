package store

import "fmt"

// MigratedAttachments counts the user-visible originals (parent_id NULL) that
// CopyWorkspaceAttachments wrote. Variants and rows already tombstoned at the
// source are copied too, but not counted.
type MigratedAttachments struct {
	// Originals is the live originals that are still live, attached or not.
	Originals int
	// ArchivedItemOriginals is the live originals whose item was not migrated.
	// They were written as tombstones.
	ArchivedItemOriginals int
}

// CopyWorkspaceAttachments copies every attachments row of one workspace from
// src, read on q (the migration snapshot), into s in one transaction
// (BUG-5516). Only `pad db migrate-to-pg` uses it: the workspace export has no
// attachment rows, and a blob no row references is deleted by the orphan GC.
//
// Variants and tombstones are copied as well, so every blob keeps a row and
// follows the ordinary lifecycle. IDs are kept, so `pad-attachment:<id>`
// references in migrated text need no remap; an ID already in s is an error.
//
// itemIDs maps source item IDs to destination ones. A row whose item is not in
// it (archived items are not migrated) loses its item_id, and a live one is
// tombstoned now: left live it would be an old never-attached upload, which
// the GC may delete on its first run, where a new tombstone gets the full
// grace period.
//
// Users and app installs are not migrated: imported = 1 keeps uploaded_by from
// resolving to a local name (BUG-3372, BUG-3379), and via_app, a foreign key,
// is NULL. There is no storage limit check, because this is an operator's copy
// of an existing database.
func (s *Store) CopyWorkspaceAttachments(src *Store, q Queryer, sourceWorkspaceID, workspaceID string, itemIDs map[string]string) (MigratedAttachments, error) {
	var counts MigratedAttachments

	// Timestamps are scanned as stored text, so they are copied exactly.
	rows, err := q.Query(src.q(`
		SELECT id, item_id, uploaded_by, storage_key, content_hash, mime_type, size_bytes,
		       filename, filename_source, width, height, parent_id, variant,
		       created_at, deleted_at, last_referenced_at
		FROM attachments
		WHERE workspace_id = ?
		ORDER BY created_at, id
	`), sourceWorkspaceID)
	if err != nil {
		return counts, fmt.Errorf("read attachments: %w", err)
	}
	defer rows.Close()

	tx, err := s.db.Begin()
	if err != nil {
		return counts, fmt.Errorf("begin attachment copy: %w", err)
	}
	defer tx.Rollback()

	insert := s.q(`
		INSERT INTO attachments (id, workspace_id, item_id, uploaded_by, storage_key, content_hash,
			mime_type, size_bytes, filename, filename_source, width, height, parent_id, variant,
			created_at, deleted_at, last_referenced_at, imported, via_app)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, NULL)
	`)
	ts := now()
	for rows.Next() {
		var (
			id, uploadedBy, storageKey, contentHash, mimeType string
			filename, filenameSource, createdAt               string
			itemID, parentID, variant                         *string
			deletedAt, lastReferencedAt                       *string
			sizeBytes                                         int64
			width, height                                     *int
		)
		if err := rows.Scan(&id, &itemID, &uploadedBy, &storageKey, &contentHash, &mimeType, &sizeBytes,
			&filename, &filenameSource, &width, &height, &parentID, &variant,
			&createdAt, &deletedAt, &lastReferencedAt); err != nil {
			return MigratedAttachments{}, fmt.Errorf("scan attachment: %w", err)
		}

		liveOriginal := deletedAt == nil && parentID == nil
		if itemID != nil {
			if mapped, ok := itemIDs[*itemID]; ok {
				itemID = &mapped
			} else {
				itemID = nil
				if deletedAt == nil {
					deletedAt = &ts
				}
			}
		}
		if liveOriginal {
			if deletedAt == nil {
				counts.Originals++
			} else {
				counts.ArchivedItemOriginals++
			}
		}

		filename, filenameSource = attachmentFilenameForInsert(filename, filenameSource)
		if _, err := tx.Exec(insert, id, workspaceID, itemID, uploadedBy, storageKey, contentHash,
			mimeType, sizeBytes, filename, filenameSource, width, height, parentID, variant,
			createdAt, deletedAt, lastReferencedAt); err != nil {
			return MigratedAttachments{}, fmt.Errorf("insert attachment %s: %w", id, err)
		}
	}
	if err := rows.Err(); err != nil {
		return MigratedAttachments{}, fmt.Errorf("iterate attachments: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return MigratedAttachments{}, fmt.Errorf("commit attachment copy: %w", err)
	}
	return counts, nil
}
