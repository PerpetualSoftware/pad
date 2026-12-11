package store

import (
	"testing"
	"time"
)

// BUG-3563: a write refused as stale answers the revision the row holds, so
// the caller can tell its own clock running behind from a newer write having
// won. No other answer carries it. Runs on SQLite, and on Postgres under
// make test-pg.
func TestSetUserPlan_StaleRefusalCarriesTheHeldRevision(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u := createTestUser(t, s, "held3563@example.com", "Held", "s3cret")
	write := func(w PlanWrite) PlanWriteResult {
		t.Helper()
		res, err := s.SetUserPlan(u.ID, w)
		if err != nil {
			t.Fatalf("SetUserPlan(%+v): %v", w, err)
		}
		return res
	}

	held := time.Now().UnixMilli() // beyond int4, as real revisions are
	if res := write(PlanWrite{Plan: "pro", Source: PlanSourceStripe, Revision: held}); !res.Applied || res.HeldRevision != 0 {
		t.Errorf("an applied write = %+v, want applied with no held revision", res)
	}
	for _, rev := range []int64{held - 1, held} {
		res := write(PlanWrite{Plan: "free", Source: PlanSourceStripe, Revision: rev})
		if res.Applied || res.Reason != PlanRefusedStaleRevision || res.HeldRevision != held {
			t.Errorf("revision %d against held %d = %+v, want refused stale_revision carrying the held one", rev, held, res)
		}
	}

	if res := write(PlanWrite{Plan: "pro", Source: PlanSourceManual}); !res.Applied || res.HeldRevision != 0 {
		t.Errorf("a manual write = %+v, want applied with no held revision", res)
	}
	// Newer than the manual write's fence, so only the source rule refuses it.
	res := write(PlanWrite{Plan: "free", Source: PlanSourceStripe, Revision: time.Now().Add(time.Hour).UnixMilli()})
	if res.Applied || res.Reason != PlanRefusedSource || res.HeldRevision != 0 {
		t.Errorf("a source refusal = %+v, want no held revision", res)
	}
}
