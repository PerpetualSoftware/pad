package store

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestAdminDailyCountsUpsertAdds(t *testing.T) {
	t.Parallel()
	s := testStore(t)

	day := "2026-12-15"
	if err := s.AddAdminDailyCounts([]AdminDailyCount{
		{Day: day, Metric: AdminMetricAgentRefused, Reason: AgentRefusalRateLimited, Count: 2},
		{Day: day, Metric: AdminMetricAgentSignup, Reason: "", Count: 1},
	}); err != nil {
		t.Fatalf("first AddAdminDailyCounts: %v", err)
	}
	if err := s.AddAdminDailyCounts([]AdminDailyCount{
		{Day: day, Metric: AdminMetricAgentRefused, Reason: AgentRefusalRateLimited, Count: 3},
		{Day: day, Metric: AdminMetricAgentSignup, Reason: "", Count: 4},
	}); err != nil {
		t.Fatalf("second AddAdminDailyCounts: %v", err)
	}

	var refusedCount, signupCount int
	if err := s.db.QueryRow(
		s.q(`SELECT count FROM admin_daily_counts WHERE day = ? AND metric = ? AND reason = ?`),
		day, AdminMetricAgentRefused, AgentRefusalRateLimited,
	).Scan(&refusedCount); err != nil {
		t.Fatalf("query refused count: %v", err)
	}
	if refusedCount != 5 {
		t.Errorf("refused count = %d, want 5", refusedCount)
	}
	if err := s.db.QueryRow(
		s.q(`SELECT count FROM admin_daily_counts WHERE day = ? AND metric = ? AND reason = ''`),
		day, AdminMetricAgentSignup,
	).Scan(&signupCount); err != nil {
		t.Fatalf("query signup count: %v", err)
	}
	if signupCount != 5 {
		t.Errorf("signup count = %d, want 5", signupCount)
	}
}

func TestAdminDailyCountsActiveUsersKeepsMax(t *testing.T) {
	t.Parallel()
	s := testStore(t)

	day := "2026-12-16"
	if err := s.AddAdminDailyCounts([]AdminDailyCount{
		{Day: day, Metric: AdminMetricActiveUsers, Count: 12},
	}); err != nil {
		t.Fatalf("initial active_users upsert: %v", err)
	}
	if err := s.AddAdminDailyCounts([]AdminDailyCount{
		{Day: day, Metric: AdminMetricActiveUsers, Count: 7},
	}); err != nil {
		t.Fatalf("lower active_users upsert: %v", err)
	}
	if err := s.AddAdminDailyCounts([]AdminDailyCount{
		{Day: day, Metric: AdminMetricActiveUsers, Count: 19},
	}); err != nil {
		t.Fatalf("higher active_users upsert: %v", err)
	}
	if err := s.AddAdminDailyCounts([]AdminDailyCount{
		{Day: day, Metric: AdminMetricActiveUsers, Count: 15},
	}); err != nil {
		t.Fatalf("second lower active_users upsert: %v", err)
	}

	var got int
	if err := s.db.QueryRow(
		s.q(`SELECT count FROM admin_daily_counts WHERE day = ? AND metric = ? AND reason = ''`),
		day, AdminMetricActiveUsers,
	).Scan(&got); err != nil {
		t.Fatalf("query active_users: %v", err)
	}
	if got != 19 {
		t.Errorf("active_users = %d, want 19", got)
	}
}

func TestAdminAnalyticsHumanSignupsExcludeUnclaimedAndApps(t *testing.T) {
	t.Parallel()
	s := testStore(t)

	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	day := "2026-12-19"
	ts := "2026-12-19T10:00:00Z"

	human := createTestUser(t, s, "human@analytics.test", "Human User", "password123456")
	if _, err := s.db.Exec(s.q(`UPDATE users SET created_at = ? WHERE id = ?`), ts, human.ID); err != nil {
		t.Fatalf("set human created_at: %v", err)
	}

	unclaimed, err := s.CreateUnclaimedUser("Bot Trial", now.Add(7*24*time.Hour))
	if err != nil {
		t.Fatalf("CreateUnclaimedUser: %v", err)
	}
	if _, err := s.db.Exec(s.q(`UPDATE users SET created_at = ? WHERE id = ?`), ts, unclaimed.ID); err != nil {
		t.Fatalf("set unclaimed created_at: %v", err)
	}

	appUser := createTestUser(t, s, "app-bot@analytics.test", "App Principal", "password123456")
	if _, err := s.db.Exec(s.q(`UPDATE users SET kind = 'app', created_at = ? WHERE id = ?`), ts, appUser.ID); err != nil {
		t.Fatalf("mark app user: %v", err)
	}

	got, err := s.AdminAnalytics(now, 7)
	if err != nil {
		t.Fatalf("AdminAnalytics: %v", err)
	}

	total := 0
	dayCount := 0
	for _, pt := range got.Signups.Human {
		total += pt.Count
		if pt.Date == day {
			dayCount = pt.Count
		}
	}
	if dayCount != 1 || total != 1 {
		t.Errorf("human signups: day(%s)=%d total=%d, want 1 and 1 (series=%+v)", day, dayCount, total, got.Signups.Human)
	}
}

