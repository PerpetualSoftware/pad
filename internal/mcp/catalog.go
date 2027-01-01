package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/PerpetualSoftware/pad/internal/cmdhelp"
	"github.com/PerpetualSoftware/pad/internal/models"
)

// ─────────────────────────────────────────────────────────────────────
// MCP tool catalog (v0.2) — the hand-curated resource × action surface
// that replaces PLAN-942's cmdhelp-derived 1:1 verb tools.
//
// Architecture (DOC-978 / TASK-970):
//
//   - Catalog declares ~7 ToolDefs (pad_item, pad_workspace, ...).
//   - Each ToolDef has a map of action names → ActionFn.
//   - The registered handler for a ToolDef is a thin fan-out shim: it
//     reads `action` from the input, looks up the handler, and invokes
//     it. Most ActionFns delegate to env.Dispatch(cmdPath, input) which
//     forwards through the existing Dispatcher (ExecDispatcher /
//     HTTPHandlerDispatcher) — so the dispatch contract below the
//     registry boundary is unchanged.
//
//   - cmdhelp remains the source of truth for individual CLI command
//     schemas (args, flags, types). env.Dispatch uses opts.Doc to look
//     up the cmdInfo for a cmdPath and then calls BuildCLIArgs. The
//     catalog merely chooses which cmdPath to invoke for each action.
//
//   - A few ToolDefs (notably pad_meta) handle their actions inline
//     without dispatching to a CLI cmdPath. Those just return a
//     CallToolResult directly from the ActionFn.
//
// Why a fan-out layer instead of replacing the dispatcher: TASK-965
// + TASK-967 + TASK-968 stabilized the dispatcher and route table for
// HTTP transport. Reshaping the surface in the registry without
// touching dispatch keeps that investment intact and gives ExecDispatcher
// + HTTPHandlerDispatcher the v0.2 surface for free.
// ─────────────────────────────────────────────────────────────────────

// ToolDef is one v0.2 tool: name, description, schema, and the actions
// it supports. Hand-curated; one ToolDef per catalog_<resource>.go file.
type ToolDef struct {
	// Name is the MCP tool name as advertised in tools/list. Stable
	// across versions — a rename is a ToolSurfaceVersion bump.
	Name string

	// Description shows up in tools/list and in Claude Desktop's tool
	// picker. Should enumerate each action's purpose + required params
	// inline, since the schema below uses a flat union of all
	// parameters across actions and relies on the description for
	// per-action discoverability.
	Description string

	// Schema is the union of parameters across all actions. Only
	// `action` is required at the schema level; per-action constraints
	// (e.g. "create requires title") are enforced inside the action
	// handler and surface as structured validation errors.
	Schema ToolSchema

	// Actions maps the `action` enum value to its handler. Snake_case
	// for verb-only ("list", "create"); kebab-case where the verb is
	// compound ("list-comments", "tool-surface", "blocked-by"). The
	// distinction matches CLI subcommand naming so agents can mentally
	// map `pad_item.action: create` ↔ `pad item create`.
	Actions map[string]ActionFn
}

// ToolSchema is a structured description of the tool's input shape.
// Compiled to mcp.ToolOption slices when registering with mcp-go.
//
// Workspace, when true, adds an optional `workspace` string to the
// schema. Most tools need it; pad_meta does not.
type ToolSchema struct {
	Workspace bool
	Params    []ParamDef
}

// ParamDef declares one parameter on a tool's input schema. Type maps
// to mcp-go's helper functions (WithString, WithNumber, WithBoolean,
// WithArray, WithObject). Enum, when non-empty, constrains string parameters.
type ParamDef struct {
	Name        string
	Type        string // "string" | "number" | "bool" | "array<string>" | "array<object>" | "object"
	Description string
	Enum        []string
	// ItemSchema is the JSON schema of one element of an "array<object>"
	// param (PLAN-3578's patch edits), so the host sees its shape.
	ItemSchema map[string]any
}

// ActionFn handles one tool action. Receives the call context, the raw
// MCP input map, and a per-tool execution environment. Returns the
// CallToolResult that gets surfaced to the agent.
//
// Two patterns:
//
//  1. Fan-out (most actions): call env.Dispatch(ctx, cmdPath, input).
//     For the common case of "this action is just a CLI subcommand,
//     forward the input verbatim", use the passThrough helper.
//
//  2. Inline (pad_meta + similar): build the CallToolResult directly
//     from in-memory state (ToolSurfaceVersion, the catalog itself,
//     etc.) without dispatching anywhere.
type ActionFn func(ctx context.Context, input map[string]any, env ActionEnv) (*CallToolResult, error)

