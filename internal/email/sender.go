// Package email provides transactional email sending via Maileroo.
// When no API key is configured, the server runs without email —
// invitations fall back to CLI-based join codes.
package email

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/secret"
)

// Sender sends transactional emails via the Maileroo API.
// The from address and name are defaults; individual send methods can
// override them for contextual sender names (e.g. "Dave via Pad").
type Sender struct {
	mu        sync.RWMutex
	apiKey    secret.Secret
	fromAddr  string
	fromName  string
	baseURL   string // Pad's public base URL for generating links
	endpoint  string // Maileroo API endpoint (overridable for tests)
	cloudMode bool   // adds getpad.dev marketing footer to outgoing emails
	client    *http.Client
}

// defaultEndpoint is the Maileroo v2 email sending API.
const defaultEndpoint = "https://smtp.maileroo.com/api/v2/emails"

// NewSender creates a new email sender.
func NewSender(apiKey, fromAddr, fromName, baseURL string) *Sender {
	return &Sender{
		apiKey:   secret.New(apiKey),
		fromAddr: fromAddr,
		fromName: fromName,
		baseURL:  baseURL,
		endpoint: defaultEndpoint,
		client:   &http.Client{Timeout: 15 * time.Second},
	}
}

// Configure updates the sender's settings at runtime (e.g. when an admin
// changes platform settings). Thread-safe.
func (s *Sender) Configure(apiKey, fromAddr, fromName, baseURL string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if apiKey != "" {
		s.apiKey = secret.New(apiKey)
	}
	if fromAddr != "" {
		s.fromAddr = fromAddr
	}
	if fromName != "" {
		s.fromName = fromName
	}
	if baseURL != "" {
		s.baseURL = baseURL
	}
}

// SetEndpoint overrides the Maileroo API endpoint. Intended for tests that
// stand up an httptest server mimicking Maileroo's v2 API — production
// callers should leave the default in place. An optional client lets tests use
// the test server transport without sharing the default connection pool.
// Thread-safe.
func (s *Sender) SetEndpoint(url string, client ...*http.Client) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.endpoint = url
	if len(client) > 0 && client[0] != nil {
		s.client = client[0]
	}
}

// SetCloudMode toggles the getpad.dev marketing footer on outgoing
// transactional emails. Server callers flip it on after Server.SetCloudMode
// fires (see internal/server/server.go). Self-hosted deployments leave it
// off so emails stay neutral. Thread-safe.
func (s *Sender) SetCloudMode(enabled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cloudMode = enabled
}

// CloudMode reports whether the marketing footer is currently enabled.
// Templates read it through getCloudMode() so they pick up the same
// snapshot for the entire render of one email. Thread-safe.
func (s *Sender) CloudMode() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cloudMode
}

// BaseURL returns the configured base URL.
func (s *Sender) BaseURL() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.baseURL
}

// emailAddress is the Maileroo address format.
type emailAddress struct {
	Address     string `json:"address"`
	DisplayName string `json:"display_name,omitempty"`
}

// mailerooPayload is the request body for the Maileroo v2 API.
type mailerooPayload struct {
	From    emailAddress   `json:"from"`
	To      []emailAddress `json:"to"`
	Subject string         `json:"subject"`
	HTML    string         `json:"html,omitempty"`
	Plain   string         `json:"plain,omitempty"`
}

// mailerooResponse is the envelope returned by Maileroo.
type mailerooResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

// Send sends an email using the default from address/name.
func (s *Sender) Send(ctx context.Context, to, toName, subject, html, plain string) error {
	s.mu.RLock()
	fromAddr := s.fromAddr
	fromName := s.fromName
	endpoint := s.endpoint
	s.mu.RUnlock()
	return s.sendWith(ctx, endpoint, fromAddr, fromName, to, toName, subject, html, plain)
}

// SendAs sends an email with a custom from name (address stays the same
// since email providers require verified sender domains).
func (s *Sender) SendAs(ctx context.Context, fromName, to, toName, subject, html, plain string) error {
	s.mu.RLock()
	fromAddr := s.fromAddr
	endpoint := s.endpoint
	s.mu.RUnlock()
	return s.sendWith(ctx, endpoint, fromAddr, fromName, to, toName, subject, html, plain)
}

// sendWith is the internal send implementation.
func (s *Sender) sendWith(ctx context.Context, endpoint, fromAddr, fromName, to, toName, subject, html, plain string) error {
	// A reserved-domain address (a bot principal's, an unclaimed account's)
	// can never receive mail, and no person holds it: it is dropped here, the
	// one door every send passes, and the send reports success (TASK-4930).
	if models.IsReservedPrincipalEmail(to) {
		slog.Debug("email: dropped a send to a reserved-domain recipient", "subject", subject)
		return nil
	}
	s.mu.RLock()
	apiKey := s.apiKey
	client := s.client
	s.mu.RUnlock()

	payload := mailerooPayload{
		From: emailAddress{
			Address:     fromAddr,
			DisplayName: fromName,
		},
		To: []emailAddress{
			{Address: to, DisplayName: toName},
		},
		Subject: subject,
		HTML:    html,
		Plain:   plain,
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal email payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey.Reveal())

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("send email: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)

	if resp.StatusCode >= 400 {
		// The body is not included: a provider can echo the request (a reset
		// link, an invitation code), and callers log this error.
		return fmt.Errorf("maileroo returned %d", resp.StatusCode)
	}

	var result mailerooResponse
	if err := json.Unmarshal(respBody, &result); err != nil {
		return fmt.Errorf("decode maileroo response: %w", err)
	}
	if !result.Success {
		return errors.New("maileroo reported success=false")
	}

	return nil
}
