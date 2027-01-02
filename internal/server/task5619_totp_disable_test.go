package server

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

// Turning 2FA off on an account with a password takes the password and a
// second proof.

func task5619Disable(proof map[string]any) map[string]any {
	body := map[string]any{"password": passkeyTestPassword}
	for k, v := range proof {
		body[k] = v
	}
	return body
}

// task5619Factor is the factor the audit log names for the account's 2FA-off
// row.
func task5619Factor(t *testing.T, a *passkeyAccount) string {
	t.Helper()
	var raw string
	if err := a.srv.store.DB().QueryRow(a.srv.store.D().Rebind(`SELECT metadata FROM activities WHERE user_id = ? AND action = 'totp_disabled'`), a.user.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var meta struct {
		Factor string `json:"factor"`
	}
	if err := json.Unmarshal([]byte(filterAdminActivityMetadata("totp_disabled", raw)), &meta); err != nil {
		t.Fatal(err)
	}
	return meta.Factor
}

func task5619RecoveryCode(t *testing.T, a *passkeyAccount) string {
	t.Helper()
	const code = "ABCDEFGHIJKLMNOP"
	passkeyExec(t, a.srv, `UPDATE users SET recovery_codes = ? WHERE id = ?`, strings.Join(hashRecoveryCodes([]string{code}), "\n"), a.user.ID)
	return code
}

func TestTask5619PasswordAloneIsNotEnough(t *testing.T) {
	t.Parallel()
	srv := passkeyServer(t)
	sender, _ := newMailSink(t)
	srv.SetEmailSender(sender)
	a := newPasskeyAccount(t, srv, "alone@example.com")
	task3867Want(t, a.do("POST", "/2fa/disable", task5619Disable(nil)), 400, "validation_error")
	task3867Want(t, a.do("POST", "/2fa/disable", task5619Disable(map[string]any{"lost_codes": true})), 400, "validation_error")
	if !totpEnabled(t, srv, a.user.ID) {
		t.Fatal("the password alone turned 2FA off")
	}
}

func TestTask5619EachSecondProof(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		factor string
		proof  func(t *testing.T, a *passkeyAccount, mail chan capturedMail) map[string]any
	}{
		{"code", func(t *testing.T, _ *passkeyAccount, _ chan capturedMail) map[string]any {
			return map[string]any{"code": validTOTPCode(t, passkeyTestSecret)}
		}},
		{"recovery_code", func(t *testing.T, a *passkeyAccount, _ chan capturedMail) map[string]any {
			return map[string]any{"recovery_code": task5619RecoveryCode(t, a)}
		}},
		{"passkey", func(t *testing.T, a *passkeyAccount, mail chan capturedMail) map[string]any {
			d := newPasskeyDevice(t)
			a.add(t, d)
			waitMail(t, mail) // the passkey-added notice
			options := passkeyOptions(t, a.do("POST", "/passkeys/verify-options", map[string]any{"purpose": "totp_disable"}))
			return map[string]any{"passkey": d.get(t, options)}
		}},
		{"email_code", func(t *testing.T, a *passkeyAccount, mail chan capturedMail) map[string]any {
			task3867Want(t, a.do("POST", "/2fa/disable-email", nil), 200, "")
			return map[string]any{"email_code": regexp.MustCompile(`\b[0-9]{6}\b`).FindString(waitMail(t, mail).body)}
		}},
	} {
		t.Run(tc.factor, func(t *testing.T) {
			t.Parallel()
			srv := passkeyServer(t)
			sender, mail := newMailSink(t)
			srv.SetEmailSender(sender)
			a := newPasskeyAccount(t, srv, "each@example.com")
			task3867Want(t, a.do("POST", "/2fa/disable", task5619Disable(tc.proof(t, a, mail))), 200, "")
			if totpEnabled(t, srv, a.user.ID) {
				t.Error("2FA is still on")
			}
			if got := task5619Factor(t, a); got != tc.factor {
				t.Errorf("audit factor %q, want %q", got, tc.factor)
			}
			if m := waitMail(t, mail); m.to != a.user.Email || m.subject != "Two-factor authentication was turned off" {
				t.Errorf("notice: %q to %q", m.subject, m.to)
			}
		})
	}
}

// An emailed code does only what it was sent for.
func TestTask5619EmailCodePurposes(t *testing.T) {
	t.Parallel()
	e := setupTokenAuthEnv(t)
	m := task3867Mail(t, e)
	task3867Want(t, task3867Send(e), 200, "")
	identity := <-m.codes
	task3867EnableTOTP(t, e)
	// A session from before 2FA was turned on still verifies by email.
	passkeyExec(t, e.srv, `UPDATE users SET totp_enabled_at = ? WHERE id = ?`, passkeyAgo(0), e.user.ID)

	disable := func(code string) map[string]string {
		return map[string]string{"password": "correct-horse-battery-staple", "email_code": code}
	}
	task3867Want(t, doRequestWithBearer(e.srv, "POST", "/api/v1/auth/2fa/disable", e.sessTok, disable(identity)), 403, "invalid_code")
	task3867Want(t, doRequestWithBearer(e.srv, "POST", "/api/v1/auth/2fa/disable-email", e.sessTok, nil), 200, "")
	off := <-m.codes
	task3867Want(t, task3867Verify(e, map[string]string{"code": off}), 403, "invalid_code")
	task3867Want(t, doRequestWithBearer(e.srv, "POST", "/api/v1/auth/2fa/disable", e.sessTok, disable(identity)), 403, "invalid_code")
	if !totpEnabled(t, e.srv, e.user.ID) {
		t.Fatal("an identity code turned 2FA off")
	}
	task3867Want(t, task3867Verify(e, map[string]string{"code": identity}), 200, "")
	task3867Want(t, doRequestWithBearer(e.srv, "POST", "/api/v1/auth/2fa/disable", e.sessTok, disable(off)), 200, "")
}

func TestTask5619LostCodesWithoutASender(t *testing.T) {
	t.Parallel()
	srv := passkeyServer(t)
	a := newPasskeyAccount(t, srv, "lost@example.com")
	task3867Want(t, a.do("POST", "/2fa/disable", task5619Disable(nil)), 400, "validation_error")
	if !totpEnabled(t, srv, a.user.ID) {
		t.Fatal("the password alone turned 2FA off")
	}
	task3867Want(t, a.do("POST", "/2fa/disable", task5619Disable(map[string]any{"lost_codes": true})), 200, "")
	if got := task5619Factor(t, a); got != "password_only" {
		t.Errorf("audit factor %q, want password_only", got)
	}
}

func TestTask5619WrongPasswordSpendsNoRecoveryCode(t *testing.T) {
	t.Parallel()
	srv := passkeyServer(t)
	a := newPasskeyAccount(t, srv, "spend@example.com")
	code := task5619RecoveryCode(t, a)
	task3867Want(t, a.do("POST", "/2fa/disable", map[string]any{"password": "not-the-password", "recovery_code": code}), 403, "invalid_password")
	task3867Want(t, a.do("POST", "/2fa/disable", map[string]any{"password": passkeyTestPassword, "recovery_code": code}), 200, "")
}
