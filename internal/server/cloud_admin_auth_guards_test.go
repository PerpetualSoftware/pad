package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

func TestCloudAdminResetPassword_NoEmailRefused409(t *testing.T) {
	t.Setenv("PAD_DISABLE_RATE_LIMITS", "1")

	t.Run("cloud without email returns 409 and changes nothing", func(t *testing.T) {
		srv := testServer(t)
		adminToken := bootstrapFirstUser(t, srv, "admin-rp@pad.test", "Admin")
		srv.cloudMode = true

		target, err := srv.store.CreateUser(models.UserCreate{
			Email:    "victim-rp@pad.test",
			Name:     "Victim",
			Password: "original-password-1234",
			Role:     "member",
		})
		if err != nil {
			t.Fatalf("create target: %v", err)
		}
		targetSess, err := srv.store.CreateSession(target.ID, "web-test", "192.0.2.1", "", webSessionTTL)
		if err != nil {
			t.Fatalf("create target session: %v", err)
		}

		rr := doRequestWithCookie(srv, http.MethodPost, "/api/v1/admin/users/"+target.ID+"/reset-password", nil, adminToken)
		if rr.Code != http.StatusConflict {
			t.Fatalf("cloud reset-password without email: status=%d body=%s, want 409", rr.Code, rr.Body.String())
		}
		var errResp struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		parseJSON(t, rr, &errResp)
		if errResp.Error.Code != "email_not_configured" {
			t.Errorf("error code = %q, want email_not_configured", errResp.Error.Code)
		}
		if errResp.Error.Message != "Email is not configured, so a reset link cannot be sent." {
			t.Errorf("error message = %q, want exact message", errResp.Error.Message)
		}

		// Target's existing session must still be live.
		meRR := doRequestWithCookie(srv, http.MethodGet, "/api/v1/auth/me", nil, targetSess)
		if meRR.Code != http.StatusOK {
			t.Fatalf("target session was ended on refused reset: status=%d body=%s", meRR.Code, meRR.Body.String())
		}

		// Target's original password must still sign in.
		loginRR := doRequest(srv, http.MethodPost, "/api/v1/auth/login", map[string]string{
			"email":    target.Email,
			"password": "original-password-1234",
		})
		if loginRR.Code != http.StatusOK {
			t.Fatalf("target password changed on refused reset: status=%d body=%s", loginRR.Code, loginRR.Body.String())
		}
	})

	t.Run("self-hosted without email still returns temporary password", func(t *testing.T) {
		srv := testServer(t)
		adminToken := bootstrapFirstUser(t, srv, "admin-sh-rp@pad.test", "Admin")

		target, err := srv.store.CreateUser(models.UserCreate{
			Email:    "victim-sh-rp@pad.test",
			Name:     "Victim SH",
			Password: "original-password-1234",
			Role:     "member",
		})
		if err != nil {
			t.Fatalf("create target: %v", err)
		}
		targetSess, err := srv.store.CreateSession(target.ID, "web-test", "192.0.2.1", "", webSessionTTL)
		if err != nil {
			t.Fatalf("create target session: %v", err)
		}

		rr := doRequestWithCookie(srv, http.MethodPost, "/api/v1/admin/users/"+target.ID+"/reset-password", nil, adminToken)
		if rr.Code != http.StatusOK {
			t.Fatalf("self-hosted reset-password without email: status=%d body=%s, want 200", rr.Code, rr.Body.String())
		}
		var resp struct {
			Method       string `json:"method"`
			TempPassword string `json:"temp_password"`
		}
		parseJSON(t, rr, &resp)
		if resp.Method != "temporary_password" || resp.TempPassword == "" {
			t.Fatalf("unexpected self-hosted reset response: %+v", resp)
		}
		// Existing session invalidated on self-hosted.
		meRR := doRequestWithCookie(srv, http.MethodGet, "/api/v1/auth/me", nil, targetSess)
		if meRR.Code != http.StatusUnauthorized {
			t.Fatalf("self-hosted target session should be invalidated, got %d", meRR.Code)
		}
	})
}

