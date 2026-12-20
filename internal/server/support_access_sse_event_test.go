package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/events"
	"github.com/PerpetualSoftware/pad/internal/models"
)

type testSSEFrame struct {
	Event string
	Data  string
	HasID bool
	ID    string
}

func startSSEReader(resp *http.Response) <-chan testSSEFrame {
	frames := make(chan testSSEFrame, 64)
	go func() {
		defer close(frames)
		sc := bufio.NewScanner(resp.Body)
		var cur testSSEFrame
		hasField := false
		for sc.Scan() {
			line := sc.Text()
			if line == "" {
				if hasField {
					frames <- cur
					cur = testSSEFrame{}
					hasField = false
				}
				continue
			}
			if strings.HasPrefix(line, ":") {
				continue
			}
			if val, ok := strings.CutPrefix(line, "event:"); ok {
				cur.Event = strings.TrimSpace(val)
				hasField = true
			} else if val, ok := strings.CutPrefix(line, "data:"); ok {
				if cur.Data != "" {
					cur.Data += "\n"
				}
				cur.Data += strings.TrimSpace(val)
				hasField = true
			} else if val, ok := strings.CutPrefix(line, "id:"); ok {
				cur.HasID = true
				cur.ID = strings.TrimSpace(val)
				hasField = true
			}
		}
	}()
	return frames
}

func nextSSEFrame(t *testing.T, frames <-chan testSSEFrame, label string) testSSEFrame {
	t.Helper()
	select {
	case f, ok := <-frames:
		if !ok {
			t.Fatalf("%s: SSE stream closed unexpectedly", label)
		}
		return f
	case <-time.After(3 * time.Second):
		t.Fatalf("%s: timed out waiting for SSE frame", label)
		return testSSEFrame{}
	}
}

