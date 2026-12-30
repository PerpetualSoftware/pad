package store

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// The one-line history of the moves and snoozes of a schedule's outstanding
// occurrence, derived from the schedule_changes journal on every read
// (TASK-5570). It states facts only: how often, over how long, by how much and
// the newest reason somebody typed.

const (
	moveSummarySteps       = 5   // steps shown, the newest ones
	moveSummaryReasonRunes = 80  // reason length, the ellipsis included
	moveSummaryBatch       = 400 // schedule ids per query
)

// occurrenceMove is one counted change. step is nil when the row does not say
// how far it went.
type occurrenceMove struct {
	at   time.Time
	step *time.Duration
}

// formatMoveSummary renders moves, oldest first, and the newest typed reason.
// It is empty when there are none.
func formatMoveSummary(moves []occurrenceMove, reason string, now time.Time) string {
	if len(moves) == 0 {
		return ""
	}
	days := int(now.Sub(moves[0].at) / (24 * time.Hour))
	span := fmt.Sprintf("%d days", days)
	if days == 1 {
		span = "1 day"
	}
	var b strings.Builder
	switch {
	case len(moves) == 1 && days < 1:
		b.WriteString("Moved once, today")
	case len(moves) == 1:
		b.WriteString("Moved once, " + span + " ago")
	case days < 1:
		fmt.Fprintf(&b, "Moved %d times in under a day", len(moves))
	default:
		fmt.Fprintf(&b, "Moved %d times in %s", len(moves), span)
	}
	var steps []string
	for _, m := range moves {
		if m.step != nil {
			steps = append(steps, formatMoveStep(*m.step))
		}
	}
	if n := len(steps) - moveSummarySteps; n > 0 {
		steps = append([]string{"..."}, steps[n:]...)
	}
	if len(steps) > 0 {
		b.WriteString(": " + strings.Join(steps, ", "))
	}
	b.WriteString(".")
	if reason = oneLineReason(reason); reason != "" {
		b.WriteString(" Last reason: " + reason)
		if !strings.ContainsAny(reason[len(reason)-1:], ".!?") {
			b.WriteString(".")
		}
	}
	return b.String()
}

// formatMoveStep is a signed distance in the largest unit that states it
// fairly: days from three days on, or within an hour of a whole day (a zone
// change makes a calendar day 23 or 25 hours); hours from three hours on, or
// when exact; else minutes.
func formatMoveStep(d time.Duration) string {
	sign := "+"
	if d < 0 {
		sign, d = "-", -d
	}
	const hour, day = 60, 24 * 60
	mins := int(d.Round(time.Minute) / time.Minute)
	if n := (mins + day/2) / day; mins >= 3*day || n >= 1 && max(mins-n*day, n*day-mins) <= hour {
		return fmt.Sprintf("%s%dd", sign, n)
	}
	if n := (mins + hour/2) / hour; mins >= 3*hour || n >= 1 && mins == n*hour {
		return fmt.Sprintf("%s%dh", sign, n)
	}
	return fmt.Sprintf("%s%dm", sign, mins)
}

// oneLineReason makes typed text safe to append to a one-line summary:
// whitespace collapsed, control and format (bidi) characters removed, cut to
// moveSummaryReasonRunes.
func oneLineReason(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > moveSummaryReasonRunes {
		s = strings.TrimSpace(string(r[:moveSummaryReasonRunes-3])) + "..."
	}
	return s
}

// moveStep is how far a counted change moved the effective date, nil when the
// row does not hold both ends. A linked move journals {"target": instant}; a
// plain move or snooze journals schedule snapshots.
func moveStep(before, after *string) *time.Duration {
	type image struct {
		scheduleDateSnapshot
		Target *string `json:"target"`
	}
	var b, a image
	if before == nil || after == nil || json.Unmarshal([]byte(*before), &b) != nil || json.Unmarshal([]byte(*after), &a) != nil {
		return nil
	}
	from, to := b.Target, a.Target
	var offset time.Duration
	if from == nil && to == nil {
		from, to = b.NextOverrideAt, a.NextOverrideAt
		if from == nil {
			// next_at is the occurrence's start; its target sits at the role's
			// offset from it. The after row holds the instant that was read: an
			// armed floating row stores only an early bound in next_at.
			from = b.NextAt
			if to != nil && derefStr(a.NextWall) == derefStr(b.NextWall) {
				from = a.NextAt
			}
			offset = time.Duration(b.Roles.TargetDays)*24*time.Hour + time.Duration(b.Roles.TargetSecs)*time.Second
		}
		if to == nil {
			to = a.NextAt
		}
	}
	f, err := time.Parse(time.RFC3339Nano, derefStr(from))
	if err != nil {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, derefStr(to))
	if err != nil {
		return nil
	}
	step := t.Sub(f.Add(offset))
	return &step
}

