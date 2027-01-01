package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/cmdhelp"
	"github.com/PerpetualSoftware/pad/internal/config"
)

var (
	version       = "dev"
	commit        = ""
	buildTime     = ""
	workspaceFlag string
	formatFlag    string
	urlFlag       string
	noHintsFlag   bool
)

// truthyEnv reports whether an environment-variable value means "on".
func truthyEnv(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func fullVersion() string {
	if commit == "" {
		return version
	}
	short := commit
	if len(short) > 7 {
		short = short[:7]
	}
	if buildTime != "" {
		return version + " (" + short + " " + buildTime + ")"
	}
	return version + " (" + short + ")"
}

func main() {
	// Spec §8 fallback form: --cmdhelp-capabilities. Handled before
	// cobra parsing so the discovery bit is truly side-effect-free
	// (no flag-parse errors, no config load, no server reach-out, no
	// auth challenge) per spec requirements.
	if handleCmdhelpCapabilitiesFallback(os.Args[1:], os.Stdout) {
		return
	}

	if code := runRoot(os.Args[1:], os.Stdout, os.Stderr); code != 0 {
		os.Exit(code)
	}
}

// writeRootStructuredError adds the machine-readable marker line for the
// refusals ANY command can receive, which no per-command writer can own
// (BUG-3147). That is the server's 429, and its 413 (BUG-2829): cobra has
// already printed "Error: <message>" for a person, and the stdio MCP transport
// lifts this line instead of guessing a code from that prose.
func writeRootStructuredError(w io.Writer, err error) {
	defer writeOpKeyHint(w, err)
	var commitmentErr *cli.APIError
	if errors.As(err, &commitmentErr) {
		structured := false
		switch commitmentErr.Code {
		case "start_owner_only", "start_playbook_taken", "ambiguous_reminder", "schedule_exists", "reminder_not_fired", "reminder_managed":
			structured = true
		case "invalid_body":
			structured = cli.IsCommitmentRoute(commitmentErr.RequestPath)
		case "reopen_unavailable", "reopen_not_supported", "reopen_conflict", "reopen_dependency", "reopen_deadline_passed", "not_fired", "stale", "schedule_error", "schedule_busy", "hard_deadline", "deadline_owner_required", "commitment_changed",
			"schedule_linked", "deadline_approval_required", "link_violation_ack", "link_budget", "link_edit_required", "schedule_link_not_found",
			"link_cycle", "link_self", "link_duplicate_incoming", "link_limit", "link_invalid", "gate_duplicate", "commitment_preview_required",
			"item_still_open", "not_ended", "item_closed", "attachment_expired":
			structured = true
		case "validation_error":
			var detail struct {
				Field string `json:"field"`
				Code  string `json:"code"`
			}
			if json.Unmarshal(commitmentErr.Details, &detail) == nil && detail.Code != "" {
				switch detail.Field {
				case "resolution_id", "reason", "revision", "role", "to", "cancel_policy", "offset", "parent_role", "child_role", "child", "blocker", "state", "occurrence_at", "until", "actual_done_at", "comment", "end_schedule", "scope":
					structured = true
				}
			}
		}
		if structured {
			if data, encodeErr := json.Marshal(map[string]any{"error": commitmentErr}); encodeErr == nil {
				fmt.Fprintln(w, cli.StructuredErrorMarker+string(data))
			}
			return
		}
	}
	// A single-id attachment show, delete or restore refused as not_found or
	// plan_limit_exceeded: the remote MCP transport reports both codes (with
	// the plan limit's details), and without a marker stdio says server_error.
	if apiErr, ok := attachmentRefusal(err); ok {
		if data, encodeErr := json.Marshal(map[string]any{"error": apiErr}); encodeErr == nil {
			fmt.Fprintln(w, cli.StructuredErrorMarker+string(data))
		}
		return
	}
	if apiErr, ok := cli.IsRateLimited(err); ok {
		cli.WriteRateLimitedError(w, apiErr)
		return
	}
	if apiErr, ok := cli.IsTooLarge(err); ok {
		cli.WriteTooLargeError(w, apiErr)
		return
	}
	// BUG-3252: comment-delete against a server that predates comment
	// tombstones. A root writer keeps any later door that deletes a comment
	// from saying server_error.
	if apiErr, ok := cli.IsCommentHasReplies(err); ok {
		cli.WriteCommentHasRepliesError(w, apiErr)
		return
	}
	// BUG-3252: an edit, reply or reaction addressed to a tombstone.
	if apiErr, ok := cli.IsCommentDeleted(err); ok {
		cli.WriteCommentDeletedError(w, apiErr)
		return
	}
	// BUG-3496: a claim on an item another holder leases.
	if apiErr, ok := cli.IsLeaseHeld(err); ok {
		cli.WriteLeaseHeldError(w, apiErr)
		return
	}
	// TASK-4853: role park refusals (item_parked, park_conflict, park_anchor_not_in_queue).
	if apiErr, ok := cli.IsRoleParkError(err); ok {
		cli.WriteRoleParkError(w, apiErr)
		return
	}
	// PLAN-3578: a patch whose anchor no longer matches, or an open item.
	if apiErr, ok := cli.IsPatchRefusal(err); ok {
		cli.WritePatchRefusalError(w, apiErr)
		return
	}
	// BUG-3864: a 403 refusing the caller, with the server's details.reason.
	if apiErr, ok := cli.IsPermissionDenied(err); ok {
		cli.WritePermissionDeniedError(w, apiErr)
	}
}

// writeOpKeyHint prints the idempotency key a failed write sent (BUG-3999), so
// a retry after an unclear outcome can reuse it. The key protects a retry only
// while the server remembers it (24 hours), and a server without the
// idempotency_keys capability ignores it, so the hint says to check first. It
// prints on any failure of a write that carried a key: the wording is
// conditional, and one rule beats a status-code table. stderr only, so --format
// json stdout stays parseable.
func writeOpKeyHint(w io.Writer, err error) {
	var oe *cli.OpKeyError
	if errors.As(err, &oe) {
		fmt.Fprintf(w, "pad: this write's idempotency key was %s; check first whether the write landed. If it did not, re-run the same command with --op-key %s within 24 hours of the first attempt; after that, or on an older server without idempotency keys, a re-run can apply the write twice\n", oe.Key, oe.Key)
	}
}

// handleCmdhelpCapabilitiesFallback handles the cmdhelp v0.1 §8 fallback
// form, `pad --cmdhelp-capabilities`. When the flag is the first argument it
// writes the capability bit to w and returns true so callers can
// short-circuit; anything after it is ignored. Returns false (no output)
// otherwise.
//
// Only the first position counts: anywhere later the literal is a value (a
// positional after `--`, a flag value, a command's argument), and treating
// it as the probe would skip the command and report success (BUG-3651).
//
// Extracted from main() so the side-effect-free guarantee can be
// asserted in tests without spawning a subprocess.
func handleCmdhelpCapabilitiesFallback(args []string, w io.Writer) bool {
	if len(args) == 0 || args[0] != "--cmdhelp-capabilities" {
		return false
	}
	fmt.Fprintln(w, cmdhelp.CapabilityLine(padCmdhelpFormats))
	return true
}

// newRootCmd constructs the pad CLI's root cobra command tree.
//
// Extracted from main() so tests can use the real tree (golden
// snapshots, schema validation, example-vs-flag-tree drift detection)
// without running it. Build it, inspect it, never call Execute() in
// tests.
//
// Each call returns a fresh tree. The persistent flags bind to the
// package-level vars (workspaceFlag, formatFlag, urlFlag) — fine for
// tests as long as they don't run concurrently with the real CLI flow.
func newRootCmd() *cobra.Command {
	installViewerZone()
	rootCmd := &cobra.Command{
		Use:     "pad",
		Short:   "Pad — project management for developers and AI agents",
		Version: fullVersion(),
		// Runtime errors (item not found, network failures) print a clean
		// one-line message; the full usage block is noise there. Flag-parse
		// errors DO want usage, so the FlagErrorFunc below reprints it for
		// that path only.
		SilenceUsage: true,
		// Validate the persistent --format value up front so a bogus value
		// fails loudly instead of silently rendering a table. Runs for every
		// subcommand except the best-effort session activity hook (cobra
		// invokes the nearest PersistentPreRunE). The help command binds its
		// own local --format, which shadows this persistent flag, so `pad help … --format md`
		// leaves formatFlag at its "table" default and still passes.
		// An unusable profile name is refused here too: a command must not run
		// without the identity it was asked to use. A command that skips this
		// hook has no credentials under such a name (cli.ActiveProfile).
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			switch formatFlag {
			case "table", "json", "markdown":
			default:
				return fmt.Errorf("invalid --format %q: must be one of table, json, markdown", formatFlag)
			}
			_, err := cli.ActiveProfile()
			return err
		},
	}

	// SilenceUsage (above) suppresses usage for flag-parse errors too, but
	// those genuinely benefit from it. Reprint usage on the flag-error path
	// only — a typo'd flag stays helpful while runtime errors stay terse.
	// We print only the usage block here and let cobra print the "Error: …"
	// line (SilenceErrors stays off), so the message isn't duplicated.
	rootCmd.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		cmd.PrintErrln(cmd.UsageString())
		var notExist *pflag.NotExistError
		if errors.As(err, &notExist) {
			if h := flagHint(cmd, notExist.GetSpecifiedName()); h != "" {
				return &recoveryHintError{err: err, hint: h}
			}
		}
		return err
	})

	rootCmd.PersistentFlags().StringVar(&workspaceFlag, "workspace", "", "workspace slug override")
	rootCmd.PersistentFlags().StringVar(&formatFlag, "format", "table", "output format: table, json, markdown")
	rootCmd.PersistentFlags().StringVar(&urlFlag, "url", "", "server URL override (e.g., https://app.getpad.dev)")
	cli.ClearProfileFlag()
	rootCmd.PersistentFlags().Var(profileFlagValue{}, "profile", "saved login to use, set up with 'pad auth login --profile <name>' (overrides PAD_TOKEN and PAD_PROFILE)")
	rootCmd.PersistentFlags().BoolVar(&noHintsFlag, "no-hints", false, "do not print recovery or next-step hints")

	rootCmd.AddCommand(
		padInitCmd(),
		authCmd(),
		serverCmd(),
		workspaceCmd(),
		projectCmd(),
		itemCmd(),
		remindCmd(),
		collectionCmd(),
		libraryGroupCmd(),
		agentCmd(),
		githubCmd(),
		roleCmd(),
		chatCmd(),
		needsCmd(),
		tagCmd(),
		webhooksCmd(),
		tokenCmd(),
		attachmentCmd(),
		dbCmd(),
		completionCmd(),
		mcpCmd(),
		bootstrapCmd(),
		playbookCmd(),
		watchCmdGroup(),
		pushCmd(),
		sessionCmd(),
		// Hidden; the server's materializer worker process (TASK-2198).
		materializeWorkerCmd(),
	)

	rootCmd.SetHelpCommand(helpCmd())

	rootCmd.RegisterFlagCompletionFunc("workspace", func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		cfg, err := config.Load()
		if err != nil || !cfg.IsConfigured() {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		client := cli.NewClientFromURL(cfg.BaseURL())
		workspaces, err := client.ListWorkspaces()
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		var slugs []string
		for _, ws := range workspaces {
			slugs = append(slugs, ws.Slug)
		}
		return slugs, cobra.ShellCompDirectiveNoFileComp
	})

	// Point each JSON-printing command at its declared shape so
	// `pad help <cmd> --format json` shows stdout.json_schema_ref.
	annotateJSONShapes(rootCmd)

	return rootCmd
}

