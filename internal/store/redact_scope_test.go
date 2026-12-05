package store

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestRedactOwnedJSONNestedIdentity(t *testing.T) {
	m, err := CompileRedactMatcher(`scope-[a-z]+`, true, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	raw := `{"item":{"id":"scope-subject","ref":"scope-ref","collection_id":"scope-collection","title":"scope-title","details":[{"status":"scope-status","created_at":"scope-time","note":"scope-note"}]}}`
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
		"implementation_notes": []any{map[string]any{"id": "scope-token-note", "summary": "scope-token"}},
		"decision_log":         []any{map[string]any{"id": "scope-token-decision", "decision": "scope-token"}},
		"related":              map[string]any{"id": "other", "title": "scope-token"},
		"ref":                  "scope-token-ref",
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
	if n != 2 || !reflect.DeepEqual(decoded, fields) {
		t.Fatalf("serialized ownership or local entry text incorrect; count=%d", n)
	}
	// A serialized structural-only match is outside the population, not a scalar refusal.
	out, n, err = m.rewriteOwnedJSON(`{"fields":"{\"ref\":\"scope-token\"}"}`, "subject", true)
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
	if err = s.CompleteIdempotencyKey(ws.ID, "", "scope-list", claim.Token, 200, string(raw)); err != nil {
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
