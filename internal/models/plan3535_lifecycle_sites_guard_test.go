package models_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// PLAN-3535's classification guard (the Go half; the web half lives in
// web/src). The behavioural fixture (server's
// TestPLAN3535_ReferenceItemsCountTowardNoOpenWork) proves every surface it
// lists leaves reference items out; this catches a NEW surface it does not
// list. It enumerates every call of a lifecycle helper, the functions that
// decide "is this item open / done / counted", and requires each call site to
// be classified below: "exclude: <how reference items are left out>" or
// "keep: <why this site counts every item>". A new site, or one that moved to
// another function, fails until someone decides which it is.
//
// DELIBERATELY NAME-BASED, keyed on file + enclosing function + helper, not an
// analysis of what each site counts: the reason is the thing review argues
// about, and a scanner that tried to judge it would invite the open-ended
// review loop a classification table avoids.
var lifecycleHelpers = map[string]bool{
	"IsTerminalItem":                true,
	"IsAbandonedItem":               true,
	"isItemDone":                    true,
	"childProgressState":            true,
	"buildChildrenDoneExpr":         true,
	"buildChildrenUncountedExpr":    true,
	"CollectionCompletedWorkValues": true,
	"nonTerminalFilter":             true,
	"workspaceDoneExpr":             true,
	"closedByIndexExpr":             true,
	"doneFiltersForWorkspace":       true,
}

