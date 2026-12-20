package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/go-chi/chi/v5"
)

const plainItemNotFoundBody = "{\"error\":{\"code\":\"not_found\",\"message\":\"Item not found\"}}\n"
const plainCollectionNotFoundBody = "{\"error\":{\"code\":\"not_found\",\"message\":\"Collection not found\"}}\n"

type errorHintFixture struct {
	t     *testing.T
	srv   *Server
	owner *models.User

	wsA   *models.Workspace
	wsB   *models.Workspace
	collA *models.Collection
	collB *models.Collection
	itemB *models.Item
}

func newErrorHintFixture(t *testing.T) *errorHintFixture {
	t.Helper()
	srv := testServer(t)

	owner := mustUser(t, srv, "hint-owner@example.com", "hintowner", "")
	wsA := mustWorkspace(t, srv, "Alpha", owner.ID)
	wsB := mustWorkspace(t, srv, "Poker", owner.ID)

	collA, err := srv.store.CreateCollection(wsA.ID, models.CollectionCreate{Name: "Bugs", Prefix: "BUG"})
	if err != nil {
		t.Fatalf("CreateCollection(A): %v", err)
	}
	collB, err := srv.store.CreateCollection(wsB.ID, models.CollectionCreate{Name: "Tasks", Prefix: "TASK"})
	if err != nil {
		t.Fatalf("CreateCollection(B): %v", err)
	}
	itemB := mustItem(t, srv, wsB.ID, collB.ID, "Item in B")

	return &errorHintFixture{
		t:     t,
		srv:   srv,
		owner: owner,
		wsA:   wsA,
		wsB:   wsB,
		collA: collA,
		collB: collB,
		itemB: itemB,
	}
}

func (f *errorHintFixture) mustPAT(userID, workspaceID string) string {
	f.t.Helper()
	tok, err := f.srv.store.CreateAPIToken(userID, models.APITokenCreate{
		Name:        "hint-test",
		WorkspaceID: workspaceID,
	}, 30, 0)
	if err != nil {
		f.t.Fatalf("CreateAPIToken: %v", err)
	}
	return tok.Token
}

func (f *errorHintFixture) memberIn(email, username, role string, workspaces ...*models.Workspace) *models.User {
	f.t.Helper()
	u := mustUser(f.t, f.srv, email, username, "")
	for _, ws := range workspaces {
		if err := f.srv.store.AddWorkspaceMember(ws.ID, u.ID, role); err != nil {
			f.t.Fatalf("AddWorkspaceMember(%s): %v", ws.Slug, err)
		}
	}
	return u
}

func (f *errorHintFixture) doItemGetDirect(user *models.User, ws *models.Workspace, itemSlug string, role string, mutate func(context.Context) context.Context, headers map[string]string) *httptest.ResponseRecorder {
	f.t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/"+ws.Slug+"/items/"+itemSlug, nil)
	ctx := r.Context()
	if user != nil {
		ctx = WithCurrentUser(ctx, user)
	}
	if role != "" {
		ctx = contextWithWorkspaceRoleForTest(ctx, role)
	}
	ctx = contextWithResolvedWorkspaceIDForTest(ctx, ws.ID)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("slug", ws.Slug)
	rctx.URLParams.Add("itemSlug", itemSlug)
	ctx = context.WithValue(ctx, chi.RouteCtxKey, rctx)
	if mutate != nil {
		ctx = mutate(ctx)
	}
	r = r.WithContext(ctx)
	r.Header.Set("Authorization", "Bearer test-token")
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	f.srv.handleGetItem(rec, r)
	return rec
}

