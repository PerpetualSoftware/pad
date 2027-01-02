package server

import (
	"net/http"
	"testing"

	"golang.org/x/time/rate"
)

// The doors that check a signed-in account's password share one budget per
// account: six wrong passwords at any one of them, and the right password is
// refused at every one, with nothing changed. Another account is unaffected.
func TestBUG5611_PasswordTriesShareOneLimit(t *testing.T) {
	t.Parallel()
	const right, wrong = bug3322Password, "not-the-password-5611"
	doors := []struct {
		name, method, path string
		body               func(password string) map[string]any
	}{
		{"turn 2FA off", "POST", "/api/v1/auth/2fa/disable", func(p string) map[string]any {
			return map[string]any{"password": p, "code": "000000"}
		}},
		{"change password", "PATCH", "/api/v1/auth/me", func(p string) map[string]any {
			return map[string]any{"current_password": p, "new_password": "Another-Strong-Pass-5611"}
		}},
		{"delete account", "POST", "/api/v1/auth/delete-account", func(p string) map[string]any {
			return map[string]any{"password": p}
		}},
	}
	for _, grind := range doors {
		t.Run(grind.name, func(t *testing.T) {
			t.Parallel()
			srv := testServer(t)
			if srv.rateLimiters == nil || srv.rateLimiters.RecoveryCode == nil {
				t.Skip("rate limiting disabled in this environment (PAD_DISABLE_RATE_LIMITS)")
			}
			// Same burst, almost no refill, so the count does not depend on speed.
			burst := srv.rateLimiters.RecoveryCode.config.Burst
			srv.rateLimiters.RecoveryCode.Stop()
			srv.rateLimiters.RecoveryCode = newIPRateLimiter(rateLimitConfig{Rate: rate.Limit(1.0 / 3600.0), Burst: burst})
			t.Cleanup(srv.rateLimiters.RecoveryCode.Stop)

			user, tok := loginTestUserAs(t, srv, "limit-5611@example.com", "Limited", right)
			enableTOTPForDeleteUser(t, srv, user.ID)
			other, otherTok := loginTestUserAs(t, srv, "other-5611@example.com", "Other", right)
			otherSecret := enableTOTPForDeleteUser(t, srv, other.ID)

			for i := 0; i < burst; i++ {
				rr := doRequestWithCookie(srv, grind.method, grind.path, grind.body(wrong), tok)
				if rr.Code != http.StatusForbidden {
					t.Fatalf("wrong password %d: %d %s, want 403", i+1, rr.Code, rr.Body.String())
				}
			}
			for _, door := range doors {
				rr := doRequestWithCookie(srv, door.method, door.path, door.body(right), tok)
				if rr.Code != http.StatusTooManyRequests {
					t.Errorf("%s with the right password past the limit: %d %s, want 429", door.name, rr.Code, rr.Body.String())
				}
			}
			if !totpEnabled(t, srv, user.ID) {
				t.Error("2FA was turned off past the limit")
			}
			if u, err := srv.store.ValidatePassword(user.Email, right); err != nil || u == nil {
				t.Errorf("the password changed past the limit: %v", err)
			}
			rr := doRequestWithCookie(srv, "POST", "/api/v1/auth/2fa/disable", map[string]any{"password": right, "code": validTOTPCode(t, otherSecret)}, otherTok)
			if rr.Code != http.StatusOK {
				t.Errorf("another account: %d %s, want 200", rr.Code, rr.Body.String())
			}
		})
	}
}
