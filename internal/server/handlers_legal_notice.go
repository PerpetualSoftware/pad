package server

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/PerpetualSoftware/pad/internal/models"
)

const settingLegalNotice = "legal_notice"

var (
	legalNoticeVersionRe      = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	validLegalNoticeDocuments = map[string]bool{
		"privacy":       true,
		"terms":         true,
		"dpa":           true,
		"subprocessors": true,
	}
)

// userLegalNotice is the browser-facing view of a legal notice, omitting
// published_at.
type userLegalNotice struct {
	Version            string   `json:"version"`
	Documents          []string `json:"documents"`
	Summary            string   `json:"summary"`
	EffectiveDate      string   `json:"effective_date"`
	PrivacyURL         string   `json:"privacy_url"`
	TermsURL           string   `json:"terms_url"`
	PrivacyPreviousURL string   `json:"privacy_previous_url,omitempty"`
	TermsPreviousURL   string   `json:"terms_previous_url,omitempty"`
	DPAURL             string   `json:"dpa_url,omitempty"`
	SubprocessorsURL   string   `json:"subprocessors_url,omitempty"`
}

func userLegalNoticeFrom(n models.LegalNotice) *userLegalNotice {
	return &userLegalNotice{
		Version:            n.Version,
		Documents:          n.Documents,
		Summary:            n.Summary,
		EffectiveDate:      n.EffectiveDate,
		PrivacyURL:         n.PrivacyURL,
		TermsURL:           n.TermsURL,
		PrivacyPreviousURL: n.PrivacyPreviousURL,
		TermsPreviousURL:   n.TermsPreviousURL,
		DPAURL:             n.DPAURL,
		SubprocessorsURL:   n.SubprocessorsURL,
	}
}

// validateLegalNotice checks every field of a legal notice and returns the
// first invalid JSON field name, or "" when valid. Summary is trimmed in place
// after rejecting control characters.
func validateLegalNotice(n *models.LegalNotice) string {
	if !legalNoticeVersionRe.MatchString(n.Version) {
		return "version"
	}
	if len(n.Documents) == 0 {
		return "documents"
	}
	seenDocs := make(map[string]bool, len(n.Documents))
	for _, doc := range n.Documents {
		if !validLegalNoticeDocuments[doc] || seenDocs[doc] {
			return "documents"
		}
		seenDocs[doc] = true
	}
	for _, r := range n.Summary {
		if unicode.IsControl(r) {
			return "summary"
		}
	}
	n.Summary = strings.TrimSpace(n.Summary)
	if rc := utf8.RuneCountInString(n.Summary); rc < 1 || rc > 400 {
		return "summary"
	}
	if len(n.EffectiveDate) != 10 {
		return "effective_date"
	}
	if _, err := time.Parse("2006-01-02", n.EffectiveDate); err != nil {
		return "effective_date"
	}
	if n.PrivacyURL == "" || !validHTTPURL(n.PrivacyURL) {
		return "privacy_url"
	}
	if n.TermsURL == "" || !validHTTPURL(n.TermsURL) {
		return "terms_url"
	}
	if n.PrivacyPreviousURL != "" && !validHTTPURL(n.PrivacyPreviousURL) {
		return "privacy_previous_url"
	}
	if n.TermsPreviousURL != "" && !validHTTPURL(n.TermsPreviousURL) {
		return "terms_previous_url"
	}
	if seenDocs["dpa"] && n.DPAURL == "" {
		return "dpa_url"
	}
	if n.DPAURL != "" && !validHTTPURL(n.DPAURL) {
		return "dpa_url"
	}
	if seenDocs["subprocessors"] && n.SubprocessorsURL == "" {
		return "subprocessors_url"
	}
	if n.SubprocessorsURL != "" && !validHTTPURL(n.SubprocessorsURL) {
		return "subprocessors_url"
	}
	return ""
}

// readLegalNotice loads the configured legal notice from platform_settings.
// Unreadable JSON is logged and treated as no notice.
func (s *Server) readLegalNotice() (*models.LegalNotice, error) {
	raw, err := s.store.GetPlatformSetting(settingLegalNotice)
	if err != nil {
		return nil, err
	}
	if raw == "" {
		return nil, nil
	}
	var notice models.LegalNotice
	if err := json.Unmarshal([]byte(raw), &notice); err != nil {
		slog.Warn("ignoring unreadable legal_notice platform setting", "error", err)
		return nil, nil
	}
	return &notice, nil
}

// legalNoticeAppliesTo reports whether user is shown notice: accounts created
// before the start (UTC) of its effective date, or with no creation time. An
// account created on or after it signed up under the new text.
func legalNoticeAppliesTo(notice *models.LegalNotice, user *models.User) bool {
	effectiveStart, err := time.Parse("2006-01-02", notice.EffectiveDate)
	if err != nil {
		slog.Warn("ignoring legal_notice with invalid effective_date", "effective_date", notice.EffectiveDate, "error", err)
		return false
	}
	return user.CreatedAt.IsZero() || user.CreatedAt.Before(effectiveStart)
}

