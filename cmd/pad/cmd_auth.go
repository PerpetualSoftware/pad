package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/fatih/color"
	"github.com/spf13/cobra"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/config"
	"github.com/PerpetualSoftware/pad/internal/usertz"

	"golang.org/x/term"
)

func setupCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "setup",
		Short:   "Initialize a fresh Pad instance with the first admin account",
		Example: `  pad auth setup`,
		Long: `Initialize a fresh Pad instance with the first admin account.

By default the CLI hands the operator a deep link into the browser-based
/setup form (which uses password managers, HTML5 email validation, and the
live strength meter). If the browser path won't work — headless server
without an SSH tunnel, broken X11, etc. — re-run with --cli-prompt for the
legacy in-terminal email/name/password prompts, or supply --email/--name/
--password for fully non-interactive (agent) use.`,
		RunE: func(cmd *cobra.Command, args []string) (retErr error) {
			cfg := getConfig()
			if !cfg.IsConfigured() {
				// Allow host-local bootstrap on a pristine machine before the
				// client has been explicitly configured.
				cfg.Mode = config.ModeLocal
			}

			// Honour the same Cancelled. + exit-130 path as login when the
			// user hits Ctrl+C during the browser flow's polling loop.
			defer func() {
				if isCancellation(retErr) {
					cancelInit()
				}
			}()

			// Headless path: all three flags required when any one is present
			// (BUG-988). Drives the existing POST /api/v1/auth/bootstrap
			// endpoint directly — no browser, no stdin reads. Checked BEFORE
			// the remote-mode guard so an agent running on a remote server
			// host can bootstrap it; the loopback gate is enforced server-side.
			//
			// NOTE: --password appears in the process argument list and is
			// therefore visible in `ps` output. This is acceptable for the
			// headless-agent use case this flag targets. Env-var bootstrap
			// (PAD_ADMIN_EMAIL / PAD_ADMIN_PASSWORD / PAD_ADMIN_NAME) is the
			// tracked follow-up (Option A, deferred to a later task).
			headlessEmail, _ := cmd.Flags().GetString("email")
			headlessName, _ := cmd.Flags().GetString("name")
			headlessPassword, _ := cmd.Flags().GetString("password")
			if headlessEmail != "" || headlessName != "" || headlessPassword != "" {
				if headlessEmail == "" {
					return fmt.Errorf("--email is required when using headless bootstrap (--name and --password were provided)")
				}
				if headlessName == "" {
					return fmt.Errorf("--name is required when using headless bootstrap (--email and --password were provided)")
				}
				if headlessPassword == "" {
					return fmt.Errorf("--password is required when using headless bootstrap (--email and --name were provided)")
				}
				if err := cli.EnsureServer(cfg); err != nil {
					return err
				}
				client := cli.NewClientFromURL(cfg.BaseURL())
				return runHeadlessSetup(cfg, client, headlessEmail, headlessName, headlessPassword)
			}

			// The browser and --cli-prompt paths need a person and print
			// human text; a --format json caller gets the headless form.
			if formatFlag == "json" {
				return fmt.Errorf("pad auth setup needs --email, --name and --password under --format json:\n" +
					"  pad auth setup --email you@example.com --name \"Your Name\" --password <pass>")
			}

			// Non-headless paths (browser / --cli-prompt) only work when the
			// operator is running locally — a remote browser flow would need
			// the browser on the remote host, and the --cli-prompt path needs
			// a TTY on the server host.
			if cfg.IsConfigured() {
				switch cfg.Mode {
				case config.ModeRemote, config.ModeCloud:
					return fmt.Errorf("remote Pad instances must be initialized on the server host with 'pad auth setup'")
				}
			}

			if err := cli.EnsureServer(cfg); err != nil {
				return err
			}

			client := cli.NewClientFromURL(cfg.BaseURL())
			session, err := client.CheckSession()
			if err != nil {
				return fmt.Errorf("failed to check server status: %w", err)
			}
			if !session.SetupRequired {
				if session.Authenticated {
					fmt.Println("Pad is already initialized and you are logged in.")
					return nil
				}
				fmt.Printf("Pad is already initialized. Run '%s' to sign in.\n", cli.LoginCommand())
				return nil
			}

			cliPrompt, _ := cmd.Flags().GetBool("cli-prompt")
			if cliPrompt {
				return runCLISetup(cfg, client)
			}
			if err := runBrowserSetup(cmd.Context(), cfg, client); err != nil {
				return err
			}
			printPostSetupNextStepsHint()
			return nil
		},
	}
	// --cli-prompt is the deliberate hedge from IDEA-1179 / TASK-1216: we
	// don't believe a CLI fallback is needed (Pad is fundamentally a
	// network-accessible web service — if the operator can't reach the
	// browser flow on localhost, their setup is misconfigured), but
	// keeping the flag is zero-cost and gives users a workaround if a
	// concrete blocker shows up. Each --cli-prompt usage is a signal we
	// should rethink the assumption.
	cmd.Flags().Bool("cli-prompt", false, "Use the legacy in-terminal email/name/password prompts instead of the browser /setup flow.")
	// Headless flags for non-interactive (agent) bootstrap (BUG-988).
	// All three must be supplied together; any one implies the other two.
	cmd.Flags().String("email", "", "Admin email address (headless bootstrap — requires --name and --password)")
	cmd.Flags().String("name", "", "Admin display name (headless bootstrap — requires --email and --password)")
	// NOTE: argv passwords are visible in process listings; see comment in RunE.
	cmd.Flags().String("password", "", "Admin password (headless bootstrap — requires --email and --name)")
	return cmd
}

// runBrowserSetup drives the browser-based first-admin bootstrap and the
// CLI authorization in a SINGLE browser handoff. Before printing anything
// it creates a pending CLI auth session, then hands /setup a next= target
// pointing at that session's approval page. The operator opens one URL,
// creates the admin account, and the browser auto-navigates to the
// "Authorize CLI" page in the same tab — where, already authenticated by
// the bootstrap they just completed, a single click finishes login. The
// CLI polls that pre-created session and saves credentials on approval.
//
// This closes BUG-1843: the pre-fix flow created the admin, dropped the
// operator on the console, and only THEN printed a second auth URL back in
// the terminal — which a user who'd moved to the browser never saw.
func runBrowserSetup(ctx context.Context, cfg *config.Config, client *cli.Client) error {
	if ctx == nil {
		ctx = context.Background()
	}
	bootstrapCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	go func() {
		select {
		case <-sigCh:
			cancel()
		case <-bootstrapCtx.Done():
		}
	}()

	// Create the CLI auth session FIRST so we know the approval-page path
	// to hand /setup as its post-bootstrap redirect target. CreateCLIAuthSession
	// is unauthenticated (it mints a pending request), so it works on a
	// fresh instance with no users yet.
	sess, err := client.CreateCLIAuthSession()
	if err != nil {
		return fmt.Errorf("failed to start login session: %w", err)
	}
	next := "/auth/cli/" + sess.SessionCode

	if err := cli.RunBrowserBootstrap(bootstrapCtx, client, cfg, next); err != nil {
		// Map ctx cancellation to the canonical errCancelled sentinel so
		// the deferred isCancellation() check in the parent RunE routes
		// us through "Cancelled." + exit 130 instead of cobra's generic
		// error path.
		if errors.Is(err, context.Canceled) {
			return errCancelled
		}
		return err
	}

	green := color.New(color.FgGreen).SprintFunc()
	fmt.Printf("  %s First admin account created\n", green("✓"))
	fmt.Println()
	fmt.Println("  Authorizing the CLI… approve the request in the browser tab that just opened.")
	return pollAndSaveCLIAuth(bootstrapCtx, client, cfg, sess)
}

