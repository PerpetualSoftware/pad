package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"

	"github.com/PerpetualSoftware/pad/internal/cmdhelp"
)

// Dispatcher executes a pad CLI command on behalf of a tool call. It
// always returns a *CallToolResult — error paths set IsError on
// the result so MCP clients see structured stderr without having to
// distinguish protocol errors from tool errors.
//
// Two implementations ship:
//
//   - ExecDispatcher (this file) — shells out to the pad binary with
//     cliArgs. Used by `pad mcp serve` for local stdio MCP, where the
//     subprocess inherits the user's credentials from `~/.pad/credentials.json`.
//   - HTTPHandlerDispatcher (dispatch_http.go) — calls pad-cloud's
//     HTTP handlers in-process with the requesting user attached to
//     the request context. Used by the future `/mcp` endpoint
//     (PLAN-943 TASK-950) where the dispatcher serves multiple OAuth
//     users from a single process and can't safely shell out.
//
// Both consume the same cliArgs (built by BuildCLIArgs) so the
// registry stays transport-agnostic. The HTTP dispatcher additionally
// reads the original JSON input map via DispatchInputFromContext so it
// doesn't have to reverse-parse cliArgs back to typed values; the
// registry attaches that input via WithDispatchInput before calling
// Dispatch.
type Dispatcher interface {
	Dispatch(ctx context.Context, cmdPath []string, cliArgs []string) (*CallToolResult, error)
}

// dispatchInputKey is the unexported context-key type used to forward
// the original MCP tool-call JSON arguments from the registry to a
// dispatcher implementation. Unexported so callers can only set/read
// it via WithDispatchInput / DispatchInputFromContext, which keeps the
// type discipline obvious.
type dispatchInputKey struct{}

// WithDispatchInput returns ctx decorated with the original MCP tool-
// call JSON input map. Called from the registry's tool handler before
// invoking Dispatch. ExecDispatcher ignores it (it dispatches via
// cliArgs); HTTPHandlerDispatcher reads it to build a structured HTTP
// body without reverse-parsing CLI flags.
func WithDispatchInput(ctx context.Context, input map[string]any) context.Context {
	if input == nil {
		return ctx
	}
	return context.WithValue(ctx, dispatchInputKey{}, input)
}

// DispatchInputFromContext returns the original MCP tool-call JSON
// input attached by WithDispatchInput, or nil if none. Safe to call
// on any context.
func DispatchInputFromContext(ctx context.Context) map[string]any {
	v, _ := ctx.Value(dispatchInputKey{}).(map[string]any)
	return v
}

// mergeDispatchInput returns a copy of the user-supplied MCP input
// augmented with the same default injections BuildCLIArgs applies —
// session workspace, root flags — so the dispatcher receives the
// effective input rather than a partial map. Pure function (no
// mutation of `input`); safe to call with a nil input map.
//
// HTTPHandlerDispatcher reads the merged map via
// DispatchInputFromContext to build a structured request body without
// reverse-parsing CLI flags. ExecDispatcher ignores it (it dispatches
// via cliArgs).
func mergeDispatchInput(input map[string]any, sessionWorkspace string, rootFlags map[string]string) map[string]any {
	out := make(map[string]any, len(input)+len(rootFlags)+1)
	for k, v := range input {
		out[k] = v
	}
	if _, ok := out["workspace"]; !ok && sessionWorkspace != "" {
		out["workspace"] = sessionWorkspace
	}
	for k, v := range rootFlags {
		if startupOnlyRootFlag(rootFlags, k) {
			delete(out, MCPPropertyName(k))
		}
		if v == "" {
			continue
		}
		// MCP property names are snake_case (TASK-964) — translate
		// rootFlags' kebab-case keys before checking collision.
		propName := MCPPropertyName(k)
		if _, ok := out[propName]; ok {
			continue
		}
		out[propName] = v
	}
	return out
}

// startupOnlyRootFlag reports whether rootFlags captured name at startup and
// only the startup value counts: a tool input of the same name is ignored, set
// or not. --profile is the identity the operator started this server with, so
// an agent must not switch or drop it (TASK-5255). An input may still override
// any other root flag, such as --url.
func startupOnlyRootFlag(rootFlags map[string]string, name string) bool {
	_, captured := rootFlags[name]
	return captured && name == "profile"
}