var lifecycleSites = map[string]string{
	"internal/store/agenda_roles.go::expandAgendaCut::buildChildrenDoneExpr":   "keep: selects recorded-only history for an explicitly attached commitment, not an open-work count (TASK-4354)",
	"internal/store/agenda_roles.go::expandAgendaCut::doneFiltersForWorkspace": "keep: the terminal history decision for that same explicit commitment (TASK-4354)",
	"internal/store/agenda_roles.go::ListAgendaWork::closedByIndexExpr":        "exclude: only ever skips items workspaceDoneExpr also calls done (TASK-5319)",
	"internal/store/agenda_roles.go::ListAgendaWork::workspaceDoneExpr":        "exclude: unplaced candidates require CollectionTracksWorkJSON; explicit commitments and gates on reference items remain deliberate (TASK-4354)",
	// The helpers themselves, composed of each other.
	"internal/models/close_state.go::ItemCloseState::IsTerminalItem":                      "keep: an item's own close state (open/done/abandoned), not a count",
	"internal/models/close_state.go::ItemCloseState::IsAbandonedItem":                     "keep: an item's own close state, not a count",
	"internal/server/handlers_dashboard.go::isItemDone::IsTerminalItem":                   "keep: the done predicate itself; each caller below is classified",
	"internal/server/handlers_dashboard.go::childProgressState::IsAbandonedItem":          "exclude: the progress predicate; isReferenceCollection answers first",
	"internal/server/handlers_dashboard.go::childProgressState::IsTerminalItem":           "exclude: the progress predicate; isReferenceCollection answers first",
	"internal/store/items.go::nonTerminalFilter::doneFiltersForWorkspace":                 "keep: the list filter for an item list's own open items (a doc's status filters its own list)",
	"internal/store/items.go::nonTerminalFilter::workspaceDoneExpr":                       "keep: as above",
	"internal/store/items.go::workspaceDoneExpr::buildChildrenDoneExpr":                   "keep: the done expression itself for a workspace with no collections; each caller is classified (TASK-5319)",
	"internal/store/items.go::listItemsQ::nonTerminalFilter":                              "keep: `pad item list` / MCP list's default open filter, a list's own items (ListItems delegates here; ListItemsQ refuses NonTerminal, BUG-3659)",
	"internal/store/items.go::listItemsFTS::nonTerminalFilter":                            "keep: the same filter on the search-backed list",
	"internal/store/search.go::prepareNonTerminal::buildChildrenDoneExpr":                 "keep: search's non_terminal filter, the item list's open rule over the search scope (TASK-5111); reference items stay, as in list",
	"internal/store/reminders.go::dueReminderCandidates::nonTerminalFilter":               "keep: a closed item's managed reminder is skipped so it takes no batch slot; a schedule on a reference item is deliberate (TASK-4585)",
	"internal/store/reminders.go::ItemOpen::nonTerminalFilter":                            "keep: checks whether one reminder's item is open; a reminder on a reference item is deliberate and pauses when closed",
	"internal/store/reminders.go::fireOneReminder::nonTerminalFilter":                     "keep: the fire UPDATE rechecks the terminal rule the scan used, so a closed item's managed reminder never fires; a schedule on a reference item is deliberate (TASK-4585)",
	"internal/store/schedule_deadline_eval.go::openDeadlineCandidates::nonTerminalFilter": "keep: skips terminal items so a done item shows no overdue work; a deadline on a reference item is deliberate, like its schedule (TASK-4351)",
	"internal/store/schedule_deadline_eval.go::evaluateDeadline::nonTerminalFilter":       "keep: rechecks under the pin the terminal rule the scan page used, so a done item is neither missed nor lapsed; a deadline on a reference item is deliberate, like its schedule (TASK-4413)",
	"internal/store/schedule_agenda.go::agendaSchedulesQuery::workspaceDoneExpr":          "keep: lists the time triggers someone attached to an item, not open work; a schedule on a reference item is deliberate (TASK-4104). Its terminal half reuses the expression for which finished items have history rows to show (TASK-4239)",
	"internal/store/schedule_agenda.go::ListForecastsForAgenda::nonTerminalFilter":        "keep: the forecasts of the same time triggers, with the same open filter as listAgendaSchedules so a forecast shows for exactly the items whose schedules show (TASK-4497)",
	"internal/store/schedule_agenda.go::agendaSchedulesQuery::doneFiltersForWorkspace":    "keep: the calendar's terminal half of the same schedule read: which finished items have history rows to show, not open work (TASK-4239)",
	"internal/store/schedule_bootstrap.go::BootstrapAgenda::nonTerminalFilter":            "keep: lists the time triggers someone attached to an item, not open work; a schedule on a reference item is deliberate (TASK-4237)",

	"internal/store/commitment_renegotiate.go::renegotiateCommitmentAt::nonTerminalFilter":                  "keep: uses the evaluator terminal rule for miss-first; a deadline on a reference item is deliberate, like its schedule",
	"internal/store/commitment_cascade.go::MoveLinkedDate::nonTerminalFilter":                               "keep: uses the evaluator terminal rule for miss-first before a deadline changes; a deadline on a reference item is deliberate (TASK-4353)",
	"internal/store/commitment_links.go::CreateScheduleLink::nonTerminalFilter":                             "keep: uses the evaluator terminal rule for miss-first when a link write moves a deadline; a deadline on a reference item is deliberate (TASK-4353)",
	"internal/store/commitment_links.go::UpdateScheduleLink::nonTerminalFilter":                             "keep: uses the evaluator terminal rule for miss-first when a link write moves a deadline; a deadline on a reference item is deliberate (TASK-4353)",
	"internal/store/commitment_notices.go::EnqueueLinkedDeadlineApprovalNotice::buildChildrenDoneExpr":      "keep: the terminal filter the commitment pin needs to recompute a refused move; it counts nothing, and a deadline on a reference item is deliberate (TASK-4423)",
	"internal/store/commitment_notices.go::EnqueueLinkedWriteDeadlineApprovalNotice::buildChildrenDoneExpr": "keep: the terminal filter the commitment pin needs to recompute a refused link write; it counts nothing, and a deadline on a reference item is deliberate (TASK-4423)",
	"internal/store/schedule_resolve.go::resolveOccurrenceAt::nonTerminalFilter":                            "keep: uses the evaluator terminal rule for skip-records-the-miss-first; a deadline on a reference item is deliberate, like its schedule (TASK-4353)",

	"internal/store/schedule_reopen.go::validateReopenDeadlineQ::buildChildrenDoneExpr": "keep: uses the evaluator terminal rule for an explicitly scheduled item, including reference items (TASK-4539)",
	"internal/store/schedule_resolve.go::closeOccurrenceTx::buildChildrenDoneExpr":      "keep: checks the close state of an explicitly scheduled item; a reference item with a writable terminal value still needs consent to end its schedule (TASK-4537)",
	"internal/store/schedules.go::refuseClosedItemTx::buildChildrenDoneExpr":            "keep: checks the close state of the one item a new schedule is created on; it counts nothing, and a closed reference item's schedule would never fire either (BUG-5062)",

	// Progress.
	"internal/store/items.go::GetItemProgress::buildChildrenDoneExpr":                   "exclude: counted only where buildChildrenUncountedExpr is false",
	"internal/store/items.go::GetItemProgress::buildChildrenUncountedExpr":              "exclude: reference children are uncounted",
	"internal/store/items.go::GetAllItemProgress::buildChildrenDoneExpr":                "exclude: counted only where buildChildrenUncountedExpr is false",
	"internal/store/items.go::GetAllItemProgress::buildChildrenUncountedExpr":           "exclude: reference children are uncounted",
	"internal/server/handlers_items.go::collectionChildrenProgress::childProgressState": "exclude: childProgressState",
	"internal/server/handlers_items.go::handleGetItemProgress::childProgressState":      "exclude: childProgressState",
	"internal/server/handlers_dashboard.go::buildDashboard::childProgressState":         "exclude: active-plan progress, childProgressState",
	"internal/mcp/dispatch_http_plan_progress.go::planItemState::IsTerminalItem":        "exclude: reference children are split out by CollectionTracksWorkJSON before counts and waves",
	"internal/mcp/dispatch_http_plan_progress.go::planItemState::IsAbandonedItem":       "exclude: reference children are split out by CollectionTracksWorkJSON before counts and waves",

	// Dashboard open-work sections.
	"internal/server/handlers_item_context.go::handleGetItemContext::isItemDone":            "exclude: item-context conflicts (PLAN-3598) mirror the dashboard: the subject item checks isReferenceCollection first; a blocker keeps a reference BLOCKER, an explicit link; a closed parent of any collection is an anomaly (the close guard skips only reference children)",
	"internal/server/handlers_dashboard.go::buildDashboard::isItemDone":                     "exclude: overdue, blocked, suggested_next and by_role read workItems; active-plan suggested_next and orphaned_task check isReferenceCollection first; the blocker check keeps a reference BLOCKER, an explicit link",
	"internal/server/handlers_dashboard.go::firstActiveBlockers::isItemDone":                "keep: the done check on a BLOCKER, moved out of buildDashboardResponse (TASK-3615); a reference blocker is an explicit link and still blocks",
	"internal/server/handlers_dashboard.go::firstActiveBlockersWithVisibilityQ::isItemDone": "keep: Queryer variant of firstActiveBlockers; a reference blocker is an explicit link and still blocks",
	"internal/server/next_hints.go::computeListNextSteps::isItemDone":                       "exclude: list next-step hints count open work; isReferenceCollection skips reference rows first",
	"internal/server/next_hints.go::computeShowNextSteps::isItemDone":                       "keep: the done check on a BLOCKER of the shown item; a reference blocker is an explicit link and still blocks",
	"internal/server/handlers_catch_up.go::catchUpNeedsYou::isItemDone":                     "exclude: needs_you's blocked items skip isReferenceCollection first, as the dashboard's blocked attention reads workItems (TASK-3615)",

	// Close guard.
	"internal/server/handlers_items_open_children_guard.go::runOpenChildrenGuard::isItemDone": "exclude: a reference child is skipped before the done check",

	// Role breakdown.
	"internal/store/agent_roles.go::GetRoleBreakdown::doneFiltersForWorkspace": "exclude: AND NOT buildReferenceExpr",
	"internal/store/agent_roles.go::GetRoleBreakdown::buildChildrenDoneExpr":   "exclude: AND NOT buildReferenceExpr",
	"internal/store/role_park.go::buildRoleLaneEntry::IsTerminalItem":          "exclude: queue entries require cinfo.tracksWork (models.CollectionTracksWork); canonical lane respace preserves order of all non-terminal items",
	"internal/store/role_park.go::IsItemInRoleQueue::IsTerminalItem":           "exclude: returns false before IsTerminalItem when !cinfo.tracksWork",

	// Completed work (standup, changelog, agents overview).
	"internal/server/handlers_project_intel.go::listTerminalItemsSince::CollectionCompletedWorkValues":     "exclude: a reference collection contributes no values",
	"cmd/pad/cmd_project.go::listCompletedWorkSince::CollectionCompletedWorkValues":                        "exclude: a reference collection contributes no values (CLI twin)",
	"internal/server/handlers_me_agents.go::handleMeAgents::CollectionCompletedWorkValues":                 "exclude: skips !models.CollectionTracksWorkJSON(row.Settings) before completed-work matching",
	"internal/server/handlers_me_agents.go::buildFinishedCollectionFilters::CollectionCompletedWorkValues": "exclude: skips !ci.TracksWork (models.CollectionTracksWork) before building finished-item SQL filters",

	// Decisions.
	"internal/decision/attention.go::attentionEligible::IsTerminalItem": "exclude: ineligible when !CollectionTracksWork",

	// Keep.
	"internal/server/handlers_graph.go::handleGetWorkspaceGraph::isItemDone":            "keep: the graph renders every item, done or not, and only colours by state",
	"internal/server/handlers_reminders.go::collectPendingRemindersBounded::isItemDone": "keep: a reminder is the user's own instruction, on any item",
	"internal/store/item_stars.go::isTerminalWithContext::IsTerminalItem":               "keep: starred items are the user's own picks",
	"internal/server/handlers_me_needs.go::needsForWorkspace::IsTerminalItem":           "keep: an @mention is a real ask of a person in any non-system collection, reference collections included (TASK-3920); only a terminal item is dropped",
	"internal/server/needs_unrouted_ask.go::unroutedAsk::IsTerminalItem":                "keep: the same candidate rule as needsForWorkspace for one written item; only a terminal item is dropped",
	"internal/server/reminder_paused.go::reminderPaused::IsTerminalItem":                "keep: checks whether this update closed an item with an unfired reminder; a reminder on a reference item is deliberate and pauses when closed",
	"internal/server/needs_scorers.go::isOpen::IsTerminalItem":                          "keep: the importance scorer counts what an item BLOCKS over explicit blocks links, as the dashboard keeps a reference blocker; an explicit link names held-up work in any collection, and only a terminal item is left out (TASK-3959)",
}