func TestAdminAnalyticsUnclaimedLiveBuckets(t *testing.T) {
	t.Parallel()
	s := testStore(t)

	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	seedUnclaimed := func(name string, expiresAt time.Time, suffix string) {
		t.Helper()
		u, err := s.CreateUnclaimedUser(name, expiresAt)
		if err != nil {
			t.Fatalf("CreateUnclaimedUser(%s): %v", name, err)
		}
		ws, err := s.CreateWorkspace(models.WorkspaceCreate{Name: name + " WS", OwnerID: u.ID})
		if err != nil {
			t.Fatalf("CreateWorkspace(%s): %v", name, err)
		}
		if err := s.InsertAgentSignup(AgentSignup{
			UserID:         u.ID,
			WorkspaceID:    ws.ID,
			AgentName:      name,
			Template:       "startup",
			ClaimTokenHash: "tokhash-" + suffix,
			ClaimCodeHash:  "codehash-" + suffix,
			SignupNet:      "192.0.2.0/24",
			CreatedAt:      now.Add(-time.Hour),
			ExpiresAt:      expiresAt,
		}); err != nil {
			t.Fatalf("InsertAgentSignup(%s): %v", name, err)
		}
	}

	seedUnclaimed("Already Expired", now.Add(-2*time.Hour), "expired")
	seedUnclaimed("Half Day", now.Add(12*time.Hour), "halfday")
	seedUnclaimed("Three Days", now.Add(3*24*time.Hour), "threedays")
	seedUnclaimed("Twenty Days", now.Add(20*24*time.Hour), "twentydays")

	got, err := s.AdminAnalytics(now, 30)
	if err != nil {
		t.Fatalf("AdminAnalytics: %v", err)
	}

	b := got.Signups.UnclaimedLive
	// A row past expires_at waits for the sweep but is no longer a live
	// trial, so it is in no bucket and not in the total.
	if b.Total != 3 || b.ExpiresWithin1d != 1 || b.Within7d != 1 || b.Later != 1 {
		t.Errorf("unclaimed_live = %+v, want {Total:3 ExpiresWithin1d:1 Within7d:1 Later:1}", b)
	}
}

func TestAdminAnalyticsSurfaceSplit(t *testing.T) {
	t.Parallel()
	s := testStore(t)

	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	ts := now.Add(-2 * time.Hour).Format(time.RFC3339)

	u := createTestUser(t, s, "surface@analytics.test", "Surface User", "password123456")
	ws := createTestWorkspace(t, s, "Surface Workspace")

	seed := func(action, actor, source, ua string) {
		t.Helper()
		id, err := s.CreateActivity(models.Activity{
			WorkspaceID: ws.ID,
			Action:      action,
			Actor:       actor,
			Source:      source,
			UserID:      u.ID,
			UserAgent:   ua,
		})
		if err != nil {
			t.Fatalf("CreateActivity: %v", err)
		}
		if _, err := s.db.Exec(s.q(`UPDATE activities SET created_at = ? WHERE id = ?`), ts, id); err != nil {
			t.Fatalf("update created_at: %v", err)
		}
	}

	// Agent takes precedence over PadShell/ and cli.
	seed("created", "agent", "cli", "PadShell/1.0")
	// PadShell/ user agent takes precedence over source=cli and web.
	seed("updated", "user", "web", "Mozilla/5.0 PadShell/2.1 Mobile")
	seed("created", "user", "cli", "PadShell/2.1")
	// CLI without agent or PadShell/.
	seed("updated", "user", "cli", "pad-cli/1.0")
	// Plain web.
	seed("created", "user", "web", "Mozilla/5.0 Firefox/130.0")
	// Non-create/update actions must be excluded.
	seed("archived", "user", "web", "Mozilla/5.0")
	// Server-made writes (actor=system) are no surface and must be excluded
	// from the split, the items-created series and top workspaces.
	seed("updated", "system", "system", "")
	seed("created", "system", "system", "")

	got, err := s.AdminAnalytics(now, 7)
	if err != nil {
		t.Fatalf("AdminAnalytics: %v", err)
	}

	itemsCreated := 0
	for _, p := range got.Usage.ItemsCreated {
		itemsCreated += p.Count
	}
	if itemsCreated != 3 {
		t.Errorf("items_created total = %d, want 3 (system creates excluded)", itemsCreated)
	}
	if len(got.Usage.TopWorkspaces) != 1 || got.Usage.TopWorkspaces[0].Events != 5 {
		t.Errorf("top_workspaces = %+v, want one workspace with 5 events (system writes excluded)", got.Usage.TopWorkspaces)
	}

	want := map[string]int{
		"agent": 1,
		"app":   2,
		"cli":   1,
		"web":   1,
	}
	for k, w := range want {
		if got.Usage.BySurface[k] != w {
			t.Errorf("by_surface[%q] = %d, want %d (full=%+v)", k, got.Usage.BySurface[k], w, got.Usage.BySurface)
		}
	}
}

