package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/config"
	"github.com/PerpetualSoftware/pad/internal/models"
)

// sessionCmd groups the local session-registry verbs (register / list /
// prune — TASK-2533, TASK-2767) and the arm/disarm/status consent verbs
// (PLAN-2613 S2, TASK-2617).
func sessionCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "session",
		Short: "Manage this session's pad registry entry and push-arming",
		RunE:  unknownSubcommandRun,
	}
	cmd.AddCommand(
		sessionRegisterCmd(),
		sessionActivityCmd(),
		sessionListCmd(),
		sessionPruneCmd(),
		sessionArmCmd(),
		sessionDisarmCmd(),
		sessionResetCmd(),
		sessionStatusCmd(),
		sessionShouldArmCmd(),
		sessionFirstConnectCmd(),
	)
	return cmd
}

// sessionFirstConnectCmd is `pad session first-connect` (PLAN-2613 S3):
// reports whether this is the session's first connect and marks it done.
// The connect skill uses it only as a fallback when bootstrap's
// start.session_tracked is false, for sessions the server cannot track. Prints
// {"first_connect": bool}. Not hidden from JSON callers but off the main
// help — it is a plumbing verb the connect skill calls, paired with arm.
func sessionFirstConnectCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "first-connect",
		Short:  "Report+mark whether this is the session's first connect (internal; used by /pad:connect)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			first, err := cli.MarkFirstConnect()
			if err != nil {
				return err
			}
			if formatFlag == "json" {
				return cli.PrintJSON(map[string]any{"first_connect": first})
			}
			if first {
				fmt.Println("first-connect")
			} else {
				fmt.Println("reconnect")
			}
			return nil
		},
	}
}

// sessionShouldArmCmd is `pad session should-arm` (PLAN-2613 S3): a quiet
// exit-code gate for the plugin monitor wrapper. Exit 0 means this session
// should announce armed right now (a live explicit arm, or auto_arm with
// no explicit disarm); exit 1 means it should not. It prints nothing, so
// the wrapper can branch on `$?` without parsing. Hidden — it is an
// internal plugin contract, not a user verb (the user surface is
// arm/disarm/status).
//
// This is what makes the monitor-existence gate real (D1): the `always`
// auto-arm monitor runs this once and exits when it returns non-zero, so
// no consent → no stream, and the per-reconnect re-check lets a
// within-session disarm stop the stream on its next reconnect.
func sessionShouldArmCmd() *cobra.Command {
	return &cobra.Command{
		Use:           "should-arm",
		Short:         "Exit 0 if this session should announce armed (internal; used by the plugin monitor)",
		Hidden:        true,
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if cli.ResolveAnnouncedArmed() {
				return nil // exit 0 — should arm
			}
			// Non-zero exit, no output. The sentinel message is silenced.
			return errNotArmed
		},
	}
}

// errNotArmed is the silent sentinel for `pad session should-arm`'s
// exit-1 path — SilenceErrors keeps it off the terminal.
var errNotArmed = fmt.Errorf("not armed")

// sessionRegisterCmd records the CURRENT session in the local session
// registry (~/.pad/sessions/<session_pid>.json — see
// internal/cli/session_registry.go). The plugin runs it on the session's
// first use of Pad (TASK-3970); other harnesses call it from their own hook.
func sessionRegisterCmd() *cobra.Command {
	var agent string
	cmd := &cobra.Command{
		Use:     "register",
		Short:   "Register this session, and the agent it runs as, in the local session registry",
		Example: `  pad session register --agent wren`,
		Long: `Records this session — the harness session process (from $PAD_SESSION_PID,
else $CLAUDE_PID, else this process), its working directory, the agent
name it runs as, and its messaging socket's identity — to
~/.pad/sessions/<session_pid>.json, mode 0600. 'pad session list' reads
the registry back with a liveness verdict per session.

The agent name defaults to what every write is attributed to (.pad.toml
agent_name, else $PAD_AGENT, else the detected runtime); --agent overrides
it, and --agent "" registers an anonymous session. A registered name is
then what this session's writes carry from that point on — the record is
consulted before .pad.toml and the environment (BUG-2882) — so re-registering
under a different name re-attributes the session's later writes with it. An
anonymous registration leaves an environment-declared name in force.

Safe to call from any directory — it does not require a linked workspace
(.pad.toml) — and safe to call more than once per session: each call
overwrites the session's record with a fresh timestamp. Records of
sessions it can see are dead are pruned on the way (see 'pad session
prune').`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cwd, err := os.Getwd()
			if err != nil {
				return fmt.Errorf("get working directory: %w", err)
			}
			cwd = canonicalDir(cwd)
			// An explicit --agent wins verbatim, including the empty string
			// (anonymous). Absent, the session is named the way its writes
			// are.
			if !cmd.Flags().Changed("agent") {
				agent = cli.ResolveAgentName()
			}
			rec, err := cli.RegisterSession(cwd, agent)
			if err != nil {
				return fmt.Errorf("register session: %w", err)
			}
			if formatFlag == "json" {
				return cli.PrintJSON(rec)
			}
			name := rec.Agent
			if name == "" {
				name = "(anonymous)"
			}
			fmt.Printf("Registered session pid %d as %s at %s\n", rec.SessionPID, printableCell(name), rec.Path)
			return nil
		},
	}
	cmd.Flags().StringVar(&agent, "agent", "", "agent name to register as; becomes the name this session's writes carry (default: the current one; \"\" for an anonymous row)")
	return cmd
}

