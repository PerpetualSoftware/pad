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
