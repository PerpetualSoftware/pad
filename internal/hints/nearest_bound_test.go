package hints

import (
	"reflect"
	"sort"
	"strings"
	"testing"
)

// nearestReference is Nearest computing the full distance for every
// candidate, the behavior before the length gate. Nearest must agree with it.
func nearestReference(input string, cands []string, max int) []string {
	if input == "" || max <= 0 || len(cands) == 0 {
		return nil
	}
	inLower := strings.ToLower(input)
	inRunes := []rune(inLower)
	thresh := 2
	if len(inRunes) <= 3 {
		thresh = 1
	}
	type match struct {
		cand      string
		dist, idx int
	}
	seen := map[string]struct{}{}
	var ms []match
	for i, cand := range cands {
		if cand == "" {
			continue
		}
		cl := strings.ToLower(cand)
		if _, dup := seen[cl]; dup {
			continue
		}
		seen[cl] = struct{}{}
		d := osaDistance(inRunes, []rune(cl))
		if d <= thresh || (len(inRunes) >= 2 && strings.HasPrefix(cl, inLower)) || isPluralMatch(inLower, cl) {
			ms = append(ms, match{cand, d, i})
		}
	}
	if len(ms) == 0 {
		return nil
	}
	sort.SliceStable(ms, func(i, j int) bool {
		if ms[i].dist != ms[j].dist {
			return ms[i].dist < ms[j].dist
		}
		return ms[i].idx < ms[j].idx
	})
	if len(ms) > max {
		ms = ms[:max]
	}
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.cand
	}
	return out
}

func TestNearestAgreesWithFullDistance(t *testing.T) {
	cands := []string{"tasks", "talks", "tanks", "task", "t", "ta", "tasks-archive", "taskforce", "bugs", "ideas", "docs", "conventions", "playbooks", "TASKS", "list", "lint", "workspace", "workspaces", "work", "w"}
	inputs := []string{"t", "ta", "tas", "task", "tasks", "taks", "tasksx", "tasks-a", "taskfo", "x", "xyzzy", "bug", "bugss", "doc", "convention", "conventoins", "play", "playbookss", "wor", "workpace", "workspacesss", "l", "li", "lst", "s", "ss"}
	for _, in := range inputs {
		for max := 1; max <= 4; max++ {
			got, want := Nearest(in, cands, max), nearestReference(in, cands, max)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("Nearest(%q, max=%d) = %v, reference %v", in, max, got, want)
			}
		}
	}
}

func TestNearestLongInputBounded(t *testing.T) {
	long := strings.Repeat("a", 1<<20)
	cands := []string{"tasks", "bugs", "ideas", "docs", "conventions", "playbooks", "plans", "notes"}
	if got := Nearest(long, cands, 3); got != nil {
		t.Fatalf("Nearest(long) = %v, want nil", got)
	}
	// The input is lowered and converted once; no per-candidate matrix rows.
	allocs := testing.AllocsPerRun(5, func() { Nearest(long, cands, 3) })
	if allocs > 20 {
		t.Fatalf("Nearest on a 1 MiB input allocated %.0f times per call, want at most 20", allocs)
	}
}
