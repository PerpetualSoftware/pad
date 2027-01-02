package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"

	"github.com/PerpetualSoftware/pad/internal/email"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/secret"
	"github.com/PerpetualSoftware/pad/internal/store"
)

const (
	// totpIssuer is the issuer name shown in authenticator apps.
	totpIssuer = "Pad"

	// recoveryCodeCount is the number of recovery codes generated.
	recoveryCodeCount = 8

	// totpPeriod is the TOTP time-step length in seconds. Matches the period
	// baked into totp.Validate (Google-Authenticator compatible) and is used
	// to derive the step a code matched for single-use enforcement (BUG-2054).
	totpPeriod = 30
)

// deriveTOTPStep returns the TOTP time-step whose generated code equals
// passcode, searching the same ±1 skew window totp.Validate accepts (in the
// library's search order: current, +1, -1). The bool is false if no step in
// the window matches — which shouldn't happen once totp.Validate has already
// returned true, but if it does the caller MUST refuse rather than risk
// accepting a replay it can't pin to a step. See BUG-2054.
func deriveTOTPStep(passcode, secret string, t time.Time) (int64, bool) {
	current := t.Unix() / totpPeriod
	for _, step := range []int64{current, current + 1, current - 1} {
		code, err := totp.GenerateCodeCustom(secret, time.Unix(step*totpPeriod, 0).UTC(), totp.ValidateOpts{
			Period:    totpPeriod,
			Digits:    otp.DigitsSix,
			Algorithm: otp.AlgorithmSHA1,
		})
		if err != nil {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(code), []byte(passcode)) == 1 {
			return step, true
		}
	}
	return 0, false
}

// handleTOTPSetup generates a TOTP secret and returns the provisioning URI
// for the user to scan with their authenticator app. The secret is stored
// but 2FA is not enabled until verified via /auth/2fa/verify.
func (s *Server) handleTOTPSetup(w http.ResponseWriter, r *http.Request) {
	if isAPITokenAuth(r) {
		writeError(w, http.StatusForbidden, "forbidden", "2FA management requires an interactive session, not an API token")
		return
	}

	user := currentUser(r)
	if user == nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Not logged in")
		return
	}

	if user.TOTPEnabled {
		writeError(w, http.StatusConflict, "conflict", "2FA is already enabled. Disable it first to reconfigure.")
		return
	}

	if !s.requireTOTPEnrolStepUp(w, r, user) {
		return
	}

	// Generate TOTP key
	key, err := totp.Generate(totp.GenerateOpts{
		Issuer:      totpIssuer,
		AccountName: user.Email,
	})
	if err != nil {
		writeInternalError(w, fmt.Errorf("generate totp key: %w", err))
		return
	}

	// Store the secret (not yet enabled)
	if err := s.store.SetTOTPSecret(user.ID, key.Secret()); err != nil {
		if errors.Is(err, store.ErrTOTPAlreadyEnabled) {
			writeError(w, http.StatusConflict, "conflict", "2FA is already enabled. Disable it first to reconfigure.")
			return
		}
		writeInternalError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"secret": key.Secret(),
		"url":    key.URL(),
	})
}

