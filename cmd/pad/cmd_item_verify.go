package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/models"
)

// Verification evidence from the command line (TASK-3964): `pad item verify`
// records verdicts on an item's acceptance criteria, and `pad item
// verifications` reads them back. The server is TASK-3617's
// /items/{ref}/verifications.

func verifyCmd() *cobra.Command {
	return verifyCmdWithClient(func() *cli.Client {
		client, _ := getClient()
		return client
	})
}

func verifyCmdWithClient(clientFor func() *cli.Client) *cobra.Command {
	var evidence, evidenceURL, codeRev, via, runID string
	var allowDirty, useStdin bool
	cmd := &cobra.Command{
		Use:   "verify <ref> [AC-N=<verdict> ...]",
		Short: "Record verdicts on an item's acceptance criteria",
		Long: `Record one verify pass on the item that carries the acceptance criteria
(a spec or plan): one verdict per criterion, pass, fail or cant_tell.

Verdicts are positional AC-N=<verdict> pairs; --evidence and --evidence-url
apply to every one of them. With --stdin, read a JSON batch instead:
  {"run_id"?, "code_revision"?, "via"?, "results": [{"criterion", "verdict", "evidence"?, "evidence_url"?}]}
which carries evidence per criterion; it cannot be mixed with pairs,
--evidence or --evidence-url. --code-rev, --via and --run-id fill what the
batch leaves out, and are refused when they disagree with it.

--code-rev auto (the default) records the current checkout's HEAD when run
inside a git checkout, and no revision outside one. It refuses a tree with
uncommitted changes to tracked files (untracked files do not count) unless
--allow-dirty is given. --code-rev none records no revision; a full 40-hex
SHA is sent as given.

The batch is atomic: one unknown criterion refuses all of it. Each call
gets a run id (a new UUID unless --run-id names one), printed on success.
The write has no idempotency key: retrying a call whose answer was lost
records the verdicts again, which reads the same.`,
		Example: `  pad item verify PLAN-3 AC-1=pass AC-2=fail --evidence "TestListOpen" --via TASK-9
  pad item verify PLAN-3 AC-3=cant_tell --evidence "needs a browser" --code-rev none
  pad item verify PLAN-3 --stdin < verdicts.json`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			pairs := args[1:]
			flags := cmd.Flags()
			var in cli.VerificationWrite
			if useStdin {
				if len(pairs) > 0 {
					return errors.New("--stdin reads the verdicts from a JSON batch; it cannot be combined with AC-N=<verdict> pairs")
				}
				if flags.Changed("evidence") || flags.Changed("evidence-url") {
					return errors.New("--stdin batches carry evidence per criterion; --evidence and --evidence-url apply only to AC-N=<verdict> pairs")
				}
				dec := json.NewDecoder(cmd.InOrStdin())
				dec.DisallowUnknownFields()
				if err := dec.Decode(&in); err != nil {
					return fmt.Errorf("read the --stdin batch: %w", err)
				}
			} else {
				results, err := parseVerdictPairs(pairs)
				if err != nil {
					return err
				}
				for i := range results {
					results[i].Evidence, results[i].EvidenceURL = evidence, evidenceURL
				}
				in.Results = results
			}

			fill := func(flag, value string, field *string) error {
				if !flags.Changed(flag) {
					return nil
				}
				if *field != "" && *field != value {
					return fmt.Errorf("--%s %q disagrees with the batch's %q", flag, value, *field)
				}
				*field = value
				return nil
			}
			if err := fill("via", via, &in.Via); err != nil {
				return err
			}
			if err := fill("run-id", runID, &in.RunID); err != nil {
				return err
			}
			if in.CodeRevision != "" {
				if flags.Changed("code-rev") && !strings.EqualFold(codeRev, in.CodeRevision) {
					return fmt.Errorf("--code-rev %q disagrees with the batch's code_revision %q", codeRev, in.CodeRevision)
				}
			} else {
				rev, err := gitCodeRev(codeRev, allowDirty)
				if err != nil {
					return err
				}
				in.CodeRevision = rev
			}
			if in.RunID == "" {
				in.RunID = uuid.NewString()
			}

			client := clientFor()
			ws := getWorkspace()
			raw, err := client.CreateItemVerifications(ws, args[0], in)
			if err != nil {
				return err
			}
			if formatFlag == "json" {
				_, err := os.Stdout.Write(append(raw, '\n'))
				return err
			}
			var out struct {
				Ref           string                    `json:"ref"`
				RunID         string                    `json:"run_id"`
				Verifications []models.ItemVerification `json:"verifications"`
			}
			if err := json.Unmarshal(raw, &out); err != nil {
				return fmt.Errorf("decode the answer: %w", err)
			}
			if out.Ref == "" {
				out.Ref = args[0]
			}
			if out.RunID == "" {
				out.RunID = in.RunID
			}
			fmt.Printf("Recorded %d verdict(s) on %s (run %s", len(in.Results), out.Ref, out.RunID)
			if in.CodeRevision != "" {
				fmt.Printf(", at %s", shortRev(in.CodeRevision))
			}
			fmt.Println(")")
			for _, v := range out.Verifications {
				fmt.Printf("  %s %s (%s)\n", v.CriterionID, v.Verdict, v.State)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&evidence, "evidence", "", "evidence for every verdict in the call: a test name, file:line, or why it can't be told")
	cmd.Flags().StringVar(&evidenceURL, "evidence-url", "", "an http(s) URL backing every verdict in the call (a CI run, a PR)")
	cmd.Flags().StringVar(&codeRev, "code-rev", "auto", "auto (HEAD of the git checkout you are in, none outside one), none, or a full 40-hex commit SHA")
	cmd.Flags().StringVar(&via, "via", "", "the item that did the work (e.g. TASK-9)")
	cmd.Flags().StringVar(&runID, "run-id", "", "a UUID naming this verify pass (default: a new one)")
	cmd.Flags().BoolVar(&allowDirty, "allow-dirty", false, "under --code-rev auto, record HEAD even when tracked files have uncommitted changes")
	cmd.Flags().BoolVar(&useStdin, "stdin", false, "read a JSON batch with per-criterion evidence from stdin")
	return cmd
}

// parseVerdictPairs turns AC-N=<verdict> arguments into results.
func parseVerdictPairs(pairs []string) ([]cli.VerificationResult, error) {
	if len(pairs) == 0 {
		return nil, errors.New("name at least one verdict as AC-N=<verdict> (pass, fail or cant_tell), or pass --stdin")
	}
	seen := map[string]bool{}
	out := make([]cli.VerificationResult, 0, len(pairs))
	for _, p := range pairs {
		crit, verdict, ok := strings.Cut(p, "=")
		crit, verdict = strings.TrimSpace(crit), strings.TrimSpace(verdict)
		if !ok || crit == "" {
			return nil, fmt.Errorf("%q is not AC-N=<verdict>", p)
		}
		if !models.ValidVerdict(verdict) {
			return nil, fmt.Errorf("%q: the verdict must be pass, fail or cant_tell", p)
		}
		if seen[crit] {
			return nil, fmt.Errorf("%s is named more than once", crit)
		}
		seen[crit] = true
		out = append(out, cli.VerificationResult{Criterion: crit, Verdict: verdict})
	}
	return out, nil
}

// gitCodeRev resolves --code-rev. auto is HEAD inside a git checkout (and
// refuses uncommitted changes to tracked files unless allowDirty), and no
// revision outside one or before the first commit.
func gitCodeRev(mode string, allowDirty bool) (string, error) {
	mode = strings.TrimSpace(mode)
	switch mode {
	case "none":
		return "", nil
	case "auto":
	case "":
		return "", errors.New("--code-rev must be auto, none or a commit SHA")
	default:
		return mode, nil
	}
	if !inGitCheckout() {
		return "", nil
	}
	status, err := gitOutput("status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return "", fmt.Errorf("read the git checkout's status: %w", err)
	}
	if status != "" && !allowDirty {
		return "", errors.New("the git checkout has uncommitted changes to tracked files, so HEAD is not the code being verified; commit them, pass --allow-dirty to record HEAD anyway, or --code-rev none")
	}
	head, err := gitOutput("rev-parse", "--verify", "-q", "HEAD")
	if err != nil {
		return "", nil
	}
	return head, nil
}

func inGitCheckout() bool {
	out, err := gitOutput("rev-parse", "--is-inside-work-tree")
	return err == nil && out == "true"
}

// gitOutput runs git in the current directory and returns its trimmed stdout.
func gitOutput(args ...string) (string, error) {
	var stdout bytes.Buffer
	c := exec.Command("git", args...)
	c.Stdout, c.Stderr = &stdout, io.Discard
	if err := c.Run(); err != nil {
		return "", err
	}
	return strings.TrimSpace(stdout.String()), nil
}

func shortRev(rev string) string {
	if len(rev) > 12 {
		return rev[:12]
	}
	return rev
}

// revAnnotation is what the local checkout says about a recorded revision.
// It is computed client-side and never sent anywhere.
type revAnnotation struct {
	behind      int
	known       bool // behind is set
	unknown     bool // the revision is not in local history
	notAncestor bool // the revision is known but not in HEAD's history
}

// annotateRevisions looks each revision up in the current checkout. It
// returns nil outside a git checkout.
func annotateRevisions(revs []string) map[string]revAnnotation {
	if !inGitCheckout() {
		return nil
	}
	out := map[string]revAnnotation{}
	for _, rev := range revs {
		if rev == "" {
			continue
		}
		if _, done := out[rev]; done {
			continue
		}
		if _, err := gitOutput("cat-file", "-e", rev+"^{commit}"); err != nil {
			out[rev] = revAnnotation{unknown: true}
			continue
		}
		// rev..HEAD counts only HEAD's side, so a revision ahead of HEAD
		// or on a sibling branch would read as 0 or N behind. Only an
		// ancestor of HEAD is behind it by a count.
		if _, err := gitOutput("merge-base", "--is-ancestor", rev, "HEAD"); err != nil {
			out[rev] = revAnnotation{notAncestor: true}
			continue
		}
		n, err := gitOutput("rev-list", "--count", rev+"..HEAD")
		if err != nil {
			continue
		}
		if behind, err := strconv.Atoi(n); err == nil {
			out[rev] = revAnnotation{behind: behind, known: true}
		}
	}
	return out
}

func verificationsCmd() *cobra.Command {
	return verificationsCmdWithClient(func() *cli.Client {
		client, _ := getClient()
		return client
	})
}

func verificationsCmdWithClient(clientFor func() *cli.Client) *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:   "verifications <ref>",
		Short: "Show the verdicts recorded on an item's acceptance criteria",
		Long: `Show the latest verdict per acceptance criterion, or the whole history
with --all, each with its state (current, criterion_changed,
criterion_removed, superseded) and the server's advisory possibly_stale hint.

Inside a git checkout, each recorded code revision is looked up locally:
code_behind is how many commits HEAD is ahead of it (only when it is in
HEAD's history), not_in_head_history says it is a local commit HEAD does not
contain (ahead of HEAD or on another branch), and unknown_revision says it is
not in local history. --format json prints the server's answer with only
those keys added, where they can be computed.`,
		Example: `  pad item verifications PLAN-3
  pad item verifications PLAN-3 --all --format json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := clientFor()
			ws := getWorkspace()
			raw, err := client.ListItemVerifications(ws, args[0], all)
			if err != nil {
				return err
			}
			var view struct {
				Ref           string                    `json:"ref"`
				Criteria      []string                  `json:"criteria"`
				Verifications []models.ItemVerification `json:"verifications"`
			}
			if err := json.Unmarshal(raw, &view); err != nil {
				return fmt.Errorf("decode the verifications: %w", err)
			}
			revs := make([]string, len(view.Verifications))
			for i, v := range view.Verifications {
				revs[i] = v.CodeRevision
			}
			notes := annotateRevisions(revs)

			if formatFlag == "json" {
				return printAnnotatedVerifications(raw, revs, notes)
			}

			if view.Ref == "" {
				view.Ref = args[0]
			}
			fmt.Printf("%s criteria: %s\n", view.Ref, orDash(strings.Join(view.Criteria, ", ")))
			if len(view.Verifications) == 0 {
				fmt.Println("No verdicts recorded.")
				return nil
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "CRITERION\tVERDICT\tSTATE\tREVISION\tLOCAL\tPOSSIBLY STALE\tVERIFIER\tTIME")
			for _, v := range view.Verifications {
				local := "-"
				if a, ok := notes[v.CodeRevision]; ok {
					switch {
					case a.unknown:
						local = "unknown revision"
					case a.notAncestor:
						local = "not in HEAD's history"
					case a.behind == 0:
						local = "at HEAD"
					default:
						local = strconv.Itoa(a.behind) + " behind"
					}
				}
				stale := "-"
				if h := v.PossiblyStale; h != nil {
					stale = h.Via + " merged " + shortRev(h.MergedSHA)
				}
				who := v.AgentName
				if who == "" {
					who = v.CreatedBy
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", v.CriterionID, v.Verdict, v.State,
					orDash(shortRev(v.CodeRevision)), local, stale, orDash(who), v.CreatedAt)
			}
			return tw.Flush()
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "the whole history, not only the latest verdict per criterion")
	return cmd
}

// printAnnotatedVerifications prints the server's answer, verbatim when
// there is nothing to add, else with code_behind / unknown_revision added to
// the rows they describe (revs is the rows' revisions, in order).
func printAnnotatedVerifications(raw []byte, revs []string, notes map[string]revAnnotation) error {
	if len(notes) == 0 {
		_, err := os.Stdout.Write(append(raw, '\n'))
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var body map[string]any
	if err := dec.Decode(&body); err != nil {
		return fmt.Errorf("decode the verifications: %w", err)
	}
	rows, _ := body["verifications"].([]any)
	for i, r := range rows {
		row, ok := r.(map[string]any)
		if !ok || i >= len(revs) {
			continue
		}
		a, ok := notes[revs[i]]
		switch {
		case !ok:
		case a.unknown:
			row["unknown_revision"] = true
		case a.notAncestor:
			row["not_in_head_history"] = true
		case a.known:
			row["code_behind"] = a.behind
		}
	}
	out, err := json.Marshal(body)
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(append(out, '\n'))
	return err
}
