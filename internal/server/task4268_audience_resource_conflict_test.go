package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestTASK4268_AudienceResourceConflict(t *testing.T) {
	for _, tc := range []struct {
		name      string
		authorize bool
		audiences []string
		resources []string
		wantError string
		wantCode  bool
		normalize bool
	}{
		{
			name: "authorize_conflict", authorize: true,
			audiences: []string{testCanonicalAudience}, resources: []string{testChatGPTResource},
			wantError: "invalid_target",
		},
		{
			name:      "decide_conflict",
			audiences: []string{testCanonicalAudience}, resources: []string{testChatGPTResource},
			wantError: "invalid_target",
		},
		{
			name:      "decide_equal",
			audiences: []string{testCanonicalAudience}, resources: []string{testCanonicalAudience},
			wantCode: true,
		},
		{
			name:      "decide_extra_resource",
			audiences: []string{testCanonicalAudience}, resources: []string{testCanonicalAudience, testChatGPTResource},
			wantError: "invalid_target",
		},
		{
			name: "decide_normalized_root", normalize: true, wantCode: true,
		},
		{
			name:      "decide_space_separated_audiences",
			audiences: []string{testCanonicalAudience + " " + testChatGPTResource}, resources: []string{testCanonicalAudience},
		},
		{
			name:      "decide_repeated_audiences",
			audiences: []string{testCanonicalAudience, testChatGPTResource}, resources: []string{testCanonicalAudience},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.normalize {
				for _, audience := range []string{testCanonicalAudience, testChatGPTResource} {
					u, err := url.Parse(audience)
					if err == nil && u.Path == "/" {
						tc.audiences = []string{strings.TrimSuffix(audience, "/")}
						tc.resources = []string{audience}
						break
					}
				}
				if len(tc.audiences) == 0 {
					t.Skip("neither allowed test audience has path exactly /; test server unchanged")
				}
			}
			srv := twoResourceOAuthServer(t)
			sess := newOAuthSession(t, srv)
			form := url.Values{
				"client_id": {sess.clientID}, "response_type": {"code"}, "redirect_uri": {"https://app.test/cb"},
				"scope": {"pad:read"}, "state": {"state-4268-01"},
				"code_challenge": {s256Challenge("verifier-4268-abcdefghijklmnopqrstuvwxyz0123456789")}, "code_challenge_method": {"S256"},
				"audience": tc.audiences, "resource": tc.resources,
			}
			var rr *httptest.ResponseRecorder
			if tc.authorize {
				rr = doRequestWithCookie(srv, http.MethodGet, "/oauth/authorize?"+form.Encode(), nil, sess.sessionToken)
			} else {
				form.Set("decision", "approve")
				form.Set("csrf_token", sess.csrfTok)
				form.Set("capability_tier", "read")
				form.Set("allowed_workspaces", "*")
				rr = postFormWithCookie(srv, "/oauth/authorize/decide", form, sess.sessionToken, sess.csrfTok)
			}
			loc, err := url.Parse(rr.Header().Get("Location"))
			if err != nil || loc == nil || loc.Scheme != "https" || loc.Host != "app.test" || loc.Path != "/cb" ||
				(rr.Code != http.StatusFound && rr.Code != http.StatusSeeOther) {
				t.Fatalf("status=%d location=%q, want redirect to registered client callback", rr.Code, rr.Header().Get("Location"))
			}
			q := loc.Query()
			if got := q.Get("code") != ""; got != tc.wantCode {
				t.Errorf("code issued=%t, want %t", got, tc.wantCode)
			}
			// Multi-audience requests are already refused by fosite's audience
			// strategy; preserve that path without prescribing its error code.
			if tc.wantError != "" && q.Get("error") != tc.wantError {
				t.Errorf("error=%q, want %q", q.Get("error"), tc.wantError)
			}
		})
	}
}