func TestPLAN3535_LifecycleHelperCallSitesAreClassified(t *testing.T) {
	root := repoRoot(t)
	found := map[string]token.Position{}
	fset := token.NewFileSet()
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			for _, decl := range f.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					name := ""
					switch fun := call.Fun.(type) {
					case *ast.Ident:
						name = fun.Name
					case *ast.SelectorExpr:
						name = fun.Sel.Name
					}
					if lifecycleHelpers[name] {
						key := rel + "::" + fn.Name.Name + "::" + name
						if _, seen := found[key]; !seen {
							found[key] = fset.Position(call.Pos())
						}
					}
					return true
				})
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	var unclassified, stale []string
	for key, pos := range found {
		reason, ok := lifecycleSites[key]
		if !ok {
			unclassified = append(unclassified, key+"  ("+filepath.Base(pos.Filename)+":"+itoa(pos.Line)+")")
			continue
		}
		if !strings.HasPrefix(reason, "exclude: ") && !strings.HasPrefix(reason, "keep: ") {
			t.Errorf("%s: a classification starts with \"exclude: \" or \"keep: \", got %q", key, reason)
		}
	}
	for key := range lifecycleSites {
		if _, ok := found[key]; !ok {
			stale = append(stale, key)
		}
	}
	sort.Strings(unclassified)
	sort.Strings(stale)
	for _, k := range unclassified {
		t.Errorf("unclassified lifecycle call (PLAN-3535): %s\n\tdoes this site count open work or progress? If so, leave reference items out (models.CollectionTracksWork) and classify it \"exclude: <how>\"; otherwise \"keep: <why>\"", k)
	}
	for _, k := range stale {
		t.Errorf("classified site no longer exists: %s (remove it, or reclassify where the call moved)", k)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
