package server

import (
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"golang.org/x/net/publicsuffix"
)

// passkeyTimeout is how long a passkey prompt stays open.
const passkeyTimeout = 5 * time.Minute

// passkeyRP is the relying party: the site name this server's passkeys belong
// to, and the one page origin that may ask for them. This file is the only
// place that works it out. It comes from the configured base URL, never from a
// request, so neither a caller nor a proxy can steer it. A passkey belongs to
// its site name for good: a different name here orphans every passkey made
// before.
type passkeyRP struct {
	id     string
	origin string
	web    *webauthn.WebAuthn
}

// SetPasskeyRPID overrides the site name passkeys belong to
// (PAD_PASSKEY_RP_ID). Call it before SetBaseURL, which applies it.
func (s *Server) SetPasskeyRPID(id string) { s.passkeyRPID = id }

// newPasskeyRP works out the relying party for baseURL, or returns nil, which
// turns passkeys off. Browsers allow passkeys on https with a host name, and on
// http://localhost. override replaces the host name as the site name; one the
// browser would refuse turns passkeys off rather than falling back, because a
// passkey made under the wrong name cannot be moved later.
func newPasskeyRP(baseURL, override string) *passkeyRP {
	off := func(reason string) *passkeyRP {
		if override != "" {
			slog.Warn("passkeys are off: PAD_PASSKEY_RP_ID cannot be used", "reason", reason, "rp_id", override, "base_url", baseURL)
		}
		return nil
	}
	o, ok := parseOriginParts(baseURL)
	if !ok || net.ParseIP(o.host) != nil || o.scheme != "https" && o.host != "localhost" {
		return off("the server's public URL is not https with a host name")
	}
	id := o.host
	if override != "" {
		id = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(override)), ".")
		if id != o.host {
			if !strings.HasSuffix(o.host, "."+id) {
				return off("it is neither the public URL's host nor a parent domain of it")
			}
			if suffix, _ := publicsuffix.PublicSuffix(id); suffix == id {
				return off("it is a public suffix, shared by unrelated sites")
			}
		}
	}
	origin := o.scheme + "://" + o.host
	if o.scheme == "https" && o.port != "443" || o.scheme == "http" && o.port != "80" {
		origin += ":" + o.port
	}
	timeout := webauthn.TimeoutConfig{Enforce: true, Timeout: passkeyTimeout, TimeoutUVD: passkeyTimeout}
	web, err := webauthn.New(&webauthn.Config{
		RPID:                  id,
		RPDisplayName:         "Pad",
		RPOrigins:             []string{origin},
		AttestationPreference: protocol.PreferNoAttestation,
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			RequireResidentKey: protocol.ResidentKeyRequired(),
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			UserVerification:   protocol.VerificationRequired,
		},
		Timeouts: webauthn.TimeoutsConfig{Login: timeout, Registration: timeout},
		// Some passkey managers return extension results nobody asked for.
		// None is requested, so none is read.
		ExtensionsUnsolicitedOutputPolicy: protocol.UnsolicitedOutputPolicyIgnore,
	})
	if err != nil {
		return off(err.Error())
	}
	return &passkeyRP{id: id, origin: origin, web: web}
}

// passkeyRPFor is the relying party for r's page, or nil when passkeys are off
// or the browser names a page that may not ask for them. A request with no
// Origin header passes: a same-origin GET carries none.
func (s *Server) passkeyRPFor(r *http.Request) *passkeyRP {
	rp := s.passkeyRP
	if rp == nil {
		return nil
	}
	if raw := r.Header.Get("Origin"); raw != "" {
		page, ok := parseOriginParts(raw)
		allowed, _ := parseOriginParts(rp.origin)
		if !ok || !page.same(allowed) {
			return nil
		}
	}
	return rp
}