// summarizeMoves is the summary of the occurrence named key, from journal rows
// in any order. Counted: a target move or a snooze of that occurrence that no
// linked date caused (no parent change) and that no reopen reversed.
func summarizeMoves(changes []models.ScheduleChangeExport, key string, now time.Time) string {
	if key == "" {
		return ""
	}
	type counted struct {
		occurrenceMove
		row models.ScheduleChangeExport
	}
	reversed := map[string]bool{}
	var rows []counted
	for _, c := range changes {
		if c.ChangeType == "reopen" {
			var audit struct {
				IDs []string `json:"reversed_change_ids"`
			}
			if json.Unmarshal([]byte(derefStr(c.AfterJSON)), &audit) == nil {
				for _, id := range audit.IDs {
					reversed[id] = true
				}
			}
			continue
		}
		if derefStr(c.OccurrenceKey) != key || c.ParentChangeID != nil ||
			!(c.ChangeType == "snooze" || c.ChangeType == "move" && derefStr(c.Role) == "target") {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, c.RecordedAt)
		if err != nil {
			continue // every writer and the import store a parseable stamp
		}
		rows = append(rows, counted{occurrenceMove{at, moveStep(c.BeforeJSON, c.AfterJSON)}, c})
	}
	// RFC3339Nano text does not sort chronologically within a second.
	slices.SortFunc(rows, func(a, b counted) int {
		return cmp.Or(a.at.Compare(b.at), cmp.Compare(a.row.ID, b.row.ID))
	})
	var moves []occurrenceMove
	reason := ""
	for _, r := range rows {
		if reversed[r.row.ID] {
			continue
		}
		moves = append(moves, r.occurrenceMove)
		if r.row.ReasonSource == "user" {
			reason = r.row.Reason
		}
	}
	return formatMoveSummary(moves, reason, now)
}

// MoveSummaries is the one-line move history of the outstanding occurrence of
// each named schedule, by schedule id. A schedule whose occurrence was never
// moved, or that has none, is absent. One query per moveSummaryBatch ids, none
// without ids.
func (s *Store) MoveSummaries(ids []string, now time.Time) (map[string]string, error) {
	out := map[string]string{}
	seen := map[string]bool{}
	var unique []string
	for _, id := range ids {
		if id != "" && !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	for _, chunk := range chunkStrings(unique, moveSummaryBatch) {
		if err := s.moveSummaryChunk(chunk, now, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) moveSummaryChunk(ids []string, now time.Time, out map[string]string) error {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	// The key test here only narrows the read; OccurrenceKey decides below.
	rows, err := s.db.Query(s.q(`SELECT sc.floating,sc.next_at,sc.next_wall,c.schedule_id,c.id,c.occurrence_key,c.change_type,c.role,c.before_json,c.after_json,c.reason,c.reason_source,c.parent_change_id,c.recorded_at
 FROM schedule_changes c JOIN item_schedules sc ON sc.id=c.schedule_id
 WHERE c.schedule_id IN (`+placeholders(len(ids))+`) AND sc.ended_at IS NULL AND sc.next_at IS NOT NULL AND sc.next_wall IS NOT NULL
 AND c.change_type IN ('move','snooze','reopen')
 AND (c.occurrence_key=sc.next_wall OR c.occurrence_key=sc.next_at||'|'||sc.next_wall)`), args...)
	if err != nil {
		return fmt.Errorf("read occurrence moves: %w", err)
	}
	defer rows.Close()
	changes, keys := map[string][]models.ScheduleChangeExport{}, map[string]string{}
	for rows.Next() {
		var sc models.ItemSchedule
		var at, wall string
		var c models.ScheduleChangeExport
		if err := rows.Scan(&sc.Floating, &at, &wall, &c.ScheduleID, &c.ID, &c.OccurrenceKey, &c.ChangeType, &c.Role, &c.BeforeJSON, &c.AfterJSON, &c.Reason, &c.ReasonSource, &c.ParentChangeID, &c.RecordedAt); err != nil {
			return fmt.Errorf("scan occurrence move: %w", err)
		}
		keys[c.ScheduleID] = OccurrenceKey(&sc, at, wall)
		changes[c.ScheduleID] = append(changes[c.ScheduleID], c)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read occurrence moves: %w", err)
	}
	for id, list := range changes {
		if line := summarizeMoves(list, keys[id], now); line != "" {
			out[id] = line
		}
	}
	return nil
}
