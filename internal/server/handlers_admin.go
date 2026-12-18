package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

// Known platform setting keys. Values are stored in the platform_settings table.
const (
	settingEmailProvider  = "email_provider" // "maileroo" or empty
	settingMailerooAPIKey = "maileroo_api_key"
	settingEmailFrom      = "email_from"      // Sender address
	settingEmailFromName  = "email_from_name" // Sender display name
	settingPlatformName   = "platform_name"   // Instance name (default: "Pad")

	// Token policy settings
	settingTokenDefaultExpiryDays = "token_default_expiry_days" // Default: 90
	settingTokenMaxLifetimeDays   = "token_max_lifetime_days"   // Default: 0 (no limit)

	// WebMCP opt-in. "true" enables the browser-side WebMCP surface; any other
	// value (including unset) means disabled. Default off (PLAN-1888 DR-6).
	settingWebMCPEnabled = "webmcp_enabled"
	settingClaudeSignIn  = "claude_signin"

	// Server-side recently viewed items sync opt-in on Cloud. "true" enables
	// /me/recent-items and account export sync on Cloud; any other value or
	// unset means disabled. Self-hosted instances always sync.
	settingRecentItemsSync = "recent_items_sync"
	settingItemHistory     = "item_history"
)

// adminManagedSettings is the canonical allowlist of admin-editable platform
// settings. It gates BOTH the read (handleGetPlatformSettings) and the write
// (handleUpdatePlatformSettings) so the two can't drift.
//
// Deny-by-default is load-bearing for security: the platform_settings table also
// holds server secrets (2fa_challenge_secret — the 2FA challenge HMAC key) and
// plan-limit rows (plan_limits_*). Returning the whole table leaked the 2FA
// secret to any admin client (BUG-1909). GET emits only these keys. The Maileroo
// API key is stored encrypted and GET masks its decrypted value. Any key
// not listed here is neither exposed nor writable through this endpoint.
var adminManagedSettings = map[string]bool{
	settingEmailProvider:          true,
	settingMailerooAPIKey:         true,
	settingEmailFrom:              true,
	settingEmailFromName:          true,
	settingPlatformName:           true,
	settingTokenDefaultExpiryDays: true,
	settingTokenMaxLifetimeDays:   true,
	settingWebMCPEnabled:          true,
	settingClaudeSignIn:           true,
	settingRecentItemsSync:        true,
	settingItemHistory:            true,
	// Agent signup (TASK-4930), validated by validateAgentSignupSetting.
	settingAgentSignupEnabled:      true,
	settingAgentSignupHourlyCap:    true,
	settingAgentSignupLifetimeDays: true,
	settingAgentSignupTermsURL:     true,
}

func validClaudeSignInMode(mode string) bool {
	return mode == "off" || mode == "preview" || mode == "on"
}

// handleGetPlatformSettings returns the admin-managed platform settings.
// Admin-only. Only allowlisted keys are returned (deny-by-default — see
// adminManagedSettings); sensitive values (API keys) are masked.
func (s *Server) handleGetPlatformSettings(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	if user == nil || user.Role != "admin" {
		writeError(w, http.StatusForbidden, "forbidden", "Admin access required")
		return
	}

	stored, err := s.store.GetPlatformSettings()
	if err != nil {
		writeStoreErrorR(w, r, err, http.StatusInternalServerError, "internal_error", "Failed to load settings")
		return
	}

	// Project only the admin-managed keys — never the 2FA secret or plan-limit
	// rows that also live in platform_settings (BUG-1909).
	settings := make(map[string]string, len(adminManagedSettings))
	for key := range adminManagedSettings {
		if key == settingMailerooAPIKey {
			continue // Never copy ciphertext into the response.
		}
		if v, ok := stored[key]; ok {
			settings[key] = v
		}
	}

	// Surface webmcp_enabled and recent_items_sync with explicit defaults so
	// admin UI toggles always have a value to bind to on a fresh instance.
	if _, ok := settings[settingWebMCPEnabled]; !ok {
		settings[settingWebMCPEnabled] = "false"
	}
	if !validClaudeSignInMode(settings[settingClaudeSignIn]) {
		settings[settingClaudeSignIn] = "off"
	}
	// The effective value: self-hosted always syncs, whatever is stored.
	settings[settingRecentItemsSync] = strconv.FormatBool(s.recentItemsSync())
	settings[settingItemHistory] = strconv.FormatBool(s.itemHistoryAvailable())

	if adminManagedSettings[settingMailerooAPIKey] && stored[settingMailerooAPIKey] != "" {
		// An unreadable key (not ciphertext, or encrypted under another key)
		// is left out rather than failing the page: the admin can then enter
		// a new key, which the PATCH below accepts.
		plain, err := s.store.GetSecretPlatformSetting(settingMailerooAPIKey)
		if err != nil {
			slog.Error("admin settings: stored Maileroo API key could not be read", "error", err)
		} else if plain != "" {
			settings[settingMailerooAPIKey] = maskAPIKey(plain)
		}
	}

	writeJSON(w, http.StatusOK, settings)
}

// maskAPIKey returns the display form of a sensitive setting value. Keys longer
// than 8 chars show their first and last 4 chars (abcd...wxyz); shorter non-empty
// keys collapse to "****". Empty stays empty. This is the single source of truth
// for the mask format — handleGetPlatformSettings emits it and
// handleUpdatePlatformSettings uses it to detect an unchanged (echoed-back) key.
func maskAPIKey(key string) string {
	if len(key) > 8 {
		return key[:4] + "..." + key[len(key)-4:]
	}
	if key != "" {
		return "****"
	}
	return ""
}

