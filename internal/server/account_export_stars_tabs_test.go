package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// Starred items and workspace tabs in the account export.

const accountExportPath = "/api/v1/auth/export"

// star stars it for the world's user at a fixed time.
func (w *recentWorld) star(t *testing.T, it *models.Item, at string) {
	t.Helper()
	if err := w.srv.store.StarItem(w.user.ID, it.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := w.srv.store.DB().Exec(`UPDATE item_stars SET created_at = ? WHERE user_id = ? AND item_id = ?`, at, w.user.ID, it.ID); err != nil {
		t.Fatal(err)
	}
}

// tab stores a tab row for the world's user, whatever they may open.
func (w *recentWorld) tab(t *testing.T, ws *models.Workspace, position int, ephemeral bool, route any, at string) {
	t.Helper()
	if _, err := w.srv.store.DB().Exec(`INSERT INTO user_workspace_tabs (user_id, workspace_id, position, ephemeral, last_route, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, '2031-03-10T12:00:00Z')`, w.user.ID, ws.ID, position, ephemeral, route, at); err != nil {
		t.Fatal(err)
	}
}

// secondWorkspace is a workspace the world's user views, with one item.
func (w *recentWorld) secondWorkspace(t *testing.T, name string) (*models.Workspace, *models.Item) {
	t.Helper()
	ws := mustWorkspace(t, w.srv, name, w.owner.ID)
	if err := w.srv.store.AddWorkspaceMember(ws.ID, w.user.ID, "viewer"); err != nil {
		t.Fatal(err)
	}
	return ws, mustItem(t, w.srv, ws.ID, mustCollection(t, w.srv, ws.ID, "Things").ID, name+" item")
}

func wantExportField(t *testing.T, what string, e map[string]json.RawMessage, field, want string) {
	t.Helper()
	if got := string(e[field]); got != want {
		t.Errorf("%s: %s = %s\nwant %s", what, field, got, want)
	}
}

// wantExportedPlaces checks the title of every exported star and the slug of
// every exported tab, in order.
func wantExportedPlaces(t *testing.T, what string, e map[string]json.RawMessage, titles, slugs string) {
	t.Helper()
	var stars []struct {
		Title string `json:"title"`
	}
	var tabs []struct {
		Slug string `json:"workspace_slug"`
	}
	for field, into := range map[string]any{"starred_items": &stars, "workspace_tabs": &tabs} {
		if len(e[field]) == 0 || string(e[field]) == "null" {
			t.Errorf("%s: %s is missing or null", what, field)
			return
		}
		if err := json.Unmarshal(e[field], into); err != nil {
			t.Fatalf("%s: %s: %v", what, field, err)
		}
	}
	var gotTitles, gotSlugs []string
	for _, s := range stars {
		gotTitles = append(gotTitles, s.Title)
	}
	for _, tb := range tabs {
		gotSlugs = append(gotSlugs, tb.Slug)
	}
	if got := strings.Join(gotTitles, ","); got != titles {
		t.Errorf("%s: exported stars %q, want %q", what, got, titles)
	}
	if got := strings.Join(gotSlugs, ","); got != slugs {
		t.Errorf("%s: exported tabs %q, want %q", what, got, slugs)
	}
}

// exportWithCookieOnly calls the handler with a session cookie the middleware
// resolved no user from.
func (w *recentWorld) exportWithCookieOnly(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	r := httptest.NewRequest("GET", accountExportPath, nil)
	r.AddCookie(&http.Cookie{Name: sessionCookieName(w.srv.secureCookies), Value: w.tok})
	rr := httptest.NewRecorder()
	w.srv.handleExportAccount(rr, r)
	return exportFields(t, rr)
}

func TestExportStarsAndTabs_CookieCarriesBoth(t *testing.T) {
	t.Parallel()
	w := newRecentWorld(t)
	e := w.export(t)
	wantExportField(t, "empty", e, "starred_items", "[]")
	wantExportField(t, "empty", e, "workspace_tabs", "[]")

	second, inSecond := w.secondWorkspace(t, "Second")
	closed := w.item(t, "tasks", "Closed", `{"status":"done"}`, nil)
	w.star(t, inSecond, "2031-03-10T08:00:00Z")
	w.star(t, closed, "2031-03-10T09:00:00Z")
	if open, err := w.srv.store.ListStarredItems(w.user.ID, w.ws.ID, false); err != nil || len(open) != 0 {
		t.Fatalf("instrument: the closed item is listed as open: %+v %v", open, err)
	}
	// The second tab of the bar is stored first and opened first.
	w.tab(t, w.ws, 1, true, nil, "2031-03-09T07:00:00Z")
	w.tab(t, second, 0, false, "/agendaowner/second/things?view=board", "2031-03-09T08:00:00Z")

	rr := doRequestWithCookie(w.srv, "GET", accountExportPath, nil, w.tok)
	e = exportFields(t, rr)
	wantExportField(t, "filled", e, "starred_items", fmt.Sprintf(
		`[{"item_id":%q,"ref":%q,"title":"Closed","workspace_slug":%q,"starred_at":"2031-03-10T09:00:00Z"},`+
			`{"item_id":%q,"ref":%q,"title":"Second item","workspace_slug":%q,"starred_at":"2031-03-10T08:00:00Z"}]`,
		closed.ID, closed.Ref, w.ws.Slug, inSecond.ID, inSecond.Ref, second.Slug))
	wantExportField(t, "filled", e, "workspace_tabs", fmt.Sprintf(
		`[{"workspace_slug":%q,"position":0,"ephemeral":false,"last_route":"/agendaowner/second/things?view=board","opened_at":"2031-03-09T08:00:00Z"},`+
			`{"workspace_slug":%q,"position":1,"ephemeral":true,"opened_at":"2031-03-09T07:00:00Z"}]`,
		second.Slug, w.ws.Slug))

	last := -1
	for _, field := range []string{"user", "workspace_groups", "recent_items", "starred_items", "workspace_tabs", "workspaces", "complete"} {
		at := strings.Index(rr.Body.String(), "\n  \""+field+"\": ")
		if at <= last {
			t.Errorf("%s is missing or out of order:\n%s", field, rr.Body.String())
		}
		last = at
	}
}

func TestExportStarsAndTabs_BearerCarriesBoth(t *testing.T) {
	t.Parallel()
	w := newRecentWorld(t)
	a := w.item(t, "tasks", "Alpha", `{}`, nil)
	w.star(t, a, "2031-03-10T09:00:00Z")
	w.tab(t, w.ws, 0, false, nil, "2031-03-09T08:00:00Z")
	recentStatus(t, "record", w.post(recentView{a.ID, 0}), 200, "")
	cli, err := w.srv.store.CreateSession(w.user.ID, "cli-browser-auth", "127.0.0.1", "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for what, bearer := range map[string]string{"PAT": recentPAT(t, w.srv, w.user), "CLI session": cli} {
		e := exportFields(t, doRequestWithBearer(w.srv, "GET", accountExportPath, bearer, nil))
		wantExportedPlaces(t, what, e, "Alpha", w.ws.Slug)
		if raw, ok := e["recent_items"]; ok {
			t.Errorf("%s: the export carries recent_items: %s", what, raw)
		}
	}
}

func TestExportStarsAndTabs_TokenAllowListNarrowsBoth(t *testing.T) {
	t.Parallel()
	w := newRecentWorld(t)
	second, inSecond := w.secondWorkspace(t, "Second")
	w.star(t, w.item(t, "tasks", "Alpha", `{}`, nil), "2031-03-10T09:00:00Z")
	w.star(t, inSecond, "2031-03-10T08:00:00Z")
	w.tab(t, w.ws, 0, false, nil, "2031-03-09T08:00:00Z")
	w.tab(t, second, 1, false, nil, "2031-03-09T08:00:00Z")

	wantExportedPlaces(t, "unrestricted token", exportFields(t, groupRequest(w.srv, w.user, "GET", accountExportPath, "")),
		"Alpha,Second item", w.ws.Slug+","+second.Slug)
	for _, tc := range []struct{ allowed, titles, slugs string }{
		{w.ws.Slug, "Alpha", w.ws.Slug},
		{second.Slug, "Second item", second.Slug},
		{"no-such-workspace", "", ""},
	} {
		rr := groupRequest(w.srv, w.user, "GET", accountExportPath, "", func(c context.Context) context.Context {
			return WithTokenAllowedWorkspaces(c, []string{tc.allowed})
		})
		wantExportedPlaces(t, "token for "+tc.allowed, exportFields(t, rr), tc.titles, tc.slugs)
	}
}

func TestExportStarsAndTabs_LostAccessIsNotExported(t *testing.T) {
	t.Parallel()
	w := newRecentWorld(t)
	s := w.srv.store
	lostWS, lost := w.secondWorkspace(t, "Lost")
	goneWS, gone := w.secondWorkspace(t, "Gone")
	w.star(t, w.item(t, "tasks", "Kept", `{}`, nil), "2031-03-10T09:05:00Z")
	w.star(t, w.item(t, "ideas", "Restricted", `{}`, nil), "2031-03-10T09:04:00Z")
	archived := w.item(t, "tasks", "Archived", `{}`, nil)
	w.star(t, archived, "2031-03-10T09:03:00Z")
	w.star(t, lost, "2031-03-10T09:02:00Z")
	w.star(t, gone, "2031-03-10T09:01:00Z")
	w.tab(t, w.ws, 0, false, nil, "2031-03-09T08:00:00Z")
	w.tab(t, lostWS, 1, false, nil, "2031-03-09T08:00:00Z")
	w.tab(t, goneWS, 2, false, nil, "2031-03-09T08:00:00Z")
	if err := s.StarItem(w.owner.ID, w.item(t, "tasks", "Starred by the owner", `{}`, nil).ID); err != nil {
		t.Fatal(err)
	}
	titles, slugs := "Kept,Restricted,Archived,Lost item,Gone item", w.ws.Slug+","+lostWS.Slug+","+goneWS.Slug
	wantExportedPlaces(t, "instrument: while readable", w.export(t), titles, slugs)
	wantExportedPlaces(t, "instrument: while readable, with no user in the context", w.exportWithCookieOnly(t), titles, slugs)

	if err := s.RemoveWorkspaceMember(lostWS.ID, w.user.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteItem(archived.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMemberCollectionAccess(w.ws.ID, w.user.ID, "specific", []string{w.colls["tasks"].ID}); err != nil {
		t.Fatal(err)
	}
	// Only the workspace row is marked, so its stars and tabs stay stored.
	if _, err := s.DB().Exec(`UPDATE workspaces SET deleted_at = '2031-01-01T00:00:00Z' WHERE id = ?`, goneWS.ID); err != nil {
		t.Fatal(err)
	}
	// Removing the member deletes the tab; a row left behind must not show.
	if _, err := s.DB().Exec(`DELETE FROM user_workspace_tabs WHERE user_id = ? AND workspace_id = ?`, w.user.ID, lostWS.ID); err != nil {
		t.Fatal(err)
	}
	w.tab(t, lostWS, 1, false, "/agendaowner/lost", "2031-03-09T08:00:00Z")
	if stars, tabs := count(t, w.srv, `SELECT COUNT(*) FROM item_stars WHERE user_id = ?`, w.user.ID),
		count(t, w.srv, `SELECT COUNT(*) FROM user_workspace_tabs WHERE user_id = ?`, w.user.ID); stars != 5 || tabs != 3 {
		t.Fatalf("instrument: %d stars and %d tabs stored, want 5 and 3", stars, tabs)
	}

	wantExportedPlaces(t, "cookie", w.export(t), "Kept", w.ws.Slug)
	wantExportedPlaces(t, "PAT", exportFields(t, doRequestWithBearer(w.srv, "GET", accountExportPath, recentPAT(t, w.srv, w.user), nil)), "Kept", w.ws.Slug)
	wantExportedPlaces(t, "with no user in the context", w.exportWithCookieOnly(t), "Kept", w.ws.Slug)
}

func TestExportStarsAndTabs_ReadFailureBeforeBody(t *testing.T) {
	t.Parallel()
	for _, table := range []string{"item_stars", "user_workspace_tabs"} {
		t.Run(table, func(t *testing.T) {
			t.Parallel()
			w := newRecentWorld(t)
			pat := recentPAT(t, w.srv, w.user)
			if _, err := w.srv.store.DB().Exec(`DROP TABLE ` + table); err != nil {
				t.Fatal(err)
			}
			for what, rr := range map[string]*httptest.ResponseRecorder{
				"cookie": doRequestWithCookie(w.srv, "GET", accountExportPath, nil, w.tok),
				"PAT":    doRequestWithBearer(w.srv, "GET", accountExportPath, pat, nil),
			} {
				recentStatus(t, what, rr, 500, "internal_error")
				if rr.Header().Get("Content-Disposition") != "" || strings.Contains(rr.Body.String(), `"format"`) {
					t.Errorf("%s: the body started: %s", what, rr.Body.String())
				}
			}
		})
	}
}
