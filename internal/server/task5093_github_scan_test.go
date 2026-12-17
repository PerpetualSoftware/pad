package server

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
)

const scanPath = "/api/v1/credentials/revoke/github"
const scanURL = "https://github.com/org/repo/blob/main/example"

type scanFixture struct {
	*task3868Fixture
	key     *ecdsa.PrivateKey
	fetches func() int32
}

func newScanFixture(t *testing.T) *scanFixture {
	t.Helper()
	f := &scanFixture{task3868Fixture: newTask3868Fixture(t), key: scanKey(t, elliptic.P256())}
	f.srv.cloudMode = true
	f.fetches = stubScanKeys(t, f.srv, 200, scanListing(map[string]string{"current": scanPEM(t, f.key.Public())})).Load
	t.Cleanup(f.settle)
	return f
}

func scanSign(t *testing.T, key *ecdsa.PrivateKey, body string) string {
	t.Helper()
	hash := sha256.Sum256([]byte(body))
	sig, err := ecdsa.SignASN1(rand.Reader, key, hash[:])
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(sig)
}

func (f *scanFixture) post(body, id, sig string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", scanPath, strings.NewReader(body))
	req.RemoteAddr = task3868Reporter + ":4242"
	req.Header.Set("User-Agent", task3868UA)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Request-ID", "private-request-id")
	if id != "" {
		req.Header.Set("Github-Public-Key-Identifier", id)
	}
	if sig != "" {
		req.Header.Set("Github-Public-Key-Signature", sig)
	}
	rr := httptest.NewRecorder()
	f.srv.ServeHTTP(rr, req)
	return rr
}

func (f *scanFixture) signed(body string) *httptest.ResponseRecorder {
	return f.post(body, "current", scanSign(f.t, f.key, body))
}

func (f *scanFixture) alert() string {
	return fmt.Sprintf(`{"token":%q,"type":"pad","url":%q,"source":"content"}`, f.tok.Token, scanURL)
}

func (f *scanFixture) assertUntouched() {
	f.t.Helper()
	f.settle()
	if !f.live(f.tok.Token) || len(f.rows()) != 0 || len(f.box.all()) != 0 {
		f.t.Fatal("unexpected revocation, activity or mail")
	}
}

func TestGitHubScan_FixedVector(t *testing.T) {
	f := newScanFixture(t)
	data, err := os.ReadFile("testdata/github_scan_vector.json")
	if err != nil {
		t.Fatal(err)
	}
	var vector struct{ PublicKey, Body, Signature string }
	if err := json.Unmarshal(data, &vector); err != nil {
		t.Fatal(err)
	}
	stubScanKeys(t, f.srv, 200, scanListing(map[string]string{"current": vector.PublicKey}))
	task3868Want(t, f.post(vector.Body, "current", vector.Signature), 200, "")
	body := []byte(vector.Body)
	body[1] ^= 1
	task3868Want(t, f.post(string(body), "current", vector.Signature), 401, "invalid_signature")
}

func TestGitHubScan_SelfHost404(t *testing.T) {
	f := newScanFixture(t)
	f.srv.cloudMode = false
	task3868Want(t, f.signed("["+f.alert()+"]"), 404, "not_found")
	if f.fetches() != 0 {
		t.Fatal("self-host fetched keys")
	}
	f.assertUntouched()
	task3868Want(t, doRequestWithBearer(f.srv, "GET", "/api/v1/auth/tokens", f.tok.Token, nil), 200, "")
}

func TestGitHubScan_RevokesLiveKey(t *testing.T) {
	f := newScanFixture(t)
	kick, unregister := f.srv.accessKicks().register(f.owner.ID, "")
	defer unregister()
	logs := captureLogs(t)
	rr := f.signed("[" + f.alert() + "]")
	task3868Want(t, rr, 200, "")
	if strings.TrimSpace(rr.Body.String()) != "{}" || !strings.HasPrefix(rr.Header().Get("Content-Type"), "application/json") || rr.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("unexpected success response")
	}
	select {
	case <-kick:
	default:
		t.Fatal("owner connections not kicked before response")
	}
	f.settle()
	rows := f.rows()
	if len(rows) != 1 || rows[0].IPAddress != task3868Reporter || rows[0].UserAgent != task3868UA {
		t.Fatal("missing revocation or admin audit columns")
	}
	var meta map[string]string
	if json.Unmarshal([]byte(rows[0].Metadata), &meta) != nil || meta["via"] != "github_secret_scanning" || meta["token_id"] != f.tok.ID {
		t.Fatal("incorrect revocation metadata")
	}
	mail := f.box.all()
	if len(mail) != 1 || mail[0].To != f.owner.Email || !strings.Contains(mail[0].Plain, "GitHub") || !strings.Contains(mail[0].Plain, scanURL) {
		t.Fatal("missing GitHub notice")
	}
	for _, value := range []string{f.tok.Token[8:], task3868Reporter, task3868UA, "private-request-id"} {
		if strings.Contains(rows[0].Metadata+mail[0].HTML+mail[0].Plain+logs.String(), value) {
			t.Fatal("private value disclosed")
		}
	}
	if strings.Contains(logs.String()+rows[0].Metadata, scanURL) || !strings.Contains(logs.String(), "received=1 matched=1 revoked=1 ignored=0") {
		t.Fatal("expected counts only")
	}
	task3868Want(t, doRequestWithBearer(f.srv, "GET", "/api/v1/auth/tokens", f.tok.Token, nil), 401, "")
}

