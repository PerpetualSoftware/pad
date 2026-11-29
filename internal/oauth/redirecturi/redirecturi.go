package redirecturi

import (
	"errors"
	"fmt"
	"net/url"

	"github.com/ory/fosite"
)

// Validate reports whether raw may be registered as an OAuth redirect URI.
//
// Registration must never accept a URI the authorize endpoint refuses, so
// this calls fosite's own check rather than restating it.
//
// Validate enforces OAuth 2.1's exact-match
// requirement at registration time (matching is at /authorize time;
// here we just verify the URI is well-formed). Reject:
//
//   - relative URIs (no scheme)
//   - URIs with a fragment (#) — OAuth 2.1 §2.3.3 disallows
//   - http:// URIs not pointing at localhost / 127.0.0.1 — public
//     deployments can't use plain HTTP, and an attacker registering
//     http://attacker.com would intercept codes
func Validate(raw string) error {
	if raw == "" {
		return errors.New("redirect_uri must be non-empty")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("redirect_uri parse: %w", err)
	}
	if u.Scheme == "" || u.Host == "" {
		return errors.New("redirect_uri must be an absolute URI")
	}
	if u.Fragment != "" {
		return errors.New("redirect_uri must not contain a fragment")
	}
	if u.Scheme == "http" {
		host := u.Hostname()
		if host != "localhost" && host != "127.0.0.1" && host != "::1" {
			return errors.New("redirect_uri must use https for non-loopback hosts")
		}
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		// Allow custom-scheme URIs (e.g. claude://oauth/callback)
		// because Anthropic's connector flow uses them. Block only
		// the "obviously wrong" schemes (file:, javascript:, data:).
		switch u.Scheme {
		case "file", "javascript", "data", "vbscript":
			return errors.New("redirect_uri scheme not permitted: " + u.Scheme)
		}
	}
	if !fosite.IsValidRedirectURI(u) {
		return errors.New("redirect_uri is not accepted by the authorize endpoint")
	}
	return nil
}