func assertSupportViewFrame(t *testing.T, f testSSEFrame, wantExpiry, label string) {
	t.Helper()
	if f.Event != "support_view" {
		t.Fatalf("%s: got event %q, want %q", label, f.Event, "support_view")
	}
	if f.HasID {
		t.Fatalf("%s: support_view must not carry an id field, got id=%q", label, f.ID)
	}
	var body struct {
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.Unmarshal([]byte(f.Data), &body); err != nil {
		t.Fatalf("%s: unmarshal support_view data %q: %v", label, f.Data, err)
	}
	if body.ExpiresAt != wantExpiry {
		t.Fatalf("%s: expires_at = %q, want %q", label, body.ExpiresAt, wantExpiry)
	}
}

func TestSupportAccess_SSEEvent(t *testing.T) {
	t.Setenv("PAD_DISABLE_RATE_LIMITS", "1")

	prevSSE := sseMembershipRevalInterval
	sseMembershipRevalInterval = 30 * time.Millisecond
	t.Cleanup(func() { sseMembershipRevalInterval = prevSSE })

	srv := testServerWithCollab(t)
	srv.SetEventBus(events.New())
	nowFn, _ := newTestClock(time.Date(2031, 10, 1, 10, 0, 0, 0, time.UTC))
	srv.clock.Store(&nowFn)

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	owner, err := srv.store.CreateUser(models.UserCreate{
		Email: "owner-sv-sse@example.com", Name: "Owner", Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	member, err := srv.store.CreateUser(models.UserCreate{
		Email: "member-sv-sse@example.com", Name: "Member", Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create member: %v", err)
	}
	guest, err := srv.store.CreateUser(models.UserCreate{
		Email: "guest-sv-sse@example.com", Name: "Guest", Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create guest: %v", err)
	}
	admin, err := srv.store.CreateUser(models.UserCreate{
		Email: "admin-sv-sse@example.com", Name: "Admin", Password: "correct-horse-battery-staple", Role: "admin",
	})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}

	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Support SSE WS", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("create ws: %v", err)
	}
	if err := srv.store.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
		t.Fatalf("add owner: %v", err)
	}
	if err := srv.store.AddWorkspaceMember(ws.ID, member.ID, "editor"); err != nil {
		t.Fatalf("add member: %v", err)
	}

	collVisible, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{Name: "Visible", Slug: "visible", Prefix: "VIS"})
	if err != nil {
		t.Fatalf("create visible coll: %v", err)
	}
	collHidden, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{Name: "Hidden", Slug: "hidden", Prefix: "HID"})
	if err != nil {
		t.Fatalf("create hidden coll: %v", err)
	}
	itemVisible, err := srv.store.CreateItem(ws.ID, collVisible.ID, models.ItemCreate{Title: "Visible Item"})
	if err != nil {
		t.Fatalf("create visible item: %v", err)
	}
	itemHidden, err := srv.store.CreateItem(ws.ID, collHidden.ID, models.ItemCreate{Title: "Hidden Item"})
	if err != nil {
		t.Fatalf("create hidden item: %v", err)
	}
	if _, err := srv.store.CreateCollectionGrant(ws.ID, collVisible.ID, guest.ID, "view", owner.ID); err != nil {
		t.Fatalf("grant guest collection: %v", err)
	}

	grant, _, err := srv.store.CreateSupportGrant(ws.ID, owner.ID, "sse test", time.Hour, nowFn())
	if err != nil {
		t.Fatalf("create grant: %v", err)
	}
	wantExpiry := grant.ExpiresAt.UTC().Format(time.RFC3339)

	makeCookie := func(userID string) *http.Cookie {
		t.Helper()
		sess, err := srv.store.CreateSession(userID, "web-test", "127.0.0.1", "sv-sse-ua", webSessionTTL)
		if err != nil {
			t.Fatalf("create session for %s: %v", userID, err)
		}
		return &http.Cookie{Name: sessionCookieName(false), Value: sess}
	}
	ownerCookie := makeCookie(owner.ID)
	memberCookie := makeCookie(member.ID)
	guestCookie := makeCookie(guest.ID)
	adminCookie := makeCookie(admin.ID)

	memberPAT, err := srv.store.CreateAPIToken(member.ID, models.APITokenCreate{Name: "member-pat", WorkspaceID: ws.ID}, 0, 0)
	if err != nil {
		t.Fatalf("create member pat: %v", err)
	}

	openSSE := func(t *testing.T, cookie *http.Cookie, bearer string) (*http.Response, <-chan testSSEFrame, context.CancelFunc) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/events?workspace="+ws.Slug, nil)
		if err != nil {
			cancel()
			t.Fatalf("new sse req: %v", err)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		req.Header.Set("User-Agent", "sv-sse-ua")
		resp, err := ts.Client().Do(req)
		if err != nil {
			cancel()
			t.Fatalf("open sse: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			cancel()
			t.Fatalf("open sse status = %d, want 200", resp.StatusCode)
		}
		return resp, startSSEReader(resp), cancel
	}

	t.Run("connect as support view emits support_view before connected", func(t *testing.T) {
		resp, frames, cancel := openSSE(t, adminCookie, "")
		defer func() {
			cancel()
			resp.Body.Close()
		}()

		first := nextSSEFrame(t, frames, "first frame")
		assertSupportViewFrame(t, first, wantExpiry, "connect support_view")

		second := nextSSEFrame(t, frames, "second frame")
		if second.Event != "connected" {
			t.Fatalf("second frame = %q, want connected", second.Event)
		}

		// Several revalidation ticks pass: no second support_view.
		time.Sleep(150 * time.Millisecond)
		srv.events.Publish(events.Event{
			Type:        events.ItemUpdated,
			WorkspaceID: ws.ID,
			ItemID:      itemVisible.ID,
			Collection:  collVisible.Slug,
		})
		for {
			f := nextSSEFrame(t, frames, "witness after connect ticks")
			if f.Event == "support_view" {
				t.Fatalf("unexpected duplicate support_view on revalidation tick")
			}
			if f.Event == string(events.ItemUpdated) {
				break
			}
		}
	})

	t.Run("restricted admin member removed emits one support_view before sync_required", func(t *testing.T) {
		if err := srv.store.AddWorkspaceMember(ws.ID, admin.ID, "editor"); err != nil {
			t.Fatalf("add admin member: %v", err)
		}
		t.Cleanup(func() { _ = srv.store.RemoveWorkspaceMember(ws.ID, admin.ID) })
		if err := srv.store.SetMemberCollectionAccess(ws.ID, admin.ID, "specific", []string{collVisible.ID}); err != nil {
			t.Fatalf("restrict admin collection access: %v", err)
		}

		resp, frames, cancel := openSSE(t, adminCookie, "")
		defer func() {
			cancel()
			resp.Body.Close()
		}()

		first := nextSSEFrame(t, frames, "member connect")
		if first.Event != "connected" {
			t.Fatalf("member connect got %q, want connected (no support_view)", first.Event)
		}

		// Let ticks run while still a member: no support_view.
		time.Sleep(100 * time.Millisecond)
		srv.events.Publish(events.Event{
			Type:        events.ItemUpdated,
			WorkspaceID: ws.ID,
			ItemID:      itemVisible.ID,
			Collection:  collVisible.Slug,
		})
		for {
			f := nextSSEFrame(t, frames, "pre-removal witness")
			if f.Event == "support_view" {
				t.Fatalf("unexpected support_view while admin is still a member")
			}
			if f.Event == string(events.ItemUpdated) {
				break
			}
		}

		// Remove admin as a member while grant is open.
		if err := srv.store.RemoveWorkspaceMember(ws.ID, admin.ID); err != nil {
			t.Fatalf("remove admin member: %v", err)
		}

		svCount := 0
		gotSync := false
		for !gotSync {
			f := nextSSEFrame(t, frames, "post-removal transition")
			switch f.Event {
			case "support_view":
				assertSupportViewFrame(t, f, wantExpiry, "transition support_view")
				svCount++
			case "sync_required":
				if svCount != 1 {
					t.Fatalf("sync_required arrived before support_view (svCount=%d)", svCount)
				}
				gotSync = true
			}
		}

		// Several more ticks pass: still exactly one support_view, and previously hidden collection is now delivered.
		time.Sleep(150 * time.Millisecond)
		srv.events.Publish(events.Event{
			Type:        events.ItemUpdated,
			WorkspaceID: ws.ID,
			ItemID:      itemHidden.ID,
			Collection:  collHidden.Slug,
		})
		for {
			f := nextSSEFrame(t, frames, "post-transition witness")
			if f.Event == "support_view" {
				svCount++
			}
			if f.Event == string(events.ItemUpdated) && strings.Contains(f.Data, itemHidden.ID) {
				break
			}
		}
		if svCount != 1 {
			t.Fatalf("support_view count = %d, want 1", svCount)
		}
	})

	t.Run("all-access admin member removed still emits support_view without scope change", func(t *testing.T) {
		if err := srv.store.AddWorkspaceMember(ws.ID, admin.ID, "editor"); err != nil {
			t.Fatalf("add admin member: %v", err)
		}
		t.Cleanup(func() { _ = srv.store.RemoveWorkspaceMember(ws.ID, admin.ID) })

		resp, frames, cancel := openSSE(t, adminCookie, "")
		defer func() {
			cancel()
			resp.Body.Close()
		}()

		first := nextSSEFrame(t, frames, "all-access member connect")
		if first.Event != "connected" {
			t.Fatalf("all-access member connect got %q, want connected", first.Event)
		}

		time.Sleep(100 * time.Millisecond)
		srv.events.Publish(events.Event{
			Type:        events.ItemUpdated,
			WorkspaceID: ws.ID,
			ItemID:      itemVisible.ID,
			Collection:  collVisible.Slug,
		})
		for {
			f := nextSSEFrame(t, frames, "all-access pre-removal witness")
			if f.Event == "support_view" {
				t.Fatalf("unexpected support_view while admin is still an all-access member")
			}
			if f.Event == string(events.ItemUpdated) {
				break
			}
		}

		if err := srv.store.RemoveWorkspaceMember(ws.ID, admin.ID); err != nil {
			t.Fatalf("remove all-access admin member: %v", err)
		}

		f := nextSSEFrame(t, frames, "all-access transition support_view")
		assertSupportViewFrame(t, f, wantExpiry, "all-access support_view")

		// Several more ticks pass: no duplicate support_view.
		time.Sleep(150 * time.Millisecond)
		srv.events.Publish(events.Event{
			Type:        events.ItemUpdated,
			WorkspaceID: ws.ID,
			ItemID:      itemVisible.ID,
			Collection:  collVisible.Slug,
		})
		for {
			f := nextSSEFrame(t, frames, "all-access post-transition witness")
			if f.Event == "support_view" {
				t.Fatalf("unexpected duplicate support_view for all-access transition")
			}
			if f.Event == string(events.ItemUpdated) {
				break
			}
		}
	})

	t.Run("never sent to owner, member, guest share, or bearer caller while grant is open", func(t *testing.T) {
		cases := []struct {
			name   string
			cookie *http.Cookie
			bearer string
		}{
			{name: "owner", cookie: ownerCookie},
			{name: "member", cookie: memberCookie},
			{name: "guest", cookie: guestCookie},
			{name: "bearer", bearer: memberPAT.Token},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				resp, frames, cancel := openSSE(t, tc.cookie, tc.bearer)
				defer func() {
					cancel()
					resp.Body.Close()
				}()

				first := nextSSEFrame(t, frames, tc.name+" connect")
				if first.Event != "connected" {
					t.Fatalf("%s: first frame = %q, want connected", tc.name, first.Event)
				}

				time.Sleep(120 * time.Millisecond)
				srv.events.Publish(events.Event{
					Type:        events.ItemUpdated,
					WorkspaceID: ws.ID,
					ItemID:      itemVisible.ID,
					Collection:  collVisible.Slug,
				})
				for {
					f := nextSSEFrame(t, frames, tc.name+" witness")
					if f.Event == "support_view" {
						t.Fatalf("%s: received forbidden support_view event", tc.name)
					}
					if f.Event == string(events.ItemUpdated) {
						break
					}
				}
			})
		}
	})

	runWindowTest := func(t *testing.T, targetStage string) {
		if err := srv.store.AddWorkspaceMember(ws.ID, admin.ID, "editor"); err != nil {
			t.Fatalf("add admin member: %v", err)
		}
		t.Cleanup(func() {
			srv.sseRevalReadHook.Store(nil)
			_ = srv.store.RemoveWorkspaceMember(ws.ID, admin.ID)
		})
		if err := srv.store.SetMemberCollectionAccess(ws.ID, admin.ID, "specific", []string{collVisible.ID}); err != nil {
			t.Fatalf("restrict admin collection access: %v", err)
		}

		resp, frames, cancel := openSSE(t, adminCookie, "")
		defer func() {
			cancel()
			resp.Body.Close()
		}()

		first := nextSSEFrame(t, frames, "member connect")
		if first.Event != "connected" {
			t.Fatalf("member connect got %q, want connected", first.Event)
		}

		var fired atomic.Bool
		hook := func(stage string) {
			if stage != targetStage {
				return
			}
			if !fired.CompareAndSwap(false, true) {
				return
			}
			if err := srv.store.RemoveWorkspaceMember(ws.ID, admin.ID); err != nil {
				t.Errorf("remove admin member at %s: %v", stage, err)
			}
		}
		srv.sseRevalReadHook.Store(&hook)

		for {
			f := nextSSEFrame(t, frames, "post-hook transition")
			if f.Event == "unauthorized" {
				t.Fatalf("unexpected unauthorized frame: %s", f.Data)
			}
			if f.Event == "support_view" || f.Event == "sync_required" {
				assertSupportViewFrame(t, f, wantExpiry, "post-hook support_view")
				break
			}
		}

		for {
			f := nextSSEFrame(t, frames, "post-hook sync_required")
			if f.Event == "unauthorized" {
				t.Fatalf("unexpected unauthorized frame: %s", f.Data)
			}
			if f.Event == "support_view" {
				t.Fatalf("unexpected duplicate support_view before sync_required")
			}
			if f.Event == "sync_required" {
				break
			}
		}

		if !fired.Load() {
			t.Fatalf("expected hook stage %q to fire", targetStage)
		}
	}

	t.Run("admin removed inside the tick read window (after access check) gets support_view before any sync_required", func(t *testing.T) {
		runWindowTest(t, "after_access_check")
	})

	t.Run("admin removed inside the tick read window (after support view read) gets support_view before any sync_required", func(t *testing.T) {
		runWindowTest(t, "after_support_view_read")
	})
}