// sessionListCmd is `pad session list` (TASK-2767): the registry read-back,
// one row per registered session with a liveness verdict. Deterministic
// and local: it stats sockets and probes pids, it does not ask the server.
// By default shows sessions that are alive or unknown (a platform that
// cannot probe, or an owner in another PID or mount namespace — BUG-4090); --all
// adds the dead ones a prune would remove.
func sessionListCmd() *cobra.Command {
	var (
		agentFilter string
		cwdFilter   string
		all         bool
	)
	cmd := &cobra.Command{
		Use:     "list",
		Short:   "List registered sessions on this machine with a liveness verdict each",
		Example: `  pad session list`,
		Long: `Reads ~/.pad/sessions and reports each registered session: its owner pid,
the agent it registered as, its working directory, and whether it is
alive right now.

Liveness is decided locally and fails toward honesty: "alive" means every
signal the record carries — its messaging socket, its owner pid, and the
identity captured for each at registration where the platform supplies
one — still checks out; "dead" means one is gone or has been reused by
something else; "unknown" means one could not be examined (a platform
that cannot probe pids, a socket that cannot be stat'ed, or an owner that
this version registered in a different PID or mount namespace from this
reader's, such as a host session read from inside a sandbox or container;
a row registered before this version may still read dead there). A legacy row
(registered before sessions carried an agent name) is judged by its pid
alone: it can say a session exists but not who it is, and it matches no
--agent filter.

Everything a row says about WHO — agent, session id, and (unless
session_pid_verified is true) the owner pid itself — is what the session
declared. On Linux the pid claim is checked against the registering
process's ancestry; a consumer that needs that check reads
session_pid_verified in the JSON.

Deciding whether a NAME is in use from this output (the rule a script
needs, and where it is only as good as its inputs):

  - List WITHOUT --agent (use --cwd to scope), then apply the rule
    yourself: a row with liveness "alive", no legacy/malformed flag, and
    session_pid_verified true, whose agent is the name, means IN USE by
    that session (identify it by session_id, else session_pid).
  - Any "unknown", legacy, or malformed row scoped to the same directory
    is INDETERMINATE, never "not in use" — such a row cannot say who it
    is, so --agent NAME would have hidden it.
  - No matching row means "no registered row", not "nobody": a harness
    that never registers, or whose registration failed, is invisible.
  - Two or more alive rows for one name is ambiguous; do not pick the
    newest — registered_at is each session's own clock.
  - The registry is this OS user's; other users' sessions are not here.
  - The verdict is a sample: a session can register or exit right after.
  - A row's name IS the name the session's writes carry (BUG-2882), and
    it outranks PAD_AGENT and .pad.toml while the row is alive. A plain
    're-register' keeps it; to change it, run 'pad session register
    --agent <name>' — changing PAD_AGENT alone changes nothing.

Newest first. Use --format json for the stable shape.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			records, err := cli.ListSessions()
			if err != nil {
				return err
			}
			var filtered []cli.SessionRecord
			cwdWant := ""
			if cwdFilter != "" {
				cwdWant = canonicalDir(cwdFilter)
			}
			for _, r := range records {
				if !all && r.Liveness == cli.LivenessDead {
					continue
				}
				// A legacy or malformed row has NO agent — not an empty one —
				// so it matches no --agent filter, including --agent "".
				if cmd.Flags().Changed("agent") && (r.Agent != agentFilter || r.Legacy || r.Malformed) {
					continue
				}
				// Directory IDENTITY, not spelling: both sides resolve
				// symlinks so a checkout reached through a link matches its
				// real path. A stored cwd that no longer
				// exists compares by its cleaned spelling.
				if cwdWant != "" && canonicalDir(r.Cwd) != cwdWant {
					continue
				}
				filtered = append(filtered, r)
			}
			if formatFlag == "json" {
				if filtered == nil {
					filtered = []cli.SessionRecord{}
				}
				return cli.PrintJSON(filtered)
			}
			printSessionList(filtered)
			return nil
		},
	}
	cmd.Flags().StringVar(&agentFilter, "agent", "", "only sessions registered as this agent name (\"\" matches anonymous sessions)")
	cmd.Flags().StringVar(&cwdFilter, "cwd", "", "only sessions registered from this directory (symlinks resolved on both sides)")
	cmd.Flags().BoolVar(&all, "all", false, "include dead sessions")
	return cmd
}

func printSessionList(records []cli.SessionRecord) {
	if len(records) == 0 {
		fmt.Println("No registered sessions.")
		return
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "AGENT\tPID\tSTATE\tCWD\tREGISTERED")
	for _, r := range records {
		agent := r.Agent
		if agent == "" {
			agent = "-"
		}
		state := string(r.Liveness)
		switch {
		case r.Malformed:
			state += " (malformed)"
		case r.Legacy:
			state += " (legacy)"
		case !r.SessionPIDVerified:
			state += " (unverified pid)"
		}
		fmt.Fprintf(tw, "%s\t%d\t%s\t%s\t%s\n", printableCell(agent), r.SessionPID, state, printableCell(r.Cwd), printableCell(r.RegisteredAt))
	}
	tw.Flush()
}

// canonicalDir resolves a directory to its real, absolute, cleaned path
// when it exists (symlinks followed), and to its cleaned absolute
// spelling otherwise — so registration and --cwd compare directory
// identity rather than the string a shell happened to use.
func canonicalDir(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(real)
	}
	return filepath.Clean(abs)
}

// printableCell makes a self-declared value safe for the terminal table:
// every non-printable rune (newline, carriage return, ESC, ...) becomes
// '?', so a hostile agent name or directory cannot forge a row or drive
// the terminal. Replaced, not dropped, so the value is
// visibly odd rather than silently shortened. JSON output is untouched —
// encoding/json escapes on its own.
func printableCell(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsPrint(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte('?')
		}
	}
	return b.String()
}

// sessionPruneCmd is `pad session prune` (TASK-2767): removes the records
// of dead sessions. Alive records are never touched. Unknown ones — a
// platform that cannot probe pids, an owner in another PID or mount namespace
// (BUG-4090), or a malformed file — are removed only
// under an explicit --older-than bound, because "cannot tell" is not
// "dead" and deleting on it would empty a live registry on such a platform.
func sessionPruneCmd() *cobra.Command {
	var olderThan time.Duration
	cmd := &cobra.Command{
		Use:     "prune",
		Short:   "Remove dead sessions' records from the local session registry",
		Example: `  pad session prune --older-than 72h`,
		Long: `Deletes registry records whose session is dead, with each one's chat-seen
log (~/.pad/chat-seen/<pid>.log and .log.1) and chat cursor
(~/.pad/chat-cursor/<worker id>.json). Never deletes a record it can
see is alive.

Records whose liveness is unknown (this platform cannot probe the owner,
this version registered the owner in a different PID or mount namespace
from this reader's, or the file is malformed) are kept unless --older-than
is given, in which
case those older than the bound are deleted too — live or not, since
unknown means exactly that; it is the only way such a registry ever
shrinks, and an explicit choice for that reason.

'pad session register' already prunes the records it can see are dead on
every call; this verb is for the unknown ones and for cleaning up
without registering.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			rep, err := cli.PruneSessions(olderThan, time.Now())
			if err != nil {
				return err
			}
			if formatFlag == "json" {
				if rep.Removed == nil {
					rep.Removed = []cli.SessionRecord{}
				}
				return cli.PrintJSON(rep)
			}
			fmt.Printf("Pruned %d dead", rep.DeadRemoved)
			if olderThan > 0 {
				fmt.Printf(" and %d unknown older than %s", rep.UnknownRemoved, olderThan)
			}
			fmt.Printf("; kept %d.\n", rep.Kept)
			return nil
		},
	}
	cmd.Flags().DurationVar(&olderThan, "older-than", 0, "also remove unknown-liveness records older than this (e.g. 72h)")
	return cmd
}

