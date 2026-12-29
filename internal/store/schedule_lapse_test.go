package store

import (
	"errors"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/schedule"
)

const lapseNow = "2026-10-26T12:00:00Z"

func lapseSchedule(t *testing.T, f *schedFixture, recurring bool) *models.ItemSchedule {
	t.Helper()
	sc := f.overdueSchedule(t, "Lapsing", "lapses")
	// Reported completion must be after creation, even in these historical fixtures.
	f.exec(t, `UPDATE item_schedules SET created_at=? WHERE id=?`, "2026-10-01T00:00:00Z", sc.ID)
	if !recurring {
		f.exec(t, `UPDATE item_schedules SET rrule=NULL,dtstart=? WHERE id=?`, "2026-10-26T09:00:00", sc.ID)
	}
	return f.reload(t, sc.ItemID)
}

func assertLapsed(t *testing.T, f *schedFixture, sc *models.ItemSchedule) {
	t.Helper()
	if n := f.count(t, `SELECT COUNT(*) FROM schedule_occurrences WHERE schedule_id=? AND occurrence_at=? AND state='lapsed' AND actor='system' AND actual_done_at IS NULL`, sc.ID, deadlineOccAt); n != 1 {
		t.Fatalf("lapsed history rows = %d, want 1", n)
	}
	if f.deadlineEvidence(t) != 1 || f.deadlineNotices(t) != 1 {
		t.Fatalf("miss evidence/notices = %d/%d, want 1/1", f.deadlineEvidence(t), f.deadlineNotices(t))
	}
	if n := f.count(t, `SELECT COUNT(*) FROM schedule_occurrences WHERE schedule_id=? AND state='missed'`, sc.ID); n != 0 {
		t.Fatalf("legacy missed rows = %d, want none", n)
	}
}

func TestLapseOneOff(t *testing.T) {
	f := newSchedFixture(t)
	sc := lapseSchedule(t, f, false)
	f.eval(t, lapseNow, 0)
	got := f.reload(t, sc.ItemID)
	if got.EndedAt == nil || got.NextAt != nil || got.NextWall != nil {
		t.Fatalf("one-off did not end: %+v", got)
	}
	if n := f.count(t, `SELECT COUNT(*) FROM item_reminders WHERE schedule_id=?`, sc.ID); n != 0 {
		t.Fatalf("reminders = %d", n)
	}
	assertLapsed(t, f, sc)
}

func TestLapseRecurringAndRestart(t *testing.T) {
	f := newSchedFixture(t)
	sc := lapseSchedule(t, f, true)
	for _, ts := range []string{lapseNow, "2026-10-26T12:01:00Z"} {
		f.eval(t, ts, 0)
	}
	got := f.reload(t, sc.ItemID)
	if got.NextAt == nil || *got.NextAt != "2026-10-27T09:00:00Z" || got.EndedAt != nil {
		t.Fatalf("next occurrence: %+v", got)
	}
	reminder := f.managed(t, got)
	if reminder.RemindAt != *got.NextAt || reminder.FiredAt != nil || reminder.AckedAt != nil {
		t.Fatalf("next reminder: %+v", reminder)
	}
	assertLapsed(t, f, sc)
	// A fresh Store has no evaluator memory. SQLite additionally closes and reopens the DB.
	restarted := &Store{db: f.s.db, dialect: f.s.dialect}
	if f.s.dialect.Driver() == DriverSQLite {
		path := f.s.dbPath
		if err := f.s.Close(); err != nil {
			t.Fatal(err)
		}
		var err error
		restarted, err = New(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { restarted.Close() })
	}
	f.s = restarted
	f.eval(t, "2026-10-26T12:02:00Z", 0)
	after := f.reload(t, sc.ItemID)
	if !reflect.DeepEqual(got, after) || !reflect.DeepEqual(reminder, f.managed(t, after)) {
		t.Fatal("restart advanced or rearmed twice")
	}
	assertLapsed(t, f, sc)
	entries, _, unavailable, err := f.s.ExpandAgenda(after, time.UTC, rt("2026-10-26T00:00:00Z"), rt("2026-10-28T00:00:00Z"), rt(lapseNow))
	if err != nil || unavailable != "" {
		t.Fatalf("agenda: %s %v", unavailable, err)
	}
	if len(entries) != 2 || entries[0].State != "lapsed" || entries[1].State != "outstanding" {
		t.Fatalf("agenda states: %+v", entries)
	}
	if n, _, err := ScheduleMissed(after, time.UTC, rt(lapseNow)); err != nil || n != 0 {
		t.Fatalf("missed count %d: %v", n, err)
	}
}

func TestLapseStaysOwed(t *testing.T) {
	f := newSchedFixture(t)
	sc := f.overdueSchedule(t, "Owed", "stays_owed")
	before := f.reload(t, sc.ItemID)
	reminder := f.managed(t, before)
	f.eval(t, lapseNow, 0)
	after := f.reload(t, sc.ItemID)
	if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(reminder, f.managed(t, after)) {
		t.Fatal("stays owed changed")
	}
	if f.count(t, `SELECT COUNT(*) FROM schedule_occurrences WHERE schedule_id=?`, sc.ID) != 0 || f.deadlineEvidence(t) != 1 {
		t.Fatal("stays owed history changed")
	}
}