// ActionEnv carries everything an action handler needs to either
// dispatch to a CLI cmdPath or build a result inline. Wired up once
// per RegisterCatalog call; passed by value into every action handler
// (small struct; copy is cheap; immutable in practice).
type ActionEnv struct {
	// Doc is the cmdhelp document — source of truth for CLI command
	// schemas consumed by BuildCLIArgs.
	Doc *cmdhelp.Document

	// Workspace is the session workspace state. Read by env.Dispatch
	// (and by inline handlers that care about default workspace).
	Workspace *WorkspaceState

	// Dispatcher executes CLI cmdPaths. Same instance used by the
	// v0.1 cmdhelp-walk path; both surfaces share dispatch.
	Dispatcher Dispatcher

	// RootFlags are startup-captured persistent flags (e.g. --url)
	// forwarded to every dispatched call.
	RootFlags map[string]string

	// PadVersion is the runtime pad binary version. Threaded through
	// for pad_meta.action: server-info / version.
	PadVersion string

	// Catalog is the live catalog slice — supplied so pad_meta.action:
	// tool-surface can introspect the catalog without an import cycle.
	Catalog []ToolDef

	// StructuredOnly removes duplicated text fallbacks from successful
	// structured results. TextOnly removes the structured copy instead for
	// clients that expose only text results to the model.
	StructuredOnly bool
	TextOnly       bool
}

// Dispatch is the helper most fan-out actions use. Looks up cmdInfo
// in env.Doc, builds CLI args, attaches the dispatch input to ctx,
// forwards to env.Dispatcher.
//
// Unknown cmdPath produces a "registry bug" error rather than panicking
// — catches catalog/cmdhelp drift early in tests. A clean run on
// startup ensures every action's cmdPath maps to a real CLI command.
func (env ActionEnv) Dispatch(ctx context.Context, cmdPath []string, input map[string]any) (*CallToolResult, error) {
	if input == nil {
		input = map[string]any{}
	}
	pathStr := strings.Join(cmdPath, " ")
	cmdInfo, ok := env.Doc.Commands[pathStr]
	if !ok {
		return NewErrorResult(ErrorPayload{
			Code:    ErrServerError,
			Message: fmt.Sprintf("action mapped to unknown cmdPath %q (catalog/cmdhelp drift)", pathStr),
			Hint:    "Catalog action's cmdPath doesn't appear in the cmdhelp Doc — programmer error in the catalog. File a bug.",
		}), nil
	}
	cliArgs, err := BuildCLIArgs(cmdInfo, input, env.Workspace.ResolveDefault(), env.RootFlags)
	if err != nil {
		// BUG-987 bug 12: BuildCLIArgs returns plain Go errors for
		// missing required args / bad types. Previously those came
		// out as bare-text MCP results, breaking the structured
		// envelope contract that every other error path follows.
		// Wrap as validation_failed so agents see a consistent
		// shape across the surface and can branch on error.code.
		return validationFailedFromBuildErr(pathStr, err), nil
	}
	ctx = WithDispatchInput(ctx, mergeDispatchInput(input, env.Workspace.ResolveDefault(), env.RootFlags))
	return env.Dispatcher.Dispatch(ctx, cmdPath, cliArgs)
}

// passThrough returns an ActionFn that forwards the input verbatim to
// the given cmdPath via env.Dispatch. The vast majority of catalog
// actions use this — a custom handler is only needed when the action
// reshapes the input or dispatches on a parameter (see actionItemLink
// for the link_type → cmdPath dispatch pattern).
func passThrough(cmdPath []string) ActionFn {
	return func(ctx context.Context, input map[string]any, env ActionEnv) (*CallToolResult, error) {
		return env.Dispatch(ctx, cmdPath, input)
	}
}

// Catalog is the live v0.2 tool catalog. Populated by per-tool init()
// functions in catalog_<resource>.go via appendToCatalog so each tool
// definition lives in its own file without a central registration list
// drifting out of sync.
var Catalog []ToolDef

// appendToCatalog inserts def into Catalog. Called from
// catalog_<resource>.go init() functions. Keep this small + simple;
// validation happens at RegisterCatalog time (where errors surface
// once at startup rather than per-init).
func appendToCatalog(def ToolDef) {
	Catalog = append(Catalog, def)
}