// sessionArmCmd is `pad session arm` (PLAN-2613 S2, TASK-2617): the
// explicit in-session consent verb. It declares that THIS session accepts
// `pad push` notifications by writing the local arm-state file
// (internal/cli/session_arm_state.go) that a monitor reads to decide
// whether the stream it opens announces armed=true.
//
// Idempotent (D7): re-running it just refreshes the file. The effect
// reaches the server the next time this session's stream connects, since
// arming is declared at connect (the server bit from S1 is the delivery
// authority, D3); a monitor already streaming before the arm re-reads on
// its next reconnect — mid-session re-arm of a live monitor is the S3
// lockfile's job, not this verb's.
func sessionArmCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "arm",
		Short:   "Declare that this session accepts pad push notifications",
		Example: `  pad session arm`,
		Long: `Arm this session: declare consent to receive 'pad push' notifications.

Writes a local, session-scoped arm-state file. A push monitor for this
session announces armed=true to the server on its next stream connect,
and only armed sessions receive pushes (the consent gate). Run
'pad session disarm' to withdraw consent, or 'pad session status' to see
the current state.

Re-running 'pad session arm' creates a new arm generation and ends chat
direction. To accept chat instructions again, the user must re-run
'pad chat arm --accept-instructions'.

Arming is per-session and transient. To opt a whole REPOSITORY in without
arming each session by hand, set 'push.auto_arm = true' under a [push]
table in the repo's .pad.toml (a deliberate, committed choice).

A headless session (no messaging socket) is identified by CLAUDE_PID or
PAD_SESSION_PID, exactly as for 'pad session disarm'; with neither set this
command exits non-zero.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := cli.WriteArmState()
			if err != nil {
				return err
			}
			// Read the state back rather than assume it: where the session's
			// owner cannot be verified the arm cannot take effect (BUG-2771),
			// and where it is already dead the file is gone (BUG-3227).
			// Saying "armed" in either case is the lie this verb must not tell.
			state, err := cli.VerifyArmStateHeld()
			if err != nil {
				return err
			}
			if formatFlag == "json" {
				return cli.PrintJSON(map[string]any{
					"armed":       state == cli.LocalArmOn,
					"local_state": localArmStateString(state),
					"path":        path,
				})
			}
			if state == cli.LocalArmUnverifiable {
				fmt.Println("NOT armed: this session cannot be verified from here (this platform, or another namespace), so a local arm cannot take effect.")
				fmt.Println("Use 'push.auto_arm = true' in the repo's .pad.toml instead; 'pad session reset' removes the file just written.")
				return nil
			}
			fmt.Println("Armed this session — it will accept pad push notifications.")
			fmt.Println("Takes effect when the session's push monitor next connects.")
			fmt.Println("Run 'pad session disarm' to withdraw, or 'pad session status' to check.")
			return nil
		},
	}
}

var clearSessionChatDirection = cli.ClearChatDirection

// sessionDisarmCmd is `pad session disarm` (PLAN-2613 S3, TASK-2618): the
// withdrawal verb. It writes a session-scoped explicit-OFF marker (NOT a
// file removal), so the session stops accepting pushes for its remaining
// life EVEN in an auto_arm=true repo — the disconnect verb must not be a
// lie there. The marker dies with the session (same liveness as an arm),
// so across sessions auto_arm remains the standing contract; permanent-off
// is a .pad.toml edit. Idempotent.
func sessionDisarmCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "disarm",
		Short:   "Withdraw this session's consent to pad push notifications",
		Example: `  pad session disarm`,
		Long: `Disarm this session: stop accepting 'pad push' notifications for the
