package store

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestSupportAccess_StoreLifecycle(t *testing.T) {
	t.Parallel()
	s := testStore(t)

	owner := createTestUser(t, s, "sa-owner@example.test", "Owner One", "correct-horse-battery-staple")
	editor := createTestUser(t, s, "sa-editor@example.test", "Editor One", "correct-horse-battery-staple")
	admin, err := s.CreateUser(models.UserCreate{
		Email: "sa-admin@example.test", Name: "Admin One", Password: "correct-horse-battery-staple", Role: "admin",
	})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	ws, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "Support WS", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	if err := s.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
		t.Fatalf("add owner: %v", err)
	}
	if err := s.AddWorkspaceMember(ws.ID, editor.ID, "editor"); err != nil {
		t.Fatalf("add editor: %v", err)
	}

	t0 := time.Date(2031, 6, 1, 10, 15, 0, 0, time.UTC)

	// Non-owner cannot create a support grant.
	if _, _, err := s.CreateSupportGrant(ws.ID, editor.ID, "nope", time.Hour, t0); !errors.Is(err, ErrSupportGrantNotOwner) {
		t.Fatalf("non-owner create: err=%v, want ErrSupportGrantNotOwner", err)
	}

	// Note validation: NUL refused, >500 runes refused, control chars stripped.
	if _, _, err := s.CreateSupportGrant(ws.ID, owner.ID, "bad\x00note", time.Hour, t0); !errors.Is(err, ErrSupportGrantNoteInvalid) {
		t.Fatalf("NUL note: err=%v, want ErrSupportGrantNoteInvalid", err)
	}
	if _, _, err := s.CreateSupportGrant(ws.ID, owner.ID, strings.Repeat("a", 501), time.Hour, t0); !errors.Is(err, ErrSupportGrantNoteInvalid) {
		t.Fatalf("501-rune note: err=%v, want ErrSupportGrantNoteInvalid", err)
	}

	// Create grant with control chars and whitespace in note.
	g1, expiredPrior, err := s.CreateSupportGrant(ws.ID, owner.ID, "  please\x07 check\nthis  ", time.Hour, t0)
	if err != nil {
		t.Fatalf("create grant 1: %v", err)
	}
	if expiredPrior != nil {
		t.Fatalf("expected nil expiredPrior, got %+v", expiredPrior)
	}
	if g1.Note != "please checkthis" {
		t.Errorf("cleaned note = %q, want %q", g1.Note, "please checkthis")
	}

	// Second create while open -> ErrSupportGrantOpen.
	if _, _, err := s.CreateSupportGrant(ws.ID, owner.ID, "second", time.Hour, t0.Add(time.Minute)); !errors.Is(err, ErrSupportGrantOpen) {
		t.Fatalf("second create while open: err=%v, want ErrSupportGrantOpen", err)
	}

	// OpenSupportGrantQ returns the grant before expiry, and nil at the EXACT expiry instant (no sweep run).
	got, err := s.OpenSupportGrantQ(s.Q(), ws.ID, t0.Add(time.Hour-time.Nanosecond))
	if err != nil || got == nil || got.ID != g1.ID {
		t.Fatalf("open before expiry: got=%+v err=%v", got, err)
	}
	got, err = s.OpenSupportGrantQ(s.Q(), ws.ID, t0.Add(time.Hour))
	if err != nil || got != nil {
		t.Fatalf("at exact expiry instant: got=%+v err=%v, want nil", got, err)
	}

	// SupportViewQ honors exact instant expiry, admin role, non-bearer, non-member.
	sv, err := s.SupportViewQ(s.Q(), ws.ID, admin, false, t0.Add(30*time.Minute))
	if err != nil || sv == nil || sv.ID != g1.ID {
		t.Fatalf("SupportViewQ valid: got=%+v err=%v", sv, err)
	}
	sv, err = s.SupportViewQ(s.Q(), ws.ID, admin, true, t0.Add(30*time.Minute))
	if err != nil || sv != nil {
		t.Fatalf("SupportViewQ bearer admin: got=%+v err=%v, want nil", sv, err)
	}
	sv, err = s.SupportViewQ(s.Q(), ws.ID, editor, false, t0.Add(30*time.Minute))
	if err != nil || sv != nil {
		t.Fatalf("SupportViewQ non-admin: got=%+v err=%v, want nil", sv, err)
	}
	sv, err = s.SupportViewQ(s.Q(), ws.ID, admin, false, t0.Add(time.Hour))
	if err != nil || sv != nil {
		t.Fatalf("SupportViewQ exact expiry: got=%+v err=%v, want nil", sv, err)
	}

	// RecordSupportUseQ deduplicates within the same hour and writes again in the next hour.
	wrote, err := s.RecordSupportUseQ(s.db, g1.ID, admin.ID, models.SupportAccessKindList, "", t0.Add(10*time.Minute))
	if err != nil || !wrote {
		t.Fatalf("first use: wrote=%v err=%v", wrote, err)
	}
	wrote, err = s.RecordSupportUseQ(s.db, g1.ID, admin.ID, models.SupportAccessKindList, "", t0.Add(20*time.Minute))
	if err != nil || wrote {
		t.Fatalf("duplicate use same hour: wrote=%v err=%v, want false", wrote, err)
	}
	// At exact expiry, RecordSupportUseQ refuses and writes nothing.
	wrote, err = s.RecordSupportUseQ(s.db, g1.ID, admin.ID, models.SupportAccessKindSearch, "", t0.Add(time.Hour))
	if !errors.Is(err, ErrSupportGrantNotOpen) || wrote {
		t.Fatalf("use at expiry: wrote=%v err=%v, want ErrSupportGrantNotOpen", wrote, err)
	}

	// Create after an unswept expiry ends the prior row as expired and reports it.
	g2, expiredPrior, err := s.CreateSupportGrant(ws.ID, owner.ID, "after expiry", 24*time.Hour, t0.Add(2*time.Hour))
	if err != nil {
		t.Fatalf("create after unswept expiry: %v", err)
	}
	if expiredPrior == nil || expiredPrior.ID != g1.ID {
		t.Fatalf("expected expiredPrior=%s, got %+v", g1.ID, expiredPrior)
	}
	if expiredPrior.EndReason == nil || *expiredPrior.EndReason != models.SupportAccessEndExpired {
		t.Fatalf("expiredPrior.EndReason = %v, want expired", expiredPrior.EndReason)
	}

	// Next-hour use on g2.
	wrote, err = s.RecordSupportUseQ(s.db, g2.ID, admin.ID, models.SupportAccessKindList, "", t0.Add(2*time.Hour+5*time.Minute))
	if err != nil || !wrote {
		t.Fatalf("g2 hour 1 use: wrote=%v err=%v", wrote, err)
	}
	wrote, err = s.RecordSupportUseQ(s.db, g2.ID, admin.ID, models.SupportAccessKindList, "", t0.Add(3*time.Hour+5*time.Minute))
	if err != nil || !wrote {
		t.Fatalf("g2 hour 2 use: wrote=%v err=%v", wrote, err)
	}

	// EndSupportGrant stops g2 with reason revoked.
	ended, ok, err := s.EndSupportGrant(ws.ID, owner.ID, t0.Add(4*time.Hour))
	if err != nil || !ok || ended == nil || ended.ID != g2.ID {
		t.Fatalf("EndSupportGrant: ended=%+v ok=%v err=%v", ended, ok, err)
	}
	if ended.EndReason == nil || *ended.EndReason != models.SupportAccessEndRevoked {
		t.Fatalf("EndReason = %v, want revoked", ended.EndReason)
	}
	// Ending again when none is open reports false, nil.
	ended2, ok2, err := s.EndSupportGrant(ws.ID, owner.ID, t0.Add(4*time.Hour+time.Minute))
	if err != nil || ok2 || ended2 != nil {
		t.Fatalf("second EndSupportGrant: ended=%+v ok=%v err=%v, want nil/false/nil", ended2, ok2, err)
	}
	// Recording use on revoked grant fails with ErrSupportGrantNotOpen.
	wrote, err = s.RecordSupportUseQ(s.db, g2.ID, admin.ID, models.SupportAccessKindSearch, "", t0.Add(4*time.Hour+2*time.Minute))
	if !errors.Is(err, ErrSupportGrantNotOpen) || wrote {
		t.Fatalf("use on revoked grant: wrote=%v err=%v, want ErrSupportGrantNotOpen", wrote, err)
	}
}

