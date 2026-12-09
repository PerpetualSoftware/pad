package server

import (
	"context"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/PerpetualSoftware/pad/internal/email"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/secret"
)

// POST /api/v1/credentials/revoke (TASK-3868): anyone who finds a leaked pad_
// API key can revoke it. The route is mounted outside CORS and every auth
// middleware, and the handler never reads a credential or cookie of the
// caller's: the posted key is the only authority it acts on.
//
// The answer depends only on the request. A live key and a miss get the same
// status, body and headers, and both wait out the same floor, so the route is
// not an oracle for which keys are live. The delete and the kick run below the
// floor; the activity row and the owner's email run after the response.

const (
	// credentialRevokeMaxBody caps the request body.
	credentialRevokeMaxBody = 8 << 10
	// credentialRevokeMaxKeys caps the keys in one request.
	credentialRevokeMaxKeys = 20
	// credentialRevokeDefaultFloor is the least time an answer takes.
	credentialRevokeDefaultFloor = 500 * time.Millisecond
	// credentialRevokeMessage is the one success message.
	credentialRevokeMessage = "Any live key among these has been revoked."
	// credentialRevokeVia marks the activity row of a key revoked this way.
	credentialRevokeVia = "exposure_report"
)

// credentialRevokeKeyPattern is a pad_ API key exactly as minted: lowercase
// hex, no case folding.
var credentialRevokeKeyPattern = regexp.MustCompile(`^pad_[0-9a-f]{64}$`)

// exposureReporter is what the post-response work keeps of the request that
// reported a key. It is written only to the activity row's admin-only
// ip_address and user_agent columns.
type exposureReporter struct {
	ip        string
	userAgent string
}

func (s *Server) handleCredentialRevoke(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	addr := rateLimitAddr(clientIP(r))
	if s.rateLimiters != nil && !s.rateLimiters.CredentialRevokeAddr.allow(addr) {
		h.Set("Content-Type", "application/json")
		writeRateLimitResponse(w, s.rateLimiters.CredentialRevokeAddr.config)
		return
	}

	raw, err := readBodyForDecode(r, credentialRevokeMaxBody)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid request body")
		return
	}
	in, err := strictBodyBytes[struct {
		Keys []secret.Secret `json:"keys"`
	}](raw)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid request body")
		return
	}
	if len(in.Keys) == 0 {
		writeError2(w, http.StatusBadRequest, "validation_error", "keys is required",
			map[string]interface{}{"field": "keys", "code": "required"})
		return
	}
	if len(in.Keys) > credentialRevokeMaxKeys {
		writeError2(w, http.StatusBadRequest, "validation_error", "keys holds at most 20 keys",
			map[string]interface{}{"field": "keys", "code": "range"})
		return
	}
	keys := make([]secret.Secret, 0, len(in.Keys))
	seen := make(map[string]bool, len(in.Keys))
	for i, k := range in.Keys {
		v := strings.TrimSpace(k.Reveal())
		if !credentialRevokeKeyPattern.MatchString(v) {
			writeError2(w, http.StatusBadRequest, "validation_error", "Each key must be a pad_ API key",
				map[string]interface{}{"field": "keys", "code": "format", "index": i})
			return
		}
		if seen[v] {
			continue
		}
		seen[v] = true
		keys = append(keys, secret.New(v))
	}

	if s.rateLimiters != nil && !s.rateLimiters.CredentialRevokeKeys.allowN(addr, len(keys)) {
		h.Set("Content-Type", "application/json")
		writeRateLimitResponse(w, s.rateLimiters.CredentialRevokeKeys.config)
		return
	}

	t0 := time.Now()
	reporter := exposureReporter{ip: clientIP(r), userAgent: requestUserAgent(r)}
	revokeErr := s.revokeExposedAPIKeys(keys, reporter)
	s.waitCredentialRevokeFloor(r.Context(), t0)
	if revokeErr != nil {
		writeInternalError(w, revokeErr)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"received": len(keys),
		"message":  credentialRevokeMessage,
	})
}

