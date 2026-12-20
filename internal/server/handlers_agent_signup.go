package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/PerpetualSoftware/pad/internal/collections"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

// Agent signup (TASK-4930): POST /api/v1/agent-signup lets an agent create an
// unclaimed account for itself, with one workspace and one token pinned to
// it, and returns a claim link its human uses to keep the workspace. In
// Cloud it is on unless the agent_signup_enabled platform setting is
// "false"; on a self-hosted server it needs PAD_AGENT_SIGNUP=on and the
// setting "true". Either way it is off while agent_signup_terms_url is
// empty, so a signup is never asked to accept terms it has no link to.
// Off, both methods answer the router's own 404.

// Platform settings an admin manages for agent signup.
const (
	settingAgentSignupEnabled      = "agent_signup_enabled"       // "true" switches it on; "false" switches Cloud off
	settingAgentSignupHourlyCap    = "agent_signup_hourly_cap"    // signups an hour, every network together
	settingAgentSignupLifetimeDays = "agent_signup_lifetime_days" // days an unclaimed account lives; default 30, at most 365
	settingAgentSignupTermsURL     = "agent_signup_terms_url"     // returned as terms_url; required for signup to be on
)

const (
	agentSignupDefaultHourlyCap    = 100
	agentSignupDefaultLifetimeDays = 30
	// agentSignupMaxLifetimeDays caps the lifetime setting: refused above
	// it on write, and clamped to it on read.
	agentSignupMaxLifetimeDays = 365
	// agentSignupNetDailyCap is how many live signups one /24 (IPv4) or /48
	// (IPv6) may hold from the last 24 hours.
	agentSignupNetDailyCap  = 10
	agentSignupUserAgentMax = 200
	agentSignupNameMax      = 60
	agentSignupWorkspaceMax = 80
	agentSignupTemplate     = "startup"
	agentClaimCodeLen       = 12
)

// agentSignupLocked names what an unclaimed account cannot do, for the
// discovery and signup answers. The gate (unclaimedAllowedRoutes) is the
// authority; this is its description.
var agentSignupLocked = []string{
	"members", "invitations", "grants", "share_links", "api_tokens", "webhooks", "apps",
	"imports", "chat", "calendar_feeds", "push_devices", "new_workspaces", "workspace_rename", "account_changes",
}

// SetAgentSignupAllowed records the self-hosted operator's opt-in
// (PAD_AGENT_SIGNUP=on). Cloud needs no opt-in; it is on there by default.
func (s *Server) SetAgentSignupAllowed(on bool) { s.agentSignupAllowed = on }

// agentSignupEnabled reports whether the endpoint exists right now. Cloud
// is on unless the setting is "false"; a self-hosted server needs the
// operator's opt-in and the setting "true". Both need a terms URL. A store
// error reads as off.
func (s *Server) agentSignupEnabled() bool {
	if !s.cloudMode && !s.agentSignupAllowed {
		return false
	}
	v, err := s.store.GetPlatformSetting(settingAgentSignupEnabled)
	if err != nil {
		return false
	}
	on := v == "true"
	if s.cloudMode {
		on = v != "false"
	}
	return on && s.agentSignupTermsURL() != ""
}

// agentSignupLifetimeDays is the lifetime setting, at most
// agentSignupMaxLifetimeDays whatever the stored value.
func (s *Server) agentSignupLifetimeDays() int {
	return min(s.agentSignupIntSetting(settingAgentSignupLifetimeDays, agentSignupDefaultLifetimeDays), agentSignupMaxLifetimeDays)
}

func (s *Server) agentSignupIntSetting(key string, def int) int {
	v, err := s.store.GetPlatformSetting(key)
	if err != nil || v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return def
	}
	return n
}

// agentSignupBaseURL is where the links in the answer point: the configured
// public URL, else the request's own origin.
func (s *Server) agentSignupBaseURL(r *http.Request) string {
	return s.publicBaseURL(r)
}

