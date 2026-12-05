package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

type redactUnreadInput struct{ reads int }

func (r *redactUnreadInput) Read([]byte) (int, error) {
	r.reads++
	return 0, fmt.Errorf("stdin must not be read")
}

func TestRedactCLIRefusesAgentBeforeInputOrHTTP(t *testing.T) {
	for _, env := range []string{"CLAUDECODE", "PAD_AGENT"} {
		t.Run(env, func(t *testing.T) {
			var requests atomic.Int64
			setupFormatRoutingTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); w.WriteHeader(500) }))
			t.Setenv(env, "1")
			for _, args := range [][]string{{"TASK-5"}, {"TASK-5", "--match", "-", "--yes"}, {"TASK-5", "--match", "zqx7k9w2", "--dry-run"}} {
				input := &redactUnreadInput{}
				var out bytes.Buffer
				cmd := itemRedactCmd()
				cmd.SetIn(input)
				cmd.SetOut(&out)
				cmd.SetErr(&out)
				cmd.SetArgs(args)
				err := cmd.Execute()
				if err == nil || !strings.Contains(err.Error(), "run it from a terminal outside any agent harness, or from the web UI") {
					t.Fatal("missing local human refusal")
				}
				if input.reads != 0 || requests.Load() != 0 {
					t.Fatalf("read stdin %d times and sent %d requests", input.reads, requests.Load())
				}
				if strings.Contains(out.String(), "zqx7k9w2") {
					t.Fatal("output echoed match")
				}
			}
		})
	}
}

func TestRedactCLIInputAndConfirmation(t *testing.T) {
	for _, tc := range []struct {
		name          string
		args          []string
		stdin         string
		wantRequests  int
		wantErr, warn bool
	}{
		{"stdin", []string{"--match", "-", "--yes"}, "zqx7k9w2\n", 2, false, false},
		{"confirmation", []string{"--match", "-"}, "zqx7k9w2\n", 1, true, false},
		{"argv", []string{"--match", "zqx7k9w2", "--dry-run"}, "", 1, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CLAUDECODE", "")
			t.Setenv("PAD_AGENT", "")
			var requests atomic.Int64
			setupFormatRoutingTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				var b map[string]any
				if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
					t.Error(err)
				}
				if b["match"] != "zqx7k9w2" {
					t.Error("wrong input")
				}
				if requests.Load() == 2 && b["expected_total"] != float64(3) {
					t.Error("missing expected total")
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"dry_run":true,"ref":"TASK-5","total":3,"counts":{"content":3},"marker":"[redacted 2026-12-05]","cascaded_refs":[]}`)
			}))
			var out bytes.Buffer
			cmd := itemRedactCmd()
			cmd.SetIn(strings.NewReader(tc.stdin))
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs(append([]string{"TASK-5"}, tc.args...))
			err := cmd.Execute()
			if (err != nil) != tc.wantErr {
				t.Fatalf("error=%v", err)
			}
			if requests.Load() != int64(tc.wantRequests) {
				t.Fatalf("requests=%d", requests.Load())
			}
			if strings.Contains(out.String(), "zqx7k9w2") {
				t.Fatal("echoed match")
			}
			if tc.warn && !strings.Contains(out.String(), "shell history") {
				t.Fatal("missing argv warning")
			}
			if tc.wantRequests == 2 && !strings.Contains(out.String(), "content") {
				t.Fatal("missing preview counts")
			}
		})
	}
}

func TestRedactCLIReportsWhatItCannotReach(t *testing.T) {
	t.Setenv("CLAUDECODE", "")
	t.Setenv("PAD_AGENT", "")
	var requests atomic.Int64
	setupFormatRoutingTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			fmt.Fprint(w, `{"dry_run":true,"ref":"TASK-5","total":2,"counts":{"title":2},"marker":"[redacted 2026-12-05]","unscannable":{"attachments":1},"other_items":{"count":1,"refs":["TASK-9"]},"cascaded_refs":[]}`)
			return
		}
		fmt.Fprint(w, `{"dry_run":false,"ref":"TASK-5","total":2,"counts":{"title":2},"marker":"[redacted 2026-12-05]","unscannable":{"attachments":1},"cascaded_refs":["TASK-7"],"residue_purged":false}`)
	}))
	var out bytes.Buffer
	cmd := itemRedactCmd()
	cmd.SetIn(strings.NewReader("zqx7k9w2\n"))
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"TASK-5", "--match", "-", "--yes"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Attachments not redacted", "TASK-9", "TASK-7", "Physical residue was not purged"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output lacks %q", want)
		}
	}
	if strings.Contains(out.String(), "zqx7k9w2") {
		t.Fatal("echoed match")
	}
}

func TestRedactCLIZeroMatchesStopsAfterPreview(t *testing.T) {
	t.Setenv("CLAUDECODE", "")
	t.Setenv("PAD_AGENT", "")
	var requests atomic.Int64
	setupFormatRoutingTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"dry_run":true,"ref":"TASK-5","total":0,"counts":{},"marker":"[redacted 2026-12-05]","cascaded_refs":[]}`)
	}))
	var out bytes.Buffer
	cmd := itemRedactCmd()
	cmd.SetIn(strings.NewReader("zqx7k9w2\n"))
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"TASK-5", "--match", "-"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("zero matches must not ask for confirmation: %v", err)
	}
	if requests.Load() != 1 || !strings.Contains(out.String(), "nothing to redact") {
		t.Fatalf("requests=%d", requests.Load())
	}
}

func TestRedactCLIZeroMatchesJSON(t *testing.T) {
	t.Setenv("CLAUDECODE", "")
	t.Setenv("PAD_AGENT", "")
	previous := formatFlag
	t.Cleanup(func() { formatFlag = previous })
	formatFlag = "json"
	setupFormatRoutingTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"dry_run":true,"ref":"TASK-5","total":0,"counts":{},"marker":"[redacted 2026-12-05]","cascaded_refs":[]}`)
	}))
	var out, errOut bytes.Buffer
	cmd := itemRedactCmd()
	cmd.SetIn(strings.NewReader("zqx7k9w2\n"))
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{"TASK-5", "--match", "-"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var got models.RedactResult
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Total != 0 || got.Ref != "TASK-5" {
		t.Fatalf("zero-match apply wrote no JSON result: %q", out.String())
	}
}
