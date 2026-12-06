package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/PerpetualSoftware/pad/internal/collections"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

type claimFixture struct {
	s             *Store
	prov, claimer *models.User
	ws            *models.Workspace
	token         *models.APITokenWithSecret
	hash, code    string
}

func newClaimFixture(t *testing.T, s *Store) claimFixture {
	t.Helper()
	until := time.Now().UTC().Add(7 * 24 * time.Hour)
	prov, err := s.CreateUnclaimedUser("Test Agent", until)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "Agent space", OwnerID: prov.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddWorkspaceMember(ws.ID, prov.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	if err := s.SeedCollectionsFromTemplate(ws.ID, "startup"); err != nil {
		t.Fatal(err)
	}
	token, err := s.CreateAPIToken(prov.ID, models.APITokenCreate{Name: "Agent signup", WorkspaceID: ws.ID}, 0, 0, WithTokenExpiresAt(until))
	if err != nil {
		t.Fatal(err)
	}
	f := claimFixture{s: s, prov: prov, ws: ws, token: token, hash: "token-" + prov.ID, code: "code-" + prov.ID}
	if err := s.InsertAgentSignup(AgentSignup{UserID: prov.ID, WorkspaceID: ws.ID, AgentName: "Test Agent", Template: "startup", ClaimTokenHash: f.hash, ClaimCodeHash: f.code, CreatedAt: time.Now().UTC(), ExpiresAt: until}); err != nil {
		t.Fatal(err)
	}
	f.claimer = createTestUser(t, s, prov.ID+"@example.test", "Claimer", "correct-horse-battery")
	f.exec(t, `UPDATE users SET email_verified_at = ?, plan = 'free' WHERE id = ?`, now(), f.claimer.ID)
	return f
}
func (f claimFixture) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := f.s.db.Exec(f.s.q(q), args...); err != nil {
		t.Fatal(err)
	}
}
func (f claimFixture) input() AgentClaimInput {
	return AgentClaimInput{SecretHash: f.hash, ClaimerID: f.claimer.ID, ClaimerEpoch: f.claimer.CredentialEpoch, Keep: true}
}
func (f claimFixture) intact(t *testing.T) {
	t.Helper()
	var owner string
	if err := f.s.db.QueryRow(f.s.q(`SELECT owner_id FROM workspaces WHERE id = ?`), f.ws.ID).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if owner != f.prov.ID {
		t.Fatalf("owner changed: %s", owner)
	}
	var n int
	if err := f.s.db.QueryRow(f.s.q(`SELECT COUNT(*) FROM agent_signups WHERE user_id = ?`), f.prov.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("signup count %d: %v", n, err)
	}
	if err := f.s.db.QueryRow(f.s.q(`SELECT COUNT(*) FROM api_tokens WHERE user_id = ?`), f.prov.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("token count %d: %v", n, err)
	}
}

