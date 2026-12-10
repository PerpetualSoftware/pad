package schedule

import (
	"errors"
	"sort"
	"time"

	"github.com/PerpetualSoftware/pad/internal/schedule/internal/rrule"
)

// wallMargin is how far past the query bound the wall-clock walk continues.
// Resolve is not monotonic inside a DST gap, and the offsets of a zone differ
// by at most 26 hours, so a wall reading 48 hours past a bound resolves past it
// (TASK-4100). The walk is bounded on the wall reading, never on an instant.
const wallMargin = 48 * time.Hour

var (
	rruleFreq = map[string]rrule.Frequency{
		freqYearly: rrule.YEARLY, freqMonthly: rrule.MONTHLY, freqWeekly: rrule.WEEKLY,
		freqDaily: rrule.DAILY, freqHourly: rrule.HOURLY, freqMinutely: rrule.MINUTELY,
	}
	rruleDay = [7]rrule.Weekday{rrule.SU, rrule.MO, rrule.TU, rrule.WE, rrule.TH, rrule.FR, rrule.SA}
)

// readingOf is the wall clock of an instant in loc, labelled UTC.
func readingOf(t time.Time, loc *time.Location) time.Time {
	t = t.In(loc)
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.UTC)
}

func wallOf(t time.Time, allDay bool) Wall {
	w := Wall{Year: t.Year(), Month: t.Month(), Day: t.Day(), AllDay: allDay}
	if !allDay {
		w.Hour, w.Minute, w.Second = t.Hour(), t.Minute(), t.Second()
	}
	return w
}

// zoneFor is the zone the wall readings resolve in.
func (c *Compiled) zoneFor(view *time.Location) (*time.Location, error) {
	if c.zone != nil {
		return c.zone, nil
	}
	if view == nil {
		return nil, ErrViewRequired
	}
	return view, nil
}

// bound is the walk key past which nothing can still land at or before t.
func (c *Compiled) bound(t time.Time, loc *time.Location) time.Time {
	if c.elapsed {
		return t
	}
	return readingOf(t, loc).Add(wallMargin)
}

// until converts UNTIL into the engine's time space: the instant for an
// elapsed rule, a UTC-labelled wall for the wall-clock path. A Z UNTIL is an
// instant bound, so on the wall-clock path the library gets a generous wall
// (the UNTIL reading plus wallMargin) and afterUntil filters each resolved
// instant exactly (TASK-4100).
func (c *Compiled) until(loc *time.Location) time.Time {
	u := c.rule.Until
	if u.Kind == untilKindInst {
		if c.elapsed {
			return u.Instant
		}
		return readingOf(u.Instant, loc).Add(wallMargin)
	}
	w := u.Wall
	if u.Kind == untilKindDate { // inclusive through the end of that day
		w.Hour, w.Minute, w.Second, w.AllDay = 23, 59, 59, false
	}
	if c.elapsed {
		return Resolve(loc, w)
	}
	return w.naive()
}

// untilSpent says the rule's UNTIL lies wholly before q, so the rule can add
// nothing at or after it (TASK-4100). The wall-clock test carries a
// wallMargin of slack for the non-monotonic gap.
func (c *Compiled) untilSpent(loc *time.Location, q time.Time) bool {
	if c.rule == nil || c.rule.Until == nil {
		return false
	}
	if c.elapsed {
		return c.until(loc).Before(q)
	}
	return c.until(loc).Add(wallMargin).Before(readingOf(q, loc))
}

// afterUntil says an occurrence of the rule falls past a Z UNTIL, compared on
// the resolved instant, inclusive. An RDATE is not bound by UNTIL. Elapsed
// rules compare instants in the library already (TASK-4100).
func (c *Compiled) afterUntil(o Occurrence) bool {
	if c.elapsed || c.rule == nil || c.rule.Until == nil || c.rule.Until.Kind != untilKindInst || !o.At.After(c.rule.Until.Instant) {
		return false
	}
	for _, d := range c.spec.RDates {
		if d == o.Wall {
			return false
		}
	}
	return true
}

