package server

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
)

func TestEmbedFrameSrcInPageCSP(t *testing.T) {
	t.Parallel()

	const wantFrameSrc = "frame-src https://www.youtube-nocookie.com https://youtube-nocookie.com https://www.youtube.com https://youtube.com https://player.vimeo.com https://www.loom.com https://loom.com https://codesandbox.io;"
	const wantCSP = "default-src 'self'; script-src 'self' 'nonce-NONCE' 'strict-dynamic'; script-src-attr 'none'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; form-action 'self'; " + wantFrameSrc + " frame-ancestors 'none'"

	noncePattern := regexp.MustCompile(`'nonce-[^']+'`)

	for _, tc := range []struct {
		name      string
		cloudMode bool
	}{
		{name: "self-hosted", cloudMode: false},
		{name: "cloud", cloudMode: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := testServer(t)
			if tc.cloudMode {
				srv.SetCloudMode("secret-for-embed-csp")
			}
			srv.SetWebUI(webFS(map[string]string{"index.html": "<!doctype html><html><head></head></html>"}))

			rr := doRequest(srv, "GET", "/", nil)
			if rr.Code != http.StatusOK {
				t.Fatalf("GET /: %d %s", rr.Code, rr.Body.String())
			}

			csp := rr.Header().Get("Content-Security-Policy")
			if got := strings.Count(csp, "frame-src"); got != 1 {
				t.Errorf("frame-src directive count = %d, want 1 in %q", got, csp)
			}
			if got := strings.Count(csp, wantFrameSrc); got != 1 {
				t.Errorf("exact embed frame-src count = %d, want 1 in %q", got, csp)
			}

			normalized := noncePattern.ReplaceAllString(csp, "'nonce-NONCE'")
			if normalized != wantCSP {
				t.Errorf("CSP mismatch:\ngot:  %s\nwant: %s", normalized, wantCSP)
			}
		})
	}
}