func TestAdminAnalyticsTopWorkspacesExcludesDeletedAndOrders(t *testing.T) {
	t.Parallel()
	s := testStore(t)

	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	ts := now.Add(-time.Hour).Format(time.RFC3339)

	ownerA := createTestUser(t, s, "owner-a@analytics.test", "Owner A", "password123456")
	ownerB := createTestUser(t, s, "owner-b@analytics.test", "Owner B", "password123456")

	wsHigh, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "High Activity Name", Slug: "ws-high", OwnerID: ownerA.ID})
	if err != nil {
		t.Fatalf("create wsHigh: %v", err)
	}
	wsTie1, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "Tie One Name", Slug: "ws-tie-1", OwnerID: ownerB.ID})
	if err != nil {
		t.Fatalf("create wsTie1: %v", err)
	}
	wsTie2, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "Tie Two Name", Slug: "ws-tie-2", OwnerID: ownerB.ID})
	if err != nil {
		t.Fatalf("create wsTie2: %v", err)
	}
	wsDeleted, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "Deleted Busy Name", Slug: "ws-deleted", OwnerID: ownerA.ID})
	if err != nil {
		t.Fatalf("create wsDeleted: %v", err)
	}

	addAct := func(wsID, action string) {
		t.Helper()
		id, err := s.CreateActivity(models.Activity{
			WorkspaceID: wsID,
			Action:      action,
			Actor:       "user",
			Source:      "web",
			UserID:      ownerA.ID,
		})
		if err != nil {
			t.Fatalf("CreateActivity: %v", err)
		}
		if _, err := s.db.Exec(s.q(`UPDATE activities SET created_at = ? WHERE id = ?`), ts, id); err != nil {
			t.Fatalf("update created_at: %v", err)
		}
	}

	// Deleted workspace has the most events but must be excluded.
	for range 5 {
		addAct(wsDeleted.ID, "created")
	}
	if err := s.DeleteWorkspace(wsDeleted.Slug); err != nil {
		t.Fatalf("DeleteWorkspace: %v", err)
	}

	// wsHigh: 3 events (2 created, 1 updated).
	addAct(wsHigh.ID, "created")
	addAct(wsHigh.ID, "created")
	addAct(wsHigh.ID, "updated")

	// wsTie1 and wsTie2: 2 events each (tie broken by workspace_id ASC).
	addAct(wsTie1.ID, "created")
	addAct(wsTie1.ID, "updated")
	addAct(wsTie2.ID, "updated")
	addAct(wsTie2.ID, "updated")

	got, err := s.AdminAnalytics(now, 30)
	if err != nil {
		t.Fatalf("AdminAnalytics: %v", err)
	}

	top := got.Usage.TopWorkspaces
	if len(top) != 3 {
		t.Fatalf("top_workspaces len = %d, want 3 (%+v)", len(top), top)
	}
	if top[0].WorkspaceID != wsHigh.ID || top[0].Slug != "ws-high" || top[0].OwnerUsername != ownerA.Username || top[0].Events != 3 || top[0].ItemsCreated != 2 {
		t.Errorf("top[0] = %+v, want wsHigh (events=3, items_created=2)", top[0])
	}

	firstTie, secondTie := wsTie1, wsTie2
	if firstTie.ID > secondTie.ID {
		firstTie, secondTie = wsTie2, wsTie1
	}
	if top[1].WorkspaceID != firstTie.ID || top[2].WorkspaceID != secondTie.ID {
		t.Errorf("tie order = [%s, %s], want [%s, %s]", top[1].WorkspaceID, top[2].WorkspaceID, firstTie.ID, secondTie.ID)
	}
	for _, row := range top {
		if row.WorkspaceID == wsDeleted.ID {
			t.Errorf("soft-deleted workspace %s appeared in top_workspaces", wsDeleted.ID)
		}
	}
}

