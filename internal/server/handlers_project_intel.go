package server

import (
	"maps"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/usertz"
)

// This file implements the browser/REST surface for the "project
// intelligence" reads (PLAN-1888 / TASK-1894): next, standup, changelog.
//
// The CLI (cmd/pad/cmd_project.go) renders the changelog and the standup's
// completed list from these handlers. KEEP IN SYNC: `pad project next` and the
// other standup sections are still built by the CLI from the dashboard and the
// item list, so those must agree with these handlers on output shape.
//
// internal/mcp/dispatch_http_project.go's dispatchProjectNext /
// dispatchProjectStandup / dispatchProjectChangelog are NOT a third
// reproduction — as of TASK-1916 they're thin proxies that forward to these
// handlers (GET /next, /standup, /changelog) and package the response, so
// reshaping/default changes made here reach the MCP transport automatically
// with no matching change required there.
//
// Asymmetry resolved (TASK-1894, BUG-1917): handleGetProjectStandup
// scopes its own completed/in_progress ListItems calls through
// projectIntelVisibility (see below), and its dashboard-derived sections
// (blockers, suggested_next) come from buildDashboard in actionable-only
// mode (BUG-3705) — both sit on the same bearer-gated visibleCollectionIDs
// (server.go), so a bearer-authed platform admin who is only a restricted
// member of the workspace gets correctly-scoped completed/in_progress AND
// blockers/suggested_next from standup. handleGetProjectNext also uses
// buildDashboard in actionable-only mode so it keeps exact visibility and
// ranking parity with dashboard.suggested_next without scanning completed
// items or assembling unused dashboard sections.

// parseDaysParam reads a "days" query param with a fallback default. The CLI
// and the MCP HTTP transport forward `days` as-is and rely on this gate
// rather than replicating it (TASK-1916). Absent, non-numeric, zero, or negative
// all silently fall back to the default rather than erroring — this also
// matches this codebase's existing REST convention for lenient numeric
// query params (handleGetWorkspaceGraph's
// `depth`, GetReport's `window`), so days is not a divergence from either
// sibling or the surrounding REST style.
func parseDaysParam(r *http.Request, def int) int {
	raw := strings.TrimSpace(r.URL.Query().Get("days"))
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return def
	}
	return n
}

// itemMatchesParentFilter is the changelog's parent filter: a
// case-insensitive comparison against the item's parent link id, parent ref,
// or parent title. Lets an agent/user pass a UUID, an issue ref like "PLAN-3", or the human-readable title.
func itemMatchesParentFilter(item models.Item, parent string) bool {
	for _, v := range []string{item.ParentLinkID, item.ParentRef, item.ParentTitle} {
		if v != "" && strings.EqualFold(v, parent) {
			return true
		}
	}
	return false
}

