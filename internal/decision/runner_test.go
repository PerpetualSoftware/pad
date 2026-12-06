package decision

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
	"github.com/PerpetualSoftware/pad/internal/store/storetest"
)

// Runner tests (TASK-3117). The provider is the REAL typesafe provider pointed
// at a fake server, so what these tests see is what went over the wire.

const triageSet = "triage"

func triageQuestions() map[string]Question {
	return map[string]Question{
		"urgent": Noul("Is this item urgent?", "", ""),
		"kind":   Choice("What kind of item is this?", map[string]string{"bug": "a defect", "chore": "maintenance"}),
	}
}

// noulChoiceHandler answers every question it is sent.
func noulChoiceHandler(f *fake, req wireRequest, raw []byte, w http.ResponseWriter) {
	answers := map[string]any{}
	for key, q := range req.Questions {
		switch q.Type {
		case string(KindNoul):
			answers[key] = map[string]any{"type": "noul", "noul": 0.8}
		case string(KindChoice):
			answers[key] = map[string]any{"type": "choice", "choice": "bug", "confidence": 0.9,
				"probabilities": map[string]float64{"bug": 0.9, "chore": 0.1}}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"model": "jev-1.13.0", "answers": answers,
		"usage": map[string]int{"input_tokens": 10, "output_tokens": 5},
	})
}

type runnerFixture struct {
	s      *store.Store
	r      *Runner
	f      *fake
	ws     *models.Workspace
	col    *models.Collection
	item   *models.Item
	called func() int
}