// handleUpdatePlatformSettings updates one or more platform settings.
// Admin-only. Accepts a JSON object of key-value pairs.
func (s *Server) handleUpdatePlatformSettings(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	if user == nil || user.Role != "admin" {
		writeError(w, http.StatusForbidden, "forbidden", "Admin access required")
		return
	}

	var raw map[string]json.RawMessage
	if err := decodeJSON(r, &raw); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "Invalid request body")
		return
	}

	// Every value is checked before any is written, so a refused request
	// changes nothing.
	input := make(map[string]string, len(raw))
	for key, data := range raw {
		var value string
		err := json.Unmarshal(data, &value)
		if key == settingClaudeSignIn && (err != nil || !validClaudeSignInMode(value)) {
			writeError(w, http.StatusBadRequest, "validation_error", "claude_signin must be 'off', 'preview', or 'on'")
			return
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "Invalid request body")
			return
		}
		input[key] = value
		if err := validateAgentSignupSetting(key, value); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
	}
	if err := s.validateAgentSignupTerms(input); errors.Is(err, errAgentSignupNeedsTerms) {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	} else if err != nil {
		writeStoreErrorR(w, r, err, http.StatusInternalServerError, "internal_error", "Failed to load settings")
		return
	}

	// Write the secret first so a refusal leaves all other settings unchanged.
	// Use the same allowlist as GET and keep the keys for the audit log.
	var keys []string
	if _, ok := input[settingMailerooAPIKey]; ok && adminManagedSettings[settingMailerooAPIKey] {
		keys = append(keys, settingMailerooAPIKey)
	}
	for key := range input {
		if key != settingMailerooAPIKey && adminManagedSettings[key] {
			keys = append(keys, key)
		}
	}
	for _, key := range keys {
		value := input[key]
		// Defensive guard against BUG-1890: the GET handler returns the API key
		// masked (abcd...wxyz / ****). If a client echoes that mask back unchanged
		// (e.g. an admin saving the email form without re-typing the key), persisting
		// it would corrupt the real key and silently break email. Treat an incoming
		// value that equals the mask of the stored key as "unchanged" and skip it.
		//
		// This is a best-effort backstop; the authoritative fix is client-side (the
		// web form omits the key unless the admin actually edits it). It recognizes
		// the mask of the *current* key, so a mask captured before a concurrent key
		// change by another admin wouldn't be caught — an accepted, negligible gap
		// for the backstop given the client never sends the mask on a no-op save.
		if key == settingMailerooAPIKey && value != "" {
			// An unreadable stored key has no mask the GET could have
			// returned, so the incoming value is a new key: write it, which
			// is how an admin recovers from an unreadable row.
			current, err := s.store.GetSecretPlatformSetting(settingMailerooAPIKey)
			if err != nil {
				slog.Warn("admin settings: stored Maileroo API key could not be read; replacing it", "error", err)
			} else if current != "" && value == maskAPIKey(current) {
				continue
			}
		}
		var err error
		if key == settingMailerooAPIKey {
			err = s.store.SetSecretPlatformSetting(key, value)
			if errors.Is(err, store.ErrEncryptionUnavailable) {
				writeError(w, http.StatusConflict, "encryption_unavailable", "This server has no encryption key (PAD_ENCRYPTION_KEY), so it cannot store the email API key. Set PAD_MAILEROO_API_KEY in the environment instead.")
				return
			}
		} else {
			err = s.store.SetPlatformSetting(key, value)
		}
		if err != nil {
			writeStoreErrorR(w, r, err, http.StatusInternalServerError, "internal_error", "Failed to save setting: "+key)
			return
		}
	}

	// Reconfigure email sender if email settings changed
	s.reconfigureEmail()

	// Log which settings were changed (keys only, not values for security)
	s.logAuditEvent(models.ActionSettingsChanged, r, settingsChangedMeta(keys))

	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
}

// settingsChangedMeta is the settings_changed audit metadata: the KEYS that
// changed, never their values.
func settingsChangedMeta(keys []string) string {
	keysJSON, _ := json.Marshal(keys)
	return fmt.Sprintf(`{"keys":%s}`, keysJSON)
}

// handleTestEmail sends a test email to verify the email configuration.
// Admin-only.
func (s *Server) handleTestEmail(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	if user == nil || user.Role != "admin" {
		writeError(w, http.StatusForbidden, "forbidden", "Admin access required")
		return
	}

	if s.email == nil {
		writeError(w, http.StatusBadRequest, "email_not_configured", "Email is not configured. Set the API key and sender address first.")
		return
	}

	var input struct {
		To string `json:"to"`
	}
	// An ABSENT or empty body means "send it to me" — the endpoint is
	// deliberately callable with no payload. A body that is present and
	// REFUSED is a different thing and must not be silently reinterpreted as
	// that default: collapsing the two swallowed BUG-2803's refusal, so a
	// request carrying a NUL answered 200.
	if err := decodeJSON(r, &input); err != nil {
		if !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		input.To = ""
	}
	if input.To == "" {
		// Default to the admin's own email
		input.To = user.Email
	}

	if err := s.email.SendTest(r.Context(), input.To); err != nil {
		// The provider's error text is logged, never sent (it can carry the API response).
		slog.Error("send test email failed", "error", err)
		// 500: email provider send failure, not a store error.
		writeError(w, http.StatusInternalServerError, "email_failed", "Failed to send test email. See the server log for the provider's answer.")
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":      true,
		"sent_to": input.To,
	})
}