// projectIntelVisibility computes the (collectionIDs, itemIDs)
// visibility-scoping pair for the item-list calls the standup/changelog
// handlers make directly (outside of buildDashboard), using
// visibleCollectionIDs (server.go), which is bearer-gated (BUG-1917).
//
// This does NOT delegate to reportVisibleCollections, although both read the
// same visibility: reportVisibleCollections returns (scopeToVisible bool,
// ids []string) and deliberately drops item-level grant granularity, because
// aggregate report counts have no item-level filtering (a collection is
// either fully in-scope or fully excluded — see its doc comment). standup and
// changelog list actual items, so they need the same item-level grant
// filtering handleListItems applies (ItemListParams.ItemIDs) — hence the
// (collIDs, itemIDs) shape and the guestResourceFilter call below, matching
// handleListItems' pattern exactly except for the visibility call itself.
//
// collIDs == nil covers BOTH "unrestricted" (no user, or an open support view) and
// "all-access member" (store.VisibleCollectionIDs returns nil) — both mean
// "no collection filtering", identically to visibleCollectionIDs' contract,
// so no separate branch is needed for the all-access-member case.
//
// navVisibleIDs is the UNNARROWED result of visibleCollectionIDs — returned
// separately from collIDs because they serve different purposes and must
// NOT be conflated (TASK-1916): collIDs (narrowed to
// guestResourceFilter's fullCollIDs when the caller holds any item-level
// grants) is correct for the LIST query, exactly matching
// handleListItems' params.CollectionIDs narrowing. But
// enrichItemsWithParent's visibility check must use the nav-lenient
// visibleCollectionIDs set (which still includes item-grant-only
// collections, "so the collection appears in navigation" — see
// requireCollectionFullyVisible's doc comment), exactly matching
// handleListItems' enrichItemsWithParent(..., visibleIDs) call. Passing the
// narrowed collIDs to enrichItemsWithParent instead (the pre-fix bug) drops
// ParentLinkID/ParentRef/ParentTitle for any item whose parent lives in an
// item-grant-only collection, silently breaking changelog's ?parent= filter
// for that combination.
func (s *Server) projectIntelVisibility(r *http.Request, workspaceID string) (collIDs, itemIDs, navVisibleIDs []string, err error) {
	visibleIDs, err := s.visibleCollectionIDs(r, workspaceID)
	if err != nil {
		return nil, nil, nil, err
	}
	fullCollIDs, grantedItemIDs, err := s.guestResourceFilter(r, workspaceID)
	if err != nil {
		return nil, nil, nil, err
	}
	collIDs = visibleIDs
	if len(grantedItemIDs) > 0 {
		collIDs = fullCollIDs
		itemIDs = grantedItemIDs
	}
	return collIDs, itemIDs, visibleIDs, nil
}

