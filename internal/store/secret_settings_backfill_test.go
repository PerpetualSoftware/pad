package store

import (
	"errors"
	"strings"
	"testing"
)

func TestSecretSettings_BackfillAndRerun(t *testing.T) {
	s := testStoreSQLite(t)
	setTestEncryptionKey(t, s)
	legacy := map[string]string{
		"maileroo_api_key":     "legacy-mail-key",
		"2fa_challenge_secret": "bGVnYWN5",
	}
	for key, value := range legacy {
		if err := s.SetPlatformSetting(key, value); err != nil {
			t.Fatal(err)
		}
	}

	if n, err := s.EncryptSecretPlatformSettingsAtRest(); err != nil || n != 2 {
		t.Fatalf("first backfill encrypted %d rows, want 2, err=%v", n, err)
	}
	first, err := s.GetPlatformSettings()
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range legacy {
		if !strings.HasPrefix(first[key], "enc:") {
			t.Errorf("%s is not encrypted", key)
		}
		if got, err := s.GetSecretPlatformSetting(key); err != nil || got != want {
			t.Errorf("%s did not round-trip, err=%v", key, err)
		}
	}

	if n, err := s.EncryptSecretPlatformSettingsAtRest(); err != nil || n != 0 {
		t.Fatalf("second backfill encrypted %d rows, want 0, err=%v", n, err)
	}
	for key := range legacy {
		if raw, err := s.GetPlatformSetting(key); err != nil || raw != first[key] {
			t.Errorf("second backfill changed %s, err=%v", key, err)
		}
	}
}

func TestSecretSettings_KeylessBackfill(t *testing.T) {
	s := testStoreSQLite(t)
	keys := []string{"maileroo_api_key", "2fa_challenge_secret"}
	for _, key := range keys {
		if err := s.SetPlatformSetting(key, "legacy"); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := s.EncryptSecretPlatformSettingsAtRest(); err != nil || n != 0 {
		t.Fatalf("keyless backfill encrypted %d rows, want 0, err=%v", n, err)
	}
	for _, key := range keys {
		if raw, err := s.GetPlatformSetting(key); err != nil || raw != "legacy" {
			t.Errorf("keyless backfill changed %s, err=%v", key, err)
		}
	}
}

func TestSecretSettings_BackfillSkipsAbsentRows(t *testing.T) {
	s := testStoreSQLite(t)
	setTestEncryptionKey(t, s)
	if n, err := s.EncryptSecretPlatformSettingsAtRest(); err != nil || n != 0 {
		t.Fatalf("backfill encrypted %d rows, want 0, err=%v", n, err)
	}
	stored, err := s.GetPlatformSettings()
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"maileroo_api_key", "2fa_challenge_secret"} {
		if _, ok := stored[key]; ok {
			t.Errorf("backfill created %s", key)
		}
	}
}

func TestSecretSettings_BackfillOnlyLegacySecrets(t *testing.T) {
	s := testStoreSQLite(t)
	setTestEncryptionKey(t, s)
	untouched := map[string]string{
		"decision_api_key":     "unexpected-plaintext",
		"platform_name":        "Acme",
		"maileroo_api_key":     "enc:invalid",
		"2fa_challenge_secret": "",
	}
	for key, value := range untouched {
		if err := s.SetPlatformSetting(key, value); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := s.EncryptSecretPlatformSettingsAtRest(); err != nil || n != 0 {
		t.Fatalf("backfill encrypted %d rows, want 0, err=%v", n, err)
	}
	stored, err := s.GetPlatformSettings()
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range untouched {
		if raw, ok := stored[key]; !ok || raw != want {
			t.Errorf("backfill changed %s", key)
		}
	}
	if _, err := s.GetSecretPlatformSetting("decision_api_key"); !errors.Is(err, ErrSecretNotEncrypted) {
		t.Errorf("decision key read returned %v, want ErrSecretNotEncrypted", err)
	}
}

func TestSecretSettings_BackfillPreservesConcurrentChange(t *testing.T) {
	s := testStoreSQLite(t)
	setTestEncryptionKey(t, s)
	if err := s.SetPlatformSetting("maileroo_api_key", "before"); err != nil {
		t.Fatal(err)
	}
	encryptSecretSettingsAfterReadHook = func() {
		if err := s.SetPlatformSetting("maileroo_api_key", "after"); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { encryptSecretSettingsAfterReadHook = nil })

	if n, err := s.EncryptSecretPlatformSettingsAtRest(); err != nil || n != 0 {
		t.Errorf("backfill encrypted %d rows, want 0, err=%v", n, err)
	}
	if raw, err := s.GetPlatformSetting("maileroo_api_key"); err != nil || raw != "after" {
		t.Errorf("concurrent Maileroo key change did not survive, err=%v", err)
	}
}