func TestCloudAdminVerifyEmailAndRegister_CannotBypassVerification(t *testing.T) {
	t.Setenv("PAD_DISABLE_RATE_LIMITS", "1")

	t.Run("cloud: admin register and verify-email stay unverified until email link is used", func(t *testing.T) {
		srv, mails := newCloudEmailServer(t)

		admin, err := srv.store.GetUserByEmail("admin@pad.test")
		if err != nil || admin == nil {
			t.Fatalf("get admin: %v", err)
		}
		adminSess, err := srv.store.CreateSession(admin.ID, "web-test", "192.0.2.1", "", webSessionTTL)
		if err != nil {
			t.Fatalf("admin sess: %v", err)
		}

		owner, err := srv.store.CreateUser(models.UserCreate{
			Email: "owner-v3@pad.test", Name: "Owner V3", Password: "correct-horse-battery-staple", Role: "member",
		})
		if err != nil {
			t.Fatalf("create owner: %v", err)
		}
		ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Verify3 WS", OwnerID: owner.ID})
		if err != nil {
			t.Fatalf("create ws: %v", err)
		}
		if err := srv.store.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
			t.Fatalf("add owner: %v", err)
		}
		coll, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{Name: "Tasks", Slug: "tasks", Prefix: "TASK", Schema: `{"fields":[]}`})
		if err != nil {
			t.Fatalf("create coll: %v", err)
		}
		item, err := srv.store.CreateItem(ws.ID, coll.ID, models.ItemCreate{Title: "Restricted Secret Item"})
		if err != nil {
			t.Fatalf("create item: %v", err)
		}

		const targetEmail = "invitee-v3@pad.test"
		const targetPass = "correct-horse-battery-staple"

		// Owner invites targetEmail (no account yet) and creates an email-restricted share link.
		inv, err := srv.store.CreateInvitation(ws.ID, targetEmail, "editor", owner.ID)
		if err != nil {
			t.Fatalf("create invitation: %v", err)
		}
		link, err := srv.store.CreateShareLink(ws.ID, "item", item.ID, "view", owner.ID, &store.ShareLinkOptions{
			RequireAuth:     true,
			RestrictToEmail: targetEmail,
		})
		if err != nil {
			t.Fatalf("create share link: %v", err)
		}

		// Admin registers targetEmail via POST /api/v1/auth/register.
		rr := doRequestWithCookie(srv, http.MethodPost, "/api/v1/auth/register", map[string]string{
			"email":    targetEmail,
			"name":     "Invitee V3",
			"password": targetPass,
		}, adminSess)
		if rr.Code != http.StatusCreated {
			t.Fatalf("admin register: status=%d body=%s", rr.Code, rr.Body.String())
		}
		var regResp struct {
			User struct {
				ID            string `json:"id"`
				EmailVerified bool   `json:"email_verified"`
			} `json:"user"`
		}
		parseJSON(t, rr, &regResp)
		if regResp.User.EmailVerified {
			t.Fatal("admin-registered user on Cloud must start unverified")
		}
		regMail := waitMail(t, mails)
		if regMail.to != targetEmail {
			t.Fatalf("register verification email sent to %q, want %q", regMail.to, targetEmail)
		}
		firstToken := extractVerifyToken(t, regMail)

		// Admin calls POST /api/v1/admin/users/{id}/verify-email: must resend email and NOT mark verified.
		rr = doRequestWithCookie(srv, http.MethodPost, "/api/v1/admin/users/"+regResp.User.ID+"/verify-email", nil, adminSess)
		if rr.Code != http.StatusOK {
			t.Fatalf("admin verify-email on Cloud: status=%d body=%s", rr.Code, rr.Body.String())
		}
		var verResp struct {
			OK      bool   `json:"ok"`
			Message string `json:"message"`
		}
		parseJSON(t, rr, &verResp)
		if !verResp.OK || verResp.Message != "Verification email sent" {
			t.Fatalf("admin verify-email response = %+v, want {OK:true Message:\"Verification email sent\"}", verResp)
		}
		resendMail := waitMail(t, mails)
		secondToken := extractVerifyToken(t, resendMail)

		// Confirm target is STILL unverified in DB.
		stored, err := srv.store.GetUser(regResp.User.ID)
		if err != nil || stored == nil {
			t.Fatalf("GetUser: %v", err)
		}
		if stored.IsEmailVerified() {
			t.Fatal("admin verify-email on Cloud must NOT mark the user verified")
		}

		// Admin cannot learn the invitation code or proof from the admin invitations list.
		adminInvRR := doRequestWithCookie(srv, http.MethodGet, "/api/v1/admin/invitations", nil, adminSess)
		if adminInvRR.Code != http.StatusOK {
			t.Fatalf("GET /admin/invitations: %d %s", adminInvRR.Code, adminInvRR.Body.String())
		}
		if strings.Contains(adminInvRR.Body.String(), inv.Code) || (inv.Proof != "" && strings.Contains(adminInvRR.Body.String(), inv.Proof)) {
			t.Fatalf("GET /admin/invitations exposed invitation code or proof")
		}

		// Sign in as target user and attempt to list/accept invitation by ID and open email-restricted share.
		targetSess, err := srv.store.CreateSession(stored.ID, "web-test", "192.0.2.1", "", webSessionTTL)
		if err != nil {
			t.Fatalf("create target session: %v", err)
		}

		rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/me/invitations", nil, targetSess)
		if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), inv.ID) {
			t.Fatalf("unverified user saw invitation in /me/invitations: status=%d body=%s", rr.Code, rr.Body.String())
		}
		rr = doRequestWithCookie(srv, http.MethodPost, "/api/v1/me/invitations/"+inv.ID+"/accept", nil, targetSess)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("unverified user accepted invitation by ID: status=%d body=%s, want 403", rr.Code, rr.Body.String())
		}
		rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/s/"+link.Token, nil, targetSess)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("unverified user opened email-restricted share: status=%d body=%s, want 403", rr.Code, rr.Body.String())
		}

		// Audit log recorded email_verification_resent_by_admin, NOT email_verified_by_admin.
		rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/audit-log?limit=50", nil, adminSess)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET /audit-log: %d %s", rr.Code, rr.Body.String())
		}
		var auditRows []models.Activity
		if err := json.Unmarshal(rr.Body.Bytes(), &auditRows); err != nil {
			t.Fatalf("unmarshal audit log: %v", err)
		}
		foundResent := false
		for _, a := range auditRows {
			if a.Action == "email_verification_resent_by_admin" && strings.Contains(a.Metadata, regResp.User.ID) {
				foundResent = true
			}
			if a.Action == models.ActionEmailVerifiedByAdmin {
				t.Errorf("audit log unexpectedly contains %s on Cloud", models.ActionEmailVerifiedByAdmin)
			}
		}
		if !foundResent {
			t.Errorf("audit log missing email_verification_resent_by_admin for %s", regResp.User.ID)
		}

		// Token rules from handleResendVerification: firstToken was burned when admin resent.
		rr = doRequestWithCookie(srv, http.MethodPost, "/api/v1/auth/verify-email", map[string]string{"token": firstToken}, targetSess)
		if rr.Code == http.StatusOK {
			t.Fatalf("first verification token should have been invalidated by resend")
		}

		// Using the link from the resent email verifies the account and unblocks share + invitation!
		rr = doRequestWithCookie(srv, http.MethodPost, "/api/v1/auth/verify-email", map[string]string{"token": secondToken}, targetSess)
		if rr.Code != http.StatusOK {
			t.Fatalf("verify-email with resent token: status=%d body=%s", rr.Code, rr.Body.String())
		}
		rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/s/"+link.Token, nil, targetSess)
		if rr.Code != http.StatusOK {
			t.Fatalf("verified user opening share: status=%d body=%s, want 200", rr.Code, rr.Body.String())
		}
		rr = doRequestWithCookie(srv, http.MethodPost, "/api/v1/me/invitations/"+inv.ID+"/accept", nil, targetSess)
		if rr.Code != http.StatusOK {
			t.Fatalf("verified user accepting invitation by ID: status=%d body=%s, want 200", rr.Code, rr.Body.String())
		}

		// Already-verified user answers as today.
		rr = doRequestWithCookie(srv, http.MethodPost, "/api/v1/admin/users/"+regResp.User.ID+"/verify-email", nil, adminSess)
		if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "already verified") {
			t.Fatalf("already verified on Cloud: status=%d body=%s", rr.Code, rr.Body.String())
		}
	})

	t.Run("cloud without email refuses admin register and creates nothing", func(t *testing.T) {
		srv := testServer(t)
		adminSess := bootstrapFirstUser(t, srv, "admin-noemail-reg@pad.test", "Admin")
		srv.cloudMode = true

		rr := doRequestWithCookie(srv, http.MethodPost, "/api/v1/auth/register", map[string]string{
			"email": "stranded@pad.test", "name": "Stranded", "password": "correct-horse-battery-staple",
		}, adminSess)
		if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "email_not_configured") {
			t.Fatalf("cloud admin register without email: status=%d body=%s, want 409 email_not_configured", rr.Code, rr.Body.String())
		}
		stored, err := srv.store.GetUserByEmail("stranded@pad.test")
		if err != nil || stored != nil {
			t.Fatalf("a refused admin register created an account: %+v err=%v", stored, err)
		}
	})

	t.Run("cloud without email returns 409 email_not_configured on admin verify-email", func(t *testing.T) {
		srv := testServer(t)
		adminSess := bootstrapFirstUser(t, srv, "admin-noemail@pad.test", "Admin")
		srv.cloudMode = true

		unverified, err := srv.store.CreateUser(models.UserCreate{
			Email: "unver-noemail@pad.test", Name: "Unver", Password: "correct-horse-battery-staple", Role: "member", Unverified: true,
		})
		if err != nil {
			t.Fatalf("create unverified: %v", err)
		}
		rr := doRequestWithCookie(srv, http.MethodPost, "/api/v1/admin/users/"+unverified.ID+"/verify-email", nil, adminSess)
		if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "email_not_configured") {
			t.Fatalf("cloud verify-email without email: status=%d body=%s, want 409 email_not_configured", rr.Code, rr.Body.String())
		}
		stored, err := srv.store.GetUser(unverified.ID)
		if err != nil || stored == nil || stored.IsEmailVerified() {
			t.Fatalf("user should remain unverified: stored=%+v err=%v", stored, err)
		}
	})

	t.Run("self-hosted: admin register and verify-email behave as before", func(t *testing.T) {
		srv := testServer(t)
		adminSess := bootstrapFirstUser(t, srv, "admin-sh@pad.test", "Admin SH")

		owner, err := srv.store.CreateUser(models.UserCreate{
			Email: "owner-sh@pad.test", Name: "Owner SH", Password: "correct-horse-battery-staple", Role: "member",
		})
		if err != nil {
			t.Fatalf("create owner: %v", err)
		}
		ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "SH WS", OwnerID: owner.ID})
		if err != nil {
			t.Fatalf("create ws: %v", err)
		}
		if err := srv.store.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
			t.Fatalf("add owner: %v", err)
		}
		coll, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{Name: "Tasks", Slug: "tasks", Prefix: "TASK", Schema: `{"fields":[]}`})
		if err != nil {
			t.Fatalf("create coll: %v", err)
		}
		item, err := srv.store.CreateItem(ws.ID, coll.ID, models.ItemCreate{Title: "SH Shared Item"})
		if err != nil {
			t.Fatalf("create item: %v", err)
		}

		const targetEmail = "invitee-sh@pad.test"
		inv, err := srv.store.CreateInvitation(ws.ID, targetEmail, "editor", owner.ID)
		if err != nil {
			t.Fatalf("create invitation: %v", err)
		}
		link, err := srv.store.CreateShareLink(ws.ID, "item", item.ID, "view", owner.ID, &store.ShareLinkOptions{
			RequireAuth:     true,
			RestrictToEmail: targetEmail,
		})
		if err != nil {
			t.Fatalf("create share link: %v", err)
		}

		// Admin registers on self-hosted -> stored verified immediately.
		rr := doRequestWithCookie(srv, http.MethodPost, "/api/v1/auth/register", map[string]string{
			"email":    targetEmail,
			"name":     "Invitee SH",
			"password": "correct-horse-battery-staple",
		}, adminSess)
		if rr.Code != http.StatusCreated {
			t.Fatalf("self-hosted admin register: %d %s", rr.Code, rr.Body.String())
		}
		var regResp struct {
			User struct {
				ID            string `json:"id"`
				EmailVerified bool   `json:"email_verified"`
			} `json:"user"`
		}
		parseJSON(t, rr, &regResp)
		if !regResp.User.EmailVerified {
			t.Fatal("self-hosted admin-registered user should start verified")
		}

		targetSess, err := srv.store.CreateSession(regResp.User.ID, "web-test", "192.0.2.1", "", 24*time.Hour)
		if err != nil {
			t.Fatalf("create session: %v", err)
		}
		rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/s/"+link.Token, nil, targetSess)
		if rr.Code != http.StatusOK {
			t.Fatalf("self-hosted verified user opening share: %d %s", rr.Code, rr.Body.String())
		}
		rr = doRequestWithCookie(srv, http.MethodPost, "/api/v1/me/invitations/"+inv.ID+"/accept", nil, targetSess)
		if rr.Code != http.StatusOK {
			t.Fatalf("self-hosted verified user accepting invitation: %d %s", rr.Code, rr.Body.String())
		}

		// Self-hosted admin verify-email still force-verifies an unverified user.
		unver, err := srv.store.CreateUser(models.UserCreate{
			Email: "unver-sh@pad.test", Name: "Unver SH", Password: "correct-horse-battery-staple", Role: "member", Unverified: true,
		})
		if err != nil {
			t.Fatalf("create unver: %v", err)
		}
		rr = doRequestWithCookie(srv, http.MethodPost, "/api/v1/admin/users/"+unver.ID+"/verify-email", nil, adminSess)
		if rr.Code != http.StatusOK {
			t.Fatalf("self-hosted admin verify-email: %d %s", rr.Code, rr.Body.String())
		}
		stored, err := srv.store.GetUser(unver.ID)
		if err != nil || stored == nil || !stored.IsEmailVerified() {
			t.Fatalf("self-hosted admin verify-email should mark verified")
		}
	})
}
