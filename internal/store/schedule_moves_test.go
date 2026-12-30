package store

import (
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestFormatMoveSummary(t *testing.T) {
	t.Parallel()
	now := rt("2026-11-10T09:00:00Z")
	const day = 24 * time.Hour
	// moves makes one change per step; the first is the given time ago.
	moves := func(ago time.Duration, steps ...time.Duration) []occurrenceMove {
		var out []occurrenceMove
		for i, d := range steps {
			out = append(out, occurrenceMove{at: now.Add(-ago).Add(time.Duration(i) * time.Minute), step: &d})
		}
		return out
	}
	long := strings.Repeat("a", 100)
	for _, tc := range []struct {
		name   string
		moves  []occurrenceMove
		reason string
		want   string
	}{
		{"never moved", nil, "unused", ""},
		{"repeated with a reason", moves(4*day+time.Hour, day, day, day, day, 4*day), "only the two optional restore tests are left.",
			"Moved 5 times in 4 days: +1d, +1d, +1d, +1d, +4d. Last reason: only the two optional restore tests are left."},
		{"once", moves(3*day, day), "", "Moved once, 3 days ago: +1d."},
		{"once today", moves(time.Hour, 2*time.Hour), "", "Moved once, today: +2h."},
		{"more than five steps", moves(day, day, 2*day, 3*day, 4*day, 5*day, 6*day, 7*day), "", "Moved 7 times in 1 day: ..., +3d, +4d, +5d, +6d, +7d."},
		{"long reason", moves(0, 90*time.Minute), long, "Moved once, today: +90m. Last reason: " + long[:77] + "..."},
		{"hostile reason", moves(0, day), "a\n## b\x1b[31m\u202e\tc\u2028d\u200b", "Moved once, today: +1d. Last reason: a ## b[31m c d."},
		{"earlier move", moves(5*time.Hour, -day, 25*time.Hour), "", "Moved 2 times in under a day: -1d, +1d."},
		{"snooze without a distance", append(moves(2*day, day), occurrenceMove{at: now}), "", "Moved 2 times in 2 days: +1d."},
		{"no known distance", []occurrenceMove{{at: now.Add(-2 * day)}}, "", "Moved once, 2 days ago."},
	} {
		if got := formatMoveSummary(tc.moves, tc.reason, now); got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.want)
		}
	}
}

func TestMoveSummariesCountTheCurrentOccurrence(t *testing.T) {
	t.Parallel()
	f := newLinkFix(t, 2)
	u := f.user(t, "moves@example.com", "")
	summary := func(id string) string {
		t.Helper()
		m, err := f.s.MoveSummaries([]string{id, f.scheds[0].ID, id}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return m[id]
	}
	resolve := func(item *models.Item, x, state, until, why, now string) {
		t.Helper()
		in := ResolveInput{OccurrenceAt: rt(x), State: state, Actor: "user", ActorUserID: u.ID}
		if until != "" {
			at := rt(until)
			in.Until = &at
		}
		if why != "" {
			in.Comment = f.comment(item, u.ID, why)
		}
		f.mustResolve(t, item, in, now)
	}

	const x = "2026-10-30T09:00:00Z"
	item, sc := f.mk(t, dailyUTC, "2026-10-29T12:00:00Z")
	if got := summary(sc.ID); got != "" {
		t.Fatalf("never moved: %q", got)
	}
	resolve(item, x, "snooze", "2026-10-31T09:00:00Z", "waiting on\nthe vendor", "2026-10-30T10:00:00Z")
	resolve(item, x, "move", "2026-11-02T09:00:00Z", "", "2026-10-30T11:00:00Z")
	want := "Moved 2 times in under a day: +1d, +2d. Last reason: waiting on the vendor."
	if got := summary(sc.ID); got != want {
		t.Fatalf("mixed:\n got %q\nwant %q", got, want)
	}

	// An undone move leaves the line as it was, its reason included.
	resolve(item, x, "move", "2026-11-09T09:00:00Z", "a mistake", "2026-10-30T12:00:00Z")
	view, err := f.s.GetCommitment(f.ws.ID, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(view.MovesSummary, "Moved 3 times") {
		t.Fatalf("before the undo: %q", view.MovesSummary)
	}
	if _, err := f.s.reopenOccurrenceAt(f.ws.ID, item.ID, ReopenInput{ResolutionID: view.LastResolution.ResolutionID, Actor: "user", ActorUserID: u.ID}, rt("2026-10-30T12:01:00Z")); err != nil {
		t.Fatal(err)
	}
	if view, err = f.s.GetCommitment(f.ws.ID, item.ID); err != nil {
		t.Fatal(err)
	}
	if got := summary(sc.ID); got != want || view.MovesSummary != want {
		t.Fatalf("after the undo:\n got %q\nview %q\nwant %q", got, view.MovesSummary, want)
	}

	// The next occurrence starts empty.
	resolve(item, x, "done", "", "", "2026-10-30T13:00:00Z")
	if got := summary(sc.ID); got != "" {
		t.Fatalf("next occurrence: %q", got)
	}

	// A date that followed a linked date is not counted; the moved one is.
	f.link(t, 0, 1, "target", "target", oneDay)
	in := models.LinkedMoveInput{ItemID: f.items[0].ID, Role: "target", To: "2030-03-06T09:00:00Z", Actor: "user", Access: f.allEdit(), Preview: true}
	p, err := f.s.MoveLinkedDate(f.ws.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	in.Preview, in.Revision = false, p.Revision
	if _, err := f.s.MoveLinkedDate(f.ws.ID, in); err != nil {
		t.Fatal(err)
	}
	if got := summary(f.scheds[0].ID); got != "Moved once, today: +2d." {
		t.Fatalf("moved date: %q", got)
	}
	if got := f.role(t, 1, "target"); got != "2030-03-07T09:00:00Z" {
		t.Fatalf("linked date = %s", got)
	}
	if got := summary(f.scheds[1].ID); got != "" {
		t.Fatalf("linked date: %q", got)
	}
}
