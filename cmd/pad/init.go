package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/fatih/color"
	"github.com/spf13/cobra"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/collections"
	"github.com/PerpetualSoftware/pad/internal/config"
	"github.com/PerpetualSoftware/pad/internal/models"
)

func padInitCmd() *cobra.Command {
	var templateFlag string
	var cliPromptFlag bool
	// Headless bootstrap flags (BUG-988). All three must be supplied
	// together when any one is present. They drive the bootstrap step only;
	// the rest of init (workspace creation, skill install) still runs.
	var emailFlag, nameFlag, passwordFlag string

	cmd := &cobra.Command{
		Use:   "init [name]",
		Short: "Set up Pad — configure, authenticate, and create a workspace",
		Long: `Initialize Pad for this project. This smart command detects what's needed and
walks you through each step:

  1. Configure connection (local server, remote, or Docker)
  2. Start local server if needed
  3. Create the first admin account (fresh installs)
  4. Log in if not authenticated
  5. Create or link a workspace for the current directory
  6. Install/update the /pad skill for detected AI tools

Safe to re-run anytime — it skips steps that are already done and shows
your current status.`,
		Example: `  pad init                    # Auto-detect everything, use directory name
  pad init myproject          # Specify workspace name
  pad init --template scrum   # Use scrum template for new workspace`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) (retErr error) {
			// Install the SIGINT/SIGTERM handler first so the user can
			// abort cleanly at any interactive prompt. Defers run in LIFO
			// order: the cancellation check fires before the cleanup
			// removes the signal listener, so a sentinel error propagated
			// from a prompt is converted into the canonical exit before
			// returning to cobra.
			cleanup := installInitCancelHandler()
			defer cleanup()
			defer func() {
				if isCancellation(retErr) {
					cancelInit()
				}
			}()

			// Validate template name up front before any state changes
			if templateFlag != "" {
				tmpl := collections.GetTemplate(templateFlag)
				if tmpl == nil {
					fmt.Fprintf(os.Stderr, "Unknown template: %s\n\n", templateFlag)
					fmt.Fprintln(os.Stderr, "Available templates:")
					fmt.Fprintln(os.Stderr)
					printGroupedTemplates(os.Stderr)
					return fmt.Errorf("unknown template %q", templateFlag)
				}
			}

			green := color.New(color.FgGreen)
			bold := color.New(color.Bold)

			// Track whether we performed any actions (vs everything already set up)
			actioned := false

			// ── Step 1: Configuration ──────────────────────────────────
			cfg := getConfig()
			// Honour the directory's .pad.toml URL pin (if any) so a
			// re-run of `pad init` inside a remote-linked directory
			// talks to the right server even when the global config
			// points elsewhere. Server/admin commands skip this — see
			// applyPadTomlOverride's contract.
			applyPadTomlOverride(cfg)
			if !cfg.IsConfigured() {
				if !canPromptForConfig() {
					return fmt.Errorf("Pad is not configured. Run 'pad auth configure' first, or run 'pad init' in an interactive terminal without --format json")
				}
				fmt.Println("Welcome to Pad! Let's get you set up.")
				fmt.Println()
				fmt.Println(bold.Sprint("Step 1: Configure connection"))
				fmt.Println()
				if err := runConfigureFlow(cfg, configureValues{}); err != nil {
					return fmt.Errorf("configure: %w", err)
				}
				// Reload config after saving
				cfg = getConfig()
				green.Print("✓ ")
				fmt.Printf("Configured: %s mode", cfg.Mode)
				if cfg.Mode == config.ModeLocal {
					fmt.Printf(" (%s)", cfg.Addr())
				} else {
					fmt.Printf(" (%s)", cfg.BaseURL())
				}
				fmt.Println()
				fmt.Println()
				actioned = true
			} else if urlFlag != "" && !cfg.LoadedFromFile {
				// Cold-start shortcut: `pad init --url <server>` on a fresh
				// machine. The flag override made IsConfigured() true, but
				// nothing is persisted yet — so without saving, every
				// subsequent command would also need --url. Persist now so
				// this is a true one-shot configure.
				if err := cfg.Save(); err != nil {
					return fmt.Errorf("save config: %w", err)
				}
				green.Print("✓ ")
				fmt.Printf("Configured: %s mode (%s)\n", cfg.Mode, cfg.BaseURL())
				fmt.Println()
				actioned = true
			}

			// ── Step 2: Ensure server is running ──────────────────────
			if err := cli.EnsureServer(cfg); err != nil {
				return fmt.Errorf("start server: %w", err)
			}

			client := cli.NewClientFromURL(cfg.BaseURL())

			// ── Step 3: First-time setup (bootstrap) ──────────────────
			session, err := client.CheckSession()
			if err != nil {
				return fmt.Errorf("failed to connect to server at %s: %w", cfg.BaseURL(), err)
			}

			if session.SetupRequired {
				// Headless path: all three flags must be present when any one
				// is supplied (BUG-988). Checked BEFORE the local-only mode
				// guard so an agent running on a remote server host can bootstrap
				// it; the loopback gate is enforced server-side.
				// This branch runs the bootstrap step only; the rest of init
				// (workspace, skills) continues below.
				//
				// NOTE: --password appears in the process argument list and is
				// therefore visible in `ps` output. This is acceptable for the
				// headless-agent use case. Env-var bootstrap (PAD_ADMIN_*)
				// is the tracked follow-up (Option A, deferred).
				headless := emailFlag != "" || nameFlag != "" || passwordFlag != ""
				if headless {
					if emailFlag == "" {
						return fmt.Errorf("--email is required when using headless bootstrap (--name and --password were provided)")
					}
					if nameFlag == "" {
						return fmt.Errorf("--name is required when using headless bootstrap (--email and --password were provided)")
					}
					if passwordFlag == "" {
						return fmt.Errorf("--password is required when using headless bootstrap (--email and --name were provided)")
					}

					// doHeadlessBootstrap reads the on-disk first-run token,
					// calls BootstrapWithToken (X-Bootstrap-Token header set
					// when a token is present), saves credentials, and calls
					// client.SetAuthToken. BUG-988.
					//
					// pad init is a multi-step flow; the human-readable step
					// header is always printed. For machine-readable bootstrap
					// output use `pad auth setup --email … --format json`.
					if actioned {
						fmt.Println(bold.Sprint("Step 2: Create admin account"))
					} else {
						fmt.Println(bold.Sprint("Create admin account"))
					}
					fmt.Println()

					resp, err := doHeadlessBootstrap(cfg, client, emailFlag, nameFlag, passwordFlag)
					if err != nil {
						var apiErr *cli.APIError
						if errors.As(err, &apiErr) && apiErr.Code == "conflict" {
							return fmt.Errorf("setup failed: %s (Pad is already initialized — run '%s' to sign in)", apiErr.Message, cli.LoginCommand())
						}
						return fmt.Errorf("setup failed: %w", err)
					}
					green.Print("✓ ")
					fmt.Printf("Admin account created — logged in as %s (%s)\n", resp.User.Name, resp.User.Email)
					fmt.Println()
				} else if cfg.Mode != config.ModeLocal && cfg.Mode != "" {
					// Non-headless paths (browser / --cli-prompt) only work when
					// the operator is running locally — a remote browser flow
					// requires a browser on the remote server host, and
					// --cli-prompt requires a TTY there too. Use --email/--name/
					// --password to bootstrap a remote instance non-interactively.
					printSetupRequiredHint(cfg)
					if cfg.Mode == config.ModeCloud {
						return fmt.Errorf("Pad Cloud account required")
					}
					return fmt.Errorf("this Pad instance has not been initialized yet")
				} else if !canPromptForConfig() {
					printSetupRequiredHint(cfg)
					return fmt.Errorf(
						"this Pad instance has not been initialized yet.\n" +
							"Run with --email, --name, and --password for non-interactive bootstrap:\n" +
							"  pad init --email you@example.com --name \"Your Name\" --password <pass>\n" +
							"Or run 'pad auth setup' in an interactive terminal.")
				} else {
					if actioned {
						fmt.Println(bold.Sprint("Step 2: Create admin account"))
					} else {
						fmt.Println(bold.Sprint("Create admin account"))
					}
					fmt.Println()

					if cliPromptFlag {
						// Legacy --cli-prompt path: in-terminal email/name/password
						// prompts. Same Bootstrap call the pre-TASK-1217 flow used,
						// kept verbatim as a zero-cost hedge per IDEA-1179.
						resp, err := promptAndBootstrap(client)
						if err != nil {
							return err
						}
						if err := saveCredentials(cfg, resp); err != nil {
							return err
						}
						green.Print("✓ ")
						fmt.Printf("Admin account created — logged in as %s (%s)\n", resp.User.Name, resp.User.Email)
						fmt.Println()
					} else {
						// Default browser path: a SINGLE handoff that creates the
						// admin account AND authorizes this CLI in the same
						// browser tab. runBrowserSetup mints the pending CLI auth
						// session first, hands /setup a next= target pointing at
						// its approval page, then polls until approved — so the
						// operator never has to return to the terminal to copy a
						// second URL. BUG-1843.
						//
						// SIGINT is already handled by installInitCancelHandler
						// at the top of this RunE (os.Exit(130)); runBrowserSetup
						// installs a redundant handler of its own, which is
						// harmless.
						if err := runBrowserSetup(context.Background(), cfg, client); err != nil {
							return err
						}
						fmt.Println()
					}
				}

				// Refresh client with credentials
				client = cli.NewClientFromURL(cfg.BaseURL())
				actioned = true
			}

			// ── Step 4: Authentication ────────────────────────────────
			if !session.Authenticated && !session.SetupRequired {
				// PAD_TOKEN overrides stored credentials (#879). The client
				// above already carried the env token into CheckSession, so
				// landing here means the server REJECTED it. Falling back to
				// stored credentials would silently run init as a different
				// user — and the final status line would still claim the
				// override was active. Fail with the distinct message
				// instead, mirroring whoami's treatment.
				if cli.EnvTokenFor(cfg.BaseURL()) != "" {
					return fmt.Errorf("PAD_TOKEN is set but the server rejected it — fix or unset PAD_TOKEN, then re-run 'pad init'")
				}

				// Check if we have saved credentials for THIS server that
				// still work. Per-server lookup (TASK-1228) — credentials
				// for other servers are silently ignored here.
				store, _ := cli.LoadStore()
				creds := store.Get(cfg.BaseURL())
				if creds != nil && creds.Token != "" {
					client.SetAuthToken(creds.Token)
					user, err := client.GetCurrentUser()
					if err == nil && user != nil {
						// Credentials are still valid, we're good
						goto authenticated
					}
				}

				// BUG-2592: mirror Step 3's canPromptForConfig() gate (and
				// BUG-2538's in cmd_workspace.go) before driving the
				// browser login — without it, a configured-but-
				// unauthenticated non-interactive `pad init` blocks on
				// doBrowserLogin's poll wait (wall-clock-bounded since
				// BUG-2572, but still minutes of hang nobody can complete)
				// instead of failing fast. Deliberately AFTER the saved-
				// credentials check above, so a headless run with valid
				// stored credentials proceeds untouched.
				if !canPromptForConfig() {
					// Not suggesting `pad init --email/--name/--password`:
					// those flags only bootstrap the first admin account
					// (Step 3, SetupRequired) and this instance is already
					// set up — a re-run would land right back here. `pad
					// auth login --interactive` IS usable without a TTY:
					// doInteractiveLogin reads email/password off a plain
					// bufio.Reader with no terminal gate, piped-bytes-safe
					// since BUG-1886.
					return fmt.Errorf(
						"not authenticated. Run '%s' in an interactive terminal, "+
							"or pipe credentials to '%s' for scripted use; "+
							"then re-run 'pad init'.", cli.LoginCommand(), cli.AuthCommand("login --interactive"))
				}

				if actioned {
					fmt.Println(bold.Sprint("Step 3: Log in"))
				} else {
					fmt.Println("Log in to continue.")
				}
				fmt.Println()
				if err := doBrowserLogin(client, cfg); err != nil {
					return fmt.Errorf("login: %w", err)
				}
				fmt.Println()
				client = cli.NewClientFromURL(cfg.BaseURL())
				actioned = true
			}

		authenticated:

			// ── Step 5: Workspace ─────────────────────────────────────
			cwd, _ := os.Getwd()
			var wsName string
			if len(args) > 0 {
				wsName = args[0]
			} else {
				wsName = filepath.Base(cwd)
			}

			// When both a positional name and --workspace <slug> are passed,
			// the slug wins (it unambiguously identifies an existing workspace
			// on the server). Warn the user so the silent override is visible.
			if workspaceFlag != "" && len(args) > 0 {
				fmt.Fprintf(os.Stderr, "Note: --workspace %q overrides positional name %q.\n", workspaceFlag, args[0])
			}

			ws, newlyCreated, createdTemplate, err := ensureWorkspace(os.Stdout, client, cfg, cwd, wsName, workspaceFlag, templateFlag)
			if err != nil {
				return err
			}
			if newlyCreated {
				actioned = true
			}

			// ── Step 6: Skill files ───────────────────────────────────
			skillResults := ensureSkills()
			if skillResults.installed > 0 || skillResults.updated > 0 {
				actioned = true
			}

			// ── Status summary ────────────────────────────────────────
			if !actioned {
				printInitStatus(client, cfg, ws, skillResults)
			} else if newlyCreated {
				printOnboardingHints(cfg, createdTemplate)
			}

			return nil
		},
	}

	cmd.Flags().StringVar(&templateFlag, "template", "", "workspace template (omit for interactive picker; run 'pad workspace init --list-templates' to see all)")
	// --cli-prompt is the same hedge `pad auth setup` exposes (TASK-1216 /
	// IDEA-1179). When the browser path won't work — broken X11, headless
	// box without an SSH tunnel — this falls back to the legacy in-
	// terminal email/name/password prompts for the admin-creation step.
	// Workspace creation (cwd-bound) stays CLI in either case.
	cmd.Flags().BoolVar(&cliPromptFlag, "cli-prompt", false, "Use the legacy in-terminal email/name/password prompts for the admin-account step instead of the browser /setup flow.")
	// Headless bootstrap flags for non-interactive (agent) use (BUG-988).
	// All three must be supplied together; any one implies the other two.
	// Only active when setup is required; ignored on already-initialized instances.
	cmd.Flags().StringVar(&emailFlag, "email", "", "Admin email address (headless bootstrap — requires --name and --password)")
	cmd.Flags().StringVar(&nameFlag, "name", "", "Admin display name (headless bootstrap — requires --email and --password)")
	// NOTE: argv passwords are visible in process listings; see comment in RunE.
	cmd.Flags().StringVar(&passwordFlag, "password", "", "Admin password (headless bootstrap — requires --email and --name)")
	return cmd
}

