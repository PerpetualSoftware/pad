package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/cmdhelp"
)

// TestReadOnlyCatalog_AllToolsRegistered locks the v0.2 catalog
// surface. Catches drift in BOTH directions — drops (expected tool
// missing) and unexpected adds (a new tool registered without
// updating this test).
//
// Naming retains "ReadOnly" for git-blame continuity even though the
// catalog now includes pad_item (write surface). Renaming would
// scatter blame across the test file's history; cosmetic refactor
// can come later.
func TestReadOnlyCatalog_AllToolsRegistered(t *testing.T) {
	want := map[string]bool{
		// pad_meta is from TASK-979; the read-only tools are TASK-980;
		// pad_item is TASK-981; pad_playbook is TASK-1381 (PLAN-1377).
		"pad_meta":  false,
		"pad_board": false,
		// pad_plan_progress — PerpetualSoftware/pad#3123. AppCatalog, like the board.
		"pad_plan_progress": false,
		"pad_workspace":     false,
		"pad_collection":    false,
		"pad_project":       false,
		"pad_role":          false,
		"pad_chat":          false,
		// pad_needs — TASK-4643. The caller's needs-you inbox.
		"pad_needs":    false,
		"pad_search":   false,
		"pad_item":     false,
		"pad_playbook": false,
		// pad_library — PLAN-1560 / TASK-1563. Closes IDEA-1514.
		"pad_library": false,
		// pad_attachment — TASK-2017 (metadata), TASK-4937 (delete, restore).
		"pad_attachment": false,
	}
	for _, def := range append(append([]ToolDef{}, Catalog...), AppCatalog...) {
		if _, ok := want[def.Name]; ok {
			want[def.Name] = true
			continue
		}
		// Unexpected tool — surface it loudly. If the addition is
		// intentional (TASK-981 will add pad_item), bump this test's
		// `want` map in the same commit.
		t.Errorf("unexpected catalog entry %q — update want{} in this test if intentional",
			def.Name)
	}
	for name, found := range want {
		if !found {
			t.Errorf("expected catalog entry %q not registered", name)
		}
	}
	if len(Catalog)+len(AppCatalog) != len(want) {
		t.Errorf("Catalog has %d tools, expected exactly %d", len(Catalog)+len(AppCatalog), len(want))
	}
}