// CatalogOptions configures RegisterCatalog. Mirrors RegistryOptions
// for the cmdhelp-walk path but adds PadVersion (needed by pad_meta).
type CatalogOptions struct {
	// Apps enables remote HTTP item card metadata; stdio leaves it false.
	Apps           bool
	Doc            *cmdhelp.Document
	Workspace      *WorkspaceState
	Dispatcher     Dispatcher
	RootFlags      map[string]string
	PadVersion     string
	StructuredOnly bool
	TextOnly       bool
}

// RegisterCatalog installs the v0.2 catalog tools on srv. Returns the
// count of tools registered (excluding pad_set_workspace, which the
// cmdhelp-walk path in Register() owns).
//
// Called alongside Register() from cmd/pad/mcp.go during the parallel-
// rollout phase of TASK-970. Once TASK-981 lands, Register() collapses
// into RegisterCatalog and the cmdhelp leaf walker goes away.
func RegisterCatalog(srv *server.MCPServer, opts CatalogOptions) (int, error) {
	if err := validateCatalogOptions(opts); err != nil {
		return 0, err
	}
	env := ActionEnv{
		Doc:            opts.Doc,
		Workspace:      opts.Workspace,
		Dispatcher:     opts.Dispatcher,
		RootFlags:      opts.RootFlags,
		PadVersion:     opts.PadVersion,
		Catalog:        Catalog,
		StructuredOnly: opts.StructuredOnly,
		TextOnly:       opts.TextOnly,
	}
	catalog := Catalog
	if opts.Apps {
		catalog = append(append([]ToolDef{}, Catalog...), AppCatalog...)
	}
	env.Catalog = catalog
	count := 0
	for _, def := range catalog {
		tool := buildToolFromDef(def)
		if opts.Apps && def.Name == "pad_item" {
			tool.Meta = &mcp.Meta{AdditionalFields: itemToolUIMeta()}
		}
		if opts.Apps && def.Name == "pad_board" {
			tool.Meta = &mcp.Meta{AdditionalFields: boardToolUIMeta()}
		}
		if opts.Apps && def.Name == "pad_plan_progress" {
			tool.Meta = &mcp.Meta{AdditionalFields: planProgressToolUIMeta()}
		}
		handler := makeFanOutHandler(def, env)
		srv.AddTool(tool, handler)
		count++
	}
	return count, nil
}

func validateCatalogOptions(opts CatalogOptions) error {
	if opts.StructuredOnly && opts.TextOnly {
		return &catalogError{msg: "CatalogOptions.StructuredOnly and TextOnly are mutually exclusive"}
	}
	if opts.Doc == nil {
		return errCatalogMissing("Doc")
	}
	if opts.Workspace == nil {
		return errCatalogMissing("Workspace")
	}
	if opts.Dispatcher == nil {
		return errCatalogMissing("Dispatcher")
	}
	return nil
}

// errCatalogMissing keeps the validation error messages in one place
// so the surface is consistent across the three required fields.
func errCatalogMissing(field string) error {
	return &catalogError{msg: "CatalogOptions." + field + " is required"}
}

type catalogError struct{ msg string }

func (e *catalogError) Error() string { return e.msg }