rest of this session.

This holds even when the repository opted in via .pad.toml
'push.auto_arm = true' — the disconnect is session-scoped and wins for this
session. It does NOT revoke the repo's standing consent: a NEW session in
an auto_arm repo arms again. To turn auto-arm off permanently, remove
'push.auto_arm' from .pad.toml (the same deliberate edit that turned it on).

Without a messaging socket (a headless session), the disarm is tied to the
session's process, which the harness names: Claude Code exports CLAUDE_PID,
and any other harness or shell can set PAD_SESSION_PID to the pid of the
long-lived session process. With neither set, this command exits non-zero
rather than report a disarm that would expire the moment it returns. Where
the session's process cannot be checked at all (headless on Windows), the
disarm is kept for the directory until 'pad session reset'.

Idempotent.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			clearErr := clearSessionChatDirection()
			path, err := cli.WriteDisarmState()
			if err != nil {
				return err
			}
			// A disarm that did not survive its own read-back never held:
			// auto_arm is deciding again (BUG-3227). Refuse loudly.
			if _, err := cli.VerifyArmStateHeld(); err != nil {
				return err
			}
			if clearErr != nil {
				return fmt.Errorf("session disarmed; %w", clearErr)
			}
			// Whether auto_arm would otherwise re-arm THIS session tells the
			// user if the disarm actually changed anything visible.
			autoArm := cli.ResolveAutoArmFromDisk().Armed
			if formatFlag == "json" {
				return cli.PrintJSON(map[string]any{
					"armed":              false,
					"disarmed":           true,
					"path":               path,
					"auto_arm_would_arm": autoArm,
				})
			}
			fmt.Println("Disarmed this session — it no longer accepts pad push notifications.")
			if cli.SessionArmState() == cli.LocalArmUnverifiable {
				// The file is kept rather than reaped (BUG-2771), so here the
				// disarm outlives the session: say so and name the way out.
				fmt.Println("(This session cannot be verified from here (this platform, or another namespace), so the disarm stays in force for this directory until 'pad session reset'.)")
			} else if autoArm {
				fmt.Println("(This repo has push.auto_arm=true; a NEW session will arm again. Remove it from .pad.toml to stop that.)")
			}
			return nil
		},
	}
}

