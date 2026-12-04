package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func assertBUG4006SameResponse(t *testing.T, real, missing *httptest.ResponseRecorder, status int, code, message string) {
	t.Helper()
	if real.Code != missing.Code || real.Body.String() != missing.Body.String() {
		t.Errorf("item existence changes response: real=%d %s; missing=%d %s", real.Code, real.Body.String(), missing.Code, missing.Body.String())
	}
	want := httptest.NewRecorder()
	writeError(want, status, code, message)
	for name, got := range map[string]*httptest.ResponseRecorder{"real": real, "missing": missing} {
		if got.Code != want.Code || got.Body.String() != want.Body.String() {
			t.Errorf("%s: got %d %s, want %d %s", name, got.Code, got.Body.String(), want.Code, want.Body.String())
		}
	}
}

func TestBUG4006_CollabOAuthAllowListMiss(t *testing.T) {
	f := newPinFixture(t, store.DriverSQLite)
	items, err := f.srv.store.ListItems(f.bID, models.ItemListParams{})
	if err != nil || len(items) == 0 {
		t.Fatalf("B items: %v, count=%d", err, len(items))
	}
	// Supply the authenticated OAuth context, as the MCP middleware does.
	// The owner belongs to B too, so only the allow-list denies access.
	router := chi.NewRouter()
	router.Get("/api/v1/collab/{itemID}", func(w http.ResponseWriter, r *http.Request) {
		ctx := WithCurrentUser(r.Context(), f.owner)
		ctx = WithTokenAllowedWorkspaces(ctx, []string{f.wsSlug})
		f.srv.handleCollab(w, r.WithContext(ctx))
	})
	do := func(id string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v1/collab/"+id, nil))
		return rr
	}
	assertBUG4006SameResponse(t, do(items[0].ID), do(uuid.NewString()), http.StatusNotFound, "not_found", "Item not found")
}

func TestBUG4006_CollabPinnedPAT(t *testing.T) {
	f := newPinFixture(t, store.DriverSQLite)
	items, err := f.srv.store.ListItems(f.bID, models.ItemListParams{})
	if err != nil || len(items) == 0 {
		t.Fatalf("B items: %v, count=%d", err, len(items))
	}
	real := f.do("GET", "/api/v1/collab/"+items[0].ID, f.pinned, nil)
	missing := f.do("GET", "/api/v1/collab/"+uuid.NewString(), f.pinned, nil)
	assertBUG4006SameResponse(t, real, missing, http.StatusNotFound, "not_found", "Item not found")
}

func TestBUG4006_CollabSessionNonMember(t *testing.T) {
	srv := testServer(t)
	bootstrapFirstUser(t, srv, "admin@bug4006.test", "Admin")
	user, err := srv.store.CreateUser(models.UserCreate{
		Email: "outsider@bug4006.test", Name: "Outsider", Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatal(err)
	}
	token, err := srv.store.CreateSession(user.ID, "test", "127.0.0.1", "bug4006", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	itemID := seedCollabFixture(t, srv, "Unrelated")
	do := func(id string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/collab/"+id, nil)
		req.Header.Set("User-Agent", "bug4006")
		req.AddCookie(&http.Cookie{Name: "pad_session", Value: token})
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, req)
		return rr
	}
	assertBUG4006SameResponse(t, do(itemID), do(uuid.NewString()), http.StatusNotFound, "not_found", "Item not found")
}

func TestBUG4006_CollabAdminBearerNonMember(t *testing.T) {
	srv := testServer(t)
	bootstrapFirstUser(t, srv, "admin@bug4006.test", "Admin")
	admin, err := srv.store.GetUserByEmail("admin@bug4006.test")
	if err != nil || admin == nil {
		t.Fatalf("admin: %v", err)
	}
	pat, err := srv.store.CreateAPIToken(admin.ID, models.APITokenCreate{Name: "admin"}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	itemID := seedCollabFixture(t, srv, "Unrelated")
	real := bearerJSON(t, srv, "GET", "/api/v1/collab/"+itemID, pat.Token, nil)
	missing := bearerJSON(t, srv, "GET", "/api/v1/collab/"+uuid.NewString(), pat.Token, nil)
	assertBUG4006SameResponse(t, real, missing, http.StatusNotFound, "not_found", "Item not found")
}

func TestBUG4006_CollabUnverifiedEmail(t *testing.T) {
	srv := testServer(t)
	srv.SetCloudMode("bug4006-test-secret")
	bootstrapFirstUser(t, srv, "admin@bug4006.test", "Admin")
	itemID, token := veCollabMember(t, srv, "Unverified", "unverified@bug4006.test", true)
	do := func(id string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/collab/"+id, nil)
		req.Header.Set("User-Agent", "ve-ua")
		req.AddCookie(&http.Cookie{Name: "pad_session", Value: token})
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, req)
		return rr
	}
	assertBUG4006SameResponse(t, do(itemID), do(uuid.NewString()), http.StatusForbidden, "email_not_verified", "Verify your email address to edit content.")
}

// Disabled users are refused by RequireAuth before handleCollab (BUG-3349),
// independently of the item UUID, so they cannot exercise the handler gate.

func TestBUG4006_CollabSoftDeletedWorkspace(t *testing.T) {
	srv := testServer(t)
	bootstrapFirstUser(t, srv, "admin@bug4006.test", "Admin")
	itemID, token := veCollabMember(t, srv, "Soon Deleted", "member@bug4006.test", false)
	item, err := srv.store.GetItem(itemID)
	if err != nil || item == nil {
		t.Fatalf("item: %v", err)
	}
	ws, err := srv.store.GetWorkspaceByID(item.WorkspaceID)
	if err != nil || ws == nil {
		t.Fatalf("workspace: %v", err)
	}
	if err := srv.store.DeleteWorkspace(ws.Slug); err != nil {
		t.Fatal(err)
	}
	// GetItem still finds the item: only the workspace row is soft-deleted.
	if got, err := srv.store.GetItem(itemID); err != nil || got == nil {
		t.Fatalf("precondition: item in a soft-deleted workspace is still found by GetItem: %v %v", got, err)
	}
	do := func(id string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/collab/"+id, nil)
		req.Header.Set("User-Agent", "ve-ua")
		req.AddCookie(&http.Cookie{Name: "pad_session", Value: token})
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, req)
		return rr
	}
	assertBUG4006SameResponse(t, do(itemID), do(uuid.NewString()), http.StatusNotFound, "not_found", "Item not found")
}
