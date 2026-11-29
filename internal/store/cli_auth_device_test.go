package store

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"testing"
	"time"
)

func TestNormaliseUserCode(t *testing.T) {
	for _, tc := range []struct{ in, want string }{{"bcdf-ghjk", "BCDFGHJK"}, {" \tbcdF - ghjk\n\u2003", "BCDFGHJK"}, {"", ""}, {"BCDF!GHJK", "BCDF!GHJK"}} {
		if got := NormaliseUserCode(tc.in); got != tc.want {
			t.Errorf("NormaliseUserCode(%q)=%q want %q", tc.in, got, tc.want)
		}
	}
}

func TestCLIAuthDeviceHashLifecycle(t *testing.T) {
	s := testStore(t)
	u := createTestUser(t, s, "device@test.com", "Device", "password123")
	for _, action := range []string{"approve", "deny"} {
		t.Run(action, func(t *testing.T) {
			sess, err := s.CreateCLIDeviceAuthSession(CLIAuthRequester{IP: "192.0.2.4"})
			if err != nil {
				t.Fatal(err)
			}
			if len(sess.UserCode) != 9 || sess.UserCode[4] != '-' {
				t.Fatalf("bad display code %q", sess.UserCode)
			}
			for _, c := range NormaliseUserCode(sess.UserCode) {
				if !containsDeviceLetter(c) {
					t.Fatalf("bad letter %q", c)
				}
			}
			expiry, _ := time.Parse(time.RFC3339, sess.ExpiresAt)
			if d := time.Until(expiry); d < 14*time.Minute || d > 15*time.Minute {
				t.Fatalf("TTL %v", d)
			}
			var hash sql.NullString
			if err := s.db.QueryRow(s.q(`SELECT user_code_hash FROM cli_auth_sessions WHERE code=?`), sess.Code).Scan(&hash); err != nil {
				t.Fatal(err)
			}
			if hash.String != fmt.Sprintf("%x", sha256.Sum256([]byte(NormaliseUserCode(sess.UserCode)))) {
				t.Fatal("code not SHA256 hashed")
			}
			got, err := s.GetPendingCLIAuthSessionByUserCode(NormaliseUserCode(sess.UserCode))
			if err != nil || got == nil || got.Code != sess.Code {
				t.Fatalf("lookup: %v %v", got, err)
			}
			if action == "approve" {
				err = s.ApproveCLIAuthSession(sess.Code, "minted", u.ID)
			} else {
				err = s.DenyCLIAuthSession(sess.Code)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err = s.db.QueryRow(s.q(`SELECT user_code_hash FROM cli_auth_sessions WHERE code=?`), sess.Code).Scan(&hash); err != nil {
				t.Fatal(err)
			}
			if hash.Valid {
				t.Fatal("consumed hash retained")
			}
			if got, err = s.GetPendingCLIAuthSessionByUserCode(NormaliseUserCode(sess.UserCode)); err != nil || got != nil {
				t.Fatal("consumed code found", err)
			}
		})
	}
}
func containsDeviceLetter(c rune) bool {
	for _, v := range "BCDFGHJKLMNPQRSTVWXZ" {
		if c == v {
			return true
		}
	}
	return false
}

func TestCLIAuthDeviceCollisionAndSweep(t *testing.T) {
	s := testStore(t)
	calls := 0
	gen := func() (string, error) { calls++; return "BCDFGHJK", nil }
	first, err := s.createCLIDeviceAuthSession(CLIAuthRequester{}, gen)
	if err != nil {
		t.Fatal(err)
	}
	calls = 0
	if _, err = s.createCLIDeviceAuthSession(CLIAuthRequester{}, gen); err == nil || calls != 3 {
		t.Fatalf("collision err=%v attempts=%d", err, calls)
	}
	if _, err = s.db.Exec(s.q(`UPDATE cli_auth_sessions SET expires_at=? WHERE code=?`), time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), first.Code); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetPendingCLIAuthSessionByUserCode("BCDFGHJK"); err != nil || got != nil {
		t.Fatal("expired lookup", err)
	}
	if _, err = s.createCLIDeviceAuthSession(CLIAuthRequester{}, gen); err != nil {
		t.Fatalf("sweep did not free hash: %v", err)
	}
}
