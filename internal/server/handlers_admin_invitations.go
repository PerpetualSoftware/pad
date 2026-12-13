package server

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/PerpetualSoftware/pad/internal/email"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
	"github.com/go-chi/chi/v5"
)

// handleAdminListInvitations returns all pending invitations across all workspaces.
// GET /api/v1/admin/invitations?q=search
func (s *Server) handleAdminListInvitations(w http.ResponseWriter, r *http.Request) {
	if !requireAdmin(w, r) {
		return
	}

	query := r.URL.Query().Get("q")
	invitations, err := s.store.ListPendingInvitationsAdmin(query)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if invitations == nil {
		invitations = []store.AdminInvitation{}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"invitations": invitations,
	})
}

// handleAdminResendInvitation revokes the old invitation and creates a fresh one
// with a new code, then sends the invitation email.
// POST /api/v1/admin/invitations/{invID}/resend
func (s *Server) handleAdminResendInvitation(w http.ResponseWriter, r *http.Request) {
	if !requireAdmin(w, r) {
		return
	}

	invID := chi.URLParam(r, "invID")
	old, err := s.store.GetInvitation(invID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if old == nil || old.AcceptedAt != nil {
		writeError(w, http.StatusNotFound, "not_found", "Pending invitation not found")
		return
	}
	// An invitation can outlive its workspace (BUG-3104): DeleteAccountAtomic
	// removes only the invitations the departing user SENT. Resending one would
	// mint a live code for a deleted workspace and email the invitee about it,
	// so it answers as not found — the same answer the code lookup now gives.
	// GetWorkspaceByID reads only live workspaces.
	ws, err := s.store.GetWorkspaceByID(old.WorkspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if ws == nil {
		writeError(w, http.StatusNotFound, "not_found", "Pending invitation not found")
		return
	}

	canGrant, err := s.store.InviterCanStillGrant(old.ID, old.WorkspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if !canGrant {
		writeError(w, http.StatusConflict, "inviter_cannot_grant",
			"The person who sent this invitation can no longer invite people to this workspace. An owner needs to send a new one.")
		return
	}

	// The revoke, new invitation (preserving original invited_by), and inviter
	// authority check are one transaction that re-reads the workspace's
	// liveness under its lock (BUG-3817): a refused create can no longer lose
	// the original, and a workspace deleted since the check above gets no new
	// code.
	inv, err := s.store.ResendInvitationAdmin(invID)
	// The inviter here is the original sender, not the caller: a disabled or
	// deleted sender is one who can no longer invite, and must not read as
	// "your account has been disabled" to the admin.
	if errors.Is(err, store.ErrInviterScopeTooNarrow) || errors.Is(err, store.ErrUserDisabled) {
		writeError(w, http.StatusConflict, "inviter_cannot_grant",
			"The person who sent this invitation can no longer invite people to this workspace. An owner needs to send a new one.")
		return
	}
	if errors.Is(err, store.ErrInvitationNotPending) {
		writeError(w, http.StatusNotFound, "not_found", "Invitation is no longer pending")
		return
	}
	if errors.Is(err, store.ErrInvitationWorkspaceDeleted) {
		writeError(w, http.StatusNotFound, "not_found", "Pending invitation not found")
		return
	}
	if err != nil {
		writeInternalError(w, err)
		return
	}

	// Send email
	joinURL := ""
	if s.baseURL != "" {
		joinURL = s.baseURL + "/join/" + inv.Code
	}

	if s.email != nil && joinURL != "" {
		// Respect email opt-out preferences
		if optedOut, err := s.store.IsEmailOptedOut(inv.Email); err == nil && optedOut {
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"ok":      true,
				"method":  "code",
				"message": "Invitation recreated but email not sent (recipient opted out)",
			})
			return
		}

		inviterName := "Someone"
		wsName := "a workspace"
		if inv.InvitedBy != "" {
			if orig, uerr := s.store.GetUser(inv.InvitedBy); uerr == nil && orig != nil && strings.TrimSpace(orig.Name) != "" {
				inviterName = orig.Name
			}
		}
		if ws, err := s.store.GetWorkspaceByID(old.WorkspaceID); err == nil && ws != nil {
			wsName = ws.Name
		}
		unsubURL := email.UnsubscribeURL(s.baseURL, inv.Email, s.unsubscribeSecret())
		if err := s.email.SendInvitation(r.Context(), inv.Email, inviterName, wsName, invitationEmailURL(joinURL, inv.Proof), unsubURL); err != nil {
			slog.Error("failed to resend invitation email", "error", err, "email", inv.Email)
			// 500: email provider send failure, not a store error
			writeError(w, http.StatusInternalServerError, "email_failed", "Invitation recreated but failed to send email")
			return
		}
	}

	s.logAuditEvent(models.ActionMemberInvited, r, auditMeta(map[string]string{
		"email":     inv.Email,
		"role":      inv.Role,
		"workspace": old.WorkspaceID,
		"resend":    "true",
	}))

	method := "code"
	if s.email != nil && joinURL != "" {
		method = "email"
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":      true,
		"method":  method,
		"message": "Invitation resent to " + inv.Email,
	})
}

// handleAdminDeleteInvitation revokes a pending invitation.
// DELETE /api/v1/admin/invitations/{invID}
func (s *Server) handleAdminDeleteInvitation(w http.ResponseWriter, r *http.Request) {
	if !requireAdmin(w, r) {
		return
	}

	invID := chi.URLParam(r, "invID")
	if err := s.store.DeleteInvitationAdmin(invID); err != nil {
		if err == sql.ErrNoRows {
			writeError(w, http.StatusNotFound, "not_found", "Pending invitation not found")
			return
		}
		writeInternalError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":      true,
		"message": "Invitation revoked",
	})
}