// conv maps a wall reading into the library's time space: a UTC-labelled wall
// on the wall-clock path (so time.Date never guesses in a gap and Resolve maps
// each result), a real instant on the elapsed path.
func (c *Compiled) conv(loc *time.Location) func(Wall) time.Time {
	if c.elapsed {
		return func(w Wall) time.Time { return Resolve(loc, w) }
	}
	return func(w Wall) time.Time { return w.naive() }
}

// newRule builds the library's rule generator alone, budgeted at steps (TASK-4100).
// The elapsed path fast-forwards it to base so the distance from Start costs
// nothing. It is nil when there is no rule or the rule is spent before base.
// With seek, the wall-clock path starts at a period boundary just before base
// as well (seekStart), so the distance from Start costs nothing there either.
func (c *Compiled) newRule(loc *time.Location, base time.Time, steps int64, seek bool) (*rrule.RRule, error) {
	r := c.rule
	if r == nil || c.untilSpent(loc, base) {
		return nil, nil
	}
	dtstart, count := c.conv(loc)(c.spec.Start), r.Count
	var origin time.Time // the schedule's own start, when the walk starts later
	if seek && !c.elapsed && count == 0 {
		if s, ok := c.seekStart(loc, base); ok {
			origin, dtstart = dtstart, s
		}
	}
	if c.elapsed && base.After(dtstart) {
		step := time.Duration(max(r.Interval, 1)) * periodUnit[r.Freq]
		k := int64(base.Sub(dtstart) / step)
		if r.Count > 0 {
			if k >= int64(r.Count) {
				return nil, nil
			}
			count = r.Count - int(k)
		}
		dtstart = dtstart.Add(time.Duration(k) * step)
	}
	rr, err := rrule.NewRRule(c.options(loc, dtstart, count, origin))
	if err != nil {
		return nil, malformed(CodeUnsupported, "", "", "the rule could not be expanded")
	}
	rr.SetBudget(steps)
	return rr, nil
}

// seekStart is where a wall-clock walk for a window beginning at base can start
// without changing what it yields from base on. It is a period boundary of the
// rule's own grid (a whole number of INTERVAL periods from Start, in the walls'
// UTC-labelled space) at least one INTERVAL period before the earliest wall that
// can still resolve to base or later (wallMargin before it). The first period
// the library reads therefore lies wholly before that wall, so the instants it
// drops as before its dtstart resolve before base, and every later period is
// generated whole: BYSETPOS, BYWEEKNO and nth-BYDAY see the periods they would
// have seen. false: base is too near Start to save anything.
func (c *Compiled) seekStart(loc *time.Location, base time.Time) (time.Time, bool) {
	r := c.rule
	d0 := c.spec.Start.naive()
	t := readingOf(base, loc).Add(-wallMargin)
	n := int64(max(r.Interval, 1))
	if !t.After(d0) {
		return time.Time{}, false
	}
	clock := func(y int, m time.Month, d int) time.Time {
		return time.Date(y, m, d, d0.Hour(), d0.Minute(), d0.Second(), 0, time.UTC)
	}
	var k int64
	var s time.Time
	switch r.Freq {
	case freqMinutely, freqHourly:
		step := time.Duration(n) * periodUnit[r.Freq]
		if k = int64(t.Sub(d0)/step) - 1; k > 0 {
			s = d0.Add(time.Duration(k) * step)
		}
	case freqDaily, freqWeekly:
		days := n
		if r.Freq == freqWeekly {
			days = 7 * n
		}
		if k = int64(t.Sub(d0)/(24*time.Hour))/days - 1; k > 0 {
			s = d0.AddDate(0, 0, int(k*days))
		}
	case freqMonthly:
		dm := int64(t.Year()-d0.Year())*12 + int64(t.Month()-d0.Month())
		if k = dm/n - 1; k > 0 {
			s = clock(d0.Year(), d0.Month()+time.Month(k*n), 1)
		}
	case freqYearly:
		if k = int64(t.Year()-d0.Year())/n - 1; k > 0 {
			s = clock(d0.Year()+int(k*n), time.January, 1)
		}
	}
	return s, k > 0
}

