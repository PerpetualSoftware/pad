package store

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestListRemindersForItem_Paused(t *testing.T) {
	t.Parallel()
	f := newSchedFixture(t)
	remindAt := "2026-10-26T09:00:00Z"
	id := armReminder(t, f.s, f.ws.ID, f.item.ID, remindAt)

	listOne := func(wsID, itemID string) *models.Reminder {
		t.Helper()
		rs, err := f.s.ListRemindersForItem(wsID, itemID)
		if err != nil {
			t.Fatalf("ListRemindersForItem: %v", err)
		}
		if len(rs) != 1 {
			t.Fatalf("ListRemindersForItem returned %d rows, want 1", len(rs))
		}
		return rs[0]
	}
	hasPausedKey := func(v any) bool {
		t.Helper()
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		return strings.Contains(string(raw), `"paused"`)
	}

	// Open item: armed, not paused, key omitted from JSON.
	if r := listOne(f.ws.ID, f.item.ID); r.Paused || hasPausedKey(r) {
		t.Fatalf("open item reminder = %+v, want Paused=false and omitted", r)
	}

	// Arm then close: Paused is true, JSON includes paused:true.
	if _, err := f.s.UpdateItem(f.item.ID, models.ItemUpdate{Fields: ptr(`{"status":"done"}`)}); err != nil {
		t.Fatal(err)
	}
	if r := listOne(f.ws.ID, f.item.ID); !r.Paused || !hasPausedKey(r) {
		t.Fatalf("closed item reminder = %+v, want Paused=true", r)
	}
	// GetReminder and ExportWorkspace must not carry paused.
	if got := f.reminder(t, id); got.Paused || hasPausedKey(got) {
		t.Fatalf("GetReminder on closed item = %+v, want Paused=false", got)
	}
	if exp, err := f.s.ExportWorkspace(f.ws.Slug); err != nil {
		t.Fatalf("ExportWorkspace: %v", err)
	} else if hasPausedKey(exp) {
		t.Fatalf("ExportWorkspace carried paused key")
	}

	// Reopen: Paused is false again.
	if _, err := f.s.UpdateItem(f.item.ID, models.ItemUpdate{Fields: ptr(`{"status":"open"}`)}); err != nil {
		t.Fatal(err)
	}
	if r := listOne(f.ws.ID, f.item.ID); r.Paused || hasPausedKey(r) {
		t.Fatalf("reopened item reminder = %+v, want Paused=false", r)
	}

	// Archived open item: archiving alone does not set Paused.
	if err := f.s.DeleteItem(f.item.ID); err != nil {
		t.Fatal(err)
	}
	if r := listOne(f.ws.ID, f.item.ID); r.Paused || hasPausedKey(r) {
		t.Fatalf("archived open item reminder = %+v, want Paused=false", r)
	}
	if _, err := f.s.RestoreItem(f.item.ID); err != nil {
		t.Fatal(err)
	}

	// Fired reminder on a closed item: never paused, and neither event payload
	// nor pending reminders carry paused.
	if got := f.fire(t, "2026-10-29T12:00:00Z"); len(got) != 1 {
		t.Fatalf("fire returned %d rows, want 1", len(got))
	}
	var payload string
	if err := f.s.db.QueryRow(f.s.q(`SELECT payload FROM event_outbox WHERE event_type = 'item.reminder_due' LIMIT 1`)).Scan(&payload); err != nil {
		t.Fatalf("read outbox payload: %v", err)
	}
	if strings.Contains(payload, `"paused"`) {
		t.Fatalf("item.reminder_due payload carried paused: %s", payload)
	}
	if _, err := f.s.UpdateItem(f.item.ID, models.ItemUpdate{Fields: ptr(`{"status":"done"}`)}); err != nil {
		t.Fatal(err)
	}
	if r := listOne(f.ws.ID, f.item.ID); r.Paused || hasPausedKey(r) {
		t.Fatalf("fired reminder on closed item = %+v, want Paused=false", r)
	}
	pending, _, err := f.s.ListPendingReminders(f.ws.ID, PendingReminderScope{}, 10, 0)
	if err != nil {
		t.Fatalf("ListPendingReminders: %v", err)
	}
	if len(pending) != 1 || pending[0].Paused || hasPausedKey(pending[0]) {
		t.Fatalf("ListPendingReminders = %+v, want Paused=false and omitted", pending)
	}
}

