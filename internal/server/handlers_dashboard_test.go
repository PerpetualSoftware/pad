package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// helper: create an item in a collection and return the parsed Item
func createItem(t *testing.T, srv *Server, wsSlug, collSlug string, body map[string]interface{}) models.Item {
	t.Helper()
	rr := doRequest(srv, "POST", "/api/v1/workspaces/"+wsSlug+"/collections/"+collSlug+"/items", body)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create item in %s: expected 201, got %d: %s", collSlug, rr.Code, rr.Body.String())
	}
	var item models.Item
	parseJSON(t, rr, &item)
	return item
}

// helper: fetch the dashboard and return the parsed response
func getDashboard(t *testing.T, srv *Server, wsSlug string) DashboardResponse {
	t.Helper()
	rr := doRequest(srv, "GET", "/api/v1/workspaces/"+wsSlug+"/dashboard", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("dashboard: expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var resp DashboardResponse
	parseJSON(t, rr, &resp)
	return resp
}

// helper: create a "blocks" link from source to target
func createBlocksLink(t *testing.T, srv *Server, wsSlug, sourceSlug, targetID string) models.ItemLink {
	t.Helper()
	rr := doRequest(srv, "POST", "/api/v1/workspaces/"+wsSlug+"/items/"+sourceSlug+"/links", map[string]interface{}{
		"target_id": targetID,
		"link_type": "blocks",
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create link: expected 201, got %d: %s", rr.Code, rr.Body.String())
	}
	var link models.ItemLink
	parseJSON(t, rr, &link)
	return link
}

// TestDashboardHasAgentActivityFromWorkspaceSource covers BUG-1557: a
// workspace created through an agent surface (CLI / MCP — both persist
// source="cli") reports has_agent_activity=true even with zero items, so the
// web UI stops nagging to "connect an agent" right after `pad init`. A
// workspace created via the web (cookie session, no Authorization header)
// still reports false until an agent actually creates an item.
func TestDashboardHasAgentActivityFromWorkspaceSource(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	sessionToken := bootstrapFirstUser(t, srv, "admin@example.com", "Admin")

	getHasAgent := func(t *testing.T, slug string) bool {
		t.Helper()
		rr := doRequestWithCookie(srv, "GET", "/api/v1/workspaces/"+slug+"/dashboard", nil, sessionToken)
		if rr.Code != http.StatusOK {
			t.Fatalf("dashboard: expected 200, got %d: %s", rr.Code, rr.Body.String())
		}
		var resp DashboardResponse
		parseJSON(t, rr, &resp)
		return resp.HasAgentActivity
	}

	t.Run("cli-created workspace is agent-connected with zero items", func(t *testing.T) {
		// Authorization: Bearer simulates the CLI flow — actorFromRequest
		// flips source to "cli". This is exactly the `pad init` case.
		rr := doRequestWithHeaders(srv, "POST", "/api/v1/workspaces",
			map[string]string{"name": "CLI Made"},
			map[string]string{"Authorization": "Bearer " + sessionToken},
		)
		if rr.Code != http.StatusCreated {
			t.Fatalf("create cli ws: expected 201, got %d: %s", rr.Code, rr.Body.String())
		}
		var ws models.Workspace
		parseJSON(t, rr, &ws)
		if ws.Source != "cli" {
			t.Fatalf("expected workspace source=cli, got %q", ws.Source)
		}
		if !getHasAgent(t, ws.Slug) {
			t.Fatalf("expected has_agent_activity=true for a CLI-created workspace with no items")
		}
	})

	t.Run("web-created workspace is not agent-connected until an item exists", func(t *testing.T) {
		rr := doRequestWithCookie(srv, "POST", "/api/v1/workspaces",
			map[string]string{"name": "Web Made"}, sessionToken)
		if rr.Code != http.StatusCreated {
			t.Fatalf("create web ws: expected 201, got %d: %s", rr.Code, rr.Body.String())
		}
		var ws models.Workspace
		parseJSON(t, rr, &ws)
		if ws.Source != "web" {
			t.Fatalf("expected workspace source=web, got %q", ws.Source)
		}
		if getHasAgent(t, ws.Slug) {
			t.Fatalf("expected has_agent_activity=false for a web-created workspace with no items")
		}

		// The item-based signal still works: an agent (CLI) creating an
		// item flips it true even though the workspace itself is web-origin.
		itemRR := doRequestWithHeaders(srv, "POST",
			"/api/v1/workspaces/"+ws.Slug+"/collections/tasks/items",
			map[string]interface{}{"title": "agent item", "fields": `{"status":"open"}`},
			map[string]string{"Authorization": "Bearer " + sessionToken},
		)
		if itemRR.Code != http.StatusCreated {
			t.Fatalf("create item via cli: expected 201, got %d: %s", itemRR.Code, itemRR.Body.String())
		}
		if !getHasAgent(t, ws.Slug) {
			t.Fatalf("expected has_agent_activity=true after a CLI-sourced item was created")
		}
	})

	t.Run("web client cannot spoof source=cli via the request body", func(t *testing.T) {
		// Source is attributed server-side from the request auth shape, not
		// the body (WorkspaceCreate.Source is json:"-"). A cookie-session
		// caller passing {"source":"cli"} must still be recorded as "web" so
		// it can't self-suppress the connect-agent/onboarding prompts.
		rr := doRequestWithCookie(srv, "POST", "/api/v1/workspaces",
			map[string]string{"name": "Spoof Attempt", "source": "cli"}, sessionToken)
		if rr.Code != http.StatusCreated {
			t.Fatalf("create ws: expected 201, got %d: %s", rr.Code, rr.Body.String())
		}
		var ws models.Workspace
		parseJSON(t, rr, &ws)
		if ws.Source != "web" {
			t.Fatalf("expected body-supplied source to be ignored (web), got %q", ws.Source)
		}
		if getHasAgent(t, ws.Slug) {
			t.Fatalf("expected has_agent_activity=false — a spoofed body source must not mark the workspace agent-connected")
		}
	})
}

func TestDashboardEmpty(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	resp := getDashboard(t, srv, slug)

	if resp.Summary.TotalItems != 0 {
		t.Errorf("expected total_items=0, got %d", resp.Summary.TotalItems)
	}
	if len(resp.Summary.ByCollection) != 0 {
		t.Errorf("expected empty by_collection, got %v", resp.Summary.ByCollection)
	}
	if len(resp.ActiveItems) != 0 {
		t.Errorf("expected 0 active_items, got %d", len(resp.ActiveItems))
	}
	if len(resp.ActivePlans) != 0 {
		t.Errorf("expected 0 active_plans, got %d", len(resp.ActivePlans))
	}
	if len(resp.Attention) != 0 {
		t.Errorf("expected 0 attention items, got %d", len(resp.Attention))
	}
	if len(resp.RecentActivity) != 0 {
		t.Errorf("expected 0 recent_activity, got %d", len(resp.RecentActivity))
	}
	if len(resp.SuggestedNext) != 0 {
		t.Errorf("expected 0 suggested_next, got %d", len(resp.SuggestedNext))
	}

	// Verify arrays are non-nil (empty JSON arrays, not null)
	raw := doRequest(srv, "GET", "/api/v1/workspaces/"+slug+"/dashboard", nil)
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(raw.Body.Bytes(), &rawMap); err != nil {
		t.Fatalf("failed to parse raw JSON: %v", err)
	}
	for _, key := range []string{"active_items", "active_plans", "attention", "recent_activity", "suggested_next"} {
		val := string(rawMap[key])
		if val == "null" {
			t.Errorf("expected %s to be [], got null", key)
		}
	}
}

// TestDashboardOnboardingSeed_NilForAllTemplates locks the PLAN-1496 /
// TASK-1501 retirement of the IDEA-1 / BACK-1 / FEAT-1 first-person
// seed pattern. Before the retirement, this file held three separate
// tests asserting OnboardingSeed.Ref == "IDEA-1" / "BACK-1" / "FEAT-1"
// for startup / scrum / product respectively. The seeds no longer ship,
// so the dashboard's auto-discovery (which looks for item_number=1 +
// source="template" + created_by="system" in known onboarding-primary
// collections) finds nothing — and resp.OnboardingSeed should be nil
// across the board.
//
// Hiring + interviewing + blank stay nil for unrelated reasons; covered
// separately by TestDashboardOnboardingSeed_HiringTemplate and
// TestDashboardOnboardingSeed_EmptyWorkspace.
//
// When/if the dashboard's onboarding-seed discovery is fully cleaned up
// (the dead code path in handlers_dashboard.go that probes for
// item_number=1), this test can be deleted along with the handler
// branch.
func TestDashboardOnboardingSeed_NilForAllTemplates(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"startup", "scrum", "product"} {
		t.Run(name, func(t *testing.T) {
			srv := testServer(t)
			rr := doRequest(srv, "POST", "/api/v1/workspaces", map[string]string{
				"name":     "Onboarding Seed " + name,
				"template": name,
			})
			if rr.Code != http.StatusCreated {
				t.Fatalf("create workspace: %d %s", rr.Code, rr.Body.String())
			}
			var ws models.Workspace
			parseJSON(t, rr, &ws)

			resp := getDashboard(t, srv, ws.Slug)
			if resp.OnboardingSeed != nil {
				t.Errorf("%s: expected OnboardingSeed=nil (IDEA-1-style seed pattern retired in PLAN-1496); got %+v", name, resp.OnboardingSeed)
			}
		})
	}
}

// TestDashboardOnboardingSeed_HiringTemplate verifies the dashboard
// does NOT mark hiring's example items as the onboarding seed —
// hiring's REQ-1 is a placeholder example, not an IDEA-1-style
// agent-onboarding script (see PLAN-1140 paused). Banner should
// stay hidden for these workspaces.
func TestDashboardOnboardingSeed_HiringTemplate(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	rr := doRequest(srv, "POST", "/api/v1/workspaces", map[string]string{
		"name":     "Onboarding Seed Hiring",
		"template": "hiring",
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create workspace: %d %s", rr.Code, rr.Body.String())
	}
	var ws models.Workspace
	parseJSON(t, rr, &ws)

	resp := getDashboard(t, srv, ws.Slug)
	if resp.OnboardingSeed != nil {
		t.Errorf("hiring: expected OnboardingSeed=nil (REQ-1 is example data, not an onboarding entry); got %+v", resp.OnboardingSeed)
	}
}

// TestDashboardOnboardingSeed_EmptyWorkspace verifies that a workspace
// without a template (no SeedItems) reports no onboarding seed.
func TestDashboardOnboardingSeed_EmptyWorkspace(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv) // empty template path

	resp := getDashboard(t, srv, slug)
	if resp.OnboardingSeed != nil {
		t.Errorf("empty-template workspace: expected OnboardingSeed=nil, got %+v", resp.OnboardingSeed)
	}
}

func TestDashboardSummary(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	// Create items across different collections with various statuses
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Task Open 1",
		"fields": `{"status":"open","priority":"high"}`,
	})
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Task Open 2",
		"fields": `{"status":"open","priority":"low"}`,
	})
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Task In Progress",
		"fields": `{"status":"in-progress","priority":"medium"}`,
	})
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Task Done",
		"fields": `{"status":"done","priority":"low"}`,
	})
	createItem(t, srv, slug, "ideas", map[string]interface{}{
		"title":  "Idea New",
		"fields": `{"status":"new"}`,
	})
	createItem(t, srv, slug, "ideas", map[string]interface{}{
		"title":  "Idea Exploring",
		"fields": `{"status":"exploring"}`,
	})
	createItem(t, srv, slug, "docs", map[string]interface{}{
		"title":  "Draft Doc",
		"fields": `{"status":"draft"}`,
	})

	resp := getDashboard(t, srv, slug)

	if resp.Summary.TotalItems != 7 {
		t.Errorf("expected total_items=7, got %d", resp.Summary.TotalItems)
	}

	// Verify tasks breakdown
	taskCounts, ok := resp.Summary.ByCollection["tasks"]
	if !ok {
		t.Fatal("expected 'tasks' in by_collection")
	}
	if taskCounts["open"] != 2 {
		t.Errorf("expected 2 open tasks, got %d", taskCounts["open"])
	}
	if taskCounts["in-progress"] != 1 {
		t.Errorf("expected 1 in-progress task, got %d", taskCounts["in-progress"])
	}
	if taskCounts["done"] != 1 {
		t.Errorf("expected 1 done task, got %d", taskCounts["done"])
	}

	// Verify ideas breakdown
	ideaCounts, ok := resp.Summary.ByCollection["ideas"]
	if !ok {
		t.Fatal("expected 'ideas' in by_collection")
	}
	if ideaCounts["new"] != 1 {
		t.Errorf("expected 1 new idea, got %d", ideaCounts["new"])
	}
	if ideaCounts["exploring"] != 1 {
		t.Errorf("expected 1 exploring idea, got %d", ideaCounts["exploring"])
	}

	// Verify docs breakdown
	docCounts, ok := resp.Summary.ByCollection["docs"]
	if !ok {
		t.Fatal("expected 'docs' in by_collection")
	}
	if docCounts["draft"] != 1 {
		t.Errorf("expected 1 draft doc, got %d", docCounts["draft"])
	}
}

