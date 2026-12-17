package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"
)

const (
	githubScanKeyURL       = "https://api.github.com/meta/public_keys/secret_scanning"
	githubScanFetchTimeout = 5 * time.Second
	githubScanMaxListing   = 64 << 10
	githubScanMaxKeys      = 32
	githubScanKeyTTL       = time.Hour
	githubScanMinInterval  = 120 * time.Second
	githubScanMaxHeader    = 256
)

var (
	errGitHubScanKeysUnavailable = errors.New("GitHub signing keys unavailable")
	errGitHubScanSignature       = errors.New("invalid GitHub signature")
)

type githubScanKeyCache struct {
	mu                     sync.Mutex
	keys                   map[string]*ecdsa.PublicKey
	fetchedAt, lastAttempt time.Time
	inFlight               chan struct{}
	now                    func() time.Time // test clock
}

func (c *githubScanKeyCache) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// Known keys remain usable during refreshes and outages. A miss waits for
// the shared fetch, whose lifetime is independent of any one request.
func (s *Server) githubScanKeyFor(ctx context.Context, id string) (*ecdsa.PublicKey, error) {
	c := &s.githubScanKeys
	c.mu.Lock()
	now := c.clock()
	key := c.keys[id]
	if c.inFlight == nil && (key == nil || now.Sub(c.fetchedAt) > githubScanKeyTTL) &&
		(c.lastAttempt.IsZero() || now.Sub(c.lastAttempt) >= githubScanMinInterval) {
		c.lastAttempt = now
		c.inFlight = make(chan struct{})
		s.goAsync(s.refreshGitHubScanKeys)
	}
	done := c.inFlight
	c.mu.Unlock()
	if key != nil {
		return key, nil
	}
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
		case <-time.After(githubScanFetchTimeout):
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.keys) == 0 {
		return nil, errGitHubScanKeysUnavailable
	}
	return c.keys[id], nil
}

// The in-flight channel is closed even if the fetch panics, so waiters are
// released and later misses can refresh again.
func (s *Server) refreshGitHubScanKeys() {
	var keys map[string]*ecdsa.PublicKey
	c := &s.githubScanKeys
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if len(keys) > 0 {
			c.keys = keys
			c.fetchedAt = c.clock()
		}
		close(c.inFlight)
		c.inFlight = nil
	}()
	keys = s.fetchGitHubScanKeys()
}

// A failed fetch or an unusable listing leaves the last good set intact.
func (s *Server) fetchGitHubScanKeys() map[string]*ecdsa.PublicKey {
	client := http.Client{
		Timeout:       githubScanFetchTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if s.githubScanHTTP != nil {
		client.Transport = s.githubScanHTTP.Transport
	}
	req, err := http.NewRequest(http.MethodGet, githubScanKeyURL, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "Pad")
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, githubScanMaxListing+1))
	if err != nil || len(raw) > githubScanMaxListing {
		return nil
	}
	var listing struct {
		Keys []struct {
			ID  string `json:"key_identifier"`
			Key string `json:"key"`
		} `json:"public_keys"`
	}
	if json.Unmarshal(raw, &listing) != nil || len(listing.Keys) > githubScanMaxKeys {
		return nil
	}
	keys := make(map[string]*ecdsa.PublicKey)
	for _, entry := range listing.Keys {
		if entry.ID == "" || len(entry.ID) > githubScanMaxHeader {
			continue
		}
		block, _ := pem.Decode([]byte(entry.Key))
		if block == nil || block.Type != "PUBLIC KEY" {
			continue
		}
		key, err := x509.ParsePKIXPublicKey(block.Bytes)
		if pub, ok := key.(*ecdsa.PublicKey); err == nil && ok && pub.Curve == elliptic.P256() {
			keys[entry.ID] = pub
		}
	}
	return keys
}

func (s *Server) verifyGitHubScan(r *http.Request, body []byte) error {
	id := r.Header.Get("Github-Public-Key-Identifier")
	encoded := r.Header.Get("Github-Public-Key-Signature")
	if id == "" || encoded == "" || len(id) > githubScanMaxHeader || len(encoded) > githubScanMaxHeader {
		return errGitHubScanSignature
	}
	sig, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(sig) > 256 {
		return errGitHubScanSignature
	}
	key, err := s.githubScanKeyFor(r.Context(), id)
	if err != nil {
		return err
	}
	hash := sha256.Sum256(body)
	if key == nil || !ecdsa.VerifyASN1(key, hash[:], sig) {
		return errGitHubScanSignature
	}
	return nil
}
