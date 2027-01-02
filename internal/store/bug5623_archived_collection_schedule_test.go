package store

import (
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// Archiving a collection leaves its items untouched, so the reminder and
// deadline passes have to check the collection themselves. Nothing fires or is
// recorded while it is archived, and the pass after a restore catches up once.
func TestBUG5623_ArchivedCollectionPausesRemindersAndDeadlines(t *testing.T) {
	t.Parallel()

	archive := func(t *testing.T, f *schedFixture) {
		t.Helper()
		if err := f.s.DeleteCollection(f.item.CollectionID, ""); err != nil {
			t.Fatalf("DeleteCollection: %v", err)
		}
	}
	restore := func(t *testing.T, f *schedFixture) {
		t.Helper()
		if _, err := f.s.RestoreCollection(f.ws.ID, f.item.CollectionID); err != nil {
			t.Fatalf("RestoreCollection: %v", err)
		}
	}
	daily := models.ScheduleCreate{Kind: "check", Dtstart: "2026-10-01T09:00", Tz: "UTC", Rrule: "FREQ=DAILY"}

	t.Run("due reminder", func(t *testing.T) {
		f := newSchedFixture(t)
		sc := f.create(t, daily)
		f.force(t, sc, "2026-10-26T09:00:00", "2026-10-26T09:00:00Z", "2026-10-26T09:00:00Z")
		archive(t, f)
		if got := f.fire(t, "2026-10-29T12:00:00Z"); len(got) != 0 {
			t.Fatalf("fired %d reminders in an archived collection, want 0", len(got))
		}
		// A candidate scanned before the archive is refused by the fire itself.
		if got, err := f.s.fireOneReminder(*sc.ReminderID, "2026-10-29T12:00:00Z"); err != nil || got != nil {
			t.Fatalf("stale candidate fired: %+v, %v", got, err)
		}
		if n := f.events(t); n != 0 {
			t.Fatalf("reminder events while archived = %d, want 0", n)
		}
		restore(t, f)
		if got := f.fire(t, "2026-10-29T12:00:00Z"); len(got) != 1 || got[0].ID != *sc.ReminderID {
			t.Fatalf("after the restore fired %+v, want the one reminder", got)
		}
		if got := f.fire(t, "2026-10-29T12:00:30Z"); len(got) != 0 {
			t.Fatalf("fired again after the catch-up: %+v", got)
		}
		if n := f.events(t); n != 1 {
			t.Fatalf("reminder events = %d, want 1", n)
		}
	})

	t.Run("overdue lapsing deadline", func(t *testing.T) {
		f := newSchedFixture(t)
		sc := lapseSchedule(t, f, true)
		stale, err := f.s.deadlinePage(rt(lapseNow), nil)
		if err != nil || len(stale) != 1 {
			t.Fatalf("deadlinePage before the archive: %d rows, %v", len(stale), err)
		}
		archive(t, f)
		if got := f.eval(t, lapseNow, 0); got.Missed != 0 || len(got.Lapsed) != 0 {
			t.Fatalf("archived collection evaluated: %+v", got)
		}
		// A candidate scanned before the archive is refused by the recheck.
		if missed, lapsed, err := f.s.evaluateDeadline(stale[0], rt(lapseNow)); err != nil || missed || lapsed != nil {
			t.Fatalf("stale candidate evaluated: %v %+v %v", missed, lapsed, err)
		}
		if f.deadlineEvidence(t) != 0 || f.deadlineNotices(t) != 0 || f.occTotal(t, sc.ID) != 0 {
			t.Fatalf("while archived: evidence %d, notices %d, closed occurrences %d, want none",
				f.deadlineEvidence(t), f.deadlineNotices(t), f.occTotal(t, sc.ID))
		}
		restore(t, f)
		if got := f.eval(t, lapseNow, 0); got.Missed != 1 || len(got.Lapsed) != 1 {
			t.Fatalf("after the restore: %+v, want one miss and one lapse", got)
		}
		assertLapsed(t, f, sc)
	})

	t.Run("fired reminder awaiting an ack", func(t *testing.T) {
		f := newSchedFixture(t)
		sc := f.create(t, daily)
		f.force(t, sc, "2026-10-26T09:00:00", "2026-10-26T09:00:00Z", "2026-10-26T09:00:00Z")
		if got := f.fire(t, "2026-10-26T12:00:00Z"); len(got) != 1 {
			t.Fatalf("fired %d reminders, want 1", len(got))
		}
		pending := func(want int, when string) {
			t.Helper()
			got, _, err := f.s.ListPendingReminders(f.ws.ID, PendingReminderScope{}, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != want {
				t.Fatalf("pending reminders %s = %d, want %d", when, len(got), want)
			}
		}
		pending(1, "before the archive")
		archive(t, f)
		pending(0, "while archived")
		restore(t, f)
		pending(1, "after the restore")
	})
}