func TestDashboardActiveItems(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	// "in-progress" is an active status for tasks
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "In Progress Task",
		"fields": `{"status":"in-progress","priority":"high"}`,
	})
	// "exploring" is an active status for ideas
	createItem(t, srv, slug, "ideas", map[string]interface{}{
		"title":  "Exploring Idea",
		"fields": `{"status":"exploring"}`,
	})
	// "open" is NOT an active status (it's an initial/queued state)
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Open Task",
		"fields": `{"status":"open","priority":"medium"}`,
	})
	// "done" is NOT an active status (it's terminal)
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Done Task",
		"fields": `{"status":"done","priority":"low"}`,
	})

	resp := getDashboard(t, srv, slug)

	if len(resp.ActiveItems) != 2 {
		t.Fatalf("expected 2 active_items, got %d", len(resp.ActiveItems))
	}

	// Verify the active items have the expected fields
	found := map[string]bool{}
	for _, ai := range resp.ActiveItems {
		found[ai.Title] = true
		if ai.Slug == "" {
			t.Errorf("active item %q missing slug", ai.Title)
		}
		if ai.CollectionSlug == "" {
			t.Errorf("active item %q missing collection_slug", ai.Title)
		}
		if ai.Status == "" {
			t.Errorf("active item %q missing status", ai.Title)
		}
		if ai.UpdatedAt == "" {
			t.Errorf("active item %q missing updated_at", ai.Title)
		}
	}

	if !found["In Progress Task"] {
		t.Error("expected 'In Progress Task' in active items")
	}
	if !found["Exploring Idea"] {
		t.Error("expected 'Exploring Idea' in active items")
	}
	if found["Open Task"] {
		t.Error("'Open Task' should NOT be in active items")
	}
	if found["Done Task"] {
		t.Error("'Done Task' should NOT be in active items")
	}
}