// options builds the library's rule options. A non-zero origin is the
// schedule's own start when dtstart is a later seek point: the library takes the
// month, day of month and weekday a rule defaults to from dtstart, so they are
// pinned from the origin here, under the library's own conditions.
func (c *Compiled) options(loc *time.Location, dtstart time.Time, count int, origin time.Time) rrule.ROption {
	r := c.rule
	o := rrule.ROption{
		Freq: rruleFreq[r.Freq], Dtstart: dtstart, Interval: r.Interval, Count: count,
		Bysetpos: r.BySetPos, Bymonth: r.ByMonth, Bymonthday: r.ByMonthDay, Byyearday: r.ByYearDay,
		Byweekno: r.ByWeekNo, Byhour: r.ByHour, Byminute: r.ByMinute, Bysecond: r.BySecond,
	}
	if r.Wkst != "" {
		o.Wkst = rruleDay[weekdays[r.Wkst]]
	}
	for _, d := range r.ByDay {
		wd := rruleDay[d.Day]
		o.Byweekday = append(o.Byweekday, wd.Nth(d.N))
	}
	if !origin.IsZero() && len(o.Byweekno) == 0 && len(o.Byyearday) == 0 && len(o.Bymonthday) == 0 && len(o.Byweekday) == 0 {
		switch r.Freq {
		case freqYearly:
			if len(o.Bymonth) == 0 {
				o.Bymonth = []int{int(origin.Month())}
			}
			o.Bymonthday = []int{origin.Day()}
		case freqMonthly:
			o.Bymonthday = []int{origin.Day()}
		case freqWeekly:
			o.Byweekday = []rrule.Weekday{rruleDay[origin.Weekday()]}
		}
	}
	if r.Until != nil {
		o.Until = c.until(loc)
	}
	return o
}

// probeSynced says whether the rule alone produces Start as its first
// instance. A rule that exhausts its step budget before any instance (it never
// matches, or only far away) counts as unsynced, not as an error.
func (c *Compiled) probeSynced() (bool, error) {
	loc := c.zone
	if loc == nil {
		loc = time.UTC
	}
	rr, err := c.newRule(loc, time.Time{}, DefaultLimits.MaxSteps, false)
	if err != nil || rr == nil {
		return false, err
	}
	synced := false
	err = guard(func() error {
		t, ok := rr.Iterator()()
		synced = ok && t.Equal(c.spec.Start.naive()) &&
			!c.afterUntil(Occurrence{At: Resolve(loc, c.spec.Start), Wall: c.spec.Start})
		return nil
	})
	return err == nil && synced, err
}

// merger merges the three streams of a schedule in library order: the rule's
// generator, budgeted, alone; the RDATEs, a sorted slice; and the EXDATEs, a set.
// The library's rrule.Set is not used to expand, so the schedule's correctness
// does not rest on what the set does inside (TASK-4100).
type merger struct {
	rule     rrule.Next
	rr       *rrule.RRule // nil: no rule stream
	head     time.Time    // the rule's next candidate, when has
	has      bool
	ruleDone bool // the rule stream returned nothing more: it ended, or it stalled
	rdates   []time.Time
	ex       map[int64]bool
	last     time.Time
	lim      Limits
	deadline time.Time
}

// seekWindow says a walk reads one window only: it starts its rule near base
// (seekStart) and drops the RDATEs and EXDATEs that cannot matter to it, so
// the walk costs the window rather than the distance from Start or the number
// of RDATEs. hi is the walk key past which nothing is read.
type seekWindow struct{ hi time.Time }

