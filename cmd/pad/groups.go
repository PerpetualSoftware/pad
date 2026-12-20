package main

import (
	"fmt"

	"github.com/spf13/cobra"
)

// itemUnknownSubcommandHints maps common guessed verbs on `pad item` to hints
// pointing users at the real relationship subcommands (TASK-4987).
var itemUnknownSubcommandHints = map[string]string{
	"link":   "to link items use: pad item implements|block|blocked-by|split-from|supersedes <a> <b>, or --parent on create/update",
	"unlink": "to unlink items use: pad item unimplements|unblock|unsplit|unsupersede <a> <b>, or --clear-parent on update",
}

// unknownSubcommandRun returns an error when the user passes an
// unrecognized subcommand (e.g. a typo like `pad item
// nonexistentsubcommand`). When called with no args the parent's help is
// shown and nil is returned.
func unknownSubcommandRun(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		path := cmd.CommandPath()
		if path == "pad item" {
			if hint, ok := itemUnknownSubcommandHints[args[0]]; ok {
				return fmt.Errorf("unknown command %q for %q; %s", args[0], path, hint)
			}
		}
		err := fmt.Errorf("unknown command %q for %q", args[0], path)
		if hint := subcommandHint(cmd, args[0]); hint != "" {
			return &recoveryHintError{err: err, hint: hint}
		}
		return err
	}
	return cmd.Help()
}

func authCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Configure authentication and account access",
		RunE:  unknownSubcommandRun,
	}
	cmd.AddCommand(
		configureCmd(),
		setupCmd(),
		loginCmd(),
		logoutCmd(),
		whoamiCmd(),
		timezoneCmd(),
		dayStartCmd(),
		resetPasswordCmd(),
		twoFactorCmd(),
		authSignupCmd(),
		authClaimLinkCmd(),
	)
	return cmd
}

func serverCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "server",
		Short: "Manage the Pad server process and web UI",
		RunE:  unknownSubcommandRun,
	}
	cmd.AddCommand(
		serveCmd(),
		stopCmd(),
		infoCmd(),
		openCmd(),
	)
	return cmd
}

func workspaceCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "workspace",
		Short: "Manage workspaces and workspace membership",
		RunE:  unknownSubcommandRun,
	}
	cmd.AddCommand(
		initCmd(),
		workspaceCreateCmd(),
		workspaceClaimCmd(),
		linkCmd(),
		switchCmd(),
		workspacesCmd(),
		workspaceContextCmd(),
		// onboardCmd() retired in PLAN-1496 / TASK-1502 — replaced by
		// the /pad onboard library playbook (TASK-1499), which works
		// for MCP-only agents too.
		membersCmd(),
		inviteCmd(),
		joinCmd(),
		myInvitationsCmd(),
		acceptInvitationCmd(),
		declineInvitationCmd(),
		workspaceDeletedCmd(),
		workspaceRestoreCmd(),
		workspaceRenameCmd(),
		storageCmd(),
		exportCmd(),
		importCmd(),
		auditLogCmd(),
	)
	return cmd
}

func projectCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "project",
		Short: "Inspect project state, reports, and activity",
		RunE:  unknownSubcommandRun,
	}
	cmd.AddCommand(
		statusCmd(),
		nextCmd(),
		readyCmd(),
		staleCmd(),
		standupCmd(),
		changelogCmd(),
		reportCmd(),
		activityCmd(),
		catchUpCmd(),
		watchCmd(),
		reconcileCmd(),
	)
	return cmd
}

func itemCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "item",
		Short: "Create, update, relate, and discuss Pad items",
		RunE:  unknownSubcommandRun,
	}
	cmd.AddCommand(
		createCmd(),
		listCmd(),
		showCmd(),
		itemOpenCmd(),
		updateCmd(),
		itemPatchCmd(),
		itemRedactCmd(),
		historyCmd(),
		deleteCmd(),
		restoreCmd(),
		moveCmd(),
		itemCopyCmd(),
		itemExportCmd(),
		itemImportCmd(),
		editCmd(),
		searchCmd(),
		bulkUpdateCmd(),
		commentCmd(),
		commentsCmd(),
		commentEditCmd(),
		commentDeleteCmd(),
		itemRemindCmd(),
		remindersCmd(),
		setAsideCmd(),
		ackCmd(),
		unremindCmd(),
		noteCmd(),
		decideCmd(),
		itemClaimCmd(),
		itemReleaseCmd(),
		blocksCmd(),
		blockedByCmd(),
		depsCmd(),
		contextCmd(),
		verifyCmd(),
		verificationsCmd(),
		unblockCmd(),
		splitFromCmd(),
		supersedesCmd(),
		implementsCmd(),
		unsplitCmd(),
		unsupersedeCmd(),
		unimplementsCmd(),
		relatedCmd(),
		implementedByCmd(),
		backlinksCmd(),
		starCmd(),
		unstarCmd(),
		starredCmd(),
	)
	return cmd
}

func collectionCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "collection",
		Short: "List, create, update, and delete collections",
		RunE:  unknownSubcommandRun,
	}
	cmd.AddCommand(
		collectionsCmd(),
		collectionsCreateCmd(),
		collectionsUpdateCmd(),
		collectionsDeleteCmd(),
		collectionsArchivedCmd(),
		collectionsRestoreCmd(),
	)
	return cmd
}

func libraryGroupCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "library",
		Short: "Browse and activate pre-built conventions and playbooks",
		RunE:  unknownSubcommandRun,
	}
	cmd.AddCommand(
		libraryCmd(),
		libraryGetCmd(),
		libraryActivateCmd(),
		libraryDiffCmd(),
		libraryUpdateCmd(),
	)
	return cmd
}

func agentCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agent",
		Short: "Install and manage Pad agent skills",
		RunE:  unknownSubcommandRun,
	}
	cmd.AddCommand(
		installCmd(),
		agentGuideCmd(),
		agentUpdateCmd(),
		agentStatusCmd(),
	)
	return cmd
}

func dbCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "db",
		Short: "Database backup, restore, repair, and migration tools",
		RunE:  unknownSubcommandRun,
	}
	cmd.AddCommand(
		dbBackupCmd(),
		dbRestoreCmd(),
		dbMigrateToPgCmd(),
		dbScanNULCmd(),
		dbRepairNULCmd(),
		dbReleaseCloudCmd(),
	)
	return cmd
}

func agentUpdateCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "update",
		Short:   "Update installed Pad skills across all supported tools",
		Example: `  pad agent update`,
		RunE: func(cmd *cobra.Command, args []string) error {
			force, _ := cmd.Flags().GetBool("force")
			return installUpdate(force)
		},
	}
	cmd.Flags().Bool("force", false, "replace a skill file even when it was edited or written by a newer pad (BUG-3466)")
	return cmd
}

func agentStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "status",
		Short:   "Show installed Pad skill status across supported tools",
		Example: `  pad agent status`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return installList()
		},
	}
}

func chatCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "chat",
		Short: "Chat with agents across workspaces",
		Long:  "Global chat. Targets are C<n>, <n>, or @<name> for your DM with an agent.",
		RunE:  unknownSubcommandRun,
	}
	cmd.AddCommand(chatListCmd(), chatInboxCmd(), chatShowCmd(), chatSendCmd(), chatDeleteCmd(), chatReadCmd(), newChatArmCmd(), newChatDisarmCmd())
	return cmd
}

// needsCmd is the caller's own needs-you inbox (TASK-3920) and its "not mine"
// triage (TASK-4643). The inbox is cross-workspace, so list narrows to one
// workspace only when --workspace is given explicitly; not-mine and restore
// act on items and take the workspace the usual way.
func needsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "needs",
		Short: "Your needs-you inbox: list, mark not mine, restore",
		Long:  "The items waiting on you across workspaces. A not-mine mark hides an item until it comes back to you: an @mention, a waiting status, an assignment or a reminder.",
		RunE:  unknownSubcommandRun,
	}
	cmd.AddCommand(needsListCmd(), needsNotMineCmd(), needsRestoreCmd())
	return cmd
}