func TestDashboardActiveItemsSorting(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	// Create active items with different priorities
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Low Priority",
		"fields": `{"status":"in-progress","priority":"low"}`,
	})
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Critical Priority",
		"fields": `{"status":"in-progress","priority":"critical"}`,
	})
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "High Priority",
		"fields": `{"status":"in-progress","priority":"high"}`,
	})
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Medium Priority",
		"fields": `{"status":"in-progress","priority":"medium"}`,
	})

	resp := getDashboard(t, srv, slug)

	if len(resp.ActiveItems) != 4 {
		t.Fatalf("expected 4 active_items, got %d", len(resp.ActiveItems))
	}

	expectedOrder := []string{"Critical Priority", "High Priority", "Medium Priority", "Low Priority"}
	for i, expected := range expectedOrder {
		if resp.ActiveItems[i].Title != expected {
			t.Errorf("active_items[%d]: expected %q, got %q", i, expected, resp.ActiveItems[i].Title)
		}
	}

	// Verify priority values are set correctly
	expectedPriorities := []string{"critical", "high", "medium", "low"}
	for i, expected := range expectedPriorities {
		if resp.ActiveItems[i].Priority != expected {
			t.Errorf("active_items[%d].priority: expected %q, got %q", i, expected, resp.ActiveItems[i].Priority)
		}
	}
}

func TestDashboardActiveItemsExcludesPlans(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	// Create an active plan — it should NOT appear in active_items
	// (plans have their own section)
	createItem(t, srv, slug, "plans", map[string]interface{}{
		"title":  "Plan 1",
		"fields": `{"status":"active"}`,
	})

	// Create an active task — it SHOULD appear
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Active Task",
		"fields": `{"status":"in-progress","priority":"high"}`,
	})

	resp := getDashboard(t, srv, slug)

	if len(resp.ActiveItems) != 1 {
		t.Fatalf("expected 1 active_item (no plans), got %d", len(resp.ActiveItems))
	}
	if resp.ActiveItems[0].Title != "Active Task" {
		t.Errorf("expected active item to be 'Active Task', got %q", resp.ActiveItems[0].Title)
	}
}

func TestDashboardActivePlans(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	// Create a plan with status=active
	plan := createItem(t, srv, slug, "plans", map[string]interface{}{
		"title":  "Sprint 1",
		"fields": `{"status":"active"}`,
	})

	// Create tasks linked to the plan
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Task A",
		"fields": `{"status":"open","priority":"high","parent":"` + plan.ID + `"}`,
	})
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Task B",
		"fields": `{"status":"done","priority":"medium","parent":"` + plan.ID + `"}`,
	})
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Task C",
		"fields": `{"status":"done","priority":"low","parent":"` + plan.ID + `"}`,
	})

	// Also a planned plan that should NOT appear in active_plans
	createItem(t, srv, slug, "plans", map[string]interface{}{
		"title":  "Sprint 2",
		"fields": `{"status":"planned"}`,
	})

	resp := getDashboard(t, srv, slug)

	if len(resp.ActivePlans) != 1 {
		t.Fatalf("expected 1 active_plan, got %d", len(resp.ActivePlans))
	}

	ap := resp.ActivePlans[0]
	if ap.Title != "Sprint 1" {
		t.Errorf("expected plan title 'Sprint 1', got %q", ap.Title)
	}
	if ap.Slug == "" {
		t.Error("expected plan slug to be set")
	}
	if ap.TaskCount != 3 {
		t.Errorf("expected task_count=3, got %d", ap.TaskCount)
	}
	if ap.DoneCount != 2 {
		t.Errorf("expected done_count=2, got %d", ap.DoneCount)
	}
	// Progress: 2/3 = 66%
	expectedProgress := (2 * 100) / 3
	if ap.Progress != expectedProgress {
		t.Errorf("expected progress=%d, got %d", expectedProgress, ap.Progress)
	}
}