// handleGetLegalNotice serves GET /api/v1/me/legal-notice.
func (s *Server) handleGetLegalNotice(w http.ResponseWriter, r *http.Request) {
	user, ok := browserSessionCaller(w, r, "Legal notice requires a signed-in browser session")
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")

	notice, err := s.readLegalNotice()
	if err != nil {
		writeStoreErrorR(w, r, err, http.StatusInternalServerError, "internal_error", "Failed to load legal notice")
		return
	}
	if notice == nil {
		writeJSON(w, http.StatusOK, map[string]any{"notice": nil})
		return
	}

	if !legalNoticeAppliesTo(notice, user) {
		writeJSON(w, http.StatusOK, map[string]any{"notice": nil})
		return
	}

	seen, err := s.store.HasSeenLegalNotice(user.ID, notice.Version)
	if err != nil {
		writeStoreErrorR(w, r, err, http.StatusInternalServerError, "internal_error", "Failed to check legal notice status")
		return
	}
	if seen {
		writeJSON(w, http.StatusOK, map[string]any{"notice": nil})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"notice": userLegalNoticeFrom(*notice)})
}

// handleMarkLegalNoticeSeen serves POST /api/v1/me/legal-notice/seen.
func (s *Server) handleMarkLegalNoticeSeen(w http.ResponseWriter, r *http.Request) {
	user, ok := browserSessionCaller(w, r, "Legal notice requires a signed-in browser session")
	if !ok {
		return
	}

	var input struct {
		Version string `json:"version"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if strings.TrimSpace(input.Version) == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "version is required")
		return
	}

	notice, err := s.readLegalNotice()
	if err != nil {
		writeStoreErrorR(w, r, err, http.StatusInternalServerError, "internal_error", "Failed to load legal notice")
		return
	}
	// A notice this account is not shown can't be recorded as seen either.
	if notice == nil || input.Version != notice.Version || !legalNoticeAppliesTo(notice, user) {
		writeError(w, http.StatusConflict, "notice_superseded", "Legal notice version is no longer current")
		return
	}

	if err := s.store.RecordLegalNoticeSeen(user.ID, notice.Version); err != nil {
		writeStoreErrorR(w, r, err, http.StatusInternalServerError, "internal_error", "Failed to record legal notice acknowledgment")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"notice": nil})
}

// handleAdminGetLegalNotice serves GET /api/v1/admin/legal-notice.
func (s *Server) handleAdminGetLegalNotice(w http.ResponseWriter, r *http.Request) {
	if !requireAdmin(w, r) {
		return
	}
	notice, err := s.readLegalNotice()
	if err != nil {
		writeStoreErrorR(w, r, err, http.StatusInternalServerError, "internal_error", "Failed to load legal notice")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"notice": notice})
}

// handleAdminPutLegalNotice serves PUT /api/v1/admin/legal-notice.
func (s *Server) handleAdminPutLegalNotice(w http.ResponseWriter, r *http.Request) {
	if !requireAdmin(w, r) {
		return
	}

	var input models.LegalNotice
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "Invalid request body")
		return
	}
	// published_at in a request body is always ignored.
	input.PublishedAt = ""

	if badField := validateLegalNotice(&input); badField != "" {
		writeError(w, http.StatusBadRequest, "validation_error", fmt.Sprintf("Invalid %s", badField))
		return
	}

	existing, err := s.readLegalNotice()
	if err != nil {
		writeStoreErrorR(w, r, err, http.StatusInternalServerError, "internal_error", "Failed to load legal notice")
		return
	}
	if existing != nil && existing.Version == input.Version && existing.PublishedAt != "" {
		input.PublishedAt = existing.PublishedAt
	} else {
		input.PublishedAt = s.now().UTC().Format(time.RFC3339)
	}

	raw, err := json.Marshal(input)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if err := s.store.SetPlatformSetting(settingLegalNotice, string(raw)); err != nil {
		writeStoreErrorR(w, r, err, http.StatusInternalServerError, "internal_error", "Failed to save legal notice")
		return
	}
	s.logAuditEvent(models.ActionSettingsChanged, r, settingsChangedMeta([]string{settingLegalNotice}))

	writeJSON(w, http.StatusOK, map[string]any{"notice": input})
}

// handleAdminDeleteLegalNotice serves DELETE /api/v1/admin/legal-notice.
func (s *Server) handleAdminDeleteLegalNotice(w http.ResponseWriter, r *http.Request) {
	if !requireAdmin(w, r) {
		return
	}
	if err := s.store.DeletePlatformSetting(settingLegalNotice); err != nil {
		writeStoreErrorR(w, r, err, http.StatusInternalServerError, "internal_error", "Failed to clear legal notice")
		return
	}
	s.logAuditEvent(models.ActionSettingsChanged, r, settingsChangedMeta([]string{settingLegalNotice}))
	w.WriteHeader(http.StatusNoContent)
}