// runCLISetup is the legacy in-terminal admin bootstrap, reachable via
// `pad auth setup --cli-prompt`. Kept verbatim from the pre-TASK-1216
// behavior so users with broken browser paths have a working escape
// hatch.
func runCLISetup(cfg *config.Config, client *cli.Client) error {
	resp, err := promptAndBootstrap(client)
	if err != nil {
		return err
	}
	if err := saveCredentials(cfg, resp); err != nil {
		return err
	}

	green := color.New(color.FgGreen).SprintFunc()
	fmt.Printf("%s First admin account created\n", green("✓"))
	fmt.Printf("%s Logged in as %s (%s)%s\n", green("✓"), resp.User.Name, resp.User.Email, profileSuffix())
	printPostSetupNextStepsHint()
	return nil
}

// doHeadlessBootstrap is the shared core of the non-interactive (agent)
// admin bootstrap introduced by BUG-988. Both setupCmd and padInitCmd funnel
// through here, which ensures token reading, the Bootstrap call, credential
// saving, and SetAuthToken all happen in exactly one place.
//
// It reads the on-disk bootstrap token with partial best-effort semantics:
// absent (ErrNotExist) → empty token → loopback gate still guards the
// pure-local case; any other read error (permissions, corrupt file) is
// surfaced so the operator can diagnose rather than get a silent 403.
// When present, the token is forwarded as the X-Bootstrap-Token header so the
// self-host deployment path (setup_method=logs_token, TASK-1167) works without
// requiring a separate browser step. Callers must validate that email/name/
// password are all non-empty before calling here.
// A 403/forbidden from the server is wrapped with an actionable hint pointing
// at the loopback gate, token-file path, and PAD_BYPASS_SETUP_TOKEN.
//
// On success the caller's client is authenticated (SetAuthToken applied) and
// credentials are persisted; the LoginResponse is returned so callers can
// format output as they see fit.
//
// The "already initialized" conflict is mapped to a clean APIError so callers
// can detect it via errors.As without parsing HTTP status codes.
func doHeadlessBootstrap(cfg *config.Config, client *cli.Client, email, name, password string) (*cli.LoginResponse, error) {
	// Read the on-disk first-run token (best-effort).
	// Absent (os.ErrNotExist) → proceed without the header; the server's
	// loopback gate still guards pure-local deployments.
	// Any other error (file exists but unreadable, permissions, etc.) →
	// surface it so operators can diagnose instead of getting a confusing 403.
	bootstrapToken, tokenErr := cli.ReadBootstrapToken(cfg.DataDir)
	if tokenErr != nil && !errors.Is(tokenErr, os.ErrNotExist) {
		tokenPath := filepath.Join(cfg.DataDir, ".bootstrap-token")
		return nil, fmt.Errorf("could not read bootstrap token %s: %w", tokenPath, tokenErr)
	}

	resp, err := client.BootstrapWithToken(email, name, password, bootstrapToken)
	if err != nil {
		var apiErr *cli.APIError
		if errors.As(err, &apiErr) && apiErr.Code == "forbidden" {
			tokenPath := filepath.Join(cfg.DataDir, ".bootstrap-token")
			return nil, fmt.Errorf("%w\n\nhint: bootstrap was rejected — this may mean:\n  • the CLI is not running on the server host (loopback gate)\n  • the bootstrap token file is missing or unreadable (%s)\n  • the server started without PAD_BYPASS_SETUP_TOKEN=true\nRe-run on the server host, or ensure the token file is readable", err, tokenPath)
		}
		return nil, err
	}
	if err := saveCredentials(cfg, resp); err != nil {
		return nil, err
	}
	client.SetAuthToken(resp.Token)
	return resp, nil
}

// runHeadlessSetup drives the output layer for `pad auth setup --email …`.
// It delegates the actual work to doHeadlessBootstrap and then prints the
// result (respecting --format json) or a clean error.
//
// Output respects --format json: on success it emits a LoginResponse-shaped
// JSON object (user + token) so agent callers can parse the result. On a
// non-json format it prints the same human-readable lines as runCLISetup.
//
// "already initialized" (conflict from the server) is surfaced as a clean
// error + structured JSON error object (under --format json) so agents get
// deterministic output in both the fresh and already-initialized cases.
func runHeadlessSetup(cfg *config.Config, client *cli.Client, email, name, password string) error {
	resp, err := doHeadlessBootstrap(cfg, client, email, name, password)
	if err != nil {
		// Map the conflict code to a clear human message so agents (and
		// humans) know what happened without parsing an HTTP status.
		var apiErr *cli.APIError
		if errors.As(err, &apiErr) && apiErr.Code == "conflict" {
			if formatFlag == "json" {
				outputJSON(map[string]interface{}{
					"error": map[string]interface{}{
						"code":    "already_initialized",
						"message": apiErr.Message,
					},
				})
			}
			return fmt.Errorf("setup failed: %s (Pad is already initialized — run '%s' to sign in)", apiErr.Message, cli.LoginCommand())
		}
		return fmt.Errorf("setup failed: %w", err)
	}

	if formatFlag == "json" {
		outputJSON(resp)
		return nil
	}

	green := color.New(color.FgGreen).SprintFunc()
	fmt.Printf("%s First admin account created\n", green("✓"))
	fmt.Printf("%s Logged in as %s (%s)%s\n", green("✓"), resp.User.Name, resp.User.Email, profileSuffix())
	printPostSetupNextStepsHint()
	return nil
}

// printPostSetupNextStepsHint walks the freshly-bootstrapped admin to the
// next step that actually does something useful: creating a workspace.
// The IDEA-1 trigger phrase belongs in `printOnboardingHints` (which runs
// after `pad init` / `pad workspace init`) — by then the workspace
// exists and IDEA-1 is seeded. Calling out the trigger phrase here would
// have sent users at a nonexistent ref (TASK-1143, PR
// #406).
func printPostSetupNextStepsHint() {
	bold := color.New(color.Bold)
	cyan := color.New(color.FgCyan)

	fmt.Println()
	bold.Println("Next:")
	fmt.Printf("  Run %s in your project directory to create your first workspace.\n", cyan.Sprint("pad init"))
	fmt.Printf("  The success message will tell you how to kick off your first agent session.\n")
}

func loginCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "login",
		Short:   "Log in to Pad",
		Example: `  pad auth login`,
		RunE: func(cmd *cobra.Command, args []string) (retErr error) {
			if formatFlag == "json" {
				return fmt.Errorf("pad auth login signs in a person and has no --format json output; run it without --format json (for scripted use, pipe credentials to 'pad auth login --interactive')")
			}

			// doBrowserLogin returns errCancelled when its inner SIGINT
			// listener fires. Outside of pad init this command is the
			// final exit path, so route the sentinel through the
			// canonical "Cancelled." + 130 exit instead of letting it
			// surface as a generic cobra error.
			defer func() {
				if isCancellation(retErr) {
					cancelInit()
				}
			}()

			cfg := getConfiguredConfig()
			if n := envTokenNotice(cfg.BaseURL()); n != "" {
				fmt.Fprintln(os.Stderr, n)
			}
			if err := cli.EnsureServer(cfg); err != nil {
				return err
			}
			client := cli.NewClientFromURL(cfg.BaseURL())

			// Check if already logged in with valid session for THIS
			// server. Per-server lookup (TASK-1228) — saved credentials
			// for other servers don't short-circuit this login.
			//
			// Skipped under PAD_TOKEN (#879): the shortcut reads the
			// STORE, and printing "Already logged in as <stored user>"
			// right after the override notice would contradict it —
			// API calls run as the env token's user regardless. login
			// manages stored credentials, so proceed to the real flow.
			if cli.EnvTokenFor(cfg.BaseURL()) == "" {
				store, _ := cli.LoadStore()
				creds := store.Get(cfg.BaseURL())
				if creds != nil && creds.Token != "" {
					client.SetAuthToken(creds.Token)
					user, err := client.GetCurrentUser()
					if err == nil && user != nil {
						fmt.Printf("Already logged in as %s (%s)%s\n", user.Name, user.Email, profileSuffix())
						return nil
					}
				}
			}

			// Check if this is a first-time setup
			session, err := client.CheckSession()
			if err != nil {
				return fmt.Errorf("failed to check server status: %w", err)
			}

			if session.SetupRequired {
				printSetupRequiredHint(cfg)
				return fmt.Errorf("this Pad instance has not been initialized yet")
			}

			interactive, _ := cmd.Flags().GetBool("interactive")
			if interactive {
				return doInteractiveLogin(client, cfg)
			}
			device, _ := cmd.Flags().GetBool("device")
			auto := false
			if !device && os.Getenv("SSH_CONNECTION") != "" {
				fmt.Println("Device login chosen because SSH_CONNECTION is set.")
				device, auto = true, true
			}
			if device {
				return doDeviceLogin(client, cfg, auto)
			}
			return doBrowserLogin(client, cfg)
		},
	}
	cmd.Flags().BoolP("interactive", "i", false, "Use email/password prompt instead of browser-based login")
	cmd.Flags().Bool("device", false, "Sign in using a code on another device (automatic over SSH unless --interactive)")
	return cmd
}

// cliAuthBrowserURL builds the auth-approval URL we print to the user during
// `pad auth login`. We construct it on the CLI side rather than trusting the
// server-issued auth_url field: the server builds its URL from r.Host, which
// echoes back whatever Host header the CLI sent. If the CLI's own config
// points at a bind-all address (e.g. the user started the server with
// --host 0.0.0.0), that address would end up in the printed URL and is not
// a usable browser destination. cfg.BrowserURL() already handles the
// "rewrite unspecified host to 127.0.0.1" rule for the local-server case
// and returns the explicit URL verbatim for Remote/Cloud, so it's the
// right source of truth.
func cliAuthBrowserURL(cfg *config.Config, sessionCode string) string {
	return fmt.Sprintf("%s/auth/cli/%s", cfg.BrowserURL(), sessionCode)
}

// doBrowserLogin implements the browser-based CLI auth flow.
// It creates a pending session, prints the auth URL, and polls until approved.
func doBrowserLogin(client *cli.Client, cfg *config.Config) error {
	// Create a CLI auth session on the server
	sess, err := client.CreateCLIAuthSession()
	if err != nil {
		return fmt.Errorf("failed to start login session: %w", err)
	}

	authURL := cliAuthBrowserURL(cfg, sess.SessionCode)

	fmt.Println()
	fmt.Println("  Open this URL in your browser to authenticate:")
	fmt.Println()
	bold := color.New(color.Bold).SprintFunc()
	fmt.Printf("  %s\n", bold(authURL))
	fmt.Println()
	fmt.Println("  Waiting for authentication...")

	// Set up signal handling for clean Ctrl+C
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		cancel()
	}()

	return pollAndSaveCLIAuth(ctx, client, cfg, sess)
}

// doDeviceLogin leaves approval to a browser on any device. When device
// login was chosen automatically (SSH) and the server predates it, the
// session it created is an ordinary link session: fall back to its link
// rather than failing a login that worked before.
func doDeviceLogin(client *cli.Client, cfg *config.Config, auto bool) error {
	sess, err := client.CreateCLIDeviceAuthSession()
	if err != nil {
		return fmt.Errorf("failed to start device login: %w", err)
	}
	if sess.UserCode == "" {
		if !auto || sess.SessionCode == "" {
			return fmt.Errorf("server did not return a device code")
		}
		fmt.Println("This server does not support device login. Open this URL in your browser to authenticate:")
		fmt.Println(cliAuthBrowserURL(cfg, sess.SessionCode))
		fmt.Println("Waiting for authentication...")
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		return pollAndSaveCLIAuth(ctx, client, cfg, sess)
	}
	uri := sess.VerificationURI
	if uri == "" {
		uri = strings.TrimRight(cfg.BrowserURL(), "/") + "/activate"
	}
	fmt.Println("Open this URL in your browser to authenticate:")
	fmt.Println(uri)
	fmt.Println(sess.UserCode)
	fmt.Println("Waiting for authentication...")
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return pollAndSaveCLIAuth(ctx, client, cfg, sess)
}

// cliAuthPollInterval is how often pollAndSaveCLIAuth re-checks the CLI auth
// session. var (not const) so tests can shrink it. Matches
// bootstrapPollInterval's cadence (internal/cli/bootstrap.go).
var cliAuthPollInterval = 2 * time.Second

// cliAuthPollTimeout caps how long pollAndSaveCLIAuth waits for approval on
// its own, independent of the server-side session TTL (BUG-2572: without
// this, an unreachable server after session creation left the loop with no
// exit but Ctrl-C). Sized to the LONGER of the two server TTLs
// (cliAuthSetupSessionTTL, 20m in internal/store/cli_auth_sessions.go) —
// this helper is shared by the plain 5m login flow and the 20m first-run
// setup handoff, and the caller doesn't tell it which one it got, so a
// single conservative bound avoids falsely cutting the setup flow short.
// The login flow's server-side "expired" status fires well before this in
// the common case; this timer only matters once the server has gone
// unreachable, same as bootstrapPollTimeout. var (not const) so tests can
// shrink it.
var cliAuthPollTimeout = 20 * time.Minute

// cliAuthMaxConsecutivePollErrs bounds consecutive poll failures before
// pollAndSaveCLIAuth gives up, so a persistently failing server — whether
// unreachable or reachable-but-erroring (client.get returns an error for
// both transport failures and non-2xx responses) — fails fast instead of
// waiting out the full cliAuthPollTimeout for a generic timeout message.
// Resets on any successful poll (including "pending"), so an isolated blip
// doesn't count against it. var (not const) so tests can shrink it.
var cliAuthMaxConsecutivePollErrs = 5

