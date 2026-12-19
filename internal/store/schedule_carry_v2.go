package store

import (
	"cmp"
	"database/sql"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

var commitmentRoles = []string{"target", "earliest", "deadline", "occupied_until"}
var scheduleChangeTypes = []string{"create", "update", "delete", "move", "snooze", "done", "skip", "missed_recorded", "end", "import", "carry", "ack", "reopen"}

func validateCarriedRoles(r *models.ScheduleRolesExport) error {
	if r == nil {
		return nil
	}
	for _, pair := range [][2]*int{{r.EarliestDays, r.EarliestSecs}, {r.DeadlineDays, r.DeadlineSecs}, {r.OccupiedDays, r.OccupiedSecs}} {
		if (pair[0] == nil) != (pair[1] == nil) {
			return dropf("roles", "pairing")
		}
	}
	if (r.DeadlineDays == nil) != (r.DeadlineBehavior == nil) {
		return dropf("roles", "pairing")
	}
	if !oneOf(r.RolesOrigin, []string{"legacy_backfill", "native"}) || (r.DeadlineBehavior != nil && !oneOf(*r.DeadlineBehavior, []string{"lapses", "stays_owed"})) {
		return dropf("roles", "enum")
	}
	for _, n := range []*int{&r.TargetDays, &r.TargetSecs, r.EarliestDays, r.EarliestSecs, r.DeadlineDays, r.DeadlineSecs, r.OccupiedDays, r.OccupiedSecs} {
		if n != nil && (int64(*n) < math.MinInt32 || int64(*n) > math.MaxInt32) {
			return dropf("roles", "range")
		}
	}
	return nil
}

func canonicalCarriedKey(key string, floating bool) (string, error) {
	parts := strings.Split(key, "|")
	var at, wall string
	switch len(parts) {
	case 1:
		wall = parts[0]
	case 2:
		var err error
		at, err = carryInstant("override", parts[0])
		if err != nil || at == "" {
			return "", dropf("override", "key")
		}
		wall = parts[1]
	default:
		return "", dropf("override", "key")
	}
	w, err := carryWall("override", wall)
	if err != nil || (!floating && !w.AllDay && at == "") {
		return "", dropf("override", "key")
	}
	return OccurrenceKey(&models.ItemSchedule{Floating: floating}, at, w.String()), nil
}

func prepareCarriedOverrides(in []models.ScheduleOverrideExport, floating bool) ([]models.ScheduleOverrideExport, []string, error) {
	var out []models.ScheduleOverrideExport
	var drops []string
	seenAt := map[string]int{}
	for _, o := range in {
		if !oneOf(o.Role, commitmentRoles) {
			return nil, nil, dropf("override", "role")
		}
		key, err := canonicalCarriedKey(o.OccurrenceKey, floating)
		if err != nil {
			drops = append(drops, "override:key")
			continue
		}
		unique := key + "|" + o.Role
		if at, dup := seenAt[unique]; dup {
			// A floating schedule keys by wall alone, so rows written while it was
			// pinned can meet on one key: the later edit wins and the other is
			// reported. Anywhere else a repeated key is a malformed bundle.
			if !floating {
				return nil, nil, dropf("override", "duplicate")
			}
			drops = append(drops, "override:duplicate")
			if newer, err := laterInstant(o.UpdatedAt, out[at].UpdatedAt); err != nil || !newer {
				continue
			}
			out = append(out[:at], out[at+1:]...)
			for k, v := range seenAt {
				if v > at {
					seenAt[k] = v - 1
				}
			}
			delete(seenAt, unique)
		}
		o.OccurrenceKey = key
		o.ValueAt, err = carryInstant("override", o.ValueAt)
		if err != nil || o.ValueAt == "" {
			return nil, nil, dropf("override", "instant")
		}
		if o.ValueWall != "" {
			w, err := carryWall("override", o.ValueWall)
			if err != nil {
				return nil, nil, err
			}
			o.ValueWall = w.String()
		}
		for _, ts := range []string{o.CreatedAt, o.UpdatedAt} {
			if _, err := time.Parse(time.RFC3339, ts); err != nil {
				return nil, nil, dropf("override", "instant")
			}
		}
		seenAt[unique] = len(out)
		out = append(out, o)
	}
	return out, drops, nil
}

func laterInstant(a, b string) (bool, error) {
	ta, err := time.Parse(time.RFC3339, a)
	if err != nil {
		return false, err
	}
	tb, err := time.Parse(time.RFC3339, b)
	if err != nil {
		return false, err
	}
	return ta.After(tb), nil
}

func hasNUL(vals ...string) bool {
	for _, v := range vals {
		if strings.ContainsRune(v, 0) {
			return true
		}
	}
	return false
}

// hasJSONNUL also sees a NUL written as a JSON escape: a JSON column is
// refused on its decoded value, so the escaped form aborts the statement.
func hasJSONNUL(vals ...string) bool {
	for _, v := range vals {
		if hasNUL(v) || strings.Contains(strings.ToLower(v), `\u0000`) {
			return true
		}
	}
	return false
}

func (s *Store) scheduleRolesQ(q Queryer, id string) (*models.ScheduleRolesExport, error) {
	var r models.ScheduleRolesExport
	err := q.QueryRow(s.q(`SELECT target_days,target_secs,earliest_days,earliest_secs,deadline_days,deadline_secs,occupied_days,occupied_secs,deadline_behavior,outcome,roles_origin FROM item_schedules WHERE id=?`), id).Scan(&r.TargetDays, &r.TargetSecs, &r.EarliestDays, &r.EarliestSecs, &r.DeadlineDays, &r.DeadlineSecs, &r.OccupiedDays, &r.OccupiedSecs, &r.DeadlineBehavior, &r.Outcome, &r.RolesOrigin)
	if err != nil {
		return nil, fmt.Errorf("read schedule roles: %w", err)
	}
	return &r, nil
}

func (s *Store) scheduleOverridesQ(q Queryer, workspaceID, scheduleID string) (map[string][]models.ScheduleOverrideExport, error) {
	query := `SELECT o.schedule_id,o.occurrence_key,o.role,o.value_at,COALESCE(o.value_wall,''),o.created_at,o.updated_at FROM schedule_occurrence_overrides o JOIN item_schedules sc ON sc.id=o.schedule_id WHERE sc.workspace_id=?`
	args := []any{workspaceID}
	if scheduleID != "" {
		query += ` AND sc.id=?`
		args = append(args, scheduleID)
	}
	rows, err := q.Query(s.q(query+` ORDER BY o.schedule_id,o.occurrence_key,o.role`), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]models.ScheduleOverrideExport{}
	for rows.Next() {
		var id string
		var o models.ScheduleOverrideExport
		if err := rows.Scan(&id, &o.OccurrenceKey, &o.Role, &o.ValueAt, &o.ValueWall, &o.CreatedAt, &o.UpdatedAt); err != nil {
			return nil, err
		}
		out[id] = append(out[id], o)
	}
	return out, rows.Err()
}

func (s *Store) scheduleChangesQ(q Queryer, workspaceID, scheduleID string) ([]models.ScheduleChangeExport, error) {
	query := `SELECT id,item_id,schedule_id,occurrence_key,change_type,role,before_json,after_json,actor,reason,reason_source,root_change_id,parent_change_id,recorded_at FROM schedule_changes WHERE workspace_id=?`
	args := []any{workspaceID}
	if scheduleID != "" {
		query += ` AND schedule_id=?`
		args = append(args, scheduleID)
	} else {
		query += ` AND item_id IN (SELECT id FROM items WHERE workspace_id=? AND deleted_at IS NULL)`
		args = append(args, workspaceID)
	}
	rows, err := q.Query(s.q(query+` ORDER BY recorded_at,id`), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.ScheduleChangeExport
	for rows.Next() {
		var c models.ScheduleChangeExport
		if err := rows.Scan(&c.ID, &c.ItemID, &c.ScheduleID, &c.OccurrenceKey, &c.ChangeType, &c.Role, &c.BeforeJSON, &c.AfterJSON, &c.Actor, &c.Reason, &c.ReasonSource, &c.RootChangeID, &c.ParentChangeID, &c.RecordedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	instants := make(map[string]time.Time, len(out))
	for _, c := range out {
		at, err := time.Parse(time.RFC3339Nano, c.RecordedAt)
		if err != nil {
			return nil, fmt.Errorf("parse journal recorded_at: %w", err)
		}
		instants[c.ID] = at
	}
	// RFC3339Nano text does not sort chronologically within a second.
	slices.SortFunc(out, func(a, b models.ScheduleChangeExport) int {
		if order := instants[a.ID].Compare(instants[b.ID]); order != 0 {
			return order
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out, nil
}

// classifyScheduleChanges splits changes into the rows a restore keeps and the
// drops it reports. It writes nothing and mutates neither map argument, so a
// preview can count what a commit will drop with the same function. A known
// source schedule must map to a non-empty destination id.
func classifyScheduleChanges(changes []models.ScheduleChangeExport, items, schedules map[string]string, sources map[string]models.ScheduleExport) ([]models.ScheduleChangeExport, []models.ImportScheduleDrop) {
	var kept []models.ScheduleChangeExport
	var drops []models.ImportScheduleDrop
	owner := map[string]string{} // deleted-in-source schedule id -> the one item its rows may name
	for _, c := range changes {
		source, known := sources[c.ScheduleID]
		bad := items[c.ItemID] == "" || c.ScheduleID == "" || (known && (schedules[c.ScheduleID] == "" || source.ItemID != c.ItemID)) || !oneOf(c.ChangeType, scheduleChangeTypes) || !oneOf(c.ReasonSource, []string{"system", "user"}) || (c.Role != nil && !oneOf(*c.Role, commitmentRoles))
		if !bad {
			if at, err := time.Parse(time.RFC3339Nano, c.RecordedAt); err != nil || hasNUL(c.Actor, c.Reason, c.RecordedAt, c.ScheduleID, c.ItemID, derefStr(c.OccurrenceKey), derefStr(c.Role)) || hasJSONNUL(derefStr(c.BeforeJSON), derefStr(c.AfterJSON)) {
				bad = true
			} else {
				c.RecordedAt = fixedNano(at)
			}
		}
		if !bad && !known {
			if o, seen := owner[c.ScheduleID]; seen && o != c.ItemID {
				bad = true
			}
		}
		if c.OccurrenceKey != nil && !bad {
			floating := source.Floating
			if !known {
				floating = !strings.Contains(*c.OccurrenceKey, "|")
			}
			key, err := canonicalCarriedKey(*c.OccurrenceKey, floating)
			if err != nil {
				bad = true
			} else {
				c.OccurrenceKey = &key
			}
		}
		if bad {
			drops = append(drops, models.ImportScheduleDrop{Item: items[c.ItemID], Reason: "changes:orphan"})
			continue
		}
		if !known {
			owner[c.ScheduleID] = c.ItemID
		}
		kept = append(kept, c)
	}
	return kept, drops
}

// restoreScheduleChangesTx maps only retained rows, so causal references never
// point at a discarded change. Unknown schedules represent deleted schedules.
func (s *Store) restoreScheduleChangesTx(tx *sql.Tx, workspaceID string, changes []models.ScheduleChangeExport, items, schedules map[string]string, sources map[string]models.ScheduleExport) ([]models.ImportScheduleDrop, error) {
	kept, drops := classifyScheduleChanges(changes, items, schedules, sources)
	changeMap := map[string]string{}
	for _, c := range kept {
		changeMap[c.ID] = newID()
		if schedules[c.ScheduleID] == "" {
			schedules[c.ScheduleID] = newID()
		}
	}
	for _, c := range kept {
		// A missing causal row must not turn private cross-item text into local history.
		if (c.RootChangeID != "" && changeMap[c.RootChangeID] == "") || (c.ParentChangeID != nil && *c.ParentChangeID != "" && changeMap[*c.ParentChangeID] == "") {
			c.Reason, c.ReasonSource, c.Actor = "Date changed", "system", "system"
		}
		root := changeMap[c.RootChangeID]
		if root == "" {
			root = changeMap[c.ID]
		}
		var parent any
		if c.ParentChangeID != nil && changeMap[*c.ParentChangeID] != "" {
			parent = changeMap[*c.ParentChangeID]
		}
		if c.ChangeType == "ack" {
			// Both sides are canonicalized: the commitment journal returns them as-is.
			before, err := importedAckEvidence(c.BeforeJSON)
			if err != nil {
				return nil, err
			}
			after, err := importedAckEvidence(c.AfterJSON)
			if err != nil {
				return nil, err
			}
			c.BeforeJSON, c.AfterJSON = before, after
			// The agenda reads this column as the acknowledgement's actor kind.
			if c.Actor != "user" && c.Actor != "agent" {
				c.Actor = "user"
			}
		}
		if c.ChangeType == "reopen" && c.AfterJSON != nil {
			after, err := importedReopenAudit(*c.AfterJSON, changeMap, items)
			if err != nil {
				return nil, err
			}
			c.AfterJSON = &after
		}
		_, err := tx.Exec(s.q(`INSERT INTO schedule_changes (id,workspace_id,item_id,schedule_id,occurrence_key,change_type,role,before_json,after_json,actor,reason,reason_source,root_change_id,parent_change_id,recorded_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`), changeMap[c.ID], workspaceID, items[c.ItemID], schedules[c.ScheduleID], c.OccurrenceKey, c.ChangeType, c.Role, c.BeforeJSON, c.AfterJSON, c.Actor, c.Reason, c.ReasonSource, root, parent, c.RecordedAt)
		if err != nil {
			return nil, fmt.Errorf("restore schedule change: %w", err)
		}
	}
	return drops, nil
}
