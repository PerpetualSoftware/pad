package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// Recently viewed items over the API and in the account export (TASK-5110).

const recentItemsPath = "/api/v1/me/recent-items"

type recentWorld struct {
	*agendaWorld
	user *models.User // a viewer of ws, whose history the tests are about
	tok  string
	now  time.Time
}

func recentCookie(t *testing.T, srv *Server, u *models.User) string {
	t.Helper()
	tok, err := srv.store.CreateSession(u.ID, "web-test", "192.0.2.1", "", webSessionTTL)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return tok
}

func newRecentWorld(t *testing.T) *recentWorld {
	t.Helper()
	w := &recentWorld{agendaWorld: newAgendaWorld(t, "tasks", "ideas"), now: time.Date(2031, 3, 10, 9, 0, 0, 0, time.UTC)}
	w.srv.agendaClock = func() time.Time { return w.now }
	w.user = mustUser(t, w.srv, "recent-viewer@example.com", "recentviewer", "")
	w.join(t)
	w.tok = recentCookie(t, w.srv, w.user)
	return w
}

func (w *recentWorld) join(t *testing.T) {
	t.Helper()
	if err := w.srv.store.AddWorkspaceMember(w.ws.ID, w.user.ID, "viewer"); err != nil {
		t.Fatal(err)
	}
}

type recentView struct {
	ItemID string  `json:"item_id"`
	AgeMS  float64 `json:"age_ms"`
}

func (w *recentWorld) post(views ...recentView) *httptest.ResponseRecorder {
	return doRequestWithCookie(w.srv, "POST", recentItemsPath, map[string]any{"views": views}, w.tok)
}

func recentStatus(t *testing.T, what string, rr *httptest.ResponseRecorder, want int, code string) {
	t.Helper()
	if rr.Code != want {
		t.Fatalf("%s: status %d, want %d: %s", what, rr.Code, want, rr.Body.String())
	}
	if code != "" && errorCode(t, rr) != code {
		t.Fatalf("%s: code %q, want %q", what, errorCode(t, rr), code)
	}
}

func recentRows(t *testing.T, rr *httptest.ResponseRecorder) []recentItemResponse {
	t.Helper()
	recentStatus(t, "recent items", rr, http.StatusOK, "")
	var out recentItemsResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Items == nil {
		t.Fatalf("items is null: %s", rr.Body.String())
	}
	return out.Items
}

func (w *recentWorld) list(t *testing.T, tok string) []recentItemResponse {
	t.Helper()
	return recentRows(t, doRequestWithCookie(w.srv, "GET", recentItemsPath, nil, tok))
}

func recentTitles(rows []recentItemResponse) string {
	var out []string
	for _, r := range rows {
		out = append(out, r.Title)
	}
	return strings.Join(out, ",")
}

func (w *recentWorld) wantTitles(t *testing.T, what, want string) {
	t.Helper()
	if got := recentTitles(w.list(t, w.tok)); got != want {
		t.Fatalf("%s: listed %q, want %q", what, got, want)
	}
}

func (w *recentWorld) stored(t *testing.T) int {
	t.Helper()
	return count(t, w.srv, `SELECT COUNT(*) FROM user_recent_items WHERE user_id = ?`, w.user.ID)
}

