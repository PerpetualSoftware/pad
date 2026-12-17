package server

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/PerpetualSoftware/pad/internal/secret"
)

const (
	githubScanPath    = "/api/v1/credentials/revoke/github"
	githubScanVia     = "github_secret_scanning"
	githubScanMaxBody = 1 << 20
)

func (s *Server) handleGitHubSecretScanning(w http.ResponseWriter, r *http.Request) {
	if !s.cloudMode {
		writeError(w, http.StatusNotFound, "not_found", "Not found")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if s.rateLimiters != nil && !s.rateLimiters.GitHubScanAddr.allow(rateLimitAddr(clientIP(r))) {
		// A refused batch may be genuine and may never be sent again.
		slog.Warn("GitHub secret scanning", "rate_limited", 1)
		writeRateLimitResponse(w, s.rateLimiters.GitHubScanAddr.config)
		return
	}
	raw, err := readBodyForDecode(r, githubScanMaxBody)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid request body")
		return
	}
	if err := s.verifyGitHubScan(r, raw); err != nil {
		if err == errGitHubScanKeysUnavailable {
			w.Header().Set("Retry-After", "120")
			writeError(w, http.StatusServiceUnavailable, "signature_keys_unavailable", "Signature keys unavailable")
			return
		}
		writeError(w, http.StatusUnauthorized, "invalid_signature", "Signature verification failed")
		return
	}

	var alerts []struct {
		Token             secret.Secret `json:"token"`
		Type, URL, Source string
	}
	if json.Unmarshal(raw, &alerts) != nil || alerts == nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid request body")
		return
	}
	seen := make(map[string]bool)
	var keys []exposedKey
	for _, alert := range alerts {
		token := alert.Token.Reveal()
		if seen[token] || !credentialRevokeKeyPattern.MatchString(token) {
			continue
		}
		seen[token] = true
		keys = append(keys, exposedKey{token: alert.Token, foundURL: alert.URL})
	}
	revoked, err := s.revokeExposedAPIKeys(keys, newExposureReporter(r, githubScanVia))
	slog.Info("GitHub secret scanning", "received", len(alerts), "matched", len(keys),
		"revoked", revoked, "ignored", len(alerts)-len(keys))
	if err != nil {
		// 500: Some keys may already be deleted. The partner protocol reserves 503 for signing key outages.
		writeError(w, http.StatusInternalServerError, "internal_error", "Internal server error")
		return
	}
	writeJSON(w, http.StatusOK, struct{}{})
}
