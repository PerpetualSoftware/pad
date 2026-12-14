package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func rawWarningsMap(t *testing.T, rr *httptest.ResponseRecorder) (map[string]any, bool) {
	t.Helper()
	var body map[string]json.RawMessage
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %s: %v", rr.Body.String(), err)
	}
	raw, ok := body["warnings"]
	if !ok {
		return nil, false
	}
	var w map[string]any
	if err := json.Unmarshal(raw, &w); err != nil {
		t.Fatalf("decode warnings %s: %v", string(raw), err)
	}
	return w, true
}

func TestItemUpdate_ReminderPausedWarning(t *testing.T) {
	t.Parallel()

	patch := func(t *testing.T, srv *Server, ws, itemID string, body map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		rr := doRequest(srv, http.MethodPatch, "/api/v1/workspaces/"+ws+"/items/"+itemID, body)
		if rr.Code != http.StatusOK {
			t.Fatalf("PATCH %s: %d %s", itemID, rr.Code, rr.Body.String())
		}
		return rr
	}

	t.Run("delivering close warns", func(t *testing.T) {
		srv := testServer(t)
		ws := createWSWithCollections(t, srv)
		item := createItem(t, srv, ws, "tasks", map[string]interface{}{"title": "Deliver", "fields": `{"status":"open"}`})
		armViaAPI(t, srv, ws, item, futureInstant)

		rr := patch(t, srv, ws, item.ID, map[string]any{"fields_patch": map[string]any{"status": "done"}})
		w, ok := rawWarningsMap(t, rr)
		if !ok || w["reminder_paused"] != futureInstant {
			t.Fatalf("warnings = %v (present=%v), want reminder_paused=%s", w, ok, futureInstant)
		}
	})

	t.Run("abandoning close warns", func(t *testing.T) {
		srv := testServer(t)
		ws := createWSWithCollections(t, srv)
		item := createItem(t, srv, ws, "tasks", map[string]interface{}{"title": "Abandon", "fields": `{"status":"open"}`})
		armViaAPI(t, srv, ws, item, futureInstant)

		rr := patch(t, srv, ws, item.ID, map[string]any{"fields_patch": map[string]any{"status": "cancelled"}})
		w, ok := rawWarningsMap(t, rr)
		if !ok || w["reminder_paused"] != futureInstant {
			t.Fatalf("warnings = %v (present=%v), want reminder_paused=%s", w, ok, futureInstant)
		}
	})

	t.Run("forced close of recurring schedule warns", func(t *testing.T) {
		srv := testServer(t)
		ws := createWSWithCollections(t, srv)
		item := createItem(t, srv, ws, "tasks", map[string]interface{}{"title": "Recurring", "fields": `{"status":"open"}`})
		sc, err := srv.store.CreateSchedule(item.WorkspaceID, item.ID, models.ScheduleCreate{
			Kind:    "check",
			Dtstart: "2099-01-01T09:00",
			Tz:      "UTC",
			Rrule:   "FREQ=DAILY",
		})
		if err != nil {
			t.Fatal(err)
		}
		rr := patch(t, srv, ws, item.ID, map[string]any{"fields_patch": map[string]any{"status": "done"}, "force": true})
		w, ok := rawWarningsMap(t, rr)
		if !ok || w["reminder_paused"] != *sc.NextAt {
			t.Fatalf("warnings = %v (present=%v), want reminder_paused=%s", w, ok, *sc.NextAt)
		}
	})

	t.Run("merges with existing warnings", func(t *testing.T) {
		srv := testServer(t)
		ws := createWSWithCollections(t, srv)
		item := createItem(t, srv, ws, "tasks", map[string]interface{}{"title": "Merge", "fields": `{"status":"open"}`})
		armViaAPI(t, srv, ws, item, futureInstant)

		rr := patch(t, srv, ws, item.ID, map[string]any{"fields_patch": map[string]any{"status": "done", "extra_unknown": "x"}})
		w, ok := rawWarningsMap(t, rr)
		if !ok || w["reminder_paused"] != futureInstant {
			t.Fatalf("warnings = %v (present=%v), want reminder_paused=%s", w, ok, futureInstant)
		}
		if _, hasUndeclared := w["undeclared_fields"]; !hasUndeclared {
			t.Fatalf("warnings = %v, expected undeclared_fields to be preserved", w)
		}
	})

	t.Run("unchanged cases omit warnings completely", func(t *testing.T) {
		srv := testServer(t)
		ws := createWSWithCollections(t, srv)

		// 1. Update that does not close the item.
		openItem := createItem(t, srv, ws, "tasks", map[string]interface{}{"title": "Open", "fields": `{"status":"open"}`})
		armViaAPI(t, srv, ws, openItem, futureInstant)
		if w, ok := rawWarningsMap(t, patch(t, srv, ws, openItem.ID, map[string]any{"fields_patch": map[string]any{"status": "in-progress"}})); ok {
			t.Fatalf("non-closing update had warnings: %v", w)
		}

		// Close it once (warns), then verify already-closed updates and reopen do not warn.
		patch(t, srv, ws, openItem.ID, map[string]any{"fields_patch": map[string]any{"status": "done"}})

		// 2a. Update of an already closed item (title change).
		if w, ok := rawWarningsMap(t, patch(t, srv, ws, openItem.ID, map[string]any{"title": "Still closed"})); ok {
			t.Fatalf("already-closed title update had warnings: %v", w)
		}
		// 2b. Update of an already closed item (terminal to terminal).
		if w, ok := rawWarningsMap(t, patch(t, srv, ws, openItem.ID, map[string]any{"fields_patch": map[string]any{"status": "cancelled"}})); ok {
			t.Fatalf("already-closed terminal-to-terminal update had warnings: %v", w)
		}
		// 3. Reopen.
		if w, ok := rawWarningsMap(t, patch(t, srv, ws, openItem.ID, map[string]any{"fields_patch": map[string]any{"status": "open"}})); ok {
			t.Fatalf("reopen had warnings: %v", w)
		}

		// 4. Close with no reminder.
		noRem := createItem(t, srv, ws, "tasks", map[string]interface{}{"title": "No rem", "fields": `{"status":"open"}`})
		if w, ok := rawWarningsMap(t, patch(t, srv, ws, noRem.ID, map[string]any{"fields_patch": map[string]any{"status": "done"}})); ok {
			t.Fatalf("close without reminder had warnings: %v", w)
		}

		// 5. Close with an already fired reminder.
		firedItem := createItem(t, srv, ws, "tasks", map[string]interface{}{"title": "Fired", "fields": `{"status":"open"}`})
		armViaAPI(t, srv, ws, firedItem, pastInstant)
		srv.runReminderTick()
		if w, ok := rawWarningsMap(t, patch(t, srv, ws, firedItem.ID, map[string]any{"fields_patch": map[string]any{"status": "done"}})); ok {
			t.Fatalf("close with already fired reminder had warnings: %v", w)
		}
	})
}