func newRunnerFixture(t *testing.T) *runnerFixture {
	t.Helper()
	s := storetest.NewSQLite(t)
	ws, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "Runner"})
	if err != nil {
		t.Fatal(err)
	}
	col, err := s.CreateCollection(ws.ID, models.CollectionCreate{Name: "Tasks", Schema: `{"fields":[{"key":"status","type":"text"}]}`})
	if err != nil {
		t.Fatal(err)
	}
	p, f := newFake(t, noulChoiceHandler)
	reg := NewRegistry()
	if err := reg.Register(QuestionSet{Name: triageSet, Questions: triageQuestions()}); err != nil {
		t.Fatal(err)
	}
	r := NewRunner(s, p, reg)
	r.Install(s)
	item, err := s.CreateItem(ws.ID, col.ID, models.ItemCreate{
		Title: "Login <b>fails</b> & retries", Content: "Steps: open \u2028 the page", Fields: `{"status":"open"}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &runnerFixture{s: s, r: r, f: f, ws: ws, col: col, item: item, called: func() int { return len(f.requests) }}
}

func (fx *runnerFixture) evaluate(t *testing.T) bool {
	t.Helper()
	called, err := fx.r.Evaluate(context.Background(), fx.item.ID, triageSet)
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	return called
}

// ONE SERIALISATION PATH: the state bytes on the wire are byte-identical to
// the bytes hashed. The fixture's title and body carry <, >, & and U+2028,
// which json.Marshal escapes — a second marshal with different escaping would
// be caught here.
func TestRunner_HashedBytesAreTheBytesSent(t *testing.T) {
	fx := newRunnerFixture(t)
	if !fx.evaluate(t) {
		t.Fatal("first evaluation made no provider call")
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal([]byte(fx.f.rawBodies[0]), &envelope); err != nil {
		t.Fatal(err)
	}
	_, st, err := fx.r.State(fx.item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(envelope["state"], st.Bytes) {
		t.Fatalf("state on the wire differs from the hashed bytes:\nwire:   %s\nhashed: %s", envelope["state"], st.Bytes)
	}
	if !bytes.Contains(st.Bytes, []byte(`\u003cb\u003e`)) || !bytes.Contains(st.Bytes, []byte(`\u2028`)) {
		t.Fatalf("precondition: the fixture must exercise escaping, got %s", st.Bytes)
	}
}

// Idempotency: an unchanged state makes no second call.
func TestRunner_UnchangedStateShortCircuits(t *testing.T) {
	fx := newRunnerFixture(t)
	fx.evaluate(t)
	if fx.evaluate(t) {
		t.Fatal("re-evaluating an unchanged state called the provider")
	}
	if n := fx.called(); n != 1 {
		t.Fatalf("provider called %d times; want 1", n)
	}
}

// A comment changes the state (the trail is hashed), so it re-evaluates —
// the case items.seq alone would have missed.
func TestRunner_CommentReevaluates(t *testing.T) {
	fx := newRunnerFixture(t)
	fx.evaluate(t)
	before, err := fx.s.GetItem(fx.item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fx.s.CreateComment(fx.ws.ID, fx.item.ID, "", models.CommentCreate{Author: "kestrel", Body: "reproduced on staging"}); err != nil {
		t.Fatal(err)
	}
	after, err := fx.s.GetItem(fx.item.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The counterfactual: seq did NOT move, so a seq-keyed runner would have
	// short-circuited here.
	if after.Seq != before.Seq {
		t.Fatalf("precondition: a comment moved items.seq (%d -> %d); this test no longer discriminates", before.Seq, after.Seq)
	}
	if !fx.evaluate(t) {
		t.Fatal("a new comment did not re-evaluate")
	}
}

// Writes that change nothing the state carries move seq but must not cost a
// call: a role-board reorder, a parent-link add (the only link kinds that
// bump seq are parent and implements), an assignment-only update.
func TestRunner_StateInvisibleWritesDoNotReevaluate(t *testing.T) {
	fx := newRunnerFixture(t)
	other, err := fx.s.CreateItem(fx.ws.ID, fx.col.ID, models.ItemCreate{Title: "Parent", Fields: `{"status":"open"}`})
	if err != nil {
		t.Fatal(err)
	}
	role, err := fx.s.CreateAgentRole(fx.ws.ID, models.AgentRoleCreate{Name: "Implementer"})
	if err != nil {
		t.Fatal(err)
	}
	fx.evaluate(t)

	writes := []struct {
		name string
		do   func() error
	}{
		{"role-board reorder", func() error {
			return fx.s.UpdateRoleSortOrder(fx.ws.ID, []store.RoleSortUpdate{{ItemID: fx.item.ID, RoleSortOrder: 7}})
		}},
		{"parent link add", func() error {
			_, err := fx.s.CreateItemLink(fx.ws.ID, models.ItemLinkCreate{TargetID: other.ID, LinkType: "parent"}, fx.item.ID)
			return err
		}},
		{"role assignment", func() error {
			_, err := fx.s.UpdateItem(fx.item.ID, models.ItemUpdate{AgentRoleID: &role.ID})
			return err
		}},
	}
	for _, w := range writes {
		before, _ := fx.s.GetItem(fx.item.ID)
		if err := w.do(); err != nil {
			t.Fatalf("%s: %v", w.name, err)
		}
		after, _ := fx.s.GetItem(fx.item.ID)
		if after.Seq == before.Seq {
			t.Fatalf("precondition: %s did not move items.seq; this leg no longer discriminates", w.name)
		}
		if fx.evaluate(t) {
			t.Fatalf("%s re-evaluated an unchanged state", w.name)
		}
	}
	if n := fx.called(); n != 1 {
		t.Fatalf("provider called %d times across three state-invisible writes; want 1", n)
	}
}

// The read marks a row current only while its state is the item's state.
func TestRunner_DecisionsReadMarksCurrent(t *testing.T) {
	fx := newRunnerFixture(t)
	fx.evaluate(t)
	got, err := fx.r.Decisions(fx.item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d decisions; want 2", len(got))
	}
	for _, d := range got {
		if !d.Current {
			t.Fatalf("%s: freshly evaluated answer is not current", d.QuestionKey)
		}
	}
	if _, err := fx.s.CreateComment(fx.ws.ID, fx.item.ID, "", models.CommentCreate{Author: "a", Body: "new info"}); err != nil {
		t.Fatal(err)
	}
	got, err = fx.r.Decisions(fx.item.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range got {
		if d.Current {
			t.Fatalf("%s: answer computed before a comment still reads as current", d.QuestionKey)
		}
	}
}

// Nil provider: no runner, no resolver, no job rows, and an empty read.
func TestRunner_NilProviderIsANoOp(t *testing.T) {
	s := storetest.NewSQLite(t)
	r := NewRunner(s, nil, NewRegistry())
	if r != nil {
		t.Fatal("NewRunner with a nil provider returned a runner")
	}
	r.Install(s)
	ws, _ := s.CreateWorkspace(models.WorkspaceCreate{Name: "Off"})
	col, _ := s.CreateCollection(ws.ID, models.CollectionCreate{Name: "Tasks", Schema: `{"fields":[]}`})
	item, err := s.CreateItem(ws.ID, col.ID, models.ItemCreate{Title: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if j, err := s.GetDecisionJob(item.ID, triageSet); err != nil || j != nil {
		t.Fatalf("nil provider left a job row: %+v, %v", j, err)
	}
	got, err := r.Decisions(item.ID)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("nil runner read = %v, %v; want an empty non-nil list", got, err)
	}
	if n, err := r.RunOnce(context.Background(), "x", 10, time.Minute); n != 0 || err != nil {
		t.Fatalf("nil runner RunOnce = %d, %v", n, err)
	}
}

// End to end through the queue: a write enqueues, one tick evaluates and
// retires the job, and a second tick finds nothing.
func TestRunner_RunOnceDrainsTheQueue(t *testing.T) {
	fx := newRunnerFixture(t)
	n, err := fx.r.RunOnce(context.Background(), "tick", 10, time.Minute)
	if err != nil || n != 1 {
		t.Fatalf("RunOnce claimed %d (err %v); want 1", n, err)
	}
	if fx.called() != 1 {
		t.Fatalf("provider called %d times; want 1", fx.called())
	}
	if j, _ := fx.s.GetDecisionJob(fx.item.ID, triageSet); j != nil {
		t.Fatalf("job still owed after a successful evaluation: %+v", j)
	}
	if n, _ := fx.r.RunOnce(context.Background(), "tick", 10, time.Minute); n != 0 {
		t.Fatalf("second tick claimed %d; want 0", n)
	}
}

// A failing provider leaves the job owed with the failure recorded, and a
// deleted item's job is dropped rather than retried.
func TestRunner_FailureAndGoneItem(t *testing.T) {
	fx := newRunnerFixture(t)
	fx.f.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"detail":"bad request"}`, http.StatusBadRequest)
	})
	if _, err := fx.r.RunOnce(context.Background(), "tick", 10, time.Minute); err != nil {
		t.Fatal(err)
	}
	j, _ := fx.s.GetDecisionJob(fx.item.ID, triageSet)
	if j == nil || j.Attempts != 1 || j.LastError == "" {
		t.Fatalf("after a provider failure the job is %+v; want attempts=1 with an error", j)
	}

	if err := fx.s.DeleteItem(fx.item.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.r.Evaluate(context.Background(), fx.item.ID, triageSet); !errors.Is(err, ErrItemGone) {
		t.Fatalf("evaluating a deleted item: err = %v; want ErrItemGone", err)
	}
}

