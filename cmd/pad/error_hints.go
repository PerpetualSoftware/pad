package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/config"
	"github.com/PerpetualSoftware/pad/internal/hints"
)

func init() {
	cli.SetHintsDisabledHook(hintsDisabled)
}

// recoveryHintError wraps an error with a one-line recovery hint printed on stderr
// after all other error output. Error() returns the underlying error text
// unchanged so existing callers and classifiers see the exact same message.
type recoveryHintError struct {
	err  error
	hint string
}

func (e *recoveryHintError) Error() string { return e.err.Error() }
func (e *recoveryHintError) Unwrap() error { return e.err }

// currentArgs overrides os.Args[1:] when runRoot drives execution (including tests).
var currentArgs []string

// hintsDisabled reports whether recovery hints are turned off via --no-hints,
// PAD_NO_HINTS, or a raw --no-hints token appearing before a bare "--" in argv
// (needed when pflag aborts on an earlier unknown flag before parsing --no-hints).
func hintsDisabled() bool {
	if noHintsFlag || cli.HintsDisabledByEnv() {
		return true
	}
	args := currentArgs
	if args == nil && len(os.Args) > 1 {
		args = os.Args[1:]
	}
	return hasNoHintsArg(args)
}

func hasNoHintsArg(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "--no-hints" {
			return true
		}
		if val, ok := strings.CutPrefix(a, "--no-hints="); ok {
			switch strings.ToLower(strings.TrimSpace(val)) {
			case "1", "true", "yes":
				return true
			}
		}
	}
	return false
}

// runRoot executes the CLI with the given argv and streams, returning the
// process exit code (0 on success, 1 on error).
func runRoot(args []string, stdout, stderr io.Writer) int {
	prevArgs := currentArgs
	currentArgs = args
	defer func() { currentArgs = prevArgs }()

	root := newRootCmd()
	root.SetArgs(args)
	setRootStreams(root, stdout, stderr)

	cmd, err := root.ExecuteC()
	if err != nil {
		writeRootStructuredError(stderr, err)
		writeHintLine(stderr, cmd, err)
		return 1
	}
	return 0
}

// setRootStreams points cobra at stdout and stderr, but leaves its defaults
// alone for the real process streams: with no writer set, OutOrStderr()
// prints to stderr, and setting os.Stdout would move those lines onto
// stdout, where scripts read results.
func setRootStreams(root *cobra.Command, stdout, stderr io.Writer) {
	if stdout != io.Writer(os.Stdout) {
		root.SetOut(stdout)
	}
	if stderr != io.Writer(os.Stderr) {
		root.SetErr(stderr)
	}
}

// writeHintLine prints a single trailing `Hint: <text>` line when hints are
// enabled and a recovery hint is available. It runs after writeRootStructuredError
// (including the op-key line) so the hint is always the last line on stderr.
func writeHintLine(w io.Writer, cmd *cobra.Command, err error) {
	if err == nil || hintsDisabled() {
		return
	}
	hint := strings.TrimSpace(resolveHint(cmd, err))
	if hint == "" {
		return
	}
	fmt.Fprintf(w, "Hint: %s\n", hint)
}

func resolveHint(cmd *cobra.Command, err error) string {
	var he *recoveryHintError
	if errors.As(err, &he) && strings.TrimSpace(he.hint) != "" {
		return he.hint
	}
	var apiErr *cli.APIError
	if errors.As(err, &apiErr) && strings.TrimSpace(apiErr.Hint) != "" {
		return apiErr.Hint
	}
	if h := unauthorizedHint(cmd, err); h != "" {
		return h
	}
	if h := rootGuessHint(cmd, err); h != "" {
		return h
	}
	if apiErr != nil {
		if h := workspaceGuessHint(apiErr); h != "" {
			return h
		}
	}
	return ""
}