// padTomlURLFor returns the URL to write into .pad.toml for the given
// client config. Local-mode workspaces get the empty string (the default
// loopback server is implied and pinning it would just bake in the user's
// current port choice). Any non-local mode (remote, cloud) gets the
// configured BaseURL so the directory targets the right server regardless
// of which workspace the user's global ~/.pad/config.toml points at.
// See BUG-1535.
func padTomlURLFor(cfg *config.Config) string {
	if cfg == nil || cfg.Mode == "" || cfg.Mode == config.ModeLocal {
		return ""
	}
	return cfg.BaseURL()
}

// ── Shared helpers ────────────────────────────────────────────────────────────

// ensureWorkspace checks if the current directory is linked to a workspace.
// If not, it creates or links one. Returns the workspace, whether it was newly
// created, the resolved template name (empty when no workspace was created
// in this call — link paths reuse an existing workspace's settings), and
// any error.
//
// When wsSlug is non-empty, the caller has explicitly identified a workspace
// by slug (typically `pad init --workspace <slug>`). In that mode we will
// ONLY attach to a workspace with that exact slug — never silently fall
// through to "create a new workspace named after the slug." This is the
// keystone behavior for the web-first onboarding flow (IDEA-750/PLAN-859).
func ensureWorkspace(out io.Writer, client *cli.Client, cfg *config.Config, cwd, name, wsSlug, templateFlag string) (*models.Workspace, bool, string, error) {
	green := color.New(color.FgGreen)
	bold := color.New(color.Bold)
	dim := color.New(color.Faint)

	// Always check for an existing CWD link first — never blindly clobber.
	// An unreadable .pad.toml may hold that link, so stop before creating
	// anything.
	existingSlug := ""
	link, err := cli.FindWorkspaceLink()
	if err != nil {
		return nil, false, "", err
	}
	if link != nil {
		existingSlug = link.Workspace

		// The link's slug means something only on the link's own server, so
		// never look it up, or write a link, on another one (BUG-5584). A
		// link with no url does not name a server and is accepted.
		if target := padTomlURLFor(cfg); link.URL != "" && !sameServerURL(link.URL, target) {
			return nil, false, "", fmt.Errorf(
				"this directory is linked to workspace %q on %s, but %s was asked for; .pad.toml is unchanged.\n"+
					"To move the directory to a workspace that is already there, run 'pad workspace link <slug> --url %s'",
				link.Workspace, link.URL, displayServerURL(target), cfg.BaseURL())
		}
	}

	// ── Slug-driven path ──────────────────────────────────────
	// Caller said "use this exact workspace by slug." Look it up; never
	// create. Refuse to relink a directory already pinned to a different
	// workspace.
	if wsSlug != "" {
		if existingSlug != "" && existingSlug != wsSlug {
			return nil, false, "", fmt.Errorf(
				"this directory is already linked to workspace %q; refusing to relink to %q.\n"+
					"Remove or edit the existing .pad.toml, or run from a different directory",
				existingSlug, wsSlug)
		}

		ws, err := client.GetWorkspace(wsSlug)
		if err != nil {
			var apiErr *cli.APIError
			if errors.As(err, &apiErr) && apiErr.Code == "not_found" {
				return nil, false, "", fmt.Errorf(
					"workspace %q not found on %s.\n"+
						"Check the slug, or run 'pad workspace list' to see available workspaces",
					wsSlug, cfg.BaseURL())
			}
			return nil, false, "", fmt.Errorf(
				"look up workspace %q on %s: %w", wsSlug, cfg.BaseURL(), err)
		}

		// Already linked to this exact slug — idempotent, no-op.
		if existingSlug == wsSlug {
			return ws, false, "", nil
		}

		if err := cli.WriteWorkspaceLink(cwd, ws.Slug, padTomlURLFor(cfg)); err != nil {
			return nil, false, "", fmt.Errorf("write .pad.toml: %w", err)
		}
		green.Fprint(out, "✓ ")
		fmt.Fprintf(out, "Linked to existing workspace %s %s\n",
			bold.Sprint(ws.Name),
			dim.Sprintf("(slug: %s)", ws.Slug))
		return ws, false, "", nil
	}

	// ── Name-driven path (legacy interactive behavior) ────────
	if existingSlug != "" {
		ws, err := client.GetWorkspace(existingSlug)
		if err == nil {
			return ws, false, "", nil
		}
		// Only a definite not_found makes the link stale and falls through to
		// create/link. Any other failure says nothing about the workspace, so
		// the link must stay (BUG-5584).
		var apiErr *cli.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != "not_found" {
			return nil, false, "", fmt.Errorf(
				"look up linked workspace %q on %s: %w", existingSlug, cfg.BaseURL(), err)
		}
	}

	// Check if a workspace with this name already exists
	var ws *models.Workspace
	workspaces, err := client.ListWorkspaces()
	if err != nil {
		// Without the list, creating could duplicate an existing workspace.
		return nil, false, "", fmt.Errorf("list workspaces: %w", err)
	}
	for i := range workspaces {
		if strings.EqualFold(workspaces[i].Name, name) {
			ws = &workspaces[i]
			break
		}
	}

	if ws != nil {
		if err := cli.WriteWorkspaceLink(cwd, ws.Slug, padTomlURLFor(cfg)); err != nil {
			return nil, false, "", fmt.Errorf("write .pad.toml: %w", err)
		}
		green.Fprint(out, "✓ ")
		fmt.Fprintf(out, "Linked to existing workspace %s %s\n",
			bold.Sprint(ws.Name),
			dim.Sprintf("(slug: %s)", ws.Slug))
		return ws, false, "", nil
	}

	// Create new workspace. When the caller didn't pass --template:
	//   - If stdin/stdout are TTYs, prompt interactively with the grouped
	//     template picker.
	//   - Otherwise fall back to the "startup" default so scripts and
	//     non-interactive runs get the curated starter pack.
	// Tests and other API callers that want an empty workspace can still
	// POST with Template="" directly.
	effectiveTemplate := templateFlag
	if effectiveTemplate == "" {
		if canPromptForTemplate() {
			picked, perr := pickTemplateInteractive(os.Stdin, os.Stdout)
			if perr != nil {
				return nil, false, "", perr
			}
			effectiveTemplate = picked
		} else {
			effectiveTemplate = defaultTemplateName
		}
	}
	ws, err = client.CreateWorkspace(models.WorkspaceCreate{
		Name:     name,
		Template: effectiveTemplate,
	})
	if err != nil {
		return nil, false, "", fmt.Errorf("create workspace: %w", err)
	}

	if err := cli.WriteWorkspaceLink(cwd, ws.Slug, padTomlURLFor(cfg)); err != nil {
		return nil, false, "", fmt.Errorf("write .pad.toml: %w", err)
	}

	tmplMsg := ""
	if templateFlag != "" && templateFlag != "startup" {
		tmplMsg = dim.Sprintf(" with %s template", templateFlag)
	}
	green.Fprint(out, "✓ ")
	fmt.Fprintf(out, "Created workspace %s %s%s\n",
		bold.Sprint(ws.Name),
		dim.Sprintf("(slug: %s)", ws.Slug),
		tmplMsg)
	fmt.Fprintf(out, "  Linked to %s\n", bold.Sprint(cwd))

	return ws, true, effectiveTemplate, nil
}

