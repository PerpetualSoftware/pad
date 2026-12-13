package server

import (
	"net/http"
	"strconv"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// handleAuditLog returns a filtered audit log. Admin-only.
// Supports filtering by action, user (user ID), workspace, days, and pagination.
func (s *Server) handleAuditLog(w http.ResponseWriter, r *http.Request) {
	// The platform audit log spans every workspace, and a platform admin's
	// authority over it belongs to the admin's own interactive session (a
	// browser cookie or a `pad auth login` CLI session), not to a PAT that
	// carries their identity (BUG-3334, the BUG-1616 split drawn where
	// BUG-2890 drew it). Checked before the role, as handleCreateToken does.
	if isAPITokenAuth(r) {
		writeError(w, http.StatusForbidden, "session_required",
			"The platform audit log requires an interactive session, not an API token")
		return
	}
	user := currentUser(r)
	if user == nil || user.Role != "admin" {
		writeError(w, http.StatusForbidden, "forbidden", "Admin access required")
		return
	}

	// OAuth consent scoping (BUG-2102): the audit log is a platform-wide,
	// cross-workspace admin surface with no per-workspace routing, so a
	// consent-scoped OAuth token (specific allow-list) must not receive it —
	// it would leak audit entries for every workspace and user, well outside
	// the token's granted scope. nil/wildcard allow-list (PAT / web session /
	// broad consent) is unaffected.
	if TokenAllowedWorkspaceSet(r.Context()) != nil {
		writeError(w, http.StatusForbidden, "forbidden",
			"The platform audit log is not available to workspace-scoped tokens")
		return
	}

	// Accept both "user" and "actor" query params for filtering by user ID.
	actorFilter := r.URL.Query().Get("user")
	if actorFilter == "" {
		actorFilter = r.URL.Query().Get("actor")
	}

	params := models.AuditLogParams{
		Action:      r.URL.Query().Get("action"),
		Actor:       actorFilter,
		WorkspaceID: r.URL.Query().Get("workspace"),
		Days:        30, // default
	}

	if d := r.URL.Query().Get("days"); d != "" {
		if days, err := strconv.Atoi(d); err == nil && days > 0 {
			params.Days = days
		}
	}
	if l := r.URL.Query().Get("limit"); l != "" {
		if limit, err := strconv.Atoi(l); err == nil && limit > 0 {
			params.Limit = limit
		}
	}
	if o := r.URL.Query().Get("offset"); o != "" {
		if offset, err := strconv.Atoi(o); err == nil && offset >= 0 {
			params.Offset = offset
		}
	}
	var cursorOK bool
	if params.Before, params.BeforeID, cursorOK = activityCursorFromQuery(w, r, params.Offset); !cursorOK {
		return
	}

	activities, err := s.store.ListAuditLog(params)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	scrubAdminActivities(activities)

	writeJSON(w, http.StatusOK, activities)
}