// pollAndSaveCLIAuth polls a pending CLI auth session until it is approved,
// then persists the issued token as credentials for cfg.BaseURL(). It is the
// shared tail of every browser auth flow: doBrowserLogin (which prints its
// own /auth/cli URL) and the first-run setup handoff (where the browser
// auto-navigates to that same approval page from /setup, so no URL is
// printed — BUG-1843). The caller owns ctx and its SIGINT wiring; on
// cancellation this returns errCancelled so the standard "Cancelled." +
// exit-130 path fires.
func pollAndSaveCLIAuth(ctx context.Context, client *cli.Client, cfg *config.Config, sess *cli.CLIAuthSessionResponse) error {
	// Poll until approved, expired, timed out, cancelled, or the server has
	// been unreachable for too many consecutive polls.
	ticker := time.NewTicker(cliAuthPollInterval)
	defer ticker.Stop()

	timeout := time.NewTimer(cliAuthPollTimeout)
	defer timeout.Stop()

	var consecutiveErrs int
	var lastErr error

	for {
		select {
		case <-ctx.Done():
			fmt.Println("\n  Login canceled.")
			// Return the canonical cancellation sentinel so callers
			// (e.g. pad init's RunE) treat this exactly like an abort
			// at any other interactive prompt — same "Cancelled." +
			// exit-130 path. This matters most when both this
			// goroutine and the outer init signal handler race on
			// the same SIGINT; whichever wins, the exit code stays
			// 130 instead of falling back to cobra's generic error
			// path.
			return errCancelled
		case <-timeout.C:
			// No remedy suggested here: this helper is shared by login,
			// first-run setup, and pad init's linking path, each of which
			// has its own idea of what to retry — let the caller's own
			// context guide the user instead of misdirecting a setup-flow
			// user toward "pad auth login".
			return fmt.Errorf("timed out waiting for approval after %s", cliAuthPollTimeout)
		case <-ticker.C:
			status, err := client.PollCLIAuthSession(sess.SessionCode)
			// Denied in the browser (TASK-2253). The server answers it as a
			// 410 with this code, not a 200 status, so a CLI from before
			// Deny gives up through the poll-error bound below rather than
			// polling a "denied" status it does not know for 20 minutes.
			// No remedy named, for the reason the timeout above gives.
			var apiErr *cli.APIError
			if errors.As(err, &apiErr) && apiErr.Code == "cli_auth_denied" {
				return fmt.Errorf("sign-in was denied in the browser")
			}
			if err != nil {
				// Transient poll errors — keep polling, but only up to
				// cliAuthMaxConsecutivePollErrs in a row. Beyond that,
				// something is persistently wrong (unreachable server or a
				// server that keeps erroring), and bailing out surfaces the
				// wrapped cause faster than waiting out cliAuthPollTimeout
				// for a generic timeout message. Avoid claiming a specific
				// cause ("could not reach server") in the headline: err can
				// be either a transport failure or a non-2xx HTTP response,
				// and %w already carries the real one.
				consecutiveErrs++
				lastErr = err
				if consecutiveErrs >= cliAuthMaxConsecutivePollErrs {
					return fmt.Errorf("polling for approval failed %d times in a row: %w", consecutiveErrs, lastErr)
				}
				continue
			}
			consecutiveErrs = 0

			switch status.Status {
			case "approved":
				// Save credentials keyed by this server URL so other
				// servers' tokens stay intact (TASK-1228).
				// Under the credentials lock, so a concurrent login to
				// another server keeps its entry (BUG-3649).
				if err := cli.UpdateStore(func(store *cli.CredentialStore) error {
					store.Set(cfg.BaseURL(), &cli.Credentials{
						Token:  status.Token,
						UserID: status.User.ID,
						Email:  status.User.Email,
						Name:   status.User.Name,
					})
					return nil
				}); err != nil {
					return fmt.Errorf("save credentials: %w", err)
				}

				green := color.New(color.FgGreen).SprintFunc()
				who := status.User.Username
				if who == "" {
					who = status.User.Name // a server that predates username in this payload
				}
				fmt.Printf("  %s Logged in as %s (%s)%s\n", green("✓"), who, status.User.Email, profileSuffix())
				return nil

			case "expired":
				return fmt.Errorf("login session expired — run '%s' to try again", cli.LoginCommand())

			case "pending":
				// Keep polling
			}
		}
	}
}

// doInteractiveLogin implements the classic email/password prompt login.
func doInteractiveLogin(client *cli.Client, cfg *config.Config) error {
	reader := bufio.NewReader(os.Stdin)

	fmt.Print("  Email: ")
	email, _ := reader.ReadString('\n')
	email = strings.TrimSpace(email)

	fmt.Print("  Password: ")
	// Share `reader` with the email/2FA reads above and below — a second
	// bufio.Reader on os.Stdin would miss piped bytes already buffered (BUG-1886).
	password, err := readPasswordFrom(reader)
	if err != nil {
		return fmt.Errorf("read password: %w", err)
	}
	fmt.Println()

	resp, err := client.Login(email, password)
	if err != nil {
		return fmt.Errorf("login failed: %w", err)
	}

	// Handle 2FA challenge
	if resp.Requires2FA {
		fmt.Println("  Two-factor authentication is required.")
		fmt.Print("  TOTP code (or recovery code): ")
		codeInput, _ := reader.ReadString('\n')
		codeInput = strings.TrimSpace(codeInput)
		if codeInput == "" {
			return fmt.Errorf("2FA code is required")
		}

		// Determine if this is a TOTP code (6 digits) or a recovery code
		var totpCode, recoveryCode string
		if len(codeInput) == 6 && isAllDigits(codeInput) {
			totpCode = codeInput
		} else {
			recoveryCode = codeInput
		}

		resp, err = client.LoginVerify2FA(resp.ChallengeToken, totpCode, recoveryCode)
		if err != nil {
			return fmt.Errorf("2FA verification failed: %w", err)
		}
	}

	if err := saveCredentials(cfg, resp); err != nil {
		return err
	}

	green := color.New(color.FgGreen).SprintFunc()
	fmt.Printf("%s Logged in as %s (%s)%s\n", green("✓"), resp.User.Name, resp.User.Email, profileSuffix())
	return nil
}

func isAllDigits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return len(s) > 0
}

// maxAccountSetupAttempts caps the number of password retries during
// admin bootstrap. The most common rejection paths — local mismatch on
// Confirm, and server-side strength rejection from
// validatePasswordStrength (internal/server/password_strength.go) —
// are recoverable, so the prompt loops on them. The cap guards against
// pathological cases (broken pipe, misconfigured strength validator)
// instead of looping forever.
const maxAccountSetupAttempts = 5