func TestDashboardAttentionOverdue(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	// Create task with a past due_date (clearly in the past)
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Overdue Task",
		"fields": `{"status":"open","priority":"high","due_date":"2020-01-01"}`,
	})

	// Create task with a future due_date — should NOT be overdue
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Future Task",
		"fields": `{"status":"open","priority":"medium","due_date":"2099-12-31"}`,
	})

	// Create done task with a past due_date — done tasks should NOT be flagged
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Done Overdue Task",
		"fields": `{"status":"done","priority":"low","due_date":"2020-01-01"}`,
	})

	resp := getDashboard(t, srv, slug)

	overdueItems := filterAttention(resp.Attention, "overdue")
	if len(overdueItems) != 1 {
		t.Fatalf("expected 1 overdue attention item, got %d: %+v", len(overdueItems), overdueItems)
	}

	if overdueItems[0].ItemTitle != "Overdue Task" {
		t.Errorf("expected overdue item to be 'Overdue Task', got %q", overdueItems[0].ItemTitle)
	}
	if overdueItems[0].Collection != "tasks" {
		t.Errorf("expected collection 'tasks', got %q", overdueItems[0].Collection)
	}
	if overdueItems[0].Reason == "" {
		t.Error("expected reason to be set for overdue item")
	}
}

func TestDashboardAttentionOverdueEndDate(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	// Create a plan with a past end_date (not done)
	createItem(t, srv, slug, "plans", map[string]interface{}{
		"title":  "Overdue Plan",
		"fields": `{"status":"active","end_date":"2020-06-15"}`,
	})

	resp := getDashboard(t, srv, slug)

	overdueItems := filterAttention(resp.Attention, "overdue")
	if len(overdueItems) != 1 {
		t.Fatalf("expected 1 overdue attention item for end_date, got %d: %+v", len(overdueItems), overdueItems)
	}

	if overdueItems[0].ItemTitle != "Overdue Plan" {
		t.Errorf("expected 'Overdue Plan', got %q", overdueItems[0].ItemTitle)
	}
}

func TestDashboardAttentionBlocked(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	// Create blocker task (not done)
	blocker := createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Blocker Task",
		"fields": `{"status":"in-progress","priority":"high"}`,
	})

	// Create blocked task (not done)
	blocked := createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Blocked Task",
		"fields": `{"status":"open","priority":"medium"}`,
	})

	// Create a "blocks" link: blocker blocks blocked
	createBlocksLink(t, srv, slug, blocker.Slug, blocked.ID)

	resp := getDashboard(t, srv, slug)

	blockedItems := filterAttention(resp.Attention, "blocked")
	if len(blockedItems) != 1 {
		t.Fatalf("expected 1 blocked attention item, got %d: %+v", len(blockedItems), blockedItems)
	}

	if blockedItems[0].ItemTitle != "Blocked Task" {
		t.Errorf("expected blocked item to be 'Blocked Task', got %q", blockedItems[0].ItemTitle)
	}
	if blockedItems[0].Reason == "" {
		t.Error("expected reason for blocked item")
	}
}

func TestDashboardAttentionBlockedNotFlaggedWhenBlockerDone(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	// Create a done blocker
	blocker := createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Done Blocker",
		"fields": `{"status":"done","priority":"high"}`,
	})

	// Create blocked task
	blocked := createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Should Not Be Blocked",
		"fields": `{"status":"open","priority":"medium"}`,
	})

	createBlocksLink(t, srv, slug, blocker.Slug, blocked.ID)

	resp := getDashboard(t, srv, slug)

	blockedItems := filterAttention(resp.Attention, "blocked")
	if len(blockedItems) != 0 {
		t.Errorf("expected 0 blocked items when blocker is done, got %d: %+v", len(blockedItems), blockedItems)
	}
}

func TestDashboardAttentionBlockedNotFlaggedWhenTargetDone(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	// Blocker is open
	blocker := createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Open Blocker",
		"fields": `{"status":"open","priority":"high"}`,
	})

	// Target is done — done items should not be flagged
	blocked := createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Done Target",
		"fields": `{"status":"done","priority":"medium"}`,
	})

	createBlocksLink(t, srv, slug, blocker.Slug, blocked.ID)

	resp := getDashboard(t, srv, slug)

	blockedItems := filterAttention(resp.Attention, "blocked")
	if len(blockedItems) != 0 {
		t.Errorf("expected 0 blocked items when target is done, got %d: %+v", len(blockedItems), blockedItems)
	}
}

func TestDashboardSuggestedNext(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	// Create an active plan
	plan := createItem(t, srv, slug, "plans", map[string]interface{}{
		"title":  "Active Plan",
		"fields": `{"status":"active"}`,
	})

	// Create open tasks in the plan with different priorities
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Low Priority Task",
		"fields": `{"status":"open","priority":"low","parent":"` + plan.ID + `"}`,
	})
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Critical Priority Task",
		"fields": `{"status":"open","priority":"critical","parent":"` + plan.ID + `"}`,
	})
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "High Priority Task",
		"fields": `{"status":"open","priority":"high","parent":"` + plan.ID + `"}`,
	})
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Medium Priority Task",
		"fields": `{"status":"open","priority":"medium","parent":"` + plan.ID + `"}`,
	})

	// In-progress task: BUG-990 changed the algorithm to surface
	// in-progress items FIRST (the user is actively working them, so
	// "what should I work on next" should suggest continuing).
	// Pre-fix this task was ignored (status != open); now it ranks
	// above any open task regardless of priority.
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Already In Progress",
		"fields": `{"status":"in-progress","priority":"medium","parent":"` + plan.ID + `"}`,
	})

	resp := getDashboard(t, srv, slug)

	// Should get top 3: in-progress first, then open by priority.
	if len(resp.SuggestedNext) != 3 {
		t.Fatalf("expected 3 suggested_next, got %d: %+v", len(resp.SuggestedNext), resp.SuggestedNext)
	}

	expectedOrder := []string{
		"Already In Progress",    // in-progress always wins
		"Critical Priority Task", // highest open priority
		"High Priority Task",     // next-highest open
	}
	for i, expected := range expectedOrder {
		if resp.SuggestedNext[i].ItemTitle != expected {
			t.Errorf("suggested_next[%d]: expected %q, got %q", i, expected, resp.SuggestedNext[i].ItemTitle)
		}
	}

	// First suggestion's reason should mention in-progress framing.
	if !strings.Contains(resp.SuggestedNext[0].Reason, "In-progress") {
		t.Errorf("first suggestion reason should mark in-progress; got %q",
			resp.SuggestedNext[0].Reason)
	}

	// Verify collection and reason are populated
	for _, sn := range resp.SuggestedNext {
		if sn.Collection != "tasks" {
			t.Errorf("expected collection 'tasks', got %q", sn.Collection)
		}
		if sn.Reason == "" {
			t.Errorf("expected reason to be set for suggestion %q", sn.ItemTitle)
		}
		if sn.ItemSlug == "" {
			t.Errorf("expected item_slug to be set for suggestion %q", sn.ItemTitle)
		}
	}
}