// listTerminalItemsSince fetches items whose latest move into a *positive*
// terminal is after cutoff, by status history (store.CompletedInstants) and
// not by last edit. An item with no recorded move into its collection's
// current values is judged by its last edit. Terminal values are resolved per
// collection via models.CollectionCompletedWorkValues (schema terminal_options, minus the
// field's abandoned_options, or minus models.NegativeTerminals when it
// declares none — BUG-2347) rather than iterating the global
// DefaultTerminalStatuses union — so a collection that only declares
// "shipped" is not scanned for "done", and a disabled convention is not
// counted as completed work (BUG-1049).
//
// Pages by updated_at, newest first, per (done-field, value) group until the
// cutoff or the list ends (BUG-3793 / BUG-3708), scoped to the collections
// that share that pair. A completion is itself an update, so updated_at is
// never earlier than it and the pages hold every candidate. limit is a page
// size, not a cap; a non-positive limit keeps a single unbounded ListItems
// call. A store error skips the rest of that group, keeping rows already gathered:
// a transient failure on one status must not blank out the whole report.
// The MCP transport inherits this by proxying here (TASK-1916) rather
// than replicating the loop.
//
// It also returns each collection's resolved done field, keyed by collection
// id, so a caller renders the value that closed the item rather than the
// literal "status", which is blank for a collection whose done field is
// something else (BUG-2640). See completedWorkValue.
func (s *Server) listTerminalItemsSince(
	workspaceID string, collIDs, itemIDs []string, cutoff time.Time, limit int,
) ([]models.Item, map[string]string) {
	colls, err := s.store.ListLiveCollections(workspaceID)
	if err != nil {
		return nil, nil
	}

	// Resolve terminals for EVERY collection, including ones the caller
	// only has an item-level grant on. ListItems treats CollectionIDs OR
	// ItemIDs as the visibility filter; if we skipped those collections
	// here we would never query their done-field values and a granted
	// child in an item-grant-only collection would vanish from changelog
	// (see TestProjectChangelogEndpoint_GuestParentFilter_ItemGrantOnlyCollection).
	allowed := map[string]bool{}
	restrict := collIDs != nil
	if restrict {
		for _, id := range collIDs {
			allowed[id] = true
		}
	}

	type queryKey struct {
		field string
		value string
	}
	groups := map[queryKey][]string{}
	var order []queryKey
	doneField := make(map[string]string, len(colls))
	for _, c := range colls {
		field, values := models.CollectionCompletedWorkValues(c.Schema, c.Settings)
		doneField[c.ID] = field
		// A published doc is not shipped work (PLAN-3535): a reference
		// collection contributes nothing to completed work.
		if !models.CollectionTracksWorkJSON(c.Settings) {
			continue
		}
		for _, value := range values {
			k := queryKey{field: field, value: value}
			if _, exists := groups[k]; !exists {
				order = append(order, k)
			}
			groups[k] = append(groups[k], c.ID)
		}
	}

	// BUG-2639: a granted item counts only under the (field, value) groups its
	// OWN collection declares. ListItems ORs ItemIDs past the CollectionIDs
	// restriction, which is right for visibility, but here CollectionIDs also
	// carries meaning ("the collections for which this value is completed
	// work"), and an unscoped grant list bypassed it: an item was counted
	// under another collection's terminal value, and could appear once per
	// matching group. So resolve each granted item's collection once, and
	// hand each group only the granted items that live in one of its
	// collections. The group's FULL list is used, not `allowed`, because an
	// item-grant-only collection must still contribute its granted items.
	grantedByColl := map[string][]string{}
	if len(itemIDs) > 0 {
		granted, gerr := s.store.ListItems(workspaceID, models.ItemListParams{ItemIDs: itemIDs, NoContent: true})
		if gerr != nil {
			return nil, nil
		}
		for _, it := range granted {
			grantedByColl[it.CollectionID] = append(grantedByColl[it.CollectionID], it.ID)
		}
	}

	var out []models.Item
	seen := map[string]bool{}
	for _, k := range order {
		var queryCollIDs, queryItemIDs []string
		if restrict {
			for _, id := range groups[k] {
				if allowed[id] {
					queryCollIDs = append(queryCollIDs, id)
				}
				queryItemIDs = append(queryItemIDs, grantedByColl[id]...)
			}
			if len(queryCollIDs) == 0 && len(queryItemIDs) == 0 {
				continue
			}
		} else {
			queryCollIDs = groups[k]
		}
		params := models.ItemListParams{
			CollectionIDs: queryCollIDs,
			ItemIDs:       queryItemIDs,
			Fields:        map[string]string{k.field: k.value},
			Sort:          "updated_at:desc",
			Limit:         limit,
		}
		for {
			items, err := s.store.ListItems(workspaceID, params)
			if err != nil {
				break
			}
			reachedCutoff := false
			var candidates []models.Item
			idsByColl := map[string][]string{}
			for _, item := range items {
				if !item.UpdatedAt.After(cutoff) {
					reachedCutoff = true
					continue
				}
				candidates = append(candidates, item)
				idsByColl[item.CollectionID] = append(idsByColl[item.CollectionID], item.ID)
			}
			completedAt, err := s.completedInstantsByCollection(workspaceID, idsByColl)
			if err != nil {
				break
			}
			for _, item := range candidates {
				// No entry: a move to another collection or a renamed option
				// keeps the item done but leaves its history under the old
				// one. Its last edit, already after the cutoff, stands in, so
				// finished work is never lost from the report.
				if text, ok := completedAt[item.ID]; ok {
					at, err := time.Parse(time.RFC3339, text)
					if err != nil || !at.After(cutoff) {
						continue
					}
				}
				// Defensive. An item's collection holds one value for its done
				// field, so it matches at most one of its own groups now that the
				// store matches Fields exactly (BUG-3167); before that, a value
				// containing a comma was split into an OR and could match two
				// (BUG-2639). The report must never list an item twice.
				if !seen[item.ID] {
					seen[item.ID] = true
					out = append(out, item)
				}
			}
			if limit <= 0 || reachedCutoff || len(items) < limit {
				break
			}
			params.Offset += len(items)
		}
	}
	return out, doneField
}