func TestLapseLateDone(t *testing.T) {
	for _, recurring := range []bool{false, true} {
		for _, reported := range []bool{false, true} {
			t.Run(strconv.FormatBool(recurring)+"/"+strconv.FormatBool(reported), func(t *testing.T) {
				f := newSchedFixture(t)
				sc := lapseSchedule(t, f, recurring)
				f.eval(t, lapseNow, 0)
				before := f.reload(t, sc.ItemID)
				var reminder *models.Reminder
				if recurring {
					reminder = f.managed(t, before)
				}
				in := ResolveInput{OccurrenceAt: rt(deadlineOccAt), State: "done", Actor: "user"}
				actual, source := "2026-10-26T13:00:00Z", "recorded_now"
				if reported {
					actual, source = "2026-10-26T09:30:00Z", "reported"
					v := rt(actual)
					in.ActualDoneAt = &v
				}
				res, err := f.s.resolveOccurrenceAt(f.ws.ID, sc.ItemID, in, rt("2026-10-26T13:00:00Z"))
				if err != nil {
					t.Fatalf("late Done: %v", err)
				}
				if res.MissedRecorded != 0 || !reflect.DeepEqual(before, res.Schedule) {
					t.Fatal("late Done advanced schedule")
				}
				if recurring && !reflect.DeepEqual(reminder, f.managed(t, res.Schedule)) {
					t.Fatal("late Done touched reminder")
				}
				if n := f.count(t, `SELECT COUNT(*) FROM schedule_occurrences WHERE schedule_id=? AND occurrence_at=? AND state='done' AND actual_done_at=? AND actual_source=?`, sc.ID, deadlineOccAt, actual, source); n != 1 {
					t.Fatal("actual completion not recorded")
				}
				if f.deadlineEvidence(t) != 1 {
					t.Fatal("miss evidence lost")
				}
				wantCorrection := 0
				if reported {
					wantCorrection = 1
				}
				if n := f.count(t, `SELECT COUNT(*) FROM schedule_changes WHERE schedule_id=? AND change_type='done' AND role='deadline'`, sc.ID); n != wantCorrection {
					t.Fatalf("corrections=%d, want %d", n, wantCorrection)
				}
			})
		}
	}
}

func TestLapseOtherResolutionsStale(t *testing.T) {
	f := newSchedFixture(t)
	sc := lapseSchedule(t, f, true)
	f.eval(t, lapseNow, 0)
	before := f.reload(t, sc.ItemID)
	reminder := f.managed(t, before)
	for _, state := range []string{"skip", "snooze", "move"} {
		in := ResolveInput{OccurrenceAt: rt(deadlineOccAt), State: state, Actor: "user"}
		if state != "skip" {
			until := rt("2026-10-26T15:00:00Z")
			in.Until = &until
		}
		_, err := f.s.resolveOccurrenceAt(f.ws.ID, sc.ItemID, in, rt(lapseNow))
		var stale *ErrStaleOccurrence
		if !errors.As(err, &stale) {
			t.Fatalf("%s: %v, want stale", state, err)
		}
	}
	if !reflect.DeepEqual(before, f.reload(t, sc.ItemID)) || !reflect.DeepEqual(reminder, f.managed(t, before)) {
		t.Fatal("stale resolution changed next occurrence")
	}
}

func TestLapseSkipRemainsUserResolution(t *testing.T) {
	f := newSchedFixture(t)
	sc := lapseSchedule(t, f, true)
	res, err := f.s.resolveOccurrenceAt(f.ws.ID, sc.ItemID, ResolveInput{OccurrenceAt: rt(deadlineOccAt), State: "skip", Actor: "user"}, rt(lapseNow))
	if err != nil {
		t.Fatal(err)
	}
	if f.deadlineEvidence(t) != 1 || f.deadlineNotices(t) != 1 || f.count(t, `SELECT COUNT(*) FROM schedule_occurrences WHERE schedule_id=? AND state='skipped' AND actor='user'`, sc.ID) != 1 {
		t.Fatal("skip lost its user resolution or miss evidence")
	}
	if res.Schedule.NextAt == nil || *res.Schedule.NextAt != "2026-10-27T09:00:00Z" {
		t.Fatalf("skip advanced twice: %+v", res.Schedule)
	}
	if f.count(t, `SELECT COUNT(*) FROM schedule_occurrences WHERE schedule_id=?`, sc.ID) != 1 {
		t.Fatal("skip closed another occurrence")
	}
}

func TestLapseRenegotiateCommitsLapseAndRefusesChange(t *testing.T) {
	for _, scope := range []string{"occurrence", "series"} {
		t.Run(scope, func(t *testing.T) {
			f := newSchedFixture(t)
			sc := lapseSchedule(t, f, true)
			in := models.CommitmentRenegotiateInput{Scope: scope, Reason: "Plans changed", Preview: true}
			if scope == "occurrence" {
				in.Deadline = ptr("2026-10-28T10:00:00Z")
			} else {
				in.DeadlineBehavior = ptr("stays_owed")
			}
			p, err := f.s.renegotiateCommitmentAt(f.ws.ID, sc.ItemID, "user", in, rt(lapseNow), nil)
			if err != nil || !p.Preview.MissRecordedFirst {
				t.Fatalf("preview: %+v %v", p, err)
			}
			if f.deadlineEvidence(t) != 0 {
				t.Fatal("preview wrote miss")
			}
			in.Preview = false
			in.Revision = p.Revision
			_, err = f.s.renegotiateCommitmentAt(f.ws.ID, sc.ItemID, "user", in, rt(lapseNow), nil)
			if !errors.Is(err, ErrCommitmentChanged) {
				t.Fatalf("apply = %v, want commitment changed", err)
			}
			assertLapsed(t, f, sc)
			after := f.reload(t, sc.ItemID)
			if after.NextAt == nil || *after.NextAt != "2026-10-27T09:00:00Z" {
				t.Fatalf("renegotiate advanced twice: %+v", after)
			}
			if f.count(t, `SELECT COUNT(*) FROM schedule_occurrence_overrides WHERE schedule_id=?`, sc.ID) != 0 || f.count(t, `SELECT COUNT(*) FROM item_schedules WHERE id=? AND deadline_behavior='lapses'`, sc.ID) != 1 {
				t.Fatal("refused change applied")
			}
			_, err = f.s.renegotiateCommitmentAt(f.ws.ID, sc.ItemID, "user", in, rt(lapseNow), nil)
			if !errors.Is(err, ErrCommitmentChanged) {
				t.Fatalf("retry: %v", err)
			}
			if !reflect.DeepEqual(after, f.reload(t, sc.ItemID)) {
				t.Fatal("retry advanced twice")
			}
		})
	}
}

func TestLapseSkippedAndTerminalDoNotMiss(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		t.Run(strconv.FormatBool(terminal), func(t *testing.T) {
			f := newSchedFixture(t)
			sc := lapseSchedule(t, f, true)
			if terminal {
				f.exec(t, `UPDATE items SET fields=? WHERE id=?`, `{"status":"done"}`, sc.ItemID)
			} else {
				_, err := f.s.resolveOccurrenceAt(f.ws.ID, sc.ItemID, ResolveInput{OccurrenceAt: rt(deadlineOccAt), State: "skip", Actor: "user", MaySkipBeforeDeadline: true}, rt("2026-10-26T09:30:00Z"))
				if err != nil {
					t.Fatal(err)
				}
			}
			f.eval(t, lapseNow, 0)
			if f.deadlineEvidence(t) != 0 || f.deadlineNotices(t) != 0 {
				t.Fatal("closed item or skipped occurrence recorded miss")
			}
		})
	}
}