// skillResult tracks what ensureSkills did.
type skillResult struct {
	installed int
	updated   int
	upToDate  int
	tools     []string // labels of all detected+installed tools
}

// ensureSkills detects AI tools, installs missing skill files, and updates
// outdated ones. Returns a summary of what it did.
func ensureSkills() skillResult {
	green := color.New(color.FgGreen)
	dim := color.New(color.Faint)
	result := skillResult{}

	detected := cli.DetectTools()

	// Always include Claude if not already detected
	hasClaude := false
	for _, t := range detected {
		if t.Name == "claude" {
			hasClaude = true
			break
		}
	}
	if !hasClaude {
		detected = append([]cli.AgentTool{cli.SupportedTools[0]}, detected...)
	}

	for _, tool := range detected {
		// BUG-3466: one door decides. An edited skill, or one a newer pad
		// wrote, is kept and reported (writeSkill says how to replace it);
		// pad's own unedited text from this or an older pad updates quietly.
		res, err := writeSkill(tool, false)
		if err != nil {
			continue
		}
		switch {
		case res.Action == cli.SkillUnchanged:
			result.upToDate++
			result.tools = append(result.tools, tool.Label)
		case res.Wrote && res.Action == cli.SkillInstall:
			green.Print("✓ ")
			fmt.Printf("Installed /pad skill for %s %s\n", tool.Label, dim.Sprint("→ "+res.Path))
			result.installed++
			result.tools = append(result.tools, tool.Label)
		case res.Wrote:
			green.Print("✓ ")
			fmt.Printf("Updated /pad skill for %s %s\n", tool.Label, dim.Sprint("→ "+res.Path))
			result.updated++
			result.tools = append(result.tools, tool.Label)
		default:
			result.tools = append(result.tools, tool.Label)
		}
	}

	return result
}