// --- helpers ---

// profileFlagValue is --profile. It hands the name straight to the cli package
// as it is parsed, so the choice also holds where no PreRun hook runs: shell
// completion and `pad session activity`.
type profileFlagValue struct{}

func (profileFlagValue) String() string {
	name, _ := cli.ProfileFlag()
	return name
}

func (profileFlagValue) Set(name string) error {
	cli.SetProfileFlag(name)
	return nil
}

func (profileFlagValue) Type() string { return "string" }

// profileSuffix names the active profile at the end of a success line, or is
// "" for the default one.
func profileSuffix() string {
	if name := namedProfile(); name != "" {
		return fmt.Sprintf(" (profile %q)", name)
	}
	return ""
}

// namedProfile is the active profile, or "" when it is the default one.
func namedProfile() string {
	name, err := cli.ActiveProfile()
	if err != nil || name == cli.DefaultProfile {
		return ""
	}
	return name
}

// getConfig is loadConfig for commands: a config.toml that fails to load
// ends the process with the error.
func getConfig() *config.Config {
	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading config: %v\n", err)
		os.Exit(1)
	}
	return cfg
}

// loadConfig loads the config and applies --url, returning a load error
// instead of exiting, for callers that must not end the process, such as
// the display-zone resolver (TASK-4142).
func loadConfig() (*config.Config, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	// --url flag takes highest precedence. An explicit --url is an
	// unambiguous "talk to this server" signal from the user, so it
	// promotes Mode to remote even if the existing config.toml has
	// mode=local — without that promotion the .pad.toml URL pin
	// (padTomlURLFor) would treat the directory as local and skip
	// writing the URL. See BUG-1535.
	if urlFlag != "" {
		cfg.URL = urlFlag
		cfg.LoadedFromFlags = true
		if cfg.Mode == "" || cfg.Mode == config.ModeLocal {
			cfg.Mode = config.ModeRemote
		}
		// The flag chooses url and mode together: a save writes both, even
		// where one matches what the environment supplied.
		cfg.MarkExplicit("url", "mode")
	}
	return cfg, nil
}