func decodeHintEnvelope(t *testing.T, body []byte) (code, message, hint string) {
	t.Helper()
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Hint    string `json:"hint"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("unmarshal error envelope %q: %v", string(body), err)
	}
	return env.Error.Code, env.Error.Message, env.Error.Hint
}

func TestItemNotFoundHintNamesReadableWorkspace(t *testing.T) {
	t.Parallel()
	f := newErrorHintFixture(t)

	u := f.memberIn("member-ab@example.com", "memberab", "viewer", f.wsA, f.wsB)
	tok := f.mustPAT(u.ID, "")
	ref := fmt.Sprintf("TASK-%d", *f.itemB.ItemNumber)

	// Single readable workspace match.
	rr := doRequestWithBearer(f.srv, http.MethodGet, "/api/v1/workspaces/"+f.wsA.Slug+"/items/"+ref, tok, nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("GET %s in A: status = %d, want 404 (body=%s)", ref, rr.Code, rr.Body.String())
	}
	code, msg, hint := decodeHintEnvelope(t, rr.Body.Bytes())
	wantHint := fmt.Sprintf("%s is in workspace %q, which you can read; retry there.", ref, f.wsB.Slug)
	if code != "not_found" || msg != "Item not found" || hint != wantHint {
		t.Fatalf("envelope = (%q, %q, %q), want (%q, %q, %q)", code, msg, hint, "not_found", "Item not found", wantHint)
	}

	// UUID and plain-slug identifiers never get an elsewhere hint.
	for _, id := range []string{f.itemB.ID, f.itemB.Slug} {
		rrPlain := doRequestWithBearer(f.srv, http.MethodGet, "/api/v1/workspaces/"+f.wsA.Slug+"/items/"+id, tok, nil)
		if rrPlain.Code != http.StatusNotFound || rrPlain.Body.String() != plainItemNotFoundBody {
			t.Fatalf("GET %s in A: got %d %q, want 404 %q", id, rrPlain.Code, rrPlain.Body.String(), plainItemNotFoundBody)
		}
	}

	// Two readable workspaces match (ascending slug order).
	wsC := mustWorkspace(t, f.srv, "Bravo", f.owner.ID)
	if err := f.srv.store.AddWorkspaceMember(wsC.ID, u.ID, "viewer"); err != nil {
		t.Fatalf("AddWorkspaceMember(C): %v", err)
	}
	collC, err := f.srv.store.CreateCollection(wsC.ID, models.CollectionCreate{Name: "Tasks", Prefix: "TASK"})
	if err != nil {
		t.Fatalf("CreateCollection(C): %v", err)
	}
	itemC := mustItem(t, f.srv, wsC.ID, collC.ID, "Item in C")
	if *itemC.ItemNumber != *f.itemB.ItemNumber {
		t.Fatalf("expected matching item numbers, got %d vs %d", *itemC.ItemNumber, *f.itemB.ItemNumber)
	}

	rr2 := doRequestWithBearer(f.srv, http.MethodGet, "/api/v1/workspaces/"+f.wsA.Slug+"/items/"+ref, tok, nil)
	if rr2.Code != http.StatusNotFound {
		t.Fatalf("GET %s in A (two matches): status = %d, want 404", ref, rr2.Code)
	}
	code2, msg2, hint2 := decodeHintEnvelope(t, rr2.Body.Bytes())
	wantHint2 := fmt.Sprintf("%s exists in workspaces you can read: %q, %q; retry in the one you meant.", ref, wsC.Slug, f.wsB.Slug)
	if code2 != "not_found" || msg2 != "Item not found" || hint2 != wantHint2 {
		t.Fatalf("two-match envelope = (%q, %q, %q), want (%q, %q, %q)", code2, msg2, hint2, "not_found", "Item not found", wantHint2)
	}
}

func TestItemNotFoundHintLowercaseRefCanonical(t *testing.T) {
	t.Parallel()
	f := newErrorHintFixture(t)

	u := f.memberIn("lower@example.com", "loweruser", "viewer", f.wsA, f.wsB)
	tok := f.mustPAT(u.ID, "")
	lowerRef := fmt.Sprintf("task-%d", *f.itemB.ItemNumber)
	upperRef := fmt.Sprintf("TASK-%d", *f.itemB.ItemNumber)

	rr := doRequestWithBearer(f.srv, http.MethodGet, "/api/v1/workspaces/"+f.wsA.Slug+"/items/"+lowerRef, tok, nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("GET %s: status = %d, want 404", lowerRef, rr.Code)
	}
	_, _, hint := decodeHintEnvelope(t, rr.Body.Bytes())
	wantHint := fmt.Sprintf("%s is in workspace %q, which you can read; retry there.", upperRef, f.wsB.Slug)
	if hint != wantHint {
		t.Fatalf("hint = %q, want %q", hint, wantHint)
	}
}

func TestItemNotFoundNoHintNonMember(t *testing.T) {
	t.Parallel()
	f := newErrorHintFixture(t)

	u := f.memberIn("only-a@example.com", "onlya", "viewer", f.wsA)
	tok := f.mustPAT(u.ID, "")
	ref := fmt.Sprintf("TASK-%d", *f.itemB.ItemNumber)

	rr := doRequestWithBearer(f.srv, http.MethodGet, "/api/v1/workspaces/"+f.wsA.Slug+"/items/"+ref, tok, nil)
	if rr.Code != http.StatusNotFound || rr.Body.String() != plainItemNotFoundBody {
		t.Fatalf("non-member GET %s: got %d %q, want 404 %q", ref, rr.Code, rr.Body.String(), plainItemNotFoundBody)
	}
}

func TestItemNotFoundNoHintRestrictedCollection(t *testing.T) {
	t.Parallel()
	f := newErrorHintFixture(t)

	otherCollB, err := f.srv.store.CreateCollection(f.wsB.ID, models.CollectionCreate{Name: "Notes", Prefix: "NOTE"})
	if err != nil {
		t.Fatalf("CreateCollection(otherB): %v", err)
	}
	u := f.memberIn("restricted-b@example.com", "restrictedb", "viewer", f.wsA, f.wsB)
	if err := f.srv.store.SetMemberCollectionAccess(f.wsB.ID, u.ID, "specific", []string{otherCollB.ID}); err != nil {
		t.Fatalf("SetMemberCollectionAccess: %v", err)
	}
	tok := f.mustPAT(u.ID, "")
	ref := fmt.Sprintf("TASK-%d", *f.itemB.ItemNumber)

	rr := doRequestWithBearer(f.srv, http.MethodGet, "/api/v1/workspaces/"+f.wsA.Slug+"/items/"+ref, tok, nil)
	if rr.Code != http.StatusNotFound || rr.Body.String() != plainItemNotFoundBody {
		t.Fatalf("restricted-collection GET %s: got %d %q, want 404 %q", ref, rr.Code, rr.Body.String(), plainItemNotFoundBody)
	}
}

func TestItemNotFoundNoHintGuest(t *testing.T) {
	t.Parallel()
	f := newErrorHintFixture(t)

	otherCollB, err := f.srv.store.CreateCollection(f.wsB.ID, models.CollectionCreate{Name: "Shared", Prefix: "SHR"})
	if err != nil {
		t.Fatalf("CreateCollection(otherCollB): %v", err)
	}
	otherItemB := mustItem(t, f.srv, f.wsB.ID, otherCollB.ID, "Granted to guest")

	u := f.memberIn("guest-b@example.com", "guestb", "viewer", f.wsA)
	if _, err := f.srv.store.CreateItemGrant(f.wsB.ID, otherItemB.ID, u.ID, "view", f.owner.ID); err != nil {
		t.Fatalf("CreateItemGrant: %v", err)
	}
	if _, err := f.srv.store.CreateCollectionGrant(f.wsB.ID, otherCollB.ID, u.ID, "view", f.owner.ID); err != nil {
		t.Fatalf("CreateCollectionGrant: %v", err)
	}
	tok := f.mustPAT(u.ID, "")
	ref := fmt.Sprintf("TASK-%d", *f.itemB.ItemNumber)

	rr := doRequestWithBearer(f.srv, http.MethodGet, "/api/v1/workspaces/"+f.wsA.Slug+"/items/"+ref, tok, nil)
	if rr.Code != http.StatusNotFound || rr.Body.String() != plainItemNotFoundBody {
		t.Fatalf("guest GET %s: got %d %q, want 404 %q", ref, rr.Code, rr.Body.String(), plainItemNotFoundBody)
	}
}

func TestItemNotFoundNoHintAllowList(t *testing.T) {
	t.Parallel()
	f := newErrorHintFixture(t)

	u := f.memberIn("allowlist@example.com", "allowlistuser", "viewer", f.wsA, f.wsB)
	ref := fmt.Sprintf("TASK-%d", *f.itemB.ItemNumber)

	wantHint := fmt.Sprintf("%s is in workspace %q, which you can read; retry there.", ref, f.wsB.Slug)

	// Controls: the same direct call with no allow-list, and with one that
	// includes B, does produce the hint, so the refusal below is the
	// allow-list's doing and not the helper's.
	for label, mutate := range map[string]func(context.Context) context.Context{
		"no allow-list": nil,
		"allow-list includes B": func(ctx context.Context) context.Context {
			return WithTokenAllowedWorkspaces(ctx, []string{f.wsA.Slug, f.wsB.Slug})
		},
	} {
		rrCtl := f.doItemGetDirect(u, f.wsA, ref, "viewer", mutate, nil)
		if _, _, hint := decodeHintEnvelope(t, rrCtl.Body.Bytes()); rrCtl.Code != http.StatusNotFound || hint != wantHint {
			t.Fatalf("control %s: got %d %q, want 404 with hint %q", label, rrCtl.Code, rrCtl.Body.String(), wantHint)
		}
	}

	rr := f.doItemGetDirect(u, f.wsA, ref, "viewer", func(ctx context.Context) context.Context {
		return WithTokenAllowedWorkspaces(ctx, []string{f.wsA.Slug})
	}, nil)
	if rr.Code != http.StatusNotFound || rr.Body.String() != plainItemNotFoundBody {
		t.Fatalf("allow-list excluding B: got %d %q, want 404 %q", rr.Code, rr.Body.String(), plainItemNotFoundBody)
	}
}

func TestItemNotFoundNoHintPinned(t *testing.T) {
	t.Parallel()
	f := newErrorHintFixture(t)

	u := f.memberIn("pinned@example.com", "pinneduser", "viewer", f.wsA, f.wsB)
	pinnedTok := f.mustPAT(u.ID, f.wsA.ID)
	ref := fmt.Sprintf("TASK-%d", *f.itemB.ItemNumber)

	rr := doRequestWithBearer(f.srv, http.MethodGet, "/api/v1/workspaces/"+f.wsA.Slug+"/items/"+ref, pinnedTok, nil)
	if rr.Code != http.StatusNotFound || rr.Body.String() != plainItemNotFoundBody {
		t.Fatalf("pinned token GET %s: got %d %q, want 404 %q", ref, rr.Code, rr.Body.String(), plainItemNotFoundBody)
	}
}

func TestItemNotFoundNoHintAppContext(t *testing.T) {
	t.Parallel()
	f := newErrorHintFixture(t)

	u := f.memberIn("appctx@example.com", "appctxuser", "editor", f.wsA, f.wsB)
	ref := fmt.Sprintf("TASK-%d", *f.itemB.ItemNumber)

	// Control: without the app context the same direct call produces the hint.
	rrCtl := f.doItemGetDirect(u, f.wsA, ref, "editor", nil, nil)
	wantHint := fmt.Sprintf("%s is in workspace %q, which you can read; retry there.", ref, f.wsB.Slug)
	if _, _, hint := decodeHintEnvelope(t, rrCtl.Body.Bytes()); rrCtl.Code != http.StatusNotFound || hint != wantHint {
		t.Fatalf("control without app context: got %d %q, want 404 with hint %q", rrCtl.Code, rrCtl.Body.String(), wantHint)
	}

	rr := f.doItemGetDirect(u, f.wsA, ref, "editor", func(ctx context.Context) context.Context {
		return context.WithValue(ctx, appCtxKey{}, &appContext{
			WorkspaceID: f.wsA.ID,
			ReadCeiling: []string{f.collA.ID},
		})
	}, nil)
	if rr.Code != http.StatusNotFound || rr.Body.String() != plainItemNotFoundBody {
		t.Fatalf("app context GET %s: got %d %q, want 404 %q", ref, rr.Code, rr.Body.String(), plainItemNotFoundBody)
	}
}

func TestItemNotFoundNoHintOnInjectedError(t *testing.T) {
	t.Parallel()

	for _, stage := range []string{"candidates", "get_item"} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()
			f := newErrorHintFixture(t)
			u := f.memberIn("fault-"+stage+"@example.com", "fault"+stage, "viewer", f.wsA, f.wsB)
			tok := f.mustPAT(u.ID, "")
			ref := fmt.Sprintf("TASK-%d", *f.itemB.ItemNumber)

			f.srv.itemHintFault = func(gotStage string) error {
				if gotStage == stage {
					return errors.New("injected store error at " + stage)
				}
				return nil
			}
			t.Cleanup(func() { f.srv.itemHintFault = nil })

			rr := doRequestWithBearer(f.srv, http.MethodGet, "/api/v1/workspaces/"+f.wsA.Slug+"/items/"+ref, tok, nil)
			if rr.Code != http.StatusNotFound || rr.Body.String() != plainItemNotFoundBody {
				t.Fatalf("fault at %s: got %d %q, want 404 %q", stage, rr.Code, rr.Body.String(), plainItemNotFoundBody)
			}
		})
	}
}

func TestItemHiddenAndAbsentByteIdentical(t *testing.T) {
	t.Parallel()
	f := newErrorHintFixture(t)

	// Workspace A has a hidden collection with prefix TASK containing TASK-1.
	hiddenCollA, err := f.srv.store.CreateCollection(f.wsA.ID, models.CollectionCreate{Name: "Secret Tasks", Prefix: "TASK"})
	if err != nil {
		t.Fatalf("CreateCollection(hiddenA): %v", err)
	}
	hiddenItemA := mustItem(t, f.srv, f.wsA.ID, hiddenCollA.ID, "Hidden Task")
	if *hiddenItemA.ItemNumber != *f.itemB.ItemNumber {
		t.Fatalf("expected matching item numbers, got %d vs %d", *hiddenItemA.ItemNumber, *f.itemB.ItemNumber)
	}
	// Workspace A2 has no TASK-1 at all, so TASK-1 is absent there while the
	// caller has the exact same elsewhere-candidate (workspace B).
	wsA2 := mustWorkspace(t, f.srv, "Alpha Two", f.owner.ID)

	u := f.memberIn("restricted-a@example.com", "restricteda", "viewer", f.wsA, wsA2, f.wsB)
	if err := f.srv.store.SetMemberCollectionAccess(f.wsA.ID, u.ID, "specific", []string{f.collA.ID}); err != nil {
		t.Fatalf("SetMemberCollectionAccess: %v", err)
	}
	tok := f.mustPAT(u.ID, "")
	ref := fmt.Sprintf("TASK-%d", *hiddenItemA.ItemNumber)

	// Hidden in A vs absent in A2 (same elsewhere-candidate: B).
	rrHidden := doRequestWithBearer(f.srv, http.MethodGet, "/api/v1/workspaces/"+f.wsA.Slug+"/items/"+ref, tok, nil)
	rrAbsent := doRequestWithBearer(f.srv, http.MethodGet, "/api/v1/workspaces/"+wsA2.Slug+"/items/"+ref, tok, nil)
	if rrHidden.Code != http.StatusNotFound || rrAbsent.Code != http.StatusNotFound {
		t.Fatalf("statuses = (%d, %d), want (404, 404)", rrHidden.Code, rrAbsent.Code)
	}
	if rrHidden.Body.String() != rrAbsent.Body.String() {
		t.Fatalf("hidden vs absent bodies differ:\n  hidden: %q\n  absent: %q", rrHidden.Body.String(), rrAbsent.Body.String())
	}
	if !strings.Contains(rrHidden.Body.String(), f.wsB.Slug) {
		t.Fatalf("expected hint naming %q in shared body, got %q", f.wsB.Slug, rrHidden.Body.String())
	}

	// Also within A itself when there are no elsewhere-candidates (e.g. a second hidden item vs absent ref).
	hiddenItemA2 := mustItem(t, f.srv, f.wsA.ID, hiddenCollA.ID, "Hidden Task 2")
	rrHidden2 := doRequestWithBearer(f.srv, http.MethodGet, "/api/v1/workspaces/"+f.wsA.Slug+"/items/"+fmt.Sprintf("TASK-%d", *hiddenItemA2.ItemNumber), tok, nil)
	rrAbsent2 := doRequestWithBearer(f.srv, http.MethodGet, "/api/v1/workspaces/"+f.wsA.Slug+"/items/TASK-999", tok, nil)
	if rrHidden2.Body.String() != rrAbsent2.Body.String() || rrHidden2.Body.String() != plainItemNotFoundBody {
		t.Fatalf("hidden vs absent (no candidates) bodies = (%q, %q), want %q", rrHidden2.Body.String(), rrAbsent2.Body.String(), plainItemNotFoundBody)
	}
}

func TestWorkspace404UnchangedForNonMember(t *testing.T) {
	t.Parallel()
	f := newErrorHintFixture(t)

	// Caller is a member of B (where TASK-1 exists), NOT a member of A.
	u := f.memberIn("outsider-a@example.com", "outsidera", "viewer", f.wsB)
	tok := f.mustPAT(u.ID, "")
	ref := fmt.Sprintf("TASK-%d", *f.itemB.ItemNumber)

	rr := doRequestWithBearer(f.srv, http.MethodGet, "/api/v1/workspaces/"+f.wsA.Slug+"/items/"+ref, tok, nil)
	const wantBody = "{\"error\":{\"code\":\"not_found\",\"details\":{\"scope\":\"workspace\"},\"message\":\"Workspace not found\"}}\n"
	if rr.Code != http.StatusNotFound || rr.Body.String() != wantBody {
		t.Fatalf("non-member workspace 404: got %d %q, want 404 %q", rr.Code, rr.Body.String(), wantBody)
	}
}

func TestHintsOffHeader(t *testing.T) {
	t.Parallel()
	f := newErrorHintFixture(t)

	if _, err := f.srv.store.CreateCollection(f.wsA.ID, models.CollectionCreate{Name: "Tasks", Prefix: "TSK"}); err != nil {
		t.Fatalf("CreateCollection(Tasks in A): %v", err)
	}
	u := f.memberIn("hintsoff@example.com", "hintsoffuser", "editor", f.wsA, f.wsB)
	tok := f.mustPAT(u.ID, "")
	ref := fmt.Sprintf("TASK-%d", *f.itemB.ItemNumber)

	// Item 404 with X-Pad-Hints: off
	reqItem := httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/"+f.wsA.Slug+"/items/"+ref, nil)
	reqItem.Header.Set("Authorization", "Bearer "+tok)
	reqItem.Header.Set("X-Pad-Hints", "off")
	recItem := httptest.NewRecorder()
	f.srv.ServeHTTP(recItem, reqItem)
	if recItem.Code != http.StatusNotFound || recItem.Body.String() != plainItemNotFoundBody {
		t.Fatalf("item with X-Pad-Hints: off: got %d %q, want 404 %q", recItem.Code, recItem.Body.String(), plainItemNotFoundBody)
	}

	// Collection list 404 with X-Pad-Hints: OFF (case-insensitive, trimmed)
	reqColl := httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/"+f.wsA.Slug+"/collections/taks/items", nil)
	reqColl.Header.Set("Authorization", "Bearer "+tok)
	reqColl.Header.Set("X-Pad-Hints", "  OFF  ")
	recColl := httptest.NewRecorder()
	f.srv.ServeHTTP(recColl, reqColl)
	if recColl.Code != http.StatusNotFound || recColl.Body.String() != plainCollectionNotFoundBody {
		t.Fatalf("collection list with X-Pad-Hints: off: got %d %q, want 404 %q", recColl.Code, recColl.Body.String(), plainCollectionNotFoundBody)
	}

	// Collection create 404 with X-Pad-Hints: off
	reqCreate := httptest.NewRequest(http.MethodPost, "/api/v1/workspaces/"+f.wsA.Slug+"/collections/taks/items", strings.NewReader(`{"title":"x"}`))
	reqCreate.Header.Set("Authorization", "Bearer "+tok)
	reqCreate.Header.Set("Content-Type", "application/json")
	reqCreate.Header.Set("X-Pad-Hints", "off")
	recCreate := httptest.NewRecorder()
	f.srv.ServeHTTP(recCreate, reqCreate)
	if recCreate.Code != http.StatusNotFound || recCreate.Body.String() != plainCollectionNotFoundBody {
		t.Fatalf("collection create with X-Pad-Hints: off: got %d %q, want 404 %q", recCreate.Code, recCreate.Body.String(), plainCollectionNotFoundBody)
	}
}

func TestCollectionHintNearMatch(t *testing.T) {
	t.Parallel()
	f := newErrorHintFixture(t)

	setOrder := func(collID string, order int) {
		t.Helper()
		if _, err := f.srv.store.UpdateCollection(collID, models.CollectionUpdate{SortOrder: &order}); err != nil {
			t.Fatalf("UpdateCollection(%s, sort_order=%d): %v", collID, order, err)
		}
	}
	setOrder(f.collA.ID, 1)

	tasksColl, err := f.srv.store.CreateCollection(f.wsA.ID, models.CollectionCreate{Name: "Tasks", Prefix: "TSK"})
	if err != nil {
		t.Fatalf("CreateCollection(Tasks): %v", err)
	}
	setOrder(tasksColl.ID, 2)
	u := f.memberIn("coll-hint@example.com", "collhint", "editor", f.wsA)
	tok := f.mustPAT(u.ID, "")

	// List route near match: taks -> Did you mean "tasks"?
	rrList := doRequestWithBearer(f.srv, http.MethodGet, "/api/v1/workspaces/"+f.wsA.Slug+"/collections/taks/items", tok, nil)
	if rrList.Code != http.StatusNotFound {
		t.Fatalf("list taks: status = %d, want 404 (body=%s)", rrList.Code, rrList.Body.String())
	}
	code, msg, hint := decodeHintEnvelope(t, rrList.Body.Bytes())
	if code != "not_found" || msg != "Collection not found" || hint != `Did you mean "tasks"?` {
		t.Fatalf("list taks envelope = (%q, %q, %q), want (%q, %q, %q)", code, msg, hint, "not_found", "Collection not found", `Did you mean "tasks"?`)
	}

	// Create route near match: taks -> Did you mean "tasks"?
	rrCreate := doRequestWithBearer(f.srv, http.MethodPost, "/api/v1/workspaces/"+f.wsA.Slug+"/collections/taks/items", tok, map[string]any{"title": "New"})
	if rrCreate.Code != http.StatusNotFound {
		t.Fatalf("create taks: status = %d, want 404 (body=%s)", rrCreate.Code, rrCreate.Body.String())
	}
	code, msg, hint = decodeHintEnvelope(t, rrCreate.Body.Bytes())
	if code != "not_found" || msg != "Collection not found" || hint != `Did you mean "tasks"?` {
		t.Fatalf("create taks envelope = (%q, %q, %q), want (%q, %q, %q)", code, msg, hint, "not_found", "Collection not found", `Did you mean "tasks"?`)
	}

	// No near match falls back to visible collection list in listed order.
	rrMiss := doRequestWithBearer(f.srv, http.MethodGet, "/api/v1/workspaces/"+f.wsA.Slug+"/collections/zzzzzz/items", tok, nil)
	if rrMiss.Code != http.StatusNotFound {
		t.Fatalf("list zzzzzz: status = %d, want 404", rrMiss.Code)
	}
	_, _, missHint := decodeHintEnvelope(t, rrMiss.Body.Bytes())
	if missHint != "Collections here: bugs, tasks" {
		t.Fatalf("miss hint = %q, want %q", missHint, "Collections here: bugs, tasks")
	}

	// Two near matches: "tasks" or "talks" (tasks precedes talks in listed order).
	talksColl, err := f.srv.store.CreateCollection(f.wsA.ID, models.CollectionCreate{Name: "Talks", Prefix: "TLK"})
	if err != nil {
		t.Fatalf("CreateCollection(Talks): %v", err)
	}
	setOrder(talksColl.ID, 3)
	rrTwo := doRequestWithBearer(f.srv, http.MethodGet, "/api/v1/workspaces/"+f.wsA.Slug+"/collections/taks/items", tok, nil)
	_, _, twoHint := decodeHintEnvelope(t, rrTwo.Body.Bytes())
	if twoHint != `Did you mean "tasks" or "talks"?` {
		t.Fatalf("two-match hint = %q, want %q", twoHint, `Did you mean "tasks" or "talks"?`)
	}

	// Three near matches: "tasks", "talks" or "tanks".
	tanksColl, err := f.srv.store.CreateCollection(f.wsA.ID, models.CollectionCreate{Name: "Tanks", Prefix: "TNK"})
	if err != nil {
		t.Fatalf("CreateCollection(Tanks): %v", err)
	}
	setOrder(tanksColl.ID, 4)
	rrThree := doRequestWithBearer(f.srv, http.MethodGet, "/api/v1/workspaces/"+f.wsA.Slug+"/collections/taks/items", tok, nil)
	_, _, threeHint := decodeHintEnvelope(t, rrThree.Body.Bytes())
	if threeHint != `Did you mean "tasks", "talks" or "tanks"?` {
		t.Fatalf("three-match hint = %q, want %q", threeHint, `Did you mean "tasks", "talks" or "tanks"?`)
	}

	// More than 10 visible collections truncates with ", ...".
	for i := 1; i <= 8; i++ {
		c, err := f.srv.store.CreateCollection(f.wsA.ID, models.CollectionCreate{
			Name:   fmt.Sprintf("Extra %d", i),
			Prefix: fmt.Sprintf("EX%d", i),
		})
		if err != nil {
			t.Fatalf("CreateCollection(Extra %d): %v", i, err)
		}
		setOrder(c.ID, 4+i)
	}
	rrMany := doRequestWithBearer(f.srv, http.MethodGet, "/api/v1/workspaces/"+f.wsA.Slug+"/collections/zzzzzz/items", tok, nil)
	_, _, manyHint := decodeHintEnvelope(t, rrMany.Body.Bytes())
	wantMany := "Collections here: bugs, tasks, talks, tanks, extra-1, extra-2, extra-3, extra-4, extra-5, extra-6, ..."
	if manyHint != wantMany {
		t.Fatalf("truncated list hint = %q, want %q", manyHint, wantMany)
	}
}

func TestCollectionHintVisibleOnly(t *testing.T) {
	t.Parallel()
	f := newErrorHintFixture(t)

	visibleColl, err := f.srv.store.CreateCollection(f.wsA.ID, models.CollectionCreate{Name: "Tasks", Prefix: "TSK"})
	if err != nil {
		t.Fatalf("CreateCollection(Tasks): %v", err)
	}
	hiddenColl, err := f.srv.store.CreateCollection(f.wsA.ID, models.CollectionCreate{Name: "Secrets", Prefix: "SEC"})
	if err != nil {
		t.Fatalf("CreateCollection(Secrets): %v", err)
	}
	u := f.memberIn("coll-vis@example.com", "collvis", "viewer", f.wsA)
	if err := f.srv.store.SetMemberCollectionAccess(f.wsA.ID, u.ID, "specific", []string{visibleColl.ID}); err != nil {
		t.Fatalf("SetMemberCollectionAccess: %v", err)
	}
	tok := f.mustPAT(u.ID, "")

	rrHidden := doRequestWithBearer(f.srv, http.MethodGet, "/api/v1/workspaces/"+f.wsA.Slug+"/collections/"+hiddenColl.Slug+"/items", tok, nil)
	rrAbsent := doRequestWithBearer(f.srv, http.MethodGet, "/api/v1/workspaces/"+f.wsA.Slug+"/collections/nonexistent/items", tok, nil)

	if rrHidden.Code != http.StatusNotFound || rrAbsent.Code != http.StatusNotFound {
		t.Fatalf("statuses = (%d, %d), want (404, 404)", rrHidden.Code, rrAbsent.Code)
	}
	if rrHidden.Body.String() != rrAbsent.Body.String() {
		t.Fatalf("hidden vs absent collection bodies differ:\n  hidden: %q\n  absent: %q", rrHidden.Body.String(), rrAbsent.Body.String())
	}
	if strings.Contains(rrHidden.Body.String(), hiddenColl.Slug) {
		t.Fatalf("hint leaked hidden collection slug %q: %s", hiddenColl.Slug, rrHidden.Body.String())
	}
	_, _, hint := decodeHintEnvelope(t, rrHidden.Body.Bytes())
	if hint != "Collections here: tasks" {
		t.Fatalf("hint = %q, want %q", hint, "Collections here: tasks")
	}
}

func TestWriteErrorHintEmptyIsWriteError(t *testing.T) {
	t.Parallel()
	recPlain := httptest.NewRecorder()
	writeError(recPlain, http.StatusNotFound, "not_found", "Item not found")

	recHint := httptest.NewRecorder()
	writeErrorHint(recHint, http.StatusNotFound, "not_found", "Item not found", "")

	if recHint.Code != recPlain.Code {
		t.Fatalf("status = %d, want %d", recHint.Code, recPlain.Code)
	}
	if recHint.Body.String() != recPlain.Body.String() {
		t.Fatalf("body = %q, want %q", recHint.Body.String(), recPlain.Body.String())
	}
}
