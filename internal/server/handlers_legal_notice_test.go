package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

const (
	meLegalNoticePath     = "/api/v1/me/legal-notice"
	meLegalNoticeSeenPath = "/api/v1/me/legal-notice/seen"
	adminLegalNoticePath  = "/api/v1/admin/legal-notice"
)

func sampleLegalNotice(version, effectiveDate string) models.LegalNotice {
	return models.LegalNotice{
		Version:            version,
		Documents:          []string{"privacy", "terms", "dpa", "subprocessors"},
		Summary:            "We updated our privacy policy and terms of service.",
		EffectiveDate:      effectiveDate,
		PrivacyURL:         "https://getpad.dev/privacy",
		TermsURL:           "https://getpad.dev/terms",
		PrivacyPreviousURL: "https://getpad.dev/privacy/previous",
		TermsPreviousURL:   "https://getpad.dev/terms/previous",
		DPAURL:             "https://getpad.dev/dpa",
		SubprocessorsURL:   "https://getpad.dev/subprocessors",
	}
}

func setServerClock(srv *Server, now time.Time) {
	fn := func() time.Time { return now }
	srv.clock.Store(&fn)
}

func setUserCreatedAt(t *testing.T, srv *Server, userID string, createdAt time.Time) {
	t.Helper()
	val := ""
	if !createdAt.IsZero() {
		val = createdAt.UTC().Format(time.RFC3339)
	}
	if _, err := srv.store.DB().Exec(`UPDATE users SET created_at = ? WHERE id = ?`, val, userID); err != nil {
		t.Fatalf("setUserCreatedAt: %v", err)
	}
}

func publishNotice(t *testing.T, srv *Server, adminCookie string, n models.LegalNotice) models.LegalNotice {
	t.Helper()
	rr := doRequestWithCookie(srv, "PUT", adminLegalNoticePath, n, adminCookie)
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT %s: status=%d body=%s", adminLegalNoticePath, rr.Code, rr.Body.String())
	}
	var resp struct {
		Notice *models.LegalNotice `json:"notice"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode admin PUT: %v body=%s", err, rr.Body.String())
	}
	if resp.Notice == nil {
		t.Fatalf("PUT returned null notice: %s", rr.Body.String())
	}
	return *resp.Notice
}

func TestLegalNotice_NoneConfigured(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	bootstrapFirstUser(t, srv, "admin@example.test", "Admin")
	user := mustUser(t, srv, "member@example.test", "member", "")
	tok := recentCookie(t, srv, user)

	rr := doRequestWithCookie(srv, "GET", meLegalNoticePath, nil, tok)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET %s: status=%d body=%s", meLegalNoticePath, rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Errorf("Cache-Control = %q, want private, no-store", got)
	}
	var body map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if v, ok := body["notice"]; !ok || v != nil {
		t.Fatalf("notice = %#v (present=%v), want null", v, ok)
	}

	// Unreadable JSON in platform_settings is treated as no notice.
	if err := srv.store.SetPlatformSetting(settingLegalNotice, "{not-json"); err != nil {
		t.Fatal(err)
	}
	rrCorrupt := doRequestWithCookie(srv, "GET", meLegalNoticePath, nil, tok)
	if rrCorrupt.Code != http.StatusOK {
		t.Fatalf("GET with corrupt JSON: status=%d body=%s", rrCorrupt.Code, rrCorrupt.Body.String())
	}
	body = nil
	if err := json.Unmarshal(rrCorrupt.Body.Bytes(), &body); err != nil || body["notice"] != nil {
		t.Fatalf("corrupt JSON notice = %#v err=%v", body, err)
	}
}

func TestLegalNotice_ShownToExistingAccountOmitsPublishedAt(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	setServerClock(srv, time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC))
	adminCookie := bootstrapFirstUser(t, srv, "admin@example.test", "Admin")
	user := mustUser(t, srv, "member@example.test", "member", "")
	setUserCreatedAt(t, srv, user.ID, time.Date(2026, 3, 15, 10, 0, 0, 0, time.UTC))
	tok := recentCookie(t, srv, user)

	want := sampleLegalNotice("2026-05", "2026-05-01")
	published := publishNotice(t, srv, adminCookie, want)
	if published.PublishedAt == "" {
		t.Fatal("admin PUT did not set published_at")
	}

	rr := doRequestWithCookie(srv, "GET", meLegalNoticePath, nil, tok)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET: status=%d body=%s", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Errorf("Cache-Control = %q, want private, no-store", got)
	}
	var raw struct {
		Notice map[string]any `json:"notice"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode raw: %v", err)
	}
	if raw.Notice == nil {
		t.Fatalf("expected notice, got null: %s", rr.Body.String())
	}
	if _, hasPublishedAt := raw.Notice["published_at"]; hasPublishedAt {
		t.Fatalf("/me/legal-notice must omit published_at, got: %s", rr.Body.String())
	}
	for _, key := range []string{
		"version", "documents", "summary", "effective_date",
		"privacy_url", "terms_url", "privacy_previous_url", "terms_previous_url",
		"dpa_url", "subprocessors_url",
	} {
		if _, ok := raw.Notice[key]; !ok {
			t.Errorf("missing expected field %q in %s", key, rr.Body.String())
		}
	}
}