// annotationForDef derives the MCP tool annotation block from the
// catalog's own read-only knowledge (readOnlyActions in tool_surface.go
// — the single source of truth; BUG-2302). Without an explicit block,
// mcp-go's NewTool injects ReadOnlyHint:false + DestructiveHint:true +
// OpenWorldHint:true on EVERY tool, so clients were told that reading a
// dashboard is destructive — which both trains users to click through
// confirmation prompts and misrepresents the surface.
//
// Annotations are per-tool but Pad's tools are resource × action, so a
// single tool can cover both reads and writes. The policy, decided
// deliberately rather than inherited:
//
//   - Every action read-only → ReadOnlyHint:true, DestructiveHint:false,
//     IdempotentHint:true (repeating a read changes nothing).
//   - Any write action → ReadOnlyHint:false, IdempotentHint:false.
//     DestructiveHint then depends on WHAT the writes can do:
//     false when every write is purely additive (additiveWriteActions in
//     tool_surface.go — pad_library: create/claim/restore/activate never
//     overwrite or remove, so marking them destructive would reintroduce the
//     prompt-training harm at tool level), true when any action can overwrite,
//     delete or SEND
//     (pad_item, pad_collection, pad_role, and pad_workspace since its
//     invite sends email, TASK-3321 U0b) — the conservative tool-level
//     truth.
//   - OpenWorldHint:true only for a tool with an action in
//     openWorldActions (pad_workspace.invite emails an arbitrary
//     address; pad_playbook.match sends text to the decision provider);
//     every other pad tool operates on the pad server's own workspace
//     data, a closed world.
func annotationForDef(def ToolDef) mcp.ToolAnnotation {
	allReadOnly := true
	destructive := false
	openWorld := false
	for action := range def.Actions {
		if isOpenWorldAction(def.Name, action) {
			openWorld = true
		}
		if isReadOnlyAction(def.Name, action) {
			continue
		}
		allReadOnly = false
		if !isAdditiveWriteAction(def.Name, action) {
			destructive = true
		}
	}
	title := ""
	if def.Name == "pad_board" {
		title = "Pad board"
	}
	if def.Name == "pad_plan_progress" {
		title = "Pad plan progress"
	}
	return mcp.ToolAnnotation{
		Title:           title,
		ReadOnlyHint:    mcp.ToBoolPtr(allReadOnly),
		DestructiveHint: mcp.ToBoolPtr(destructive),
		IdempotentHint:  mcp.ToBoolPtr(allReadOnly),
		OpenWorldHint:   mcp.ToBoolPtr(openWorld),
	}
}

// buildToolFromDef compiles a ToolDef into the mcp.Tool shape mcp-go
// expects. The schema is flat: `action` is required, every other
// parameter is optional at the schema level (per-action validation
// runs in the action handler). This matches DOC-978's design — JSON
// Schema discriminated unions are awkward in mcp-go's helpers, and
// the description carries the action × params matrix anyway.
func buildToolFromDef(def ToolDef) mcp.Tool {
	opts := []mcp.ToolOption{
		mcp.WithDescription(compactToolDescription(def.Description)),
		mcp.WithToolAnnotation(annotationForDef(def)),
	}

	// `action` is always required and always enumerated. Sorted for
	// deterministic schema output across builds.
	actions := sortedActionNames(def)
	opts = append(opts,
		mcp.WithString("action",
			mcp.Description("See the tool description."),
			mcp.Required(),
			mcp.Enum(actions...),
		),
	)

	if def.Schema.Workspace {
		opts = append(opts,
			mcp.WithString("workspace",
				mcp.Description(
					// TASK-3536: the operative rule stays here, not only in the
					// server instructions, because a client may never show those
					// to the model.
					"Workspace slug; explicit wins. Remote: pass it on every call; "+
						"local falls back to pad_set_workspace, then .pad.toml.",
				),
			),
		)
	}

	for _, p := range def.Schema.Params {
		opts = append(opts, paramDefToToolOption(p))
	}

	return mcp.NewTool(def.Name, opts...)
}

// compactToolDescription reflows a catalog description for the wire
// (TASK-3536). The source keeps its hand-wrapped layout, which reads well in
// Go; on the wire every indented continuation line joins the line above it,
// and a Required:/Optional: line or a one-word label ("Constraints:") keeps
// its own line at a 4-space indent, a list item at a 6-space indent. It
// changes whitespace only: the description's words, in order, are untouched
// (pinned by TestCompactToolDescriptionKeepsEveryWord). Lines at column 0,
// blank lines and the two-space action headers ("  create   — ...") are kept
// as they are.
func compactToolDescription(desc string) string {
	lines := strings.Split(desc, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if len(out) == 0 || trimmed == "" || !strings.HasPrefix(line, " ") ||
			strings.TrimSpace(out[len(out)-1]) == "" || isActionHeaderLine(line) {
			out = append(out, line)
			continue
		}
		if strings.HasPrefix(trimmed, "Required") || strings.HasPrefix(trimmed, "Optional") || isLabelLine(trimmed) {
			out = append(out, "    "+trimmed)
			continue
		}
		if isListItemLine(trimmed) {
			out = append(out, "      "+trimmed)
			continue
		}
		out[len(out)-1] = strings.TrimRight(out[len(out)-1], " ") + " " + trimmed
	}
	return strings.Join(out, "\n")
}

