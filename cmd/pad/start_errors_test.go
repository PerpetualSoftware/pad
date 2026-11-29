package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/cli"
)

func TestStartSlotStructuredErrors(t *testing.T) {
	for _, code := range []string{"start_owner_only", "start_playbook_taken"} {
		var out bytes.Buffer
		writeRootStructuredError(&out, &cli.APIError{Code: code, Message: "start refused", Details: json.RawMessage(`{"holder_ref":"PLAYB-1"}`)})
		if !strings.Contains(out.String(), cli.StructuredErrorMarker) || !strings.Contains(out.String(), code) || !strings.Contains(out.String(), "PLAYB-1") {
			t.Errorf("%s: %s", code, out.String())
		}
	}
}

func TestStartSlotMarkdown(t *testing.T) {
	out := captureStdout(t, func() {
		if err := printBootstrapMarkdown([]byte(`{"start":{"ref":"PLAYB-1","title":"Begin","mode":"offer","pending":false,"directive":"Offer this playbook."}}`)); err != nil {
			t.Fatal(err)
		}
	})
	for _, want := range []string{"## Start", "PLAYB-1", "Begin", "offer", "pending: false", "Offer this playbook."} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
}

func TestBootstrapMarkdown_StartConflicts(t *testing.T) {
	out := captureStdout(t, func() {
		if err := printBootstrapMarkdown([]byte(`{"start":{"ref":"PLAYB-1","title":"Begin","mode":"run","pending":true,"directive":"Run Begin before other work.","conflicts":["PLAYB-2","PLAYB-3"]}}`)); err != nil {
			t.Fatal(err)
		}
	})
	want := "Run Begin before other work.\n- conflicts: PLAYB-2, PLAYB-3\n"
	if !strings.Contains(out, want) {
		t.Errorf("missing directive followed by conflicts line %q in %s", want, out)
	}
}
