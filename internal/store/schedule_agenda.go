package store

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/schedule"
)

// The workspace agenda's store half (TASK-4104 D1): which schedules a caller
// may see, and one schedule's occurrences in a window with their state.

// AgendaMaxPerSchedule bounds one schedule's entries, so a runaway rule (a
// stored MINUTELY) cannot crowd every other schedule out of the response.
const AgendaMaxPerSchedule = 100

// AgendaSchedule is a schedule with the facts of its item the agenda shows.
type AgendaSchedule struct {
	Schedule      *models.ItemSchedule
	ItemRef       string
	ItemTitle     string
	Collection    string // slug
	RolesOrigin   string
	AgentRoleName string
	AgentRoleSlug string
	// Terminal is set by agenda and calendar admission: the item is in a
	// terminal status of its collection.
	Terminal bool
}

// ListSchedulesForAgenda returns the schedules of the open, live items scope
// allows, by id, and whether there were more than limit. The scope and the
// terminal filter are applied in SQL, BEFORE the bound, so rows the caller
// cannot see, that are done, or that ended before from with no history row near
// [from, to) (an early resolve ends a schedule before its due instant) never
// push a visible schedule past it.
func (s *Store) ListSchedulesForAgenda(workspaceID string, scope PendingReminderScope, from, to time.Time, limit int) ([]AgendaSchedule, bool, error) {
	return s.listAgendaSchedules(workspaceID, scope, nil, from, to, limit, true)
}

// ListSchedulesForAgendaAudiences is ListSchedulesForAgenda limited to the
// schedules whose audience is one of audiences (nil or empty reads every
// audience). The filter is applied in SQL before the bound, so a schedule of
// another audience neither takes a slot nor sets the more flag.
func (s *Store) ListSchedulesForAgendaAudiences(workspaceID string, scope PendingReminderScope, audiences []string, from, to time.Time, limit int) ([]AgendaSchedule, bool, error) {
	return s.listAgendaSchedules(workspaceID, scope, audiences, from, to, limit, true)
}

// ListSchedulesForCalendar is ListSchedulesForAgenda for the calendar, which
// also shows what happened on a finished item. An open item qualifies exactly
// as on the agenda. A terminal item qualifies only when one of its schedules
// has a history row near [from, to), so finished items whose schedule never
// ended do not sit in the scan every month. Each row says whether its item is
// terminal (AgendaSchedule.Terminal). The scope, workspace and deleted
// conditions are the same ones.
func (s *Store) ListSchedulesForCalendar(workspaceID string, scope PendingReminderScope, from, to time.Time, limit int) ([]AgendaSchedule, bool, error) {
	return s.listAgendaSchedules(workspaceID, scope, nil, from, to, limit, true)
}

func (s *Store) listAgendaSchedules(workspaceID string, scope PendingReminderScope, audiences []string, from, to time.Time, limit int, includeTerminal bool) ([]AgendaSchedule, bool, error) {
	if scope.CollectionIDs != nil && len(scope.CollectionIDs) == 0 && len(scope.ItemIDs) == 0 {
		return nil, false, nil
	}
	// Most workspaces have no schedule; skip the large statement build and parse.
	var exists int
	if err := s.db.QueryRow(s.q(`SELECT 1 FROM item_schedules WHERE workspace_id = ? LIMIT 1`), workspaceID).Scan(&exists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("list schedules for agenda: %w", err)
	}
	query, args, doneSQL, doneArgs := s.agendaSchedulesQuery(workspaceID, scope, audiences, from, to, limit, includeTerminal)
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, false, fmt.Errorf("list schedules for agenda: %w", err)
	}
	defer rows.Close()
	var out []AgendaSchedule
	for rows.Next() {
		sc, err := scanSchedule(rows)
		if err != nil {
			return nil, false, fmt.Errorf("scan agenda schedule: %w", err)
		}
		out = append(out, AgendaSchedule{Schedule: sc})
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	truncated := len(out) > limit
	if truncated {
		out = out[:limit]
	}
	if len(out) == 0 {
		return nil, truncated, nil
	}
	if err := s.fillAgendaRolesOrigin(out); err != nil {
		return nil, false, err
	}
	var ackBatch []*models.ItemSchedule
	for _, row := range out {
		ackBatch = append(ackBatch, row.Schedule)
	}
	if err := s.fillScheduleAcknowledgements(s.db, ackBatch); err != nil {
		return nil, false, err
	}
	if err := s.fillAgendaItemFacts(out, doneSQL, doneArgs); err != nil {
		return nil, false, err
	}
	return out, truncated, nil
}

