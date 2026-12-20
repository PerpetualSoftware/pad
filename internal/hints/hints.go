package hints

import (
	"sort"
	"strings"
)

// Nearest returns up to max candidates from cands that are close to input
// using case-insensitive optimal-string-alignment (Damerau) distance, prefix
// matching (for inputs of 2+ characters), and simple singular/plural forms.
// Results are ordered by distance then candidate order, with duplicates
// removed. Returns nil when input is empty, max <= 0, or nothing matches.
func Nearest(input string, cands []string, max int) []string {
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
		cand string
		dist int
		idx  int
	}

	seen := make(map[string]struct{}, len(cands))
	var matches []match

	for i, cand := range cands {
		if cand == "" {
			continue
		}
		candLower := strings.ToLower(cand)
		if _, dup := seen[candLower]; dup {
			continue
		}
		seen[candLower] = struct{}{}

		candRunes := []rune(candLower)
		// The distance is at least the length difference, so when that alone
		// exceeds the threshold only a prefix match can succeed, and a prefix's
		// distance is exactly the difference. Skipping the matrix there keeps
		// the work bounded by the candidate's length however long the input
		// is (a server passes URL path segments here).
		diff := len(candRunes) - len(inRunes)
		var dist int
		matched := false
		if diff <= thresh && -diff <= thresh {
			dist = osaDistance(inRunes, candRunes)
			matched = dist <= thresh
		} else {
			dist = diff
		}
		if !matched && diff > 0 && len(inRunes) >= 2 && strings.HasPrefix(candLower, inLower) {
			matched = true
		}
		if !matched && isPluralMatch(inLower, candLower) {
			matched = true
		}
		if matched {
			matches = append(matches, match{cand: cand, dist: dist, idx: i})
		}
	}

	if len(matches) == 0 {
		return nil
	}

	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].dist != matches[j].dist {
			return matches[i].dist < matches[j].dist
		}
		return matches[i].idx < matches[j].idx
	})

	if len(matches) > max {
		matches = matches[:max]
	}

	out := make([]string, len(matches))
	for i, m := range matches {
		out[i] = m.cand
	}
	return out
}

func isPluralMatch(inLower, candLower string) bool {
	if candLower == inLower+"s" {
		return true
	}
	if len(inLower) > 1 && strings.HasSuffix(inLower, "s") && candLower == inLower[:len(inLower)-1] {
		return true
	}
	return false
}

// osaDistance computes the optimal string alignment (restricted Damerau-Levenshtein)
// distance between a and b.
func osaDistance(a, b []rune) int {
	m, n := len(a), len(b)
	if m == 0 {
		return n
	}
	if n == 0 {
		return m
	}

	d := make([][]int, m+1)
	for i := range d {
		d[i] = make([]int, n+1)
		d[i][0] = i
	}
	for j := 0; j <= n; j++ {
		d[0][j] = j
	}

	for i := 1; i <= m; i++ {
		for j := 1; j <= n; j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			best := d[i-1][j] + 1
			if ins := d[i][j-1] + 1; ins < best {
				best = ins
			}
			if sub := d[i-1][j-1] + cost; sub < best {
				best = sub
			}
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				if trans := d[i-2][j-2] + 1; trans < best {
					best = trans
				}
			}
			d[i][j] = best
		}
	}
	return d[m][n]
}
