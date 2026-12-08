package store

import (
	"errors"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// closedCreateCounts is every row a schedule create writes for the item.
func (f *schedFixture) closedCreateCounts(t *testing.T) [3]int {
	t.Helper()
	return [3]int{
		f.count(t, `SELECT COUNT(*) FROM item_schedules WHERE item_id = ?`, f.item.ID),
		f.count(t, `SELECT COUNT(*) FROM item_reminders WHERE item_id = ?`, f.item.ID),
		f.count(t, `SELECT COUNT(*) FROM schedule_changes WHERE item_id = ?`, f.item.ID),
	}
}

func (f *schedFixture) createCommitment(t *testing.T) (*models.ItemSchedule, error) {
	t.Helper()
	return f.s.CreateCommitmentSchedule(f.ws.ID, f.item.ID,
		models.ScheduleCreate{Kind: "check", Dtstart: "2030-03-04T09:00", Tz: "UTC", Rrule: "FREQ=DAILY"},
		models.CommitmentRolesInput{})
}

// BUG-5062: a new schedule on a closed item would never fire or appear on an
// agenda, so the create is refused and nothing is written.
func TestCreateCommitmentScheduleRefusesClosedItem(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, schema, status string }{
		{"delivering", `{"fields":[{"key":"status","type":"select","options":["open","done","cancelled"]}]}`, "done"},
		{"abandoned", `{"fields":[{"key":"status","type":"select","options":["open","done","cancelled"]}]}`, "cancelled"},
		{"case folded", `{"fields":[{"key":"status","type":"select","options":["open","Done"]}]}`, "Done"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newSchedFixture(t)
			f.exec(t, `UPDATE collections SET schema=? WHERE id=?`, tc.schema, f.item.CollectionID)
			f.exec(t, `UPDATE items SET fields=? WHERE id=?`, `{"status":"`+tc.status+`"}`, f.item.ID)
			_, err := f.createCommitment(t)
			var closed *ErrItemClosed
			if !errors.As(err, &closed) {
				t.Fatalf("create = %v, want ErrItemClosed", err)
			}
			if closed.DoneField != "status" || closed.ItemStatus != tc.status {
				t.Fatalf("refusal = %+v", closed)
			}
			if got := f.closedCreateCounts(t); got != [3]int{} {
				t.Fatalf("refused create wrote rows (schedules, reminders, journal) = %v", got)
			}
		})
	}
}

func TestCreateCommitmentScheduleOpenItemUnchanged(t *testing.T) {
	t.Parallel()
	f := newSchedFixture(t)
	if _, err := f.createCommitment(t); err != nil {
		t.Fatalf("create on an open item: %v", err)
	}
	if got := f.closedCreateCounts(t); got[0] != 1 || got[1] != 1 {
		t.Fatalf("rows (schedules, reminders, journal) = %v", got)
	}
}

// A done field that cannot hold any terminal value never makes an item closed,
// even when the stored value matches a default terminal word.
func TestCreateCommitmentScheduleNoTerminalDoneField(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, schema string }{
		{"no done field", `{"fields":[]}`},
		{"select without terminal option", `{"fields":[{"key":"status","type":"select","options":["draft","published"]}]}`},
		{"number", `{"fields":[{"key":"status","type":"number"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newSchedFixture(t)
			f.exec(t, `UPDATE collections SET schema=? WHERE id=?`, tc.schema, f.item.CollectionID)
			f.exec(t, `UPDATE items SET fields=? WHERE id=?`, `{"status":"done"}`, f.item.ID)
			if _, err := f.createCommitment(t); err != nil {
				t.Fatalf("create: %v", err)
			}
		})
	}
}

// The one-shot reminder door creates a run-once commitment whose alarm is a
// managed reminder, which never fires on a closed item (reminders.go fire
// scan), so it is refused the same way and writes nothing.
func TestReminderCreateRefusesClosedItem(t *testing.T) {
	t.Parallel()
	f := newSchedFixture(t)
	f.exec(t, `UPDATE items SET fields=? WHERE id=?`, `{"status":"done"}`, f.item.ID)
	_, err := f.s.CreateReminder(f.ws.ID, f.item.ID, "2030-03-04T09:00:00Z")
	var closed *ErrItemClosed
	if !errors.As(err, &closed) {
		t.Fatalf("one-shot reminder on a closed item = %v, want ErrItemClosed", err)
	}
	for _, table := range []string{"item_schedules", "item_reminders"} {
		var n int
		if err := f.s.db.QueryRow(f.s.q(`SELECT COUNT(*) FROM `+table+` WHERE item_id=?`), f.item.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("%s rows = %d, want 0", table, n)
		}
	}
}

// The one-shot door's reuse branch re-arms an ended simple carrier in place.
// On a closed item it is refused the same way, and the carrier stays ended
// with no alarm (BUG-5062).
func TestReminderReuseRefusesClosedItem(t *testing.T) {
	t.Parallel()
	f := newSchedFixture(t)
	sc, err := f.s.CreateCommitmentSchedule(f.ws.ID, f.item.ID, models.ScheduleCreate{Dtstart: "2099-01-01T00:00:00", Tz: "UTC"}, models.CommitmentRolesInput{})
	if err != nil {
		t.Fatal(err)
	}
	f.exec(t, `DELETE FROM item_reminders WHERE schedule_id=?`, sc.ID)
	f.exec(t, `UPDATE item_schedules SET next_at=NULL,next_wall=NULL,ended_at=? WHERE id=?`, past, sc.ID)
	f.exec(t, `UPDATE items SET fields=? WHERE id=?`, `{"status":"done"}`, f.item.ID)
	_, err = f.s.CreateReminder(f.ws.ID, f.item.ID, "2099-03-01T00:00:00Z")
	var closed *ErrItemClosed
	if !errors.As(err, &closed) {
		t.Fatalf("reuse on a closed item = %v, want ErrItemClosed", err)
	}
	if after := f.reload(t, f.item.ID); after.EndedAt == nil || after.ReminderID != nil {
		t.Fatalf("refusal revived the carrier: %+v", after)
	}
}
