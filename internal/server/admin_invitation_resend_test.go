package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestAdminResendAndAdminInviterAuthority(t *testing.T) {
	t.Setenv("PAD_DISABLE_RATE_LIMITS", "1")

	t.Run("admin resend of owner invitation keeps owner as inviter, emails owner name, audits admin, and can be accepted", func(t *testing.T) {
		srv := testServer(t)
		sender, mails := newMailSink(t)
		srv.baseURL = "https://pad.example.test"
		srv.SetEmailSender(sender)

		owner, err := srv.store.CreateUser(models.UserCreate{
			Email: "owner-s5@example.test", Name: "Alice Owner", Password: "correct-horse-battery-staple", Role: "member",
		})
		if err != nil {
			t.Fatalf("create owner: %v", err)
		}
		admin, err := srv.store.CreateUser(models.UserCreate{
			Email: "admin-s5@example.test", Name: "Bob PlatformAdmin", Password: "correct-horse-battery-staple", Role: "admin",
		})
		if err != nil {
			t.Fatalf("create admin: %v", err)
		}
		invitee, err := srv.store.CreateUser(models.UserCreate{
			Email: "invitee-s5@example.test", Name: "Carol Invitee", Password: "correct-horse-battery-staple", Role: "member",
		})
		if err != nil {
			t.Fatalf("create invitee: %v", err)
		}
		ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Resend WS", OwnerID: owner.ID})
		if err != nil {
			t.Fatalf("create ws: %v", err)
		}
		if err := srv.store.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
			t.Fatalf("add owner: %v", err)
		}

		oldInv, err := srv.store.CreateInvitation(ws.ID, invitee.Email, "editor", owner.ID)
		if err != nil {
			t.Fatalf("create invitation: %v", err)
		}

		adminSess, err := srv.store.CreateSession(admin.ID, "web-test", "192.0.2.1", "", webSessionTTL)
		if err != nil {
			t.Fatalf("admin sess: %v", err)
		}
		inviteeSess, err := srv.store.CreateSession(invitee.ID, "web-test", "192.0.2.1", "", webSessionTTL)
		if err != nil {
			t.Fatalf("invitee sess: %v", err)
		}

		rr := doRequestWithCookie(srv, http.MethodPost, "/api/v1/admin/invitations/"+oldInv.ID+"/resend", nil, adminSess)
		if rr.Code != http.StatusOK {
			t.Fatalf("admin resend: status=%d body=%s", rr.Code, rr.Body.String())
		}

		// Email names the original inviter (Alice Owner), never the admin (Bob PlatformAdmin).
		mail := waitMail(t, mails)
		if !strings.Contains(mail.body, "Alice Owner") {
			t.Errorf("resend email missing original inviter name 'Alice Owner': %s", mail.body)
		}
		if strings.Contains(mail.body, "Bob PlatformAdmin") {
			t.Errorf("resend email leaked admin name 'Bob PlatformAdmin': %s", mail.body)
		}

		// Stored new invitation records owner.ID as invited_by, NOT admin.ID.
		pending, err := srv.store.ListPendingInvitationsAdmin(invitee.Email)
		if err != nil || len(pending) != 1 {
			t.Fatalf("ListPendingInvitationsAdmin: got %+v err=%v", pending, err)
		}
		if pending[0].InvitedByID != owner.ID {
			t.Errorf("resent invitation invited_by = %q, want owner %q (admin=%q)", pending[0].InvitedByID, owner.ID, admin.ID)
		}

		// Audit row still names the admin as actor/user_id.
		auditRR := doRequestWithCookie(srv, http.MethodGet, "/api/v1/audit-log?action=member_invited&limit=10", nil, adminSess)
		if auditRR.Code != http.StatusOK {
			t.Fatalf("GET /audit-log: %d %s", auditRR.Code, auditRR.Body.String())
		}
		var auditRows []models.Activity
		if err := json.Unmarshal(auditRR.Body.Bytes(), &auditRows); err != nil {
			t.Fatalf("unmarshal audit: %v", err)
		}
		foundAdminAudit := false
		for _, a := range auditRows {
			if a.UserID == admin.ID && strings.Contains(a.Metadata, `"resend":"true"`) {
				foundAdminAudit = true
			}
		}
		if !foundAdminAudit {
			t.Errorf("audit log missing member_invited resend row for admin %q: %+v", admin.ID, auditRows)
		}

		// Invitee can still accept the resent invitation!
		accRR := doRequestWithCookie(srv, http.MethodPost, "/api/v1/me/invitations/"+pending[0].ID+"/accept", nil, inviteeSess)
		if accRR.Code != http.StatusOK {
			t.Fatalf("accept resent invitation: status=%d body=%s", accRR.Code, accRR.Body.String())
		}
	})

	t.Run("admin resend with no inviter name emails Someone", func(t *testing.T) {
		srv := testServer(t)
		sender, mails := newMailSink(t)
		srv.baseURL = "https://pad.example.test"
		srv.SetEmailSender(sender)

		owner, err := srv.store.CreateUser(models.UserCreate{
			Email: "owner-noinv@example.test", Name: "", Password: "correct-horse-battery-staple", Role: "member",
		})
		if err != nil {
			t.Fatalf("create owner: %v", err)
		}
		admin, err := srv.store.CreateUser(models.UserCreate{
			Email: "admin-noinv@example.test", Name: "Secret AdminName", Password: "correct-horse-battery-staple", Role: "admin",
		})
		if err != nil {
			t.Fatalf("create admin: %v", err)
		}
		ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "NoInv WS", OwnerID: owner.ID})
		if err != nil {
			t.Fatalf("create ws: %v", err)
		}
		if err := srv.store.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
			t.Fatalf("add owner: %v", err)
		}
		inv, err := srv.store.CreateInvitation(ws.ID, "guest-noinv@example.test", "editor", owner.ID)
		if err != nil {
			t.Fatalf("create invitation: %v", err)
		}
		adminSess, err := srv.store.CreateSession(admin.ID, "web-test", "192.0.2.1", "", webSessionTTL)
		if err != nil {
			t.Fatalf("admin sess: %v", err)
		}

		rr := doRequestWithCookie(srv, http.MethodPost, "/api/v1/admin/invitations/"+inv.ID+"/resend", nil, adminSess)
		if rr.Code != http.StatusOK {
			t.Fatalf("resend with no inviter name: %d %s", rr.Code, rr.Body.String())
		}
		mail := waitMail(t, mails)
		if !strings.Contains(mail.body, "Someone") {
			t.Errorf("resend email missing 'Someone': %s", mail.body)
		}
		if strings.Contains(mail.body, "Secret AdminName") {
			t.Errorf("resend email leaked admin name: %s", mail.body)
		}
	})

	t.Run("invitation from non-owner platform admin cannot be accepted", func(t *testing.T) {
		srv := testServer(t)
		owner, err := srv.store.CreateUser(models.UserCreate{
			Email: "owner-adm@example.test", Name: "Owner Adm", Password: "correct-horse-battery-staple", Role: "member",
		})
		if err != nil {
			t.Fatalf("create owner: %v", err)
		}
		admin, err := srv.store.CreateUser(models.UserCreate{
			Email: "admin-nonowner@example.test", Name: "NonOwner Admin", Password: "correct-horse-battery-staple", Role: "admin",
		})
		if err != nil {
			t.Fatalf("create admin: %v", err)
		}
		invitee, err := srv.store.CreateUser(models.UserCreate{
			Email: "invitee-adm@example.test", Name: "Invitee Adm", Password: "correct-horse-battery-staple", Role: "member",
		})
		if err != nil {
			t.Fatalf("create invitee: %v", err)
		}
		ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "AdmInv WS", OwnerID: owner.ID})
		if err != nil {
			t.Fatalf("create ws: %v", err)
		}
		if err := srv.store.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
			t.Fatalf("add owner: %v", err)
		}

		// Invitation recorded with non-owner platform admin as invited_by.
		inv, err := srv.store.CreateInvitation(ws.ID, invitee.Email, "editor", admin.ID)
		if err != nil {
			t.Fatalf("create invitation by non-owner admin: %v", err)
		}

		canGrant, err := srv.store.InviterCanStillGrant(inv.ID, ws.ID)
		if err != nil {
			t.Fatalf("InviterCanStillGrant: %v", err)
		}
		if canGrant {
			t.Fatal("InviterCanStillGrant returned true for non-owner platform admin, want false")
		}

		inviteeSess, err := srv.store.CreateSession(invitee.ID, "web-test", "192.0.2.1", "", webSessionTTL)
		if err != nil {
			t.Fatalf("invitee sess: %v", err)
		}
		rr := doRequestWithCookie(srv, http.MethodPost, "/api/v1/invitations/"+inv.Code+"/accept", nil, inviteeSess)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("accept invitation from non-owner admin by code: status=%d body=%s, want 403", rr.Code, rr.Body.String())
		}
		rr = doRequestWithCookie(srv, http.MethodPost, "/api/v1/me/invitations/"+inv.ID+"/accept", nil, inviteeSess)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("accept invitation from non-owner admin by id: status=%d body=%s, want 403", rr.Code, rr.Body.String())
		}
	})

	t.Run("admin resend refused with 409 inviter_cannot_grant when original inviter lost authority, leaving old invitation untouched", func(t *testing.T) {
		srv := testServer(t)
		owner, err := srv.store.CreateUser(models.UserCreate{
			Email: "owner-lost@example.test", Name: "Owner Lost", Password: "correct-horse-battery-staple", Role: "member",
		})
		if err != nil {
			t.Fatalf("create owner: %v", err)
		}
		coOwner, err := srv.store.CreateUser(models.UserCreate{
			Email: "coowner-lost@example.test", Name: "CoOwner Lost", Password: "correct-horse-battery-staple", Role: "member",
		})
		if err != nil {
			t.Fatalf("create coOwner: %v", err)
		}
		admin, err := srv.store.CreateUser(models.UserCreate{
			Email: "admin-lost@example.test", Name: "Admin Lost", Password: "correct-horse-battery-staple", Role: "admin",
		})
		if err != nil {
			t.Fatalf("create admin: %v", err)
		}
		invitee, err := srv.store.CreateUser(models.UserCreate{
			Email: "invitee-lost@example.test", Name: "Invitee Lost", Password: "correct-horse-battery-staple", Role: "member",
		})
		if err != nil {
			t.Fatalf("create invitee: %v", err)
		}
		ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Lost WS", OwnerID: owner.ID})
		if err != nil {
			t.Fatalf("create ws: %v", err)
		}
		if err := srv.store.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
			t.Fatalf("add owner: %v", err)
		}
		if err := srv.store.AddWorkspaceMember(ws.ID, coOwner.ID, "owner"); err != nil {
			t.Fatalf("add coOwner: %v", err)
		}

		inv, err := srv.store.CreateInvitation(ws.ID, invitee.Email, "editor", coOwner.ID)
		if err != nil {
			t.Fatalf("create invitation: %v", err)
		}

		// Demote coOwner to editor so they can no longer grant.
		if err := srv.store.UpdateWorkspaceMemberRole(ws.ID, coOwner.ID, "editor"); err != nil {
			t.Fatalf("demote coOwner: %v", err)
		}

		adminSess, err := srv.store.CreateSession(admin.ID, "web-test", "192.0.2.1", "", webSessionTTL)
		if err != nil {
			t.Fatalf("admin sess: %v", err)
		}

		rr := doRequestWithCookie(srv, http.MethodPost, "/api/v1/admin/invitations/"+inv.ID+"/resend", nil, adminSess)
		if rr.Code != http.StatusConflict {
			t.Fatalf("resend when inviter cannot grant: status=%d body=%s, want 409", rr.Code, rr.Body.String())
		}
		var errResp struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		parseJSON(t, rr, &errResp)
		if errResp.Error.Code != "inviter_cannot_grant" {
			t.Errorf("error code = %q, want inviter_cannot_grant", errResp.Error.Code)
		}
		const wantMsg = "The person who sent this invitation can no longer invite people to this workspace. An owner needs to send a new one."
		if errResp.Error.Message != wantMsg {
			t.Errorf("error message = %q, want %q", errResp.Error.Message, wantMsg)
		}

		// Old invitation row is untouched and its code still resolves identically.
		stillThere, err := srv.store.GetInvitation(inv.ID)
		if err != nil || stillThere == nil || stillThere.AcceptedAt != nil {
			t.Fatalf("old invitation was altered after refused resend: %+v err=%v", stillThere, err)
		}
		byCode, err := srv.store.GetInvitationByCode(inv.Code)
		if err != nil || byCode == nil || byCode.ID != inv.ID {
			t.Fatalf("old code no longer resolves to old invitation: %+v err=%v", byCode, err)
		}

		// Re-promoting coOwner restores the old code to working, proving the old code was left intact!
		if err := srv.store.UpdateWorkspaceMemberRole(ws.ID, coOwner.ID, "owner"); err != nil {
			t.Fatalf("re-promote coOwner: %v", err)
		}
		inviteeSess, err := srv.store.CreateSession(invitee.ID, "web-test", "192.0.2.1", "", webSessionTTL)
		if err != nil {
			t.Fatalf("invitee sess: %v", err)
		}
		accRR := doRequestWithCookie(srv, http.MethodPost, "/api/v1/invitations/"+inv.Code+"/accept", nil, inviteeSess)
		if accRR.Code != http.StatusOK {
			t.Fatalf("old code should work again once inviter is restored: status=%d body=%s", accRR.Code, accRR.Body.String())
		}
	})
}

