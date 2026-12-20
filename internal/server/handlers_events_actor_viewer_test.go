package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/events"
	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestSSEWireEvent(t *testing.T) {
	cases := []struct {
		name        string
		sseUserID   string
		actorUserID string
		wantViewer  bool
	}{
		{
			name:        "matching subscriber sets ActorIsViewer",
			sseUserID:   "user-a",
			actorUserID: "user-a",
			wantViewer:  true,
		},
		{
			name:        "different subscriber leaves ActorIsViewer false",
			sseUserID:   "user-b",
			actorUserID: "user-a",
			wantViewer:  false,
		},
		{
			name:        "empty subscriber leaves ActorIsViewer false",
			sseUserID:   "",
			actorUserID: "user-a",
			wantViewer:  false,
		},
		{
			name:        "empty actor leaves ActorIsViewer false",
			sseUserID:   "user-a",
			actorUserID: "",
			wantViewer:  false,
		},
		{
			name:        "both empty leaves ActorIsViewer false",
			sseUserID:   "",
			actorUserID: "",
			wantViewer:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := events.Event{
				ID:          7,
				Type:        events.CommentCreated,
				WorkspaceID: "ws-1",
				ItemID:      "item-1",
				Collection:  "tasks",
				Actor:       "user",
				ActorName:   "Alice",
				ActorUserID: tc.actorUserID,
			}

			got := sseWireEvent(tc.sseUserID, in)

			if got.ActorIsViewer != tc.wantViewer {
				t.Errorf("ActorIsViewer = %v, want %v", got.ActorIsViewer, tc.wantViewer)
			}
			if got.ActorUserID != "" {
				t.Errorf("returned ActorUserID = %q, want empty", got.ActorUserID)
			}
			if in.ActorUserID != tc.actorUserID {
				t.Errorf("input event was mutated: ActorUserID = %q, want %q", in.ActorUserID, tc.actorUserID)
			}
			if in.ActorIsViewer {
				t.Errorf("input event was mutated: ActorIsViewer = true, want false")
			}

			wire, err := json.Marshal(got)
			if err != nil {
				t.Fatalf("marshal wire event: %v", err)
			}
			if strings.Contains(string(wire), "actor_user_id") {
				t.Errorf("marshaled wire event leaked actor_user_id: %s", wire)
			}
			if tc.wantViewer && !strings.Contains(string(wire), `"actor_is_viewer":true`) {
				t.Errorf("marshaled wire event missing actor_is_viewer:true: %s", wire)
			}
			if !tc.wantViewer && strings.Contains(string(wire), "actor_is_viewer") {
				t.Errorf("marshaled wire event should omit actor_is_viewer when false: %s", wire)
			}
		})
	}
}

func TestSSEWireEventConcurrent(t *testing.T) {
	shared := events.Event{
		ID:          99,
		Type:        events.ItemUpdated,
		WorkspaceID: "ws-1",
		ItemID:      "item-1",
		Actor:       "user",
		ActorUserID: "user-actor",
	}

	const iterations = 1000
	var wg sync.WaitGroup
	wg.Add(2)

	errCh := make(chan string, 4)

	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			got := sseWireEvent("user-actor", shared)
			if !got.ActorIsViewer || got.ActorUserID != "" {
				errCh <- "actor goroutine saw wrong wire event"
				return
			}
		}
	}()

	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			got := sseWireEvent("user-other", shared)
			if got.ActorIsViewer || got.ActorUserID != "" {
				errCh <- "other goroutine saw wrong wire event"
				return
			}
		}
	}()

	wg.Wait()
	close(errCh)
	for msg := range errCh {
		t.Fatal(msg)
	}
	if shared.ActorUserID != "user-actor" || shared.ActorIsViewer {
		t.Fatalf("shared event was mutated: %+v", shared)
	}
}

type rawSSEFrame struct {
	Event string
	ID    string
	Data  string
	Raw   string
}