// ExecDispatcher shells out to the pad binary at Binary. stdout is
// returned as Text content; if it parses as JSON the result is also
// surfaced via StructuredContent so MCP clients can consume it
// natively. Non-zero exit returns an IsError-flagged result with a
// structured ErrorEnvelope (TASK-973) — stderr is classified into a
// closed-set ErrorCode so agents can branch on the code rather than
// parsing free-form text.
type ExecDispatcher struct {
	// Binary is the path to the pad executable. Required.
	Binary string

	// RootArgs are pre-formatted root-flag tokens (e.g. ["--url", X])
	// to forward to every spawned subprocess. Same data as the
	// rootFlags map carried by RegistryOptions but pre-flattened so
	// the dispatcher doesn't re-iterate it on every Dispatch call.
	// Used by the WorkspaceLister side-channel — when classifyExecError
	// needs to populate available_workspaces, it spawns
	// `pad workspace list` with these flags so it hits the same
	// endpoint as the original failed call.
	RootArgs []string

	// ResponseMaxBytes caps the buffered stdout of any single subprocess call.
	// Zero uses defaultResponseMaxBytes (32 MiB).
	ResponseMaxBytes int64
}

// Dispatch runs `<Binary> <cmdPath...> <cliArgs...>` and packages the
// output for an MCP client.
func (d *ExecDispatcher) Dispatch(ctx context.Context, cmdPath []string, cliArgs []string) (*CallToolResult, error) {
	if len(cmdPath) > 0 && cmdPath[0] == "board" {
		return NewErrorResult(ErrorPayload{Code: ErrServerError, Message: "pad_board requires the remote HTTP MCP transport with Apps enabled"}), nil
	}
	if len(cmdPath) > 0 && cmdPath[0] == "plan-progress" {
		return NewErrorResult(ErrorPayload{Code: ErrServerError, Message: "pad_plan_progress requires the remote HTTP MCP transport with Apps enabled"}), nil
	}
	if d.Binary == "" {
		return errorResult("dispatcher: binary path not configured"), nil
	}
	// THIS dispatcher is the stdio door. `--field key=value` carries text: a
	// nested object or array has no such encoding (BUG-2850), and a number or
	// boolean would reach the CLI as a string it types only by the schema. On
	// item create and update every non-string `fields` value is therefore
	// sent as one `--fields-json` object, which the CLI decodes with JSON
	// types intact, the shape the remote door sends (TASK-3611). Any other
	// command still refuses a structured value loudly rather than dropping it.
	//
	// This lives HERE, not in BuildCLIArgs, because BuildCLIArgs runs for
	// BOTH transports — env.Dispatch calls it before handing off to whichever
	// Dispatcher is configured (BUG-2850).
	cliArgs, err := stdioTypedFieldArgs(cmdPath, DispatchInputFromContext(ctx), cliArgs)
	if err != nil {
		return validationFailedFromBuildErr(strings.Join(cmdPath, " "), err), nil
	}
	full := append(append([]string{}, cmdPath...), cliArgs...)
	cmd := exec.CommandContext(ctx, d.Binary, full...)
	cmd.Env = withEnvVar(os.Environ(), padHintsEmitEnv, "json")
	cmd.Env = withEnvVar(cmd.Env, padMCPStdioEnv, "1")
	// Always set, so an inherited value never applies.
	cmd.Env = withEnvVar(cmd.Env, padMCPBodyLinesEnv, bodyLines(ctx))
	limit := d.responseMaxBytes()
	stdout, stderr, exceeded, err := runCapped(cmd, limit)
	if exceeded {
		return execTooLargeResult(strings.Join(cmdPath, " "), limit, err == nil), nil
	}
	if err != nil {
		// Classify into the structured envelope. WorkspaceLister
		// uses the same dispatcher (recursive in spirit but a fresh
		// subprocess) to enrich no_workspace / unknown_workspace
		// errors with available_workspaces.
		return classifyExecError(ctx, cmdPath, err, stderr, d), nil
	}
	out := string(stdout)
	// If stdout is JSON, surface it as structured content alongside
	// the text fallback. This is what `--format json` emits for most
	// pad commands; clients that parse structured content (Claude
	// Desktop, Cursor) get richer rendering.
	return attachNextSteps(packageJSONResult(out), parsePadNextStderr(stderr)), nil
}

