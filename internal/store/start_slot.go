package store

import (
	"encoding/json"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// ItemStartMode is an item's session-start designation: its fields.start
// when that is a non-empty string, else "".
func ItemStartMode(item *models.Item) string {
	if item == nil {
		return ""
	}
	fields := map[string]any{}
	_ = json.Unmarshal([]byte(item.Fields), &fields)
	v, _ := fields["start"].(string)
	return v
}

// StartSlotHolderQ is the one-per-scope start rule (TASK-4918): the ref of a
// non-deleted item other than itemID in collectionID that holds a start
// designation for the agent role roleID ("" is the workspace-wide scope), or
// "" when the slot is free. The item write doors refuse a designation that
// would take a held slot (409 start_playbook_taken), and template seeding
// seeds such a playbook without start, both through this.
func (s *Store) StartSlotHolderQ(q Queryer, workspaceID, collectionID, itemID, roleID string) (string, error) {
	candidates, err := s.ListItemsQ(q, workspaceID, models.ItemListParams{ScopeCollectionID: collectionID, NoContent: true})
	if err != nil {
		return "", err
	}
	for i := range candidates {
		other := &candidates[i]
		role := ""
		if other.AgentRoleID != nil {
			role = *other.AgentRoleID
		}
		if other.ID != itemID && role == roleID && ItemStartMode(other) != "" {
			return other.Ref, nil
		}
	}
	return "", nil
}
