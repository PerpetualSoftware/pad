package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/secret"
	"github.com/PerpetualSoftware/pad/internal/store"
)

const (
	// passkeyMaxBytes bounds the browser's credential object.
	passkeyMaxBytes = 16 << 10

	passkeyNameMax     = 60
	passkeyNameDefault = "Passkey"

	passkeyRefusedMessage = "That didn't work. Try again, or use a code."
)

// What GET /auth/passkeys answers as "add": whether this session may add a
// passkey now, or what it needs first.
const (
	passkeyAddReady        = "ready"
	passkeyAddStepUp       = "step_up"
	passkeyAddSignInAgain  = "sign_in_again"
	passkeyAddTOTPRequired = "totp_required"
)

// passkeyUser is an account as the WebAuthn library sees it.
type passkeyUser struct {
	user        *models.User
	credentials []webauthn.Credential
}

// WebAuthnID is the account's UUID as bytes: opaque and stable, so a passkey
// made today could later sign in without a typed address.
func (u passkeyUser) WebAuthnID() []byte {
	if id, err := uuid.Parse(u.user.ID); err == nil {
		return id[:]
	}
	return []byte(u.user.ID)
}
func (u passkeyUser) WebAuthnName() string                       { return u.user.Email }
func (u passkeyUser) WebAuthnDisplayName() string                { return u.user.Name }
func (u passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.credentials }

func newPasskeyUser(user *models.User, passkeys []store.Passkey) (passkeyUser, error) {
	u := passkeyUser{user: user}
	for _, p := range passkeys {
		id, err := base64.RawURLEncoding.DecodeString(p.CredentialID)
		if err != nil {
			return u, fmt.Errorf("passkey %s: credential id: %w", p.ID, err)
		}
		key, err := base64.RawURLEncoding.DecodeString(p.PublicKey)
		if err != nil {
			return u, fmt.Errorf("passkey %s: public key: %w", p.ID, err)
		}
		var transports []protocol.AuthenticatorTransport
		if err := json.Unmarshal([]byte(p.Transports), &transports); err != nil {
			return u, fmt.Errorf("passkey %s: transports: %w", p.ID, err)
		}
		u.credentials = append(u.credentials, webauthn.Credential{
			ID:            id,
			PublicKey:     key,
			Transport:     transports,
			Flags:         webauthn.CredentialFlags{BackupEligible: p.BackupEligible, BackupState: p.BackedUp},
			Authenticator: webauthn.Authenticator{SignCount: uint32(p.SignCount)},
		})
	}
	return u, nil
}

// passkeyTransports keeps the transport names WebAuthn defines. The list comes
// from the browser and is stored, so nothing else gets through.
func passkeyTransports(given []protocol.AuthenticatorTransport) string {
	known := []protocol.AuthenticatorTransport{protocol.USB, protocol.NFC, protocol.BLE, protocol.SmartCard, protocol.Hybrid, protocol.Internal}
	kept := []protocol.AuthenticatorTransport{}
	for _, t := range known {
		if slices.Contains(given, t) {
			kept = append(kept, t)
		}
	}
	out, _ := json.Marshal(kept)
	return string(out)
}

// passkeySent reports whether a request carried a passkey. JSON null counts as
// absent.
func passkeySent(raw json.RawMessage) bool { return len(raw) > 0 && string(raw) != "null" }

// passkeyHints asks the browser to lead with the computer's own unlock or the
// password manager rather than a phone.
var passkeyHints = []protocol.PublicKeyCredentialHints{protocol.PublicKeyCredentialHintClientDevice}

// savePasskeyChallenge stores an opened prompt. bind is the sign-in token or
// session id it was opened under; only its hash is kept.
func (s *Server) savePasskeyChallenge(user *models.User, purpose, bind string, session *webauthn.SessionData) error {
	data, err := json.Marshal(session)
	if err != nil {
		return fmt.Errorf("encode passkey session: %w", err)
	}
	return s.store.CreatePasskeyChallenge(store.PasskeyChallenge{
		Hash:            hashHex(session.Challenge),
		UserID:          user.ID,
		Purpose:         purpose,
		BindHash:        hashHex(bind),
		SessionData:     string(data),
		CredentialEpoch: user.CredentialEpoch,
		ExpiresAt:       session.Expires,
	})
}