// sessionResetCmd is `pad session reset` (BUG-2771): remove this session's
// arm-state file outright, so auto_arm decides again. Arm and disarm both
// WRITE the file; before BUG-2771 a file whose owner could not be verified
// was reaped on the next read, and there was no need for a verb that
// removes one. Now such a file is kept (reaping it forgot a disarm), so it
// needs an explicit way out. Idempotent.
func sessionResetCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "reset",
		Short:   "Remove this session's local arm/disarm override so auto_arm decides",
		Example: `  pad session reset`,
		Long: `Remove this session's local arm-state file, so the repository's
.pad.toml 'push.auto_arm' decides whether this session accepts pushes.

Needed mainly where a session cannot be verified (a headless session on
Windows): there a local arm or disarm is kept rather than expiring with the
session, and stays in force for the directory until reset.

Idempotent.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			clearErr := clearSessionChatDirection()
			removed, path, err := cli.RemoveArmState()
			if err != nil {
				return err
			}
			if clearErr != nil {
				return fmt.Errorf("session reset; %w", clearErr)
			}
			if formatFlag == "json" {
				return cli.PrintJSON(map[string]any{
					"removed": removed,
					"path":    path,
				})
			}
			if removed {
				fmt.Println("Removed this session's local arm/disarm override; auto_arm decides again.")
			} else {
				fmt.Println("No local arm/disarm override to remove.")
			}
			return nil
		},
	}
}

// sessionStatusJSON is the JSON shape of `pad session status` (a stable
// contract S4's composer and other tooling can read).
type sessionStatusJSON struct {
	ChatDirection bool   `json:"chat_direction"`
	Workspace     string `json:"workspace,omitempty"`
	// LocalState is THIS session's tri-state local override (PLAN-2613 S3):
	// "armed" (explicit `pad session arm`), "disarmed" (explicit `pad
	// session disarm`, which beats auto_arm for this session), "none"
	// (no live override — auto_arm decides), "error" (a file that cannot
	// be read — fails closed), or "unverifiable" (a file whose session
	// cannot be verified from here (this platform, or another namespace) — fails closed and is kept until
	// `pad session reset`, BUG-2771). It reflects intent on this machine,
	// not server state.
	LocalState string `json:"local_state"`
	// LocalArmed is the boolean shorthand: LocalState == "armed". Retained
	// for a simple read; LocalState carries the full tri-state.
	LocalArmed bool `json:"local_armed"`
	// AutoArm is the resolved .pad.toml + per-user config decision (the
	// auto path).
	AutoArm     bool `json:"auto_arm"`
	AutoArmRepo bool `json:"auto_arm_repo"`
	AutoArmVeto bool `json:"auto_arm_user_veto"`
	// AutoArmConfigError is true when the per-user config.toml exists but
	// couldn't be read; auto-arm then resolves off (fail closed) and this
	// says so, so the off state reads as "couldn't confirm" rather than
	// "not opted in".
	AutoArmConfigError bool `json:"auto_arm_config_error"`
	// Announced is what a stream this session opens now would declare
	// (ResolveAnnouncedArmed): a live explicit local override wins (armed
	// arms, disarmed does not), otherwise auto_arm decides.
	Announced bool `json:"announced_armed"`
	// ServerReachable reports whether the server answered; when false the
	// session counts are unknown, not zero.
	ServerReachable bool `json:"server_reachable"`
	Connected       int  `json:"connected_sessions"`
	Accepting       int  `json:"accepting_sessions"`
}

