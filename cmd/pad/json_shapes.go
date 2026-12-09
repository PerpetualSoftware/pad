package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/PerpetualSoftware/pad/internal/cmdhelp"
)

// The --format json contract: every command declares the top-level shape it
// prints on stdout. The registry below is the single source of truth. It
// feeds `pad help <cmd> --format json` (stdout.json_schema_ref plus the
// schemas map), the generated table in docs/cli-json.md, and the contract
// tests in json_shapes_test.go, which fail when a command is missing from it
// or prints something other than what it declares.

// jsonKind is the top-level kind of a command's --format json stdout.
type jsonKind string

const (
	// jsonObject: one JSON object (a single thing or a write result).
	jsonObject jsonKind = "object"
	// jsonArray: a bare JSON array, [] when empty, never null.
	jsonArray jsonKind = "array"
	// jsonEnvelope: an object whose rows sit in an array under Rows, next to
	// metadata such as counts, totals, cursors or facets.
	jsonEnvelope jsonKind = "envelope"
	// jsonText: the command prints text even under --format json.
	jsonText jsonKind = "text"
)

// jsonShape is one command's declared --format json stdout.
type jsonShape struct {
	Kind jsonKind
	// Rows is the envelope key holding the row array (envelope only).
	Rows string
	// Row says what one row is (array and envelope).
	Row string
	// Note is anything else a consumer needs to know.
	Note string
	// Variants are the shapes selected by a flag, keyed by flag name. Only
	// declared flags change the shape; filters never do.
	Variants map[string]jsonShape
}

func obj(note string) jsonShape { return jsonShape{Kind: jsonObject, Note: note} }
func arr(row string) jsonShape  { return jsonShape{Kind: jsonArray, Row: row} }
func env(rows, row, note string) jsonShape {
	return jsonShape{Kind: jsonEnvelope, Rows: rows, Row: row, Note: note}
}
func text(note string) jsonShape { return jsonShape{Kind: jsonText, Note: note} }

// cliJSONShapes is keyed by the command path without the leading "pad ".
var cliJSONShapes = buildCLIJSONShapes()