func TestAdminAnalyticsRecordingSinceIsFirstActiveUsersRow(t *testing.T) {
	t.Parallel()
	s := testStore(t)

	// A backfilled signup and a refusal predate the first recorder flush, and a
	// recorded day with zero active users still counts as recorded.
	if err := s.AddAdminDailyCounts([]AdminDailyCount{
		{Day: "2026-12-01", Metric: AdminMetricAgentSignup, Count: 3},
		{Day: "2026-12-05", Metric: AdminMetricAgentRefused, Reason: AgentRefusalRateLimited, Count: 1},
		{Day: "2026-12-10", Metric: AdminMetricActiveUsers, Count: 0},
		{Day: "2026-12-12", Metric: AdminMetricActiveUsers, Count: 4},
	}); err != nil {
		t.Fatalf("AddAdminDailyCounts: %v", err)
	}

	got, err := s.AdminAnalytics(time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC), 30)
	if err != nil {
		t.Fatalf("AdminAnalytics: %v", err)
	}
	if got.Signups.HistorySince == nil || *got.Signups.HistorySince != "2026-12-01" {
		t.Errorf("history_since = %v, want 2026-12-01", got.Signups.HistorySince)
	}
	if got.Signups.RecordingSince == nil || *got.Signups.RecordingSince != "2026-12-10" {
		t.Errorf("recording_since = %v, want 2026-12-10", got.Signups.RecordingSince)
	}
}

func TestAdminAnalyticsSeriesZeroFilled(t *testing.T) {
	t.Parallel()
	s := testStore(t)

	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	got, err := s.AdminAnalytics(now, 7)
	if err != nil {
		t.Fatalf("AdminAnalytics on empty store: %v", err)
	}

	if got.WindowDays != 7 {
		t.Errorf("window_days = %d, want 7", got.WindowDays)
	}
	if got.Signups.HistorySince != nil {
		t.Errorf("history_since = %v, want nil", *got.Signups.HistorySince)
	}
	if got.Signups.RecordingSince != nil {
		t.Errorf("recording_since = %v, want nil", *got.Signups.RecordingSince)
	}

	checkSeries := func(name string, pts []models.AdminDailyPoint) {
		t.Helper()
		if len(pts) != 7 {
			t.Fatalf("%s len = %d, want 7", name, len(pts))
		}
		if pts[0].Date != "2026-12-14" || pts[6].Date != "2026-12-20" {
			t.Errorf("%s dates = [%s .. %s], want [2026-12-14 .. 2026-12-20]", name, pts[0].Date, pts[6].Date)
		}
		for _, pt := range pts {
			if pt.Count != 0 {
				t.Errorf("%s[%s] = %d, want 0", name, pt.Date, pt.Count)
			}
		}
	}
	checkSeries("signups.human", got.Signups.Human)
	checkSeries("signups.agent", got.Signups.Agent)
	checkSeries("signups.claimed", got.Signups.Claimed)
	checkSeries("signups.expired", got.Signups.Expired)
	checkSeries("active.dau_series", got.Active.DAUSeries)
	checkSeries("usage.workspaces_created", got.Usage.WorkspacesCreated)
	checkSeries("usage.items_created", got.Usage.ItemsCreated)

	if got.Signups.Refusals.Series == nil {
		t.Errorf("signups.refusals.series is nil, want []")
	}
	if got.Usage.TopWorkspaces == nil {
		t.Errorf("usage.top_workspaces is nil, want []")
	}

	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal analytics: %v", err)
	}
	body := string(raw)
	if !strings.Contains(body, `"series":[]`) {
		t.Errorf("expected refusals.series to marshal as [], got %s", body)
	}
	if !strings.Contains(body, `"top_workspaces":[]`) {
		t.Errorf("expected top_workspaces to marshal as [], got %s", body)
	}
	if !strings.Contains(body, `"history_since":null`) {
		t.Errorf("expected history_since to marshal as null, got %s", body)
	}
	for _, reason := range AgentRefusalReasons {
		if _, ok := got.Signups.Refusals.Totals[reason]; !ok {
			t.Errorf("refusals.totals missing key %q", reason)
		}
	}
	for _, surface := range []string{"web", "app", "cli", "agent"} {
		if _, ok := got.Usage.BySurface[surface]; !ok {
			t.Errorf("by_surface missing key %q", surface)
		}
	}
}

