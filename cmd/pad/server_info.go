package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/config"
	"github.com/PerpetualSoftware/pad/internal/decision"
)

type serverInfoReport struct {
	Config                 serverInfoConfig            `json:"config"`
	Connection             serverInfoConnection        `json:"connection"`
	Auth                   serverInfoAuth              `json:"auth"`
	Workspace              serverInfoWorkspace         `json:"workspace"`
	ServerDecisionProvider serverInfoEffectiveDecision `json:"server_decision_provider"`
	Local                  *serverInfoLocal            `json:"local,omitempty"`
}

type serverInfoEffectiveDecision struct {
	Known    bool   `json:"known"`
	Enabled  bool   `json:"enabled"`
	Provider string `json:"provider"`
	Model    string `json:"model,omitempty"`
	Billable bool   `json:"billable"`
	Reason   string `json:"reason,omitempty"`
}

type serverInfoConfig struct {
	Configured         bool   `json:"configured"`
	Mode               string `json:"mode,omitempty"`
	ConfigPath         string `json:"config_path"`
	DataDir            string `json:"data_dir"`
	BaseURL            string `json:"base_url"`
	Host               string `json:"host,omitempty"`
	Port               int    `json:"port,omitempty"`
	ManagesLocalServer bool   `json:"manages_local_server"`
	LoadedFromFile     bool   `json:"loaded_from_file"`
	LoadedFromEnv      bool   `json:"loaded_from_env"`
	LoadedFromFlags    bool   `json:"loaded_from_flags"`

	// DecisionProvider reports the resolved decision provider
	// (PLAN-3114 / TASK-3116).
	//
	// This remains the CLI host's config file + environment view. The
	// top-level ServerDecisionProvider reports the running server instead.
	DecisionProvider serverInfoDecision `json:"decision_provider"`
}

// serverInfoDecision is the resolved decision provider.
//
// It is always an OBJECT, with Name == "none" when nothing is configured,
// rather than alternating between an object and the bare string "none". A
// union-typed field would force every consumer to type-switch before reading
// a name, for no gain over a sentinel the name field can already carry.
type serverInfoDecision struct {
	Name  string `json:"name"`
	Model string `json:"model,omitempty"`

	// Sources names the sources this report resolved. It omits the
	// instance-admin setting, which lives in the server's database and can
	// override the config file there (TASK-3121); an admin sees the running
	// server's answer at console/admin/settings.
	Sources []string `json:"sources"`
}

type serverInfoConnection struct {
	Fingerprint   string `json:"fingerprint,omitempty"`
	IdentityError string `json:"identity_error,omitempty"`
	Reachable     bool   `json:"reachable"`
	Error         string `json:"error,omitempty"`
}

type serverInfoAuth struct {
	CredentialsPath        string `json:"credentials_path"`
	CredentialsPresent     bool   `json:"credentials_present"`
	CredentialsServerURL   string `json:"credentials_server_url,omitempty"`
	CredentialsMatchServer bool   `json:"credentials_match_server"`
	// EnvTokenOverride reports whether PAD_TOKEN is set (#879). When
	// true, the Authenticated/SessionValid/User fields below describe
	// the ENV token's identity, not the stored credential's — without
	// this flag a consumer reading credentials_present=false would
	// wrongly conclude the CLI is unauthenticated.
	EnvTokenOverride bool `json:"env_token_override,omitempty"`
	// Profile is the named profile the Credentials fields above describe,
	// absent for the default one (TASK-5255). Profiles are the names saved
	// for this server, absent unless one of them is a named profile.
	Profile       string         `json:"profile,omitempty"`
	Profiles      []string       `json:"profiles,omitempty"`
	Authenticated bool           `json:"authenticated"`
	SessionValid  bool           `json:"session_valid"`
	SetupRequired bool           `json:"setup_required"`
	SetupMethod   string         `json:"setup_method,omitempty"`
	User          *cli.LoginUser `json:"user,omitempty"`
}

type serverInfoWorkspace struct {
	Current string `json:"current,omitempty"`
}

type serverInfoLocal struct {
	BindAddr      string `json:"bind_addr"`
	ServerRunning bool   `json:"server_running"`
	PID           *int   `json:"pid,omitempty"`
	PIDFile       string `json:"pid_file"`
	LogFile       string `json:"log_file"`
	DBPath        string `json:"db_path"`
	DBExists      bool   `json:"db_exists"`
	DBSizeBytes   int64  `json:"db_size_bytes"`
}

func infoCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "info",
		Short:   "Show local Pad client, connection, and server status",
		Example: `  pad server info`,
		Long: `Show a client-oriented snapshot of this Pad installation and connection state.

This command reports local configuration, reachability, auth/session state,
the server decision provider, and local runtime details when applicable. It does
not auto-start the server.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			report, err := collectServerInfo(getConfig())
			if err != nil {
				return err
			}

			if formatFlag == "json" {
				outputJSON(report)
				return nil
			}

			printServerInfo(report)
			return nil
		},
	}
}

// decisionFileConfig is the config-file source of the decision provider's
// settings, handed to the server at boot (SetDecisionBase).
func decisionFileConfig(cfg *config.Config) decision.Config {
	return decision.Config{
		Provider: cfg.DecisionProvider,
		APIKey:   cfg.TypesafeAPIKey,
		Model:    cfg.DecisionModel,
	}
}

// resolveDecisionConfig resolves the two sources THIS HOST can see: config
// file first, environment last, because the environment overrides the
// instance-admin setting (PLAN-3114). The running server
// resolves a third source between them — the instance-admin setting, stored
// in its database (TASK-3121) — which this command does not read; the report
// says so rather than presenting a two-source answer as the server's.
func resolveDecisionConfig(cfg *config.Config) decision.Config {
	return decision.Resolve(decisionFileConfig(cfg), decision.EnvConfig())
}

// describeDecisionProvider resolves the decision provider for the report. It
// goes through decision.Describe, which never returns the API key.
func describeDecisionProvider(cfg *config.Config) serverInfoDecision {
	name, model := decision.Describe(resolveDecisionConfig(cfg))
	return serverInfoDecision{Name: name, Model: model, Sources: []string{decision.SourceFile, decision.SourceEnv}}
}

func collectServerInfo(cfg *config.Config) (*serverInfoReport, error) {
	return collectServerInfoWithClient(cfg, cli.NewClientFromURL(cfg.BaseURL()))
}

func collectServerInfoWithClient(cfg *config.Config, client *cli.Client) (*serverInfoReport, error) {
	report := &serverInfoReport{
		ServerDecisionProvider: serverInfoEffectiveDecision{Reason: "server unreachable"},
		Config: serverInfoConfig{
			Configured:         cfg.IsConfigured(),
			Mode:               cfg.Mode,
			ConfigPath:         cfg.ConfigPath,
			DataDir:            cfg.DataDir,
			BaseURL:            cfg.BaseURL(),
			Host:               cfg.Host,
			Port:               cfg.Port,
			ManagesLocalServer: cfg.ManagesLocalServer(),
			LoadedFromFile:     cfg.LoadedFromFile,
			LoadedFromEnv:      cfg.LoadedFromEnv,
			LoadedFromFlags:    cfg.LoadedFromFlags,
			DecisionProvider:   describeDecisionProvider(cfg),
		},
	}

	if ws, err := cli.DetectWorkspace(workspaceFlag); err == nil {
		report.Workspace.Current = ws
	}

	credsPath, err := cli.CredentialsPath()
	if err != nil {
		return nil, err
	}
	report.Auth.CredentialsPath = credsPath

	// Per-server lookup (TASK-1228). credentials.json may contain entries
	// for other servers; we only consider the one matching cfg.BaseURL().
	// CredentialsMatchServer is structurally true-when-present here —
	// kept in the report for backward compat with consumers/tests
	// asserting on the field.
	store, err := cli.LoadStore()
	if err != nil {
		return nil, fmt.Errorf("load credentials: %w", err)
	}
	creds := store.Get(cfg.BaseURL())
	if creds != nil {
		report.Auth.CredentialsPresent = true
		report.Auth.CredentialsServerURL = creds.ServerURL
		report.Auth.CredentialsMatchServer = true
	}

	report.Auth.Profile = namedProfile()
	if names := store.ProfileNames(cfg.BaseURL()); len(names) > 0 && names[len(names)-1] != cli.DefaultProfile {
		report.Auth.Profiles = names // the default sorts first, so the last one is named
	}

	report.Auth.EnvTokenOverride = cli.EnvTokenFor(cfg.BaseURL()) != ""

	client.SetAuthToken("")

	const identityUnverified = "Server identity could not be verified"
	if err := client.Health(); err != nil {
		report.Connection.Error = err.Error()
		report.Connection.IdentityError = identityUnverified
	} else {
		report.Connection.Reachable = true
		if fingerprint, err := client.ServerIdentity(); err == nil {
			report.Connection.Fingerprint = fingerprint
		} else {
			report.Connection.IdentityError = identityUnverified
		}
		// Probe with the token every other command would use: the
		// PAD_TOKEN override when set (#879), else the stored
		// credential for this server.
		if report.Auth.EnvTokenOverride {
			client.SetAuthToken(cli.EnvTokenFor(cfg.BaseURL()))
		} else if creds != nil && creds.Token != "" && report.Auth.CredentialsMatchServer {
			client.SetAuthToken(creds.Token)
		}
		report.ServerDecisionProvider.Reason = "session check failed"
		session, err := client.CheckSession()
		if err != nil {
			report.Connection.Error = err.Error()
		} else {
			report.ServerDecisionProvider.Reason = "not authenticated"
			report.Auth.SetupRequired = session.SetupRequired
			report.Auth.SetupMethod = session.SetupMethod
			report.Auth.Authenticated = session.Authenticated
			report.Auth.SessionValid = session.Authenticated
			if session.Authenticated {
				user := session.User
				report.Auth.User = &user
				provider, err := client.GetDecisionProvider()
				if err != nil {
					report.ServerDecisionProvider.Reason = "provider endpoint unavailable"
				} else {
					report.ServerDecisionProvider = serverInfoEffectiveDecision{
						Known: true, Enabled: provider.Enabled, Provider: provider.Provider,
						Model: provider.Model, Billable: provider.Billable,
					}
				}
			}
		}
	}

	if includeLocalRuntime(cfg) {
		report.Local = collectLocalInfo(cfg)
	}

	return report, nil
}

func includeLocalRuntime(cfg *config.Config) bool {
	if cfg.Mode == config.ModeLocal {
		return true
	}
	return !cfg.IsConfigured() && cfg.URL == ""
}

func collectLocalInfo(cfg *config.Config) *serverInfoLocal {
	info := &serverInfoLocal{
		BindAddr:      cfg.Addr(),
		ServerRunning: cli.IsServerRunning(cfg),
		PIDFile:       cfg.PIDFile(),
		LogFile:       cfg.LogFile(),
		DBPath:        cfg.DBPath,
	}

	if pid, ok := readPID(cfg.PIDFile()); ok {
		info.PID = &pid
	}

	if stat, err := os.Stat(cfg.DBPath); err == nil {
		info.DBExists = true
		info.DBSizeBytes = stat.Size()
	}

	return info
}

func readPID(path string) (int, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, true
}

func printServerInfo(report *serverInfoReport) {
	mode := report.Config.Mode
	if mode == "" {
		mode = "not configured"
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)

	fmt.Println("Client")
	fmt.Fprintf(w, "Configured:\t%s\n", yesNo(report.Config.Configured))
	fmt.Fprintf(w, "Mode:\t%s\n", mode)
	fmt.Fprintf(w, "Server URL:\t%s\n", report.Config.BaseURL)
	fmt.Fprintf(w, "Auto-manage local server:\t%s\n", yesNo(report.Config.ManagesLocalServer))
	fmt.Fprintf(w, "Config path:\t%s\n", report.Config.ConfigPath)
	fmt.Fprintf(w, "Data dir:\t%s\n", report.Config.DataDir)
	if report.Config.Host != "" {
		fmt.Fprintf(w, "Host:\t%s\n", report.Config.Host)
	}
	if report.Config.Port != 0 {
		fmt.Fprintf(w, "Port:\t%d\n", report.Config.Port)
	}
	fmt.Fprintf(w, "Config source:\t%s\n", configSource(report.Config))
	if d := report.Config.DecisionProvider; d.Model != "" {
		fmt.Fprintf(w, "Decision provider:\t%s (%s) — config file + environment; the admin setting is not included\n", d.Name, d.Model)
	} else {
		fmt.Fprintf(w, "Decision provider:\t%s — config file + environment; the admin setting is not included\n", d.Name)
	}

	fmt.Println()
	fmt.Println("Connection")
	fmt.Fprintf(w, "Reachable:\t%s\n", yesNo(report.Connection.Reachable))
	d := report.ServerDecisionProvider
	provider := "none"
	if !d.Known {
		provider = "unknown (" + d.Reason + ")"
	} else if d.Enabled {
		provider = d.Provider
		if d.Model != "" {
			provider += " (" + d.Model + ")"
		}
		if d.Billable {
			provider += " — billable"
		}
	}
	fmt.Fprintf(w, "Server decision provider:\t%s\n", provider)
	if report.Connection.Fingerprint != "" {
		fmt.Fprintf(w, "Server fingerprint:\t%s\n", report.Connection.Fingerprint)
	} else {
		fmt.Fprintf(w, "Server identity:\t%s\n", report.Connection.IdentityError)
	}
	if report.Connection.Error != "" {
		fmt.Fprintf(w, "Last error:\t%s\n", report.Connection.Error)
	}

	fmt.Println()
	fmt.Println("Auth")
	fmt.Fprintf(w, "Credentials file:\t%s\n", report.Auth.CredentialsPath)
	if report.Auth.Profile != "" {
		fmt.Fprintf(w, "Profile:\t%s\n", report.Auth.Profile)
	}
	if len(report.Auth.Profiles) > 0 {
		fmt.Fprintf(w, "Saved profiles:\t%s\n", strings.Join(report.Auth.Profiles, ", "))
	}
	fmt.Fprintf(w, "Credentials present:\t%s\n", yesNo(report.Auth.CredentialsPresent))
	if report.Auth.CredentialsPresent {
		fmt.Fprintf(w, "Credentials server:\t%s\n", report.Auth.CredentialsServerURL)
		fmt.Fprintf(w, "Credentials match current server:\t%s\n", yesNo(report.Auth.CredentialsMatchServer))
	}
	if report.Auth.EnvTokenOverride {
		fmt.Fprintf(w, "Auth source:\tPAD_TOKEN environment override\n")
	}
	fmt.Fprintf(w, "Session valid:\t%s\n", yesNo(report.Auth.SessionValid))
	fmt.Fprintf(w, "Authenticated:\t%s\n", yesNo(report.Auth.Authenticated))
	fmt.Fprintf(w, "Setup required:\t%s\n", yesNo(report.Auth.SetupRequired))
	if report.Auth.SetupMethod != "" {
		fmt.Fprintf(w, "Setup method:\t%s\n", report.Auth.SetupMethod)
	}
	if report.Auth.User != nil {
		fmt.Fprintf(w, "User:\t%s <%s>\n", report.Auth.User.Name, report.Auth.User.Email)
	}

	fmt.Println()
	fmt.Println("Workspace")
	currentWorkspace := report.Workspace.Current
	if currentWorkspace == "" {
		currentWorkspace = "(none linked)"
	}
	fmt.Fprintf(w, "Current workspace:\t%s\n", currentWorkspace)

	if report.Local != nil {
		fmt.Println()
		fmt.Println("Local Runtime")
		fmt.Fprintf(w, "Bind address:\t%s\n", report.Local.BindAddr)
		fmt.Fprintf(w, "Server running:\t%s\n", yesNo(report.Local.ServerRunning))
		if report.Local.PID != nil {
			fmt.Fprintf(w, "PID:\t%d\n", *report.Local.PID)
		}
		fmt.Fprintf(w, "PID file:\t%s\n", report.Local.PIDFile)
		fmt.Fprintf(w, "Log file:\t%s\n", report.Local.LogFile)
		fmt.Fprintf(w, "Database path:\t%s\n", report.Local.DBPath)
		fmt.Fprintf(w, "Database exists:\t%s\n", yesNo(report.Local.DBExists))
		if report.Local.DBExists {
			fmt.Fprintf(w, "Database size:\t%s\n", humanizeBytes(report.Local.DBSizeBytes))
		}
	}

	w.Flush()
}

func configSource(cfg serverInfoConfig) string {
	var sources []string
	if cfg.LoadedFromFile {
		sources = append(sources, "file")
	}
	if cfg.LoadedFromEnv {
		sources = append(sources, "env")
	}
	if cfg.LoadedFromFlags {
		sources = append(sources, "flags")
	}
	if len(sources) == 0 {
		return "defaults"
	}
	return strings.Join(sources, ", ")
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

func humanizeBytes(size int64) string {
	if size < 1024 {
		return fmt.Sprintf("%d B", size)
	}
	units := []string{"KB", "MB", "GB", "TB"}
	value := float64(size)
	for _, unit := range units {
		value /= 1024
		if value < 1024 {
			return fmt.Sprintf("%.1f %s", value, unit)
		}
	}
	return fmt.Sprintf("%.1f PB", value/1024)
}