func TestLegalNotice_CreatedAtCutoffRules(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	setServerClock(srv, time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC))
	adminCookie := bootstrapFirstUser(t, srv, "admin@example.test", "Admin")
	publishNotice(t, srv, adminCookie, sampleLegalNotice("2026-05", "2026-05-01"))

	cases := []struct {
		name      string
		createdAt time.Time
		wantShown bool
	}{
		{"one second before effective date", time.Date(2026, 4, 30, 23, 59, 59, 0, time.UTC), true},
		{"on effective date 00:00 UTC", time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC), false},
		{"after effective date", time.Date(2026, 5, 2, 12, 0, 0, 0, time.UTC), false},
		{"after published_at but before effective_date", time.Date(2026, 4, 15, 8, 30, 0, 0, time.UTC), true},
		{"zero CreatedAt", time.Time{}, true},
	}

	for i, tc := range cases {
		u := mustUser(t, srv, "cutoff-"+itoa(i)+"@example.test", "cutoff"+itoa(i), "")
		setUserCreatedAt(t, srv, u.ID, tc.createdAt)
		tok := recentCookie(t, srv, u)
		rr := doRequestWithCookie(srv, "GET", meLegalNoticePath, nil, tok)
		if rr.Code != http.StatusOK {
			t.Fatalf("%s: status=%d body=%s", tc.name, rr.Code, rr.Body.String())
		}
		var resp struct {
			Notice *models.LegalNotice `json:"notice"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatalf("%s: decode: %v", tc.name, err)
		}
		if (resp.Notice != nil) != tc.wantShown {
			t.Errorf("%s: shown=%v, want %v (body=%s)", tc.name, resp.Notice != nil, tc.wantShown, rr.Body.String())
		}
	}
}

func TestLegalNotice_DismissIdempotentAndStaleAndBump(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	setServerClock(srv, time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC))
	adminCookie := bootstrapFirstUser(t, srv, "admin@example.test", "Admin")
	user := mustUser(t, srv, "member@example.test", "member", "")
	setUserCreatedAt(t, srv, user.ID, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	tok := recentCookie(t, srv, user)

	// No notice configured -> POST /seen returns 409 notice_superseded.
	rr := doRequestWithCookie(srv, "POST", meLegalNoticeSeenPath, map[string]string{"version": "v1"}, tok)
	if rr.Code != http.StatusConflict || errorCode(t, rr) != "notice_superseded" {
		t.Fatalf("no notice POST /seen: status=%d code=%s body=%s", rr.Code, errorCode(t, rr), rr.Body.String())
	}

	// Publish v1.
	pub1 := publishNotice(t, srv, adminCookie, sampleLegalNotice("v1", "2026-05-01"))

	// Malformed JSON and empty version -> 400 bad_request.
	reqBad := httptest.NewRequest("POST", meLegalNoticeSeenPath, strings.NewReader("{bad"))
	reqBad.Header.Set("Content-Type", "application/json")
	reqBad.RemoteAddr = "192.0.2.1:1234"
	csrf := strings.Repeat("0123456789abcdef", 4)
	reqBad.Header.Set("X-CSRF-Token", csrf)
	reqBad.AddCookie(&http.Cookie{Name: "pad_session", Value: tok})
	reqBad.AddCookie(&http.Cookie{Name: "pad_csrf", Value: csrf})
	rrBad := httptest.NewRecorder()
	srv.ServeHTTP(rrBad, reqBad)
	if rrBad.Code != http.StatusBadRequest || errorCode(t, rrBad) != "bad_request" {
		t.Fatalf("malformed JSON: status=%d code=%s", rrBad.Code, errorCode(t, rrBad))
	}

	rrEmpty := doRequestWithCookie(srv, "POST", meLegalNoticeSeenPath, map[string]string{"version": ""}, tok)
	if rrEmpty.Code != http.StatusBadRequest || errorCode(t, rrEmpty) != "bad_request" {
		t.Fatalf("empty version: status=%d code=%s", rrEmpty.Code, errorCode(t, rrEmpty))
	}

	// Stale version -> 409 notice_superseded, nothing written.
	rrStale := doRequestWithCookie(srv, "POST", meLegalNoticeSeenPath, map[string]string{"version": "v0"}, tok)
	if rrStale.Code != http.StatusConflict || errorCode(t, rrStale) != "notice_superseded" {
		t.Fatalf("stale version: status=%d code=%s body=%s", rrStale.Code, errorCode(t, rrStale), rrStale.Body.String())
	}
	if n := count(t, srv, `SELECT COUNT(*) FROM user_legal_notices WHERE user_id = ?`, user.ID); n != 0 {
		t.Fatalf("stale POST wrote %d rows, want 0", n)
	}

	// Dismiss v1 twice -> one row, same seen_at, then GET -> null.
	rr1 := doRequestWithCookie(srv, "POST", meLegalNoticeSeenPath, map[string]string{"version": "v1"}, tok)
	if rr1.Code != http.StatusOK {
		t.Fatalf("first dismiss: status=%d body=%s", rr1.Code, rr1.Body.String())
	}
	if _, err := srv.store.DB().Exec(`UPDATE user_legal_notices SET seen_at = '2026-04-01T12:00:00Z' WHERE user_id = ? AND version = 'v1'`, user.ID); err != nil {
		t.Fatal(err)
	}
	rr2 := doRequestWithCookie(srv, "POST", meLegalNoticeSeenPath, map[string]string{"version": "v1"}, tok)
	if rr2.Code != http.StatusOK {
		t.Fatalf("second dismiss: status=%d body=%s", rr2.Code, rr2.Body.String())
	}
	rows, err := srv.store.ListLegalNoticesSeen(user.ID)
	if err != nil {
		t.Fatalf("ListLegalNoticesSeen: %v", err)
	}
	if len(rows) != 1 || rows[0].Version != "v1" || rows[0].SeenAt != "2026-04-01T12:00:00Z" {
		t.Fatalf("after double dismiss: rows=%+v", rows)
	}
	rrGet := doRequestWithCookie(srv, "GET", meLegalNoticePath, nil, tok)
	var getResp struct {
		Notice *models.LegalNotice `json:"notice"`
	}
	if err := json.Unmarshal(rrGet.Body.Bytes(), &getResp); err != nil || getResp.Notice != nil {
		t.Fatalf("GET after dismiss: err=%v body=%s", err, rrGet.Body.String())
	}

	// PUT with only a summary change keeps published_at.
	setServerClock(srv, time.Date(2026, 4, 2, 15, 0, 0, 0, time.UTC))
	edited := sampleLegalNotice("v1", "2026-05-01")
	edited.Summary = "Updated summary wording only."
	pubEdited := publishNotice(t, srv, adminCookie, edited)
	if pubEdited.PublishedAt != pub1.PublishedAt {
		t.Fatalf("PUT with same version changed published_at: got %q, want %q", pubEdited.PublishedAt, pub1.PublishedAt)
	}

	// Bump to v2 -> shown again; dismiss -> two rows.
	setServerClock(srv, time.Date(2026, 4, 5, 9, 0, 0, 0, time.UTC))
	pub2 := publishNotice(t, srv, adminCookie, sampleLegalNotice("v2", "2026-06-01"))
	if pub2.PublishedAt == pub1.PublishedAt {
		t.Fatalf("bump to v2 kept old published_at %q", pub2.PublishedAt)
	}
	rrGet2 := doRequestWithCookie(srv, "GET", meLegalNoticePath, nil, tok)
	if err := json.Unmarshal(rrGet2.Body.Bytes(), &getResp); err != nil || getResp.Notice == nil || getResp.Notice.Version != "v2" {
		t.Fatalf("GET after bump: err=%v body=%s", err, rrGet2.Body.String())
	}
	rrDismiss2 := doRequestWithCookie(srv, "POST", meLegalNoticeSeenPath, map[string]string{"version": "v2"}, tok)
	if rrDismiss2.Code != http.StatusOK {
		t.Fatalf("dismiss v2: status=%d body=%s", rrDismiss2.Code, rrDismiss2.Body.String())
	}
	rows, err = srv.store.ListLegalNoticesSeen(user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Version != "v1" || rows[1].Version != "v2" {
		t.Fatalf("after bump dismiss: rows=%+v", rows)
	}
}

func TestLegalNotice_BrowserSessionGate(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	adminCookie := bootstrapFirstUser(t, srv, "admin@example.test", "Admin")
	user := mustUser(t, srv, "member@example.test", "member", "")
	other := mustUser(t, srv, "other@example.test", "other", "")
	setUserCreatedAt(t, srv, user.ID, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	tok := recentCookie(t, srv, user)
	pat := recentPAT(t, srv, user)
	cli, err := srv.store.CreateSession(user.ID, "cli-browser-auth", "127.0.0.1", "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	publishNotice(t, srv, adminCookie, sampleLegalNotice("v1", "2026-05-01"))

	routes := []struct {
		method string
		path   string
		body   any
		raw    string
	}{
		{"GET", meLegalNoticePath, nil, ""},
		{"POST", meLegalNoticeSeenPath, map[string]string{"version": "v1"}, `{"version":"v1"}`},
	}

	for _, rt := range routes {
		for what, bearer := range map[string]string{"PAT": pat, "CLI": cli} {
			rr := doRequestWithBearer(srv, rt.method, rt.path, bearer, rt.body)
			if rr.Code != http.StatusForbidden || errorCode(t, rr) != "session_required" {
				t.Errorf("%s %s with %s: status=%d code=%s", rt.method, rt.path, what, rr.Code, errorCode(t, rr))
			}
		}

		app := func(ctx context.Context) context.Context { return context.WithValue(ctx, appCtxKey{}, &appContext{}) }
		rrApp := groupRequest(srv, user, rt.method, rt.path, rt.raw, app)
		if rrApp.Code != http.StatusNotFound || errorCode(t, rrApp) != "not_found" {
			t.Errorf("%s %s as app: status=%d code=%s", rt.method, rt.path, rrApp.Code, errorCode(t, rrApp))
		}

		rrNoUser := groupRequest(srv, nil, rt.method, rt.path, rt.raw)
		if rrNoUser.Code != http.StatusUnauthorized || errorCode(t, rrNoUser) != "unauthorized" {
			t.Errorf("%s %s with no user: status=%d code=%s", rt.method, rt.path, rrNoUser.Code, errorCode(t, rrNoUser))
		}

		// Expected-user mismatch -> 409 user_mismatch.
		req := httptest.NewRequest(rt.method, rt.path, strings.NewReader(rt.raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(expectedUserHeader, other.ID)
		req.RemoteAddr = "192.0.2.1:1234"
		csrf := strings.Repeat("0123456789abcdef", 4)
		req.Header.Set("X-CSRF-Token", csrf)
		req.AddCookie(&http.Cookie{Name: "pad_session", Value: tok})
		req.AddCookie(&http.Cookie{Name: "pad_csrf", Value: csrf})
		rrMis := httptest.NewRecorder()
		srv.ServeHTTP(rrMis, req)
		if rrMis.Code != http.StatusConflict || errorCode(t, rrMis) != "user_mismatch" {
			t.Errorf("%s %s expected-user mismatch: status=%d code=%s", rt.method, rt.path, rrMis.Code, errorCode(t, rrMis))
		}
	}
}

func TestLegalNotice_UnverifiedCloudUserCanDismiss(t *testing.T) {
	t.Parallel()
	srv, mails := newCloudEmailServer(t)
	admin, err := srv.store.GetUserByEmail("admin@pad.test")
	if err != nil || admin == nil {
		t.Fatalf("GetUserByEmail admin: %v", err)
	}
	adminCookie := recentCookie(t, srv, admin)
	publishNotice(t, srv, adminCookie, sampleLegalNotice("v1", "2099-01-01"))

	// Register an unverified cloud user.
	rr := doRequest(srv, "POST", "/api/v1/auth/register", map[string]string{
		"email":    "unverified-legal@pad.test",
		"name":     "Unverified",
		"password": "correct-horse-battery-staple",
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("register: status=%d body=%s", rr.Code, rr.Body.String())
	}
	var reg struct {
		Token string `json:"token"`
	}
	parseJSON(t, rr, &reg)
	// Drain the registration verification email.
	_ = waitMail(t, mails)

	u, err := srv.store.GetUserByEmail("unverified-legal@pad.test")
	if err != nil || u == nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if u.IsEmailVerified() {
		t.Fatal("expected unverified cloud user")
	}

	// Unverified user can GET and POST /seen.
	rrGet := doRequestWithCookie(srv, "GET", meLegalNoticePath, nil, reg.Token)
	if rrGet.Code != http.StatusOK {
		t.Fatalf("GET as unverified: status=%d body=%s", rrGet.Code, rrGet.Body.String())
	}
	rrSeen := doRequestWithCookie(srv, "POST", meLegalNoticeSeenPath, map[string]string{"version": "v1"}, reg.Token)
	if rrSeen.Code != http.StatusOK {
		t.Fatalf("POST /seen as unverified: status=%d body=%s", rrSeen.Code, rrSeen.Body.String())
	}
	seen, err := srv.store.HasSeenLegalNotice(u.ID, "v1")
	if err != nil || !seen {
		t.Fatalf("HasSeenLegalNotice: seen=%v err=%v", seen, err)
	}
}

func TestLegalNotice_NeverSendsEmail(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	adminCookie := bootstrapFirstUser(t, srv, "admin@example.test", "Admin")
	sender, mails := newMailSink(t)
	srv.SetEmailSender(sender)

	user := mustUser(t, srv, "member@example.test", "member", "")
	setUserCreatedAt(t, srv, user.ID, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	tok := recentCookie(t, srv, user)

	publishNotice(t, srv, adminCookie, sampleLegalNotice("v1", "2026-05-01"))
	if rr := doRequestWithCookie(srv, "POST", meLegalNoticeSeenPath, map[string]string{"version": "v1"}, tok); rr.Code != http.StatusOK {
		t.Fatalf("dismiss v1: status=%d body=%s", rr.Code, rr.Body.String())
	}
	publishNotice(t, srv, adminCookie, sampleLegalNotice("v2", "2026-06-01"))

	select {
	case m := <-mails:
		t.Fatalf("unexpected email sent: to=%q subject=%q", m.to, m.subject)
	case <-time.After(200 * time.Millisecond):
	}
}

// An account the notice is not shown to (created on or after the effective
// date) cannot record a dismissal of it either.
func TestLegalNotice_IneligibleAccountCannotRecord(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	setServerClock(srv, time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC))
	adminCookie := bootstrapFirstUser(t, srv, "admin@example.test", "Admin")
	publishNotice(t, srv, adminCookie, sampleLegalNotice("v1", "2026-05-01"))

	user := mustUser(t, srv, "late@example.test", "late", "")
	setUserCreatedAt(t, srv, user.ID, time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC))
	tok := recentCookie(t, srv, user)

	rr := doRequestWithCookie(srv, "POST", meLegalNoticeSeenPath, map[string]string{"version": "v1"}, tok)
	if rr.Code != http.StatusConflict || errorCode(t, rr) != "notice_superseded" {
		t.Fatalf("ineligible POST /seen: status=%d code=%s body=%s", rr.Code, errorCode(t, rr), rr.Body.String())
	}
	seen, err := srv.store.HasSeenLegalNotice(user.ID, "v1")
	if err != nil {
		t.Fatal(err)
	}
	if seen {
		t.Fatal("an ineligible account recorded a dismissal")
	}
}
