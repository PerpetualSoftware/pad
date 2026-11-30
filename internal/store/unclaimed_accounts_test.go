package store

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// newUnclaimedFixture makes an unclaimed user that owns one workspace, a
// pinned token and its agent_signups row, the shape the signup endpoint
// leaves behind.
func newUnclaimedFixture(t *testing.T, s *Store) (*models.User, *models.Workspace) {
	t.Helper()
	until := time.Now().UTC().Add(7 * 24 * time.Hour)
	u, err := s.CreateUnclaimedUser("Test Agent", until)
	if err != nil {
		t.Fatalf("CreateUnclaimedUser: %v", err)
	}
	ws, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "Agent WS", OwnerID: u.ID})
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	if err := s.AddWorkspaceMember(ws.ID, u.ID, "owner"); err != nil {
		t.Fatalf("AddWorkspaceMember: %v", err)
	}
	if _, err := s.CreateAPIToken(u.ID, models.APITokenCreate{Name: "Agent signup", WorkspaceID: ws.ID}, 0, 0,
		WithTokenExpiresAt(until)); err != nil {
		t.Fatalf("CreateAPIToken: %v", err)
	}
	if err := s.InsertAgentSignup(AgentSignup{
		UserID: u.ID, WorkspaceID: ws.ID, AgentName: "Test Agent", Template: "startup",
		ClaimTokenHash: strings.Repeat("a", 64) + u.ID, ClaimCodeHash: strings.Repeat("b", 64) + u.ID,
		SignupNet: "192.0.2.0/24", UserAgent: "test-agent/1.0",
		CreatedAt: time.Now().UTC(), ExpiresAt: until,
	}); err != nil {
		t.Fatalf("InsertAgentSignup: %v", err)
	}
	return u, ws
}

func TestCreateUnclaimedUser_Shape(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	until := time.Now().UTC().Add(7 * 24 * time.Hour).Truncate(time.Second)
	u, err := s.CreateUnclaimedUser("Claude", until)
	if err != nil {
		t.Fatal(err)
	}
	if !u.IsUnclaimed() {
		t.Fatalf("IsUnclaimed() = false, UnclaimedUntil %q", u.UnclaimedUntil)
	}
	if got, _ := time.Parse(time.RFC3339, u.UnclaimedUntil); !got.Equal(until) {
		t.Fatalf("UnclaimedUntil = %q, want %s", u.UnclaimedUntil, until.Format(time.RFC3339))
	}
	if !strings.HasSuffix(u.Email, "@"+models.UnclaimedEmailDomain) || !strings.HasPrefix(u.Email, "agent+") {
		t.Fatalf("email = %q, want agent+<id>@%s", u.Email, models.UnclaimedEmailDomain)
	}
	if !strings.HasPrefix(u.Username, "agent-") || len(u.Username) != len("agent-")+6 {
		t.Fatalf("username = %q, want agent- plus 6 characters", u.Username)
	}
	if u.PasswordSet || u.HasPassword() {
		t.Fatal("an unclaimed account has a usable password")
	}
	if u.IsEmailVerified() {
		t.Fatal("an unclaimed account is verified")
	}
	if u.Plan != "unclaimed" || u.Kind != models.UserKindHuman || u.Role != "member" {
		t.Fatalf("plan/kind/role = %q/%q/%q", u.Plan, u.Kind, u.Role)
	}
	if u.Name != "Claude" {
		t.Fatalf("name = %q", u.Name)
	}
	// The ordinary doors still refuse the domain the unclaimed door uses.
	if _, err := s.CreateUser(models.UserCreate{Email: "x@" + models.UnclaimedEmailDomain, Password: "correct-horse-battery"}); !errors.Is(err, ErrReservedAppEmail) {
		t.Fatalf("CreateUser at the unclaimed domain: %v, want ErrReservedAppEmail", err)
	}
}