// applyPadTomlOverride layers the per-directory .pad.toml `url` field on top
// of cfg when present and Mode is not already explicitly set by --url. The
// override exists so that a user in a directory linked to a non-local
// workspace (remote/cloud) talks to the correct server without needing
// --url on every command — see BUG-1535.
//
// IMPORTANT: this MUST NOT be applied to server/admin commands that
// configure or operate the local Pad server process — `pad server start`,
// `pad server stop`, `pad auth setup`, `pad auth configure`. For those
// commands the .pad.toml URL is a CLIENT-direction signal that would
// either contaminate the server's PublicLinkBaseURL or cause `pad auth
// setup` to refuse to run locally. Call this from client-API entry
// points (getConfiguredConfig, the pad init client phase) instead.
func applyPadTomlOverride(cfg *config.Config) {
	// Cleared first, so a call that applies no override never inherits an
	// earlier call's (BUG-3646).
	cli.NotePadTomlURLOverride("", "")
	if cfg == nil {
		return
	}
	// An explicit --url flag (LoadedFromFlags) already represents the
	// user's intent; don't second-guess it with a directory pin.
	if cfg.LoadedFromFlags {
		return
	}
	// The url comes from the file that names the workspace, so the two never
	// disagree (BUG-5584). With no workspace linked, the nearest file's url
	// applies.
	pt, _ := cli.FindWorkspaceLink()
	if pt == nil {
		pt, _ = cli.LoadPadToml()
	}
	if pt == nil || pt.URL == "" {
		return
	}
	// PAD_TOKEN stays bound to the server chosen before this override
	// (BUG-3646): a committed .pad.toml must not pick where it is sent.
	chosen := cfg.BaseURL()
	cfg.URL = pt.URL
	cli.NotePadTomlURLOverride(chosen, cfg.BaseURL())
	if cfg.Mode == "" || cfg.Mode == config.ModeLocal {
		cfg.Mode = config.ModeRemote
	}
	// Treat this as configured for IsConfigured() so client-API entry
	// points don't nag with a "not configured" prompt when the directory
	// is clearly linked to a specific server.
	cfg.LoadedFromFile = true
}