func readRawStreamFrames(resp *http.Response) <-chan rawSSEFrame {
	frames := make(chan rawSSEFrame, 64)
	go func() {
		defer close(frames)
		sc := bufio.NewScanner(resp.Body)
		var cur rawSSEFrame
		var rawBuf strings.Builder
		hasField := false
		for sc.Scan() {
			line := sc.Text()
			if line == "" {
				if hasField {
					cur.Raw = rawBuf.String()
					frames <- cur
					cur = rawSSEFrame{}
					rawBuf.Reset()
					hasField = false
				}
				continue
			}
			rawBuf.WriteString(line)
			rawBuf.WriteByte('\n')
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
				cur.ID = strings.TrimSpace(val)
				hasField = true
			}
		}
	}()
	return frames
}

func awaitRawFrame(t *testing.T, frames <-chan rawSSEFrame, wantEvent, label string) rawSSEFrame {
	t.Helper()
	deadline := time.After(4 * time.Second)
	for {
		select {
		case f, ok := <-frames:
			if !ok {
				t.Fatalf("%s: stream closed before receiving %q", label, wantEvent)
			}
			if strings.Contains(f.Raw, "actor_user_id") {
				t.Fatalf("%s: raw SSE frame leaked actor_user_id: %q", label, f.Raw)
			}
			if f.Event == wantEvent {
				return f
			}
		case <-deadline:
			t.Fatalf("%s: timed out waiting for %q", label, wantEvent)
			return rawSSEFrame{}
		}
	}
}