func (c *Compiled) newMerger(loc *time.Location, base time.Time, lim Limits, seek *seekWindow) (*merger, error) {
	rr, err := c.newRule(loc, base, lim.MaxSteps, seek != nil)
	if err != nil {
		return nil, err
	}
	conv := c.conv(loc)
	m := &merger{rr: rr, ex: map[int64]bool{}, lim: lim, deadline: time.Now().Add(lim.MaxDuration)}
	if rr != nil {
		m.rule = rr.Iterator()
	} else {
		m.ruleDone = true
	}
	// keep says a key can matter to the walk. Below lo it resolves before base (the
	// wall-clock lo is wallMargin under it, the same slack as the bound above);
	// above hi the walk has ended.
	keep := func(time.Time) bool { return true }
	if seek != nil {
		lo := base
		if !c.elapsed {
			lo = readingOf(base, loc).Add(-wallMargin)
		}
		keep = func(k time.Time) bool { return !k.Before(lo) && !k.After(seek.hi) }
	}
	for _, w := range c.spec.RDates {
		if k := conv(w); keep(k) {
			m.rdates = append(m.rdates, k)
		}
	}
	if k := conv(c.spec.Start); c.rule == nil && keep(k) {
		m.rdates = append(m.rdates, k)
	}
	sort.Slice(m.rdates, func(i, j int) bool { return m.rdates[i].Before(m.rdates[j]) })
	for _, w := range c.spec.ExDates {
		if k := conv(w); keep(k) {
			m.ex[k.Unix()] = true // exact instant, in the space the candidates are in
		}
	}
	return m, nil
}

// next is the next occurrence in library order, rule and RDATE merged, a repeat
// dropped, an EXDATE skipped. final is the key past which the caller stops
// reading, when bounded. A stalled rule is a state, not a failure: the RDATEs
// below its stall position still flow, and the stream is stuck only when the
// next thing in it could lie in the unexamined part. CapTime is checked on every
// pass, so a long run of skipped EXDATEs is bounded too (TASK-4100).
func (m *merger) next(final time.Time, bounded bool) (time.Time, bool, error) {
	for {
		if time.Now().After(m.deadline) {
			return time.Time{}, false, &CapError{Kind: CapTime, Limit: int64(m.lim.MaxDuration), resumeKey: m.last}
		}
		if !m.has && !m.ruleDone {
			if m.head, m.has = m.rule(); !m.has {
				m.ruleDone = true
			}
		}
		var t time.Time
		switch {
		case m.has && (len(m.rdates) == 0 || !m.rdates[0].Before(m.head)):
			t, m.has = m.head, false
			if len(m.rdates) > 0 && m.rdates[0].Equal(t) {
				m.rdates = m.rdates[1:]
			}
		case len(m.rdates) > 0 && (m.has || !m.stalled() || m.rdates[0].Before(m.rr.StallPos())):
			t, m.rdates = m.rdates[0], m.rdates[1:]
		case m.stalled():
			return m.stuck(final, bounded)
		default:
			return time.Time{}, false, nil
		}
		if !m.last.IsZero() && t.Equal(m.last) {
			continue
		}
		m.last = t
		if !m.ex[t.Unix()] {
			return t, true, nil
		}
	}
}

func (m *merger) stalled() bool { return m.rr != nil && m.ruleDone && m.rr.Exhausted() }

// stuck is the only place a CapStall comes from (TASK-4100). The stream
// has nothing below the rule's stall position that it has not yielded. If the
// caller stops reading before that position, what it has is final and the stream
// ends for it; otherwise an occurrence may be hiding in the unexamined part, and
// the answer is a CapStall, never a partial one.
func (m *merger) stuck(final time.Time, bounded bool) (time.Time, bool, error) {
	if bounded && m.rr.StallPos().After(final) {
		return time.Time{}, false, nil
	}
	return time.Time{}, false, &CapError{Kind: CapStall, Limit: m.lim.MaxSteps, resumeKey: m.rr.StallPos()}
}

