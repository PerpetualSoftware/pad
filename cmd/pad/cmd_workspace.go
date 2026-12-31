package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/fatih/color"
	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/collections"
	"github.com/PerpetualSoftware/pad/internal/config"
	"github.com/PerpetualSoftware/pad/internal/server"

	"github.com/PerpetualSoftware/pad/internal/models"
	"golang.org/x/term"
)

func storageCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "storage",
		Short:   "Show workspace storage usage and effective limit",
		Example: `  pad workspace storage`,
		Long: `Print the workspace's current attachment storage usage versus the
effective limit for the workspace owner's plan.

The effective limit follows the resolution chain:
  1. Per-user storage_bytes override (admin-set)
  2. Platform plan_limits_<plan>_storage_bytes setting
  3. Hardcoded plan default (free=100MB, pro=1GB)

On Pro the limit is one pool for the owner's whole account: usage sums every
workspace they own, including soft-deleted ones until they are purged. On Free
it is per workspace. On Pad Cloud an upload that would pass the limit is
refused; existing files stay available, and deleting files frees space.
Recently deleted files are kept for a while so they can be restored, and an
upload is also refused while they use too much storage (the refusal says when
there will be room). A limit of "unlimited" indicates no enforced cap
(self-hosted / workspaces with no owner).`,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()

			raw, err := client.RawGet("/workspaces/" + url.PathEscape(ws) + "/storage/usage")
			if err != nil {
				return err
			}

			if formatFlag == "json" {
				fmt.Println(string(raw))
				return nil
			}

			var resp struct {
				UsedBytes      int64  `json:"used_bytes"`
				LimitBytes     int64  `json:"limit_bytes"`
				Plan           string `json:"plan"`
				OverrideActive bool   `json:"override_active"`
				Scope          string `json:"scope"`
			}
			if err := json.Unmarshal(raw, &resp); err != nil {
				return fmt.Errorf("decode storage usage: %w", err)
			}

			used := humanBytes(resp.UsedBytes)
			if resp.LimitBytes < 0 {
				fmt.Printf("%s used (unlimited)\n", used)
			} else {
				pct := 0.0
				if resp.LimitBytes > 0 {
					pct = float64(resp.UsedBytes) / float64(resp.LimitBytes) * 100
				}
				fmt.Printf("%s used of %s (%.1f%%)\n", used, humanBytes(resp.LimitBytes), pct)
			}
			plan := resp.Plan
			if plan == "" {
				plan = "(none)"
			}
			suffix := ""
			if resp.OverrideActive {
				suffix = " — admin override active"
			}
			fmt.Printf("Plan: %s%s\n", plan, suffix)
			if resp.Scope == "account" {
				fmt.Println("Usage is across every workspace the owner owns, including workspaces in the restore window until they're permanently deleted.")
			}

			return nil
		},
	}
	return cmd
}

func membersCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "members",
		Short:   "List workspace members",
		Example: `  pad workspace members`,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()

			var result struct {
				Members     json.RawMessage `json:"members"`
				Invitations json.RawMessage `json:"invitations"`
			}
			raw, err := client.RawGet("/workspaces/" + url.PathEscape(ws) + "/members")
			if err != nil {
				return err
			}
			if err := json.Unmarshal(raw, &result); err != nil {
				return err
			}

			if formatFlag == "json" {
				fmt.Println(string(raw))
				return nil
			}

			var members []struct {
				UserName  string `json:"user_name"`
				UserEmail string `json:"user_email"`
				Role      string `json:"role"`
			}
			json.Unmarshal(result.Members, &members)

			if len(members) == 0 {
				fmt.Println("No members (workspace has no users yet)")
				return nil
			}

			var invitations []struct {
				Email string `json:"email"`
				Role  string `json:"role"`
				Code  string `json:"code"`
			}

			if formatFlag == "markdown" {
				rows := make([][]string, 0, len(members))
				for _, m := range members {
					rows = append(rows, []string{m.UserName, m.UserEmail, m.Role})
				}
				cli.RenderMarkdownTable(os.Stdout, []string{"Name", "Email", "Role"}, rows)

				json.Unmarshal(result.Invitations, &invitations)
				if len(invitations) > 0 {
					fmt.Println()
					fmt.Println("## Pending invitations")
					fmt.Println()
					inviteRows := make([][]string, 0, len(invitations))
					for _, inv := range invitations {
						inviteRows = append(inviteRows, []string{inv.Email, inv.Role, inv.Code})
					}
					cli.RenderMarkdownTable(os.Stdout,
						[]string{"Email", "Role", "Join code"}, inviteRows)
				}
				return nil
			}

			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "NAME\tEMAIL\tROLE")
			for _, m := range members {
				fmt.Fprintf(w, "%s\t%s\t%s\n", m.UserName, m.UserEmail, m.Role)
			}
			w.Flush()

			json.Unmarshal(result.Invitations, &invitations)

			if len(invitations) > 0 {
				fmt.Println()
				fmt.Println("Pending invitations:")
				for _, inv := range invitations {
					fmt.Printf("  %s (%s) — join code: %s\n", inv.Email, inv.Role, inv.Code)
				}
			}

			return nil
		},
	}
	return cmd
}

func inviteCmd() *cobra.Command {
	var roleFlag string

	cmd := &cobra.Command{
		Use:     "invite <email>",
		Short:   "Invite a user to the workspace",
		Example: `  pad workspace invite alex@example.com --role editor`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()
			email := args[0]

			var result map[string]interface{}
			raw, err := json.Marshal(map[string]string{
				"email": email,
				"role":  roleFlag,
			})
			if err != nil {
				return err
			}
			if err := client.PostRaw("/workspaces/"+url.PathEscape(ws)+"/members/invite", raw, &result); err != nil {
				// TASK-788: emit structured marker so MCP stdio classifier
				// can surface ErrPlanLimitExceeded instead of ErrServerError.
				if apiErr := cli.AsAPIError(err); apiErr != nil {
					if apiErr.AsPlanLimit() != nil {
						cli.WritePlanLimitError(os.Stderr, apiErr)
						return fmt.Errorf("invite blocked: plan limit reached")
					}
				}
				return err
			}

			// TASK-5078: the server's result, verbatim: {invited, code, email,
			// role, join_url?}. A plan-limit refusal above stays on stderr.
			if formatFlag == "json" {
				if result == nil {
					result = map[string]interface{}{}
				}
				return cli.PrintJSON(result)
			}

			green := color.New(color.FgGreen).SprintFunc()

			// A server before BUG-2136 still adds an existing account directly.
			if added, ok := result["added"].(bool); ok && added {
				name, _ := result["name"].(string)
				role, _ := result["role"].(string)
				fmt.Printf("%s Added %s (%s) as %s\n", green("✓"), name, email, role)
			} else {
				role, _ := result["role"].(string)
				fmt.Printf("%s Invited %s (%s): pending until they accept\n", green("✓"), email, role)
				fmt.Printf("  They will see it in Pad (the + menu), or with: pad workspace invitations\n")
				if joinURL, ok := result["join_url"].(string); ok && joinURL != "" {
					fmt.Printf("  Share this link: %s\n", joinURL)
				} else {
					code, _ := result["code"].(string)
					fmt.Printf("  Join code: %s\n", code)
					fmt.Printf("  They can accept with: pad workspace join %s\n", code)
				}
			}

			return nil
		},
	}
	cmd.Flags().StringVar(&roleFlag, "role", "editor", "role for the invited user (owner, editor, viewer)")
	return cmd
}

func joinCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "join <code>",
		Short:   "Accept a workspace invitation",
		Example: `  pad workspace join <code>`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			code := args[0]

			var result map[string]interface{}
			if err := client.PostRaw("/invitations/"+url.PathEscape(code)+"/accept", nil, &result); err != nil {
				return fmt.Errorf("failed to accept invitation: %w", err)
			}
			if formatFlag == "json" {
				if result == nil {
					result = map[string]interface{}{}
				}
				return cli.PrintJSON(result)
			}

			green := color.New(color.FgGreen).SprintFunc()
			role, _ := result["role"].(string)
			fmt.Printf("%s Joined workspace as %s\n", green("✓"), role)
			return nil
		},
	}
}

// myInvitationsCmd lists the pending invitations addressed to the signed-in
// account (BUG-2136): what an invitee answers with accept or decline.
func myInvitationsCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "invitations",
		Short:   "List workspace invitations waiting for your answer",
		Example: `  pad workspace invitations`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			invs, verified, err := client.ListMyInvitations()
			if err != nil {
				return err
			}
			if formatFlag == "json" {
				return cli.PrintJSON(map[string]any{"invitations": invs, "email_verified": verified})
			}
			if !verified {
				fmt.Println("Your email address is not verified, so no invitations are listed. Verify it, or use the link in the invitation email.")
				return nil
			}
			if len(invs) == 0 {
				fmt.Println("No pending invitations.")
				return nil
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tWORKSPACE\tROLE\tINVITED BY")
			for _, inv := range invs {
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", inv.ID, inv.WorkspaceName, inv.Role, inv.InvitedByName)
			}
			w.Flush()
			fmt.Println("\nAnswer with: pad workspace accept <id>  or  pad workspace decline <id>")
			return nil
		},
	}
}

func acceptInvitationCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "accept <invitation-id>",
		Short:   "Accept a workspace invitation from pad workspace invitations",
		Example: `  pad workspace accept <invitation-id>`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			result, err := client.AcceptMyInvitation(args[0])
			if err != nil {
				return fmt.Errorf("failed to accept invitation: %w", err)
			}
			if formatFlag == "json" {
				if result == nil {
					result = map[string]any{}
				}
				return cli.PrintJSON(result)
			}
			role, _ := result["role"].(string)
			slug, _ := result["workspace_slug"].(string)
			green := color.New(color.FgGreen).SprintFunc()
			fmt.Printf("%s Joined %s as %s\n", green("✓"), slug, role)
			return nil
		},
	}
}

func declineInvitationCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "decline <invitation-id>",
		Short:   "Decline a workspace invitation from pad workspace invitations",
		Example: `  pad workspace decline <invitation-id>`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			if err := client.DeclineMyInvitation(args[0]); err != nil {
				return fmt.Errorf("failed to decline invitation: %w", err)
			}
			if formatFlag == "json" {
				return cli.PrintJSON(map[string]any{"id": args[0], "declined": true})
			}
			fmt.Println("Invitation declined.")
			return nil
		},
	}
}

func workspaceRenameCmd() *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:     "rename <workspace> <new_slug>",
		Short:   "Rename a workspace and keep its previous links working",
		Example: "  pad workspace rename mobile-app new-mobile-app --name 'Mobile App'",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			input := models.WorkspaceRename{ExpectedSlug: args[0], Slug: args[1]}
			if cmd.Flags().Changed("name") {
				input.Name = &name
			}
			ws, err := client.RenameWorkspace(input)
			if err != nil {
				return err
			}
			if formatFlag == "json" {
				return cli.PrintJSON(ws)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Workspace %q now uses %s. Previous links still work.\n", ws.Name, ws.Slug)
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "New workspace display name")
	return cmd
}

// workspaceRestoreCmd un-soft-deletes a workspace by slug, provided it is
// still inside the restore window (28 days by default, owner-only server-side).
func workspaceRestoreCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "restore <slug>",
		Short:   "Restore a soft-deleted workspace within the restore window",
		Example: `  pad workspace restore mobile-app`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			slug := args[0]

			ws, err := client.RestoreWorkspace(slug)
			if err != nil {
				return err
			}

			if formatFlag == "json" {
				return cli.PrintJSON(ws)
			}

			green := color.New(color.FgGreen).SprintFunc()
			fmt.Printf("%s Restored workspace %s (%s)\n", green("✓"), ws.Name, ws.Slug)
			return nil
		},
	}
}

// workspaceDeletedCmd lists the caller's soft-deleted workspaces that are
// still restorable — i.e. not yet past the purge window — along with the
// days remaining before each is permanently purged.
func workspaceDeletedCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "deleted",
		Short:   "List soft-deleted workspaces still within the restore window",
		Example: `  pad workspace deleted`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			deleted, err := client.ListDeletedWorkspaces()
			if err != nil {
				return err
			}

			if formatFlag == "json" {
				return cli.PrintJSON(deleted)
			}

			if len(deleted) == 0 {
				fmt.Println("No deleted workspaces within the restore window.")
				return nil
			}

			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "NAME\tSLUG\tDELETED\tDAYS LEFT")
			for _, ws := range deleted {
				deletedAt := "—"
				if ws.DeletedAt != nil {
					deletedAt = cli.FormatInstant(*ws.DeletedAt, "Jan 2, 2006")
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%d\n", ws.Name, ws.Slug, deletedAt, ws.DaysLeft)
			}
			w.Flush()

			fmt.Println()
			fmt.Println("Restore one with: pad workspace restore <slug>")
			return nil
		},
	}
}

// --- workspace create (non-interactive) ---
//
// `pad workspace init` is the interactive entry point: it ensures
// auth, prompts when needed, and CWD-links the new workspace. That's
// the right shape for a human at a terminal. The MCP `pad_workspace.
// action: create` route needs a non-interactive equivalent that hits
// POST /api/v1/workspaces directly with structured args — no TTY
// prompts, no CWD-link side effect. `pad workspace create` is that
// surface; the stdio MCP dispatcher (ExecDispatcher) shells out to
// it via passThrough, and humans can call it too if they want the
// thin direct shape.
//
// See PLAN-1519 / TASK-1521 / IDEA-1517 §1.