// isDestructiveCommandName reports commands that recovery hints must never
// suggest: anything that deletes, removes, overwrites, revokes, resets,
// undoes a relationship or otherwise discards state. The "un" prefix covers
// unlink, unblock, unremind, uninstall and their kin.
func isDestructiveCommandName(name string) bool {
	lower := strings.ToLower(name)
	switch lower {
	case "delete", "rm", "remove", "prune", "purge", "move", "mv", "bulk-update", "restore",
		"reset", "reset-password", "revoke", "redact", "rotate", "migrate-to-pg", "set-aside",
		"clear", "disable", "disarm", "stop", "decline", "dismiss", "waive", "logout",
		"release-cloud", "repair-nul":
		return true
	}
	if strings.HasPrefix(lower, "un") {
		return true
	}
	return strings.HasSuffix(lower, "-delete") || strings.HasSuffix(lower, "-purge") || strings.HasSuffix(lower, "-remove")
}

// isDestructiveFlagName reports flags a nearest-flag hint must never suggest:
// ones that force, overwrite, clear or remove, or skip a safety check.
func isDestructiveFlagName(name string) bool {
	lower := strings.ToLower(name)
	switch lower {
	case "force", "replace", "yes", "overwrite-pending-edits", "allow-dirty", "allow-draft":
		return true
	}
	return strings.HasPrefix(lower, "clear-") || strings.HasPrefix(lower, "remove-") || strings.HasPrefix(lower, "delete")
}

// subcommandHint suggests up to three non-hidden, non-destructive subcommands
// of cmd whose names or aliases are close to input.
func subcommandHint(cmd *cobra.Command, input string) string {
	var cands []string
	canonical := make(map[string]string)

	for _, sub := range cmd.Commands() {
		if sub.Hidden || sub.Name() == "help" {
			continue
		}
		name := sub.Name()
		if isDestructiveCommandName(name) {
			continue
		}
		cands = append(cands, name)
		canonical[strings.ToLower(name)] = name
		for _, alias := range sub.Aliases {
			if isDestructiveCommandName(alias) {
				continue
			}
			cands = append(cands, alias)
			lowerAlias := strings.ToLower(alias)
			if _, exists := canonical[lowerAlias]; !exists {
				canonical[lowerAlias] = name
			}
		}
	}

	if len(cands) == 0 {
		return ""
	}

	matches := hints.Nearest(input, cands, len(cands))
	if len(matches) == 0 {
		return ""
	}

	path := cmd.CommandPath()
	seen := make(map[string]struct{}, 3)
	var suggestions []string
	for _, m := range matches {
		name := canonical[strings.ToLower(m)]
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		suggestions = append(suggestions, path+" "+name)
		if len(suggestions) == 3 {
			break
		}
	}
	if len(suggestions) == 0 {
		return ""
	}
	return "did you mean: " + strings.Join(suggestions, ", ") + "?"
}

type rootGuess struct {
	hint string
	path []string
	flag string
}

var rootGuessTable = map[string]rootGuess{
	"version": {hint: "pad --version", flag: "version"},
	"list":    {hint: "pad item list <collection>", path: []string{"item", "list"}},
	"show":    {hint: "pad item show <ref>", path: []string{"item", "show"}},
	"create":  {hint: `pad item create <collection> "title"`, path: []string{"item", "create"}},
	"comment": {hint: `pad item comment <ref> "message"`, path: []string{"item", "comment"}},
	"search":  {hint: "pad item search <query>", path: []string{"item", "search"}},
	"status":  {hint: "pad project dashboard", path: []string{"project", "dashboard"}},
}

var reUnknownRootCommand = regexp.MustCompile(`^unknown command "([^"]+)" for "pad"`)

func rootGuessHint(cmd *cobra.Command, err error) string {
	if cmd == nil || cmd.Parent() != nil {
		return ""
	}
	m := reUnknownRootCommand.FindStringSubmatch(err.Error())
	if len(m) < 2 {
		return ""
	}
	if entry, ok := rootGuessTable[strings.ToLower(m[1])]; ok {
		return entry.hint
	}
	return ""
}

func fullCommandUse(cmd *cobra.Command) string {
	if cmd.HasParent() {
		return cmd.Parent().CommandPath() + " " + cmd.Use
	}
	return cmd.Use
}

