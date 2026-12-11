package main

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// Table cells are bounded in characters, not bytes: a non-ASCII value that
// fits its column is shown whole, and a cut never splits a rune. The widths are
// the ones the list tables use.
func TestTruncateForTableCountsRunes(t *testing.T) {
	t.Parallel()
	for _, width := range []int{14, 16, 40, 50, 80} {
		for _, r := range []string{"a", "é", "中", "𝄞"} {
			for _, tc := range []struct{ name, in, want string }{
				{"fits", strings.Repeat(r, width), strings.Repeat(r, width)},
				{"one over", strings.Repeat(r, width+1), strings.Repeat(r, width-1) + "…"},
				{"rune at the byte cut", strings.Repeat("a", width-2) + r + r + r, strings.Repeat("a", width-2) + r + "…"},
			} {
				got := truncateForTable(tc.in, width)
				if got != tc.want {
					t.Errorf("%s: truncateForTable(%q, %d) = %q, want %q", tc.name, tc.in, width, got, tc.want)
				}
				if !utf8.ValidString(got) {
					t.Errorf("%s: result is not valid UTF-8: %q", tc.name, got)
				}
			}
		}
	}
}
