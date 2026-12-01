package server

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/PerpetualSoftware/pad/internal/email"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/secret"
	"github.com/PerpetualSoftware/pad/internal/store"
	"github.com/PerpetualSoftware/pad/internal/watchevents"
)

// handleListMembers returns all members of a workspace.
// Requires at least viewer role (guests are blocked).
// Invitation details are only included for workspace owners.
func (s *Server) handleListMembers(w http.ResponseWriter, r *http.Request) {
	if !requireMinRole(w, r, "viewer") {
		return
	}
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	members, err := s.store.ListWorkspaceMembers(workspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}

	type invWithURL struct {
		ID        string `json:"id"`
		Email     string `json:"email"`
		Role      string `json:"role"`
		Code      string `json:"code"`
		JoinURL   string `json:"join_url,omitempty"`
		CreatedAt string `json:"created_at"`
	}

	// Only owners can see pending invitations (which contain emails and join codes)
	var enrichedInvs []invWithURL
	if requireRole(r, "owner") {
		invitations, err := s.store.ListWorkspaceInvitations(workspaceID)
		if err != nil {
			writeInternalError(w, err)
			return
		}

		enrichedInvs = make([]invWithURL, len(invitations))
		for i, inv := range invitations {
			// For hashed invitations (code == id placeholder), the plaintext
			// code is not recoverable — only show code/join_url for legacy invites.
			code := inv.Code
			if code == inv.ID {
				code = ""
			}
			enrichedInvs[i] = invWithURL{
				ID:        inv.ID,
				Email:     inv.Email,
				Role:      inv.Role,
				Code:      code,
				CreatedAt: inv.CreatedAt.Format("2006-01-02T15:04:05Z"),
			}
			if s.baseURL != "" && code != "" {
				enrichedInvs[i].JoinURL = s.baseURL + "/join/" + code
			}
		}
	}

	if enrichedInvs == nil {
		enrichedInvs = []invWithURL{}
	}

	resp := map[string]interface{}{
		"members":     members,
		"invitations": enrichedInvs,
	}
	// Installed apps' bots are never in `members`; per SPEC-6 §11 Q2 they
	// are listed in their own `apps` array (store.appPrincipalMemberPolicy,
	// TASK-3392).
	if store.AppPrincipalsListed() {
		apps, err := s.store.ListWorkspaceAppPrincipals(workspaceID)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		resp["apps"] = apps
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleInviteMember creates an invitation or directly adds a user if they exist.
func (s *Server) handleInviteMember(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	// Only owners can invite
	if !requireRole(r, "owner") {
		writeForbidden(w, "forbidden", "Only workspace owners can invite members", roleGateReason(r))
		return
	}
	// An invitation carries no scope, so the member it makes sees every
	// collection: a restricted caller cannot send one (BUG-3634).
	if !s.requireCallerCanSetCollectionAccess(w, r, workspaceID, "all", nil) {
		return
	}

	var input struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}

	if input.Email == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "email is required")
		return
	}
	// An installed app's address is not a person to invite (TASK-3392).
	if models.IsReservedPrincipalEmail(input.Email) {
		writeError(w, http.StatusBadRequest, "bad_request", "This address belongs to an installed app and cannot be invited")
		return
	}
	if input.Role == "" {
		input.Role = "editor"
	}

	// Enforce member count limit (workspace-scoped)
	if !s.enforcePlanLimit(w, r, workspaceID, "members_per_workspace") {
		return
	}

	inviterID := currentUserID(r)
	if inviterID == "" {
		// An invitation records who sent it, so a request with no resolved
		// user cannot make one: the insert failed its inviter foreign key and
		// answered 500 (BUG-3544). Before the first account exists that is the
		// setup window, refused the way sign-in refuses it; otherwise the
		// caller holds no user credential (a legacy workspace token).
		count, cerr := s.store.UserCount()
		if cerr != nil {
			writeInternalError(w, cerr)
			return
		}
		if count == 0 {
			writeError(w, http.StatusConflict, "setup_required", "This Pad instance must be initialized with pad auth setup")
			return
		}
		writeError(w, http.StatusUnauthorized, "unauthorized", "Authentication required")
		return
	}

	// Check if user with this email already exists
	existingUser, err := s.store.GetUserByEmail(input.Email)
	if err != nil {
		writeInternalError(w, err)
		return
	}

	// BUG-2136: an existing account is ASKED, never
	// added. Every invite is a pending invitation the invitee accepts or
	// declines, in-app (GET /me/invitations) or from the email when one is
	// sent. The response has the same SHAPE whether or not the address has
	// an account. It is not an account-existence guarantee: a code holder,
	// the inviter included, can still read has_account from the public
	// invitation preview, which the join page needs (pre-existing). BUG-3348's
	// direct add of a verified account is gone with it.
	if existingUser != nil {
		alreadyMember, merr := s.store.IsWorkspaceMember(workspaceID, existingUser.ID)
		if merr != nil {
			writeInternalError(w, merr)
			return
		}
		if alreadyMember {
			writeError(w, http.StatusConflict, "conflict", "User is already a member of this workspace")
			return
		}
	}

	// BUG-3861: an unknown role reached the invitations CHECK constraint and
	// answered 500. It is checked after every refusal this handler makes, so
	// those answers are unchanged; CreateInvitation's own refusals (a disabled
	// inviter, a workspace deleted mid-request) now lose to the 400.
	if !requireKnownWorkspaceRole(w, input.Role) {
		return
	}

	// Create (or, for a re-invite, replace) the pending invitation.
	inv, err := s.store.CreateInvitation(workspaceID, input.Email, input.Role, inviterID)
	if writeAccountDisabledIf(w, err) {
		return
	}
	if errors.Is(err, store.ErrInvitationWorkspaceDeleted) {
		// Deleted after the route resolved it (BUG-3817).
		writeWorkspaceNotFound(w, "Workspace not found")
		return
	}
	if err != nil {
		writeInternalError(w, err)
		return
	}

	resp := map[string]interface{}{
		"invited": true,
		"code":    inv.Code,
		"email":   inv.Email,
		"role":    inv.Role,
	}
	joinURL := ""
	if s.baseURL != "" {
		joinURL = s.baseURL + "/join/" + inv.Code
		resp["join_url"] = joinURL
	}

	// The invitation id, not the invitee's address (BUG-4956): the invitee
	// may never become a user, so no account-deletion scrub would reach it.
	s.logWorkspaceAuditEvent(workspaceID, models.ActionMemberInvited, r, auditMeta(map[string]string{"invitation_id": inv.ID, "role": inv.Role}))

	writeJSON(w, http.StatusCreated, resp)

	// Send invitation email asynchronously (fire-and-forget; tracked via
	// s.goAsync so test cleanup / shutdown can drain it — BUG-842).
	if s.email != nil && joinURL != "" {
		s.goAsync(func() {
			// Check if the recipient has opted out of emails
			if optedOut, err := s.store.IsEmailOptedOut(inv.Email); err == nil && optedOut {
				slog.Info("skipping invitation email: recipient opted out", "email", inv.Email)
				return
			}
			inviterName := "A team member"
			wsName := "a workspace"
			if user, err := s.store.GetUser(inviterID); err == nil && user != nil {
				inviterName = user.Name
			}
			if ws, err := s.store.GetWorkspaceByID(workspaceID); err == nil && ws != nil {
				wsName = ws.Name
			}
			unsubURL := email.UnsubscribeURL(s.baseURL, inv.Email, s.unsubscribeSecret())
			if err := s.email.SendInvitation(context.Background(), inv.Email, inviterName, wsName, invitationEmailURL(joinURL, inv.Proof), unsubURL); err != nil {
				slog.Error("failed to send invitation email", "error", err)
			}
		})
	}
}