func workspaceCreateCmd() *cobra.Command {
	var (
		slugFlag     string
		templateFlag string
	)
	cmd := &cobra.Command{
		Use:     "create <name>",
		Short:   "Create a workspace non-interactively (use 'pad workspace init' for the guided flow)",
		Example: `  pad workspace create "Mobile App" --template startup`,
		Long: `Create a new workspace by name. Non-interactive — no prompts, no
CWD link side effect. Hits POST /api/v1/workspaces directly with the
supplied name + optional slug + template.

For the guided flow that ensures auth, picks a template interactively,
and links the CWD, use 'pad workspace init' instead. The 'create' shape
exists to back the MCP pad_workspace.action: create route + scripts
that just want the workspace row.

When called over an OAuth-bound MCP session whose grant has
may_create_workspaces=true, the new workspace is auto-added to that
connection's allow-list (PLAN-1519 / TASK-1521 / IDEA-1517 §1) so
the agent can use it immediately without re-auth. When that grant has
may_create_workspaces=false the create is REFUSED with a 403 and no
workspace is made (IDEA-2756). Only the user can lift it, either by
re-authorizing or by enabling the flag on the existing connection at
/settings/connected-apps.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws, err := client.CreateWorkspace(models.WorkspaceCreate{
				Name:     args[0],
				Slug:     slugFlag,
				Template: templateFlag,
			})
			if err != nil {
				// TASK-788: emit structured marker before wrapping so the MCP
				// stdio classifier can surface ErrPlanLimitExceeded with details.
				if apiErr := cli.AsAPIError(err); apiErr != nil {
					if apiErr.AsPlanLimit() != nil {
						cli.WritePlanLimitError(os.Stderr, apiErr)
						return fmt.Errorf("workspace creation blocked: plan limit reached")
					}
				}
				return fmt.Errorf("create workspace: %w", err)
			}
			if formatFlag == "json" {
				return cli.PrintJSON(ws)
			}
			green := color.New(color.FgGreen).SprintFunc()
			fmt.Printf("%s Created workspace %q (slug: %s)\n", green("✓"), ws.Name, ws.Slug)
			return nil
		},
	}
	cmd.Flags().StringVar(&slugFlag, "slug", "", "Workspace slug (default: derived from name)")
	cmd.Flags().StringVar(&templateFlag, "template", "", "Template to seed collections from (run 'pad workspace init --list-templates' to see options)")
	return cmd
}

// --- workspace claim ---
//
// `pad workspace claim <code> --workspace <slug>` redeems a 6-digit
// stateless HMAC claim code at POST /api/v1/oauth/claim, granting the
// calling OAuth connection access to one specific workspace.
//
// The CLI ships this command primarily so the stdio MCP dispatcher
// (ExecDispatcher) can shell out to it via passThrough for the
// `pad_workspace.action: claim` route — claim itself is meaningful
// only over a cloud-mode OAuth MCP session (PAT / CLI session tokens
// already see every workspace the user belongs to), but the handler
// returns a clear note when called outside that context so a confused
// CLI caller isn't left guessing.
//
// See PLAN-1519 / TASK-1521 / IDEA-1517 §4.

func workspaceClaimCmd() *cobra.Command {
	var workspaceSlug string
	cmd := &cobra.Command{
		Use:     "claim <code>",
		Short:   "Redeem a 6-digit claim code to add a workspace to this OAuth connection's allow-list",
		Example: `  pad workspace claim 482913`,
		Long: `Redeem a 6-digit claim code at POST /api/v1/oauth/claim, granting the
calling OAuth connection access to one specific workspace.

Generate the code in the workspace's web UI ("Connect project" modal,
avatar menu). The code is valid for 5–10 minutes (sliding window).

Claim is meaningful only over cloud-mode OAuth MCP sessions where
workspace allow-lists actually constrain access. CLI session tokens
and PATs already see every workspace you belong to; running this from
the CLI succeeds (the code verifies) but the side effect no-ops —
the response 'note' field explains.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if workspaceSlug == "" {
				workspaceSlug = getWorkspace()
			}
			if workspaceSlug == "" {
				return fmt.Errorf("--workspace is required (no workspace linked in this directory)")
			}
			client, _ := getClient()
			resp, err := client.ClaimWorkspace(workspaceSlug, args[0])
			if err != nil {
				return fmt.Errorf("claim workspace: %w", err)
			}
			if formatFlag == "json" {
				return cli.PrintJSON(resp)
			}
			green := color.New(color.FgGreen).SprintFunc()
			dim := color.New(color.Faint)
			if resp.AlreadyAdded {
				fmt.Printf("%s Workspace %q already in this connection's allow-list (no change)\n",
					green("✓"), resp.Workspace)
			} else {
				fmt.Printf("%s Claimed workspace %q\n", green("✓"), resp.Workspace)
			}
			if resp.Note != "" {
				fmt.Println(dim.Sprint(resp.Note))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&workspaceSlug, "workspace", "", "Workspace slug to claim (defaults to CWD-linked workspace)")
	return cmd
}

// --- reset-password ---

func initCmd() *cobra.Command {
	var templateFlag string
	var listTemplates bool

	cmd := &cobra.Command{
		Use:     "init [name]",
		Short:   "Create a workspace and link it to the current directory",
		Example: `  pad workspace init --template startup`,
		Long: `Create a workspace and link it to the current directory.

Use --template to choose a workspace template:
  pad workspace init myproject --template scrum
  pad workspace init myproject --template blank    # build it out via /pad onboard

The 'blank' template ships only the system collections (Conventions,
Playbooks) plus the canonical /pad onboard playbook. Run /pad onboard
inside the workspace and the agent will adapt collections, conventions,
roles, and playbooks to whatever your project actually is.

Use --list-templates to see available templates.

Tip: 'pad init' handles everything — configure, authenticate, and create
a workspace in one step.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) (retErr error) {
			// Same SIGINT/SIGTERM handling as 'pad init'. Installed BEFORE
			// any interactive prompt so the user can abort cleanly. The
			// LIFO defer order ensures the cancellation check converts
			// errCancelled into the canonical exit before cleanup
			// detaches the signal listener.
			cleanup := installInitCancelHandler()
			defer cleanup()
			defer func() {
				if isCancellation(retErr) {
					cancelInit()
				}
			}()

			// Handle --list-templates (text under every format)
			if listTemplates {
				fmt.Println("Available templates:")
				fmt.Println()
				printGroupedTemplates(os.Stdout)
				return nil
			}

			// Validate template name if provided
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

			cfg := getConfiguredConfig()
			if err := cli.EnsureServer(cfg); err != nil {
				return err
			}
			client := cli.NewClientFromURL(cfg.BaseURL())
			cwd, _ := os.Getwd()
			// --format json never prompts: a JSON caller is a script.
			jsonOut := formatFlag == "json"
			interactive := canPromptForConfig() && !jsonOut

			// Ensure the user is authenticated before proceeding
			session, err := client.CheckSession()
			if err != nil {
				return fmt.Errorf("failed to check auth status: %w", err)
			}
			if session.SetupRequired {
				// Remote/cloud instances can only be bootstrapped from the
				// server host — a client machine can't create the first
				// admin. Keep the pointing-at-the-host hint for those.
				switch cfg.Mode {
				case config.ModeRemote, config.ModeCloud:
					printSetupRequiredHint(cfg)
					return fmt.Errorf("this Pad instance has not been initialized yet")
				}
				// BUG-2538: mirror init.go's canPromptForConfig() gate
				// (init.go:205-206) before driving the browser-based
				// first-run setup — without it, a non-interactive caller
				// (script, CI, headless agent) blocks on a wait nobody can
				// complete instead of failing fast with an actionable hint.
				if !interactive {
					printSetupRequiredHint(cfg)
					// Deliberately NOT suggesting `pad init` here even
					// though it accepts the same headless flags: pad init
					// creates its own CWD-named workspace as a side effect,
					// silently eating this command's workspace name/
					// --template — a re-run of `pad workspace init <name>
					// --template <t>` afterwards short-circuits on the
					// link pad init just created (init.go's name-driven
					// path) with no signal that <name>/<t> were ignored.
					// `pad auth setup` bootstraps the admin account only,
					// no workspace side effects, so re-running the
					// original command afterwards does what the caller
					// asked for.
					return fmt.Errorf(
						"this Pad instance has not been initialized yet.\n" +
							"Run 'pad auth setup --email you@example.com --name \"Your Name\" --password <pass>' " +
							"for non-interactive bootstrap, then re-run this 'pad workspace init' command.")
				}
				// Fresh local instance: drive the full first-run setup
				// (create the first admin + authorize this CLI) inline so
				// `pad init` is a genuine one-shot rather than bouncing the
				// user to `pad auth setup` and back. BUG-1843.
				fmt.Println("This Pad instance hasn't been set up yet — let's create your admin account.")
				if err := runBrowserSetup(cmd.Context(), cfg, client); err != nil {
					return err
				}
				fmt.Println()
				client = cli.NewClientFromURL(cfg.BaseURL())
			} else if !session.Authenticated {
				// BUG-2538: same fast-fail gate for the plain "not logged
				// in" case — a non-interactive caller can't complete the
				// browser handoff doBrowserLogin waits on.
				if !interactive {
					// Unlike the SetupRequired branch above, `pad init
					// --email/--name/--password` is NOT a working
					// alternative here: those headless flags only bootstrap
					// the first admin account (init.go:144-165) and this
					// instance is already set up — `pad init` would just
					// fall through to its own ungated re-auth step (Step 4,
					// tracked separately as BUG-2592). `pad auth login
					// --interactive` IS usable non-interactively though:
					// doInteractiveLogin (cmd_auth.go:554+) reads
					// email/password off a plain bufio.Reader with no TTY
					// gate, so piping credentials to it works (BUG-1886
					// made the shared reader piped-bytes-safe).
					return fmt.Errorf(
						"not authenticated. Run '%s' in an interactive terminal, "+
							"or pipe credentials to '%s' for scripted use; "+
							"then re-run 'pad workspace init'.", cli.LoginCommand(), cli.AuthCommand("login --interactive"))
				}
				fmt.Println("Log in to continue.")
				fmt.Println()
				if err := doBrowserLogin(client, cfg); err != nil {
					return err
				}
				fmt.Println()
				client = cli.NewClientFromURL(cfg.BaseURL())
			}

			var name string
			if len(args) > 0 {
				name = args[0]
			} else {
				name = filepath.Base(cwd)
			}

			if workspaceFlag != "" && len(args) > 0 {
				fmt.Fprintf(os.Stderr, "Note: --workspace %q overrides positional name %q.\n", workspaceFlag, args[0])
			}

			var out io.Writer = os.Stdout
			tmpl := templateFlag
			if jsonOut {
				out = io.Discard
				// Never the interactive template picker.
				if tmpl == "" {
					tmpl = defaultTemplateName
				}
			}
			linkedBefore, _ := cli.DetectWorkspace("")
			ws, newlyCreated, createdTemplate, err := ensureWorkspace(out, client, cfg, cwd, name, workspaceFlag, tmpl)
			if err != nil {
				return err
			}

			if !newlyCreated && ws != nil && !jsonOut {
				fmt.Printf("Already linked to workspace %q (slug: %s)\n", ws.Name, ws.Slug)
			}

			skills := offerSkillInstallTo(out, interactive)

			if jsonOut {
				alreadyLinked := ws != nil && !newlyCreated && linkedBefore != "" && linkedBefore == ws.Slug
				result := map[string]any{
					"created":          newlyCreated,
					"already_linked":   alreadyLinked,
					"skills_installed": skills,
				}
				if ws != nil {
					result["slug"], result["name"] = ws.Slug, ws.Name
				}
				if newlyCreated {
					result["template"] = createdTemplate
				}
				if !alreadyLinked {
					result["path"] = filepath.Join(cwd, ".pad.toml")
				}
				return cli.PrintJSON(result)
			}

			if newlyCreated {
				printOnboardingHints(cfg, createdTemplate)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&templateFlag, "template", "", "workspace template (use --list-templates to see available templates by category)")
	cmd.Flags().BoolVar(&listTemplates, "list-templates", false, "list available workspace templates")

	return cmd
}

func linkCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "link <workspace>",
		Short:   "Link the current directory to an existing workspace",
		Example: `  pad workspace link mobile-app`,
		Long: `Link the current directory to an existing workspace by writing its .pad.toml file.

Unlike 'pad workspace init', this does NOT create a new workspace — it only links to one that already exists.

  pad workspace link myproject

An existing .pad.toml is updated, not replaced: only the workspace and the
server url change, so agent_name and [push] are kept. With --url, a directory
linked to another server is moved to that one, even when the slug is the same
there (moving a workspace to Pad Cloud):

  pad workspace link myproject --url https://app.getpad.dev

Use 'pad workspace list' to see available workspaces.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, cfg := getClient()
			cwd, _ := os.Getwd()
			nameOrSlug := args[0]

			// Use the cfg returned by getClient() — it carries the
			// .pad.toml URL override that getClient just used to
			// reach the server. Re-deriving from raw getConfig()
			// would drop the URL when relinking inside an existing
			// remote-pinned directory whose global config is local.
			targetURL := padTomlURLFor(cfg)
			// --format json never prompts: a JSON caller is a script.
			jsonOut := formatFlag == "json"

			// Already linked only when the existing link names the requested
			// workspace, this server has it, AND the link already points at
			// this server. A link to another workspace is changed to the
			// requested one by the lookup below (BUG-5584). A link
			// whose url pins another server is re-pointed (TASK-3612): after
			// `pad workspace link <slug> --url https://app.getpad.dev` a
			// directory moved to Cloud must stop talking to the old server,
			// even when Cloud's slug is the same as the old one.
			existing, _ := cli.FindWorkspaceLink()
			if existing != nil && sameServerURL(existing.URL, targetURL) {
				ws, err := client.GetWorkspace(existing.Workspace)
				if err == nil && (ws.Slug == nameOrSlug || strings.EqualFold(ws.Name, nameOrSlug)) {
					if jsonOut {
						return cli.PrintJSON(map[string]any{
							"slug": ws.Slug, "name": ws.Name, "already_linked": true, "server": targetURL,
							"skills_installed": offerSkillInstallTo(io.Discard, false),
						})
					}
					fmt.Printf("Already linked to workspace %q (slug: %s)\n", ws.Name, ws.Slug)
					offerSkillInstall()
					return nil
				}
			}

			// Find workspace by name or slug
			var ws *models.Workspace
			workspaces, err := client.ListWorkspaces()
			if err != nil {
				return fmt.Errorf("list workspaces: %w", err)
			}
			for i := range workspaces {
				if strings.EqualFold(workspaces[i].Name, nameOrSlug) || workspaces[i].Slug == nameOrSlug {
					ws = &workspaces[i]
					break
				}
			}

			if ws == nil {
				fmt.Fprintf(os.Stderr, "Workspace %q not found.\n\n", nameOrSlug)
				fmt.Fprintln(os.Stderr, "Available workspaces:")
				for _, w := range workspaces {
					fmt.Fprintf(os.Stderr, "  %-20s (slug: %s)\n", w.Name, w.Slug)
				}
				return fmt.Errorf("workspace %q does not exist — use 'pad workspace init %s' to create it", nameOrSlug, nameOrSlug)
			}

			if err := cli.WriteWorkspaceLink(cwd, ws.Slug, targetURL); err != nil {
				return fmt.Errorf("write .pad.toml: %w", err)
			}

			if jsonOut {
				return cli.PrintJSON(map[string]any{
					"slug": ws.Slug, "name": ws.Name, "already_linked": false, "server": targetURL,
					"path":             filepath.Join(cwd, ".pad.toml"),
					"skills_installed": offerSkillInstallTo(io.Discard, false),
				})
			}

			fmt.Printf("Linked to workspace %q (slug: %s)\n", ws.Name, ws.Slug)
			fmt.Printf("  %s/.pad.toml\n", cwd)
			if existing != nil && !sameServerURL(existing.URL, targetURL) {
				fmt.Printf("  server: %s (was %s)\n", displayServerURL(targetURL), displayServerURL(existing.URL))
			}
			offerSkillInstall()
			return nil
		},
	}
}