func commandHasFlag(cmd *cobra.Command, name string) bool {
	if f := cmd.Flags().Lookup(name); f != nil && !f.Hidden {
		return true
	}
	if f := cmd.InheritedFlags().Lookup(name); f != nil && !f.Hidden {
		return true
	}
	return false
}

// flagHint returns a recovery hint for an unknown flag on cmd, or "" when no
// confident suggestion exists.
func flagHint(cmd *cobra.Command, name string) string {
	if cmd == nil || name == "" {
		return ""
	}
	switch strings.ToLower(name) {
	case "body", "message", "text", "m":
		if strings.Contains(cmd.Use, "[message]") {
			return fmt.Sprintf("the message is the second argument: %s, or pass --stdin", fullCommandUse(cmd))
		}
		if commandHasFlag(cmd, "content") {
			return `use --content "..." or --stdin`
		}
	case "fields":
		if commandHasFlag(cmd, "field") {
			return "use --field key=value (repeatable)"
		}
	}

	if len([]rune(name)) < 2 {
		return ""
	}

	var flagNames []string
	seen := make(map[string]struct{})
	addFlags := func(fs *pflag.FlagSet) {
		fs.VisitAll(func(f *pflag.Flag) {
			if f.Hidden || isDestructiveFlagName(f.Name) {
				return
			}
			if _, dup := seen[f.Name]; dup {
				return
			}
			seen[f.Name] = struct{}{}
			flagNames = append(flagNames, f.Name)
		})
	}
	addFlags(cmd.Flags())
	addFlags(cmd.InheritedFlags())

	matches := hints.Nearest(name, flagNames, 3)
	if len(matches) == 0 {
		return ""
	}
	formatted := make([]string, len(matches))
	for i, m := range matches {
		formatted[i] = "--" + m
	}
	return "did you mean " + strings.Join(formatted, ", ") + "?"
}

const noWorkspaceHint = "pass --workspace <slug> (pad workspace list shows yours), or run pad workspace link <slug> here"

func writeWorkspaceDetectError(w io.Writer, err error) {
	fmt.Fprintf(w, "Error: %v\n", err)
	if !hintsDisabled() && strings.Contains(err.Error(), "no workspace linked") {
		fmt.Fprintf(w, "Hint: %s\n", noWorkspaceHint)
	}
}

func loadHintConfig() *config.Config {
	cfg, err := loadConfig()
	if err != nil {
		return nil
	}
	applyPadTomlOverride(cfg)
	if !cfg.IsConfigured() {
		return nil
	}
	return cfg
}

// unauthorizedHintConfig loads the configured server target for 401 hints.
// Replaced in tests.
var unauthorizedHintConfig = defaultUnauthorizedHintConfig

func defaultUnauthorizedHintConfig() *config.Config {
	return loadHintConfig()
}

// unauthorizedHintSignInStored reports whether PAD_TOKEN or a saved
// credential is present for baseURL. Replaced in tests.
var unauthorizedHintSignInStored = defaultSignInStored

func defaultSignInStored(baseURL string) bool {
	if cli.EnvTokenFor(baseURL) != "" {
		return true
	}
	store, err := cli.LoadStore()
	if err != nil {
		return false
	}
	return store.Get(baseURL) != nil
}