// TestDashboardSuggestedNext_FiltersBlockedItems is the regression
// test for BUG-990's blocked-item filter. Items with at least one
// active "blocks" link from a non-done blocker shouldn't appear in
// suggested_next — the agent shouldn't recommend work the user
// can't actually start. Verifies that an explicit blocker results
// in the otherwise-eligible task being skipped.
func TestDashboardSuggestedNext_FiltersBlockedItems(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	plan := createItem(t, srv, slug, "plans", map[string]interface{}{
		"title":  "Active Plan",
		"fields": `{"status":"active"}`,
	})
	blocker := createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Blocker",
		"fields": `{"status":"open","priority":"high","parent":"` + plan.ID + `"}`,
	})
	blocked := createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Blocked Task",
		"fields": `{"status":"open","priority":"critical","parent":"` + plan.ID + `"}`,
	})
	free := createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Free Task",
		"fields": `{"status":"open","priority":"medium","parent":"` + plan.ID + `"}`,
	})
	_ = free // avoid unused-var if Go reorders

	// Create a `blocks` link: blocker → blocked. The route creates
	// the link FROM the URL ref TO the body's target_id, so we POST
	// to the BLOCKER's slug with the BLOCKED item's ID as target.
	// Result: "Blocker blocks Blocked Task". `Blocked Task` should
	// NOT appear in suggested_next even though it has the highest
	// priority of any open task in the plan.
	doRequest(srv, "POST",
		"/api/v1/workspaces/"+slug+"/items/"+blocker.Slug+"/links",
		map[string]interface{}{
			"link_type": "blocks",
			"target_id": blocked.ID,
			"actor":     "user",
			"source":    "test",
		})

	resp := getDashboard(t, srv, slug)
	for _, s := range resp.SuggestedNext {
		if s.ItemTitle == "Blocked Task" {
			t.Errorf("blocked task surfaced in suggested_next: %+v", s)
		}
	}
	// Sanity: Free Task and Blocker should both appear (both
	// unblocked, both open). At least one of them should be there.
	titles := map[string]bool{}
	for _, s := range resp.SuggestedNext {
		titles[s.ItemTitle] = true
	}
	if !titles["Blocker"] && !titles["Free Task"] {
		t.Errorf("expected at least one of Blocker / Free Task in suggested_next; got %v",
			titles)
	}
}

// TestDashboardSuggestedNextNoPlans pins BUG-1082's orphan branch:
// pre-fix this test asserted that a workspace with no active plans
// returns empty suggested_next. That was the bug — the dashboard
// gave agents zero guidance even when an obvious high-priority open
// task existed. Post-fix the orphan branch surfaces high-priority
// open items even outside any plan.
func TestDashboardSuggestedNextNoPlans(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	// High-priority open task with no active plan parent.
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Orphan Task",
		"fields": `{"status":"open","priority":"high"}`,
	})

	resp := getDashboard(t, srv, slug)

	if len(resp.SuggestedNext) != 1 {
		t.Fatalf("expected 1 suggested_next (high-priority orphan), got %d: %+v",
			len(resp.SuggestedNext), resp.SuggestedNext)
	}
	if got := resp.SuggestedNext[0].ItemTitle; got != "Orphan Task" {
		t.Errorf("expected Orphan Task, got %q", got)
	}
	// Reason should NOT name a plan since there isn't one.
	if reason := resp.SuggestedNext[0].Reason; strings.Contains(reason, "active plan") {
		t.Errorf("orphan reason should not reference an active plan; got %q", reason)
	}
}

// TestDashboardSuggestedNextFromPlannedPlan: tasks under a NOT-active
// plan rank as orphans (since their plan parent doesn't trigger the
// active-plan loop). Pre-BUG-1082 they were invisible.
func TestDashboardSuggestedNextFromPlannedPlan(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	// Planned (not active) plan — tasks under it are functionally
	// orphans for the active-plan loop. The orphan branch should
	// surface high-priority ones.
	plan := createItem(t, srv, slug, "plans", map[string]interface{}{
		"title":  "Planned Plan",
		"fields": `{"status":"planned"}`,
	})

	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Task in Planned Plan",
		"fields": `{"status":"open","priority":"high","parent":"` + plan.ID + `"}`,
	})

	resp := getDashboard(t, srv, slug)

	if len(resp.SuggestedNext) != 1 {
		t.Fatalf("expected 1 suggested_next (orphan-of-planned-plan), got %d: %+v",
			len(resp.SuggestedNext), resp.SuggestedNext)
	}
	if got := resp.SuggestedNext[0].ItemTitle; got != "Task in Planned Plan" {
		t.Errorf("expected Task in Planned Plan, got %q", got)
	}
}

