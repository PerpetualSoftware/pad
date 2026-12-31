package server

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
	"github.com/PerpetualSoftware/pad/internal/usertz"
)

// Dashboard response types

type DashboardResponse struct {
	// Timezone is the zone this response's days were computed in; the note
	// explains an unset one (TASK-4101).
	Timezone       string                `json:"timezone,omitempty"`
	TimezoneNote   string                `json:"timezone_note,omitempty"`
	Summary        DashboardSummary      `json:"summary"`
	ActiveItems    []DashboardActiveItem `json:"active_items"`
	ActivePlans    []DashboardPlan       `json:"active_plans"`
	StarredItems   []DashboardActiveItem `json:"starred_items,omitempty"`
	ByRole         []store.RoleBreakdown `json:"by_role,omitempty"`
	Attention      []DashboardAttention  `json:"attention"`
	RecentActivity []DashboardActivity   `json:"recent_activity"`
	SuggestedNext  []DashboardSuggestion `json:"suggested_next"`
	// PendingReminders are fired-but-unacknowledged reminders (IDEA-2641).
	//
	// THIS IS THE MANDATORY SURFACE, not a convenience: the outbox drain acks
	// an event immediately when no webhook dispatcher is configured, which is
	// the common self-hosted shape, so a reminder delivered only by webhook
	// would be a no-op on most installs. On those instances this list is the
	// entire delivery mechanism.
	PendingReminders []DashboardReminder `json:"pending_reminders,omitempty"`
	// PendingRemindersTruncated says the window above was not the whole set.
	// A BOOLEAN rather than a count, deliberately: a count would have to be
	// post-visibility-filter to be true for the caller reading it, and the
	// store cannot compute that — the filter runs per item, up here. "There
	// are more than you can see" is the strongest honest claim.
	PendingRemindersTruncated bool `json:"pending_reminders_truncated,omitempty"`
	// HasAgentActivity is true when any non-deleted item in the workspace
	// was created via an agent surface — direct CLI or Remote MCP (both
	// paths persist source='cli'; future MCP-distinct attribution would
	// land as source='mcp', which the underlying query also matches).
	// Drives the "connect an agent" banner auto-hide — once true, the
	// workspace's agent loop is wired up and the banner stops nagging
	// the user on this workspace.
	HasAgentActivity bool `json:"has_agent_activity"`
	// NeedsOnboarding is true when the workspace has zero items with
	// source != 'template' — i.e. nothing beyond what the template
	// seeded. Mirrors the canonical AgentBootstrap.NeedsOnboarding
	// flag (PLAN-1496 / TASK-1504) so the web UI can render its
	// onboarding nudge without making a second bootstrap call. Flips
	// false the moment any user/agent-sourced item exists; the
	// dashboard's onboarding banner uses this as its sole gating
	// signal post IDEA-1516 / TASK-1530.
	NeedsOnboarding bool `json:"needs_onboarding"`
	// OnboardingSeed identifies the seeded onboarding entry point for
	// the workspace (e.g. IDEA-1 for `startup`, BACK-1 for `scrum`,
	// FEAT-1 for `product`) when present and untouched. The web UI's
	// dashboard banner reads this to surface the right "use pad to get
	// <REF>" trigger phrase per template, then hides itself once the
	// user (or agent) updates the seed out of its initial status.
	// Nil for workspaces that didn't seed an onboarding primary
	// (empty template, hiring/interviewing example items, etc.).
	OnboardingSeed *DashboardOnboardingSeed `json:"onboarding_seed,omitempty"`
	// Degraded is true when one or more best-effort sub-queries failed
	// while assembling the dashboard (BUG-2014). The remaining sections
	// are still returned, but the client should surface a "some data
	// couldn't load" state rather than presenting the partial result as
	// authoritative — a failed sub-query previously rendered
	// indistinguishably from a genuinely-empty section. DegradedSections
	// names which sections were affected. Every failure is also logged
	// server-side (slog.Error) with the workspace + section for triage.
	Degraded bool `json:"degraded"`
	// DegradedSections lists the section names whose sub-query failed
	// (e.g. "active_plans", "recent_activity", "by_role"). Empty/omitted
	// when Degraded is false.
	DegradedSections []string `json:"degraded_sections,omitempty"`
}

// DashboardOnboardingSeed is the dashboard-side projection of a
// seeded onboarding entry. The web banner uses Ref + Slug (link) and
// gates rendering on Active.
type DashboardOnboardingSeed struct {
	Ref            string `json:"ref"`
	Title          string `json:"title"`
	Slug           string `json:"slug"`
	CollectionSlug string `json:"collection_slug"`
	Status         string `json:"status"`
	// Active is true while the seed is still in its initial (untouched)
	// status — the moment the agent or user flips it to anything else,
	// the banner should disappear. Computed server-side so the frontend
	// doesn't need a per-collection "what's the initial status" map.
	Active bool `json:"active"`
}

// onboardingPrimaryCollectionSlugs is the set of collection slugs that
// can host a seeded onboarding primary. Only items from these
// collections are eligible to be surfaced as the dashboard's onboarding
// seed. Mirrors the templates that ship `OnboardingPrimaryRef` —
// hiring/interviewing example items live in different collections and
// are intentionally excluded.
//
// When a new template adds an IDEA-1-style onboarding flow, append its
// primary-entry collection slug here. The collection package's
// `OnboardingPrimaryRef` field on `WorkspaceTemplate` is the canonical
// source — cross-reference when adding.
var onboardingPrimaryCollectionSlugs = map[string]bool{
	"ideas":    true, // startup → IDEA-1
	"backlog":  true, // scrum → BACK-1
	"features": true, // product → FEAT-1
}

// onboardingInitialStatus returns the schema-default initial status for
// each primary-entry collection. The dashboard treats a seed as
// "active" (banner-eligible) only while its status equals this value.
// Mirrors the schemas defined in `internal/collections/`:
//   - Ideas:    Default "new"     (collection.go Defaults)
//   - Backlog:  Default "new"     (templates.go scrum)
//   - Features: Default "proposed" (templates.go product)
var onboardingInitialStatus = map[string]string{
	"ideas":    "new",
	"backlog":  "new",
	"features": "proposed",
}

type DashboardActiveItem struct {
	Slug           string `json:"slug"`
	Title          string `json:"title"`
	CollectionSlug string `json:"collection_slug"`
	CollectionIcon string `json:"collection_icon"`
	Priority       string `json:"priority,omitempty"`
	Status         string `json:"status"`
	UpdatedAt      string `json:"updated_at"`
	ItemRef        string `json:"item_ref,omitempty"`
}

type DashboardActivity struct {
	Action         string `json:"action"`
	Actor          string `json:"actor"`
	ActorName      string `json:"actor_name,omitempty"`
	Source         string `json:"source"`
	CreatedAt      string `json:"created_at"`
	ItemTitle      string `json:"item_title,omitempty"`
	ItemSlug       string `json:"item_slug,omitempty"`
	ItemRef        string `json:"item_ref,omitempty"` // e.g. "BUG-1748"
	CollectionSlug string `json:"collection_slug,omitempty"`
	Metadata       string `json:"metadata,omitempty"`
	// ReorderCount is set on a "reordered" row that stands for a whole
	// reorder batch (TASK-3517): the number of its rows THIS caller can see.
	// The row itself is the first of them.
	ReorderCount int `json:"reorder_count,omitempty"`
}

type DashboardSummary struct {
	TotalItems   int                       `json:"total_items"`
	ByCollection map[string]map[string]int `json:"by_collection"`
}

type DashboardPlan struct {
	Slug      string `json:"slug"`
	Ref       string `json:"ref,omitempty"`
	Title     string `json:"title"`
	Progress  int    `json:"progress"`
	TaskCount int    `json:"task_count"`
	DoneCount int    `json:"done_count"`
}

type DashboardAttention struct {
	Type       string `json:"type"`
	ItemSlug   string `json:"item_slug"`
	ItemRef    string `json:"item_ref,omitempty"`
	ItemTitle  string `json:"item_title"`
	Collection string `json:"collection"`
	Reason     string `json:"reason"`
}

type DashboardSuggestion struct {
	ItemSlug   string `json:"item_slug"`
	ItemRef    string `json:"item_ref,omitempty"`
	ItemTitle  string `json:"item_title"`
	Collection string `json:"collection"`
	Reason     string `json:"reason"`

	// ReminderID is set only on suggestions produced by a fired reminder
	// (IDEA-2641). It is the id an acknowledgement addresses — without it a
	// poller reading this surface can SEE the reminder and has no way to
	// retire it, which was a real gap: the docs told
	// agents to ack what they saw here, and the payload did not carry the
	// handle.
	ReminderID   string  `json:"reminder_id,omitempty"`
	ScheduleID   *string `json:"schedule_id,omitempty"`
	OccurrenceAt *string `json:"occurrence_at,omitempty"`
}