func TestClaimAgentSignup_MergesAndReattributes(t *testing.T) { testClaimReattribution(t, false) }
func TestClaimAgentSignup_KeepsAgentAttribution(t *testing.T) { testClaimReattribution(t, true) }
func testClaimReattribution(t *testing.T, kinds bool) {
	t.Helper()
	f := newClaimFixture(t, testStore(t))
	coll, err := f.s.GetCollectionBySlug(f.ws.ID, "tasks")
	if err != nil {
		t.Fatal(err)
	}
	item, err := f.s.CreateItem(f.ws.ID, coll.ID, models.ItemCreate{Title: "Authored", Content: "Body", CreatedBy: "user", ActorUserID: f.prov.ID})
	if err != nil {
		t.Fatal(err)
	}
	f.exec(t, `UPDATE items SET created_by_user_id = ?, last_modified_by_user_id = ?, assigned_user_id = ?, lease_user_id = ?, created_by = 'user', last_modified_by = 'user' WHERE id = ?`, f.prov.ID, f.prov.ID, f.prov.ID, f.prov.ID, item.ID)
	comment, err := f.s.CreateComment(f.ws.ID, item.ID, f.prov.ID, models.CommentCreate{Author: "Test Agent", Body: "Comment", CreatedBy: "user", Source: "cli"})
	if err != nil {
		t.Fatal(err)
	}
	reaction, err := f.s.AddReaction(comment.ID, f.prov.ID, "user", "👍")
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.s.CreateItem(f.ws.ID, coll.ID, models.ItemCreate{Title: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	linkID := newID()
	f.exec(t, `INSERT INTO item_links (id,workspace_id,source_id,target_id,link_type,created_by,user_id,created_at) VALUES (?,?,?,?,?,'user',?,?)`, linkID, f.ws.ID, item.ID, other.ID, "related", f.prov.ID, now())
	activity, err := f.s.CreateActivity(models.Activity{WorkspaceID: f.ws.ID, DocumentID: item.ID, UserID: f.prov.ID, Action: "updated", Actor: "user", Source: "cli"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := f.s.ClaimAgentSignup(f.input())
	if err != nil {
		t.Fatal(err)
	}
	if res.UnclaimedUserID != f.prov.ID || res.WorkspaceID != f.ws.ID {
		t.Fatalf("result: %+v", res)
	}
	for _, row := range []struct{ table, id, column, kind string }{
		{"items", item.ID, "created_by_user_id", "created_by"}, {"items", item.ID, "last_modified_by_user_id", "last_modified_by"},
		{"comments", comment.ID, "user_id", "created_by"}, {"comment_reactions", reaction.ID, "user_id", "actor"},
		{"item_links", linkID, "user_id", "created_by"}, {"activities", activity, "user_id", "actor"},
	} {
		var user, kind string
		if err := f.s.db.QueryRow(f.s.q(`SELECT `+row.column+`,`+row.kind+` FROM `+row.table+` WHERE id = ?`), row.id).Scan(&user, &kind); err != nil {
			t.Fatal(err)
		}
		if user != f.claimer.ID || (kinds && kind != "agent") {
			t.Errorf("%s: user=%s kind=%s", row.table, user, kind)
		}
	}
	var user, kind string
	if err := f.s.db.QueryRow(f.s.q(`SELECT user_id, created_by FROM item_versions WHERE item_id = ?`), item.ID).Scan(&user, &kind); err != nil {
		t.Fatal(err)
	}
	if user != f.claimer.ID || (kinds && kind != "agent") {
		t.Fatalf("version: %s %s", user, kind)
	}
	var author string
	if err := f.s.db.QueryRow(f.s.q(`SELECT author FROM comments WHERE id = ?`), comment.ID).Scan(&author); err != nil || author != "Test Agent" {
		t.Fatalf("author %s: %v", author, err)
	}
	if u, err := f.s.GetUser(f.prov.ID); err != nil || u != nil {
		t.Fatalf("old user remains: %v %v", u, err)
	}
	for _, q := range []string{`SELECT COUNT(*) FROM agent_signups WHERE user_id = ?`, `SELECT COUNT(*) FROM workspace_members WHERE user_id = ?`} {
		var n int
		if err := f.s.db.QueryRow(f.s.q(q), f.prov.ID).Scan(&n); err != nil || n != 0 {
			t.Fatalf("old reference remains: %d %v", n, err)
		}
	}
	var owner, role string
	if err := f.s.db.QueryRow(f.s.q(`SELECT w.owner_id,m.role FROM workspaces w JOIN workspace_members m ON m.workspace_id=w.id AND m.user_id=w.owner_id WHERE w.id=?`), f.ws.ID).Scan(&owner, &role); err != nil || owner != f.claimer.ID || role != "owner" {
		t.Fatalf("owner membership: %s %s %v", owner, role, err)
	}
}

func TestClaimAgentSignup_ExpiredRow404(t *testing.T) {
	f := newClaimFixture(t, testStore(t))
	f.exec(t, `UPDATE agent_signups SET expires_at=? WHERE user_id=?`, signupTime(time.Now().Add(-time.Hour)), f.prov.ID)
	if _, err := f.s.ClaimAgentSignup(f.input()); !errors.Is(err, ErrAgentClaimNotFound) {
		t.Fatal(err)
	}
	if p, err := f.s.LookupAgentClaim(f.hash, false, time.Now()); err != nil || p != nil {
		t.Fatalf("preview %v: %v", p, err)
	}
	f.intact(t)
}
func TestClaimAgentSignup_StaleEpoch(t *testing.T) {
	f := newClaimFixture(t, testStore(t))
	f.exec(t, `UPDATE users SET credential_epoch=credential_epoch+1 WHERE id=?`, f.claimer.ID)
	if _, err := f.s.ClaimAgentSignup(f.input()); !errors.Is(err, ErrCredentialsChanged) {
		t.Fatal(err)
	}
	f.intact(t)
}
func TestClaimAgentSignup_DisabledOrDeletedTarget404(t *testing.T) {
	for _, q := range []string{`UPDATE users SET disabled_at=? WHERE id=?`, `UPDATE workspaces SET deleted_at=? WHERE owner_id=?`} {
		t.Run(q, func(t *testing.T) {
			f := newClaimFixture(t, testStore(t))
			f.exec(t, q, now(), f.prov.ID)
			if _, err := f.s.ClaimAgentSignup(f.input()); !errors.Is(err, ErrAgentClaimNotFound) {
				t.Fatal(err)
			}
			f.intact(t)
		})
	}
}
func TestClaimAgentSignup_ConcurrentOnce(t *testing.T) {
	f := newClaimFixture(t, testStore(t))
	inputs := make([]AgentClaimInput, 10)
	for i := range inputs {
		u := createTestUser(t, f.s, fmt.Sprintf("claim-%d@example.test", i), "Claimer", "correct-horse-battery")
		f.exec(t, `UPDATE users SET email_verified_at=? WHERE id=?`, now(), u.ID)
		inputs[i] = f.input()
		inputs[i].ClaimerID = u.ID
		inputs[i].ClaimerEpoch = u.CredentialEpoch
		inputs[i].Keep = false
	}
	var wg sync.WaitGroup
	results := make(chan error, 10)
	for _, in := range inputs {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := f.s.ClaimAgentSignup(in); results <- err }()
	}
	wg.Wait()
	close(results)
	wins := 0
	for err := range results {
		if err == nil {
			wins++
		} else if !errors.Is(err, ErrAgentClaimNotFound) {
			t.Fatal(err)
		}
	}
	if wins != 1 {
		t.Fatalf("%d winners", wins)
	}
}
func TestClaimAgentSignup_RetriesInjectedDeadlock(t *testing.T) {
	f := newClaimFixture(t, testStore(t))
	attempts := 0
	f.s.deadlockInjector = func(site string, attempt int) bool {
		if site == "agent_claim" {
			attempts++
			return attempt == 1
		}
		return false
	}
	if _, err := f.s.ClaimAgentSignup(f.input()); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 {
		t.Fatalf("attempts=%d", attempts)
	}
}
func TestRotateAgentClaimSecrets_OldDieAtOnce(t *testing.T) {
	f := newClaimFixture(t, testStore(t))
	if _, err := f.s.RotateAgentClaimSecrets(f.prov.ID, "new-token", "new-code", time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, byCode := range []bool{false, true} {
		old, newHash := f.hash, "new-token"
		if byCode {
			old, newHash = f.code, "new-code"
		}
		if p, err := f.s.LookupAgentClaim(old, byCode, time.Now()); err != nil || p != nil {
			t.Fatalf("old preview: %v %v", p, err)
		}
		in := f.input()
		in.SecretHash = old
		in.ByCode = byCode
		if _, err := f.s.ClaimAgentSignup(in); !errors.Is(err, ErrAgentClaimNotFound) {
			t.Fatal(err)
		}
		if p, err := f.s.LookupAgentClaim(newHash, byCode, time.Now()); err != nil || p == nil {
			t.Fatalf("new preview: %v %v", p, err)
		}
	}
	in := f.input()
	in.SecretHash = "new-token"
	if _, err := f.s.ClaimAgentSignup(in); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.RotateAgentClaimSecrets(f.prov.ID, "next", "next-code", time.Now()); !errors.Is(err, ErrAgentClaimNotFound) {
		t.Fatal(err)
	}
}
func TestClaimAgentSignup_ClaimerAtWorkspaceLimit(t *testing.T) {
	f := newClaimFixture(t, testStore(t))
	for i := 0; i < 3; i++ {
		if _, err := f.s.CreateWorkspace(models.WorkspaceCreate{Name: fmt.Sprintf("Own %d", i), OwnerID: f.claimer.ID}); err != nil {
			t.Fatal(err)
		}
	}
	in := f.input()
	in.EnforceLimits = true
	_, err := f.s.ClaimAgentSignup(in)
	var lim *PlanLimitError
	if !errors.As(err, &lim) || lim.Result.Feature != "workspaces" {
		t.Fatalf("limit: %v", err)
	}
	f.intact(t)
}
func TestClaimAgentSignup_OverClaimerItemCap(t *testing.T) {
	f := newClaimFixture(t, testStore(t))
	if err := f.s.SetPlatformSetting("plan_limits_free_items_per_workspace", "0"); err != nil {
		t.Fatal(err)
	}
	in := f.input()
	in.EnforceLimits = true
	_, err := f.s.ClaimAgentSignup(in)
	var lim *PlanLimitError
	if !errors.As(err, &lim) || lim.Result.Feature != "items_per_workspace" {
		t.Fatalf("limit: %v", err)
	}
	f.intact(t)
}

// Keep a distinct unknown hash in the miss case; no fixture identifier is a credential.
func TestAgentClaim_LookupMiss(t *testing.T) {
	s := testStore(t)
	if p, err := s.LookupAgentClaim(strings.Repeat("0", 64), false, time.Now()); err != nil || p != nil {
		t.Fatalf("%v %v", p, err)
	}
}

func TestClaimAgentSignup_KeepTokenPinned(t *testing.T) {
	for _, expiry := range []*time.Time{nil, new(time.Now().UTC().Add(48 * time.Hour).Truncate(time.Second))} {
		t.Run(fmt.Sprint(expiry == nil), func(t *testing.T) {
			f := newClaimFixture(t, testStore(t))
			in := f.input()
			in.TokenExpiresAt = expiry
			res, err := f.s.ClaimAgentSignup(in)
			if err != nil {
				t.Fatal(err)
			}
			tok, err := f.s.ValidateToken(f.token.Token)
			if err != nil || tok == nil {
				t.Fatalf("token missing: %v", err)
			}
			if tok.UserID != f.claimer.ID || tok.WorkspaceID != f.ws.ID || tok.Name != "Agent: Test Agent" || tok.Scopes != f.token.Scopes {
				t.Fatalf("token identity, pin, name or scopes changed incorrectly")
			}
			if (tok.ExpiresAt == nil) != (expiry == nil) || (expiry != nil && !tok.ExpiresAt.Equal(*expiry)) {
				t.Fatal("expiry mismatch")
			}
			if len(res.KeptTokenIDs) != 1 || res.KeptTokenIDs[0] != f.token.ID {
				t.Fatal("kept IDs mismatch")
			}
		})
	}
}
func TestClaimAgentSignup_NoKeepDeletesToken(t *testing.T) {
	f := newClaimFixture(t, testStore(t))
	in := f.input()
	in.Keep = false
	res, err := f.s.ClaimAgentSignup(in)
	if err != nil {
		t.Fatal(err)
	}
	if tok, err := f.s.ValidateToken(f.token.Token); err != nil || tok != nil {
		t.Fatalf("token remains: %v", err)
	}
	if len(res.DeletedTokenIDs) != 1 || res.DeletedTokenIDs[0] != f.token.ID {
		t.Fatal("deleted IDs mismatch")
	}
}
func TestClaimAgentSignup_ClaimerAtTokenLimit(t *testing.T) {
	f := newClaimFixture(t, testStore(t))
	for i := 0; i < 10; i++ {
		if _, err := f.s.CreateAPIToken(f.claimer.ID, models.APITokenCreate{Name: "own"}, 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	in := f.input()
	in.EnforceLimits = true
	_, err := f.s.ClaimAgentSignup(in)
	var lim *PlanLimitError
	if !errors.As(err, &lim) || lim.Result.Feature != "api_tokens" {
		t.Fatalf("limit: %v", err)
	}
	f.intact(t)
	in.Keep = false
	if _, err := f.s.ClaimAgentSignup(in); err != nil {
		t.Fatal(err)
	}
}
func TestClaimAgentSignup_PausesAgentInstructions(t *testing.T) {
	f := newClaimFixture(t, testStore(t))
	// Keep seeded rows and their references, but make them inactive for exact counts.
	f.exec(t, `UPDATE items SET fields='{"status":"draft"}' WHERE workspace_id=?`, f.ws.ID)
	conv, err := f.s.GetCollectionBySlug(f.ws.ID, "conventions")
	if err != nil {
		t.Fatal(err)
	}
	pb, err := f.s.GetCollectionBySlug(f.ws.ID, "playbooks")
	if err != nil {
		t.Fatal(err)
	}
	var changed, unchanged []*models.Item
	for _, c := range []struct {
		coll, fields string
		change       bool
	}{
		{pb.ID, `{"status":"active","trigger":"manual","invocation_slug":"manual-run","start":"run","big":9007199254740993}`, true},
		{pb.ID, `{"status":"active","trigger":"on-release"}`, true},
		{pb.ID, `{"status":"draft","start":"offer"}`, false},
		{conv.ID, `{"status":"active","trigger":"always"}`, true},
		{conv.ID, `{"status":"active","trigger":"on-session-start"}`, true},
		{conv.ID, `{"status":"active","trigger":"on-task-start"}`, true},
		{conv.ID, `{"status":"draft","trigger":"always"}`, false},
	} {
		it, err := f.s.CreateItem(f.ws.ID, c.coll, models.ItemCreate{Title: fmt.Sprintf("Instruction %d", len(changed)+len(unchanged)), Fields: c.fields})
		if err != nil {
			t.Fatal(err)
		}
		if c.change {
			changed = append(changed, it)
		} else {
			unchanged = append(unchanged, it)
		}
	}
	// Archived collections and deleted items are still paused.
	f.exec(t, `UPDATE collections SET deleted_at=? WHERE id=?`, now(), pb.ID)
	f.exec(t, `UPDATE items SET deleted_at=? WHERE id=?`, now(), changed[1].ID)
	preview, err := f.s.LookupAgentClaim(f.hash, false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if preview.PausedPlaybooks != 2 || preview.PausedConventions != 3 || preview.CollectionsReset != 0 {
		t.Fatalf("preview %+v", preview)
	}
	res, err := f.s.ClaimAgentSignup(f.input())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.PausedPlaybookIDs) != 2 || len(res.PausedConventionIDs) != 3 {
		t.Fatalf("result %+v", res)
	}
	for _, it := range changed {
		var fields, meta string
		var seq int64
		if err := f.s.db.QueryRow(f.s.q(`SELECT fields,seq FROM items WHERE id=?`), it.ID).Scan(&fields, &seq); err != nil {
			t.Fatal(err)
		}
		if claimField(t, fields, "status") != "draft" || seq <= it.Seq {
			t.Fatalf("not paused: %s %d", fields, seq)
		}
		if claimField(t, it.Fields, "start") == "run" && (claimField(t, fields, "start") != "offer" || claimField(t, fields, "big") != "9007199254740993") {
			t.Fatal("start or numeric field wrong")
		}
		if err := f.s.db.QueryRow(f.s.q(`SELECT metadata FROM activities WHERE document_id=? AND actor='system' AND action='updated'`), it.ID).Scan(&meta); err != nil {
			t.Fatal(err)
		}
		got, prev, _, broken, ok := seqStamp(meta)
		if !ok || broken || got != seq || prev != it.Seq || claimField(t, meta, "reason") != "agent_claim" {
			t.Fatalf("activity %s", meta)
		}
	}
	for _, it := range unchanged {
		var seq int64
		if err := f.s.db.QueryRow(f.s.q(`SELECT seq FROM items WHERE id=?`), it.ID).Scan(&seq); err != nil || seq != it.Seq {
			t.Fatalf("unchanged seq %d: %v", seq, err)
		}
	}
}

func TestClaimAgentSignup_RestoresCanonicalStatusAndTraits(t *testing.T) {
	f := newClaimFixture(t, testStore(t))
	conv, err := f.s.GetCollectionBySlug(f.ws.ID, "conventions")
	if err != nil {
		t.Fatal(err)
	}
	// Rename the collection and replace the status vocabulary without changing its artifact kind.
	f.exec(t, `UPDATE collections SET slug='house-rules', schema=?, traits=? WHERE id=?`,
		`{"fields":[{"key":"status","type":"select","options":["live"],"default":"live"},{"key":"custom","type":"text"}]}`,
		`{"artifact_kind":{"kind":"convention"},"bootstrap_include":[{"key":"conventions","mode":"bodies","filter":{"status":"draft"}}]}`, conv.ID)
	it, err := f.s.CreateItem(f.ws.ID, conv.ID, models.ItemCreate{Title: "Live rule", Fields: `{"status":"live","custom":"preserve"}`})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := f.s.LookupAgentClaim(f.hash, false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if preview.CollectionsReset != 1 {
		t.Fatalf("reset=%d", preview.CollectionsReset)
	}
	if _, err := f.s.ClaimAgentSignup(f.input()); err != nil {
		t.Fatal(err)
	}
	got, err := f.s.GetCollection(conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Slug != "house-rules" {
		t.Fatal("renamed slug changed")
	}
	var schema models.CollectionSchema
	if err := json.Unmarshal([]byte(got.Schema), &schema); err != nil {
		t.Fatal(err)
	}
	if len(schema.Fields) != 2 || schema.Fields[1].Key != "custom" {
		t.Fatal("other schema fields changed")
	}
	sf := schema.Fields[0]
	if sf.Key != "status" || !reflect.DeepEqual(sf.Options, []string{"active", "draft", "disabled"}) || !reflect.DeepEqual(sf.TerminalOptions, []string{"disabled"}) || !reflect.DeepEqual(sf.AbandonedOptions, []string{"disabled"}) || sf.Default != "active" {
		t.Fatalf("status field %+v", sf)
	}
	traits, err := models.ParseCollectionTraits(got.Traits)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(traits, collections.CanonicalTraitsForSlug("conventions")) {
		t.Fatalf("traits %+v", traits)
	}
	item, err := f.s.GetItem(it.ID)
	if err != nil {
		t.Fatal(err)
	}
	if claimField(t, item.Fields, "status") != "draft" || claimField(t, item.Fields, "custom") != "preserve" {
		t.Fatalf("fields %s", item.Fields)
	}
}
func TestClaimAgentSignup_InertCollectionKeepsStatus(t *testing.T) {
	for _, slug := range []string{"docs"} {
		t.Run(slug, func(t *testing.T) {
			f := newClaimFixture(t, testStore(t))
			coll, err := f.s.GetCollectionBySlug(f.ws.ID, slug)
			if err != nil {
				t.Fatal(err)
			}
			// The invocation declaration has a workspace-unique index, so move it off the original holder first.
			f.exec(t, `UPDATE collections SET traits='{}' WHERE workspace_id=? AND slug='playbooks'`, f.ws.ID)
			f.exec(t, `UPDATE collections SET traits=? WHERE id=?`, `{"invocation_field":"invocation_slug","bootstrap_include":[{"key":"conventions","mode":"bodies"}]}`, coll.ID)
			it, err := f.s.CreateItem(f.ws.ID, coll.ID, models.ItemCreate{Title: "Inert", Fields: `{"status":"active","invocation_slug":"inert-body"}`})
			if err != nil {
				t.Fatal(err)
			}
			p, err := f.s.LookupAgentClaim(f.hash, false, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if p.CollectionsReset != 1 {
				t.Fatalf("reset=%d", p.CollectionsReset)
			}
			if _, err := f.s.ClaimAgentSignup(f.input()); err != nil {
				t.Fatal(err)
			}
			got, err := f.s.GetCollection(coll.ID)
			if err != nil {
				t.Fatal(err)
			}
			traits, err := models.ParseCollectionTraits(got.Traits)
			if err != nil || !traits.IsZero() {
				t.Fatalf("traits %v %v", traits, err)
			}
			item, err := f.s.GetItem(it.ID)
			if err != nil {
				t.Fatal(err)
			}
			if claimField(t, item.Fields, "status") != "active" || claimField(t, item.Fields, "invocation_slug") != "inert-body" || item.Seq != it.Seq {
				t.Fatalf("inert item changed: %+v", item)
			}
		})
	}
}
func TestClaimAgentSignup_SlugNamedInertCollectionDrafted(t *testing.T) {
	for _, tc := range []struct {
		slug, kind string
		drafted    bool
	}{
		{"conventions", "convention", true},
		{"convention", "convention", true},
		{"playbooks", "playbook", true},
		{"playbook", "playbook", true},
		{"conventions-archive", "convention", false},
	} {
		t.Run(tc.slug, func(t *testing.T) {
			f := newClaimFixture(t, testStore(t))
			coll, err := f.s.GetCollectionBySlug(f.ws.ID, tc.kind+"s")
			if err != nil {
				t.Fatal(err)
			}
			f.exec(t, `UPDATE collections SET traits='{}',slug=? WHERE id=?`, tc.slug, coll.ID)
			if _, err := f.s.CreateCollection(f.ws.ID, models.CollectionCreate{
				Name: "Kept " + tc.kind, Schema: coll.Schema,
				Traits: fmt.Sprintf(`{"artifact_kind":{"kind":%q}}`, tc.kind),
			}); err != nil {
				t.Fatal(err)
			}
			f.exec(t, `UPDATE collections SET schema=? WHERE id=?`, `{"fields":[{"key":"status","type":"text"},{"key":"custom","type":"text"}]}`, coll.ID)
			before, err := f.s.GetCollection(coll.ID)
			if err != nil {
				t.Fatal(err)
			}
			baseline, err := f.s.LookupAgentClaim(f.hash, false, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			fields := `{"status":"active","custom":"preserve"}`
			if tc.kind == "playbook" {
				fields = `{"status":"active","start":"run","custom":"preserve"}`
			}
			it, err := f.s.CreateItem(f.ws.ID, coll.ID, models.ItemCreate{Title: "Inert instruction", Fields: fields})
			if err != nil {
				t.Fatal(err)
			}
			preview, err := f.s.LookupAgentClaim(f.hash, false, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			wantConventions, wantPlaybooks := baseline.PausedConventions, baseline.PausedPlaybooks
			if tc.drafted {
				if tc.kind == "convention" {
					wantConventions++
				} else {
					wantPlaybooks++
				}
			}
			if preview.PausedConventions != wantConventions || preview.PausedPlaybooks != wantPlaybooks {
				t.Errorf("preview paused conventions=%d playbooks=%d, want %d %d", preview.PausedConventions, preview.PausedPlaybooks, wantConventions, wantPlaybooks)
			}
			if preview.CollectionsReset != 1 {
				t.Errorf("preview reset=%d, want 1", preview.CollectionsReset)
			}
			res, err := f.s.ClaimAgentSignup(f.input())
			if err != nil {
				t.Fatal(err)
			}
			if res.CollectionsReset != 1 {
				t.Errorf("claim reset=%d, want 1", res.CollectionsReset)
			}
			got, err := f.s.GetCollection(coll.ID)
			if err != nil {
				t.Fatal(err)
			}
			traits, err := models.ParseCollectionTraits(got.Traits)
			if err != nil || !traits.IsZero() {
				t.Errorf("traits %v: %v", traits, err)
			}
			if got.Schema != before.Schema {
				t.Error("inert collection schema changed")
			}
			item, err := f.s.GetItem(it.ID)
			if err != nil {
				t.Fatal(err)
			}
			ids := res.PausedConventionIDs
			if tc.kind == "playbook" {
				ids = res.PausedPlaybookIDs
			}
			if slices.Contains(ids, it.ID) != tc.drafted {
				t.Errorf("paused IDs %v, want item included=%t", ids, tc.drafted)
			}
			if claimField(t, item.Fields, "custom") != "preserve" {
				t.Error("custom field changed")
			}
			if !tc.drafted {
				if claimField(t, item.Fields, "status") != "active" || item.Seq != it.Seq {
					t.Errorf("inert item changed: %+v", item)
				}
				return
			}
			if claimField(t, item.Fields, "status") != "draft" || item.Seq <= it.Seq {
				t.Errorf("not paused: %s seq=%d, previous=%d", item.Fields, item.Seq, it.Seq)
			}
			if tc.kind == "playbook" && claimField(t, item.Fields, "start") != "offer" {
				t.Errorf("playbook start not offered: %s", item.Fields)
			}
			var meta string
			if err := f.s.db.QueryRow(f.s.q(`SELECT metadata FROM activities WHERE document_id=? AND actor='system' AND action='updated'`), it.ID).Scan(&meta); err != nil {
				t.Fatalf("agent_claim activity: %v", err)
			}
			seq, prev, _, broken, ok := seqStamp(meta)
			if !ok || broken || seq != item.Seq || prev != it.Seq || claimField(t, meta, "reason") != "agent_claim" {
				t.Errorf("activity %s", meta)
			}
		})
	}
}

func TestClaimAgentSignup_TemplateResetCountZero(t *testing.T) {
	f := newClaimFixture(t, testStore(t))
	var convs, pbs int
	for _, c := range []struct {
		slug string
		n    *int
	}{{"conventions", &convs}, {"playbooks", &pbs}} {
		rows, err := f.s.db.Query(f.s.q(`SELECT i.fields FROM items i JOIN collections c ON c.id=i.collection_id WHERE c.workspace_id=? AND c.slug=?`), f.ws.ID, c.slug)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var raw string
			if err := rows.Scan(&raw); err != nil {
				t.Fatal(err)
			}
			if claimField(t, raw, "status") == "active" {
				*c.n++
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
	}
	p, err := f.s.LookupAgentClaim(f.hash, false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if p.CollectionsReset != 0 || p.PausedConventions != convs || p.PausedPlaybooks != pbs {
		t.Fatalf("preview %+v want %d %d", p, convs, pbs)
	}
	if _, err := f.s.ClaimAgentSignup(f.input()); err != nil {
		t.Fatal(err)
	}
}

func TestClaimAgentSignup_RacesExpiry(t *testing.T) {
	s := testStore(t)
	for i := 0; i < 20; i++ {
		f := newClaimFixture(t, s)
		start := make(chan struct{})
		done := make(chan error, 1)
		go func() { <-start; _, err := s.ClaimAgentSignup(f.input()); done <- err }()
		close(start)
		var id string
		err := s.db.QueryRow(s.q(`DELETE FROM agent_signups WHERE user_id=? AND expires_at > ? RETURNING user_id`), f.prov.ID, signupTime(time.Now())).Scan(&id)
		claimErr := <-done
		if err == nil {
			if !errors.Is(claimErr, ErrAgentClaimNotFound) {
				t.Fatalf("expiry won but claim=%v", claimErr)
			}
			ws, e := s.GetWorkspaceByID(f.ws.ID)
			if e != nil || ws.OwnerID != f.prov.ID {
				t.Fatal("expiry changed workspace")
			}
		} else if !errors.Is(err, sql.ErrNoRows) || claimErr != nil {
			t.Fatalf("expiry=%v claim=%v", err, claimErr)
		}
	}
}
func TestClaimAgentSignup_SlugUnchangedBesideClaimersOwn(t *testing.T) {
	f := newClaimFixture(t, testStore(t))
	// Global slug minting, not ownership, picks the suffix.
	own, err := f.s.CreateWorkspace(models.WorkspaceCreate{Name: "Agent space", OwnerID: f.claimer.ID})
	if err != nil {
		t.Fatal(err)
	}
	if own.Slug == f.ws.Slug {
		t.Fatal("duplicate global slug")
	}
	if err := f.s.AddWorkspaceMember(own.ID, f.claimer.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ClaimAgentSignup(f.input()); err != nil {
		t.Fatal(err)
	}
	for _, ws := range []*models.Workspace{f.ws, own} {
		got, err := f.s.GetWorkspaceByID(ws.ID)
		if err != nil || got.Slug != ws.Slug || got.OwnerID != f.claimer.ID {
			t.Fatalf("workspace changed incorrectly: %v %v", got, err)
		}
	}
}
func TestClaimAgentSignup_OldestPlaybookKindWins(t *testing.T) {
	f := newClaimFixture(t, testStore(t))
	older, err := f.s.GetCollectionBySlug(f.ws.ID, "playbooks")
	if err != nil {
		t.Fatal(err)
	}
	// The unique trait index admits duplicate kinds only while one is archived.
	f.exec(t, `UPDATE collections SET deleted_at=?,created_at='2000-01-01T00:00:00Z' WHERE id=?`, now(), older.ID)
	newer, err := f.s.CreateCollection(f.ws.ID, models.CollectionCreate{Name: "New playbooks", Traits: older.Traits, Schema: older.Schema})
	if err != nil {
		t.Fatal(err)
	}
	oldItem, err := f.s.CreateItem(f.ws.ID, older.ID, models.ItemCreate{Title: "Older instruction", Fields: `{"status":"active"}`})
	if err != nil {
		t.Fatal(err)
	}
	newItem, err := f.s.CreateItem(f.ws.ID, newer.ID, models.ItemCreate{Title: "Newer instruction", Fields: `{"status":"active"}`})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ClaimAgentSignup(f.input()); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		coll *models.Collection
		it   *models.Item
		zero bool
	}{{older, oldItem, false}, {newer, newItem, true}} {
		got, err := f.s.GetCollectionAnyState(c.coll.ID)
		if err != nil {
			t.Fatal(err)
		}
		traits, err := models.ParseCollectionTraits(got.Traits)
		if err != nil || traits.IsZero() != c.zero {
			t.Fatalf("traits %v %v", traits, err)
		}
		it, err := f.s.GetItem(c.it.ID)
		if err != nil {
			t.Fatal(err)
		}
		want := "draft"
		if c.zero {
			want = "active"
		}
		if claimField(t, it.Fields, "status") != want {
			t.Fatalf("fields %s", it.Fields)
		}
	}
}

func TestClaimAgentSignup_OverClaimerStorageCap(t *testing.T) {
	f := newClaimFixture(t, testStore(t))
	f.exec(t, `INSERT INTO attachments (id,workspace_id,uploaded_by,storage_key,content_hash,mime_type,size_bytes,filename,created_at) VALUES (?,?,?,?,?,?,?,?,?)`, newID(), f.ws.ID, f.prov.ID, "test:hash", "hash", "text/plain", 6, "test.txt", now())
	if err := f.s.SetPlatformSetting("plan_limits_free_storage_bytes", "5"); err != nil {
		t.Fatal(err)
	}
	in := f.input()
	in.EnforceLimits = true
	_, err := f.s.ClaimAgentSignup(in)
	var lim *PlanLimitError
	if !errors.As(err, &lim) || lim.Result.Feature != "storage_bytes" || lim.Result.Current != 6 || lim.Result.Limit != 5 || lim.Result.Scope != StorageScopeWorkspace {
		t.Fatalf("storage limit: %v", err)
	}
	f.intact(t)
}

func TestClaimAgentSignup_UnverifiedClaimerAllowed(t *testing.T) {
	f := newClaimFixture(t, testStore(t))
	f.exec(t, `UPDATE users SET email_verified_at = NULL WHERE id = ?`, f.claimer.ID)
	res, err := f.s.ClaimAgentSignup(f.input())
	if err != nil {
		t.Fatalf("ClaimAgentSignup for unverified claimer: %v", err)
	}
	if res.WorkspaceID != f.ws.ID || res.UnclaimedUserID != f.prov.ID {
		t.Fatalf("unexpected result: %+v", res)
	}
	var verifiedAt sql.NullString
	if err := f.s.db.QueryRow(f.s.q(`SELECT email_verified_at FROM users WHERE id = ?`), f.claimer.ID).Scan(&verifiedAt); err != nil {
		t.Fatal(err)
	}
	if verifiedAt.Valid {
		t.Fatalf("email_verified_at was modified: %q", verifiedAt.String)
	}
	u, err := f.s.GetUser(f.claimer.ID)
	if err != nil || u == nil || u.IsEmailVerified() {
		t.Fatalf("claimer verification changed: %+v %v", u, err)
	}
}

// claimField reads one top-level field from stored item fields JSON, so
// assertions hold on both dialects (Postgres jsonb renders with spaces).
// Numbers are kept as their literal text.
func claimField(t *testing.T, raw, key string) string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("fields %q: %v", raw, err)
	}
	v, ok := m[key]
	if !ok {
		return ""
	}
	var str string
	if err := json.Unmarshal(v, &str); err == nil {
		return str
	}
	return string(v)
}
