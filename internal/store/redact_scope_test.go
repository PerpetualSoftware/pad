package store

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestRedactOwnedJSONNestedIdentity(t *testing.T) {
	m, err := CompileRedactMatcher(`scope-[a-z]+`, true, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	raw := `{"item":{"id":"scope-subject","ref":"scope-ref","collection_id":"scope-collection","parent_title":"scope-parent","title":"scope-title","details":[{"status":"scope-status","created_at":"scope-time","note":"scope-note"}]}}`
	out, n, err := m.rewriteOwnedJSON(raw, "scope-subject", true)
	if err != nil {
		t.Fatal(err)
	}
	var got, want map[string]any
	if json.Unmarshal([]byte(out), &got) != nil || json.Unmarshal([]byte(raw), &want) != nil {
		t.Fatal("invalid JSON")
	}
	item := want["item"].(map[string]any)
	item["title"] = m.Marker()
	item["details"].([]any)[0].(map[string]any)["note"] = m.Marker()
	if n != 2 || !reflect.DeepEqual(got, want) {
		t.Fatalf("nested identity or text changed incorrectly; count=%d", n)
	}
}

func TestRedactOwnedJSONOtherItem(t *testing.T) {
	m, err := CompileRedactMatcher("scope-token", false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`{"item":{"id":"subject","related":{"id":"other","title":"scope-token"}}}`,
		`{"item":{"id":"subject","related":[{"item_id":"other","title":"scope-token"}]}}`,
	} {
		out, n, err := m.rewriteOwnedJSON(raw, "subject", true)
		if err != nil || n != 0 || out != raw {
			t.Fatalf("another item's snapshot changed or counted; count=%d err=%v", n, err)
		}
	}
}

func TestRedactOwnedJSONSerializedScope(t *testing.T) {
	m, err := CompileRedactMatcher("scope-token", false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	fields := map[string]any{
		"implementation_notes": []any{map[string]any{"id": "scope-token-note", "created_by": "scope-token-user", "summary": "scope-token"}},
		"decision_log":         []any{map[string]any{"id": "scope-token-decision", "decision": "scope-token"}},
		"related":              map[string]any{"id": "other", "title": "scope-token"},
		// Field keys are user-chosen: a text field named like a structural key is text.
		"ref": "scope-token-ref",
	}
	encoded, err := redactJSONEncode(fields)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := redactJSONEncode(map[string]any{"item_id": "subject", "fields": encoded})
	if err != nil {
		t.Fatal(err)
	}
	out, n, err := m.rewriteOwnedJSON(raw, "subject", true)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if json.Unmarshal([]byte(out), &got) != nil {
		t.Fatal("invalid envelope")
	}
	var decoded map[string]any
	if json.Unmarshal([]byte(got["fields"]), &decoded) != nil {
		t.Fatal("invalid serialized fields")
	}
	fields["implementation_notes"].([]any)[0].(map[string]any)["summary"] = m.Marker()
	fields["decision_log"].([]any)[0].(map[string]any)["decision"] = m.Marker()
	fields["ref"] = m.Marker() + "-ref"
	if n != 3 || !reflect.DeepEqual(decoded, fields) {
		t.Fatalf("serialized ownership or local entry text incorrect; count=%d", n)
	}
	// A serialized structural-only match is outside the population, not a scalar refusal.
	out, n, err = m.rewriteOwnedJSON(`{"schedule":"{\"rrule\":\"scope-token\"}"}`, "subject", true)
	if err != nil || n != 0 || out == "" {
		t.Fatalf("serialized structure counted or refused; count=%d err=%v", n, err)
	}
}

func TestRedactActivityOwnership(t *testing.T) {
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Scope")
	col := createTestCollection(t, s, ws.ID, "Tasks")
	item := createTestItem(t, s, ws.ID, col.ID, "Ordinary subject", "ordinary")
	raw := `{"changes":"scope-token","related":{"id":"other","title":"scope-token"},"ref":"scope-token-ref"}`
	id, err := s.CreateActivity(models.Activity{WorkspaceID: ws.ID, DocumentID: item.ID, Action: "updated", Actor: "user", Source: "cli", Metadata: raw})
	if err != nil {
		t.Fatal(err)
	}
	m, err := CompileRedactMatcher("scope-token", false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	r, _, err := s.RedactItem(context.Background(), RedactParams{WorkspaceID: ws.ID, ItemID: item.ID, Matcher: m})
	if err != nil {
		t.Fatal(err)
	}
	var out string
	if err = s.db.QueryRow(s.q(`SELECT metadata FROM activities WHERE id=?`), id).Scan(&out); err != nil {
		t.Fatal(err)
	}
	var got, want map[string]any
	if json.Unmarshal([]byte(out), &got) != nil || json.Unmarshal([]byte(raw), &want) != nil {
		t.Fatal("invalid activity metadata")
	}
	want["changes"] = m.Marker()
	if r.Counts["activities"] != 1 || !reflect.DeepEqual(got, want) {
		t.Fatalf("activity scope incorrect; count=%d", r.Counts["activities"])
	}
}

func TestRedactCheckpointStructure(t *testing.T) {
	m, err := CompileRedactMatcher(`scope-token|2026-10-30T|9007199254740993`, true, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	schedule := `{"dtstart":"2026-10-30T09:00:00","roles":{"outcome":"scope-token","target_secs":9007199254740993}}`
	image := reopenImage{
		Schedule: schedule, UpdatedAt: "2026-10-30T09:00:00", Recipient: "scope-token",
		Rows:    map[string][]reopenRow{"schedule_occurrences": {{"id": ptr("scope-token"), "state": ptr("scope-token"), "roles_target_secs": ptr("9007199254740993")}}},
		Context: map[string][]reopenRow{"forecast": {{"item_id": ptr("subject"), "value": ptr("2026-10-30T09:00:00")}}},
	}
	raw, err := redactJSONEncode(image)
	if err != nil {
		t.Fatal(err)
	}
	out, n, err := m.rewriteOwnedJSON(raw, "subject", true)
	if err != nil {
		t.Fatal(err)
	}
	var got reopenImage
	if err = json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	var gotSchedule, wantSchedule map[string]any
	decode := func(raw string, dst *map[string]any) {
		t.Helper()
		d := json.NewDecoder(strings.NewReader(raw))
		d.UseNumber()
		if err := d.Decode(dst); err != nil {
			t.Fatal(err)
		}
	}
	decode(got.Schedule, &gotSchedule)
	decode(schedule, &wantSchedule)
	wantSchedule["roles"].(map[string]any)["outcome"] = m.Marker()
	got.Schedule = image.Schedule
	if n != 1 || !reflect.DeepEqual(got, image) || !reflect.DeepEqual(gotSchedule, wantSchedule) {
		t.Fatalf("checkpoint structure or text changed incorrectly; count=%d", n)
	}
}

func TestRedactOwnedJSONSerializedStringText(t *testing.T) {
	m, err := CompileRedactMatcher(`\d{5}`, true, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`{"tags":["12345"]}`, `{"tags":"[\"12345\"]"}`, `{"answer":"\"12345\""}`} {
		out, n, err := m.rewriteOwnedJSON(raw, "subject", true)
		if err != nil || n != 1 || strings.Contains(out, "12345") {
			t.Fatalf("string text was treated as a serialized number; count=%d err=%v", n, err)
		}
	}
}

func TestRedactSnapshotExactTitle(t *testing.T) {
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Scope")
	col := createTestCollection(t, s, ws.ID, "Tasks")
	item := createTestItem(t, s, ws.ID, col.ID, "scope-token subject", "ordinary")
	entries := []models.PlanSnapshot{{Title: item.Title, Status: "open", Total: 2}, {Title: "scope-token other", Status: "open", Total: 3}}
	raw, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.CreateSnapshot(models.ProgressSnapshot{WorkspaceID: ws.ID, PlanData: string(raw)}); err != nil {
		t.Fatal(err)
	}
	m, err := CompileRedactMatcher("scope-token", false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	r, _, err := s.RedactItem(context.Background(), RedactParams{WorkspaceID: ws.ID, ItemID: item.ID, Matcher: m})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := s.LatestSnapshot(ws.ID)
	if err != nil || snap == nil {
		t.Fatalf("snapshot read failed: %v", err)
	}
	var got []models.PlanSnapshot
	if err = json.Unmarshal([]byte(snap.PlanData), &got); err != nil {
		t.Fatal(err)
	}
	entries[0].Title = m.Replace(item.Title)
	if r.Counts["progress_snapshots"] != 1 || !reflect.DeepEqual(got, entries) {
		t.Fatalf("snapshot scope incorrect; count=%d", r.Counts["progress_snapshots"])
	}
}

func TestRedactIdempotencyListOwnership(t *testing.T) {
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Scope")
	col := createTestCollection(t, s, ws.ID, "Tasks")
	item := createTestItem(t, s, ws.ID, col.ID, "Ordinary subject", "ordinary")
	other := createTestItem(t, s, ws.ID, col.ID, "Ordinary other", "ordinary")
	entries := []map[string]string{{"id": item.ID, "title": "scope-token subject"}, {"id": other.ID, "title": "scope-token other"}}
	raw, err := json.Marshal(map[string]any{"items": entries})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := s.ClaimIdempotencyKey(ws.ID, "", "scope-list", "items.list", "synthetic", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.CompleteIdempotencyKey(ws.ID, "", "scope-list", claim.Token, "", 200, string(raw)); err != nil {
		t.Fatal(err)
	}
	m, err := CompileRedactMatcher("scope-token", false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	r, _, err := s.RedactItem(context.Background(), RedactParams{WorkspaceID: ws.ID, ItemID: item.ID, Matcher: m})
	if err != nil {
		t.Fatal(err)
	}
	replay, err := s.ClaimIdempotencyKey(ws.ID, "", "scope-list", "items.list", "synthetic", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string][]map[string]string
	if err = json.Unmarshal([]byte(replay.Response), &got); err != nil {
		t.Fatal(err)
	}
	entries[0]["title"] = m.Replace(entries[0]["title"])
	if replay.Outcome != IdemReplay || r.Counts["idempotency_keys"] != 1 || !reflect.DeepEqual(got["items"], entries) {
		t.Fatalf("cached response scope incorrect; count=%d", r.Counts["idempotency_keys"])
	}
}

// Field keys are chosen by users, so a text field may share a name with a
// structural key. Its value is the item's text at every layer that copies it.
func TestRedactTextFieldNamedLikeStructuralKey(t *testing.T) {
	const token = "zqxfield9w2"
	for _, key := range []string{"author", "role", "target", "key", "review_status"} {
		t.Run(key, func(t *testing.T) {
			s := testStore(t)
			ws := createTestWorkspace(t, s, "Field keys")
			col, err := s.CreateCollection(ws.ID, models.CollectionCreate{Name: "Field keys", Schema: `{"fields":[{"key":"` + key + `","type":"text","label":"Text"}]}`})
			if err != nil {
				t.Fatal(err)
			}
			fields, _ := json.Marshal(map[string]any{key: token})
			item, err := s.CreateItem(ws.ID, col.ID, models.ItemCreate{Title: "plain", Fields: string(fields)})
			if err != nil {
				t.Fatal(err)
			}
			m, err := CompileRedactMatcher(token, false, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			r, _, err := s.RedactItem(context.Background(), RedactParams{WorkspaceID: ws.ID, ItemID: item.ID, Matcher: m, OverwritePending: true, Actor: models.Activity{Actor: "user", Source: "cli"}})
			if err != nil {
				t.Fatal(err)
			}
			var raw string
			if err = s.db.QueryRow(s.q(`SELECT fields FROM items WHERE id=?`), item.ID).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(raw, token) || r.Counts["fields"] != 1 {
				t.Fatalf("text field %q left in place or miscounted: fields=%d", key, r.Counts["fields"])
			}
			if res, _, _ := redactCensus(t, s, token); len(res) != 0 {
				t.Fatalf("token remains in %v", res)
			}
		})
	}
	t.Run("snapshot", func(t *testing.T) {
		m, err := CompileRedactMatcher(token, false, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		raw := `{"item":{"id":"subject","ref":"TASK-1","created_by":"user","fields":"{\"author\":\"` + token + `\",\"implementation_notes\":[{\"id\":\"n1\",\"created_at\":\"t\",\"summary\":\"` + token + `\"}]}"}}`
		out, n, err := m.rewriteOwnedJSON(raw, "subject", false)
		if err != nil {
			t.Fatal(err)
		}
		if n != 2 || strings.Contains(out, token) || !strings.Contains(out, `"ref":"TASK-1"`) {
			t.Fatalf("snapshot field map rewritten incorrectly: count=%d", n)
		}
	})
}
