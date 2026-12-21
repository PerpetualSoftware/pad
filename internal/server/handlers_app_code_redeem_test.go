package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/store"
)

func TestAppCodeRedemptionWindows(t *testing.T) {
	t.Parallel()
	if store.AppCodeRedemptionRetention != 10*time.Minute {
		t.Errorf("store.AppCodeRedemptionRetention = %v, want 10m", store.AppCodeRedemptionRetention)
	}
	if appCodeRedeemSkew != 5*time.Minute {
		t.Errorf("appCodeRedeemSkew = %v, want 5m", appCodeRedeemSkew)
	}
	if AppCodeMaxTTL != 60*time.Second {
		t.Errorf("AppCodeMaxTTL = %v, want 60s", AppCodeMaxTTL)
	}
	if store.AppCodeRedemptionRetention <= appCodeRedeemSkew+AppCodeMaxTTL {
		t.Errorf("store.AppCodeRedemptionRetention (%v) must be strictly greater than appCodeRedeemSkew (%v) + AppCodeMaxTTL (%v)",
			store.AppCodeRedemptionRetention, appCodeRedeemSkew, AppCodeMaxTTL)
	}
}

func TestHandleAppCodeRedeem_NotCloudMode(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	bootstrapFirstUser(t, srv, "admin@example.com", "Admin")

	req := cloudAdminReq(t, http.MethodPost, "/api/v1/admin/app-code-redeem", map[string]any{
		"code_id":      strings.Repeat("a", 64),
		"expires_at":   time.Now().UTC().Add(time.Minute).Format(time.RFC3339),
		"cloud_secret": "any-secret",
	}, map[string]string{"X-Cloud-Secret": "any-secret"})
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, req)

	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 outside cloud mode, got %d: %s", rr.Code, rr.Body.String())
	}
}

func TestHandleAppCodeRedeem_Auth(t *testing.T) {
	t.Parallel()
	const cloudSecret = "app-code-secret"
	srv := testServer(t)
	adminToken := bootstrapFirstUser(t, srv, "admin@example.com", "Admin")
	srv.SetCloudMode(cloudSecret)

	exp := time.Now().UTC().Add(time.Minute).Format(time.RFC3339)

	t.Run("missing secret without session returns 403", func(t *testing.T) {
		req := cloudAdminReq(t, http.MethodPost, "/api/v1/admin/app-code-redeem", map[string]any{
			"code_id":    strings.Repeat("1", 64),
			"expires_at": exp,
		}, nil)
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, req)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d: %s", rr.Code, rr.Body.String())
		}
	})

	t.Run("wrong header secret returns 403", func(t *testing.T) {
		req := cloudAdminReq(t, http.MethodPost, "/api/v1/admin/app-code-redeem", map[string]any{
			"code_id":    strings.Repeat("2", 64),
			"expires_at": exp,
		}, map[string]string{"X-Cloud-Secret": "wrong-secret"})
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, req)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d: %s", rr.Code, rr.Body.String())
		}
	})

	t.Run("wrong body secret returns 403", func(t *testing.T) {
		req := cloudAdminReq(t, http.MethodPost, "/api/v1/admin/app-code-redeem", map[string]any{
			"code_id":      strings.Repeat("3", 64),
			"expires_at":   exp,
			"cloud_secret": "wrong-secret",
		}, nil)
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, req)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d: %s", rr.Code, rr.Body.String())
		}
	})

	t.Run("admin session with no secret returns 403", func(t *testing.T) {
		rr := doRequestWithCookie(srv, http.MethodPost, "/api/v1/admin/app-code-redeem", map[string]any{
			"code_id":    strings.Repeat("4", 64),
			"expires_at": exp,
		}, adminToken)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for admin session without cloud secret, got %d: %s", rr.Code, rr.Body.String())
		}
	})

	t.Run("admin session with correct body secret returns 200", func(t *testing.T) {
		rr := doRequestWithCookie(srv, http.MethodPost, "/api/v1/admin/app-code-redeem", map[string]any{
			"code_id":      strings.Repeat("5", 64),
			"expires_at":   exp,
			"cloud_secret": cloudSecret,
		}, adminToken)
		if rr.Code != http.StatusOK {
			t.Fatalf("expected 200 for admin session with correct secret, got %d: %s", rr.Code, rr.Body.String())
		}
	})

	t.Run("admin session with correct header secret returns 200", func(t *testing.T) {
		body, _ := json.Marshal(map[string]any{
			"code_id":    strings.Repeat("6", 64),
			"expires_at": exp,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/app-code-redeem", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Cloud-Secret", cloudSecret)
		req.Header.Set("X-CSRF-Token", cloudAdminCSRFToken)
		req.RemoteAddr = "192.0.2.1:1"
		req.AddCookie(&http.Cookie{Name: "pad_session", Value: adminToken})
		req.AddCookie(&http.Cookie{Name: "pad_csrf", Value: cloudAdminCSRFToken})
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("expected 200 for admin session with header secret, got %d: %s", rr.Code, rr.Body.String())
		}
	})

	t.Run("header secret alone returns 200", func(t *testing.T) {
		req := cloudAdminReq(t, http.MethodPost, "/api/v1/admin/app-code-redeem", map[string]any{
			"code_id":    strings.Repeat("7", 64),
			"expires_at": exp,
		}, map[string]string{"X-Cloud-Secret": cloudSecret})
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("expected 200 for header secret, got %d: %s", rr.Code, rr.Body.String())
		}
	})

	t.Run("body secret alone returns 200", func(t *testing.T) {
		req := cloudAdminReq(t, http.MethodPost, "/api/v1/admin/app-code-redeem", map[string]any{
			"code_id":      strings.Repeat("8", 64),
			"expires_at":   exp,
			"cloud_secret": cloudSecret,
		}, nil)
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("expected 200 for body secret, got %d: %s", rr.Code, rr.Body.String())
		}
	})
}