func TestReservedDomain_StoreDoorsRefused(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	owner, err := s.CreateUser(models.UserCreate{Email: "owner@example.com", Password: "correct-horse-battery"})
	if err != nil {
		t.Fatal(err)
	}
	ws, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "W", OwnerID: owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, addr := range []string{
		"agent+x@unclaimed.pad.invalid",
		" Agent+X@UNCLAIMED.pad.invalid ",
		"app+x@apps.pad.invalid",
	} {
		if _, err := s.CreateUser(models.UserCreate{Email: addr, Password: "correct-horse-battery"}); !errors.Is(err, ErrReservedAppEmail) {
			t.Errorf("CreateUser(%q): %v", addr, err)
		}
		if _, err := s.CreateOAuthUser(addr, "N", ""); !errors.Is(err, ErrReservedAppEmail) {
			t.Errorf("CreateOAuthUser(%q): %v", addr, err)
		}
		if _, err := s.CreateInvitation(ws.ID, addr, "editor", owner.ID); !errors.Is(err, ErrReservedAppEmail) {
			t.Errorf("CreateInvitation(%q): %v", addr, err)
		}
	}
}

func TestUnclaimed_NoSession_Store(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u, _ := newUnclaimedFixture(t, s)
	if _, err := s.CreateSession(u.ID, "web", "192.0.2.1", "", time.Hour); !errors.Is(err, ErrAccountUnclaimed) {
		t.Fatalf("CreateSession: %v, want ErrAccountUnclaimed", err)
	}
	if _, err := s.CreateSessionFenced(u.ID, u.CredentialEpoch, "cli", "192.0.2.1", "", time.Hour, time.Time{}, time.Time{}); !errors.Is(err, ErrAccountUnclaimed) {
		t.Fatalf("CreateSessionFenced: %v, want ErrAccountUnclaimed", err)
	}
	var n int
	if err := s.db.QueryRow(s.q(`SELECT COUNT(*) FROM sessions WHERE user_id = ?`), u.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d session rows for an unclaimed user", n)
	}
}