// agendaSchedulesQuery builds listAgendaSchedules' statement, rebound for the
// dialect, with its arguments (on Postgres, limit+1 last), and the done expression the item
// facts reuse. It reads WHERE workspace_id = ? ORDER BY id LIMIT, which
// idx_item_schedules_ws_id serves; without it Postgres walked the primary key
// across every workspace (TASK-4192).
func (s *Store) agendaSchedulesQuery(workspaceID string, scope PendingReminderScope, audiences []string, from, to time.Time, limit int, includeTerminal bool) (string, []any, string, []any) {
	scopeSQL, scopeArgs := scopeClause("i", scope)
	f := time.RFC3339
	// History must reach the role membership check only near this window.
	// Offset roles invert the seed window with 36h padding, and history reads
	// add another 36h. Check each offset separately rather than admitting all
	// history (or the entire span between distant roles).
	historySQL, historyArgs := s.agendaHistoryWindow(from, to)
	done, doneArgs := s.workspaceDoneExpr(s.doneFiltersForWorkspace(workspaceID), "i")
	open, openArgs := "NOT "+done, append([]any{}, doneArgs...)
	var doneSQL string
	if includeTerminal {
		// Open, or done with history near: the done expression is never NULL.
		doneSQL = done
		open = "(" + open + " OR " + historySQL + ")"
		openArgs = append(openArgs, historyArgs...)
	}
	var audienceSQL string
	var audienceArgs []any
	if len(audiences) > 0 {
		audienceSQL = " AND item_schedules.audience IN (?" + strings.Repeat(",?", len(audiences)-1) + ")"
		for _, a := range audiences {
			audienceArgs = append(audienceArgs, a)
		}
	}
	args := []any{workspaceID, from.UTC().Format(f)}
	args = append(args, historyArgs...)
	args = append(args, audienceArgs...)
	args = append(args, workspaceID)
	args = append(append(args, scopeArgs...), openArgs...)
	// Dismissed, alarm-less schedules without resolutions carry only journal history.
	// Exclude them before the limit so they neither emit occurrences nor crowd out work.
	// EXISTS looks up the item by key per schedule instead of rerunning the whole items filter.
	query := `SELECT ` + scheduleColumns + ` FROM item_schedules
		WHERE workspace_id = ? AND (ended_at IS NULL OR ended_at >= ? OR ` + historySQL + `)
		AND (ended_at IS NULL OR ended_dismissed_at IS NULL
			OR EXISTS (SELECT 1 FROM item_reminders r WHERE r.schedule_id=item_schedules.id)
			OR EXISTS (SELECT 1 FROM schedule_occurrences h WHERE h.schedule_id=item_schedules.id))` + audienceSQL + `
		AND EXISTS (
			SELECT 1 FROM items i JOIN collections c ON c.id = i.collection_id
			WHERE i.id = item_schedules.item_id AND i.workspace_id = ? AND i.deleted_at IS NULL AND c.deleted_at IS NULL` + scopeSQL + ` AND ` + open + `)
		ORDER BY item_schedules.id`
	query, args = s.limitClause(query, args, limit+1)
	return s.q(query), args, doneSQL, doneArgs
}