// completedInstantsByCollection looks up store.CompletedInstants for each
// collection's items and returns one map keyed by item id.
func (s *Server) completedInstantsByCollection(workspaceID string, idsByColl map[string][]string) (map[string]string, error) {
	out := map[string]string{}
	for collID, ids := range idsByColl {
		instants, err := s.store.CompletedInstants(workspaceID, collID, ids)
		if err != nil {
			return nil, err
		}
		maps.Copy(out, instants)
	}
	return out, nil
}

// completedWorkValue is the value that closed a completed-work item: its own
// collection's done field (BUG-2640), falling back to "status" for a
// collection the map does not know.
func completedWorkValue(item models.Item, doneField map[string]string) string {
	field := doneField[item.CollectionID]
	if field == "" {
		field = "status"
	}
	return extractFieldValue(item.Fields, field)
}

// --- GET /workspaces/{slug}/next ---

// handleGetProjectNext returns the dashboard's suggested_next array — the
// same data `pad project next --format json` prints (cmd/pad/main.go's
// nextCmd, post BUG-987 bug 6: ONLY the suggested_next array, not the whole
// dashboard). The MCP HTTP transport's dispatchProjectNext
// (internal/mcp/dispatch_http_project.go) proxies straight to this endpoint
// (TASK-1916), so it returns the exact same shape. Returned as a bare JSON
// array (matching the CLI's
// `cli.PrintJSON(dash.SuggestedNext)` and the handleListItems bare-array
// convention), never null (buildDashboard initializes SuggestedNext
// to []DashboardSuggestion{}). Uses actionable-only mode (BUG-3705) so it
// skips unused dashboard sections and excludes terminal items in SQL.
func (s *Server) handleGetProjectNext(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}
	resp, err := s.buildDashboard(workspaceID, r, dashboardBuildOpts{actionableOnly: true})
	if err != nil {
		writeInternalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp.SuggestedNext)
}

// --- GET /workspaces/{slug}/standup ---