// agentSignupLimits is the resolved unclaimed tier, feature by feature.
func (s *Server) agentSignupLimits() map[string]int {
	d := store.DefaultUnclaimedLimits
	out := map[string]int{
		"workspaces": d.Workspaces, "items_per_workspace": d.ItemsPerWorkspace,
		"members_per_workspace": d.MembersPerWorkspace, "api_tokens": d.APITokens,
		"storage_bytes": d.StorageBytes, "webhooks": d.Webhooks,
	}
	for feature := range out {
		if v, err := s.store.GetPlatformSetting("plan_limits_" + store.UnclaimedPlan + "_" + feature); err == nil && v != "" {
			if n, err := strconv.Atoi(v); err == nil {
				out[feature] = n
			}
		}
	}
	return out
}

func visibleTemplateNames() []string {
	var names []string
	for _, t := range collections.ListTemplates() {
		names = append(names, t.Name)
	}
	return names
}

// agentSignupTermsURL is the configured terms URL; a store error reads as
// none, which keeps signup off.
func (s *Server) agentSignupTermsURL() string {
	v, err := s.store.GetPlatformSetting(settingAgentSignupTermsURL)
	if err != nil {
		return ""
	}
	return v
}

// handleAgentSignupInfo is GET /api/v1/agent-signup: what a signup gets.
func (s *Server) handleAgentSignupInfo(w http.ResponseWriter, r *http.Request) {
	if !s.agentSignupEnabled() {
		http.NotFound(w, r)
		return
	}
	out := map[string]any{
		"enabled":         true,
		"templates":       visibleTemplateNames(),
		"limits":          s.agentSignupLimits(),
		"expires_in_days": s.agentSignupLifetimeDays(),
		"locked":          agentSignupLocked,
	}
	if u := s.agentSignupTermsURL(); u != "" {
		out["terms_url"] = u
	}
	writeJSON(w, http.StatusOK, out)
}

// agentPurgeWindowPhrase names how long after an unclaimed account's
// deletion its workspace's data is purged: the soft-deleted workspace is
// hard-purged once the workspace purge retention has passed. Days when the
// retention is a whole number of days, otherwise whole hours (rounded down),
// so the phrase never states more time than the retention allows.
func (s *Server) agentPurgeWindowPhrase() string {
	ret := s.effectivePurgeRetention()
	if ret >= 24*time.Hour && ret%(24*time.Hour) == 0 {
		return agentPurgeUnits(int(ret/(24*time.Hour)), "day")
	}
	if ret < time.Hour {
		return "less than an hour"
	}
	return agentPurgeUnits(int(ret/time.Hour), "hour")
}

func agentPurgeUnits(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return strconv.Itoa(n) + " " + unit + "s"
}

// agentClaimDirective is the directive returned with a claim link, at
// signup and on rotation.
func (s *Server) agentClaimDirective(claimURL string, until time.Time) string {
	return "Show your human the claim link " + claimURL + ". Claiming it keeps this workspace past " +
		until.Format("2006-01-02") + "; unclaimed, the account and this workspace are deleted then, and the workspace's data is purged " +
		s.agentPurgeWindowPhrase() + " later."
}

// signupNet is the network a signup is counted and stored under: the /24 of
// an IPv4 address, the /48 of an IPv6 one. Never the address itself.
func signupNet(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return "unknown"
	}
	addr = addr.Unmap().WithZone("")
	bits := 48
	if addr.Is4() {
		bits = 24
	}
	p, err := addr.Prefix(bits)
	if err != nil {
		return "unknown"
	}
	return p.String()
}

// cleanSignupText trims s, drops control characters (NUL among them, so the
// column's trigger never turns a header into a 500), and caps it at max runes.
func cleanSignupText(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if utf8.RuneCountInString(s) > max {
		s = string([]rune(s)[:max])
	}
	return s
}