// spendPasskeyChallenge deletes the prompt the response names and returns what
// it was opened with. ok is false when none matches.
func (s *Server) spendPasskeyChallenge(userID, purpose, bind, challenge string) (session webauthn.SessionData, epoch int64, ok bool, err error) {
	data, epoch, ok, err := s.store.ConsumePasskeyChallenge(hashHex(challenge), userID, purpose, hashHex(bind))
	if err != nil || !ok {
		return session, 0, false, err
	}
	// The library's stored form may change between releases, so a prompt open
	// across an upgrade is refused rather than answered with a 500.
	if json.Unmarshal([]byte(data), &session) != nil {
		return session, 0, false, nil
	}
	// The library checks user verification only when the session asks for it.
	session.UserVerification = protocol.VerificationRequired
	return session, epoch, true, nil
}

// passkeyRequestOptions opens a prompt to use one of the account's passkeys
// and returns the browser's options, or nil when none can be used here.
func (s *Server) passkeyRequestOptions(r *http.Request, user *models.User, purpose, bind string) (*protocol.PublicKeyCredentialRequestOptions, error) {
	rp := s.passkeyRPFor(r)
	if rp == nil {
		return nil, nil
	}
	passkeys, err := s.store.UsablePasskeys(user.ID, rp.id)
	if err != nil || len(passkeys) == 0 {
		return nil, err
	}
	pu, err := newPasskeyUser(user, passkeys)
	if err != nil {
		return nil, err
	}
	assertion, session, err := rp.web.BeginLogin(pu)
	if err != nil {
		return nil, fmt.Errorf("begin passkey prompt: %w", err)
	}
	if err := s.savePasskeyChallenge(user, purpose, bind, session); err != nil {
		return nil, err
	}
	assertion.Response.Hints = passkeyHints
	return &assertion.Response, nil
}

