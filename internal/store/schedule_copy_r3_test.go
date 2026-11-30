package store

import (
	"errors"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// TASK-4104 D3 r3: the move catch-up and the exhausted verdict read the SOURCE
// schedule in the source recipient's zone.

// laSource assigns the source item to a Los Angeles user who is not a member of
// B (so a copy or move drops the assignee and B's recipient is the copier, UTC)
// and creates a floating daily 09:00 schedule whose outstanding occurrence is
// the 29th. Its early bound (next_at, UTC+14) is the 28th 19:00Z, already past
// at copyNow; its instant in Los Angeles is 16:00Z, still ahead.
func laSource(t *testing.T, c *schedCopy, rrule string) *models.ItemSchedule {
	t.Helper()
	la := createTestUser(t, c.s, "d3r3-la@example.com", "lar3", "password123")
	if _, err := c.s.SetUserTimezoneIfUnset(la.ID, "America/Los_Angeles"); err != nil {
		t.Fatal(err)
	}
	c.exec(t, `UPDATE items SET assigned_user_id = ? WHERE id = ?`, la.ID, c.src.ID)
	sc := c.schedule(t, models.ScheduleCreate{Kind: "check", Dtstart: "2026-10-01T09:00", Floating: true, Rrule: rrule})
	c.exec(t, `UPDATE item_schedules SET next_at = ?, next_wall = ? WHERE id = ?`, "2026-10-28T19:00:00Z", "2026-10-29T09:00:00", sc.ID)
	return sc
}

// tokyoSource has resolved the Tokyo 29th and is waiting for the 30th. Its
// assignee is not a member of B, so B reads the schedule in the copier's LA zone.
func tokyoSource(t *testing.T, c *schedCopy, rrule string) *models.ItemSchedule {
	t.Helper()
	tokyo := createTestUser(t, c.s, "task4221-tokyo@example.com", "tokyo4221", "password123")
	if _, err := c.s.SetUserTimezoneIfUnset(tokyo.ID, "Asia/Tokyo"); err != nil {
		t.Fatal(err)
	}
	c.exec(t, `UPDATE items SET assigned_user_id = ? WHERE id = ?`, tokyo.ID, c.src.ID)
	sc := c.schedule(t, models.ScheduleCreate{Kind: "check", Dtstart: "2026-10-01T09:00", Floating: true, Rrule: rrule})
	c.exec(t, `UPDATE item_schedules SET next_at = ?, next_wall = ? WHERE id = ?`, "2026-10-29T19:00:00Z", "2026-10-30T09:00:00", sc.ID)
	return sc
}

func laCopyRequest(t *testing.T, c *schedCopy, move bool) CrossWorkspaceCopyRequest {
	t.Helper()
	la := createTestUser(t, c.s, "task4221-la@example.com", "la4221", "password123")
	if _, err := c.s.SetUserTimezoneIfUnset(la.ID, "America/Los_Angeles"); err != nil {
		t.Fatal(err)
	}
	if err := c.s.AddWorkspaceMember(c.wsB.ID, la.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	req := c.req()
	req.Actor, req.ActorUserID = la.ID, la.ID
	req.SourceItemID, req.ArchiveSource, req.scheduleNow = c.src.ID, move, copyNow
	return req
}

func TestMoveWestDoesNotReArmAWallTheSourceAlreadyFired(t *testing.T) {
	t.Parallel()
	c := newSchedCopy(t)
	tokyoSource(t, c, "FREQ=DAILY")
	res, err := c.s.CopyItemAcrossWorkspaces(laCopyRequest(t, c, true))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Schedule.Carried {
		t.Fatalf("report = %+v, want carried", res.Schedule)
	}
	b := c.sched(t, c.wsB.ID, res.Item.ID)
	if b == nil {
		t.Fatal("no schedule in the destination")
	}
	if got := derefStr(b.NextWall); got != "2026-10-30T09:00:00" {
		t.Errorf("destination next_wall = %q, want 2026-10-30T09:00:00", got)
	}
	if got := c.tick(t, "2026-10-29T16:01:00Z", c.wsB.ID); len(got) != 0 {
		t.Errorf("destination fired %d reminders for a wall already delivered in the source, want 0", len(got))
	}
}

func TestCopyWestKeepsTheFirstWallAfterNow(t *testing.T) {
	t.Parallel()
	c := newSchedCopy(t)
	tokyoSource(t, c, "FREQ=DAILY")
	res, err := c.s.CopyItemAcrossWorkspaces(laCopyRequest(t, c, false))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Schedule.Carried {
		t.Fatalf("report = %+v, want carried", res.Schedule)
	}
	b := c.sched(t, c.wsB.ID, res.Item.ID)
	if b == nil {
		t.Fatal("no schedule in the destination")
	}
	if got := derefStr(b.NextWall); got != "2026-10-29T09:00:00" {
		t.Fatalf("destination next_wall = %q, want 2026-10-29T09:00:00", got)
	}
}

func TestMoveWestCarriesTheSnoozeOfTheSourcesPendingWall(t *testing.T) {
	t.Parallel()
	c := newSchedCopy(t)
	sc := tokyoSource(t, c, "FREQ=DAILY")
	const snooze = "2026-10-30T18:00:00Z"
	c.exec(t, `UPDATE item_schedules SET next_override_at = ? WHERE id = ?`, snooze, sc.ID)
	res, err := c.s.CopyItemAcrossWorkspaces(laCopyRequest(t, c, true))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Schedule.Carried {
		t.Fatalf("report = %+v, want carried", res.Schedule)
	}
	b := c.sched(t, c.wsB.ID, res.Item.ID)
	if b == nil {
		t.Fatal("no schedule in the destination")
	}
	if got := derefStr(b.NextWall); got != "2026-10-30T09:00:00" {
		t.Errorf("destination next_wall = %q, want 2026-10-30T09:00:00", got)
	}
	if got := derefStr(b.NextOverrideAt); got != snooze {
		t.Errorf("destination next_override_at = %q, want %q", got, snooze)
	}
}

// r3-1: an ARMED floating occurrence is due by its recipient-zone instant, not
// by next_at (the early bound). Here it is not due, so a move arms B fresh (the
// 30th in UTC) instead of carrying the 29th and firing it at once.
func TestMoveDoesNotCatchUpAnArmedFloatingOccurrenceAheadInTheRecipientZone(t *testing.T) {
	t.Parallel()
	c := newSchedCopy(t)
	laSource(t, c, "FREQ=DAILY")
	res := c.do(t, true)
	if !res.Schedule.Carried {
		t.Fatalf("report = %+v", res.Schedule)
	}
	b := c.sched(t, c.wsB.ID, res.Item.ID)
	if b == nil || b.NextWall == nil || *b.NextWall != "2026-10-30T09:00:00" {
		t.Fatalf("destination next_wall = %v, want the 30th (armed fresh, nothing caught up)", b)
	}
	if got := c.tick(t, "2026-10-29T12:01:00Z", c.wsB.ID); len(got) != 0 {
		t.Fatalf("the move fired the occurrence at once: %+v", got)
	}
}

// r3-2: the rule is spent in the destination's zone (UTC: the last wall, the
// 29th 09:00, is behind) but the source's outstanding occurrence is still ahead
// in its own (Los Angeles 16:00Z). A move would lose it, so it is refused and
// the source stays live; a copy keeps today's "exhausted" skip.
func TestMoveRefusesWhenTheRuleIsSpentOnlyInTheDestinationZone(t *testing.T) {
	t.Parallel()
	c := newSchedCopy(t)
	sc := laSource(t, c, "FREQ=DAILY;UNTIL=20261029T090000")
	before := c.sched(t, c.wsA.ID, c.src.ID)
	itemsB := countItemsIn(t, c.s, c.wsB.ID)

	// The preflight answers the same.
	if _, err := c.s.PreviewScheduleCarry(c.s.db, c.wsA.ID, c.src.ID, "", c.actor, true, copyNow); err == nil {
		t.Error("preview of the move did not refuse")
	} else {
		var nc *ScheduleNotCarriedError
		if !errors.As(err, &nc) || nc.Reason != reasonExhaustedInDestZone {
			t.Errorf("preview err = %v", err)
		}
	}
	if rep, err := c.s.PreviewScheduleCarry(c.s.db, c.wsA.ID, c.src.ID, "", c.actor, false, copyNow); err != nil || rep.Skipped != "exhausted" {
		t.Errorf("copy preview = %+v, %v; want skipped exhausted", rep, err)
	}

	req := c.req()
	req.SourceItemID, req.ArchiveSource, req.scheduleNow = c.src.ID, true, copyNow
	_, err := c.s.CopyItemAcrossWorkspaces(req)
	var refused *ScheduleNotCarriedError
	if !errors.As(err, &refused) || refused.Reason != reasonExhaustedInDestZone {
		t.Fatalf("move err = %v, want ScheduleNotCarriedError %q", err, reasonExhaustedInDestZone)
	}
	if live, _ := c.s.GetItem(c.src.ID); live == nil {
		t.Error("the source was archived despite the refusal")
	}
	if got := countItemsIn(t, c.s, c.wsB.ID); got != itemsB {
		t.Errorf("destination items %d -> %d", itemsB, got)
	}
	a := c.sched(t, c.wsA.ID, c.src.ID)
	if a == nil || a.EndedAt != nil || a.NextWall == nil || a.NextAt == nil || a.UpdatedAt != before.UpdatedAt {
		t.Errorf("source schedule = %+v, want live and untouched (was %+v)", a, before)
	}
	if n, _, _ := c.managed(t, sc.ID); n != 1 {
		t.Errorf("source managed rows = %d, want 1", n)
	}

	res := c.do(t, false)
	if res.Item == nil || res.Schedule.Carried || res.Schedule.Skipped != "exhausted" {
		t.Errorf("copy report = %+v, want skipped exhausted", res.Schedule)
	}
	if a := c.sched(t, c.wsA.ID, c.src.ID); a == nil || a.EndedAt != nil {
		t.Errorf("a plain copy touched the source schedule: %+v", a)
	}
}

// HQ1: a move carries a snooze that is still ahead, whether the snoozed
// occurrence is ahead (fresh path, same occurrence) or due (catch-up path); a
// snooze at or before now is spent and the due occurrence fires at once.
func TestMoveCarriesASnoozeStillAhead(t *testing.T) {
	t.Parallel()
	t.Run("pending occurrence ahead", func(t *testing.T) {
		t.Parallel()
		c := newSchedCopy(t)
		sc := c.scheduleFuture(t, daily()) // the 30th 09:00Z
		c.exec(t, `UPDATE item_schedules SET next_override_at = ? WHERE id = ?`, "2026-10-30T15:00:00Z", sc.ID)
		res := c.do(t, true)
		b := c.sched(t, c.wsB.ID, res.Item.ID)
		if b == nil || b.NextWall == nil || *b.NextWall != "2026-10-30T09:00:00" || b.NextOverrideAt == nil || *b.NextOverrideAt != "2026-10-30T15:00:00Z" {
			t.Fatalf("destination = %+v, want the 30th snoozed to 15:00Z", b)
		}
		if n, at, fired := c.managed(t, b.ID); n != 1 || fired || at != "2026-10-30T14:30:00Z" {
			t.Errorf("managed row = %d %s fired=%v, want armed at 14:30Z", n, at, fired)
		}
	})
	t.Run("due occurrence, snooze ahead", func(t *testing.T) {
		t.Parallel()
		c := newSchedCopy(t)
		sc := c.schedule(t, daily())
		c.forcePast(t, sc)
		c.exec(t, `UPDATE item_schedules SET next_override_at = ? WHERE id = ?`, "2026-10-29T15:00:00Z", sc.ID)
		c.exec(t, `UPDATE item_reminders SET remind_at = ? WHERE schedule_id = ?`, "2026-10-29T14:30:00Z", sc.ID)
		res := c.do(t, true)
		b := c.sched(t, c.wsB.ID, res.Item.ID)
		if b == nil || b.NextWall == nil || *b.NextWall != "2026-10-28T09:00:00" || b.NextOverrideAt == nil {
			t.Fatalf("destination = %+v, want the 28th still snoozed", b)
		}
		if got := c.tick(t, "2026-10-29T12:01:00Z", c.wsB.ID); len(got) != 0 {
			t.Fatalf("the snoozed occurrence fired early: %+v", got)
		}
		if got := c.tick(t, "2026-10-29T15:00:00Z", c.wsB.ID); len(got) != 1 {
			t.Fatalf("after the snooze the destination fired %d, want 1", len(got))
		}
	})
	t.Run("due occurrence, snooze spent", func(t *testing.T) {
		t.Parallel()
		c := newSchedCopy(t)
		sc := c.schedule(t, daily())
		c.forcePast(t, sc)
		c.exec(t, `UPDATE item_schedules SET next_override_at = ? WHERE id = ?`, "2026-10-29T10:00:00Z", sc.ID)
		res := c.do(t, true)
		b := c.sched(t, c.wsB.ID, res.Item.ID)
		if b == nil || b.NextWall == nil || *b.NextWall != "2026-10-28T09:00:00" || b.NextOverrideAt != nil {
			t.Fatalf("destination = %+v, want the 28th with no override", b)
		}
		if got := c.tick(t, "2026-10-29T12:01:00Z", c.wsB.ID); len(got) != 1 {
			t.Fatalf("destination fired %d, want the catch-up once", len(got))
		}
	})
}

// r5: the two 01:30 walls in a pinned hourly fall-back overlap are different
// occurrences. A move carries the snooze only when the pending instant matches.
func TestMoveCarriesPinnedSnoozeByInstantDuringFallBack(t *testing.T) {
	t.Parallel()
	const first = "2026-11-01T05:30:00Z"
	const snooze = "2026-11-01T07:30:00Z"
	for _, tc := range []struct {
		name, pendingAt, wantOverride string
	}{
		{"second 01:30 does not match first", "2026-11-01T06:30:00Z", ""},
		{"first 01:30 matches first", first, snooze},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := newSchedCopy(t)
			now := rt("2026-11-01T05:00:00Z")
			sc, err := c.s.createScheduleAt(c.wsA.ID, c.src.ID, models.ScheduleCreate{
				Kind: "check", Dtstart: "2026-11-01T00:30", Tz: "America/New_York", Rrule: "FREQ=HOURLY",
			}, now)
			if err != nil {
				t.Fatal(err)
			}
			if derefStr(sc.NextWall) != "2026-11-01T01:30:00" || derefStr(sc.NextAt) != first {
				t.Fatalf("setup: next wall = %q at %q, want first 01:30", derefStr(sc.NextWall), derefStr(sc.NextAt))
			}
			c.exec(t, `UPDATE item_schedules SET next_at = ?, next_override_at = ? WHERE id = ?`, tc.pendingAt, snooze, sc.ID)
			c.exec(t, `UPDATE item_reminders SET remind_at = ? WHERE schedule_id = ?`, snooze, sc.ID)
			req := c.req()
			req.SourceItemID, req.ArchiveSource, req.scheduleNow = c.src.ID, true, now
			res := c.copy(t, req)
			if !res.Schedule.Carried {
				t.Fatalf("report = %+v, want carried", res.Schedule)
			}
			b := c.sched(t, c.wsB.ID, res.Item.ID)
			if b == nil || derefStr(b.NextWall) != "2026-11-01T01:30:00" || derefStr(b.NextAt) != first {
				t.Fatalf("destination = %+v, want first 01:30 at %s", b, first)
			}
			if got := derefStr(b.NextOverrideAt); got != tc.wantOverride {
				t.Errorf("destination snooze = %q, want %q", got, tc.wantOverride)
			}
			wantRemindAt := first
			if tc.wantOverride != "" {
				wantRemindAt = tc.wantOverride
			}
			if n, at, fired := c.managed(t, b.ID); n != 1 || fired || at != wantRemindAt {
				t.Errorf("managed row = %d %s fired=%v, want one armed row at %s", n, at, fired, wantRemindAt)
			}
		})
	}
}