func TestLapseMigrationPreservesHistory(t *testing.T) {
	db, rest := preMigrationItemDB(t, "172")
	s := &Store{db: db, dialect: &sqliteDialect{}}
	ids := commitmentSeed(t, s)
	s.mustExec(t, `UPDATE schedule_occurrences SET actual_done_at=?,actual_source='reported',comment_id='preserved-comment' WHERE schedule_id=?`, "2026-10-28T09:30:00Z", ids[0])
	before := commitmentOldRows(t, s)
	if len(rest) == 0 {
		t.Fatal("lapse migration missing")
	}
	for _, name := range rest {
		b, err := migrationsFS.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if err := applySQLiteMigration(db, name, string(b)); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(before, commitmentOldRows(t, s)) {
		t.Fatal("migration changed existing rows")
	}
	if n := s.countRows(t, `SELECT COUNT(*) FROM schedule_occurrences WHERE schedule_id=? AND actual_done_at=? AND actual_source='reported' AND comment_id='preserved-comment'`, ids[0], "2026-10-28T09:30:00Z"); n != 1 {
		t.Fatal("migration lost actual completion or comment")
	}
	s.mustExec(t, `UPDATE schedule_occurrences SET state='lapsed',actor='system' WHERE schedule_id=?`, ids[0])
	for _, col := range []string{"actor", "occurrence_wall"} {
		if _, err := db.Exec(`UPDATE schedule_occurrences SET `+col+`=? WHERE schedule_id=?`, "bad\x00text", ids[0]); err == nil {
			t.Fatalf("lost NUL guard on %s", col)
		}
	}
	if _, err := db.Exec(`INSERT INTO schedule_occurrences SELECT 'duplicate',schedule_id,occurrence_at,occurrence_wall,state,comment_id,actor,resolved_at,actual_source,actual_done_at FROM schedule_occurrences WHERE schedule_id=?`, ids[0]); err == nil {
		t.Fatal("lost instant uniqueness")
	}
	s.mustExec(t, `UPDATE schedule_occurrences SET occurrence_wall='2026-10-28' WHERE schedule_id=?`, ids[0])
	if _, err := db.Exec(`INSERT INTO schedule_occurrences SELECT 'duplicate-wall',schedule_id,'2026-10-28T10:00:00Z',occurrence_wall,state,comment_id,actor,resolved_at,actual_source,actual_done_at FROM schedule_occurrences WHERE schedule_id=?`, ids[0]); err == nil {
		t.Fatal("lost all-day uniqueness")
	}
	s.mustExec(t, `DELETE FROM item_schedules WHERE id=?`, ids[0])
	if n := s.countRows(t, `SELECT COUNT(*) FROM schedule_occurrences WHERE schedule_id=?`, ids[0]); n != 0 {
		t.Fatal("lost cascading FK")
	}
}

func TestLapseCatchUpPreservesChildrenOverridesAndHistory(t *testing.T) {
	f := newSchedFixture(t)
	sc := lapseSchedule(t, f, true)
	child := f.another(t, "Child promise")
	f.exec(t, `UPDATE items SET parent_id=? WHERE id=?`, sc.ItemID, child.ID)
	childSc, err := f.s.createScheduleAt(f.ws.ID, child.ID, models.ScheduleCreate{Kind: "check", Dtstart: "2026-11-10T09:00", Tz: "UTC"}, schedNow)
	if err != nil {
		t.Fatal(err)
	}
	childBefore := f.reload(t, child.ID)
	childReminder := f.managed(t, childBefore)
	f.deadlineOverride(t, sc, "2026-10-26T10:00:00Z")
	before, err := f.s.scheduleOverridesQ(f.s.db, f.ws.ID, sc.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.exec(t, `INSERT INTO schedule_occurrences(id,schedule_id,occurrence_at,occurrence_wall,state,actor,resolved_at,actual_source) VALUES(?,?,?,?,'skipped','user',?,'legacy_unknown')`, newID(), sc.ID, "2026-10-25T09:00:00Z", "2026-10-25T09:00:00", lapseNow)
	history := f.occs(t, sc.ID)
	if got := f.eval(t, "2026-10-29T12:00:00Z", 0); got.Missed != 1 {
		t.Fatalf("catch-up: %+v", got)
	}
	next := f.reload(t, sc.ItemID)
	if next.NextAt == nil || *next.NextAt != "2026-10-30T09:00:00Z" {
		t.Fatalf("catch-up did not advance to future: %+v", next)
	}
	if f.count(t, `SELECT COUNT(*) FROM schedule_occurrences WHERE schedule_id=? AND occurrence_at=? AND state='lapsed'`, sc.ID, deadlineOccAt) != 1 || f.deadlineEvidence(t) != 4 {
		t.Fatal("catch-up lost lapse or miss evidence")
	}
	f.eval(t, "2026-10-29T12:01:00Z", 0)
	if f.deadlineEvidence(t) != 4 || !reflect.DeepEqual(next, f.reload(t, sc.ItemID)) {
		t.Fatal("catch-up advanced twice")
	}
	after, err := f.s.scheduleOverridesQ(f.s.db, f.ws.ID, sc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(history[0], f.occs(t, sc.ID)[0]) {
		t.Fatal("lapse changed overrides or existing history")
	}
	if !reflect.DeepEqual(childBefore, f.reload(t, child.ID)) || !reflect.DeepEqual(childReminder, f.managed(t, childSc)) {
		t.Fatal("lapse changed child schedule or reminder")
	}
}

func TestLapseRollbackKeepsMissAndAdvanceAtomic(t *testing.T) {
	f := newSchedFixture(t)
	if f.s.dialect.Driver() != DriverSQLite {
		t.Skip("SQLite failure injection")
	}
	sc := lapseSchedule(t, f, true)
	before := f.reload(t, sc.ItemID)
	reminder := f.managed(t, before)
	f.exec(t, `CREATE TRIGGER fail_lapse_reminder BEFORE UPDATE ON item_reminders BEGIN SELECT RAISE(ABORT,'injected reminder failure'); END`)
	_, err := f.s.EvaluateDeadlines(lapseNow, 0)
	if err == nil {
		t.Fatal("expected reminder failure")
	}
	if f.deadlineEvidence(t) != 0 || f.deadlineNotices(t) != 0 || f.count(t, `SELECT COUNT(*) FROM schedule_occurrences WHERE schedule_id=?`, sc.ID) != 0 {
		t.Fatal("failed advance committed part of lapse")
	}
	if !reflect.DeepEqual(before, f.reload(t, sc.ItemID)) || !reflect.DeepEqual(reminder, f.managed(t, before)) {
		t.Fatal("failed advance changed schedule or reminder")
	}
	f.exec(t, `DROP TRIGGER fail_lapse_reminder`)
	f.eval(t, lapseNow, 0)
	assertLapsed(t, f, sc)
}

func TestLapseExportImportKeepsClosedHistory(t *testing.T) {
	f := newSchedFixture(t)
	sc := lapseSchedule(t, f, true)
	f.eval(t, lapseNow, 0)
	data := f.exportBundle(t)
	ws, report := f.importBundle(t, data, "Lapsed copy")
	if len(report.DroppedSchedules) != 0 {
		t.Fatalf("lapsed schedule dropped: %+v", report)
	}
	item := f.itemByTitle(t, ws.ID, "Lapsing")
	got, err := f.s.GetSchedule(ws.ID, item.ID)
	if err != nil || got == nil {
		t.Fatalf("imported schedule: %+v %v", got, err)
	}
	if !reflect.DeepEqual(f.occs(t, sc.ID), f.occs(t, got.ID)) {
		t.Fatal("import lost lapsed history")
	}
}

func TestLapseLateDoneFloatingView(t *testing.T) {
	for _, allDay := range []bool{false, true} {
		for _, recurring := range []bool{false, true} {
			t.Run(strconv.FormatBool(allDay)+"/"+strconv.FormatBool(recurring), func(t *testing.T) {
				f := newSchedFixture(t)
				u := f.user(t, "lapse-floating@example.com", "America/Los_Angeles")
				f.assign(t, f.item.ID, u.ID)
				start, storedAt, wall := "2026-10-26T09:00", "2026-10-26T16:00:00Z", "2026-10-26T09:00:00"
				viewerAt, now := "2026-10-26T00:00:00Z", "2026-10-26T20:00:00Z"
				if allDay {
					start, storedAt, wall = "2026-10-26", "2026-10-26T07:00:00Z", "2026-10-26"
					viewerAt, now = "2026-10-25T15:00:00Z", "2026-10-27T08:00:00Z"
				}
				rule := ""
				if recurring {
					rule = "FREQ=DAILY"
				}
				sc, err := f.s.createScheduleAt(f.ws.ID, f.item.ID, models.ScheduleCreate{Kind: "check", Dtstart: start, Floating: true, Rrule: rule}, rt("2026-10-01T00:00:00Z"))
				if err != nil {
					t.Fatal(err)
				}
				f.exec(t, `UPDATE item_schedules SET roles_origin='native',deadline_days=0,deadline_secs=0,deadline_behavior='lapses' WHERE id=?`, sc.ID)
				f.eval(t, now, 0)
				before := f.reload(t, sc.ItemID)
				view, err := time.LoadLocation("Asia/Tokyo")
				if err != nil {
					t.Fatal(err)
				}
				in := ResolveInput{State: "done", Actor: "user", View: view, OccurrenceAt: rt(viewerAt).Add(5 * 24 * time.Hour)}
				_, err = f.s.resolveOccurrenceAt(f.ws.ID, sc.ItemID, in, rt(now))
				var stale *ErrStaleOccurrence
				if !errors.As(err, &stale) {
					t.Fatalf("unrelated instant: %v, want stale", err)
				}
				in.OccurrenceAt = rt(viewerAt)
				res, err := f.s.resolveOccurrenceAt(f.ws.ID, sc.ItemID, in, rt(now))
				if err != nil {
					t.Fatalf("late floating Done: %v", err)
				}
				if !reflect.DeepEqual(before, res.Schedule) {
					t.Fatal("late Done advanced schedule")
				}
				if f.count(t, `SELECT COUNT(*) FROM schedule_occurrences WHERE schedule_id=? AND occurrence_at=? AND occurrence_wall=? AND state='done' AND actor='user'`, sc.ID, storedAt, wall) != 1 {
					t.Fatal("late Done did not preserve recipient history identity")
				}
			})
		}
	}
}

func TestLapsePreviouslyRecordedMiss(t *testing.T) {
	for _, behavior := range []string{"lapses", "stays_owed"} {
		t.Run(behavior, func(t *testing.T) {
			f := newSchedFixture(t)
			sc := lapseSchedule(t, f, true)
			f.exec(t, `UPDATE item_schedules SET deadline_behavior=? WHERE id=?`, behavior, sc.ID)
			id := newID()
			f.exec(t, `INSERT INTO schedule_changes(id,workspace_id,item_id,schedule_id,change_type,occurrence_key,role,after_json,actor,root_change_id,recorded_at) VALUES(?,?,?,?,'missed_recorded',?,'deadline',?,'system',?,?)`, id, f.ws.ID, sc.ItemID, sc.ID, deadlineOccAt+"|2026-10-26T09:00:00", `{"deadline":"2026-10-26T10:00:00Z"}`, id, "2026-10-26T11:00:00Z")
			before := f.reload(t, sc.ItemID)
			reminder := f.managed(t, before)
			got := f.eval(t, lapseNow, 1)
			if got.Missed != 0 || got.Evaluated != 0 || got.CapHit || f.deadlineEvidence(t) != 1 || f.deadlineNotices(t) != 0 {
				t.Fatalf("recorded miss counted again: %+v", got)
			}
			after := f.reload(t, sc.ItemID)
			if behavior == "lapses" {
				if after.NextAt == nil || *after.NextAt != "2026-10-27T09:00:00Z" || f.occRows(t, sc.ID, "lapsed") != 1 {
					t.Fatalf("recorded miss did not lapse: %+v", after)
				}
			} else if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(reminder, f.managed(t, after)) || f.occTotal(t, sc.ID) != 0 {
				t.Fatal("recorded stays_owed changed")
			}
		})
	}
}

func TestLapsePreConversionDeadlineIgnored(t *testing.T) {
	f := newSchedFixture(t)
	sc := lapseSchedule(t, f, true)
	id := newID()
	f.exec(t, `INSERT INTO schedule_changes(id,workspace_id,item_id,schedule_id,change_type,before_json,after_json,actor,root_change_id,recorded_at) VALUES(?,?,?,?,'update',?,?,'system',?,?)`, id, f.ws.ID, sc.ItemID, sc.ID, `{"roles":{"roles_origin":"legacy_backfill"}}`, `{"roles":{"roles_origin":"native"}}`, id, "2026-10-26T11:00:00Z")
	before := f.reload(t, sc.ItemID)
	got := f.eval(t, lapseNow, 0)
	if got.Missed != 0 || f.deadlineEvidence(t) != 0 || f.deadlineNotices(t) != 0 || f.occTotal(t, sc.ID) != 0 || !reflect.DeepEqual(before, f.reload(t, sc.ItemID)) {
		t.Fatalf("pre-conversion deadline changed: %+v", got)
	}
}

func TestLapseBrokenScheduleKeepsMiss(t *testing.T) {
	for _, broken := range []string{"error_code", "rule"} {
		t.Run(broken, func(t *testing.T) {
			f := newSchedFixture(t)
			sc := lapseSchedule(t, f, true)
			if broken == "error_code" {
				f.exec(t, `UPDATE item_schedules SET error_code='unsupported' WHERE id=?`, sc.ID)
			} else {
				f.exec(t, `UPDATE item_schedules SET rrule='FREQ=BOGUS' WHERE id=?`, sc.ID)
			}
			before := f.reload(t, sc.ItemID)
			reminder := f.managed(t, before)
			for i := 0; i < 2; i++ {
				got := f.eval(t, lapseNow, 0)
				want := 0
				if i == 0 {
					want = 1
				}
				if got.Missed != want || f.deadlineEvidence(t) != 1 || f.deadlineNotices(t) != 1 {
					t.Fatalf("broken schedule miss: %+v", got)
				}
				if f.occTotal(t, sc.ID) != 0 || !reflect.DeepEqual(before, f.reload(t, sc.ItemID)) || !reflect.DeepEqual(reminder, f.managed(t, before)) {
					t.Fatal("broken schedule closed or advanced")
				}
			}
		})
	}
}

func TestLapseDoesNotWalkMissedInstances(t *testing.T) {
	f := newSchedFixture(t)
	sc := lapseSchedule(t, f, true)
	// The legacy missed walk would exceed its scan cap from this old start.
	// Lapse expands only the next occurrence and judges each deadline in turn.
	f.exec(t, `UPDATE item_schedules SET dtstart='2020-01-01T09:00:00',rrule='FREQ=MINUTELY;BYMINUTE=0',anchor_wall=NULL WHERE id=?`, sc.ID)
	before := f.reload(t, sc.ItemID)
	_, _, err := missedOccurrences(before, time.UTC, rt(lapseNow))
	var capErr *schedule.CapError
	if !errors.As(err, &capErr) || capErr.Kind != schedule.CapScan {
		t.Fatalf("missed expansion = %v, want CapScan", err)
	}
	if got := f.eval(t, lapseNow, 0); got.Missed != 1 || f.deadlineEvidence(t) != 2 || f.deadlineNotices(t) != 2 {
		t.Fatalf("lapse without missed expansion: %+v", got)
	}
	after := f.reload(t, sc.ItemID)
	if after.NextAt == nil || *after.NextAt != "2026-10-26T11:00:00Z" || f.occRows(t, sc.ID, "lapsed") != 2 || f.occRows(t, sc.ID, "missed") != 0 {
		t.Fatalf("lapse did not advance occurrence by occurrence: %+v", after)
	}
	if got := f.eval(t, lapseNow, 0); got.Missed != 0 || !reflect.DeepEqual(after, f.reload(t, sc.ItemID)) || f.deadlineEvidence(t) != 2 {
		t.Fatalf("second lapse changed schedule: %+v", got)
	}
}

func TestLapseSkipPreservesComment(t *testing.T) {
	f := newSchedFixture(t)
	sc := lapseSchedule(t, f, true)
	u := f.user(t, "lapse-skip@example.com", "UTC")
	item, err := f.s.GetItem(sc.ItemID)
	if err != nil {
		t.Fatal(err)
	}
	res, err := f.s.resolveOccurrenceAt(f.ws.ID, sc.ItemID, ResolveInput{OccurrenceAt: rt(deadlineOccAt), State: "skip", Actor: "user", Comment: f.comment(item, u.ID, "Skipping this one")}, rt(lapseNow))
	if err != nil {
		t.Fatal(err)
	}
	if res.Comment == nil || res.Comment.Body != "Skipping this one" {
		t.Fatalf("skip comment: %+v", res.Comment)
	}
	if f.deadlineEvidence(t) != 1 || f.deadlineNotices(t) != 1 || f.occTotal(t, sc.ID) != 1 || f.count(t, `SELECT COUNT(*) FROM schedule_occurrences WHERE schedule_id=? AND state='skipped' AND actor='user' AND comment_id=?`, sc.ID, res.Comment.ID) != 1 {
		t.Fatal("skip lost actor, comment or miss")
	}
	if res.Schedule.NextAt == nil || *res.Schedule.NextAt != "2026-10-27T09:00:00Z" {
		t.Fatalf("skip advanced incorrectly: %+v", res.Schedule)
	}
	f.eval(t, lapseNow, 0)
	if f.deadlineEvidence(t) != 1 || f.occTotal(t, sc.ID) != 1 {
		t.Fatal("skip recorded twice")
	}
}

func TestLapseOverlappingDeadlineKeepsNextOccurrence(t *testing.T) {
	f := newSchedFixture(t)
	sc := lapseSchedule(t, f, true)
	f.exec(t, `UPDATE item_schedules SET deadline_days=1,deadline_secs=0 WHERE id=?`, sc.ID)
	if got := f.eval(t, "2026-10-27T09:00:30Z", 0); got.Missed != 1 {
		t.Fatalf("lapse: %+v", got)
	}
	assertLapsed(t, f, sc)
	next := f.reload(t, sc.ItemID)
	if next.NextAt == nil || *next.NextAt != "2026-10-27T09:00:00Z" {
		t.Fatalf("next occurrence: %+v", next)
	}
	if f.occTotal(t, sc.ID) != 1 || f.managed(t, next).RemindAt != *next.NextAt {
		t.Fatal("next occurrence was closed or not armed")
	}
	res, err := f.s.resolveOccurrenceAt(f.ws.ID, sc.ItemID, ResolveInput{OccurrenceAt: rt(*next.NextAt), State: "done", Actor: "user"}, rt("2026-10-27T10:00:00Z"))
	if err != nil {
		t.Fatalf("Done before next deadline: %v", err)
	}
	if res.MissedRecorded != 0 || f.count(t, `SELECT COUNT(*) FROM schedule_occurrences WHERE schedule_id=? AND occurrence_at=? AND state='done'`, sc.ID, *next.NextAt) != 1 || f.deadlineEvidence(t) != 1 {
		t.Fatal("Done did not complete the next occurrence normally")
	}
}

func TestLapseDowntimeClosesEachDueOccurrence(t *testing.T) {
	for _, anchor := range []string{"calendar", "completion"} {
		t.Run(anchor, func(t *testing.T) {
			f := newSchedFixture(t)
			sc := lapseSchedule(t, f, true)
			f.exec(t, `UPDATE item_schedules SET deadline_days=1,deadline_secs=0,anchor=? WHERE id=?`, anchor, sc.ID)
			now := "2026-10-31T09:00:30Z"
			if got := f.eval(t, now, 0); got.Missed != 1 || got.Evaluated != 1 || got.CapHit {
				t.Fatalf("catch-up: %+v", got)
			}
			want, nextAt := 5, "2026-10-31T09:00:00Z"
			if anchor == "completion" {
				want, nextAt = 1, "2026-11-01T09:00:00Z"
			}
			for i := 0; i < want; i++ {
				at := rt(deadlineOccAt).AddDate(0, 0, i)
				wall := at.Format("2006-01-02T15:04:05")
				key := at.Format(time.RFC3339) + "|" + wall
				after := `{"deadline":"` + at.AddDate(0, 0, 1).Format(time.RFC3339) + `"}`
				if f.count(t, `SELECT COUNT(*) FROM schedule_occurrences WHERE schedule_id=? AND occurrence_at=? AND state='lapsed' AND actor='system'`, sc.ID, at.Format(time.RFC3339)) != 1 || f.count(t, `SELECT COUNT(*) FROM schedule_changes WHERE schedule_id=? AND change_type='missed_recorded' AND role='deadline' AND occurrence_key=? AND after_json=? AND actor='system'`, sc.ID, key, after) != 1 {
					t.Fatalf("missing lapse or canonical miss for %s", at)
				}
			}
			if f.occTotal(t, sc.ID) != want || f.deadlineEvidence(t) != want || f.deadlineNotices(t) != want {
				t.Fatalf("history/evidence/notices = %d/%d/%d, want %d each", f.occTotal(t, sc.ID), f.deadlineEvidence(t), f.deadlineNotices(t), want)
			}
			next := f.reload(t, sc.ItemID)
			if next.NextAt == nil || *next.NextAt != nextAt || f.managed(t, next).RemindAt != nextAt {
				t.Fatalf("first not-due occurrence not armed: %+v", next)
			}
			if got := f.eval(t, now, 0); !reflect.DeepEqual(got, DeadlineEvalResult{}) || !reflect.DeepEqual(next, f.reload(t, sc.ItemID)) || f.deadlineEvidence(t) != want || f.deadlineNotices(t) != want {
				t.Fatalf("second pass changed schedule: %+v", got)
			}
		})
	}
}

func TestLapseCatchUpBoundedPerSchedule(t *testing.T) {
	f := newSchedFixture(t)
	sc := lapseSchedule(t, f, true)
	f.exec(t, `UPDATE item_schedules SET deadline_days=1,deadline_secs=0 WHERE id=?`, sc.ID)
	now := rt(deadlineOccAt).AddDate(0, 0, 70).Add(30 * time.Second).Format(time.RFC3339)
	for _, want := range []int{64, 70} {
		if got := f.eval(t, now, 0); got.Missed != 1 || got.Evaluated != 1 || got.CapHit {
			t.Fatalf("bounded pass: %+v", got)
		}
		if f.occTotal(t, sc.ID) != want || f.deadlineEvidence(t) != want || f.deadlineNotices(t) != want {
			t.Fatalf("history/evidence/notices = %d/%d/%d, want %d", f.occTotal(t, sc.ID), f.deadlineEvidence(t), f.deadlineNotices(t), want)
		}
		next := f.reload(t, sc.ItemID)
		if next.NextAt == nil || *next.NextAt != rt(deadlineOccAt).AddDate(0, 0, want).Format(time.RFC3339) {
			t.Fatalf("bounded next: %+v", next)
		}
	}
	if got := f.eval(t, now, 0); !reflect.DeepEqual(got, DeadlineEvalResult{}) {
		t.Fatalf("caught up: %+v", got)
	}
}

func TestLapseRenegotiatePreviouslyRecordedMiss(t *testing.T) {
	for _, behavior := range []string{"lapses", "stays_owed"} {
		for _, scope := range []string{"occurrence", "series"} {
			t.Run(behavior+"/"+scope, func(t *testing.T) {
				f := newSchedFixture(t)
				sc := lapseSchedule(t, f, true)
				f.exec(t, `UPDATE item_schedules SET deadline_behavior=? WHERE id=?`, behavior, sc.ID)
				tx, err := f.s.db.Begin()
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				if err := f.s.pinScheduleTx(tx, f.ws.ID, sc.ItemID); err != nil {
					t.Fatal(err)
				}
				d, _, err := f.s.deadlineStateTx(tx, sc.ID)
				if err != nil || d == nil {
					t.Fatalf("deadline state: %+v %v", d, err)
				}
				if err := f.s.recordDeadlineMissTx(tx, *d); err != nil {
					t.Fatal(err)
				}
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
				before := f.reload(t, sc.ItemID)
				reminder := f.managed(t, before)
				in := models.CommitmentRenegotiateInput{Scope: scope, Reason: "Plans changed", Preview: true}
				if scope == "occurrence" {
					in.Deadline = ptr("2026-10-28T10:00:00Z")
				} else {
					in.DeadlineBehavior = ptr("stays_owed")
				}
				p, err := f.s.renegotiateCommitmentAt(f.ws.ID, sc.ItemID, "user", in, rt(lapseNow), nil)
				if err != nil || p.Preview.MissRecordedFirst {
					t.Fatalf("preview: %+v %v", p, err)
				}
				if f.occTotal(t, sc.ID) != 0 || f.deadlineEvidence(t) != 1 || f.deadlineNotices(t) != 1 || !reflect.DeepEqual(before, f.reload(t, sc.ItemID)) || !reflect.DeepEqual(reminder, f.managed(t, before)) {
					t.Fatal("preview wrote changes")
				}
				in.Preview, in.Revision = false, p.Revision
				_, err = f.s.renegotiateCommitmentAt(f.ws.ID, sc.ItemID, "user", in, rt(lapseNow), nil)
				if behavior == "lapses" {
					if !errors.Is(err, ErrCommitmentChanged) {
						t.Fatalf("apply = %v, want commitment changed", err)
					}
					assertLapsed(t, f, sc)
					if f.count(t, `SELECT COUNT(*) FROM schedule_occurrence_overrides WHERE schedule_id=?`, sc.ID) != 0 || f.count(t, `SELECT COUNT(*) FROM item_schedules WHERE id=? AND deadline_behavior='lapses'`, sc.ID) != 1 {
						t.Fatal("refused edit applied")
					}
				} else {
					if err != nil || f.occTotal(t, sc.ID) != 0 || f.deadlineEvidence(t) != 1 || f.deadlineNotices(t) != 1 {
						t.Fatalf("stays owed apply: %v", err)
					}
					if scope == "occurrence" && f.count(t, `SELECT COUNT(*) FROM schedule_occurrence_overrides WHERE schedule_id=? AND role='deadline' AND value_at=?`, sc.ID, *in.Deadline) != 1 {
						t.Fatal("stays owed edit not applied")
					}
				}
			})
		}
	}
}

func TestLapseTerminalAfterDeadlinePage(t *testing.T) {
	for _, recurring := range []bool{false, true} {
		t.Run(strconv.FormatBool(recurring), func(t *testing.T) {
			f := newSchedFixture(t)
			f.s.db.SetMaxOpenConns(1)
			sc := lapseSchedule(t, f, recurring)
			if recurring {
				until := rt("2026-10-27T15:00:00Z")
				if _, err := f.s.resolveOccurrenceAt(f.ws.ID, sc.ItemID, ResolveInput{ConfirmPastDeadline: true, OccurrenceAt: rt(deadlineOccAt), State: "move", Until: &until, Actor: "user"}, rt("2026-10-26T09:30:00Z")); err != nil {
					t.Fatal(err)
				}
			}
			page, err := f.s.deadlinePage(rt(lapseNow), nil)
			if err != nil {
				t.Fatal(err)
			}
			page, err = f.s.openDeadlineCandidates(f.s.db, page)
			if err != nil || len(page) != 1 {
				t.Fatalf("page: %v %v", page, err)
			}
			before := f.reload(t, sc.ItemID)
			reminder, history := f.managed(t, before), f.occs(t, sc.ID)
			f.exec(t, `UPDATE items SET fields=? WHERE id=?`, `{"status":"done"}`, sc.ItemID)
			if missed, _, err := f.s.evaluateDeadline(page[0], rt(lapseNow)); err != nil || missed {
				t.Fatalf("terminal evaluation: missed=%v err=%v", missed, err)
			}
			if f.deadlineEvidence(t) != 0 || f.deadlineNotices(t) != 0 || !reflect.DeepEqual(before, f.reload(t, sc.ItemID)) || !reflect.DeepEqual(reminder, f.managed(t, before)) || !reflect.DeepEqual(history, f.occs(t, sc.ID)) {
				t.Fatal("terminal item changed after page")
			}
		})
	}
}

func dueLinkedFixture(t *testing.T, n int, behavior string) *linkFix {
	t.Helper()
	f := newLinkFix(t, n)
	for i := 1; i < n; i++ {
		f.exec(t, `UPDATE item_schedules SET deadline_days=0,deadline_secs=3600,deadline_behavior=? WHERE id=?`, behavior, f.scheds[i].ID)
	}
	f.s.SetLinkClockForTesting(func() time.Time { return rt("2030-03-06T12:00:00Z") })
	return f
}

func TestLapseLinkedCascadeRefusesEveryDate(t *testing.T) {
	for _, shape := range []string{"deadline", "target", "two", "root", "recorded", "mixed"} {
		t.Run(shape, func(t *testing.T) {
			f := dueLinkedFixture(t, 4, "lapses")
			role := "target"
			if shape == "deadline" {
				role = "deadline"
			}
			f.linkRaw(t, 0, 1, "target", role, oneDay)
			f.linkRaw(t, 0, 3, "target", "target", oneDay)
			// A sibling that is not due must stay unchanged too.
			f.exec(t, `UPDATE item_schedules SET deadline_days=NULL,deadline_secs=NULL,deadline_behavior=NULL WHERE id=?`, f.scheds[3].ID)
			want := 1
			if shape == "mixed" {
				f.exec(t, `UPDATE item_schedules SET deadline_behavior='stays_owed' WHERE id=?`, f.scheds[2].ID)
				f.linkRaw(t, 0, 2, "target", "target", oneDay)
			}
			if shape == "two" {
				f.linkRaw(t, 0, 2, "target", "target", oneDay)
				want = 2
			}
			if shape == "root" {
				f.exec(t, `UPDATE item_schedules SET deadline_days=0,deadline_secs=3600,deadline_behavior='lapses' WHERE id=?`, f.scheds[0].ID)
				want = 2
			}
			if shape == "recorded" {
				tx, err := f.s.db.Begin()
				if err != nil {
					t.Fatal(err)
				}
				d, _, err := f.s.deadlineStateTx(tx, f.scheds[1].ID)
				if err != nil {
					t.Fatal(err)
				}
				if err := f.s.recordDeadlineMissTx(tx, *d); err != nil {
					t.Fatal(err)
				}
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
			}
			beforeParent, beforeSibling := f.role(t, 0, "target"), f.role(t, 3, "target")
			p, err := f.move(0, "target", "2030-03-10T09:00:00Z", func(in *models.LinkedMoveInput) { in.Preview, in.Reason = true, "Changed plans" })
			if err != nil {
				t.Fatal(err)
			}
			if f.count(t, `SELECT COUNT(*) FROM schedule_occurrences WHERE state='lapsed'`) != 0 {
				t.Fatal("preview lapsed a child")
			}
			apply := func() error {
				_, err := f.move(0, "target", "2030-03-10T09:00:00Z", func(in *models.LinkedMoveInput) {
					in.Revision, in.Reason, in.AcknowledgeViolations = p.Revision, "Changed plans", true
					in.ConfirmPastDeadline = true
				})
				return err
			}
			if err := apply(); !errors.Is(err, ErrCommitmentChanged) {
				t.Fatalf("cascade = %v, want commitment changed", err)
			}
			if f.count(t, `SELECT COUNT(*) FROM schedule_occurrences WHERE state='lapsed'`) != want || f.count(t, `SELECT COUNT(*) FROM schedule_changes WHERE role='deadline' AND change_type='missed_recorded'`) != want {
				t.Fatal("not every due occurrence lapsed once with one miss")
			}
			if (shape != "root" && f.role(t, 0, "target") != beforeParent) || f.role(t, 3, "target") != beforeSibling || f.count(t, `SELECT COUNT(*) FROM schedule_occurrence_overrides`) != 0 || f.count(t, `SELECT COUNT(*) FROM schedule_link_overrides`) != 0 || f.count(t, `SELECT COUNT(*) FROM schedule_changes WHERE change_type='move'`) != 0 {
				t.Fatal("refused cascade moved a date or wrote an override")
			}
			if err := apply(); shape == "root" {
				var field *ScheduleFieldError
				if !errors.As(err, &field) || field.Code != "ended" {
					t.Fatalf("ended root retry = %v", err)
				}
			} else if !errors.Is(err, ErrCommitmentChanged) {
				t.Fatalf("retry = %v", err)
			}
			if f.count(t, `SELECT COUNT(*) FROM schedule_occurrences WHERE state='lapsed'`) != want {
				t.Fatal("retry lapsed twice")
			}
		})
	}
}

func TestLapseLinkedStaysOwedStillMoves(t *testing.T) {
	f := dueLinkedFixture(t, 2, "stays_owed")
	f.linkRaw(t, 0, 1, "target", "deadline", oneDay)
	p, err := f.move(0, "target", "2030-03-10T09:00:00Z", func(in *models.LinkedMoveInput) { in.Preview, in.Reason = true, "Changed plans" })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.move(0, "target", "2030-03-10T09:00:00Z", func(in *models.LinkedMoveInput) { in.Revision, in.Reason = p.Revision, "Changed plans" }); err != nil {
		t.Fatal(err)
	}
	if f.role(t, 1, "deadline") != "2030-03-11T09:00:00Z" || f.count(t, `SELECT COUNT(*) FROM schedule_changes WHERE role='deadline' AND change_type='missed_recorded'`) != 1 || f.count(t, `SELECT COUNT(*) FROM schedule_occurrences WHERE state='lapsed'`) != 0 {
		t.Fatal("stays_owed did not record the miss and move")
	}
}

func TestLapseLinkWriteCommitsLapseWithoutLinkChange(t *testing.T) {
	for _, update := range []bool{false, true} {
		t.Run(strconv.FormatBool(update), func(t *testing.T) {
			f := dueLinkedFixture(t, 2, "lapses")
			if update {
				f.linkRaw(t, 0, 1, "target", "target", oneDay)
			}
			before := renegotiateRows(t, f.s, "schedule_links", "")
			var id string
			if update {
				if err := f.s.db.QueryRow(`SELECT id FROM schedule_links`).Scan(&id); err != nil {
					t.Fatal(err)
				}
			}
			o := models.ScheduleLinkOffset{Mode: "elapsed", ElapsedSecs: 2 * 86400}
			write := func(move models.LinkWriteOptions) (*models.ScheduleLinkResult, error) {
				if update {
					return f.s.UpdateScheduleLink(f.ws.ID, id, models.ScheduleLinkUpdate{Offset: &o, Move: move}, f.allEdit())
				}
				return f.s.CreateScheduleLink(f.ws.ID, models.ScheduleLinkCreate{ParentItemID: f.items[0].ID, ParentRole: "target", ChildItemID: f.items[1].ID, ChildRole: "target", Offset: o, Move: move}, f.allEdit())
			}
			preview, err := write(models.LinkWriteOptions{Preview: true})
			if err != nil {
				t.Fatal(err)
			}
			if f.count(t, `SELECT COUNT(*) FROM schedule_occurrences WHERE state='lapsed'`) != 0 || renegotiateRows(t, f.s, "schedule_links", "") != before {
				t.Fatal("link preview wrote rows")
			}
			_, err = write(models.LinkWriteOptions{Revision: preview.Moved.Revision, AcknowledgeViolations: true})
			if !errors.Is(err, ErrCommitmentChanged) {
				t.Fatalf("link write = %v, want commitment changed", err)
			}
			if renegotiateRows(t, f.s, "schedule_links", "") != before || f.count(t, `SELECT COUNT(*) FROM schedule_link_overrides`) != 0 || f.count(t, `SELECT COUNT(*) FROM schedule_occurrence_overrides`) != 0 {
				t.Fatal("refused link write changed links or dates")
			}
			if f.count(t, `SELECT COUNT(*) FROM schedule_occurrences WHERE state='lapsed'`) != 1 || f.count(t, `SELECT COUNT(*) FROM schedule_changes WHERE role='deadline' AND change_type='missed_recorded'`) != 1 {
				t.Fatal("link write lost lapse or miss")
			}
		})
	}
}