// TestReadOnlyCatalog_ActionsMatchCmdhelp guards against cmdhelp drift.
// Three-way validation:
//
//  1. Every entry in `expected` must point at a cmdPath that exists in
//     cmdhelp (catches typos in our own table).
//  2. Every action in every catalog tool (except pad_meta, which
//     handles inline) must have an entry in `expected` (catches new
//     actions added without test coverage).
//  3. Every entry in `expected` must correspond to an actual catalog
//     action (catches table entries that outlive the action they
//     describe).
//
// pad_meta is excluded because its actions are inline server-info /
// version / tool-surface — they don't dispatch to a CLI cmdPath.
//
// pad_item is excluded for now — TASK-981 adds it; the same test
// gets extended there with the expected entries.
func TestReadOnlyCatalog_ActionsMatchCmdhelp(t *testing.T) {
	doc := liveCmdhelpDoc(t)

	// Hand-curated map of (toolName, action) → expected cmdPath. Custom
	// handlers (workspace audit-log) appear here too — they dispatch
	// to the listed cmdPath even though the input shape differs.
	expected := map[[2]string][]string{
		{"pad_board", "show"}:          {"board", "show"},
		{"pad_board", "changes"}:       {"board", "changes"},
		{"pad_plan_progress", "show"}:  {"plan-progress", "show"},
		{"pad_chat", "list"}:           {"chat", "list"},
		{"pad_chat", "inbox"}:          {"chat", "inbox"},
		{"pad_chat", "show"}:           {"chat", "show"},
		{"pad_chat", "send"}:           {"chat", "send"},
		{"pad_chat", "delete"}:         {"chat", "delete"},
		{"pad_chat", "read"}:           {"chat", "read"},
		{"pad_needs", "list"}:          {"needs", "list"},
		{"pad_needs", "not-mine"}:      {"needs", "not-mine"},
		{"pad_needs", "restore"}:       {"needs", "restore"},
		{"pad_workspace", "list"}:      {"workspace", "list"},
		{"pad_workspace", "members"}:   {"workspace", "members"},
		{"pad_workspace", "invite"}:    {"workspace", "invite"},
		{"pad_workspace", "storage"}:   {"workspace", "storage"},
		{"pad_workspace", "audit-log"}: {"workspace", "audit-log"},
		// PLAN-1519 / TASK-1521 / IDEA-1517 §1 + §4: workspace lifecycle.
		{"pad_workspace", "create"}: {"workspace", "create"},
		{"pad_workspace", "claim"}:  {"workspace", "claim"},
		// TASK-1973: workspace soft-delete recovery.
		{"pad_workspace", "deleted"}: {"workspace", "deleted"},
		{"pad_workspace", "restore"}: {"workspace", "restore"},
		{"pad_workspace", "rename"}:  {"workspace", "rename"},

		{"pad_collection", "list"}:   {"collection", "list"},
		{"pad_collection", "create"}: {"collection", "create"},
		{"pad_collection", "update"}: {"collection", "update"},
		{"pad_collection", "delete"}: {"collection", "delete"},
		// TASK-2189: archive is reversible.
		{"pad_collection", "list-archived"}: {"collection", "archived"},
		{"pad_collection", "restore"}:       {"collection", "restore"},

		{"pad_project", "dashboard"}: {"project", "dashboard"},
		{"pad_project", "next"}:      {"project", "next"},
		{"pad_project", "ready"}:     {"project", "ready"},
		{"pad_project", "stale"}:     {"project", "stale"},
		{"pad_project", "standup"}:   {"project", "standup"},
		{"pad_project", "changelog"}: {"project", "changelog"},
		{"pad_project", "report"}:    {"project", "report"},
		{"pad_project", "activity"}:  {"project", "activity"},
		{"pad_project", "catch-up"}:  {"project", "catch-up"},

		{"pad_role", "list"}:   {"role", "list"},
		{"pad_role", "create"}: {"role", "create"},
		{"pad_role", "update"}: {"role", "update"},
		{"pad_role", "delete"}: {"role", "delete"},
		{"pad_role", "park"}:   {"role", "park"},
		{"pad_role", "unpark"}: {"role", "unpark"},

		{"pad_search", "query"}: {"item", "search"},

		// pad_item passThrough actions. link/unlink are excluded —
		// they fan out to per-link_type cmdPaths and are tested in
		// catalog_item_test.go instead.
		{"pad_item", "create"}:  {"item", "create"},
		{"pad_item", "update"}:  {"item", "update"},
		{"pad_item", "delete"}:  {"item", "delete"},
		{"pad_item", "get"}:     {"item", "show"},
		{"pad_item", "list"}:    {"item", "list"},
		{"pad_item", "move"}:    {"item", "move"},
		{"pad_item", "restore"}: {"item", "restore"},
		{"pad_item", "deps"}:    {"item", "deps"},
		{"pad_item", "context"}: {"item", "context"},
		{"pad_item", "remind"}:  {"item", "remind"},
		// Schedules ride `pad item remind <subcommand>` (TASK-4105).
		{"pad_item", "schedule"}:             {"item", "remind", "show"},
		{"pad_item", "schedule-forecast"}:    {"item", "remind", "forecast", "set"},
		{"pad_item", "schedule-child"}:       {"item", "remind", "child", "select"},
		{"pad_item", "schedule-edit"}:        {"item", "remind", "edit"},
		{"pad_item", "schedule-delete"}:      {"item", "remind", "rm"},
		{"pad_item", "schedule-dismiss"}:     {"item", "remind", "dismiss"},
		{"pad_item", "schedule-reopen"}:      {"item", "remind", "reopen"},
		{"pad_item", "schedule-resolve"}:     {"item", "remind", "done"},
		{"pad_item", "schedule-renegotiate"}: {"item", "remind", "renegotiate"},
		{"pad_item", "schedule-link"}:        {"item", "remind", "link", "add"},
		{"pad_item", "schedule-unlink"}:      {"item", "remind", "link", "rm"},
		{"pad_item", "schedule-move"}:        {"item", "remind", "move"},
		{"pad_item", "schedule-gate"}:        {"item", "remind", "gate", "add"},
		{"pad_item", "agenda"}:               {"item", "remind", "agenda"},
		{"pad_item", "ack-reminder"}:         {"item", "ack"},
		{"pad_item", "reminders"}:            {"item", "reminders"},
		{"pad_item", "unremind"}:             {"item", "unremind"},
		{"pad_item", "link-pr"}:              {"github", "link"},
		{"pad_item", "unlink-pr"}:            {"github", "unlink"},
		{"pad_item", "claim"}:                {"item", "claim"},
		{"pad_item", "release"}:              {"item", "release"},
		{"pad_item", "patch"}:                {"item", "patch"},
		{"pad_item", "star"}:                 {"item", "star"},
		{"pad_item", "unstar"}:               {"item", "unstar"},
		{"pad_item", "starred"}:              {"item", "starred"},
		{"pad_item", "comment"}:              {"item", "comment"},
		{"pad_item", "list-comments"}:        {"item", "comments"},
		{"pad_item", "edit-comment"}:         {"item", "comment-edit"},
		{"pad_item", "delete-comment"}:       {"item", "comment-delete"},
		{"pad_item", "bulk-update"}:          {"item", "bulk-update"},
		{"pad_item", "note"}:                 {"item", "note"},
		{"pad_item", "decide"}:               {"item", "decide"},
		{"pad_item", "backlinks"}:            {"item", "backlinks"},
		{"pad_item", "history"}:              {"item", "history"},

		// pad_playbook actions (PLAN-1377 / TASK-1381). All three
		// passThrough to `pad playbook <subcommand>`.
		{"pad_playbook", "list"}:  {"playbook", "list"},
		{"pad_playbook", "get"}:   {"playbook", "show"},
		{"pad_playbook", "run"}:   {"playbook", "run"},
		{"pad_playbook", "match"}: {"playbook", "match"},

		// pad_library actions (PLAN-1560 / TASK-1563). All three
		// passThrough to `pad library <subcommand>` — list composes both
		// library endpoints with category + summary forwarding in the
		// HTTPHandlerDispatcher path; get is a single GET to
		// /library/entry; activate POSTs an item into conventions or
		// playbooks based on title precedence.
		{"pad_library", "list"}:     {"library", "list"},
		{"pad_library", "get"}:      {"library", "get"},
		{"pad_library", "activate"}: {"library", "activate"},

		// pad_attachment actions (TASK-2017, TASK-4937). Each dispatches to
		// `pad attachment <subcommand>`; delete adds --yes.
		{"pad_attachment", "list"}:    {"attachment", "list"},
		{"pad_attachment", "show"}:    {"attachment", "show"},
		{"pad_attachment", "delete"}:  {"attachment", "delete"},
		{"pad_attachment", "restore"}: {"attachment", "restore"},
	}

	// Actions whose dispatch is too custom for the cmdPath bijection —
	// they fan out to multiple cmdPaths based on a parameter. Tested
	// separately in their own files.
	skipActions := map[[2]string]bool{
		{"pad_item", "link"}:   true,
		{"pad_item", "unlink"}: true,
		// export forces `-o -` and import spills to a temp file before
		// dispatch — both reshape input, so they're outside the simple
		// 1:1 cmdPath bijection. Covered by catalog_item_artifact_test.go.
		{"pad_item", "export"}: true,
		{"pad_item", "import"}: true,
	}

	// Direction 1: every expected cmdPath resolves in cmdhelp.
	for key, cmdPath := range expected {
		if key[0] == "pad_board" || key[0] == "pad_plan_progress" {
			if _, ok := (&HTTPHandlerDispatcher{}).specialRoutes()[strings.Join(cmdPath, " ")]; !ok {
				t.Errorf("app route %v missing", cmdPath)
			}
			continue
		}
		joined := strings.Join(cmdPath, " ")
		if _, ok := doc.Commands[joined]; !ok {
			t.Errorf("expected[%s.%s] = %q is not in cmdhelp",
				key[0], key[1], joined)
		}
	}

	// Tools that handle their actions inline (no CLI dispatch) are
	// skipped — they're correct as-is and don't need expected entries.
	skipTools := map[string]bool{
		"pad_meta": true,
	}

	// Direction 2 + 3: catalog ⇄ expected bijection (modulo skipTools
	// and skipActions). Every catalog action (in non-skipped tools)
	// needs a cmdPath entry; every entry needs a corresponding catalog
	// action.
	catalogActions := map[[2]string]bool{}
	for _, def := range append(append([]ToolDef{}, Catalog...), AppCatalog...) {
		if skipTools[def.Name] {
			continue
		}
		for actionName := range def.Actions {
			key := [2]string{def.Name, actionName}
			if skipActions[key] {
				continue
			}
			catalogActions[key] = true
		}
	}
	for key := range catalogActions {
		if _, ok := expected[key]; !ok {
			t.Errorf("catalog has %s.%s but no expected cmdPath entry — add one to expected{}",
				key[0], key[1])
		}
	}
	for key := range expected {
		if !catalogActions[key] {
			t.Errorf("expected entry for %s.%s but no such action in catalog",
				key[0], key[1])
		}
	}
}