func TestSupportAccess_ConcurrentCreatesAndSweep(t *testing.T) {
	t.Parallel()
	s := testStore(t)

	owner := createTestUser(t, s, "sa-conc-owner@example.test", "Conc Owner", "correct-horse-battery-staple")
	ws, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "Conc WS", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	if err := s.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
		t.Fatalf("add owner: %v", err)
	}

	t0 := time.Date(2031, 7, 1, 12, 0, 0, 0, time.UTC)

	// Two concurrent creates: exactly one succeeds, the loser gets ErrSupportGrantOpen (never a raw DB error).
	const racers = 2
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]error, racers)
	grants := make([]*models.SupportAccessGrant, racers)
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			g, _, err := s.CreateSupportGrant(ws.ID, owner.ID, "race", time.Hour, t0)
			grants[idx] = g
			errs[idx] = err
		}(i)
	}
	close(start)
	wg.Wait()

	wins := 0
	conflicts := 0
	for i := 0; i < racers; i++ {
		if errs[i] == nil && grants[i] != nil {
			wins++
		} else if errors.Is(errs[i], ErrSupportGrantOpen) {
			conflicts++
		} else {
			t.Fatalf("racer %d got unexpected error: %v", i, errs[i])
		}
	}
	if wins != 1 || conflicts != 1 {
		t.Fatalf("concurrent creates: wins=%d conflicts=%d, want 1/1", wins, conflicts)
	}

	// Concurrent sweeps past expiry: exactly one caller reports the expired row.
	sweepStart := make(chan struct{})
	sweepCounts := make([]int, 2)
	sweepErrs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-sweepStart
			expired, err := s.ExpireSupportGrants(t0.Add(time.Hour))
			sweepCounts[idx] = len(expired)
			sweepErrs[idx] = err
		}(i)
	}
	close(sweepStart)
	wg.Wait()

	totalReported := 0
	for i := 0; i < 2; i++ {
		if sweepErrs[i] != nil {
			t.Fatalf("sweep %d error: %v", i, sweepErrs[i])
		}
		totalReported += sweepCounts[i]
	}
	if totalReported != 1 {
		t.Fatalf("concurrent sweeps reported %d rows total (%v), want exactly 1", totalReported, sweepCounts)
	}
	// A subsequent sweep reports zero.
	again, err := s.ExpireSupportGrants(t0.Add(2 * time.Hour))
	if err != nil || len(again) != 0 {
		t.Fatalf("subsequent sweep: len=%d err=%v, want 0", len(again), err)
	}
}

