package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/webhooks"
)

// maskWebhookSecret blanks the plaintext HMAC secret before a webhook is
// returned in a list/get response, so the raw signing secret is never echoed
// after creation (BUG-2057). The has_secret flag still signals whether one is
// configured. Returns a copy — the caller's slice/model is left untouched.
func maskWebhookSecret(hook models.Webhook) models.Webhook {
	hook.Secret = ""
	return hook
}

// webhookUnrestrictedMessage is the 403 for an owner restricted to specific
// collections (BUG-3340). Deleting a webhook stays open to them: removal is
// revocation and hands out nothing.
const webhookUnrestrictedMessage = "Webhooks require unrestricted workspace access"

// normalizeWebhookEventFilter turns a filter given as a JSON string array or as
// a comma-separated list into the JSON array the dispatcher matches against.
// An omitted filter stays empty, which the store reads as every event. One that
// was sent but names no event is an error, so it cannot widen to every event.
func normalizeWebhookEventFilter(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	var names []string
	if trimmed := strings.TrimSpace(raw); strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal([]byte(trimmed), &names); err != nil {
			return "", errors.New("events must be a comma-separated list or a JSON array of event types")
		}
	} else {
		names = strings.Split(raw, ",")
	}
	events := make([]string, 0, len(names))
	for _, name := range names {
		if name = strings.TrimSpace(name); name != "" {
			events = append(events, name)
		}
	}
	if len(events) == 0 {
		return "", errors.New("events names no event type; leave it out to receive every event")
	}
	out, err := json.Marshal(events)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// handleCreateWebhook registers a new webhook for a workspace.
func (s *Server) handleCreateWebhook(w http.ResponseWriter, r *http.Request) {
	if !requireMinRole(w, r, "owner") {
		return
	}
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}
	// A webhook receives item snapshots from every collection, so only an
	// owner who can see the whole workspace may create one (BUG-3340).
	if !s.requireUnrestrictedAccess(w, r, workspaceID, webhookUnrestrictedMessage) {
		return
	}

	// Enforce webhook count limit (workspace-scoped)
	if !s.enforcePlanLimit(w, r, workspaceID, "webhooks") {
		return
	}

	var input models.WebhookCreate
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}

	if input.URL == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "url is required")
		return
	}

	// "enc:" is the reserved marker the store uses to tag encrypted secrets at
	// rest (see internal/store/encryption.go::encryptedPrefix). Reject a raw
	// secret that starts with it so a user-supplied plaintext can never be
	// mistaken for ciphertext on read (which would break signing/dispatch,
	// including on keyless self-host instances).
	if strings.HasPrefix(input.Secret, "enc:") {
		writeError(w, http.StatusBadRequest, "bad_request", "secret must not start with the reserved prefix \"enc:\"")
		return
	}

	// Validate URL to prevent SSRF attacks
	if err := webhooks.ValidateWebhookURL(input.URL); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "Invalid webhook URL: "+err.Error())
		return
	}

	events, err := normalizeWebhookEventFilter(input.Events)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	input.Events = events

	hook, err := s.store.CreateWebhook(workspaceID, input, s.workspaceLimitMintOpts(r)...)
	if err != nil {
		if writeStorePlanLimitError(w, r, err, "") {
			return
		}
		writeInternalError(w, err)
		return
	}

	// The creation response is the ONLY place the raw secret is returned, so
	// the caller can record it for HMAC verification. It is masked everywhere
	// else (BUG-2057).
	writeJSON(w, http.StatusCreated, hook)
}

// handleListWebhooks returns all webhooks for a workspace.
// Restricted to owners since webhook URLs may contain secret tokens.
func (s *Server) handleListWebhooks(w http.ResponseWriter, r *http.Request) {
	if !requireMinRole(w, r, "owner") {
		return
	}
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	hooks, err := s.store.ListWebhooks(workspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if hooks == nil {
		hooks = []models.Webhook{}
	}

	// An owner restricted to specific collections sees the webhooks (they may
	// delete any of them) but not their destination URLs (BUG-3340): a URL can
	// itself be the credential to the receiver's stored request bodies, which
	// carry every collection's items.
	visibleIDs, err := s.visibleCollectionIDs(r, workspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	restricted := visibleIDs != nil

	// Never echo the raw signing secret in a list response (BUG-2057).
	masked := make([]models.Webhook, len(hooks))
	for i, hook := range hooks {
		masked[i] = maskWebhookSecret(hook)
		if restricted {
			masked[i].URL = ""
		}
	}

	writeJSON(w, http.StatusOK, masked)
}

// handleDeleteWebhook removes a webhook by ID.
func (s *Server) handleDeleteWebhook(w http.ResponseWriter, r *http.Request) {
	if !requireMinRole(w, r, "owner") {
		return
	}
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	// Scope the delete to the URL's workspace. requireMinRole("owner") only
	// proves the caller owns THIS workspace, not that {webhookID} belongs to
	// it, so an unscoped delete-by-id is a cross-workspace IDOR (TASK-266). An
	// atomic scoped DELETE also avoids decrypting the secret just to delete —
	// a rotated/missing key would otherwise make a broken webhook undeletable.
	webhookID := chi.URLParam(r, "webhookID")
	if err := s.store.DeleteWebhookScoped(webhookID, workspaceID); err != nil {
		if err == sql.ErrNoRows {
			writeError(w, http.StatusNotFound, "not_found", "Webhook not found")
			return
		}
		writeInternalError(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// handleTestWebhook sends a test payload to the specified webhook.
func (s *Server) handleTestWebhook(w http.ResponseWriter, r *http.Request) {
	if !requireMinRole(w, r, "owner") {
		return
	}
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}
	if !s.requireUnrestrictedAccess(w, r, workspaceID, webhookUnrestrictedMessage) {
		return
	}

	// Scope the lookup to the URL's workspace in SQL, before the secret is
	// decrypted. A foreign (or missing) webhook ID returns no row → 404, so an
	// owner of any workspace can neither fire a test delivery to another
	// workspace's endpoint nor use 200-vs-404 (or a decrypt-failure 500) as a
	// cross-workspace existence oracle (TASK-266).
	webhookID := chi.URLParam(r, "webhookID")
	hook, err := s.store.GetWebhookScoped(webhookID, workspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if hook == nil {
		writeError(w, http.StatusNotFound, "not_found", "Webhook not found")
		return
	}

	if s.webhooks != nil {
		s.webhooks.Dispatch(hook.WorkspaceID, "webhook.test", map[string]interface{}{
			"message":    "This is a test webhook delivery from Pad",
			"webhook_id": hook.ID,
			"timestamp":  time.Now().UTC().Format(time.RFC3339),
		})
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"status":  "sent",
		"message": "Test payload dispatched",
	})
}
