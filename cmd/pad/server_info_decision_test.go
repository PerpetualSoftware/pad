package main

import (
	"encoding/json"
	"github.com/PerpetualSoftware/pad/internal/cli"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/config"
	"github.com/PerpetualSoftware/pad/internal/decision"
	"github.com/PerpetualSoftware/pad/internal/secret"
)

// These exercise the BINDING, not the component: internal/decision has its own
// tests for Resolve and Describe, and they have no opinion about whether
// `pad server info` ever calls them or with which precedence. Per CONVE-19,
// each case here asserts something only the wiring can get wrong.

func TestDescribeDecisionProviderReportsNoneWhenUnconfigured(t *testing.T) {
	t.Setenv("PAD_DECISION_PROVIDER", "")
	t.Setenv("PAD_TYPESAFE_API_KEY", "")
	t.Setenv("PAD_DECISION_MODEL", "")

	got := describeDecisionProvider(&config.Config{})
	if got.Name != decision.ProviderNone {
		t.Errorf("Name = %q, want %q", got.Name, decision.ProviderNone)
	}
	if got.Model != "" {
		t.Errorf("Model = %q, want empty", got.Model)
	}
}

func TestDescribeDecisionProviderReadsTheConfigFile(t *testing.T) {
	t.Setenv("PAD_DECISION_PROVIDER", "")
	t.Setenv("PAD_TYPESAFE_API_KEY", "")
	t.Setenv("PAD_DECISION_MODEL", "")

	got := describeDecisionProvider(&config.Config{
		DecisionProvider: decision.ProviderTypesafe,
		TypesafeAPIKey:   secret.New("file-key"),
		DecisionModel:    "jev-1.0.0",
	})
	if got.Name != decision.ProviderTypesafe {
		t.Errorf("Name = %q, want %q", got.Name, decision.ProviderTypesafe)
	}
	if got.Model != "jev-1.0.0" {
		t.Errorf("Model = %q, want the config file's jev-1.0.0", got.Model)
	}
}

func TestDescribeDecisionProviderEnvOverridesTheFile(t *testing.T) {
	// The precedence from PLAN-3114: the environment overrides
	// the instance-admin setting, and the config file stands in for that
	// source until TASK-3121 adds it. Only the wiring decides the ORDER the
	// sources are passed in, so only a test here can catch it reversed.
	t.Setenv("PAD_DECISION_PROVIDER", decision.ProviderTypesafe)
	t.Setenv("PAD_TYPESAFE_API_KEY", "env-key")
	t.Setenv("PAD_DECISION_MODEL", "jev-9.9.9")

	got := describeDecisionProvider(&config.Config{
		DecisionProvider: decision.ProviderTypesafe,
		TypesafeAPIKey:   secret.New("file-key"),
		DecisionModel:    "jev-1.0.0",
	})
	if got.Model != "jev-9.9.9" {
		t.Errorf("Model = %q, want the environment's jev-9.9.9 to win over the file's jev-1.0.0", got.Model)
	}
}

func TestDescribeDecisionProviderEnvCanDisableTheFile(t *testing.T) {
	t.Setenv("PAD_DECISION_PROVIDER", decision.ProviderNone)
	t.Setenv("PAD_TYPESAFE_API_KEY", "")
	t.Setenv("PAD_DECISION_MODEL", "")

	got := describeDecisionProvider(&config.Config{
		DecisionProvider: decision.ProviderTypesafe,
		TypesafeAPIKey:   secret.New("file-key"),
	})
	if got.Name != decision.ProviderNone {
		t.Errorf("Name = %q, want %q: an explicit env 'none' must be able to disable what the file enabled", got.Name, decision.ProviderNone)
	}
}

func TestCollectedReportCarriesDecisionProviderAndNoKey(t *testing.T) {
	// The report is what `--format json` serialises, so this is the shape a
	// consumer sees. It also pins the absence of the API key, which is the
	// one thing that must never reach this output.
	t.Setenv("PAD_DECISION_PROVIDER", decision.ProviderTypesafe)
	t.Setenv("PAD_TYPESAFE_API_KEY", "sk-super-secret-value")
	t.Setenv("PAD_DECISION_MODEL", "")

	report := &serverInfoReport{Config: serverInfoConfig{
		DecisionProvider: describeDecisionProvider(&config.Config{}),
	}}

	blob, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	s := string(blob)

	if !strings.Contains(s, `"decision_provider":{"name":"typesafe","model":"`+decision.DefaultModel+`","sources":["file","env"]}`) {
		t.Errorf("report JSON does not carry decision_provider with the pinned default model: %s", s)
	}
	if strings.Contains(s, "sk-super-secret-value") || strings.Contains(s, "secret") {
		t.Errorf("report JSON leaked key material: %s", s)
	}

	// Unconfigured still emits the object with a "none" name rather than
	// omitting the field or emitting a bare string — a consumer must not
	// have to type-switch.
	t.Setenv("PAD_DECISION_PROVIDER", "")
	t.Setenv("PAD_TYPESAFE_API_KEY", "")
	blob, err = json.Marshal(&serverInfoReport{Config: serverInfoConfig{
		DecisionProvider: describeDecisionProvider(&config.Config{}),
	}})
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	if !strings.Contains(string(blob), `"decision_provider":{"name":"none","sources":["file","env"]}`) {
		t.Errorf("unconfigured report JSON = %s, want decision_provider {\"name\":\"none\",\"sources\":[\"file\",\"env\"]} with model omitted", blob)
	}
}

