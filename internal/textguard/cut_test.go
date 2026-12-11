package textguard

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCutBytesIsTheLongestValidPrefix(t *testing.T) {
	t.Parallel()
	// é is 2 bytes, 中 is 3, 𝄞 is 4: one walk-back length each.
	for _, s := range []string{
		"",
		"abc",
		"aé",
		"éa",
		"aébéc",
		"a中b中c",
		"a𝄞b𝄞c",
		"é中𝄞a𝄞中é",
	} {
		for limit := -1; limit <= len(s)+1; limit++ {
			got := CutBytes(s, limit)
			if !strings.HasPrefix(s, got) {
				t.Errorf("CutBytes(%q, %d) = %q, not a prefix", s, limit, got)
				continue
			}
			if len(got) > max(limit, 0) {
				t.Errorf("CutBytes(%q, %d) = %q, %d bytes is over the limit", s, limit, got, len(got))
			}
			if !utf8.ValidString(got) {
				t.Errorf("CutBytes(%q, %d) = %q, not valid UTF-8", s, limit, got)
			}
			// Maximal: the rune after the cut does not fit.
			if rest := s[len(got):]; rest != "" {
				if _, size := utf8.DecodeRuneInString(rest); len(got)+size <= limit {
					t.Errorf("CutBytes(%q, %d) = %q, but the next rune (%d bytes) fits", s, limit, got, size)
				}
			}
		}
	}
}

func TestCutBytesEdges(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		s     string
		limit int
		want  string
	}{
		{"empty string", "", 0, ""},
		{"empty string with room", "", 10, ""},
		{"negative limit", "aé", -5, ""},
		{"limit of zero", "café", 0, ""},
		{"before the rune", "aé", 1, "a"},
		{"inside the rune", "aé", 2, "a"},
		{"exactly the whole string", "aé", 3, "aé"},
		{"past the end", "aé", 4, "aé"},
		{"far past the end", "aé", 100, "aé"},
		{"first rune does not fit", "𝄞a", 3, ""},
		{"ascii exact", strings.Repeat("a", 120), 120, strings.Repeat("a", 120)},
		{"ascii over", strings.Repeat("a", 300), 120, strings.Repeat("a", 120)},
		{"two-byte rune straddles", strings.Repeat("é", 80), 121, strings.Repeat("é", 60)},
		{"three-byte rune straddles", strings.Repeat("中", 80), 121, strings.Repeat("中", 40)},
		{"four-byte rune straddles", strings.Repeat("𝄞", 80), 121, strings.Repeat("𝄞", 30)},
		{"cut on a boundary", strings.Repeat("é", 80), 120, strings.Repeat("é", 60)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := CutBytes(tc.s, tc.limit); got != tc.want {
				t.Errorf("CutBytes(%q, %d) = %q, want %q", tc.s, tc.limit, got, tc.want)
			}
		})
	}

	// The fixtures above can show the fault: a plain slice of one is invalid.
	if utf8.ValidString(strings.Repeat("é", 80)[:121]) {
		t.Fatal("a plain byte slice of the fixture is still valid UTF-8")
	}
}

// Invalid input is not repaired, but it stays a bounded prefix and does not
// panic.
func TestCutBytesInvalidInput(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"\xff\xfe\xfd", "\x80\x80\x80\x80", "a\xe4\xb8", "\xf0\x9d\x84", "é\x80\x80a"} {
		for limit := -1; limit <= len(s)+1; limit++ {
			got := CutBytes(s, limit)
			if !strings.HasPrefix(s, got) || len(got) > max(limit, 0) {
				t.Errorf("CutBytes(%q, %d) = %q, not a prefix within the limit", s, limit, got)
			}
		}
	}
}
