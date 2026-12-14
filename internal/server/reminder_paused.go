package server

import (
	"encoding/json"
	"log/slog"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// reminderPaused reports the RFC3339 instant of an unfired reminder paused when
// this write moved the item from not closed to closed. Returns "" when the item
// was already closed, remained open, was reopened, or has no unfired reminder.
func (s *Server) reminderPaused(workspaceID string, before, after *models.Item) (string, error) {
	if before == nil || after == nil || before.Fields == after.Fields {
		return "", nil
	}
	coll, err := s.store.GetCollection(after.CollectionID)
	if err != nil || coll == nil {
		return "", err
	}
	var schema models.CollectionSchema
	_ = models.UnmarshalItemFieldSchema([]byte(coll.Schema), &schema)
	var settings models.CollectionSettings
	if coll.Settings != "" {
		_ = json.Unmarshal([]byte(coll.Settings), &settings)
	}
	var beforeFields, afterFields map[string]any
	if before.Fields != "" {
		_ = json.Unmarshal([]byte(before.Fields), &beforeFields)
	}
	if after.Fields != "" {
		_ = json.Unmarshal([]byte(after.Fields), &afterFields)
	}
	if models.IsTerminalItem(beforeFields, schema, settings) || !models.IsTerminalItem(afterFields, schema, settings) {
		return "", nil
	}
	reminders, err := s.store.ListRemindersForItem(workspaceID, after.ID)
	if err != nil {
		return "", err
	}
	// Paused, not Armed: the list computes it with the fire scan's own filter, so
	// the warning never names a reminder that will still fire.
	for _, r := range reminders {
		if r.Paused {
			return r.RemindAt, nil
		}
	}
	return "", nil
}

// attachReminderPaused sets warnings.reminder_paused on a stored item's
// response, merging into any warnings already there. The write has committed,
// so a store error here is logged and the warning left unset.
func (s *Server) attachReminderPaused(workspaceID string, before, after *models.Item) {
	pausedAt, err := s.reminderPaused(workspaceID, before, after)
	if err != nil {
		slog.Warn("reminder paused warning not computed", "item_id", after.ID, "workspace_id", workspaceID, "error", err)
		return
	}
	if pausedAt == "" {
		return
	}
	if after.Warnings == nil {
		after.Warnings = &models.ItemWriteWarnings{}
	}
	after.Warnings.ReminderPaused = pausedAt
}
