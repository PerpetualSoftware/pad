package server

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"reflect"

	"github.com/PerpetualSoftware/pad/internal/models"
)

type startDemote struct{ demoted bool }

// startDemoteFinalize lowers unprompted execution when text is authored by
// someone other than an owner. Flushes cannot establish the text author.
func (s *Server) startDemoteFinalize(r *http.Request, collabFlush bool, state *startDemote) func(*sql.Tx, *models.Item, string, *string) (string, error) {
	return func(tx *sql.Tx, existing *models.Item, fields string, body *string) (string, error) {
		state.demoted = false
		incoming := &models.Item{Fields: fields}
		// Cheap checks first, so a write to anything but a run playbook skips
		// the collection lookup.
		if startMode(existing) != "run" || startMode(incoming) != "run" {
			return fields, nil
		}
		// Any state: a body edit to an item in an archived playbook
		// collection must still demote, or restoring the collection brings
		// back a run of text no owner wrote (TASK-4924).
		collection, err := s.store.GetCollectionAnyStateTx(tx, existing.CollectionID)
		if err != nil {
			return fields, err
		}
		if !isStartSlotCollection(collection) {
			return fields, nil
		}
		owner := r != nil && requireRole(r, "owner")
		argumentsChanged := !reflect.DeepEqual(startFields(existing)["arguments"], startFields(incoming)["arguments"])
		bodyChanged := body != nil && *body != existing.Content
		if !(argumentsChanged && !owner) && !(bodyChanged && (!owner || collabFlush)) {
			return fields, nil
		}
		// Decode keeping numbers, as the store's own field merge does, so the
		// demote rewrites no other value.
		values := map[string]any{}
		if err := models.DecodeJSONKeepingNumbers([]byte(fields), &values); err != nil {
			return fields, err
		}
		values["start"] = "offer"
		encoded, err := json.Marshal(values)
		if err != nil {
			return fields, err
		}
		state.demoted = true
		return string(encoded), nil
	}
}
