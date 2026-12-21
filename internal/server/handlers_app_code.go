package server

import (
	"net/http"
	"regexp"
	"time"

	"github.com/PerpetualSoftware/pad/internal/secret"
)

// AppCodeMaxTTL is the pad-cloud sidecar's sealed native-app sign-in code
// lifetime. Kept here alongside appCodeRedeemSkew so tests can pin that
// store.AppCodeRedemptionRetention stays strictly greater than skew + TTL.
const AppCodeMaxTTL = 60 * time.Second

// appCodeRedeemSkew is the maximum allowed clock skew on either side of now
// for expires_at in POST /api/v1/admin/app-code-redeem.
const appCodeRedeemSkew = 5 * time.Minute

var appCodeIDRegexp = regexp.MustCompile(`^[0-9a-f]{64}$`)

// handleAppCodeRedeem handles POST /api/v1/admin/app-code-redeem.
// Called by the pad-cloud sidecar once per native-app sign-in code redemption
// after verifying the code's expiry and PKCE verifier. Always requires the
// cloud secret (X-Cloud-Secret header or body cloud_secret); an admin session
// does not satisfy it. Never logs code_id, expires_at, or cloud_secret, and
// writes no activity or audit row.
func (s *Server) handleAppCodeRedeem(w http.ResponseWriter, r *http.Request) {
	headerSecret := secret.New(r.Header.Get("X-Cloud-Secret"))
	if !headerSecret.IsZero() {
		if !s.validateCloudSecret(headerSecret, w) {
			return
		}
	}

	var input struct {
		CodeID      string        `json:"code_id"`
		ExpiresAt   string        `json:"expires_at"`
		CloudSecret secret.Secret `json:"cloud_secret"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "Invalid request body")
		return
	}

	if headerSecret.IsZero() {
		if !s.validateCloudSecret(input.CloudSecret, w) {
			return
		}
	}

	if !appCodeIDRegexp.MatchString(input.CodeID) {
		writeError(w, http.StatusBadRequest, "bad_request", "code_id must be 64 lowercase hex characters")
		return
	}

	if input.ExpiresAt == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "expires_at is required")
		return
	}
	expiresAt, err := time.Parse(time.RFC3339, input.ExpiresAt)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "expires_at must be a valid RFC3339 timestamp")
		return
	}
	now := time.Now().UTC()
	if expiresAt.Before(now.Add(-appCodeRedeemSkew)) || expiresAt.After(now.Add(appCodeRedeemSkew)) {
		writeError(w, http.StatusBadRequest, "bad_request", "expires_at is outside the allowed window")
		return
	}

	redeemed, err := s.store.RedeemAppCode(input.CodeID, expiresAt)
	if err != nil {
		writeInternalError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]bool{
		"redeemed": redeemed,
	})
}