// agendaHistoryWindow admits only history near a seed/role window or an
// effective override in the requested window. Parameters follow SQL order.
func (s *Store) agendaHistoryWindow(from, to time.Time) (string, []any) {
	lo, hi := from.UTC().Add(-36*time.Hour), to.UTC().Add(36*time.Hour)
	args := []any{lo.Format(time.RFC3339), hi.Format(time.RFC3339)}
	near := `(h.occurrence_at >= ? AND h.occurrence_at < ?)`
	epoch := s.occurrenceEpochSQL("h")
	for _, role := range []string{"target", "earliest", "deadline", "occupied"} {
		// A stamped row is judged by the offsets it was resolved under, an
		// unstamped one (moved, or never stamped) by the schedule's current ones.
		pick := func(col string) string {
			return "(CASE WHEN h.roles_target_days IS NULL THEN item_schedules." + col + " ELSE h.roles_" + col + " END)"
		}
		days, secs := pick(role+"_days"), pick(role+"_secs")
		shifted := "(" + epoch + " + " + days + " * 86400.0 + " + secs + ")"
		near += " OR ((" + days + " <> 0 OR " + secs + " <> 0) AND " + shifted + " >= ? AND " + shifted + " < ?)"
		args = append(args, from.Add(-72*time.Hour).Unix(), to.Add(72*time.Hour).Unix())
	}
	query := `(EXISTS (SELECT 1 FROM schedule_occurrences h WHERE h.schedule_id=item_schedules.id AND (` + near + `))
		OR EXISTS (SELECT 1 FROM schedule_occurrence_overrides v WHERE v.schedule_id=item_schedules.id AND v.value_at >= ? AND v.value_at < ?))`
	args = append(args, lo.Format(time.RFC3339), hi.Format(time.RFC3339))
	return query, args
}

// occurrenceEpochSQL is the Unix epoch of alias.occurrence_at in the dialect.
func (s *Store) occurrenceEpochSQL(alias string) string {
	if s.dialect.Driver() == DriverPostgres {
		return "EXTRACT(EPOCH FROM CAST(" + alias + ".occurrence_at AS timestamptz))"
	}
	return "unixepoch(" + alias + ".occurrence_at)"
}

// agendaSnapshotRows reads a schedule's stamped history rows with any role,
// at the offsets they were resolved under, near [from, to). The seed windows
// invert the window with the current offsets, so a row resolved under other
// offsets can fall outside all of them; this pass finds it. Padding matches
// agendaHistoryWindow.
func (s *Store) agendaSnapshotRows(scheduleID string, from, to time.Time) ([]agendaRow, error) {
	epoch := s.occurrenceEpochSQL("h")
	args := []any{scheduleID}
	var near []string
	for _, role := range []string{"target", "earliest", "deadline", "occupied"} {
		shifted := "(" + epoch + " + h.roles_" + role + "_days * 86400.0 + h.roles_" + role + "_secs)"
		near = append(near, "("+shifted+" >= ? AND "+shifted+" < ?)")
		args = append(args, from.Add(-72*time.Hour).Unix(), to.Add(72*time.Hour).Unix())
	}
	rows, err := s.db.Query(s.q(`SELECT h.occurrence_at, h.occurrence_wall, h.state, COALESCE(h.comment_id, ''), h.actor, h.resolved_at, `+occurrenceRolesSelect("h")+`
		FROM schedule_occurrences h WHERE h.schedule_id = ? AND h.state <> 'moved' AND h.roles_target_days IS NOT NULL AND (`+strings.Join(near, " OR ")+`)
		ORDER BY h.occurrence_at`), args...)
	if err != nil {
		return nil, fmt.Errorf("list agenda history: %w", err)
	}
	defer rows.Close()
	var out []agendaRow
	for rows.Next() {
		var r agendaRow
		var snap occurrenceRolesScan
		if err := rows.Scan(append([]any{&r.at, &r.wall, &r.state, &r.commentID, &r.actor, &r.resolvedAt}, snap.dest()...)...); err != nil {
			return nil, fmt.Errorf("scan agenda history: %w", err)
		}
		r.roles = snap.roles()
		out = append(out, r)
	}
	return out, rows.Err()
}

