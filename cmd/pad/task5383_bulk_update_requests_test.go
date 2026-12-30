package main

import (
	"encoding/json"
	"net/http"
	"path"
	"reflect"
	"sync"
	"testing"
)

// TASK-5383: bulk-update sends one PATCH per argument and no GET. The `updated`
// refs come from the PATCH responses, and a missing item fails on its PATCH.
func TestBulkUpdate_SendsOneRequestPerItem(t *testing.T) {
	numbers := map[string]int{"TASK-1": 1, "fix-the-login": 7, "TASK-3": 3}
	var mu sync.Mutex
	var requests []string
	setupPushTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		identifier := path.Base(r.URL.Path)
		mu.Lock()
		requests = append(requests, r.Method+" "+identifier)
		mu.Unlock()
		number, ok := numbers[identifier]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"Item not found"}}`))
			return
		}
		item := map[string]any{
			"id": "item-" + identifier, "slug": identifier, "title": "An item",
			"collection_slug": "tasks", "collection_prefix": "TASK",
			"item_number": number, "fields": `{"status":"done"}`,
		}
		if r.Method != http.MethodPatch {
			// Not the PATCH response's ref, so a row built from a read shows.
			item["item_number"] = number + 100
		}
		_ = json.NewEncoder(w).Encode(item)
	}))
	oldFormat := formatFlag
	formatFlag = "json"
	t.Cleanup(func() { formatFlag = oldFormat })

	var execErr error
	stdout := captureStdout(t, func() {
		cmd := bulkUpdateCmd()
		cmd.SetArgs([]string{"--status", "done", "TASK-1", "fix-the-login", "TASK-404", "TASK-3"})
		cmd.SilenceUsage = true
		execErr = cmd.Execute()
	})
	if execErr != nil {
		t.Fatalf("bulk-update: %v", execErr)
	}

	mu.Lock()
	defer mu.Unlock()
	wantRequests := []string{"PATCH TASK-1", "PATCH fix-the-login", "PATCH TASK-404", "PATCH TASK-3"}
	if !reflect.DeepEqual(requests, wantRequests) {
		t.Errorf("requests = %v, want %v", requests, wantRequests)
	}

	var res struct {
		Updated []struct {
			Ref string `json:"ref"`
		} `json:"updated"`
		Failed []struct {
			Ref   string `json:"ref"`
			Error string `json:"error"`
			Code  string `json:"code"`
		} `json:"failed"`
		Total int `json:"total"`
	}
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		t.Fatalf("decode %q: %v", stdout, err)
	}
	var refs []string
	for _, row := range res.Updated {
		refs = append(refs, row.Ref)
	}
	if want := []string{"TASK-1", "TASK-7", "TASK-3"}; !reflect.DeepEqual(refs, want) {
		t.Errorf("updated refs = %v, want %v", refs, want)
	}
	if len(res.Failed) != 1 || res.Failed[0].Ref != "TASK-404" || res.Failed[0].Code != "not_found" ||
		res.Failed[0].Error != "item TASK-404 not found in workspace demo" {
		t.Errorf("failed = %+v, want one not_found row for TASK-404", res.Failed)
	}
	if res.Total != 4 {
		t.Errorf("total = %d, want 4", res.Total)
	}
}