// DashboardReminder is one fired-and-unacknowledged reminder, rendered with
// the item it is about.
type DashboardReminder struct {
	ID           string  `json:"id"`
	ScheduleID   *string `json:"schedule_id,omitempty"`
	OccurrenceAt *string `json:"occurrence_at,omitempty"`
	ItemSlug     string  `json:"item_slug"`
	ItemRef      string  `json:"item_ref"`
	ItemTitle    string  `json:"item_title"`
	Collection   string  `json:"collection"`
	RemindAt     string  `json:"remind_at"`
	FiredAt      string  `json:"fired_at"`
	// MovesSummary is one line on the due occurrence's moves and snoozes; absent
	// when it was never moved.
	MovesSummary string `json:"moves_summary,omitempty"`
}

// Blocked-item resolution (both the attention-blocked section and the
// suggested_next blocked-filter) is driven by the firstActiveBlocker map
// computed once per dashboard build from Store.GetBlocksEdges — a single
// query in place of the old per-item GetItemLinks + per-link GetItem N+1
// (BUG-2002). The map's presence check is the successor to the former
// itemBlockedByActive helper (BUG-990); its visibility + non-done blocker
// filtering is identical.

// isActiveStatus returns true if the status indicates work actively in progress.
// It excludes both initial/queued states and terminal/completed states.
// itemNumber is the item's workspace-sequential number, 0 when unset.
func itemNumber(it models.Item) int {
	if it.ItemNumber == nil {
		return 0
	}
	return *it.ItemNumber
}

func isActiveStatus(status string) bool {
	return models.IsActiveStatus(status)
}

// doneContext pairs a collection's schema with its settings so
// terminal-state checks can honor the configured done field
// (board_group_by), not just the hardcoded `status` column.
type doneContext struct {
	schema   models.CollectionSchema
	settings models.CollectionSettings
}

// activeBlocker holds the display fields for the first visible, still-active
// blocker of a blocked item — the blocker's title and status, used to build
// the "Blocked by X (still Y)" attention reason. Precomputed per blocked
// target from a single GetBlocksEdges query (BUG-2002).
type activeBlocker struct {
	title  string
	status string
}

// firstActiveBlockers resolves, for every blocked target in the workspace,
// the FIRST blocker (newest link first) that the caller can see AND that is
// still non-done. Presence in the map means the target has an active
// blocker. One GetBlocksEdges query (BUG-2002). Shared by the dashboard's
// blocked attention and the catch-up digest's needs_you (TASK-3615), so the
// two can never disagree about what blocks an item.
func (s *Server) firstActiveBlockers(r *http.Request, workspaceID string, visibleIDs, fullCollIDs, grantedItemIDs []string, ctxMap map[string]doneContext) (map[string]activeBlocker, error) {
	blocksEdges, err := s.store.GetBlocksEdges(workspaceID)
	if err != nil {
		return nil, err
	}
	firstActiveBlocker := make(map[string]activeBlocker)
	for _, e := range blocksEdges {
		if _, resolved := firstActiveBlocker[e.TargetID]; resolved {
			continue // already picked this target's first active blocker
		}
		// Skip blockers from hidden collections or ungrantable items — a
		// blocker the caller can't see must not influence the target.
		if !isCollectionVisible(e.SourceCollectionID, visibleIDs) {
			continue
		}
		if !s.isItemVisibleToGuest(r, workspaceID, &models.Item{ID: e.SourceID, CollectionID: e.SourceCollectionID}, fullCollIDs, grantedItemIDs) {
			continue
		}
		if isItemDone(e.SourceFields, e.SourceCollectionID, ctxMap) {
			continue
		}
		firstActiveBlocker[e.TargetID] = activeBlocker{
			title: e.SourceTitle,
			// Used only in the human-readable "Reason" string — the terminal
			// check above owns the actual done-detection.
			status: extractFieldValue(e.SourceFields, "status"),
		}
	}
	return firstActiveBlocker, nil
}

// firstActiveBlockersWithVisibilityQ resolves the first visible non-done
// blocker per target in workspaceID using the supplied Queryer and visibility
// predicate, deriving each source collection's done context from the edge row
// itself (so callers need no separate ListCollections query).
func (s *Server) firstActiveBlockersWithVisibilityQ(q store.Queryer, workspaceID string, visible func(collectionID, itemID string) bool) (map[string]activeBlocker, error) {
	blocksEdges, err := s.store.GetBlocksEdgesQ(q, workspaceID)
	if err != nil {
		return nil, err
	}
	ctxMap := make(map[string]doneContext)
	firstActiveBlocker := make(map[string]activeBlocker)
	for _, e := range blocksEdges {
		if _, resolved := firstActiveBlocker[e.TargetID]; resolved {
			continue
		}
		if !visible(e.SourceCollectionID, e.SourceID) {
			continue
		}
		if _, cached := ctxMap[e.SourceCollectionID]; !cached {
			var ctx doneContext
			_ = models.UnmarshalItemFieldSchema([]byte(e.SourceSchema), &ctx.schema)
			if e.SourceSettings != "" {
				_ = json.Unmarshal([]byte(e.SourceSettings), &ctx.settings)
			}
			ctxMap[e.SourceCollectionID] = ctx
		}
		if isItemDone(e.SourceFields, e.SourceCollectionID, ctxMap) {
			continue
		}
		firstActiveBlocker[e.TargetID] = activeBlocker{
			title:  e.SourceTitle,
			status: extractFieldValue(e.SourceFields, "status"),
		}
	}
	return firstActiveBlocker, nil
}

// buildDoneContextMap builds a map of collection ID → (schema, settings)
// for quick lookups during dashboard / lineage traversals.
func buildDoneContextMap(collections []models.Collection) map[string]doneContext {
	m := make(map[string]doneContext, len(collections))
	for _, c := range collections {
		var ctx doneContext
		// Best-effort parse: a malformed schema or settings just leaves
		// the corresponding sub-struct zero-valued — the dashboard
		// continues to function with reduced done-detection fidelity.
		_ = models.UnmarshalItemFieldSchema([]byte(c.Schema), &ctx.schema)
		if c.Settings != "" {
			_ = json.Unmarshal([]byte(c.Settings), &ctx.settings)
		}
		m[c.ID] = ctx
	}
	return m
}

// isReferenceCollection reports whether the collection holds reference
// material rather than work (PLAN-3535), so its items stay out of progress,
// open-work counts and attention. A collection missing from the map counts as
// work, today's behaviour.
func isReferenceCollection(collectionID string, ctxMap map[string]doneContext) bool {
	ctx, ok := ctxMap[collectionID]
	return ok && !models.CollectionTracksWork(ctx.settings)
}

// isItemDone reports whether an item is in a terminal state for its
// collection's configured done field. Falls back to the default-terminal
// list against `status` when the collection isn't in the map (e.g.
// cross-workspace references).
func isItemDone(fieldsJSON, collectionID string, ctxMap map[string]doneContext) bool {
	if fieldsJSON == "" || fieldsJSON == "{}" {
		return false
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(fieldsJSON), &fields); err != nil {
		return false
	}
	if ctx, ok := ctxMap[collectionID]; ok {
		return models.IsTerminalItem(fields, ctx.schema, ctx.settings)
	}
	status, _ := fields["status"].(string)
	return models.IsTerminalStatusDefault(status)
}

// childProgressState says how one child counts toward its parent's progress:
// whether it is in the total, and whether it is done. An ABANDONED child
// (a terminal value that closes without delivering) is in neither (BUG-3195), so
// progress never reads 100% with nothing delivered. Nor is a child of a
// REFERENCE collection (PLAN-3535), whatever its status. Every
// Go-side progress loop calls this; the SQL side is
// store.buildChildrenUncountedExpr, from the same resolver.
func childProgressState(fieldsJSON, collectionID string, ctxMap map[string]doneContext) (counted, done bool) {
	if isReferenceCollection(collectionID, ctxMap) {
		return false, false
	}
	if fieldsJSON == "" || fieldsJSON == "{}" {
		return true, false
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(fieldsJSON), &fields); err != nil {
		return true, false
	}
	if ctx, ok := ctxMap[collectionID]; ok {
		if models.IsAbandonedItem(fields, ctx.schema, ctx.settings) {
			return false, false
		}
		return true, models.IsTerminalItem(fields, ctx.schema, ctx.settings)
	}
	status, _ := fields["status"].(string)
	if models.IsAbandonedStatusDefault(status) {
		return false, false
	}
	return true, models.IsTerminalStatusDefault(status)
}