func hashHex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// newAgentClaimSecrets mints the claim token (32 random bytes, base64url)
// and the claim code (12 characters from the device-code alphabet, shown
// XXXX-XXXX-XXXX), and the hashes stored for them. The code is hashed in
// its normalised form, the form a person types it back in.
func newAgentClaimSecrets() (token, code, tokenHash, codeHash string, err error) {
	raw := make([]byte, 32)
	if _, err = rand.Read(raw); err != nil {
		return
	}
	token = base64.RawURLEncoding.EncodeToString(raw)
	var b strings.Builder
	for i := 0; i < agentClaimCodeLen; i++ {
		n, rerr := rand.Int(rand.Reader, big.NewInt(int64(len(store.CLIAuthUserCodeAlphabet))))
		if rerr != nil {
			err = rerr
			return
		}
		b.WriteByte(store.CLIAuthUserCodeAlphabet[n.Int64()])
	}
	plain := b.String()
	code = plain[:4] + "-" + plain[4:8] + "-" + plain[8:]
	return token, code, hashHex(token), hashHex(store.NormaliseUserCode(plain)), nil
}

type agentSignupRequest struct {
	AgentName     string `json:"agent_name"`
	Template      string `json:"template"`
	WorkspaceName string `json:"workspace_name"`
	AcceptTerms   bool   `json:"accept_terms"`
}

// handleAgentSignup is POST /api/v1/agent-signup.
func (s *Server) handleAgentSignup(w http.ResponseWriter, r *http.Request) {
	if s.refuseCrossSiteSignIn(w, r) {
		return
	}
	if !s.agentSignupEnabled() {
		s.recordAgentSignupRefusal(store.AgentRefusalDisabled)
		http.NotFound(w, r)
		return
	}

	// Throttles, keyed on the trusted-proxy client address (clientIP),
	// never a raw forwarded header.
	ip := clientIP(r)
	if rl := s.rateLimiters; rl != nil && rl.AgentSignup != nil && !rl.AgentSignup.allow(rateLimitAddr(ip)) {
		s.recordAgentSignupRefusal(store.AgentRefusalRateLimited)
		writeRateLimitResponse(w, rl.AgentSignup.config)
		return
	}
	net := signupNet(ip)
	// An early, unlocked check refuses a capped caller before its body is
	// read; the authoritative check is repeated under agentSignupMu below.
	if s.agentSignupCapRefused(w, net, time.Now().UTC()) {
		return
	}

	var in agentSignupRequest
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "Invalid request body")
		return
	}
	name := cleanSignupText(in.AgentName, agentSignupNameMax+1)
	if name == "" || utf8.RuneCountInString(name) > agentSignupNameMax {
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("agent_name is required, at most %d characters", agentSignupNameMax))
		return
	}
	template := strings.TrimSpace(in.Template)
	if template == "" {
		template = agentSignupTemplate
	}
	visible := false
	for _, t := range visibleTemplateNames() {
		if t == template {
			visible = true
		}
	}
	if !visible {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid template: must be one of "+strings.Join(visibleTemplateNames(), ", "))
		return
	}
	wsName := cleanSignupText(in.WorkspaceName, agentSignupWorkspaceMax+1)
	if utf8.RuneCountInString(wsName) > agentSignupWorkspaceMax {
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("workspace_name is at most %d characters", agentSignupWorkspaceMax))
		return
	}
	if wsName == "" {
		wsName = name + " workspace"
	}
	if !in.AcceptTerms {
		s.recordAgentSignupRefusal(store.AgentRefusalTermsNotAccepted)
		writeError(w, http.StatusBadRequest, "terms_not_accepted", "accept_terms must be true: the agent accepts the terms for the unclaimed trial")
		return
	}

	user, ws, tok, claimToken, claimCode, until, ok := s.provisionAgentSignup(w, r, net, name, template, wsName)
	if !ok {
		return
	}

	s.recordSignup(r, "agent")
	s.recordAnalytics(store.AdminMetricAgentSignup, "")
	s.logAuditEventForUser(models.ActionRegister, r, user.ID, auditMeta(map[string]string{"method": "agent"}))

	base := s.agentSignupBaseURL(r)
	expires := until.Format(time.RFC3339)
	claimURL := base + "/claim/" + claimToken
	out := map[string]any{
		"token":            tok.Token,
		"token_expires_at": expires,
		"user":             map[string]any{"username": user.Username, "unclaimed": true},
		"workspace":        map[string]any{"slug": ws.Slug, "url": base + "/" + user.Username + "/" + ws.Slug},
		"claim":            s.agentClaimBlock(r, claimToken, claimCode, until),
		"limits":           s.agentSignupLimits(),
		"locked":           agentSignupLocked,
		"mcp":              map[string]any{"url": base + "/mcp", "header": "Authorization: Bearer " + tok.Token},
		"directive":        s.agentClaimDirective(claimURL, until),
	}
	if u := s.agentSignupTermsURL(); u != "" {
		out["terms_url"] = u
	}
	writeJSON(w, http.StatusCreated, out)
}