func TestListRemindersForItem_CustomTerminalOptions(t *testing.T) {
	t.Parallel()
	f := newSchedFixture(t)
	customSchema := `{"fields":[{"key":"status","label":"Status","type":"select","options":["queued","shipped","scrapped"],"default":"queued","terminal_options":["shipped","scrapped"],"abandoned_options":["scrapped"]}]}`
	coll, err := f.s.CreateCollection(f.ws.ID, models.CollectionCreate{Name: "Releases", Schema: customSchema})
	if err != nil {
		t.Fatal(err)
	}
	it, err := f.s.CreateItem(f.ws.ID, coll.ID, models.ItemCreate{Title: "v1.0", Fields: `{"status":"queued"}`})
	if err != nil {
		t.Fatal(err)
	}
	armReminder(t, f.s, f.ws.ID, it.ID, "2026-10-26T09:00:00Z")

	checkPaused := func(status string, want bool) {
		t.Helper()
		if _, err := f.s.UpdateItem(it.ID, models.ItemUpdate{Fields: ptr(`{"status":"` + status + `"}`)}); err != nil {
			t.Fatal(err)
		}
		rs, err := f.s.ListRemindersForItem(f.ws.ID, it.ID)
		if err != nil || len(rs) != 1 {
			t.Fatalf("status=%s: rs=%+v err=%v", status, rs, err)
		}
		if rs[0].Paused != want {
			t.Errorf("status=%s: Paused=%v, want %v", status, rs[0].Paused, want)
		}
	}

	checkPaused("queued", false)
	checkPaused("shipped", true)
	checkPaused("scrapped", true)
	checkPaused("queued", false)
}

func TestListRemindersForItem_PausedAgreesWithFireDueReminders(t *testing.T) {
	t.Parallel()
	customSchema := `{"fields":[{"key":"status","label":"Status","type":"select","options":["queued","shipped","scrapped"],"default":"queued","terminal_options":["shipped","scrapped"],"abandoned_options":["scrapped"]}]}`
	cases := []struct {
		name       string
		schema     string
		openStatus string
		testStatus string
		wantPaused bool
	}{
		{name: "default open", openStatus: "open", testStatus: "open", wantPaused: false},
		{name: "default done", openStatus: "open", testStatus: "done", wantPaused: true},
		{name: "default cancelled", openStatus: "open", testStatus: "cancelled", wantPaused: true},
		{name: "custom open", schema: customSchema, openStatus: "queued", testStatus: "queued", wantPaused: false},
		{name: "custom delivering terminal", schema: customSchema, openStatus: "queued", testStatus: "shipped", wantPaused: true},
		{name: "custom abandoning terminal", schema: customSchema, openStatus: "queued", testStatus: "scrapped", wantPaused: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newSchedFixture(t)
			it := f.item
			if tc.schema != "" {
				coll, err := f.s.CreateCollection(f.ws.ID, models.CollectionCreate{Name: "Custom", Schema: tc.schema})
				if err != nil {
					t.Fatal(err)
				}
				it, err = f.s.CreateItem(f.ws.ID, coll.ID, models.ItemCreate{Title: "Custom item", Fields: `{"status":"` + tc.openStatus + `"}`})
				if err != nil {
					t.Fatal(err)
				}
			}
			armReminder(t, f.s, f.ws.ID, it.ID, "2026-10-26T09:00:00Z")
			if tc.testStatus != tc.openStatus {
				if _, err := f.s.UpdateItem(it.ID, models.ItemUpdate{Fields: ptr(`{"status":"` + tc.testStatus + `"}`)}); err != nil {
					t.Fatal(err)
				}
			}

			rs, err := f.s.ListRemindersForItem(f.ws.ID, it.ID)
			if err != nil || len(rs) != 1 {
				t.Fatalf("ListRemindersForItem: %+v %v", rs, err)
			}
			if rs[0].Paused != tc.wantPaused {
				t.Fatalf("Paused = %v, want %v", rs[0].Paused, tc.wantPaused)
			}

			fired := f.fire(t, "2026-10-29T12:00:00Z")
			if rs[0].Paused {
				if len(fired) != 0 {
					t.Fatalf("Paused=true but FireDueReminders fired %d rows", len(fired))
				}
				if _, err := f.s.UpdateItem(it.ID, models.ItemUpdate{Fields: ptr(`{"status":"` + tc.openStatus + `"}`)}); err != nil {
					t.Fatal(err)
				}
				afterReopen := f.fire(t, "2026-10-29T12:00:00Z")
				if len(afterReopen) != 1 || afterReopen[0].ItemID != it.ID {
					t.Fatalf("after reopen FireDueReminders = %+v, want 1 row for %s", afterReopen, it.ID)
				}
			} else {
				if len(fired) != 1 || fired[0].ItemID != it.ID {
					t.Fatalf("Paused=false but FireDueReminders = %+v, want 1 row for %s", fired, it.ID)
				}
			}
		})
	}
}
