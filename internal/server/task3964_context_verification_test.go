package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

// TASK-3964: the context brief carries each parent's latest verdict per
// acceptance criterion, and a stale_verification conflict for a criterion
// whose latest verdict is a fail or no longer current.

const task3964Spec = "## Acceptance criteria\n\n- AC-1: lists open items\n- AC-2: hides closed items\n- AC-3: sorts by rank\n- AC-4: pages at 50\n- AC-5: shows a count\n"

func (f *ctxFixture) task3964Child(parent models.Item) models.Item {
	f.t.Helper()
	return f.itemIn("tasks", map[string]any{"title": "Child of " + parent.Ref, "content": "child body",
		"fields": `{"status":"open","parent":"` + parent.Ref + `"}`})
}

func (f *ctxFixture) task3964Verify(item models.Item, rev string, results ...map[string]any) {
	f.t.Helper()
	body := map[string]any{"results": results}
	if rev != "" {
		body["code_revision"] = rev
	}
	rr := f.do("POST", "/api/v1/workspaces/"+f.wsSlug+"/items/"+item.Ref+"/verifications", f.ownerTok, body)
	f.must(rr, http.StatusCreated, "record verifications")
}

func (f *ctxFixture) task3964Context(ref, query string) (*itemContextResponse, string) {
	f.t.Helper()
	rr := f.do("GET", "/api/v1/workspaces/"+f.wsSlug+"/items/"+ref+"/context"+query, f.ownerTok, nil)
	f.must(rr, http.StatusOK, "context")
	var resp itemContextResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		f.t.Fatalf("decode: %v: %s", err, rr.Body.String())
	}
	return &resp, rr.Body.String()
}

func task3964Conflicts(resp *itemContextResponse) []itemContextConflict {
	var out []itemContextConflict
	for _, c := range resp.Conflicts {
		if c.Kind == "stale_verification" {
			out = append(out, c)
		}
	}
	return out
}

func TestTASK3964_ContextParentCarriesLatestVerification(t *testing.T) {
	t.Parallel()
	forEachDialect(t, func(t *testing.T, d store.DriverType) {
		f := newCtxFixture(t, d)
		spec := f.itemIn("plans", map[string]any{"title": "Verified plan", "content": task3964Spec})
		child := f.task3964Child(spec)
		rev := strings.Repeat("ab", 20)
		f.task3964Verify(spec, "",
			map[string]any{"criterion": "AC-1", "verdict": "fail", "evidence": "SECRET-EVIDENCE-OLD"},
			map[string]any{"criterion": "AC-2", "verdict": "cant_tell"})
		f.task3964Verify(spec, rev,
			map[string]any{"criterion": "AC-1", "verdict": "pass", "evidence": "SECRET-EVIDENCE-NEW", "evidence_url": "https://ci.example/run/1"})

		resp, raw := f.task3964Context(child.Ref, "?intent=implement")
		if len(resp.Parents) != 1 || resp.Parents[0].Ref != spec.Ref {
			t.Fatalf("parents = %+v", resp.Parents)
		}
		got := resp.Parents[0].Verification
		if len(got) != 2 {
			t.Fatalf("verification = %+v, want the latest row for AC-1 and AC-2", got)
		}
		if got[0].ID != "AC-1" || got[0].Verdict != "pass" || got[0].State != models.VerificationCurrent ||
			got[0].CodeRevision != rev[:12] || got[0].At == "" {
			t.Errorf("AC-1 entry = %+v", got[0])
		}
		if got[1].ID != "AC-2" || got[1].Verdict != "cant_tell" || got[1].State != models.VerificationCurrent || got[1].CodeRevision != "" {
			t.Errorf("AC-2 entry = %+v", got[1])
		}
		// No evidence text, URL, verifier or run id in the brief.
		for _, leak := range []string{"SECRET-EVIDENCE", "ci.example", "evidence", "run_id"} {
			if strings.Contains(raw, leak) {
				t.Errorf("the brief carries %q: %s", leak, raw)
			}
		}
		if len(task3964Conflicts(resp)) != 0 {
			t.Errorf("a current pass and a current cant_tell fired: %+v", resp.Conflicts)
		}
	})
}