// packageJSONResult converts a CLI stdout string into an MCP tool
// result. JSON bodies surface as structuredContent; non-JSON falls
// back to text. Top-level arrays are wrapped in `{items: [...]}` so
// MCP host validators (Claude Desktop) accept the structured shape —
// without the wrap they reject the tool call with "expected: record"
// (BUG-985 bug 3).
//
// Item-shaped objects also get their `fields` and `tags` properties
// normalized — parsing JSON-encoded strings into native objects/arrays
// and stripping duplicated keys from both string-encoded and already-
// native `fields` objects (BUG-991, BUG-992, BUG-4812).
//
// Shared between ExecDispatcher and HTTPHandlerDispatcher's
// packageHTTPResponse so both transports produce the same wire
// shape.
func packageJSONResult(out string) *CallToolResult {
	trimmed := strings.TrimSpace(out)
	if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
		return textResult(out)
	}
	var parsed any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return textResult(out)
	}
	parsed = normalizeStringEncodedJSONFields(parsed)
	if arr, ok := parsed.([]any); ok {
		// Wrap top-level arrays. MCP host validators (Claude Desktop)
		// require `structuredContent` to be an object/record, not an
		// array. The original JSON text is still returned as the text
		// fallback so clients that don't parse structured content keep
		// seeing the raw shape they used to.
		return structuredResult(map[string]any{"items": arr}, out)
	}
	return structuredResult(parsed, out)
}

// normalizeStringEncodedJSONFields recursively walks a parsed JSON
// value and normalizes `fields` and `tags` properties in both shapes:
// JSON-encoded strings (from the REST API / `models.Item`) and already-
// native JSON objects/arrays (from `pad item show --format json`,
// BUG-4812). String-encoded values are parsed and substituted, and
// `implementation_notes` and `decision_log` are dropped from the parsed
// `fields` object because those entries duplicate the top-level arrays
// the server hydrates onto each full item (BUG-992); a full item's
// native `fields` object gets the same treatment. Neither recurses into
// that `fields` object. A native `fields` object on any other shape
// (the list summary carries no top-level copies) is walked as before
// and keeps both keys.
//
// Why: the server-side `models.Item` carries `Fields` and `Tags` as
// JSON-string columns (a SQLite-era choice that propagated through
// the API contract), while `pad item show --format json` emits them
// natively. Accepting both shapes at the MCP boundary keeps both
// transports producing the same wire output.
//
// The walk handles every common item shape:
//   - Single-item responses (top-level item object).
//   - Item arrays (item list, dashboard.active_items, comment lists).
//   - Nested items (dashboard.recent_activity[].item, parent_*).
//
// Strings that don't parse as JSON pass through unchanged — covers
// hand-written field values that happen to share a key name.
func normalizeStringEncodedJSONFields(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if k == "fields" || k == "tags" {
				switch typed := val.(type) {
				case string:
					if parsed, ok := tryParseEmbeddedJSON(typed); ok {
						if k == "fields" {
							parsed = stripDuplicatedFieldsKeys(parsed)
						}
						x[k] = parsed
						continue
					}
				case map[string]any:
					// A full models.Item (it carries workspace_id) always
					// arrived with string-encoded fields until BUG-4812 made
					// `item show --format json` send them native: treat it
					// exactly like the parsed string. Any other native fields
					// map (the list summary shape, which has no top-level
					// implementation_notes or decision_log to duplicate)
					// keeps its old path below.
					if _, full := x["workspace_id"]; full && k == "fields" {
						x[k] = stripDuplicatedFieldsKeys(typed)
						continue
					}
				}
			}
			x[k] = normalizeStringEncodedJSONFields(val)
		}
		return x
	case []any:
		for i, val := range x {
			x[i] = normalizeStringEncodedJSONFields(val)
		}
		return x
	default:
		return v
	}
}

