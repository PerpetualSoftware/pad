package main

import (
	"encoding/json"
	"testing"
)

// The changelog's since is the day the server worked out in the user's zone.
// The command prints it as given, whatever the machine's or the user's zone.
func TestTZ4128_ChangelogSinceIsUserDay(t *testing.T) {
	hits := 0
	root := tzCLI(t, tzStub(`"Pacific/Kiritimati"`, &hits))
	out, _, err := tzRun(t, root, "project", "changelog", "--days", "7", "--format", "json")
	if err != nil {
		t.Fatalf("changelog: %v (out=%q)", err, out)
	}
	var resp struct {
		Since string `json:"since"`
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("parse %q: %v", out, err)
	}
	if resp.Since != tzChangelogDay {
		t.Errorf("since = %q, want the server's day %q", resp.Since, tzChangelogDay)
	}
}

// An explicit --since is reported as given: it parses as UTC midnight, so
// formatting it in a UTC-11 zone would show the day before.
func TestTZ4128_ChangelogExplicitSinceUnshifted(t *testing.T) {
	hits := 0
	root := tzCLI(t, tzStub(`"Pacific/Pago_Pago"`, &hits))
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
