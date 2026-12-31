package server

import (
	"context"
	"net/http"
	"strings"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

func isActivateRequest(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	switch r.URL.Path {
	case "/api/v1/activate/claim", "/api/v1/activate/lookup", "/api/v1/activate/approve", "/api/v1/activate/deny":
		return true
	}
	return false
}

// Reject non-web credentials before TokenAuth can give a token-format or scope
// error. The regular authentication, CSRF and verified-email gates still run.
func (s *Server) requireActivateWebSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isActivateRequest(r) {
			probe := r
			if r.Header.Get("Authorization") != "" {
				token, ok := bearerToken(r)
				if !ok || !strings.HasPrefix(token.Reveal(), "padsess_") {
					writeActivationSessionRequired(w)
					return
				}
				probe = r.WithContext(context.WithValue(r.Context(), ctxAuthKind, authKindSessionBearer))
			}
			info, err := s.lookupRequestSession(probe)
			if err != nil {
				if r.Context().Err() != nil {
					return // client gone: quiet
				}
				writeStoreErrorR(w, r, err, http.StatusInternalServerError, "internal_error", "Session validation failed")
				return
			}
			if info == nil || info.Kind != store.SessionKindWeb || info.User.IsApp() {
				writeActivationSessionRequired(w)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
func writeActivationSessionRequired(w http.ResponseWriter) {
	writeError(w, http.StatusUnauthorized, "session_required", "Device activation requires a browser session")
}
func writeActivationNotFound(w http.ResponseWriter) {
	writeError(w, http.StatusNotFound, "code_not_found", "That code is not valid or has expired")
}
func cliAuthMethod(r *http.Request) string {
	if isActivateRequest(r) {
		return "device"
	}
	return "link"
}

func (s *Server) admitActivate(w http.ResponseWriter, r *http.Request) (*models.User, bool) {
	user := currentUser(r)
	info := s.requestSessionInfo(r)
	if user == nil || isAPITokenAuth(r) || info == nil || info.Kind != store.SessionKindWeb || info.User.ID != user.ID || user.IsApp() {
		writeActivationSessionRequired(w)
		return nil, false
	}
	if s.rateLimiters != nil {
		// Charge both even when one is exhausted. Hits and misses share the buckets.
		userOK := s.rateLimiters.ActivateUser.allow(user.ID)
		ipOK := s.rateLimiters.ActivateIP.allow("ip:" + rateLimitAddr(clientIP(r)))
		if !userOK || !ipOK {
			w.Header().Set("Retry-After", "6")
			writeError(w, http.StatusTooManyRequests, "rate_limited", "Too many activation attempts. Please try again shortly.")
			return nil, false
		}
	}
	return user, true
}

func (s *Server) handleActivate(w http.ResponseWriter, r *http.Request) {
	user, ok := s.admitActivate(w, r)
	if !ok {
		return
	}
	blocked := s.emailUnverifiedBlocked(user)
	var body agentClaimBody
	if err := decodeJSON(r, &body); err != nil {
		if blocked {
			writeEmailNotVerified(w)
			return
		}
		writeActivationNotFound(w)
		return
	}

	if body.Code.IsZero() == body.ClaimToken.IsZero() {
		if blocked {
			writeEmailNotVerified(w)
			return
		}
		writeActivationNotFound(w)
		return
	}
	code := store.NormaliseUserCode(body.Code.Reveal())
	if !body.ClaimToken.IsZero() || len(code) == 12 {
		if r.URL.Path != "/api/v1/activate/lookup" {
			if blocked {
				writeEmailNotVerified(w)
				return
			}
			writeActivationNotFound(w)
			return
		}
		hash, byCode, ok := resolveAgentClaimSecret(body)
		if !ok {
			writeActivationNotFound(w)
			return
		}
		if !eligibleAgentClaimer(w, user) {
			return
		}
		s.lookupAgentClaim(w, hash, byCode)
		return
	}
	if blocked {
		writeEmailNotVerified(w)
		return
	}

	if len(code) != 8 || strings.IndexFunc(code, func(c rune) bool { return !strings.ContainsRune(store.CLIAuthUserCodeAlphabet, c) }) >= 0 {
		writeActivationNotFound(w)
		return
	}
	sess, err := s.store.GetPendingCLIAuthSessionByUserCode(code)
	if err != nil {
		writeStoreErrorR(w, r, err, http.StatusInternalServerError, "internal_error", "Failed to look up activation code")
		return
	}
	if sess == nil {
		writeActivationNotFound(w)
		return
	}
	switch r.URL.Path {
	case "/api/v1/activate/approve":
		s.approveCLIAuthSessionCore(w, r, sess)
	case "/api/v1/activate/deny":
		s.denyCLIAuthSessionCore(w, r, sess)
	default:
		writeJSON(w, http.StatusOK, map[string]any{"kind": "cli_login", "requester_ip": sess.RequesterIP, "requester_user_agent": sess.RequesterUserAgent, "created_at": sess.CreatedAt, "expires_at": sess.ExpiresAt})
	}
}