func TestSSEActorViewerStreamLiveAndReplay(t *testing.T) {
	t.Setenv("PAD_DISABLE_RATE_LIMITS", "1")

	srv := testServerWithCollab(t)
	srv.SetEventBus(events.New())
	nowFn, _ := newTestClock(time.Date(2031, 10, 1, 10, 0, 0, 0, time.UTC))
	srv.clock.Store(&nowFn)

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	createUser := func(email, name, role string) *models.User {
		t.Helper()
		u, err := srv.store.CreateUser(models.UserCreate{
			Email: email, Name: name, Password: "correct-horse-battery-staple", Role: role,
		})
		if err != nil {
			t.Fatalf("create user %s: %v", email, err)
		}
		return u
	}

	owner := createUser("owner-actor-viewer@example.com", "Owner", "member")
	actorMember := createUser("actor-member@example.com", "Actor Member", "member")
	otherMember := createUser("other-member@example.com", "Other Member", "member")
	guest := createUser("item-guest@example.com", "Item Guest", "member")
	restricted := createUser("restricted-member@example.com", "Restricted Member", "member")
	admin := createUser("support-admin@example.com", "Support Admin", "admin")

	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Actor Viewer WS", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("create ws: %v", err)
	}
	for _, m := range []struct {
		id   string
		role string
	}{
		{owner.ID, "owner"},
		{actorMember.ID, "editor"},
		{otherMember.ID, "editor"},
		{restricted.ID, "editor"},
	} {
		if err := srv.store.AddWorkspaceMember(ws.ID, m.id, m.role); err != nil {
			t.Fatalf("add workspace member: %v", err)
		}
	}

	targetColl, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{Name: "Tasks", Slug: "tasks", Prefix: "TASK"})
	if err != nil {
		t.Fatalf("create tasks collection: %v", err)
	}
	otherColl, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{Name: "Notes", Slug: "notes", Prefix: "NOTE"})
	if err != nil {
		t.Fatalf("create notes collection: %v", err)
	}

	item, err := srv.store.CreateItem(ws.ID, targetColl.ID, models.ItemCreate{Title: "Original Title"})
	if err != nil {
		t.Fatalf("create item: %v", err)
	}

	// Item-grant guest: granted access only to the target item.
	if _, err := srv.store.CreateItemGrant(ws.ID, item.ID, guest.ID, "view", owner.ID); err != nil {
		t.Fatalf("create item grant for guest: %v", err)
	}

	// Restricted member: collection access narrowed to otherColl, plus an item grant on the target item.
	if err := srv.store.SetMemberCollectionAccess(ws.ID, restricted.ID, "specific", []string{otherColl.ID}); err != nil {
		t.Fatalf("set restricted collection access: %v", err)
	}
	if _, err := srv.store.CreateItemGrant(ws.ID, item.ID, restricted.ID, "view", owner.ID); err != nil {
		t.Fatalf("create item grant for restricted member: %v", err)
	}

	// Admin in support view: open support grant on the workspace (cookie auth required).
	if _, _, err := srv.store.CreateSupportGrant(ws.ID, owner.ID, "actor viewer sse test", time.Hour, nowFn()); err != nil {
		t.Fatalf("create support grant: %v", err)
	}

	// Legacy workspace token with no user (user_id NULL).
	legacyTok, err := srv.store.CreateAPIToken(owner.ID, models.APITokenCreate{Name: "legacy-ws-token", WorkspaceID: ws.ID}, 0, 0)
	if err != nil {
		t.Fatalf("create legacy token: %v", err)
	}
	if _, err := srv.store.DB().Exec(`UPDATE api_tokens SET user_id = NULL WHERE id = ?`, legacyTok.ID); err != nil {
		t.Fatalf("detach legacy token user: %v", err)
	}

	actorPAT, err := srv.store.CreateAPIToken(actorMember.ID, models.APITokenCreate{Name: "actor-pat", WorkspaceID: ws.ID}, 0, 0)
	if err != nil {
		t.Fatalf("create actor PAT: %v", err)
	}

	makeCookie := func(userID string) *http.Cookie {
		t.Helper()
		sess, err := srv.store.CreateSession(userID, "web-test", "127.0.0.1", "actor-viewer-ua", webSessionTTL)
		if err != nil {
			t.Fatalf("create session for %s: %v", userID, err)
		}
		return &http.Cookie{Name: sessionCookieName(false), Value: sess}
	}

	type subscriberSpec struct {
		name       string
		cookie     *http.Cookie
		bearer     string
		wantViewer bool
	}

	subscribers := []subscriberSpec{
		{name: "acting workspace member", cookie: makeCookie(actorMember.ID), wantViewer: true},
		{name: "other workspace member", cookie: makeCookie(otherMember.ID), wantViewer: false},
		{name: "item-grant guest", cookie: makeCookie(guest.ID), wantViewer: false},
		{name: "restricted member", cookie: makeCookie(restricted.ID), wantViewer: false},
		{name: "admin support view", cookie: makeCookie(admin.ID), wantViewer: false},
		{name: "legacy workspace token", bearer: legacyTok.Token, wantViewer: false},
	}

	openStream := func(spec subscriberSpec, lastEventID string) (*http.Response, <-chan rawSSEFrame, context.CancelFunc) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/events?workspace="+ws.Slug, nil)
		if err != nil {
			cancel()
			t.Fatalf("%s: new request: %v", spec.name, err)
		}
		if spec.cookie != nil {
			req.AddCookie(spec.cookie)
		}
		if spec.bearer != "" {
			req.Header.Set("Authorization", "Bearer "+spec.bearer)
		}
		req.Header.Set("User-Agent", "actor-viewer-ua")
		if lastEventID != "" {
			req.Header.Set("Last-Event-ID", lastEventID)
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			cancel()
			t.Fatalf("%s: open SSE: %v", spec.name, err)
		}
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			cancel()
			t.Fatalf("%s: open SSE status = %d, body = %s", spec.name, resp.StatusCode, string(body))
		}
		frames := readRawStreamFrames(resp)
		awaitRawFrame(t, frames, "connected", spec.name+" connect")
		return resp, frames, cancel
	}

	// Open live streams for all subscriber classes.
	type liveStream struct {
		spec   subscriberSpec
		resp   *http.Response
		frames <-chan rawSSEFrame
		cancel context.CancelFunc
	}
	liveStreams := make([]liveStream, 0, len(subscribers))
	for _, spec := range subscribers {
		resp, frames, cancel := openStream(spec, "")
		liveStreams = append(liveStreams, liveStream{spec: spec, resp: resp, frames: frames, cancel: cancel})
	}
	defer func() {
		for _, ls := range liveStreams {
			ls.cancel()
			ls.resp.Body.Close()
		}
	}()

	// Establish a replay cursor before the acting member's comment and PATCH.
	if err := srv.events.Publish(events.Event{
		Type:        events.ItemUpdated,
		WorkspaceID: ws.ID,
		ItemID:      item.ID,
		Collection:  targetColl.Slug,
		Title:       item.Title,
		Actor:       "system",
	}); err != nil {
		t.Fatalf("publish marker event: %v", err)
	}
	var replayCursor string
	for i, ls := range liveStreams {
		f := awaitRawFrame(t, ls.frames, events.ItemUpdated, ls.spec.name+" marker")
		if i == 0 {
			replayCursor = f.ID
		}
	}
	if replayCursor == "" {
		t.Fatal("marker event did not carry an SSE id for replay")
	}

	doActorRequest := func(method, path string, payload any) {
		t.Helper()
		bodyBytes, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		req, err := http.NewRequest(method, ts.URL+path, bytes.NewReader(bodyBytes))
		if err != nil {
			t.Fatalf("new %s %s: %v", method, path, err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+actorPAT.Token)
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("%s %s status = %d, body = %s", method, path, resp.StatusCode, string(body))
		}
	}

	// Acting member posts a comment and PATCHes the item.
	doActorRequest(http.MethodPost, "/api/v1/workspaces/"+ws.Slug+"/items/"+item.Ref+"/comments", map[string]any{
		"body": "Checking unread badge",
	})
	doActorRequest(http.MethodPatch, "/api/v1/workspaces/"+ws.Slug+"/items/"+item.Ref, map[string]any{
		"title": "Updated Title",
	})

	assertFrame := func(phase, subName string, wantViewer bool, f rawSSEFrame) {
		t.Helper()
		if strings.Contains(f.Raw, "actor_user_id") {
			t.Errorf("%s [%s] %s leaked actor_user_id in raw bytes: %q", phase, subName, f.Event, f.Raw)
		}
		hasViewerTrue := strings.Contains(f.Data, `"actor_is_viewer":true`)
		if wantViewer && !hasViewerTrue {
			t.Errorf("%s [%s] %s expected actor_is_viewer:true, got data: %s", phase, subName, f.Event, f.Data)
		}
		if !wantViewer && strings.Contains(f.Data, "actor_is_viewer") {
			t.Errorf("%s [%s] %s should not contain actor_is_viewer, got data: %s", phase, subName, f.Event, f.Data)
		}
	}

	// Verify LIVE delivery for every subscriber class.
	for _, ls := range liveStreams {
		commentFrame := awaitRawFrame(t, ls.frames, events.CommentCreated, "live "+ls.spec.name)
		assertFrame("live", ls.spec.name, ls.spec.wantViewer, commentFrame)

		updateFrame := awaitRawFrame(t, ls.frames, events.ItemUpdated, "live "+ls.spec.name)
		assertFrame("live", ls.spec.name, ls.spec.wantViewer, updateFrame)
	}

	// Close live streams before reconnecting for replay so connection limits are never tight.
	for _, ls := range liveStreams {
		ls.cancel()
		ls.resp.Body.Close()
	}

	// Verify REPLAY delivery (reconnect with Last-Event-ID) for every subscriber class.
	for _, spec := range subscribers {
		resp, frames, cancel := openStream(spec, replayCursor)

		commentFrame := awaitRawFrame(t, frames, events.CommentCreated, "replay "+spec.name)
		assertFrame("replay", spec.name, spec.wantViewer, commentFrame)

		updateFrame := awaitRawFrame(t, frames, events.ItemUpdated, "replay "+spec.name)
		assertFrame("replay", spec.name, spec.wantViewer, updateFrame)

		cancel()
		resp.Body.Close()
	}
}
