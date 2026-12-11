package mcp

import (
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"
)

// An upstream body is quoted up to 500 bytes, never ending inside a rune.
func TestResourceHTTPErrorCutsOnARuneBoundary(t *testing.T) {
	t.Parallel()
	const prefix = "GET /api/v1/x: HTTP 502: "
	tail := strings.Repeat("z", 20)
	for _, tc := range []struct{ name, body, want string }{
		{"two-byte rune straddles", strings.Repeat("a", 499) + "é" + tail, strings.Repeat("a", 499) + "…"},
		{"three-byte rune straddles", strings.Repeat("a", 498) + "中" + tail, strings.Repeat("a", 498) + "…"},
		{"four-byte rune straddles", strings.Repeat("a", 497) + "𝄞" + tail, strings.Repeat("a", 497) + "…"},
		{"rune ends at the cut", strings.Repeat("a", 498) + "é" + tail, strings.Repeat("a", 498) + "é…"},
		{"ascii over the limit", strings.Repeat("a", 501), strings.Repeat("a", 500) + "…"},
		{"ascii at the limit", strings.Repeat("a", 500), strings.Repeat("a", 500)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := resourceHTTPError("/api/v1/x", http.StatusBadGateway, []byte(tc.body)).Error()
			if got != prefix+tc.want {
				t.Errorf("got %q, want %q", got, prefix+tc.want)
			}
			if !utf8.ValidString(got) {
				t.Errorf("error text is not valid UTF-8: %q", got)
			}
		})
	}
}