// agentSignupCapRefused writes the refusal and reports true when net holds
// its daily share of live signups or the hour's signups reached the cap.
func (s *Server) agentSignupCapRefused(w http.ResponseWriter, net string, now time.Time) bool {
	if n, err := s.store.CountAgentSignupsFromNetSince(net, now.Add(-24*time.Hour)); err != nil {
		writeInternalError(w, err)
		return true
	} else if n >= agentSignupNetDailyCap {
		s.recordAgentSignupRefusal(store.AgentRefusalNetworkCap)
		writeError(w, http.StatusTooManyRequests, "agent_signup_throttled", "Too many agent signups from this network today. Try again tomorrow.")
		return true
	}
	hourlyCap := s.agentSignupIntSetting(settingAgentSignupHourlyCap, agentSignupDefaultHourlyCap)
	if n, err := s.store.CountAgentSignupsSince(now.Add(-time.Hour)); err != nil {
		writeInternalError(w, err)
		return true
	} else if n >= hourlyCap {
		s.recordAgentSignupRefusal(store.AgentRefusalHourlyCap)
		w.Header().Set("Retry-After", "3600")
		writeError(w, http.StatusServiceUnavailable, "agent_signup_paused", "Agent signup is paused for the next hour. Try again later.")
		return true
	}
	return false
}

// provisionAgentSignup re-checks the caps and creates the account, its
// workspace, token and signup row, all under agentSignupMu so the row the
// caps count is written before the next caller counts. On failure it has
// written the response and rolled back, and ok is false. The lock is
// released on every return.
func (s *Server) provisionAgentSignup(w http.ResponseWriter, r *http.Request, net, name, template, wsName string) (user *models.User, ws *models.Workspace, tok *models.APITokenWithSecret, claimToken, claimCode string, until time.Time, ok bool) {
	s.agentSignupMu.Lock()
	defer s.agentSignupMu.Unlock()

	now := time.Now().UTC()
	if s.agentSignupCapRefused(w, net, now) {
		return
	}

	lifetime := s.agentSignupLifetimeDays()
	until = now.Add(time.Duration(lifetime) * 24 * time.Hour).Truncate(time.Second)

	var err error
	user, err = s.store.CreateUnclaimedUser(name, until)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	// Every later failure removes the account and what it owns.
	rollback := func(step string, cause error) {
		slog.Error("agent signup failed; removing the account", "step", step, "user_id", user.ID, "error", cause)
		if derr := s.store.DeleteAccountAtomic(user.ID); derr != nil {
			slog.Error("agent signup: rollback failed", "user_id", user.ID, "error", derr)
		}
		// Nothing should hold a connection to an account minted moments
		// ago, but if anything does it re-checks now.
		s.invalidateUserAccess(user.ID)
		writeInternalError(w, cause)
	}

	ws, err = s.store.CreateWorkspace(models.WorkspaceCreate{Name: wsName, OwnerID: user.ID, Template: template, Source: "cli"},
		store.WithPlanLimit())
	if err != nil {
		rollback("workspace", err)
		return
	}
	if err := s.store.SeedCollectionsFromTemplate(ws.ID, template, store.WithPlanLimit()); err != nil {
		rollback("seed", err)
		return
	}
	if err := s.addOwnerOrCompensate("agent signup", ws.ID, ws.Slug, user.ID); err != nil {
		rollback("owner", err)
		return
	}
	s.finishWorkspaceMint(r, ws.ID)

	tok, err = s.store.CreateAPIToken(user.ID, models.APITokenCreate{Name: "Agent signup", Scopes: `["*"]`, WorkspaceID: ws.ID},
		0, 0, store.WithTokenExpiresAt(until), store.WithPlanLimit())
	if err != nil {
		rollback("token", err)
		return
	}

	claimToken, claimCode, tokenHash, codeHash, err := newAgentClaimSecrets()
	if err != nil {
		rollback("secrets", err)
		return
	}
	if err := s.store.InsertAgentSignup(store.AgentSignup{
		UserID: user.ID, WorkspaceID: ws.ID, AgentName: name, Template: template,
		ClaimTokenHash: tokenHash, ClaimCodeHash: codeHash, SignupNet: net,
		UserAgent: cleanSignupText(requestUserAgent(r), agentSignupUserAgentMax),
		CreatedAt: now, ExpiresAt: until,
	}); err != nil {
		rollback("signup row", err)
		return
	}

	ok = true
	return
}

