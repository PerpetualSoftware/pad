package schedule

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The two rules the far-RDATE tests use. Both are non-elapsed (a BYxxx list),
// so they walk from Start; the first has 48 instants a day (a 3.8 year scan
// limit), the second one a day (its 10000-occurrence sample reads on to 2058).
const (
	seekDenseRule  = "FREQ=MINUTELY;BYMINUTE=0,30"
	seekDailyRule  = "FREQ=MINUTELY;BYHOUR=9;BYMINUTE=0"
	seekDenseStart = "2031-01-01T00:00"
	seekDailyStart = "2031-01-01T09:00"
)

func seekSpec(t *testing.T, rule, start string, rdates ...string) *Compiled {
	t.Helper()
	spec := pinned(t, "UTC", start, rule)
	for _, r := range rdates {
		spec.RDates = append(spec.RDates, mustWall(t, r))
	}
	return compile(t, spec)
}

// An RDATE past the scan limit is read against its neighbours; the window is
// not refused for being far from Start.
func TestMinGapAcceptsAnRDateBeyondTheScanLimit(t *testing.T) {
	rows := []struct {
		name, rule, start, rdate string
		within, want             time.Duration
	}{
		{"dense rule, RDATE 5.4 years out", seekDenseRule, seekDenseStart, "2036-06-01T00:15", 16 * time.Minute, 15 * time.Minute},
		{"daily rule, RDATE past the 10000-occurrence sample", seekDailyRule, seekDailyStart, "2062-01-01T09:30", 31 * time.Minute, 30 * time.Minute},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			c := seekSpec(t, r.rule, r.start, r.rdate)
			// within is just over the distance to the neighbour, so the window must be read for the gap to show.
			gap, _, err := c.MinGap(r.within, DefaultLimits)
			if err != nil || gap != r.want {
				t.Fatalf("gap = %v err = %v; want %v and no error", gap, err, r.want)
			}
		})
	}
}

// A far RDATE inside the floor of a rule instant is measured, not skipped.
func TestMinGapRefusesAFarRDateInsideTheFloor(t *testing.T) {
	rows := []struct {
		name, rule, start, rdate string
	}{
		{"dense rule", seekDenseRule, seekDenseStart, "2036-06-01T00:35"},
		{"daily rule", seekDailyRule, seekDailyStart, "2062-01-01T09:05"},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			c := seekSpec(t, r.rule, r.start, r.rdate)
			gap, _, err := c.MinGap(15*time.Minute, DefaultLimits)
			if err != nil || gap != 5*time.Minute {
				t.Fatalf("gap = %v err = %v; want 5m and no error", gap, err)
			}
		})
	}
}

// 1000 RDATEs (100 under the race detector), each beyond the scan limit, still fit the shared work budget.
// Only correctness is asserted; the elapsed time is logged.
func TestMinGapThousandFarRDatesWithinTheGapBudget(t *testing.T) {
	spec := pinned(t, "UTC", seekDenseStart, seekDenseRule)
	at := time.Date(2031, 1, 1, 0, 15, 0, 0, time.UTC)
	n := 1000
	if raceSample {
		n = 100 // the race detector walks past the fixed 1 s work budget at 1000
	}
	for i := 0; i < n; i++ {
		spec.RDates = append(spec.RDates, mustWall(t, at.Add(time.Duration(i)*87*time.Hour+time.Duration(i)*30*time.Minute).Format("2006-01-02T15:04")))
	}
	c := compile(t, spec)
	started := time.Now()
	gap, _, err := c.MinGap(16*time.Minute, DefaultLimits)
	t.Logf("MinGap with %d far RDATEs took %v", n, time.Since(started))
	if err != nil || gap != 15*time.Minute {
		t.Fatalf("gap = %v err = %v; want 15m and no error", gap, err)
	}
}