func TestSupportAccess_AccountDeletionAndWorkspacePurge(t *testing.T) {
	t.Parallel()
	s := testStore(t)

	// Keep one surviving admin so deleting admin2 does not hit the last-admin guard.
	if _, err := s.CreateUser(models.UserCreate{
		Email: "sa-root-admin@example.test", Name: "Root Admin", Password: "correct-horse-battery-staple", Role: "admin",
	}); err != nil {
		t.Fatalf("create root admin: %v", err)
	}
	admin2, err := s.CreateUser(models.UserCreate{
		Email: "sa-del-admin@example.test", Name: "Del Admin", Password: "correct-horse-battery-staple", Role: "admin",
	})
	if err != nil {
		t.Fatalf("create admin2: %v", err)
	}
	owner1 := createTestUser(t, s, "sa-del-owner1@example.test", "Del Owner", "correct-horse-battery-staple")
	owner2 := createTestUser(t, s, "sa-keep-owner2@example.test", "Keep Owner", "correct-horse-battery-staple")

	// Workspace owned by owner2 so deleting owner1 does not soft-delete it; owner1 is also an owner member.
	ws, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "Shared Owned WS", OwnerID: owner2.ID})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	if err := s.AddWorkspaceMember(ws.ID, owner2.ID, "owner"); err != nil {
		t.Fatalf("add owner2: %v", err)
	}
	if err := s.AddWorkspaceMember(ws.ID, owner1.ID, "owner"); err != nil {
		t.Fatalf("add owner1: %v", err)
	}

	t0 := time.Date(2031, 8, 1, 9, 0, 0, 0, time.UTC)
	grant, _, err := s.CreateSupportGrant(ws.ID, owner1.ID, "debug", 24*time.Hour, t0)
	if err != nil {
		t.Fatalf("create grant: %v", err)
	}
	if _, err := s.RecordSupportUseQ(s.db, grant.ID, admin2.ID, models.SupportAccessKindList, "", t0.Add(time.Minute)); err != nil {
		t.Fatalf("record use: %v", err)
	}

	// Delete the granting owner's account: grant and use survive with granted_by = NULL.
	if err := s.DeleteAccountAtomic(owner1.ID); err != nil {
		t.Fatalf("delete owner1: %v", err)
	}
	open, err := s.OpenSupportGrantQ(s.Q(), ws.ID, t0.Add(2*time.Minute))
	if err != nil || open == nil || open.ID != grant.ID {
		t.Fatalf("grant after owner delete: got=%+v err=%v", open, err)
	}
	if open.GrantedBy != "" || open.GrantedByName != "" {
		t.Errorf("expected empty GrantedBy/GrantedByName after owner delete, got %q/%q", open.GrantedBy, open.GrantedByName)
	}

	// Delete the admin's account: grant and use survive with admin_id = NULL.
	if err := s.DeleteAccountAtomic(admin2.ID); err != nil {
		t.Fatalf("delete admin2: %v", err)
	}
	openList, _, usesByGrant, err := s.ListWorkspaceSupportAccess(ws.ID, t0.Add(3*time.Minute))
	if err != nil || openList == nil {
		t.Fatalf("ListWorkspaceSupportAccess: open=%+v err=%v", openList, err)
	}
	uses := usesByGrant[grant.ID]
	if len(uses) != 1 {
		t.Fatalf("expected 1 preserved use after admin delete, got %d", len(uses))
	}
	if uses[0].AdminID != "" || uses[0].AdminName != "" {
		t.Errorf("expected empty AdminID/AdminName after admin delete, got %q/%q", uses[0].AdminID, uses[0].AdminName)
	}

	// Soft-deleting the workspace hides the grant from ListOpenSupportGrants and OpenSupportGrantQ.
	if err := s.DeleteWorkspace(ws.Slug); err != nil {
		t.Fatalf("DeleteWorkspace: %v", err)
	}
	if live, err := s.OpenSupportGrantQ(s.Q(), ws.ID, t0.Add(4*time.Minute)); err != nil || live != nil {
		t.Fatalf("soft-deleted workspace open grant: got=%+v err=%v, want nil", live, err)
	}
	allOpen, err := s.ListOpenSupportGrants(t0.Add(4 * time.Minute))
	if err != nil {
		t.Fatalf("ListOpenSupportGrants: %v", err)
	}
	for _, g := range allOpen {
		if g.WorkspaceID == ws.ID {
			t.Fatalf("soft-deleted workspace appeared in ListOpenSupportGrants: %+v", g)
		}
	}

	// Hard-purging the soft-deleted workspace removes both grant and use rows cleanly.
	if err := s.PurgeWorkspaceData(ws.ID); err != nil {
		t.Fatalf("PurgeWorkspaceData: %v", err)
	}
	var grantCount, useCount int
	if err := s.db.QueryRow(s.q(`SELECT COUNT(*) FROM support_access_grants WHERE workspace_id = ?`), ws.ID).Scan(&grantCount); err != nil {
		t.Fatalf("count grants: %v", err)
	}
	if err := s.db.QueryRow(s.q(`SELECT COUNT(*) FROM support_access_uses WHERE grant_id = ?`), grant.ID).Scan(&useCount); err != nil {
		t.Fatalf("count uses: %v", err)
	}
	if grantCount != 0 || useCount != 0 {
		t.Fatalf("after purge: grants=%d uses=%d, want 0/0", grantCount, useCount)
	}
}