// sameServerURL compares two .pad.toml url values. Empty means the local
// server. Scheme and host case, a default port and a trailing slash do not
// make a different server.
func sameServerURL(a, b string) bool {
	return normalizeServerURL(a) == normalizeServerURL(b)
}

func normalizeServerURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return strings.TrimRight(strings.TrimSpace(raw), "/")
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	// The ESCAPED path, less ONE trailing slash: /a%2Fb is not /a/b, and /a//
	// is not /a, to a server that tells them apart.
	return scheme + "://" + host + strings.TrimSuffix(u.EscapedPath(), "/")
}

func displayServerURL(u string) string {
	if u == "" {
		return "the local server"
	}
	return u
}

// skillWrite is one /pad skill file written: the tool and where.
type skillWrite struct {
	Tool string `json:"tool"`
	Path string `json:"path"`
}

func offerSkillInstall() {
	offerSkillInstallTo(os.Stdout, canPromptForConfig())
}

// offerSkillInstallTo installs the /pad skill for the detected tools, asking
// first when interactive, and prints what it did to out. It returns the skill
// files it wrote, [] when none.
func offerSkillInstallTo(out io.Writer, interactive bool) []skillWrite {
	wrote := []skillWrite{}
	// Detect tools and install for all detected ones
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
	// Claude Code users get the plugin pointer at the end of every path
	// below (TASK-3488), but only when Claude Code was actually DETECTED,
	// not merely added to the install set above.
	if hasClaude {
		defer printClaudePluginHint(out)
	}

	// Installed tools go through the same door as pad init (BUG-3466): pad's own
	// unedited text updates quietly, an edited file or a
	// newer pad's is kept and reported. They used to be skipped outright, so
	// an older copy never updated here.
	allInstalled := true
	for _, tool := range detected {
		if !cli.ToolInstalled(tool) {
			allInstalled = false
			continue
		}
		res, err := writeSkill(tool, false)
		if err != nil {
			continue
		}
		if !res.Wrote {
			recordInstallation(tool.Name, res.Path)
		} else {
			wrote = append(wrote, skillWrite{tool.Name, res.Path})
		}
	}

	if allInstalled && len(detected) > 0 {
		fmt.Fprintf(out, "\n/pad skill is installed for %d tool(s).\n", len(detected))
		return wrote
	}

	// BUG-2577: gate on canPromptForConfig() (stdin AND stdout are
	// terminals) rather than cli.IsTerminal() (stdin only) — a
	// pty-backed harness can make stdin look like a char device with
	// nobody actually able to answer, which left the "(Y/n): " prompt
	// text printed even though the choice auto-defaults. This doesn't
	// fully close the gap: a caller with BOTH stdin and stdout attached
	// to a pty but nothing driving it still reads as promptable and
	// will see the question text. That case can't be distinguished from
	// a real interactive terminal by any check available here.
	if !interactive {
		// Non-interactive: silently install for all detected tools
		fmt.Fprintln(out)
		for _, tool := range detected {
			if cli.ToolInstalled(tool) {
				continue
			}
			res, err := writeSkill(tool, false)
			if err != nil || !res.Wrote {
				continue
			}
			wrote = append(wrote, skillWrite{tool.Name, res.Path})
			fmt.Fprintf(out, "Installed /pad skill for %s → %s\n", tool.Label, res.Path)
		}
		return wrote
	}

	fmt.Fprintln(out)
	if len(detected) == 1 {
		fmt.Fprintf(out, "Install /pad skill for %s? (Y/n): ", detected[0].Label)
	} else {
		fmt.Fprintln(out, "Detected AI coding tools:")
		for _, tool := range detected {
			installed := ""
			if cli.ToolInstalled(tool) {
				installed = " (installed)"
			}
			fmt.Fprintf(out, "  • %s%s\n", tool.Label, installed)
		}
		fmt.Fprintf(out, "\nInstall /pad skill for all? (Y/n): ")
	}

	choice := readChoice()
	if choice == "n" || choice == "N" {
		fmt.Fprintln(out, "Skipped. Run 'pad agent install' later.")
		return wrote
	}

	fmt.Fprintln(out)
	for _, tool := range detected {
		if cli.ToolInstalled(tool) {
			// Already installed — just ensure it's tracked in the registry
			path := cli.ToolSkillPath(tool)
			if path != "" {
				recordInstallation(tool.Name, path)
			}
			continue
		}
		res, err := writeSkill(tool, false)
		if err != nil {
			color.New(color.FgRed).Fprintf(os.Stderr, "  ✗ %s: %v\n", tool.Label, err)
			continue
		}
		if !res.Wrote {
			continue
		}
		wrote = append(wrote, skillWrite{tool.Name, res.Path})
		color.New(color.FgGreen).Fprintf(out, "  ✓ %s", tool.Label)
		fmt.Fprintf(out, " → %s\n", color.New(color.Faint).Sprint(res.Path))
	}
	return wrote
}

// claudePluginCommands are what a Claude Code user types to install the pad
// plugin (README, getpad.dev/docs/claude-code).
var claudePluginCommands = []string{
	"/plugin marketplace add PerpetualSoftware/pad",
	"/plugin install pad@pad",
}

// printClaudePluginHint points a Claude Code user at the pad plugin, which
// carries the /pad skill plus the panel and live notifications, and updates
// itself (TASK-3488). Silent when the plugin is already installed.
func printClaudePluginHint(w io.Writer) {
	if claudePadPluginInstalled() {
		return
	}
	faint := color.New(color.Faint)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Using Claude Code? The pad plugin carries the /pad skill plus the panel and live")
	fmt.Fprintln(w, "notifications, and updates itself. In Claude Code, run:")
	for _, c := range claudePluginCommands {
		fmt.Fprintf(w, "  %s\n", faint.Sprint(c))
	}
}

// claudePadPluginKey is the plugin's key in installed_plugins.json: the pad
// plugin from the pad marketplace, which is what the commands above install.
// Exact, so a plugin named pad from another marketplace does not count.
const claudePadPluginKey = "pad@pad"

// claudePadPluginInstalled reports whether Claude Code has the pad plugin
// installed, from its installed_plugins.json (keys are "<plugin>@<marketplace>").
// Under $CLAUDE_CONFIG_DIR when set, else ~/.claude. A file that is missing or
// unreadable reads as NOT installed, so the hint errs toward being shown.
func claudePadPluginInstalled() bool {
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		dir = filepath.Join(home, ".claude")
	}
	data, err := os.ReadFile(filepath.Join(dir, "plugins", "installed_plugins.json"))
	if err != nil {
		return false
	}
	var f struct {
		Plugins map[string]json.RawMessage `json:"plugins"`
	}
	if json.Unmarshal(data, &f) != nil {
		return false
	}
	_, ok := f.Plugins[claudePadPluginKey]
	return ok
}

func readChoice() string {
	var input string
	fmt.Scanln(&input)
	return strings.TrimSpace(input)
}

