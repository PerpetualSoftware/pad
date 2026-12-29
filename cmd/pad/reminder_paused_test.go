package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestItemReminders_PausedState(t *testing.T) {
	firedAt := "2026-10-01T09:00:00Z"
	ackedAt := "2026-10-01T09:05:00Z"
	setupFormatRoutingTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/items/TASK-5"):
			n := 5
			_ = json.NewEncoder(w).Encode(models.Item{
				ID: "i1", Slug: "task-5", CollectionSlug: "tasks", CollectionPrefix: "TASK", ItemNumber: &n, Title: "T", Fields: `{"status":"done"}`,
			})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/items/i1/reminders"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ref": "TASK-5",
				"reminders": []models.Reminder{
					{ID: "r-paused", RemindAt: "2099-01-01T09:00:00Z", Paused: true},
					{ID: "r-armed", RemindAt: "2099-01-02T09:00:00Z"},
					{ID: "r-fired", RemindAt: "2026-10-01T09:00:00Z", FiredAt: &firedAt},
					{ID: "r-acked", RemindAt: "2026-10-01T08:00:00Z", FiredAt: &firedAt, AckedAt: &ackedAt},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	formatFlag = "table"
	var buf bytes.Buffer
	cmd := remindersCmd()
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"TASK-5"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("reminders table: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"r-paused", "paused (item closed)",
		"r-armed", "armed",
		"r-fired", "FIRED — needs ack",
		"r-acked", "acknowledged",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("table output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "r-paused  2099-01-01T09:00:00Z  armed") {
		t.Errorf("paused row rendered as armed:\n%s", out)
	}

	formatFlag = "json"
	cmdJSON := remindersCmd()
	cmdJSON.SetArgs([]string{"TASK-5"})
	var execErr error
	jsonOut := captureStdout(t, func() { execErr = cmdJSON.Execute() })
	if execErr != nil {
		t.Fatalf("reminders json: %v", execErr)
	}
	var got []models.Reminder
	if err := json.Unmarshal([]byte(jsonOut), &got); err != nil {
		t.Fatalf("invalid json stdout %q: %v", jsonOut, err)
	}
	if len(got) != 4 || !got[0].Paused || got[1].Paused {
		t.Fatalf("json reminders = %+v", got)
	}
}

func TestItemUpdate_WarnReminderPaused(t *testing.T) {
	const instant = "2099-05-01T09:00:00Z"
	wantStderr := "warning: closing this item paused its reminder for " + instant + "; it will not fire unless the item is reopened"

	for _, withWarning := range []bool{true, false} {
		for _, format := range []string{"table", "json"} {
			name := format
			if withWarning {
				name += "/warn"
			} else {
				name += "/clean"
			}
			t.Run(name, func(t *testing.T) {
				setupFormatRoutingTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					n := 5
					it := models.Item{
						ID: "i1", Slug: "task-5", CollectionSlug: "tasks", CollectionPrefix: "TASK", ItemNumber: &n,
						Title: "Follow up", Fields: `{"status":"done"}`,
					}
					if r.Method == http.MethodPatch && withWarning {
						it.Warnings = &models.ItemWriteWarnings{ReminderPaused: instant}
					}
					_ = json.NewEncoder(w).Encode(it)
				}))
				formatFlag = format
				cmd := updateCmd()
				cmd.SetArgs([]string{"TASK-5", "--status", "done"})
				var execErr error
				var stdout string
				stderr := captureStderr(t, func() {
					stdout = captureStdout(t, func() {
						execErr = cmd.Execute()
					})
				})
				if execErr != nil {
					t.Fatalf("update: %v", execErr)
				}
				if withWarning {
					if !strings.Contains(stderr, wantStderr) {
						t.Fatalf("stderr = %q, want %q", stderr, wantStderr)
					}
				} else if strings.Contains(stderr, "paused its reminder") {
					t.Fatalf("unexpected reminder paused warning on stderr: %q", stderr)
				}
				if format == "json" {
					var parsed map[string]any
					if err := json.Unmarshal([]byte(stdout), &parsed); err != nil {
						t.Fatalf("stdout not valid JSON: %v\nstdout=%q", err, stdout)
					}
					if withWarning {
						w, _ := parsed["warnings"].(map[string]any)
						if w == nil || w["reminder_paused"] != instant {
							t.Fatalf("json warnings = %v, want reminder_paused=%s", parsed["warnings"], instant)
						}
					} else if _, hasWarnings := parsed["warnings"]; hasWarnings {
						t.Fatalf("unexpected warnings in json stdout: %v", parsed["warnings"])
					}
				}
			})
		}
	}
}

func TestItemUpdate_WarnCommentUnconfirmed(t *testing.T) {
	const wantStderr = "warning: the item was updated, but its comment could not be confirmed: check `pad item comments TASK-5`, and if it is not there add only the comment with `pad item comment TASK-5 \"...\"`\n"

	for _, format := range []string{"table", "json"} {
		t.Run(format, func(t *testing.T) {
			setupFormatRoutingTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				n := 5
				it := models.Item{
					ID: "i1", Slug: "task-5", CollectionSlug: "tasks", CollectionPrefix: "TASK", ItemNumber: &n,
					Title: "Follow up", Fields: `{"status":"open"}`,
				}
				if r.Method == http.MethodPatch {
					it.Warnings = &models.ItemWriteWarnings{CommentUnconfirmed: true}
				}
				_ = json.NewEncoder(w).Encode(it)
			}))
			formatFlag = format
			cmd := updateCmd()
			cmd.SetArgs([]string{"TASK-5", "--title", "Follow up", "--comment", "why"})
			var execErr error
			var stdout string
			stderr := captureStderr(t, func() {
				stdout = captureStdout(t, func() {
					execErr = cmd.Execute()
				})
			})
			if execErr != nil {
				t.Fatalf("update: %v", execErr)
			}
			if !strings.Contains(stderr, wantStderr) {
				t.Fatalf("stderr = %q, want %q", stderr, wantStderr)
			}
			if format == "json" {
				var parsed struct {
					Warnings map[string]any `json:"warnings"`
				}
				if err := json.Unmarshal([]byte(stdout), &parsed); err != nil {
					t.Fatalf("stdout not valid JSON: %v\nstdout=%q", err, stdout)
				}
				if parsed.Warnings["comment_unconfirmed"] != true {
					t.Fatalf("json warnings = %v, want comment_unconfirmed true", parsed.Warnings)
				}
			}
		})
	}
}