func buildCLIJSONShapes() map[string]jsonShape {
	m := map[string]jsonShape{
		// agent
		"agent guide":   text(""),
		"agent install": text(""),
		"agent status":  text(""),
		"agent update":  text(""),

		// attachment
		"attachment attach":   obj(""),
		"attachment delete":   arr("per-attachment result"),
		"attachment download": text("writes the file"),
		"attachment list":     env("attachments", "attachment", "plus total, limit, offset"),
		"attachment restore":  arr("per-attachment result"),
		"attachment show":     obj(""),
		"attachment upload":   obj(""),
		"attachment view":     obj("{path, mime, size}"),

		// auth
		"auth 2fa disable":    text(""),
		"auth 2fa setup":      text(""),
		"auth claim-link":     obj(""),
		"auth configure":      text(""),
		"auth day-start":      obj("{day_start}"),
		"auth login":          text(""),
		"auth logout":         text(""),
		"auth reset-password": text(""),
		"auth setup":          obj("the created account; when already initialized, prints {error: {code: already_initialized, message}} on stdout and exits non-zero"),
		"auth signup":         obj(""),
		"auth timezone":       obj("{timezone}"),
		"auth whoami":         obj("the signed-in user"),

		"bootstrap": obj("compact (one line)"),

		// chat
		"chat arm":    obj("{chat_direction, path, warning}"),
		"chat delete": obj(""),
		"chat disarm": obj("{chat_direction}"),
		"chat inbox":  env("conversations", "conversation", ""),
		"chat list":   env("conversations", "conversation", ""),
		"chat read":   obj(""),
		"chat send":   obj("the sent message plus mark (the read-marker outcome)"),
		"chat show":   env("messages", "message", "plus mark (the read-marker outcome)"),

		// collection
		"collection archived": arr("collection"),
		"collection create":   obj("the collection"),
		"collection delete":   obj("{slug, archived}"),
		"collection list":     arr("collection"),
		"collection restore":  obj("the collection"),
		"collection update":   obj("the collection"),

		"completion": text("a shell completion script"),

		// db
		"db backup":        text(""),
		"db migrate-to-pg": text(""),
		"db release-cloud": text(""),
		"db repair-nul":    text(""),
		"db restore":       text(""),
		"db scan-nul":      text(""),

		// github
		"github link":   obj("the item"),
		"github status": {Kind: jsonArray, Row: "{ref, title, github_pr}", Note: "with a ref argument, that item's one row"},
		"github unlink": obj("the item"),

		"init": text(""),

		// item
		"item ack":            obj("the reminder"),
		"item backlinks":      arr("backlink"),
		"item block":          obj("the link"),
		"item blocked-by":     obj("the link"),
		"item bulk-update":    env("updated", "per-item result", "failed holds the refusals, total the count of refs"),
		"item claim":          obj("the lease"),
		"item comment":        obj("the comment"),
		"item comment-delete": obj("{deleted, ref, comment_id}"),
		"item comment-edit":   obj("the comment"),
		"item comments":       arr("comment"),
		"item context":        obj("the context brief"),
		"item copy": {Kind: jsonObject, Note: "the copy and dropped_fields; a needs_value refusal prints its preflight on stdout and exits non-zero",
			Variants: map[string]jsonShape{"dry-run": obj("the preflight, nothing written")}},
		"item create": obj("the item, native fields and tags"),
		"item decide": obj(""),
		"item delete": obj(""),
		"item deps":   arr("dependency link"),
		"item edit":   text(""),
		"item export": text("writes a .pad.md artifact"),
		"item history": {Kind: jsonArray, Row: "version summary",
			Variants: map[string]jsonShape{"full": arr("version with content")}},
		"item implemented-by": env("results", "implementing item", "plus item_ref, item_title, count"),
		"item implements":     obj("the link"),
		"item import":         obj("{ref, slug, warnings}; warnings is [] when there are none"),
		"item list": {Kind: jsonArray, Row: "item summary",
			Variants: map[string]jsonShape{"full": arr("item, native fields and tags, with content")}},
		"item move":      obj("the moved item, native fields and tags, plus warnings"),
		"item note":      obj(""),
		"item open":      text(""),
		"item patch":     obj("the patch answer with its diff"),
		"item redact":    obj("the redaction report"),
		"item related":   env("groups", "relation group", "plus item_ref, item_title, collection, group_count"),
		"item release":   obj("{ref, released}"),
		"item reminders": arr("reminder"),
		"item restore":   obj(""),
		"item search":    env("results", "{item, snippet, matched_in}", "plus total, limit, offset, facets"),
		"item set-aside": obj(""),
		"item show": {Kind: jsonObject, Note: "the item, native fields and tags, plus backlinks_top",
			Variants: map[string]jsonShape{
				"agent": obj("the compact agent view (one line, printed even without --format json)"),
				"lines": obj("{ref, seq, start, end, total_lines, lines}"),
			}},
		"item split-from":    obj("the link"),
		"item star":          obj(""),
		"item starred":       arr("item, native fields and tags"),
		"item supersedes":    obj("the link"),
		"item unblock":       obj("{status: removed}"),
		"item unimplements":  obj("{status: removed}"),
		"item unremind":      obj("{id, deleted}"),
		"item unsplit":       obj("{status: removed}"),
		"item unstar":        obj(""),
		"item unsupersede":   obj("{status: removed}"),
		"item update":        obj("the item, native fields and tags"),
		"item verifications": env("verifications", "verification", "plus ref and criteria"),
		"item verify":        obj("{ref, run_id, verifications}"),

		// library
		"library activate": obj("the activated item"),
		"library diff":     obj(""),
		"library get":      obj("the library entry"),
		"library list": {Kind: jsonObject, Note: "{conventions, playbooks}",
			Variants: map[string]jsonShape{"type": obj("the one library named")}},
		"library update": obj("the updated item, or {ref, key, state, updated} when already current"),

		// mcp
		"mcp install":   text(""),
		"mcp serve":     text("speaks MCP on stdio"),
		"mcp status":    text(""),
		"mcp uninstall": text(""),

		// needs
		"needs list":     env("rows", "attention row", "plus next_cursor"),
		"needs not-mine": env("results", "per-row result", ""),
		"needs restore":  env("results", "per-row result", ""),

		// playbook
		"playbook list":  arr("playbook metadata"),
		"playbook match": obj(""),
		"playbook run":   obj(""),
		"playbook show":  obj(""),

		// project
		"project activity":  arr("activity"),
		"project catch-up":  obj(""),
		"project changelog": env("groups", "changelog group", ""),
		"project dashboard": obj(""),
		"project next": {Kind: jsonArray, Row: "suggestion",
			Variants: map[string]jsonShape{"role": env("results", "role queue item", "at most 3; plus count, role, now, queue_total, queue_more, park")}},
		"project ready": {Kind: jsonEnvelope, Rows: "results", Row: "suggestion", Note: "plus count",
			Variants: map[string]jsonShape{"role": env("results", "role queue item", "plus count, role, now, queue_total, queue_more, park")}},
		"project reconcile": env("results", "per-item result", "plus apply, updated"),
		"project report":    obj(""),
		"project stale":     env("results", "attention row", "plus count"),
		"project standup":   obj(""),
		"project watch":     text("streams events"),

		"push": obj(""),

		// role
		"role create": obj("the role"),
		"role delete": obj("{status: deleted}"),
		"role list":   arr("role"),
		"role park":   obj(""),
		"role unpark": obj(""),
		"role update": obj("the role"),

		// server
		"server info":  obj(""),
		"server open":  text(""),
		"server start": text(""),
		"server stop":  text(""),

		// session
		"session activity": text("a client hook; prints nothing for scripts"),
		"session arm":      obj(""),
		"session disarm":   obj(""),
		"session list":     arr("session"),
		"session prune":    obj("the prune report"),
		"session register": obj("the session"),
		"session reset":    obj(""),
		"session status":   obj(""),

		"tag list": arr("tag with count"),

		// token
		"token create": obj("the token, secret shown once"),
		"token edit":   obj("the token"),
		"token list":   arr("token"),
		"token revoke": obj("{id, revoked: true}"),
		"token rotate": obj("the token, secret shown once"),

		// watch
		"watch":        obj("the watch"),
		"watch list":   arr("watch"),
		"watch remove": obj("the server result: {ref, watched: false}"),

		// webhook
		"webhook create": obj("the webhook"),
		"webhook delete": obj("{id, deleted: true}"),
		"webhook list":   arr("webhook"),
		"webhook test":   obj("the server result: {status, message}"),

		// workspace
		"workspace accept":      obj("the server result: {workspace_id, role, workspace_slug, owner_username, accepted}"),
		"workspace audit-log":   arr("audit entry"),
		"workspace claim":       obj(""),
		"workspace context":     obj("the workspace context, {} when unset"),
		"workspace context set": obj("the workspace context"),
		"workspace create":      obj("the workspace"),
		"workspace decline":     obj("{id, declined: true}"),
		"workspace deleted":     arr("deleted workspace"),
		"workspace export":      text("writes a bundle"),
		"workspace import": obj("the workspace plus import_summary, dropped_unique_values and dropped_schedules ([] when none), " +
			"stale_bodies when the server reports any, and with --repair-nul nul_repaired (null when the server does not report it); " +
			"when the answer was lost and the server reports the import complete, {slug, name, owner_username, answer_lost: true}"),
		"workspace init": obj("{slug, name, created, already_linked, template, path, skills_installed: [{tool, path}]}; " +
			"template only when created, path only when .pad.toml was written; never prompts; --list-templates prints text"),
		"workspace invitations": env("invitations", "invitation", "plus email_verified"),
		"workspace invite":      obj("the server result: {invited, code, email, role, join_url}"),
		"workspace join":        obj("the server result: {workspace_id, role, workspace_slug, owner_username, accepted}, {} when it sends none"),
		"workspace link":        obj("{slug, name, already_linked, server, path, skills_installed: [{tool, path}]}; server \"\" is the local server, path only when .pad.toml was written; never prompts"),
		"workspace list":        arr("{slug, name, updated_at, default}"),
		"workspace members":     env("members", "member", "plus invitations"),
		"workspace rename":      obj("the workspace"),
		"workspace restore":     obj("the workspace"),
		"workspace storage":     obj(""),
		"workspace switch":      obj("{slug, name, path}"),
	}

	// `pad remind ...` and `pad item remind ...` are one constructor built
	// twice, so they print the same shapes.
	remind := map[string]jsonShape{
		"":               obj("the reminder or commitment"),
		"ack":            obj(""),
		"agenda":         env("entries", "agenda entry", ""),
		"child remove":   obj(""),
		"child select":   obj(""),
		"child waive":    obj(""),
		"dismiss":        obj(""),
		"done":           obj(""),
		"edit":           obj(""),
		"forecast clear": obj(""),
		"forecast set":   obj(""),
		"gate add":       obj(""),
		"gate list":      env("gates", "gate", "plus state"),
		"gate rm":        obj(""),
		"link add":       obj(""),
		"link edit":      obj(""),
		"link list":      env("links", "link", ""),
		"link rm":        obj(""),
		"move":           obj(""),
		"renegotiate":    obj(""),
		"reopen":         obj(""),
		"rm":             obj(""),
		"show":           obj(""),
		"skip":           obj(""),
		"snooze":         obj(""),
	}
	for sub, shape := range remind {
		for _, prefix := range []string{"remind", "item remind"} {
			m[strings.TrimSpace(prefix+" "+sub)] = shape
		}
	}
	return m
}

