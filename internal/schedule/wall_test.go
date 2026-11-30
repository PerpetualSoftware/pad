package schedule

import (
	"errors"
	"testing"
	"time"
)

func TestParseWall(t *testing.T) {
	ok := []struct {
		in   string
		want Wall
	}{
		{"2025-03-09", Wall{Year: 2025, Month: 3, Day: 9, AllDay: true}},
		{"2025-03-09T02:30", Wall{Year: 2025, Month: 3, Day: 9, Hour: 2, Minute: 30}},
		{"2025-03-09T02:30:15", Wall{Year: 2025, Month: 3, Day: 9, Hour: 2, Minute: 30, Second: 15}},
		{"2024-02-29T23:59:59", Wall{Year: 2024, Month: 2, Day: 29, Hour: 23, Minute: 59, Second: 59}},
		{"1970-01-01", Wall{Year: 1970, Month: 1, Day: 1, AllDay: true}},
		{"2200-12-31", Wall{Year: 2200, Month: 12, Day: 31, AllDay: true}},
	}
	for _, c := range ok {
		got, err := ParseWall(c.in)
		if err != nil || got != c.want {
			t.Errorf("ParseWall(%q) = %+v, %v; want %+v", c.in, got, err, c.want)
		}
	}
	bad := []string{
		"", "2025-03-09T02:30Z", "2025-03-09T02:30:00Z", "2025-03-09T02:30:00+05:00",
		"2025-03-09T24:00", "2025-03-09T24:00:00", "2025-02-30", "2025-02-29", "2025-13-01",
		"2025-03-09T02:30:00.5", "2025-03-09 02:30", " 2025-03-09", "2025-3-9", "20250309",
		"2025-03-09T25:00", "2025-03-09T02:60", "2025-03-09T02:30:60", "1969-12-31", "2201-01-01",
		"2025-03-09T02:30:00 America/New_York",
	}
	for _, in := range bad {
		_, err := ParseWall(in)
		var me *MalformedError
		if !errors.Is(err, ErrMalformed) || !errors.As(err, &me) || me.Code != CodeWall {
			t.Errorf("ParseWall(%q) err = %v; want CodeWall", in, err)
		}
	}
}

func TestWallStringRoundTrip(t *testing.T) {
	for _, in := range []string{"2025-03-09", "2025-03-09T02:30:00", "1970-01-01T00:00:00", "2200-12-31T23:59:59"} {
		w, err := ParseWall(in)
		if err != nil {
			t.Fatal(err)
		}
		if got := w.String(); got != in {
			t.Errorf("String() = %q; want %q", got, in)
		}
	}
	// The short timed form normalises to seconds.
	w, _ := ParseWall("2025-03-09T02:30")
	if got := w.String(); got != "2025-03-09T02:30:00" {
		t.Errorf("String() = %q", got)
	}
	_ = time.UTC
}

func TestWallBefore(t *testing.T) {
	rows := []struct {
		a, b string
		want bool
	}{
		{"2025-03-09T02:30", "2025-03-09T03:00", true},
		{"2025-03-09T03:00", "2025-03-09T02:30", false},
		{"2025-03-09T02:30", "2025-03-09T02:30", false},
		{"2025-03-09", "2025-03-09T00:00:01", true},
		{"2025-03-09T23:59:59", "2025-03-10", true},
	}
	for _, r := range rows {
		if got := mustWall(t, r.a).Before(mustWall(t, r.b)); got != r.want {
			t.Errorf("%s.Before(%s) = %v, want %v", r.a, r.b, got, r.want)
		}
	}
}

func TestEarliestAndLatestInstant(t *testing.T) {
	rows := []struct {
		name, zone, wall, earliest, latest string
	}{
		{"ny-normal", "America/New_York", "2025-01-15T09:00", "2025-01-15T14:00:00Z", "2025-01-15T14:00:00Z"},
		// A gap reading resolves after the gap (07:30Z), while 03:00, a later
		// reading, resolves earlier (07:00Z): the earliest bound is below both.
		{"ny-gap", "America/New_York", "2025-03-09T02:30", "2025-03-09T06:30:00Z", "2025-03-09T07:30:00Z"},
		// An overlap reading resolves to its first instant (05:30Z); its second
		// pass, 06:30Z, is the latest an earlier-or-equal reading can land.
		{"ny-overlap", "America/New_York", "2025-11-02T01:30", "2025-11-02T05:30:00Z", "2025-11-02T06:30:00Z"},
		{"utc", "UTC", "2025-03-09T02:30", "2025-03-09T02:30:00Z", "2025-03-09T02:30:00Z"},
	}
	for _, r := range rows {
		loc := mustLoc(t, r.zone)
		w := mustWall(t, r.wall)
		if got := EarliestInstant(loc, w).Format(time.RFC3339); got != r.earliest {
			t.Errorf("%s: EarliestInstant = %s, want %s", r.name, got, r.earliest)
		}
		if got := LatestInstant(loc, w).Format(time.RFC3339); got != r.latest {
			t.Errorf("%s: LatestInstant = %s, want %s", r.name, got, r.latest)
		}
	}
	w := mustWall(t, "2025-03-09T02:30")
	if got := EarliestInstant(nil, w); !got.Equal(w.naive()) {
		t.Errorf("EarliestInstant(nil) = %s, want the naive reading", got)
	}
	if got := LatestInstant(nil, w); !got.Equal(w.naive()) {
		t.Errorf("LatestInstant(nil) = %s, want the naive reading", got)
	}
}

// Every reading at or after w resolves no earlier than EarliestInstant(w), and
// every reading at or before w no later than LatestInstant(w), minute by
// minute across New York's 2025 gap and overlap.
func TestEarliestAndLatestInstantBoundResolve(t *testing.T) {
	ny := mustLoc(t, "America/New_York")
	for _, day := range []string{"2025-03-09T00:00", "2025-11-02T00:00"} {
		base := mustWall(t, day).naive()
		var walls []Wall
		for m := 0; m <= 5*60; m++ {
			n := base.Add(time.Duration(m) * time.Minute)
			walls = append(walls, Wall{Year: n.Year(), Month: n.Month(), Day: n.Day(), Hour: n.Hour(), Minute: n.Minute()})
		}
		for i, w := range walls {
			lo, hi := EarliestInstant(ny, w), LatestInstant(ny, w)
			for j, r := range walls {
				at := Resolve(ny, r)
				if j >= i && at.Before(lo) {
					t.Fatalf("%s resolves to %s, before EarliestInstant(%s) = %s", r, at, w, lo)
				}
				if j <= i && at.After(hi) {
					t.Fatalf("%s resolves to %s, after LatestInstant(%s) = %s", r, at, w, hi)
				}
			}
		}
	}
}
