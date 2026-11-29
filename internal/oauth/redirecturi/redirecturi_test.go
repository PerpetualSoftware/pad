package redirecturi

import (
	"net/url"
	"testing"

	"github.com/ory/fosite"
)

var redirectURICases = []struct {
	name string
	raw  string
	want string
}{
	{"empty", "", "redirect_uri must be non-empty"},
	{"unparsable", "https://a.example/%zz", `redirect_uri parse: parse "https://a.example/%zz": invalid URL escape "%zz"`},
	{"relative", "/oauth/callback", "redirect_uri must be an absolute URI"},
	{"no host", "https:/oauth/callback", "redirect_uri must be an absolute URI"},
	{"fragment", "https://a.example/cb#x", "redirect_uri must not contain a fragment"},
	{"http non-loopback", "http://a.example/cb", "redirect_uri must use https for non-loopback hosts"},
	{"http localhost", "http://localhost/cb", ""},
	{"http IPv4 loopback", "http://127.0.0.1/cb", ""},
	{"http IPv6 loopback", "http://[::1]/cb", ""},
	{"https", "https://a.example/cb", ""},
	{"custom scheme", "claude://oauth/callback", ""},
	{"file", "file://a.example/cb", "redirect_uri scheme not permitted: file"},
	{"javascript", "javascript://a.example/cb", "redirect_uri scheme not permitted: javascript"},
	{"data", "data://a.example/cb", "redirect_uri scheme not permitted: data"},
	{"vbscript", "vbscript://a.example/cb", "redirect_uri scheme not permitted: vbscript"},
}

func TestValidate(t *testing.T) {
	for _, tc := range redirectURICases {
		t.Run(tc.name, func(t *testing.T) {
			err := Validate(tc.raw)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("Validate(%q): %v", tc.raw, err)
				}
			} else if err == nil || err.Error() != tc.want {
				t.Fatalf("Validate(%q) = %v, want %q", tc.raw, err, tc.want)
			}
		})
	}
}

func TestValidateAcceptedByAuthorize(t *testing.T) {
	var inputs []string
	for _, tc := range redirectURICases {
		inputs = append(inputs, tc.raw)
	}
	for _, raw := range []string{
		"https://a.example:8443/oauth/callback?state=a%20b",
		"https://a.example/cb%23finish",
		"https://a.example/cb#",
		"https://a.example/callback with spaces",
		"http://localhost:49152/cb",
		"http://[::1]:49152/cb",
		"com.example.app://oauth/callback?state=ok",
	} {
		if err := Validate(raw); err != nil {
			t.Fatalf("extra accepted case %q: %v", raw, err)
		}
		inputs = append(inputs, raw)
	}
	for _, raw := range inputs {
		if Validate(raw) != nil {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil {
			t.Errorf("accepted URI %q cannot be parsed: %v", raw, err)
		} else if !fosite.IsValidRedirectURI(u) {
			t.Errorf("accepted URI %q is refused by authorize", raw)
		}
	}
}
