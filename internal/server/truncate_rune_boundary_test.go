package server

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"
)

// The refused host is echoed up to 255 bytes, never ending inside a rune.
func TestTruncateForMessageCutsOnARuneBoundary(t *testing.T) {
	t.Parallel()
	tail := strings.Repeat("z", 20)
	for _, tc := range []struct{ name, in, want string }{
		{"two-byte rune straddles", strings.Repeat("a", 254) + "é" + tail, strings.Repeat("a", 254) + "..."},
		{"three-byte rune straddles", strings.Repeat("a", 253) + "中" + tail, strings.Repeat("a", 253) + "..."},
		{"four-byte rune straddles", strings.Repeat("a", 252) + "𝄞" + tail, strings.Repeat("a", 252) + "..."},
		{"rune ends at the cut", strings.Repeat("a", 253) + "é" + tail, strings.Repeat("a", 253) + "é..."},
		{"ascii over the limit", strings.Repeat("a", 256), strings.Repeat("a", 255) + "..."},
		{"ascii at the limit", strings.Repeat("a", 255), strings.Repeat("a", 255)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := truncateForMessage(tc.in, 255)
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			if !utf8.ValidString(got) {
				t.Errorf("message is not valid UTF-8: %q", got)
			}
		})
	}
}

// An oversized client id is cut to resourceNoteMaxClientID bytes, never ending
// inside a rune. It is not looked up, so no store is needed.
func TestResourceMissingClientIDTruncatesOnARuneBoundary(t *testing.T) {
	t.Parallel()
	const limit = resourceNoteMaxClientID
	tail := strings.Repeat("z", 20)
	for _, tc := range []struct{ name, in, want string }{
		{"two-byte rune straddles", strings.Repeat("a", limit-1) + "é" + tail, strings.Repeat("a", limit-1)},
		{"three-byte rune straddles", strings.Repeat("a", limit-2) + "中" + tail, strings.Repeat("a", limit-2)},
		{"four-byte rune straddles", strings.Repeat("a", limit-3) + "𝄞" + tail, strings.Repeat("a", limit-3)},
		{"rune ends at the cut", strings.Repeat("a", limit-2) + "é" + tail, strings.Repeat("a", limit-2) + "é"},
		{"ascii over the limit", strings.Repeat("a", limit+1), strings.Repeat("a", limit)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/oauth/authorize", nil)
			req.Form = url.Values{"client_id": {tc.in}}
			got, name := (&Server{}).resourceNoteClient(req)
			if got != tc.want || name != "" {
				t.Errorf("got (%q, %q), want (%q, \"\")", got, name, tc.want)
			}
			if !utf8.ValidString(got) {
				t.Errorf("client id is not valid UTF-8: %q", got)
			}
		})
	}
}