// An EXDATE that removes the RDATE, or the rule instant next to it, changes
// the answer: the exclusion is honoured on a far window.
func TestMinGapHonoursAnExDateOnAFarRDate(t *testing.T) {
	build := func(ex ...string) *Compiled {
		spec := pinned(t, "UTC", seekDenseStart, seekDenseRule)
		spec.RDates = []Wall{mustWall(t, "2036-06-01T00:35")}
		for _, e := range ex {
			spec.ExDates = append(spec.ExDates, mustWall(t, e))
		}
		return compile(t, spec)
	}
	rows := []struct {
		name string
		ex   []string
		want time.Duration
	}{
		{"nothing excluded", nil, 5 * time.Minute},
		{"the RDATE excluded", []string{"2036-06-01T00:35"}, 30 * time.Minute},
		{"the near rule instant excluded", []string{"2036-06-01T00:30"}, 30 * time.Minute},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			gap, _, err := build(r.ex...).MinGap(15*time.Minute, DefaultLimits)
			if err != nil || gap != r.want {
				t.Fatalf("gap = %v err = %v; want %v and no error", gap, err, r.want)
			}
		})
	}
}

// What cannot be read in time or through a no-match stretch is still a cap of
// its own kind, never the scan cap.
func TestMinGapFarRDateStillReportsCapTimeAndCapStall(t *testing.T) {
	c := seekSpec(t, seekDenseRule, seekDenseStart, "2036-06-01T00:35")
	_, _, err := c.MinGap(15*time.Minute, Limits{MaxGapWork: time.Nanosecond})
	var ce *CapError
	if !errors.As(err, &ce) || ce.Kind != CapTime {
		t.Fatalf("err = %v; want CapTime", err)
	}

	// A rule that fires only on a leap day at 09:00: the sample stalls after its
	// first instant, and the window around a far RDATE walks a no-match stretch.
	sparse := seekSpec(t, "FREQ=MINUTELY;BYMONTH=2;BYMONTHDAY=29;BYHOUR=9;BYMINUTE=0", "2032-02-29T09:00", "2062-01-01T09:05")
	_, _, err = sparse.MinGap(15*time.Minute, Limits{MaxSteps: 20})
	if !errors.As(err, &ce) || ce.Kind != CapStall {
		t.Fatalf("err = %v; want CapStall", err)
	}
}