func (s *Server) handleGetDashboard(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}
	resp, err := s.buildDashboardResponse(workspaceID, r)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// AgentActivityResponse is the body of GET /workspaces/{ws}/agent-activity.
type AgentActivityResponse struct {
	HasAgentActivity bool `json:"has_agent_activity"`
}

// handleGetAgentActivity answers the dashboard's has_agent_activity alone, so
// the connect-agent banner does not build a whole dashboard on every
// workspace entry (TASK-5428).
func (s *Server) handleGetAgentActivity(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}
	collIDs, itemIDs, _, err := s.projectIntelVisibility(r, workspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	hasAgent, err := s.workspaceHasAgentActivity(workspaceID, collIDs, itemIDs)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, AgentActivityResponse{HasAgentActivity: hasAgent})
}

// workspaceHasAgentActivity reports whether an agent has worked in the
// workspace, as far as the caller can see. The EXISTS check is filtered by the
// caller's visibility so a guest can't infer agent-sourced items in
// collections they don't have access to; see store.WorkspaceHasAgentActivity.
//
// A workspace created through an agent surface (`pad init`, `pad workspace
// init`, MCP pad_workspace.create, all of which persist source cli/mcp)
// already has an agent wired up before that agent creates its first item, so
// it counts too (BUG-1557). That is a workspace-level property, not
// visibility-scoped, and is only read when the EXISTS check came up empty. A
// failure to load it is logged and not fatal: the dashboard and bootstrap also
// use this, and a missing source signal must not break them.
func (s *Server) workspaceHasAgentActivity(workspaceID string, collIDs, itemIDs []string) (bool, error) {
	hasAgent, err := s.store.WorkspaceHasAgentActivity(workspaceID, collIDs, itemIDs)
	if err != nil || hasAgent {
		return hasAgent, err
	}
	ws, err := s.store.GetWorkspaceByID(workspaceID)
	if err != nil {
		slog.Warn("workspace source lookup failed (agent activity fallback)",
			"workspace_id", workspaceID, "error", err)
		return false, nil
	}
	return ws != nil && (ws.Source == "cli" || ws.Source == "mcp"), nil
}

type dashboardBuildOpts struct {
	// actionableOnly skips sections that /next and /standup never read
	// (HasAgentActivity, NeedsOnboarding, Summary, OnboardingSeed,
	// ActiveItems, RecentActivity, ByRole, StarredItems) and adds
	// NonTerminal: true to the main item scan so large archives of completed
	// items are filtered in SQL rather than loaded into memory (BUG-3705).
	actionableOnly bool
}

func dashboardAllItemsParams(collIDs, itemIDs []string, opts dashboardBuildOpts) models.ItemListParams {
	return models.ItemListParams{
		CollectionIDs: collIDs,
		ItemIDs:       itemIDs,
		NoContent:     true,
		NonTerminal:   opts.actionableOnly,
	}
}

func dashboardOrphanTasksParams(collIDs, itemIDs []string) models.ItemListParams {
	return models.ItemListParams{
		CollectionSlug: "tasks",
		CollectionIDs:  collIDs,
		ItemIDs:        itemIDs,
		NoContent:      true,
		NonTerminal:    true,
	}
}

// buildDashboardResponse is the canonical full dashboard-assembly path. The
// HTTP handler (handleGetDashboard) is now a thin wrapper around it, and
// the bootstrap endpoint (TASK-1379) calls it directly so the bootstrap
// blob carries the same dashboard data the dedicated endpoint returns —
// without forcing a second HTTP round-trip.
func (s *Server) buildDashboardResponse(workspaceID string, r *http.Request) (*DashboardResponse, error) {
	return s.buildDashboard(workspaceID, r, dashboardBuildOpts{})
}

