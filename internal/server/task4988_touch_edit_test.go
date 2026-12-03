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

// TASK-4988: users.touch_edit_button over the API. It is the caller's own
// display preference: default off, written only through PATCH /auth/me, and
// emitted only in the caller's own payloads (never in an admin or member
// listing). It hides nothing and gates nothing on the API.

func touch4988Patch(srv *Server, token string, body map[string]any) (int, string) {
	rr := doRequestWithCookie(srv, "PATCH", "/api/v1/auth/me", body, token)
	return rr.Code, rr.Body.String()
}

func touch4988Value(t *testing.T, srv *Server, token string) any {
	t.Helper()
	m := tz4101Me(t, srv, token)
	v, present := m["touch_edit_button"]
	if !present {
		t.Fatalf("GET /auth/me has no touch_edit_button: %v", m)
	}
	return v
}

func TestTASK4988_TouchEditButtonPatch(t *testing.T) {
	bothBackends(t, func(t *testing.T, srv *Server) {
		_, token := tz4101User(t, srv, "touch4988a")
		if got := touch4988Value(t, srv, token); got != false {
			t.Fatalf("fresh user touch_edit_button = %v, want false", got)
		}
		sess := doRequestWithCookie(srv, "GET", "/api/v1/auth/session", nil, token)
		if !strings.Contains(sess.Body.String(), `"touch_edit_button":false`) {
			t.Errorf("/auth/session user lacks touch_edit_button=false: %s", sess.Body.String())
		}

		code, body := touch4988Patch(srv, token, map[string]any{"touch_edit_button": true})
		if code != http.StatusOK || !strings.Contains(body, `"touch_edit_button":true`) {
			t.Fatalf("PATCH true: %d %s", code, body)
		}
		if got := touch4988Value(t, srv, token); got != true {
			t.Errorf("GET /auth/me touch_edit_button = %v after PATCH true", got)
		}
		sess = doRequestWithCookie(srv, "GET", "/api/v1/auth/session", nil, token)
		if !strings.Contains(sess.Body.String(), `"touch_edit_button":true`) {
			t.Errorf("/auth/session user lacks touch_edit_button=true: %s", sess.Body.String())
		}

		// A write that does not name it leaves it alone: a rename, a
		// timezone write, a chat write, and an explicit null.
		for _, other := range []map[string]any{
			{"name": "Renamed"},
			{"timezone": "Asia/Tokyo"},
			{"chat_enabled": true},
			{"touch_edit_button": nil},
		} {
			if code, body := touch4988Patch(srv, token, other); code != http.StatusOK {
				t.Fatalf("PATCH %v: %d %s", other, code, body)
			}
		}
		if got := touch4988Value(t, srv, token); got != true {
			t.Errorf("an unrelated PATCH changed touch_edit_button to %v", got)
		}

		code, body = touch4988Patch(srv, token, map[string]any{"touch_edit_button": false})
		if code != http.StatusOK || !strings.Contains(body, `"touch_edit_button":false`) {
			t.Fatalf("PATCH false: %d %s", code, body)
		}
		if got := touch4988Value(t, srv, token); got != false {
			t.Errorf("GET /auth/me touch_edit_button = %v after PATCH false", got)
		}
	})
}

func TestTASK4988_TouchEditButtonRefusesNonBoolean(t *testing.T) {
	bothBackends(t, func(t *testing.T, srv *Server) {
		_, token := tz4101User(t, srv, "touch4988b")
		if code, _ := touch4988Patch(srv, token, map[string]any{"touch_edit_button": true}); code != http.StatusOK {
			t.Fatal("setup PATCH failed")
		}
		for _, bad := range []any{"true", 1, "", []any{true}, map[string]any{"v": true}} {
			code, body := touch4988Patch(srv, token, map[string]any{"touch_edit_button": bad})
			if code != http.StatusBadRequest {
				t.Errorf("touch_edit_button %#v: %d %s, want 400", bad, code, body)
			}
		}
		if got := touch4988Value(t, srv, token); got != true {
			t.Errorf("a refused write changed touch_edit_button to %v", got)
		}
	})
}