// isListItemLine reports a bullet ("- ", "* ", "• ") or a numbered item
// ("1. ", "2) "), which keeps its own line so a list stays a list.
func isListItemLine(trimmed string) bool {
	for _, m := range []string{"- ", "* ", "• "} {
		if strings.HasPrefix(trimmed, m) {
			return true
		}
	}
	i := 0
	for i < len(trimmed) && trimmed[i] >= '0' && trimmed[i] <= '9' {
		i++
	}
	return i > 0 && i+1 < len(trimmed) && (trimmed[i] == '.' || trimmed[i] == ')') && trimmed[i+1] == ' '
}

// isLabelLine reports a one-word label that opens a block ("Constraints:").
func isLabelLine(trimmed string) bool {
	return strings.HasSuffix(trimmed, ":") && !strings.Contains(trimmed, " ")
}

// isActionHeaderLine reports a line of the "Actions:" list: two spaces, the
// action name, then padding and an em dash.
func isActionHeaderLine(line string) bool {
	if !strings.HasPrefix(line, "  ") || strings.HasPrefix(line, "   ") {
		return false
	}
	name, rest, ok := strings.Cut(line[2:], " ")
	return ok && name != "" && strings.HasPrefix(strings.TrimLeft(rest, " "), "—")
}

// paramDefToToolOption maps a ParamDef to the matching mcp-go helper.
// Unknown Type strings fall through to WithString — same defensive
// default the cmdhelp-walk path uses.
func paramDefToToolOption(p ParamDef) mcp.ToolOption {
	propOpts := make([]mcp.PropertyOption, 0, 2)
	if p.Description != "" {
		propOpts = append(propOpts, mcp.Description(p.Description))
	}
	if len(p.Enum) > 0 {
		propOpts = append(propOpts, mcp.Enum(p.Enum...))
	}
	switch p.Type {
	case "number":
		return mcp.WithNumber(p.Name, propOpts...)
	case "bool":
		return mcp.WithBoolean(p.Name, propOpts...)
	case "array<string>":
		return mcp.WithArray(p.Name, append(propOpts, mcp.WithStringItems())...)
	case "array<object>":
		if p.ItemSchema != nil {
			propOpts = append(propOpts, mcp.Items(p.ItemSchema))
		}
		return mcp.WithArray(p.Name, propOpts...)
	case "object":
		// Structured JSON parameter. The MCP host sees a generic object;
		// per-tool semantics are encoded in the Description. Callers
		// constructing the value can pass a native JSON object —
		// BuildCLIArgs json-encodes it before handing it to the CLI as
		// a string flag value (which the CLI's --schema flag accepts as
		// inline JSON).
		return mcp.WithObject(p.Name, propOpts...)
	default:
		return mcp.WithString(p.Name, propOpts...)
	}
}

// makeFanOutHandler returns the ToolHandlerFunc that mcp-go invokes
// when the tool is called. Reads `action` from the input, looks up the
// handler, and forwards. Unknown / missing action returns a structured
// error result so the agent sees the valid options and can recover.
//
// The catalog's `action` key is stripped from the input before the
// action handler runs. It's the fan-out routing field — its value
// names the handler we just dispatched to, so the handler doesn't
// need it. More importantly, leaving it in would shadow any CLI flag
// named `--action` when the handler eventually dispatches: e.g.
// `pad workspace audit-log --action item.created` reuses the same
// flag name as our routing key, and BuildCLIArgs would emit
// `--action audit-log` (the catalog action name) instead of the
// user's filter. Stripping at the boundary keeps action handlers
// free to talk to the dispatcher in CLI-flag terms without watching
// for that collision.
func makeFanOutHandler(def ToolDef, env ActionEnv) server.ToolHandlerFunc {
	declared := declaredInputKeys(def)
	return func(ctx context.Context, req mcp.CallToolRequest) (*CallToolResult, error) {
		input := withFieldNumberLiterals(req.GetArguments(), req.Params.RawArguments)
		if input == nil {
			input = map[string]any{}
		}
		action, _ := input["action"].(string)
		if action == "" {
			return errMissingAction(def), nil
		}
		handler, ok := def.Actions[action]
		if !ok {
			return errUnknownAction(def, action), nil
		}
		if errRes := rejectUndeclaredKeys(def, declared, input); errRes != nil {
			return errRes, nil
		}
		if errRes := rejectMalformedNumbers(def, action, input); errRes != nil {
			return errRes, nil
		}
		// Clone before stripping so we don't mutate req.Params.Arguments
		// — defensive against any future mcp-go change that re-reads the
		// request map after dispatch.
		stripped := make(map[string]any, len(input))
		for k, v := range input {
			if k == "action" {
				continue
			}
			stripped[k] = v
		}
		result, err := handler(ctx, stripped, env)
		return applyResultMode(result, err, env.StructuredOnly, env.TextOnly)
	}
}