// printInitStatus prints a clean status summary when everything is already configured.
func printInitStatus(client *cli.Client, cfg *config.Config, ws *models.Workspace, skills skillResult) {
	green := color.New(color.FgGreen)
	bold := color.New(color.Bold)
	dim := color.New(color.Faint)

	fmt.Println()
	fmt.Println(bold.Sprint("Pad is ready."))
	fmt.Println()

	// Server
	green.Print("  ✓ Server     ")
	serverAddr := cfg.BaseURL()
	if cfg.Mode == config.ModeLocal {
		serverAddr = cfg.Addr()
	}
	fmt.Println(serverAddr)

	// Auth — entry for the configured server only. Under the PAD_TOKEN
	// override (#879) the stored entry is not what API calls use, so
	// disclose the override instead of implying the stored identity.
	if cli.EnvTokenFor(cfg.BaseURL()) != "" {
		green.Print("  ✓ Auth       ")
		fmt.Println("PAD_TOKEN environment override")
	} else {
		store, _ := cli.LoadStore()
		creds := store.Get(cfg.BaseURL())
		if creds != nil && creds.Email != "" {
			green.Print("  ✓ Logged in  ")
			fmt.Println(creds.Email)
		}
	}

	// Workspace
	if ws != nil {
		green.Print("  ✓ Workspace  ")
		fmt.Print(bold.Sprint(ws.Name))

		// Try to get workspace stats from dashboard
		dashJSON, err := client.GetDashboard(ws.Slug)
		if err == nil {
			var dash struct {
				Summary struct {
					TotalItems   int                       `json:"total_items"`
					ByCollection map[string]map[string]int `json:"by_collection"`
				} `json:"summary"`
			}
			if json.Unmarshal(dashJSON, &dash) == nil && dash.Summary.TotalItems > 0 {
				// Count open + in-progress tasks
				taskStats := dash.Summary.ByCollection["tasks"]
				open := taskStats["open"]
				inProgress := taskStats["in-progress"]
				parts := []string{}
				if open > 0 {
					parts = append(parts, fmt.Sprintf("%d open", open))
				}
				if inProgress > 0 {
					parts = append(parts, fmt.Sprintf("%d in progress", inProgress))
				}
				if len(parts) > 0 {
					fmt.Print(dim.Sprintf(" (%s)", strings.Join(parts, ", ")))
				} else {
					fmt.Print(dim.Sprintf(" (%d items)", dash.Summary.TotalItems))
				}
			}
		}
		fmt.Println()
	}

	// Skills
	if len(skills.tools) > 0 {
		green.Print("  ✓ Skills     ")
		fmt.Print(strings.Join(skills.tools, ", "))
		if skills.updated > 0 {
			fmt.Print(dim.Sprintf(" (%d updated)", skills.updated))
		}
		fmt.Println()
	}

	// Version
	green.Print("  ✓ Version    ")
	fmt.Println(fullVersion())

	fmt.Println()
}