// promptAndBootstrap collects admin credentials from the terminal and
// creates the first admin account via /auth/bootstrap, retrying the
// password pair on recoverable input errors.
//
// Recoverable (loops, prints the error, re-prompts password + confirm):
//   - Local password / confirm mismatch
//   - validation_error from Bootstrap whose message begins with
//     "Password" — the three messages produced by
//     validatePasswordStrength in
//     internal/server/password_strength.go (too-short, too-long,
//     too-weak). The prefix gate keeps us from looping on non-password
//     validation errors (email format, missing name) where re-prompting
//     only the password pair would never help.
//
// Non-recoverable (returns to caller for an immediate exit):
//   - EOF / Ctrl-D on a password prompt
//   - validation_error for email/name (user must re-run with a fresh
//     prompt to fix those fields)
//   - conflict (instance already initialized), forbidden (bootstrap
//     attempted from a non-loopback caller), or any other API code
//   - Network errors, 5xx, or any non-API error from Bootstrap
//   - Hitting maxAccountSetupAttempts without success
//
// Email and name are collected once at the top — server validation
// rarely rejects them and re-typing them on every weak-password retry
// is the primary UX complaint behind BUG-1155.
func promptAndBootstrap(client *cli.Client) (*cli.LoginResponse, error) {
	// Guard: refuse to block on a pipe read. An agent or script that
	// reaches this path without a TTY would hang indefinitely on
	// reader.ReadString('\n'). Fail fast with a hint pointing at the
	// headless flags instead (BUG-988).
	//
	// BUG-2597: gate on canPromptForConfig() (stdin AND stdout are
	// terminals), not stdin alone — a pty-backed harness can make stdin
	// look like a char device with nobody able to answer, which sent
	// "  Email: " into a redirected stdout and blocked on the read.
	// Same swap as offerSkillInstall (BUG-2577, PR #1111) and
	// installInteractive (BUG-2593, PR #1116); as there, a caller with
	// BOTH fds on an undriven pty is indistinguishable from a real
	// terminal and still prompts.
	if !canPromptForConfig() {
		return nil, fmt.Errorf(
			"not running in an interactive terminal — cannot prompt for admin credentials.\n" +
				"Run with --email, --name, and --password for non-interactive bootstrap:\n" +
				"  pad auth setup --email you@example.com --name \"Your Name\" --password <pass>")
	}

	reader := bufio.NewReader(os.Stdin)

	fmt.Print("  Email: ")
	emailLine, err := reader.ReadString('\n')
	if err != nil && emailLine == "" {
		return nil, fmt.Errorf("read email: %w", err)
	}
	email := strings.TrimSpace(emailLine)

	fmt.Print("  Name: ")
	nameLine, err := reader.ReadString('\n')
	if err != nil && nameLine == "" {
		return nil, fmt.Errorf("read name: %w", err)
	}
	name := strings.TrimSpace(nameLine)

	red := color.New(color.FgRed)

	for attempt := 1; attempt <= maxAccountSetupAttempts; attempt++ {
		fmt.Print("  Password: ")
		password, err := readPassword()
		if err != nil {
			return nil, fmt.Errorf("read password: %w", err)
		}
		fmt.Println()

		fmt.Print("  Confirm: ")
		confirm, err := readPassword()
		if err != nil {
			return nil, fmt.Errorf("read password confirmation: %w", err)
		}
		fmt.Println()

		if password != confirm {
			red.Println("  ✗ Passwords do not match. Please try again.")
			fmt.Println()
			continue
		}

		resp, err := client.Bootstrap(email, name, password)
		if err == nil {
			return resp, nil
		}

		// Only password-strength rejections are recoverable inside this
		// loop, because the loop only re-prompts the password pair. The
		// three messages from validatePasswordStrength
		// (internal/server/password_strength.go) all begin with
		// "Password" — gate on that prefix so we don't trap the user in
		// retries for unrelated server errors:
		//
		//   - validation_error "Valid email is required" / "Name is
		//     required" — not fixable here; needs a new run.
		//   - conflict "Pad instance has already been initialized" —
		//     terminal; another admin already exists.
		//   - forbidden — bootstrap from a non-loopback caller.
		//   - internal_error / network failures — bail.
		var apiErr *cli.APIError
		if errors.As(err, &apiErr) && apiErr.Code == "validation_error" && strings.HasPrefix(apiErr.Message, "Password") {
			red.Printf("  ✗ %s\n\n", apiErr.Message)
			continue
		}

		return nil, fmt.Errorf("setup failed: %w", err)
	}
	return nil, fmt.Errorf("setup failed: too many invalid attempts (%d) — try again from a fresh prompt", maxAccountSetupAttempts)
}

func saveCredentials(cfg *config.Config, resp *cli.LoginResponse) error {
	// Under the credentials lock, so a concurrent login to another server
	// keeps its entry (BUG-3649).
	if err := cli.UpdateStore(func(store *cli.CredentialStore) error {
		store.Set(cfg.BaseURL(), &cli.Credentials{
			Token:  resp.Token,
			UserID: resp.User.ID,
			Email:  resp.User.Email,
			Name:   resp.User.Name,
		})
		return nil
	}); err != nil {
		return fmt.Errorf("save credentials: %w", err)
	}
	return nil
}

func printSetupRequiredHint(cfg *config.Config) {
	switch cfg.Mode {
	case config.ModeCloud:
		fmt.Println("You're configured in Cloud mode but don't have an account on Pad Cloud yet.")
		fmt.Printf("  Sign up at %s/register, then run '%s'.\n", config.CloudBaseURL, cli.LoginCommand())
		fmt.Println("  Or switch to a local server with 'pad auth configure --mode local'.")
	case config.ModeRemote:
		fmt.Println("This Pad instance has not been initialized yet.")
		fmt.Println("Run 'pad auth setup' on the machine or container running the Pad server, then try again.")
	default:
		fmt.Println("This Pad instance has not been initialized yet.")
		fmt.Println("Run 'pad auth setup' to create the first admin account, then try again.")
	}
}

func readPassword() (string, error) {
	return readPasswordFrom(bufio.NewReader(os.Stdin))
}

// readPasswordFrom reads a password without echo when stdin is a TTY, and
// otherwise falls back to reading a line from the supplied bufio.Reader.
//
// Callers that ALSO read other lines from stdin (e.g. doInteractiveLogin reads
// email and 2FA codes) MUST pass the SAME bufio.Reader they used for those
// reads. A bufio.Reader buffers in chunks, so a second independent reader on
// os.Stdin can miss bytes the first reader already buffered past its newline —
// that double-reader bug broke piped `login --interactive` (BUG-1886). Sharing
// one reader keeps the stream consistent across reads.
//
// On the bootstrap path this fallback is never reached: promptAndBootstrap has
// an earlier non-TTY guard that returns a clear error before any read. The
// fallback exists for non-TTY callers like scripted `login --interactive` that
// pipe a password via stdin.
func readPasswordFrom(fallback *bufio.Reader) (string, error) {
	fd := int(os.Stdin.Fd())
	pw, err := term.ReadPassword(fd)
	if err != nil {
		line, err := fallback.ReadString('\n')
		// A password piped with no trailing newline (printf '%s' "$PW")
		// arrives as a final partial line with io.EOF: keep it.
		if err != nil && !(errors.Is(err, io.EOF) && strings.TrimSpace(line) != "") {
			return "", err
		}
		return strings.TrimSpace(line), nil
	}
	return string(pw), nil
}

// envTokenNotice returns a one-line warning when PAD_TOKEN is set, or ""
// when it isn't. login/logout print it to stderr (gh-style) so users
// aren't surprised that managing stored credentials doesn't change the
// identity API calls use while the override is active (#879).
func envTokenNotice(baseURL string) string {
	if cli.EnvTokenFor(baseURL) == "" {
		return ""
	}
	return "Note: PAD_TOKEN is set and overrides stored credentials for all API calls."
}

func logoutCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "logout",
		Short:   "Log out of Pad",
		Example: `  pad auth logout`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := getConfiguredConfig()
			if n := envTokenNotice(cfg.BaseURL()); n != "" {
				fmt.Fprintln(os.Stderr, n)
			}
			if err := cli.EnsureServer(cfg); err != nil {
				return err
			}
			client := cli.NewClientFromURL(cfg.BaseURL())

			store, err := cli.LoadStore()
			if err != nil {
				return fmt.Errorf("load credentials: %w", err)
			}

			// Try to invalidate the STORED server-side session. Under
			// PAD_TOKEN the constructor resolved the env token (#879),
			// so an unpinned Logout() would invalidate the env token's
			// session instead of the stored one — pin to the stored
			// token, and skip the server call entirely when there is no
			// stored session to invalidate.
			if cli.EnvTokenFor(cfg.BaseURL()) != "" {
				if creds := store.Get(cfg.BaseURL()); creds != nil && creds.Token != "" {
					client.SetAuthToken(creds.Token)
					_ = client.Logout()
				}
			} else {
				_ = client.Logout()
			}

			// Delete only the active profile's entry for THIS server. Other
			// profiles' and servers' credentials stay intact (TASK-1228 —
			// pre-fix behavior wiped the whole file). If the entry isn't
			// present, Delete is a silent no-op which matches what the user
			// expects from `pad auth logout` against an unauthed server.
			//
			// The delete re-reads the file under the credentials lock
			// (BUG-3649) rather than saving the snapshot read above: the
			// server call in between is too slow to hold the lock across,
			// and a login to another server may have landed meanwhile.
			if err := cli.UpdateStore(func(store *cli.CredentialStore) error {
				store.Delete(cfg.BaseURL())
				return nil
			}); err != nil {
				return fmt.Errorf("save credentials: %w", err)
			}

			green := color.New(color.FgGreen).SprintFunc()
			fmt.Printf("%s Logged out%s\n", green("✓"), profileSuffix())
			return nil
		},
	}
}