// withFieldNumberLiterals re-reads the `fields` argument from the raw request
// bytes with every number kept as its literal (json.Number), so a field write
// through this door keeps the number the caller sent. mcp-go fills Arguments
// with a plain json.Unmarshal of those same bytes, which turns every number
// into a float64: 9007199254740993 arrived as 9007199254740992, and 1.10 as
// 1.1, before any of our code ran (BUG-3217, the MCP half of BUG-3202, whose
// rule is that a field write keeps its number's literal).
//
// ONLY `fields` is re-read. It is the one argument whose numbers are stored
// as the caller's value; every other numeric param (limit, expected_seq, …)
// is a control input that its consumers read as float64, and changing its
// type would widen this fix to every one of them for no stored value.
//
// On anything unexpected — no raw bytes, no `fields` in them, bytes that do
// not decode — the Arguments map is returned untouched, which is the behaviour
// before this function existed. The map is cloned rather than edited, as the
// fan-out handler already does, so req.Params.Arguments is never mutated.
func withFieldNumberLiterals(input map[string]any, raw json.RawMessage) map[string]any {
	if len(raw) == 0 || input == nil {
		return input
	}
	if _, ok := input["fields"]; !ok {
		return input
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return input
	}
	rawFields, ok := top["fields"]
	if !ok {
		return input
	}
	var fields any
	if err := models.DecodeJSONKeepingNumbers(rawFields, &fields); err != nil {
		return input
	}
	out := make(map[string]any, len(input))
	for k, v := range input {
		out[k] = v
	}
	out["fields"] = fields
	return out
}

// applyResultMode keeps only the result channel the configured client exposes
// to its model. Errors and one-channel results stay untouched so compact mode
// can never turn a useful result into an empty one.
func applyResultMode(result *CallToolResult, err error, structuredOnly, textOnly bool) (*CallToolResult, error) {
	if err != nil || result == nil || result.IsError || result.StructuredContent == nil {
		return result, err
	}
	trimmed := *result
	if structuredOnly {
		trimmed.Content = []mcp.Content{}
		return &trimmed, nil
	}
	if textOnly && len(result.Content) > 0 {
		trimmed.StructuredContent = nil
		return &trimmed, nil
	}
	return result, err
}

// compatAcceptedInputKeys lists input keys that are ACCEPTED without
// being schema-declared — documented compatibility forms that predate
// strict input validation (#1066 / ToolSurfaceVersion 0.24). Additions
// here should be rare and carry a paper trail; the whole point of
// strict validation is that an undeclared key fails loudly instead of
// being silently dropped.
//
//   - pad_item assigned_user_id / agent_role_id: the v0.16 remote-
//     transport clear form (empty string clears the assignment).
//     Documented, undeprecated, and deliberately never schema-declared
//     (v0.18's booleans are the discoverable form) — rejecting them
//     would break working v0.16 consumers for no safety gain.
//   - pad_item output: agents mirror the CLI's `item export -o <path>`
//     flag, and actionItemExport exists to OVERRIDE that key to `-`
//     (the MCP host can't see a local path) — its doc comment says
//     "agents send it" outright. Rejecting it at the gate would kill
//     those calls before the override runs (PR #1159, bug 1). Not schema-declared because
//     advertising a param the
//     handler always overwrites would invite more of them. The
//     analogous `file` key on action=import is deliberately NOT
//     listed: the schema points agents at `artifact`, and a rejection
//     naming the declared params is the correct steer there.
var compatAcceptedInputKeys = map[string]map[string]bool{
	"pad_item": {
		"assigned_user_id": true,
		"agent_role_id":    true,
		"output":           true,
		"group_by":         true, // BUG-3690: removed list presentation parameter; accepted and ignored.
	},
}

// declaredInputKeys builds the set of input keys a tool accepts: the
// routing `action`, the implicit `workspace` (when the schema opts in),
// every declared ParamDef, and any compat carve-outs. Computed once per
// handler registration.
func declaredInputKeys(def ToolDef) map[string]bool {
	allowed := map[string]bool{"action": true}
	if def.Schema.Workspace {
		allowed["workspace"] = true
	}
	for _, p := range def.Schema.Params {
		allowed[p.Name] = true
	}
	for k := range compatAcceptedInputKeys[def.Name] {
		allowed[k] = true
	}
	return allowed
}

