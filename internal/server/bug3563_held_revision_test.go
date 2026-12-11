package server

import (
	"testing"
	"time"
)

// BUG-3563: /admin/plan answers the revision it holds on a stale_revision
// refusal, and on no other answer.
func TestBUG3563_OnlyAStaleRefusalAnswersTheHeldRevision(t *testing.T) {
	t.Parallel()
	srv, _, u := planSourceServer(t)
	absent := func(name string, got map[string]any) {
		t.Helper()
		if v, ok := got["plan_revision"]; ok {
			t.Errorf("%s answered plan_revision %v, want no such field", name, v)
		}
	}

	got := postSetPlanAny(t, srv, map[string]any{"user_id": u.ID, "plan": "pro", "source": "stripe", "revision": 2000})
	if got["applied"] != true {
		t.Fatalf("first write: %v", got)
	}
	absent("an applied write", got)

	got = postSetPlanAny(t, srv, map[string]any{"user_id": u.ID, "plan": "free", "source": "stripe", "revision": 1000})
	if got["applied"] != false || got["reason"] != "stale_revision" || got["plan_revision"] != float64(2000) {
		t.Errorf("a stale write: %v, want refused stale_revision with plan_revision 2000", got)
	}

	if got = postSetPlanAny(t, srv, map[string]any{"user_id": u.ID, "plan": "pro", "source": "manual"}); got["applied"] != true {
		t.Fatalf("manual grant: %v", got)
	}
	// Newer than the manual write's fence, so only the source rule refuses it.
	got = postSetPlanAny(t, srv, map[string]any{"user_id": u.ID, "plan": "free", "source": "stripe", "revision": time.Now().Add(time.Hour).UnixMilli()})
	if got["applied"] != false || got["reason"] != "source" {
		t.Fatalf("a stripe lowering of a manual grant: %v, want refused by source", got)
	}
	absent("a source refusal", got)
}