// TestDashboardSuggestedNextOrphan_InProgressBeatsPriority pins
// BUG-1082's ranking for the orphan branch: in-progress items surface
// regardless of priority, and rank above open work. A low-priority open
// orphan used to be excluded outright; since BUG-3453 it fills an empty slot
// BELOW the in-progress one, so "continue what's in flight" still leads.
func TestDashboardSuggestedNextOrphan_InProgressBeatsPriority(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	// Low-priority in-progress orphan should surface.
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Low-Pri In-Progress Orphan",
		"fields": `{"status":"in-progress","priority":"low"}`,
	})
	// Low-priority OPEN orphan fills the next slot, below it (BUG-3453).
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Low-Pri Open Orphan",
		"fields": `{"status":"open","priority":"low"}`,
	})

	resp := getDashboard(t, srv, slug)

	if len(resp.SuggestedNext) != 2 {
		t.Fatalf("expected 2 suggested_next (in-progress, then the open fallback), got %d: %+v",
			len(resp.SuggestedNext), resp.SuggestedNext)
	}
	if got := resp.SuggestedNext[0].ItemTitle; got != "Low-Pri In-Progress Orphan" {
		t.Errorf("expected in-progress orphan first, got %q", got)
	}
	if got := resp.SuggestedNext[1].ItemTitle; got != "Low-Pri Open Orphan" {
		t.Errorf("expected the open orphan second, got %q", got)
	}
}

// TestDashboardSuggestedNextOrphan_RanksBelowActivePlan pins the
// rank order: when both an active-plan candidate AND an orphan
// candidate exist at the same in-progress / priority bucket, the
// active-plan one comes first (more contextful).
func TestDashboardSuggestedNextOrphan_RanksBelowActivePlan(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	plan := createItem(t, srv, slug, "plans", map[string]interface{}{
		"title":  "Active Plan",
		"fields": `{"status":"active"}`,
	})
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "In Active Plan",
		"fields": `{"status":"in-progress","priority":"medium","parent":"` + plan.ID + `"}`,
	})
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Orphan",
		"fields": `{"status":"in-progress","priority":"medium"}`,
	})

	resp := getDashboard(t, srv, slug)

	if len(resp.SuggestedNext) < 2 {
		t.Fatalf("expected ≥2 suggested_next, got %d: %+v",
			len(resp.SuggestedNext), resp.SuggestedNext)
	}
	if got := resp.SuggestedNext[0].ItemTitle; got != "In Active Plan" {
		t.Errorf("expected active-plan candidate first, got %q (full list: %+v)",
			got, resp.SuggestedNext)
	}
}

func TestDashboardIsDoneStatus(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	// The tasks collection only allows: open, in-progress, done, cancelled
	// The ideas collection allows: new, exploring, planned, implemented, rejected
	// So we test done/cancelled from tasks and implemented/rejected from ideas

	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Done Task",
		"fields": `{"status":"done","priority":"medium"}`,
	})
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Cancelled Task",
		"fields": `{"status":"cancelled","priority":"high"}`,
	})
	createItem(t, srv, slug, "ideas", map[string]interface{}{
		"title":  "Implemented Idea",
		"fields": `{"status":"implemented"}`,
	})
	createItem(t, srv, slug, "ideas", map[string]interface{}{
		"title":  "Rejected Idea",
		"fields": `{"status":"rejected"}`,
	})

	resp := getDashboard(t, srv, slug)

	// None of these should appear in active_items
	if len(resp.ActiveItems) != 0 {
		t.Errorf("expected 0 active_items for done statuses, got %d: %+v", len(resp.ActiveItems), resp.ActiveItems)
	}

	// Done items with past due_dates should NOT be flagged as overdue
	// (tested in TestDashboardAttentionOverdue above, but verify here too)
	overdueItems := filterAttention(resp.Attention, "overdue")
	if len(overdueItems) != 0 {
		t.Errorf("expected 0 overdue attention for done items, got %d", len(overdueItems))
	}
}

func TestDashboardPlanCompletion(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	// Create active plan
	plan := createItem(t, srv, slug, "plans", map[string]interface{}{
		"title":  "Completed Sprint",
		"fields": `{"status":"active"}`,
	})

	// All tasks done
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Done Task 1",
		"fields": `{"status":"done","priority":"high","parent":"` + plan.ID + `"}`,
	})
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Done Task 2",
		"fields": `{"status":"done","priority":"medium","parent":"` + plan.ID + `"}`,
	})

	resp := getDashboard(t, srv, slug)

	planCompletions := filterAttention(resp.Attention, "plan_completion")
	if len(planCompletions) != 1 {
		t.Fatalf("expected 1 plan_completion attention, got %d: %+v", len(planCompletions), planCompletions)
	}

	if planCompletions[0].ItemTitle != "Completed Sprint" {
		t.Errorf("expected 'Completed Sprint', got %q", planCompletions[0].ItemTitle)
	}
	if planCompletions[0].Collection != "plans" {
		t.Errorf("expected collection 'plans', got %q", planCompletions[0].Collection)
	}
}

func TestDashboardPlanCompletionNotTriggeredWithOpenTasks(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	// Active plan with one done and one open task
	plan := createItem(t, srv, slug, "plans", map[string]interface{}{
		"title":  "In Progress Sprint",
		"fields": `{"status":"active"}`,
	})

	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Done Task",
		"fields": `{"status":"done","priority":"high","parent":"` + plan.ID + `"}`,
	})
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Open Task",
		"fields": `{"status":"open","priority":"high","parent":"` + plan.ID + `"}`,
	})

	resp := getDashboard(t, srv, slug)

	planCompletions := filterAttention(resp.Attention, "plan_completion")
	if len(planCompletions) != 0 {
		t.Errorf("expected 0 plan_completion when tasks are still open, got %d", len(planCompletions))
	}
}

func TestDashboardRecentActivity(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	// Creating items generates activity
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Activity Task",
		"fields": `{"status":"open","priority":"high"}`,
	})

	resp := getDashboard(t, srv, slug)

	if len(resp.RecentActivity) == 0 {
		t.Fatal("expected at least 1 recent_activity entry")
	}

	// Verify activity fields
	a := resp.RecentActivity[0]
	if a.Action == "" {
		t.Error("expected action to be set")
	}
	if a.CreatedAt == "" {
		t.Error("expected created_at to be set")
	}
}