func printOnboardingHints(cfg *config.Config, templateName string) {
	bold := color.New(color.Bold)
	dim := color.New(color.Faint)
	cyan := color.New(color.FgCyan)

	_ = templateName // PLAN-1496 / TASK-1502: was used to surface the
	// IDEA-1 / BACK-1 / FEAT-1 ref per template; that whole pattern
	// retired. /pad onboard is the single entry point now.

	fmt.Println()
	bold.Println("Get started:")
	fmt.Printf("  %s %s\n", cyan.Sprint("/pad"), "onboard")
	fmt.Println(dim.Sprint("    (open an agent session in this directory and run that command)"))
	fmt.Println()
	fmt.Printf("Or open the web UI at %s\n", bold.Sprint(cfg.BrowserURL()))
	fmt.Println(dim.Sprint("Run 'pad project dashboard' to see your project dashboard"))
}

// --- onboard ---
// The 'pad onboard' Cobra subcommand was retired in PLAN-1496 /
// TASK-1502. The pre-existing implementation scanned the project
// directory for build/test/CI markers and offered to seed library
// conventions — useful behavior, but CLI-only and not reachable from
// pure-MCP agent surfaces. The /pad onboard playbook (TASK-1499)
// is the replacement; it works through whatever surface the agent
// has and is auto-seeded into every new workspace (TASK-1500).
// The detection helpers in internal/cli/detect.go +
// workspace_context_detect.go stay — they're still used by the
// web-side workspace-context save path on workspace creation.

// --- install ---

func workspacesCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Short:   "List all workspaces",
		Example: `  pad workspace list`,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			workspaces, err := client.ListWorkspaces()
			if err != nil {
				return err
			}

			current, _ := cli.DetectWorkspace(workspaceFlag)

			// JSON output: machine-readable shape consumed by the MCP
			// server's structured-error side channel (TASK-973's
			// classifyExecError populates available_workspaces from
			// this output). Each entry includes `default: true` for the
			// CWD-linked workspace so agents can prefer it without a
			// separate lookup.
			if formatFlag == "json" {
				type entry struct {
					Slug      string `json:"slug"`
					Name      string `json:"name"`
					UpdatedAt string `json:"updated_at,omitempty"`
					Default   bool   `json:"default,omitempty"`
				}
				out := make([]entry, 0, len(workspaces))
				for _, ws := range workspaces {
					out = append(out, entry{
						Slug:      ws.Slug,
						Name:      ws.Name,
						UpdatedAt: ws.UpdatedAt.Format(time.RFC3339),
						Default:   ws.Slug == current,
					})
				}
				return cli.PrintJSON(out)
			}

			if len(workspaces) == 0 {
				fmt.Println("No workspaces. Run 'pad workspace init' to create one.")
				return nil
			}
			for _, ws := range workspaces {
				marker := "  "
				if ws.Slug == current {
					marker = "* "
				}
				// TASK-896: a workspace an interrupted import kept says so.
				// Text output only: the JSON shape mirrors the MCP
				// workspace-list resource, which both transports must agree on.
				partial := ""
				if ws.ImportStatus != nil {
					partial = " — partly imported (see its settings page)"
				}
				fmt.Printf("%s%s (%s) — updated %s%s\n",
					marker, ws.Name, ws.Slug, cli.RelativeTime(ws.UpdatedAt), partial)
			}
			return nil
		},
	}
}

// --- switch ---

func switchCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "switch <workspace>",
		Short:   "Link current directory to a different workspace",
		Example: `  pad workspace switch mobile-app`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, cfg := getClient()
			ws, err := client.GetWorkspace(args[0])
			if err != nil {
				return fmt.Errorf("workspace %q not found", args[0])
			}

			cwd, _ := os.Getwd()
			// Reuse cfg from getClient() so the .pad.toml URL
			// override that just routed the API call also drives
			// the URL we write into the new .pad.toml.
			if err := cli.WriteWorkspaceLink(cwd, ws.Slug, padTomlURLFor(cfg)); err != nil {
				return err
			}
			if formatFlag == "json" {
				return cli.PrintJSON(map[string]any{"slug": ws.Slug, "name": ws.Name, "path": filepath.Join(cwd, ".pad.toml")})
			}
			fmt.Printf("Switched to workspace %q\n", ws.Name)
			return nil
		},
	}
}

// --- completion ---

