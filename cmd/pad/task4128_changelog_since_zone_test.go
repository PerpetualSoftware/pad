package main

import (
	"encoding/json"
	"testing"
	"time"
	_ "time/tzdata"
)

// The changelog's since is the user's calendar day, not the machine's. The
// machine runs Pago_Pago (UTC-11) and the user is in Kiritimati (UTC+14): 25
// hours apart, so the two days always differ.
func TestTZ4128_ChangelogSinceIsUserDay(t *testing.T) {
	kiri, err := time.LoadLocation("Pacific/Kiritimati")
	if err != nil {
		t.Fatal(err)
	}
	pago, err := time.LoadLocation("Pacific/Pago_Pago")
	if err != nil {
		t.Fatal(err)
	}
	hits := 0
	root := tzCLIWithLocal(t, tzStub(`"Pacific/Kiritimati"`, &hits), pago)
	sinceDay := func() string { return time.Now().AddDate(0, 0, -7).In(kiri).Format("2006-01-02") }
	before := sinceDay()
	out, _, err := tzRun(t, root, "project", "changelog", "--days", "7", "--format", "json")
	after := sinceDay()
	if err != nil {
		t.Fatalf("changelog: %v (out=%q)", err, out)
	}
	var resp struct {
		Since string `json:"since"`
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("parse %q: %v", out, err)
	}
	if resp.Since != before && resp.Since != after {
		t.Errorf("since = %q, want the Kiritimati day %q (or %q across midnight)", resp.Since, before, after)
	}
}

// An explicit --since is reported as given: it parses as UTC midnight, so
// formatting it in a UTC-11 zone would show the day before.
func TestTZ4128_ChangelogExplicitSinceUnshifted(t *testing.T) {
	hits := 0
	root := tzCLIWithLocal(t, tzStub(`"Pacific/Pago_Pago"`, &hits), time.UTC)
	out, _, err := tzRun(t, root, "project", "changelog", "--since", "2026-03-01", "--format", "json")
	if err != nil {
		t.Fatalf("changelog: %v (out=%q)", err, out)
	}
	var resp struct {
		Since string `json:"since"`
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("parse %q: %v", out, err)
	}
	if resp.Since != "2026-03-01" {
		t.Errorf("since = %q, want 2026-03-01", resp.Since)
	}
}