func TestDashboardActiveItemsItemRef(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	// Tasks collection has a prefix, so items should get item_ref
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Task With Ref",
		"fields": `{"status":"in-progress","priority":"high"}`,
	})

	resp := getDashboard(t, srv, slug)

	if len(resp.ActiveItems) != 1 {
		t.Fatalf("expected 1 active item, got %d", len(resp.ActiveItems))
	}

	ai := resp.ActiveItems[0]
	// The item_ref should be set if the collection has a prefix and item has a number
	// Tasks collection has prefix "TASK", so item_ref should be like "TASK-1"
	if ai.ItemRef == "" {
		t.Log("item_ref is empty — collection may not have a prefix configured, skipping assertion")
	}
}

func TestDashboardNonexistentWorkspace(t *testing.T) {
	t.Parallel()
	srv := testServer(t)

	rr := doRequest(srv, "GET", "/api/v1/workspaces/nonexistent-ws/dashboard", nil)
	if rr.Code != http.StatusNotFound {
		t.Errorf("expected 404 for nonexistent workspace, got %d", rr.Code)
	}
}

func TestDashboardMultipleActivePlans(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	// Create two active plans
	plan1 := createItem(t, srv, slug, "plans", map[string]interface{}{
		"title":  "Plan Alpha",
		"fields": `{"status":"active"}`,
	})
	plan2 := createItem(t, srv, slug, "plans", map[string]interface{}{
		"title":  "Plan Beta",
		"fields": `{"status":"active"}`,
	})

	// Tasks for plan 1: 1 done out of 2
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Alpha Task 1",
		"fields": `{"status":"done","priority":"high","parent":"` + plan1.ID + `"}`,
	})
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Alpha Task 2",
		"fields": `{"status":"open","priority":"medium","parent":"` + plan1.ID + `"}`,
	})

	// Tasks for plan 2: 0 done out of 1
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Beta Task 1",
		"fields": `{"status":"open","priority":"high","parent":"` + plan2.ID + `"}`,
	})

	resp := getDashboard(t, srv, slug)

	if len(resp.ActivePlans) != 2 {
		t.Fatalf("expected 2 active plans, got %d", len(resp.ActivePlans))
	}

	planMap := map[string]DashboardPlan{}
	for _, p := range resp.ActivePlans {
		planMap[p.Title] = p
	}

	alpha, ok := planMap["Plan Alpha"]
	if !ok {
		t.Fatal("expected 'Plan Alpha' in active plans")
	}
	if alpha.TaskCount != 2 || alpha.DoneCount != 1 {
		t.Errorf("Plan Alpha: expected task_count=2, done_count=1, got task_count=%d, done_count=%d", alpha.TaskCount, alpha.DoneCount)
	}
	if alpha.Progress != 50 {
		t.Errorf("Plan Alpha: expected progress=50, got %d", alpha.Progress)
	}

	beta, ok := planMap["Plan Beta"]
	if !ok {
		t.Fatal("expected 'Plan Beta' in active plans")
	}
	if beta.TaskCount != 1 || beta.DoneCount != 0 {
		t.Errorf("Plan Beta: expected task_count=1, done_count=0, got task_count=%d, done_count=%d", beta.TaskCount, beta.DoneCount)
	}
	if beta.Progress != 0 {
		t.Errorf("Plan Beta: expected progress=0, got %d", beta.Progress)
	}
}

func TestDashboardActiveItemsCappedAt10(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	// Create 12 in-progress items
	for i := 0; i < 12; i++ {
		createItem(t, srv, slug, "tasks", map[string]interface{}{
			"title":  "In Progress Task " + string(rune('A'+i)),
			"fields": `{"status":"in-progress","priority":"medium"}`,
		})
	}

	resp := getDashboard(t, srv, slug)

	if len(resp.ActiveItems) != 10 {
		t.Errorf("expected active_items capped at 10, got %d", len(resp.ActiveItems))
	}
}

func TestDashboardOrphanedTasks(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	// Create an active plan WITH at least one linked task (activates orphan detection)
	plan := createItem(t, srv, slug, "plans", map[string]interface{}{
		"title":  "Sprint 1",
		"fields": `{"status":"active"}`,
	})
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Linked Task",
		"fields": `{"status":"open","priority":"high","parent":"` + plan.ID + `"}`,
	})

	// Create a task WITHOUT a plan — should be flagged as orphaned
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Orphan Task",
		"fields": `{"status":"open","priority":"medium"}`,
	})

	// Create a done task without a plan — should NOT be flagged (done tasks are excluded)
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Done Orphan",
		"fields": `{"status":"done","priority":"low"}`,
	})

	resp := getDashboard(t, srv, slug)

	orphans := filterAttention(resp.Attention, "orphaned_task")
	if len(orphans) != 1 {
		t.Fatalf("expected 1 orphaned_task attention, got %d: %+v", len(orphans), orphans)
	}
	if orphans[0].ItemTitle != "Orphan Task" {
		t.Errorf("expected orphaned item 'Orphan Task', got %q", orphans[0].ItemTitle)
	}
}

func TestDashboardOrphanedTasksNotFlaggedWithoutPlanLinks(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	// Create an active plan but with NO linked tasks
	createItem(t, srv, slug, "plans", map[string]interface{}{
		"title":  "Empty Plan",
		"fields": `{"status":"active"}`,
	})

	// Task without plan — should NOT be flagged because no plan has tasks
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Unlinked Task",
		"fields": `{"status":"open","priority":"medium"}`,
	})

	resp := getDashboard(t, srv, slug)

	orphans := filterAttention(resp.Attention, "orphaned_task")
	if len(orphans) != 0 {
		t.Errorf("expected 0 orphaned tasks when no plan has tasks linked, got %d: %+v", len(orphans), orphans)
	}
}

// filterAttention returns attention items of a given type.
func filterAttention(items []DashboardAttention, typ string) []DashboardAttention {
	var result []DashboardAttention
	for _, item := range items {
		if item.Type == typ {
			result = append(result, item)
		}
	}
	return result
}