func exportCmd() *cobra.Command {
	var outputFile string
	var jsonOnly bool
	var noVersions bool
	cmd := &cobra.Command{
		Use:     "export",
		Short:   "Export workspace as a self-contained tar.gz bundle",
		Example: `  pad workspace export --output backup.tar.gz`,
		Long: `Export the current workspace (collections, items, comments, versions,
and attachments) to a portable tar.gz bundle:

  pad-export.json              — workspace metadata + items + collections + ...
  attachments/manifest.json    — uuid → {filename, mime, size, content_hash}
  attachments/<uuid>.<ext>     — original attachment blobs

Pass --json to emit the legacy items-only JSON file (no attachments).
Pass --no-versions to omit item version history when the export metadata
exceeds the server's limit.
Both formats can be re-imported via 'pad workspace import'.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()
			bundle := !jsonOnly

			if noVersions && !client.ServerSupportsExportWithoutVersions() {
				return fmt.Errorf("this server cannot export without version history; upgrade it")
			}

			path := "/workspaces/" + url.PathEscape(ws) + "/export"
			defaultExt := ".json"
			q := url.Values{}
			if bundle {
				q.Set("format", "tar")
				defaultExt = ".tar.gz"
			}
			if noVersions {
				q.Set("include_versions", "false")
			}
			if encoded := q.Encode(); encoded != "" {
				path += "?" + encoded
			}

			if outputFile == "" && bundle && term.IsTerminal(int(os.Stdout.Fd())) {
				// Refuse to dump binary tar.gz to a TTY — would render
				// as garbage and likely terminate the user's session
				// when control codes get interpreted.
				return fmt.Errorf("refusing to write binary tar.gz to a terminal; pass -o <file> or pipe to a file")
			}

			// Stream rather than buffer. Workspaces with multi-GB of
			// attachments would otherwise pin the entire bundle in
			// memory before the first byte hits disk — defeats the
			// server-side streaming design and risks OOM (PR #305).
			var dest io.Writer = os.Stdout
			var tmp *os.File
			var tmpPath string
			committed := false
			if outputFile != "" {
				if filepath.Ext(outputFile) == "" {
					outputFile += defaultExt
				}
				dir := filepath.Dir(outputFile)
				var err error
				tmp, err = os.CreateTemp(dir, "."+filepath.Base(outputFile)+".*.tmp")
				if err != nil {
					return fmt.Errorf("create temp in %s: %w", dir, err)
				}
				tmpPath = tmp.Name()
				defer func() {
					tmp.Close()
					if !committed {
						_ = os.Remove(tmpPath)
					}
				}()
				if err := os.Chmod(tmpPath, 0o600); err != nil {
					return fmt.Errorf("chmod temp: %w", err)
				}
				dest = tmp
			}

			n, resp, err := client.RawStream(path, dest)
			if err != nil {
				return fmt.Errorf("export: %w", err)
			}

			// Bundle responses carry an HTTP trailer that signals
			// whether the server-side stream completed cleanly. A
			// missing or non-"ok" value means the bundle is corrupt
			// (an attachment blob got truncated mid-stream, etc.) —
			// discard the temp file (leaving any existing destination
			// untouched) and surface failure rather than printing
			// success. The legacy JSON path doesn't set the trailer;
			// we only check it for --bundle.
			if bundle && resp != nil {
				status := resp.Trailer.Get("X-Bundle-Status")
				if status != "ok" {
					return fmt.Errorf("export bundle is incomplete (server X-Bundle-Status=%q); check server logs for stream errors", status)
				}
			}

			if tmp != nil {
				if err := tmp.Sync(); err != nil {
					return fmt.Errorf("sync temp: %w", err)
				}
				if err := tmp.Close(); err != nil {
					return fmt.Errorf("close temp: %w", err)
				}
				if err := os.Rename(tmpPath, outputFile); err != nil {
					return fmt.Errorf("rename %s -> %s: %w", tmpPath, outputFile, err)
				}
				committed = true
				fmt.Printf("Exported workspace %q to %s (%s)\n", ws, outputFile, humanBytes(n))
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&outputFile, "output", "o", "", "output file path (default: stdout)")
	cmd.Flags().BoolVar(&jsonOnly, "json", false, "emit legacy items-only JSON (no attachments)")
	cmd.Flags().BoolVar(&noVersions, "no-versions", false, "omit item version history from the export")
	return cmd
}

// --- import ---

func importCmd() *cobra.Command {
	var nameFlag string
	var repairNUL bool
	cmd := &cobra.Command{
		Use:     "import <file>",
		Short:   "Import workspace from JSON export or tar.gz bundle",
		Example: `  pad workspace import backup.tar.gz --name "Mobile App (restored)"`,
		Long: `Import a workspace from a previously exported file. Creates a new
workspace with regenerated IDs.

Accepts both formats produced by 'pad workspace export':
  - .json (legacy, items only)
  - .tar.gz (new bundle, includes attachment blobs)

Format is detected by file extension. Override workspace name with --name.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			filePath := args[0]

			q := url.Values{}
			if nameFlag != "" {
				q.Set("name", nameFlag)
			}
			if repairNUL {
				q.Set(server.NULRepairQueryParam, "true")
			}
			path := "/workspaces/import"
			if len(q) > 0 {
				path += "?" + q.Encode()
			}

			// Detect bundle by extension. .tar.gz / .tgz route through
			// the gzip-stream import path; everything else goes the
			// legacy JSON route. We don't sniff magic bytes — extension
			// is the explicit signal the user gave us.
			contentType := "application/json"
			low := strings.ToLower(filePath)
			if strings.HasSuffix(low, ".tar.gz") || strings.HasSuffix(low, ".tgz") {
				contentType = "application/gzip"
			}

			// Stream the file rather than reading it all in. A multi-
			// GiB bundle would otherwise pin that much memory client-
			// side before the first byte hits the wire — defeats the
			// server's streaming import (PR #306).
			f, err := os.Open(filePath)
			if err != nil {
				return fmt.Errorf("open file: %w", err)
			}
			defer f.Close()

			var ws importedWorkspace
			var header http.Header
			if contentType == "application/gzip" {
				// BUG-3476: a bundle can be large and slow. Name the attempt
				// so its outcome can be asked for when the answer does not
				// arrive (BUG-3475), and watch the upload.
				importKey := uuid.NewString()
				sep := "?"
				if strings.Contains(path, "?") {
					sep = "&"
				}
				path += sep + "import_key=" + importKey
				var total int64
				if fi, statErr := f.Stat(); statErr == nil {
					total = fi.Size()
				}
				body := cli.NewCountingReader(f)
				watch := &importWatch{
					total: total, body: body, stderr: os.Stderr,
					tty:        term.IsTerminal(int(os.Stderr.Fd())),
					tick:       5 * time.Second,
					stallAfter: 90 * time.Second,
					pollEvery:  10 * time.Second,
					settleWait: 90 * time.Second,
					upload: func(ctx context.Context) (http.Header, error) {
						return client.PostStreamContext(ctx, path, body, contentType, &ws)
					},
					status: func() (*cli.ImportStatus, error) { return client.GetImportStatus(importKey) },
				}
				h, resolved, werr := watch.run()
				if werr != nil {
					return fmt.Errorf("import: %w", werr)
				}
				if resolved != nil {
					if formatFlag == "json" {
						return cli.PrintJSON(importLostAnswerJSON(resolved.status))
					}
					fmt.Printf("Imported workspace %q (slug: %s)\n", resolved.status.WorkspaceName, resolved.status.WorkspaceSlug)
					fmt.Println("  The server's answer was lost on the way back; it reported the import complete. Nothing needs re-running.")
					return nil
				}
				header = h
			} else {
				h, err := client.PostStreamWithContentTypeHeaders(path, f, contentType, &ws)
				if err != nil {
					return fmt.Errorf("import: %w", err)
				}
				header = h
			}

			if formatFlag == "json" {
				result, err := importJSONResult(ws, header, repairNUL)
				if err != nil {
					return err
				}
				return cli.PrintJSON(result)
			}

			fmt.Printf("Imported workspace %q (slug: %s)\n", ws.Name, ws.Slug)
			if ws.ImportSummary != nil {
				// TASK-3612: real counts, the bundle's next to what arrived.
				printImportSummary(os.Stdout, ws.ImportSummary)
			} else {
				fmt.Printf("  Collections: imported\n")
				fmt.Printf("  Items, comments, links, versions: imported\n")
				if contentType == "application/gzip" {
					fmt.Printf("  Attachments: rehydrated from bundle\n")
				}
			}
			fmt.Printf("  All IDs regenerated\n")
			printImportDrops(os.Stdout, ws.DroppedUniqueValues)
			printImportScheduleDrops(os.Stdout, ws.DroppedSchedules)
			if repairNUL {
				// Report what the consent flag actually did. "Repaired" with no
				// number is the kind of reassurance an operator cannot check,
				// and zero is a genuinely useful answer: it means the export was
				// clean and the flag was not needed.
				fmt.Printf("  Values repaired (each NUL replaced with U+FFFD): %s\n",
					repairedNULCount(header))
			}
			// BUG-3032: the server reports this count as a
			// RESPONSE HEADER, and a header nobody prints is a signal that does
			// not exist. Unconditional, unlike the NUL line above: that one is
			// gated on a flag the operator passed, whereas this one tells them
			// something about the bundle they had no way to know and did not ask
			// about. Printed only when non-zero, so a clean import's output is
			// unchanged.
			if n := staleBodyImportCount(header); n != "" {
				fmt.Printf("  Bodies that were already behind their live editor when this bundle\n")
				fmt.Printf("  was exported (imported as-is, not lost — see docs/backup.md): %s\n", n)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&nameFlag, "name", "", "override workspace name")
	cmd.Flags().BoolVar(&repairNUL, "repair-nul", false,
		"replace NULs carried by the export with U+FFFD instead of refusing it (rewrites content; default is strict)")
	return cmd
}

func extractFieldFromJSON(fieldsJSON, key string) string {
	if fieldsJSON == "" || fieldsJSON == "{}" {
		return ""
	}
	var fields map[string]interface{}
	if err := json.Unmarshal([]byte(fieldsJSON), &fields); err != nil {
		return ""
	}
	val, exists := fields[key]
	if !exists {
		return ""
	}
	switch v := val.(type) {
	case string:
		return v
	case float64:
		return fmt.Sprintf("%.0f", v)
	default:
		return fmt.Sprintf("%v", v)
	}
}

// --- watch ---

func auditLogCmd() *cobra.Command {
	var days int
	var actor string
	var action string
	var limit int

	cmd := &cobra.Command{
		Use:     "audit-log",
		Short:   "View the compliance audit log (admin-only)",
		Example: `  pad workspace audit-log --days 7`,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()

			params := models.AuditLogParams{
				Days:   days,
				Actor:  actor,
				Action: action,
				Limit:  limit,
			}

			activities, err := client.GetAuditLog(params)
			if err != nil {
				return err
			}

			if formatFlag == "json" {
				// An empty log is [], never null.
				if activities == nil {
					activities = []models.Activity{}
				}
				enc := json.NewEncoder(os.Stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(activities)
			}

			if len(activities) == 0 {
				fmt.Println("No audit log entries found.")
				return nil
			}

			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "TIME\tACTION\tACTOR\tIP\tDETAILS")
			for _, a := range activities {
				ts := cli.FormatInstant(a.CreatedAt, "2006-01-02 15:04")
				actorName := a.ActorName
				if actorName == "" {
					actorName = a.UserID
				}
				ip := a.IPAddress
				if ip == "" {
					ip = "-"
				}
				detail := auditLogDetail(a.Metadata)
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", ts, a.Action, actorName, ip, detail)
			}
			w.Flush()
			return nil
		},
	}

	cmd.Flags().IntVar(&days, "days", 30, "number of days to look back")
	cmd.Flags().StringVar(&actor, "actor", "", "filter by actor (user ID)")
	cmd.Flags().StringVar(&action, "action", "", "filter by action type")
	cmd.Flags().IntVar(&limit, "limit", 50, "maximum number of entries")

	return cmd
}

