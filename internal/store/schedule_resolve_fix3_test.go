package store

import (
	"fmt"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/schedule"
)

// TASK-4103 C2b-ii r3 fixes. Each test is red at 3d50ef5e6: production passes
// time.Now() with nanoseconds, and the resolve tests' clock now does too.

// completionAtClock uses x's location for the stored wall, which identifies
// a floating occurrence in the assignee's zone.
func (f *schedFixture) completionAtClock(t *testing.T, in models.ScheduleCreate, x, nowT time.Time, assignee string) *models.ItemSchedule {
	t.Helper()
	item, sc := f.mk(t, in, "2026-10-01T00:00:00Z")
	if in.Floating {
		f.assign(t, item.ID, assignee)
	}
	f.exec(t, `UPDATE item_schedules SET next_at = ?, next_wall = ? WHERE id = ?`, NormalizeInstant(x), wallOf(x).String(), sc.ID)
	res, err := f.s.resolveOccurrenceAt(f.ws.ID, item.ID, ResolveInput{OccurrenceAt: x, State: "done", Actor: "user"}, nowT)
	if err != nil {
		t.Fatalf("resolve at %s: %v", nowT.Format(time.RFC3339Nano), err)
	}
	return res.Schedule
}

// A repeated-half completion, three-hour grid: the next is done+3h exactly.
func TestCompletionNanosecondClockRepeatedHalf(t *testing.T) {
	t.Parallel()
	f := newSchedFixture(t)
	got := f.completionAtClock(t, models.ScheduleCreate{Kind: "check", Dtstart: "2026-10-20T00:30", Tz: "America/New_York", Rrule: "FREQ=HOURLY;INTERVAL=3", Anchor: "completion"},
		rt("2026-11-01T14:00:00Z"), rt("2026-11-01T15:30:00Z").Add(500*time.Millisecond), "")
	if got.NextAt == nil || *got.NextAt != "2026-11-01T18:30:00Z" {
		t.Errorf("next_at = %v, want 2026-11-01T18:30:00Z", deref(got.NextAt))
	}
}

// A huge INTERVAL never steps the start out of the years a wall can name.
func TestCompletionHugeIntervalNanosecondClock(t *testing.T) {
	t.Parallel()
	f := newSchedFixture(t)
	got := f.completionAtClock(t, models.ScheduleCreate{Kind: "check", Dtstart: "2026-10-20T00:30", Tz: "America/New_York", Rrule: "FREQ=HOURLY;INTERVAL=300000", Anchor: "completion"},
		rt("2026-11-01T14:00:00Z"), rt("2026-11-01T15:30:00Z").Add(500*time.Millisecond), "")
	want := rt("2026-11-01T15:30:00Z").Add(300000 * time.Hour).Format(time.RFC3339)
	if got.NextAt == nil || *got.NextAt != want {
		t.Errorf("next_at = %v, want %s", deref(got.NextAt), want)
	}
}

// The one whole-second row: a clock with no fraction behaves the same.
func TestCompletionWholeSecondClock(t *testing.T) {
	t.Parallel()
	f := newSchedFixture(t)
	got := f.completionAtClock(t, models.ScheduleCreate{Kind: "check", Dtstart: "2026-10-20T00:30", Tz: "America/New_York", Rrule: "FREQ=HOURLY;INTERVAL=3", Anchor: "completion"},
		rt("2026-11-01T14:00:00Z"), rt("2026-11-01T15:30:00Z"), "")
	if got.NextAt == nil || *got.NextAt != "2026-11-01T18:30:00Z" {
		t.Errorf("next_at = %v, want 2026-11-01T18:30:00Z", deref(got.NextAt))
	}
}

// transitions returns the instants in [2026, 2028) where loc's offset changes.
func transitions(loc *time.Location) []time.Time {
	var out []time.Time
	_, prev := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).In(loc).Zone()
	for at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC); at.Before(time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC)); at = at.Add(time.Hour) {
		if _, off := at.In(loc).Zone(); off != prev {
			lo, hi := at.Add(-time.Hour), at // the change is in (lo, hi]
			for hi.Sub(lo) > time.Second {
				mid := lo.Add(hi.Sub(lo) / 2)
				if _, o := mid.In(loc).Zone(); o == prev {
					lo = mid
				} else {
					hi = mid
				}
			}
			out = append(out, hi.Truncate(time.Second))
			prev = off
		}
	}
	return out
}

