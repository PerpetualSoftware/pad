package server

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/store"
	"github.com/PerpetualSoftware/pad/internal/store/storetest"
)

// BUG-5409: a session cookie whose lookup failed is not a signed-out session.
// The API answers the store error, as it does for a session bearer; a page
// still loads.
func TestSessionAuth_FailedLookupIsNotSignedOut(t *testing.T) {
	st := storetest.NewPostgresBounded(t, store.RuntimeLimits{Lock: 400 * time.Millisecond})
	srv := New(st)
	t.Cleanup(srv.Stop)
	srv.SetWebUI(webFS(map[string]string{"index.html": "<!doctype html><html><head></head></html>"}))
	token := bootstrapFirstUser(t, srv, "owner-5409@example.com", "Owner")
	const protected = "/api/v1/workspaces"

	tx, err := st.DB().Begin()
	if err != nil {
		t.Fatalf("begin lock tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec("LOCK TABLE sessions IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatalf("lock sessions: %v", err)
	}

	t.Run("protected read, cookie", func(t *testing.T) {
		assertBusy(t, doRequestWithCookie(srv, "GET", protected, nil, token), false)
	})
	t.Run("protected read, bearer", func(t *testing.T) {
		assertBusy(t, doRequestWithBearer(srv, "GET", protected, token, nil), false)
	})
	t.Run("session check, cookie", func(t *testing.T) {
		assertBusy(t, doRequestWithCookie(srv, "GET", "/api/v1/auth/session", nil, token), false)
	})
	t.Run("device activation, cookie", func(t *testing.T) {
		body := map[string]any{"code": "BCDF-GHJK"}
		assertBusy(t, doRequestWithCookie(srv, "POST", "/api/v1/activate/lookup", body, token), true)
	})
	t.Run("page, cookie", func(t *testing.T) {
		// The SPA is mounted outside SessionAuth; a short link runs through it.
		for _, path := range []string{"/login", "/-/r/some-workspace/TASK-1"} {
			if rr := doRequestWithCookie(srv, "GET", path, nil, token); rr.Code >= 500 {
				t.Errorf("GET %s: status = %d, want no server error; body %s", path, rr.Code, rr.Body.String())
			}
		}
	})

	if err := tx.Rollback(); err != nil {
		t.Fatalf("release the lock: %v", err)
	}
	if rr := doRequestWithCookie(srv, "GET", protected, nil, token); rr.Code != http.StatusOK {
		t.Fatalf("after the lock: status = %d, want 200; body %s", rr.Code, rr.Body.String())
	}
	unknown := "padsess_" + strings.Repeat("0", 64)
	if rr := doRequestWithCookie(srv, "GET", protected, nil, unknown); rr.Code != http.StatusUnauthorized {
		t.Fatalf("unknown session: status = %d, want 401; body %s", rr.Code, rr.Body.String())
	}
}