// jsonSchemaKey turns a command path into its schemas-map key.
func jsonSchemaKey(path string) string { return strings.ReplaceAll(path, " ", ".") }

// annotateJSONShapes marks every command that prints JSON with the cmdhelp
// annotation pointing at its schema fragment.
func annotateJSONShapes(root *cobra.Command) {
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		path := strings.TrimSpace(strings.TrimPrefix(c.CommandPath(), root.CommandPath()))
		if shape, ok := cliJSONShapes[path]; ok && shape.Kind != jsonText {
			if c.Annotations == nil {
				c.Annotations = map[string]string{}
			}
			c.Annotations[cmdhelp.AnnotationJSONSchemaRef] = "#/schemas/" + jsonSchemaKey(path)
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
}

// jsonShapeSchema renders one shape as a shallow JSON Schema fragment.
func jsonShapeSchema(s jsonShape) map[string]any {
	var out map[string]any
	switch s.Kind {
	case jsonArray:
		out = map[string]any{"type": "array"}
	case jsonEnvelope:
		out = map[string]any{
			"type":       "object",
			"required":   []string{s.Rows},
			"properties": map[string]any{s.Rows: map[string]any{"type": "array"}},
		}
	default:
		out = map[string]any{"type": "object"}
	}
	if d := jsonShapeDescription(s); d != "" {
		out["description"] = d
	}
	if len(s.Variants) > 0 {
		vs := map[string]any{}
		for flag, v := range s.Variants {
			vs["--"+flag] = jsonShapeSchema(v)
		}
		out["x-pad-variants"] = vs
	}
	return out
}

func jsonShapeDescription(s jsonShape) string {
	var parts []string
	if s.Row != "" {
		parts = append(parts, "rows: "+s.Row)
	}
	if s.Note != "" {
		parts = append(parts, s.Note)
	}
	return strings.Join(parts, "; ")
}

// cliJSONSchemas returns the schemas map for cmdhelp: one shallow fragment
// per command that prints JSON, keyed like its stdout.json_schema_ref.
func cliJSONSchemas() map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(cliJSONShapes))
	for path, shape := range cliJSONShapes {
		if shape.Kind == jsonText {
			continue
		}
		b, err := json.Marshal(jsonShapeSchema(shape))
		if err != nil {
			panic(fmt.Sprintf("json shape for %q: %v", path, err))
		}
		out[jsonSchemaKey(path)] = b
	}
	return out
}

// renderCLIJSONShapesTable renders the registry as the markdown table kept
// in docs/cli-json.md.
func renderCLIJSONShapesTable() string {
	paths := make([]string, 0, len(cliJSONShapes))
	for p := range cliJSONShapes {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var b strings.Builder
	b.WriteString("| Command | Shape | Rows | Notes |\n")
	b.WriteString("|---|---|---|---|\n")
	row := func(cmd string, s jsonShape) {
		rows := ""
		switch s.Kind {
		case jsonEnvelope:
			rows = "`" + s.Rows + "`: " + s.Row
		case jsonArray:
			rows = s.Row
		}
		fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n", cmd, s.Kind, mdCell(rows), mdCell(s.Note))
	}
	for _, p := range paths {
		s := cliJSONShapes[p]
		row("pad "+p, s)
		flags := make([]string, 0, len(s.Variants))
		for f := range s.Variants {
			flags = append(flags, f)
		}
		sort.Strings(flags)
		for _, f := range flags {
			row("pad "+p+" --"+f, s.Variants[f])
		}
	}
	return b.String()
}

func mdCell(s string) string { return strings.ReplaceAll(s, "|", `\|`) }