// sessionStatusCmd is `pad session status` (PLAN-2613 S2, TASK-2617):
// reports this session's arming — the resolved local/auto decision and
// what a stream would announce — plus the server's own view of how many
// of the user's sessions are connected and accepting pushes.
//
// Deliberately resilient: an unreachable server degrades the session
// counts to "unknown" rather than failing the command, because the local
// arm/config half is still worth reporting when padd is down.
func sessionStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "status",
		Short:   "Show this session's push-arming state and the server's session view",
		Example: `  pad session status`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			decision := cli.ResolveAutoArmFromDisk()
			localState := cli.SessionArmState()

			st := sessionStatusJSON{
				ChatDirection:      cli.ChatDirectionOn(),
				LocalState:         localArmStateString(localState),
				LocalArmed:         localState == cli.LocalArmOn,
				AutoArm:            decision.Armed,
				AutoArmRepo:        decision.RepoAutoArm,
				AutoArmVeto:        decision.UserVeto,
				AutoArmConfigError: decision.ConfigUnreadable,
				Announced:          cli.ResolveAnnouncedArmed(),
			}
			if ws, err := cli.DetectWorkspace(workspaceFlag); err == nil {
				st.Workspace = ws
			}

			// Server view — best effort. Build the client without
			// getClient()'s os.Exit-on-failure so a down server degrades
			// gracefully (see this command's doc comment).
			if counts, ok := serverSessionCounts(); ok {
				st.ServerReachable = true
				st.Connected = counts.connected
				st.Accepting = counts.accepting
			}

			if formatFlag == "json" {
				return cli.PrintJSON(st)
			}
			printSessionStatus(st)
			return nil
		},
	}
}

type sessionCounts struct{ connected, accepting int }

// serverSessionCounts fetches the caller's live sessions from the server,
// returning ok=false (not an error) when the server can't be reached or
// the client isn't configured — the caller reports "unknown", never a
// misleading zero.
func serverSessionCounts() (sessionCounts, bool) {
	cfg, err := config.Load()
	if err != nil {
		return sessionCounts{}, false
	}
	// Resolve the target server exactly as the client entry points do: an
	// explicit --url wins (and promotes Mode to remote), otherwise the
	// directory's .pad.toml `url` override applies. Without this, status
	// would query the global config's server while the monitor connects to
	// the repo's, and `--url B` would be ignored entirely.
	if urlFlag != "" {
		cfg.URL = urlFlag
		cfg.LoadedFromFlags = true
		if cfg.Mode == "" || cfg.Mode == config.ModeLocal {
			cfg.Mode = config.ModeRemote
		}
	}
	applyPadTomlOverride(cfg) // no-op when --url set (LoadedFromFlags)
	if !cfg.IsConfigured() {
		return sessionCounts{}, false
	}
	if err := cli.EnsureServer(cfg); err != nil {
		return sessionCounts{}, false
	}
	client := cli.NewClientFromURL(cfg.BaseURL())
	resp, err := client.ListSessions()
	if err != nil || resp == nil {
		return sessionCounts{}, false
	}
	var counts sessionCounts
	counts.connected = resp.Count
	for _, s := range resp.Sessions {
		if s.Armed {
			counts.accepting++
		}
	}
	return counts, true
}