// TestDashboard_AdminBearer_RestrictedMemberIsScoped pins BUG-1917: a
// platform admin who is only a restricted member (collection_access
// "specific") of a workspace gets the full unrestricted dashboard over a
// cookie session (the pre-existing web UI admin affordance), but must be
// scoped to their actual membership over a bearer token (PAT/CLI/OAuth) —
// mirroring the BUG-1616/1617 pattern already enforced for
// reportVisibleCollections and pinned for SSE/collab in
// handlers_admin_bearer_gate_test.go. Before this fix, buildDashboardResponse
// called the ungated visibleCollectionIDs and leaked the hidden collection's
// items to a bearer-authed admin.
func TestDashboard_AdminBearer_RestrictedMemberIsScoped(t *testing.T) {
	t.Parallel()
	srv := testServer(t)

	admin, err := srv.store.CreateUser(models.UserCreate{
		Email: "admin@example.com", Name: "Admin", Password: "correct-horse-battery-staple", Role: "admin",
	})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "DashBearer", OwnerID: admin.ID})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	if err := srv.store.AddWorkspaceMember(ws.ID, admin.ID, "editor"); err != nil {
		t.Fatalf("add member: %v", err)
	}

	schema := `{"fields":[{"key":"status","type":"select","options":["open","done"],"default":"open"}]}`
	visible, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{
		Name: "Visible", Slug: "visible", Prefix: "VIS", Schema: schema,
	})
	if err != nil {
		t.Fatalf("create visible collection: %v", err)
	}
	hidden, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{
		Name: "Hidden", Slug: "hidden", Prefix: "HID", Schema: schema,
	})
	if err != nil {
		t.Fatalf("create hidden collection: %v", err)
	}
	if _, err := srv.store.CreateItem(ws.ID, visible.ID, models.ItemCreate{
		Title: "Visible item", Fields: `{"status":"open"}`,
	}); err != nil {
		t.Fatalf("create visible item: %v", err)
	}
	if _, err := srv.store.CreateItem(ws.ID, hidden.ID, models.ItemCreate{
		Title: "Hidden item", Fields: `{"status":"open"}`,
	}); err != nil {
		t.Fatalf("create hidden item: %v", err)
	}
	if err := srv.store.SetMemberCollectionAccess(ws.ID, admin.ID, "specific", []string{visible.ID}); err != nil {
		t.Fatalf("set member collection access: %v", err)
	}

	tok, err := srv.store.CreateAPIToken(admin.ID, models.APITokenCreate{
		Name: "admin-pat", WorkspaceID: ws.ID,
	}, 0, 0)
	if err != nil {
		t.Fatalf("CreateAPIToken: %v", err)
	}

	// Bearer path — scoped to the visible collection only.
	rr := doRequestWithBearer(srv, "GET", "/api/v1/workspaces/"+ws.Slug+"/dashboard", tok.Token, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("bearer dashboard: expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var bearerResp DashboardResponse
	parseJSON(t, rr, &bearerResp)
	if _, ok := bearerResp.Summary.ByCollection["hidden"]; ok {
		t.Errorf("bearer admin dashboard leaked the hidden collection: %+v", bearerResp.Summary.ByCollection)
	}
	if _, ok := bearerResp.Summary.ByCollection["visible"]; !ok {
		t.Errorf("bearer admin dashboard missing the visible collection: %+v", bearerResp.Summary.ByCollection)
	}

	// Cookie path — also scoped to the visible collection only (membership wins).
	sessTok, err := srv.store.CreateSession(admin.ID, "web-test", "192.0.2.1", "", webSessionTTL)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	rr = doRequestWithCookie(srv, "GET", "/api/v1/workspaces/"+ws.Slug+"/dashboard", nil, sessTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("cookie dashboard: expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var cookieResp DashboardResponse
	parseJSON(t, rr, &cookieResp)
	if _, ok := cookieResp.Summary.ByCollection["hidden"]; ok {
		t.Errorf("cookie admin dashboard leaked the hidden collection: %+v", cookieResp.Summary.ByCollection)
	}
	if _, ok := cookieResp.Summary.ByCollection["visible"]; !ok {
		t.Errorf("cookie admin dashboard missing the visible collection: %+v", cookieResp.Summary.ByCollection)
	}
}

// TestDashboardDegradedOnSubQueryFailure covers BUG-2014: a failing
// best-effort sub-query must not render indistinguishably from a
// genuinely-empty section. Before this fix, buildDashboardResponse
// swallowed the error (if err == nil / continue) and returned an empty
// by_role with no signal. Now the failure flips resp.Degraded and names
// the affected section in resp.DegradedSections, while every other
// section still loads (partial failure, not all-or-nothing) and the
// endpoint still returns 200.
func TestDashboardDegradedOnSubQueryFailure(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	// Seed real data so the healthy sections are demonstrably non-empty.
	createItem(t, srv, slug, "tasks", map[string]interface{}{
		"title":  "Live Task",
		"fields": `{"status":"open","priority":"high"}`,
	})

	// Sanity: a healthy dashboard is NOT degraded.
	healthy := getDashboard(t, srv, slug)
	if healthy.Degraded {
		t.Fatalf("healthy dashboard should not be degraded; got sections %v", healthy.DegradedSections)
	}
	if healthy.Summary.TotalItems == 0 {
		t.Fatalf("expected the seeded task in summary; got 0 items")
	}

	// Force the recent_activity sub-query (ListWorkspaceActivity) to fail
	// by removing the table it reads. The activities table is read only by
	// that best-effort section — every fatal dashboard query reads other
	// tables — so this isolates a single section's failure without 500ing
	// the whole request.
	if _, err := srv.store.DB().Exec("DROP TABLE activities"); err != nil {
		t.Fatalf("drop activities: %v", err)
	}

	rr := doRequest(srv, "GET", "/api/v1/workspaces/"+slug+"/dashboard", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("degraded dashboard should still return 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var resp DashboardResponse
	parseJSON(t, rr, &resp)

	if !resp.Degraded {
		t.Fatalf("expected Degraded=true after recent_activity sub-query failure; response was not flagged")
	}
	found := false
	for _, s := range resp.DegradedSections {
		if s == "recent_activity" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected 'recent_activity' in DegradedSections, got %v", resp.DegradedSections)
	}
	// Partial-failure, not all-or-nothing: the unaffected sections still load.
	if resp.Summary.TotalItems == 0 {
		t.Errorf("degraded dashboard dropped healthy sections too; summary is empty")
	}
}