// walk feeds visit every occurrence in library order, with the key the walk is
// bounded on: the wall reading (wall-clock path) or the instant (elapsed path).
// visit returns true to stop. final is the key past which the caller reads no
// further, when bounded; it is asked before each read, since the caller's bound
// tightens as it finds answers. The wall-clock order is not the instant order
// inside a DST gap, so callers sort and de-duplicate what they keep.
func (c *Compiled) walk(loc *time.Location, base time.Time, lim Limits, seek *seekWindow, final func() (time.Time, bool), visit func(o Occurrence, key time.Time) bool) error {
	m, err := c.newMerger(loc, base, lim, seek)
	if err != nil {
		return err
	}
	for {
		fin, bounded := final()
		t, ok, err := m.next(fin, bounded)
		if err != nil || !ok {
			return err
		}
		var o Occurrence
		if c.elapsed {
			o = Occurrence{At: t.UTC(), Wall: wallOf(t.In(loc), c.spec.Start.AllDay)}
		} else {
			w := wallOf(t, c.spec.Start.AllDay)
			o = Occurrence{At: Resolve(loc, w), Wall: w}
		}
		if o.Wall.Year > maxYear {
			return nil
		}
		if !c.afterUntil(o) && visit(o, t) {
			return nil
		}
	}
}

// NextAfter returns the first occurrence strictly after t, or found=false
// when the set is exhausted. A pinned schedule ignores view.
func (c *Compiled) NextAfter(t time.Time, view *time.Location, lim Limits) (Occurrence, bool, error) {
	loc, err := c.zoneFor(view)
	if err != nil {
		return Occurrence{}, false, err
	}
	lim = lim.fill()
	if err := c.checkScan(loc, t, t, lim); err != nil {
		return Occurrence{}, false, err
	}
	var best Occurrence
	found := false
	err = guard(func() error {
		final := func() (time.Time, bool) { return c.bound(best.At, loc), found }
		return c.walk(loc, t, lim, nil, final, func(o Occurrence, key time.Time) bool {
			if found && key.After(c.bound(best.At, loc)) {
				return true
			}
			if o.At.After(t) && (!found || o.At.Before(best.At)) {
				best, found = o, true
			}
			return false
		})
	})
	if err != nil {
		return Occurrence{}, false, err
	}
	return best, found, nil
}

// Between returns the occurrences with from <= At < to, strictly ascending
// with no two at one instant. A window longer than MaxWindow is CapWindow. More
// than MaxInstances occurrences returns the first MaxInstances and CapInstances.
func (c *Compiled) Between(from, to time.Time, view *time.Location, lim Limits) ([]Occurrence, error) {
	return c.between(from, to, view, lim, false)
}

