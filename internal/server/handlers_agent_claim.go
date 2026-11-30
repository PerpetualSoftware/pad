package server

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/secret"
	"github.com/PerpetualSoftware/pad/internal/store"
	"github.com/PerpetualSoftware/pad/internal/watchevents"
)

type agentClaimBody struct {
	Code       secret.Secret `json:"code"`
	ClaimToken secret.Secret `json:"claim_token"`
	Keep       *bool         `json:"keep_agent_access"`
}
type agentClaimLookupResponse struct {
	Kind              string `json:"kind"`
	AgentName         string `json:"agent_name"`
	WorkspaceName     string `json:"workspace_name"`
	ItemCount         int    `json:"item_count"`
	CreatedAt         string `json:"created_at"`
	ExpiresAt         string `json:"expires_at"`
	PausedPlaybooks   int    `json:"paused_playbooks"`
	PausedConventions int    `json:"paused_conventions"`
	CollectionsReset  int    `json:"collections_reset"`
}

func resolveAgentClaimSecret(body agentClaimBody) (hash string, byCode, ok bool) {
	if body.Code.IsZero() == body.ClaimToken.IsZero() {
		return "", false, false
	}
	if !body.ClaimToken.IsZero() {
		token := body.ClaimToken.Reveal()
		if len(token) != 43 || strings.IndexFunc(token, func(c rune) bool {
			return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-')
		}) >= 0 {
			return "", false, false
		}
		return hashHex(token), false, true
	}
	code := store.NormaliseUserCode(body.Code.Reveal())
	if len(code) != 12 || strings.IndexFunc(code, func(c rune) bool { return !strings.ContainsRune(store.CLIAuthUserCodeAlphabet, c) }) >= 0 {
		return "", false, false
	}
	return hashHex(code), true, true
}
func eligibleAgentClaimer(w http.ResponseWriter, user *models.User) bool {
	if user == nil || user.IsUnclaimed() || user.IsApp() {
		writeActivationSessionRequired(w)
		return false
	}
	if user.IsDisabled() {
		writeError(w, http.StatusForbidden, "account_disabled", "This account is disabled")
		return false
	}
	if !user.IsEmailVerified() {
		writeEmailNotVerified(w)
		return false
	}
	return true
}
func (s *Server) lookupAgentClaim(w http.ResponseWriter, hash string, byCode bool) {
	p, err := s.store.LookupAgentClaim(hash, byCode, time.Now())
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if p == nil {
		writeActivationNotFound(w)
		return
	}
	writeJSON(w, http.StatusOK, agentClaimLookupResponse{Kind: "agent_claim", AgentName: p.AgentName, WorkspaceName: p.WorkspaceName, ItemCount: p.ItemCount, CreatedAt: p.CreatedAt, ExpiresAt: p.ExpiresAt, PausedPlaybooks: p.PausedPlaybooks, PausedConventions: p.PausedConventions, CollectionsReset: p.CollectionsReset})
}
func (s *Server) agentClaimTokenExpiry(at time.Time) *time.Time {
	days, max := s.getTokenExpirySettings()
	if max > 0 && (days == 0 || days > max) {
		days = max
	}
	if days == 0 {
		return nil
	}
	expires := at.Add(time.Duration(days) * 24 * time.Hour)
	return &expires
}
func (s *Server) handleActivateClaim(w http.ResponseWriter, r *http.Request) {
	user, ok := s.admitActivate(w, r)
	if !ok {
		return
	}
	var body agentClaimBody
	if err := decodeJSON(r, &body); err != nil {
		writeActivationNotFound(w)
		return
	}
	if !eligibleAgentClaimer(w, user) {
		return
	}
	hash, byCode, ok := resolveAgentClaimSecret(body)
	if !ok {
		writeActivationNotFound(w)
		return
	}
	if s.limitsApply(r) && !s.enforceUserPlanLimit(w, r, user.ID, "workspaces") {
		return
	}
	keep := body.Keep == nil || *body.Keep
	in := store.AgentClaimInput{SecretHash: hash, ByCode: byCode, ClaimerID: user.ID, ClaimerEpoch: user.CredentialEpoch, Keep: keep, EnforceLimits: s.cloudMode}
	if keep {
		in.TokenExpiresAt = s.agentClaimTokenExpiry(time.Now())
	}
	res, err := s.store.ClaimAgentSignup(in)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrAgentClaimNotFound):
			writeActivationNotFound(w)
		case errors.Is(err, store.ErrCredentialsChanged):
			writeActivationSessionRequired(w)
		case errors.Is(err, store.ErrUserDisabled):
			writeError(w, http.StatusForbidden, "account_disabled", "This account is disabled")
		case errors.Is(err, store.ErrAgentClaimIneligible):
			writeError(w, http.StatusForbidden, "forbidden", "This account cannot claim a workspace")
		default:
			if !writeStorePlanLimitError(w, r, err, "Nothing was claimed.") {
				writeInternalError(w, err)
			}
		}
		return
	}
	via := "link"
	if byCode {
		via = "code"
	}
	kept := strconv.FormatBool(keep)
	s.invalidateUserAccess(res.UnclaimedUserID)
	s.invalidateWorkspaceAccess(res.WorkspaceID)
	s.publishWorkspaceAccessChangedFromRequest(r, res.WorkspaceID, watchevents.AccessGained, user.ID)
	s.logAuditEvent(models.ActionAgentSignupClaimed, r, auditMeta(map[string]string{"workspace": res.WorkspaceSlug, "via": via, "kept_agent_access": kept, "paused_playbooks": strconv.Itoa(len(res.PausedPlaybookIDs)), "paused_conventions": strconv.Itoa(len(res.PausedConventionIDs)), "collections_reset": strconv.Itoa(res.CollectionsReset)}))
	if s.metrics != nil && s.metrics.AgentClaimsTotal != nil {
		s.metrics.AgentClaimsTotal.WithLabelValues(via, kept).Inc()
	}
	for _, id := range res.UpdatedItemIDs {
		item, err := s.store.GetItemIncludeDeleted(id)
		if err != nil || item == nil {
			slog.Warn("agent claim: paused item unavailable for event", "item_id", id, "error", err)
			continue
		}
		s.publishItemEventWithCollectionID(r.Context(), sseItemUpdated, res.WorkspaceID, id, item.CollectionID, item.Title, item.CollectionSlug, "system", "", "system", item.Seq)
	}
	writeJSON(w, http.StatusOK, map[string]any{"workspace_path": "/" + user.Username + "/" + res.WorkspaceSlug, "workspace_slug": res.WorkspaceSlug, "kept_agent_access": keep, "paused_playbooks": len(res.PausedPlaybookIDs), "paused_conventions": len(res.PausedConventionIDs), "collections_reset": res.CollectionsReset})
}
func (s *Server) agentClaimBlock(r *http.Request, token, code string, expires time.Time) map[string]any {
	base := s.agentSignupBaseURL(r)
	return map[string]any{"url": base + "/claim/" + token, "code": code, "activate_url": base + "/activate", "expires_at": expires.UTC().Format(time.RFC3339)}
}
func (s *Server) handleAgentSignupClaimLink(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	notFound := func() { writeError(w, http.StatusNotFound, "not_found", "No unclaimed account") }
	if user == nil || !user.IsUnclaimed() {
		notFound()
		return
	}
	if rl := s.rateLimiters; rl != nil && !rl.AgentClaimLink.allow("user:"+user.ID) {
		writeRateLimitResponse(w, rl.AgentClaimLink.config)
		return
	}
	for attempt := 0; attempt < 2; attempt++ {
		token, code, tokenHash, codeHash, err := newAgentClaimSecrets()
		if err != nil {
			writeInternalError(w, err)
			return
		}
		expires, err := s.store.RotateAgentClaimSecrets(user.ID, tokenHash, codeHash, time.Now())
		if errors.Is(err, store.ErrAgentClaimSecretCollision) && attempt == 0 {
			continue
		}
		if errors.Is(err, store.ErrAgentClaimNotFound) {
			notFound()
			return
		}
		if err != nil {
			writeInternalError(w, err)
			return
		}
		s.logAuditEventForUser(models.ActionAgentClaimLinkRotated, r, user.ID, "")
		claim := s.agentClaimBlock(r, token, code, expires)
		writeJSON(w, http.StatusOK, map[string]any{"claim": claim, "directive": "Show your human the claim link " + claim["url"].(string) + ". Claiming it keeps this workspace past " + expires.Format("2006-01-02") + "; unclaimed, it is deleted then."})
		return
	}
}