// validHTTPURL reports whether s parses as an http or https URL with a host.
func validHTTPURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

// validateAgentSignupSetting checks an admin's value for an agent signup
// setting; any other key passes. Enabled is "true" or "false", the cap is a
// positive integer, the lifetime a positive integer up to
// agentSignupMaxLifetimeDays, and the terms URL is empty or an http(s) URL.
// validateAgentSignupTerms checks the pair across keys.
func validateAgentSignupSetting(key, value string) error {
	switch key {
	case settingAgentSignupEnabled:
		if value != "true" && value != "false" {
			return errors.New(key + " must be true or false")
		}
	case settingAgentSignupHourlyCap:
		if n, err := strconv.Atoi(value); err != nil || n <= 0 {
			return errors.New(key + " must be a positive whole number")
		}
	case settingAgentSignupLifetimeDays:
		if n, err := strconv.Atoi(value); err != nil || n <= 0 || n > agentSignupMaxLifetimeDays {
			return fmt.Errorf("%s must be a whole number from 1 to %d", key, agentSignupMaxLifetimeDays)
		}
	case settingAgentSignupTermsURL:
		if value == "" {
			return nil
		}
		if !validHTTPURL(value) {
			return errors.New(key + " must be an http or https URL")
		}
	}
	return nil
}

// validateAgentSignupTerms refuses an update that would leave
// agent_signup_enabled "true" with agent_signup_terms_url empty: switching
// signup on without a terms URL, or clearing the URL while it is on. The
// values in input win over the stored ones. A Cloud server with the enabled
// setting unset is not "true" here; it stays off at runtime until a URL is
// set (agentSignupEnabled).
func (s *Server) validateAgentSignupTerms(input map[string]string) error {
	enabled, setsEnabled := input[settingAgentSignupEnabled]
	terms, setsTerms := input[settingAgentSignupTermsURL]
	if !setsEnabled && !setsTerms {
		return nil
	}
	if !setsEnabled {
		v, err := s.store.GetPlatformSetting(settingAgentSignupEnabled)
		if err != nil {
			return err
		}
		enabled = v
	}
	if !setsTerms {
		v, err := s.store.GetPlatformSetting(settingAgentSignupTermsURL)
		if err != nil {
			return err
		}
		terms = v
	}
	if enabled == "true" && terms == "" {
		return errAgentSignupNeedsTerms
	}
	return nil
}

var errAgentSignupNeedsTerms = errors.New(settingAgentSignupEnabled + " cannot be true while " + settingAgentSignupTermsURL +
	" is empty: set " + settingAgentSignupTermsURL + " to the terms agents accept")
