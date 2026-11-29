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
		collection, err := s.store.GetCollectionQ(tx, existing.CollectionID)
		if err != nil {
			return fields, err
		}
		if !isStartSlotCollection(collection) || startMode(existing) != "run" {
			return fields, nil
		}
		incoming := &models.Item{Fields: fields}
		if startMode(incoming) != "run" {
			return fields, nil
		}
		owner := r != nil && requireRole(r, "owner")
		argumentsChanged := !reflect.DeepEqual(startFields(existing)["arguments"], startFields(incoming)["arguments"])
		bodyChanged := body != nil && *body != existing.Content
		if !(argumentsChanged && !owner) && !(bodyChanged && (!owner || collabFlush)) {
			return fields, nil
		}
		values := startFields(incoming)
		values["start"] = "offer"
		encoded, err := json.Marshal(values)
		if err != nil {
			return fields, err
		}
		state.demoted = true
		return string(encoded), nil
	}
}