func TestRegistry_RefusesDuplicatesAndInvalidSets(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(QuestionSet{Name: "a", Questions: triageQuestions()}); err != nil {
		t.Fatal(err)
	}
	for i, qs := range []QuestionSet{
		{Name: "a", Questions: triageQuestions()},
		{Name: "", Questions: triageQuestions()},
		{Name: "b"},
		{Name: "c", Questions: map[string]Question{"": Noul("x", "", "")}},
		{Name: "d", Questions: map[string]Question{"k": Choice("x", map[string]string{"only": "one"})}},
	} {
		if err := reg.Register(qs); err == nil {
			t.Errorf("case %d: Register(%+v) accepted an invalid set", i, qs)
		}
	}
	reg2 := NewRegistry()
	_ = reg2.Register(QuestionSet{Name: "scoped", Collections: []string{"bugs"}, Questions: triageQuestions()})
	_ = reg2.Register(QuestionSet{Name: "all", Questions: triageQuestions()})
	if got := fmt.Sprint(reg2.SetsFor("bugs")); got != "[all scoped]" {
		t.Fatalf("SetsFor(bugs) = %s", got)
	}
	if got := fmt.Sprint(reg2.SetsFor("tasks")); got != "[all]" {
		t.Fatalf("SetsFor(tasks) = %s", got)
	}
}

// A pass that starts already cancelled claims nothing, calls nothing, and
// leaves the job owed with no attempt counted.
func TestRunner_CancelledPassReleasesWithoutCountingAFailure(t *testing.T) {
	fx := newRunnerFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	n, err := fx.r.RunOnce(ctx, "stopping", 10, time.Hour)
	if err != nil || n != 0 {
		t.Fatalf("an already-cancelled pass claimed %d (err %v); want 0", n, err)
	}
	if fx.called() != 0 {
		t.Fatalf("a cancelled pass called the provider %d times", fx.called())
	}
	j, _ := fx.s.GetDecisionJob(fx.item.ID, triageSet)
	if j == nil || j.Attempts != 0 || j.ClaimedBy != "" {
		t.Fatalf("after a cancelled pass the job is %+v; want owed, unclaimed, attempts=0", j)
	}
}

// Cancelled MID-CALL: the provider request is in flight when shutdown
// cancels the context. runJob must release the claim without counting an
// attempt — distinct from the test above, where cancellation lands before
// any job starts and runJob is never reached.
func TestRunner_CancelledMidCallReleasesWithoutCountingAFailure(t *testing.T) {
	fx := newRunnerFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	fx.f.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel()
		// Bounded: the server notices a client disconnect only after the
		// body is read, so an unbounded wait here holds Close() forever.
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	})
	n, err := fx.r.RunOnce(ctx, "stopping", 10, time.Hour)
	if err != nil || n != 1 {
		t.Fatalf("RunOnce claimed %d (err %v); want 1", n, err)
	}
	j, _ := fx.s.GetDecisionJob(fx.item.ID, triageSet)
	if j == nil || j.Attempts != 0 || j.ClaimedBy != "" || j.LastError != "" {
		t.Fatalf("after a mid-call cancel the job is %+v; want owed, unclaimed, attempts=0, no error", j)
	}
}

// A soft-deleted WORKSPACE or archived COLLECTION stops evaluation even though
// the item row itself is live: nothing its owner deleted goes to the provider.
// Both are held for a restore so pending work resumes when they come back.
func TestRunner_DeletedWorkspaceOrCollectionIsNeverSent(t *testing.T) {
	for _, tc := range []struct {
		name string
		del  func(fx *runnerFixture) error
	}{
		{"workspace", func(fx *runnerFixture) error { return fx.s.DeleteWorkspace(fx.ws.Slug) }},
		{"collection", func(fx *runnerFixture) error { return fx.s.DeleteCollection(fx.col.ID, "") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newRunnerFixture(t)
			if err := tc.del(fx); err != nil {
				t.Fatalf("soft-delete %s: %v", tc.name, err)
			}
			if it, _ := fx.s.GetItem(fx.item.ID); it == nil {
				t.Fatalf("precondition: GetItem hides the item after a %s delete; this leg no longer discriminates", tc.name)
			}
			if _, err := fx.r.RunOnce(context.Background(), "tick", 10, time.Minute); err != nil {
				t.Fatal(err)
			}
			if fx.called() != 0 {
				t.Fatalf("an item in a soft-deleted %s was sent to the provider", tc.name)
			}
			j, _ := fx.s.GetDecisionJob(fx.item.ID, triageSet)
			// HELD, not dropped: a workspace or collection restore must find the
			// work still owed.
			if j == nil || j.ClaimedBy != "" || j.Attempts != 0 {
				t.Fatalf("job for an item in a soft-deleted %s is %+v; want held (owed, unclaimed, attempts=0)", tc.name, j)
			}
		})
	}
}

// A job owed for a set scoped to the item's OLD collection
// must not reach the provider after the item moves out of that collection.
func TestRunner_SetNoLongerApplicableAfterMoveIsNotAsked(t *testing.T) {
	s := storetest.NewSQLite(t)
	ws, _ := s.CreateWorkspace(models.WorkspaceCreate{Name: "Scope"})
	bugs, err := s.CreateCollection(ws.ID, models.CollectionCreate{Name: "Bugs", Schema: `{"fields":[]}`})
	if err != nil {
		t.Fatal(err)
	}
	ideas, err := s.CreateCollection(ws.ID, models.CollectionCreate{Name: "Ideas", Schema: `{"fields":[]}`})
	if err != nil {
		t.Fatal(err)
	}
	p, f := newFake(t, noulChoiceHandler)
	reg := NewRegistry()
	if err := reg.Register(QuestionSet{Name: "bug-triage", Collections: []string{bugs.Slug}, Questions: triageQuestions()}); err != nil {
		t.Fatal(err)
	}
	r := NewRunner(s, p, reg)
	r.Install(s)

	item, err := s.CreateItem(ws.ID, bugs.ID, models.ItemCreate{Title: "Crash on save"})
	if err != nil {
		t.Fatal(err)
	}
	if j, _ := s.GetDecisionJob(item.ID, "bug-triage"); j == nil {
		t.Fatal("precondition: no job owed for the scoped set")
	}
	if _, err := s.MoveItem(item.ID, ideas.ID, item.Fields); err != nil {
		t.Fatal(err)
	}
	if _, err := r.RunOnce(context.Background(), "tick", 10, time.Minute); err != nil {
		t.Fatal(err)
	}
	if len(f.requests) != 0 {
		t.Fatalf("asked a set scoped to %q about an item now in %q", bugs.Slug, ideas.Slug)
	}
	if j, _ := s.GetDecisionJob(item.ID, "bug-triage"); j != nil {
		t.Fatalf("an inapplicable job was kept: %+v", j)
	}
}

