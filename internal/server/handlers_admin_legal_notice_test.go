package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestAdminLegalNotice_ValidationTable(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	setServerClock(srv, time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC))
	adminCookie := bootstrapFirstUser(t, srv, "admin@example.test", "Admin")

	validBase := func() models.LegalNotice {
		return models.LegalNotice{
			Version:       "2026.05-rc_1",
			Documents:     []string{"privacy", "terms"},
			Summary:       "Updated privacy policy and terms.",
			EffectiveDate: "2026-05-01",
			PrivacyURL:    "https://getpad.dev/privacy",
			TermsURL:      "https://getpad.dev/terms",
		}
	}

	cases := []struct {
		name      string
		mutate    func(*models.LegalNotice)
		wantField string
	}{
		{
			name:      "bad version characters",
			mutate:    func(n *models.LegalNotice) { n.Version = "2026/05 bad!" },
			wantField: "version",
		},
		{
			name:      "empty summary",
			mutate:    func(n *models.LegalNotice) { n.Summary = "   " },
			wantField: "summary",
		},
		{
			name:      "401-rune summary",
			mutate:    func(n *models.LegalNotice) { n.Summary = strings.Repeat("a", 401) },
			wantField: "summary",
		},
		{
			name:      "summary with newline",
			mutate:    func(n *models.LegalNotice) { n.Summary = "line one\nline two" },
			wantField: "summary",
		},
		{
			name:      "invalid date 2026-02-30",
			mutate:    func(n *models.LegalNotice) { n.EffectiveDate = "2026-02-30" },
			wantField: "effective_date",
		},
		{
			name:      "missing privacy_url",
			mutate:    func(n *models.LegalNotice) { n.PrivacyURL = "" },
			wantField: "privacy_url",
		},
		{
			name:      "ftp URL",
			mutate:    func(n *models.LegalNotice) { n.TermsURL = "ftp://getpad.dev/terms" },
			wantField: "terms_url",
		},
		{
			name:      "unknown document",
			mutate:    func(n *models.LegalNotice) { n.Documents = []string{"privacy", "cookies"} },
			wantField: "documents",
		},
		{
			name:      "duplicate document",
			mutate:    func(n *models.LegalNotice) { n.Documents = []string{"privacy", "privacy"} },
			wantField: "documents",
		},
		{
			name:      "empty documents",
			mutate:    func(n *models.LegalNotice) { n.Documents = nil },
			wantField: "documents",
		},
		{
			name:      "dpa listed without dpa_url",
			mutate:    func(n *models.LegalNotice) { n.Documents = []string{"privacy", "dpa"} },
			wantField: "dpa_url",
		},
		{
			name:      "subprocessors listed without subprocessors_url",
			mutate:    func(n *models.LegalNotice) { n.Documents = []string{"terms", "subprocessors"} },
			wantField: "subprocessors_url",
		},
		{
			name:      "invalid optional previous URL",
			mutate:    func(n *models.LegalNotice) { n.PrivacyPreviousURL = "javascript:alert(1)" },
			wantField: "privacy_previous_url",
		},
	}

	for _, tc := range cases {
		n := validBase()
		tc.mutate(&n)
		rr := doRequestWithCookie(srv, "PUT", adminLegalNoticePath, n, adminCookie)
		if rr.Code != http.StatusBadRequest {
			t.Errorf("%s: status=%d, want 400 (body=%s)", tc.name, rr.Code, rr.Body.String())
			continue
		}
		if code := errorCode(t, rr); code != "validation_error" {
			t.Errorf("%s: code=%q, want validation_error", tc.name, code)
		}
		if !strings.Contains(rr.Body.String(), tc.wantField) {
			t.Errorf("%s: error message does not name field %q: %s", tc.name, tc.wantField, rr.Body.String())
		}
	}

	// Body published_at is ignored and replaced by server timestamp.
	n := validBase()
	n.PublishedAt = "1999-01-01T00:00:00Z"
	got := publishNotice(t, srv, adminCookie, n)
	if got.PublishedAt != "2026-04-01T12:00:00Z" {
		t.Fatalf("published_at = %q, want 2026-04-01T12:00:00Z (body published_at must be ignored)", got.PublishedAt)
	}
}

