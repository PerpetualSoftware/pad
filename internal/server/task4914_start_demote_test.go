package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/collab"
	"github.com/PerpetualSoftware/pad/internal/models"
)

func startEditor(t *testing.T, f *startFixture) string {
	t.Helper()
	u := mustUser(t, f.srv, "edit@example.com", "editor", "")
	if err := f.srv.store.AddWorkspaceMember(f.ws.ID, u.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	return startToken(t, f.srv, u)
}
func startBody(t *testing.T, f *startFixture, it *models.Item, body string) *models.Item {
	t.Helper()
	got, err := f.srv.store.UpdateItem(it.ID, models.ItemUpdate{Content: &body, ForceVersion: true})
	if err != nil {
		t.Fatal(err)
	}
	return got
}
func assertStartWrite(t *testing.T, f *startFixture, it *models.Item, rr *httptest.ResponseRecorder, demoted bool, mode string) {
	t.Helper()
	if rr.Code != 200 {
		t.Fatalf("write: %d %s", rr.Code, rr.Body.String())
	}
	var out struct {
		Warnings struct {
			StartDemoted bool `json:"start_demoted"`
		} `json:"warnings"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Warnings.StartDemoted != demoted {
		t.Fatalf("warning: %s", rr.Body.String())
	}
	got, err := f.srv.store.GetItem(it.ID)
	if err != nil || startMode(got) != mode {
		t.Fatalf("stored: %+v %v", got, err)
	}
	if demoted {
		assertStartActivity(t, f.srv, it.ID, "")
	}
}
func assertStartActivity(t *testing.T, s *Server, id, actor string) {
	t.Helper()
	acts, err := s.store.ListDocumentActivity(id, models.ActivityListParams{})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, a := range acts {
		if strings.Contains(a.Metadata, "start: run → offer") && (actor == "" || a.Actor == actor) {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("demotion activities = %d: %+v", n, acts)
	}
}
func TestTask4914_StartDemote(t *testing.T) {
	for _, tc := range []struct {
		name   string
		owner  bool
		mode   string
		body   map[string]any
		demote bool
	}{
		{"EditorBodyDemotes", false, "run", map[string]any{"content": "new body"}, true},
		{"EditorArgumentsDemotes", false, "run", map[string]any{"fields_patch": map[string]any{"arguments": []any{map[string]any{"name": "target", "description": "Target"}}}}, true},
		{"OwnerBodyEditKeepsRun", true, "run", map[string]any{"content": "new body"}, false},
		{"OwnerArgumentsEditKeepsRun", true, "run", map[string]any{"fields_patch": map[string]any{"arguments": []any{map[string]any{"name": "target", "description": "Target"}}}}, false},
		{"TitleTagsPriorityKeepRun", false, "run", map[string]any{"title": "Renamed", "tags": []string{"tag"}, "fields_patch": map[string]any{"priority": "high"}}, false},
		{"SameBodyKeepsRun", false, "run", map[string]any{"content": "original"}, false},
		{"OfferUntouched", false, "offer", map[string]any{"content": "new body"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStartFixture(t)
			it := startBody(t, f, f.item(t, "Begin", tc.mode, "active", ""), "original")
			tok := startEditor(t, f)
			if tc.owner {
				tok = f.token
			}
			rr := f.request("PATCH", "/items/"+it.Ref, "", tok, tc.body)
			mode := tc.mode
			if tc.demote {
				mode = "offer"
			}
			assertStartWrite(t, f, it, rr, tc.demote, mode)
		})
	}
}
func TestTask4914_EditorBodyPlusRoleRefused(t *testing.T) {
	for _, route := range []string{"direct", "peerless", "applier"} {
		t.Run(route, func(t *testing.T) {
			f := newStartFixture(t)
			it := startBody(t, f, f.item(t, "Begin", "run", "active", ""), "original")
			if route != "direct" {
				startCollab(t, f)
				if route == "applier" {
					session, err := f.srv.store.CreateSession(f.owner.ID, "", "127.0.0.1", "", webSessionTTL)
					if err != nil {
						t.Fatal(err)
					}
					ts := httptest.NewServer(f.srv)
					t.Cleanup(ts.Close)
					conn, _, err := dialCollab(t, ts.URL, it.ID, []*http.Cookie{{Name: "pad_session", Value: session}}, "")
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(applierEcho(t, conn))
					waitForApplierPath(t, f.srv, f.ws.Slug, it.Slug, it.ID)
				}
			}
			role, err := f.srv.store.CreateAgentRole(f.ws.ID, models.AgentRoleCreate{Name: "Review", Slug: "review"})
			if err != nil {
				t.Fatal(err)
			}
			rr := f.request("PATCH", "/items/"+it.Ref, "", startEditor(t, f), map[string]any{"content": "changed", "agent_role_id": role.ID})
			if rr.Code != 403 || !strings.Contains(rr.Body.String(), "start_owner_only") {
				t.Fatalf("refusal: %d %s", rr.Code, rr.Body.String())
			}
			got, _ := f.srv.store.GetItem(it.ID)
			if got.Content != it.Content || got.Fields != it.Fields || got.AgentRoleID != nil {
				t.Fatalf("changed: %+v", got)
			}

		})
	}
}
func TestTask4914_PatchEndpointDemotes(t *testing.T) {
	f := newStartFixture(t)
	it := startBody(t, f, f.item(t, "Begin", "run", "active", ""), "alpha\nbeta\n")
	tok := startEditor(t, f)
	body := map[string]any{"edits": edits("beta", "B"), "expected_seq": it.Seq}
	for range 2 {
		rr := doRequestWithHeaders(f.srv, "POST", "/api/v1/workspaces/"+f.ws.Slug+"/items/"+it.Ref+"/patch", body, map[string]string{"Authorization": "Bearer " + tok, "Idempotency-Key": "demotion"})
		assertStartWrite(t, f, it, rr, true, "offer")
	}
}
func startCollab(t *testing.T, f *startFixture) {
	t.Helper()
	bus := collab.NewMemoryOpBus()
	t.Cleanup(bus.Close)
	rm := collab.NewRoomManager(f.srv.store, bus)
	t.Cleanup(rm.Close)
	f.srv.SetCollabRoomManager(rm)
}
func TestTask4914_ApplierDemotes(t *testing.T) {
	for _, patch := range []bool{false, true} {
		name := "ApplierRouteDemotes"
		if patch {
			name = "PatchViaApplierDemotes"
		}
		t.Run(name, func(t *testing.T) {
			f := newStartFixture(t)
			startCollab(t, f)
			it := startBody(t, f, f.item(t, "Begin", "run", "active", ""), "alpha\nbeta\n")
			tok := startEditor(t, f)
			session, err := f.srv.store.CreateSession(f.owner.ID, "", "127.0.0.1", "", webSessionTTL)
			if err != nil {
				t.Fatal(err)
			}
			ts := httptest.NewServer(f.srv)
			t.Cleanup(ts.Close)
			if patch {
				t.Cleanup(patchTab(t, ts.URL, it.ID, it.Content, "", http.Header{"Cookie": []string{"pad_session=" + session}}))
				deadline := time.Now().Add(applierProbeBudget)
				for !f.srv.collab.HasElectablePatchApplier(it.ID) {
					if time.Now().After(deadline) {
						t.Fatal("no patch applier")
					}
					time.Sleep(applierProbePoll)
				}
			} else {
				conn, _, err := dialCollab(t, ts.URL, it.ID, []*http.Cookie{{Name: "pad_session", Value: session}}, "")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(applierEcho(t, conn))
				waitForApplierPath(t, f.srv, f.ws.Slug, it.Slug, it.ID)
			}
			method, path, body := "PATCH", "/items/"+it.Ref, map[string]any{"content": "alpha\nB\n", "expected_seq": it.Seq}
			if patch {
				method = "POST"
				path += "/patch"
				body = map[string]any{"edits": edits("beta", "B"), "expected_seq": it.Seq}
			}
			rr := f.request(method, path, "", tok, body)
			assertStartWrite(t, f, it, rr, true, "offer")
			if !strings.Contains(rr.Body.String(), "applied_pending_flush") {
				t.Fatalf("not applier: %s", rr.Body.String())
			}
		})
	}
}
func TestTask4914_VersionRestore(t *testing.T) {
	for _, owner := range []bool{false, true} {
		name := "VersionRestoreByEditorDemotes"
		if owner {
			name = "VersionRestoreByOwnerKeepsRun"
		}
		t.Run(name, func(t *testing.T) {
			f := newStartFixture(t)
			it := startBody(t, f, f.item(t, "Begin", "run", "active", ""), "original")
			it = startBody(t, f, it, "current")
			vs, err := f.srv.store.ListItemVersions(it.ID)
			if err != nil {
				t.Fatal(err)
			}
			tok := startEditor(t, f)
			if owner {
				tok = f.token
			}
			rr := f.request("POST", "/items/"+it.Ref+"/versions/"+vs[0].ID+"/restore", "", tok, map[string]any{})
			mode := "offer"
			if owner {
				mode = "run"
			}
			assertStartWrite(t, f, it, rr, !owner, mode)
		})
	}
}
func TestTask4914_BuiltinUpdate(t *testing.T) {
	for _, owner := range []bool{false, true} {
		name := "BuiltinUpdateByEditorDemotes"
		if owner {
			name = "BuiltinUpdateByOwnerKeepsRun"
		}
		t.Run(name, func(t *testing.T) {
			f := newStartFixture(t)
			it, err := f.srv.store.CreateItem(f.ws.ID, f.coll.ID, models.ItemCreate{Title: "Begin", Fields: `{"start":"run","status":"active","invocation_slug":"begin"}`, BuiltinOrigin: &models.BuiltinOrigin{Key: "playbook/ship"}})
			if err != nil {
				t.Fatal(err)
			}
			staged := stageOldSeed(t, f.srv, *it, "playbook/ship", "old library body", nil)
			tok := startEditor(t, f)
			if owner {
				tok = f.token
			}
			rr := f.request("POST", "/items/"+it.Ref+"/builtin/update", "", tok, map[string]any{"expected_seq": staged.Seq})
			mode := "offer"
			if owner {
				mode = "run"
			}
			assertStartWrite(t, f, it, rr, !owner, mode)
		})
	}
}
func TestTask4914_SnapshotFlush(t *testing.T) {
	for _, same := range []bool{false, true} {
		name := "SnapshotFlushByOwnerDemotes"
		if same {
			name = "SnapshotFlushSameBodyKeepsRun"
		}
		t.Run(name, func(t *testing.T) {
			f := newStartFixture(t)
			startCollab(t, f)
			it := startBody(t, f, f.item(t, "Begin", "run", "active", ""), "original")
			cursor, err := f.srv.store.AppendYjsUpdate(it.ID, []byte{0, 2, 5, 1, 1, 0, 127, 0}, collab.DefaultSchemaVersion)
			if err != nil {
				t.Fatal(err)
			}
			session, err := f.srv.store.CreateSession(f.owner.ID, "", "127.0.0.1", "", webSessionTTL)
			if err != nil {
				t.Fatal(err)
			}
			body := "changed"
			mode := "offer"
			if same {
				body = it.Content
				mode = "run"
			}
			rr := doRequestWithHeaders(f.srv, "PATCH", "/api/v1/workspaces/"+f.ws.Slug+"/items/"+it.Ref+"?source=collab-snapshot", map[string]any{"content": body, "op_log_cursor": cursor}, map[string]string{"Cookie": "pad_session=" + session + "; pad_csrf=" + strings.Repeat("a", 64), "X-CSRF-Token": strings.Repeat("a", 64), "Origin": "http://example.com"})
			assertStartWrite(t, f, it, rr, !same, mode)
		})
	}
}
func TestTask4914_MaterializeDemotes(t *testing.T) {
	f := newStartFixture(t)
	startCollab(t, f)
	it := startBody(t, f, f.item(t, "Begin", "run", "active", ""), "original")
	if _, err := f.srv.store.AppendYjsUpdate(it.ID, []byte{0, 2, 5, 1, 1, 0, 127, 0}, collab.DefaultSchemaVersion); err != nil {
		t.Fatal(err)
	}
	before, err := f.srv.store.ListItemVersions(it.ID)
	if err != nil {
		t.Fatal(err)
	}
	r := newMaterializeRecovery(f.srv, &fakeMaterializer{}, materializeRecoveryConfig{})
	if got := r.process(it.ID); got != mrApplied {
		t.Fatalf("recovery: %v", got)
	}
	got, _ := f.srv.store.GetItem(it.ID)
	if startMode(got) != "offer" {
		t.Fatalf("start: %s", got.Fields)
	}
	assertStartActivity(t, f.srv, it.ID, "system")
	after, err := f.srv.store.ListItemVersions(it.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before)+1 {
		t.Fatalf("versions: %d -> %d", len(before), len(after))
	}
}

func TestTask4914_ArgumentsComparedAsValues(t *testing.T) {
	f := newStartFixture(t)
	it := f.item(t, "Begin", "run", "active", "")
	fields := `{"start":"run","status":"active","invocation_slug":"begin","arguments":[{"name":"target","description":"Target"}]}`
	var err error
	it, err = f.srv.store.UpdateItem(it.ID, models.ItemUpdate{Fields: &fields})
	if err != nil {
		t.Fatal(err)
	}
	rr := f.request("PATCH", "/items/"+it.Ref, "", startEditor(t, f), map[string]any{"fields": `{ "arguments": [{"description":"Target", "name":"target"}], "status":"active", "start":"run", "invocation_slug":"begin" }`})
	assertStartWrite(t, f, it, rr, false, "run")
}

func TestTask4914_OwnerExplicitLoweringIsNotDemotion(t *testing.T) {
	for _, mode := range []string{"offer", ""} {
		t.Run(mode, func(t *testing.T) {
			f := newStartFixture(t)
			it := f.item(t, "Begin", "run", "active", "")
			rr := f.request("PATCH", "/items/"+it.Ref, "", f.token, map[string]any{"content": "changed", "fields_patch": map[string]any{"start": mode}})
			assertStartWrite(t, f, it, rr, false, mode)
		})
	}
}

func TestTask4914_DemoteKeepsOtherValues(t *testing.T) {
	f := newStartFixture(t)
	it := f.item(t, "Begin", "run", "active", "")
	fields := `{"start":"run","status":"active","invocation_slug":"begin","big":9007199254740993}`
	var err error
	it, err = f.srv.store.UpdateItem(it.ID, models.ItemUpdate{Fields: &fields})
	if err != nil {
		t.Fatal(err)
	}
	rr := f.request("PATCH", "/items/"+it.Ref, "", startEditor(t, f), map[string]any{"content": "changed"})
	assertStartWrite(t, f, it, rr, true, "offer")
	got, _ := f.srv.store.GetItem(it.ID)
	if !strings.Contains(got.Fields, "9007199254740993") {
		t.Fatalf("demote rewrote another value: %s", got.Fields)
	}
}
