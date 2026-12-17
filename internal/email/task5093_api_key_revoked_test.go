package email

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func revokedNotice(t *testing.T, source APIKeyRevokedSource) mailerooPayload {
	t.Helper()
	var received mailerooPayload
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Error(err)
		}
		_ = json.NewEncoder(w).Encode(mailerooResponse{Success: true})
	}))
	defer ts.Close()
	at := time.Date(2026, 12, 9, 11, 5, 0, 0, time.UTC)
	if err := newTestSender(ts).SendAPIKeyRevoked(t.Context(), "owner@example.com", "Owner", "deploy", "pad_1a2b", at, source); err != nil {
		t.Fatal(err)
	}
	return received
}

func TestSendAPIKeyRevoked_ZeroSourceUnchanged(t *testing.T) {
	m := revokedNotice(t, APIKeyRevokedSource{})
	const plain = `Hi Owner, your Pad API key "deploy" (pad_1a2b…) was revoked on December 9, 2026 at 11:05 UTC because it was reported as exposed. It no longer works.

Create a new key to replace it wherever it was used, and remove the leaked copy from where it was found, such as a repository, log or paste.

---
You received this because an API key on your Pad account was revoked.`
	const html = `  <p style="font-size: 16px; line-height: 1.5;">Hi Owner, your Pad API key &#34;deploy&#34; (pad_1a2b…) was revoked on December 9, 2026 at 11:05 UTC because it was reported as exposed. It no longer works.</p>
  <p style="font-size: 15px; line-height: 1.5;">Create a new key to replace it wherever it was used, and remove the leaked copy from where it was found, such as a repository, log or paste.</p>
`
	if m.Plain != plain || m.HTML != buildHTMLShell(html, "You received this because an API key on your Pad account was revoked.", false) {
		t.Fatal("exposure report notice changed")
	}
}

func TestSendAPIKeyRevoked_GitHubSource(t *testing.T) {
	for _, host := range []string{"github.com", "gist.github.com"} {
		url := "https://" + host + "/org/repo?x=<tag>&y=1"
		m := revokedNotice(t, APIKeyRevokedSource{GitHub: true, FoundURL: url})
		for _, body := range []string{m.Plain, m.HTML} {
			if !strings.Contains(body, "because GitHub secret scanning found it in a public location") || !strings.Contains(body, "pad_1a2b…") {
				t.Fatal("missing cause or prefix")
			}
		}
		if !strings.Contains(m.Plain, "Found at: "+url) || !strings.Contains(m.HTML, "Found at: https://"+host+"/org/repo?x=&lt;tag&gt;&amp;y=1") || strings.Contains(m.HTML, "href=") {
			t.Fatal("expected escaped, unlinked GitHub location")
		}
	}
	for _, url := range []string{"", "https://evil.com/path", "http://github.com/a", "https://github.com:443/path", "https://github.com/" + strings.Repeat("a", 2048), "https://github.com/pad_" + strings.Repeat("a", 64)} {
		m := revokedNotice(t, APIKeyRevokedSource{GitHub: true, FoundURL: url})
		if strings.Contains(m.Plain+m.HTML, "Found at:") {
			t.Fatal("unexpected location in notice")
		}
	}
}
