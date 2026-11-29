package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/cli"
)

func TestDeviceLogin_CLIPrintsCodeURLAndAccount(t *testing.T) {
	isolateHome(t)
	withFastCLIAuthPolling(t, time.Millisecond, time.Second, 2)
	if loginCmd().Flags().Lookup("device") == nil {
		t.Fatal("missing --device flag")
	}
	for _, uri := range []string{"", "https://pad.example/activate"} {
		t.Run(uri, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Method == "POST" {
					var in map[string]bool
					if err := json.NewDecoder(r.Body).Decode(&in); err != nil || !in["device"] {
						t.Error("missing device body", err)
					}
					_ = json.NewEncoder(w).Encode(map[string]string{"session_code": "test-code", "user_code": "BCDF-GHJK", "verification_uri": uri})
					return
				}
				_, _ = w.Write([]byte(`{"status":"approved","token":"test-token","user":{"id":"user","username":"deviceuser","email":"device@example.com","name":"Display Name"}}`))
			}))
			defer srv.Close()
			c := cli.NewClientFromURL(srv.URL)
			c.SetHTTPClient(srv.Client())
			cfg := remoteHeadlessCfg(srv.URL)
			out := captureStdout(t, func() {
				if err := doDeviceLogin(c, cfg, false); err != nil {
					t.Error(err)
				}
			})
			want := uri
			if want == "" {
				want = srv.URL + "/activate"
			}
			for _, part := range []string{want, "\nBCDF-GHJK\n", "deviceuser", "device@example.com"} {
				if !strings.Contains(out, part) {
					t.Errorf("output missing %q: %s", part, out)
				}
			}
		})
	}
}

// An SSH-chosen device login against a server that predates device codes
// falls back to the ordinary link it created; an explicit --device fails.
func TestDeviceLogin_AutoFallsBackOnOldServer(t *testing.T) {
	isolateHome(t)
	withFastCLIAuthPolling(t, time.Millisecond, time.Second, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "POST" {
			_ = json.NewEncoder(w).Encode(map[string]string{"session_code": "old-code", "auth_url": "http://evil.example/auth/cli/old-code"})
			return
		}
		_, _ = w.Write([]byte(`{"status":"approved","token":"test-token","user":{"id":"user","email":"old@example.com","name":"Old Name"}}`))
	}))
	defer srv.Close()
	c := cli.NewClientFromURL(srv.URL)
	c.SetHTTPClient(srv.Client())
	cfg := remoteHeadlessCfg(srv.URL)
	out := captureStdout(t, func() {
		if err := doDeviceLogin(c, cfg, true); err != nil {
			t.Error(err)
		}
	})
	for _, part := range []string{srv.URL + "/auth/cli/old-code", "Old Name", "old@example.com"} {
		if !strings.Contains(out, part) {
			t.Errorf("output missing %q: %s", part, out)
		}
	}
	if strings.Contains(out, "evil.example") {
		t.Errorf("printed the server-supplied auth_url: %s", out)
	}
	if err := doDeviceLogin(c, cfg, false); err == nil {
		t.Error("explicit --device against an old server should fail")
	}
}