func TestAckReminder_NotFiredMessages(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	ws := createWSWithCollections(t, srv)
	item := createItem(t, srv, ws, "tasks", map[string]interface{}{"title": "Ack msgs", "fields": `{"status":"open"}`})
	r := armViaAPI(t, srv, ws, item, futureInstant)
	base := "/api/v1/workspaces/" + ws

	expectNotFired := func(wantMsg string) {
		t.Helper()
		rr := doRequest(srv, http.MethodPost, base+"/reminders/"+r.ID+"/ack", nil)
		if rr.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409; body = %s", rr.Code, rr.Body.String())
		}
		var env struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		parseJSON(t, rr, &env)
		if env.Error.Code != "reminder_not_fired" {
			t.Fatalf("code = %q, want reminder_not_fired", env.Error.Code)
		}
		if env.Error.Message != wantMsg {
			t.Fatalf("message = %q, want %q", env.Error.Message, wantMsg)
		}
	}

	// Open item: byte-identical existing message.
	expectNotFired("This reminder has not fired yet, so there is nothing to acknowledge.")

	// Closed item: paused explanation message, same status and code.
	rr := doRequest(srv, http.MethodPatch, base+"/items/"+item.ID, map[string]any{"fields_patch": map[string]any{"status": "done"}})
	if rr.Code != http.StatusOK {
		t.Fatalf("close item: %d %s", rr.Code, rr.Body.String())
	}
	expectNotFired("This reminder is paused because its item is closed. Reopen the item and it fires once its time has passed.")

	// GET reminders also reports paused:true while closed.
	listRR := doRequest(srv, http.MethodGet, base+"/items/"+item.ID+"/reminders", nil)
	if listRR.Code != http.StatusOK {
		t.Fatalf("list reminders: %d %s", listRR.Code, listRR.Body.String())
	}
	var listed struct {
		Reminders []models.Reminder `json:"reminders"`
	}
	parseJSON(t, listRR, &listed)
	if len(listed.Reminders) != 1 || !listed.Reminders[0].Paused {
		t.Fatalf("listed reminders = %+v, want Paused=true", listed.Reminders)
	}
}