func TestTASK3964_ContextParentWithoutACsHasNoVerification(t *testing.T) {
	t.Parallel()
	forEachDialect(t, func(t *testing.T, d store.DriverType) {
		f := newCtxFixture(t, d)
		bare := f.itemIn("plans", map[string]any{"title": "No criteria", "content": "just prose"})
		unverified := f.itemIn("plans", map[string]any{"title": "Unverified", "content": task3964Spec})
		for _, parent := range []models.Item{bare, unverified} {
			child := f.task3964Child(parent)
			resp, raw := f.task3964Context(child.Ref, "")
			if len(resp.Parents) != 1 {
				t.Fatalf("%s: parents = %+v", parent.Title, resp.Parents)
			}
			if resp.Parents[0].Verification != nil || strings.Contains(raw, `"verification"`) {
				t.Errorf("%s: the parent carries a verification field: %s", parent.Title, raw)
			}
			if len(task3964Conflicts(resp)) != 0 {
				t.Errorf("%s: no rows fired a conflict: %+v", parent.Title, resp.Conflicts)
			}
		}
	})
}

// The verification array is part of the parent: admitted or omitted with it,
// and counted in its size.
func TestTASK3964_ContextVerificationOmittedWithParent(t *testing.T) {
	t.Parallel()
	forEachDialect(t, func(t *testing.T, d store.DriverType) {
		f := newCtxFixture(t, d)
		spec := f.itemIn("plans", map[string]any{"title": "Verified plan", "content": task3964Spec})
		child := f.task3964Child(spec)
		f.task3964Verify(spec, strings.Repeat("cd", 20),
			map[string]any{"criterion": "AC-1", "verdict": "pass"},
			map[string]any{"criterion": "AC-3", "verdict": "pass"})

		full, _ := f.task3964Context(child.Ref, "")
		if len(full.Parents) != 1 || len(full.Parents[0].Verification) != 2 {
			t.Fatalf("full brief parents = %+v", full.Parents)
		}
		withVer := partSize(full.Parents[0])
		bare := full.Parents[0]
		bare.Verification = nil
		if partSize(bare) >= withVer {
			t.Fatalf("precondition: the verification array adds no size")
		}
		itemOnly := partSize(full.Item)

		// One byte short of the parent with its verdicts: the parent is
		// omitted whole, at its full size.
		resp, raw := f.task3964Context(child.Ref, "?budget="+itoa(itemOnly+withVer-1))
		if len(resp.Parents) != 0 || strings.Contains(raw, `"verification"`) {
			t.Fatalf("the parent shipped (or its verdicts did) past the budget: %s", raw)
		}
		if len(resp.Omitted) == 0 || resp.Omitted[0].Part != "parent" || resp.Omitted[0].Ref != spec.Ref || resp.Omitted[0].Size != withVer {
			t.Errorf("omitted = %+v, want the parent at %d", resp.Omitted, withVer)
		}

		// Exactly enough: it ships with its verdicts.
		resp, _ = f.task3964Context(child.Ref, "?budget="+itoa(itemOnly+withVer))
		if len(resp.Parents) != 1 || len(resp.Parents[0].Verification) != 2 {
			t.Errorf("at an exact budget the parent should ship with its verdicts: %+v", resp.Parents)
		}
	})
}