func TestSetUserPlan_RefusesUnclaimed_Store(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u, _ := newUnclaimedFixture(t, s)
	for _, w := range []PlanWrite{
		{Plan: "pro", Source: PlanSourceStripe},
		{Plan: "pro", Source: PlanSourceManual, Force: true},
	} {
		if _, err := s.SetUserPlan(u.ID, w); !errors.Is(err, ErrAccountUnclaimed) {
			t.Fatalf("SetUserPlan(%+v): %v, want ErrAccountUnclaimed", w, err)
		}
	}
	got, err := s.GetUser(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Plan != "unclaimed" {
		t.Fatalf("plan = %q after refused writes", got.Plan)
	}
}

func TestDeleteAccount_RemovesAgentSignupsRow(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u, _ := newUnclaimedFixture(t, s)
	if err := s.DeleteAccountAtomic(u.ID); err != nil {
		t.Fatalf("DeleteAccountAtomic: %v", err)
	}
	for _, q := range []string{
		`SELECT COUNT(*) FROM agent_signups WHERE user_id = ?`,
		`SELECT COUNT(*) FROM api_tokens WHERE user_id = ?`,
		`SELECT COUNT(*) FROM users WHERE id = ?`,
	} {
		var n int
		if err := s.db.QueryRow(s.q(q), u.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("%s: %d rows left", q, n)
		}
	}
}

func TestAgentSignupCounts(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	newUnclaimedFixture(t, s)
	newUnclaimedFixture(t, s)
	hourAgo := time.Now().UTC().Add(-time.Hour)
	n, err := s.CountAgentSignupsFromNetSince("192.0.2.0/24", hourAgo)
	if err != nil || n != 2 {
		t.Fatalf("CountAgentSignupsFromNetSince = %d, %v; want 2", n, err)
	}
	if n, err := s.CountAgentSignupsFromNetSince("198.51.100.0/24", hourAgo); err != nil || n != 0 {
		t.Fatalf("other net = %d, %v; want 0", n, err)
	}
	if n, err := s.CountAgentSignupsSince(hourAgo); err != nil || n != 2 {
		t.Fatalf("CountAgentSignupsSince = %d, %v; want 2", n, err)
	}
	if n, err := s.CountAgentSignupsSince(time.Now().UTC().Add(time.Minute)); err != nil || n != 0 {
		t.Fatalf("CountAgentSignupsSince(future) = %d, %v; want 0", n, err)
	}
}

func TestUnclaimedLimits_Resolved(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u, ws := newUnclaimedFixture(t, s)
	want := map[string]int{"items_per_workspace": 250, "members_per_workspace": 1, "webhooks": 0}
	for feature, limit := range want {
		res, err := s.CheckLimit(ws.ID, feature)
		if err != nil {
			t.Fatal(err)
		}
		if res.Limit != limit || res.Plan != "unclaimed" {
			t.Errorf("%s: limit %d plan %q, want %d unclaimed", feature, res.Limit, res.Plan, limit)
		}
	}
	for feature, limit := range map[string]int{"workspaces": 1, "api_tokens": 1} {
		res, err := s.CheckUserLimit(u.ID, feature)
		if err != nil {
			t.Fatal(err)
		}
		if res.Limit != limit || res.Allowed {
			t.Errorf("%s: limit %d allowed %v, want %d and refused (one already held)", feature, res.Limit, res.Allowed, limit)
		}
	}
	if lim, err := s.WorkspaceStorageLimit(ws.ID); err != nil || lim != 10485760 {
		t.Errorf("WorkspaceStorageLimit = %d, %v; want 10485760", lim, err)
	}
	if err := s.SeedPlanLimits(); err != nil {
		t.Fatal(err)
	}
	if v, err := s.GetPlatformSetting("plan_limits_unclaimed_items_per_workspace"); err != nil || v != "250" {
		t.Errorf("seeded plan_limits_unclaimed_items_per_workspace = %q, %v", v, err)
	}
}

// TestUnclaimed_NoDecisionJobsEnqueued pins that no typed-decision
// evaluation is owed for a write in a workspace an unclaimed account owns
// (item create, item update, comment): nothing spends provider calls before
// a person has claimed the account. The control, a claimed owner, enqueues
// for the same writes.
func TestUnclaimed_NoDecisionJobsEnqueued(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	s.SetDecisionSetResolver(func(string) []string { return []string{"triage"} })
	agent, ws := newUnclaimedFixture(t, s)
	owner, err := s.CreateUser(models.UserCreate{Email: "human@example.com", Password: "correct-horse-battery"})
	if err != nil {
		t.Fatal(err)
	}
	humanWS, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "Human", OwnerID: owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	count := func(wsID string) int {
		t.Helper()
		var n int
		if err := s.db.QueryRow(s.q(`SELECT COUNT(*) FROM decision_jobs WHERE workspace_id = ?`), wsID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// clearJobs empties the queue between steps, so each write is judged
	// on its own enqueue.
	clearJobs := func(wsID string) {
		t.Helper()
		if _, err := s.db.Exec(s.q(`DELETE FROM decision_jobs WHERE workspace_id = ?`), wsID); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name   string
		ws     *models.Workspace
		author string
		want   bool
	}{
		{"unclaimed owner", ws, agent.ID, false},
		{"claimed owner (control)", humanWS, owner.ID, true},
	} {
		coll, err := s.CreateCollection(c.ws.ID, models.CollectionCreate{Name: "Tasks", Schema: `{"fields":[]}`})
		if err != nil {
			t.Fatal(err)
		}
		item, err := s.CreateItem(c.ws.ID, coll.ID, models.ItemCreate{Title: "x"})
		if err != nil {
			t.Fatal(err)
		}
		if got := count(c.ws.ID) > 0; got != c.want {
			t.Errorf("%s: item create enqueued=%v, want %v", c.name, got, c.want)
		}
		clearJobs(c.ws.ID)
		title := "y"
		if _, err := s.UpdateItem(item.ID, models.ItemUpdate{Title: &title}); err != nil {
			t.Fatal(err)
		}
		if got := count(c.ws.ID) > 0; got != c.want {
			t.Errorf("%s: item update enqueued=%v, want %v", c.name, got, c.want)
		}
		clearJobs(c.ws.ID)
		if _, err := s.CreateComment(c.ws.ID, item.ID, c.author, models.CommentCreate{Body: "a comment", CreatedBy: "user"}); err != nil {
			t.Fatal(err)
		}
		if got := count(c.ws.ID) > 0; got != c.want {
			t.Errorf("%s: comment enqueued=%v, want %v", c.name, got, c.want)
		}
	}
}

// TestUnclaimedSchema_AgentSignups reads the migrated schema on whichever
// dialect the suite runs on.
func TestUnclaimedSchema_AgentSignups(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	wantCols := []string{"user_id", "workspace_id", "agent_name", "template", "claim_token_hash", "claim_code_hash",
		"signup_net", "user_agent", "created_at", "expires_at"}
	cols := map[string]bool{}
	var colQ string
	if s.dialect.Driver() == DriverPostgres {
		colQ = `SELECT column_name FROM information_schema.columns WHERE table_name = 'agent_signups'`
	} else {
		colQ = `SELECT name FROM pragma_table_info('agent_signups')`
	}
	rows, err := s.db.Query(colQ)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		cols[c] = true
	}
	rows.Close()
	for _, c := range wantCols {
		if !cols[c] {
			t.Errorf("agent_signups has no column %s", c)
		}
	}
	if len(cols) != len(wantCols) {
		t.Errorf("agent_signups has %d columns, want %d: %v", len(cols), len(wantCols), cols)
	}

	// users.unclaimed_until exists.
	if _, err := s.db.Exec(s.q(`UPDATE users SET unclaimed_until = NULL WHERE id = ?`), "none"); err != nil {
		t.Fatalf("users.unclaimed_until: %v", err)
	}

	// Both FKs cascade.
	type fk struct{ table, onDelete string }
	var fks []fk
	if s.dialect.Driver() == DriverPostgres {
		rows, err = s.db.Query(`SELECT confrelid::regclass::text, confdeltype FROM pg_constraint
			WHERE contype = 'f' AND conrelid = 'agent_signups'::regclass`)
	} else {
		rows, err = s.db.Query(`SELECT "table", on_delete FROM pragma_foreign_key_list('agent_signups')`)
	}
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var f fk
		if err := rows.Scan(&f.table, &f.onDelete); err != nil {
			t.Fatal(err)
		}
		fks = append(fks, f)
	}
	rows.Close()
	seen := map[string]bool{}
	for _, f := range fks {
		if f.onDelete != "CASCADE" && f.onDelete != "c" {
			t.Errorf("FK to %s is ON DELETE %s, want CASCADE", f.table, f.onDelete)
		}
		seen[f.table] = true
	}
	if !seen["users"] || !seen["workspaces"] || len(fks) != 2 {
		t.Errorf("FKs = %+v, want one to users and one to workspaces", fks)
	}

	// Both hashes are UNIQUE; the indexes exist.
	u, ws := newUnclaimedFixture(t, s)
	other, err := s.CreateUnclaimedUser("Other", time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, dup := range []AgentSignup{
		{ClaimTokenHash: strings.Repeat("a", 64) + u.ID, ClaimCodeHash: "fresh-code"},
		{ClaimTokenHash: "fresh-token", ClaimCodeHash: strings.Repeat("b", 64) + u.ID},
	} {
		dup.UserID, dup.WorkspaceID, dup.AgentName, dup.Template, dup.SignupNet = other.ID, ws.ID, "x", "startup", "n"
		dup.CreatedAt, dup.ExpiresAt = time.Now(), time.Now()
		if err := s.InsertAgentSignup(dup); err == nil {
			t.Errorf("a duplicate hash was accepted: %+v", dup)
		}
	}
	var idxQ string
	if s.dialect.Driver() == DriverPostgres {
		idxQ = `SELECT indexname FROM pg_indexes WHERE tablename IN ('agent_signups', 'users')`
	} else {
		idxQ = `SELECT name FROM sqlite_master WHERE type = 'index' AND tbl_name IN ('agent_signups', 'users')`
	}
	idx := map[string]bool{}
	rows, err = s.db.Query(idxQ)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		idx[n] = true
	}
	rows.Close()
	for _, n := range []string{"idx_agent_signups_net_created", "idx_agent_signups_created", "idx_users_unclaimed_until"} {
		if !idx[n] {
			t.Errorf("index %s missing", n)
		}
	}
}
