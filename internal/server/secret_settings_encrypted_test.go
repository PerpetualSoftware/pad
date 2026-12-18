package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/store"
)

func TestAdminSettings_MasksDecryptedMailerooKey(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	srv.store.SetEncryptionKey(bytes.Repeat([]byte{7}, 32))
	token := bootstrapFirstUser(t, srv, "admin@test.com", "Admin")
	const key = "mlr-liveSecret-9f8e7d6c5b4a"
	if err := srv.store.SetSecretPlatformSetting(settingMailerooAPIKey, key); err != nil {
		t.Fatal(err)
	}

	rr := doRequestWithCookie(srv, "GET", "/api/v1/admin/settings", nil, token)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET returned %d", rr.Code)
	}
	var settings map[string]string
	if err := json.Unmarshal(rr.Body.Bytes(), &settings); err != nil {
		t.Fatal(err)
	}
	if settings[settingMailerooAPIKey] != maskAPIKey(key) {
		t.Error("GET did not mask the decrypted Maileroo key")
	}
	if body := rr.Body.String(); strings.Contains(body, key) || strings.Contains(body, "enc:") {
		t.Error("GET exposed plaintext or ciphertext")
	}
}

func TestAdminSettings_KeylessMailerooPatchWritesNothing(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	token := bootstrapFirstUser(t, srv, "admin@test.com", "Admin")
	body := map[string]string{
		settingMailerooAPIKey: "mlr-new-4444555566667777",
		settingEmailFrom:      "x@example.com",
	}
	rr := doRequestWithCookie(srv, "PATCH", "/api/v1/admin/settings", body, token)
	if code, _ := decodeErrorCode(t, rr); rr.Code != http.StatusConflict || code != "encryption_unavailable" {
		t.Errorf("PATCH returned %d %q, want 409 encryption_unavailable", rr.Code, code)
	}
	stored, err := srv.store.GetPlatformSettings()
	if err != nil {
		t.Fatal(err)
	}
	for key := range body {
		if _, ok := stored[key]; ok {
			t.Errorf("PATCH wrote %s without an encryption key", key)
		}
	}
}

func TestReconfigureEmail_RefusesPlaintextMailerooKey(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	srv.store.SetEncryptionKey(bytes.Repeat([]byte{7}, 32))
	if err := srv.store.SetPlatformSetting(settingMailerooAPIKey, "legacy-key"); err != nil {
		t.Fatal(err)
	}
	srv.reconfigureEmail()
	if srv.email != nil || !srv.emailAPIKey.IsZero() {
		t.Error("plaintext Maileroo key became a live credential")
	}
}

func TestInit2FASecret_EncryptedAcrossRestarts(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	srv.store.SetEncryptionKey(bytes.Repeat([]byte{7}, 32))
	if err := srv.Init2FASecret(); err != nil {
		t.Fatal(err)
	}
	raw, err := srv.store.GetPlatformSetting("2fa_challenge_secret")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(raw, "enc:") {
		t.Error("2FA challenge key was not stored encrypted")
	}

	restarted := New(srv.store)
	t.Cleanup(restarted.Stop)
	if err := restarted.Init2FASecret(); err != nil {
		t.Fatal(err)
	}
	if len(srv.twoFAChallengeSecret) == 0 || !bytes.Equal(restarted.twoFAChallengeSecret, srv.twoFAChallengeSecret) {
		t.Error("2FA challenge key did not survive restart")
	}
}

func TestInit2FASecret_RefusesPlaintext(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	srv.store.SetEncryptionKey(bytes.Repeat([]byte{7}, 32))
	encoded := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{3}, 32))
	if err := srv.store.SetPlatformSetting("2fa_challenge_secret", encoded); err != nil {
		t.Fatal(err)
	}
	if err := srv.Init2FASecret(); !errors.Is(err, store.ErrSecretNotEncrypted) {
		t.Errorf("Init2FASecret returned %v, want ErrSecretNotEncrypted", err)
	}
}

func TestInit2FASecret_PreservesLegacyKeyAfterBackfill(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	srv.store.SetEncryptionKey(bytes.Repeat([]byte{7}, 32))
	want := bytes.Repeat([]byte{3}, 32)
	if err := srv.store.SetPlatformSetting("2fa_challenge_secret", base64.StdEncoding.EncodeToString(want)); err != nil {
		t.Fatal(err)
	}
	if n, err := srv.store.EncryptSecretPlatformSettingsAtRest(); err != nil || n != 1 {
		t.Fatalf("backfill encrypted %d rows, want 1, err=%v", n, err)
	}
	if err := srv.Init2FASecret(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(srv.twoFAChallengeSecret, want) {
		t.Error("backfill changed the 2FA challenge signing key")
	}
}

func TestSecretSettings_LegacyKeyNames(t *testing.T) {
	keys := store.LegacyPlaintextSecretSettings()
	for _, key := range []string{settingMailerooAPIKey, "2fa_challenge_secret"} {
		if !slices.Contains(keys, key) {
			t.Errorf("backfill is missing %s", key)
		}
	}
}

// A Maileroo key the server cannot read (here, encrypted under a different
// key) must not lock the admin out: GET still answers and leaves the key out,
// and a PATCH with a new key replaces the unreadable row.
func TestAdminSettings_UnreadableMailerooKeyCanBeReplaced(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	srv.store.SetEncryptionKey(bytes.Repeat([]byte{9}, 32))
	if err := srv.store.SetSecretPlatformSetting(settingMailerooAPIKey, "mlr-old-key-under-other-key"); err != nil {
		t.Fatal(err)
	}
	srv.store.SetEncryptionKey(bytes.Repeat([]byte{7}, 32))
	token := bootstrapFirstUser(t, srv, "admin@test.com", "Admin")

	rr := doRequestWithCookie(srv, "GET", "/api/v1/admin/settings", nil, token)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET returned %d with an unreadable key, want 200", rr.Code)
	}
	var settings map[string]string
	if err := json.Unmarshal(rr.Body.Bytes(), &settings); err != nil {
		t.Fatal(err)
	}
	if _, ok := settings[settingMailerooAPIKey]; ok {
		t.Error("GET returned a value for an unreadable key")
	}
	if strings.Contains(rr.Body.String(), "enc:") {
		t.Error("GET exposed ciphertext")
	}

	const newKey = "mlr-new-4444555566667777"
	rr = doRequestWithCookie(srv, "PATCH", "/api/v1/admin/settings", map[string]string{settingMailerooAPIKey: newKey}, token)
	if rr.Code != http.StatusOK {
		t.Fatalf("PATCH returned %d, want 200: %s", rr.Code, rr.Body.String())
	}
	if got, err := srv.store.GetSecretPlatformSetting(settingMailerooAPIKey); err != nil || got != newKey {
		t.Errorf("new key not stored readable: got %q err=%v", got, err)
	}
	if srv.email == nil {
		t.Error("email sender not configured from the replacement key")
	}
}