// stripDuplicatedFieldsKeys removes implementation_notes and
// decision_log from a parsed fields object. The server hydrates both
// onto items as top-level arrays (item.ImplementationNotes,
// item.DecisionLog) by extracting them from the fields blob — so
// every response that carries the fields blob ALSO carries the
// arrays as top-level. Surfacing them inside fields too is a
// duplicate that bloats payloads and forces agents to dedupe.
//
// Per BUG-992 the top-level arrays are the canonical shape; the
// fields embed is a write-side artifact of how AppendImplementation*
// stores data. Stripping at the MCP boundary keeps the wire shape
// clean without coordinating a write-side migration.
//
// Returns the input unchanged when it isn't an object — defensive
// against hand-written fields values that aren't shaped as objects
// (rare but plausible if someone stuffs a primitive into the column).
func stripDuplicatedFieldsKeys(parsed any) any {
	m, ok := parsed.(map[string]any)
	if !ok {
		return parsed
	}
	for _, dup := range []string{"implementation_notes", "decision_log"} {
		delete(m, dup)
	}
	return m
}

// tryParseEmbeddedJSON attempts to parse s as JSON, returning the
// native value when it succeeds. Returns (nil, false) when the
// string is empty, doesn't start with `{` or `[`, or fails to
// unmarshal — leaves the caller free to keep the original string.
//
// We require the leading-brace check before attempting Unmarshal so
// hand-written values that happen to be quoted-but-numeric or
// quoted-but-bare strings don't get spuriously coerced into Go
// values agents weren't expecting.
func tryParseEmbeddedJSON(s string) (any, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, false
	}
	if !strings.HasPrefix(s, "{") && !strings.HasPrefix(s, "[") {
		return nil, false
	}
	var out any
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return nil, false
	}
	return out, true
}

// ListWorkspaces satisfies WorkspaceLister so error helpers can
// populate available_workspaces hints. Best-effort: if listing fails
// (no auth, network down, etc.) the caller treats an error as "no
// listing available" and surfaces the bare error envelope.
//
// Implementation note: spawns a fresh `pad workspace list --format
// json` subprocess. Adds one extra exec per error path that needs the
// hint — acceptable cost given how rare these errors are. Honors
// RootArgs so the listing hits the same server endpoint as the
// originally-failed call (e.g. --url for non-default servers).
func (d *ExecDispatcher) ListWorkspaces(ctx context.Context) ([]WorkspaceHint, error) {
	if d.Binary == "" {
		return nil, errors.New("dispatcher: binary path not configured")
	}
	args := []string{"workspace", "list", "--format", "json"}
	args = append(args, d.RootArgs...)
	cmd := exec.CommandContext(ctx, d.Binary, args...)
	limit := d.responseMaxBytes()
	stdout, stderr, exceeded, err := runCapped(cmd, limit)
	if exceeded {
		return nil, fmt.Errorf("workspace list: output exceeded %d-byte cap", limit)
	}
	if err != nil {
		return nil, fmt.Errorf("workspace list: %s", strings.TrimSpace(stderr))
	}
	return parseWorkspaceListJSON(string(stdout))
}

// parseWorkspaceListJSON decodes the JSON shape `pad workspace list
// --format json` emits into the WorkspaceHint slice. Lenient about
// optional fields — only `slug` is required; everything else gets
// zero values when absent.
func parseWorkspaceListJSON(body string) ([]WorkspaceHint, error) {
	body = strings.TrimSpace(body)
	if body == "" || body == "null" {
		return nil, nil
	}
	var raw []map[string]any
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		return nil, fmt.Errorf("decode workspace list: %w", err)
	}
	out := make([]WorkspaceHint, 0, len(raw))
	for _, w := range raw {
		slug, _ := w["slug"].(string)
		if slug == "" {
			continue
		}
		name, _ := w["name"].(string)
		isDefault, _ := w["default"].(bool)
		out = append(out, WorkspaceHint{Slug: slug, Name: name, Default: isDefault})
	}
	return out, nil
}

