package server

import (
	"net/http"
	"time"

	"github.com/PerpetualSoftware/pad/internal/store"
)

// DeletedAttachmentListItem adds restore metadata without changing live rows.
type DeletedAttachmentListItem struct {
	store.AttachmentListItem
	CanRestore           bool      `json:"can_restore"`
	RestoreBlockedReason string    `json:"restore_blocked_reason,omitempty"`
	RestoreUntil         time.Time `json:"restore_until"`
	PurgeAt              time.Time `json:"purge_at"`
}

// handleListDeletedAttachments lists metadata only; restoring is the sole door
// back to attachment bytes. The authorization verdict is advisory: restore
// rechecks authorization, expiry, and quota at the time of the write.
func (s *Server) handleListDeletedAttachments(w http.ResponseWriter, r *http.Request) {
	if !requireMinRole(w, r, "viewer") {
		return
	}
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}
	filters := attachmentListFilters(r)
	window := s.attachmentRestoreWindow()
	fullCollIDs, grantedItemIDs, err := s.guestResourceFilter(r, workspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if fullCollIDs != nil || grantedItemIDs != nil {
		filters.Restricted = true
		filters.FullCollectionIDs = fullCollIDs
		filters.GrantedItemIDs = grantedItemIDs
		if filters.Unattached {
			writeJSON(w, http.StatusOK, map[string]any{
				"attachments": []DeletedAttachmentListItem{}, "total": 0,
				"limit": effectiveLimit(filters.Limit), "offset": effectiveOffset(filters.Offset),
				"restore_window_seconds": int64(window / time.Second),
			})
			return
		}
	}
	now := time.Now().UTC()
	filters.Deleted = true
	filters.DeletedSince = now.Add(-window)
	rows, total, err := s.store.WorkspaceAttachments(workspaceID, filters)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	grace := s.orphanGCGraceConfigured()
	out := make([]DeletedAttachmentListItem, 0, len(rows))
	verdicts := make(map[string]attachmentWriteVerdict)
	for _, row := range rows {
		itemID := "" // All orphans share the same decision.
		if row.ItemID != nil {
			itemID = *row.ItemID
		}
		verdict, found := verdicts[itemID]
		if !found {
			verdict, _, err = s.decideAttachmentWrite(r, workspaceID, &row.Attachment)
			if err != nil {
				writeInternalError(w, err)
				return
			}
			verdicts[itemID] = verdict
		}
		if verdict == attachmentWriteHidden {
			// Parent visibility can change between the list query and the verdict.
			total--
			continue
		}
		entry := DeletedAttachmentListItem{
			AttachmentListItem: row,
			CanRestore:         verdict == attachmentWriteAllow,
			RestoreUntil:       row.DeletedAt.UTC().Add(window),
			PurgeAt:            row.DeletedAt.UTC().Add(grace),
		}
		switch verdict {
		case attachmentWriteNeedsEdit:
			entry.RestoreBlockedReason = "needs_edit_permission"
		case attachmentWriteNeedsEditorRole:
			entry.RestoreBlockedReason = "needs_editor_role"
		}
		out = append(out, entry)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"attachments": out, "total": total,
		"limit": effectiveLimit(filters.Limit), "offset": effectiveOffset(filters.Offset),
		"restore_window_seconds": int64(window / time.Second),
	})
}
