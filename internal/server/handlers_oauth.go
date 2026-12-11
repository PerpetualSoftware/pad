package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ory/fosite"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/oauth"
	"github.com/PerpetualSoftware/pad/internal/oauth/redirecturi"
	"github.com/PerpetualSoftware/pad/internal/secret"
	"github.com/PerpetualSoftware/pad/internal/store"
	"github.com/PerpetualSoftware/pad/internal/textguard"
)

// OAuth 2.1 authorization-server HTTP handlers (PLAN-943 TASK-951).
// Sub-PR C built the /register, /authorize, /authorize/decide and
// /token endpoints + the populated discovery doc. Sub-PR D
// (TASK-1026) adds /revoke and /introspect on top, completing the
// RFC 7009 + RFC 7662 surface; sub-PR E wires MCPBearerAuth to
// OAuth introspection internally.
//
// Mounting:
//
// All routes are mounted top-level (alongside /mcp, /.well-known/*),
// outside the /api/v1 auth-required group, gated by cloud-mode + a
// non-nil oauthServer. CSRF middleware runs only on /api/* paths
// (middleware_csrf.go:36-39) so /oauth/* is naturally exempt; the
// consent-decision endpoint adds its own form-token check using the
// existing __Host-pad_csrf cookie because consent is the one POST
// here that rides a session cookie.
//
// Endpoints:
//
//   - POST /oauth/register — Dynamic Client Registration (RFC 7591).
//     Hand-written, no fosite. Public clients only.
//   - GET /oauth/authorize — start auth-code flow. Renders the
//     inline-HTML consent stub if the user is logged in;
//     otherwise 302 → /login?redirect=…
//   - POST /oauth/authorize/decide — process the consent decision.
//     Validates the form-bound CSRF token, runs fosite, redirects
//     to the client.
//   - POST /oauth/token — code exchange (PKCE + RFC 8707 verified
//     by fosite). Also handles refresh_token grant.
//   - POST /oauth/revoke — RFC 7009 token revocation. Authenticates
//     the public client by client_id, then walks the refresh-token
//     family (or single access token) to mark every chain member
//     inactive. Sub-PR D.
//   - POST /oauth/introspect — RFC 7662 token introspection.
//     Authenticates via Bearer header (an access token issued to
//     the same authorization server) — public clients only, so
//     Basic-auth is rejected by fosite as a side effect of our
//     token_endpoint_auth_methods=none policy. Sub-PR D.
//
// All six go via Server.oauthServer (set by SetOAuthServer at
// startup). When that's nil they answer 404 — see oauthAvailable.

// SetOAuthServer wires the OAuth 2.1 authorization server (built
// in cmd/pad/main.go via internal/oauth.NewServer) into the route
// table. Called once at startup, before the first request hits the
// router. nil disables the OAuth surface entirely.
//
// Like SetMCPTransport, this MUST be called before setupRouter
// runs (which it does on first request). Calling it later is a
// no-op because chi routes are immutable post-mount.
//
// Side effect (TASK-961): triggers wireOAuthMetricsObserver, which
// attaches the OAuth-specific Prometheus collectors when metrics
// are also wired. Order-independent — safe to call before or after
// SetMetrics; wireOAuthMetricsObserver no-ops until both are present.
func (s *Server) SetOAuthServer(srv *oauth.Server) {
	s.oauthServer = srv
	s.wireOAuthMetricsObserver()
}

// SetClaimSecret wires the HMAC key used to derive + verify stateless
// 6-digit claim codes for the POST /api/v1/oauth/claim endpoint
// (PLAN-1519 / TASK-1521 / IDEA-1517 §4). MUST be called before
// setupRouter so the route is mounted; production wires the deployment's
// 32-byte encryption key from cmd/pad/main.go right after SetOAuthServer.
//
// secret must be at least 16 bytes of cryptographically-strong
// material. Shorter values are accepted by the setter (so tests can
// pass deterministic fixtures) but the handler short-circuits to a
// 412 "claim_disabled" envelope on every request — the same envelope
// it returns when the secret is nil — so a misconfigured deployment
// surfaces the issue rather than silently accepting forgeable codes.
//
// Passing nil clears any previously-set secret, disabling the
// endpoint. Useful in tests that exercise the disabled-deployment
// branch without spinning up a fresh server.
func (s *Server) SetClaimSecret(secret []byte) {
	if secret == nil {
		s.claimSecret = nil
		return
	}
	// Defensive copy — caller mutating the slice after the call must
	// not retroactively change every future claim derivation.
	cp := make([]byte, len(secret))
	copy(cp, secret)
	s.claimSecret = cp
}

// SetShareAssetSecret wires the key for protected share-link image
// signatures (see Server.shareAssetSecret). Copied like SetClaimSecret;
// nil clears it.
func (s *Server) SetShareAssetSecret(secret []byte) {
	if secret == nil {
		s.shareAssetSecret = nil
		return
	}
	cp := make([]byte, len(secret))
	copy(cp, secret)
	s.shareAssetSecret = cp
}

// recordOAuthFlow bumps the pad_oauth_flows_total counter with the
// supplied stage label. No-op when metrics aren't wired (selfhost /
// tests). Stage vocabulary documented at MCP-961's metric registration
// site (internal/metrics/metrics.go).
func (s *Server) recordOAuthFlow(stage string) {
	if s.metrics == nil {
		return
	}
	s.metrics.OAuthFlowsTotal.WithLabelValues(stage).Inc()
}

// observeOAuthFlowDuration records the elapsed time since `start` for
// the given stage. Designed to be `defer`'d at the top of each OAuth
// flow handler so every exit path — happy or error — gets observed.
// No-op when metrics aren't wired.
func (s *Server) observeOAuthFlowDuration(stage string, start time.Time) {
	if s.metrics == nil {
		return
	}
	s.metrics.OAuthFlowDuration.WithLabelValues(stage).Observe(time.Since(start).Seconds())
}

// registerOAuthRoutes mounts the OAuth endpoints on r. Called from
// setupRouter at the same level as the MCP routes, inside a group gated
// by requireOAuthAvailable. They mount on every install and are gated
// per request (PLAN-2310 DR-5), because the router is built once and the
// MCP setting changes while the process runs; each handler also checks
// oauthAvailable, so none can run over a nil server whatever wraps it.
//
// The discovery document at /.well-known/oauth-authorization-server
// continues to be served by registerMCPRoutes — it lives there
// because it was the 501 stub from TASK-950, and replacing it in
// place keeps the URL stable for clients that already discovered
// the chain. The OAuth-server routes added here are the flow
// endpoints; metadata + protected-resource doc are mounted earlier.
func (s *Server) registerOAuthRoutes(r interface {
	Get(pattern string, h http.HandlerFunc)
	Post(pattern string, h http.HandlerFunc)
}) {
	// Every POST here takes ValidateFormBody (BUG-2811): the form-encoded
	// body is the half of r.Form ValidateQuery cannot see. register is JSON
	// and passes the content-type gate untouched; it is wrapped so the rule
	// is "every POST in this group", not a list to keep in step.
	r.Post("/oauth/register", ValidateFormBody(s.handleOAuthRegister))
	r.Get("/oauth/authorize", s.handleOAuthAuthorize)
	r.Post("/oauth/authorize/decide", ValidateFormBody(s.handleOAuthAuthorizeDecide))
	// token, revoke and introspect also cap the body (BUG-4644), outside
	// ValidateFormBody so its read stops at the cap too.
	r.Post("/oauth/token", capOAuthFormBody(ValidateFormBody(s.handleOAuthToken)))
	r.Post("/oauth/revoke", capOAuthFormBody(ValidateFormBody(s.handleOAuthRevoke)))
	r.Post("/oauth/introspect", capOAuthFormBody(ValidateFormBody(s.handleOAuthIntrospect)))
}

// oauthFormBodyCap bounds the body of /oauth/token, /oauth/revoke and
// /oauth/introspect (BUG-4644). Without it they read up to net/http's 10 MiB
// form default and hand all of it to fosite. Their requests are tiny: a
// code, a code_verifier of at most 128 characters, a redirect_uri, a refresh
// or access token, a client id and secret, a resource. 64 KiB is many times
// the largest legitimate request.
const oauthFormBodyCap = 64 << 10

// capOAuthFormBody installs http.MaxBytesReader at oauthFormBodyCap. A body
// over it fails the handler's own form parse, which refuses it with 400
// before fosite is called.
func capOAuthFormBody(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil && r.Body != http.NoBody {
			r.Body = http.MaxBytesReader(w, r.Body, oauthFormBodyCap)
		}
		next(w, r)
	}
}

// parseOAuthForm parses a token or introspection request as fosite does
// (ParseMultipartForm with a 1 MiB memory bound) and returns any failure.
// ParseForm runs first on its own because ParseMultipartForm drops a
// ParseForm error when the body is not multipart: an urlencoded body over
// oauthFormBodyCap would otherwise parse as an empty form and reach fosite.
func parseOAuthForm(r *http.Request) error {
	if err := r.ParseForm(); err != nil {
		return err
	}
	if err := r.ParseMultipartForm(1 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		return err
	}
	return nil
}

// hasClientAssertion reports whether a parsed request carries a non-empty
// client_assertion or client_assertion_type in any form source fosite reads
// (PostForm, multipart values included once parsed, or Form). Pad never
// accepts JWT client authentication: clients are public PKCE clients or
// install clients with a secret. fosite parses a client_assertion as a JWT
// before it looks the client up, so the token, revoke and introspect
// handlers refuse one before calling fosite, and no attacker-supplied JWT
// reaches the parser.
func hasClientAssertion(r *http.Request) bool {
	for _, form := range []url.Values{r.PostForm, r.Form} {
		for _, key := range []string{"client_assertion", "client_assertion_type"} {
			for _, v := range form[key] {
				if v != "" {
					return true
				}
			}
		}
	}
	return false
}

// errClientAssertionRefused is the refusal for a request carrying a client
// assertion.
var errClientAssertionRefused = fosite.ErrInvalidClient.WithHint("This server does not accept client assertions.")

// =====================================================================
// /oauth/register — Dynamic Client Registration (RFC 7591)
// =====================================================================

// dcrRequest is the wire shape DCR clients post. Only the fields
// pad cares about are declared; RFC 7591 §2 lists many more
// (logo_uri, client_uri, contacts, tos_uri, policy_uri, …) but
// they're either advisory display metadata or related to flows we
// don't run. Accept and ignore unknown fields rather than rejecting
// — RFC 7591 §3.2 explicitly says servers SHOULD allow extra fields.
type dcrRequest struct {
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types,omitempty"`
	ResponseTypes           []string `json:"response_types,omitempty"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method,omitempty"`
	Scopes                  string   `json:"scope,omitempty"` // RFC 7591 §2: space-delimited
	LogoURI                 string   `json:"logo_uri,omitempty"`
}

