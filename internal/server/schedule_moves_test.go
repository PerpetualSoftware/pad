package server

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// A due reminder says how often it was moved, and a move without a comment is
// told how to record why.
func TestDueReminderCarriesItsMoves(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)
	item := createItem(t, srv, slug, "tasks", map[string]interface{}{"title": "Revisit the schema", "fields": `{"status":"open"}`})
	armed := armViaAPI(t, srv, slug, item, pastInstant)
	srv.runReminderTick()
	if r := getDashboard(t, srv, slug).SuggestedNext[0].Reason; strings.Contains(r, "Moved") {
		t.Fatalf("never moved: %q", r)
	}

	path := "/api/v1/workspaces/" + slug + "/items/" + item.ID + "/commitment/resolve"
	resolve := func(state, comment string) map[string]any {
		t.Helper()
		body := map[string]any{"occurrence_at": *armed.OccurrenceAt, "state": state, "until": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}
		if comment != "" {
			body["comment"] = comment
		}
		rr := doRequest(srv, "POST", path, body)
		if rr.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", state, rr.Code, rr.Body.String())
		}
		res, _ := schedMap(t, rr)["resolution"].(map[string]any)
		return res
	}
	res := resolve("snooze", "waiting on review")
	if s, _ := res["moves_summary"].(string); !strings.HasPrefix(s, "Moved once, today: +") || !strings.HasSuffix(s, " Last reason: waiting on review.") {
		t.Fatalf("moves_summary = %q", s)
	}
	if h, ok := res["reason_hint"]; ok {
		t.Fatalf("reason_hint = %v beside a reason", h)
	}
	res = resolve("move", "")
	if h, _ := res["reason_hint"].(string); !strings.Contains(h, "comment") {
		t.Fatalf("reason_hint = %q", h)
	}

	// The moved occurrence comes due.
	if _, err := srv.store.FireDueReminders(time.Now().Add(2*time.Hour).UTC().Format(time.RFC3339), 0); err != nil {
		t.Fatal(err)
	}
	dash := getDashboard(t, srv, slug)
	if len(dash.PendingReminders) != 1 || len(dash.SuggestedNext) == 0 {
		t.Fatalf("dashboard = %+v", dash)
	}
	line := dash.PendingReminders[0].MovesSummary
	if !strings.HasPrefix(line, "Moved 2 times in under a day: ") || !strings.HasSuffix(line, "Last reason: waiting on review.") {
		t.Fatalf("moves_summary = %q", line)
	}
	if r := dash.SuggestedNext[0].Reason; !strings.HasPrefix(r, "REMINDER due") || !strings.HasSuffix(r, ". "+line) {
		t.Fatalf("reason = %q", r)
	}
}
