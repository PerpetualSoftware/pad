package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// Not exposed through MCP: destructive, human-only.
func itemRedactCmd() *cobra.Command {
	var match string
	var regex, dry, yes, discard bool
	cmd := &cobra.Command{Use: "redact <ref>", Short: "Permanently redact text from an item's stored history", Example: "pad item redact TASK-5 --match - --dry-run", Args: cobra.ExactArgs(1), SilenceUsage: true, RunE: func(cmd *cobra.Command, args []string) error {
		if cli.ResolveAgentName() != "" {
			return fmt.Errorf("redaction requires a human; run it from a terminal outside any agent harness, or from the web UI")
		}
		in := cmd.InOrStdin()
		file, isFile := in.(*os.File)
		tty := isFile && term.IsTerminal(int(file.Fd()))
		reader := bufio.NewReader(in)
		if !cmd.Flags().Changed("match") {
			if !tty {
				return fmt.Errorf("use --match - to read a match from stdin")
			}
			fmt.Fprint(cmd.ErrOrStderr(), "Match: ")
			value, err := term.ReadPassword(int(file.Fd()))
			fmt.Fprintln(cmd.ErrOrStderr())
			if err != nil {
				return fmt.Errorf("could not read match")
			}
			match = string(value)
		} else if match == "-" {
			value, err := reader.ReadString('\n')
			if err != nil && err != io.EOF {
				return fmt.Errorf("could not read match")
			}
			match = strings.TrimSuffix(strings.TrimSuffix(value, "\n"), "\r")
		} else {
			fmt.Fprintln(cmd.ErrOrStderr(), "Warning: a literal --match is visible in shell history and ps; use --match - or the hidden prompt.")
		}
		client, _ := getClient()
		request := models.RedactRequest{Match: match, Regex: regex, DryRun: true, OverwritePendingEdits: discard}
		result, err := client.RedactItem(getWorkspace(), args[0], request)
		if err != nil {
			return err
		}
		if !dry && result.Total == 0 {
			fmt.Fprintf(cmd.ErrOrStderr(), "%s: no matches; nothing to redact\n", result.Ref)
			printRedactNotes(cmd.ErrOrStderr(), result)
			if formatFlag == "json" {
				// Only the preview ran, so the result says dry_run with a zero total.
				return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
			}
			return nil
		}
		if !dry {
			fmt.Fprintf(cmd.ErrOrStderr(), "%s: %d replacements\n", result.Ref, result.Total)
			keys := make([]string, 0, len(result.Counts))
			for k := range result.Counts {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				fmt.Fprintf(cmd.ErrOrStderr(), "  %s: %d\n", k, result.Counts[k])
			}
			printRedactNotes(cmd.ErrOrStderr(), result)
			if !yes {
				if !tty {
					return fmt.Errorf("confirmation requires a terminal; use --yes to apply")
				}
				fmt.Fprintf(cmd.ErrOrStderr(), "Type %s to apply: ", result.Ref)
				answer, e := reader.ReadString('\n')
				if e != nil || strings.TrimSpace(answer) != result.Ref {
					return fmt.Errorf("redaction cancelled")
				}
			}
			request.DryRun = false
			request.ExpectedTotal = &result.Total
			result, err = client.RedactItem(getWorkspace(), args[0], request)
			if err != nil {
				return err
			}
		}
		if formatFlag == "json" {
			return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
		}
		fmt.Fprintf(cmd.OutOrStdout(), "%s: %d replacements (dry run: %t)\n", result.Ref, result.Total, result.DryRun)
		if dry {
			keys := make([]string, 0, len(result.Counts))
			for k := range result.Counts {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				fmt.Fprintf(cmd.OutOrStdout(), "  %s: %d\n", k, result.Counts[k])
			}
		}
		printRedactNotes(cmd.OutOrStdout(), result)
		return nil
	}}
	cmd.Flags().StringVar(&match, "match", "", "Text to redact; - reads one line from stdin")
	cmd.Flags().BoolVar(&regex, "regex", false, "Use a bounded RE2 expression")
	cmd.Flags().BoolVar(&dry, "dry-run", false, "Preview without retaining changes")
	cmd.Flags().BoolVar(&yes, "yes", false, "Apply without typed confirmation")
	cmd.Flags().BoolVar(&discard, "discard-pending-edits", false, "Discard pending and set-aside collaborative edits")
	return cmd
}

// printRedactNotes reports what the owner must handle separately. It prints
// refs and counts only, never matched text.
func printRedactNotes(w io.Writer, r *models.RedactResult) {
	if r.Unscannable.Attachments > 0 {
		fmt.Fprintf(w, "Attachments not redacted (bytes cannot be scanned): %d\n", r.Unscannable.Attachments)
	}
	if r.OtherItems != nil && r.OtherItems.Count > 0 {
		fmt.Fprintf(w, "Other items holding the match (redact each): %d %s\n", r.OtherItems.Count, strings.Join(r.OtherItems.Refs, " "))
	}
	if !r.DryRun && len(r.CascadedRefs) > 0 {
		fmt.Fprintf(w, "Items whose links were rewritten; their earlier versions keep the old title (redact each): %s\n", strings.Join(r.CascadedRefs, " "))
	}
	if !r.DryRun && r.Total > 0 && !r.ResiduePurged {
		fmt.Fprintln(w, "Physical residue was not purged; see the backup docs for VACUUM and a clean pad db backup.")
	}
}