func TestTASK3964_StaleVerificationConflict(t *testing.T) {
	t.Parallel()
	forEachDialect(t, func(t *testing.T, d store.DriverType) {
		f := newCtxFixture(t, d)
		spec := f.itemIn("plans", map[string]any{"title": "Verified plan", "content": task3964Spec})
		child := f.task3964Child(spec)
		f.task3964Verify(spec, "",
			map[string]any{"criterion": "AC-1", "verdict": "fail", "evidence": "still shows closed"},
			map[string]any{"criterion": "AC-2", "verdict": "pass"},
			map[string]any{"criterion": "AC-3", "verdict": "pass"},
			map[string]any{"criterion": "AC-4", "verdict": "pass"})
		// AC-5 is never verified.

		// Reword AC-2 and drop AC-3.
		reworded := "## Acceptance criteria\n\n- AC-1: lists open items\n- AC-2: hides closed and archived items\n- AC-4: pages at 50\n- AC-5: shows a count\n"
		rr := f.do("PATCH", "/api/v1/workspaces/"+f.wsSlug+"/items/"+spec.Ref, f.ownerTok, map[string]any{"content": reworded})
		f.must(rr, http.StatusOK, "reword the spec")

		resp, _ := f.task3964Context(child.Ref, "")
		if len(resp.Parents) != 1 {
			t.Fatalf("parents = %+v", resp.Parents)
		}
		states := map[string]string{}
		for _, v := range resp.Parents[0].Verification {
			states[v.ID] = v.Verdict + "/" + v.State
		}
		want := map[string]string{
			"AC-1": "fail/" + models.VerificationCurrent,
			"AC-2": "pass/" + models.VerificationCriterionChanged,
			"AC-3": "pass/" + models.VerificationCriterionRemoved,
			"AC-4": "pass/" + models.VerificationCurrent,
		}
		for id, w := range want {
			if states[id] != w {
				t.Errorf("%s = %q, want %q (all: %v)", id, states[id], w, states)
			}
		}
		if _, ok := states["AC-5"]; ok {
			t.Errorf("AC-5 has no rows but carries an entry: %v", states)
		}

		fired := map[string]itemContextConflict{}
		for _, c := range task3964Conflicts(resp) {
			id := strings.SplitN(c.Detail, " ", 2)[0]
			fired[id] = c
		}
		for _, id := range []string{"AC-1", "AC-2", "AC-3"} {
			c, ok := fired[id]
			if !ok {
				t.Errorf("%s did not fire: %+v", id, resp.Conflicts)
				continue
			}
			if len(c.Refs) != 1 || c.Refs[0] != spec.Ref || !strings.HasPrefix(c.Detail, id+" on "+spec.Ref+": latest verdict ") {
				t.Errorf("%s conflict = %+v", id, c)
			}
		}
		if c := fired["AC-1"]; c.Detail != "AC-1 on "+spec.Ref+": latest verdict fail (current)" {
			t.Errorf("AC-1 detail = %q", c.Detail)
		}
		for _, id := range []string{"AC-4", "AC-5"} {
			if _, ok := fired[id]; ok {
				t.Errorf("%s fired: %+v", id, fired[id])
			}
		}
		if len(fired) != 3 {
			t.Errorf("fired %d stale_verification conflicts, want 3: %+v", len(fired), resp.Conflicts)
		}
	})
}

// The predicate alone, including superseded, which a latest row never reads
// on the server but the rule still covers.
func TestTASK3964_VerificationConflictsPredicate(t *testing.T) {
	t.Parallel()
	rows := []itemContextVerification{
		{ID: "AC-1", Verdict: "pass", State: models.VerificationCurrent},
		{ID: "AC-2", Verdict: "cant_tell", State: models.VerificationCurrent},
		{ID: "AC-3", Verdict: "fail", State: models.VerificationCurrent},
		{ID: "AC-4", Verdict: "pass", State: models.VerificationSuperseded},
		{ID: "AC-5", Verdict: "pass", State: models.VerificationCriterionChanged},
		{ID: "AC-6", Verdict: "cant_tell", State: models.VerificationCriterionRemoved},
	}
	got := verificationConflicts("PLAN-3", rows)
	var details []string
	for _, c := range got {
		if c.Kind != "stale_verification" || len(c.Refs) != 1 || c.Refs[0] != "PLAN-3" {
			t.Errorf("conflict = %+v", c)
		}
		details = append(details, c.Detail)
	}
	want := []string{
		"AC-3 on PLAN-3: latest verdict fail (current)",
		"AC-4 on PLAN-3: latest verdict pass (superseded)",
		"AC-5 on PLAN-3: latest verdict pass (criterion_changed)",
		"AC-6 on PLAN-3: latest verdict cant_tell (criterion_removed)",
	}
	if strings.Join(details, "|") != strings.Join(want, "|") {
		t.Errorf("details =\n%s\nwant\n%s", strings.Join(details, "\n"), strings.Join(want, "\n"))
	}
	if n := len(verificationConflicts("PLAN-3", nil)); n != 0 {
		t.Errorf("no rows fired %d conflicts", n)
	}
}