func TestAdminDailyCountsBackfill(t *testing.T) {
	t.Parallel()
	s := testStore(t)

	day1 := "2026-12-10"
	day2 := "2026-12-11"

	seedAct := func(action, meta, ts string) {
		t.Helper()
		id, err := s.CreateActivity(models.Activity{
			Action:   action,
			Actor:    "system",
			Source:   "system",
			Metadata: meta,
		})
		if err != nil {
			t.Fatalf("CreateActivity(%s): %v", action, err)
		}
		if _, err := s.db.Exec(s.q(`UPDATE activities SET created_at = ? WHERE id = ?`), ts, id); err != nil {
			t.Fatalf("update created_at: %v", err)
		}
	}

	// Agent signups on day1 (2) and non-agent register on day1 (must be ignored).
	seedAct(models.ActionRegister, `{"method":"agent"}`, day1+"T01:00:00Z")
	seedAct(models.ActionRegister, `{"method":"agent"}`, day1+"T23:59:59Z")
	seedAct(models.ActionRegister, `{"method":"email"}`, day1+"T12:00:00Z")
	// Claim on day1 (1) and day2 (1).
	seedAct(models.ActionAgentSignupClaimed, `{"via":"link"}`, day1+"T15:00:00Z")
	seedAct(models.ActionAgentSignupClaimed, `{"via":"code"}`, day2+"T09:00:00Z")
	// Expiry on day2 (2).
	seedAct(models.ActionAgentSignupExpired, `{"deleted_user_id":"u1"}`, day2+"T10:00:00Z")
	seedAct(models.ActionAgentSignupExpired, `{"deleted_user_id":"u2"}`, day2+"T11:00:00Z")

	if _, err := s.db.Exec(`DELETE FROM admin_daily_counts`); err != nil {
		t.Fatalf("clear admin_daily_counts: %v", err)
	}

	fsys, path := migrationsFS, "migrations/214_admin_daily_counts.sql"
	if s.dialect.Driver() == DriverPostgres {
		fsys, path = pgMigrationsFS, "pgmigrations/167_admin_daily_counts.sql"
	}
	sqlBytes, err := fsys.ReadFile(path)
	if err != nil {
		t.Fatalf("read migration %s: %v", path, err)
	}
	if err := execMulti(s.db, string(sqlBytes)); err != nil {
		t.Fatalf("run migration %s: %v", path, err)
	}

	expect := func(day, metric string, want int) {
		t.Helper()
		var got int
		if err := s.db.QueryRow(
			s.q(`SELECT count FROM admin_daily_counts WHERE day = ? AND metric = ? AND reason = ''`),
			day, metric,
		).Scan(&got); err != nil {
			t.Fatalf("query (%s, %s): %v", day, metric, err)
		}
		if got != want {
			t.Errorf("backfill (%s, %s) = %d, want %d", day, metric, got, want)
		}
	}

	expect(day1, AdminMetricAgentSignup, 2)
	expect(day1, AdminMetricAgentClaimed, 1)
	expect(day2, AdminMetricAgentClaimed, 1)
	expect(day2, AdminMetricAgentExpired, 2)
}