// The target is always the authenticated caller, whatever the body names, and
// the other user's payload stays false.
func TestTASK4988_TouchEditButtonIsPerUser(t *testing.T) {
	bothBackends(t, func(t *testing.T, srv *Server) {
		_, tokA := tz4101User(t, srv, "touch4988c")
		b, tokB := tz4101User(t, srv, "touch4988d")
		code, body := touch4988Patch(srv, tokA, map[string]any{
			"touch_edit_button": true, "id": b.ID, "user_id": b.ID, "email": b.Email,
		})
		if code != http.StatusOK {
			t.Fatalf("A's PATCH: %d %s", code, body)
		}
		if got := touch4988Value(t, srv, tokA); got != true {
			t.Errorf("A touch_edit_button = %v, want true", got)
		}
		if got := touch4988Value(t, srv, tokB); got != false {
			t.Errorf("B touch_edit_button = %v after A's PATCH naming B, want false", got)
		}
		sessB := doRequestWithCookie(srv, "GET", "/api/v1/auth/session", nil, tokB)
		if !strings.Contains(sessB.Body.String(), `"touch_edit_button":false`) {
			t.Errorf("B's /auth/session user is not false: %s", sessB.Body.String())
		}
		stored, err := srv.store.GetUser(b.ID)
		if err != nil || stored.TouchEditButton {
			t.Errorf("B stored TouchEditButton = %v (%v)", stored != nil && stored.TouchEditButton, err)
		}
		// There is no route that sets another user's value.
		for _, path := range []string{"/api/v1/auth/users/" + b.ID, "/api/v1/users/" + b.ID, "/api/v1/auth/me/" + b.ID} {
			rr := doRequestWithCookie(srv, "PATCH", path, map[string]any{"touch_edit_button": true}, tokA)
			if rr.Code < 400 {
				t.Errorf("PATCH %s: %d, want an error", path, rr.Code)
			}
		}
		if got := touch4988Value(t, srv, tokB); got != false {
			t.Errorf("B touch_edit_button = %v after probing other routes", got)
		}
	})
}

// A workspace-pinned token keeps its existing refusal on PATCH /auth/me, and
// the refused write changes nothing.
func TestTASK4988_PinnedTokenRefused(t *testing.T) {
	f := newPinFixture(t, store.DriverSQLite)
	f.mustBePinDenial(f.do("PATCH", "/api/v1/auth/me", f.pinned, map[string]any{"touch_edit_button": true}), "PATCH /auth/me touch_edit_button")
	u, err := f.srv.store.GetUser(f.owner.ID)
	if err != nil || u.TouchEditButton {
		t.Errorf("a refused pinned write changed touch_edit_button (%v)", err)
	}
}

// The preference never reaches another principal: the admin users list omits
// it even for a user who has it on, and the model never serializes it.
func TestTASK4988_NotInAdminUsersList(t *testing.T) {
	srv := testServer(t)
	admin := mustUser(t, srv, "admin4988@example.com", "admin4988", "admin")
	adminTok, err := srv.store.CreateSession(admin.ID, "go-test", "192.0.2.1", "go-test", 24*time.Hour)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	target, tokTarget := tz4101User(t, srv, "touch4988e")
	if code, body := touch4988Patch(srv, tokTarget, map[string]any{"touch_edit_button": true}); code != http.StatusOK {
		t.Fatalf("setup PATCH: %d %s", code, body)
	}
	if u, err := srv.store.GetUser(target.ID); err != nil || !u.TouchEditButton {
		t.Fatalf("setup: target not on (%v)", err)
	}

	rr := doRequestWithCookie(srv, "GET", "/api/v1/admin/users", nil, adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /admin/users: %d %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "touch4988e@example.com") {
		t.Fatalf("the target is not in the admin list, so the check is vacuous: %s", rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "touch_edit_button") {
		t.Errorf("admin users list carries touch_edit_button: %s", rr.Body.String())
	}

	// The admin read of one user, and the model itself, stay clean too.
	rr = doRequestWithCookie(srv, "GET", "/api/v1/admin/users/"+target.ID, nil, adminTok)
	if strings.Contains(rr.Body.String(), "touch_edit_button") {
		t.Errorf("admin user read carries touch_edit_button: %d %s", rr.Code, rr.Body.String())
	}
	raw, err := json.Marshal(models.User{TouchEditButton: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "touch_edit_button") {
		t.Errorf("models.User serializes touch_edit_button: %s", raw)
	}
}