// between is Between. With seek, the walk starts near from instead of at Start,
// so no scan limit applies: MinGap uses it for the window around an RDATE.
func (c *Compiled) between(from, to time.Time, view *time.Location, lim Limits, seek bool) ([]Occurrence, error) {
	loc, err := c.zoneFor(view)
	if err != nil || !to.After(from) {
		return nil, err
	}
	lim = lim.fill()
	if to.Sub(from) > lim.MaxWindow {
		return nil, &CapError{Kind: CapWindow, Limit: int64(lim.MaxWindow)}
	}
	if !seek {
		if err := c.checkScan(loc, from, to, lim); err != nil {
			return nil, err
		}
	}
	var out []Occurrence
	// Once MaxInstances+1 distinct instants are held, the walk goes on until its
	// key is past the bound of the (MaxInstances+1)-th smallest, so a later wall
	// that resolves earlier (a DST gap) still makes the cut (TASK-4100).
	var stop time.Time
	settleAt := lim.MaxInstances
	end := c.bound(to, loc)
	final := func() (time.Time, bool) {
		if !stop.IsZero() && stop.Before(end) {
			return stop, true
		}
		return end, true
	}
	var win *seekWindow
	if seek {
		win = &seekWindow{hi: end}
	}
	err = guard(func() error {
		return c.walk(loc, from, lim, win, final, func(o Occurrence, key time.Time) bool {
			if key.After(end) || (!stop.IsZero() && key.After(stop)) {
				return true
			}
			if !o.At.Before(from) && o.At.Before(to) {
				out = append(out, o)
			}
			if len(out) > settleAt {
				if out = settle(out); len(out) > lim.MaxInstances {
					out = out[:lim.MaxInstances+1]
					stop = c.bound(out[lim.MaxInstances].At, loc)
				}
				settleAt = max(lim.MaxInstances, 2*len(out))
			}
			return false
		})
	})
	if err != nil {
		return c.partial(out, from, to, loc, err)
	}
	out = settle(out)
	if len(out) > lim.MaxInstances {
		return out[:lim.MaxInstances], &CapError{Kind: CapInstances, Limit: int64(lim.MaxInstances)}
	}
	return out, nil
}

// resumeSlack is how far before a wall-clock walk position an instant may still
// be unexamined: the walk is ordered by wall reading, and the offsets of a zone
// differ by at most 26 hours (the same fact as wallMargin). UTC has no slack.
const resumeSlack = 26 * time.Hour

// partial turns a CapTime or CapStall that stopped Between into the occurrences
// it had examined and a resume instant, when it can promise one. Every returned
// occurrence is strictly before Resume, and Resume is strictly after from and no
// later than to. Any other error, or a cap with no usable position, returns
// nothing, as before: never a partial answer without the instant it is good to.
func (c *Compiled) partial(out []Occurrence, from, to time.Time, loc *time.Location, err error) ([]Occurrence, error) {
	var ce *CapError
	if !errors.As(err, &ce) || (ce.Kind != CapTime && ce.Kind != CapStall) || ce.resumeKey.IsZero() {
		return nil, err
	}
	var r time.Time
	if c.elapsed {
		r = ce.resumeKey.UTC()
	} else {
		r = Resolve(loc, wallOf(ce.resumeKey, c.spec.Start.AllDay))
		if loc != time.UTC {
			r = r.Add(-resumeSlack)
		}
	}
	if r.After(to) {
		r = to
	}
	if !r.After(from) {
		return nil, err
	}
	out = settle(out)
	kept := out[:0]
	for _, o := range out {
		if o.At.Before(r) {
			kept = append(kept, o)
		}
	}
	return kept, &CapError{Kind: ce.Kind, Limit: ce.Limit, Resume: r}
}

// gapSample is how many occurrences MinGap reads from Start. Every period of a
// rule repeats the same time-of-day set, so the first few periods show the
// shortest gap a rule can produce.
const gapSample = 2000

// gapSampleMax is how far MinGap reads past gapSample to get every RDATE behind
// it: the sample stops at gapSample occurrences, or later when RDATEs remain
// ahead of it, never past gapSampleMax.
const gapSampleMax = 10000