// waitCredentialRevokeFloor returns once the floor has passed since t0, or
// when ctx ends.
func (s *Server) waitCredentialRevokeFloor(ctx context.Context, t0 time.Time) {
	floor := s.credentialRevokeFloor
	if floor <= 0 {
		floor = credentialRevokeDefaultFloor
	}
	wait := floor - time.Since(t0)
	if wait <= 0 {
		return
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
}

// revokeExposedAPIKeys revokes every key that authenticates today and kicks
// its holder's connections at once: by user, or by workspace for a token
// with no user. The activity row and the owner's email follow
// asynchronously. Keys that authenticate as nothing are no-ops. Every key is
// tried even after a store error; the first error is returned. Callers other
// than the public handler (a signed partner report) may share it.
func (s *Server) revokeExposedAPIKeys(keys []secret.Secret, reporter exposureReporter) error {
	var firstErr error
	var revoked []*models.APIToken
	for _, k := range keys {
		tok, err := s.store.RevokeAPITokenByPlaintext(k.Reveal())
		if err != nil {
			slog.Error("credential revoke: revoke failed", "error", err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if tok == nil {
			continue
		}
		if tok.UserID != "" {
			s.invalidateUserAccess(tok.UserID)
		} else {
			s.invalidateWorkspaceAccess(tok.WorkspaceID)
		}
		revoked = append(revoked, tok)
	}
	if len(revoked) > 0 {
		at := time.Now()
		// Read on the request goroutine, as sendProviderLinkedNotice does.
		sender := s.email
		s.goAsync(func() {
			for _, tok := range revoked {
				s.recordExposedKeyRevoked(sender, tok, reporter, at)
			}
		})
	}
	return firstErr
}

// recordExposedKeyRevoked writes the activity row for one revoked key and
// emails its owner. The reporter lands only in the row's ip_address and
// user_agent columns, which only the instance-admin audit reads select.
func (s *Server) recordExposedKeyRevoked(sender *email.Sender, tok *models.APIToken, reporter exposureReporter, at time.Time) {
	meta := auditMeta(map[string]string{
		"token_id": tok.ID,
		"name":     tok.Name,
		"prefix":   tok.Prefix,
		"via":      credentialRevokeVia,
	})
	a := models.Activity{
		Action:    models.ActionTokenRevoked,
		Actor:     "system",
		Source:    "system",
		Metadata:  meta,
		UserID:    tok.UserID,
		IPAddress: reporter.ip,
		UserAgent: reporter.userAgent,
	}
	if tok.UserID == "" {
		a.WorkspaceID = tok.WorkspaceID
	}
	if _, err := s.store.CreateActivity(a); err != nil {
		slog.Error("credential revoke: activity row failed", "error", err, "token_id", tok.ID)
	}

	if tok.UserID == "" {
		slog.Info("credential revoke: token has no user; no notice sent", "token_id", tok.ID, "workspace_id", tok.WorkspaceID)
		return
	}
	if sender == nil {
		slog.Info("credential revoke: no email configured for the notice", "token_id", tok.ID, "user_id", tok.UserID)
		return
	}
	owner, err := s.store.GetUser(tok.UserID)
	if err != nil {
		slog.Error("credential revoke: owner lookup failed", "error", err, "token_id", tok.ID, "user_id", tok.UserID)
		return
	}
	if owner == nil || owner.IsApp() || owner.Email == "" || models.IsReservedPrincipalEmail(owner.Email) {
		slog.Info("credential revoke: owner has no address for the notice", "token_id", tok.ID, "user_id", tok.UserID)
		return
	}
	if err := sender.SendAPIKeyRevoked(context.Background(), owner.Email, owner.Name, tok.Name, tok.Prefix, at); err != nil {
		slog.Error("credential revoke: notice failed", "error", err, "token_id", tok.ID, "user_id", tok.UserID)
	}
}