func (s *Server) buildDashboard(workspaceID string, r *http.Request, opts dashboardBuildOpts) (*DashboardResponse, error) {
	// Compute collection visibility once for the entire dashboard
	visibleIDs, err := s.visibleCollectionIDs(r, workspaceID)
	if err != nil {
		return nil, err
	}

	// For guests, compute item-level grant filtering
	dashFullCollIDs, dashGrantedItemIDs, dashGrantErr := s.guestResourceFilter(r, workspaceID)
	if dashGrantErr != nil {
		return nil, dashGrantErr
	}
	dashGrantedItemSet := make(map[string]bool, len(dashGrantedItemIDs))
	for _, id := range dashGrantedItemIDs {
		dashGrantedItemSet[id] = true
	}
	dashFullCollSet := make(map[string]bool, len(dashFullCollIDs))
	for _, id := range dashFullCollIDs {
		dashFullCollSet[id] = true
	}

	// For users with item-level grants, use item-level filtering in ListItems queries
	dashCollIDs := visibleIDs
	var dashItemIDs []string
	if len(dashGrantedItemIDs) > 0 {
		dashCollIDs = dashFullCollIDs
		dashItemIDs = dashGrantedItemIDs
	}

	// Build a schema map for terminal status lookups from ALL workspace
	// collections (id + slug + schema + settings), before visibility
	// filtering. The dashboard may surface item-level grants from
	// collections that aren't in the user's full-visibility set (via
	// dashItemIDs); those items still need their own collection's done
	// rules for isItemDone, not the status-based default fallback.
	//
	// ListCollectionsMinimal is used deliberately over ListCollections: the
	// dashboard never reads per-collection item counts, and ListCollections
	// runs a COUNT query PER collection (~one N+1 per workspace). The
	// Minimal projection is a single row-scan (BUG-2002). collections is
	// reused below to build an ID→slug map for the recent-activity
	// visibility filter, avoiding a GetCollection per visible ID.
	collections, err := s.store.ListCollectionsMinimal(workspaceID)
	if err != nil {
		return nil, err
	}
	ctxMap := buildDoneContextMap(collections)

	resp := DashboardResponse{
		Summary: DashboardSummary{
			ByCollection: make(map[string]map[string]int),
		},
		ActiveItems:    []DashboardActiveItem{},
		ActivePlans:    []DashboardPlan{},
		Attention:      []DashboardAttention{},
		RecentActivity: []DashboardActivity{},
		SuggestedNext:  []DashboardSuggestion{},
	}

	// markDegraded records a best-effort sub-query failure (BUG-2014):
	// it logs the failure with enough context to diagnose (workspace +
	// section) and flags the response so the client can distinguish a
	// section that failed to load from one that is genuinely empty. Used
	// only for the non-fatal sections below — the queries whose failure
	// invalidates the whole dashboard still `return nil, err` above.
	markDegraded := func(section string, err error) {
		resp.Degraded = true
		// Some sections query in a loop (e.g. stalled attention over
		// several status spellings); record each section name once.
		for _, s := range resp.DegradedSections {
			if s == section {
				slog.Error("dashboard sub-query failed; section returned degraded",
					"workspace_id", workspaceID, "section", section, "error", err)
				return
			}
		}
		resp.DegradedSections = append(resp.DegradedSections, section)
		slog.Error("dashboard sub-query failed; section returned degraded",
			"workspace_id", workspaceID, "section", section, "error", err)
	}

	if !opts.actionableOnly {
		hasAgent, err := s.workspaceHasAgentActivity(workspaceID, dashCollIDs, dashItemIDs)
		if err != nil {
			return nil, err
		}
		resp.HasAgentActivity = hasAgent

		// needs_onboarding mirrors AgentBootstrap.NeedsOnboarding (TASK-1504):
		// true when the workspace has zero items with source != 'template'.
		// Web UI's onboarding nudge banner (TASK-1530) reads this from the
		// dashboard fetch the page already does, so no second round-trip
		// against the heavier bootstrap endpoint is needed. Predicate is the
		// same EXISTS-backed store helper bootstrap uses.
		hasUserItems, err := s.store.WorkspaceHasUserCreatedItems(workspaceID)
		if err != nil {
			return nil, err
		}
		resp.NeedsOnboarding = !hasUserItems
	}

	// Summary: items grouped by collection slug and status field.
	// NoContent: the dashboard only counts/summarizes/scans structured
	// fields — it never reads item.Content — so we skip loading every
	// item's full markdown body (BUG-2002).
	// In actionableOnly mode, NonTerminal: true filters terminal items in SQL
	// because neither /next nor /standup reads Summary/OnboardingSeed/ActiveItems.
	allItems, err := s.store.ListItems(workspaceID, dashboardAllItemsParams(dashCollIDs, dashItemIDs, opts))
	if err != nil {
		return nil, err
	}

	if !opts.actionableOnly {
		resp.Summary.TotalItems = len(allItems)
		for _, item := range allItems {
			collSlug := item.CollectionSlug
			if _, exists := resp.Summary.ByCollection[collSlug]; !exists {
				resp.Summary.ByCollection[collSlug] = make(map[string]int)
			}

			status := extractFieldValue(item.Fields, "status")
			if status == "" {
				status = "unknown"
			}
			resp.Summary.ByCollection[collSlug][status]++

			// Identify the seeded onboarding primary entry. Match shape:
			// item_number=1 + system-template provenance + lives in a
			// known onboarding-primary collection. The first match wins —
			// item_number is workspace-scoped + monotonic so there's only
			// one item with item_number=1 per workspace anyway.
			if resp.OnboardingSeed == nil &&
				item.ItemNumber != nil && *item.ItemNumber == 1 &&
				item.Source == "template" && item.CreatedBy == "system" &&
				onboardingPrimaryCollectionSlugs[collSlug] {
				itemStatus := extractFieldValue(item.Fields, "status")
				ref := ""
				if item.CollectionPrefix != "" {
					ref = item.CollectionPrefix + "-" + strconv.Itoa(*item.ItemNumber)
				}
				resp.OnboardingSeed = &DashboardOnboardingSeed{
					Ref:            ref,
					Title:          item.Title,
					Slug:           item.Slug,
					CollectionSlug: collSlug,
					Status:         itemStatus,
					Active:         onboardingInitialStatus[collSlug] == itemStatus,
				}
			}
		}
	}

	// workItems is allItems without the items of REFERENCE collections
	// (PLAN-3535): a doc or a convention is not open work. The summary above
	// counts every item (its totals stay); every open-work section below
	// (active items, overdue, blocked, content attention, the suggestion scan,
	// the role recount) reads workItems.
	workItems := make([]models.Item, 0, len(allItems))
	for _, item := range allItems {
		if !isReferenceCollection(item.CollectionID, ctxMap) {
			workItems = append(workItems, item)
		}
	}

	if !opts.actionableOnly {
		// Active items: items currently being worked on (not initial state, not terminal state)
		for _, item := range workItems {
			status := extractFieldValue(item.Fields, "status")
			if !isActiveStatus(status) {
				continue
			}
			// Skip plans (they have their own section)
			if item.CollectionSlug == "plans" {
				continue
			}
			ai := DashboardActiveItem{
				Slug:           item.Slug,
				Title:          item.Title,
				CollectionSlug: item.CollectionSlug,
				CollectionIcon: item.CollectionIcon,
				Status:         status,
				UpdatedAt:      item.UpdatedAt.Format("2006-01-02T15:04:05Z"),
			}
			ai.Priority = extractFieldValue(item.Fields, "priority")
			if item.CollectionPrefix != "" && item.ItemNumber != nil {
				ai.ItemRef = item.CollectionPrefix + "-" + strconv.Itoa(*item.ItemNumber)
			}
			resp.ActiveItems = append(resp.ActiveItems, ai)
		}
		// Sort active items: by priority rank then by most recently updated
		sort.Slice(resp.ActiveItems, func(i, j int) bool {
			pi := models.PriorityRank(resp.ActiveItems[i].Priority)
			pj := models.PriorityRank(resp.ActiveItems[j].Priority)
			if pi != pj {
				return pi < pj
			}
			return resp.ActiveItems[i].UpdatedAt > resp.ActiveItems[j].UpdatedAt
		})
		// Cap at 10
		if len(resp.ActiveItems) > 10 {
			resp.ActiveItems = resp.ActiveItems[:10]
		}
	}

	// Active plans: items in "plans" collection where status=active
	plans, err := s.store.ListItems(workspaceID, models.ItemListParams{
		CollectionSlug: "plans",
		CollectionIDs:  dashCollIDs,
		ItemIDs:        dashItemIDs,
		Fields:         map[string]string{"status": "active"},
		NoContent:      true,
	})
	// Batch-fetch the children of every active plan in ONE query (BUG-2002),
	// collapsing the per-plan GetChildItems N+1 that both the progress loop
	// below and the suggested_next section used to pay. childrenByParent is
	// keyed by plan item ID; planIDBySlug lets suggested_next reuse it
	// without re-resolving each plan slug.
	childrenByParent := map[string][]models.Item{}
	planIDBySlug := make(map[string]string, len(plans))
	if err == nil {
		activePlanIDs := make([]string, 0, len(plans))
		for _, plan := range plans {
			activePlanIDs = append(activePlanIDs, plan.ID)
			planIDBySlug[plan.Slug] = plan.ID
		}
		// A batch-children failure is fatal, not best-effort: silently
		// degrading to an empty map would globally skew active_plans
		// progress, plan_completion attention, orphan detection, and
		// suggested_next. Mirror the sibling batch queries (allItems,
		// GetBlocksEdges) which also return on error (BUG-2002).
		kids, cbErr := s.store.GetChildItemsForParents(activePlanIDs)
		if cbErr != nil {
			return nil, cbErr
		}
		childrenByParent = kids
	} else {
		// The active-plans query failed. It also feeds plan_completion
		// attention and suggested_next, so mark the whole response
		// degraded rather than let those render as silently empty.
		markDegraded("active_plans", err)
	}
	if err == nil {
		for _, plan := range plans {
			dp := DashboardPlan{
				Slug:  plan.Slug,
				Ref:   plan.Ref,
				Title: plan.Title,
			}

			// Compute progress from visible child items only
			total, done := 0, 0
			for _, child := range childrenByParent[plan.ID] {
				if !isCollectionVisible(child.CollectionID, visibleIDs) {
					continue
				}
				if !s.isItemVisibleToGuest(r, workspaceID, &child, dashFullCollIDs, dashGrantedItemIDs) {
					continue
				}
				counted, isDone := childProgressState(child.Fields, child.CollectionID, ctxMap)
				if !counted {
					continue
				}
				total++
				if isDone {
					done++
				}
			}
			if total > 0 {
				dp.TaskCount = total
				dp.DoneCount = done
				dp.Progress = (done * 100) / total
			} else {
				// Fallback: use explicit progress field on the plan
				progress := extractFieldValue(plan.Fields, "progress")
				if progress != "" {
					var pval float64
					if err := json.Unmarshal([]byte(progress), &pval); err == nil {
						dp.Progress = int(pval)
					}
				}
			}

			resp.ActivePlans = append(resp.ActivePlans, dp)
		}
	}

	// --- Attention ---

	now := time.Now()
	staleCutoff := now.Add(-3 * 24 * time.Hour)

	// (a) Stalled: status is in-progress or in_progress, updated_at older than 3 days
	for _, statusVal := range []string{"in-progress", "in_progress"} {
		items, err := s.store.ListItems(workspaceID, models.ItemListParams{
			CollectionIDs: dashCollIDs,
			ItemIDs:       dashItemIDs,
			Fields:        map[string]string{"status": statusVal},
			NoContent:     true,
		})
		if err != nil {
			markDegraded("attention.stalled", err)
			continue
		}
		for _, item := range items {
			if isReferenceCollection(item.CollectionID, ctxMap) {
				continue
			}
			if item.UpdatedAt.Before(staleCutoff) {
				daysSince := int(time.Since(item.UpdatedAt).Hours() / 24)
				resp.Attention = append(resp.Attention, DashboardAttention{
					Type:       "stalled",
					ItemSlug:   item.Slug,
					ItemRef:    item.Ref,
					ItemTitle:  item.Title,
					Collection: item.CollectionSlug,
					Reason:     "In progress for " + strconv.Itoa(daysSince) + " days with no updates",
				})
			}
		}
	}

	// (b) Overdue: items past a deadline whose done field isn't terminal.
	//
	// The rule itself lives in overdue.go now, and this is one of four
	// surfaces that call it — the others being `pad project stale` (which
	// filters this very list) and `ready` / `next` (which rank on it below).
	// Before IDEA-2641 the rule WAS this loop, so the recommendation surface
	// had no deadline awareness at all.
	zone := viewerZone(r)
	resp.Timezone, resp.TimezoneNote = zone.Name, usertz.Note(zone)
	todayStr := overdueToday(now.In(zone.Loc))
	for _, item := range workItems {
		if isItemDone(item.Fields, item.CollectionID, ctxMap) {
			continue
		}
		if field, value, ok := itemOverdue(item.Fields, todayStr); ok {
			resp.Attention = append(resp.Attention, DashboardAttention{
				Type:       "overdue",
				ItemSlug:   item.Slug,
				ItemRef:    item.Ref,
				ItemTitle:  item.Title,
				Collection: item.CollectionSlug,
				Reason:     overdueReason(field, value),
			})
		}
	}

	// (b2) Fired-but-unacknowledged reminders (IDEA-2641).
	//
	// Terminal items pause commitment firing and hide pending alarms without
	// acknowledging them. Reopening restores their existing lifecycle state.
	// Visibility is scoped IN THE QUERY, using the same collection/item id sets
	// every other section here reads through `allItems`.
	// Filtering after a bounded window is what let fifty invisible rows hide a
	// visible one forever, so the only filter left above is terminality, which
	// SQL cannot evaluate — a collection's schema defines it. That one is
	// handled by PAGING: a page that comes back short of the window is refilled
	// from the next page, bounded so a workspace full of completed items cannot
	// turn a dashboard read into a table scan.
	if pending, truncated, err := s.collectPendingReminders(workspaceID, store.PendingReminderScope{
		CollectionIDs: dashCollIDs,
		ItemIDs:       dashItemIDs,
	}, ctxMap); err != nil {
		markDegraded("pending_reminders", err)
	} else {
		resp.PendingRemindersTruncated = truncated
		scheduleIDs := make([]string, 0, len(pending))
		for _, pr := range pending {
			if pr.ScheduleID != nil {
				scheduleIDs = append(scheduleIDs, *pr.ScheduleID)
			}
		}
		moves, err := s.store.MoveSummaries(scheduleIDs, now)
		if err != nil {
			// The reminders themselves are still listed.
			markDegraded("pending_reminders", err)
		}
		for _, pr := range pending {
			firedAt := ""
			if pr.FiredAt != nil {
				firedAt = *pr.FiredAt
			}
			movesSummary := ""
			if pr.ScheduleID != nil {
				movesSummary = moves[*pr.ScheduleID]
			}
			resp.PendingReminders = append(resp.PendingReminders, DashboardReminder{
				ID: pr.ID, ScheduleID: pr.ScheduleID, OccurrenceAt: pr.OccurrenceAt,
				ItemSlug:   pr.ItemSlug,
				ItemRef:    pr.ItemRef,
				ItemTitle:  pr.ItemTitle,
				Collection: pr.CollectionSlug,
				RemindAt:   pr.RemindAt,
				FiredAt:    firedAt,

				MovesSummary: movesSummary,
			})
		}
	}

	// (c) Plan completion: plans where ALL child items are done
	for _, dp := range resp.ActivePlans {
		if dp.TaskCount > 0 && dp.DoneCount == dp.TaskCount {
			resp.Attention = append(resp.Attention, DashboardAttention{
				Type:       "plan_completion",
				ItemSlug:   dp.Slug,
				ItemTitle:  dp.Title,
				Collection: "plans",
				Reason:     "All " + strconv.Itoa(dp.TaskCount) + " tasks are done. Mark as completed?",
			})
		}
	}

	// (d) Orphaned tasks: tasks with no parent link set
	//     Only flag these if the workspace has active plans with children linked to them.
	hasParentWithChildren := false
	for _, dp := range resp.ActivePlans {
		if dp.TaskCount > 0 {
			hasParentWithChildren = true
			break
		}
	}
	if hasParentWithChildren {
		// Batch-fetch all child→parent mappings for efficiency.
		// A GetParentMap failure must SKIP orphan detection entirely:
		// falling back to an empty map would flag every visible non-done
		// task as orphaned (false positives). Degrade the section and
		// bail instead.
		parentMap, err := s.store.GetParentMap(workspaceID)
		if err != nil {
			markDegraded("attention.orphaned_tasks", err)
		} else if allTasks, tErr := s.store.ListItems(workspaceID, dashboardOrphanTasksParams(dashCollIDs, dashItemIDs)); tErr != nil {
			markDegraded("attention.orphaned_tasks", tErr)
		} else {
			for _, task := range allTasks {
				if isReferenceCollection(task.CollectionID, ctxMap) || isItemDone(task.Fields, task.CollectionID, ctxMap) {
					continue
				}
				if _, hasParent := parentMap[task.ID]; !hasParent {
					resp.Attention = append(resp.Attention, DashboardAttention{
						Type:       "orphaned_task",
						ItemSlug:   task.Slug,
						ItemRef:    task.Ref,
						ItemTitle:  task.Title,
						Collection: "tasks",
						Reason:     "Task has no plan assigned",
					})
				}
			}
		}
	}

	// (e) Blocked: non-done items that are blocked by other non-done items.
	//
	// firstActiveBlocker resolves, for every blocked target in the
	// workspace, the FIRST blocker (in the same created_at DESC order
	// GetItemLinks used) that the caller can see AND that is still non-done.
	// It's computed once from a single GetBlocksEdges query — replacing the
	// per-non-done-item GetItemLinks + per-link GetItem N+1 that dominated
	// dashboard latency (BUG-2002). Presence in the map == the target has an
	// active blocker, which also drives the suggested_next blocked-filter
	// below.
	firstActiveBlocker, err := s.firstActiveBlockers(r, workspaceID, visibleIDs, dashFullCollIDs, dashGrantedItemIDs, ctxMap)
	if err != nil {
		return nil, err
	}
	for _, item := range workItems {
		if isItemDone(item.Fields, item.CollectionID, ctxMap) {
			continue
		}
		blk, blocked := firstActiveBlocker[item.ID]
		if !blocked {
			continue
		}
		resp.Attention = append(resp.Attention, DashboardAttention{
			Type:       "blocked",
			ItemSlug:   item.Slug,
			ItemRef:    item.Ref,
			ItemTitle:  item.Title,
			Collection: item.CollectionSlug,
			Reason:     "Blocked by " + blk.title + " (still " + blk.status + ")",
		})
	}

	if !opts.actionableOnly {
		// Recent activity — enriched with item titles and user names. The
		// caller's visibility rides into the query (BUG-3687), so the 30 rows are
		// rows this caller may see and the ten are not starved by a run of hidden
		// ones; the filters below stay, since the guest grant rule
		// (isItemVisibleToGuest) is narrower than the query's. The over-fetch
		// still covers reorder batches that merge into one entry.
		// The loop below drops a row whose item is gone, so the query must not
		// spend the window on them, for scoped and unscoped callers alike.
		activityParams := models.ActivityListParams{Limit: 30, ExcludeUnresolvedItems: true}
		if visibleIDs != nil {
			activityParams.Visibility = &models.ActivityVisibility{
				CollectionIDs:         visibleIDs,
				FullCollectionIDs:     dashFullCollIDs,
				GrantedItemIDs:        dashGrantedItemIDs,
				ExcludeWorkspaceLevel: workspaceRole(r) == "guest",
			}
		}
		activities, err := s.store.ListWorkspaceActivity(workspaceID, activityParams)
		if err != nil {
			markDegraded("recent_activity", err)
		} else if activities != nil {
			// Build visible slug set for filtering. Resolve slugs from the
			// already-loaded collection list (ListCollections above) rather than
			// a GetCollection per visible ID — no extra queries (BUG-2002).
			var visibleSlugSet map[string]bool
			if visibleIDs != nil {
				collSlugByID := make(map[string]string, len(collections))
				for _, c := range collections {
					collSlugByID[c.ID] = c.Slug
				}
				visibleSlugSet = make(map[string]bool)
				for _, id := range visibleIDs {
					if slug, ok := collSlugByID[id]; ok {
						visibleSlugSet[slug] = true
					}
				}
			}

			// Batch-hydrate the items referenced by these activity rows in one
			// include-deleted query instead of a GetItemIncludeDeleted per row
			// (BUG-2002). Collect the distinct document IDs first.
			activityItemIDs := make([]string, 0, len(activities))
			seenActID := make(map[string]struct{}, len(activities))
			for _, a := range activities {
				if a.DocumentID == "" {
					continue
				}
				if _, dup := seenActID[a.DocumentID]; dup {
					continue
				}
				seenActID[a.DocumentID] = struct{}{}
				activityItemIDs = append(activityItemIDs, a.DocumentID)
			}
			activityItems, aiErr := s.store.GetItemsByIDsIncludeDeleted(activityItemIDs)
			if aiErr != nil {
				return nil, aiErr
			}

			for _, a := range activities {
				if len(resp.RecentActivity) >= 10 {
					break
				}
				da := DashboardActivity{
					Action:    a.Action,
					Actor:     a.Actor,
					ActorName: a.ActorName,
					Source:    a.Source,
					CreatedAt: a.CreatedAt.Format("2006-01-02T15:04:05Z"),
					Metadata:  a.Metadata,
				}
				// Look up item title if we have a document/item ID. Use the
				// include-deleted lookup so an archived item's activity renders
				// with its real title/slug — gated by the same visibility checks —
				// instead of a blank "ghost" row that also skipped those gates.
				// If the referenced item is gone entirely, drop the row rather
				// than emit a blank entry.
				if a.DocumentID != "" {
					item := activityItems[a.DocumentID]
					if item == nil {
						continue
					}
					// Skip items in hidden collections
					if visibleSlugSet != nil && !visibleSlugSet[item.CollectionSlug] {
						continue
					}
					// For users with item grants: skip items not directly granted
					if !s.isItemVisibleToGuest(r, workspaceID, item, dashFullCollIDs, dashGrantedItemIDs) {
						continue
					}
					item.ComputeRef()
					da.ItemTitle = item.Title
					da.ItemSlug = item.Slug
					da.ItemRef = item.Ref
					da.CollectionSlug = item.CollectionSlug
				} else if workspaceRole(r) == "guest" {
					// Workspace-level activity (no item) — skip for guests since
					// it may contain audit metadata (member invites, role changes).
					continue
				}
				// A reorder writes one row per moved item (TASK-3517). Each was
				// filtered above like any row; a run of one batch then shows as
				// one entry, so a long drag does not push everything else out of
				// the ten.
				if batch := reorderBatchOf(a.Action, a.Metadata); batch != "" && len(resp.RecentActivity) > 0 {
					prev := &resp.RecentActivity[len(resp.RecentActivity)-1]
					if reorderBatchOf(prev.Action, prev.Metadata) == batch {
						if prev.ReorderCount == 0 {
							prev.ReorderCount = 1
						}
						prev.ReorderCount++
						continue
					}
				}
				resp.RecentActivity = append(resp.RecentActivity, da)
			}
		}
	}

	// --- Suggested Next ---
	// BUG-990: includes both open AND in-progress child items in
	// active plans. In-progress items rank ABOVE open ones — the user
	// is already working them, so "what should I work on next" should
	// almost always surface continuing work first. Items with active
	// blockers are excluded entirely (the agent shouldn't suggest
	// work the user can't actually do).
	//
	// Bucket order (within each, by priority rank):
	//   1. in-progress, unblocked
	//   2. open, unblocked
	type suggestion struct {
		item       models.Item
		plan       string
		status     string
		priority   int
		inProgress bool
		// overdue and overdueReason carry the deadline verdict from the
		// shared helper so the sort and the reason text read the same
		// judgement — recomputing it at render time is how the attention
		// entry and the suggestion would drift.
		overdue       bool
		overdueReason string
		// fallback marks the BUG-3453 tier: an ordinary open item outside any
		// active plan, admitted only to fill slots the tiers above leave empty.
		fallback bool
	}
	var candidates []suggestion

	// workable: the collections whose open items may fill the fallback tier
	// (BUG-3453): not a system collection, and the schema
	// declares a `priority` or `severity` field. Across every built-in
	// template that is Tasks, Features, Backlog and Bugs; Conventions (a
	// system collection with a priority field), Ideas, Docs, Plans and the
	// people templates' collections stay out. No collection is named.
	workable := make(map[string]bool, len(collections))
	for _, c := range collections {
		if c.IsSystem {
			continue
		}
		for _, f := range ctxMap[c.ID].schema.Fields {
			if f.Key == "priority" || f.Key == "severity" {
				workable[c.ID] = true
				break
			}
		}
	}

	// One candidate per ITEM (BUG-3538). An item can be a child of two active
	// plans (a `parent` link to one and an `implements` link to another), and
	// this loop used to add it once per plan, so suggested_next carried the
	// same item twice. The web keys that list by item_slug, and a duplicate key
	// throws during render: the whole dashboard stayed on its loading
	// skeleton. The first plan in ActivePlans order names it.
	planSeen := make(map[string]struct{})
	for _, dp := range resp.ActivePlans {
		// Reuse the children batched once above (BUG-2002) instead of
		// re-resolving the plan slug and re-querying its children per plan.
		planID, ok := planIDBySlug[dp.Slug]
		if !ok {
			continue
		}
		for _, task := range childrenByParent[planID] {
			if _, dup := planSeen[task.ID]; dup {
				continue
			}
			// Skip tasks from hidden collections
			if !isCollectionVisible(task.CollectionID, visibleIDs) {
				continue
			}
			if !s.isItemVisibleToGuest(r, workspaceID, &task, dashFullCollIDs, dashGrantedItemIDs) {
				continue
			}
			if isReferenceCollection(task.CollectionID, ctxMap) {
				continue
			}
			// Done-gate against the collection's real done field (BUG-3707):
			// a collection whose board_group_by is not `status` can mark an
			// item terminal while its literal `status` is still open/in-progress.
			if isItemDone(task.Fields, task.CollectionID, ctxMap) {
				continue
			}
			taskStatus := extractFieldValue(task.Fields, "status")
			isInProgress := isActiveStatus(taskStatus)
			isOpen := taskStatus == "open"
			if !isInProgress && !isOpen {
				continue
			}
			// Filter blocked items: don't suggest work an agent can't
			// actually start. Mirrors the attention-blocked logic above —
			// a `blocks` link with this item as the target where the
			// blocker is still non-done (presence in firstActiveBlocker).
			if _, blocked := firstActiveBlocker[task.ID]; blocked {
				continue
			}
			pri := extractFieldValue(task.Fields, "priority")
			odField, odValue, isOverdue := itemOverdue(task.Fields, todayStr)
			planSeen[task.ID] = struct{}{}
			candidates = append(candidates, suggestion{
				item:          task,
				plan:          dp.Title,
				status:        taskStatus,
				priority:      models.PriorityRank(pri),
				inProgress:    isInProgress,
				overdue:       isOverdue,
				overdueReason: overdueReasonOrEmpty(odField, odValue, isOverdue),
			})
		}
	}

	// BUG-1082: orphan branch. The active-plan loop above only
	// surfaces items that are children of an active plan — workspaces
	// without active plans (or in-progress / high-priority items
	// outside their active plans) get an empty suggested_next, which
	// burned us during dogfooding when the obvious answer was
	// "continue your one in-progress task."
	//
	// Scan everything else for:
	//   - in-progress, unblocked, not already a candidate (catches
	//     in-progress orphans regardless of priority — agents should
	//     suggest continuing what's already in flight).
	//   - open with high or critical priority, unblocked, not already
	//     a candidate (catches the "important standalone item" case
	//     without flooding with low-priority orphans).
	//
	// Orphans rank LOWER than active-plan candidates so existing
	// behavior is preserved for plan-driven workspaces — the orphan
	// branch only surfaces when nothing else does (or pads out the
	// suggestion list).
	seen := make(map[string]struct{}, len(candidates))
	for _, c := range candidates {
		seen[c.item.ID] = struct{}{}
	}
	for _, item := range workItems {
		if _, dup := seen[item.ID]; dup {
			continue
		}
		// The comment that stood here claimed this branch gates on task
		// collections "mirroring the active-plan branch". It does not, and
		// never did — the only gate below is collection VISIBILITY, so an
		// idea or a doc could always reach suggested_next. The overdue bypass
		// (IDEA-2641) widened that from high-priority items to any overdue
		// one, which is how the gap arose.
		//
		// Rather than narrow the branch — which would silently drop the
		// high-priority non-task items it has surfaced since BUG-1082 — the
		// output now carries each item's REAL collection instead of asserting
		// "tasks", so the surface stops mislabelling what it recommends.
		if !isCollectionVisible(item.CollectionID, visibleIDs) {
			continue
		}
		if !s.isItemVisibleToGuest(r, workspaceID, &item, dashFullCollIDs, dashGrantedItemIDs) {
			continue
		}
		// Done-gate before the admitted decision (BUG-3707) so both the
		// admitted path (in-progress / open+high/critical/overdue) and the
		// fallback path honor the collection's configured done field.
		if isItemDone(item.Fields, item.CollectionID, ctxMap) {
			continue
		}
		taskStatus := extractFieldValue(item.Fields, "status")
		isInProgress := isActiveStatus(taskStatus)
		isOpen := taskStatus == "open"
		pri := extractFieldValue(item.Fields, "priority")
		odField, odValue, isOverdue := itemOverdue(item.Fields, todayStr)
		// The tiers below admit only the literal status `open` and, for open
		// items, a high/critical priority or a passed deadline. An item they
		// turn away can still FILL AN EMPTY SLOT (BUG-3453): a moved-in
		// backlog of ordinary open tasks and bugs, with no priority set and
		// an initial status like `new`, used to answer "nothing ready".
		// It is open when its collection's done field is not terminal and it
		// is not in progress; the sort keeps every fallback item below every
		// item admitted above, so a workspace that fills its slots today gets
		// the same list.
		admitted := isInProgress || (isOpen && (isOverdue || pri == "high" || pri == "critical"))
		if !admitted {
			if !workable[item.CollectionID] {
				continue
			}
			if _, blocked := firstActiveBlocker[item.ID]; blocked {
				continue
			}
			// One rank on the low..critical scale: the priority when set,
			// else the severity. A Bugs collection declares only severity,
			// so a high-severity bug ranks with high-priority tasks rather
			// than below every task that has any priority at all.
			rank := models.PriorityRank(pri)
			if pri == "" {
				rank = models.PriorityRank(extractFieldValue(item.Fields, "severity"))
			}
			candidates = append(candidates, suggestion{
				item:     item,
				status:   taskStatus,
				priority: rank,
				fallback: true,
			})
			continue
		}
		// Open orphans must be high or critical to surface — open
		// in-progress items always do (continuing-work signal beats
		// priority gating).
		//
		// AN OVERDUE ITEM BYPASSES THAT GATE (IDEA-2641). A deadline that has
		// already passed is a stronger actionability signal than the priority
		// someone typed when they filed it, and without this the gate is
		// where the deadline would quietly stop: a low-priority orphan three
		// weeks late would be reported by `stale` and never suggested by
		// `next`, which is the exact split GitHub #1010 is about.
		if _, blocked := firstActiveBlocker[item.ID]; blocked {
			continue
		}
		candidates = append(candidates, suggestion{
			item:          item,
			plan:          "", // empty plan name signals orphan in the reason text below
			status:        taskStatus,
			priority:      models.PriorityRank(pri),
			inProgress:    isInProgress,
			overdue:       isOverdue,
			overdueReason: overdueReasonOrEmpty(odField, odValue, isOverdue),
		})
	}

	// Acknowledgement quiets this occurrence, including ordinary ranked fallback.
	if acked, err := s.store.AcknowledgedScheduleItemIDs(workspaceID); err != nil {
		markDegraded("suggested_next.acknowledgements", err)
		candidates = nil
	} else {
		kept := candidates[:0]
		for _, c := range candidates {
			if !acked[c.item.ID] {
				kept = append(kept, c)
			}
		}
		candidates = kept
	}

	// Items another holder has leased are not suggested (TASK-1809). A lease
	// is a live claim that someone is executing the item, so recommending it
	// to a second agent only sets up a lease_held refusal at claim time. The
	// identity is the one a claim from this request would default to
	// (defaultLeaseHolder), and the predicate is the claim's own, so this
	// hides exactly the items such a claim would lose; the caller's own
	// leased items stay. Filtered BEFORE the cap below, so a leased item
	// frees its slot for the next candidate rather than emptying it.
	// Reminders are prepended later and are not filtered: they are the
	// user's own instruction for this moment.
	if len(candidates) > 0 {
		// The same worker id a claim would send (TASK-3613). A malformed one
		// is ignored here rather than failing a read: the claim itself
		// answers 400 for it.
		worker := defaultLeaseWorker(r)
		if !models.ValidWorkerID(worker) || currentUserID(r) == "" {
			worker = ""
		}
		foreign, lerr := s.store.ListForeignItemLeaseIDs(workspaceID, defaultLeaseHolder(r, currentUser(r)), worker, currentUserID(r))
		if lerr != nil {
			markDegraded("suggested_next.leases", lerr)
		} else if len(foreign) > 0 {
			kept := candidates[:0]
			for _, c := range candidates {
				if _, leased := foreign[c.item.ID]; !leased {
					kept = append(kept, c)
				}
			}
			candidates = kept
		}
	}

	// Parked role-lane queue items are not ready and leave suggested_next
	// through the shared store.ItemParked predicate (TASK-4853). Now items
	// (active status or live execution lease) are never parked and stay.
	// Filtered before the sort and cap so non-parked items fill the slots;
	// fired reminders are prepended later and remain unfiltered.
	if len(candidates) > 0 {
		roles, rErr := s.store.ListAgentRoles(workspaceID)
		if rErr != nil {
			markDegraded("suggested_next.role_park", rErr)
		} else {
			parkByRole := make(map[string]*models.RolePark)
			for i := range roles {
				if roles[i].Park != nil {
					parkByRole[roles[i].ID] = roles[i].Park
				}
			}
			if len(parkByRole) > 0 {
				liveLeases, lErr := s.store.ListItemLeases(workspaceID)
				if lErr != nil {
					markDegraded("suggested_next.role_park_leases", lErr)
					liveLeases = nil
				}
				kept := candidates[:0]
				for _, c := range candidates {
					if c.item.AgentRoleID != nil && *c.item.AgentRoleID != "" {
						if park := parkByRole[*c.item.AgentRoleID]; park != nil {
							cctx := ctxMap[c.item.CollectionID]
							doneKey := models.DoneFieldKey(cctx.schema, cctx.settings)
							_, hasLiveLease := liveLeases[c.item.ID]
							if !store.IsItemNow(&c.item, doneKey, hasLiveLease) && store.ItemParked(park, c.item.RoleSortOrder) {
								continue
							}
						}
					}
					kept = append(kept, c)
				}
				candidates = kept
			}
		}
	}

	// Sort: in-progress first, then by priority rank within each
	// bucket, then plan-children before orphans so the existing
	// "active-plan continuation" suggestion stays at the top when
	// both are present. Lower rank = higher priority.
	sort.Slice(candidates, func(i, j int) bool {
		// The fallback tier (BUG-3453) sits below everything: it only fills
		// slots, never displaces. Within it: the rank (priority, else
		// severity), then the oldest first, so a moved-in backlog reads in
		// the order it was written down.
		if candidates[i].fallback != candidates[j].fallback {
			return candidates[j].fallback
		}
		if candidates[i].fallback {
			if candidates[i].priority != candidates[j].priority {
				return candidates[i].priority < candidates[j].priority
			}
			if !candidates[i].item.CreatedAt.Equal(candidates[j].item.CreatedAt) {
				return candidates[i].item.CreatedAt.Before(candidates[j].item.CreatedAt)
			}
			// created_at is stored to the second; the item number is the
			// workspace's creation sequence and breaks the tie.
			return itemNumber(candidates[i].item) < itemNumber(candidates[j].item)
		}
		// OVERDUE FIRST, above in-progress (IDEA-2641). The list is capped at
		// three, so a rank below in-progress would not merely order the
		// deadline lower — on any workspace with three things in flight it
		// would keep an overdue item off the surface entirely, which is
		// indistinguishable from not implementing this at all.
		if candidates[i].overdue != candidates[j].overdue {
			return candidates[i].overdue
		}
		if candidates[i].inProgress != candidates[j].inProgress {
			return candidates[i].inProgress
		}
		if candidates[i].priority != candidates[j].priority {
			return candidates[i].priority < candidates[j].priority
		}
		// Same in-progress + priority: prefer plan-children (non-empty
		// .plan) over orphans (empty .plan) so the more-contextful
		// suggestion ranks first.
		iPlan := candidates[i].plan != ""
		jPlan := candidates[j].plan != ""
		return iPlan && !jPlan
	})

	// Take top 3. maxSuggestions is a CONSTANT and the trim below uses it
	// rather than `limit`, which is reassigned to len(candidates) when there
	// are fewer — reusing it would truncate the combined list to zero on a
	// workspace whose only entries are reminders, which is exactly the case
	// the reminder surface exists for.
	const maxSuggestions = 3
	limit := maxSuggestions
	if len(candidates) < limit {
		limit = len(candidates)
	}
	for _, c := range candidates[:limit] {
		pri := extractFieldValue(c.item.Fields, "priority")
		// "task" only when it IS one. The orphan branch admits any collection
		// (see above), so hardcoding the noun mislabels an idea or a doc as a
		// task in the one place an agent reads to decide what to do next.
		noun := "item"
		if c.item.CollectionSlug == "tasks" {
			noun = "task"
		}
		var reason string
		switch {
		case c.inProgress && c.plan != "":
			reason = "In-progress " + noun + " in active plan \"" + c.plan + "\""
		case c.inProgress:
			reason = "In-progress " + noun
		case c.plan != "":
			reason = "Open " + noun + " in active plan \"" + c.plan + "\""
		default:
			reason = "Open " + noun
		}
		if pri != "" {
			reason += " (" + pri + " priority)"
		} else if sev := extractFieldValue(c.item.Fields, "severity"); c.fallback && sev != "" {
			// Fallback items only: an item the tiers above admit reads exactly
			// as it did before BUG-3453.
			reason += " (" + sev + " severity)"
		}
		if c.overdue {
			// Prefixed rather than appended: the deadline is why this is at
			// the top of the list, and a reason that leads with "Open task"
			// buries the part that changed the ranking.
			reason = "OVERDUE — " + c.overdueReason + "; " + reason
		}
		resp.SuggestedNext = append(resp.SuggestedNext, DashboardSuggestion{
			ItemSlug:  c.item.Slug,
			ItemRef:   c.item.Ref,
			ItemTitle: c.item.Title,
			// The item's REAL collection, not the literal "tasks" that stood
			// here: this branch admits any collection, so the constant was a
			// claim the data did not support.
			Collection: c.item.CollectionSlug,
			Reason:     reason,
		})
	}

	// Fired reminders lead the recommendation list (IDEA-2641).
	//
	// They are prepended rather than entered as ranking candidates: a reminder
	// is not a task competing on priority, it is an instruction the user left
	// for this moment, and whether it appeared should not depend on how busy
	// the workspace is. But the COMBINED list is then trimmed back to the same
	// cap this surface has always had.
	//
	// Trimming is deliberate. Prepending after the cap made
	// suggested_next return up to eight entries where every consumer — the web
	// dashboard, `pad project next`, `pad project ready` — was written against
	// three. Worse, it silently falsified a decision recorded in
	// BootstrapDashboard: that projection deliberately has no
	// suggested_next_overflow_count BECAUSE this list is capped at three
	// upstream, and its comment names raising that cap as the moment to add
	// one. Raising it here would have made another unit's reasoning wrong
	// somewhere else in the tree.
	//
	// A reminder can now push a task suggestion out, which is the right way
	// round: the user asked to be told about this now, and the full set stays
	// addressable in pending_reminders regardless.
	//
	// The same filtered set feeds resp.PendingReminders, which is the
	// ADDRESSABLE form — it carries the reminder id an acknowledgement needs.
	// This is the rendered form, for the surfaces that show a human or an
	// agent what to do next. Both derive from the one list built above rather
	// than each re-querying, so they cannot disagree about what is pending.
	if len(resp.PendingReminders) > 0 {
		// CAPPED SEPARATELY from the pending list. suggested_next is a
		// recommendation — three entries by construction — and prepending an
		// unbounded number of reminders turns it into a second inbox, burying
		// the suggestions it exists to make. The full set stays addressable in
		// pending_reminders; this is the "what should I do next" view of it.
		const maxReminderSuggestions = 5
		reminderSuggestions := make([]DashboardSuggestion, 0, maxReminderSuggestions)
		for _, pr := range resp.PendingReminders {
			if len(reminderSuggestions) == maxReminderSuggestions {
				break
			}
			reason := "REMINDER due — armed for " + pr.RemindAt
			if pr.MovesSummary != "" {
				reason += ". " + pr.MovesSummary
			}
			reminderSuggestions = append(reminderSuggestions, DashboardSuggestion{
				ReminderID: pr.ID, ScheduleID: pr.ScheduleID, OccurrenceAt: pr.OccurrenceAt,
				ItemSlug:   pr.ItemSlug,
				ItemRef:    pr.ItemRef,
				ItemTitle:  pr.ItemTitle,
				Collection: pr.Collection,
				Reason:     reason,
			})
		}
		// ONE ENTRY PER ITEM ACROSS THE TWO SOURCES. An item
		// can be both a fired reminder and an ordinary candidate (in progress,
		// high priority, overdue); the reminder entry carries the ack handle
		// and the ordinary one carries nothing the reminder does not, so the
		// ordinary one is dropped. Two REMINDERS on one item stay two entries:
		// each is a separate thing to acknowledge.
		remindedItems := make(map[string]struct{}, len(reminderSuggestions))
		for _, rs := range reminderSuggestions {
			remindedItems[rs.ItemSlug] = struct{}{}
		}
		kept := make([]DashboardSuggestion, 0, len(resp.SuggestedNext))
		for _, sg := range resp.SuggestedNext {
			if _, dup := remindedItems[sg.ItemSlug]; dup {
				continue
			}
			kept = append(kept, sg)
		}
		resp.SuggestedNext = append(reminderSuggestions, kept...)
		if len(resp.SuggestedNext) > maxSuggestions {
			resp.SuggestedNext = resp.SuggestedNext[:maxSuggestions]
		}
	}

	if !opts.actionableOnly {
		// Role breakdown: items per role with assigned users.
		// When visibility is restricted, recompute from visible items only.
		if visibleIDs != nil {
			roleBreakdown, err := s.store.GetRoleBreakdown(workspaceID)
			if err != nil {
				markDegraded("by_role", err)
			} else {
				// Recount from visible items
				roleCounts := make(map[string]int)
				roleUsers := make(map[string]map[string]bool)
				for _, item := range workItems {
					roleID := ""
					if item.AgentRoleID != nil {
						roleID = *item.AgentRoleID
					}
					if isItemDone(item.Fields, item.CollectionID, ctxMap) {
						continue
					}
					roleCounts[roleID]++
					if item.AssignedUserName != "" {
						if roleUsers[roleID] == nil {
							roleUsers[roleID] = make(map[string]bool)
						}
						roleUsers[roleID][item.AssignedUserName] = true
					}
				}
				for i := range roleBreakdown {
					rid := ""
					if roleBreakdown[i].RoleID != nil {
						rid = *roleBreakdown[i].RoleID
					}
					roleBreakdown[i].ItemCount = roleCounts[rid]
					users := make([]string, 0)
					for u := range roleUsers[rid] {
						users = append(users, u)
					}
					roleBreakdown[i].Users = users
				}
				if len(roleBreakdown) > 0 {
					resp.ByRole = roleBreakdown
				}
			}
		} else {
			roleBreakdown, err := s.store.GetRoleBreakdown(workspaceID)
			if err != nil {
				markDegraded("by_role", err)
			} else if len(roleBreakdown) > 0 {
				resp.ByRole = roleBreakdown
			}
		}

		// Starred items: non-terminal items starred by the current user
		if userID := currentUserID(r); userID != "" {
			starred, err := s.store.ListStarredItems(userID, workspaceID, false)
			if err != nil {
				markDegraded("starred_items", err)
			} else if len(starred) > 0 {
				starredItems := []DashboardActiveItem{}
				for _, item := range starred {
					// Apply same visibility filter as the rest of the dashboard
					if visibleIDs != nil && !isCollectionVisible(item.CollectionID, visibleIDs) {
						continue
					}
					if len(dashGrantedItemIDs) > 0 && !dashFullCollSet[item.CollectionID] && !dashGrantedItemSet[item.ID] {
						continue
					}
					si := DashboardActiveItem{
						Slug:           item.Slug,
						Title:          item.Title,
						CollectionSlug: item.CollectionSlug,
						CollectionIcon: item.CollectionIcon,
						Status:         extractFieldValue(item.Fields, "status"),
						UpdatedAt:      item.UpdatedAt.Format("2006-01-02T15:04:05Z"),
					}
					si.Priority = extractFieldValue(item.Fields, "priority")
					if item.CollectionPrefix != "" && item.ItemNumber != nil {
						si.ItemRef = item.CollectionPrefix + "-" + strconv.Itoa(*item.ItemNumber)
					}
					starredItems = append(starredItems, si)
					if len(starredItems) >= 10 {
						break
					}
				}
				if len(starredItems) > 0 {
					resp.StarredItems = starredItems
				}
			}
		}
	}

	return &resp, nil
}

// extractFieldValue extracts a string value from a JSON fields string.
func extractFieldValue(fieldsJSON, key string) string {
	if fieldsJSON == "" || fieldsJSON == "{}" {
		return ""
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(fieldsJSON), &fields); err != nil {
		return ""
	}
	val, exists := fields[key]
	if !exists {
		return ""
	}
	switch v := val.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return ""
		}
		return string(b)
	}
}

// reorderBatchOf returns the reorder_batch id of a "reordered" activity row,
// or "" for any other row (TASK-3517).
func reorderBatchOf(action, metadata string) string {
	if action != "reordered" || metadata == "" {
		return ""
	}
	var meta struct {
		Batch string `json:"reorder_batch"`
	}
	if json.Unmarshal([]byte(metadata), &meta) != nil {
		return ""
	}
	return meta.Batch
}
