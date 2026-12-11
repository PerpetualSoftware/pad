package logging

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// A map key is cut to maxMapKeyBytes, never ending inside a rune. Each key is
// also run through mapKeyText first, as the redactor does: it keeps one byte
// more than the limit and may itself split the rune.
func TestScrubMapKeyCutsOnARuneBoundary(t *testing.T) {
	t.Parallel()
	// Short words: one long run of letters could be masked as a credential.
	words := strings.Repeat("ab ", maxMapKeyBytes)
	tail := strings.Repeat(" z", 10)
	for _, tc := range []struct{ name, in, want string }{
		{"two-byte rune straddles", words[:255] + "é" + tail, words[:255] + "…"},
		{"three-byte rune straddles", words[:254] + "中" + tail, words[:254] + "…"},
		{"four-byte rune straddles", words[:253] + "𝄞" + tail, words[:253] + "…"},
		{"rune ends at the cut", words[:254] + "é" + tail, words[:254] + "é…"},
		{"rune starts at the cut", words[:256] + "中" + tail, words[:256] + "…"},
		{"ascii over the limit", words[:257], words[:256] + "…"},
		{"ascii at the limit", words[:256], words[:256]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, raw := range []string{tc.in, mapKeyText(reflect.ValueOf(tc.in))} {
				got := scrubMapKey(raw)
				if got != tc.want {
					t.Errorf("got %q, want %q", got, tc.want)
				}
				if !utf8.ValidString(got) {
					t.Errorf("key is not valid UTF-8: %q", got)
				}
			}
		})
	}
}