// TestReadOnlyCatalog_ActionsDispatchExpectedCmdPath actually invokes
// every catalog action through a fake dispatcher and asserts the
// captured cmdPath matches the expected table from
// TestReadOnlyCatalog_ActionsMatchCmdhelp. Closes the catalog → dispatch
// drift hole — without this, a typo like
// passThrough([]string{"some", "other"}) on pad_search.query would
// pass the bijection check (the action name still matches) but
// silently dispatch to the wrong command.
//
// The fixtureInput map covers every required positional arg across
// the read-only surface so the action handlers all reach Dispatch
// rather than erroring on missing input. Extra keys are harmless —
// BuildCLIArgs ignores anything that isn't in cmdInfo.Flags or
// cmdInfo.Args.
func TestReadOnlyCatalog_ActionsDispatchExpectedCmdPath(t *testing.T) {
	doc := liveCmdhelpDoc(t)
	// Mirror of expected{} in the bijection test, kept literal so a
	// renamed cmdPath fails THIS test loudly with the actual
	// dispatched path printed in the error message.
	expected := map[[2]string][]string{
		{"pad_board", "show"}:          {"board", "show"},
		{"pad_board", "changes"}:       {"board", "changes"},
		{"pad_plan_progress", "show"}:  {"plan-progress", "show"},
		{"pad_chat", "list"}:           {"chat", "list"},
		{"pad_chat", "inbox"}:          {"chat", "inbox"},
		{"pad_chat", "show"}:           {"chat", "show"},
		{"pad_chat", "send"}:           {"chat", "send"},
		{"pad_chat", "delete"}:         {"chat", "delete"},
		{"pad_chat", "read"}:           {"chat", "read"},
		{"pad_needs", "list"}:          {"needs", "list"},
		{"pad_needs", "not-mine"}:      {"needs", "not-mine"},
		{"pad_needs", "restore"}:       {"needs", "restore"},
		{"pad_workspace", "list"}:      {"workspace", "list"},
		{"pad_workspace", "members"}:   {"workspace", "members"},
		{"pad_workspace", "invite"}:    {"workspace", "invite"},
		{"pad_workspace", "storage"}:   {"workspace", "storage"},
		{"pad_workspace", "audit-log"}: {"workspace", "audit-log"},
		// PLAN-1519 / TASK-1521 / IDEA-1517 §1 + §4: workspace lifecycle.
		{"pad_workspace", "create"}: {"workspace", "create"},
		{"pad_workspace", "claim"}:  {"workspace", "claim"},
		// TASK-1973: workspace soft-delete recovery.
		{"pad_workspace", "deleted"}: {"workspace", "deleted"},
		{"pad_workspace", "restore"}: {"workspace", "restore"},
		{"pad_workspace", "rename"}:  {"workspace", "rename"},

		{"pad_collection", "list"}:   {"collection", "list"},
		{"pad_collection", "create"}: {"collection", "create"},
		{"pad_collection", "update"}: {"collection", "update"},
		{"pad_collection", "delete"}: {"collection", "delete"},
		// TASK-2189: archive is reversible.
		{"pad_collection", "list-archived"}: {"collection", "archived"},
		{"pad_collection", "restore"}:       {"collection", "restore"},

		{"pad_project", "dashboard"}: {"project", "dashboard"},
		{"pad_project", "next"}:      {"project", "next"},
		{"pad_project", "ready"}:     {"project", "ready"},
		{"pad_project", "stale"}:     {"project", "stale"},
		{"pad_project", "standup"}:   {"project", "standup"},
		{"pad_project", "changelog"}: {"project", "changelog"},
		{"pad_project", "report"}:    {"project", "report"},
		{"pad_project", "activity"}:  {"project", "activity"},
		{"pad_project", "catch-up"}:  {"project", "catch-up"},

		{"pad_role", "list"}:   {"role", "list"},
		{"pad_role", "create"}: {"role", "create"},
		{"pad_role", "update"}: {"role", "update"},
		{"pad_role", "delete"}: {"role", "delete"},
		{"pad_role", "park"}:   {"role", "park"},
		{"pad_role", "unpark"}: {"role", "unpark"},

		{"pad_search", "query"}: {"item", "search"},

		// pad_item passThrough actions. link/unlink excluded — see
		// catalog_item_test.go for their dispatch test.
		{"pad_item", "create"}:  {"item", "create"},
		{"pad_item", "update"}:  {"item", "update"},
		{"pad_item", "delete"}:  {"item", "delete"},
		{"pad_item", "get"}:     {"item", "show"},
		{"pad_item", "list"}:    {"item", "list"},
		{"pad_item", "move"}:    {"item", "move"},
		{"pad_item", "restore"}: {"item", "restore"},
		{"pad_item", "deps"}:    {"item", "deps"},
		{"pad_item", "context"}: {"item", "context"},
		{"pad_item", "remind"}:  {"item", "remind"},
		// Schedules ride `pad item remind <subcommand>` (TASK-4105).
		{"pad_item", "schedule"}:             {"item", "remind", "show"},
		{"pad_item", "schedule-forecast"}:    {"item", "remind", "forecast", "set"},
		{"pad_item", "schedule-child"}:       {"item", "remind", "child", "select"},
		{"pad_item", "schedule-edit"}:        {"item", "remind", "edit"},
		{"pad_item", "schedule-delete"}:      {"item", "remind", "rm"},
		{"pad_item", "schedule-dismiss"}:     {"item", "remind", "dismiss"},
		{"pad_item", "schedule-reopen"}:      {"item", "remind", "reopen"},
		{"pad_item", "schedule-resolve"}:     {"item", "remind", "done"},
		{"pad_item", "schedule-renegotiate"}: {"item", "remind", "renegotiate"},
		{"pad_item", "schedule-link"}:        {"item", "remind", "link", "add"},
		{"pad_item", "schedule-unlink"}:      {"item", "remind", "link", "rm"},
		{"pad_item", "schedule-move"}:        {"item", "remind", "move"},
		{"pad_item", "schedule-gate"}:        {"item", "remind", "gate", "add"},
		{"pad_item", "agenda"}:               {"item", "remind", "agenda"},
		{"pad_item", "ack-reminder"}:         {"item", "ack"},
		{"pad_item", "reminders"}:            {"item", "reminders"},
		{"pad_item", "unremind"}:             {"item", "unremind"},
		{"pad_item", "link-pr"}:              {"github", "link"},
		{"pad_item", "unlink-pr"}:            {"github", "unlink"},
		{"pad_item", "claim"}:                {"item", "claim"},
		{"pad_item", "release"}:              {"item", "release"},
		{"pad_item", "patch"}:                {"item", "patch"},
		{"pad_item", "star"}:                 {"item", "star"},
		{"pad_item", "unstar"}:               {"item", "unstar"},
		{"pad_item", "starred"}:              {"item", "starred"},
		{"pad_item", "comment"}:              {"item", "comment"},
		{"pad_item", "list-comments"}:        {"item", "comments"},
		{"pad_item", "edit-comment"}:         {"item", "comment-edit"},
		{"pad_item", "delete-comment"}:       {"item", "comment-delete"},
		{"pad_item", "bulk-update"}:          {"item", "bulk-update"},
		{"pad_item", "note"}:                 {"item", "note"},
		{"pad_item", "decide"}:               {"item", "decide"},
		{"pad_item", "backlinks"}:            {"item", "backlinks"},

		// pad_playbook actions (PLAN-1377 / TASK-1381).
		{"pad_playbook", "list"}:  {"playbook", "list"},
		{"pad_playbook", "get"}:   {"playbook", "show"},
		{"pad_playbook", "run"}:   {"playbook", "run"},
		{"pad_playbook", "match"}: {"playbook", "match"},

		// pad_attachment actions (TASK-2017, TASK-4937).
		{"pad_attachment", "list"}:    {"attachment", "list"},
		{"pad_attachment", "show"}:    {"attachment", "show"},
		{"pad_attachment", "delete"}:  {"attachment", "delete"},
		{"pad_attachment", "restore"}: {"attachment", "restore"},
	}

	// Required-positional fixture: every CLI command in the v0.2
	// surface gets its required args satisfied so BuildCLIArgs reaches
	// dispatcher.Dispatch instead of returning a missing-arg error.
	fixtureInput := map[string]any{
		"target": "C12", "body": "hello", "seq": float64(4), "to": float64(4),
		"email":             "test@example.com",
		"name":              "test-name",
		"slug":              "test-slug",
		"query":             "test-query",
		"ref":               "TASK-1",
		"refs":              []any{"TASK-1", "TASK-2"}, // bulk-update only
		"collection":        "tasks",
		"title":             "test title",
		"target_collection": "ideas",
		"message":           "test message",
		"summary":           "test summary",
		"decision":          "test decision",
		// PLAN-1519 / TASK-1521 — workspace.claim needs a `code` positional;
		// `name` (above) doubles as the workspace.create positional.
		"code": "123456", "workspace": "test-workspace", "new_slug": "new-workspace",
		// pad_attachment.show needs an attachment_id positional.
		"attachment_id": "att-1",
		"since":         "0", "access_epoch": "epoch",
		// Exercise the by-id ack form; the per-action fixture removes ref.
		"reminder_id": "rem-1",
		"remind_at":   "2026-08-01T09:00:00Z",
		// pad_item.schedule-resolve needs the state and the occurrence it
		// resolves (TASK-4105).
		"state":         "done",
		"occurrence_at": "2026-11-09T09:00:00Z",
		"resolution_id": "11111111-1111-4111-8111-111111111111",
		// pad_item.schedule-renegotiate needs a reason (TASK-4356).
		"reason": "slipped",
		// pad_playbook.match needs a `text` positional (TASK-3120).
		"text": "test text",
		// pad_item.edit-comment / delete-comment address a COMMENT on `ref`
		// (TASK-2695).
		"comment_id": "c-1",
	}

	for _, def := range append(append([]ToolDef{}, Catalog...), AppCatalog...) {
		if def.Name == "pad_meta" {
			continue // inline-handled, doesn't dispatch
		}
		for actionName, handler := range def.Actions {
			key := [2]string{def.Name, actionName}
			wantCmdPath, ok := expected[key]
			if !ok {
				// link/unlink and other custom-dispatch actions skipped —
				// they have dedicated tests; the bijection check covers
				// the catalog/expected pair.
				continue
			}
			t.Run(def.Name+"."+actionName, func(t *testing.T) {
				disp := &fakeDispatcher{}
				env := ActionEnv{
					Doc:        doc,
					Workspace:  NewWorkspaceState("docapp"),
					Dispatcher: disp,
				}
				// Per-test copy so cross-test ordering doesn't matter.
				input := make(map[string]any, len(fixtureInput))
				for k, v := range fixtureInput {
					input[k] = v
				}
				task4105FixtureFor(key[0]+"."+key[1], input)
				res, err := handler(context.Background(), input, env)
				if err != nil {
					t.Fatalf("handler returned protocol error: %v", err)
				}
				if res != nil && res.IsError {
					t.Fatalf("handler returned error result (BuildCLIArgs likely missing input): %s",
						textOf(res))
				}
				if !equalStrings(disp.gotPath, wantCmdPath) {
					t.Errorf("dispatched cmdPath = %v, want %v", disp.gotPath, wantCmdPath)
				}
			})
		}
	}
}