// rejectUndeclaredKeys refuses any input key outside the tool's
// declared schema (#1066, ToolSurfaceVersion 0.24). Before this,
// nothing set additionalProperties and BuildCLIArgs dropped unmapped
// keys, so a typo'd or misplaced param was accepted, did nothing, and
// still returned success — the worst version of wrong. Nil result
// means the input is clean.
func rejectUndeclaredKeys(def ToolDef, declared map[string]bool, input map[string]any) *CallToolResult {
	var unknown []string
	for k := range input {
		if !declared[k] {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	sort.Strings(unknown)
	declaredNames := make([]string, 0, len(declared))
	for k := range declared {
		declaredNames = append(declaredNames, k)
	}
	sort.Strings(declaredNames)
	return NewErrorResult(ErrorPayload{
		Code:    ErrValidationFailed,
		Message: fmt.Sprintf("%s: unknown parameter(s): %s", def.Name, strings.Join(unknown, ", ")),
		Hint: "Undeclared keys are rejected rather than silently dropped (ToolSurfaceVersion 0.24). Declared parameters: " +
			strings.Join(declaredNames, ", "),
	})
}

// rejectMalformedNumbers gives a "number" param on stdio the rule remote
// applies (numericInput), before the value becomes CLI text (BUG-4070).
// Every "number" param is an integer, and stdio forwarded a string verbatim:
// an int flag parses it base 0 (pflag's ParseInt(s, 0, 64)), so "010" was 8,
// "0x10" 16 and "1_000" 1000, and chat delete's positional seq parses base 10,
// so "010" was 10 and "+5" 5. Remote refuses all of them (decimalIntString,
// BUG-4065). A float64 was formatted and forwarded too, so 2^53 and beyond,
// which remote refuses as possibly rounded (wholeInt64, BUG-4061 / ba981cb4f),
// reached the CLI as a number. Only strings and floats are checked: other
// types keep their path (BUG-4070). intParam (pad_item list and
// history limit) reads null as absent, so the default applies (v0.104), and
// refuses a bool, an array or an object; everywhere else the CLI's own parse
// refuses all of them. A value that passes is forwarded unchanged; it has no
// prefix, sign or leading zero, so both bases read it as the same number. Nil
// result means the input is clean.
func rejectMalformedNumbers(def ToolDef, action string, input map[string]any) *CallToolResult {
	for _, p := range def.Schema.Params {
		if p.Type != "number" {
			continue
		}
		v := input[p.Name]
		switch v.(type) {
		case string, float64, float32, json.Number:
		default:
			continue
		}
		if _, _, err := numericInput(v); err != nil {
			return validationFailedResult(def.Name+" "+action, fmt.Sprintf("%s %s", p.Name, err),
				fmt.Sprintf("Pass %s as a whole JSON number below 2^53, or a string of decimal digits with no leading zero.", p.Name))
		}
	}
	return nil
}

// sortedActionNames returns def.Actions' keys in lexical order. Used
// for both the schema's action enum (so the ordering is stable across
// builds and reproducible in tests) and the error helpers below (so
// users see actions alphabetized rather than in map-iteration order).
func sortedActionNames(def ToolDef) []string {
	out := make([]string, 0, len(def.Actions))
	for name := range def.Actions {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// errMissingAction is the structured result returned when the input
// has no `action` field. Lists the valid actions inline so agents can
// retry with a correct value.
func errMissingAction(def ToolDef) *CallToolResult {
	return NewErrorResult(ErrorPayload{
		Code:    ErrValidationFailed,
		Message: fmt.Sprintf("%s: missing required field 'action'", def.Name),
		Hint:    "Pass `action=<verb>`. Valid actions: " + strings.Join(sortedActionNames(def), ", "),
	})
}

// errUnknownAction is the structured result returned when `action` is
// set but not in the tool's action table. Same listing as
// errMissingAction so agents can self-correct.
func errUnknownAction(def ToolDef, action string) *CallToolResult {
	return NewErrorResult(ErrorPayload{
		Code:    ErrValidationFailed,
		Message: fmt.Sprintf("%s: unknown action %q", def.Name, action),
		Hint:    "Valid actions: " + strings.Join(sortedActionNames(def), ", "),
	})
}