// whoamiFailure says what a failed identity check actually established
// (BUG-2706). Only a 401 or 403 means the credential was refused. Anything
// else, unreachable, a server error, a body that would not decode, means the
// credential was NOT checked, and it used to be reported as rejected or
// expired, which sends the operator to rotate a healthy token. Every failure
// exits non-zero: whoami is the safe-check scripts and agents run first, and
// exit 0 told them they were signed in.
func whoamiFailure(err error, envToken bool, baseURL string) error {
	switch status := cli.HTTPStatus(err); {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		if envToken {
			return fmt.Errorf("PAD_TOKEN is set but the server rejected it (HTTP %d). Fix or unset PAD_TOKEN", status)
		}
		if status == http.StatusForbidden {
			// Not an expiry: the server knows the session and refuses it
			// (a disabled account, say), so logging in again may not help.
			return fmt.Errorf("the server refused your stored session (HTTP 403). Run '%s', and ask an admin if it persists", cli.LoginCommand())
		}
		return fmt.Errorf("session expired. Run '%s'", cli.LoginCommand())
	case status != 0:
		return fmt.Errorf("could not check your credentials: %s answered HTTP %d (%v). They were not rejected; try again", baseURL, status, err)
	default:
		return fmt.Errorf("could not check your credentials: no usable answer from %s (%v). They were not rejected; try again", baseURL, err)
	}
}

// notLoggedInError is whoami's answer when the active profile has no login for
// this server, naming the profiles that do. The "not logged in" prefix is what
// scripts match.
func notLoggedInError(saved []string) error {
	msg := "not logged in"
	if name := namedProfile(); name != "" {
		msg += fmt.Sprintf(" as profile %q", name)
	}
	if len(saved) > 0 {
		msg += fmt.Sprintf(" (saved for this server: %s)", strings.Join(saved, ", "))
	}
	return fmt.Errorf("%s. Run '%s'", msg, cli.LoginCommand())
}

func whoamiCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "whoami",
		Short:   "Show current user info",
		Example: `  pad auth whoami`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := getConfiguredConfig()

			// PAD_TOKEN overrides stored credentials (issue #879): when
			// set, report the identity the token resolves to via a real
			// /me fetch — the store may be empty or hold a different
			// user, and every other command authenticates as the env
			// token's user, so the store short-circuit below would make
			// whoami lie.
			envToken := cli.EnvTokenFor(cfg.BaseURL())

			var creds *cli.Credentials
			if envToken == "" {
				// Per-server lookup (TASK-1228). The store may have entries
				// for other servers — we only care about the configured one.
				store, err := cli.LoadStore()
				if err != nil {
					return fmt.Errorf("load credentials: %w", err)
				}
				creds = store.Get(cfg.BaseURL())
				if creds == nil || creds.Token == "" {
					return notLoggedInError(store.ProfileNames(cfg.BaseURL()))
				}
			}

			if err := cli.EnsureServer(cfg); err != nil {
				return err
			}
			// NewClientFromURL already resolves PAD_TOKEN; only pin the
			// token explicitly on the stored-credential path.
			client := cli.NewClientFromURL(cfg.BaseURL())
			if creds != nil {
				client.SetAuthToken(creds.Token)
			}

			user, err := client.GetCurrentUser()
			if err != nil {
				return whoamiFailure(err, envToken != "", cfg.BaseURL())
			}

			if formatFlag == "json" {
				outputJSON(user)
			} else {
				fmt.Printf("Name:  %s\n", user.Name)
				fmt.Printf("Email: %s\n", user.Email)
				fmt.Printf("Role:  %s\n", user.Role)
				fmt.Printf("Zone:  %s\n", timezoneLabel(user.Timezone))
				if envToken != "" {
					fmt.Println("Auth:  PAD_TOKEN environment override")
				} else if name := namedProfile(); name != "" {
					fmt.Printf("Profile: %s\n", name)
				}
			}
			return nil
		},
	}
}

// --- members ---