// MinGap measures a schedule at its write (TASK-4236). n is how many
// occurrences the sample from Start found: gapSample, or more when an RDATE lies
// past the first gapSample (the sample reads on until an occurrence strictly
// after the last RDATE, at most gapSampleMax). n == 0 with a nil error means the
// schedule has no occurrence at all from its Start. gap is the shortest distance
// between two consecutive instants of the set (rule plus RDATEs, EXDATEs out)
// and is meaningful when n >= 2. An RDATE the sample passes is measured against
// its neighbours by the sample itself; an RDATE at or past what the sample read
// gets a window of its own, [r-within+1s, r+within), so an RDATE years past the
// sample is still seen next to a rule instant. A window is read from near the
// RDATE (a seek), so its cost does not depend on how far the RDATE is from Start.
//
// A cap hit (time or stall) ends the rule sample early. What was read still
// counts, so a sparse rule is never refused for being slow to expand; but a cap
// hit with n == 0 returns the *CapError, since nothing is known about the
// schedule, and so does a cap on any RDATE window. A floating schedule is read
// in UTC. This is for create and update only, never for display expansion.
func (c *Compiled) MinGap(within time.Duration, lim Limits) (gap time.Duration, n int, err error) {
	loc, err := c.zoneFor(time.UTC)
	if err != nil {
		return 0, 0, err
	}
	lim = lim.fill()
	base := Resolve(loc, c.spec.Start).Add(-time.Second)
	// The sample reads the merged stream (rule plus RDATEs, EXDATEs out), so an
	// RDATE the sample passes is already measured against its neighbours. It
	// reads on past gapSample until an occurrence strictly after the last RDATE
	// has been read (so the gap after it is measured too), up to gapSampleMax.
	var lastR time.Time
	for _, w := range c.spec.RDates {
		if r := Resolve(loc, w); r.After(lastR) {
			lastR = r
		}
	}
	var ats []Occurrence
	stopped := false
	err = guard(func() error {
		return c.walk(loc, base, lim, nil, func() (time.Time, bool) { return time.Time{}, false }, func(o Occurrence, _ time.Time) bool {
			ats = append(ats, o)
			if len(ats) >= gapSampleMax || (len(ats) >= gapSample && o.At.After(lastR)) {
				stopped = true
			}
			return stopped
		})
	})
	if err != nil && (!errors.Is(err, ErrCapHit) || len(ats) == 0) {
		return 0, 0, err
	}
	ats = settle(ats)
	n = len(ats)
	have := false
	note := func(d time.Duration) {
		if !have || d < gap {
			gap, have = d, true
		}
	}
	for i := 1; i < len(ats); i++ {
		note(ats[i].At.Sub(ats[i-1].At))
	}
	// Every RDATE against its neighbours: [r-within+1s, r+within) holds every
	// instant strictly closer than `within`. A window that cannot be read is an
	// error, never a pass: the check would otherwise depend on how slow the walk
	// to that RDATE was. The whole loop shares one budget, checked before each
	// window, so up to 1000 RDATEs cost the budget plus one window, not 1000
	// walks, for a caller holding an open transaction.
	started := time.Now()
	budget := lim.MaxGapWork
	// horizon is the last instant the sample examined. A stream that ended on its
	// own (a COUNT or UNTIL rule, RDATEs only) examined everything, so no RDATE
	// needs a window; otherwise an RDATE at or past the horizon does (one AT it
	// has not been read against what follows).
	complete := err == nil && !stopped
	var horizon time.Time
	if len(ats) > 0 {
		horizon = ats[len(ats)-1].At
	}
	for _, w := range c.spec.RDates {
		r := Resolve(loc, w)
		if complete || r.Before(horizon) {
			continue // strictly inside the sample: measured on both sides already
		}
		if time.Since(started) >= budget {
			return 0, 0, &CapError{Kind: CapTime, Limit: int64(budget)}
		}
		occ, werr := c.between(r.Add(-within+time.Second), r.Add(within), time.UTC, lim, true)
		if werr != nil {
			return 0, 0, werr
		}
		for i := 1; i < len(occ); i++ {
			note(occ[i].At.Sub(occ[i-1].At))
		}
	}
	if !have {
		gap = 0
	}
	return gap, n, nil
}

// settle sorts by instant and drops a repeated instant. It also masks a repeat
// the merge itself might yield, so nothing at the public API shows one; the merge
// is held to yielding each instant once by TestMergeYieldsEachInstantOnce (TASK-4100).
func settle(out []Occurrence) []Occurrence {
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	kept := out[:0]
	for _, o := range out {
		if len(kept) == 0 || o.At.After(kept[len(kept)-1].At) {
			kept = append(kept, o)
		}
	}
	return kept
}