func TestHandleAppCodeRedeem_MalformedCodeID(t *testing.T) {
	t.Parallel()
	const cloudSecret = "app-code-secret"
	srv := testServer(t)
	bootstrapFirstUser(t, srv, "admin@example.com", "Admin")
	srv.SetCloudMode(cloudSecret)

	exp := time.Now().UTC().Add(time.Minute).Format(time.RFC3339)

	cases := []struct {
		name   string
		codeID string
	}{
		{"empty", ""},
		{"63 chars", strings.Repeat("a", 63)},
		{"65 chars", strings.Repeat("a", 65)},
		{"uppercase hex", strings.Repeat("A", 64)},
		{"mixed case hex", strings.Repeat("a", 63) + "F"},
		{"non-hex", strings.Repeat("g", 64)},
		{"with hyphen", strings.Repeat("a", 31) + "-" + strings.Repeat("a", 32)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := cloudAdminReq(t, http.MethodPost, "/api/v1/admin/app-code-redeem", map[string]any{
				"code_id":    tc.codeID,
				"expires_at": exp,
			}, map[string]string{"X-Cloud-Secret": cloudSecret})
			rr := httptest.NewRecorder()
			srv.ServeHTTP(rr, req)
			if rr.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", rr.Code, rr.Body.String())
			}
			if got := errorCode(t, rr); got != "bad_request" {
				t.Errorf("error code = %q, want bad_request", got)
			}
		})
	}
}

func TestHandleAppCodeRedeem_InvalidExpiresAt(t *testing.T) {
	t.Parallel()
	const cloudSecret = "app-code-secret"
	srv := testServer(t)
	bootstrapFirstUser(t, srv, "admin@example.com", "Admin")
	srv.SetCloudMode(cloudSecret)

	now := time.Now().UTC()
	validCode := strings.Repeat("d", 64)

	cases := []struct {
		name      string
		expiresAt string
	}{
		{"missing", ""},
		{"not RFC3339", "2026-01-01"},
		{"garbage", "not-a-timestamp"},
		{"earlier than now minus 5m", now.Add(-appCodeRedeemSkew - 5*time.Second).Format(time.RFC3339)},
		{"later than now plus 5m", now.Add(appCodeRedeemSkew + 5*time.Second).Format(time.RFC3339)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := cloudAdminReq(t, http.MethodPost, "/api/v1/admin/app-code-redeem", map[string]any{
				"code_id":    validCode,
				"expires_at": tc.expiresAt,
			}, map[string]string{"X-Cloud-Secret": cloudSecret})
			rr := httptest.NewRecorder()
			srv.ServeHTTP(rr, req)
			if rr.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", rr.Code, rr.Body.String())
			}
			if got := errorCode(t, rr); got != "bad_request" {
				t.Errorf("error code = %q, want bad_request", got)
			}
		})
	}
}