// fillAgendaRolesOrigin sets each row's origin, by schedule id. It is a separate
// read because scheduleColumns feeds every schedule scan, and only the agenda
// needs this.
func (s *Store) fillAgendaRolesOrigin(out []AgendaSchedule) error {
	ids, byID := make([]any, len(out)), map[string]*AgendaSchedule{}
	for i := range out {
		ids[i], byID[out[i].Schedule.ID] = out[i].Schedule.ID, &out[i]
	}
	rows, err := s.db.Query(s.q(`SELECT id, roles_origin FROM item_schedules WHERE id IN (`+placeholders(len(ids))+`)`), ids...)
	if err != nil {
		return fmt.Errorf("read agenda roles origin: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, origin string
		if err := rows.Scan(&id, &origin); err != nil {
			return fmt.Errorf("scan agenda roles origin: %w", err)
		}
		byID[id].RolesOrigin = origin
	}
	return rows.Err()
}

// fillAgendaItemFacts sets the item ref, title and collection of each schedule.
// A non-empty doneSQL (the terminal expression, with its args) also sets each
// row's Terminal; an empty one leaves it false.
func (s *Store) fillAgendaItemFacts(out []AgendaSchedule, doneSQL string, doneArgs []any) error {
	ids, byID := make([]any, len(out)), map[string]*AgendaSchedule{}
	for i := range out {
		ids[i], byID[out[i].Schedule.ItemID] = out[i].Schedule.ItemID, &out[i]
	}
	terminalSQL, iargs := "0", []any{}
	if doneSQL != "" {
		terminalSQL = "CASE WHEN " + doneSQL + " THEN 1 ELSE 0 END"
		iargs = append(iargs, doneArgs...)
	}
	irows, err := s.db.Query(s.q(`SELECT i.id, i.title, i.slug, c.slug, c.prefix, i.item_number, `+terminalSQL+`, COALESCE(ar.name, ''), COALESCE(ar.slug, '')
		FROM items i JOIN collections c ON c.id = i.collection_id
		LEFT JOIN agent_roles ar ON ar.id = i.agent_role_id WHERE i.id IN (`+placeholders(len(ids))+`)`), append(iargs, ids...)...)
	if err != nil {
		return fmt.Errorf("read agenda items: %w", err)
	}
	defer irows.Close()
	for irows.Next() {
		var id, title, slug, coll, prefix, roleName, roleSlug string
		var number *int64
		var terminal int
		if err := irows.Scan(&id, &title, &slug, &coll, &prefix, &number, &terminal, &roleName, &roleSlug); err != nil {
			return fmt.Errorf("scan agenda item: %w", err)
		}
		a := byID[id]
		a.ItemTitle, a.Collection, a.ItemRef = title, coll, slug // a legacy item has no ref
		a.Terminal = terminal == 1
		a.AgentRoleName, a.AgentRoleSlug = roleName, roleSlug
		if number != nil {
			a.ItemRef = fmt.Sprintf("%s-%d", prefix, *number)
		}
	}
	return irows.Err()
}

// AgendaEntry contains one occurrence and all its effective roles. At is its
// effective target; Wall and OccurrenceKey retain the immutable seed identity.
type AgendaEntry struct {
	SnoozedUntil *time.Time
	// RefireAt is the outstanding occurrence's snooze re-fire instant, kept
	// once it has passed (SnoozedUntil then reads nil): the re-fired reminder
	// is a fresh claim (TASK-4711).
	RefireAt       *time.Time
	Roles          models.CommitmentRoles
	OccurrenceKey  string
	DeadlinePassed bool
	At             time.Time
	Wall           schedule.Wall
	AcknowledgedAt *string
	AcknowledgedBy *models.AcknowledgedBy
	State          string // acknowledged | outstanding | scheduled | done | skipped | moved | missed | lapsed | unrecorded
	Fired          bool
	Overdue        bool
	EffectiveAt    *time.Time
	ResolvedAt     string
	Actor          string
	CommentID      string
	MissedCount    int // the outstanding entry only
	Stale          bool
	// snapshot is the history row's resolved offsets (TASK-4714), nil when the
	// entry is not a stamped history row.
	snapshot *scheduleRoles
}

type agendaRow struct {
	at, wall, state, commentID, actor, resolvedAt string
	roles                                         *scheduleRoles // the stamped offsets, nil when unstamped
}

// agendaOccurrences reads a schedule's history rows around [from, to), padded a
// day and a half each way because a floating row is the recipient's reading, plus
// its moved rows, which can sit anywhere.
func (s *Store) agendaOccurrences(scheduleID string, from, to time.Time) ([]agendaRow, error) {
	const f = "2006-01-02T15:04:05Z"
	rows, err := s.db.Query(s.q(`SELECT occurrence_at, occurrence_wall, state, COALESCE(comment_id, ''), actor, resolved_at, `+occurrenceRolesSelect("schedule_occurrences")+`
		FROM schedule_occurrences WHERE schedule_id = ? AND ((occurrence_at >= ? AND occurrence_at < ?) OR state = 'moved')`),
		scheduleID, from.UTC().Add(-36*time.Hour).Format(f), to.UTC().Add(36*time.Hour).Format(f))
	if err != nil {
		return nil, fmt.Errorf("list agenda occurrences: %w", err)
	}
	defer rows.Close()
	var out []agendaRow
	for rows.Next() {
		var r agendaRow
		var snap occurrenceRolesScan
		if err := rows.Scan(append([]any{&r.at, &r.wall, &r.state, &r.commentID, &r.actor, &r.resolvedAt}, snap.dest()...)...); err != nil {
			return nil, fmt.Errorf("scan agenda occurrence: %w", err)
		}
		r.roles = snap.roles()
		out = append(out, r)
	}
	return out, rows.Err()
}

// ExpandAgenda lists sc's occurrences with from <= At < to, plus its outstanding
// occurrence when a move placed it in the window. view is the zone a floating
// schedule is read in; a pinned one ignores it.
//
// unavailable is a stable code when the schedule cannot be expanded (a stored
// error_code, a rule that no longer compiles, a cap, `internal` for stored state
// that will not parse): one such schedule is a per-schedule outcome, never an
// error for the whole agenda. err is a database failure only. truncated says
// more existed than the entries show.
//
// A history row is matched by the WALL for a floating or all-day schedule (a
// resolve stores the recipient's reading, and the same wall is another instant
// in the caller's zone) and by the INSTANT for a pinned timed one, whose elapsed
// rules can repeat a wall.
func (s *Store) ExpandAgenda(sc *models.ItemSchedule, view *time.Location, from, to, now time.Time) (entries []AgendaEntry, truncated bool, unavailable string, err error) {
	x, err := s.ExpandAgendaCut(sc, view, from, to, now, time.Now().Add(1500*time.Millisecond), time.Now)
	return x.Entries, x.Truncated, x.Unavailable, err
}

// AgendaExpansion is one schedule's expansion with where it stopped (TASK-4236).
type AgendaExpansion struct {
	Entries     []AgendaEntry
	Truncated   bool
	Unavailable string
	// NextFrom is set when a cut ordered by time fired: every instant before it
	// was examined, and the entries are those before it. Zero when the schedule
	// was not cut, or when it could not be expanded at all (see Unexpanded).
	NextFrom time.Time
	// Unexpanded is true when a scan, time or stall cap stopped the expansion
	// with nothing promised in the window: the schedule is named to the client,
	// never dropped silently. Truncated is true with it.
	Unexpanded bool
	// Unpromised is true when a time or stall cap hit with nothing examined and
	// no resume point: the schedule is unavailable and truncated, and the
	// response can promise no next_from.
	Unpromised bool
}

// ExpandAgendaCut is ExpandAgenda with the resume instant of any time-ordered
// cut: the per-schedule entry cut, the instance cap, CapTime and CapStall.
func (s *Store) expandAgendaSeedsCut(sc *models.ItemSchedule, view *time.Location, from, to, now, deadline time.Time, clock func() time.Time) (AgendaExpansion, error) {
	if sc.ErrorCode != nil {
		return AgendaExpansion{Unavailable: *sc.ErrorCode}, nil
	}
	start := sc.Dtstart
	if sc.AnchorWall != nil {
		start = *sc.AnchorWall // a re-phased rule never walks from dtstart
	}
	rows, err := s.agendaOccurrences(sc.ID, from, to)
	if err != nil {
		return AgendaExpansion{}, err
	}
	var x AgendaExpansion
	c, err := compileScheduleSpec(storedSpecInput(sc, start))
	if err == nil {
		x, err = s.expandCompiled(c, sc, rows, view, from, to, now, deadline, clock)
	}
	if x.Unexpanded {
		return AgendaExpansion{Truncated: true, Unexpanded: true, Unpromised: x.Unpromised}, nil
	}
	if code := ScheduleErrorCode(err); code != "" {
		if code == "cap_time" || code == "cap_stall" {
			// A cap with nothing examined: truncated, and no instant can be promised.
			return AgendaExpansion{Unavailable: code, Truncated: true, Unpromised: true}, nil
		}
		return AgendaExpansion{Unavailable: code}, nil
	}
	if err != nil {
		slog.Warn("agenda: schedule unreadable", "schedule_id", sc.ID, "error_class", fmt.Sprintf("%T", err))
		return AgendaExpansion{Unavailable: "internal"}, nil
	}
	if len(x.Entries) > AgendaMaxPerSchedule {
		// The first entry not shown is where a client resumes.
		x.NextFrom = earlier(x.NextFrom, x.Entries[AgendaMaxPerSchedule].At)
		x.Entries, x.Truncated = x.Entries[:AgendaMaxPerSchedule], true
	}
	return x, nil
}

// earlier is the earlier of two instants, a zero one counting as absent.
func earlier(a, b time.Time) time.Time {
	if a.IsZero() || (!b.IsZero() && b.Before(a)) {
		return b
	}
	return a
}

func (s *Store) expandCompiled(c *schedule.Compiled, sc *models.ItemSchedule, rows []agendaRow, view *time.Location, from, to, now, deadline time.Time, clock func() time.Time) (AgendaExpansion, error) {
	loc := view
	if !sc.Floating {
		var err error
		if loc, err = time.LoadLocation(c.Spec().Zone); err != nil {
			return AgendaExpansion{}, fmt.Errorf("load schedule zone: %w", err)
		}
	}
	lo := from
	if floor := schedule.Resolve(loc, c.Spec().Start); floor.After(lo) {
		lo = floor // nothing before the walk's own start
	}
	var x AgendaExpansion
	remaining := deadline.Sub(clock())
	if remaining <= 0 {
		return AgendaExpansion{Truncated: true, Unexpanded: true, Unpromised: true}, nil
	}
	limits := schedule.DefaultLimits
	limits.MaxDuration = min(limits.MaxDuration, remaining)
	occs, err := c.Between(lo, to, view, limits)
	var capErr *schedule.CapError
	if errors.As(err, &capErr) {
		switch {
		case capErr.Kind == schedule.CapInstances:
			// Between returned the first MaxInstances; all instants up to the last
			// one were examined, so a client resumes one second past it.
			x.Truncated, err = true, nil
			if n := len(occs); n > 0 {
				x.NextFrom = occs[n-1].At.Add(time.Second)
			}
		case (capErr.Kind == schedule.CapTime || capErr.Kind == schedule.CapStall) && !capErr.Resume.IsZero():
			x.Truncated, x.NextFrom, err = true, capErr.Resume, nil
		case capErr.Kind == schedule.CapScan:
			// The rule cannot be walked to the window inside the scan limit; nothing
			// in the window was examined. The schedule is named, not dropped.
			return AgendaExpansion{Truncated: true, Unexpanded: true}, nil
		}
		// A time or stall cap with no resume point falls through as the error: the
		// schedule is unavailable with its cap code, as it was before.
	}
	if err != nil {
		return AgendaExpansion{}, err
	}
	x.Entries, err = s.agendaEntries(sc, occs, rows, view, loc, lo, from, to, now)
	return x, err
}

// agendaEntries states each occurrence. loc is the zone the schedule's walls
// resolve in and lo where the walk began (the later of from and the rule's start,
// which a re-anchor moves up): history rows between from and lo are listed from
// the rows themselves, since the walk does not reach them.
func (s *Store) agendaEntries(sc *models.ItemSchedule, occs []schedule.Occurrence, rows []agendaRow, view, loc *time.Location, lo, from, to, now time.Time) ([]AgendaEntry, error) {
	byKey := map[string]agendaRow{}
	key := func(at time.Time, w schedule.Wall) string {
		if sc.Floating || w.AllDay {
			return w.String()
		}
		return at.UTC().Format(time.RFC3339)
	}
	for _, r := range rows {
		if sc.Floating || len(r.wall) == 10 {
			byKey[r.wall] = r
		} else {
			byKey[r.at] = r
		}
	}
	var o time.Time
	var hasO bool
	var err error
	if sc.EndedAt == nil {
		if o, hasO, err = walkOrigin(sc, view); err != nil {
			return nil, err
		}
	}
	isO := func(at time.Time, w schedule.Wall) bool {
		if sc.NextWall == nil || !hasO {
			return false
		}
		if sc.Floating || w.AllDay {
			return w.String() == *sc.NextWall
		}
		return at.Equal(o)
	}
	var effective *time.Time
	var targetErr error
	outstanding := func(e *AgendaEntry, r agendaRow, have bool) {
		e.State, e.Fired = "outstanding", sc.ReminderFired
		// A moved occurrence is due at its moved target, the role=target
		// override. next_override_at holds it too until a snooze after the move
		// rewrites that to the re-fire instant (TASK-4590); it stands in only
		// when no override row exists.
		var target *time.Time
		if have && r.state == "moved" && sc.NextOverrideAt != nil {
			target, targetErr = s.movedTargetQ(s.db, sc.ID, OccurrenceKey(sc, r.at, r.wall))
		}
		e.RefireAt = scheduleRefireAt(sc, r.state, target)
		e.SnoozedUntil = snoozeActive(e.RefireAt, now)
		due := e.At
		if have && r.state == "moved" && sc.NextOverrideAt != nil {
			if target == nil {
				if t, err := time.Parse(time.RFC3339, *sc.NextOverrideAt); err == nil {
					target = &t
				}
			}
			if target != nil {
				e.EffectiveAt, due = target, *target
				effective = target
			}
		}
		e.Overdue = !due.After(now)
		if n, _, err := ScheduleMissed(sc, view, now); err == nil {
			e.MissedCount, e.Stale = n, n >= 2
		}
	}
	var out []AgendaEntry
	seenO := false
	for _, occ := range occs {
		e := AgendaEntry{At: occ.At, Wall: occ.Wall}
		r, have := byKey[key(occ.At, occ.Wall)]
		if have {
			e.State, e.ResolvedAt, e.Actor, e.CommentID, e.snapshot = r.state, r.resolvedAt, r.actor, r.commentID, r.roles
		}
		switch {
		case isO(occ.At, occ.Wall):
			seenO = true
			outstanding(&e, r, have)
		case have:
		case hasO && occ.At.After(o) && !occ.At.After(now.Add(-time.Second)):
			e.State = "missed" // derived, as missed_count counts it
		case hasO && occ.At.After(o):
			e.State = "scheduled"
		default:
			e.State = "unrecorded" // never invent a state
		}
		out = append(out, e)
	}
	if !seenO && hasO && sc.NextWall != nil {
		w, err := schedule.ParseWall(*sc.NextWall)
		if err != nil {
			return nil, fmt.Errorf("parse next_wall: %w", err)
		}
		e := AgendaEntry{At: o, Wall: w}
		r, have := byKey[key(o, w)]
		if have {
			e.ResolvedAt, e.Actor, e.CommentID = r.resolvedAt, r.actor, r.commentID
		}
		if outstanding(&e, r, have); effective != nil && !effective.Before(from) && effective.Before(to) {
			out = append(out, e)
		}
	}
	if targetErr != nil {
		return nil, targetErr
	}
	for _, r := range rows {
		w, err := schedule.ParseWall(r.wall)
		if err != nil || !lo.After(from) || (sc.NextWall != nil && r.wall == *sc.NextWall) {
			continue
		}
		at, err := time.Parse(time.RFC3339, r.at)
		if sc.Floating || w.AllDay {
			at, err = schedule.Resolve(loc, w), nil
		}
		if err == nil && !at.Before(from) && at.Before(lo) && at.Before(to) {
			out = append(out, AgendaEntry{At: at, Wall: w, State: r.state, ResolvedAt: r.resolvedAt, Actor: r.actor, CommentID: r.commentID, snapshot: r.roles})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out, nil
}

// AgendaForecast is a live schedule forecast, independent of occurrence admission.
type AgendaForecast struct {
	ScheduleID    string
	ItemID        string
	ItemRef       string
	ItemTitle     string
	Collection    string
	Day           string
	AllDay        bool
	Audience      string
	AgentRoleName string
	AgentRoleSlug string
	Forecast      models.ForecastSummary
}

// ListForecastsForAgenda reads visible open schedules whose forecasts fall in
// the window. The lexical prefilter is padded for every viewer zone; only rows
// passing the exact date or instant check consume the limit.
func (s *Store) ListForecastsForAgenda(workspaceID string, scope PendingReminderScope, from, to time.Time, loc *time.Location, limit int) ([]AgendaForecast, bool, error) {
	if scope.CollectionIDs != nil && len(scope.CollectionIDs) == 0 && len(scope.ItemIDs) == 0 {
		return nil, false, nil
	}
	// Most workspaces have no forecast; skip the large statement build and parse.
	var exists int
	if err := s.db.QueryRow(s.q(`SELECT 1 FROM schedule_forecasts WHERE workspace_id = ? LIMIT 1`), workspaceID).Scan(&exists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("list forecasts for agenda: %w", err)
	}
	scopeSQL, scopeArgs := scopeClause("i", scope)
	open, openArgs := s.nonTerminalFilter(workspaceID, "i")
	args := []any{workspaceID, workspaceID, workspaceID}
	args = append(args, scopeArgs...)
	args = append(args, openArgs...)
	args = append(args, from.Add(-24*time.Hour).UTC().Format("2006-01-02"), to.Add(48*time.Hour).UTC().Format("2006-01-02"))
	rows, err := s.db.Query(s.q(`SELECT f.schedule_id, i.id, i.title, i.slug, c.slug, c.prefix, i.item_number,
  f.value, f.set_by, COALESCE(u.name,''), f.set_by_kind, f.set_at, f.source,
  s.audience, COALESCE(ar.name, ''), COALESCE(ar.slug, '')
 FROM schedule_forecasts f JOIN item_schedules s ON s.id=f.schedule_id
 JOIN items i ON i.id=s.item_id JOIN collections c ON c.id=i.collection_id
 LEFT JOIN users u ON u.id=f.set_by
 LEFT JOIN agent_roles ar ON ar.id=i.agent_role_id
 WHERE f.workspace_id=? AND s.workspace_id=? AND i.workspace_id=?
  AND s.ended_at IS NULL AND s.error_code IS NULL AND i.deleted_at IS NULL AND c.deleted_at IS NULL`+scopeSQL+` AND `+open+`
  AND f.value >= ? AND f.value < ? ORDER BY f.value, f.schedule_id`), args...)
	if err != nil {
		return nil, false, fmt.Errorf("list forecasts for agenda: %w", err)
	}
	defer rows.Close()
	fromDay, toDay := from.In(loc).Format("2006-01-02"), to.Add(-time.Nanosecond).In(loc).Format("2006-01-02")
	var out []AgendaForecast
	for rows.Next() {
		var row AgendaForecast
		var prefix string
		var number *int64
		f := &row.Forecast
		if err := rows.Scan(&row.ScheduleID, &row.ItemID, &row.ItemTitle, &row.ItemRef, &row.Collection, &prefix, &number,
			&f.Value, &f.SetBy, &f.SetByName, &f.SetByKind, &f.SetAt, &f.Source,
			&row.Audience, &row.AgentRoleName, &row.AgentRoleSlug); err != nil {
			return nil, false, fmt.Errorf("scan agenda forecast: %w", err)
		}
		row.AllDay = len(f.Value) == 10
		if row.AllDay {
			if f.Value < fromDay || f.Value > toDay {
				continue
			}
			row.Day = f.Value
		} else {
			instant, err := time.Parse(time.RFC3339, f.Value)
			if err != nil {
				return nil, false, fmt.Errorf("parse agenda forecast: %w", err)
			}
			if instant.Before(from) || !instant.Before(to) {
				continue
			}
			row.Day = instant.In(loc).Format("2006-01-02")
		}
		if number != nil {
			row.ItemRef = fmt.Sprintf("%s-%d", prefix, *number)
		}
		out = append(out, row)
		if len(out) > limit {
			return out[:limit], true, nil
		}
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	return out, false, nil
}