// BuildCLIArgs translates an MCP tool call's JSON arguments into the
// CLI argument list that should be appended after the command path.
// Pure function — no side effects, no subprocess — so it tests cleanly.
//
// Behaviour:
//   - cmdInfo.Args are emitted as positional arguments in their
//     declared order. Required args missing from input return an error.
//   - Repeatable args expand each element into a separate positional.
//   - cmdInfo.Flags are emitted as `--flag value` pairs in
//     alphabetical order (deterministic for tests). Bool flags are
//     presence-only (`--flag`, never `--flag=true`).
//   - Repeatable / slice-typed flags expand to repeated `--flag value`
//     pairs.
//   - Flags listed in flagsHiddenFromMCP (e.g. `stdin`) are dropped
//     defensively — they reference subprocess stdin which the MCP
//     transport doesn't pipe through.
//   - sessionWorkspace is appended as `--workspace <ws>` if the
//     command does NOT already define a `workspace` flag in the
//     input map AND sessionWorkspace is non-empty.
//   - rootFlags (e.g. `--url` captured at server startup) are
//     appended when the input doesn't already supply them. Empty
//     values in rootFlags are skipped. `--profile` always takes the
//     startup value (startupOnlyRootFlag).
//   - `--format json` is appended unless the input explicitly sets a
//     format flag (e.g. an agent specifically requests markdown).
//
// refuseStructuredFieldsOverCLI reports an error naming any `fields` keys whose
// value is a nested object or array — values the `--field key=value` CLI
// encoding cannot carry (BUG-2850).
//
// The message names the TRANSPORT rather than the value on purpose: the
// reporter's agent read PR #1159's "no defined write semantics" as a verdict
// on its data and rewrote seven playbooks' argument specs. This door cannot
// express the value; Pad can store it.
func refuseStructuredFieldsOverCLI(input map[string]any) error {
	native, ok := input[fieldsNativeKey].(map[string]any)
	if !ok {
		return nil
	}
	var keys []string
	for k, v := range native {
		switch v.(type) {
		case map[string]any, []any:
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	sort.Strings(keys)
	return fmt.Errorf(
		"fields.%s: a structured value cannot be written over the stdio transport, which sends --field key=value; "+
			"use the remote transport, or write the field with the CLI directly",
		strings.Join(keys, ", fields."))
}

// stdioTypedFieldArgs is the stdio door's encoding of the `fields` values
// that are not strings (TASK-3611): on the two commands that write fields,
// they move out of `--field key=value` (where BuildCLIArgs put the scalars)
// into one `--fields-json` object ahead of the positionals. Strings stay as
// --field, which carries them exactly. Any other command refuses a nested
// value, as before; its scalars are untouched.
func stdioTypedFieldArgs(cmdPath []string, input map[string]any, cliArgs []string) ([]string, error) {
	native, ok := input[fieldsNativeKey].(map[string]any)
	if !ok {
		return cliArgs, nil
	}
	if !(len(cmdPath) == 2 && cmdPath[0] == "item" && (cmdPath[1] == "create" || cmdPath[1] == "update")) {
		return cliArgs, refuseStructuredFieldsOverCLI(input)
	}
	typed := map[string]any{}
	for k, v := range native {
		if _, isString := v.(string); !isString {
			typed[k] = v
		}
	}
	if len(typed) == 0 {
		return cliArgs, nil
	}
	b, err := json.Marshal(typed)
	if err != nil {
		return nil, fmt.Errorf("fields: encode typed values: %w", err)
	}
	return withFlagsBeforePositionals(withoutFieldFlags(cliArgs, typed), []string{"--fields-json", string(b)}), nil
}

// withoutFieldFlags drops the `--field key=value` pairs naming a key in keys,
// up to the `--` before the positionals.
func withoutFieldFlags(cliArgs []string, keys map[string]any) []string {
	out := make([]string, 0, len(cliArgs))
	for i := 0; i < len(cliArgs); i++ {
		a := cliArgs[i]
		if a == "--" {
			return append(out, cliArgs[i:]...)
		}
		if a == "--field" && i+1 < len(cliArgs) {
			if k, _, ok := strings.Cut(cliArgs[i+1], "="); ok {
				if _, drop := keys[strings.TrimSpace(k)]; drop {
					i++
					continue
				}
			}
		}
		out = append(out, a)
	}
	return out
}

// withFlagsBeforePositionals inserts flags ahead of the `--` that
// BuildCLIArgs puts before the positionals: after it, the CLI would read
// them as positional arguments.
func withFlagsBeforePositionals(cliArgs, flags []string) []string {
	if len(flags) == 0 {
		return cliArgs
	}
	out := make([]string, 0, len(cliArgs)+len(flags))
	for i, a := range cliArgs {
		if a == "--" {
			out = append(out, flags...)
			return append(out, cliArgs[i:]...)
		}
		out = append(out, a)
	}
	return append(out, flags...)
}

func BuildCLIArgs(
	cmdInfo cmdhelp.Command,
	input map[string]any,
	sessionWorkspace string,
	rootFlags map[string]string,
) ([]string, error) {
	if input == nil {
		input = map[string]any{}
	}

	var positionals []string
	for _, arg := range cmdInfo.Args {
		// MCP property names are snake_case (TASK-964) — look up the
		// translated form so kebab-case CLI args (rare for positionals
		// but possible in custom commands) round-trip correctly.
		propName := MCPPropertyName(arg.Name)
		v, ok := input[propName]
		if !ok {
			if arg.Required {
				return nil, fmt.Errorf("missing required argument %q", arg.Name)
			}
			continue
		}
		if arg.Repeatable {
			items, err := toStringSlice(v)
			if err != nil {
				return nil, fmt.Errorf("argument %q: %w", arg.Name, err)
			}
			positionals = append(positionals, items...)
		} else if number, ok := formatNumber(v); ok {
			positionals = append(positionals, number)
		} else {
			positionals = append(positionals, fmt.Sprint(v))
		}
	}

	// Sorted flag order makes test assertions stable.
	flagNames := make([]string, 0, len(cmdInfo.Flags))
	for name := range cmdInfo.Flags {
		flagNames = append(flagNames, name)
	}
	sort.Strings(flagNames)

	formatProvided := false
	workspaceProvided := false
	var flagArgs []string
	for _, name := range flagNames {
		// Defensive: even if an agent's stale schema cache passes
		// stdin=true, drop it here — buildTool already hides it from
		// new schemas, and the running subprocess can't read agent stdin.
		if _, hidden := flagsHiddenFromMCP[name]; hidden {
			continue
		}
		if startupOnlyRootFlag(rootFlags, name) {
			continue
		}
		flag := cmdInfo.Flags[name]
		// Input map keys are MCP property names (snake_case per TASK-964),
		// while `name` is the CLI flag name (kebab-case for compound
		// flags like --due-date). Translate when reading the input;
		// continue to emit the kebab-case form on the CLI.
		propName := MCPPropertyName(name)
		val, ok := input[propName]
		if !ok {
			continue
		}
		if name == "format" {
			formatProvided = true
		}
		if name == "workspace" {
			workspaceProvided = true
		}
		switch flag.Type {
		case "bool":
			b, err := toBool(val)
			if err != nil {
				return nil, fmt.Errorf("flag %q: %w", name, err)
			}
			if b {
				flagArgs = append(flagArgs, "--"+name)
			}
		default:
			if isSliceFlag(flag) {
				items, err := toStringSlice(val)
				if err != nil {
					return nil, fmt.Errorf("flag %q: %w", name, err)
				}
				for _, item := range items {
					flagArgs = append(flagArgs, "--"+name, item)
				}
				continue
			}
			encoded, err := encodeFlagValue(val)
			if err != nil {
				return nil, fmt.Errorf("flag %q: %w", name, err)
			}
			flagArgs = append(flagArgs, "--"+name, encoded)
		}
	}

	// FLAGS FIRST, positionals last behind a `--` (BUG-3142). Positionals used
	// to lead, with no terminator, so cobra parsed any value starting with `-`
	// as a flag: `item search "-ship it"` failed with "unknown shorthand flag"
	// before the command ran, on every free-text positional this transport
	// carries. Everything appended below is a flag too — the root flags,
	// --workspace, --format — and must stay AHEAD of the `--`, or cobra would
	// read it as positional text; the positionals are therefore appended last,
	// at the return. Flag VALUES need no such care: pflag takes the next
	// argument as a flag's value whatever it starts with.
	out := flagArgs

	// Inject root-level flags (e.g. --url) when the input didn't
	// already supply them. Sorted for deterministic test output.
	// rootFlags keys are CLI form (kebab-case if compound); input keys
	// are MCP form (snake_case per TASK-964) — translate before the
	// collision check so we don't double-emit a flag the agent already
	// passed.
	if len(rootFlags) > 0 {
		rootNames := make([]string, 0, len(rootFlags))
		for name := range rootFlags {
			rootNames = append(rootNames, name)
		}
		sort.Strings(rootNames)
		for _, name := range rootNames {
			val := rootFlags[name]
			if val == "" {
				continue
			}
			if _, alreadyInInput := input[MCPPropertyName(name)]; alreadyInInput && !startupOnlyRootFlag(rootFlags, name) {
				continue
			}
			out = append(out, "--"+name, val)
		}
	}

	// `--workspace` is a persistent root flag on cobra (registered
	// globally via rootCmd, not on individual leaf commands), so it
	// never appears in cmdInfo.Flags and the per-flag iteration above
	// can't see it. Honor it here directly: prefer explicit
	// input["workspace"], fall back to sessionWorkspace.
	//
	// Without this branch, BUG-985 reproduced: agents passing
	// `workspace=docapp` explicitly got no_workspace errors because
	// the flag was silently dropped — only the session-default
	// fallback below ever ran, which itself only fires when no
	// explicit value is set.
	if !workspaceProvided {
		if explicit, _ := input["workspace"].(string); explicit != "" {
			out = append(out, "--workspace", explicit)
		} else if sessionWorkspace != "" {
			out = append(out, "--workspace", sessionWorkspace)
		}
	}
	if !formatProvided {
		out = append(out, "--format", "json")
	}
	// Only when there is something to terminate, so a command with no
	// positionals keeps the exact vector it always had.
	if len(positionals) > 0 {
		out = append(append(out, "--"), positionals...)
	}
	return out, nil
}

// isSliceFlag is true when a flag should be emitted as repeated
// `--flag value` pairs rather than a single `--flag value`. Covers
// both pflag's slice types and cmdhelp's `repeatable` annotation.
func isSliceFlag(f cmdhelp.Flag) bool {
	if f.Repeatable {
		return true
	}
	switch f.Type {
	case "[]string", "stringSlice", "[]int", "intSlice", "stringArray":
		return true
	}
	return false
}

func toStringSlice(v any) ([]string, error) {
	switch t := v.(type) {
	case []string:
		return t, nil
	case []any:
		out := make([]string, 0, len(t))
		for _, e := range t {
			// BUG-4056: a JSON number element is a float64 too.
			if number, ok := formatNumber(e); ok {
				out = append(out, number)
				continue
			}
			out = append(out, fmt.Sprint(e))
		}
		return out, nil
	case string:
		return []string{t}, nil
	}
	return nil, fmt.Errorf("expected array or string, got %T", v)
}

// encodeFlagValue stringifies an MCP input value for inclusion as a CLI
// flag argument. Numbers use decimal notation; strings and booleans pass through.
// Structured values (maps, slices) are JSON-encoded so that flags accepting
// JSON literals — like `pad collection create --schema '<json>'` — receive
// a valid JSON string rather than Go's map-print syntax.
//
// exec.CommandContext takes []string args directly, so no shell-quoting is
// involved; the JSON string travels intact to the subprocess and is parsed
// by the CLI flag's own decoder.
func encodeFlagValue(v any) (string, error) {
	if number, ok := formatNumber(v); ok {
		return number, nil
	}
	switch t := v.(type) {
	case nil:
		return "", nil
	case string:
		return t, nil
	case bool:
		return fmt.Sprint(v), nil
	default:
		// map[string]any, []any, or any other structured type: JSON-encode.
		// Compact JSON keeps the CLI process-arg list small and avoids any
		// embedded-newline weirdness.
		b, err := json.Marshal(v)
		if err != nil {
			return "", fmt.Errorf("encode value: %w", err)
		}
		return string(b), nil
	}
}

func toBool(v any) (bool, error) {
	switch t := v.(type) {
	case bool:
		return t, nil
	case string:
		switch t {
		case "true", "1", "yes":
			return true, nil
		case "false", "0", "no", "":
			return false, nil
		}
	case json.Number:
		s := t.String()
		return s != "" && s != "0", nil
	}
	return false, fmt.Errorf("expected bool, got %T", v)
}