func TestHandleAppCodeRedeem_ValidAndReplay(t *testing.T) {
	t.Parallel()
	const cloudSecret = "app-code-secret"
	srv := testServer(t)
	bootstrapFirstUser(t, srv, "admin@example.com", "Admin")
	srv.SetCloudMode(cloudSecret)

	codeID := strings.Repeat("e", 64)
	exp := time.Now().UTC().Add(time.Minute).Format(time.RFC3339)
	payload := map[string]any{
		"code_id":      codeID,
		"expires_at":   exp,
		"cloud_secret": cloudSecret,
	}

	req1 := cloudAdminReq(t, http.MethodPost, "/api/v1/admin/app-code-redeem", payload, nil)
	rr1 := httptest.NewRecorder()
	srv.ServeHTTP(rr1, req1)
	if rr1.Code != http.StatusOK {
		t.Fatalf("first redeem: expected 200, got %d: %s", rr1.Code, rr1.Body.String())
	}
	if strings.TrimSpace(rr1.Body.String()) != `{"redeemed":true}` {
		t.Fatalf("first redeem body = %q, want %q", strings.TrimSpace(rr1.Body.String()), `{"redeemed":true}`)
	}

	req2 := cloudAdminReq(t, http.MethodPost, "/api/v1/admin/app-code-redeem", payload, nil)
	rr2 := httptest.NewRecorder()
	srv.ServeHTTP(rr2, req2)
	if rr2.Code != http.StatusOK {
		t.Fatalf("replay redeem: expected 200, got %d: %s", rr2.Code, rr2.Body.String())
	}
	if strings.TrimSpace(rr2.Body.String()) != `{"redeemed":false}` {
		t.Fatalf("replay redeem body = %q, want %q", strings.TrimSpace(rr2.Body.String()), `{"redeemed":false}`)
	}
}

func TestHandleAppCodeRedeem_NeverLogsOrEchoesCodeID(t *testing.T) {
	// Modifies slog.Default via captureLogs; must not call t.Parallel().
	const cloudSecret = "app-code-secret-do-not-log"
	logs := captureLogs(t)
	srv := testServer(t)
	bootstrapFirstUser(t, srv, "admin@example.com", "Admin")
	srv.SetCloudMode(cloudSecret)

	codeID := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	exp := time.Now().UTC().Add(time.Minute).Format(time.RFC3339)

	// 1. Valid redemption
	req1 := cloudAdminReq(t, http.MethodPost, "/api/v1/admin/app-code-redeem", map[string]any{
		"code_id":      codeID,
		"expires_at":   exp,
		"cloud_secret": cloudSecret,
	}, nil)
	rr1 := httptest.NewRecorder()
	srv.ServeHTTP(rr1, req1)
	if rr1.Code != http.StatusOK {
		t.Fatalf("first redeem: got %d: %s", rr1.Code, rr1.Body.String())
	}
	if strings.Contains(rr1.Body.String(), codeID) {
		t.Fatalf("first redeem response leaked code_id: %s", rr1.Body.String())
	}

	// 2. Replay
	req2 := cloudAdminReq(t, http.MethodPost, "/api/v1/admin/app-code-redeem", map[string]any{
		"code_id":      codeID,
		"expires_at":   exp,
		"cloud_secret": cloudSecret,
	}, nil)
	rr2 := httptest.NewRecorder()
	srv.ServeHTTP(rr2, req2)
	if rr2.Code != http.StatusOK {
		t.Fatalf("replay redeem: got %d: %s", rr2.Code, rr2.Body.String())
	}
	if strings.Contains(rr2.Body.String(), codeID) {
		t.Fatalf("replay redeem response leaked code_id: %s", rr2.Body.String())
	}

	// 3. Invalid expires_at
	req3 := cloudAdminReq(t, http.MethodPost, "/api/v1/admin/app-code-redeem", map[string]any{
		"code_id":    codeID,
		"expires_at": "invalid",
	}, map[string]string{"X-Cloud-Secret": cloudSecret})
	rr3 := httptest.NewRecorder()
	srv.ServeHTTP(rr3, req3)
	if rr3.Code != http.StatusBadRequest {
		t.Fatalf("bad expires_at: got %d: %s", rr3.Code, rr3.Body.String())
	}
	if strings.Contains(rr3.Body.String(), codeID) {
		t.Fatalf("400 response leaked code_id: %s", rr3.Body.String())
	}

	// 4. Store failure (drop table so RedeemAppCode returns an error logged by writeInternalError)
	if _, err := srv.store.DB().Exec(`DROP TABLE app_code_redemptions`); err != nil {
		t.Fatalf("drop table: %v", err)
	}
	req4 := cloudAdminReq(t, http.MethodPost, "/api/v1/admin/app-code-redeem", map[string]any{
		"code_id":    codeID,
		"expires_at": exp,
	}, map[string]string{"X-Cloud-Secret": cloudSecret})
	rr4 := httptest.NewRecorder()
	srv.ServeHTTP(rr4, req4)
	if rr4.Code != http.StatusInternalServerError {
		t.Fatalf("store error: got %d: %s", rr4.Code, rr4.Body.String())
	}
	if strings.Contains(rr4.Body.String(), codeID) {
		t.Fatalf("500 response leaked code_id: %s", rr4.Body.String())
	}

	captured := logs.String()
	if strings.Contains(captured, codeID) {
		t.Errorf("code_id leaked into logs:\n%s", captured)
	}
	if strings.Contains(captured, cloudSecret) {
		t.Errorf("cloud_secret leaked into logs:\n%s", captured)
	}
	if strings.Contains(captured, exp) {
		t.Errorf("expires_at leaked into logs:\n%s", captured)
	}
}

