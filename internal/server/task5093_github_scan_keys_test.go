package server

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type scanTransport func(*http.Request) (*http.Response, error)

func (fn scanTransport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func stubScanKeys(t *testing.T, s *Server, status int, listing string) *atomic.Int32 {
	t.Helper()
	var calls atomic.Int32
	s.githubScanHTTP = &http.Client{Transport: scanTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.Method != "GET" || r.URL.String() != "https://api.github.com/meta/public_keys/secret_scanning" || r.UserAgent() != "Pad" {
			t.Error("unexpected key request")
		}
		h := make(http.Header)
		if status == 302 {
			h.Set("Location", "https://example.org/redirect")
		}
		return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(listing))}, nil
	})}
	return &calls
}

func scanKey(t *testing.T, curve elliptic.Curve) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(curve, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func scanPEM(t *testing.T, key any) string {
	t.Helper()
	b, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: b}))
}

func scanListing(entries map[string]string) string {
	var keys []map[string]any
	for id, key := range entries {
		keys = append(keys, map[string]any{"key_identifier": id, "key": key, "is_current": id == "current"})
	}
	b, _ := json.Marshal(map[string]any{"public_keys": keys})
	return string(b)
}

func TestGitHubKeys_ParsesP256(t *testing.T) {
	s := &Server{}
	key := scanKey(t, elliptic.P256())
	stubScanKeys(t, s, 200, scanListing(map[string]string{"current": scanPEM(t, key.Public())}))
	pub, err := s.githubScanKeyFor(t.Context(), "current")
	if err != nil || pub == nil || !pub.Equal(key.Public()) {
		t.Fatal("P-256 key missing")
	}
}

func TestGitHubKeys_RejectsP384RSAAndBadPEM(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	good := scanPEM(t, scanKey(t, elliptic.P256()).Public())
	invalid := map[string]string{
		"rsa":  scanPEM(t, rsaKey.Public()),
		"p384": scanPEM(t, scanKey(t, elliptic.P384()).Public()),
		"bad":  "broken", "wrong": strings.ReplaceAll(good, "PUBLIC KEY", "CERTIFICATE"),
		"": good, strings.Repeat("x", 257): good,
	}
	s := &Server{}
	stubScanKeys(t, s, 200, scanListing(invalid))
	if _, err := s.githubScanKeyFor(t.Context(), "rsa"); err != errGitHubScanKeysUnavailable {
		t.Fatal("empty listing should fail refresh")
	}
	s = &Server{}
	invalid["current"] = good
	stubScanKeys(t, s, 200, scanListing(invalid))
	for id := range invalid {
		pub, err := s.githubScanKeyFor(t.Context(), id)
		if err != nil || (pub != nil) != (id == "current") {
			t.Errorf("incorrect result for %q", id)
		}
	}
}

func TestGitHubKeys_RefusesRedirectAndOversize(t *testing.T) {
	valid := scanListing(map[string]string{"current": scanPEM(t, scanKey(t, elliptic.P256()).Public())})
	for _, tc := range []struct {
		status int
		body   string
	}{
		{302, valid}, {200, valid + strings.Repeat(" ", 64<<10)},
	} {
		s := &Server{}
		calls := stubScanKeys(t, s, tc.status, tc.body)
		if _, err := s.githubScanKeyFor(t.Context(), "current"); err != errGitHubScanKeysUnavailable || calls.Load() != 1 {
			t.Errorf("status %d: expected one failed fetch", tc.status)
		}
	}
}

func TestGitHubKeys_FailureKeepsLastGood(t *testing.T) {
	f := newScanFixture(t)
	now := time.Now()
	f.srv.githubScanKeys.now = func() time.Time { return now }
	task3868Want(t, f.signed("[]"), 200, "")
	now = now.Add(120 * time.Second)
	calls := stubScanKeys(t, f.srv, 200, `{"public_keys":[]}`)
	task3868Want(t, f.post("[]", "other", scanSign(t, f.key, "[]")), 401, "invalid_signature")
	task3868Want(t, f.signed("[]"), 200, "")
	if calls.Load() != 1 {
		t.Fatal("expected one failed refresh")
	}
}