func TestAdminAnalyticsActiveUsersMCPAndPlans(t *testing.T) {
	t.Parallel()
	s := testStore(t)

	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	// New active user (created 2 days ago, active 2 hours ago, pro plan).
	uNew := createTestUser(t, s, "new-active@analytics.test", "New Active", "password123456")
	if _, err := s.db.Exec(
		s.q(`UPDATE users SET plan = 'pro', created_at = ?, last_active_at = ? WHERE id = ?`),
		now.Add(-48*time.Hour).Format(time.RFC3339),
		now.Add(-2*time.Hour).Format(time.RFC3339),
		uNew.ID,
	); err != nil {
		t.Fatalf("update uNew: %v", err)
	}

	// Returning active user (created 60 days ago, active 3 days ago, free plan).
	uRet := createTestUser(t, s, "ret-active@analytics.test", "Returning Active", "password123456")
	if _, err := s.db.Exec(
		s.q(`UPDATE users SET plan = 'free', created_at = ?, last_active_at = ? WHERE id = ?`),
		now.Add(-60*24*time.Hour).Format(time.RFC3339),
		now.Add(-3*24*time.Hour).Format(time.RFC3339),
		uRet.ID,
	); err != nil {
		t.Fatalf("update uRet: %v", err)
	}

	// Monthly-only returning user (created 60 days ago, active 20 days ago).
	uMAU := createTestUser(t, s, "mau-only@analytics.test", "MAU Only", "password123456")
	if _, err := s.db.Exec(
		s.q(`UPDATE users SET plan = 'free', created_at = ?, last_active_at = ? WHERE id = ?`),
		now.Add(-60*24*time.Hour).Format(time.RFC3339),
		now.Add(-20*24*time.Hour).Format(time.RFC3339),
		uMAU.ID,
	); err != nil {
		t.Fatalf("update uMAU: %v", err)
	}

	// Disabled user active 1 hour ago must be excluded from active counts.
	uDis := createTestUser(t, s, "disabled@analytics.test", "Disabled User", "password123456")
	if _, err := s.db.Exec(
		s.q(`UPDATE users SET disabled_at = ?, last_active_at = ? WHERE id = ?`),
		now.Add(-30*time.Minute).Format(time.RFC3339),
		now.Add(-time.Hour).Format(time.RFC3339),
		uDis.ID,
	); err != nil {
		t.Fatalf("update uDis: %v", err)
	}

	// Seed an in-window MCP audit row and an out-of-window MCP audit row.
	if _, err := s.db.Exec(
		s.q(`INSERT INTO mcp_audit_log (id, timestamp, user_id, token_kind, token_ref, tool_name, args_hash, result_status, latency_ms, request_id) VALUES (?, ?, ?, 'pat', 'tok-1', 'pad_meta', '', 'ok', 5, 'req-1')`),
		"mcp-in", now.Add(-time.Hour).Format(time.RFC3339), uNew.ID,
	); err != nil {
		t.Fatalf("insert in-window mcp_audit_log: %v", err)
	}
	if _, err := s.db.Exec(
		s.q(`INSERT INTO mcp_audit_log (id, timestamp, user_id, token_kind, token_ref, tool_name, args_hash, result_status, latency_ms, request_id) VALUES (?, ?, ?, 'pat', 'tok-1', 'pad_meta', '', 'ok', 5, 'req-2')`),
		"mcp-out", now.Add(-45*24*time.Hour).Format(time.RFC3339), uNew.ID,
	); err != nil {
		t.Fatalf("insert out-of-window mcp_audit_log: %v", err)
	}

	todayMidnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	activeToday, err := s.CountActiveHumansSince(todayMidnight)
	if err != nil {
		t.Fatalf("CountActiveHumansSince: %v", err)
	}
	if activeToday != 1 {
		t.Errorf("CountActiveHumansSince(today) = %d, want 1", activeToday)
	}

	got, err := s.AdminAnalytics(now, 7)
	if err != nil {
		t.Fatalf("AdminAnalytics(7): %v", err)
	}
	if got.Active.DAU != 1 || got.Active.WAU != 2 || got.Active.MAU != 3 {
		t.Errorf("active DAU/WAU/MAU = %d/%d/%d, want 1/2/3", got.Active.DAU, got.Active.WAU, got.Active.MAU)
	}
	if got.Active.NewActive != 1 || got.Active.ReturningActive != 1 {
		t.Errorf("active new/returning (7d) = %d/%d, want 1/1", got.Active.NewActive, got.Active.ReturningActive)
	}
	if got.Usage.MCPCalls != 1 {
		t.Errorf("mcp_calls = %d, want 1", got.Usage.MCPCalls)
	}
	if got.Plans.ByPlan["pro"] != 1 {
		t.Errorf("plans.by_plan[pro] = %d, want 1 (full=%+v)", got.Plans.ByPlan["pro"], got.Plans.ByPlan)
	}
}
