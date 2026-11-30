package main

import (
	"strings"
	"testing"
)

// The bootstrap's account block reaches the CLI reader, and a bootstrap
// without one prints no account section.
func TestBootstrapMarkdown_UnclaimedAccount(t *testing.T) {
	out := captureStdout(t, func() {
		if err := printBootstrapMarkdown([]byte(`{"account":{"unclaimed":true,"expires_at":"2030-01-08T00:00:00Z","directive":"Show your human the claim link."}}`)); err != nil {
			t.Fatal(err)
		}
	})
	for _, want := range []string{"## Account", "unclaimed", "2030-01-08T00:00:00Z", "Show your human the claim link."} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
	out = captureStdout(t, func() {
		if err := printBootstrapMarkdown([]byte(`{}`)); err != nil {
			t.Fatal(err)
		}
	})
	if strings.Contains(out, "## Account") {
		t.Errorf("an account section without an account block: %s", out)
	}
}