// TestPadWorkspaceAuditLog_RenamesActionFilter is the regression test
// for the action-flag-shadow bug: the catalog's `action_filter` input
// must arrive at the dispatcher as `--action <value>`. If the rename
// regresses, audit-log filtering silently breaks.
func TestPadWorkspaceAuditLog_RenamesActionFilter(t *testing.T) {
	disp := &fakeDispatcher{}
	env := ActionEnv{
		Doc:        liveCmdhelpDoc(t),
		Workspace:  NewWorkspaceState("docapp"),
		Dispatcher: disp,
	}

	_, err := actionWorkspaceAuditLog(context.Background(), map[string]any{
		"action_filter": "item.created",
		"days":          float64(7),
	}, env)
	if err != nil {
		t.Fatalf("dispatch error: %v", err)
	}
	if !equalStrings(disp.gotPath, []string{"workspace", "audit-log"}) {
		t.Errorf("cmdPath = %v, want [workspace audit-log]", disp.gotPath)
	}
	// The dispatched cliArgs should include "--action item.created"
	// and "--days 7" — not "--action_filter ..." and not bare action.
	joined := strings.Join(disp.gotArgs, " ")
	if !strings.Contains(joined, "--action item.created") {
		t.Errorf("cliArgs should contain '--action item.created'; got %q", joined)
	}
	if strings.Contains(joined, "action_filter") {
		t.Errorf("cliArgs should not contain 'action_filter' (rename leaked); got %q", joined)
	}
	if !strings.Contains(joined, "--days 7") {
		t.Errorf("cliArgs should contain '--days 7'; got %q", joined)
	}
}

