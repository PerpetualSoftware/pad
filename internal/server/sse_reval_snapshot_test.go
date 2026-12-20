package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

type sseRevalFixture struct {
	srv    *Server
	ws     *models.Workspace
	member *models.User
	admin  *models.User
}

// newSSERevalFixture: a workspace with an editor member, an open support
// grant, and a non-member admin the grant applies to.
func newSSERevalFixture(t *testing.T) sseRevalFixture {
	t.Helper()
	srv := testServer(t)
	owner, err := srv.store.CreateUser(models.UserCreate{
		Email: "owner-reval@example.com", Name: "Owner", Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	member, err := srv.store.CreateUser(models.UserCreate{
		Email: "member-reval@example.com", Name: "Member", Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create member: %v", err)
	}
	admin, err := srv.store.CreateUser(models.UserCreate{
		Email: "admin-reval@example.com", Name: "Admin", Password: "correct-horse-battery-staple", Role: "admin",
	})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Reval WS", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("create ws: %v", err)
	}
	if err := srv.store.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
		t.Fatalf("add owner: %v", err)
	}
	if err := srv.store.AddWorkspaceMember(ws.ID, member.ID, "editor"); err != nil {
		t.Fatalf("add member: %v", err)
	}
	if _, _, err := srv.store.CreateSupportGrant(ws.ID, owner.ID, "reval test", time.Hour, srv.now()); err != nil {
		t.Fatalf("create support grant: %v", err)
	}
	return sseRevalFixture{srv: srv, ws: ws, member: member, admin: admin}
}

func (f sseRevalFixture) req(u *models.User) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/events?workspace="+f.ws.Slug, nil)
	return req.WithContext(context.WithValue(req.Context(), ctxCurrentUser, u))
}

// A read sent to the pool from inside the tick's snapshot needs a second
// connection while the snapshot holds the first. With a one-connection pool
// that read can never be served, so any such read hangs the tick here.
func TestSSERevalRead_DoesNotReadThroughThePoolInsideTheSnapshot(t *testing.T) {
	f := newSSERevalFixture(t)
	f.srv.store.DB().SetMaxOpenConns(1)
	// Lifting the cap frees a stalled read, so a failure reports instead of
	// hanging the package's cleanup.
	t.Cleanup(func() { f.srv.store.DB().SetMaxOpenConns(0) })

	for _, tc := range []struct {
		name      string
		user      *models.User
		wantGrant bool
	}{
		{"member", f.member, false},
		{"support-view admin", f.admin, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			type result struct {
				ok    bool
				grant *models.SupportAccessGrant
			}
			done := make(chan result, 1)
			go func() {
				ok, grant, _ := f.srv.sseRevalRead(f.req(tc.user), f.ws.ID, false)
				done <- result{ok, grant}
			}()
			select {
			case res := <-done:
				if !res.ok {
					t.Fatalf("access = false, want true")
				}
				if (res.grant != nil) != tc.wantGrant {
					t.Fatalf("grant = %v, want present=%v", res.grant, tc.wantGrant)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("revalidation read stalled with a one-connection pool: a read inside the snapshot went to the pool")
			}
		})
	}
}

// When the snapshot cannot be opened the tick reads nothing: a support view
// closes, and any other stream stays open with every event denied and the
// epoch not compared, with no support grant announced.
func TestSSERevalRead_SnapshotFailureFailsClosed(t *testing.T) {
	f := newSSERevalFixture(t)
	fault := func() error { return errors.New("snapshot unavailable") }
	f.srv.sseRevalSnapshotFault.Store(&fault)

	if ok, _, _ := f.srv.sseRevalRead(f.req(f.admin), f.ws.ID, true); ok {
		t.Fatal("support view stayed open when the snapshot could not be opened")
	}

	for _, tc := range []struct {
		name string
		user *models.User
	}{
		{"member", f.member},
		{"admin not yet a support view", f.admin},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ok, grant, vis := f.srv.sseRevalRead(f.req(tc.user), f.ws.ID, false)
			if !ok {
				t.Fatal("access = false, want the stream kept open")
			}
			if grant != nil {
				t.Fatalf("grant = %+v, want none announced without a snapshot", grant)
			}
			if !vis.degraded {
				t.Fatal("visibility not degraded: the epoch would be compared")
			}
			if vis.visibleSlugSet == nil || len(vis.visibleSlugSet) != 0 || !vis.isGuest {
				t.Fatalf("visibility not deny-all: slugs=%v isGuest=%v", vis.visibleSlugSet, vis.isGuest)
			}
		})
	}
}