func TestGitHubScan_Dedupe(t *testing.T) {
	f := newScanFixture(t)
	task3868Want(t, f.signed("["+f.alert()+","+strings.Replace(f.alert(), scanURL, "https://github.com/other", 1)+"]"), 200, "")
	f.settle()
	mail := f.box.all()
	if len(f.rows()) != 1 || len(mail) != 1 || !strings.Contains(mail[0].Plain, scanURL) || strings.Contains(mail[0].Plain, "https://github.com/other") {
		t.Fatal("expected one revocation with the first URL")
	}
}

func TestGitHubScan_IgnoresNonKeys(t *testing.T) {
	f := newScanFixture(t)
	body := fmt.Sprintf(`[{"token":"pad_XYZ"},{"token":"pad_%s"},{"token":"unrelated"},{"token":" %s"}]`, strings.Repeat("A", 64), f.tok.Token)
	task3868Want(t, f.signed(body), 200, "")
	f.assertUntouched()
}

func TestGitHubScan_UnverifiedByteIdentical(t *testing.T) {
	f := newScanFixture(t)
	body := "[" + f.alert() + "]"
	sig := scanSign(t, f.key, body)
	var first *httptest.ResponseRecorder
	for _, tc := range []struct{ id, sig, body string }{
		{"", sig, body}, {"current", "", body}, {"unknown", sig, body}, {"current", "bad!", body},
		{"current", scanSign(t, scanKey(t, elliptic.P256()), body), body},
		{"current", sig, strings.Replace(body, "content", "other", 1)}, {"current", sig, body + "\n"},
		{strings.Repeat("x", 257), sig, body}, {"current", strings.Repeat("a", 344), body}, {"current", sig, "{"},
	} {
		rr := f.post(tc.body, tc.id, tc.sig)
		task3868Want(t, rr, http.StatusUnauthorized, "invalid_signature")
		rr.Header().Del("Date")
		rr.Header().Del("X-Request-ID")
		if first == nil {
			first = rr
		}
		if !reflect.DeepEqual(first.Header(), rr.Header()) || first.Body.String() != rr.Body.String() || !strings.Contains(rr.Body.String(), "Signature verification failed") {
			t.Fatal("verification failures differed")
		}
	}
	f.assertUntouched()
}

func TestGitHubScan_KeyFetchFailure503(t *testing.T) {
	f := newScanFixture(t)
	calls := stubScanKeys(t, f.srv, 500, "")
	for range 2 {
		rr := f.signed("[" + f.alert() + "]")
		task3868Want(t, rr, 503, "signature_keys_unavailable")
		if rr.Header().Get("Retry-After") != "120" {
			t.Fatal("missing retry interval")
		}
	}
	if calls.Load() != 1 {
		t.Fatal("failed refresh was not throttled")
	}
	f.assertUntouched()
}

func TestGitHubScan_OversizeBody400(t *testing.T) {
	f := newScanFixture(t)
	task3868Want(t, f.signed("["+f.alert()+"]"+strings.Repeat(" ", 1<<20)), 400, "invalid_body")
	if f.fetches() != 0 {
		t.Fatal("verified oversized body")
	}
	f.assertUntouched()
}

func TestGitHubScan_RateLimitBeforeBody(t *testing.T) {
	f := newScanFixture(t)
	logs := captureLogs(t)
	for range 60 {
		task3868Want(t, f.post("[]", "", ""), 401, "invalid_signature")
	}
	body := &countingReader{r: strings.NewReader("[" + f.alert() + "]")}
	req := httptest.NewRequest("POST", scanPath, body)
	req.RemoteAddr = task3868Reporter + ":4242"
	rr := httptest.NewRecorder()
	f.srv.ServeHTTP(rr, req)
	task3868Want(t, rr, 429, "rate_limited")
	if body.n != 0 || !strings.Contains(logs.String(), `level=WARN msg="GitHub secret scanning" rate_limited=1`) {
		t.Fatal("expected refusal before read and a warning count")
	}
}

func TestGitHubScan_UnknownFieldsTolerated(t *testing.T) {
	f := newScanFixture(t)
	task3868Want(t, f.signed("["+strings.TrimSuffix(f.alert(), "}")+`,"extra":{"future":true}}]`), 200, "")
	if f.live(f.tok.Token) {
		t.Fatal("extra field prevented revocation")
	}
}

func TestGitHubScan_NonArray400(t *testing.T) {
	f := newScanFixture(t)
	for _, body := range []string{f.alert(), "null", "{"} {
		task3868Want(t, f.signed(body), 400, "invalid_body")
	}
	f.assertUntouched()
}