// TestPadWorkspaceAuditLog_ForwardsWithoutFilter exercises the
// no-rename path: a call with no action_filter dispatches identically
// to passThrough.
func TestPadWorkspaceAuditLog_ForwardsWithoutFilter(t *testing.T) {
	disp := &fakeDispatcher{}
	env := ActionEnv{
		Doc:        liveCmdhelpDoc(t),
		Workspace:  NewWorkspaceState("docapp"),
		Dispatcher: disp,
	}
	_, err := actionWorkspaceAuditLog(context.Background(), map[string]any{
		"actor": "dave",
	}, env)
	if err != nil {
		t.Fatalf("dispatch error: %v", err)
	}
	joined := strings.Join(disp.gotArgs, " ")
	if !strings.Contains(joined, "--actor dave") {
		t.Errorf("cliArgs should contain '--actor dave'; got %q", joined)
	}
	if strings.Contains(joined, "--action ") {
		t.Errorf("cliArgs should not contain '--action ...' when no filter set; got %q", joined)
	}
}

// liveCmdhelpDoc returns a minimal cmdhelp.Document with every
// command path the read-only catalog references. Lighter than
// re-running pad's full cobra emitter inside tests; lets the
// table-driven assertions above run without external deps.
func liveCmdhelpDoc(t *testing.T) *cmdhelp.Document {
	t.Helper()
	mkFlags := func(names ...string) map[string]cmdhelp.Flag {
		out := make(map[string]cmdhelp.Flag, len(names))
		for _, n := range names {
			out[n] = cmdhelp.Flag{Type: "string"}
		}
		return out
	}
	mkArgs := func(names ...string) []cmdhelp.Arg {
		out := make([]cmdhelp.Arg, len(names))
		for i, n := range names {
			out[i] = cmdhelp.Arg{Name: n, Required: true}
		}
		return out
	}
	return &cmdhelp.Document{
		CmdhelpVersion: "0.1",
		Binary:         "pad",
		Commands: map[string]cmdhelp.Command{
			"chat list":      {},
			"chat inbox":     {Flags: mkFlags("agent")},
			"chat show":      {Args: mkArgs("target"), Flags: mkFlags("since", "limit", "no-mark")},
			"chat send":      {Args: mkArgs("target", "body"), Flags: mkFlags("reply-to", "op-key", "context-workspace")},
			"chat delete":    {Args: mkArgs("target", "seq")},
			"chat read":      {Args: mkArgs("target"), Flags: mkFlags("to")},
			"needs list":     {Flags: mkFlags("view", "limit", "cursor")},
			"needs not-mine": {Args: []cmdhelp.Arg{{Name: "ref", Required: true, Repeatable: true}}, Flags: mkFlags("to-role", "to-user")},
			"needs restore":  {Args: []cmdhelp.Arg{{Name: "ref", Required: true, Repeatable: true}}},
			// TASK-4944: pad_meta claim-link. No args or flags.
			"auth claim-link": {Summary: "fresh claim link for an unclaimed account"},
			// Workspace
			"workspace list":    {Summary: "list ws"},
			"workspace members": {Summary: "list members", Flags: mkFlags("workspace")},
			"workspace invite": {
				Summary: "invite",
				Args:    mkArgs("email"),
				Flags:   mkFlags("workspace", "role"),
			},
			"workspace storage": {Summary: "storage", Flags: mkFlags("workspace")},
			// PLAN-1519 / TASK-1521 / IDEA-1517 §1 + §4: workspace lifecycle.
			"workspace create": {
				Summary: "create workspace non-interactively",
				Args:    mkArgs("name"),
				Flags:   mkFlags("slug", "template"),
			},
			"workspace claim": {
				Summary: "claim a workspace by 6-digit code",
				Args:    mkArgs("code"),
				Flags:   mkFlags("workspace"),
			},
			"workspace rename": {Summary: "rename workspace", Args: mkArgs("workspace", "new_slug"), Flags: mkFlags("name")},
			// TASK-1973: workspace soft-delete recovery.
			"workspace deleted": {Summary: "list soft-deleted workspaces"},
			"workspace restore": {
				Summary: "restore a soft-deleted workspace",
				Args:    mkArgs("slug"),
			},
			"workspace audit-log": {
				Summary: "audit log",
				Flags: map[string]cmdhelp.Flag{
					"action": {Type: "string"},
					"actor":  {Type: "string"},
					"days":   {Type: "int"},
					"limit":  {Type: "int"},
				},
			},
			// Collection
			"collection list": {Summary: "list cols", Flags: mkFlags("workspace")},
			"collection create": {
				Summary: "create col",
				Args:    mkArgs("name"),
				Flags: mkFlags(
					"workspace", "fields", "icon", "description",
					"layout", "default-view", "board-group-by",
				),
			},
			"collection update": {
				Summary: "update col",
				Args:    mkArgs("slug"),
				Flags: mkFlags(
					"workspace", "name", "icon", "description", "prefix",
					"fields", "schema", "sort-order",
				),
			},
			"collection delete": {
				Summary: "delete col",
				Args:    mkArgs("slug"),
				Flags:   mkFlags("workspace"),
			},
			"collection archived": {Summary: "list archived cols", Flags: mkFlags("workspace")},
			"collection restore": {
				Summary: "restore col",
				Args:    mkArgs("slug"),
				Flags:   mkFlags("workspace"),
			},
			// Project
			"project dashboard": {Summary: "dash", Flags: mkFlags("workspace")},
			"project next":      {Summary: "next", Flags: mkFlags("workspace", "role")},
			"project ready":     {Summary: "ready", Flags: mkFlags("workspace", "role")},
			"project stale":     {Summary: "stale", Flags: mkFlags("workspace")},
			"project standup": {
				Summary: "standup",
				Flags: map[string]cmdhelp.Flag{
					"workspace": {Type: "string"},
					"days":      {Type: "int"},
				},
			},
			"project changelog": {
				Summary: "changelog",
				Flags: map[string]cmdhelp.Flag{
					"workspace": {Type: "string"},
					"days":      {Type: "int"},
					"since":     {Type: "string"},
					"parent":    {Type: "string"},
				},
			},
			"project report": {
				Summary: "report",
				Flags: map[string]cmdhelp.Flag{
					"workspace":   {Type: "string"},
					"window":      {Type: "string"},
					"collections": {Type: "string"},
				},
			},
			"project activity": {
				Summary: "activity",
				Flags: map[string]cmdhelp.Flag{
					"workspace": {Type: "string"},
					"limit":     {Type: "int"},
					"actor":     {Type: "string"},
					"since":     {Type: "string"},
				},
			},
			"project catch-up": {
				Summary: "catch-up",
				Flags:   map[string]cmdhelp.Flag{"workspace": {Type: "string"}},
			},
			// Role
			"role list": {Summary: "list roles", Flags: mkFlags("workspace")},
			"role create": {
				Summary: "create role",
				Args:    mkArgs("name"),
				Flags:   mkFlags("workspace", "description", "icon", "tools"),
			},
			"role update": {
				Summary: "update role",
				Args:    mkArgs("slug"),
				Flags: mkFlags(
					"workspace", "name", "new-slug", "description", "icon",
					"tools", "sort-order",
				),
			},
			"role delete": {
				Summary: "delete role",
				Args:    mkArgs("slug"),
				Flags:   mkFlags("workspace"),
			},
			"role park": {
				Summary: "park role lane",
				Args:    mkArgs("slug"),
				Flags: func() map[string]cmdhelp.Flag {
					f := mkFlags("workspace", "before", "after")
					f["expected-park-seq"] = cmdhelp.Flag{Type: "int"}
					return f
				}(),
			},
			"role unpark": {
				Summary: "unpark role lane",
				Args:    mkArgs("slug"),
				Flags: func() map[string]cmdhelp.Flag {
					f := mkFlags("workspace")
					f["expected-park-seq"] = cmdhelp.Flag{Type: "int"}
					return f
				}(),
			},
			// Search (item search)
			"item search": {
				Summary: "search items",
				Args:    mkArgs("query"),
				Flags: func() map[string]cmdhelp.Flag {
					f := mkFlags(
						"workspace", "collection", "status", "priority",
						"sort", "limit", "offset",
					)
					f["all-workspaces"] = cmdhelp.Flag{Type: "bool"}
					return f
				}(),
			},
			// pad_item surface (TASK-981)
			"item create": {
				Summary: "create item",
				Args:    mkArgs("collection", "title"),
				Flags: mkFlags(
					"workspace", "assign", "category", "content", "field",
					"parent", "priority", "role", "status", "tags",
				),
			},
			"item update": {
				Summary: "update item",
				Args:    mkArgs("ref"),
				Flags: func() map[string]cmdhelp.Flag {
					f := mkFlags(
						"workspace", "assign", "category", "comment", "content",
						"field", "parent", "priority", "role", "status",
						"tags", "title",
					)
					// IDEA-1494: --force bypasses the open-children guard.
					f["force"] = cmdhelp.Flag{Type: "bool"}
					return f
				}(),
			},
			"item delete": {
				Summary: "delete item",
				Args:    mkArgs("ref"),
				Flags:   mkFlags("workspace"),
			},
			"item restore": {
				Summary: "restore item",
				Args:    mkArgs("ref"),
				Flags:   mkFlags("workspace"),
			},
			"item show": {
				Summary: "show item",
				Args:    mkArgs("ref"),
				Flags:   mkFlags("workspace"),
			},
			"item list": {
				Summary: "list items",
				Args:    []cmdhelp.Arg{{Name: "collection"}}, // optional
				Flags: map[string]cmdhelp.Flag{
					"workspace":  {Type: "string"},
					"all":        {Type: "bool"},
					"assign":     {Type: "string"},
					"field":      {Type: "[]string", Repeatable: true},
					"group-by":   {Type: "string"},
					"limit":      {Type: "int"},
					"parent":     {Type: "string"},
					"priority":   {Type: "string"},
					"role":       {Type: "string"},
					"sort":       {Type: "string"},
					"status":     {Type: "string"},
					"unparented": {Type: "bool"},
				},
			},
			"item move": {
				Summary: "move item",
				Args:    mkArgs("ref", "target-collection"),
				Flags: map[string]cmdhelp.Flag{
					"workspace": {Type: "string"},
					"field":     {Type: "[]string", Repeatable: true},
					// IDEA-1494: move now honors the same
					// open-children guard override the update path
					// does.
					"force": {Type: "bool"},
				},
			},
			"item deps": {
				Summary: "show deps",
				Args:    mkArgs("ref"),
				Flags:   mkFlags("workspace"),
			},
			"item context": {
				Summary: "item brief",
				Args:    mkArgs("ref"),
				Flags:   mkFlags("workspace", "intent", "role", "budget"),
			},
			"item remind": {
				Summary: "arm a reminder or a schedule",
				Args:    mkArgs("ref"),
				Flags:   scheduleFlags(mkFlags("workspace", "remind-at", "rearm", "every", "start", "deadline", "window", "anchor", "audience", "tz")),
			},
			"item remind forecast set":   {Summary: "set a forecast", Args: mkArgs("ref", "value"), Flags: mkFlags("workspace", "source")},
			"item remind forecast clear": {Summary: "clear a forecast", Args: mkArgs("ref"), Flags: mkFlags("workspace")},
			"item remind child select":   {Summary: "select a child", Args: mkArgs("ref", "child-ref"), Flags: mkFlags("workspace")},
			"item remind child waive":    {Summary: "waive a child", Args: mkArgs("ref", "child-ref"), Flags: mkFlags("workspace", "reason")},
			"item remind child remove":   {Summary: "remove a child", Args: mkArgs("ref", "child-ref"), Flags: mkFlags("workspace")},
			"item remind show": {
				Summary: "show a schedule",
				Args:    mkArgs("ref"),
				Flags:   mkFlags("workspace"),
			},
			"item remind edit": {
				Summary: "edit a schedule",
				Args:    mkArgs("ref"),
				Flags:   scheduleFlags(mkFlags("workspace", "every", "start", "deadline", "window", "anchor", "audience", "tz")),
			},
			"item remind rm": {
				Summary: "delete a schedule",
				Args:    mkArgs("ref"),
				Flags:   map[string]cmdhelp.Flag{"workspace": {Type: "string"}, "yes": {Type: "bool"}},
			},
			"item remind dismiss": {Summary: "dismiss an ended schedule", Args: mkArgs("ref"), Flags: mkFlags("workspace")},
			"item remind reopen":  {Summary: "reopen an occurrence", Args: mkArgs("ref"), Flags: mkFlags("workspace", "resolution")},
			"item remind ack":     {Summary: "acknowledge", Args: mkArgs("ref"), Flags: mkFlags("workspace", "occurrence")},
			"item remind done":    {Summary: "resolve done", Args: mkArgs("ref"), Flags: withEndSchedule(mkFlags("workspace", "comment", "occurrence", "at"))},
			"item remind renegotiate": {Summary: "change a deadline", Args: mkArgs("ref"), Flags: func() map[string]cmdhelp.Flag {
				f := mkFlags("workspace", "reason", "scope", "deadline", "behavior", "revision")
				f["deadline-offset-days"], f["deadline-offset-secs"] = cmdhelp.Flag{Type: "int"}, cmdhelp.Flag{Type: "int"}
				f["remove-deadline"], f["apply"] = cmdhelp.Flag{Type: "bool"}, cmdhelp.Flag{Type: "bool"}
				return f
			}()},
			"item remind skip":   {Summary: "resolve skip", Args: mkArgs("ref"), Flags: withEndSchedule(mkFlags("workspace", "comment", "occurrence"))},
			"item remind snooze": {Summary: "resolve snooze", Args: mkArgs("ref"), Flags: mkFlags("workspace", "comment", "occurrence", "until")},
			"item remind move": {Summary: "resolve or cascade move", Args: mkArgs("ref"), Flags: func() map[string]cmdhelp.Flag {
				f := mkFlags("workspace", "comment", "occurrence", "until", "role", "to", "revision", "reason")
				f["apply"], f["ack-violations"] = cmdhelp.Flag{Type: "bool"}, cmdhelp.Flag{Type: "bool"}
				f["past-deadline"] = cmdhelp.Flag{Type: "bool"}
				return f
			}()},
			"item remind link add":  {Args: mkArgs("parent-ref", "child-ref"), Flags: graphFixtureFlags(mkFlags("workspace", "parent-role", "child-role", "offset-json", "cancel-policy", "reason", "revision"))},
			"item remind link edit": {Args: mkArgs("link-id"), Flags: graphFixtureFlags(mkFlags("workspace", "offset-json", "cancel-policy", "reason", "revision"))},
			"item remind link rm":   {Args: mkArgs("link-id"), Flags: mkFlags("workspace")},
			"item remind link list": {Args: mkArgs("ref"), Flags: mkFlags("workspace")},
			"item remind gate add":  {Args: mkArgs("ref", "blocker-ref"), Flags: mkFlags("workspace")},
			"item remind gate rm":   {Args: mkArgs("gate-id"), Flags: mkFlags("workspace")},
			"item remind gate list": {Args: mkArgs("ref"), Flags: mkFlags("workspace")},
			"item remind agenda": {Summary: "the agenda", Flags: func() map[string]cmdhelp.Flag {
				f := mkFlags("workspace", "from", "to", "tz", "days", "recipient", "audience")
				f["stale"] = cmdhelp.Flag{Type: "bool"}
				f["all-workspaces"] = cmdhelp.Flag{Type: "bool"}
				return f
			}()},
			"item ack": {
				Summary: "acknowledge a fired reminder",
				Args:    mkArgs("reminder-id-or-ref"),
				Flags:   mkFlags("workspace"),
			},
			"item reminders": {
				Summary: "list an item's reminders",
				Args:    mkArgs("ref"),
				Flags:   mkFlags("workspace"),
			},
			"item unremind": {
				Summary: "disarm a reminder",
				Args:    mkArgs("reminder-id"),
				Flags:   mkFlags("workspace"),
			},
			"github link": {
				Summary: "link a PR to an item",
				Args:    []cmdhelp.Arg{{Name: "item-ref"}},
				Flags:   mkFlags("workspace", "pr-number", "pr-url", "pr-title", "pr-state", "pr-branch", "pr-repo"),
			},
			"github unlink": {
				Summary: "remove an item's PR link",
				Args:    mkArgs("item-ref"),
				Flags:   mkFlags("workspace"),
			},
			"item claim": {
				Summary: "claim an execution lease",
				Args:    mkArgs("ref"),
				Flags: func() map[string]cmdhelp.Flag {
					f := mkFlags("workspace", "holder", "ttl")
					f["ignore-park"] = cmdhelp.Flag{Type: "bool"}
					return f
				}(),
			},
			"item release": {
				Summary: "release an execution lease",
				Args:    mkArgs("ref"),
				Flags:   mkFlags("workspace", "holder"),
			},
			"item patch": {
				Summary: "replace exact text in an item's body",
				Args:    mkArgs("ref"),
				Flags:   mkFlags("workspace", "edits", "expected-seq", "undo", "op-key"),
			},
			"item star": {
				Summary: "star item",
				Args:    mkArgs("ref"),
				Flags:   mkFlags("workspace"),
			},
			"item unstar": {
				Summary: "unstar item",
				Args:    mkArgs("ref"),
				Flags:   mkFlags("workspace"),
			},
			"item starred": {
				Summary: "list starred",
				Flags: map[string]cmdhelp.Flag{
					"workspace": {Type: "string"},
					"all":       {Type: "bool"},
					"limit":     {Type: "int"}, // BUG-3790
				},
			},
			"item comment": {
				Summary: "add comment",
				Args:    mkArgs("ref", "message"),
				Flags:   mkFlags("workspace", "reply-to"),
			},
			"item comments": {
				Summary: "list comments",
				Args:    mkArgs("ref"),
				Flags:   mkFlags("workspace"),
			},
			"item comment-edit": {
				Summary: "edit comment",
				Args:    append(mkArgs("ref", "comment-id"), cmdhelp.Arg{Name: "message"}),
				Flags:   mkFlags("workspace"),
			},
			"item comment-delete": {
				Summary: "delete comment",
				Args:    mkArgs("ref", "comment-id"),
				Flags:   mkFlags("workspace"),
			},
			"item backlinks": {
				Summary: "list inbound [[...]] references",
				Args:    mkArgs("ref"),
				Flags: map[string]cmdhelp.Flag{
					"workspace": {Type: "string"},
					"limit":     {Type: "int"},
					"offset":    {Type: "int"},
				},
			},
			"item history": {
				Summary: "item version history",
				Args:    mkArgs("ref"),
				Flags: func() map[string]cmdhelp.Flag {
					f := mkFlags("workspace")
					f["full"] = cmdhelp.Flag{Type: "bool"}
					// Mirrors `pad item history --limit` (BUG-2608). This
					// fixture is what BuildCLIArgs consults in tests, so a
					// flag missing here is silently dropped from the emitted
					// args — the catalog default would look applied and reach
					// the CLI as nothing.
					f["limit"] = cmdhelp.Flag{Type: "int"}
					return f
				}(),
			},
			"item bulk-update": {
				Summary: "bulk update",
				Args:    []cmdhelp.Arg{{Name: "ref", Required: true, Repeatable: true}},
				Flags: func() map[string]cmdhelp.Flag {
					f := mkFlags("workspace", "priority", "status")
					f["force"] = cmdhelp.Flag{Type: "bool"}
					return f
				}(),
			},
			"item note": {
				Summary: "add note",
				Args:    mkArgs("ref", "summary"),
				Flags:   mkFlags("workspace", "details"),
			},
			"item decide": {
				Summary: "record decision",
				Args:    mkArgs("ref", "decision"),
				Flags:   mkFlags("workspace", "rationale"),
			},
			"item export": {
				Summary: "export artifact",
				Args:    mkArgs("ref"),
				Flags:   mkFlags("workspace", "output"),
			},
			"item import": {
				Summary: "import artifact",
				Args:    mkArgs("file"),
				Flags:   mkFlags("workspace"),
			},
			// Link family — used by catalog_item_test.go for the
			// link/unlink dispatch tests. Args mirror the real CLI's
			// inconsistent positional names.
			"item block": {
				Summary: "block item",
				Args:    mkArgs("source-ref", "target-ref"),
				Flags:   mkFlags("workspace"),
			},
			"item unblock": {
				Summary: "unblock item",
				Args:    mkArgs("source-ref", "target-ref"),
				Flags:   mkFlags("workspace"),
			},
			"item blocked-by": {
				Summary: "blocked-by item",
				Args:    mkArgs("source-ref", "blocker-ref"),
				Flags:   mkFlags("workspace"),
			},
			"item supersedes": {
				Summary: "supersedes",
				Args:    mkArgs("new-ref", "old-ref"),
				Flags:   mkFlags("workspace"),
			},
			"item unsupersede": {
				Summary: "unsupersede",
				Args:    mkArgs("new-ref", "old-ref"),
				Flags:   mkFlags("workspace"),
			},
			"item implements": {
				Summary: "implements",
				Args:    mkArgs("implementer-ref", "target-ref"),
				Flags:   mkFlags("workspace"),
			},
			"item unimplements": {
				Summary: "unimplements",
				Args:    mkArgs("implementer-ref", "target-ref"),
				Flags:   mkFlags("workspace"),
			},
			"item split-from": {
				Summary: "split-from",
				Args:    mkArgs("child-ref", "parent-ref"),
				Flags:   mkFlags("workspace"),
			},
			"item unsplit": {
				Summary: "unsplit",
				Args:    mkArgs("child-ref", "parent-ref"),
				Flags:   mkFlags("workspace"),
			},
			// pad_playbook surface (PLAN-1377 / TASK-1381). All three
			// passThrough to `pad playbook <subcommand>`; the live CLI
			// adds these in TASK-1382 — the test cmdhelp stub mirrors
			// them so the bijection assertions still hold here.
			"playbook list": {
				Summary: "list playbooks",
				Flags:   mkFlags("workspace"),
			},
			"playbook show": {
				Summary: "show playbook",
				Args:    mkArgs("ref"),
				Flags:   mkFlags("workspace"),
			},
			"playbook run": {
				Summary: "run playbook",
				Args: []cmdhelp.Arg{
					{Name: "ref", Required: true},
					{Name: "args", Required: false, Repeatable: true},
				},
				Flags: mkFlags("workspace"),
			},
			"playbook match": {
				Summary: "match text against active playbooks",
				Args:    mkArgs("text"),
				Flags:   mkFlags("workspace"),
			},
			// pad_library surface (PLAN-1560 / TASK-1563). list / get /
			// activate passThrough to `pad library <subcommand>`. The
			// HTTPHandlerDispatcher path uses category + full inputs to
			// build query strings; the ExecDispatcher path forwards them
			// as CLI flags via BuildCLIArgs.
			"library list": {
				Summary: "list library",
				Flags: map[string]cmdhelp.Flag{
					"category": {Type: "string"},
					"type":     {Type: "string"},
					"full":     {Type: "bool"},
				},
			},
			"library get": {
				Summary: "get one library entry",
				Args:    mkArgs("title"),
			},
			"library activate": {
				Summary: "activate library entry",
				Args:    mkArgs("title"),
				Flags:   mkFlags("workspace"),
			},
			// pad_attachment surface (TASK-2017). list / show
			// passThrough to `pad attachment <subcommand>`; read-only
			// metadata. show takes an attachment-id positional
			// (attachment_id in MCP form).
			"attachment list": {
				Summary: "list attachments",
				Flags: map[string]cmdhelp.Flag{
					"workspace":  {Type: "string"},
					"item":       {Type: "string"},
					"category":   {Type: "string"},
					"collection": {Type: "string"},
					"attached":   {Type: "bool"},
					"deleted":    {Type: "bool"},
					"unattached": {Type: "bool"},
					"sort":       {Type: "string"},
					"limit":      {Type: "int"},
					"offset":     {Type: "int"},
				},
			},
			"attachment show": {
				Summary: "show attachment metadata",
				Args:    mkArgs("attachment-id"),
				Flags:   mkFlags("workspace", "variant"),
			},
			// TASK-4937: delete and restore take one or more ids.
			"attachment delete": {
				Summary: "delete attachments",
				Args:    []cmdhelp.Arg{{Name: "attachment-id", Required: true, Repeatable: true}},
				Flags:   map[string]cmdhelp.Flag{"workspace": {Type: "string"}, "yes": {Type: "bool"}},
			},
			"attachment restore": {
				Summary: "restore deleted attachments",
				Args:    []cmdhelp.Arg{{Name: "attachment-id", Required: true, Repeatable: true}},
				Flags:   mkFlags("workspace"),
			},
		},
	}
}

// scheduleFlags adds the `floating` and `day-start` bools to a string-flag
// set, as the real `pad item remind` and `pad item remind edit` declare them.
func scheduleFlags(base map[string]cmdhelp.Flag) map[string]cmdhelp.Flag {
	base["floating"] = cmdhelp.Flag{Type: "bool"}
	base["day-start"] = cmdhelp.Flag{Type: "bool"}
	return base
}

func graphFixtureFlags(f map[string]cmdhelp.Flag) map[string]cmdhelp.Flag {
	f["apply"], f["ack-violations"] = cmdhelp.Flag{Type: "bool"}, cmdhelp.Flag{Type: "bool"}
	return f
}

// withEndSchedule adds the booleans --end-schedule (TASK-4537) and --dismiss
// (TASK-4806) of done and skip.
func withEndSchedule(f map[string]cmdhelp.Flag) map[string]cmdhelp.Flag {
	f["end-schedule"] = cmdhelp.Flag{Type: "bool"}
	f["dismiss"] = cmdhelp.Flag{Type: "bool"}
	return f
}
