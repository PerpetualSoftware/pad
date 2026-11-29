package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
)

func TestItemListGroupByStdioCompatibility(t *testing.T) {
	var requests atomic.Int32
	srv := setupFormatRoutingTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/items") {
			requests.Add(1)
			if r.URL.Query().Has("group_by") {
				t.Errorf("stdio forwards group_by: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(routingTestItems())
			return
		}
		http.NotFound(w, r)
	}))
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "--url", srv.URL, "--workspace", "demo", "mcp", "serve")
	cmd.Env = append(os.Environ(), padHelperEnv+"=1")
	cmd.Stdin = strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":` + goldenClientInfo + "}\n" +
			`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
			`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"pad_item","arguments":{"action":"list","group_by":"status"}}}` + "\n")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("stdio failed: %v\n%s", err, stderr.String())
	}
	scanner := bufio.NewScanner(&stdout)
	for scanner.Scan() {
		var response struct {
			ID     int             `json:"id"`
			Error  json.RawMessage `json:"error"`
			Result struct {
				IsError           bool            `json:"isError"`
				StructuredContent json.RawMessage `json:"structuredContent"`
			} `json:"result"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if response.ID != 2 {
			continue
		}
		if len(response.Error) != 0 || response.Result.IsError || !bytes.Contains(response.Result.StructuredContent, []byte("first task")) {
			t.Fatalf("list failed: %s\nstderr: %s", scanner.Text(), stderr.String())
		}
		if requests.Load() != 1 {
			t.Fatalf("requests = %d; want 1", requests.Load())
		}
		return
	}
	t.Fatalf("no list result: %s\nstderr: %s; scan: %v", stdout.String(), stderr.String(), scanner.Err())
}