// auditLogDetail is the Details column of `pad workspace audit-log`: the row's
// metadata, with a `changes` member passed through the activity display rule
// (BUG-2789, the same rule `pad project activity` and the web feed apply), cut
// to 60 characters. The cut counts RUNES: it used to slice bytes, which could
// split a multi-byte character and print invalid UTF-8. `--format json` is
// untouched and carries the metadata verbatim.
func auditLogDetail(metadata string) string {
	detail := metadata
	var meta map[string]any
	if json.Unmarshal([]byte(metadata), &meta) == nil {
		if changes, ok := meta["changes"].(string); ok {
			if shown := cli.FormatChangesForDisplay(changes); shown != "" {
				meta["changes"] = shown
			} else {
				delete(meta, "changes")
			}
			if len(meta) == 0 {
				return "-" // the display rule removed the only member
			}
			if b, err := json.Marshal(meta); err == nil {
				detail = string(b)
			}
		}
	}
	if detail == "" {
		return "-"
	}
	if r := []rune(detail); len(r) > 60 {
		return string(r[:57]) + "..."
	}
	return detail
}

// repairedNULCount reads the count the server reports for a --repair-nul
// import.
//
// An ABSENT header is reported as unknown rather than as zero. A server older
// than this flag ignores the query parameter entirely and imports strictly, so
// printing "0" there would tell the operator the export was clean when in fact
// nothing was even asked.
// staleBodyImportCount returns the stale-body count the server reported, or ""
// when there is nothing to say — no headers, no header, a zero count, or a value
// that is not a positive integer.
//
// Deliberately NOT the "unknown (...)" treatment repairedNULCount gives a
// missing header. That helper answers a question the operator ASKED by passing a
// flag, so silence there needs explaining. This one is unsolicited: an older
// server that never sets the header has nothing to report, and printing
// "unknown" would invent an open question on every import against one.
//
// It PARSES rather than passing the value through. The
// earlier version returned any non-"0" string, so `abc`, `-1` or `NaN` — a
// malformed or proxy-injected header — printed as a count, while this comment
// already claimed unparseable values were dropped. The comment was the
// specification and the code did not meet it; a response header is attacker- or
// middlebox-influenced input, not a trusted field.
//
// STRICTER THAN strconv.Atoi ALONE, so that this and the web client suppress and
// display exactly the same set of values. Atoi diverged from
// the browser in three ways, and in each the browser was the stricter one, so the
// fix tightens here rather than loosening there — the server writes this header
// with strconv.Itoa, which emits none of these forms, so nothing legitimate is
// refused:
//
//   - Atoi accepts a leading `+`; the web's regex does not.
//   - Atoi accepts up to MaxInt64, while JS silently rounds past 2^53-1. The
//     value is a count of items in ONE workspace, so anything near either bound
//     is a malformed header rather than a fact.
//   - Header.Get returns the FIRST of a repeated header, so `["2","3"]` printed
//     `2`, while the browser's Headers.get joins them as `"2, 3"` and the web
//     refused. A repeated header is malformed — the server sets exactly one — so
//     refusing is the honest reading and it is also what the browser already did.
func staleBodyImportCount(header http.Header) string {
	if header == nil {
		return ""
	}
	// Values, not Get: a repeated header must be refused rather than resolved to
	// whichever copy happens to be first.
	vals := header.Values(server.StaleBodyImportHeader)
	if len(vals) != 1 {
		return ""
	}
	v := vals[0]
	// Decimal digits only, matching the web client's gate exactly.
	for _, r := range v {
		if r < '0' || r > '9' {
			return ""
		}
	}
	if v == "" {
		return ""
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 || n > maxSafeJSInteger {
		return ""
	}
	// Re-rendered from the parsed integer, never echoed: that is what keeps a
	// value like "007" from reaching the operator's terminal as-is.
	return strconv.FormatInt(n, 10)
}

// maxSafeJSInteger is 2^53-1, JavaScript's Number.MAX_SAFE_INTEGER: the largest
// integer below which EVERY integer is exactly representable as a float64.
//
// Not "the largest integer a Number can hold exactly" — larger ones can be, 2^54
// among them. What fails above this bound is that integers
// stop being CONTIGUOUSLY representable, so a value there can round to a
// different one and two adjacent counts become indistinguishable.
//
// It bounds the header count here ONLY so the Go and JavaScript readers of the
// same header agree on which values are acceptable; it is not a fact about items.
// See staleBodyImportCount.
const maxSafeJSInteger = 9007199254740991

func repairedNULCount(header http.Header) string {
	if header == nil {
		return "unknown (no response headers)"
	}
	v := header.Get(server.NULRepairHeader)
	if v == "" {
		return "unknown (this server does not report the count; it may predate --repair-nul)"
	}
	return v
}

// importJSONResult is `pad workspace import --format json`: the workspace the
// server answered with, dropped_unique_values and dropped_schedules as [] when
// none, stale_bodies when the server reports any, and, with --repair-nul,
// nul_repaired (null when the server does not report the count).
func importJSONResult(ws importedWorkspace, header http.Header, repairNUL bool) (map[string]any, error) {
	raw, err := json.Marshal(ws)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	// Both are omitempty on the wire type, so an empty list is absent here.
	for _, k := range []string{"dropped_unique_values", "dropped_schedules"} {
		if _, ok := out[k]; !ok {
			out[k] = []any{}
		}
	}
	if n := staleBodyImportCount(header); n != "" {
		v, _ := strconv.ParseInt(n, 10, 64)
		out["stale_bodies"] = v
	}
	if repairNUL {
		out["nul_repaired"] = nil
		if header != nil {
			if v, err := strconv.ParseInt(header.Get(server.NULRepairHeader), 10, 64); err == nil && v >= 0 {
				out["nul_repaired"] = v
			}
		}
	}
	return out, nil
}

// importLostAnswerJSON is the import's JSON when its answer was lost on the
// way back and the server reported it complete.
func importLostAnswerJSON(st *cli.ImportStatus) map[string]any {
	return map[string]any{
		"slug":           st.WorkspaceSlug,
		"name":           st.WorkspaceName,
		"owner_username": st.OwnerUsername,
		"answer_lost":    true,
	}
}