func writePasskeyRequestOptions(w http.ResponseWriter, options *protocol.PublicKeyCredentialRequestOptions) {
	if options == nil {
		writeJSON(w, http.StatusOK, map[string]any{"available": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"available": true, "options": options})
}

// canUsePasskey reports whether the account has a passkey it can use here. A
// failed read is logged and reads as no: the code always works.
func (s *Server) canUsePasskey(r *http.Request, userID string) bool {
	rp := s.passkeyRPFor(r)
	if rp == nil {
		return false
	}
	passkeys, err := s.store.UsablePasskeys(userID, rp.id)
	if err != nil {
		slog.Error("list usable passkeys", "user_id", userID, "error", err)
	}
	return len(passkeys) > 0
}

// offerPasskey reports whether a sign-in just finished with an authenticator
// code should offer a passkey. The CLI and the apps cannot add one.
func (s *Server) offerPasskey(r *http.Request, userID string) bool {
	if isCLIClient(r) || fromNativeShell(r) || s.passkeyRPFor(r) == nil || s.canUsePasskey(r, userID) {
		return false
	}
	declined, err := s.store.PasskeyOfferDeclined(userID)
	if err != nil {
		slog.Error("read passkey offer", "user_id", userID, "error", err)
		return false
	}
	return !declined
}

// logPasskeyRefused is where the reason for a refusal goes. The caller's
// answer never carries it. The library's error names the failed check, not the
// key or the response.
func logPasskeyRefused(userID, purpose, reason string, err error) {
	slog.Warn("passkey refused", "user_id", userID, "purpose", purpose, "reason", reason, "error", err)
}

// writePasskeyRefused is the one answer for every refused passkey. Its body and
// delay do not depend on the reason.
func writePasskeyRefused(w http.ResponseWriter, status int) {
	time.Sleep(500 * time.Millisecond)
	writeError(w, status, "invalid_passkey", passkeyRefusedMessage)
}

// checkPasskey verifies a passkey as user's second factor, beside
// checkSecondFactor for codes. Its tries are charged to the RecoveryCode
// limiter under "pk:"+attemptKey, so failing with a passkey never uses up code
// attempts. The challenge is spent before the signature is checked. purpose
// and bind must be the ones the prompt was opened with. answered is true when
// it already wrote the response (rate limited, or a store error); otherwise
// the caller answers a refusal with writePasskeyRefused.
func (s *Server) checkPasskey(w http.ResponseWriter, user *models.User, attemptKey, purpose, bind string, raw json.RawMessage) (ok, answered bool) {
	if s.rateLimiters != nil && s.rateLimiters.RecoveryCode != nil && !s.rateLimiters.RecoveryCode.allow("pk:"+attemptKey) {
		slog.Warn("rate limited", "user_id", user.ID, "limiter", "passkey")
		writeRateLimitResponse(w, s.rateLimiters.RecoveryCode.config)
		return false, true
	}
	refuse := func(reason string, err error) (bool, bool) {
		logPasskeyRefused(user.ID, purpose, reason, err)
		return false, false
	}
	fail := func(err error) (bool, bool) {
		writeInternalError(w, err)
		return false, true
	}
	rp := s.passkeyRP
	if rp == nil {
		return refuse("passkeys are off", nil)
	}
	if len(raw) > passkeyMaxBytes {
		return refuse("response too large", nil)
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(raw)
	if err != nil {
		return refuse("malformed response", err)
	}
	// The epoch is not compared here: a sign-in is fenced on the epoch of its
	// first factor when the session is minted, and a credential change ends
	// the session the other prompts are bound to.
	session, _, found, err := s.spendPasskeyChallenge(user.ID, purpose, bind, parsed.Response.CollectedClientData.Challenge)
	if err != nil {
		return fail(err)
	}
	if !found {
		return refuse("no matching challenge", nil)
	}
	passkeys, err := s.store.UsablePasskeys(user.ID, rp.id)
	if err != nil {
		return fail(err)
	}
	pu, err := newPasskeyUser(user, passkeys)
	if err != nil {
		return fail(err)
	}
	verified, err := rp.web.ValidateLogin(pu, session, parsed)
	if err != nil {
		return refuse("verification failed", err)
	}
	credentialID := base64.RawURLEncoding.EncodeToString(verified.ID)
	i := slices.IndexFunc(passkeys, func(p store.Passkey) bool { return p.CredentialID == credentialID })
	if i < 0 {
		return refuse("unknown credential", nil)
	}
	used := passkeys[i]
	// A count that did not move can mean a copied hardware key. The library
	// flags it unless both counts are 0, which keys without a counter report.
	// A synced passkey lives on several devices, so its count says nothing.
	if verified.Authenticator.CloneWarning && !used.BackupEligible {
		return refuse("use count did not increase", nil)
	}
	recorded, err := s.store.UsePasskey(used.ID, user.ID, used.SignCount, int64(verified.Authenticator.SignCount), verified.Flags.BackupState)
	if err != nil {
		return fail(err)
	}
	if !recorded {
		return refuse("passkey changed during the check", nil)
	}
	return true, false
}

// allowPasskeyOptions charges one opened prompt, or writes the 429.
func (s *Server) allowPasskeyOptions(w http.ResponseWriter, key string) bool {
	if s.rateLimiters == nil || s.rateLimiters.PasskeyOptions == nil || s.rateLimiters.PasskeyOptions.allow(key) {
		return true
	}
	writeRateLimitResponse(w, s.rateLimiters.PasskeyOptions.config)
	return false
}

// handlePasskeyLoginOptions opens the passkey prompt of a sign-in whose first
// factor passed. Every token that will not do gets one answer, so it says
// nothing about the account.
func (s *Server) handlePasskeyLoginOptions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.refuseCrossSiteSignIn(w, r) {
		return
	}
	var input struct {
		ChallengeToken secret.Secret  `json:"challenge_token"`
		CodeVerifier   *secret.Secret `json:"code_verifier"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "Invalid request body")
		return
	}
	verifier := ""
	if input.CodeVerifier != nil {
		if !isPKCEVerifier(input.CodeVerifier.Reveal()) {
			writeError(w, http.StatusBadRequest, "validation_error", "code_verifier must be 43-128 characters of A-Z a-z 0-9 - . _ ~")
			return
		}
		verifier = input.CodeVerifier.Reveal()
	}
	if input.ChallengeToken.IsZero() {
		writeError(w, http.StatusBadRequest, "validation_error", "challenge_token is required")
		return
	}
	token := input.ChallengeToken.Reveal()
	userID, _, err := validateTwoFAChallengeBound(token, clientIP(r), verifier, s.twoFAChallengeSecret)
	var user *models.User
	if err == nil {
		if user, err = s.store.GetUser(userID); err != nil {
			writeInternalError(w, err)
			return
		}
	}
	if user == nil || !user.TOTPEnabled || user.IsApp() {
		time.Sleep(500 * time.Millisecond)
		writeError(w, http.StatusUnauthorized, "unauthorized", "Invalid or expired 2FA challenge")
		return
	}
	if user.IsDisabled() {
		writeError(w, http.StatusForbidden, "account_disabled", "Your account has been disabled. Contact an administrator.")
		return
	}
	if !s.allowPasskeyOptions(w, "login:"+hashHex(token)) {
		return
	}
	options, err := s.passkeyRequestOptions(r, user, store.PasskeyPurposeLogin, token)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	writePasskeyRequestOptions(w, options)
}

// passkeySession is the caller's session for a passkey door, or writes the
// refusal. API tokens and CLI sessions are refused everywhere, and an app's
// WebView session may only read.
func (s *Server) passkeySession(w http.ResponseWriter, r *http.Request) *store.SessionInfo {
	w.Header().Set("Cache-Control", "no-store")
	var session *store.SessionInfo
	if !isAPITokenAuth(r) {
		if session = s.stepUpSession(w, r); session == nil {
			return nil
		}
	}
	if session == nil || session.Kind != store.SessionKindWeb &&
		(session.Kind != store.SessionKindWebView || r.Method != http.MethodGet) {
		writeError(w, http.StatusForbidden, "session_required", "Passkeys need a signed-in browser session")
		return nil
	}
	return session
}

// passkeyAddState says whether session may add a passkey now. Signing in after
// TOTP was turned on is asked for because an older session can step up with an
// emailed code, which is not the second factor.
func (s *Server) passkeyAddState(session *store.SessionInfo) string {
	user := session.User
	if !user.TOTPEnabled {
		return passkeyAddTOTPRequired
	}
	if factor, _ := s.stepUpFactor(user, session); factor != "totp" {
		return passkeyAddSignInAgain
	}
	if session.StepUpUntil != nil && session.StepUpUntil.After(time.Now()) {
		return passkeyAddReady
	}
	if session.SignInStamp != nil {
		if age := time.Since(*session.SignInStamp); age >= 0 && age <= keyMintStepUpWindow {
			return passkeyAddReady
		}
	}
	return passkeyAddStepUp
}

// requireFreshSecondFactor gates adding a passkey: a browser session that gave
// its second factor in the last 10 minutes.
//
// A session's sign-in time proves the second factor only because no door mints
// a session without it while 2FA is on. A new sign-in door has to keep that
// true.
func (s *Server) requireFreshSecondFactor(w http.ResponseWriter, r *http.Request) *store.SessionInfo {
	session := s.passkeySession(w, r)
	if session == nil {
		return nil
	}
	switch s.passkeyAddState(session) {
	case passkeyAddReady:
		return session
	case passkeyAddTOTPRequired:
		writeError(w, http.StatusConflict, "totp_required", "Turn on two-factor authentication before adding a passkey")
	case passkeyAddSignInAgain:
		writeError(w, http.StatusForbidden, "reauth_required", "Sign in again to add a passkey")
	default:
		writeError(w, http.StatusForbidden, "step_up_required", "Verify your identity, then retry within 10 minutes")
	}
	return nil
}

// passkeyJSON is one passkey as the API shows it.
type passkeyJSON struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	Usable     bool       `json:"usable"`
	RPID       string     `json:"rp_id"`
}

func passkeyView(rp *passkeyRP, p store.Passkey) passkeyJSON {
	return passkeyJSON{p.ID, p.Name, p.CreatedAt, p.LastUsedAt, p.Live && rp != nil && rp.id == p.RPID, p.RPID}
}

func (s *Server) handleListPasskeys(w http.ResponseWriter, r *http.Request) {
	session := s.passkeySession(w, r)
	if session == nil {
		return
	}
	passkeys, err := s.store.ListPasskeys(session.User.ID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	rp := s.passkeyRPFor(r)
	out := struct {
		Available bool          `json:"available"`
		Origin    string        `json:"origin"`
		Add       string        `json:"add"`
		Passkeys  []passkeyJSON `json:"passkeys"`
	}{Available: rp != nil, Add: s.passkeyAddState(session), Passkeys: []passkeyJSON{}}
	// Named even to a page it does not cover, so the page can say which does.
	if s.passkeyRP != nil {
		out.Origin = s.passkeyRP.origin
	}
	for _, p := range passkeys {
		out.Passkeys = append(out.Passkeys, passkeyView(rp, p))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handlePasskeyAddOptions(w http.ResponseWriter, r *http.Request) {
	session := s.requireFreshSecondFactor(w, r)
	if session == nil {
		return
	}
	user := session.User
	rp := s.passkeyRPFor(r)
	if rp == nil {
		writeError(w, http.StatusConflict, "passkeys_unavailable", "Passkeys are not available at this address")
		return
	}
	if !s.allowPasskeyOptions(w, "user:"+user.ID) {
		return
	}
	held, err := s.store.ListPasskeys(user.ID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if len(held) >= store.MaxPasskeys {
		writePasskeyLimit(w)
		return
	}
	// The browser skips a device or password manager that already holds one.
	pu, err := newPasskeyUser(user, slices.DeleteFunc(held, func(p store.Passkey) bool { return p.RPID != rp.id }))
	if err != nil {
		writeInternalError(w, err)
		return
	}
	creation, state, err := rp.web.BeginRegistration(pu,
		webauthn.WithCredentialParameters(webauthn.CredentialParametersRecommendedL3()),
		webauthn.WithExclusions(webauthn.Credentials(pu.credentials).CredentialDescriptors()))
	if err != nil {
		writeInternalError(w, fmt.Errorf("begin adding passkey: %w", err))
		return
	}
	// Set after the fact: given as an option, this hint makes the library limit
	// the prompt to the computer itself, which shuts out password managers and
	// hardware keys.
	creation.Response.Hints = passkeyHints
	if err := s.savePasskeyChallenge(user, store.PasskeyPurposeRegister, session.ID, state); err != nil {
		writeInternalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"options": creation.Response})
}

func writePasskeyLimit(w http.ResponseWriter) {
	writeError(w, http.StatusConflict, "passkey_limit",
		fmt.Sprintf("You have %d passkeys. Remove one to add another.", store.MaxPasskeys))
}

// passkeyName trims a name to passkeyNameMax characters. Empty becomes
// passkeyNameDefault; ok is false when it holds a control character.
func passkeyName(raw string) (name string, ok bool) {
	name = strings.TrimSpace(raw)
	if strings.ContainsFunc(name, unicode.IsControl) {
		return "", false
	}
	if runes := []rune(name); len(runes) > passkeyNameMax {
		name = strings.TrimSpace(string(runes[:passkeyNameMax]))
	}
	if name == "" {
		name = passkeyNameDefault
	}
	return name, true
}

// handleAddPasskey finishes adding a passkey. It does not ask for a fresh
// second factor again: the challenge, opened by this session at most 5 minutes
// ago, is the proof.
func (s *Server) handleAddPasskey(w http.ResponseWriter, r *http.Request) {
	session := s.passkeySession(w, r)
	if session == nil {
		return
	}
	var input struct {
		Credential json.RawMessage `json:"credential"`
		Name       string          `json:"name"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "Invalid request body")
		return
	}
	if !passkeySent(input.Credential) {
		writeError(w, http.StatusBadRequest, "validation_error", "credential is required")
		return
	}
	name, ok := passkeyName(input.Name)
	if !ok {
		writeError(w, http.StatusBadRequest, "validation_error", "name must not contain control characters")
		return
	}
	user := session.User
	refuse := func(reason string, err error) {
		logPasskeyRefused(user.ID, store.PasskeyPurposeRegister, reason, err)
		writePasskeyRefused(w, http.StatusBadRequest)
	}
	rp := s.passkeyRP
	if rp == nil {
		refuse("passkeys are off", nil)
		return
	}
	if len(input.Credential) > passkeyMaxBytes {
		refuse("response too large", nil)
		return
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(input.Credential)
	if err != nil {
		refuse("malformed response", err)
		return
	}
	state, epoch, found, err := s.spendPasskeyChallenge(user.ID, store.PasskeyPurposeRegister, session.ID, parsed.Response.CollectedClientData.Challenge)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if !found {
		refuse("no matching challenge", nil)
		return
	}
	created, err := rp.web.CreateCredential(passkeyUser{user: user}, state, parsed)
	if err != nil {
		refuse("verification failed", err)
		return
	}
	added, err := s.store.AddPasskey(store.Passkey{
		UserID:         user.ID,
		RPID:           state.RelyingPartyID,
		CredentialID:   base64.RawURLEncoding.EncodeToString(created.ID),
		PublicKey:      base64.RawURLEncoding.EncodeToString(created.PublicKey),
		SignCount:      int64(created.Authenticator.SignCount),
		BackupEligible: created.Flags.BackupEligible,
		BackedUp:       created.Flags.BackupState,
		Transports:     passkeyTransports(created.Transport),
		Name:           name,
	}, session.ID, epoch)
	switch {
	case errors.Is(err, store.ErrPasskeyLimit):
		writePasskeyLimit(w)
		return
	case errors.Is(err, store.ErrPasskeyRefused):
		refuse("account changed, or credential already registered", err)
		return
	case err != nil:
		writeInternalError(w, err)
		return
	}
	s.logAuditEvent(models.ActionPasskeyAdded, r, "")
	s.sendPasskeyAddedNotice(user, added.CreatedAt)
	writeJSON(w, http.StatusCreated, passkeyView(s.passkeyRPFor(r), *added))
}

// sendPasskeyAddedNotice emails the account's owner, as
// sendProviderLinkedNotice does for a linked provider.
func (s *Server) sendPasskeyAddedNotice(user *models.User, at time.Time) {
	if s.email == nil {
		slog.Info("passkey added; no email configured for the notice", "user_id", user.ID)
		return
	}
	to, name, userID := user.Email, user.Name, user.ID
	s.goAsync(func() {
		if err := s.email.SendPasskeyAdded(context.Background(), to, name, at); err != nil {
			slog.Error("failed to send passkey-added notice", "error", err, "user_id", userID)
		}
	})
}

// handlePasskeyVerifyOptions opens a passkey prompt for a signed-in session:
// to step up, or to turn TOTP off on an account with no password.
func (s *Server) handlePasskeyVerifyOptions(w http.ResponseWriter, r *http.Request) {
	session := s.passkeySession(w, r)
	if session == nil {
		return
	}
	var input struct {
		Purpose string `json:"purpose"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "Invalid request body")
		return
	}
	user := session.User
	var allowed bool
	switch input.Purpose {
	case store.PasskeyPurposeStepUp:
		factor, _ := s.stepUpFactor(user, session)
		allowed = factor == "totp"
	case store.PasskeyPurposeTOTPDisable:
		allowed = !user.HasPassword()
	default:
		writeError(w, http.StatusBadRequest, "validation_error", "purpose must be step_up or totp_disable")
		return
	}
	if !s.allowPasskeyOptions(w, "user:"+user.ID) {
		return
	}
	if !allowed {
		writePasskeyRequestOptions(w, nil)
		return
	}
	options, err := s.passkeyRequestOptions(r, user, input.Purpose, session.ID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	writePasskeyRequestOptions(w, options)
}

// writePasskeyNotFound answers an unknown id and another account's alike.
func writePasskeyNotFound(w http.ResponseWriter) {
	writeError(w, http.StatusNotFound, "not_found", "Passkey not found")
}

func (s *Server) handleRenamePasskey(w http.ResponseWriter, r *http.Request) {
	session := s.passkeySession(w, r)
	if session == nil {
		return
	}
	var input struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "Invalid request body")
		return
	}
	name, ok := passkeyName(input.Name)
	if !ok {
		writeError(w, http.StatusBadRequest, "validation_error", "name must not contain control characters")
		return
	}
	id := chi.URLParam(r, "passkeyID")
	found, err := s.store.RenamePasskey(session.User.ID, id, name)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	var passkeys []store.Passkey
	if found {
		if passkeys, err = s.store.ListPasskeys(session.User.ID); err != nil {
			writeInternalError(w, err)
			return
		}
	}
	i := slices.IndexFunc(passkeys, func(p store.Passkey) bool { return p.ID == id })
	if i < 0 {
		writePasskeyNotFound(w)
		return
	}
	writeJSON(w, http.StatusOK, passkeyView(s.passkeyRPFor(r), passkeys[i]))
}

// handleDeletePasskey needs no fresh second factor: the code stays, and someone
// who lost a device should be able to act at once.
func (s *Server) handleDeletePasskey(w http.ResponseWriter, r *http.Request) {
	session := s.passkeySession(w, r)
	if session == nil {
		return
	}
	found, err := s.store.DeletePasskey(session.User.ID, chi.URLParam(r, "passkeyID"))
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if !found {
		writePasskeyNotFound(w)
		return
	}
	s.logAuditEvent(models.ActionPasskeyRemoved, r, "")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeclinePasskeyOffer(w http.ResponseWriter, r *http.Request) {
	session := s.passkeySession(w, r)
	if session == nil {
		return
	}
	if err := s.store.DeclinePasskeyOffer(session.User.ID); err != nil {
		writeInternalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// accountExportPasskey is one passkey in the account export. The key itself is
// useless to the reader and is left out.
type accountExportPasskey struct {
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

func (s *Server) accountExportPasskeys(userID string) ([]accountExportPasskey, error) {
	passkeys, err := s.store.ListPasskeys(userID)
	if err != nil {
		return nil, err
	}
	out := make([]accountExportPasskey, 0, len(passkeys))
	for _, p := range passkeys {
		out = append(out, accountExportPasskey{p.Name, p.CreatedAt, p.LastUsedAt})
	}
	return out, nil
}
