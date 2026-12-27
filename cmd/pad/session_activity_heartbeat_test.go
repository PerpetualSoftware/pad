package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/cli"
)

const heartbeatWorker = "wk_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func setupActivityParent(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PAD_TOKEN", "activity-local-test")
	oldResolve, oldSpawn := sessionActivityResolveIdentity, sessionActivitySpawn
	t.Cleanup(func() {
		sessionActivityResolveIdentity, sessionActivitySpawn = oldResolve, oldSpawn
	})
	sessionActivityResolveIdentity = func() (string, string) { return "agent", heartbeatWorker }
	dir, err := cli.SessionsDir()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "activity-"+heartbeatWorker+".stamp")
}

func runActivityParent(t *testing.T, args ...string) {
	t.Helper()
	cmd := sessionActivityCmd()
	cmd.SetArgs(args)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
}

func TestSessionActivityLeaseEnvSendsShortLease(t *testing.T) {
	setupActivityParent(t)
	bodies := make(chan map[string]string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		bodies <- body
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	sessionActivitySpawn = func(state, at, agent, worker, lease string) error {
		client := cli.NewClientFromURLWithAgentName(srv.URL, agent)
		client.SetHTTPClient(srv.Client())
		if err := client.SetWorkerID(worker); err != nil {
			t.Fatal(err)
		}
		if err := client.SetSessionActivity(context.Background(), state, at, lease); err != nil {
			t.Fatal(err)
		}
		return nil
	}
	for _, value := range []string{"short", "long", ""} {
		t.Setenv("PAD_ACTIVITY_LEASE", value)
		runActivityParent(t, "busy")
		select {
		case body := <-bodies:
			lease, present := body["lease"]
			if body["state"] != "busy" || present != (value == "short") || (present && lease != "short") {
				t.Errorf("lease env %q: %v", value, body)
			}
		default:
			t.Fatal("missing activity report")
		}
	}
}

func TestSessionActivityHeartbeatThrottled(t *testing.T) {
	stamp := setupActivityParent(t)
	spawns := 0
	sessionActivitySpawn = func(string, string, string, string, string) error { spawns++; return nil }
	runActivityParent(t, "busy", "--heartbeat")
	runActivityParent(t, "busy", "--heartbeat")
	if _, err := os.Stat(stamp); err != nil || spawns != 1 {
		t.Fatalf("heartbeat spawns = %d, stamp error = %v", spawns, err)
	}
	runActivityParent(t, "busy")
	runActivityParent(t, "busy")
	runActivityParent(t, "idle")
	if spawns != 4 {
		t.Fatalf("prompt and idle spawns = %d, want 3", spawns-1)
	}
	sessionActivityResolveIdentity = func() (string, string) { return "agent", "" }
	runActivityParent(t, "busy", "--heartbeat")
	if spawns != 4 {
		t.Fatal("heartbeat spawned without a worker")
	}
}

func TestSessionActivityHeartbeatFlagOnIdleIsNoop(t *testing.T) {
	setupActivityParent(t)
	flag := sessionActivityCmd().Flags().Lookup("heartbeat")
	if flag == nil || flag.Hidden || flag.Usage != "throttled tool-call heartbeat for hooks" {
		t.Fatal("missing public heartbeat flag or help")
	}
	sessionActivitySpawn = func(string, string, string, string, string) error {
		t.Error("idle heartbeat spawned")
		return nil
	}
	runActivityParent(t, "idle", "--heartbeat")
}
