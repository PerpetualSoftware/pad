package store

import (
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// TASK-5416: a schedule write returns the row it committed, even when another
// writer deletes the schedule right after the commit.
func TestScheduleWritesReturnTheirOwnCommittedRow(t *testing.T) {
	t.Parallel()
	for name, write := range map[string]func(*schedFixture, *models.ItemSchedule) (*models.ItemSchedule, error){
		"update": func(f *schedFixture, _ *models.ItemSchedule) (*models.ItemSchedule, error) {
			return f.s.updateScheduleAt(f.ws.ID, f.item.ID, models.ScheduleUpdate{LeadMinutes: ptr(5)}, schedNow)
		},
		"resolve": func(f *schedFixture, sc *models.ItemSchedule) (*models.ItemSchedule, error) {
			res, err := f.s.resolveOccurrenceAt(f.ws.ID, f.item.ID, ResolveInput{OccurrenceAt: rt(*sc.NextAt), State: "done", Actor: "user"}, rt(ackNow))
			if err != nil {
				return nil, err
			}
			return res.Schedule, nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSchedFixture(t)
			sc := f.create(t, dailyUTC)
			f.s.afterScheduleWriteCommit = func() {
				if deleted, err := f.s.DeleteSchedule(f.ws.ID, f.item.ID); err != nil || !deleted {
					t.Errorf("concurrent delete: deleted=%v err=%v", deleted, err)
				}
			}
			got, err := write(f, sc)
			if err != nil {
				t.Fatal(err)
			}
			if got == nil || got.ID != sc.ID {
				t.Fatalf("returned %+v, want the row this write committed", got)
			}
		})
	}
}