func TestAdminLegalNotice_Authz(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	bootstrapFirstUser(t, srv, "admin@example.test", "Admin")
	admin, err := srv.store.GetUserByEmail("admin@example.test")
	if err != nil || admin == nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	member := mustUser(t, srv, "member@example.test", "member", "")
	memberCookie := recentCookie(t, srv, member)
	adminPAT := recentPAT(t, srv, admin)

	valid := sampleLegalNotice("v1", "2026-05-01")
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		var body any
		if method == "PUT" {
			body = valid
		}
		rrMember := doRequestWithCookie(srv, method, adminLegalNoticePath, body, memberCookie)
		if rrMember.Code != http.StatusForbidden {
			t.Errorf("%s as non-admin: status=%d, want 403 (body=%s)", method, rrMember.Code, rrMember.Body.String())
		}
		rrToken := doRequestWithBearer(srv, method, adminLegalNoticePath, adminPAT, body)
		if rrToken.Code != http.StatusForbidden {
			t.Errorf("%s with admin API token: status=%d, want 403 (body=%s)", method, rrToken.Code, rrToken.Body.String())
		}
	}
}

func TestAdminLegalNotice_DeleteClearsConfigKeepsRows(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	adminCookie := bootstrapFirstUser(t, srv, "admin@example.test", "Admin")
	user := mustUser(t, srv, "member@example.test", "member", "")
	setUserCreatedAt(t, srv, user.ID, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	userCookie := recentCookie(t, srv, user)

	publishNotice(t, srv, adminCookie, sampleLegalNotice("v1", "2026-05-01"))
	if rr := doRequestWithCookie(srv, "POST", meLegalNoticeSeenPath, map[string]string{"version": "v1"}, userCookie); rr.Code != http.StatusOK {
		t.Fatalf("dismiss: status=%d body=%s", rr.Code, rr.Body.String())
	}

	rrDel := doRequestWithCookie(srv, "DELETE", adminLegalNoticePath, nil, adminCookie)
	if rrDel.Code != http.StatusNoContent && rrDel.Code != http.StatusOK {
		t.Fatalf("DELETE: status=%d body=%s", rrDel.Code, rrDel.Body.String())
	}

	rrGet := doRequestWithCookie(srv, "GET", adminLegalNoticePath, nil, adminCookie)
	if rrGet.Code != http.StatusOK {
		t.Fatalf("GET after DELETE: status=%d body=%s", rrGet.Code, rrGet.Body.String())
	}
	var resp struct {
		Notice *models.LegalNotice `json:"notice"`
	}
	if err := json.Unmarshal(rrGet.Body.Bytes(), &resp); err != nil || resp.Notice != nil {
		t.Fatalf("expected null notice after DELETE: err=%v body=%s", err, rrGet.Body.String())
	}

	rows, err := srv.store.ListLegalNoticesSeen(user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Version != "v1" {
		t.Fatalf("rows after DELETE = %+v, want v1 preserved", rows)
	}
}

func TestAdminLegalNotice_GenericSettingsRejectsLegalNotice(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	adminCookie := bootstrapFirstUser(t, srv, "admin@example.test", "Admin")

	rr := doRequestWithCookie(srv, "PATCH", "/api/v1/admin/settings", map[string]string{
		"legal_notice": `{"version":"injected"}`,
	}, adminCookie)
	if rr.Code != http.StatusOK {
		t.Fatalf("PATCH /admin/settings: status=%d body=%s", rr.Code, rr.Body.String())
	}
	stored, err := srv.store.GetPlatformSetting("legal_notice")
	if err != nil {
		t.Fatal(err)
	}
	if stored != "" {
		t.Fatalf("PATCH /admin/settings stored legal_notice=%q, want empty", stored)
	}

	// Even when set via admin legal-notice endpoint, GET /admin/settings must not expose it.
	publishNotice(t, srv, adminCookie, sampleLegalNotice("v1", "2026-05-01"))
	rrGet := doRequestWithCookie(srv, "GET", "/api/v1/admin/settings", nil, adminCookie)
	if rrGet.Code != http.StatusOK {
		t.Fatalf("GET /admin/settings: status=%d", rrGet.Code)
	}
	var settings map[string]string
	if err := json.Unmarshal(rrGet.Body.Bytes(), &settings); err != nil {
		t.Fatal(err)
	}
	if _, ok := settings["legal_notice"]; ok {
		t.Fatalf("GET /admin/settings leaked legal_notice: %v", settings)
	}
}

func TestAdminLegalNotice_UserDetailAndAccountExportIncludeRecords(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	adminCookie := bootstrapFirstUser(t, srv, "admin@example.test", "Admin")
	user := mustUser(t, srv, "member@example.test", "member", "")
	setUserCreatedAt(t, srv, user.ID, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	userCookie := recentCookie(t, srv, user)

	// Before any dismissal, both admin detail and account export carry [].
	rrDetailEmpty := doRequestWithCookie(srv, "GET", "/api/v1/admin/users/"+user.ID+"/detail", nil, adminCookie)
	if rrDetailEmpty.Code != http.StatusOK {
		t.Fatalf("detail empty: status=%d body=%s", rrDetailEmpty.Code, rrDetailEmpty.Body.String())
	}
	var detailRaw map[string]json.RawMessage
	if err := json.Unmarshal(rrDetailEmpty.Body.Bytes(), &detailRaw); err != nil {
		t.Fatal(err)
	}
	if string(detailRaw["legal_notices"]) != "[]" {
		t.Fatalf("empty detail legal_notices = %s, want []", detailRaw["legal_notices"])
	}

	expEmpty := exportFields(t, doRequestWithCookie(srv, "GET", "/api/v1/auth/export", nil, userCookie))
	if string(expEmpty["legal_notices"]) != "[]" {
		t.Fatalf("empty export legal_notices = %s, want []", expEmpty["legal_notices"])
	}

	// Dismiss v1 and v2.
	publishNotice(t, srv, adminCookie, sampleLegalNotice("v1", "2026-05-01"))
	if rr := doRequestWithCookie(srv, "POST", meLegalNoticeSeenPath, map[string]string{"version": "v1"}, userCookie); rr.Code != http.StatusOK {
		t.Fatalf("dismiss v1: %d %s", rr.Code, rr.Body.String())
	}
	publishNotice(t, srv, adminCookie, sampleLegalNotice("v2", "2026-06-01"))
	if rr := doRequestWithCookie(srv, "POST", meLegalNoticeSeenPath, map[string]string{"version": "v2"}, userCookie); rr.Code != http.StatusOK {
		t.Fatalf("dismiss v2: %d %s", rr.Code, rr.Body.String())
	}

	rrDetail := doRequestWithCookie(srv, "GET", "/api/v1/admin/users/"+user.ID+"/detail", nil, adminCookie)
	if rrDetail.Code != http.StatusOK {
		t.Fatalf("detail: status=%d body=%s", rrDetail.Code, rrDetail.Body.String())
	}
	var detail struct {
		LegalNotices []models.LegalNoticeSeen `json:"legal_notices"`
	}
	if err := json.Unmarshal(rrDetail.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.LegalNotices) != 2 || detail.LegalNotices[0].Version != "v1" || detail.LegalNotices[1].Version != "v2" {
		t.Fatalf("detail legal_notices = %+v", detail.LegalNotices)
	}
	if detail.LegalNotices[0].SeenAt == "" || detail.LegalNotices[1].SeenAt == "" {
		t.Fatalf("detail legal_notices missing seen_at: %+v", detail.LegalNotices)
	}

	exp := exportFields(t, doRequestWithCookie(srv, "GET", "/api/v1/auth/export", nil, userCookie))
	var expNotices []models.LegalNoticeSeen
	if err := json.Unmarshal(exp["legal_notices"], &expNotices); err != nil {
		t.Fatalf("decode export legal_notices: %v (raw=%s)", err, exp["legal_notices"])
	}
	if len(expNotices) != 2 || expNotices[0].Version != "v1" || expNotices[1].Version != "v2" {
		t.Fatalf("export legal_notices = %+v", expNotices)
	}
}
