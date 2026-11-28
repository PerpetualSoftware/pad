package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func bug3683LongPassword(t *testing.T) string {
	t.Helper()
	password := ("quartz-lantern-otter-nebula-cactus-" + strings.Repeat("a", 80))[:80]
	if len(password) != 80 {
		t.Fatal("fixture must be 80 bytes")
	}
	return password
}

func bug3683AssertError(t *testing.T, rr *httptest.ResponseRecorder, code, message string) {
	t.Helper()
	if rr.Code != http.StatusBadRequest {
		t.Errorf("got %d, want 400: %s", rr.Code, rr.Body.String())
	}
	var body struct {
		Error struct{ Code, Message string }
	}
	parseJSON(t, rr, &body)
	if body.Error.Code != code || body.Error.Message != message {
		t.Errorf("got error %+v, want %s: %s", body.Error, code, message)
	}
}

func TestBUG3683_ResetPasswordTooLongPreservesToken(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	user, _ := loginTestUserAs(t, srv, "reset3683@example.com", "Owner", "old-quartz-lantern-otter")
	token, err := srv.store.CreatePasswordReset(user.ID)
	if err != nil {
		t.Fatal(err)
	}
	rr := doRequest(srv, "POST", "/api/v1/auth/reset-password", map[string]string{
		"token": token, "password": bug3683LongPassword(t),
	})
	bug3683AssertError(t, rr, "validation_error", "Password must be at most 72 bytes (accented letters, emoji and other symbols count as 2 to 4)")
	const password = "comet-maple-orbit-copper-73!"
	rr = doRequest(srv, "POST", "/api/v1/auth/reset-password", map[string]string{
		"token": token, "password": password,
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("retry same reset token: %d: %s", rr.Code, rr.Body.String())
	}
	rr = doRequest(srv, "POST", "/api/v1/auth/login", map[string]string{"email": user.Email, "password": password})
	if rr.Code != http.StatusOK {
		t.Fatalf("login after reset: %d: %s", rr.Code, rr.Body.String())
	}
}

func TestBUG3683_PasswordChangeTooLong(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	const oldPassword = "old-quartz-lantern-otter"
	_, session := loginTestUserAs(t, srv, "change3683@example.com", "Owner", oldPassword)
	rr := doRequestWithCookie(srv, "PATCH", "/api/v1/auth/me", map[string]string{
		"current_password": oldPassword, "new_password": bug3683LongPassword(t),
	}, session)
	bug3683AssertError(t, rr, "validation_error", "Password must be at most 72 bytes (accented letters, emoji and other symbols count as 2 to 4)")
}

func TestBUG3683_SharePasswordByteLimit(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	session := bootstrapFirstUser(t, srv, "share3683@example.com", "Owner")
	slug := createWSForTestWithCookie(t, srv, session)
	ws, err := srv.store.GetWorkspaceBySlug(slug)
	if err != nil || ws == nil {
		t.Fatalf("workspace: %v", err)
	}
	coll, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{Name: "Shared", Prefix: "SHR", Schema: `{"fields":[]}`})
	if err != nil {
		t.Fatal(err)
	}
	item, err := srv.store.CreateItem(ws.ID, coll.ID, models.ItemCreate{Title: "Shared item", Fields: `{}`})
	if err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"item":       "/api/v1/workspaces/" + slug + "/items/" + item.ID + "/share-links",
		"collection": "/api/v1/workspaces/" + slug + "/collections/" + coll.Slug + "/share-links",
	} {
		t.Run(name, func(t *testing.T) {
			for _, tc := range []struct {
				name, password string
				status         int
			}{
				{"80 bytes", strings.Repeat("x", 80), http.StatusBadRequest},
				{"72 bytes", strings.Repeat("x", 72), http.StatusCreated},
				{"empty", "", http.StatusCreated},
			} {
				t.Run(tc.name, func(t *testing.T) {
					rr := doRequestWithCookie(srv, "POST", path, map[string]string{"password": tc.password}, session)
					if tc.status == http.StatusBadRequest {
						bug3683AssertError(t, rr, "bad_request", "Share password must be at most 72 bytes")
					} else if rr.Code != tc.status {
						t.Fatalf("got %d, want %d: %s", rr.Code, tc.status, rr.Body.String())
					}
				})
			}
		})
	}
}