// A disabled original sender answers like any sender who can no longer invite.
// It must not read as the admin's own account being disabled.
func TestAdminResendInvitation_DisabledInviter(t *testing.T) {
	srv := testServer(t)
	mk := func(email, role string) *models.User {
		t.Helper()
		u, err := srv.store.CreateUser(models.UserCreate{
			Email: email, Name: email, Password: "correct-horse-battery-staple", Role: role,
		})
		if err != nil {
			t.Fatalf("create %s: %v", email, err)
		}
		return u
	}
	owner := mk("owner-dis@example.test", "member")
	coOwner := mk("coowner-dis@example.test", "member")
	admin := mk("admin-dis@example.test", "admin")
	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Disabled WS", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("create ws: %v", err)
	}
	for _, u := range []*models.User{owner, coOwner} {
		if err := srv.store.AddWorkspaceMember(ws.ID, u.ID, "owner"); err != nil {
			t.Fatalf("add owner: %v", err)
		}
	}
	inv, err := srv.store.CreateInvitation(ws.ID, "invitee-dis@example.test", "editor", coOwner.ID)
	if err != nil {
		t.Fatalf("create invitation: %v", err)
	}
	if err := srv.store.DisableUserAndRevokeAccess(coOwner.ID); err != nil {
		t.Fatalf("disable: %v", err)
	}
	sess, err := srv.store.CreateSession(admin.ID, "web-test", "192.0.2.1", "", webSessionTTL)
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	rr := doRequestWithCookie(srv, http.MethodPost, "/api/v1/admin/invitations/"+inv.ID+"/resend", nil, sess)
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), `"inviter_cannot_grant"`) {
		t.Fatalf("resend = %d %s, want 409 inviter_cannot_grant", rr.Code, rr.Body.String())
	}
	if got, err := srv.store.GetInvitation(inv.ID); err != nil || got == nil {
		t.Fatalf("old invitation is gone after a refused resend: %+v err=%v", got, err)
	}
}