// localArmStateString maps the tri-state to the stable JSON token.
func localArmStateString(s cli.LocalArmState) string {
	switch s {
	case cli.LocalArmOn:
		return "armed"
	case cli.LocalArmOff:
		return "disarmed"
	case cli.LocalArmError:
		return "error"
	case cli.LocalArmUnverifiable:
		return "unverifiable"
	default:
		return "none"
	}
}

func printSessionStatus(st sessionStatusJSON) {
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	ws := st.Workspace
	if ws == "" {
		ws = "(not linked)"
	}
	fmt.Fprintf(tw, "Workspace:\t%s\n", ws)

	local := "none (no explicit arm/disarm this session)"
	switch st.LocalState {
	case "armed":
		local = "armed (pad session arm)"
	case "disarmed":
		local = "disarmed (pad session disarm) — wins for this session"
	case "error":
		local = "unreadable local state — failing closed (run pad session arm to reset)"
	case "unverifiable":
		local = "cannot verify this session from here (this platform, or another namespace) — failing closed; local arm/disarm cannot take effect here (use .pad.toml push.auto_arm; pad session reset clears this file)"
	}
	fmt.Fprintf(tw, "Local state:\t%s\n", local)
	fmt.Fprintf(tw, "Chat direction:\t%t\n", st.ChatDirection)

	auto := "off"
	switch {
	case st.AutoArm:
		auto = "on (.pad.toml push.auto_arm)"
	case st.AutoArmConfigError:
		auto = "off (user config unreadable — failing closed)"
	case st.AutoArmVeto:
		auto = "off (vetoed by per-user config)"
	}
	fmt.Fprintf(tw, "Auto-arm:\t%s\n", auto)

	announced := "no — this session will NOT receive pushes"
	if st.Announced {
		announced = "yes — this session declares consent on connect"
	}
	fmt.Fprintf(tw, "Announced:\t%s\n", announced)

	// The honest tri-state note: an explicit disarm in
	// an auto_arm repo holds only for this session.
	if st.LocalState == "disarmed" && st.AutoArm {
		fmt.Fprintf(tw, "Note:\tdisarmed this session; auto_arm will re-arm the next session\n")
	}

	if st.ServerReachable {
		fmt.Fprintf(tw, "Server sees:\t%d connected, %d accepting pushes\n", st.Connected, st.Accepting)
	} else {
		fmt.Fprintf(tw, "Server sees:\t(unreachable — session counts unknown)\n")
	}
	tw.Flush()
}

const sessionActivityDefaultResolutionTimeout = 500 * time.Millisecond

var sessionActivityTimeout = models.SessionActivityReportBound
var sessionActivityResolutionTimeout = sessionActivityDefaultResolutionTimeout

var sessionActivityBody = reportSessionActivity
var sessionActivitySpawn = spawnSessionActivity
var sessionActivityResolveIdentity = func() (agent, worker string) {
	// Match synchronous requests, including their best-effort handling of
	// registry and configuration errors.
	return cli.ResolveAgentName(), cli.ResolveWorkerID()
}

func reportSessionActivity(ctx context.Context, state, at, agent, worker, lease string) {
	// Avoid getClient/getConfiguredConfig: they can start a server, prompt,
	// or exit nonzero. Hooks silently tolerate configuration failures too.
	cfg, err := config.Load()
	if err != nil {
		return
	}
	if urlFlag != "" {
		cfg.URL = urlFlag
		cfg.LoadedFromFlags = true
	}
	applyPadTomlOverride(cfg)
	// The child no longer has the harness in its ancestry. Never resolve its
	// identity again, even when the parent passed empty values.
	client := cli.NewClientFromURLWithAgentName(cfg.BaseURL(), agent)
	if !models.ValidWorkerID(worker) {
		worker = ""
	}
	_ = client.SetWorkerID(worker)
	_ = client.SetSessionActivity(ctx, state, at, lease)
}

