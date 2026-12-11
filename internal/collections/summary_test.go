package collections

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// The summary is at most 240 bytes including the 3-byte ellipsis, so the text
// is cut at byte 237.
func TestPlaybookSummaryCutsOnARuneBoundary(t *testing.T) {
	t.Parallel()
	tail := strings.Repeat("z", 20)
	for _, tc := range []struct{ name, body, want string }{
		{"two-byte rune straddles", strings.Repeat("a", 236) + "é" + tail, strings.Repeat("a", 236) + "…"},
		{"three-byte rune straddles", strings.Repeat("a", 235) + "中" + tail, strings.Repeat("a", 235) + "…"},
		{"four-byte rune straddles", strings.Repeat("a", 234) + "𝄞" + tail, strings.Repeat("a", 234) + "…"},
		{"rune ends at the cut", strings.Repeat("a", 235) + "é" + tail, strings.Repeat("a", 235) + "é…"},
		{"ascii over the limit", strings.Repeat("a", 241), strings.Repeat("a", 237) + "…"},
		{"ascii at the limit", strings.Repeat("a", 240), strings.Repeat("a", 240)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := PlaybookSummary(tc.body)
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			if !utf8.ValidString(got) {
				t.Errorf("summary is not valid UTF-8: %q", got)
			}
		})
	}
}
