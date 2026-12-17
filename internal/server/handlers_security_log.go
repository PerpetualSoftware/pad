package server

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

type ownerSecurityEvent struct {
	ID        string         `json:"id"`
	Action    string         `json:"action"`
	CreatedAt time.Time      `json:"created_at"`
	ActorKind string         `json:"actor_kind"`
	Details   map[string]any `json:"details"`
	IPAddress string         `json:"ip_address,omitempty"`
	UserAgent string         `json:"user_agent,omitempty"`
}

var ownerSecurityDetailKeys = map[string][]string{
	models.ActionLogin:                {"2fa"},
	models.ActionOAuthLogin:           {"provider", "action", "new_user"},
	models.ActionAccountClaimed:       {"provider"},
	models.ActionPasswordResetByAdmin: {"method"},
	models.ActionRoleChanged:          {"old_role", "new_role"},
	models.ActionTokenCreated:         {"name"},
	models.ActionTokenRevoked:         {"token_id", "name", "prefix", "via"},
	models.ActionTokenRotated:         {"token_id", "name", "prefix"},
	models.ActionTokenUpdated:         {"token_id", "old_scopes", "new_scopes", "old_name", "name", "step_up"},
	models.ActionCLIAuthApproved:      {"method", "requester_ip"},
	models.ActionCLIAuthDenied:        {"method", "requester_ip"},
	models.ActionSessionIPChanged:     {"old_ip", "new_ip"},
	models.ActionSessionUAChanged:     {"session_ip", "client_ip"},
}

func securityEventForOwner(a models.Activity, caller string) ownerSecurityEvent {
	event := ownerSecurityEvent{ID: a.ID, Action: a.Action, CreatedAt: a.CreatedAt, Details: make(map[string]any)}
	// Only devices acting as this account may expose network details.
	// An exposure report records the key owner as user_id but has a system actor.
	switch {
	case a.Actor == "system":
		event.ActorKind = "system"
	case a.UserID == caller:
		event.ActorKind = "self"
		event.IPAddress, event.UserAgent = a.IPAddress, a.UserAgent
	case a.Action == models.ActionTokenRevoked:
		event.ActorKind = "workspace_owner"
	default:
		event.ActorKind = "admin"
	}

	keys := ownerSecurityDetailKeys[a.Action]
	var metadata map[string]any
	if len(keys) == 0 || json.Unmarshal([]byte(a.Metadata), &metadata) != nil {
		return event
	}
	for _, key := range keys {
		switch key {
		case "old_ip", "new_ip", "session_ip", "client_ip", "requester_ip":
			if event.ActorKind != "self" {
				continue
			}
		}
		if value, ok := metadata[key]; ok {
			event.Details[key] = value
		}
	}
	return event
}

func (s *Server) handleSecurityLog(w http.ResponseWriter, r *http.Request) {
	user, ok := browserSessionCaller(w, r, "The security log requires a signed-in browser session")
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	if r.URL.Query().Has("offset") {
		writeError(w, http.StatusBadRequest, "invalid_cursor", "Use before and before_id to page through the security log")
		return
	}
	before, beforeID, ok := activityCursorFromQuery(w, r, 0)
	if !ok {
		return
	}
	limit := min(activityLimitFromQuery(r), 50)
	if limit == 0 {
		limit = 20
	}
	rows, err := s.store.ListSecurityLog(user.ID, models.ActivityListParams{Limit: limit + 1, Before: before, BeforeID: beforeID})
	if err != nil {
		writeInternalError(w, err)
		return
	}

	var nextBefore *time.Time
	var nextBeforeID *string
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		nextBefore, nextBeforeID = &last.CreatedAt, &last.ID
	}
	events := make([]ownerSecurityEvent, 0, len(rows))
	for _, row := range rows {
		events = append(events, securityEventForOwner(row, user.ID))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"events": events, "next_before": nextBefore, "next_before_id": nextBeforeID,
	})
}