// Jobs are claimed ONE AT A TIME, so a job's lease starts when
// its own evaluation starts. Claiming a whole pass up front let the last job
// wait out its lease behind the others' provider calls and be re-claimed by
// another instance — a duplicate evaluation.
func TestRunner_ClaimsOneJobAtATime(t *testing.T) {
	fx := newRunnerFixture(t)
	for i := 0; i < 2; i++ {
		if _, err := fx.s.CreateItem(fx.ws.ID, fx.col.ID, models.ItemCreate{Title: fmt.Sprintf("more %d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	items, err := fx.s.ListItems(fx.ws.ID, models.ItemListParams{})
	if err != nil || len(items) != 3 {
		t.Fatalf("precondition: %d items (%v)", len(items), err)
	}
	maxClaimed := 0
	fx.f.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claimed := 0
		for _, it := range items {
			if j, _ := fx.s.GetDecisionJob(it.ID, triageSet); j != nil && j.ClaimedBy != "" {
				claimed++
			}
		}
		if claimed > maxClaimed {
			maxClaimed = claimed
		}
		var req wireRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		noulChoiceHandler(fx.f, req, nil, w)
	})
	n, err := fx.r.RunOnce(context.Background(), "tick", 10, time.Hour)
	if err != nil || n != 3 {
		t.Fatalf("RunOnce processed %d (err %v); want 3", n, err)
	}
	if maxClaimed != 1 {
		t.Fatalf("up to %d jobs were claimed while a provider call was in flight; want 1", maxClaimed)
	}
}

// Liveness is re-checked immediately before the provider call,
// so a delete landing between building the state and asking stops the send.
func TestRunner_DeleteJustBeforeAskIsNotSent(t *testing.T) {
	for _, tc := range []struct {
		name string
		del  func(fx *runnerFixture) error
	}{
		{"workspace", func(fx *runnerFixture) error { return fx.s.DeleteWorkspace(fx.ws.Slug) }},
		{"collection", func(fx *runnerFixture) error { return fx.s.DeleteCollection(fx.col.ID, "") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newRunnerFixture(t)
			fx.r.beforeAsk = func() {
				if err := tc.del(fx); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := fx.r.Evaluate(context.Background(), fx.item.ID, triageSet); !errors.Is(err, ErrOwnerDeleted) {
				t.Fatalf("err = %v; want ErrOwnerDeleted", err)
			}
			if fx.called() != 0 {
				t.Fatalf("content of a %s deleted before the call was sent to the provider", tc.name)
			}
		})
	}
}

// Work owed in a collection that is archived and then RESTORED is evaluated
// after the restore — nothing enqueues on restore, so the job must have
// survived the archive.
func TestRunner_CollectionRestoreResumesHeldWork(t *testing.T) {
	fx := newRunnerFixture(t)
	if err := fx.s.DeleteCollection(fx.col.ID, ""); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // more than one pass: a held job must not be claimed, nor spin
		if n, err := fx.r.RunOnce(context.Background(), "tick", 10, time.Minute); err != nil || n != 0 {
			t.Fatalf("pass %d over an archived collection claimed %d (err %v); want 0", i, n, err)
		}
	}
	if _, err := fx.s.RestoreCollection(fx.ws.ID, fx.col.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := fx.r.RunOnce(context.Background(), "tick", 10, time.Minute); err != nil || n != 1 {
		t.Fatalf("after restore RunOnce claimed %d (err %v); want 1", n, err)
	}
	if fx.called() != 1 {
		t.Fatalf("provider called %d times after restore; want 1", fx.called())
	}
	if j, _ := fx.s.GetDecisionJob(fx.item.ID, triageSet); j != nil {
		t.Fatalf("job still owed after restore evaluation: %+v", j)
	}
}

// An archived collection must not look like "set not applicable" when a set
// has an Eligible predicate (GetCollection filters deleted_at IS NULL).
func TestRunner_ArchivedCollectionWithEligibleSetIsHeldNotInapplicable(t *testing.T) {
	s := storetest.NewSQLite(t)
	ws, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "Eligible"})
	if err != nil {
		t.Fatal(err)
	}
	col, err := s.CreateCollection(ws.ID, models.CollectionCreate{Name: "Tasks", Schema: `{"fields":[]}`})
	if err != nil {
		t.Fatal(err)
	}
	p, f := newFake(t, noulChoiceHandler)
	reg := NewRegistry()
	if err := reg.Register(QuestionSet{
		Name:      triageSet,
		Questions: triageQuestions(),
		Eligible:  func(*models.Item, *models.Collection) bool { return true },
	}); err != nil {
		t.Fatal(err)
	}
	r := NewRunner(s, p, reg)
	r.Install(s)

	item, err := s.CreateItem(ws.ID, col.ID, models.ItemCreate{Title: "Held item"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteCollection(col.ID, ""); err != nil {
		t.Fatal(err)
	}
	_, err = r.Evaluate(context.Background(), item.ID, triageSet)
	if !errors.Is(err, ErrOwnerDeleted) {
		t.Fatalf("Evaluate on archived collection with Eligible = %v; want ErrOwnerDeleted (not ErrSetNotApplicable)", err)
	}
	if len(f.requests) != 0 {
		t.Fatalf("provider called %d times; want 0", len(f.requests))
	}
}

// Work owed in a workspace that is soft-deleted and then
// RESTORED is evaluated after the restore — nothing enqueues on restore (it
// is a fan-out), so the job must have survived the deletion.
func TestRunner_WorkspaceRestoreResumesHeldWork(t *testing.T) {
	fx := newRunnerFixture(t)
	if err := fx.s.DeleteWorkspace(fx.ws.Slug); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // more than one pass: a held job must not be claimed, nor spin
		if n, err := fx.r.RunOnce(context.Background(), "tick", 10, time.Minute); err != nil || n != 0 {
			t.Fatalf("pass %d over a deleted workspace claimed %d (err %v); want 0", i, n, err)
		}
	}
	if err := fx.s.RestoreWorkspace(fx.ws.Slug); err != nil {
		t.Fatal(err)
	}
	if n, err := fx.r.RunOnce(context.Background(), "tick", 10, time.Minute); err != nil || n != 1 {
		t.Fatalf("after restore RunOnce claimed %d (err %v); want 1", n, err)
	}
	if fx.called() != 1 {
		t.Fatalf("provider called %d times after restore; want 1", fx.called())
	}
}

// An answer is current only for the QUESTION and MODEL that
// produced it. Rewording a question, or changing the pinned model, at an
// unchanged item state must re-ask — and the old answer must stop reading as
// current.
func TestRunner_QuestionOrModelChangeReasks(t *testing.T) {
	fx := newRunnerFixture(t)
	fx.evaluate(t)

	reworded := NewRegistry()
	qs := triageQuestions()
	qs["urgent"] = Noul("Does this block a release?", "", "")
	if err := reworded.Register(QuestionSet{Name: triageSet, Questions: qs}); err != nil {
		t.Fatal(err)
	}
	p2 := newTypesafe("test-key", "jev-1.13.0")
	p2.setEndpoint(fx.f.srv.URL)
	r2 := NewRunner(fx.s, p2, reworded)
	got, err := r2.Decisions(fx.item.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range got {
		want := d.QuestionKey != "urgent"
		if d.Current != want {
			t.Fatalf("after rewording `urgent`, %s current=%v; want %v", d.QuestionKey, d.Current, want)
		}
	}
	if called, err := r2.Evaluate(context.Background(), fx.item.ID, triageSet); err != nil || !called {
		t.Fatalf("a reworded question at an unchanged state was not re-asked (called=%v err=%v)", called, err)
	}

	p3 := newTypesafe("test-key", "jev-9.9.9")
	p3.setEndpoint(fx.f.srv.URL)
	r3 := NewRunner(fx.s, p3, reworded)
	if called, err := r3.Evaluate(context.Background(), fx.item.ID, triageSet); err != nil || !called {
		t.Fatalf("a model change at an unchanged state was not re-asked (called=%v err=%v)", called, err)
	}
}

// A provider OUTAGE must not lose owed work. Transient failures
// (5xx, 429, transport) back off indefinitely; only a permanent refusal (a 4xx
// naming the request itself) is dropped after repeated attempts.
func TestRunner_TransientFailuresAreNeverDropped(t *testing.T) {
	fx := newRunnerFixture(t)
	fx.f.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"detail":"upstream down"}`, http.StatusServiceUnavailable)
	})
	for i := 0; i < maxDecisionAttempts+2; i++ {
		// Expire any backoff so each pass claims the job again.
		expireDecisionBackoff(t, fx)
		if _, err := fx.r.RunOnce(context.Background(), "tick", 10, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	if j, _ := fx.s.GetDecisionJob(fx.item.ID, triageSet); j == nil {
		t.Fatalf("a job failing only transiently was dropped after %d attempts", maxDecisionAttempts+2)
	}
}

func TestRunner_PermanentRefusalIsDroppedAfterRepeatedAttempts(t *testing.T) {
	fx := newRunnerFixture(t)
	fx.f.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"detail":"bad request"}`, http.StatusBadRequest)
	})
	for i := 0; i < maxDecisionAttempts; i++ {
		expireDecisionBackoff(t, fx)
		if _, err := fx.r.RunOnce(context.Background(), "tick", 10, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	if j, _ := fx.s.GetDecisionJob(fx.item.ID, triageSet); j != nil {
		t.Fatalf("a permanently refused job was kept after %d attempts: %+v", maxDecisionAttempts, j)
	}
}

// expireDecisionBackoff makes a held-for-backoff job claimable now, through
// the same release a superseding write would cause.
func expireDecisionBackoff(t *testing.T, fx *runnerFixture) {
	t.Helper()
	j, _ := fx.s.GetDecisionJob(fx.item.ID, triageSet)
	if j == nil || j.ClaimedBy == "" {
		return
	}
	if err := fx.s.ReleaseDecisionJob(store.DecisionJob{ItemID: fx.item.ID, QuestionSet: triageSet, ClaimedBy: j.ClaimedBy}); err != nil {
		t.Fatal(err)
	}
}

// M35: a workspace deleted between the claim and the send, through RunOnce —
// the job is HELD (owed, unclaimed, no attempt), not dropped.
func TestRunner_WorkspaceDeletedMidJobIsHeld(t *testing.T) {
	fx := newRunnerFixture(t)
	fx.r.beforeAsk = func() {
		if err := fx.s.DeleteWorkspace(fx.ws.Slug); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := fx.r.RunOnce(context.Background(), "tick", 10, time.Minute); err != nil {
		t.Fatal(err)
	}
	j, _ := fx.s.GetDecisionJob(fx.item.ID, triageSet)
	if j == nil || j.ClaimedBy != "" || j.Attempts != 0 {
		t.Fatalf("job for a workspace deleted mid-job is %+v; want held (owed, unclaimed, attempts=0)", j)
	}
}

// A collection archived between the claim and the send, through RunOnce —
// the job is HELD (owed, unclaimed, no attempt), not dropped, and the provider
// is not called.
func TestRunner_CollectionArchivedMidJobIsHeld(t *testing.T) {
	fx := newRunnerFixture(t)
	fx.r.beforeAsk = func() {
		if err := fx.s.DeleteCollection(fx.col.ID, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := fx.r.RunOnce(context.Background(), "tick", 10, time.Minute); err != nil {
		t.Fatal(err)
	}
	if fx.called() != 0 {
		t.Fatalf("provider called %d times after mid-job collection archive; want 0", fx.called())
	}
	j, _ := fx.s.GetDecisionJob(fx.item.ID, triageSet)
	if j == nil || j.ClaimedBy != "" || j.Attempts != 0 {
		t.Fatalf("job for a collection archived mid-job is %+v; want held (owed, unclaimed, attempts=0)", j)
	}
}

// BUG-4022: an outcome the store refuses to record with the real message is
// still counted through runJob, so the permanent drop can fire. The store is
// poisoned by a trigger on the failure text, which is the provider's body.
func TestRunner_RefusedFailureMessageStillCountsAndDrops(t *testing.T) {
	fx := newRunnerFixture(t)
	if _, err := fx.s.DB().Exec(`CREATE TRIGGER decision_jobs_poison BEFORE UPDATE ON decision_jobs
		FOR EACH ROW WHEN NEW.last_error LIKE '%POISON-BODY%'
		BEGIN SELECT RAISE(ABORT, 'poisoned decision_jobs update'); END`); err != nil {
		t.Fatal(err)
	}
	fx.f.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"detail":"POISON-BODY bad request"}`, http.StatusBadRequest)
	})
	run := func() {
		t.Helper()
		expireDecisionBackoff(t, fx)
		if _, err := fx.r.RunOnce(context.Background(), "tick", 10, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	run()
	j, _ := fx.s.GetDecisionJob(fx.item.ID, triageSet)
	if j == nil || j.Attempts != 1 || j.LastError == "" {
		t.Fatalf("after one refused-message failure the job is %+v; want attempts=1 with an error", j)
	}
	for i := 1; i < maxDecisionAttempts; i++ {
		run()
	}
	if j, _ := fx.s.GetDecisionJob(fx.item.ID, triageSet); j != nil {
		t.Fatalf("a permanently refused job was kept after %d attempts: %+v", maxDecisionAttempts, j)
	}
}

// respondBadRequest makes the fixture's fake server answer 400 (a permanent
// refusal) while still recording each request so fx.called() stays accurate.
func respondBadRequest(fx *runnerFixture) {
	fx.f.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fx.f.requests = append(fx.f.requests, wireRequest{})
		http.Error(w, `{"detail":"bad request"}`, http.StatusBadRequest)
	})
}

// BUG-4030: when DropDecisionJob fails after an exhausted permanent refusal,
// subsequent claims of the same (generation, attempts) replay the drop instead
// of making another paid provider call.
func TestRunner_UnrecordedDropIsNotReasked(t *testing.T) {
	fx := newRunnerFixture(t)
	respondBadRequest(fx)
	run := func() {
		t.Helper()
		expireDecisionBackoff(t, fx)
		if _, err := fx.r.RunOnce(context.Background(), "tick", 10, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < maxDecisionAttempts-1; i++ {
		run()
	}
	j, _ := fx.s.GetDecisionJob(fx.item.ID, triageSet)
	if j == nil || j.Attempts != maxDecisionAttempts-1 {
		t.Fatalf("precondition: job = %+v; want attempts=%d", j, maxDecisionAttempts-1)
	}
	before := fx.called()

	if _, err := fx.s.DB().Exec(`CREATE TRIGGER decision_jobs_poison_delete BEFORE DELETE ON decision_jobs
		BEGIN SELECT RAISE(ABORT, 'poisoned decision_jobs delete'); END`); err != nil {
		t.Fatal(err)
	}
	run()
	if fx.called() != before+1 {
		t.Fatalf("after poisoned drop, provider called %d times; want %d", fx.called(), before+1)
	}
	if j, _ := fx.s.GetDecisionJob(fx.item.ID, triageSet); j == nil {
		t.Fatal("precondition: poisoned delete still removed the job")
	}

	for i := 0; i < 2; i++ {
		run()
		if fx.called() != before+1 {
			t.Fatalf("pass %d after poisoned drop: provider called %d times; want %d", i+1, fx.called(), before+1)
		}
		if j, _ := fx.s.GetDecisionJob(fx.item.ID, triageSet); j == nil {
			t.Fatalf("pass %d after poisoned drop: job vanished while trigger active", i+1)
		}
	}

	if _, err := fx.s.DB().Exec(`DROP TRIGGER decision_jobs_poison_delete`); err != nil {
		t.Fatal(err)
	}
	run()
	if j, _ := fx.s.GetDecisionJob(fx.item.ID, triageSet); j != nil {
		t.Fatalf("after dropping trigger, job is still present: %+v", j)
	}
	if fx.called() != before+1 {
		t.Fatalf("replaying the drop called the provider: got %d calls; want %d", fx.called(), before+1)
	}
}

// BUG-4030: when FailDecisionJob fails completely (attempt not counted),
// subsequent claims of the same (generation, attempts) replay the failure write
// instead of re-asking the provider. Once the write succeeds, normal retries resume.
func TestRunner_UnrecordedFailureIsNotReasked(t *testing.T) {
	fx := newRunnerFixture(t)
	respondBadRequest(fx)
	if _, err := fx.s.DB().Exec(`CREATE TRIGGER decision_jobs_poison_update BEFORE UPDATE ON decision_jobs
		FOR EACH ROW WHEN NEW.attempts > OLD.attempts
		BEGIN SELECT RAISE(ABORT, 'poisoned decision_jobs update'); END`); err != nil {
		t.Fatal(err)
	}
	run := func() {
		t.Helper()
		expireDecisionBackoff(t, fx)
		if _, err := fx.r.RunOnce(context.Background(), "tick", 10, time.Minute); err != nil {
			t.Fatal(err)
		}
	}

	run()
	if fx.called() != 1 {
		t.Fatalf("after first pass, provider called %d times; want 1", fx.called())
	}
	j, _ := fx.s.GetDecisionJob(fx.item.ID, triageSet)
	if j == nil || j.Attempts != 0 {
		t.Fatalf("after poisoned failure write, job = %+v; want attempts=0", j)
	}

	for i := 0; i < 2; i++ {
		run()
		if fx.called() != 1 {
			t.Fatalf("pass %d after poisoned failure: provider called %d times; want 1", i+1, fx.called())
		}
		j, _ = fx.s.GetDecisionJob(fx.item.ID, triageSet)
		if j == nil || j.Attempts != 0 {
			t.Fatalf("pass %d after poisoned failure: job = %+v; want attempts=0", i+1, j)
		}
	}

	if _, err := fx.s.DB().Exec(`DROP TRIGGER decision_jobs_poison_update`); err != nil {
		t.Fatal(err)
	}
	run()
	j, _ = fx.s.GetDecisionJob(fx.item.ID, triageSet)
	if j == nil || j.Attempts != 1 {
		t.Fatalf("after replay succeeds, job = %+v; want attempts=1", j)
	}
	if fx.called() != 1 {
		t.Fatalf("replaying the failure called the provider: got %d calls; want 1", fx.called())
	}

	run()
	if fx.called() != 2 {
		t.Fatalf("after normal retry resumes, provider called %d times; want 2", fx.called())
	}
}

// BUG-4030: a memoised unrecorded outcome applies only to the generation and
// attempt count it came from; a newer generation (re-enqueued write) discards
// the memo and evaluates the new work.
func TestRunner_UnrecordedOutcomeIsDiscardedForANewerGeneration(t *testing.T) {
	fx := newRunnerFixture(t)
	respondBadRequest(fx)
	run := func() {
		t.Helper()
		expireDecisionBackoff(t, fx)
		if _, err := fx.r.RunOnce(context.Background(), "tick", 10, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < maxDecisionAttempts-1; i++ {
		run()
	}
	before := fx.called()

	if _, err := fx.s.DB().Exec(`CREATE TRIGGER decision_jobs_poison_delete BEFORE DELETE ON decision_jobs
		BEGIN SELECT RAISE(ABORT, 'poisoned decision_jobs delete'); END`); err != nil {
		t.Fatal(err)
	}
	run()
	if fx.called() != before+1 {
		t.Fatalf("after poisoned drop, provider called %d times; want %d", fx.called(), before+1)
	}
	if j, _ := fx.s.GetDecisionJob(fx.item.ID, triageSet); j == nil {
		t.Fatal("precondition: poisoned delete still removed the job")
	}

	if _, err := fx.s.DB().Exec(`DROP TRIGGER decision_jobs_poison_delete`); err != nil {
		t.Fatal(err)
	}
	title := "Re-enqueued after poisoned drop"
	if _, err := fx.s.UpdateItem(fx.item.ID, models.ItemUpdate{Title: &title}); err != nil {
		t.Fatal(err)
	}
	j, _ := fx.s.GetDecisionJob(fx.item.ID, triageSet)
	if j == nil || j.Generation <= 1 || j.Attempts != 0 {
		t.Fatalf("precondition: after re-enqueue job = %+v; want generation>1 and attempts=0", j)
	}

	run()
	if fx.called() != before+2 {
		t.Fatalf("newer generation was not evaluated: provider called %d times; want %d", fx.called(), before+2)
	}
	j, _ = fx.s.GetDecisionJob(fx.item.ID, triageSet)
	if j == nil || j.Attempts != 1 {
		t.Fatalf("after evaluating newer generation, job = %+v; want present with attempts=1", j)
	}
}

// BUG-4030: a memoised unrecorded outcome applies only to the row instance
// (enqueued_at) it came from; a deleted and re-enqueued row starts again at
// generation 1, attempts 0 and must not inherit an old outcome.
func TestRunner_UnrecordedOutcomeIsDiscardedForANewRowInstance(t *testing.T) {
	fx := newRunnerFixture(t)
	respondBadRequest(fx)
	if _, err := fx.s.DB().Exec(`CREATE TRIGGER decision_jobs_poison_update BEFORE UPDATE ON decision_jobs
		FOR EACH ROW WHEN NEW.attempts > OLD.attempts
		BEGIN SELECT RAISE(ABORT, 'poisoned decision_jobs update'); END`); err != nil {
		t.Fatal(err)
	}
	run := func() {
		t.Helper()
		expireDecisionBackoff(t, fx)
		if _, err := fx.r.RunOnce(context.Background(), "tick", 10, time.Minute); err != nil {
			t.Fatal(err)
		}
	}

	run()
	if fx.called() != 1 {
		t.Fatalf("after first pass, provider called %d times; want 1", fx.called())
	}
	j, _ := fx.s.GetDecisionJob(fx.item.ID, triageSet)
	if j == nil || j.Generation != 1 || j.Attempts != 0 {
		t.Fatalf("after poisoned failure write, job = %+v; want generation=1 and attempts=0", j)
	}

	if _, err := fx.s.DB().Exec(`DROP TRIGGER decision_jobs_poison_update`); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.s.DB().Exec(`DELETE FROM decision_jobs WHERE item_id = ?`, fx.item.ID); err != nil {
		t.Fatal(err)
	}
	title := "Re-enqueued as a new row instance"
	if _, err := fx.s.UpdateItem(fx.item.ID, models.ItemUpdate{Title: &title}); err != nil {
		t.Fatal(err)
	}
	j, _ = fx.s.GetDecisionJob(fx.item.ID, triageSet)
	if j == nil || j.Generation != 1 || j.Attempts != 0 {
		t.Fatalf("precondition: after delete and re-enqueue job = %+v; want generation=1 and attempts=0", j)
	}

	run()
	if fx.called() != 2 {
		t.Fatalf("new row instance was not evaluated: provider called %d times; want 2", fx.called())
	}
	j, _ = fx.s.GetDecisionJob(fx.item.ID, triageSet)
	if j == nil || j.Attempts != 1 {
		t.Fatalf("after evaluating new row instance, job = %+v; want present with attempts=1", j)
	}
}

// BUG-4030: a memoised unrecorded outcome expires after unrecordedOutcomeTTL
// without a replay, while a failing replay refreshes its touched timestamp so
// the entry stays live while the store keeps refusing.
func TestRunner_UnrecordedOutcomeExpires(t *testing.T) {
	fx := newRunnerFixture(t)
	respondBadRequest(fx)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	fx.r.now = func() time.Time { return now }
	if _, err := fx.s.DB().Exec(`CREATE TRIGGER decision_jobs_poison_update BEFORE UPDATE ON decision_jobs
		FOR EACH ROW WHEN NEW.attempts > OLD.attempts
		BEGIN SELECT RAISE(ABORT, 'poisoned decision_jobs update'); END`); err != nil {
		t.Fatal(err)
	}
	run := func() {
		t.Helper()
		expireDecisionBackoff(t, fx)
		if _, err := fx.r.RunOnce(context.Background(), "tick", 10, time.Minute); err != nil {
			t.Fatal(err)
		}
	}

	run()
	if fx.called() != 1 {
		t.Fatalf("after first pass, provider called %d times; want 1", fx.called())
	}

	// Replay before TTL fails again and refreshes touched.
	now = now.Add(unrecordedOutcomeTTL / 2)
	run()
	if fx.called() != 1 {
		t.Fatalf("replay before TTL called provider: got %d calls; want 1", fx.called())
	}
	// Past original TTL, but within TTL of the refreshed replay.
	now = now.Add(unrecordedOutcomeTTL/2 + time.Minute)
	run()
	if fx.called() != 1 {
		t.Fatalf("failing replay did not refresh touched: got %d calls; want 1", fx.called())
	}

	// Advance past TTL since the last touch: entry expires and provider is called again.
	now = now.Add(unrecordedOutcomeTTL + time.Minute)
	run()
	if fx.called() != 2 {
		t.Fatalf("after TTL expired, provider called %d times; want 2", fx.called())
	}
}

// BUG-4030: expired entries are pruned before the cap check so orphaned
// entries cannot wedge the memo at maxUnrecordedOutcomes.
func TestRunner_UnrecordedMemoPrunesExpiredEntriesAtCap(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var r Runner
	r.now = func() time.Time { return now }
	cause := errors.New("refused")
	for i := 0; i < maxUnrecordedOutcomes; i++ {
		r.memoUnrecordedOutcome(
			jobKey{itemID: fmt.Sprintf("item-%d", i), questionSet: triageSet},
			unrecordedOutcome{enqueuedAt: "2026-01-01T00:00:00.000000000Z", generation: 1, attempts: 0, cause: cause},
		)
	}
	if len(r.unrecorded) != maxUnrecordedOutcomes {
		t.Fatalf("precondition: len(r.unrecorded) = %d; want %d", len(r.unrecorded), maxUnrecordedOutcomes)
	}

	now = now.Add(unrecordedOutcomeTTL + time.Second)
	freshKey := jobKey{itemID: "item-fresh", questionSet: triageSet}
	r.memoUnrecordedOutcome(
		freshKey,
		unrecordedOutcome{enqueuedAt: "2026-01-01T01:00:01.000000000Z", generation: 1, attempts: 0, cause: cause},
	)
	if len(r.unrecorded) != 1 {
		t.Fatalf("len(r.unrecorded) = %d; want 1", len(r.unrecorded))
	}
	if _, ok := r.unrecorded[freshKey]; !ok {
		t.Fatal("fresh entry was not stored after pruning expired entries")
	}
}

// BUG-4030: the in-process unrecorded-outcome memo is capped at
// maxUnrecordedOutcomes live entries and refuses overflow without evicting.
func TestRunner_UnrecordedMemoIsCapped(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var r Runner
	r.now = func() time.Time { return now }
	cause := errors.New("refused")
	for i := 0; i < maxUnrecordedOutcomes+10; i++ {
		r.memoUnrecordedOutcome(
			jobKey{itemID: fmt.Sprintf("item-%d", i), questionSet: triageSet},
			unrecordedOutcome{enqueuedAt: "2026-01-01T00:00:00.000000000Z", generation: 1, attempts: 0, cause: cause},
		)
	}
	if len(r.unrecorded) != maxUnrecordedOutcomes {
		t.Fatalf("len(r.unrecorded) = %d; want %d", len(r.unrecorded), maxUnrecordedOutcomes)
	}
	if _, ok := r.unrecorded[jobKey{itemID: "item-0", questionSet: triageSet}]; !ok {
		t.Fatal("first entry was evicted when memo reached cap")
	}
	if _, ok := r.unrecorded[jobKey{itemID: fmt.Sprintf("item-%d", maxUnrecordedOutcomes), questionSet: triageSet}]; ok {
		t.Fatal("overflow entry was added past maxUnrecordedOutcomes")
	}
}
