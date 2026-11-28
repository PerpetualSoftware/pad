package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/decision"
	"github.com/PerpetualSoftware/pad/internal/secret"
)

func TestBootstrapPlaybookMatchLiveRunner(t *testing.T) {
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)
	paid, err := decision.New(decision.Config{Provider: decision.ProviderTypesafe, APIKey: secret.New("test-only")})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		provider decision.Provider
		want     string
	}{
		{"off", nil, ""},
		{"fake", &fakeMatchProvider{}, `{"available":true,"billable":false}`},
		{"paid", paid, `{"available":true,"billable":true}`},
		{"disabled", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv.SetDecisionRunner(decision.NewRunner(srv.store, tc.provider, nil))
			rr := doRequest(srv, "GET", "/api/v1/workspaces/"+slug+"/agent/bootstrap", nil)
			if rr.Code != http.StatusOK {
				t.Fatalf("status = %d", rr.Code)
			}
			var body map[string]json.RawMessage
			if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if got := string(body["playbook_match"]); got != tc.want {
				t.Errorf("playbook_match = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestServerDecisionProviderAccessAndLiveSettings(t *testing.T) {
	clearDecisionEnv(t)
	srv, admin := decisionSettingsServer(t)
	member := registerNonAdmin(t, srv, "member@test.com", "Member")
	httpServer := httptest.NewServer(srv)
	defer httpServer.Close()
	read := func(token string) (int, map[string]any) {
		t.Helper()
		req, err := http.NewRequest("GET", httpServer.URL+"/api/v1/server/decision-provider", nil)
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.AddCookie(&http.Cookie{Name: "pad_session", Value: token})
		}
		resp, err := httpServer.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "api_key") || strings.Contains(string(b), decisionTestKey) {
			t.Fatal("response exposes key metadata or material")
		}
		var body map[string]any
		if resp.StatusCode == http.StatusOK {
			if err := json.Unmarshal(b, &body); err != nil {
				t.Fatal(err)
			}
			if len(body) != 4 {
				t.Errorf("unexpected response fields: %v", body)
			}
		}
		return resp.StatusCode, body
	}
	if status, _ := read(""); status != http.StatusUnauthorized {
		t.Errorf("unauthenticated status = %d, want 401", status)
	}
	check := func(enabled bool, provider, model string) {
		t.Helper()
		status, body := read(member)
		if status != http.StatusOK {
			t.Fatalf("member status = %d, want 200", status)
		}
		if body["enabled"] != enabled || body["provider"] != provider || body["model"] != model || body["billable"] != enabled {
			t.Errorf("unexpected effective provider: %v", body)
		}
	}
	check(false, "none", "")
	if _, code, _ := putDecisionSettings(t, srv, admin, map[string]interface{}{"enabled": true, "provider": "typesafe", "model": "jev-test", "api_key": decisionTestKey}); code != http.StatusOK {
		t.Fatalf("enable status = %d", code)
	}
	check(true, "typesafe", "jev-test")
	if _, code, _ := putDecisionSettings(t, srv, admin, map[string]interface{}{"enabled": false}); code != http.StatusOK {
		t.Fatalf("disable status = %d", code)
	}
	check(false, "none", "")
}