// StandupItem is one row in a StandupResponse list. cli.StandupItem is its
// client-side mirror. The MCP HTTP
// transport's dispatchProjectStandup proxies to this endpoint (TASK-1916)
// rather than defining its own type, so this is the sole server-side shape.
type StandupItem struct {
	Ref      string `json:"ref"`
	Title    string `json:"title"`
	Status   string `json:"status,omitempty"`
	Priority string `json:"priority,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// StandupResponse is the standup report. The MCP HTTP transport proxies to this endpoint (TASK-1916) and
// passes the encoded response through verbatim.
type StandupResponse struct {
	// Timezone and TimezoneNote: see DashboardResponse (TASK-4101).
	Timezone      string        `json:"timezone,omitempty"`
	TimezoneNote  string        `json:"timezone_note,omitempty"`
	Date          string        `json:"date"`
	Days          int           `json:"days"`
	Completed     []StandupItem `json:"completed"`
	InProgress    []StandupItem `json:"in_progress"`
	Blockers      []StandupItem `json:"blockers"`
	SuggestedNext []StandupItem `json:"suggested_next"`
}

// handleGetProjectStandup serves GET /workspaces/{slug}/standup?days=N.
//
//	days (optional, default 1) — lookback window for "completed" items.
//	See parseDaysParam for the lenient-default semantics.
//
// It joins an actionable-only dashboard build (BUG-3705) for blockers /
// suggested-next, listTerminalItemsSince (page size 20, best-effort) for
// "completed", and an unbounded in-progress ListItems call.
// `pad project standup` reads its completed list from here.
// The MCP HTTP transport's dispatchProjectStandup proxies straight here (TASK-1916).
func (s *Server) handleGetProjectStandup(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}
	days := parseDaysParam(r, 1)
	cutoff := time.Now().AddDate(0, 0, -days)

	dash, err := s.buildDashboard(workspaceID, r, dashboardBuildOpts{actionableOnly: true})
	if err != nil {
		writeInternalError(w, err)
		return
	}

	collIDs, itemIDs, _, err := s.projectIntelVisibility(r, workspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}

	completed, doneField := s.listTerminalItemsSince(workspaceID, collIDs, itemIDs, cutoff, 20)

	// In-progress items: unbounded, best-effort (a store error yields an
	// empty list rather than failing the whole standup — matches the CLI's
	// `inProgressItems = nil` fallback).
	inProgress, err := s.store.ListItems(workspaceID, models.ItemListParams{
		CollectionIDs: collIDs,
		ItemIDs:       itemIDs,
		Fields:        map[string]string{"status": "in-progress"},
		Sort:          "updated_at:desc",
	})
	if err != nil {
		inProgress = nil
	}
	// In progress means open WORK: a reference item (PLAN-3535) stays out.
	if len(inProgress) > 0 {
		if colls, cerr := s.store.ListCollectionsMinimal(workspaceID); cerr == nil {
			ctxMap := buildDoneContextMap(colls)
			kept := inProgress[:0:0]
			for _, it := range inProgress {
				if !isReferenceCollection(it.CollectionID, ctxMap) {
					kept = append(kept, it)
				}
			}
			inProgress = kept
		}
	}

	zone := viewerZone(r)
	resp := StandupResponse{
		Timezone:      zone.Name,
		TimezoneNote:  usertz.Note(zone),
		Date:          time.Now().In(zone.Loc).Format("2006-01-02"),
		Days:          days,
		Completed:     make([]StandupItem, 0, len(completed)),
		InProgress:    make([]StandupItem, 0, len(inProgress)),
		Blockers:      make([]StandupItem, 0, len(dash.Attention)),
		SuggestedNext: make([]StandupItem, 0, len(dash.SuggestedNext)),
	}
	for _, item := range completed {
		resp.Completed = append(resp.Completed, StandupItem{
			Ref:    item.Ref,
			Title:  item.Title,
			Status: completedWorkValue(item, doneField),
		})
	}
	for _, item := range inProgress {
		resp.InProgress = append(resp.InProgress, StandupItem{
			Ref:      item.Ref,
			Title:    item.Title,
			Priority: extractFieldValue(item.Fields, "priority"),
		})
	}
	for _, a := range dash.Attention {
		resp.Blockers = append(resp.Blockers, StandupItem{
			Ref:    a.ItemRef,
			Title:  a.ItemTitle,
			Reason: a.Reason,
		})
	}
	for _, sug := range dash.SuggestedNext {
		resp.SuggestedNext = append(resp.SuggestedNext, StandupItem{
			Ref:    sug.ItemRef,
			Title:  sug.ItemTitle,
			Reason: sug.Reason,
		})
	}

	writeJSON(w, http.StatusOK, resp)
}

// --- GET /workspaces/{slug}/changelog ---

// ChangelogItem is one row in a ChangelogGroup. The MCP HTTP
// transport's dispatchProjectChangelog proxies to this endpoint (TASK-1916)
// rather than defining its own type.
type ChangelogItem struct {
	Ref    string `json:"ref"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

// ChangelogGroup is one collection's bucket of completed items within the
// changelog window.
type ChangelogGroup struct {
	Collection string          `json:"collection"`
	Icon       string          `json:"icon,omitempty"`
	Count      int             `json:"count"`
	Items      []ChangelogItem `json:"items"`
}

// ChangelogResponse is the changelog report, which `pad project changelog`
// renders through its client-side mirror, cli.ChangelogResponse. The MCP HTTP
// transport proxies to this endpoint (TASK-1916) and passes the
// encoded response through verbatim.
type ChangelogResponse struct {
	Period string           `json:"period"`
	Since  string           `json:"since"`
	Total  int              `json:"total"`
	Groups []ChangelogGroup `json:"groups"`
}

// handleGetProjectChangelog serves:
//
//	GET /workspaces/{slug}/changelog?days=N&since=YYYY-MM-DD&parent=REF
//
//	days   (optional, default 7) — lookback window. See parseDaysParam.
//	since  (optional, YYYY-MM-DD) — takes precedence over days when both are
//	       given (silent since-wins). Malformed since → 400
//	       bad_request (the CLI checks it first; the MCP transport gets
//	       this for free by proxying — see TASK-1916's note on
//	       dispatchProjectChangelog about the resulting generic-hint
//	       divergence from the pre-consolidation bespoke wording).
//	parent (optional, ref/slug/UUID/title) — scope to items whose parent
//	       matches, via itemMatchesParentFilter.
//
// It runs listTerminalItemsSince (page size 100, best-effort), filters by
// parent, and groups by collection preserving first-seen order.
// `pad project changelog` renders this answer. The MCP HTTP transport's dispatchProjectChangelog
// proxies straight here (TASK-1916).
func (s *Server) handleGetProjectChangelog(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	days := parseDaysParam(r, 7)
	since := strings.TrimSpace(r.URL.Query().Get("since"))
	parent := strings.TrimSpace(r.URL.Query().Get("parent"))

	var cutoff time.Time
	if since != "" {
		parsed, err := time.Parse("2006-01-02", since)
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_request",
				"invalid 'since' date (expected YYYY-MM-DD): "+err.Error())
			return
		}
		cutoff = parsed
	} else {
		cutoff = time.Now().AddDate(0, 0, -days)
	}

	collIDs, itemIDs, navVisibleIDs, err := s.projectIntelVisibility(r, workspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}

	items, doneField := s.listTerminalItemsSince(workspaceID, collIDs, itemIDs, cutoff, 100)
	if parent != "" {
		// The parent filter needs the items' own parent-link metadata
		// (parent_link_id / parent_ref / parent_title) populated —
		// batch-enrich before filtering, same helper handleListItems uses.
		//
		// Pass navVisibleIDs (nav-lenient), NOT collIDs (narrowed to
		// full-access collections when the caller holds item-level
		// grants) — mirrors handleListItems, which lists with the
		// narrowed set but enriches with the original visibleIDs
		// (TASK-1916: using collIDs here dropped parent
		// fields for items whose parent lives in an item-grant-only
		// collection, silently breaking ?parent= for that guest).
		s.enrichItemsWithParent(r, workspaceID, items, navVisibleIDs)
		filtered := items[:0]
		for _, item := range items {
			if itemMatchesParentFilter(item, parent) {
				filtered = append(filtered, item)
			}
		}
		items = filtered
	}

	// Group by collection slug, preserving first-seen ordering.
	groupOrder := make([]string, 0)
	groups := make(map[string]*ChangelogGroup)
	for _, item := range items {
		key := item.CollectionSlug
		if key == "" {
			key = "other"
		}
		g, exists := groups[key]
		if !exists {
			name := item.CollectionName
			if name == "" {
				name = key
			}
			g = &ChangelogGroup{Collection: name, Icon: item.CollectionIcon, Items: []ChangelogItem{}}
			groups[key] = g
			groupOrder = append(groupOrder, key)
		}
		g.Items = append(g.Items, ChangelogItem{
			Ref:    item.Ref,
			Title:  item.Title,
			Status: completedWorkValue(item, doneField),
		})
		g.Count = len(g.Items)
	}

	periodLabel := "last " + strconv.Itoa(days) + " days"
	if since != "" {
		periodLabel = "since " + since
	}
	if parent != "" {
		periodLabel += " (parent: " + parent + ")"
	}

	// since is a calendar day: an explicit one as given (it parsed as UTC
	// midnight, so a zone would shift it), else the cutoff's day in the
	// viewer's zone, not the process's.
	sinceDay := since
	if sinceDay == "" {
		sinceDay = cutoff.In(viewerZone(r).Loc).Format("2006-01-02")
	}

	resp := ChangelogResponse{
		Period: periodLabel,
		Since:  sinceDay,
		Total:  len(items),
		Groups: make([]ChangelogGroup, 0, len(groupOrder)),
	}
	for _, key := range groupOrder {
		resp.Groups = append(resp.Groups, *groups[key])
	}

	writeJSON(w, http.StatusOK, resp)
}