func TestRecentItemsAPI_RecordAndList(t *testing.T) {
	t.Parallel()
	w := newRecentWorld(t)
	a := w.item(t, "tasks", "Alpha", `{}`, nil)
	b := w.item(t, "ideas", "Beta", `{}`, nil)

	rr := w.post(recentView{a.ID, 60_000}, recentView{b.ID, 1_500})
	rows := recentRows(t, rr)
	if got := rr.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	coll := w.colls["ideas"]
	want := recentItemResponse{ItemID: b.ID, Ref: b.Ref, Title: "Beta", CollectionSlug: coll.Slug, CollectionName: coll.Name, Icon: coll.Icon,
		Workspace: recentItemWorkspace{Slug: w.ws.Slug, Name: w.ws.Name, OwnerUsername: w.owner.Username}, AgeMS: 1_500}
	if b.Ref == "" || len(rows) != 2 || rows[0] != want || rows[1].ItemID != a.ID || rows[1].AgeMS != 60_000 {
		t.Fatalf("rows = %+v\nwant first %+v", rows, want)
	}

	// Labels are read at list time, and ages grow with the server's clock.
	title, name := "Beta renamed", "Notions"
	if _, err := w.srv.store.UpdateItem(b.ID, models.ItemUpdate{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.srv.store.UpdateCollection(coll.ID, models.CollectionUpdate{Name: &name}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.srv.store.DB().Exec(`UPDATE workspaces SET slug = 'moved-slug' WHERE id = ?`, w.ws.ID); err != nil {
		t.Fatal(err)
	}
	w.now = w.now.Add(time.Second)
	rr = doRequestWithCookie(w.srv, "GET", recentItemsPath, nil, w.tok)
	if got := rr.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Errorf("GET Cache-Control = %q", got)
	}
	got := recentRows(t, rr)[0]
	if got.Title != title || got.CollectionName != name || got.Workspace.Slug != "moved-slug" || got.AgeMS != 2_500 {
		t.Fatalf("after the renames: %+v", got)
	}
}

// The status is read at list time, by the rule /me/needs uses: the item's
// `status` field when it holds a string, else the key is left out.
func TestRecentItemsAPI_Status(t *testing.T) {
	t.Parallel()
	w := newRecentWorld(t)
	raw := func(rr *httptest.ResponseRecorder) map[string]any {
		t.Helper()
		recentStatus(t, "recent items", rr, http.StatusOK, "")
		var out struct {
			Items []map[string]any `json:"items"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		got := map[string]any{}
		for _, row := range out.Items {
			if status, ok := row["status"]; ok {
				got[row["title"].(string)] = status
			} else {
				got[row["title"].(string)] = "(none)"
			}
		}
		return got
	}
	want := func(what string, got, want map[string]any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: %v, want %v", what, got, want)
		}
	}
	open := w.item(t, "tasks", "Open", `{"status":"open"}`, nil)
	bare := w.item(t, "tasks", "Bare", `{}`, nil)
	odd := w.item(t, "ideas", "Odd", `{}`, nil)
	for id, fields := range map[string]string{bare.ID: `{"priority":"high"}`, odd.ID: `{"status":7}`} {
		if _, err := w.srv.store.DB().Exec(`UPDATE items SET fields = ? WHERE id = ?`, fields, id); err != nil {
			t.Fatal(err)
		}
	}
	want("the answer to a view", raw(w.post(recentView{open.ID, 0}, recentView{bare.ID, 1}, recentView{odd.ID, 2})),
		map[string]any{"Open": "open", "Bare": "(none)", "Odd": "(none)"})

	fields := `{"status":"done"}`
	if _, err := w.srv.store.UpdateItem(open.ID, models.ItemUpdate{Fields: &fields}); err != nil {
		t.Fatal(err)
	}
	list := func() map[string]any { return raw(doRequestWithCookie(w.srv, "GET", recentItemsPath, nil, w.tok)) }
	want("after the status changed", list(), map[string]any{"Open": "done", "Bare": "(none)", "Odd": "(none)"})

	if err := w.srv.store.DeleteItem(open.ID); err != nil {
		t.Fatal(err)
	}
	want("after it was archived", list(), map[string]any{"Bare": "(none)", "Odd": "(none)"})
	if err := w.srv.store.SetMemberCollectionAccess(w.ws.ID, w.user.ID, "specific", []string{w.colls["tasks"].ID}); err != nil {
		t.Fatal(err)
	}
	want("after access to a collection was lost", list(), map[string]any{"Bare": "(none)"})

	// The account export goes through the same list and carries no status.
	rr := doRequestWithCookie(w.srv, "GET", "/api/v1/auth/export", nil, w.tok)
	recentStatus(t, "export", rr, 200, "")
	if got := string(exportFields(t, rr)["recent_items"]); !strings.Contains(got, "Bare") || strings.Contains(got, "status") || strings.Contains(got, "fields") {
		t.Fatalf("exported recent items: %s", got)
	}
}

func TestRecentItemsAPI_OwnerOnly(t *testing.T) {
	t.Parallel()
	w := newRecentWorld(t)
	a := w.item(t, "tasks", "Private view", `{}`, nil)
	recentStatus(t, "record", w.post(recentView{a.ID, 0}), 200, "")

	admin := mustUser(t, w.srv, "recent-admin@example.com", "recentadmin", "admin")
	for who, u := range map[string]*models.User{"workspace owner": w.owner, "cookie admin": admin} {
		tok := recentCookie(t, w.srv, u)
		for _, q := range []string{"", "?user_id=" + w.user.ID, "?user=" + w.user.Username} {
			rr := doRequestWithCookie(w.srv, "GET", recentItemsPath+q, nil, tok)
			if rows := recentRows(t, rr); len(rows) != 0 {
				t.Errorf("%s read another user's history with %q: %+v", who, q, rows)
			}
		}
		rr := doRequestWithCookie(w.srv, "GET", "/api/v1/auth/export", nil, tok)
		recentStatus(t, "export", rr, 200, "")
		if got := string(exportFields(t, rr)["recent_items"]); got != "[]" {
			t.Errorf("%s's export carries another user's history: %s", who, got)
		}
		recentStatus(t, "clear", doRequestWithCookie(w.srv, "DELETE", recentItemsPath, nil, tok), http.StatusNoContent, "")
	}
	w.wantTitles(t, "the owner's own list", "Private view")
}

func TestRecentItemsAPI_UnseenItemIsNotAnOracle(t *testing.T) {
	t.Parallel()
	w := newRecentWorld(t)
	seen := w.item(t, "tasks", "Seen", `{}`, nil)
	archived := w.item(t, "tasks", "Archived", `{}`, nil)
	if err := w.srv.store.DeleteItem(archived.ID); err != nil {
		t.Fatal(err)
	}
	if err := w.srv.store.SetMemberCollectionAccess(w.ws.ID, w.user.ID, "specific", []string{w.colls["tasks"].ID}); err != nil {
		t.Fatal(err)
	}
	restricted := w.item(t, "ideas", "Restricted", `{}`, nil)
	foreignWS := mustWorkspace(t, w.srv, "Foreign", w.owner.ID)
	foreignColl := mustCollection(t, w.srv, foreignWS.ID, "Secrets")
	foreign := mustItem(t, w.srv, foreignWS.ID, foreignColl.ID, "Foreign")
	goneWS := mustWorkspace(t, w.srv, "Gone", w.owner.ID)
	gone := mustItem(t, w.srv, goneWS.ID, mustCollection(t, w.srv, goneWS.ID, "Old").ID, "Gone")
	if err := w.srv.store.AddWorkspaceMember(goneWS.ID, w.user.ID, "viewer"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.srv.store.DB().Exec(`UPDATE workspaces SET deleted_at = '2031-01-01T00:00:00Z' WHERE id = ?`, goneWS.ID); err != nil {
		t.Fatal(err)
	}

	ids := map[string]string{"unknown": "00000000-0000-4000-8000-000000000000", "not an id": "x", "empty": "", "archived": archived.ID,
		"restricted collection": restricted.ID, "foreign workspace": foreign.ID, "deleted workspace": gone.ID}
	for what, id := range ids {
		rr := w.post(recentView{id, 0})
		recentStatus(t, what, rr, 200, "")
		if got := strings.TrimSpace(rr.Body.String()); got != `{"items":[]}` {
			t.Errorf("%s: body %s", what, got)
		}
	}
	if n := w.stored(t); n != 0 {
		t.Fatalf("%d rows stored for items the caller cannot read", n)
	}

	// Beside an item the caller can read, every one of them still answers the same bytes.
	want := w.post(recentView{seen.ID, 0}).Body.String()
	for what, id := range ids {
		if got := w.post(recentView{id, 0}, recentView{seen.ID, 0}).Body.String(); got != want {
			t.Errorf("%s beside a readable item: %s\nwant %s", what, got, want)
		}
	}
	if n := w.stored(t); n != 1 {
		t.Fatalf("%d rows stored, want only the readable item", n)
	}
}

func TestRecentItemsAPI_LostAccessHides(t *testing.T) {
	t.Parallel()
	w := newRecentWorld(t)
	s := w.srv.store
	a := w.item(t, "tasks", "Alpha", `{}`, nil)
	b := w.item(t, "ideas", "Beta", `{}`, nil)
	recentStatus(t, "record", w.post(recentView{a.ID, 0}, recentView{b.ID, 1}), 200, "")
	w.wantTitles(t, "member", "Alpha,Beta")

	if err := s.SetMemberCollectionAccess(w.ws.ID, w.user.ID, "specific", []string{w.colls["tasks"].ID}); err != nil {
		t.Fatal(err)
	}
	w.wantTitles(t, "narrowed access", "Alpha")
	if err := s.SetMemberCollectionAccess(w.ws.ID, w.user.ID, "all", nil); err != nil {
		t.Fatal(err)
	}
	w.wantTitles(t, "widened access", "Alpha,Beta")

	if err := s.RemoveWorkspaceMember(w.ws.ID, w.user.ID); err != nil {
		t.Fatal(err)
	}
	w.wantTitles(t, "removed member", "")

	grant, err := s.CreateItemGrant(w.ws.ID, b.ID, w.user.ID, "view", w.owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	w.wantTitles(t, "guest of one item", "Beta")
	if err := s.DeleteItemGrant(grant.ID, w.ws.ID); err != nil {
		t.Fatal(err)
	}
	w.wantTitles(t, "revoked grant", "")

	w.join(t)
	w.wantTitles(t, "member again", "Alpha,Beta")
}

func recentPAT(t *testing.T, srv *Server, u *models.User) string {
	t.Helper()
	pat, err := srv.store.CreateAPIToken(u.ID, models.APITokenCreate{Name: "recent"}, 30, 0)
	if err != nil {
		t.Fatal(err)
	}
	return pat.Token
}

func TestRecentItemsAPI_BrowserSessionOnly(t *testing.T) {
	t.Parallel()
	w := newRecentWorld(t)
	a := w.item(t, "tasks", "Alpha", `{}`, nil)
	b := w.item(t, "tasks", "Beta", `{}`, nil)
	recentStatus(t, "record", w.post(recentView{a.ID, 0}), 200, "")
	body := map[string]any{"views": []recentView{{b.ID, 0}}}

	cli, err := w.srv.store.CreateSession(w.user.ID, "cli-browser-auth", "127.0.0.1", "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"GET", "POST", "DELETE"} {
		for what, bearer := range map[string]string{"PAT": recentPAT(t, w.srv, w.user), "CLI session": cli} {
			recentStatus(t, method+" by "+what, doRequestWithBearer(w.srv, method, recentItemsPath, bearer, body), 403, "session_required")
		}
		raw, _ := json.Marshal(body)
		// The MCP door sets the user and the token mark in the context, with no header.
		recentStatus(t, method+" by an in-process token", groupRequest(w.srv, w.user, method, recentItemsPath, string(raw)), 403, "session_required")

		app := func(ctx context.Context) context.Context { return context.WithValue(ctx, appCtxKey{}, &appContext{}) }
		got := groupRequest(w.srv, w.user, method, recentItemsPath, string(raw), app)
		recentStatus(t, method+" by an app", got, 404, "not_found")
		if needs := groupRequest(w.srv, w.user, "GET", "/api/v1/me/needs", "", app); got.Body.String() != needs.Body.String() {
			t.Errorf("%s by an app answers %s, /me/needs answers %s", method, got.Body, needs.Body)
		}
		recentStatus(t, method+" by nobody", groupRequest(w.srv, nil, method, recentItemsPath, string(raw)), 401, "unauthorized")
	}
	w.wantTitles(t, "after every refusal", "Alpha")

	// An instance with no users lets every request past the router's own check.
	empty := testServer(t)
	for _, method := range []string{"GET", "POST", "DELETE"} {
		recentStatus(t, method+" with no users", groupRequest(empty, nil, method, recentItemsPath, `{"views":[{"item_id":"x","age_ms":0}]}`), 401, "unauthorized")
	}
}

// A tab can still show one user after another tab signed in as someone else:
// the cookie is then the new user's, and the list must be neither's to touch.
func TestRecentItemsAPI_ExpectedUser(t *testing.T) {
	t.Parallel()
	w := newRecentWorld(t)
	a := w.item(t, "tasks", "Alpha", `{}`, nil)
	b := w.item(t, "tasks", "Beta", `{}`, nil)
	recentStatus(t, "record", w.post(recentView{a.ID, 0}), 200, "")
	other := mustUser(t, w.srv, "recent-other@example.com", "recentother", "")
	body := map[string]any{"views": []recentView{{b.ID, 0}}}
	as := func(method, expected string) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(method, recentItemsPath, strings.NewReader(string(raw)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(expectedUserHeader, expected)
		req.RemoteAddr = "192.0.2.1:1234"
		csrf := strings.Repeat("0123456789abcdef", 4)
		req.Header.Set("X-CSRF-Token", csrf)
		req.AddCookie(&http.Cookie{Name: "pad_session", Value: w.tok})
		req.AddCookie(&http.Cookie{Name: "pad_csrf", Value: csrf})
		rr := httptest.NewRecorder()
		w.srv.ServeHTTP(rr, req)
		return rr
	}
	var refusal string
	for _, method := range []string{"GET", "POST", "DELETE"} {
		for _, expected := range []string{other.ID, "no-such-user"} {
			rr := as(method, expected)
			recentStatus(t, method+" expecting "+expected, rr, 409, "user_mismatch")
			if refusal == "" {
				refusal = rr.Body.String()
			}
			if rr.Body.String() != refusal {
				t.Errorf("%s expecting %s answers %s, want %s", method, expected, rr.Body, refusal)
			}
		}
	}
	w.wantTitles(t, "after every mismatch", "Alpha")
	recentStatus(t, "GET as the right user", as("GET", w.user.ID), 200, "")
	recentStatus(t, "POST as the right user", as("POST", w.user.ID), 200, "")
	if n := w.stored(t); n != 2 {
		t.Fatalf("stored %d views, want 2", n)
	}
	recentStatus(t, "DELETE as the right user", as("DELETE", w.user.ID), 204, "")
}

func TestRecentItemsAPI_GetItemRecordsNothing(t *testing.T) {
	t.Parallel()
	w := newRecentWorld(t)
	a := w.item(t, "tasks", "Alpha", `{}`, nil)
	path := "/api/v1/workspaces/" + w.ws.Slug + "/items/" + a.Slug
	recentStatus(t, "GET by cookie", doRequestWithCookie(w.srv, "GET", path, nil, w.tok), 200, "")
	recentStatus(t, "GET by bearer", doRequestWithBearer(w.srv, "GET", path, recentPAT(t, w.srv, w.user), nil), 200, "")
	if n := w.stored(t); n != 0 {
		t.Fatalf("reading an item recorded %d views", n)
	}
}

func TestRecentItemsAPI_ClampsAndLimits(t *testing.T) {
	t.Parallel()
	w := newRecentWorld(t)
	var views []recentView
	for i := 0; i < 51; i++ {
		views = append(views, recentView{fmt.Sprintf("unknown-%d", i), 0})
	}
	recentStatus(t, "51 views", w.post(views...), 400, "validation_error")
	recentStatus(t, "50 views", w.post(views[:50]...), 200, "")
	recentStatus(t, "0 views", w.post([]recentView{}...), 400, "validation_error")
	recentStatus(t, "no views member", doRequestWithCookie(w.srv, "POST", recentItemsPath, map[string]any{}, w.tok), 400, "validation_error")
	recentStatus(t, "wrong type", doRequestWithCookie(w.srv, "POST", recentItemsPath, map[string]any{"views": "all"}, w.tok), 400, "bad_request")

	const maxMS = int64(366 * 24 * 60 * 60 * 1000)
	for _, tc := range []struct {
		title string
		ages  []float64
		want  int64
	}{
		{"future", []float64{-5_000}, 0},
		{"fractional", []float64{1_500.75}, 1_500},
		{"ancient", []float64{float64(maxMS) * 2}, maxMS},
		{"overflowing", []float64{1e300}, maxMS},
		{"newest first", []float64{1_000, 9_000}, 1_000},
		{"newest last", []float64{9_000, 1_000}, 1_000},
	} {
		id := w.item(t, "tasks", tc.title, `{}`, nil).ID
		var views []recentView
		for _, age := range tc.ages {
			views = append(views, recentView{id, age})
		}
		found := false
		for _, row := range recentRows(t, w.post(views...)) {
			if row.ItemID == id {
				found = true
				if row.AgeMS != tc.want {
					t.Errorf("%s: age %d, want %d", tc.title, row.AgeMS, tc.want)
				}
			}
		}
		if !found {
			t.Errorf("%s: not listed", tc.title)
		}
	}
}

func TestRecentItemsAPI_Clear(t *testing.T) {
	t.Parallel()
	w := newRecentWorld(t)
	a := w.item(t, "tasks", "Alpha", `{}`, nil)
	other := mustUser(t, w.srv, "recent-other@example.com", "recentother", "")
	if err := w.srv.store.AddWorkspaceMember(w.ws.ID, other.ID, "viewer"); err != nil {
		t.Fatal(err)
	}
	otherTok := recentCookie(t, w.srv, other)
	body := map[string]any{"views": []recentView{{a.ID, 0}}}
	recentStatus(t, "record", w.post(recentView{a.ID, 0}), 200, "")
	recentStatus(t, "record other", doRequestWithCookie(w.srv, "POST", recentItemsPath, body, otherTok), 200, "")
	for i := 0; i < 2; i++ {
		recentStatus(t, "clear", doRequestWithCookie(w.srv, "DELETE", recentItemsPath, nil, w.tok), http.StatusNoContent, "")
		w.wantTitles(t, "cleared", "")
	}
	if got := recentTitles(w.list(t, otherTok)); got != "Alpha" {
		t.Fatalf("the other user's list is %q", got)
	}
}

// --- account export ---

func exportFields(t *testing.T, rr *httptest.ResponseRecorder) map[string]json.RawMessage {
	t.Helper()
	recentStatus(t, "export", rr, 200, "")
	var e map[string]json.RawMessage
	if err := json.Unmarshal(rr.Body.Bytes(), &e); err != nil {
		t.Fatalf("export: %v\n%s", err, rr.Body.String())
	}
	if string(e["version"]) != "1" || string(e["complete"]) != "true" {
		t.Fatalf("export contract changed: %s", rr.Body.String())
	}
	return e
}

func (w *recentWorld) export(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	return exportFields(t, doRequestWithCookie(w.srv, "GET", "/api/v1/auth/export", nil, w.tok))
}

func TestRecentItemsExport_CookieCarriesTheList(t *testing.T) {
	t.Parallel()
	w := newRecentWorld(t)
	if got := string(w.export(t)["recent_items"]); got != "[]" {
		t.Fatalf("empty history exports %s", got)
	}
	a := w.item(t, "tasks", "Alpha", `{}`, nil)
	b := w.item(t, "ideas", "Beta", `{}`, nil)
	recentStatus(t, "record", w.post(recentView{a.ID, 60_000}, recentView{b.ID, 0}), 200, "")
	want := fmt.Sprintf(`[{"item_id":%q,"ref":%q,"title":"Beta","workspace_slug":%q,"viewed_at":"2031-03-10T09:00:00Z"},`+
		`{"item_id":%q,"ref":%q,"title":"Alpha","workspace_slug":%q,"viewed_at":"2031-03-10T08:59:00Z"}]`,
		b.ID, b.Ref, w.ws.Slug, a.ID, a.Ref, w.ws.Slug)
	if got := string(w.export(t)["recent_items"]); got != want {
		t.Fatalf("recent_items = %s\nwant %s", got, want)
	}
}

func TestRecentItemsExport_BearerHasNoField(t *testing.T) {
	t.Parallel()
	w := newRecentWorld(t)
	a := w.item(t, "tasks", "Alpha", `{}`, nil)
	recentStatus(t, "record", w.post(recentView{a.ID, 0}), 200, "")
	cli, err := w.srv.store.CreateSession(w.user.ID, "cli-browser-auth", "127.0.0.1", "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	// A public path lets a dead bearer fall through to the cookie beside it.
	mixed := httptest.NewRequest("GET", "/api/v1/auth/export", nil)
	mixed.Header.Set("Authorization", "Bearer padsess_dead")
	mixed.AddCookie(&http.Cookie{Name: sessionCookieName(w.srv.secureCookies), Value: w.tok})
	mixed.RemoteAddr = "192.0.2.1:1234"
	mixedRR := httptest.NewRecorder()
	w.srv.ServeHTTP(mixedRR, mixed)
	for what, rr := range map[string]*httptest.ResponseRecorder{
		"PAT":                         doRequestWithBearer(w.srv, "GET", "/api/v1/auth/export", recentPAT(t, w.srv, w.user), nil),
		"CLI session":                 doRequestWithBearer(w.srv, "GET", "/api/v1/auth/export", cli, nil),
		"in-process token":            groupRequest(w.srv, w.user, "GET", "/api/v1/auth/export", ""),
		"dead bearer beside a cookie": mixedRR,
	} {
		e := exportFields(t, rr)
		if raw, ok := e["recent_items"]; ok {
			t.Errorf("%s: the export carries recent_items: %s", what, raw)
		}
		if _, ok := e["workspace_groups"]; !ok {
			t.Errorf("%s: instrument: the export carries no workspace_groups", what)
		}
	}
}

func TestRecentItemsExport_LostAccessIsNotExported(t *testing.T) {
	t.Parallel()
	w := newRecentWorld(t)
	lostWS := mustWorkspace(t, w.srv, "Lost Sentinel", w.owner.ID)
	lost := mustItem(t, w.srv, lostWS.ID, mustCollection(t, w.srv, lostWS.ID, "Old").ID, "Lost title")
	if err := w.srv.store.AddWorkspaceMember(lostWS.ID, w.user.ID, "viewer"); err != nil {
		t.Fatal(err)
	}
	kept := w.item(t, "tasks", "Kept title", `{}`, nil)
	recentStatus(t, "record", w.post(recentView{kept.ID, 0}, recentView{lost.ID, 0}), 200, "")
	if got := string(w.export(t)["recent_items"]); !strings.Contains(got, "Lost title") {
		t.Fatalf("instrument: the row is not exported while readable: %s", got)
	}
	if err := w.srv.store.RemoveWorkspaceMember(lostWS.ID, w.user.ID); err != nil {
		t.Fatal(err)
	}
	check := func(what string, rr *httptest.ResponseRecorder) {
		t.Helper()
		got := string(exportFields(t, rr)["recent_items"])
		if !strings.Contains(got, "Kept title") || strings.Contains(got, "Lost title") || strings.Contains(got, lostWS.Slug) {
			t.Errorf("%s: recent_items = %s", what, got)
		}
	}
	check("through the router", doRequestWithCookie(w.srv, "GET", "/api/v1/auth/export", nil, w.tok))

	// The handler also accepts a session cookie the middleware resolved no user
	// from. The filter must then run for the user being exported.
	r := httptest.NewRequest("GET", "/api/v1/auth/export", nil)
	r.AddCookie(&http.Cookie{Name: sessionCookieName(w.srv.secureCookies), Value: w.tok})
	rr := httptest.NewRecorder()
	w.srv.handleExportAccount(rr, r)
	check("with no user in the context", rr)
}

func TestRecentItemsExport_ReadFailureBeforeBody(t *testing.T) {
	t.Parallel()
	w := newRecentWorld(t)
	if _, err := w.srv.store.DB().Exec(`DROP TABLE user_recent_items`); err != nil {
		t.Fatal(err)
	}
	rr := doRequestWithCookie(w.srv, "GET", "/api/v1/auth/export", nil, w.tok)
	recentStatus(t, "export", rr, 500, "internal_error")
	if rr.Header().Get("Content-Disposition") != "" || strings.Contains(rr.Body.String(), `"format"`) {
		t.Fatalf("the body started: %s", rr.Body.String())
	}
}