// r4-1: an unreadable outstanding occurrence must not be lost by a move.
// A copy still arms from the rule without reading the source occurrence.
func unreadableSource(t *testing.T, c *schedCopy, floating bool) *models.ItemSchedule {
	t.Helper()
	if floating {
		sc := laSource(t, c, "FREQ=DAILY")
		c.exec(t, `UPDATE item_schedules SET next_wall = 'unreadable' WHERE id = ?`, sc.ID)
		return sc
	}
	sc := c.schedule(t, daily())
	c.exec(t, `UPDATE item_schedules SET next_at = 'unreadable' WHERE id = ?`, sc.ID)
	return sc
}

func TestMoveRefusesWhenTheSourceOccurrenceCannotBeRead(t *testing.T) {
	t.Parallel()
	for _, floating := range []bool{true, false} {
		name := "pinned next_at"
		if floating {
			name = "floating next_wall"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newSchedCopy(t)
			sc := unreadableSource(t, c, floating)
			before := c.sched(t, c.wsA.ID, c.src.ID)
			itemsB := countItemsIn(t, c.s, c.wsB.ID)
			schedulesB := c.count(t, `SELECT COUNT(*) FROM item_schedules WHERE workspace_id = ?`, c.wsB.ID)

			_, err := c.s.PreviewScheduleCarry(c.s.db, c.wsA.ID, c.src.ID, "", c.actor, true, copyNow)
			var refused *ScheduleNotCarriedError
			if !errors.As(err, &refused) || refused.Reason != "schedule:unreadable" {
				t.Errorf("preview err = %v, want ScheduleNotCarriedError schedule:unreadable", err)
			}
			req := c.req()
			req.SourceItemID, req.ArchiveSource, req.scheduleNow = c.src.ID, true, copyNow
			_, err = c.s.CopyItemAcrossWorkspaces(req)
			if !errors.As(err, &refused) || refused.Reason != "schedule:unreadable" {
				t.Errorf("move err = %v, want ScheduleNotCarriedError schedule:unreadable", err)
			}
			if live, _ := c.s.GetItem(c.src.ID); live == nil {
				t.Error("the refused move archived the source")
			}
			if got := countItemsIn(t, c.s, c.wsB.ID); got != itemsB {
				t.Errorf("destination items %d -> %d", itemsB, got)
			}
			if got := c.count(t, `SELECT COUNT(*) FROM item_schedules WHERE workspace_id = ?`, c.wsB.ID); got != schedulesB {
				t.Errorf("destination schedules %d -> %d", schedulesB, got)
			}
			a := c.sched(t, c.wsA.ID, c.src.ID)
			if a == nil || a.EndedAt != nil || derefStr(a.NextWall) != derefStr(before.NextWall) || derefStr(a.NextAt) != derefStr(before.NextAt) || a.UpdatedAt != before.UpdatedAt {
				t.Errorf("source schedule = %+v, want live and unchanged (was %+v)", a, before)
			}
			if n, _, fired := c.managed(t, sc.ID); n != 1 || fired {
				t.Errorf("source managed rows = %d fired=%v, want one unfired row", n, fired)
			}
		})
	}
}

func TestCopyWithAnUnreadableSourceOccurrenceKeepsTodaysBehaviour(t *testing.T) {
	t.Parallel()
	for _, floating := range []bool{true, false} {
		name := "pinned next_at"
		if floating {
			name = "floating next_wall"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newSchedCopy(t)
			unreadableSource(t, c, floating)
			before := c.sched(t, c.wsA.ID, c.src.ID)
			res := c.do(t, false)
			if !res.Schedule.Carried || res.Schedule.Skipped != "" {
				t.Fatalf("copy report = %+v, want carried fresh", res.Schedule)
			}
			b := c.sched(t, c.wsB.ID, res.Item.ID)
			if b == nil || b.NextWall == nil || *b.NextWall != "2026-10-30T09:00:00" {
				t.Errorf("destination = %+v, want the 30th armed fresh", b)
			}
			a := c.sched(t, c.wsA.ID, c.src.ID)
			if a == nil || a.EndedAt != nil || derefStr(a.NextWall) != derefStr(before.NextWall) || derefStr(a.NextAt) != derefStr(before.NextAt) || a.UpdatedAt != before.UpdatedAt {
				t.Errorf("source schedule = %+v, want live and unchanged (was %+v)", a, before)
			}
		})
	}
}
