package server

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"testing"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
)

// passkeyDevice is a software authenticator with one ES256 key. It answers the
// server's options as a browser would, in the toJSON form.
type passkeyDevice struct {
	origin string
	rpID   string
	id     []byte
	key    *ecdsa.PrivateKey
	// count is the signature counter sent next.
	count uint32
	// synced sets the backup-eligible and backed-up flags.
	synced bool
	// unverified leaves the user-verified flag out.
	unverified bool
}

func newPasskeyDevice(t *testing.T) *passkeyDevice {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		t.Fatal(err)
	}
	return &passkeyDevice{origin: passkeyTestOrigin, rpID: "pad.example.com", id: id, key: key}
}

func b64url(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// authData is the authenticator data, with attested (if any) appended.
func (d *passkeyDevice) authData(attested []byte) []byte {
	flags := byte(0x01) // user present
	if !d.unverified {
		flags |= 0x04
	}
	if d.synced {
		flags |= 0x18
	}
	if attested != nil {
		flags |= 0x40
	}
	rp := sha256.Sum256([]byte(d.rpID))
	out := append(rp[:], flags)
	out = binary.BigEndian.AppendUint32(out, d.count)
	return append(out, attested...)
}

func (d *passkeyDevice) clientData(t *testing.T, ceremony string, options json.RawMessage) []byte {
	t.Helper()
	var o struct {
		Challenge string `json:"challenge"`
	}
	if err := json.Unmarshal(options, &o); err != nil || o.Challenge == "" {
		t.Fatalf("options carry no challenge: %s (%v)", options, err)
	}
	out, err := json.Marshal(map[string]any{"type": ceremony, "challenge": o.Challenge, "origin": d.origin, "crossOrigin": false})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (d *passkeyDevice) credential(response map[string]any) map[string]any {
	return map[string]any{
		"id": b64url(d.id), "rawId": b64url(d.id), "type": "public-key",
		"clientExtensionResults": map[string]any{}, "response": response,
	}
}

// create answers creation options.
func (d *passkeyDevice) create(t *testing.T, options json.RawMessage) map[string]any {
	t.Helper()
	point, err := d.key.PublicKey.Bytes() // 0x04, X, Y
	if err != nil {
		t.Fatal(err)
	}
	cose, err := webauthncbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: point[1:33], -3: point[33:]})
	if err != nil {
		t.Fatal(err)
	}
	attested := make([]byte, 16) // no authenticator model
	attested = binary.BigEndian.AppendUint16(attested, uint16(len(d.id)))
	attested = append(append(attested, d.id...), cose...)
	object, err := webauthncbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": d.authData(attested)})
	if err != nil {
		t.Fatal(err)
	}
	return d.credential(map[string]any{
		"clientDataJSON":    b64url(d.clientData(t, "webauthn.create", options)),
		"attestationObject": b64url(object),
		"transports":        []string{"internal"},
	})
}

// get answers request options.
func (d *passkeyDevice) get(t *testing.T, options json.RawMessage) map[string]any {
	t.Helper()
	client := d.clientData(t, "webauthn.get", options)
	auth := d.authData(nil)
	clientHash := sha256.Sum256(client)
	digest := sha256.Sum256(append(append([]byte{}, auth...), clientHash[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, d.key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return d.credential(map[string]any{
		"clientDataJSON":    b64url(client),
		"authenticatorData": b64url(auth),
		"signature":         b64url(sig),
	})
}