// Every 2026 and 2027 transition, spans from a minute to three hours, done
// before, inside and after it, with sub-second digits: no error, next is
// done+span (done+2*span when resolving done+span early), and the anchor
// is the first grid start that reads back to itself.
// Kathmandu has no transition in those years, so it is pinned at exactly 0 and
// runs at two fixed instants instead, for its +05:45 offset (local 00:00, 11:45).
func TestCompletionElapsedTransitionTable(t *testing.T) {
	t.Parallel()
	zones := []struct {
		name  string
		min   int
		synth []time.Time
	}{{"America/New_York", 4, nil}, {"Europe/London", 4, nil}, {"Australia/Lord_Howe", 4, nil},
		{"Asia/Kathmandu", 0, []time.Time{rt("2026-03-14T18:15:00Z"), rt("2026-11-01T06:00:00Z")}}}
	spans := []struct {
		rule string
		d    time.Duration
	}{{"FREQ=MINUTELY", time.Minute}, {"FREQ=MINUTELY;INTERVAL=7", 7 * time.Minute}, {"FREQ=HOURLY", time.Hour}, {"FREQ=HOURLY;INTERVAL=2", 2 * time.Hour}, {"FREQ=HOURLY;INTERVAL=3", 3 * time.Hour}}
	offsets := []time.Duration{-150 * time.Minute, -61 * time.Minute, -30 * time.Minute, -time.Second, 0, time.Second, 29*time.Minute + 59*time.Second, 59 * time.Minute, 90 * time.Minute, 150 * time.Minute}
	type sample struct {
		off             time.Duration
		floating, early bool
	}
	var pinned []sample
	for _, off := range offsets {
		pinned = append(pinned, sample{off: off})
	}
	pinned = append(pinned, sample{off: -time.Second, early: true}, sample{off: 0, early: true})
	var choices [3]int
	ran := 0
	for _, z := range zones {
		loc, err := time.LoadLocation(z.name)
		if err != nil {
			t.Fatal(err)
		}
		trs := transitions(loc)
		if len(trs) < z.min {
			t.Fatalf("%s: found %d transitions, want at least %d", z.name, len(trs), z.min)
		}
		if z.synth != nil {
			if len(trs) != 0 {
				t.Fatalf("%s: found %d transitions, want 0 for a zone run at fixed instants", z.name, len(trs))
			}
			trs = z.synth
		}
		f := newSchedFixture(t)
		samples := pinned
		var assignee string
		if z.name == "America/New_York" || z.name == "Australia/Lord_Howe" {
			assignee = f.user(t, "floating@example.com", z.name).ID
			for _, off := range []time.Duration{-time.Second, 0, 29*time.Minute + 59*time.Second, 90 * time.Minute} {
				samples = append(samples, sample{off: off, floating: true})
			}
		}
		exact := func(at time.Time) bool {
			return schedule.Resolve(loc, wallOf(at.In(loc))).Equal(at)
		}
		for _, tr := range trs {
			for _, sp := range spans {
				back := sp.d
				for back < time.Hour {
					back += sp.d
				}
				for _, row := range samples {
					done := tr.Add(row.off).Add(123456789 * time.Nanosecond)
					d0 := done.Truncate(time.Second)
					name := fmt.Sprintf("%s %s done=%s floating=%t early=%t", z.name, sp.rule, done.Format(time.RFC3339Nano), row.floating, row.early)
					in := models.ScheduleCreate{Kind: "check", Dtstart: "2026-10-20T00:30", Tz: z.name, Rrule: sp.rule, Anchor: "completion"}
					x, next := d0.Add(-time.Hour), d0.Add(sp.d)
					if row.floating {
						in.Floating, in.Tz = true, ""
						for !exact(x) {
							x = x.Add(-time.Hour)
						}
					}
					if row.early {
						x, next = next, d0.Add(2*sp.d)
					}
					got := f.completionAtClock(t, in, x.In(loc), done, assignee)
					ran++
					wantWall := wallOf(next.In(loc))
					if deref(got.NextWall) != wantWall.String() {
						t.Errorf("%s: next_wall = %v, want %s", name, deref(got.NextWall), wantWall)
					}
					if row.floating {
						// An armed floating row stores the wall's earliest possible instant.
						next = schedule.Resolve(boundZone, wantWall).UTC()
					}
					if deref(got.NextAt) != next.Format(time.RFC3339) {
						t.Errorf("%s: next_at = %v, want %s", name, deref(got.NextAt), next.Format(time.RFC3339))
					}
					if got.AnchorWall == nil {
						t.Errorf("%s: no anchor_wall", name)
						continue
					}
					w, err := schedule.ParseWall(*got.AnchorWall)
					if err != nil {
						t.Fatal(err)
					}
					a := schedule.Resolve(loc, w)
					var want time.Time
					for i, candidate := range []time.Time{d0, d0.Add(sp.d), d0.Add(-back)} {
						if exact(candidate) {
							want = candidate
							choices[i]++
							break
						}
					}
					if !a.Equal(want) {
						t.Errorf("%s: anchor_wall %s resolves to %s, want %s", name, *got.AnchorWall, a.Format(time.RFC3339), want.Format(time.RFC3339))
					}
					if g := wallOf(a.In(loc)); g != w {
						t.Errorf("%s: anchor_wall %s does not read back to its own instant (%s)", name, *got.AnchorWall, a.Format(time.RFC3339))
					}
				}
			}
		}
	}
	t.Logf("transition table ran %d resolves, expected anchor choices %v", ran, choices)
	const want = (3*4+2)*5*(10+2) + 2*4*5*4 // pinned (including early), plus floating
	if ran != want {
		t.Errorf("table ran %d rows, want %d", ran, want)
	}
	for i, n := range choices {
		if n == 0 {
			t.Errorf("anchor candidate %d was never expected", i)
		}
	}
}
