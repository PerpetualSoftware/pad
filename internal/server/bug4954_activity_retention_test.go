package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// Deleting an account over HTTP leaves no IP address, user agent or email of
// it in activities: not on its own rows, not on a failed sign-in typed with
// different case, and not on the account_deleted record, which says only that
// the deletion happened.
func TestBUG4954_SelfDeleteLeavesNoPersonalDataInActivities(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	userID, token := bootstrapAccountDeleteUser(t, srv, "")

	body, _ := json.Marshal(map[string]string{"email": "  Delete-Me@TEST.com", "password": "wrong-password-4954"})
	req := httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "bug4954-browser/1.0")
	req.RemoteAddr = "203.0.113.9:4954"
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("failed login: %d %s", rr.Code, rr.Body.String())
	}
	var failed int
	if err := srv.store.DB().QueryRow(`SELECT COUNT(*) FROM activities WHERE action = ? AND ip_address = '203.0.113.9' AND user_agent = 'bug4954-browser/1.0'`, models.ActionLoginFailed).Scan(&failed); err != nil || failed != 1 {
		t.Fatalf("the failed login wrote %d rows with its IP and user agent (%v), want 1", failed, err)
	}

	if rr := deleteAccountReq(srv, map[string]any{"password": "correct-horse-battery-staple"}, token); rr.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", rr.Code, rr.Body.String())
	}

	rows, err := srv.store.DB().Query(`SELECT action, COALESCE(user_id, ''), COALESCE(ip_address, ''), COALESCE(user_agent, ''), metadata FROM activities`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var sawDeleted, total int
	for rows.Next() {
		var action, uid, ip, ua, meta string
		if err := rows.Scan(&action, &uid, &ip, &ua, &meta); err != nil {
			t.Fatal(err)
		}
		total++
		if uid != "" || ip != "" || ua != "" {
			t.Errorf("%s row keeps user_id=%q ip=%q ua=%q", action, uid, ip, ua)
		}
		if strings.Contains(strings.ToLower(meta), "delete-me@test.com") {
			t.Errorf("%s row keeps the address: %s", action, meta)
		}
		if action == models.ActionAccountDeleted {
			sawDeleted++
			var m map[string]string
			if err := json.Unmarshal([]byte(meta), &m); err != nil || m["deleted_user_id"] != userID {
				t.Errorf("account_deleted metadata %s (%v), want deleted_user_id %s", meta, err, userID)
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if sawDeleted != 1 {
		t.Errorf("%d account_deleted rows, want 1", sawDeleted)
	}
	if total < 3 {
		t.Errorf("only %d activities rows: the test did not exercise the scrub", total)
	}
}

// The server's periodic maintenance pass sweeps workspace-less activities
// rows past their retention.
func TestBUG4954_MaintenancePassSweepsWorkspacelessActivities(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	old := time.Now().UTC().Add(-91 * 24 * time.Hour).Format(time.RFC3339)
	young := time.Now().UTC().Add(-89 * 24 * time.Hour).Format(time.RFC3339)
	for _, at := range []string{old, young} {
		if _, err := srv.store.DB().Exec(`INSERT INTO activities (id, action, actor, source, metadata, ip_address, created_at) VALUES (?, 'login_failed', 'user', 'web', '{}', '203.0.113.9', ?)`, "bug4954-"+at, at); err != nil {
			t.Fatal(err)
		}
	}
	srv.runAppPendingSweep()
	var kept []string
	rows, err := srv.store.DB().Query(`SELECT created_at FROM activities WHERE id LIKE 'bug4954-%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var at string
		if err := rows.Scan(&at); err != nil {
			t.Fatal(err)
		}
		kept = append(kept, at)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(kept) != 1 || kept[0] != young {
		t.Fatalf("after the pass activities holds %v, want only %s", kept, young)
	}
}
