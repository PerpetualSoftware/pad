package decision

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// A provider error body is arbitrary bytes; what is kept is always valid UTF-8
// and at most maxErrBodyLength bytes before the suffix.
func TestBoundedBodyIsValidUTF8(t *testing.T) {
	t.Parallel()
	const limit = maxErrBodyLength
	const suffix = "...(truncated)"
	tail := strings.Repeat("z", 20)
	for _, tc := range []struct{ name, in, want string }{
		{"two-byte rune straddles", strings.Repeat("a", limit-1) + "é" + tail, strings.Repeat("a", limit-1) + suffix},
		{"three-byte rune straddles", strings.Repeat("a", limit-2) + "中" + tail, strings.Repeat("a", limit-2) + suffix},
		{"four-byte rune straddles", strings.Repeat("a", limit-3) + "𝄞" + tail, strings.Repeat("a", limit-3) + suffix},
		{"rune ends at the cut", strings.Repeat("a", limit-2) + "é" + tail, strings.Repeat("a", limit-2) + "é" + suffix},
		{"invalid bytes under the limit", "bad \xff\xfe gateway", "bad � gateway"},
		{"invalid bytes over the limit", "\xff" + strings.Repeat("a", limit), "�" + strings.Repeat("a", limit-3) + suffix},
		{"replacement straddles the cut", strings.Repeat("a", limit-1) + "\xff" + tail, strings.Repeat("a", limit-1) + suffix},
		{"short ascii unchanged", `{"detail":"nope"}`, `{"detail":"nope"}`},
		{"surrounding space trimmed", "  nope\n", "nope"},
		{"ascii over the limit", strings.Repeat("a", limit+1), strings.Repeat("a", limit) + suffix},
		{"ascii at the limit", strings.Repeat("a", limit), strings.Repeat("a", limit)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := boundedBody([]byte(tc.in))
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			if !utf8.ValidString(got) {
				t.Errorf("body is not valid UTF-8: %q", got)
			}
		})
	}
}
