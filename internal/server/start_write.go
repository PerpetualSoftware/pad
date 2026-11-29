package server

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"

	"github.com/PerpetualSoftware/pad/internal/collections"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

type startWriteError struct{ code, holder, reason string }

func (e *startWriteError) Error() string {
	if e.code == "start_owner_only" {
		switch e.reason {
		case "activation":
			return "Only workspace owners may make a start playbook active"
		case "condition":
			return "Only workspace owners may change the start condition of a start playbook"
		}
		return "Only workspace owners may set, change or clear start or change the role of a start playbook"
	}
	return fmt.Sprintf("clear start on %s first", e.holder)
}
func writeStartError(w http.ResponseWriter, err error) bool {
	var e *startWriteError
	if !errors.As(err, &e) {
		return false
	}
	if e.code == "start_owner_only" {
		writeError(w, http.StatusForbidden, e.code, e.Error())
	} else {
		writeError2(w, http.StatusConflict, e.code, e.Error(), map[string]any{"holder_ref": e.holder, "hint": e.Error()})
	}
	return true
}

// checkStartWrite runs under the workspace write lock through the item write
// hooks: every create door (createItemChecked), item update, and bulk assign.
// Item restore calls it through checkStartRestore before the restore, and a
// collection move applies the owner rule itself. Only a workspace import or
// backup restore skips it; bootstrap reports any clash as start.conflicts.
func (s *Server) checkStartWrite(q store.Queryer, r *http.Request, coll *models.Collection, before, after *models.Item, demoted bool) error {
	if !isStartSlotCollection(coll) {
		return nil
	}
	oldMode, newMode := startMode(before), startMode(after)
	oldRole := ""
	if before != nil && before.AgentRoleID != nil {
		oldRole = *before.AgentRoleID
	}
	newRole := ""
	if after.AgentRoleID != nil {
		newRole = *after.AgentRoleID
	}
	if demoted && oldMode == "run" {
		oldMode = "offer"
	}
	changed := oldMode != newMode || ((oldMode != "" || newMode != "") && oldRole != newRole)
	activated := before != nil && startMode(after) != "" && startFields(before)["status"] != "active" && startFields(after)["status"] == "active"
	// TASK-4926: setting, changing or clearing the start condition of an
	// item that has or gets a start mode is owner-only too. It is not part
	// of changed: a condition-only change takes no slot.
	conditioned := (oldMode != "" || newMode != "") && collections.SchemaHasStartWhen(coll.Schema) &&
		!reflect.DeepEqual(startWhenValue(before), startWhenValue(after))
	if (changed || activated || conditioned) && !requireRole(r, "owner") {
		reason := ""
		if activated {
			reason = "activation"
		} else if conditioned && !changed {
			reason = "condition"
		}
		return &startWriteError{code: "start_owner_only", reason: reason}
	}
	if !changed || (newMode != "run" && newMode != "offer") {
		return nil
	}
	holder, err := s.store.StartSlotHolderQ(q, after.WorkspaceID, coll.ID, after.ID, newRole)
	if err != nil {
		return err
	}
	if holder != "" {
		return &startWriteError{code: "start_playbook_taken", holder: holder}
	}
	return nil
}

// startWhenValue is an item's start_when, with absent, null and "" all the
// same: no condition.
func startWhenValue(item *models.Item) any {
	if item == nil {
		return nil
	}
	v := startFields(item)["start_when"]
	if v == "" {
		return nil
	}
	return v
}

func warnStartInactive(item *models.Item) {
	if startMode(item) == "" || startFields(item)["status"] == "active" {
		return
	}
	if item.Warnings == nil {
		item.Warnings = &models.ItemWriteWarnings{}
	}
	item.Warnings.StartInactive = true
}

// checkStartRestore applies the start write rules to an item restore: the
// restored row brings its start value back, which is the same as setting it.
// It runs before the restore and outside its transaction, as the invocation
// slug guard on restore does; a clash that slips through a race shows in
// bootstrap conflicts. The collection is read in any state: an item restored
// into an archived playbook collection still takes the rules (TASK-4924).
func (s *Server) checkStartRestore(r *http.Request, item *models.Item) error {
	if item == nil || startMode(item) == "" {
		return nil
	}
	coll, err := s.store.GetCollectionAnyState(item.CollectionID)
	if err != nil {
		return err
	}
	return s.checkStartWrite(s.store.Q(), r, coll, nil, item, false)
}

// startValueSet is the one rule for "this carried a designation": a non-empty
// string. An empty start is no designation, so dropping it clears nothing.
func startValueSet(v any) bool {
	s, _ := v.(string)
	return s != ""
}