func TestHandleAppCodeRedeem_RateLimit(t *testing.T) {
	t.Parallel()
	const cloudSecret = "app-code-rl-secret"
	srv := testServer(t)
	freezeRefill(t, srv)
	bootstrapFirstUser(t, srv, "admin@example.com", "Admin")
	srv.SetCloudMode(cloudSecret)

	const remote = "192.0.2.99:4321"
	exp := time.Now().UTC().Add(time.Minute).Format(time.RFC3339)

	// Burst is 30: first 30 requests succeed.
	for i := 0; i < 30; i++ {
		codeID := fmt.Sprintf("%064x", i+1)
		req := cloudAdminReq(t, http.MethodPost, "/api/v1/admin/app-code-redeem", map[string]any{
			"code_id":    codeID,
			"expires_at": exp,
		}, map[string]string{"X-Cloud-Secret": cloudSecret})
		req.RemoteAddr = remote
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("request %d/%d: expected 200, got %d: %s", i+1, 30, rr.Code, rr.Body.String())
		}
	}

	// 31st request hits 429.
	reqOver := cloudAdminReq(t, http.MethodPost, "/api/v1/admin/app-code-redeem", map[string]any{
		"code_id":    fmt.Sprintf("%064x", 31),
		"expires_at": exp,
	}, map[string]string{"X-Cloud-Secret": cloudSecret})
	reqOver.RemoteAddr = remote
	rrOver := httptest.NewRecorder()
	srv.ServeHTTP(rrOver, reqOver)
	if rrOver.Code != http.StatusTooManyRequests {
		t.Fatalf("31st request: expected 429, got %d: %s", rrOver.Code, rrOver.Body.String())
	}

	// Exhausting app-code-redeem must NOT consume the Stripe routes' CloudAdmin bucket.
	stripeReq := cloudAdminReq(t, http.MethodPost, "/api/v1/admin/stripe-event-processed", map[string]any{
		"event_id":     "evt_after_redeem_burst",
		"cloud_secret": cloudSecret,
	}, map[string]string{"X-Cloud-Secret": cloudSecret})
	stripeReq.RemoteAddr = remote
	stripeRR := httptest.NewRecorder()
	srv.ServeHTTP(stripeRR, stripeReq)
	if stripeRR.Code != http.StatusOK {
		t.Fatalf("stripe route after exhausting app-code-redeem from same IP: expected 200, got %d: %s", stripeRR.Code, stripeRR.Body.String())
	}
}