// invitationEmailURL is the join link the invitation EMAIL carries: the
// shareable join URL plus the mailbox-only proof in the fragment (TASK-3352).
// A fragment never reaches the server, so the proof stays out of request
// logs and Referer headers; the join page reads it and sends it in the body.
// Only the email gets this URL. The invite response's join_url, the settings
// page and copy-link carry the code alone.
func invitationEmailURL(joinURL, proof string) string {
	if proof == "" {
		return joinURL
	}
	return joinURL + "#proof=" + proof
}

// handleRemoveMember removes a user from a workspace.
func (s *Server) handleRemoveMember(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	if !requireRole(r, "owner") {
		writeForbidden(w, "forbidden", "Only workspace owners can remove members", roleGateReason(r))
		return
	}

	userID := chi.URLParam(r, "userID")

	// Prevent removing yourself
	if userID == currentUserID(r) {
		writeError(w, http.StatusBadRequest, "bad_request", "Cannot remove yourself from the workspace")
		return
	}

	// Default to revoking grants on member removal to prevent the removed user
	// from silently becoming a guest with continued access.
	// ?revoke_grants=false → explicitly keep grants (user becomes a guest)
	// ?revoke_grants=true or omitted → delete all grants (full removal)
	revokeGrants := r.URL.Query().Get("revoke_grants") != "false"
	var removeErr error
	if revokeGrants {
		// Atomic: remove member and revoke all grants in one transaction
		removeErr = s.store.RemoveWorkspaceMemberAndRevokeGrants(workspaceID, userID)
	} else {
		removeErr = s.store.RemoveWorkspaceMember(workspaceID, userID)
	}
	if removeErr != nil {
		writeMemberChangeError(w, removeErr)
		return
	}

	meta := map[string]string{"user_id": userID}
	if revokeGrants {
		meta["revoked_grants"] = "true"
	}
	s.logWorkspaceAuditEvent(workspaceID, models.ActionMemberRemoved, r, auditMeta(meta))
	s.publishLostIfUnreachable(r, workspaceID, userID)

	w.WriteHeader(http.StatusNoContent)
}

