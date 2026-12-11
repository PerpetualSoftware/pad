package server

import (
	"net/http"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/metrics"
	"github.com/PerpetualSoftware/pad/internal/store"
	dto "github.com/prometheus/client_model/go"
)

// TASK-3497: a stripe plan write with no revision cannot be ordered against
// the others, so /admin/plan refuses it and writes nothing.

type planRow struct {
	plan, source string
	revision     int64
}

func readPlanRow(t *testing.T, srv *Server, userID string) planRow {
	t.Helper()
	var row planRow
	if err := srv.store.DB().QueryRow(srv.store.D().Rebind(
		`SELECT plan, plan_source, plan_revision FROM users WHERE id = ?`), userID).Scan(&row.plan, &row.source, &row.revision); err != nil {
		t.Fatal(err)
	}
	return row
}

func stripePlanWrites(t *testing.T, m *metrics.Metrics, outcome string) float64 {
	t.Helper()
	var out dto.Metric
	if err := m.PlanWritesTotal.WithLabelValues(store.PlanSourceStripe, outcome).Write(&out); err != nil {
		t.Fatal(err)
	}
	return out.GetCounter().GetValue()
}

func TestTASK3497_SetPlanRefusesAStripeWriteWithNoRevision(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		held     string
		plan     string
		revision any // nil omits the key
	}{
		{"absent, pro", "free", "pro", nil},
		{"zero, pro", "free", "pro", 0},
		{"absent, free", "pro", "free", nil},
		{"zero, free", "pro", "free", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv, _, u := planSourceServer(t)
			m := metrics.New()
			srv.SetMetrics(m)

			// The row holds the other plan from Stripe, so either write
			// would change it and the source rule would let it.
			if got := decodeSetPlan(t, postSetPlan(t, srv, map[string]any{
				"user_id": u.ID, "plan": tc.held, "source": "stripe", "revision": 2000,
			})); !got.Applied {
				t.Fatalf("seed: %+v, want applied", got)
			}
			before := readPlanRow(t, srv, u.ID)
			if want := (planRow{tc.held, store.PlanSourceStripe, 2000}); before != want {
				t.Fatalf("seeded row = %+v, want %+v", before, want)
			}
			refused, applied := stripePlanWrites(t, m, "no_revision"), stripePlanWrites(t, m, "applied")
			if applied != 1 {
				t.Fatalf("applied = %v after the seed, want 1", applied)
			}

			body := map[string]any{"user_id": u.ID, "plan": tc.plan, "source": "stripe"}
			if tc.revision != nil {
				body["revision"] = tc.revision
			}
			rr := postSetPlan(t, srv, body)
			if rr.Code != http.StatusBadRequest || veErrorCode(rr) != "revision_required" {
				t.Errorf("got %d %s, want 400 revision_required", rr.Code, rr.Body.String())
			}
			if after := readPlanRow(t, srv, u.ID); after != before {
				t.Errorf("row = %+v after a refused write, want %+v", after, before)
			}
			if got := stripePlanWrites(t, m, "no_revision"); got != refused+1 {
				t.Errorf("no_revision = %v, want %v", got, refused+1)
			}
			if got := stripePlanWrites(t, m, "applied"); got != applied {
				t.Errorf("applied = %v, want %v", got, applied)
			}
		})
	}
}

// The regression: an old Stripe state, sent with no revision, restored a plan
// that a newer write had removed.
func TestTASK3497_SetPlanWithNoRevisionCannotRestoreARemovedPlan(t *testing.T) {
	t.Parallel()
	srv, _, u := planSourceServer(t)
	if got := decodeSetPlan(t, postSetPlan(t, srv, map[string]any{
		"user_id": u.ID, "plan": "free", "source": "stripe", "revision": 2000,
	})); !got.Applied {
		t.Fatalf("free at 2000: %+v, want applied", got)
	}
	rr := postSetPlan(t, srv, map[string]any{"user_id": u.ID, "plan": "pro", "source": "stripe"})
	if rr.Code != http.StatusBadRequest || veErrorCode(rr) != "revision_required" {
		t.Errorf("pro with no revision: %d %s, want 400 revision_required", rr.Code, rr.Body.String())
	}
	if row := readPlanRow(t, srv, u.ID); row.plan != "free" {
		t.Errorf("row plan = %q, want free", row.plan)
	}
}

// Only a stripe write needs a revision: a manual one, named or by omission,
// applies without.
func TestTASK3497_SetPlanManualWriteNeedsNoRevision(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, source string }{{"omitted", ""}, {"named", "manual"}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv, _, u := planSourceServer(t)
			body := map[string]any{"user_id": u.ID, "plan": "pro"}
			if tc.source != "" {
				body["source"] = tc.source
			}
			if got := decodeSetPlan(t, postSetPlan(t, srv, body)); !got.Applied || got.Plan != "pro" || got.PlanSource != store.PlanSourceManual {
				t.Errorf("manual pro: %+v, want applied pro/manual", got)
			}
			if row := readPlanRow(t, srv, u.ID); row.plan != "pro" || row.source != store.PlanSourceManual {
				t.Errorf("row = %+v, want pro/manual", row)
			}
		})
	}
}

// The cloud secret is checked first: a caller without it learns nothing about
// the revision rule and is not counted.
func TestTASK3497_SetPlanChecksTheSecretBeforeTheRevision(t *testing.T) {
	t.Parallel()
	srv, _, u := planSourceServer(t)
	m := metrics.New()
	srv.SetMetrics(m)
	const wrong = "not-the-secret"
	rr := doRequestWithHeaders(srv, "POST", "/api/v1/admin/plan",
		map[string]any{"user_id": u.ID, "plan": "pro", "source": "stripe", "cloud_secret": wrong},
		map[string]string{"X-Cloud-Secret": wrong})
	if rr.Code != http.StatusForbidden || veErrorCode(rr) == "revision_required" {
		t.Errorf("got %d %s, want the 403 for a wrong secret", rr.Code, rr.Body.String())
	}
	if got := stripePlanWrites(t, m, "no_revision"); got != 0 {
		t.Errorf("no_revision = %v for an unauthenticated caller, want 0", got)
	}
}