func getClient() (*cli.Client, *config.Config) {
	cfg := getConfiguredConfig()
	if err := cli.EnsureServer(cfg); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	return cli.NewClientFromURL(cfg.BaseURL()), cfg
}

func getWorkspace() string {
	ws, err := cli.DetectWorkspace(workspaceFlag)
	if err != nil {
		writeWorkspaceDetectError(os.Stderr, err)
		os.Exit(1)
	}
	return ws
}

func outputJSON(v interface{}) {
	cli.PrintJSON(v)
}

// --- serve ---

func completionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "completion [bash|zsh|fish|powershell]",
		Short: "Generate shell completion scripts",
		Long: `Generate shell completion scripts for your shell.

Usage:
  source <(pad completion bash)
  pad completion zsh > "${fpath[1]}/_pad"
  pad completion fish | source`,
		Example: `  pad completion bash
  pad completion zsh
  pad completion fish
  pad completion powershell`,
		DisableFlagsInUseLine: true,
		ValidArgs:             []string{"bash", "zsh", "fish", "powershell"},
		Args:                  cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			switch args[0] {
			case "bash":
				return cmd.Root().GenBashCompletionV2(os.Stdout, true)
			case "zsh":
				return cmd.Root().GenZshCompletion(os.Stdout)
			case "fish":
				return cmd.Root().GenFishCompletion(os.Stdout, true)
			case "powershell":
				return cmd.Root().GenPowerShellCompletionWithDesc(os.Stdout)
			default:
				return fmt.Errorf("unsupported shell: %s", args[0])
			}
		},
	}
}

// =============================================================================
// v2 Commands: create, list, show, update, delete, search, status, next, collections
// =============================================================================