// handleUpdateMemberRole changes a member's role in a workspace.
func (s *Server) handleUpdateMemberRole(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	if !requireRole(r, "owner") {
		writeForbidden(w, "forbidden", "Only workspace owners can change roles", roleGateReason(r))
		return
	}

	userID := chi.URLParam(r, "userID")

	var input struct {
		Role string `json:"role"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}

	if input.Role == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "role is required")
		return
	}
	// BUG-3355: an unknown role used to reach the column's CHECK constraint
	// and come back as a misleading 404 "Member not found".
	if !requireKnownWorkspaceRole(w, input.Role) {
		return
	}

	// A role applies across the target's scope, so a restricted caller may
	// change it only for a member whose scope lies within its own
	// (BUG-3634). The store re-checks that scope under the row lock the
	// write takes (within), so a concurrent widening cannot slip between
	// this check and the write. A missing member falls through to the
	// store's 404.
	var within []string
	callerVisible, err := s.visibleCollectionIDs(r, workspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if callerVisible != nil {
		if target, err := s.store.GetWorkspaceMember(workspaceID, userID); err != nil {
			writeInternalError(w, err)
			return
		} else if target != nil {
			mode, targetIDs := "all", []string{}
			if target.CollectionAccess == "specific" {
				mode = "specific"
				if targetIDs, err = s.store.GetMemberCollectionAccess(workspaceID, userID); err != nil {
					writeInternalError(w, err)
					return
				}
			}
			if !s.requireCallerCanSetCollectionAccess(w, r, workspaceID, mode, targetIDs) {
				return
			}
			within = append([]string{}, targetIDs...)
		}
	}

	if err := s.store.UpdateWorkspaceMemberRoleWithin(workspaceID, userID, input.Role, within); err != nil {
		writeMemberChangeError(w, err)
		return
	}
	// TASK-3365: their live connections re-check now.
	s.invalidateUserAccess(userID)

	s.logWorkspaceAuditEvent(workspaceID, models.ActionRoleChanged, r, auditMeta(map[string]string{"user_id": userID, "role": input.Role}))

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"user_id": userID,
		"role":    input.Role,
	})
}

// writeMemberChangeError answers a failed role change or member removal.
// A missing member is 404; the owner invariants (BUG-3355) are 409 with their
// own codes, so a client can tell "transfer ownership first" from "promote
// someone else first"; anything else is a server error, not a 404.
func writeMemberChangeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, http.StatusNotFound, "not_found", "Member not found")
	case errors.Is(err, store.ErrCanonicalOwner):
		writeError(w, http.StatusConflict, "canonical_owner", "This is the workspace's owner, who cannot be demoted or removed; transfer ownership first")
	case errors.Is(err, store.ErrLastOwner):
		writeError(w, http.StatusConflict, "last_owner", "A workspace must keep at least one owner; make another member an owner first")
	case errors.Is(err, store.ErrMemberScopeChanged):
		writeError(w, http.StatusConflict, "member_scope_changed", "This member's collection access changed; reload and try again")
	case errors.Is(err, store.ErrAppPrincipal):
		// TASK-3392: a bot's membership belongs to its install; removing it
		// is uninstalling the app.
		writeError(w, http.StatusConflict, "app_principal", "This member is an installed app; manage it from the app's install")
	default:
		writeInternalError(w, err)
	}
}

// handleCancelInvitation deletes a pending invitation.
func (s *Server) handleCancelInvitation(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	if !requireRole(r, "owner") {
		writeForbidden(w, "forbidden", "Only workspace owners can cancel invitations", roleGateReason(r))
		return
	}

	invID := chi.URLParam(r, "invID")
	if err := s.store.DeleteInvitation(workspaceID, invID); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "Invitation not found")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// invitationEmailMatches lowercases ASCII letters only and compares the stored
// address byte-exactly. Both EqualFold and strings.ToLower equate distinct
// addresses through Unicode folding: EqualFold matches ſam@x.com to sam@x.com,
// and ToLower turns the Kelvin sign K into an ASCII k (BUG-3282). Folding only
// A-Z leaves any non-ASCII rune as itself, so it can never match an ASCII byte.
func invitationEmailMatches(email, invitationEmail string) bool {
	return asciiLower(strings.TrimSpace(email)) == invitationEmail
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

// handleAcceptInvitation accepts a workspace invitation by code.
func (s *Server) handleAcceptInvitation(w http.ResponseWriter, r *http.Request) {
	code := chi.URLParam(r, "code")
	// An optional body: {"proof": "..."}, the mailbox-only secret from the
	// invitation email's link (TASK-3352). Older clients send no body.
	var body struct {
		Proof secret.Secret `json:"proof"`
	}
	if r.ContentLength != 0 {
		if err := decodeJSON(r, &body); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "Invalid request body")
			return
		}
	}

	inv, err := s.store.GetInvitationByCode(code)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if inv == nil {
		writeError(w, http.StatusNotFound, "not_found", "Invitation not found or already accepted")
		return
	}
	if inv.IsExpired() {
		writeError(w, http.StatusGone, "expired", "This invitation has expired. Ask the inviter to send a new one.")
		return
	}

	user := currentUser(r)
	// A bot is no signed-in person (TASK-3392).
	if user == nil || user.IsApp() {
		writeError(w, http.StatusUnauthorized, "unauthorized", "You must be logged in to accept an invitation")
		return
	}
	// Bind the invitation to the invitee's email: the signed-in account must
	// match the address on the invite. Otherwise anyone who learns the code
	// (forwarded email, leaked screenshot, guessed URL) could claim the seat
	// from a different account.
	if !invitationEmailMatches(user.Email, inv.Email) {
		writeError(w, http.StatusForbidden, "invitation_email_mismatch",
			"This invitation was sent to a different email address. Sign in with that account to accept.")
		return
	}

	role, ok := s.acceptInvitationCore(w, r, inv, user)
	if !ok {
		return
	}
	// TASK-3352: the email link's proof verifies the address; the code just
	// spent never does (BUG-3348). The email match above ties the mailbox to
	// this account. A wrong or spent proof changes nothing.
	if !body.Proof.IsZero() && !user.IsEmailVerified() {
		if _, perr := s.store.ConsumeInvitationProof(inv.ID, user.ID, strings.TrimSpace(body.Proof.Reveal())); perr != nil {
			slog.Error("invitation proof: consume failed; account stays unverified", "error", perr, "user_id", user.ID)
		}
	}

	// BUG-3348: accepting does NOT verify the account's email. DR-1 read
	// holding the code as proof of the address, but the inviter is handed
	// the same code in the invite response, so an owner could invite an
	// address squatted by an unverified account, redeem the code as that
	// account, and leave it verified as somebody else. The address is proven
	// only by the verification link.

	s.writeInvitationAccepted(w, inv, role)
}

// handleDeclineInvitation answers POST /api/v1/invitations/{code}/decline
// (BUG-2136): declining from the join link. The caller must be signed in as
// the invited address, exactly as accepting by code requires, so a forwarded
// code cannot be used to decline on someone else's behalf.
func (s *Server) handleDeclineInvitation(w http.ResponseWriter, r *http.Request) {
	inv, err := s.store.GetInvitationByCode(chi.URLParam(r, "code"))
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if inv == nil {
		writeError(w, http.StatusNotFound, "not_found", "Invitation not found or already accepted")
		return
	}
	user := currentUser(r)
	if user == nil || user.IsApp() {
		writeError(w, http.StatusUnauthorized, "unauthorized", "You must be logged in to decline an invitation")
		return
	}
	if !invitationEmailMatches(user.Email, inv.Email) {
		writeError(w, http.StatusForbidden, "invitation_email_mismatch",
			"This invitation was sent to a different email address. Sign in with that account to decline.")
		return
	}
	s.declineInvitation(w, r, inv)
}

// declineInvitation is what declining means behind both doors: the pending
// invitation is deleted and a member_invite_declined audit event records it.
// A row gone in between (accepted, cancelled or declined concurrently) is the
// same 404 an unknown invitation gets.
func (s *Server) declineInvitation(w http.ResponseWriter, r *http.Request, inv *models.WorkspaceInvitation) {
	if err := s.store.DeleteInvitationAdmin(inv.ID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "not_found", "Invitation not found or already accepted")
			return
		}
		writeInternalError(w, err)
		return
	}
	s.logWorkspaceAuditEvent(inv.WorkspaceID, models.ActionMemberInviteDeclined, r,
		auditMeta(map[string]string{"invitation_id": inv.ID, "role": inv.Role}))
	w.WriteHeader(http.StatusNoContent)
}

// acceptInvitationCore is the one accept path behind both invitation doors:
// POST /invitations/{code}/accept and POST /me/invitations/{id}/accept
// (TASK-3277). Each door decides first whether the caller may accept inv;
// this does what accepting means: the membership at the invited role, the
// invitation's accepted_at (both in one store transaction), and the
// access-gained publish. It returns the role the caller now holds, or writes
// the error response and returns false. Proof-of-email handling stays with
// the caller, because only the code door proves anything.
//
// A caller who is already a member is an idempotent success (BUG-3281): the
// invitation is marked accepted, the existing role stands and is what the
// response reports, and nothing is published, because access did not change.
// The loser of two concurrent accepts takes the same path.
func (s *Server) acceptInvitationCore(w http.ResponseWriter, r *http.Request, inv *models.WorkspaceInvitation, user *models.User) (string, bool) {
	// BUG-3098: the accept is where the member count actually rises, so the
	// cap is decided here, authoritatively, under the per-feature plan-limit
	// key direct adds take. A refusal rolls the transaction back, so the
	// invitation stays pending and can be accepted once there is room.
	added, role, err := s.store.AcceptWorkspaceInvitation(inv.ID, inv.WorkspaceID, user.ID, inv.Role, s.workspaceLimitMintOpts(r)...)
	// Declined, replaced or cancelled after the door read it (BUG-2136): the
	// store rolled the accept back, so this is the not-found every door gives
	// an invitation that is gone. No reconcile: nothing was written.
	if errors.Is(err, store.ErrInvitationGone) {
		writeError(w, http.StatusNotFound, "not_found", "Invitation not found or already accepted")
		return "", false
	}
	// The inviter has been restricted since (BUG-3634): refused, with a
	// reason, and the invitation stays pending. Nothing was written.
	if errors.Is(err, store.ErrInviterScopeTooNarrow) {
		writeError(w, http.StatusForbidden, inviterScopeChangedCode, inviterScopeChangedMessage)
		return "", false
	}
	if err != nil {
		// RECONCILE BEFORE REFUSING (BUG-3026). The store returns the raw
		// commit error, so a lost acknowledgement lands the membership and the
		// accept while reporting failure. A 500 there tells a user who has
		// access that they do not, and a retry finds the invitation already
		// accepted. The rows decide, and it takes BOTH: the membership alone
		// cannot tell a landed commit from a failed one for a caller who was
		// already a member, whose row predates this call.
		membershipCheck := s.store.GetWorkspaceMember
		if s.membershipCheck != nil {
			membershipCheck = s.membershipCheck
		}
		member, cerr := membershipCheck(inv.WorkspaceID, user.ID)
		var stored *models.WorkspaceInvitation
		if cerr == nil && member != nil {
			stored, cerr = s.store.GetInvitation(inv.ID)
		}
		if cerr != nil || member == nil || stored == nil || stored.AcceptedAt == nil {
			if cerr != nil {
				slog.Error("invitation accept: the accept failed and reading its outcome also failed",
					"workspace_id", inv.WorkspaceID, "user_id", user.ID, "error", err, "check_error", cerr)
			}
			if s.writeStoreMemberLimitError(w, r, inv.WorkspaceID, err) {
				return "", false
			}
			writeInternalError(w, err)
			return "", false
		}
		// Landed: the caller is a member and the invitation is accepted, so
		// the store's added (returned with a commit error) is this call's
		// outcome, and the role is the row's. Residual, accepted: if this
		// commit genuinely failed and a concurrent accept then added the member
		// and accepted the invitation, the rows read the same and the gain is
		// published twice. The event is a refetch hint and a duplicate is
		// benign (TASK-3272); a missed gain would not be.
		slog.Warn("invitation accept: the accept reported an error but it landed; reconciled to success",
			"workspace_id", inv.WorkspaceID, "user_id", user.ID, "error", err)
		role = member.Role
	}
	if added {
		// The membership IS the access. The store has committed it (with the
		// accept) before this publish.
		s.publishWorkspaceAccessChangedFromRequest(r, inv.WorkspaceID, watchevents.AccessGained, user.ID)
	}
	return role, true
}

// The refusal every accept door gives an invitation whose inviter is now
// restricted to specific collections (BUG-3634).
const (
	inviterScopeChangedCode    = "inviter_scope_changed"
	inviterScopeChangedMessage = "The person who invited you can no longer grant access to this workspace. Ask a workspace owner to invite you again."
)

// writeInvitationAccepted is the success body both accept doors answer with.
// workspace_slug and owner_username (TASK-3277, additive) let a client open
// the new workspace without a second lookup; they are empty if the workspace
// cannot be read back, which does not undo the accept. role is the role the
// caller holds, which for an existing member is not the invited one (BUG-3281).
func (s *Server) writeInvitationAccepted(w http.ResponseWriter, inv *models.WorkspaceInvitation, role string) {
	body := s.invitationAcceptedFields(inv, role)
	body["accepted"] = true
	writeJSON(w, http.StatusOK, body)
}

// invitationAcceptedFields is what every accept tells the client about the
// workspace it joined: both accept doors above, and registration with an
// invitation code (BUG-3284), which accepts in the same request. One helper so
// the three cannot drift.
func (s *Server) invitationAcceptedFields(inv *models.WorkspaceInvitation, role string) map[string]interface{} {
	body := map[string]interface{}{
		"workspace_id": inv.WorkspaceID,
		"role":         role,
	}
	if ws, err := s.store.GetWorkspaceByID(inv.WorkspaceID); err == nil && ws != nil {
		body["workspace_slug"] = ws.Slug
		body["owner_username"] = ws.OwnerUsername
	}
	return body
}

// handlePreviewInvitation returns non-consuming metadata about an invitation
// so the /join page can prefill the invited email (read-only) and pick
// register-vs-login mode. Unlike handleAcceptInvitation it never mutates
// state — no membership add, no accepted_at write.
//
// Enumeration safety: this endpoint is public (pre-auth) and reveals whether
// a code maps to a live invitation, so it is engineered against invite-code
// enumeration on two fronts:
//   - Always HTTP 200. Invalid, expired, missing, or dangling-workspace codes
//     all return the SAME {"found": false} shape — no 404/410/403 status
//     signal to distinguish "wrong code" from "valid code" (matches the
//     always-200 posture of the auth reset/verify endpoints). A genuine DB
//     fault still 500s, but that outcome is code-independent (identical for
//     every code) so it leaks nothing about which codes are valid.
//   - Rate limited. The route is wired to a dedicated per-IP limiter in
//     middleware_ratelimit.go so an attacker can't grind the code space.
//     (Codes are 128-bit random anyway — see CreateInvitation — so brute
//     force is already infeasible; the limiter is defense in depth.)
func (s *Server) handlePreviewInvitation(w http.ResponseWriter, r *http.Request) {
	code := chi.URLParam(r, "code")

	notFound := func() {
		writeJSON(w, http.StatusOK, map[string]interface{}{"found": false})
	}

	inv, err := s.store.GetInvitationByCode(code)
	if err != nil {
		// Genuine backend fault (DB down, etc.) — not a code-validity signal.
		writeInternalError(w, err)
		return
	}
	// Treat missing and expired invitations identically to an unknown code so
	// the response can't be used to probe which codes were ever real.
	if inv == nil || inv.IsExpired() {
		notFound()
		return
	}

	// A live invitation to a since-deleted workspace has nothing to join.
	ws, err := s.store.GetWorkspaceByID(inv.WorkspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if ws == nil {
		notFound()
		return
	}

	// has_account: does an account already exist for the invited address?
	// Lets the client default to login instead of register. GetUserByEmail
	// returns (nil, nil) when no such user exists.
	existingUser, err := s.store.GetUserByEmail(inv.Email)
	if err != nil {
		writeInternalError(w, err)
		return
	}

	// inviter_can_grant false: every accept door would refuse this invitation
	// with inviter_scope_changed (BUG-3770, BUG-3634), so the page says so
	// instead of offering an Accept, or a signup, that ends in that refusal.
	// Reported as found, not hidden, because the code is real and the reason
	// is one the invitee can act on.
	canGrant, err := s.store.InviterCanStillGrant(inv.ID, inv.WorkspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	// Except for the invitee who is already a member (BUG-3870): the accept
	// is their idempotent success, so the page offers it. Only their own
	// session learns that; an anonymous code holder, or anyone else signed
	// in, reads the refusal as before, so no membership leaks before auth.
	if !canGrant {
		// A token pinned to another workspace counts as signed out here
		// (BUG-3982), so it reads the refusal too.
		if u := signedInFor(r, inv.WorkspaceID); u != nil && !u.IsApp() && invitationEmailMatches(u.Email, inv.Email) {
			member, merr := s.store.IsWorkspaceMember(inv.WorkspaceID, u.ID)
			if merr != nil {
				writeInternalError(w, merr)
				return
			}
			canGrant = member
		}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"found":             true,
		"email":             inv.Email,
		"workspace_name":    ws.Name,
		"has_account":       existingUser != nil,
		"inviter_can_grant": canGrant,
	})
}

// handleGetMemberCollectionAccess returns a member's collection access mode and granted IDs.
func (s *Server) handleGetMemberCollectionAccess(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	// Only workspace owners or the user themselves can view collection access
	userID := chi.URLParam(r, "userID")
	if !requireRole(r, "owner") && currentUserID(r) != userID {
		writeForbidden(w, "forbidden", "Only workspace owners can view other members' collection access", roleGateReason(r))
		return
	}
	member, err := s.store.GetWorkspaceMember(workspaceID, userID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if member == nil {
		writeError(w, http.StatusNotFound, "not_found", "Member not found")
		return
	}

	grants, err := s.store.GetMemberCollectionAccess(workspaceID, userID)
	if err != nil {
		writeInternalError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"collection_access": member.CollectionAccess,
		"collection_ids":    grants,
	})
}

// handleSetMemberCollectionAccess updates a member's collection visibility.
// Only workspace owners can change other members' access.
func (s *Server) handleSetMemberCollectionAccess(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	if !requireRole(r, "owner") {
		writeForbidden(w, "forbidden", "Only workspace owners can manage collection access", roleGateReason(r))
		return
	}

	userID := chi.URLParam(r, "userID")
	member, err := s.store.GetWorkspaceMember(workspaceID, userID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if member == nil {
		writeError(w, http.StatusNotFound, "not_found", "Member not found")
		return
	}

	var input struct {
		Mode          string   `json:"mode"`           // "all" or "specific"
		CollectionIDs []string `json:"collection_ids"` // only for "specific"
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}

	if input.Mode != "all" && input.Mode != "specific" {
		writeError(w, http.StatusBadRequest, "validation_error", "Mode must be 'all' or 'specific'")
		return
	}

	if !s.requireCallerCanSetCollectionAccess(w, r, workspaceID, input.Mode, input.CollectionIDs) {
		return
	}

	if err := s.store.SetMemberCollectionAccess(workspaceID, userID, input.Mode, input.CollectionIDs); err != nil {
		writeInternalError(w, err)
		return
	}
	// TASK-3365: their live connections re-check now.
	s.invalidateUserAccess(userID)

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"collection_access": input.Mode,
		"collection_ids":    input.CollectionIDs,
	})
}

// requireCallerCanSetCollectionAccess denies a restricted caller (their own
// collection_access is "specific") from using this endpoint to escalate
// beyond their own visibility (BUG-1925). requireRole(r, "owner") above only
// checks WORKSPACE ROLE; member_collection_access has no role exclusion
// (BUG-1920), so a workspace-role "owner" can independently be restricted,
// and without this guard they could PATCH themselves (or another member,
// including one they can't see) to mode="all" or into a hidden collection,
// bypassing the entire BUG-1917/1918/1920/1921 family plus the BUG-1922
// export gate in one authenticated request. Unrestricted callers (mode
// "all", or admin) are untouched — visibleCollectionIDs returns nil for
// them and this is a no-op.
//
// A restricted caller may never grant mode="all" to ANY target (self or
// another member) — that would hand out unrestricted access this caller
// doesn't have themselves. For mode="specific", every requested collection
// ID must be within the caller's own visible set, checked against
// isCollectionVisible's semantics.
//
// The membership check narrows to guestResourceFilter's fullCollIDs
// (the strict, full-access-only set) rather than the raw nav-lenient
// visibleCollectionIDs whenever the caller holds any item-level grants —
// mirroring requireCollectionFullyVisible (BUG-1920). Without
// this narrowing, a restricted caller with only an item-level grant into a
// collection could designate that collection as a mode="specific" target,
// minting themselves (or another member) full collection-wide
// member_collection_access from a single-item grant.
//
// Hidden-collection-ID failures return 404 (not 403), matching the rest of
// the visibility family's hidden-resource convention (e.g. share-links) so
// the response doesn't confirm the collection's existence. The mode="all"
// rejection returns 403 since there's no resource identity to hide.
func (s *Server) requireCallerCanSetCollectionAccess(w http.ResponseWriter, r *http.Request, workspaceID, mode string, collectionIDs []string) bool {
	callerVisibleIDs, err := s.visibleCollectionIDs(r, workspaceID)
	if err != nil {
		writeInternalError(w, err)
		return false
	}
	if callerVisibleIDs == nil {
		// Unrestricted caller (mode "all", or admin) — full power, no change.
		return true
	}

	if mode == "all" {
		writeError(w, http.StatusForbidden, "forbidden", "Restricted members cannot grant unrestricted collection access")
		return false
	}

	checkIDs := callerVisibleIDs
	fullCollIDs, grantedItemIDs, gErr := s.guestResourceFilter(r, workspaceID)
	if gErr != nil {
		writeInternalError(w, gErr)
		return false
	}
	if len(grantedItemIDs) > 0 {
		checkIDs = fullCollIDs
	}

	for _, id := range collectionIDs {
		if !isCollectionVisible(id, checkIDs) {
			writeError(w, http.StatusNotFound, "not_found", "Collection not found")
			return false
		}
	}
	return true
}

// requireKnownWorkspaceRole answers 400 and returns false unless role is one
// the workspace_members and workspace_invitations CHECK constraints accept.
// Both doors that take a role from the caller (invite and role change) call
// it, so neither reaches the constraint (BUG-3355, BUG-3861).
func requireKnownWorkspaceRole(w http.ResponseWriter, role string) bool {
	switch role {
	case "owner", "editor", "viewer":
		return true
	}
	writeError(w, http.StatusBadRequest, "bad_request", "role must be owner, editor or viewer")
	return false
}