// The tests above call describeDecisionProvider directly, so
// they have no opinion about whether collectServerInfo calls it, or whether
// the human-readable output prints it. These go through both doors.
func TestServerInfoCarriesTheDecisionProviderThroughBothDoors(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PAD_DECISION_PROVIDER", decision.ProviderTypesafe)
	t.Setenv("PAD_TYPESAFE_API_KEY", "sk-super-secret-value")
	t.Setenv("PAD_DECISION_MODEL", "jev-9.9.9")

	cfg := config.DefaultConfig()
	cfg.Mode = config.ModeRemote
	// Nothing listens here; the connection probe fails fast and is recorded,
	// which this test does not care about.
	cfg.URL = "http://127.0.0.1:1"

	report, err := collectServerInfo(cfg)
	if err != nil {
		t.Fatalf("collectServerInfo: %v", err)
	}
	if got := report.Config.DecisionProvider; got.Name != decision.ProviderTypesafe || got.Model != "jev-9.9.9" {
		t.Errorf("collectServerInfo reported decision provider %+v, want typesafe / jev-9.9.9", got)
	}

	out := captureStdout(t, func() { printServerInfo(report) })
	if !regexp.MustCompile(`Decision provider:\s+typesafe \(jev-9\.9\.9\)`).MatchString(out) {
		t.Errorf("human-readable output has no decision provider line:\n%s", out)
	}
	if strings.Contains(out, "secret") {
		t.Errorf("human-readable output leaked key material:\n%s", out)
	}

	// The printer must print the REPORT, not re-resolve the environment: a
	// report carrying values the environment does not hold tells the two
	// apart.
	report.Config.DecisionProvider = serverInfoDecision{Name: "report-only-name", Model: "report-only-model"}
	out = captureStdout(t, func() { printServerInfo(report) })
	if !strings.Contains(out, "report-only-name (report-only-model)") {
		t.Errorf("printServerInfo did not print the report's decision provider:\n%s", out)
	}

	// Unconfigured: the line is still printed, and says none.
	t.Setenv("PAD_DECISION_PROVIDER", "")
	t.Setenv("PAD_TYPESAFE_API_KEY", "")
	t.Setenv("PAD_DECISION_MODEL", "")
	report, err = collectServerInfo(cfg)
	if err != nil {
		t.Fatalf("collectServerInfo: %v", err)
	}
	out = captureStdout(t, func() { printServerInfo(report) })
	if !regexp.MustCompile(`Decision provider:\s+none — config file \+ environment; the admin setting is not included\n`).MatchString(out) {
		t.Errorf("unconfigured output does not say the decision provider is none:\n%s", out)
	}
}

func TestServerInfoEffectiveDecisionProvider(t *testing.T) {
	for _, tc := range []struct {
		name          string
		authenticated bool
		status        int
		body          string
		known         bool
		enabled       bool
		calls         int
		text          string
	}{
		{"enabled", true, 200, `{"enabled":true,"provider":"typesafe","model":"jev-test","billable":true}`, true, true, 1, "typesafe (jev-test) — billable"},
		{"disabled", true, 200, `{"enabled":false,"provider":"none","model":"","billable":false}`, true, false, 1, "none"},
		{"older", true, 404, `{}`, false, false, 1, "unknown ("},
		{"unauthenticated", false, 200, `{}`, false, false, 0, "unknown ("},
		{"session_error", false, 401, `{}`, false, false, 0, "unknown ("},
		{"unreachable", false, 503, `{}`, false, false, 0, "unknown ("},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("PAD_TOKEN", "")
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/health":
					if tc.name == "unreachable" {
						w.WriteHeader(503)
					}
				case "/api/v1/auth/session":
					if tc.name == "session_error" {
						w.WriteHeader(401)
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"authenticated": tc.authenticated})
				case "/api/v1/server/decision-provider":
					calls++
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.body))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			client := cli.NewClientFromURL(srv.URL)
			client.SetHTTPClient(srv.Client())
			cfg := config.DefaultConfig()
			cfg.Mode, cfg.URL = config.ModeRemote, srv.URL
			report, err := collectServerInfoWithClient(cfg, client)
			if err != nil {
				t.Fatal(err)
			}
			b, err := json.Marshal(report)
			if err != nil {
				t.Fatal(err)
			}
			var body map[string]json.RawMessage
			if err := json.Unmarshal(b, &body); err != nil {
				t.Fatal(err)
			}
			var got struct {
				Known    bool
				Enabled  bool
				Provider string
				Model    string
				Billable bool
				Reason   string
			}
			if err := json.Unmarshal(body["server_decision_provider"], &got); err != nil {
				t.Fatalf("missing/invalid server_decision_provider: %v", err)
			}
			if got.Known != tc.known || got.Enabled != tc.enabled || got.Billable != tc.enabled {
				t.Errorf("provider = %+v", got)
			}
			if tc.enabled && (got.Provider != "typesafe" || got.Model != "jev-test") {
				t.Errorf("provider = %+v", got)
			}
			if !tc.known && got.Reason == "" {
				t.Error("unknown provider has no reason")
			}
			if calls != tc.calls {
				t.Errorf("endpoint calls = %d, want %d", calls, tc.calls)
			}
			out := captureStdout(t, func() { printServerInfo(report) })
			if !regexp.MustCompile(`Server decision provider:\s+` + regexp.QuoteMeta(tc.text)).MatchString(out) {
				t.Errorf("missing server provider line: %s", out)
			}
		})
	}
}