func spawnSessionActivity(state, at, agent, worker, lease string) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer null.Close()
	args := []string{"session", "activity", state, "--detached-at", at,
		"--detached-agent", agent, "--detached-worker", worker, "--detached-lease", lease}
	if urlFlag != "" {
		args = append(args, "--url", urlFlag)
	}
	// As typed, an unusable name included: without it the child would report
	// under PAD_TOKEN or the default login instead of not at all.
	if name, set := cli.ProfileFlag(); set {
		args = append(args, "--profile", name)
	}
	cmd := exec.Command(executable, args...)
	cmd.SysProcAttr = sessionActivityProcessAttrs()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = null, null, null
	// A nil Env inherits credentials; identity is passed explicitly above.
	if err := cmd.Start(); err != nil {
		return err
	}
	// Never Wait: even an unreachable server must not delay the hook parent.
	return cmd.Process.Release()
}

// sessionActivityCmd is hook plumbing: no prompting, server startup or output.
// A missed activity update must never fail a Claude Code hook.
func sessionActivityCmd() *cobra.Command {
	var detachedAt, detachedAgent, detachedWorker, detachedLease string
	var heartbeat bool
	cmd := &cobra.Command{
		Use:           "activity <busy|idle>",
		Short:         "Report this worker's activity (best effort, for hooks)",
		Example:       "  pad session activity busy\n  pad session activity idle",
		Args:          cobra.ArbitraryArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		// Override the root's --format validation: this hook has no formatted
		// output, and even an invalid format must not fail a Claude Code hook.
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error { return nil },
		Run: func(cmd *cobra.Command, args []string) {
			at := time.Now().UTC().Format(time.RFC3339Nano)
			if len(args) != 1 || (args[0] != "busy" && args[0] != "idle") {
				return
			}
			if heartbeat && args[0] != "busy" {
				return
			}
			if !cmd.Flags().Changed("detached-at") {
				// Resolve while the harness is still our ancestor, under a separate
				// short deadline. If local resolution blocks, spawn without identity
				// rather than block the prompt; the child must not try again.
				ctx, cancel := context.WithTimeout(cmd.Context(), sessionActivityResolutionTimeout)
				defer cancel()
				type identity struct{ agent, worker string }
				resolved := make(chan identity, 1)
				resolve := sessionActivityResolveIdentity
				go func() {
					agent, worker := resolve()
					resolved <- identity{agent, worker}
				}()
				var id identity
				select {
				case id = <-resolved:
				case <-ctx.Done():
				}
				if heartbeat && !cli.ClaimActivityHeartbeat(id.worker) {
					return
				}
				lease := ""
				if os.Getenv("PAD_ACTIVITY_LEASE") == "short" {
					lease = "short"
				}
				_ = sessionActivitySpawn(args[0], at, id.agent, id.worker, lease)
				return
			}
			if _, err := time.Parse(time.RFC3339Nano, detachedAt); err != nil {
				return
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), sessionActivityTimeout)
			defer cancel()
			done := make(chan struct{})
			go func() {
				sessionActivityBody(ctx, args[0], detachedAt, detachedAgent, detachedWorker, detachedLease)
				close(done)
			}()
			// Configuration and credentials can block before
			// HTTP starts. Return even if the body cannot observe cancellation;
			// the background child then exits, releasing any process-held locks.
			select {
			case <-done:
			case <-ctx.Done():
			}
		},
	}
	cmd.Flags().BoolVar(&heartbeat, "heartbeat", false, "throttled tool-call heartbeat for hooks")
	cmd.Flags().StringVar(&detachedLease, "detached-lease", "", "Previously resolved activity lease")
	_ = cmd.Flags().MarkHidden("detached-lease")
	cmd.Flags().StringVar(&detachedAt, "detached-at", "", "Send a previously timestamped activity report in this process")
	_ = cmd.Flags().MarkHidden("detached-at")
	cmd.Flags().StringVar(&detachedAgent, "detached-agent", "", "Previously resolved agent name")
	_ = cmd.Flags().MarkHidden("detached-agent")
	cmd.Flags().StringVar(&detachedWorker, "detached-worker", "", "Previously resolved worker id")
	_ = cmd.Flags().MarkHidden("detached-worker")
	// Flag parsing precedes Run too. Swallow its errors here so the root's
	// flag-error handler cannot print usage or make the hook exit nonzero.
	cmd.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error { return nil })
	return cmd
}
