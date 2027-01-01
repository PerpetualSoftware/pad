package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// bug2640FakeServer answers the calls standup and changelog make: one
// completed item from a collection whose done field is `stage` and one from a
// status collection, an empty dashboard and no in-progress items.
func bug2640FakeServer(t *testing.T) {
	t.Helper()
	mux := http.NewServeMux()
	staged := map[string]any{"ref": "STG-1", "title": "staged", "status": "complete"}
	task := map[string]any{"ref": "TASK-1", "title": "task", "status": "done"}
	mux.HandleFunc("/api/v1/workspaces/ws/standup", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"days": 1, "completed": []any{staged, task}})
	})
	mux.HandleFunc("/api/v1/workspaces/ws/changelog", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"period": "last 7 days", "since": "2026-01-01", "total": 2, "groups": []any{
			map[string]any{"collection": "Stages", "count": 1, "items": []any{staged}},
			map[string]any{"collection": "Tasks", "count": 1, "items": []any{task}},
		}})
	})
	mux.HandleFunc("/api/v1/workspaces/ws/dashboard", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	})
	mux.HandleFunc("/api/v1/workspaces/ws/items", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	setTempHomeMain(t)
	t.Setenv("PAD_URL", srv.URL)
	t.Setenv("PAD_TOKEN", "pad_testtoken")
	origWS, origFormat := workspaceFlag, formatFlag
	t.Cleanup(func() { workspaceFlag, formatFlag = origWS, origFormat })
	workspaceFlag, formatFlag = "ws", "json"
}

func bug2640AssertStatuses(t *testing.T, got map[string]string, out string) {
	t.Helper()
	if len(got) != 2 {
		t.Fatalf("premise: expected both completed items, got %v\n%s", got, out)
	}
	for ref, want := range map[string]string{"STG-1": "complete", "TASK-1": "done"} {
		if got[ref] != want {
			t.Errorf("%s status = %q, want %q (all %v)", ref, got[ref], want, got)
		}
	}
}

// BUG-2640, driven through the real commands: a completed item from a
// collection whose done field is `stage` renders the value the server sent.
// The tasks item is the control.
func TestChangelogCommandShowsTheDoneFieldValue(t *testing.T) {
	bug2640FakeServer(t)
	cmd := changelogCmd()
	cmd.SetArgs([]string{})
	out := captureStdout(t, func() {
		if err := cmd.Execute(); err != nil {
			t.Fatalf("changelog: %v", err)
		}
	})
	var resp struct {
		Groups []struct {
			Items []struct {
				Ref    string `json:"ref"`
				Status string `json:"status"`
			} `json:"items"`
		} `json:"groups"`
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("decode: %v\n%s", err, out)
	}
	got := map[string]string{}
	for _, g := range resp.Groups {
		for _, it := range g.Items {
			got[it.Ref] = it.Status
		}
	}
	bug2640AssertStatuses(t, got, out)
}

func TestStandupCommandShowsTheDoneFieldValue(t *testing.T) {
	bug2640FakeServer(t)
	cmd := standupCmd()
	cmd.SetArgs([]string{})
	out := captureStdout(t, func() {
		if err := cmd.Execute(); err != nil {
			t.Fatalf("standup: %v", err)
		}
	})
	var resp struct {
		Completed []struct {
			Ref    string `json:"ref"`
			Status string `json:"status"`
		} `json:"completed"`
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("decode: %v\n%s", err, out)
	}
	got := map[string]string{}
	for _, it := range resp.Completed {
		got[it.Ref] = it.Status
	}
	bug2640AssertStatuses(t, got, out)
}