func TestGitHubKeys_UnknownIDsBoundFetches(t *testing.T) {
	s := &Server{}
	now := time.Now()
	s.githubScanKeys.now = func() time.Time { return now }
	calls := stubScanKeys(t, s, 200, scanListing(map[string]string{"current": scanPEM(t, scanKey(t, elliptic.P256()).Public())}))
	for range 100 {
		if pub, err := s.githubScanKeyFor(t.Context(), rand.Text()); pub != nil || err != nil {
			t.Fatal("unexpected lookup result")
		}
		now = now.Add(time.Second)
	}
	if calls.Load() != 1 {
		t.Fatalf("got %d fetches", calls.Load())
	}
	now = now.Add(20 * time.Second)
	_, _ = s.githubScanKeyFor(t.Context(), "other")
	if calls.Load() != 2 {
		t.Fatal("did not refresh at 120 seconds")
	}
}

func TestGitHubKeys_ConcurrentUnknownSingleFlight(t *testing.T) {
	s := &Server{}
	listing := scanListing(map[string]string{"current": scanPEM(t, scanKey(t, elliptic.P256()).Public())})
	var calls atomic.Int32
	var ready, done sync.WaitGroup
	ready.Add(20)
	s.githubScanHTTP = &http.Client{Transport: scanTransport(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		ready.Wait()
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(listing))}, nil
	})}
	for range 20 {
		done.Go(func() {
			ready.Done()
			pub, err := s.githubScanKeyFor(t.Context(), "current")
			if err != nil || pub == nil {
				t.Error("caller missed refreshed key")
			}
		})
	}
	done.Wait()
	if calls.Load() != 1 {
		t.Fatalf("got %d fetches", calls.Load())
	}
}

func TestGitHubKeys_RotationDropsRetiredKey(t *testing.T) {
	f := newScanFixture(t)
	now := time.Now()
	f.srv.githubScanKeys.now = func() time.Time { return now }
	task3868Want(t, f.signed("[]"), 200, "")
	now = now.Add(time.Hour + time.Second)
	stubScanKeys(t, f.srv, 200, scanListing(map[string]string{"new": scanPEM(t, scanKey(t, elliptic.P256()).Public())}))
	task3868Want(t, f.signed("[]"), 200, "")
	f.settle()
	task3868Want(t, f.signed("[]"), 401, "invalid_signature")
}

func TestGitHubKeys_NonCurrentKeyAccepted(t *testing.T) {
	f := newScanFixture(t)
	stubScanKeys(t, f.srv, 200, scanListing(map[string]string{
		"current": scanPEM(t, scanKey(t, elliptic.P256()).Public()), "old": scanPEM(t, f.key.Public()),
	}))
	task3868Want(t, f.post("[]", "old", scanSign(t, f.key, "[]")), 200, "")
}

func TestGitHubKeys_PanicReleasesFlight(t *testing.T) {
	s := &Server{}
	now := time.Now()
	s.githubScanKeys.now = func() time.Time { return now }
	key := scanPEM(t, scanKey(t, elliptic.P256()).Public())
	var calls atomic.Int32
	s.githubScanHTTP = &http.Client{Transport: scanTransport(func(*http.Request) (*http.Response, error) {
		if calls.Add(1) == 1 {
			panic("fetch panicked")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(scanListing(map[string]string{"current": key})))}, nil
	})}
	start := time.Now()
	if _, err := s.githubScanKeyFor(t.Context(), "current"); err != errGitHubScanKeysUnavailable {
		t.Fatal("expected unavailable after a panicked fetch")
	}
	if time.Since(start) >= githubScanFetchTimeout {
		t.Fatal("waiter was not released by the panicked fetch")
	}
	now = now.Add(githubScanMinInterval)
	if pub, err := s.githubScanKeyFor(t.Context(), "current"); err != nil || pub == nil || calls.Load() != 2 {
		t.Fatal("a panicked fetch blocked later refreshes")
	}
}