// A seeked window is the same window a walk from Start gives: for every rule
// shape, zone and offset, between(seek) equals between(no seek), with and
// without RDATEs and EXDATEs inside the window.
func TestSeekMatchesWalkFromStart(t *testing.T) {
	rules := []struct {
		rule   string
		maxDay int // the farthest offset from Start worth walking from Start
	}{
		{"FREQ=MINUTELY;BYMINUTE=0,15,30,45", 400},
		{"FREQ=MINUTELY;INTERVAL=7;BYHOUR=9,10", 400},
		{"FREQ=HOURLY;INTERVAL=5;BYHOUR=3,8,13,23", 400},
		{"FREQ=HOURLY;BYMINUTE=10,50", 400},
		{"FREQ=DAILY;INTERVAL=3", 9000},
		{"FREQ=DAILY;BYHOUR=2,3;BYMINUTE=30", 9000},
		{"FREQ=WEEKLY", 9000},
		{"FREQ=WEEKLY;INTERVAL=2;WKST=SU;BYDAY=MO,SU,FR", 9000},
		{"FREQ=MONTHLY;INTERVAL=5", 9000},
		{"FREQ=MONTHLY;BYMONTHDAY=31", 9000},
		{"FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-1", 9000},
		{"FREQ=MONTHLY;BYDAY=1MO,-1FR;BYSETPOS=2", 9000},
		{"FREQ=MONTHLY;INTERVAL=2;BYDAY=-1FR", 9000},
		{"FREQ=YEARLY;INTERVAL=3", 9000},
		{"FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=29", 9000},
		{"FREQ=YEARLY;BYWEEKNO=1,53;BYDAY=MO", 9000},
		{"FREQ=YEARLY;BYMONTH=3,10;BYDAY=1SU", 9000},
		{"FREQ=DAILY;UNTIL=20340101T000000Z", 1000},
		{"FREQ=WEEKLY;BYDAY=TU;UNTIL=20311201T000000Z", 1000}, // spent for the later windows
		{"FREQ=DAILY;COUNT=3000", 3000},
	}
	zones := []struct{ zone, view string }{
		{"UTC", "UTC"}, {"America/New_York", "UTC"}, {"Australia/Lord_Howe", "UTC"}, {"", "America/New_York"},
	}
	// Offsets in days from Start (2031-01-31), including the days around the
	// 2031 DST changes of New York (Mar 9, Nov 2) and Lord Howe (Apr 6, Oct 5).
	offsets := []int{0, 1, 2, 5, 36, 37, 64, 65, 66, 100, 246, 247, 274, 275, 276, 400, 700, 1000, 2000, 3000, 5000, 9000}
	lim := Limits{MaxInstances: 1 << 20, MaxWindow: 400 * 24 * time.Hour, MaxDuration: time.Minute}
	origin := time.Date(2031, 1, 31, 0, 0, 0, 0, time.UTC)
	dayWalls := func(allDay bool, at time.Time) string {
		if allDay {
			return at.Format("2006-01-02")
		}
		return at.Format("2006-01-02T15:04")
	}
	format := func(occ []Occurrence) []string { return ats(occ) }
	for _, rc := range rules {
		for _, z := range zones {
			for _, allDay := range []bool{false, true} {
				if allDay && !(z.zone == "America/New_York" || z.zone == "") {
					continue
				}
				if allDay && (strings.Contains(rc.rule, "LY;BYMINUTE") || strings.Contains(rc.rule, "MINUTELY") || strings.Contains(rc.rule, "HOURLY") || strings.Contains(rc.rule, "BYHOUR")) {
					continue // a time of day has no place on an all-day schedule
				}
				name := fmt.Sprintf("%s/%s/allday=%v", rc.rule, z.zone, allDay)
				t.Run(name, func(t *testing.T) {
					view, err := time.LoadLocation(z.view)
					if err != nil {
						t.Fatal(err)
					}
					rule := rc.rule
					if z.zone == "" { // a floating schedule has no instant: UNTIL is a wall
						rule = strings.Replace(rule, "T000000Z", "T000000", 1)
					}
					build := func(rdates, exdates []string) *Compiled {
						spec := Spec{Start: mustWall(t, dayWalls(allDay, origin.Add(10*time.Hour+30*time.Minute))), Zone: z.zone, Floating: z.zone == "", Rule: rule}
						for _, r := range rdates {
							spec.RDates = append(spec.RDates, mustWall(t, r))
						}
						for _, e := range exdates {
							spec.ExDates = append(spec.ExDates, mustWall(t, e))
						}
						return compile(t, spec)
					}
					seen := 0
					defer func() {
						if seen == 0 {
							t.Errorf("no window held an occurrence: the comparison proves nothing")
						}
					}()
					for _, off := range offsets {
						if off > rc.maxDay {
							continue
						}
						from := origin.AddDate(0, 0, off).Add(time.Duration(off%24)*time.Hour + 17*time.Minute)
						days := 1 + off%5 // a window of a few days for a sub-daily rule, of a year for a coarse one
						if rc.maxDay > 1000 {
							days += 360
						}
						to := from.Add(time.Duration(days) * 24 * time.Hour)
						var rdates, exdates []string
						base := build(nil, nil)
						plain, perr := base.between(from, to, view, lim, false)
						if perr != nil {
							t.Fatalf("off %d: walk from Start: %v", off, perr)
						}
						rdates = []string{dayWalls(allDay, from.Add(26*time.Hour+10*time.Minute)), dayWalls(allDay, from.Add(-30*time.Hour))}
						if len(plain) > 1 {
							exdates = []string{dayWalls(allDay, plain[1].Wall.naive())}
						}
						seen += len(plain)
						for _, variant := range []*Compiled{base, build(rdates, nil), build(rdates, exdates)} {
							want, werr := variant.between(from, to, view, lim, false)
							got, gerr := variant.between(from, to, view, lim, true)
							if werr != nil || gerr != nil {
								t.Fatalf("off %d: errors %v / %v", off, werr, gerr)
							}
							if fmt.Sprint(format(got)) != fmt.Sprint(format(want)) {
								t.Fatalf("off %d window %v..%v:\nseek %v\nwalk %v", off, from, to, format(got), format(want))
							}
						}
					}
				})
			}
		}
	}
}