// handleTOTPVerify verifies a TOTP code against the provided secret and
// enables 2FA if valid. The secret must match the one stored in the database
// (set during setup) to prevent TOCTOU races. Returns recovery codes.
func (s *Server) handleTOTPVerify(w http.ResponseWriter, r *http.Request) {
	if isAPITokenAuth(r) {
		writeError(w, http.StatusForbidden, "forbidden", "2FA management requires an interactive session, not an API token")
		return
	}

	user := currentUser(r)
	if user == nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Not logged in")
		return
	}

	if user.TOTPEnabled {
		writeError(w, http.StatusConflict, "conflict", "2FA is already enabled")
		return
	}

	if !s.requireTOTPEnrolStepUp(w, r, user) {
		return
	}

	var input struct {
		Code   secret.Secret `json:"code"`
		Secret secret.Secret `json:"secret"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "Invalid request body")
		return
	}

	input.Code = secret.New(strings.TrimSpace(input.Code.Reveal()))
	input.Secret = secret.New(strings.TrimSpace(input.Secret.Reveal()))

	if input.Code.IsZero() {
		writeError(w, http.StatusBadRequest, "validation_error", "TOTP code is required")
		return
	}
	if input.Secret.IsZero() {
		writeError(w, http.StatusBadRequest, "validation_error", "Secret is required (from /auth/2fa/setup)")
		return
	}

	// Validate the code against the secret the client has
	if !totp.Validate(input.Code.Reveal(), input.Secret.Reveal()) {
		writeError(w, http.StatusUnauthorized, "invalid_code", "Invalid TOTP code. Please try again.")
		return
	}

	// Generate recovery codes (plaintext for the user, hashed for storage)
	codes, err := generateRecoveryCodes(recoveryCodeCount)
	if err != nil {
		writeInternalError(w, fmt.Errorf("generate recovery codes: %w", err))
		return
	}
	hashedCodes := hashRecoveryCodes(codes)

	// Atomically enable 2FA only if the DB secret still matches (prevents TOCTOU race)
	if err := s.store.EnableTOTP(user.ID, input.Secret.Reveal(), strings.Join(hashedCodes, "\n")); err != nil {
		writeError(w, http.StatusConflict, "conflict", "TOTP secret changed during verification. Please run setup again.")
		return
	}

	s.logAuditEvent(models.ActionTOTPEnabled, r, "")

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"enabled":        true,
		"recovery_codes": codes,
	})
}

// handleTOTPDisableEmail emails the code that stands in for lost codes when an
// account with a password turns 2FA off. It grants no step-up.
func (s *Server) handleTOTPDisableEmail(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !requireInteractiveSession(w, r) {
		return
	}
	session := s.stepUpSession(w, r)
	if session == nil {
		return
	}
	if !session.User.TOTPEnabled {
		writeError(w, http.StatusBadRequest, "bad_request", "2FA is not enabled")
		return
	}
	if !session.User.HasPassword() {
		writeError(w, http.StatusConflict, "no_password",
			"This account has no password: turn 2FA off with a code from your authenticator app, a recovery code or a passkey")
		return
	}
	sender := s.email
	if sender == nil {
		writeError(w, http.StatusConflict, "email_not_configured", "This server sends no email")
		return
	}
	s.sendStepUpCode(w, r, session, store.StepUpCodePurposeTOTPDisable, sender.SendTwoFactorOffCode)
}

// totpDisableInput is the body of POST /auth/2fa/disable: the password, where
// the account has one, and one second proof.
type totpDisableInput struct {
	Password     secret.Secret   `json:"password"`
	Code         secret.Secret   `json:"code"`
	RecoveryCode secret.Secret   `json:"recovery_code"`
	Passkey      json.RawMessage `json:"passkey"`
	// EmailCode is a code from /auth/2fa/disable-email.
	EmailCode secret.Secret `json:"email_code"`
	// LostCodes says there is no code to give, on a server that sends no email.
	LostCodes bool `json:"lost_codes"`
}

// problem says what is wrong with the body for this account, or "" when it can
// be checked. canEmail is whether the server has a mail sender.
func (in *totpDisableInput) problem(hasPassword, canEmail bool) string {
	withPasskey := passkeySent(in.Passkey)
	if !hasPassword {
		switch {
		case !in.EmailCode.IsZero() || in.LostCodes:
			return "This account has no password: turn 2FA off with a code from your authenticator app, a recovery code or a passkey"
		case withPasskey && (!in.Code.IsZero() || !in.RecoveryCode.IsZero()):
			return passkeyOrCodeMessage
		case !withPasskey && in.Code.IsZero() && in.RecoveryCode.IsZero():
			return "This account has no password: enter a code from your authenticator app, or a recovery code, to disable 2FA"
		}
		return ""
	}
	if in.Password.IsZero() {
		return "Password is required to disable 2FA"
	}
	proofs := 0
	for _, sent := range []bool{!in.Code.IsZero(), !in.RecoveryCode.IsZero(), withPasskey, !in.EmailCode.IsZero(), in.LostCodes} {
		if sent {
			proofs++
		}
	}
	switch {
	case proofs == 0 && canEmail:
		return "Also give a code from your authenticator app, a recovery code or a passkey. If you lost your codes, ask for a code by email and send it as email_code"
	case proofs == 0:
		return "Also give a code from your authenticator app, a recovery code or a passkey. If you lost your codes, say so with lost_codes"
	case proofs > 1:
		return "Send one of code, recovery_code, passkey, email_code and lost_codes, not several"
	case in.LostCodes && canEmail:
		return "This server can email you a code: ask for one and send it as email_code"
	}
	return ""
}

// handleTOTPDisable turns 2FA off for the current user. An account with a
// password gives the password and one of: a code, a recovery code, a passkey
// or an emailed code. Where the server sends no email, lost_codes lets the
// password stand alone. An account without a password (TASK-2190) gives a code,
// a recovery code or a passkey.
//
// The body's shape is checked before anything is charged or spent, and the
// password before the second proof, so a wrong password spends no recovery
// code, passkey challenge or email-code try.
func (s *Server) handleTOTPDisable(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if isAPITokenAuth(r) {
		writeError(w, http.StatusForbidden, "forbidden", "2FA management requires an interactive session, not an API token")
		return
	}

	user := currentUser(r)
	if user == nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Not logged in")
		return
	}

	if !user.TOTPEnabled {
		writeError(w, http.StatusBadRequest, "bad_request", "2FA is not enabled")
		return
	}

	var input totpDisableInput
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "Invalid request body")
		return
	}
	input.Code = secret.New(strings.TrimSpace(input.Code.Reveal()))
	input.RecoveryCode = secret.New(strings.TrimSpace(input.RecoveryCode.Reveal()))
	input.EmailCode = secret.New(strings.TrimSpace(input.EmailCode.Reveal()))
	// Read once: the admin settings can change the sender during the request.
	sender := s.email
	if problem := input.problem(user.HasPassword(), sender != nil); problem != "" {
		writeError(w, http.StatusBadRequest, "validation_error", problem)
		return
	}

	// Both are bound to the session, which may refuse: before the password try
	// is charged.
	var session *store.SessionInfo
	if passkeySent(input.Passkey) {
		if session = s.passkeySession(w, r); session == nil {
			return
		}
	} else if !input.EmailCode.IsZero() {
		if session = s.stepUpSession(w, r); session == nil {
			return
		}
	}

	if user.HasPassword() {
		if !s.allowPasswordTry(w, user.ID) {
			return
		}
		valid, err := s.store.ValidatePassword(user.Email, input.Password.Reveal())
		if err != nil {
			writeInternalError(w, err)
			return
		}
		if valid == nil {
			time.Sleep(500 * time.Millisecond)
			writeError(w, http.StatusForbidden, "invalid_password", "Incorrect password")
			return
		}
	}

	factor, ok := s.checkTOTPDisableProof(w, user, session, &input)
	if !ok {
		return
	}

	if err := s.store.DisableTOTP(user.ID); err != nil {
		writeInternalError(w, err)
		return
	}

	s.logAuditEvent(models.ActionTOTPDisabled, r, auditMeta(map[string]string{"factor": factor}))
	s.sendTwoFactorOffNotice(sender, user, time.Now())

	// Disabling 2FA weakens the account's auth surface — rotate every
	// other session the same way we do for password changes. Otherwise
	// a cookie captured while 2FA was on keeps its privileges after 2FA
	// comes off.
	token, ok := s.rotateSessionsAfterCredentialChange(w, r, user)
	if !ok {
		return
	}

	// Include the fresh token for Bearer-only callers (CLI/API).
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"enabled": false,
		"token":   token,
	})
}

// checkTOTPDisableProof checks the second proof of a body that passed
// problem, and names it for the audit log. ok is false when it wrote the
// refusal. session is the caller's, for a passkey or an emailed code.
func (s *Server) checkTOTPDisableProof(w http.ResponseWriter, user *models.User, session *store.SessionInfo, input *totpDisableInput) (factor string, ok bool) {
	switch {
	case passkeySent(input.Passkey):
		ok, answered := s.checkPasskey(w, user, "user:"+user.ID, store.PasskeyPurposeTOTPDisable, session.ID, input.Passkey)
		if !ok && !answered {
			writePasskeyRefused(w, http.StatusForbidden)
		}
		return "passkey", ok
	case !input.EmailCode.IsZero():
		verified, err := s.store.VerifyStepUpCode(user.ID, session.ID, store.StepUpCodePurposeTOTPDisable, input.EmailCode.Reveal())
		if err != nil {
			writeInternalError(w, err)
			return "", false
		}
		factor = "email_code"
		if !verified {
			factor = ""
		}
	case input.LostCodes:
		return "password_only", true
	default:
		// Login's own check: the same limiter, counted per user, and the same
		// single-use claim.
		verification, answered := s.checkSecondFactor(w, user, "user:"+user.ID, input.Code.Reveal(), input.RecoveryCode.Reveal())
		if answered {
			return "", false
		}
		factor = verification
		if verification == "verified" {
			factor = "code"
		}
	}
	if factor == "" {
		time.Sleep(500 * time.Millisecond)
		writeError(w, http.StatusForbidden, "invalid_code", "Invalid verification code")
		return "", false
	}
	return factor, true
}

// sendTwoFactorOffNotice emails the account's owner, as
// sendPasskeyAddedNotice does for an added passkey.
func (s *Server) sendTwoFactorOffNotice(sender *email.Sender, user *models.User, at time.Time) {
	if sender == nil {
		slog.Info("2FA turned off; no email configured for the notice", "user_id", user.ID)
		return
	}
	to, name, userID := user.Email, user.Name, user.ID
	s.goAsync(func() {
		if err := sender.SendTwoFactorOff(context.Background(), to, name, at); err != nil {
			slog.Error("failed to send 2FA-off notice", "error", err, "user_id", userID)
		}
	})
}

// handleTOTPLoginVerify completes a login that requires 2FA verification.
// Requires a valid challenge token (from the login response) plus a TOTP
// code, a recovery code or a passkey. The challenge token is HMAC-signed, bound to the
// caller's IP or to a PKCE challenge (TASK-4137), and short-lived.
func (s *Server) handleTOTPLoginVerify(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.refuseCrossSiteSignIn(w, r) { // BUG-3350, as handleLogin
		return
	}
	var input struct {
		ChallengeToken secret.Secret `json:"challenge_token"`
		Code           secret.Secret `json:"code"`
		RecoveryCode   secret.Secret `json:"recovery_code"`
		// Passkey is the browser's answer to 2fa/passkey-options, in place of
		// a code.
		Passkey json.RawMessage `json:"passkey"`
		// CodeVerifier completes a challenge bound to a PKCE S256 challenge
		// (oauth-login's two_factor_pkce_challenge, TASK-4137).
		CodeVerifier *secret.Secret `json:"code_verifier"`
		// LinkPending: as on login (TASK-4745).
		LinkPending bool `json:"link_pending"`
		// PendingLinkToken: body-supplied pending-link token for native
		// clients; takes precedence over the cookie when present.
		PendingLinkToken secret.Secret `json:"pending_link_token"`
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

	input.Code = secret.New(strings.TrimSpace(input.Code.Reveal()))
	input.RecoveryCode = secret.New(strings.TrimSpace(input.RecoveryCode.Reveal()))

	withPasskey := passkeySent(input.Passkey)
	if withPasskey && (!input.Code.IsZero() || !input.RecoveryCode.IsZero()) {
		writeError(w, http.StatusBadRequest, "validation_error", passkeyOrCodeMessage)
		return
	}
	if !withPasskey && input.Code.IsZero() && input.RecoveryCode.IsZero() {
		writeError(w, http.StatusBadRequest, "validation_error", "A TOTP code or recovery code is required")
		return
	}

	// Validate the challenge token (proves the first factor passed; checks its
	// IP or PKCE binding and expiry)
	userID, challengeEpoch, err := validateTwoFAChallengeBound(input.ChallengeToken.Reveal(), clientIP(r), verifier, s.twoFAChallengeSecret)
	if err != nil {
		time.Sleep(500 * time.Millisecond)
		writeError(w, http.StatusUnauthorized, "unauthorized", "Invalid or expired 2FA challenge")
		return
	}

	user, err := s.store.GetUser(userID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	// A bot gets the no-such-account answer, before its code is checked
	// (TASK-3392).
	if user == nil || !user.TOTPEnabled || user.IsApp() {
		time.Sleep(500 * time.Millisecond)
		writeError(w, http.StatusUnauthorized, "unauthorized", "Invalid 2FA verification")
		return
	}
	// A challenge issued before a disable mints nothing after it (BUG-3349).
	if user.IsDisabled() {
		writeError(w, http.StatusForbidden, "account_disabled", "Your account has been disabled. Contact an administrator.")
		return
	}

	// Keyed on the challenge (hashed, so the limiter map never holds the raw
	// HMAC token): a captured challenge is not a license to grind codes.
	ch := sha256.Sum256([]byte(input.ChallengeToken.Reveal()))
	attemptKey := hex.EncodeToString(ch[:])
	var verification string
	var answered bool
	if withPasskey {
		var ok bool
		ok, answered = s.checkPasskey(w, user, attemptKey, store.PasskeyPurposeLogin, input.ChallengeToken.Reveal(), input.Passkey)
		if !ok && !answered {
			writePasskeyRefused(w, http.StatusUnauthorized)
			return
		}
		verification = "passkey"
	} else {
		verification, answered = s.checkSecondFactor(w, user, attemptKey, input.Code.Reveal(), input.RecoveryCode.Reveal())
	}
	if answered {
		return
	}

	if verification == "" {
		time.Sleep(500 * time.Millisecond)
		writeError(w, http.StatusUnauthorized, "invalid_code", "Invalid verification code")
		return
	}

	// Create full session, fenced on the credential epoch the FIRST factor
	// was checked under (BUG-3382): a password reset or account claim since
	// then makes this challenge mint nothing.
	if challengeEpoch >= 0 {
		user.CredentialEpoch = challengeEpoch
	}
	token, err := s.createAuthSession(w, r, user, webSessionTTL)
	if err != nil {
		return
	}

	s.logAuditEventForUser(models.ActionLogin, r, user.ID, auditMeta(map[string]string{"email": user.Email, "2fa": verification}))

	resp := map[string]interface{}{
		"user":  sessionUserPayload(user),
		"token": token,
	}
	// "verified" is an authenticator code. A recovery code often means a lost
	// device, which is no moment for an offer.
	if verification == "verified" && s.offerPasskey(r, user.ID) {
		resp["passkey_offer"] = true
	}
	if pl := s.completePendingLinkFor(w, r, user, input.PendingLinkToken, input.LinkPending); pl != nil {
		resp["pending_link"] = pl
	}
	writeJSON(w, http.StatusOK, resp)
}

// passkeyOrCodeMessage refuses a request that carries both proofs, before
// either is charged or spent.
const passkeyOrCodeMessage = "Send a passkey or a code, not both"

// checkSecondFactor verifies a TOTP code, or failing that a recovery code,
// for user, the way login does. Every door that accepts a code uses
// it, so none has an attempt path of its own (TASK-2190):
//   - each branch is charged against the RecoveryCode limiter (6 an hour) under
//     "totp:"+attemptKey and "rc:"+attemptKey before it is checked;
//   - a TOTP code is single-use: the step it matched is claimed (BUG-2054), so
//     a replay reads as an invalid code;
//   - a recovery code is consumed when it matches.
//
// attemptKey names whose attempts are counted: login passes its challenge
// (hashed), a door behind a session passes "user:"+id, so a stolen session
// gets the same six tries an hour as a stolen challenge.
//
// The TOTP secret is not on user: it is loaded by TOTPSecretForVerify after the
// limiter charge (BUG-4019). A secret that will not decrypt answers a TOTP code
// with 500 and logs once. A request carrying only a recovery code still works,
// since that branch does not need the secret; one carrying both is answered by
// the TOTP branch first, so it gets the 500.
// answered is true when it already wrote the response (rate limited, or a store
// error). On success verification is the login audit value for the factor
// consumed. A wrong, replayed or missing code returns an empty string.
func (s *Server) checkSecondFactor(w http.ResponseWriter, user *models.User, attemptKey, code, recoveryCode string) (verification string, answered bool) {
	// Try TOTP code first
	if code != "" {
		if s.rateLimiters != nil && s.rateLimiters.RecoveryCode != nil {
			if !s.rateLimiters.RecoveryCode.allow("totp:" + attemptKey) {
				slog.Warn("rate limited", "user_id", user.ID, "limiter", "totp")
				writeRateLimitResponse(w, s.rateLimiters.RecoveryCode.config)
				return "", true
			}
		}
		// This is the check's one read of the secret, after the limiter charge:
		// a user row no longer carries it, so a secret that will not decrypt
		// fails this check alone (BUG-4019). No secret means this branch cannot
		// verify (the recovery branch below still can); any other error fails
		// closed, and is logged once, without secret material. writeError, not
		// writeInternalError, which would log the same error a second time.
		secret, err := s.store.TOTPSecretForVerify(user.ID)
		if err != nil && !errors.Is(err, store.ErrNoTOTPSecret) {
			slog.Error("load totp secret for second factor", "user_id", user.ID, "error", err)
			// Logged once, above, with the user id (BUG-4019): the helpers
			// would log it a second time, so a busy database is answered here.
			if store.IsDBRetryable(err) {
				writeBusy(w, err, false)
				return "", true
			}
			// 500: not a bound (an undecryptable or unreadable secret); IsDBBusy is answered above.
			writeError(w, http.StatusInternalServerError, "internal_error", "An internal error occurred")
			return "", true
		}
		// 2FA on with no secret behind it (an emptied column) cannot verify a
		// code, so the user is held to recovery codes; say so to the operator,
		// with the user id only (BUG-4019 r2). user.TOTPEnabled is the request's
		// snapshot, and a disable landing since then also reads as no secret, so
		// the message claims only what is true now: there was nothing to verify
		// against (BUG-4019 r3).
		if err != nil && user.TOTPEnabled {
			slog.Warn("no totp secret to verify a code against", "user_id", user.ID)
		}
		if err == nil {
			// Capture the clock ONCE so validation and step derivation agree on the
			// window. totp.Validate reads its own time.Now(); if a boundary crosses
			// between it and deriveTOTPStep, a code valid under one clock could
			// derive to a step outside the other's ±1 window and be spuriously
			// rejected. ValidateCustom with the same `now` + the opts Validate bakes
			// in (period 30, skew 1, SHA1, 6 digits) closes that race.
			now := time.Now().UTC()
			valid, _ := totp.ValidateCustom(code, secret, now, totp.ValidateOpts{
				Period:    totpPeriod,
				Skew:      1,
				Digits:    otp.DigitsSix,
				Algorithm: otp.AlgorithmSHA1,
			})
			if valid {
				// Single-use enforcement (BUG-2054): a valid TOTP code is otherwise
				// replayable within its ~30s window (plus skew). Derive the step
				// the code actually matched and atomically claim it; a step already
				// consumed means this is a replay. Let it fall through like
				// any other invalid code.
				if step, ok := deriveTOTPStep(code, secret, now); ok {
					consumed, err := s.store.ConsumeTOTPStep(user.ID, secret, step)
					if err != nil {
						writeInternalError(w, err)
						return "", true
					}
					if consumed {
						return "verified", false
					}
				}
			}
		}
	}

	// Try recovery code (hashed comparison), rate-limited the same way. 6
	// tries is enough for a legitimate user who mistypes a dash or two;
	// anything more than that is almost certainly automation.
	if recoveryCode != "" {
		if s.rateLimiters != nil && s.rateLimiters.RecoveryCode != nil {
			if !s.rateLimiters.RecoveryCode.allow("rc:" + attemptKey) {
				slog.Warn("rate limited", "user_id", user.ID, "limiter", "recovery_code")
				writeRateLimitResponse(w, s.rateLimiters.RecoveryCode.config)
				return "", true
			}
		}
		// Normalize so users can type/paste codes however they were
		// displayed: generated codes (post-TASK-658) are uppercase
		// base32 [A-Z2-7] with no separators, but mobile keyboards
		// default to lowercase, and some people paste codes wrapped
		// with dashes or spaces. Strip those and uppercase before
		// hashing.
		normalized := normalizeRecoveryCode(recoveryCode)
		consumed, err := s.store.ConsumeRecoveryCode(user.ID, normalized)
		if err != nil {
			writeInternalError(w, err)
			return "", true
		}
		if !consumed {
			// Legacy-code fallback: pre-TASK-658 codes were generated
			// with hex.EncodeToString (lowercase). Uppercasing them as
			// part of normalization changes the SHA-256 and locks out
			// users whose stored hash is of the lowercase form. Retry
			// with the whitespace-trimmed raw input (no case change)
			// so the original lowercase hex still validates. Doesn't
			// cost an extra rate-limit slot — the Allow() above has
			// already charged this attempt.
			trimmed := strings.TrimSpace(recoveryCode)
			if trimmed != "" && trimmed != normalized {
				consumed, err = s.store.ConsumeRecoveryCode(user.ID, trimmed)
				if err != nil {
					writeInternalError(w, err)
					return "", true
				}
			}
		}
		if consumed {
			return "recovery_code", false
		}
	}
	return "", false
}

// normalizeRecoveryCode prepares a user-entered recovery code for
// hashed comparison against stored codes: strip ASCII whitespace and
// dashes, then uppercase the result. Generated codes are already
// uppercase base32, so normalization is a no-op for a correctly-typed
// code but rescues common formatting mistakes (mobile lowercase,
// pasted dashes, surrounding whitespace) that would otherwise burn a
// rate-limit slot.
func normalizeRecoveryCode(code string) string {
	var b strings.Builder
	b.Grow(len(code))
	for _, r := range code {
		switch {
		case r == '-' || r == ' ' || r == '\t' || r == '\n' || r == '\r':
			continue
		case r >= 'a' && r <= 'z':
			b.WriteRune(r - ('a' - 'A'))
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// generateRecoveryCodes produces n random recovery codes. Each code is 10
// bytes (80 bits) of cryptographic randomness encoded as unpadded base32
// — 16 visible characters of [A-Z2-7]. That's well above NIST SP 800-63B's
// 6-character minimum for backup authenticators and well above the ~32
// bits of the old 8-char hex codes, which a modern attacker could grind
// through online at a few thousand attempts per second.
func generateRecoveryCodes(n int) ([]string, error) {
	codes := make([]string, n)
	for i := 0; i < n; i++ {
		b := make([]byte, 10)
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
		// StdEncoding without padding gives a compact, user-readable code.
		// Base32 avoids ambiguity between 0/O and 1/I/l that would bite
		// if a user has to type the code from a printed backup.
		codes[i] = base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
	}
	return codes, nil
}

// hashRecoveryCodes returns SHA-256 hex hashes of the given plaintext codes.
func hashRecoveryCodes(codes []string) []string {
	hashed := make([]string, len(codes))
	for i, c := range codes {
		h := sha256.Sum256([]byte(c))
		hashed[i] = hex.EncodeToString(h[:])
	}
	return hashed
}