// unauthorizedHint names the server that answered 401 and how to sign in or
// reach another server, because a 401 error carries no host of its own. It
// makes no network calls and skips commands under `pad auth`.
func unauthorizedHint(cmd *cobra.Command, err error) string {
	if !isUnauthorizedError(err) || isUnderAuthCommand(cmd) {
		return ""
	}
	cfg := unauthorizedHintConfig()
	if cfg == nil {
		return ""
	}
	baseURL := strings.TrimRight(cfg.BaseURL(), "/")
	if baseURL == "" {
		return ""
	}
	shown := hintDisplayURL(baseURL)
	if shown == "" {
		return ""
	}
	stored := unauthorizedHintSignInStored(baseURL)
	login := cli.LoginCommand()
	if cfg.ManagesLocalServer() {
		if stored {
			return fmt.Sprintf("%s is the local server pad starts when no .pad.toml names another, and it refused the stored sign-in. Run %s to sign in again, or to reach another server, run from a directory linked to it or pass --url", shown, login)
		}
		return fmt.Sprintf("%s is the local server pad starts when no .pad.toml names another, and no sign-in is stored for it. To reach another server, run from a directory linked to it or pass --url; to use this one, run %s", shown, login)
	}
	if stored {
		return fmt.Sprintf("%s refused the stored sign-in. Run %s to sign in again, or check --url, PAD_URL and .pad.toml if you meant another server", shown, login)
	}
	return fmt.Sprintf("no sign-in is stored for %s. Run %s, or check --url, PAD_URL and .pad.toml if you meant another server", shown, login)
}

// hintDisplayURL returns baseURL without any userinfo, so a hint never
// prints a password embedded in a configured URL. A URL that does not parse
// returns "" and the hint is skipped.
func hintDisplayURL(baseURL string) string {
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" {
		return ""
	}
	u.User = nil
	return strings.TrimRight(u.String(), "/")
}

func isUnauthorizedError(err error) bool {
	var apiErr *cli.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Code == "unauthorized" || (apiErr.Status == http.StatusUnauthorized && apiErr.Code == "")
	}
	var statusErr *cli.StatusError
	if errors.As(err, &statusErr) {
		return statusErr.Status == http.StatusUnauthorized
	}
	return false
}

func isUnderAuthCommand(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		if c.Name() == "auth" {
			return true
		}
	}
	return false
}

// newWorkspaceHintClient constructs a client for best-effort workspace lookup
// on scope=workspace errors. Replaced in tests to inject an isolated client.
var newWorkspaceHintClient = defaultWorkspaceHintClient

func defaultWorkspaceHintClient() *cli.Client {
	cfg := loadHintConfig()
	if cfg == nil {
		return nil
	}
	return cli.NewClientFromURL(cfg.BaseURL())
}

func workspaceGuessHint(apiErr *cli.APIError) string {
	if apiErr == nil || apiErr.Hint != "" || len(apiErr.Details) == 0 {
		return ""
	}
	var detail struct {
		Scope string `json:"scope"`
	}
	if json.Unmarshal(apiErr.Details, &detail) != nil || detail.Scope != "workspace" {
		return ""
	}

	client := newWorkspaceHintClient()
	if client == nil {
		return ""
	}
	workspaces, err := client.ListWorkspaces()
	if err != nil || len(workspaces) == 0 {
		return ""
	}

	slugs := make([]string, 0, len(workspaces))
	for _, ws := range workspaces {
		if ws.Slug != "" {
			slugs = append(slugs, ws.Slug)
		}
	}
	if len(slugs) == 0 {
		return ""
	}

	requested := workspaceFlag
	if requested == "" {
		requested, _ = cli.DetectWorkspace("")
	}
	if requested == "" {
		requested = workspaceSlugFromRequestPath(apiErr.RequestPath)
	}

	if near := hints.Nearest(requested, slugs, 3); len(near) > 0 {
		quoted := make([]string, len(near))
		for i, s := range near {
			quoted[i] = fmt.Sprintf("%q", s)
		}
		return "did you mean workspace " + strings.Join(quoted, ", ") + "?"
	}

	if len(slugs) > 8 {
		slugs = slugs[:8]
	}
	return "your workspaces: " + strings.Join(slugs, ", ")
}

func workspaceSlugFromRequestPath(reqPath string) string {
	const prefix = "/api/v1/workspaces/"
	rest, ok := strings.CutPrefix(reqPath, prefix)
	if !ok || rest == "" {
		return ""
	}
	seg, _, _ := strings.Cut(rest, "/")
	if seg == "" {
		return ""
	}
	if unescaped, err := url.PathUnescape(seg); err == nil {
		return unescaped
	}
	return seg
}
