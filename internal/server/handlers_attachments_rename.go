package server

import (
	"database/sql"
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/PerpetualSoftware/pad/internal/attachments"
)

// maxAttachmentRenameBytes is the longest name a rename stores: the usual
// limit of one path component, so the file can be saved under it.
const maxAttachmentRenameBytes = 255

// renameAttachmentRequest holds a pointer so that an absent filename (a
// malformed request) is told apart from an empty one (a name to refuse).
type renameAttachmentRequest struct {
	Filename *string `json:"filename"`
}

// attachmentRenameName applies the rename rules to raw, the name a caller
// asks for, given the name now stored. It returns the name to store and where
// it came from, or a refusal to show the person.
//
// The file ending is fixed. Nothing served depends on it (the type and the
// disposition come from the stored MIME type), but bundle import runs the
// upload check on the name, so a PNG named .pdf could be exported and never
// imported again. Both endings are the ones a download shows: the new name's
// after normalizing, and the served form of the stored name, which differs
// from the stored one for a row written before names were normalized.
func attachmentRenameName(stored, raw string) (name, source, refusal string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", "Enter a file name."
	}
	// Normalizing would keep only what follows the last separator.
	if strings.ContainsAny(trimmed, `/\`) {
		return "", "", `A file name can't contain / or \.`
	}
	name, origin := attachments.NormalizeFilenameWithSource(trimmed)
	if origin == attachments.FilenameSubstituted {
		return "", "", "That name can't be used. Enter a different one."
	}
	if name != raw {
		origin = attachments.FilenameNormalised
	}

	ending := filepath.Ext(attachments.ServedFilename(stored))
	if ending == "" || ending == "." {
		if strings.Contains(name, ".") {
			return "", "", "This file has no ending, so its name can't contain a dot."
		}
		if strings.TrimSpace(name) == "" {
			return "", "", "Enter a file name."
		}
	} else {
		got := filepath.Ext(name)
		// ToLower is how the extension blocklist folds case. EqualFold also
		// equates "\u017f" (long s) with "s", so it would take .svg for a
		// stored ending that is not .svg.
		if strings.ToLower(got) != strings.ToLower(ending) { //nolint:staticcheck // SA6005: EqualFold folds more, see above
			return "", "", "Keep the file ending (" + ending + ")."
		}
		if strings.TrimSpace(strings.TrimSuffix(name, got)) == "" {
			return "", "", "Enter a name before the file ending (" + ending + ")."
		}
	}
	if len(name) > maxAttachmentRenameBytes {
		return "", "", "That name is too long."
	}
	return name, string(origin), ""
}

// handleRenameAttachment gives an original attachment a new filename; its
// thumbnails follow.
//
//	PATCH /api/v1/workspaces/{ws}/attachments/{attachmentID}
//
// Authorization is delete's ladder, gate for gate (authorizeAttachmentWrite),
// and every refusal reads exactly as delete's does. The body is read only
// after the gates and the thumbnail check, so a malformed one cannot tell a
// caller that a row they may not see exists.
//
// Answers 200 with the row. Its filename is the stored name, which can differ
// from the one sent (see attachmentRenameName).
func (s *Server) handleRenameAttachment(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "attachmentID")
	if id == "" {
		writeError(w, http.StatusBadRequest, "missing_id", "Attachment ID required")
		return
	}

	att, err := s.store.GetAttachment(id)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if att == nil || att.WorkspaceID != workspaceID || att.DeletedAt != nil {
		writeAttachmentNotFound(w)
		return
	}
	if !s.authorizeAttachmentWrite(w, r, workspaceID, att) {
		return
	}
	// After the gates, for the reason delete gives.
	if att.ParentID != nil {
		writeError(w, http.StatusBadRequest, "derived_attachment",
			"Cannot rename a thumbnail directly — rename the original.")
		return
	}

	var req renameAttachmentRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if req.Filename == nil {
		writeError(w, http.StatusBadRequest, "bad_request", "filename is required")
		return
	}
	name, source, refusal := attachmentRenameName(att.Filename, *req.Filename)
	if refusal != "" {
		writeError(w, http.StatusBadRequest, "invalid_filename", refusal)
		return
	}

	renamed, err := s.store.RenameAttachment(workspaceID, id, name, source)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// Deleted since the read above.
			writeAttachmentNotFound(w)
			return
		}
		writeInternalError(w, err)
		return
	}

	// Attachments do not go through logActivity, so the hook is explicit
	// here, as it is on upload.
	s.touchUserWrite(r, writeKindAttachment)

	writeJSON(w, http.StatusOK, renamed)
}
