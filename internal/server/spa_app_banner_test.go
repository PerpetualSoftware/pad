package server

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestSpaAppBanner(t *testing.T) {
	const itemPath = "/reader/workspace/tasks/TASK-5"
	const origin = "http://pad.example.com"
	const staticBody = "console.log('static')"
	type bannerCase struct {
		name, method, path, baseURL, host, argument string
		tls                                         bool
	}
	cases := []bannerCase{
		{name: "request origin", path: itemPath, argument: origin + itemPath},
		{name: "public URL", path: itemPath, baseURL: "https://app.example.com/", argument: "https://app.example.com" + itemPath},
		{name: "query excluded", path: itemPath + "?item=TASK-6&token=x", argument: origin + itemPath},
		{name: "HEAD", method: http.MethodHead, path: itemPath, argument: origin + itemPath},
		{name: "TLS origin", path: itemPath, tls: true, argument: "https://pad.example.com" + itemPath},
		{name: "escaped host", path: itemPath, host: `pad.example.com"><script>`, argument: "http://pad.example.com&#34;&gt;&lt;script&gt;" + itemPath},
		{name: "allowed segment characters", path: "/Reader-1/work.space/task_list/5-A_b.c", argument: origin + "/Reader-1/work.space/task_list/5-A_b.c"},
		{name: "maximum length", path: itemPath + strings.Repeat("a", 2048-len(itemPath)), argument: origin + itemPath + strings.Repeat("a", 2048-len(itemPath))},
		{name: "POST", method: http.MethodPost, path: itemPath},
	}
	for _, path := range []string{
		"/reader/workspace/tags/urgent",
		"/reader/workspace/playbooks/ship",
		"/reader/workspace/insights/print",
		"/reader/workspace/TaGs/urgent",
		"/login",
		"/reader/workspace",
		"/reader/workspace/tasks",
		itemPath + "/extra",
		itemPath + "/",
		"/admin/workspace/tasks/TASK-5",
		"/AdMiN/workspace/tasks/TASK-5",
		"/user/workspace/tasks/TASK-5",
		"/activate/a/b/c",
		"/claim/a/b/c",
		"/setup/a/b/c",
		"/verify-email/a/b/c",
		"/mcp/a/b/c",
		"/.well-known/a/b/c",
		"/AcTiVaTe/a/b/c",
		"/reader/workspace/tasks/%2e%2e",
		"/reader/work%20space/tasks/TASK-5",
		"/reader/workspace/tasks/%54ASK-5",
		"/reader/workspace/tasks/a%2Fb",
		"/reader/workspace/tasks/.",
		"/reader/workspace/tasks/..",
		"/reader//tasks/TASK-5",
		"/reader/workspace/tasks/_TASK-5",
		"/reader/workspace/tasks/TASK:5",
		"/_app/immutable/a.js",
	} {
		cases = append(cases, bannerCase{name: path, path: path})
	}
	cases = append(cases, bannerCase{name: "over maximum length", path: itemPath + strings.Repeat("a", 2049-len(itemPath))})

	srv := testServer(t)
	srv.SetWebUI(webFS(map[string]string{
		"index.html":          "<html><head><script>x</script></head><body></body></html>",
		"_app/immutable/a.js": staticBody,
	}))
	login := httptest.NewRecorder()
	srv.ServeHTTP(login, httptest.NewRequest(http.MethodGet, "/login", nil))
	const cspPrefix = "default-src 'self'; script-src 'self' 'nonce-"
	loginCSP := login.Header().Get("Content-Security-Policy")
	if !strings.HasPrefix(loginCSP, cspPrefix) {
		t.Fatalf("login CSP: %q", loginCSP)
	}
	noncePattern := regexp.MustCompile(`'nonce-([^']+)'`)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv.baseURL = tc.baseURL
			method := tc.method
			if method == "" {
				method = http.MethodGet
			}
			req := httptest.NewRequest(method, tc.path, nil)
			req.Host = "pad.example.com"
			if tc.host != "" {
				req.Host = tc.host
			}
			if tc.tls {
				req.TLS = &tls.ConnectionState{}
			}
			rr := httptest.NewRecorder()
			srv.ServeHTTP(rr, req)
			body := rr.Body.String()
			wantCount := 0
			if tc.argument != "" {
				wantCount = 1
			}
			if got := strings.Count(body, "apple-itunes-app"); got != wantCount {
				t.Errorf("meta count = %d, want %d", got, wantCount)
			}
			if wantCount == 1 {
				meta := `<meta name="apple-itunes-app" content="app-id=6785342186, app-argument=` + tc.argument + `">`
				if !strings.Contains(body, meta+"</head>") {
					t.Errorf("missing exact meta before closing head: %s", meta)
				}
				for _, excluded := range []string{"?", "item=", "token", `"><script>`} {
					if strings.Contains(body, excluded) {
						t.Errorf("body contains %q", excluded)
					}
				}
			}
			if tc.path == "/mcp/a/b/c" || tc.path == "/.well-known/a/b/c" {
				if rr.Code != http.StatusNotFound {
					t.Errorf("status = %d, want 404", rr.Code)
				}
				return
			}
			if rr.Code != http.StatusOK {
				t.Errorf("status = %d, want 200", rr.Code)
			}
			if tc.path == "/_app/immutable/a.js" {
				if body != staticBody {
					t.Errorf("static body = %q, want %q", body, staticBody)
				}
				if got := rr.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
					t.Errorf("static cache control = %q", got)
				}
				return
			}
			csp := rr.Header().Get("Content-Security-Policy")
			if !strings.HasPrefix(csp, cspPrefix) || noncePattern.ReplaceAllString(csp, "'nonce-'") != noncePattern.ReplaceAllString(loginCSP, "'nonce-'") {
				t.Errorf("CSP differs from login apart from nonce: %q", csp)
			}
			nonce := noncePattern.FindStringSubmatch(csp)
			if len(nonce) != 2 || !strings.Contains(body, `<script nonce="`+nonce[1]+`">x</script>`) {
				t.Error("script nonce does not match CSP")
			}
			if got := rr.Header().Get("Cache-Control"); got != "no-cache, no-store, must-revalidate" {
				t.Errorf("SPA cache control = %q", got)
			}
		})
	}
}