// dcrResponse is the wire shape returned to a successful register.
// RFC 7591 §3.2 mandates client_id + client_id_issued_at; we echo
// back the validated metadata so clients can verify it matches
// what they sent.
type dcrResponse struct {
	ClientID                string   `json:"client_id"`
	ClientIDIssuedAt        int64    `json:"client_id_issued_at"`
	ClientName              string   `json:"client_name,omitempty"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	Scope                   string   `json:"scope,omitempty"`
	LogoURI                 string   `json:"logo_uri,omitempty"`
}

// dcrError matches RFC 7591 §3.2.2's error response shape.
type dcrError struct {
	Code    string `json:"error"`
	Message string `json:"error_description,omitempty"`
}

// handleOAuthRegister implements RFC 7591 Dynamic Client Registration.
// Public clients only — no client_secret is generated or returned.
// PKCE is the only authentication path (compose pattern in
// internal/oauth/server.go enforces it).
//
// fosite has no built-in DCR endpoint, so this is hand-written.
// Validation rules:
//
//   - redirect_uris MUST be non-empty (RFC 7591 §2 + OAuth 2.1's
//     exact-match requirement).
//   - Each redirect_uri MUST be an absolute URI without a fragment.
//   - grant_types defaults to ["authorization_code", "refresh_token"]
//     if absent. Only these two are accepted; any other rejected.
//   - response_types defaults to ["code"]; only "code" accepted.
//   - token_endpoint_auth_method defaults to "none" (public client).
//     "client_secret_basic" / "client_secret_post" are rejected
//     because we don't issue secrets.
//   - scope: tokens are space-delimited per RFC 6749 §3.3 and the
//     allowed set is pad:read / pad:write / pad:admin (TASK-953
//     adds the workspace allow-list scopes).
func (s *Server) handleOAuthRegister(w http.ResponseWriter, r *http.Request) {
	if !s.oauthAvailable() {
		http.NotFound(w, r)
		return
	}

	var input dcrRequest
	if err := decodeJSON(r, &input); err != nil {
		// Two different failures reach here and the message must not
		// conflate them: a body that is not JSON, and a body that IS valid
		// JSON but carries text the database cannot store (BUG-2803). The
		// second one was being reported as "must be JSON", which sends a
		// client looking for a syntax error it does not have.
		msg := "Request body must be JSON: " + err.Error()
		if errors.Is(err, errJSONBodyNUL) {
			msg = err.Error()
		}
		writeDCRError(w, http.StatusBadRequest, "invalid_client_metadata", msg)
		return
	}

	if len(input.RedirectURIs) == 0 {
		writeDCRError(w, http.StatusBadRequest, "invalid_redirect_uri",
			"redirect_uris is required and must be non-empty")
		return
	}
	for _, raw := range input.RedirectURIs {
		if err := redirecturi.Validate(raw); err != nil {
			writeDCRError(w, http.StatusBadRequest, "invalid_redirect_uri", err.Error())
			return
		}
	}
	// A repeated URI is registered once (TASK-3539): the connected-apps page
	// lists them keyed by the URI, and a repeat blanked it for every user of
	// the client. RFC 7591 §3.2.1 lets the server answer with the metadata it
	// registered, which then lists each once.
	input.RedirectURIs = dedupeStrings(input.RedirectURIs)

	grants := input.GrantTypes
	if len(grants) == 0 {
		grants = []string{"authorization_code", "refresh_token"}
	}
	for _, g := range grants {
		if g != "authorization_code" && g != "refresh_token" {
			writeDCRError(w, http.StatusBadRequest, "invalid_client_metadata",
				"unsupported grant_type: "+g)
			return
		}
	}

	responseTypes := input.ResponseTypes
	if len(responseTypes) == 0 {
		responseTypes = []string{"code"}
	}
	for _, rt := range responseTypes {
		if rt != "code" {
			writeDCRError(w, http.StatusBadRequest, "invalid_client_metadata",
				"unsupported response_type: "+rt)
			return
		}
	}

	authMethod := input.TokenEndpointAuthMethod
	if authMethod == "" {
		authMethod = "none"
	}
	if authMethod != "none" {
		writeDCRError(w, http.StatusBadRequest, "invalid_client_metadata",
			"only token_endpoint_auth_method=none is supported (public clients only)")
		return
	}

	scopes := splitScopeString(input.Scopes)
	if len(scopes) == 0 {
		scopes = []string{"pad:read", "pad:write"}
	}
	for _, sc := range scopes {
		if !isAllowedRegisterScope(sc) {
			writeDCRError(w, http.StatusBadRequest, "invalid_client_metadata",
				"scope not allowed: "+sc)
			return
		}
	}

	created, err := s.store.CreateOAuthClient(models.OAuthClientCreate{
		Name:                    input.ClientName,
		RedirectURIs:            input.RedirectURIs,
		GrantTypes:              grants,
		ResponseTypes:           responseTypes,
		TokenEndpointAuthMethod: authMethod,
		Scopes:                  scopes,
		Public:                  true,
		LogoURL:                 input.LogoURI,
	})
	if err != nil {
		writeInternalError(w, fmt.Errorf("oauth: create client: %w", err))
		return
	}

	resp := dcrResponse{
		ClientID:                created.ID,
		ClientIDIssuedAt:        created.CreatedAt.Unix(),
		ClientName:              created.Name,
		RedirectURIs:            created.RedirectURIs,
		GrantTypes:              created.GrantTypes,
		ResponseTypes:           created.ResponseTypes,
		TokenEndpointAuthMethod: created.TokenEndpointAuthMethod,
		Scope:                   strings.Join(created.Scopes, " "),
		LogoURI:                 created.LogoURL,
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(resp)
}

// isAllowedRegisterScope is the v1 allow-list. TASK-953 widens
// this to include workspace-scoped scopes (pad:workspaces:slug,…).
func isAllowedRegisterScope(s string) bool {
	switch s {
	case "pad:read", "pad:write", "pad:admin":
		return true
	}
	return false
}

// splitScopeString parses RFC 6749 §3.3 space-delimited scope.
// Single space is the canonical separator; multi-spaces from
// hand-typed input are tolerated.
func splitScopeString(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	out := []string{}
	for _, p := range strings.Split(raw, " ") {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// writeDCRError emits the RFC 7591 §3.2.2 error response shape.
func writeDCRError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(dcrError{Code: code, Message: msg})
}

// =====================================================================
// /oauth/authorize — start auth-code flow
// =====================================================================

// translateResourceToAudience reconciles the RFC 8707 `resource` form
// parameter with fosite's non-standard `audience` parameter so that
// the request fosite parses always sees a populated audience matching
// the server's canonical resource URL.
//
// The two are semantically equivalent: RFC 8707 §2 calls them
// "resource indicators" and labels them "audience hints"; fosite
// (v0.49.0) reads `audience` only. Without reconciliation, real RFC
// 8707 clients (Claude Desktop, Cursor, ChatGPT) sending only
// `resource=https://mcp.getpad.dev/mcp` would hit our custom
// audienceMatchingStrategy with an empty needle and fail every
// authorize / token request.
//
// Three cases the helper handles, in priority order:
//
//  1. `audience=` already present — leave both keys untouched. At
//     authorize and decide, an audience-only request (without `resource=`)
//     or a disagreeing pair is refused with invalid_target; equal pairs
//     are served.
//  2. `resource=` present, `audience=` not — copy resource→audience
//     so fosite's parser sees what it expects. Standard RFC 8707
//     translation path.
//  3. Neither key present — inject canonical into both. Some MCP
//     clients (Claude Desktop's connector flow as of 2026-05) don't
//     send `resource=` at all, relying on the auth server to know its
//     single canonical audience. RFC 8707 §2 marks the parameter
//     OPTIONAL; servers with one canonical resource SHOULD default to
//     it. Without this branch the audienceMatchingStrategy below sees
//     an empty needle, fosite redirects to the client's redirect_uri
//     with `?error=invalid_request&error_description=resource
//     parameter is required (RFC 8707).`, and the client's callback
//     barfs with a missing-`code`-field error.
//
// Both keys land in the form (cases 2 + 3) because fosite preserves
// r.Form into the AuthorizeRequester and the storage layer round-trips
// the form on token exchange — so the reconciled audience is what
// gets persisted + compared on the /token side too.
//
// `canonical` is the server's AllowedAudience (cfg.MCPPublicURL +
// "/mcp"). When empty (a configuration bug — main.go won't construct
// the OAuth server without it), case 3 becomes a no-op so the
// audienceMatchingStrategy's strict empty-needle reject still fires.
//
// # Security trade-off (case 3)
//
// Defaulting to canonical weakens the cross-server replay defense
// RFC 8707 was designed to provide. Threat: an attacker convinces a
// user to add a malicious MCP server (e.g. `https://evil.example/mcp`)
// to their MCP client; evil's discovery doc lies that pad's auth
// server is its AS; the client (which doesn't send `resource=`)
// drives a flow against pad's AS; pad mints a token bound to its own
// canonical audience because the AS never learned the client's real
// intended target; the client returns the token to evil; evil replays
// it at `https://mcp.getpad.dev/mcp`. The token's audience claim
// passes pad's RS-side check because it IS canonical.
//
// Why we accept this:
//
//   - Real-world MCP clients (Claude Desktop, Cursor, ChatGPT as of
//     2026-05) don't send `resource=`. Without case 3, no MCP client
//     can authenticate at all and the product doesn't ship.
//   - The mitigation is the consent screen (TASK-952): every grant
//     requires the user to actively click through a screen that
//     identifies the resource as "your Pad workspaces" and lists
//     their actual workspace names. A user attempting to connect to
//     a non-pad MCP server who lands on pad's consent screen sees the
//     mismatch immediately ("why is this asking for my pad workspaces
//     when I'm trying to connect to <other-thing>?").
//   - This matches industry practice: GitHub, Google, Atlassian, etc.
//     all rely on consent-as-trust-anchor since RFC 8707 is barely
//     deployed in the wild. We're not weakening the bar below the
//     ecosystem's median.
//   - audienceMatchingStrategy's strict empty-needle reject stays as
//     defense in depth: it catches any future code path that bypasses
//     this helper, and the fail-closed branch when canonical is
//     unset.
//   - Audit log on every default-fire (slog.Warn below) gives ops a
//     signal to detect anomalous patterns — e.g. a sudden spike in
//     defaulted requests from a previously-unseen client_id.
//
// This is a deliberate trade-off; we're shipping with the
// mitigations above rather than reverting because the alternative is
// "remote MCP doesn't work for any client until the entire ecosystem
// adopts RFC 8707." A future task tracks restoring the strict reject
// once Claude / Cursor / ChatGPT all send `resource=`.
//
// THAT TASK IS TASK-3363, and the reasoning above is now history. Phase 1
// counted the defaults (cloud read #1: 0 of 322 requests omitted resource),
// and phase 2 refuses a missing resource at /authorize and
// /authorize/decide with invalid_target, which closes the replay above:
// no grant is made without the client naming its target. The token
// endpoint still defaults, because resource is optional there (RFC 8707
// §2.2) and fosite holds the requested audience to the one granted
// (TestTASK3363_TokenExchangeWithoutResourceKeepsTheGrantedAudience).
//
// Mutates r.Form in place. r MUST have ParseForm called before this;
// the OAuth handlers below parse before invoking fosite.
//
// It reports whether it DEFAULTED a missing resource (TASK-3363): callers
// record that through noteResourceMissing and, since phase 2, refuse the
// request with invalid_target once fosite has parsed it. The default is still
// injected so fosite can parse the request far enough to return that error
// the way RFC 6749 says (a redirect to a registered redirect_uri at the
// authorize endpoint).
func translateResourceToAudience(r *http.Request, canonical string) (defaulted bool) {
	if r == nil || r.Form == nil {
		return false
	}
	if existing := r.Form["audience"]; len(existing) > 0 {
		// Leave both keys untouched. The authorize and decide handlers refuse
		// audience-only requests and disagreeing pairs with invalid_target;
		// equal pairs are served.
		return false
	}
	if resources := r.Form["resource"]; len(resources) > 0 {
		r.Form["audience"] = append([]string(nil), resources...)
		return false
	}
	// Neither key sent — inject canonical so fosite + the audience
	// strategy see the one we'd have rejected the request for not
	// having. Empty canonical means the server is misconfigured;
	// fall through and let audienceMatchingStrategy fail loudly.
	if canonical != "" {
		r.Form["audience"] = []string{canonical}
		r.Form["resource"] = []string{canonical}
		return true
	}
	return false
}

// resourceNoteMaxClientID bounds the client id the note functions look up,
// log and key the warn limiter on. These run before fosite validates the
// client, on an unauthenticated endpoint, so the id is attacker-chosen: a
// real client id is a short generated string, and anything longer is cut.
const resourceNoteMaxClientID = 128

// resourceNoteClient names the client of a request for the note functions:
// the form client_id, else the id a client authenticating with HTTP Basic
// sends there, form-urlencoded (RFC 6749 §2.3.1). The id is cut to
// resourceNoteMaxClientID, and only an id within that bound is looked up, so
// an oversized one costs no database read and at most a bounded map key. An
// unknown id within the bound still costs one lookup and one limiter slot
// (the map is cleared at resourceMissingWarnMax), as it did in phase 1.
func (s *Server) resourceNoteClient(r *http.Request) (clientID, clientName string) {
	clientID = r.Form.Get("client_id")
	if clientID == "" {
		if user, _, ok := r.BasicAuth(); ok {
			if decoded, err := url.QueryUnescape(user); err == nil {
				clientID = decoded
			}
		}
	}
	if len(clientID) > resourceNoteMaxClientID {
		return textguard.CutBytes(clientID, resourceNoteMaxClientID), ""
	}
	if clientID != "" {
		if c, err := s.store.GetOAuthClient(clientID); err == nil && c != nil {
			clientName = c.Name
		}
	}
	return clientID, clientName
}

// noteResourceMissing records a request that omitted the RFC 8707
// resource parameter (TASK-3363, TASK-3345): one log line
// naming the client (id and registered name) and one
// pad_oauth_resource_missing_total increment per endpoint. Phase 1 measured
// who would break; phase 2 refuses the request (errInvalidTarget), so the
// counter counts refusals at authorize and decide, and the defaulted (still
// served) exchanges at the token endpoint. Defaulting the resource at
// authorization is what let a client registered through DCR replay a token
// cross-server.
func (s *Server) noteResourceMissing(r *http.Request, endpoint string) {
	clientID, clientName := s.resourceNoteClient(r)
	// The counter takes every request; the log takes one line per client per
	// hour, so a popular client that omits resource cannot flood it.
	if s.metrics != nil {
		s.metrics.OAuthResourceMissingTotal.WithLabelValues(endpoint).Inc()
	}
	if s.resourceMissingWarnDue(clientID) {
		slog.Warn("oauth: client omitted the RFC 8707 resource parameter; refused with invalid_target at authorize and decide, defaulted at the token endpoint. Logged once per client per hour; pad_oauth_resource_missing_total counts every request",
			"endpoint", endpoint, "client_id", clientID, "client_name", clientName)
	}
}

// isAudienceOnly reports a request that names its target through fosite's
// audience= and sends no RFC 8707 resource=. Call it before
// translateResourceToAudience. Authorize and decide count such requests via
// noteAudienceOnly and refuse them with invalid_target once fosite parses
// the request; any fosite validation error still wins.
func isAudienceOnly(r *http.Request) bool {
	return r != nil && r.Form != nil && len(r.Form["audience"]) > 0 && len(r.Form["resource"]) == 0
}

// audienceResourceConflict reports whether audience= and resource= name
// different normalized sets. Call it before translateResourceToAudience.
func audienceResourceConflict(r *http.Request) bool {
	if r == nil || len(r.Form["audience"]) == 0 || len(r.Form["resource"]) == 0 {
		return false
	}
	audiences := make(map[string]struct{})
	for _, audience := range fosite.GetAudiences(r.Form) {
		audiences[oauth.NormalizeAudience(audience)] = struct{}{}
	}
	resources := make(map[string]struct{})
	for _, resource := range r.Form["resource"] {
		if resource != "" {
			resources[oauth.NormalizeAudience(resource)] = struct{}{}
		}
	}
	if len(audiences) != len(resources) {
		return true
	}
	for audience := range audiences {
		if _, ok := resources[audience]; !ok {
			return true
		}
	}
	return false
}

// noteAudienceOnly records an audience-only request refused at authorize or
// decide: the same log line shape and the same
// pad_oauth_resource_missing_total counter as noteResourceMissing, under its
// own endpoint label (<endpoint>_audience_only) so the two predicates read
// separately.
func (s *Server) noteAudienceOnly(r *http.Request, endpoint string) {
	clientID, clientName := s.resourceNoteClient(r)
	label := endpoint + "_audience_only"
	if s.metrics != nil {
		s.metrics.OAuthResourceMissingTotal.WithLabelValues(label).Inc()
	}
	if s.resourceMissingWarnDue("audience-only:" + clientID) {
		slog.Warn("oauth: client sent audience= without the RFC 8707 resource parameter; refused with invalid_target. Logged once per client per hour; pad_oauth_resource_missing_total counts every request",
			"endpoint", label, "client_id", clientID, "client_name", clientName)
	}
}

// errInvalidTarget is RFC 8707 §2's invalid_target, which fosite does not
// define: the request named no resource (TASK-3363 phase 2). A fresh value
// per call, because fosite's With* helpers copy but callers may not.
func errInvalidTarget() *fosite.RFC6749Error {
	return &fosite.RFC6749Error{
		ErrorField:       "invalid_target",
		DescriptionField: "The requested resource is invalid, missing, unknown, or malformed.",
		HintField:        "Send the RFC 8707 resource parameter naming this server's MCP resource (see /.well-known/oauth-protected-resource).",
		CodeField:        http.StatusBadRequest,
	}
}

// resourceMissingWarnInterval is how often noteResourceMissing logs one
// client (TASK-3363).
const resourceMissingWarnInterval = time.Hour

// resourceMissingWarnMax bounds the per-client map: DCR lets anyone register
// clients, so the map must not grow without limit. When it is full it is
// cleared, which at worst logs some clients again early.
const resourceMissingWarnMax = 10000

// resourceMissingWarnDue reports whether clientID's warning is due, and
// records that it was logged.
func (s *Server) resourceMissingWarnDue(clientID string) bool {
	now := time.Now()
	if s.resourceMissingNow != nil {
		now = s.resourceMissingNow()
	}
	s.resourceMissingMu.Lock()
	defer s.resourceMissingMu.Unlock()
	if last, ok := s.resourceMissingLast[clientID]; ok && now.Sub(last) < resourceMissingWarnInterval {
		return false
	}
	if s.resourceMissingLast == nil || len(s.resourceMissingLast) >= resourceMissingWarnMax {
		s.resourceMissingLast = make(map[string]time.Time)
	}
	s.resourceMissingLast[clientID] = now
	return true
}

// handleOAuthAuthorize is the entry point for the authorization-code
// flow. fosite validates the request shape; if the user is logged
// in we render the inline consent stub (TODO TASK-952), otherwise we
// 302-redirect to the login page with a `redirect=` param so the
// post-login flow returns here (TASK-998 plumbed the pad-cloud
// callback to honor it).
//
// Behavior on errors:
//
//   - fosite-validation errors → fosite's WriteAuthorizeError
//     produces a redirect to the client's redirect_uri with the
//     OAuth error params.
//   - missing-user (no session): 302 → /login?redirect=<self>.
//     The current request's full URL (path + query) is
//     URL-encoded into the redirect param.
//   - canonical-audience mismatch: surfaced via fosite's
//     audienceMatchingStrategy → invalid_request.
func (s *Server) handleOAuthAuthorize(w http.ResponseWriter, r *http.Request) {
	originalQuery := r.URL.RawQuery
	// TASK-961: wrap the whole handler in a duration timer so the
	// histogram captures every exit path (404, parse error, login
	// redirect, consent render). Stage-counter emission is per-branch
	// because "started" only fires when consent actually renders;
	// login redirects are pre-flow and shouldn't count as starts.
	start := time.Now()
	defer s.observeOAuthFlowDuration("authorize", start)

	// An installed app's sign-in is served while apps are available, even
	// with MCP off (TASK-3399); everything else needs OAuth.
	if !s.oauthAvailable() && !s.appSignInAvailable(r) {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()

	// fosite reads only `audience` from the form; RFC 8707 mandates
	// `resource`. Translate before fosite parses.
	// ParseForm has to run first so r.Form exists.
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid query string", http.StatusBadRequest)
		return
	}
	audienceOnly := isAudienceOnly(r)
	targetConflict := audienceResourceConflict(r)
	resourceMissing := translateResourceToAudience(r, s.oauthServer.AllowedAudience())
	if resourceMissing {
		s.noteResourceMissing(r, "authorize")
	}
	if audienceOnly {
		s.noteAudienceOnly(r, "authorize")
	}

	// BUG-2088: `scope` is optional (RFC 6749 §3.1.2) and our advertised
	// scopes_supported is only advisory, so a client (e.g. Claude Code)
	// may legally omit it. When it does, ar.GetRequestedScopes() is empty,
	// renderConsent shows zero capability-tier radios, and the consent
	// POST dead-ends in parseConsentPayload with "capability_tier must be
	// 'read', 'write', or 'admin'". Default an absent scope to the
	// requesting client's registered scopes (DCR seeds those to
	// pad:read/pad:write), falling back to pad:read pad:write. A missing
	// or unknown client_id is left untouched so fosite emits its normal
	// invalid_client error below.
	if strings.TrimSpace(r.Form.Get("scope")) == "" {
		defaultScope := "pad:read pad:write"
		if clientID := r.Form.Get("client_id"); clientID != "" {
			if client, err := s.store.GetOAuthClient(clientID); err == nil && len(client.Scopes) > 0 {
				defaultScope = strings.Join(client.Scopes, " ")
			}
		}
		// Set the default on BOTH r.Form (what fosite's NewAuthorizeRequest
		// reads to populate ar's requested scopes → the consent tier radios)
		// AND r.URL's query. renderConsent round-trips the authorize params
		// into the consent form's hidden fields from r.URL.Query()
		// (allowlistedAuthorizeParams), and /authorize/decide rebuilds the
		// AuthorizeRequest from those hidden fields — so without the URL
		// update the decide POST would reconstruct a scope-less request and
		// reject the chosen tier, dead-ending the flow one step later.
		r.Form.Set("scope", defaultScope)
		q := r.URL.Query()
		q.Set("scope", defaultScope)
		r.URL.RawQuery = q.Encode()
	}

	if refuseUnsupportedResponseMode(w, r) {
		s.recordOAuthFlow("failed")
		return
	}
	ar, err := s.oauthServer.Provider().NewAuthorizeRequest(ctx, r)
	if err != nil {
		// TASK-961: malformed authorize request (bad client_id, missing
		// redirect_uri, audience mismatch). Counts as "failed" — these
		// never reach a consent screen so they're not "started" either.
		s.recordOAuthFlow("failed")
		s.oauthServer.Provider().WriteAuthorizeError(ctx, s.authorizeResponseWriter(w), ar, err)
		return
	}
	// TASK-3363 phase 2: no resource, no grant. Refused after fosite parsed
	// the request, so the error reaches the client at its redirect_uri.
	if resourceMissing {
		s.recordOAuthFlow("failed")
		s.oauthServer.Provider().WriteAuthorizeError(ctx, s.authorizeResponseWriter(w), ar, errInvalidTarget())
		return
	}
	if audienceOnly {
		s.recordOAuthFlow("failed")
		s.oauthServer.Provider().WriteAuthorizeError(ctx, s.authorizeResponseWriter(w), ar, errInvalidTarget())
		return
	}
	if targetConflict {
		s.recordOAuthFlow("failed")
		s.oauthServer.Provider().WriteAuthorizeError(ctx, s.authorizeResponseWriter(w), ar, errInvalidTarget())
		return
	}

	// User must be logged in to grant consent. SessionAuth runs
	// in the parent middleware chain and falls through gracefully
	// when no cookie is present — at this point currentUser(r)
	// returns the resolved user or nil.
	user := currentUser(r)
	// A disabled account's session is no sign-in here (BUG-3349): these
	// routes sit outside RequireAuth.
	if user != nil && (user.IsDisabled() || user.IsApp()) {
		user = nil // a bot is no signed-in person either (TASK-3392)
	}
	if user == nil {
		// 302 → /login?redirect=/oauth/authorize?<original-query>.
		// The login page (web/src/routes/login/+page.svelte) +
		// pad-cloud's OAuth callback (TASK-998) honor `redirect=`
		// for relative paths.
		//
		// Intentionally NOT counted as "started" — the user might
		// abandon at the login screen. The flow only truly begins
		// once they reach (and render) the consent page on the
		// post-login round-trip.
		dest := "/oauth/authorize"
		if r.URL.RawQuery != "" {
			dest += "?" + r.URL.RawQuery
		}
		loginURL := "/login?redirect=" + url.QueryEscape(dest)
		http.Redirect(w, r, loginURL, http.StatusFound)
		return
	}

	// PLAN-1933 DR-4: /oauth/* is mounted outside the /api/v1 chain, so
	// the RequireVerifiedEmail middleware never runs here. Block the
	// consent render for an unverified cloud user — the decide POST that
	// mints the auth code is blocked too (below), but stopping the flow
	// at the render is friendlier than letting them fill out consent and
	// fail. No-op on self-host / for verified users.
	// An unclaimed account authorizes no app (TASK-4930). The verified-email
	// check below steps aside for one, so this refusal is its own.
	if user.IsUnclaimed() {
		writeAccountUnclaimed(w, "connect an app")
		return
	}
	if s.emailUnverifiedBlocked(user) {
		continueURL := "/oauth/authorize"
		if originalQuery != "" {
			continueURL += "?" + originalQuery
		}
		s.renderVerifyEmailRequired(w, r, user, continueURL)
		return
	}

	// An installed app's client signs a person in to that app only, on its
	// own fixed-workspace consent page (TASK-3399).
	if client, err := s.installClientOf(ar); err != nil {
		writeInternalError(w, fmt.Errorf("oauth: read client: %w", err))
		return
	} else if client != nil {
		s.renderAppConsent(w, r, ar, user, client)
		return
	}

	// TASK-961: consent render is the canonical "flow started" signal —
	// the user has identified themselves AND fosite has accepted the
	// authorize request. From here the only outcomes are
	// completed/abandoned (via /authorize/decide) or silent abandon
	// (close the tab — invisible to us, an expected gap).
	s.recordOAuthFlow("started")

	// Render the consent UI (TASK-952). Loads the user's workspaces
	// + filters tier radios to the intersection of {pad:read,
	// pad:write, pad:admin} and the client's requested scopes.
	s.renderConsent(w, r, ar, user)
}

// =====================================================================
// /oauth/authorize/decide — process consent decision
// =====================================================================

// handleOAuthAuthorizeDecide processes the consent decision posted
// from the consent UI. Validates the form-bound CSRF token, parses
// the user's tier + workspace allow-list selections, then either
// runs fosite's authorize-response flow (approve) or writes an
// access_denied redirect (deny).
//
// The decision endpoint is what an attacker would target via a
// cross-origin POST trying to silently grant consent on a victim's
// behalf. The CSRF token check binds the POST to the original
// browser context — same double-submit pattern the SPA uses, with
// the token in a form field rather than a header.
//
// Approve flow:
//
//  1. Parse capability_tier ∈ {read, write, admin}; reject anything
//     else.
//  2. Parse allowed_workspaces (multi-value form field). At least
//     one entry required; "*" is the wildcard. Each non-wildcard
//     value must be a workspace the user is currently a member of
//     (defense in depth — the form was rendered with their
//     memberships, but a tampered POST could send other slugs).
//  3. Grant exactly the chosen tier scope (pad:read / pad:write /
//     pad:admin), NOT every requested scope. Selective consent is
//     the whole point of TASK-952 — granting more than the user
//     picked would defeat the UI.
//  4. Stash the workspace allow-list in session.Extra. TASK-953
//     reads it at /mcp introspection time + does the live role
//     lookup against the membership table. Storing it in Extra
//     rather than as scope strings sidesteps fosite's strict
//     "granted ⊆ requested ⊆ client.Scopes" subset check; clients
//     don't request `pad:workspaces:foo`, but the consent UI lets
//     the user pick from their workspaces regardless.
//  5. NewAuthorizeResponse persists the request + session and
//     redirects to the client's redirect_uri with the auth code.
func (s *Server) handleOAuthAuthorizeDecide(w http.ResponseWriter, r *http.Request) {
	// TASK-961: per-handler duration for the decide stage. Stage
	// counter emits per-branch below: completed / abandoned / failed.
	start := time.Now()
	defer s.observeOAuthFlowDuration("decide", start)

	if !s.oauthAvailable() && !s.appSignInAvailable(r) {
		http.NotFound(w, r)
		return
	}

	user := currentUser(r)
	if user != nil && (user.IsDisabled() || user.IsApp()) {
		user = nil // as above (BUG-3349, TASK-3392)
	}
	if user == nil {
		// Session expired between consent render + decision POST.
		// Fall back to login redirect with the decision page's URL
		// — when the user logs back in they'll re-render the consent
		// (whose underlying request will be carried via the form
		// fields they're about to submit).
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}

	// PLAN-1933 DR-4: this is the load-bearing block for the OAuth-
	// provider perimeter — /oauth/authorize/decide persists the OAuth
	// connection and mints an auth code (which the client then exchanges
	// at /oauth/token). Reject it for an unverified cloud user so no
	// bearer credential is ever minted for an unverified account. Checked
	// before CSRF/authorize-request parsing so the gate can't be probed
	// around; no-op on self-host / for verified users.
	if user.IsUnclaimed() {
		writeAccountUnclaimed(w, "connect an app")
		return
	}
	if s.emailUnverifiedBlocked(user) {
		s.renderVerifyEmailRequired(w, r, user, "")
		return
	}

	if err := r.ParseForm(); err != nil {
		s.recordOAuthFlow("failed")
		http.Error(w, "Invalid form body", http.StatusBadRequest)
		return
	}

	// CSRF: form field must match the __Host-pad_csrf cookie. Same
	// double-submit pattern the API uses, but with the token in a
	// hidden form input rather than a header (consent is server-
	// rendered HTML, not SPA fetch).
	if err := s.validateConsentCSRFToken(r); err != nil {
		s.recordOAuthFlow("failed")
		writeError(w, http.StatusForbidden, "csrf_error", err.Error())
		return
	}

	// RFC 8707 resource= → fosite audience=.
	audienceOnly := isAudienceOnly(r)
	targetConflict := audienceResourceConflict(r)
	resourceMissing := translateResourceToAudience(r, s.oauthServer.AllowedAudience())
	if resourceMissing {
		s.noteResourceMissing(r, "decide")
	}
	if audienceOnly {
		s.noteAudienceOnly(r, "decide")
	}

	ctx := r.Context()
	if refuseUnsupportedResponseMode(w, r) {
		s.recordOAuthFlow("failed")
		return
	}
	ar, err := s.oauthServer.Provider().NewAuthorizeRequest(ctx, r)
	if err != nil {
		s.recordOAuthFlow("failed")
		s.oauthServer.Provider().WriteAuthorizeError(ctx, s.authorizeResponseWriter(w), ar, err)
		return
	}
	// TASK-3363 phase 2, as at /authorize: the decide POST rebuilds the
	// request from the consent form, so it is refused here too.
	if resourceMissing {
		s.recordOAuthFlow("failed")
		s.oauthServer.Provider().WriteAuthorizeError(ctx, s.authorizeResponseWriter(w), ar, errInvalidTarget())
		return
	}
	if audienceOnly {
		s.recordOAuthFlow("failed")
		s.oauthServer.Provider().WriteAuthorizeError(ctx, s.authorizeResponseWriter(w), ar, errInvalidTarget())
		return
	}
	if targetConflict {
		s.recordOAuthFlow("failed")
		s.oauthServer.Provider().WriteAuthorizeError(ctx, s.authorizeResponseWriter(w), ar, errInvalidTarget())
		return
	}

	choice := r.FormValue("decision")
	if choice == "deny" {
		// TASK-961: explicit user denial → "abandoned". Distinct from
		// "failed" so dashboards can surface user-facing trust signal
		// (high abandonment % = clients asking for too much, or
		// confusing consent UI).
		s.recordOAuthFlow("abandoned")
		s.oauthServer.Provider().WriteAuthorizeError(ctx, s.authorizeResponseWriter(w), ar,
			fosite.ErrAccessDenied.WithHint("The user denied the consent."))
		return
	}
	if choice != "approve" {
		s.recordOAuthFlow("failed")
		writeError(w, http.StatusBadRequest, "invalid_request",
			"decision must be 'approve' or 'deny'")
		return
	}

	// An installed app's delegated sign-in (TASK-3399): its own decision,
	// with no workspace choice and no oauth_connections row.
	if client, err := s.installClientOf(ar); err != nil {
		s.recordOAuthFlow("failed")
		writeInternalError(w, fmt.Errorf("oauth: read client: %w", err))
		return
	} else if client != nil {
		s.decideAppConsent(w, r, ar, user, client)
		return
	}

	// Parse + validate the consent payload.
	decision, vErr := s.parseConsentPayload(r, ar, user)
	if vErr != nil {
		// Validation failures are user-fixable (re-render with an
		// error message would be friendlier, but a 400 + JSON envelope
		// matches the rest of pad's API surface and the consent flow
		// is rarely re-driven manually). The OAuth client will see the
		// 400, NOT a redirect to redirect_uri, because the user never
		// reached the "real" /authorize/decide → fosite flow.
		s.recordOAuthFlow("failed")
		writeError(w, http.StatusBadRequest, "invalid_request", vErr.Error())
		return
	}

	// Grant exactly the chosen tier — selective consent. No loop over
	// GetRequestedScopes; that would re-grant every scope the client
	// asked for, defeating the user's tier choice.
	ar.GrantScope(decision.TierScope)
	for _, aud := range ar.GetRequestedAudience() {
		ar.GrantAudience(aud)
	}

	// Build the session that fosite serializes alongside the code.
	// Subject = pad user ID (used by MCPBearerAuth's introspection
	// branch to resolve the bearer to a user).
	//
	// PLAN-1519 / TASK-1523: connection-level state (name, scope flags,
	// allow-list) now lives in oauth_connections + oauth_connection_workspaces
	// keyed by ar.GetID() (the OAuth grant chain identifier, preserved
	// across refresh-token rotation). Pre-TASK-1523 this state was
	// stashed in session.Extra["allowed_workspaces"] and re-minted on
	// every refresh — fine for read-only data, but the new design
	// makes the state mutable (Phase D's connections-page UI edits
	// it post-grant) so it can't live per-token. session.Extra is no
	// longer written for new grants; the dual-read introspection gate
	// (TASK-1520) keeps reading both shapes during the soak period so
	// pre-TASK-1523 tokens still gate correctly.
	session := oauth.NewSession(user.ID)

	// Persist the per-connection state BEFORE minting the auth code.
	// Ordering matters: if NewAuthorizeResponse succeeds and our
	// INSERT later fails, the user gets a usable code with no
	// connection-level state — the dual-read gate would see no
	// session.Extra (we stopped writing it) AND no oauth_connections
	// row, which falls back to the "no allow-list" path. That would
	// silently broaden the user's grant. Inserting first makes the
	// failure mode "INSERT failed → user sees an error and retries,"
	// which is the correct safety posture.
	//
	// The downside: a successful INSERT followed by a NewAuthorizeResponse
	// failure leaves an orphan oauth_connections row. Harmless —
	// it'll never be referenced by any token (fosite didn't mint
	// one), and the operator can prune later or the row sits
	// inertly until the user revokes it from the connections page.
	if err := s.store.CreateOAuthConnection(store.OAuthConnection{
		RequestID:               ar.GetID(),
		UserID:                  user.ID,
		Name:                    decision.Name,
		MayCreateWorkspaces:     decision.MayCreateWorkspaces,
		AllCurrentWorkspaces:    decision.AllCurrentWorkspaces,
		IncludeFutureWorkspaces: decision.IncludeFutureWorkspaces,
	}); err != nil {
		s.recordOAuthFlow("failed")
		writeStoreErrorR(w, r, err, http.StatusInternalServerError, "internal_error",
			"Could not persist connection. Please retry.")
		return
	}
	for _, wsID := range decision.AllowedWorkspaceIDs {
		if err := s.store.AddConnectionWorkspace(ar.GetID(), wsID, store.AddedByUser); err != nil {
			// Roll back the parent row so the next attempt starts
			// clean (otherwise a re-submit would 500 on the parent
			// INSERT's PK conflict). DeleteOAuthConnection cascades
			// via the FK ON DELETE CASCADE in migration 059.
			_ = s.store.DeleteOAuthConnection(ar.GetID())
			s.recordOAuthFlow("failed")
			writeStoreErrorR(w, r, err, http.StatusInternalServerError, "internal_error",
				"Could not persist workspace allow-list. Please retry.")
			return
		}
	}

	resp, err := s.oauthServer.Provider().NewAuthorizeResponse(ctx, ar, session)
	if err != nil {
		// Orphan the oauth_connections row: harmless (no token
		// references it), but log so ops can spot a pattern of
		// fosite failures that leave residue.
		slog.Warn("oauth: fosite NewAuthorizeResponse failed after persisting connection; row orphaned",
			"request_id", ar.GetID(), "error", err)
		s.recordOAuthFlow("failed")
		s.oauthServer.Provider().WriteAuthorizeError(ctx, s.authorizeResponseWriter(w), ar, err)
		return
	}

	// TASK-961: happy path — auth code minted, redirect issued.
	// "completed" doesn't guarantee the client successfully exchanges
	// the code for a token; the /token handler emits its own duration
	// observation but no separate stage label (an exchange failure
	// after a completed consent is a rare client bug, not a flow-
	// level signal).
	s.recordOAuthFlow("completed")
	s.oauthServer.Provider().WriteAuthorizeResponse(ctx, s.authorizeResponseWriter(w), ar, resp)
}

// consentDecision is the structured result of parseConsentPayload —
// everything handleOAuthAuthorizeDecide needs to grant the scope and
// write the new oauth_connections + oauth_connection_workspaces rows
// (PLAN-1519 / TASK-1523 / IDEA-1517 §2a).
type consentDecision struct {
	// TierScope is the chosen "pad:<tier>" scope string ready for
	// ar.GrantScope.
	TierScope string

	// Name is the user's display name for this connection, trimmed
	// + length-capped. Empty string is valid (the connections-page
	// UI will prompt to name on first visit).
	Name string

	// MayCreateWorkspaces / AllCurrentWorkspaces / IncludeFutureWorkspaces
	// are the three scope flags from IDEA-1517 §2a's UI-to-flag
	// mapping table:
	//   - "All my workspaces"            → AllCurrent=true,  IncludeFuture=true
	//   - "Only specific workspaces"     → AllCurrent=false, IncludeFuture=false
	//   - "Let this app create…" checkbox → MayCreate follows
	MayCreateWorkspaces     bool
	AllCurrentWorkspaces    bool
	IncludeFutureWorkspaces bool

	// AllowedWorkspaceIDs is the resolved workspace ID list for the
	// "Only specific workspaces" path. Empty when AllCurrentWorkspaces
	// is true (the wildcard case skips the join table).
	AllowedWorkspaceIDs []string
}

// parseConsentPayload extracts and validates the user's tier choice
// + workspace access mode + creation flag + per-workspace selection
// from the consent form (PLAN-1519 / TASK-1523 / IDEA-1517 §2a).
//
// Validation rules:
//
//   - capability_tier MUST be one of {read, write, admin}.
//   - capability_tier MUST also be in the client's requested scopes
//     (fosite's grant-time check would reject otherwise — fail fast
//     here with a cleaner error).
//   - workspace_access MUST be "all" or "specific".
//   - When "specific", allowed_workspaces MUST be non-empty AND each
//     slug MUST be a workspace the user is currently a member of
//     (defense in depth against tampered forms).
//   - When "all", any allowed_workspaces values are ignored (the
//     wildcard makes per-workspace selection meaningless).
//
// Returns wrapped errors with messages safe to surface to the user.
func (s *Server) parseConsentPayload(r *http.Request, ar fosite.AuthorizeRequester, user *models.User) (*consentDecision, error) {
	tier := r.FormValue("capability_tier")
	switch tier {
	case "read", "write", "admin":
		// ok
	default:
		return nil, errors.New("capability_tier must be 'read', 'write', or 'admin'")
	}
	tierScope := "pad:" + tier

	// Mirror the consent UI's tier-radio constraint server-side. The
	// UI hides radios for tiers the client didn't request, but a
	// tampered form could send any value — fosite's grant-time check
	// would catch this with a less-obvious error, so we reject early.
	requestedTier := false
	for _, sc := range ar.GetRequestedScopes() {
		if sc == tierScope {
			requestedTier = true
			break
		}
	}
	if !requestedTier {
		return nil, fmt.Errorf("capability_tier %q is not among the scopes the client requested", tier)
	}

	access := r.FormValue("workspace_access")
	if access == "" {
		// Backward-compat shim for clients still posting the
		// pre-TASK-1523 form shape (one allowed_workspaces multi-value
		// field where ["*"] meant wildcard and a slug list meant
		// explicit). The new UI renders a radio + an "any" choice, but
		// existing test fixtures and any external script posting
		// directly against /oauth/authorize/decide would otherwise
		// break. Derive workspace_access from the legacy form: any
		// "*" value → all; non-empty slug list → specific; empty →
		// unset (the explicit-mode validation below catches the
		// "user picked nothing" case with the right error message).
		raw := r.PostForm["allowed_workspaces"]
		for _, w := range raw {
			if w == "*" {
				access = "all"
				break
			}
		}
		if access == "" && len(raw) > 0 {
			access = "specific"
		}
	}
	switch access {
	case "all", "specific":
		// ok
	default:
		return nil, errors.New("workspace_access must be 'all' or 'specific'")
	}

	// Trim + length-cap the connection name. Same posture as the
	// suggested_name URL-param handler in renderConsent — keep the
	// stored value reasonable so the connections-page card width
	// stays sane. Empty string is valid: the connections-page UI
	// prompts the user to name it on first visit.
	name := strings.TrimSpace(r.FormValue("connection_name"))
	if len(name) > 120 {
		name = textguard.CutBytes(name, 120)
	}

	// may_create_workspaces is a checkbox — present (value="1") if
	// checked, absent otherwise. Treat any non-empty value as true
	// so we're tolerant of form encoders that emit "on" or "true".
	mayCreate := r.FormValue("may_create_workspaces") != ""

	decision := &consentDecision{
		TierScope:               tierScope,
		Name:                    name,
		MayCreateWorkspaces:     mayCreate,
		AllCurrentWorkspaces:    access == "all",
		IncludeFutureWorkspaces: access == "all",
	}

	if access == "all" {
		// Wildcard path — no per-workspace validation needed.
		return decision, nil
	}

	// "specific" path: resolve slugs → workspace IDs.
	raw := r.PostForm["allowed_workspaces"]
	if len(raw) == 0 {
		return nil, errors.New("pick at least one workspace, or switch to 'All my workspaces'")
	}
	memberships, mErr := s.store.GetUserWorkspaceMemberships(user.ID)
	if mErr != nil {
		return nil, fmt.Errorf("load memberships: %w", mErr)
	}
	memberSet := make(map[string]string, len(memberships)) // slug → workspace_id
	for _, m := range memberships {
		memberSet[m.WorkspaceSlug] = m.WorkspaceID
	}
	seen := make(map[string]struct{}, len(raw))
	ids := make([]string, 0, len(raw))
	for _, slug := range raw {
		if slug == "" {
			continue
		}
		wsID, ok := memberSet[slug]
		if !ok {
			return nil, fmt.Errorf("you are not a member of workspace %q", slug)
		}
		if _, dup := seen[slug]; dup {
			continue
		}
		seen[slug] = struct{}{}
		ids = append(ids, wsID)
	}
	if len(ids) == 0 {
		// Could only happen if every entry was the empty string —
		// tampered form. Same "pick at least one" error so the
		// downstream JSON envelope mirrors what the user would see
		// from the empty-list path.
		return nil, errors.New("pick at least one workspace, or switch to 'All my workspaces'")
	}
	decision.AllowedWorkspaceIDs = ids
	return decision, nil
}

// =====================================================================
// /oauth/token — code exchange + refresh-token rotation
// =====================================================================

// handleOAuthToken handles the token endpoint for both
// authorization_code and refresh_token grant types. fosite's
// NewAccessRequest does the heavy lifting: validates client_id,
// looks up the auth code (or refresh token), verifies the PKCE
// code_verifier (S256-required by Config.EnforcePKCE +
// EnablePKCEPlainChallengeMethod=false in NewServer), confirms the
// audience matches (custom strategy from audience.go).
//
// Refresh-token rotation is implicit: fosite's flow_refresh.go
// calls Storage.RotateRefreshToken before issuing the new pair,
// which under our adapter revokes the entire grant family
// (matches fosite's reference MemoryStore behaviour).
//
// On error fosite's WriteAccessError writes the JSON OAuth error
// body; on success WriteAccessResponse writes
// {access_token, token_type, expires_in, refresh_token, scope}.
func (s *Server) handleOAuthToken(w http.ResponseWriter, r *http.Request) {
	// TASK-961: duration only — no stage counter. The "completed"
	// counter on /authorize/decide is the canonical flow-completion
	// signal; counting again here would double-tally happy paths and
	// the refresh-token rotation path (which doesn't go through
	// /authorize at all) would be miscounted as a "completion."
	start := time.Now()
	defer s.observeOAuthFlowDuration("token", start)

	// The token endpoint serves MCP clients while MCP is available and
	// installed apps' clients while apps are (SPEC-6 U5a A0): with MCP off
	// and apps on, ONLY an install client gets past this.
	mcpOn := s.oauthAvailable()
	if !mcpOn && !s.appsAvailable() {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()

	// RFC 8707 resource= → fosite audience= before fosite parses.
	// Without translation, real RFC 8707 token-exchange requests fail
	// audience matching.
	// Parsed exactly as fosite parses the token request (multipart included,
	// the same 1 MiB bound), so the client classified here is the client
	// fosite will authenticate: a ParseForm-only read missed a multipart
	// body, skipping the install-client rules entirely.
	// A body over oauthFormBodyCap fails here too.
	if err := parseOAuthForm(r); err != nil {
		http.Error(w, "Invalid form body", http.StatusBadRequest)
		return
	}
	// Refused before any client lookup or fosite call (BUG-4644).
	if hasClientAssertion(r) {
		s.writeTokenError(ctx, w, errClientAssertionRefused)
		return
	}
	installClient := s.installClientFor(r)
	// The install's epoch, read BEFORE fosite authenticates the client: the
	// barrier refuses the token unless it is still current, so a rotate that
	// replaces the secret after this request authenticated ends it.
	var preEpoch int64
	if installClient != nil {
		e, err := s.store.InstallEpoch(installClient.AppInstallID)
		if err != nil {
			s.writeTokenError(ctx, w, fosite.ErrInvalidClient.WithHint("This app is not installed."))
			return
		}
		preEpoch = e
	}
	switch {
	case installClient != nil:
		if !s.appsAvailable() {
			http.NotFound(w, r)
			return
		}
		// Resource required, no MCP default; client_credentials, or a
		// delegated grant's code or refresh (TASK-3399).
		if !s.prepareInstallTokenRequest(ctx, w, r) {
			return
		}
		// A code or refresh token presented by an installed app's client
		// must be its own, checked BEFORE fosite: fosite revokes a used
		// code's or a rotated refresh token's whole family as a replay
		// before it checks the presenting client (U5a's guarantee, kept).
		if gt := r.PostForm.Get("grant_type"); gt == "authorization_code" || gt == "refresh_token" {
			tok := r.PostForm.Get("code")
			if gt == "refresh_token" {
				tok = r.PostForm.Get("refresh_token")
			}
			owner, err := s.oauthServer.GrantOwner(ctx, gt, tok)
			if err != nil {
				s.writeTokenError(ctx, w, fosite.ErrServerError.WithWrap(err))
				return
			}
			if owner != installClient.ID {
				s.writeTokenError(ctx, w, fosite.ErrInvalidGrant.WithHint("The grant was not issued to this app."))
				return
			}
		}
	case !mcpOn:
		http.NotFound(w, r)
		return
	case r.PostForm.Get("grant_type") == "client_credentials":
		// client_credentials is for installed apps' clients only.
		s.writeTokenError(ctx, w, fosite.ErrUnauthorizedClient.WithHint("client_credentials is for installed apps."))
		return
	default:
		// NOT refused here (TASK-3363 phase 2). RFC 8707 makes resource
		// optional at the token endpoint: a code or refresh token is already
		// bound to the audience its authorization granted, and that grant now
		// requires a target (refused at /authorize and /authorize/decide).
		// Defaulting here cannot widen a grant: fosite's code and refresh
		// handlers replace the requested audience with the stored, granted
		// one. (It reads the audience from PostForm, which this function does
		// not write, so the default is in practice only counted.)
		if translateResourceToAudience(r, s.oauthServer.AllowedAudience()) {
			s.noteResourceMissing(r, "token")
		}
	}

	// Empty session for fosite to populate from storage. The auth
	// code's stored session_data carries the user's Subject; fosite
	// hydrates this via Storage.GetAuthorizationCodeSession during
	// /token exchange.
	session := oauth.NewSession("")

	ar, err := s.oauthServer.Provider().NewAccessRequest(ctx, r, session)
	if err != nil {
		s.oauthServer.Provider().WriteAccessError(ctx, w, ar, err)
		return
	}
	// An installed app's service token: the app scope and audience, and its
	// install's bot as the subject (fosite's client_credentials grants none).
	// A code or refresh exchange (a delegated grant, TASK-3399) carries what
	// its consent decision stored: the person, the epoch, the kind and the
	// access; the barrier re-checks them as it persists.
	if installClient != nil && r.PostForm.Get("grant_type") == "client_credentials" {
		if err := s.grantInstallServiceToken(ar, installClient, preEpoch); err != nil {
			s.oauthServer.Provider().WriteAccessError(ctx, w, ar, err)
			return
		}
	}
	// No tokens for an account that is gone or disabled (BUG-3349): an
	// authorization code or refresh token issued before a disable would
	// otherwise exchange for fresh ones, and work again after a re-enable.
	// A bot gets one only as its OWN install client's service token
	// (TASK-3394); the store's issuance barrier decides it again.
	if subject := ar.GetSession().GetSubject(); subject != "" {
		u, uerr := s.store.GetUser(subject)
		if uerr != nil || u == nil || u.IsDisabled() || (u.IsApp() && !s.isOwnInstallBot(installClient, u)) {
			s.oauthServer.Provider().WriteAccessError(ctx, w, ar, fosite.ErrInvalidGrant.WithHint("The account is not available."))
			return
		}
	}

	// fosite's auth-code + refresh-token handlers
	// (handler/oauth2/flow_authorize_code_token.go:134-138 +
	// flow_refresh.go:91-103) copy GrantedScope + GrantedAudience
	// from the persisted upstream request to the new access request
	// automatically. We deliberately do NOT loop over RequestedScope
	// here — that would expand the granted set on every /token
	// exchange to include scopes the user explicitly chose NOT to
	// grant at consent time (TASK-952's selective-consent rule).
	// The earlier auto-approve stub coincidentally got away with the
	// loop because granted == requested for every grant; the new
	// consent UI breaks that equivalence.

	resp, err := s.oauthServer.Provider().NewAccessResponse(ctx, ar)
	if err != nil {
		s.oauthServer.Provider().WriteAccessError(ctx, w, ar, err)
		return
	}

	s.oauthServer.Provider().WriteAccessResponse(ctx, w, ar, resp)
}

// =====================================================================
// /oauth/revoke — RFC 7009 token revocation
// =====================================================================

// handleOAuthRevoke implements RFC 7009 token revocation. Public
// clients authenticate by sending only `client_id` in the form body
// (fosite's AuthenticateClient accepts that for clients with
// token_endpoint_auth_method=none, which is every client we
// register).
//
// Why this is interesting:
//
// fosite's revocation handler (handler/oauth2/revocation.go) calls
// our adapter's TokenRevocationStorage methods (RevokeRefreshToken /
// RevokeAccessToken) keyed by request_id — the chain identifier sub-
// PR A wires through every persisted row in a grant. Both methods
// delegate to store.RevokeRefreshTokenFamily / RevokeAccessTokenFamily,
// which walk the request_id index and mark every row inactive in a
// single statement. So revoking a single refresh token kills the
// whole grant — every paired access token, every rotated refresh
// — in one shot. Matches OAuth 2.1 BCP §4.14's "revoke the family"
// rule.
//
// Wire shape:
//
//   - 200 OK on success or unknown token (RFC 7009 §2.2: "invalid
//     tokens do not cause an error response since the client cannot
//     handle such an error in a reasonable way"; revocation is
//     idempotent from the client's POV).
//   - 400 invalid_request on malformed input (missing token, wrong
//     HTTP method); 400 "Invalid form body" (plain text) for a body
//     that cannot be read, including one over oauthFormBodyCap.
//   - 401 invalid_client for a form-encoded request carrying a client
//     assertion. A multipart body is not parsed here, so one is refused
//     400 invalid_request as missing its token, before fosite runs.
//   - 401 invalid_client on client-auth failure.
//
// Response body is empty for the 200 success path; the OAuth error
// envelope for the others.
//
// fosite v0.49 already handles RFC 7009 §2.2 idempotency natively:
// handler/oauth2/revocation.go's RevokeToken returns nil for
// unknown / already-revoked tokens via storeErrorsToRevocationError
// (which collapses ErrNotFound + ErrInactiveToken to nil). So
// NewRevocationRequest returns nil and WriteRevocationResponse
// writes 200. The only spec gap we patch is missing-token: RFC
// 7009 §2.1 marks `token` REQUIRED, but fosite doesn't enforce that
// — it passes the empty string into the revocation handlers and
// returns nil (because both signatures look up empty and miss).
// Without the pre-check below, "client_id but no token" would
// silently 200 instead of 400.
func (s *Server) handleOAuthRevoke(w http.ResponseWriter, r *http.Request) {
	// TASK-961: duration always observed. The revocation counter
	// itself is emitted from internal/oauth/storage.go's
	// RevokeAccessToken via the SetRevocationObserver hook, so we
	// count the actual storage mutation rather than the HTTP entry —
	// that way RFC 7009's "200 even on unknown token" idempotent
	// path doesn't inflate the revocation count.
	start := time.Now()
	defer s.observeOAuthFlowDuration("revoke", start)

	if !s.oauthAvailable() {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()

	// Pre-check: RFC 7009 §2.1 marks `token` REQUIRED. Parse the
	// form ourselves (fosite would do it inside NewRevocationRequest
	// anyway) so we can fail-fast with a clean 400 + spec-shaped
	// error envelope instead of fosite's silent 200-on-empty-token
	// behavior. ParseForm on a x-www-form-urlencoded body populates
	// r.PostForm; ParseForm does not read a multipart body, so one leaves
	// r.PostForm empty and is refused here as missing its token.
	//
	// A body ParseForm cannot read (over oauthFormBodyCap, or a read
	// error) is refused here rather than handed to fosite (BUG-4644).
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form body", http.StatusBadRequest)
		return
	}
	// Refused before fosite authenticates the client (BUG-4644).
	if hasClientAssertion(r) {
		s.oauthServer.Provider().WriteRevocationResponse(ctx, w, errClientAssertionRefused)
		return
	}
	if r.PostForm.Get("token") == "" {
		s.oauthServer.Provider().WriteRevocationResponse(ctx, w,
			fosite.ErrInvalidRequest.WithHint("The `token` parameter is required (RFC 7009 §2.1)."))
		return
	}

	err := s.oauthServer.Provider().NewRevocationRequest(ctx, r)
	s.oauthServer.Provider().WriteRevocationResponse(ctx, w, err)
}

// =====================================================================
// /oauth/introspect — RFC 7662 token introspection
// =====================================================================

// handleOAuthIntrospect implements RFC 7662 token introspection.
// Returns one of two JSON shapes:
//
//   - {"active": true, "client_id": ..., "scope": ..., "sub": ...,
//     "aud": [...], "exp": ..., "iat": ...}  — for active tokens.
//   - {"active": false}  — for any other case (unknown, expired,
//     revoked, or the caller isn't allowed to know about this
//     token). RFC 7662 §2.2 explicitly mandates the empty-body
//     shape on the inactive path so an attacker can't enumerate
//     token state from the response shape.
//
// Authentication (RFC 7662 §2.1: "the endpoint MUST also require
// some form of authorization to access this endpoint"):
//
// fosite's NewIntrospectionRequest accepts either Basic auth
// (client_id + client_secret) or Bearer auth (a separate access
// token). Pad's clients are public-only — no secrets — so the
// Basic-auth branch will always fail; callers MUST send Bearer
// auth using a different access token they hold. fosite checks the
// bearer is itself active and not the same token being introspected
// (avoid trivial "introspect yourself with yourself" auth).
//
// What is described (BUG-3398): only an ACCESS token, and only to that
// token's own client, read from the bearer's client (or the Basic client
// id). Any other token reads as {"active": false}, as an unknown one does.
//
// In practice the consumer of this endpoint is sub-PR E's
// MCPBearerAuth — but that integration uses fosite.IntrospectToken
// directly (server-side, no HTTP roundtrip), so this public
// endpoint primarily satisfies the RFC 7662 + RFC 8414 contract
// for clients that follow the discovery chain. Internal call sites
// stay efficient.
//
// Why a fresh empty oauth.Session: fosite's IntrospectToken hydrates
// the session from the stored token via Storage.GetAccessTokenSession
// / GetRefreshTokenSession — we just need a typed session pointer
// to receive the JSON unmarshal. Using oauth.NewSession("") matches
// the pattern in /oauth/token.
func (s *Server) handleOAuthIntrospect(w http.ResponseWriter, r *http.Request) {
	if !s.oauthAvailable() {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()

	// Empty session pointer — fosite hydrates from storage. The
	// session type must match what's stored (oauth.Session, written
	// via oauth.NewSession in /authorize/decide), or the JSON
	// unmarshal in oauthRequestToFositeRequest would silently drop
	// pad-specific fields.
	session := oauth.NewSession("")

	// Parsed as fosite parses it (multipart included, the same 1 MiB
	// bound), so the client-assertion check below sees every value fosite
	// would. A body over oauthFormBodyCap fails here (BUG-4644).
	if err := parseOAuthForm(r); err != nil {
		http.Error(w, "Invalid form body", http.StatusBadRequest)
		return
	}
	// Refused before the bearer is introspected or fosite runs (BUG-4644).
	// Written as an RFC 6749 §5.2 invalid_client (RFC 7662 §2.3 points
	// there): WriteIntrospectionError would turn invalid_client into
	// {"active": false}.
	if hasClientAssertion(r) {
		s.writeTokenError(ctx, w, errClientAssertionRefused)
		return
	}
	// Installed apps' clients do not use the public endpoint, and it never
	// describes their tokens (TASK-3394): the app API
	// checks its tokens in-process. Every other caller is told only about
	// its own client's access tokens (BUG-3398, below).
	if s.introspectionCallerIsInstall(r) {
		s.oauthServer.Provider().WriteIntrospectionError(ctx, w, fosite.ErrRequestUnauthorized.WithHint("Installed apps do not use this endpoint."))
		return
	}

	ir, err := s.oauthServer.Provider().NewIntrospectionRequest(ctx, r, session)
	if err == nil && ir.IsActive() {
		inspected := ir.GetAccessRequester().GetClient().GetID()
		switch {
		case ir.GetTokenUse() != fosite.AccessToken:
			// A refresh token is never described (BUG-3398): it is not a
			// bearer anywhere (/mcp refuses one), and describing it tells a
			// holder of the string that it still mints access tokens.
			err = fosite.ErrInactiveToken
		case inspected != s.introspectionCallerClientID(r):
			// A token is described only to its own client (BUG-3398). RFC
			// 7662 §2.2 lets the server answer inactive when the caller may
			// not know about the token, and that answer is the same as for
			// an unknown one, so this is not an oracle.
			err = fosite.ErrInactiveToken
		default:
			if c, cerr := s.store.GetOAuthClient(inspected); cerr == nil && c.IsInstallClient() {
				err = fosite.ErrInactiveToken
			}
		}
	}
	if err != nil {
		// fosite's WriteIntrospectionError handles the RFC 7662 §2.2
		// distinction: for ErrInactiveToken / general validation
		// failures it emits 200 + {active: false}; for auth failures
		// (bad bearer, missing auth header) it emits 401 with the
		// OAuth error envelope. Don't second-guess that — the spec
		// is finicky about which failure category gets which response.
		s.oauthServer.Provider().WriteIntrospectionError(ctx, w, err)
		return
	}
	s.oauthServer.Provider().WriteIntrospectionResponse(ctx, w, ir)
}

// =====================================================================
// Consent UI (TASK-952)
// =====================================================================

var verifyEmailTmpl = template.Must(template.New("verify-email").Parse(`<!doctype html>
<html lang="en"><head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Verify your email · Pad</title>
<style>
:root { color-scheme: light dark; }
* { box-sizing: border-box; }
body {
  font: 15px/1.5 -apple-system, BlinkMacSystemFont, system-ui, sans-serif;
  max-width: 560px; margin: 2em auto; padding: 0 1em; color: #1a1a1a;
}
h1 { font-size: 1.5em; margin: 0 0 .25em; overflow-wrap: anywhere; }
p { overflow-wrap: anywhere; }
.actions {
  margin-top: 1.5em; display: flex; gap: .75em; justify-content: flex-end;
}
button, a.primary {
  padding: .65em 1.4em; border-radius: 8px; border: 1px solid #ccc;
  font: inherit; font-weight: 500; cursor: pointer; background: #f5f5f5;
  color: inherit; text-decoration: none; text-align: center;
}
a.primary { background: #2563eb; color: #fff; border-color: #2563eb; }
a.primary:hover { background: #1e54d4; }
button:disabled { opacity: 0.5; cursor: not-allowed; }
#resend-status { color: #555; font-size: .9em; margin: .75em 0; }
@media (prefers-color-scheme: dark) {
  body { color: #e8e8e8; background: #1a1a1a; }
  button { background: #333; color: #e8e8e8; border-color: #555; }
  #resend-status { color: #999; }
}
@media (max-width: 480px) {
  body { margin: 1em auto; padding: 0 .75em; }
  .actions { flex-direction: column-reverse; gap: .5em; }
  .actions button, .actions a { width: 100%; }
}
</style>
</head>
<body>
<h1>Verify your email to continue</h1>
<p>Pad sent a verification link to <strong>{{.Email}}</strong>. {{if .ContinueURL}}Open it, then press Continue.{{else}}Open it, then go back to the app and start the sign-in again.{{end}}</p>
<div class="actions">
  <button type="button" id="resend-link" data-email="{{.Email}}" data-csrf="{{.CSRF}}">Resend link</button>
  {{if .ContinueURL}}<a class="primary" href="{{.ContinueURL}}">Continue</a>{{end}}
</div>
<p id="resend-status" role="status" aria-live="polite"></p>
<script nonce="{{.Nonce}}">
const resendButton = document.getElementById('resend-link');
const resendStatus = document.getElementById('resend-status');
resendButton.addEventListener('click', async () => {
  resendButton.disabled = true;
  resendStatus.textContent = '';
  let sent = false;
  try {
    const response = await fetch('/api/v1/auth/resend-verification', {
      method: 'POST',
      credentials: 'same-origin',
      headers: {'Content-Type': 'application/json', 'X-CSRF-Token': resendButton.dataset.csrf},
      body: JSON.stringify({email: resendButton.dataset.email})
    });
    if (response.ok) {
      sent = true;
      resendStatus.textContent = 'If your address still needs verifying, a new link is on its way.';
      setTimeout(() => { resendButton.disabled = false; }, 30000);
    } else if (response.status === 429) {
      resendStatus.textContent = 'Too many requests. Try again in a few minutes.';
    } else {
      resendStatus.textContent = 'Could not send the link. Try again.';
    }
  } catch {
    resendStatus.textContent = 'Could not send the link. Try again.';
  } finally {
    if (!sent) resendButton.disabled = false;
  }
});
</script>
</body></html>`))

func setConsentCSP(w http.ResponseWriter, nonce string) {
	w.Header().Set("Content-Security-Policy", fmt.Sprintf(
		"default-src 'self'; script-src 'self' 'nonce-%s' 'strict-dynamic'; script-src-attr 'none'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; frame-ancestors 'none'",
		nonce))
}

func (s *Server) renderVerifyEmailRequired(w http.ResponseWriter, r *http.Request, user *models.User, continueURL string) {
	csrf := readOrSetConsentCSRF(w, r, s.secureCookies)
	nonce := generateCSPNonce()
	setConsentCSP(w, nonce)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusForbidden)
	data := struct {
		Email       string
		CSRF        string
		Nonce       string
		ContinueURL string
	}{Email: user.Email, CSRF: csrf, Nonce: nonce, ContinueURL: continueURL}
	if err := verifyEmailTmpl.Execute(w, data); err != nil {
		writeInternalError(w, fmt.Errorf("oauth: render email verification: %w", err))
	}
}

// consentTmpl is the server-rendered consent page that drives /oauth/authorize.
//
// Why server-rendered HTML (not a SvelteKit page):
//
//   - Security-critical: this is where a user grants long-lived bearer
//     tokens to a third-party application. A purely-static HTML page
//     with no client-side hydration has a much smaller attack surface
//     than a SPA route that loads bundled JavaScript, runtime hooks,
//     and an API client.
//   - Pre-form-submit failure modes are simpler: if the user has
//     JavaScript disabled or it fails to load, the form still works
//     (the JS below is purely UX polish, not a security gate). The
//     security-relevant validations all run on the server in
//     handleOAuthAuthorizeDecide.
//   - Performance: zero hydration latency on a one-shot page that's
//     never revisited.
//
// What's on the page:
//
//   - Client name + logo (from /oauth/register's metadata).
//   - Logged-in user's email/name as a "you are signed in as X" line.
//   - Workspace multi-select: every workspace the user is a member of,
//     with their role shown next to each row.
//   - "Any workspace I currently or later have access to" wildcard
//     checkbox (mutually exclusive with the per-workspace boxes).
//   - Capability-tier radio: read / write / admin. Constrained to
//     the intersection of {pad:read, pad:write, pad:admin} and the
//     client's requested scopes — fosite's grant-time check rejects
//     scopes not in the request, so only-requested tiers can be
//     granted.
//   - Cancel + Allow buttons. Allow disabled until at least one
//     workspace (or the wildcard) is checked.
//
// Form action posts to /oauth/authorize/decide with a hidden
// __Host-pad_csrf token + every original /authorize query param
// preserved. handleOAuthAuthorizeDecide rebuilds the AuthorizeRequest
// from those hidden fields, then layers the user's tier + workspace
// selections on top.
//
// CSRF: the form-bound hex token is rendered escaped (default html/
// template behaviour is fine — generateCSRFToken outputs hex which
// is safe in HTML attributes). validateConsentCSRFToken does the
// constant-time comparison server-side.
//
// JS gracefully degrades:
//
//   - When wildcard is checked, per-workspace checkboxes are disabled.
//   - When any per-workspace checkbox is checked, wildcard is
//     unchecked.
//   - Allow button stays disabled until ≥1 workspace OR wildcard
//     selected. Server-side validation in handleOAuthAuthorizeDecide
//     repeats these checks (the JS is convenience only).
var consentTmpl = template.Must(template.New("consent").Parse(`<!doctype html>
<html lang="en"><head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Authorize {{.ClientName}} · Pad</title>
<style>
:root { color-scheme: light dark; }
* { box-sizing: border-box; }
body {
  font: 15px/1.5 -apple-system, BlinkMacSystemFont, system-ui, sans-serif;
  max-width: 560px; margin: 2em auto; padding: 0 1em; color: #1a1a1a;
}
@media (prefers-color-scheme: dark) {
  body { color: #e8e8e8; background: #1a1a1a; }
  fieldset, .client-card, .picker { border-color: #444; background: #222; }
  .role { color: #aaa; }
  .hint, .footer { color: #999; }
  button { background: #333; color: #e8e8e8; border-color: #555; }
  button.primary { background: #2563eb; color: #fff; border-color: #2563eb; }
  a { color: #6ea8fe; }
  input[type=text], input[type=search] {
    background: #2a2a2a; color: #e8e8e8; border-color: #555;
  }
}
h1 { font-size: 1.5em; margin: 0 0 .25em; overflow-wrap: anywhere; }
.resource-brand {
  margin: 0 0 .75em; font-size: 1.05em; color: #444;
  overflow-wrap: anywhere;
}
.resource-brand strong { font-size: 1.15em; color: #1a1a1a; }
@media (prefers-color-scheme: dark) {
  .resource-brand { color: #bbb; }
  .resource-brand strong { color: #fff; }
}
.client-card .meta { min-width: 0; overflow-wrap: anywhere; }
.client-card {
  display: flex; align-items: center; gap: 1em; margin: 1.5em 0;
  padding: 1em; border: 1px solid #ddd; border-radius: 10px; background: #fafafa;
}
.client-card img.logo {
  width: 56px; height: 56px; border-radius: 10px;
  object-fit: cover; background: #fff;
}
.client-card .meta strong { font-size: 1.05em; }
.client-card .meta small { display: block; color: #666; margin-top: .15em; }
fieldset {
  border: 1px solid #ddd; border-radius: 10px; padding: 1em 1.25em;
  margin: 1.25em 0;
}
legend { font-weight: 600; padding: 0 .4em; }
.field-label {
  display: block; font-weight: 600; margin: 0 0 .35em;
}
.field-helper { color: #666; font-size: .88em; margin: .25em 0 .75em; }
input[type=text], input[type=search] {
  width: 100%; padding: .55em .7em; font-size: 1em;
  border: 1px solid #ccc; border-radius: 7px; background: #fff; color: inherit;
}
.ws-row, .tier-row, .access-row, .create-row {
  display: flex; align-items: baseline; gap: .6em;
  padding: .35em 0; cursor: pointer;
}
.ws-row input, .tier-row input, .access-row input, .create-row input {
  flex: 0 0 auto; margin-top: 2px;
}
.ws-name { flex: 1 1 auto; }
.role { color: #666; font-size: .9em; }
.tier-row .desc, .access-row .desc, .create-row .desc {
  color: #555; font-size: .92em; margin-left: .4em;
}
.picker {
  display: none; margin-top: .75em; padding: .85em 1em;
  border: 1px solid #ddd; border-radius: 8px; background: #fcfcfc;
}
.picker.show { display: block; }
.picker .picker-search { margin-bottom: .6em; }
.picker-count { color: #666; font-size: .88em; margin-top: .5em; }
.future-warning {
  display: none; margin: .6em 0 0; padding: .6em .8em;
  background: #fff3cd; border-left: 3px solid #f0c000;
  font-size: .9em; border-radius: 4px;
}
.future-warning.show { display: block; }
@media (prefers-color-scheme: dark) {
  .future-warning { background: #3a2f00; border-left-color: #d4a400; color: #f0d873; }
  .picker { background: #1c1c1c; }
}
.hint { color: #555; font-size: .9em; margin: .75em 0; }
.ws-summary {
  margin: .1em 0 .5em 1.9em; color: #555; font-size: .9em;
  overflow-wrap: anywhere;
}
@media (prefers-color-scheme: dark) { .ws-summary { color: #aaa; } }
.footer-disclosure {
  margin: 1.5em 0; padding: .85em 1em;
  background: #f5f5f5; border-radius: 8px; color: #555; font-size: .9em;
}
@media (prefers-color-scheme: dark) {
  .footer-disclosure { background: #2a2a2a; color: #aaa; }
}
.actions {
  margin-top: 1.5em; display: flex; gap: .75em; justify-content: flex-end;
}
button {
  padding: .65em 1.4em; border-radius: 8px; border: 1px solid #ccc;
  font-size: 1em; font-weight: 500; cursor: pointer; background: #f5f5f5;
}
button.primary { background: #2563eb; color: #fff; border-color: #2563eb; }
button:disabled { opacity: 0.5; cursor: not-allowed; }
button.primary:hover:not(:disabled) { background: #1e54d4; }
.footer { margin-top: 2em; font-size: .85em; color: #888; }
.footer a { color: inherit; }
.allow-helper {
  color: #b00; font-size: .85em; margin-top: .35em;
  display: none;
}
.allow-helper.show { display: block; }
/* Mobile: stack the action buttons full-width per IDEA-1517 §2a's
   mobile mockup — Authorize above Deny, primary action on top. */
@media (max-width: 480px) {
  body { margin: 1em auto; padding: 0 .75em; }
  .actions { flex-direction: column-reverse; gap: .5em; }
  .actions button { width: 100%; }
}
</style>
</head>
<body>
<p class="resource-brand"><strong>Pad</strong> · {{.ResourceHost}}</p>
<h1>Authorize {{.ClientName}}</h1>
{{if .Surface}}<p class="surface">Connecting Pad's <strong>{{.Surface}}</strong> tools.</p>{{end}}
<p>Signed in as <strong>{{.Username}}</strong>{{if .UserEmail}} ({{.UserEmail}}){{end}}.</p>

<div class="client-card">
  {{if .ClientLogoURL}}<img class="logo" src="{{.ClientLogoURL}}" alt="">{{end}}
  <div class="meta">
    <strong>{{.ClientName}}</strong>
    <small>is requesting access to your Pad workspaces on {{.ResourceHost}}.</small>
    <small class="unverified">The app chose this name; Pad has not verified it.{{if .RedirectHost}} After you decide, you return to <strong>{{.RedirectHost}}</strong>.{{end}}</small>
  </div>
</div>

<form method="POST" action="/oauth/authorize/decide" id="consent-form">
  <input type="hidden" name="csrf_token" value="{{.CSRF}}">
  {{range $k, $vs := .HiddenFields}}{{range $vs}}<input type="hidden" name="{{$k}}" value="{{.}}">{{end}}{{end}}

  <fieldset>
    <legend>Name this connection</legend>
    <label class="field-label" for="connection-name">Display name</label>
    <input type="text" id="connection-name" name="connection_name" maxlength="120"
           value="{{.SuggestedName}}" autocomplete="off"
           placeholder="e.g. Cursor on MacBook">
    <p class="field-helper">So you can tell your connections apart later. Editable any time from <a href="/settings/connected-apps">Settings → Connected apps</a>.</p>
  </fieldset>

  <fieldset>
    <legend>What it can do</legend>
    {{if .CanRead}}
      <label class="tier-row">
        <input type="radio" name="capability_tier" value="read"{{if eq .DefaultTier "read"}} checked{{end}}>
        <span><strong>Read only</strong><span class="desc">— list, show, search, dashboard</span></span>
      </label>
    {{end}}
    {{if .CanWrite}}
      <label class="tier-row">
        <input type="radio" name="capability_tier" value="write"{{if eq .DefaultTier "write"}} checked{{end}}>
        <span><strong>Read and write</strong><span class="desc">— create + update items, comments, links</span></span>
      </label>
    {{end}}
    {{if .CanAdmin}}
      <label class="tier-row">
        <input type="radio" name="capability_tier" value="admin"{{if eq .DefaultTier "admin"}} checked{{end}}>
        <span><strong>Full access</strong><span class="desc">— read, write, admin (workspace settings, members)</span></span>
      </label>
    {{end}}
  </fieldset>

  <fieldset>
    <legend>Which workspaces</legend>
    {{/* The wildcard radio renders even with zero memberships — the server
         accepts a zero-workspace "all" consent (parseConsentPayload wildcard
         path), and hiding it dead-ended those users on a permanently disabled
         Authorize button (BUG-2303). Force-checked in that case: it is the
         only option, and an unchecked radio group would re-disable the button. */}}
    <label class="access-row">
      <input type="radio" name="workspace_access" value="all" id="access-all"{{if or .DefaultWildcard (not .Workspaces)}} checked{{end}}>
      <span><strong>All my workspaces</strong><span class="desc">— includes workspaces you join or create later.</span></span>
    </label>
    {{if .WorkspaceSummary}}
    <p class="ws-summary">Your Pad workspaces now: {{range $i, $n := .WorkspaceSummary}}{{if $i}}, {{end}}<strong>{{$n}}</strong>{{end}}{{if .WorkspaceMore}} and {{.WorkspaceMore}} more{{end}}.</p>
    {{end}}
    {{if .Workspaces}}
      <label class="access-row">
        <input type="radio" name="workspace_access" value="specific" id="access-specific"{{if not .DefaultWildcard}} checked{{end}}>
        <span><strong>Only specific workspaces</strong><span class="desc">— you'll pick them next.</span></span>
      </label>

      <div class="picker" id="picker">
        {{if gt .WorkspaceCount 10}}
        <div class="picker-search">
          <input type="search" id="picker-search" placeholder="Search workspaces…" autocomplete="off">
        </div>
        {{end}}
        <div id="picker-list">
          {{range .Workspaces}}
          <label class="ws-row" data-name="{{.Name}}">
            <input type="checkbox" name="allowed_workspaces" value="{{.Slug}}" class="ws-checkbox">
            <span class="ws-name">{{.Name}}</span>
            <span class="role">{{.Role}}</span>
          </label>
          {{end}}
        </div>
        <div class="picker-count" id="picker-count">0 of {{.WorkspaceCount}} selected</div>
      </div>

      <div class="future-warning" id="future-warning">
        This connection will be able to access any workspace you join in the future, without
        asking again. Pick "Only specific workspaces" to restrict.
      </div>
    {{else}}
      <p class="field-helper">You don't have any workspaces yet — with workspace creation allowed below, {{.ClientName}} can create your first one.</p>
    {{end}}
  </fieldset>

  <fieldset>
    <legend>Workspace creation</legend>
    <label class="create-row">
      <input type="checkbox" name="may_create_workspaces" value="1"{{if .DefaultMayCreate}} checked{{end}}>
      <span><strong>Let this app create new workspaces</strong><span class="desc">— workspaces it creates will be added to this connection.</span></span>
    </label>
  </fieldset>

  <p class="hint">
    Effective permissions are also limited by your role in each workspace —
    e.g. if you're a Viewer in a workspace, you can read but not write there
    even at "Read and write" level.
  </p>

  <div class="footer-disclosure">
    By authorizing, you allow <strong>{{.ClientName}}</strong> to act on your behalf in the scopes above.
    You can revoke or change permissions any time at <a href="/settings/connected-apps">Settings → Connected apps</a>.
  </div>

  <p class="allow-helper" id="allow-helper">Pick at least one workspace, or switch to "All my workspaces."</p>

  <div class="actions">
    <button type="submit" name="decision" value="deny">Deny</button>
    <button type="submit" name="decision" value="approve" class="primary" id="allow-btn">Authorize {{.ClientName}}</button>
  </div>
</form>

<script nonce="{{.Nonce}}">
(function(){
  var accessAll = document.getElementById('access-all');
  var accessSpecific = document.getElementById('access-specific');
  var picker = document.getElementById('picker');
  var pickerSearch = document.getElementById('picker-search');
  var pickerCount = document.getElementById('picker-count');
  var futureWarning = document.getElementById('future-warning');
  var allowBtn = document.getElementById('allow-btn');
  var allowHelper = document.getElementById('allow-helper');
  var wsBoxes = document.querySelectorAll('input.ws-checkbox');
  var wsRows = document.querySelectorAll('#picker-list .ws-row');

  function selectedCount() {
    var n = 0;
    for (var i = 0; i < wsBoxes.length; i++) if (wsBoxes[i].checked) n++;
    return n;
  }

  function updatePickerCount() {
    if (!pickerCount) return;
    var total = wsBoxes.length;
    pickerCount.textContent = selectedCount() + ' of ' + total + ' selected';
  }

  function refresh() {
    var isAll = accessAll && accessAll.checked;
    if (picker) picker.classList.toggle('show', !isAll);
    if (futureWarning) futureWarning.classList.toggle('show', isAll);
    updatePickerCount();
    if (isAll) {
      allowBtn.disabled = false;
      if (allowHelper) allowHelper.classList.remove('show');
      return;
    }
    // "specific" mode: Authorize disabled until ≥1 workspace picked.
    var n = selectedCount();
    allowBtn.disabled = n === 0;
    if (allowHelper) allowHelper.classList.toggle('show', n === 0);
  }

  if (accessAll) accessAll.addEventListener('change', refresh);
  if (accessSpecific) accessSpecific.addEventListener('change', refresh);
  for (var i = 0; i < wsBoxes.length; i++) wsBoxes[i].addEventListener('change', refresh);

  if (pickerSearch) {
    pickerSearch.addEventListener('input', function() {
      var q = pickerSearch.value.toLowerCase().trim();
      for (var i = 0; i < wsRows.length; i++) {
        var name = (wsRows[i].getAttribute('data-name') || '').toLowerCase();
        wsRows[i].style.display = (q === '' || name.indexOf(q) !== -1) ? '' : 'none';
      }
    });
  }

  // Initial paint. The access-all radio always renders (BUG-2303), so the
  // missing-radio branch is defensive: if a template regression removes it
  // again, fail closed (disabled) rather than half-initialized.
  if (!accessAll) {
    allowBtn.disabled = true;
  } else {
    refresh();
  }
})();
</script>
</body></html>`))

// consentData is the template's data shape. Field names match the
// template's references; adding a new field requires updating both.
type consentData struct {
	// ClientName is the name the app registered for itself (or its
	// client_id), capped by consentClientName. It is the app's CLAIM, so
	// the page labels it unverified and names Pad and the redirect host,
	// which the app cannot choose (TASK-1071).
	ClientName string
	// ResourceHost names the Pad instance being authorized: the host of
	// the configured public URL, else the request's Host. This is the
	// "your Pad workspaces on <host>" identification the RFC 8707
	// relaxation leans on (see audienceForAuthorize).
	ResourceHost string
	// RedirectHost names the redirect_uri fosite validated against the
	// client's registration: where the user's browser goes after deciding
	// (see consentRedirectTarget).
	RedirectHost string
	// Surface names the Pad surface being connected when it is not /mcp
	// (TASK-3321 U2b): "ChatGPT" when the request names the ChatGPT
	// catalog's resource. Set by the server from the requested audience,
	// never from the client's own name, so a user is not approving an
	// unlabelled second door.
	Surface       string
	ClientLogoURL string
	Username      string
	UserEmail     string
	Workspaces    []consentWorkspaceRow // user's workspace memberships
	// WorkspaceSummary is the first consentWorkspaceSummaryMax workspace
	// names, shown under "All my workspaces" so the default choice still
	// names the user's actual Pad workspaces (the picker that lists them
	// is hidden until "Only specific" is picked); WorkspaceMore counts the
	// rest (TASK-1071).
	WorkspaceSummary []string
	WorkspaceMore    int
	CanRead          bool // tier radios — true iff client requested the corresponding pad:* scope
	CanWrite         bool
	CanAdmin         bool
	DefaultTier      string // "read" / "write" / "admin" — initially-checked radio
	CSRF             string
	HiddenFields     url.Values
	SuggestedName    string // prefill for the connection name field (?suggested_name= URL param, IDEA-1517 §2a)
	WorkspaceCount   int    // len(Workspaces); template uses for search-input gating (only when >10)
	DefaultWildcard  bool   // pre-select "All my workspaces" radio (default-on per §2a)
	DefaultMayCreate bool   // pre-tick "Let this app create new workspaces" (default-on per §2a)

	// Nonce authorizes the inline UI-state <script> in the consent
	// template under the strict CSP pad serves on every response
	// (script-src 'self' — no 'unsafe-inline'). Without this, the
	// browser blocks the script and the Allow button stays disabled
	// from its initial render even when the user picks workspaces,
	// because nothing flips disabled=false. renderConsent generates
	// the nonce per request, sets a matching CSP header before
	// writing the body, and passes the value here. Same pattern the
	// SvelteKit bootstrap path uses — see server.go's nonce CSP
	// override in the SPA route.
	Nonce string
}

// consentWorkspaceRow renders one workspace checkbox row with the
// user's role for that workspace.
type consentWorkspaceRow struct {
	Slug string
	Name string
	Role string // "owner" / "editor" / "viewer"
}

// renderConsent draws the consent UI. CSRF token comes from the
// existing __Host-pad_csrf cookie (or is minted here if absent —
// rare on the post-login path, but defensive). Workspaces come from
// the user's membership table; the live role lookup at TASK-953
// enforcement time will re-check current role per call, so the role
// we render here is informational ("at the moment of consent, you
// were an Editor in foo"). If the role changes later the token's
// effective permissions change immediately.
//
// Tier radios are constrained to the intersection of {pad:read,
// pad:write, pad:admin} and the client's requested scopes — fosite's
// grant-time check rejects granting any scope outside the request
// (subset rule, RFC 6749 §3.3), so we must only let the user pick
// scopes the client opted into. Default radio is the highest tier
// the client requested (admin > write > read), which matches what
// most clients ask for and lets users dial down if they want.
func (s *Server) renderConsent(w http.ResponseWriter, r *http.Request, ar fosite.AuthorizeRequester, user *models.User) {
	csrf := readOrSetConsentCSRF(w, r, s.secureCookies)

	clientName := ar.GetClient().GetID()
	logo := ""
	if c, err := s.store.GetOAuthClient(ar.GetClient().GetID()); err == nil {
		if c.Name != "" {
			clientName = c.Name
		}
		logo = c.LogoURL
	}

	// Load the user's workspace memberships to populate the multi-
	// select. GetUserWorkspaceMemberships sorts by name. If a user
	// has no workspaces, the template renders a clear "create or
	// join one first" message and the Allow button stays disabled
	// (server validation enforces this regardless).
	memberships, err := s.store.GetUserWorkspaceMemberships(user.ID)
	if err != nil {
		writeInternalError(w, fmt.Errorf("oauth: load workspaces for consent: %w", err))
		return
	}
	rows := make([]consentWorkspaceRow, 0, len(memberships))
	for _, m := range memberships {
		rows = append(rows, consentWorkspaceRow{
			Slug: m.WorkspaceSlug,
			Name: m.WorkspaceName,
			Role: m.Role,
		})
	}

	// Determine which tiers the client requested. fosite's auth-code
	// flow refuses to grant scopes that weren't requested, so the UI
	// must only offer tiers the request includes.
	canRead, canWrite, canAdmin := false, false, false
	for _, sc := range ar.GetRequestedScopes() {
		switch sc {
		case "pad:read":
			canRead = true
		case "pad:write":
			canWrite = true
		case "pad:admin":
			canAdmin = true
		}
	}
	// Default to the highest-power tier the client requested. Users
	// who want to grant less can still pick a lower radio. If the
	// client requested neither read/write/admin, none of the radios
	// renders — that flow is rare (a client requesting only
	// pad:user:* etc.) and would also fail the form submission's
	// tier validation.
	defaultTier := ""
	switch {
	case canAdmin:
		defaultTier = "admin"
	case canWrite:
		defaultTier = "write"
	case canRead:
		defaultTier = "read"
	}

	// Round-trip ONLY the OAuth-request params fosite needs to
	// rebuild the AuthorizeRequest at /authorize/decide time. An
	// allowlist (rather than a "round-trip everything" pattern with
	// blocklisted names) is critical here because the consent UI
	// also has form fields named capability_tier / allowed_workspaces
	// — without the allowlist a malicious client could craft
	//   /oauth/authorize?...&capability_tier=admin&allowed_workspaces=*
	// and the hidden inputs (rendered in DOM order BEFORE the
	// user-controlled radios + checkboxes) would override the user's
	// selection on submit. r.FormValue returns the first matching
	// value, and r.PostForm["allowed_workspaces"] sees the wildcard
	// scan match before the user's slug list.
	hidden := allowlistedAuthorizeParams(r.URL.Query())

	// Per-request nonce so the consent template's inline UI-state
	// <script> can run under pad's strict CSP (script-src 'self', no
	// 'unsafe-inline'). Without overriding the default header here,
	// the SecurityHeaders middleware leaves CSP at its strict baseline,
	// the browser blocks the inline script, and the Allow button stays
	// disabled from its initial render even after the user picks
	// workspaces (nothing flips disabled=false). Same shape the
	// SvelteKit bootstrap path in server.go uses — strict-dynamic lets
	// the trusted script dynamically import additional code without
	// listing every path in the host-list.
	nonce := generateCSPNonce()
	setConsentCSP(w, nonce)

	// suggested_name comes off the URL (?suggested_name=...). Per
	// IDEA-1517 §2a the client app may pre-suggest a display name —
	// "Cursor on MacBook," "Claude Desktop work account," etc. — to
	// help users tell their connections apart later. The user can
	// edit before submit; nothing client-side is binding.
	//
	// Trim + cap defensively. Long suggested names would just truncate
	// in the connections-page UI; capping at 120 BYTES (rune-safe cut —
	// the form's maxlength=120 counts characters, so a multibyte name
	// can pass the client and still be truncated here) keeps the
	// connections-page card width sane (TEXT in SQLite, no hard cap
	// in PG).
	suggested := strings.TrimSpace(r.URL.Query().Get("suggested_name"))
	if len(suggested) > 120 {
		suggested = textguard.CutBytes(suggested, 120)
	}

	summary := make([]string, 0, consentWorkspaceSummaryMax)
	for i, row := range rows {
		if i == consentWorkspaceSummaryMax {
			break
		}
		summary = append(summary, row.Name)
	}

	redirectHost := consentRedirectTarget(ar.GetRedirectURI())

	data := consentData{
		ClientName:       consentClientName(clientName),
		ResourceHost:     s.consentResourceHost(r),
		RedirectHost:     redirectHost,
		WorkspaceSummary: summary,
		WorkspaceMore:    len(rows) - len(summary),
		Surface:          s.consentSurface(ar),
		ClientLogoURL:    logo,
		Username:         user.Name,
		UserEmail:        user.Email,
		Workspaces:       rows,
		CanRead:          canRead,
		CanWrite:         canWrite,
		CanAdmin:         canAdmin,
		DefaultTier:      defaultTier,
		CSRF:             csrf,
		HiddenFields:     hidden,
		SuggestedName:    suggested,
		WorkspaceCount:   len(rows),
		DefaultWildcard:  true, // "All my workspaces" default-on per IDEA-1517 §2a
		DefaultMayCreate: true, // "Let this app create new workspaces" default-on per §2a
		Nonce:            nonce,
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Cache-Control: no-store — the page carries a CSRF token tied
	// to the user's session; serving a cached copy to a different
	// user would let them complete the flow with someone else's
	// identity. Plus the workspace list is per-user.
	w.Header().Set("Cache-Control", "no-store")
	if err := consentTmpl.Execute(w, data); err != nil {
		writeInternalError(w, fmt.Errorf("oauth: render consent: %w", err))
	}
}

// allowlistedAuthorizeParams returns a copy of in containing ONLY
// the keys an OAuth /authorize request is allowed to round-trip
// through the consent form. Defends against URL parameter pollution
// where a malicious client crafts /oauth/authorize with extra params
// (e.g. capability_tier, allowed_workspaces, decision) that would
// otherwise be rendered as hidden inputs and override the user's
// consent selections on submit.
//
// The allowlist covers the standard OAuth 2.1 + PKCE + RFC 8707
// authorize-request parameters fosite reads from r.Form when it
// rebuilds the AuthorizeRequest at /authorize/decide time. Any
// param not in this list is silently dropped — the consent flow
// doesn't use it, and the AuthorizeRequest reconstruction won't
// miss it.
//
// Note `csrf_token` is also dropped: that value belongs in the
// __Host-pad_csrf cookie, not the URL, and we always render a
// fresh one from the cookie.
func allowlistedAuthorizeParams(in url.Values) url.Values {
	allowed := map[string]struct{}{
		"client_id":             {},
		"response_type":         {},
		"redirect_uri":          {},
		"scope":                 {},
		"state":                 {},
		"audience":              {},
		"resource":              {},
		"code_challenge":        {},
		"code_challenge_method": {},
		"nonce":                 {}, // OIDC-compatible clients may send; harmless to round-trip
	}
	out := make(url.Values, len(in))
	for k, vs := range in {
		if _, ok := allowed[k]; !ok {
			continue
		}
		out[k] = append([]string(nil), vs...)
	}
	return out
}

// readOrSetConsentCSRF reads the current __Host-pad_csrf cookie or
// mints a new one if absent. The cookie's value is what gets
// rendered into the consent form's hidden field; validateConsentCSRFToken
// reads it back from both cookie + form to close the double-submit
// loop.
func readOrSetConsentCSRF(w http.ResponseWriter, r *http.Request, secure bool) string {
	if c, err := r.Cookie(csrfCookieName(secure)); err == nil && c.Value != "" {
		return c.Value
	}
	// generateCSRFToken from middleware_csrf.go.
	token := generateCSRFToken()
	http.SetCookie(w, &http.Cookie{
		Name:     csrfCookieName(secure),
		Value:    token,
		Path:     "/",
		MaxAge:   int(webSessionTTL.Seconds()),
		HttpOnly: false,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
	return token
}

// validateConsentCSRFToken implements the form-bound double-submit
// pattern. Reads the __Host-pad_csrf cookie, reads the csrf_token
// form field, compares them in constant time. Both must be the
// expected hex length so an attacker can't flood with mismatched
// equal-prefix values.
//
// Why duplicate middleware_csrf.go's logic instead of reusing it:
// the existing CSRFProtect middleware reads from the X-CSRF-Token
// header (SPA convention), but the consent stub is server-rendered
// HTML where the natural carrier is a form field. Same security
// model, different transport.
func (s *Server) validateConsentCSRFToken(r *http.Request) error {
	cookie, ok := cookieSecret(r, csrfCookieName(s.secureCookies))
	if !ok || cookie.IsZero() {
		return errors.New("missing CSRF cookie")
	}
	form := secret.New(r.FormValue("csrf_token"))
	if form.IsZero() {
		return errors.New("missing csrf_token form field")
	}
	const expectedLen = csrfTokenLen * 2 // hex
	if len(cookie.Reveal()) != expectedLen || len(form.Reveal()) != expectedLen {
		return errors.New("CSRF token mismatch")
	}
	// Both sides are non-empty here (checked above).
	if !cookie.Equal(form.Reveal()) {
		return errors.New("CSRF token mismatch")
	}
	return nil
}

// =====================================================================
// Helpers shared with handlers_well_known.go for the discovery doc
// =====================================================================

// authServerIssuerURL returns the canonical issuer URL for this
// authorization server — what /.well-known/oauth-authorization-server
// emits as `issuer`. Configuration only (PAD_AUTH_SERVER_URL, else the
// public origin; PLAN-2310 DR-3), never the request's Host: "" when
// nothing is configured, and the caller then refuses.
func (s *Server) authServerIssuerURL() string {
	return strings.TrimRight(s.mcpAuthServerURL, "/")
}

// Compile-time guard: oauth.NewSession returns a fosite-compatible
// type so we can pass it to NewAccessRequest / NewAuthorizeResponse
// without the call sites importing fosite.Session.
var _ fosite.Session = (*oauth.Session)(nil)

// dummyContextSilencer keeps the context import live in case future
// adds (e.g. cancellation propagation through fosite calls) drop it.
var _ = context.Background

// consentSurface is the label for the Pad surface a consent request
// connects, from the audience it requested: "ChatGPT" for the ChatGPT
// catalog's resource, "" for /mcp (TASK-3321 U2b).
func (s *Server) consentSurface(ar fosite.AuthorizeRequester) string {
	if s.chatGPTResource == "" {
		return ""
	}
	want := oauth.NormalizeAudience(s.chatGPTResource)
	for _, a := range ar.GetRequestedAudience() {
		if oauth.NormalizeAudience(a) == want {
			return "ChatGPT"
		}
	}
	return ""
}

// consentClientNameMax caps the client's self-chosen name on the consent
// page, in runes. Registration does not limit it (RFC 7591 sets no bound),
// and an unbounded name could push the Pad identification and the
// workspace list below the fold (TASK-1071).
const consentClientNameMax = 80

// consentWorkspaceSummaryMax is how many workspace names the "All my
// workspaces" line names before "and N more".
const consentWorkspaceSummaryMax = 5

// consentClientName returns name cut to consentClientNameMax runes, with an
// ellipsis when it was cut, and whitespace runs collapsed so a name cannot
// pad itself out with blank lines.
func consentClientName(name string) string {
	name = strings.Join(strings.Fields(name), " ")
	r := []rune(name)
	if len(r) <= consentClientNameMax {
		return name
	}
	return string(r[:consentClientNameMax-1]) + "…"
}

// consentRedirectTarget names where the browser goes after the decision.
// An https or http redirect is named by its host. Any other scheme hands the
// browser to an app, so it is named with the scheme: "claude://oauth", not
// "oauth", which reads as a website. A URI with no host (registration refuses
// one today, but the page must not go quiet if that changes) is named by its
// scheme and path.
func consentRedirectTarget(u *url.URL) string {
	if u == nil {
		return ""
	}
	switch {
	case u.Scheme == "http" || u.Scheme == "https":
		return u.Host
	case u.Host != "":
		return u.Scheme + "://" + u.Host
	case u.Scheme != "":
		return consentClientName(u.Scheme + ":" + u.Opaque + u.Path)
	}
	return ""
}

// consentResourceHost names the Pad instance on the consent page: the host
// of the configured public URL, else the host the request came in on (also
// when the configured URL names an unspecified address like 0.0.0.0, which
// is a bind address and not a name the user would recognize).
func (s *Server) consentResourceHost(r *http.Request) string {
	if s.baseURL != "" {
		if u, err := url.Parse(s.baseURL); err == nil {
			switch u.Hostname() {
			case "", "0.0.0.0", "::":
			default:
				return u.Host
			}
		}
	}
	return r.Host
}

// dedupeStrings returns values with each string once, in first-seen order.
func dedupeStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}