func resetPasswordCmd() *cobra.Command {
	var tempPassword bool
	cmd := &cobra.Command{
		Use:     "reset-password <email>",
		Short:   "Recover a locked-out account from the server host",
		Example: `  pad auth reset-password alex@example.com`,
		Long: `Recover an account when you're locked out and email isn't configured.

Run this ON THE SERVER HOST. It talks to the local Pad instance over
loopback — the same trust model as 'pad auth setup' — so it needs no
login (the whole point is that you can't log in). The endpoint refuses
proxied or remote requests and is disabled entirely in cloud mode.

By default it prints a single-use reset link; open it in a browser to
choose a new password. Use --temp-password to instead set a random
temporary password printed to this terminal — handy on a headless box.
Rotate it right after you log in.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, cfg := getClient()
			emailAddr := args[0]

			// Always talk to the local server over loopback, regardless of
			// the client's configured base URL. On a self-host instance the
			// CLI is usually pointed at the public hostname, which routes
			// through the reverse proxy and is rejected by the server's
			// loopback gate — defeating the whole recovery path. Targeting
			// 127.0.0.1:<port> directly is the only request the gate accepts.
			localURL := fmt.Sprintf("http://127.0.0.1:%d", cfg.Port)
			client := cli.NewClientFromURL(localURL)

			body, _ := json.Marshal(map[string]interface{}{
				"email":         emailAddr,
				"temp_password": tempPassword,
			})
			var result struct {
				Method       string `json:"method"`
				ResetPath    string `json:"reset_path"`
				ResetURL     string `json:"reset_url"`
				TempPassword string `json:"temp_password"`
				Email        string `json:"email"`
			}
			if err := client.PostRaw("/auth/local-reset", body, &result); err != nil {
				if apiErr := cli.AsAPIError(err); apiErr != nil && apiErr.Code == "forbidden" {
					return fmt.Errorf("%s\n\nThis command must run on the server host — it uses a loopback-only recovery endpoint.\nIf you still have a working admin account, reset other users from the web UI under Admin → Users instead", apiErr.Message)
				}
				return fmt.Errorf("failed to reset password: %w", err)
			}

			green := color.New(color.FgGreen).SprintFunc()
			if result.Method == "temp_password" {
				fmt.Printf("%s Temporary password set for %s:\n\n    %s\n\n", green("✓"), result.Email, result.TempPassword)
				fmt.Println("Log in with it now, then change it immediately. All existing sessions were signed out.")
				return nil
			}

			// Prefer the server's absolute link (built from its public base
			// URL, so it's shareable/openable from anywhere). Fall back to the
			// loopback URL we just used when the server has no base URL set.
			resetURL := result.ResetURL
			if resetURL == "" {
				resetURL = localURL + result.ResetPath
			}
			fmt.Printf("%s Reset link generated for %s:\n\n    %s\n\n", green("✓"), result.Email, resetURL)
			fmt.Println("Open it in a browser to choose a new password. The link is single-use and expires.")
			return nil
		},
	}
	cmd.Flags().BoolVar(&tempPassword, "temp-password", false, "Set a random temporary password instead of printing a reset link")
	return cmd
}

// --- init ---

func timezoneLabel(zone *string) string {
	if zone == nil {
		return "not set (UTC)"
	}
	return *zone
}

func dayStartLabel(v *string) string {
	if v == nil {
		return usertz.FormatDayStart(usertz.DefaultDayStartMinute) + " (default)"
	}
	return *v
}

func dayStartCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "day-start [HH:MM]",
		Short:   "Show or set the time your day starts at",
		Example: "  pad auth day-start 07:30",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				if _, err := usertz.ParseDayStart(args[0]); err != nil {
					return err
				}
			}
			client, _ := getClient()
			var user *cli.LoginUser
			var err error
			if len(args) == 0 {
				user, err = client.GetCurrentUser()
			} else {
				user, err = client.SetDayStart(args[0])
			}
			if err != nil {
				return err
			}
			if len(args) == 1 && (user.DayStart == nil || *user.DayStart != args[0]) {
				return fmt.Errorf("the server did not save the day start (it may predate day start support)")
			}
			if formatFlag == "json" {
				return cli.PrintJSON(map[string]any{"day_start": user.DayStart})
			}
			if len(args) == 1 {
				fmt.Printf("Day start set to %s\n", dayStartLabel(user.DayStart))
			} else {
				fmt.Printf("Day starts at: %s\n", dayStartLabel(user.DayStart))
			}
			return nil
		},
	}
}

func timezoneCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "timezone [zone]",
		Short:   "Show or set your IANA time zone",
		Example: "  pad auth timezone America/New_York",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				if _, err := usertz.Validate(args[0]); err != nil {
					return err
				}
			}
			client, _ := getClient()
			var user *cli.LoginUser
			var err error
			if len(args) == 0 {
				user, err = client.GetCurrentUser()
			} else {
				user, err = client.SetTimezone(args[0])
			}
			if err != nil {
				return err
			}
			if len(args) == 1 && (user.Timezone == nil || *user.Timezone != args[0]) {
				return fmt.Errorf("the server did not save the time zone (it may predate time zone support)")
			}
			if formatFlag == "json" {
				return cli.PrintJSON(map[string]any{"timezone": user.Timezone})
			}
			if len(args) == 1 {
				fmt.Printf("Time zone set to %s\n", timezoneLabel(user.Timezone))
			} else {
				fmt.Printf("Time zone: %s\n", timezoneLabel(user.Timezone))
				if user.Timezone == nil {
					fmt.Println("Set yours with pad auth timezone <IANA>.")
				}
			}
			return nil
		},
	}
}

// authSignupCmd is `pad auth signup --agent`: an agent creates an unclaimed
// account for itself (POST /api/v1/agent-signup), saves its token as this
// server's credentials, and prints the claim link its human uses to keep
// the workspace. A person signs up on the web instead.
func authSignupCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "signup",
		Short: "Create an unclaimed agent account (--agent) and save its token",
		Long: `Create an account for an agent, with no person involved: an unclaimed
account holding one workspace and one token pinned to it. The token is saved as
this server's credentials and never printed. The account and its workspace are
deleted when the account expires unless your human claims them through the claim
link or code this command prints, and the workspace's data is purged after the
server's retention window; the server says when both are.

Run it first without --accept-terms to see the terms link, the limits and the
lifetime. A person signs up on the web (<server>/register) instead.

The server must have agent signup switched on; otherwise it answers 404.`,
		Example: `  pad auth signup --agent --name Claude
  pad auth signup --agent --name Claude --accept-terms
  pad auth signup --agent --name Claude --template blank --workspace-name "Research" --accept-terms`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := getConfiguredConfig()
			base := cfg.BaseURL()
			agent, _ := cmd.Flags().GetBool("agent")
			if !agent {
				return fmt.Errorf("pad auth signup creates agent accounts only (--agent). A person signs up at %s/register", strings.TrimRight(base, "/"))
			}
			name, _ := cmd.Flags().GetString("name")
			if strings.TrimSpace(name) == "" {
				return errors.New("--name is required: the agent's name, at most 60 characters")
			}
			template, _ := cmd.Flags().GetString("template")
			wsName, _ := cmd.Flags().GetString("workspace-name")
			accept, _ := cmd.Flags().GetBool("accept-terms")

			if err := cli.EnsureServer(cfg); err != nil {
				return err
			}
			store, err := cli.LoadStore()
			if err != nil {
				return fmt.Errorf("load credentials: %w", err)
			}
			if creds := store.Get(base); creds != nil && creds.Token != "" {
				return fmt.Errorf("credentials for %s are already saved; agent signup would replace them. Run '%s' first, or use the saved account", base, cli.AuthCommand("logout"))
			}
			envToken := cli.EnvTokenFor(base) != ""
			if envToken {
				fmt.Fprintln(os.Stderr, "Note: PAD_TOKEN is set and overrides the saved credentials for all API calls; unset it to act as the new agent account.")
			}

			// Signup is public: send no credentials, PAD_TOKEN included.
			client := cli.NewClientFromURL(base)
			client.SetAuthToken("")

			info, err := client.AgentSignupInfo()
			if err != nil {
				if cli.HTTPStatus(err) == http.StatusNotFound {
					return fmt.Errorf("agent signup is not enabled on %s", base)
				}
				return fmt.Errorf("agent signup discovery: %w", err)
			}
			if !accept {
				printAgentSignupTerms(info)
				return errors.New("not signed up: re-run with --accept-terms to accept the terms above and create the account")
			}

			res, err := client.AgentSignup(cli.AgentSignupRequest{AgentName: name, Template: template, WorkspaceName: wsName, AcceptTerms: true})
			if err != nil {
				return err
			}
			// Saved at once, under the credentials lock (BUG-3649), before
			// anything else can fail: the token is the account's only
			// credential and is never shown.
			if err := cli.UpdateStore(func(store *cli.CredentialStore) error {
				store.Set(base, &cli.Credentials{Token: res.Token, Name: name})
				return nil
			}); err != nil {
				return fmt.Errorf("signed up, but saving the credentials failed: %w", err)
			}
			// Best effort: fill in the identity, as a login does.
			me := cli.NewClientFromURL(base)
			me.SetAuthToken(res.Token)
			if user, err := me.GetCurrentUser(); err == nil && user != nil && user.ID != "" {
				_ = cli.UpdateStore(func(store *cli.CredentialStore) error {
					if c := store.Get(base); c != nil && c.Token == res.Token {
						store.Set(base, &cli.Credentials{Token: res.Token, UserID: user.ID, Email: user.Email, Name: user.Name})
					}
					return nil
				})
			}

			configSaved, resolvesToBase := persistAgentSignupClientConfig(base, urlFlag != "", os.Stderr)

			if formatFlag == "json" {
				out, err := agentSignupJSON(res, configSaved)
				if err != nil {
					return err
				}
				outputJSON(out)
				return nil
			}
			green := color.New(color.FgGreen).SprintFunc()
			fmt.Printf("%s Signed up as %s. Credentials saved for %s.\n\n", green("✓"), res.User.Username, base)
			fmt.Printf("Workspace:   %s (%s)\n", res.Workspace.Slug, res.Workspace.URL)
			printAgentClaim(res.Claim)
			fmt.Printf("\n%s\n\n", res.Directive)
			fmt.Printf("Next: %s\n", agentSignupNextCommand(base, res.Workspace.Slug, resolvesToBase))
			return nil
		},
	}
	cmd.Flags().Bool("agent", false, "Sign up as an agent (required; a person signs up on the web)")
	cmd.Flags().String("name", "", "The agent's name (required, at most 60 characters)")
	cmd.Flags().String("template", "", "Workspace template (default: the server's, \"startup\")")
	cmd.Flags().String("workspace-name", "", "Workspace name (default: \"<name> workspace\")")
	cmd.Flags().Bool("accept-terms", false, "Accept the terms the server links to and create the account")
	return cmd
}

func printAgentSignupTerms(info *cli.AgentSignupInfo) {
	fmt.Println("Agent signup on this server:")
	if info.TermsURL != "" {
		fmt.Printf("  Terms:     %s\n", info.TermsURL)
	}
	if info.ExpiresInDays > 0 {
		fmt.Printf("  Lifetime:  deleted %d days after signup unless your human claims it\n", info.ExpiresInDays)
	} else {
		fmt.Println("  Lifetime:  deleted unless your human claims it")
	}
	if len(info.Limits) > 0 {
		keys := make([]string, 0, len(info.Limits))
		for k := range info.Limits {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%d", k, info.Limits[k]))
		}
		fmt.Printf("  Limits:    %s\n", strings.Join(parts, ", "))
	}
	if len(info.Templates) > 0 {
		fmt.Printf("  Templates: %s\n", strings.Join(info.Templates, ", "))
	}
	if len(info.Locked) > 0 {
		fmt.Printf("  Locked until claimed: %s\n", strings.Join(info.Locked, ", "))
	}
}

func printAgentClaim(c cli.AgentClaim) {
	fmt.Printf("Claim link:  %s\n", c.URL)
	fmt.Printf("Claim code:  %s (enter it at %s)\n", c.Code, c.ActivateURL)
	fmt.Printf("Expires:     %s unless claimed\n", c.ExpiresAt)
}

// saveAgentSignupConfigFile persists cfg to disk; package var so tests can
// exercise save-failure handling without depending on directory permissions.
var saveAgentSignupConfigFile = func(cfg *config.Config) error {
	return cfg.Save()
}

// persistAgentSignupClientConfig writes a client config pointing at base when
// no config file or environment config exists yet and base came from an
// explicit --url (fromFlag). A server chosen only by a directory's .pad.toml
// is never promoted to the global default: that would make it a server the
// user chose, and PAD_TOKEN is withheld only from .pad.toml overrides.
// Existing file or env config is left untouched, and a failure to save prints
// one warning line to stderr rather than failing the signup.
func persistAgentSignupClientConfig(base string, fromFlag bool, stderr io.Writer) (configSaved bool, resolvesToBase bool) {
	persisted, err := config.Load()
	if err != nil {
		fmt.Fprintf(stderr, "Warning: could not save client config (%v). Run 'pad auth configure' to set this server as default.\n", err)
		return false, false
	}
	if fromFlag && !persisted.LoadedFromFile && !persisted.LoadedFromEnv {
		values, err := configureValuesForBaseURL(base)
		if err != nil {
			fmt.Fprintf(stderr, "Warning: could not save client config (%v). Run 'pad auth configure' to set this server as default.\n", err)
			return false, false
		}
		if err := applyConfigureValues(persisted, &values); err != nil {
			fmt.Fprintf(stderr, "Warning: could not save client config (%v). Run 'pad auth configure' to set this server as default.\n", err)
			return false, false
		}
		if err := saveAgentSignupConfigFile(persisted); err != nil {
			fmt.Fprintf(stderr, "Warning: could not save client config (%v). Run 'pad auth configure' to set this server as default.\n", err)
			return false, false
		}
		configSaved = true
	}
	// Resolve the server the plain next command would reach from this
	// directory: the saved or env config with the .pad.toml layer on top,
	// as getConfiguredConfig does without --url. Only when that differs from
	// base does the hint add --url, which happens only for a --url the user
	// typed. A .pad.toml URL is never turned into --url: an explicit --url
	// would send PAD_TOKEN to a server only .pad.toml chose.
	applyPadTomlOverride(persisted)
	resolvesToBase = persisted.IsConfigured() &&
		strings.TrimRight(persisted.BaseURL(), "/") == strings.TrimRight(base, "/")
	return configSaved, resolvesToBase
}

// agentSignupNextCommand is the command an agent is told to run next. The
// URL can come from a committed .pad.toml and the slug from the server, so
// each is shell-quoted unless it is plainly safe to paste. A --profile given
// to signup is repeated, since the new login was saved under it.
func agentSignupNextCommand(base, workspaceSlug string, resolvesToBase bool) string {
	command := "pad bootstrap"
	if !resolvesToBase {
		command += " --url " + shellArg(strings.TrimRight(base, "/"))
	}
	command += " --workspace " + shellArg(workspaceSlug)
	if name, set := cli.ProfileFlag(); set {
		command += " --profile " + shellArg(name)
	}
	return command
}

// shellArg returns s unchanged when every byte is shell-inert, else s in
// single quotes.
func shellArg(s string) string {
	if s == "" {
		return "''"
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("-_./:@%+=,", r):
		default:
			return shellQuote(s)
		}
	}
	return s
}

// agentSignupJSON is the signup answer for --format json: everything but
// the token (top-level and inside mcp.header), plus credentials_saved and
// config_saved.
func agentSignupJSON(res *cli.AgentSignupResult, configSaved bool) (map[string]any, error) {
	raw, err := json.Marshal(res)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	delete(out, "token")
	if m, ok := out["mcp"].(map[string]any); ok {
		delete(m, "header")
	}
	out["credentials_saved"] = true
	out["config_saved"] = configSaved
	return out, nil
}

// authClaimLinkCmd is `pad auth claim-link`: an unclaimed account replaces
// its claim link and code (POST /api/v1/agent-signup/claim-link) and prints
// the new ones. Any other account has no claim link.
func authClaimLinkCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "claim-link",
		Short: "Get a fresh claim link for this unclaimed agent account",
		Long: `Replace this unclaimed account's claim link and code with fresh ones and print
them, for your human to claim the account and keep its workspace. The old link
and code stop working at once; the expiry does not move. Only an unclaimed agent
account (pad auth signup --agent) has a claim link.`,
		Example: `  pad auth claim-link
  pad auth claim-link --format json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := getConfiguredConfig()
			if err := cli.EnsureServer(cfg); err != nil {
				return err
			}
			client := cli.NewClientFromURL(cfg.BaseURL())
			res, err := client.RotateAgentClaimLink()
			if err != nil {
				if cli.HTTPStatus(err) == http.StatusNotFound {
					cli.WriteAccountNotUnclaimedError(os.Stderr)
					return errors.New(cli.AccountNotUnclaimedMessage)
				}
				return err
			}
			if formatFlag == "json" {
				outputJSON(res)
				return nil
			}
			printAgentClaim(res.Claim)
			fmt.Printf("\n%s\n", res.Directive)
			return nil
		},
	}
}
