package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/diff"
	"github.com/PerpetualSoftware/pad/internal/models"
)

// TestRedactItem_NoColumnHoldsToken enumerates the live schema, independently
// of the production population. A new text destination must not evade it.
func TestRedactItem_NoColumnHoldsToken(t *testing.T) {
	s, ws, item := redactFixture(t, "zqx7k9w2")
	before, columns, tables := redactCensus(t, s, "zqx7k9w2")
	if len(before) == 0 || tables <= 100 {
		t.Fatalf("vacuous census: hits=%d tables=%d", len(before), tables)
	}
	for _, column := range columns {
		t.Log("census", column)
	}
	t.Logf("census tables=%d columns=%d hits=%v", tables, len(columns), before)
	m, err := CompileRedactMatcher("zqx7k9w2", false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	result, _, err := s.RedactItem(context.Background(), RedactParams{WorkspaceID: ws.ID, ItemID: item.ID, Matcher: m, OverwritePending: true, Actor: models.Activity{Actor: "user", Source: "cli"}})
	if err != nil {
		t.Fatal(err)
	}
	after, _, _ := redactCensus(t, s, "zqx7k9w2")
	if len(after) != 0 {
		t.Fatalf("token survives in columns: %v", after)
	}
	if result.Total == 0 || result.ActivityID == "" {
		t.Fatal("missing counts or audit")
	}
	if s.dialect.Driver() == DriverPostgres && result.ResiduePurged {
		t.Fatal("PostgreSQL reports physical purge")
	}
	if s.dialect.Driver() == DriverSQLite && !result.ResiduePurged {
		t.Fatal("SQLite residue cleanup failed")
	}
	for _, key := range []string{"title", "content", "fields", "tags", "versions", "comments", "activities", "outbox_events", "item_patches", "idempotency_keys", "verifications", "decisions", "attachment_filenames", "schedule_changes", "builtin_seed", "progress_snapshots", "milestone_children", "decision_jobs"} {
		if result.Counts[key] == 0 {
			t.Errorf("unseeded store %s", key)
		}
	}
	t.Run("copied_item", redactCopyCensus)
}

func redactCensus(t *testing.T, s *Store, token string) ([]string, []string, int) {
	t.Helper()
	query := `SELECT m.name, p.name, p.type FROM sqlite_master m JOIN pragma_table_info(m.name) p WHERE m.type='table' ORDER BY m.name,p.cid`
	if s.dialect.Driver() == DriverPostgres {
		query = `SELECT table_name,column_name,CASE WHEN data_type='USER-DEFINED' THEN udt_name ELSE data_type END FROM information_schema.columns WHERE table_schema='public' ORDER BY table_name,ordinal_position`
	}
	rows, err := s.db.Query(query)
	if err != nil {
		t.Fatal(err)
	}
	type col struct{ table, name, kind string }
	var cols []col
	tables := map[string]bool{}
	for rows.Next() {
		var c col
		if err := rows.Scan(&c.table, &c.name, &c.kind); err != nil {
			t.Fatal(err)
		}
		cols = append(cols, c)
		tables[c.table] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	var hits, census []string
	quote := func(v string) string { return `"` + strings.ReplaceAll(v, `"`, `""`) + `"` }
	for _, c := range cols {
		kind := strings.ToLower(c.kind)
		if !(strings.Contains(kind, "text") || strings.Contains(kind, "char") || strings.Contains(kind, "json") || strings.Contains(kind, "blob") || strings.Contains(kind, "bytea") || strings.Contains(kind, "vector") || kind == "") {
			continue
		}
		label := c.table + "." + c.name
		census = append(census, label)
		expr := quote(c.name)
		if s.dialect.Driver() == DriverPostgres && kind != "bytea" {
			expr = "CAST(" + expr + " AS TEXT)"
		}
		rr, err := s.db.Query("SELECT " + expr + " FROM " + quote(c.table))
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		found := false
		for rr.Next() {
			var v sql.NullString
			if err := rr.Scan(&v); err != nil {
				t.Fatal(err)
			}
			if redactCensusContains(v.String, token) {
				found = true
			}
		}
		if err := rr.Err(); err != nil {
			t.Fatal(err)
		}
		rr.Close()
		if found {
			hits = append(hits, label)
		}
	}
	return hits, census, len(tables)
}

func redactFixture(t *testing.T, token string) (*Store, *models.Workspace, *models.Item) {
	t.Helper()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Census")
	s.SetDecisionSetResolver(func(string) []string { return []string{"synthetic"} })
	col, err := s.CreateCollection(ws.ID, models.CollectionCreate{Name: "Census", Schema: `{"fields":[{"key":"text","type":"text","label":"Text"}]}`})
	if err != nil {
		t.Fatal(err)
	}
	fields, _ := json.Marshal(map[string]any{"text": token, "implementation_notes": []any{map[string]any{"id": "note-1", "summary": token, "details": token}}, "decision_log": []any{map[string]any{"id": "decision-1", "decision": token, "rationale": token}}})
	tags, _ := json.Marshal([]string{token})
	item, err := s.CreateItem(ws.ID, col.ID, models.ItemCreate{Title: token, Content: token + "\n" + strings.Repeat("ordinary line\n", 100), Fields: string(fields), Tags: string(tags), BuiltinOrigin: &models.BuiltinOrigin{Key: "playbook/synthetic", SeedHash: strings.Repeat("a", 64), SeedContent: token, SeedFields: string(fields)}})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		body := item.Content + fmt.Sprintf("line %d\n", i)
		edits, _ := json.Marshal([]map[string]string{{"old": token, "new": token}})
		item, err = s.UpdateItem(item.ID, models.ItemUpdate{Content: &body, ForceVersion: true, ChangeSummary: token, PatchRecord: &models.ItemPatchRecord{ID: newID(), Edits: string(edits)}})
		if err != nil {
			t.Fatal(err)
		}
	}
	comment, err := s.CreateComment(ws.ID, item.ID, "", models.CommentCreate{Body: token})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.UpdateCommentAs(comment.ID, token+" revised", CommentEditor{}); err != nil {
		t.Fatal(err)
	}
	metadata, _ := json.Marshal(map[string]string{"changes": token})
	if _, err = s.CreateActivity(models.Activity{WorkspaceID: ws.ID, DocumentID: item.ID, Action: "updated", Actor: "user", Source: "cli", Metadata: string(metadata)}); err != nil {
		t.Fatal(err)
	}
	claim, err := s.ClaimIdempotencyKey(ws.ID, "", "census", "item.patch", "synthetic", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	response, _ := json.Marshal(map[string]string{"id": item.ID, "content": token})
	if err = s.CompleteIdempotencyKey(ws.ID, "", "census", claim.Token, 200, string(response)); err != nil {
		t.Fatal(err)
	}
	if _, err = s.InsertItemVerifications(ws.ID, item.ID, item.Seq, []models.ItemVerification{{CriterionID: "AC-1", CriterionHash: strings.Repeat("a", 64), Verdict: "pass", Evidence: token, EvidenceURL: "https://example.test/" + token, RunID: newID()}}); err != nil {
		t.Fatal(err)
	}
	answer, _ := json.Marshal(map[string]string{"answer": token})
	if err = s.InsertItemDecisions(ws.ID, []models.ItemDecision{{ItemID: item.ID, QuestionSet: "synthetic", QuestionKey: "synthetic", Kind: "choice", Answer: answer, StateHash: "synthetic", QuestionHash: "synthetic"}}); err != nil {
		t.Fatal(err)
	}
	if err = s.CreateAttachment(&models.Attachment{ID: newID(), WorkspaceID: ws.ID, ItemID: &item.ID, Filename: token + ".txt", StorageKey: "synthetic", ContentHash: "synthetic", MimeType: "text/plain", SizeBytes: 1}); err != nil {
		t.Fatal(err)
	}
	var parentID string
	if err = s.db.QueryRow(s.q(`SELECT id FROM attachments WHERE item_id=? ORDER BY id LIMIT 1`), item.ID).Scan(&parentID); err != nil {
		t.Fatal(err)
	}
	variant := "thumbnail"
	if err = s.CreateAttachment(&models.Attachment{ID: newID(), WorkspaceID: ws.ID, ParentID: &parentID, Variant: &variant, Filename: token + ".png", StorageKey: "synthetic-variant", ContentHash: "synthetic-variant", MimeType: "image/png", SizeBytes: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.AppendYjsUpdate(item.ID, []byte(token), "1"); err != nil {
		t.Fatal(err)
	}
	user := createTestUser(t, s, "synthetic@example.test", "Synthetic", "zqxSynthetic7k9w2!")
	if _, err = s.OpenWorkspaceTab(user.ID, ws.ID, false); err != nil {
		t.Fatal(err)
	}
	route := "/w/" + ws.Slug + "/items/" + item.Slug
	if _, err = s.UpdateWorkspaceTab(user.ID, ws.ID, WorkspaceTabUpdate{LastRoute: &route}); err != nil {
		t.Fatal(err)
	}
	f := &schedFixture{s: s, ws: ws, item: item}
	sc := f.create(t, dailyUTC)
	if _, err = s.FireDueReminders(rt(*sc.NextAt).Add(time.Minute).Format(time.RFC3339), 100); err != nil {
		t.Fatal(err)
	}
	until := rt(*sc.NextAt).Add(time.Hour)
	f.mustResolve(t, item, ResolveInput{OccurrenceAt: rt(*sc.NextAt), State: "move", Until: &until, Actor: "user", Comment: f.comment(item, "", token)}, "2026-10-30T09:05:00Z")
	control := createTestItem(t, s, ws.ID, col.ID, "Control", "ordinary control")
	if err = s.SetMilestoneChild(ws.ID, item.ID, control.ID, "waiver", token, "user"); err != nil {
		t.Fatal(err)
	}
	jobs, err := s.ClaimDecisionJobs("synthetic", 10, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range jobs {
		if j.ItemID == item.ID {
			if err = s.FailDecisionJob(j, fmt.Errorf("%s", token), time.Minute); err != nil {
				t.Fatal(err)
			}
		}
	}
	snap, _ := json.Marshal([]models.PlanSnapshot{{Title: token}})
	if err = s.CreateSnapshot(models.ProgressSnapshot{WorkspaceID: ws.ID, PlanData: string(snap)}); err != nil {
		t.Fatal(err)
	}
	var patchID string
	if err = s.db.QueryRow(s.q(`SELECT id FROM item_patches WHERE item_id=? ORDER BY id LIMIT 1`), item.ID).Scan(&patchID); err != nil {
		t.Fatal(err)
	}
	unknown, err := s.ClaimIdempotencyKey(ws.ID, "", "unknown", "item.patch", "synthetic", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.MarkIdempotencyKeyUnknown(ws.ID, "", "unknown", unknown.Token, patchID, "synthetic", item.Seq, token); err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err = s.emitReminderEventTx(tx, &models.Reminder{ID: newID(), WorkspaceID: ws.ID, ItemID: item.ID}, item); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err = s.emitBulkItemEventTx(tx, ws.ID, []*models.Item{item, control}, map[string]any{"kind": "synthetic"}); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return s, ws, item
}

func TestRedactDryRunApplyParity(t *testing.T) {
	s, ws, item := redactFixture(t, "zqx7k9w2")
	m, _ := CompileRedactMatcher("zqx7k9w2", false, time.Now())
	p := RedactParams{WorkspaceID: ws.ID, ItemID: item.ID, Matcher: m, OverwritePending: true, DryRun: true, Actor: models.Activity{Actor: "user", Source: "cli"}}
	before := redactSnapshot(t, s, item.ID)
	dry, _, err := s.RedactItem(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, redactSnapshot(t, s, item.ID)) {
		t.Fatal("dry run mutated stored rows")
	}
	p.DryRun = false
	p.ExpectedTotal = &dry.Total
	applied, _, err := s.RedactItem(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if dry.Total != applied.Total || !reflect.DeepEqual(dry.Counts, applied.Counts) {
		t.Fatal("counts diverged")
	}
}

func redactSnapshot(t *testing.T, s *Store, id string) []string {
	t.Helper()
	var out []string
	for _, q := range []string{`SELECT CAST(seq AS TEXT) FROM items WHERE id=?`, `SELECT body_sha256 FROM item_versions WHERE item_id=? ORDER BY id`, `SELECT metadata FROM activities WHERE document_id=? ORDER BY id`} {
		rows, err := s.db.Query(s.q(q), id)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var v sql.NullString
			if err := rows.Scan(&v); err != nil {
				t.Fatal(err)
			}
			out = append(out, v.String)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
	}
	return out
}

func TestRedactJSONLeaves(t *testing.T) {
	for _, token := range []string{"zqx<7&k9w2", `zqx"7k9w2`} {
		t.Run(token, func(t *testing.T) {
			s, ws, item := redactFixture(t, token)
			m, _ := CompileRedactMatcher(token, false, time.Now())
			r, _, err := s.RedactItem(context.Background(), RedactParams{WorkspaceID: ws.ID, ItemID: item.ID, Matcher: m, OverwritePending: true, Actor: models.Activity{Actor: "user", Source: "cli"}})
			if err != nil {
				t.Fatal(err)
			}
			var raw string
			if err = s.db.QueryRow(s.q(`SELECT answer FROM item_decisions WHERE item_id=?`), item.ID).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var answer map[string]string
			if err = json.Unmarshal([]byte(raw), &answer); err != nil {
				t.Fatal("invalid JSON")
			}
			if answer["answer"] != r.Marker || r.Counts["decisions"] != 1 {
				t.Fatal("decoded leaf was not replaced exactly once")
			}
		})
	}
}

func TestRedactAuditRow(t *testing.T) {
	s, ws, item := redactFixture(t, "zqx7k9w2")
	m, _ := CompileRedactMatcher("zqx7k9w2", false, time.Now())
	p := RedactParams{WorkspaceID: ws.ID, ItemID: item.ID, Matcher: m, OverwritePending: true, Actor: models.Activity{Actor: "user", Source: "cli"}}
	r, _, err := s.RedactItem(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	var raw string
	if err = s.db.QueryRow(s.q(`SELECT metadata FROM activities WHERE id=? AND action='redacted'`), r.ActivityID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var a struct {
		Occurrences int            `json:"occurrences"`
		Stores      map[string]int `json:"stores"`
	}
	if err = json.Unmarshal([]byte(raw), &a); err != nil {
		t.Fatal(err)
	}
	if a.Occurrences != r.Total || strings.Contains(raw, "zqx7k9w2") {
		t.Fatal("invalid audit")
	}
	r, _, err = s.RedactItem(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if r.Total != 0 || r.ActivityID != "" {
		t.Fatal("zero match wrote an audit")
	}
	var n int
	if err = s.db.QueryRow(s.q(`SELECT COUNT(*) FROM activities WHERE document_id=? AND action='redacted'`), item.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audits=%d error=%v", n, err)
	}
}

func TestRedactMatchBounds(t *testing.T) {
	for _, tc := range []struct {
		pattern string
		regex   bool
		reason  string
	}{{"", false, "match_length"}, {"ab", false, "match_length"}, {strings.Repeat("z", 1025), false, "match_length"}, {strings.Repeat("z", 513), true, "regex_length"}, {"(", true, "missing closing )"}, {"a*", true, "matches_empty"}, {`\d{4}`, true, "matches_marker"}} {
		_, err := CompileRedactMatcher(tc.pattern, tc.regex, time.Now())
		if err == nil {
			t.Errorf("accepted invalid matcher: %s", tc.reason)
		}
	}
	m, err := CompileRedactMatcher("zqx\nzqx", false, time.Now())
	if err == nil {
		_, err = m.Count("zqx\nzqx")
	}
	if err == nil {
		t.Fatal("accepted multiline match")
	}
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Bounds")
	col := createTestCollection(t, s, ws.ID, "Tasks")
	item := createTestItem(t, s, ws.ID, col.ID, "Bounds", strings.Repeat("zqx7k9w2 ", 10001))
	m, _ = CompileRedactMatcher("zqx7k9w2", false, time.Now())
	before := redactSnapshot(t, s, item.ID)
	_, _, err = s.RedactItem(context.Background(), RedactParams{WorkspaceID: ws.ID, ItemID: item.ID, Matcher: m})
	if err == nil {
		t.Fatal("accepted too many matches")
	}
	if !reflect.DeepEqual(before, redactSnapshot(t, s, item.ID)) {
		t.Fatal("refusal wrote data")
	}
}

func TestRedactStructuredFieldRefused(t *testing.T) {
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Structured")
	col, err := s.CreateCollection(ws.ID, models.CollectionCreate{Name: "Tasks", Schema: `{"fields":[{"key":"status","type":"select","label":"Status","options":["zqx7k9w2"]}]}`})
	if err != nil {
		t.Fatal(err)
	}
	item, err := s.CreateItem(ws.ID, col.ID, models.ItemCreate{Title: "Structured", Fields: `{"status":"zqx7k9w2"}`})
	if err != nil {
		t.Fatal(err)
	}
	m, _ := CompileRedactMatcher("zqx7k9w2", false, time.Now())
	_, _, err = s.RedactItem(context.Background(), RedactParams{WorkspaceID: ws.ID, ItemID: item.ID, Matcher: m})
	if err == nil {
		t.Fatal("select was rewritten")
	}
	if strings.Contains(err.Error(), "zqx7k9w2") {
		t.Fatal("refusal echoes match")
	}
}

func TestRedactTitleSlugCascade(t *testing.T) {
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Cascade")
	col := createTestCollection(t, s, ws.ID, "Tasks")
	item := createTestItem(t, s, ws.ID, col.ID, "zqx7k9w2", "body")
	back := createTestItem(t, s, ws.ID, col.ID, "Backlink", "[[zqx7k9w2]]")
	m, _ := CompileRedactMatcher("zqx7k9w2", false, time.Now())
	r, _, err := s.RedactItem(context.Background(), RedactParams{WorkspaceID: ws.ID, ItemID: item.ID, Matcher: m, Actor: models.Activity{Actor: "user", Source: "cli"}})
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := s.GetItem(item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Slug == item.Slug || !r.SlugChanged {
		t.Fatal("slug unchanged")
	}
	other, err := s.GetItem(back.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(other.Content, "zqx7k9w2") || len(r.CascadedRefs) != 1 || r.CascadedRefs[0] != back.Ref {
		t.Fatal("cascade result missing")
	}
}

func TestRedactPendingEditsRefused(t *testing.T) {
	s, ws, item := redactFixture(t, "zqx7k9w2")
	m, _ := CompileRedactMatcher("zqx7k9w2", false, time.Now())
	p := RedactParams{WorkspaceID: ws.ID, ItemID: item.ID, Matcher: m, Actor: models.Activity{Actor: "user", Source: "cli"}}
	before := redactSnapshot(t, s, item.ID)
	_, _, err := s.RedactItem(context.Background(), p)
	if err == nil {
		t.Fatal("pending edits discarded")
	}
	if !reflect.DeepEqual(before, redactSnapshot(t, s, item.ID)) {
		t.Fatal("refusal wrote data")
	}
	p.OverwritePending = true
	if _, _, err = s.RedactItem(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = s.db.QueryRow(s.q(`SELECT COUNT(*) FROM item_yjs_updates WHERE item_id=?`), item.ID).Scan(&n); err != nil || n != 0 {
		t.Fatal("op-log remains")
	}
}

func TestRedactOtherItemsOutsideTransaction(t *testing.T) {
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Locks")
	col := createTestCollection(t, s, ws.ID, "Tasks")
	item := createTestItem(t, s, ws.ID, col.ID, "zqx7k9w2", "zqx7k9w2")
	other := createTestItem(t, s, ws.ID, col.ID, "Other", "zqx7k9w2")
	m, _ := CompileRedactMatcher("zqx7k9w2", false, time.Now())
	reached, release := make(chan struct{}), make(chan struct{})
	s.redactOtherItemsHook = func() { close(reached); <-release }
	done := make(chan error, 1)
	go func() {
		_, _, err := s.RedactItem(context.Background(), RedactParams{WorkspaceID: ws.ID, ItemID: item.ID, Matcher: m, DryRun: true, Actor: models.Activity{Actor: "user", Source: "cli"}})
		done <- err
	}()
	select {
	case <-reached:
	case <-time.After(10 * time.Second):
		t.Fatal("scan never reached")
	}
	writes := make(chan error, 1)
	go func() {
		body := "new body"
		_, err := s.UpdateItem(other.ID, models.ItemUpdate{Content: &body})
		writes <- err
	}()
	select {
	case err := <-writes:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("scan holds write lock")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestRedactItem_VersionChainStillResolves(t *testing.T) {
	s, ws, item := redactFixture(t, "zqx7k9w2")
	_, err := s.db.Exec(s.q(`INSERT INTO item_versions(id,item_id,content,is_diff,created_at,version_seq) VALUES (?,?,?,?,?,?)`), newID(), item.ID, "broken zqx7k9w2", s.dialect.BoolToInt(true), now(), 100)
	if err != nil {
		t.Fatal(err)
	}
	before, err := s.ListItemVersionsResolved(item.ID, item.Content)
	if err != nil {
		t.Fatal(err)
	}
	m, _ := CompileRedactMatcher("zqx7k9w2", false, time.Now())
	r, _, err := s.RedactItem(context.Background(), RedactParams{WorkspaceID: ws.ID, ItemID: item.ID, Matcher: m, OverwritePending: true, Actor: models.Activity{Actor: "user", Source: "cli"}})
	if err != nil {
		t.Fatal(err)
	}
	fresh, e := s.GetItem(item.ID)
	if e != nil {
		t.Fatal(e)
	}
	after, err := s.ListItemVersionsResolved(item.ID, fresh.Content)
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != len(after) {
		t.Fatal("versions lost")
	}
	successor := fresh.Content
	sawCreate := false
	for i, v := range after {
		if v.Unreconstructable != before[i].Unreconstructable {
			t.Fatal("chain broken")
		}
		if !v.Unreconstructable {
			added, removed := diff.LineCounts(v.Content, successor)
			if v.IsCreate {
				// The create row counts the body against nothing.
				sawCreate = true
				added, removed = diff.LineCounts("", v.Content)
			}
			if v.LinesAdded == nil || v.LinesRemoved == nil || *v.LinesAdded != added || *v.LinesRemoved != removed {
				t.Fatal("line counts were not recomputed")
			}
			successor = v.Content
		}
		if !v.Unreconstructable && (!strings.Contains(v.Content, r.Marker) || strings.Contains(v.Content, "zqx7k9w2")) {
			t.Fatal("version not redacted")
		}
	}
	if !sawCreate {
		t.Fatal("fixture has no create version")
	}
}

func redactCensusContains(raw, token string) bool {
	if strings.Contains(raw, token) {
		return true
	}
	var value any
	if json.Unmarshal([]byte(raw), &value) != nil {
		return false
	}
	var visit func(any) bool
	visit = func(v any) bool {
		switch x := v.(type) {
		case string:
			return x != raw && redactCensusContains(x, token)
		case []any:
			for _, v := range x {
				if visit(v) {
					return true
				}
			}
		case map[string]any:
			for _, v := range x {
				if visit(v) {
					return true
				}
			}
		}
		return false
	}
	return visit(value)
}
func TestRedactSetAsideAndDeleted(t *testing.T) {
	s, ws, item := redactFixture(t, "zqx7k9w2")
	if _, _, err := s.SetAsideAndClearOpLog(item.ID); err != nil {
		t.Fatal(err)
	}
	m, _ := CompileRedactMatcher("zqx7k9w2", false, time.Now())
	p := RedactParams{WorkspaceID: ws.ID, ItemID: item.ID, Matcher: m}
	_, _, err := s.RedactItem(context.Background(), p)
	e, ok := AsContentPendingFlushError(err)
	if !ok || e.SetAsideRows == 0 {
		t.Fatal("set-aside edits were not refused")
	}
	if _, err = s.db.Exec(s.q(`UPDATE items SET deleted_at=? WHERE id=?`), now(), item.ID); err != nil {
		t.Fatal(err)
	}
	p.OverwritePending = true
	p.Actor = models.Activity{Actor: "user", Source: "cli"}
	if _, _, err = s.RedactItem(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	hits, _, _ := redactCensus(t, s, "zqx7k9w2")
	if len(hits) != 0 {
		t.Fatalf("token survives: %v", hits)
	}
}
func TestRedactResidueFailureIsBestEffort(t *testing.T) {
	s := testStore(t)
	if s.dialect.Driver() != DriverSQLite {
		t.Skip("SQLite cleanup")
	}
	ws := createTestWorkspace(t, s, "Residue")
	col := createTestCollection(t, s, ws.ID, "Tasks")
	item := createTestItem(t, s, ws.ID, col.ID, "Subject", "zqx7k9w2")
	s.redactPurgeStep = func(string) error { return fmt.Errorf("synthetic cleanup failure") }
	m, _ := CompileRedactMatcher("zqx7k9w2", false, time.Now())
	r, _, err := s.RedactItem(context.Background(), RedactParams{WorkspaceID: ws.ID, ItemID: item.ID, Matcher: m, Actor: models.Activity{Actor: "user", Source: "cli"}})
	if err != nil {
		t.Fatal(err)
	}
	if r.ResiduePurged {
		t.Fatal("cleanup failure reported as success")
	}
	fresh, err := s.GetItem(item.ID)
	if err != nil || fresh.Content != m.Marker() {
		t.Fatal("cleanup failure undid logical redaction")
	}
}

func TestRedactTitleCascadePreservesExistingEffects(t *testing.T) {
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Cascade effects")
	if err := s.SeedCollectionsFromTemplate(ws.ID, ""); err != nil {
		t.Fatal(err)
	}
	col, err := s.GetCollectionBySlug(ws.ID, "playbooks")
	if err != nil {
		t.Fatal(err)
	}
	item := createTestItem(t, s, ws.ID, col.ID, "zqx7k9w2", "ordinary")
	back, err := s.CreateItem(ws.ID, col.ID, models.ItemCreate{Title: "Backlink", Content: "[[zqx7k9w2]]", Fields: `{"start":"run"}`})
	if err != nil {
		t.Fatal(err)
	}
	const stamp = "2025-01-01T00:00:00Z"
	for _, id := range []string{item.ID, back.ID} {
		if _, err = s.db.Exec(s.q(`UPDATE items SET updated_at=?,content_flushed_at=? WHERE id=?`), stamp, stamp, id); err != nil {
			t.Fatal(err)
		}
	}
	m, _ := CompileRedactMatcher("zqx7k9w2", false, time.Now())
	r, _, err := s.RedactItem(context.Background(), RedactParams{WorkspaceID: ws.ID, ItemID: item.ID, Matcher: m, Actor: models.Activity{Actor: "user", Source: "cli"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.CascadedRefs) != 1 || r.CascadedRefs[0] != back.Ref {
		t.Fatal("missing cascade ref")
	}
	for _, id := range []string{item.ID, back.ID} {
		var updated, flushed, fields string
		if err = s.db.QueryRow(s.q(`SELECT updated_at,content_flushed_at,fields FROM items WHERE id=?`), id).Scan(&updated, &flushed, &fields); err != nil {
			t.Fatal(err)
		}
		if id == item.ID {
			if updated != stamp || flushed != stamp {
				t.Fatal("subject timestamps changed")
			}
		} else {
			if updated == stamp || flushed == stamp || extractFieldValue(fields, "start") != "offer" {
				t.Fatal("cascade effects lost")
			}
		}
	}
	versions, err := s.ListItemVersionsResolved(back.ID, "[["+m.Marker()+"]]")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, v := range versions {
		found = found || strings.Contains(v.Content, "zqx7k9w2")
	}
	if !found {
		t.Fatal("backlink history unexpectedly redacted")
	}
	var n int
	if err = s.db.QueryRow(s.q(`SELECT COUNT(*) FROM activities WHERE document_id=? AND action='updated'`), back.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("demotion activities=%d error=%v", n, err)
	}
}

func redactCopyCensus(t *testing.T) {
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Copies")
	col := createTestCollection(t, s, ws.ID, "Tasks")
	source := createTestItem(t, s, ws.ID, col.ID, "Subject", "zqx7k9w2")
	copy, err := s.CopyItemAcrossWorkspaces(CrossWorkspaceCopyRequest{SourceItemID: source.ID, TargetWorkspaceID: ws.ID, TargetCollectionID: col.ID, Actor: "user"})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err = s.emitBulkItemEventTx(tx, ws.ID, []*models.Item{source, copy.Item}, map[string]any{"kind": "synthetic"}); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	m, _ := CompileRedactMatcher("zqx7k9w2", false, time.Now())
	p := RedactParams{WorkspaceID: ws.ID, ItemID: copy.Item.ID, Matcher: m, DryRun: true, Actor: models.Activity{Actor: "user", Source: "cli"}}
	dry, _, err := s.RedactItem(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if dry.OtherItems.Count != 1 || dry.OtherItems.Refs[0] != source.Ref {
		t.Fatal("copy not reported")
	}
	p.DryRun = false
	if _, _, err = s.RedactItem(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	fresh, err := s.GetItem(source.ID)
	if err != nil || fresh.Content != source.Content {
		t.Fatal("source copy was rewritten")
	}
	p.ItemID = source.ID
	if _, _, err = s.RedactItem(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	hits, _, _ := redactCensus(t, s, "zqx7k9w2")
	if len(hits) > 0 {
		t.Fatalf("copies retain token: %v", hits)
	}
}

func TestRedactSQLiteCleanupTiming(t *testing.T) {
	s := testStore(t)
	if s.dialect.Driver() != DriverSQLite {
		t.Skip("SQLite cleanup")
	}
	ws := createTestWorkspace(t, s, "Cleanup timing")
	col := createTestCollection(t, s, ws.ID, "Tasks")
	for i := 0; i < 80; i++ {
		createTestItem(t, s, ws.ID, col.ID, fmt.Sprintf("Control %d", i), strings.Repeat("ordinary synthetic indexed text\n", 512))
	}
	item := createTestItem(t, s, ws.ID, col.ID, "Subject", strings.Repeat("zqx7k9w2 ordinary text\n", 1000))
	var elapsed time.Duration
	s.redactPurgeStep = func(table string) error {
		start := time.Now()
		_, err := s.db.Exec("INSERT INTO " + table + "(" + table + ") VALUES('optimize')")
		elapsed += time.Since(start)
		return err
	}
	m, _ := CompileRedactMatcher("zqx7k9w2", false, time.Now())
	r, _, err := s.RedactItem(context.Background(), RedactParams{WorkspaceID: ws.ID, ItemID: item.ID, Matcher: m, Actor: models.Activity{Actor: "user", Source: "cli"}})
	if err != nil {
		t.Fatal(err)
	}
	if !r.ResiduePurged {
		t.Fatal("cleanup failed")
	}
	var pages, size int64
	if err = s.db.QueryRow(`PRAGMA page_count`).Scan(&pages); err != nil {
		t.Fatal(err)
	}
	if err = s.db.QueryRow(`PRAGMA page_size`).Scan(&size); err != nil {
		t.Fatal(err)
	}
	t.Logf("optimize_duration=%s database_bytes=%d items=81", elapsed, pages*size)
}

func TestRedactTabRouteSegments(t *testing.T) {
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Routes")
	col := createTestCollection(t, s, ws.ID, "Tasks")
	item := createTestItem(t, s, ws.ID, col.ID, "zqx7k9w2", "ordinary")
	user := createTestUser(t, s, "routes@example.test", "Synthetic", "zqxSynthetic7k9w2!")
	if _, err := s.OpenWorkspaceTab(user.ID, ws.ID, false); err != nil {
		t.Fatal(err)
	}
	route := "/" + item.Slug + "/" + ws.Slug + "/tasks/" + item.Slug + "?view=timeline#history"
	if _, err := s.UpdateWorkspaceTab(user.ID, ws.ID, WorkspaceTabUpdate{LastRoute: &route}); err != nil {
		t.Fatal(err)
	}
	m, _ := CompileRedactMatcher("zqx7k9w2", false, time.Now())
	if _, _, err := s.RedactItem(context.Background(), RedactParams{WorkspaceID: ws.ID, ItemID: item.ID, Matcher: m, Actor: models.Activity{Actor: "user", Source: "cli"}}); err != nil {
		t.Fatal(err)
	}
	fresh, err := s.GetItem(item.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got string
	if err = s.db.QueryRow(s.q(`SELECT last_route FROM user_workspace_tabs WHERE user_id=? AND workspace_id=?`), user.ID, ws.ID).Scan(&got); err != nil {
		t.Fatal(err)
	}
	want := "/" + item.Slug + "/" + ws.Slug + "/tasks/" + fresh.Slug + "?view=timeline#history"
	if got != want {
		t.Fatal("route prefix or suffix changed, or item segment was not rewritten")
	}
}

// A match that also occurs in structural event fields (the collection slug)
// or in the audit row's own fixed strings must still redact: only the item's
// own text is in scope, and the post-check must not trip on either.
func TestRedactMatchInStructuralStrings(t *testing.T) {
	for _, match := range []string{"ledger", "exact"} {
		t.Run(match, func(t *testing.T) {
			s := testStore(t)
			ws := createTestWorkspace(t, s, "Structural")
			col, err := s.CreateCollection(ws.ID, models.CollectionCreate{Name: "Ledger", Schema: `{"fields":[]}`})
			if err != nil {
				t.Fatal(err)
			}
			item, err := s.CreateItem(ws.ID, col.ID, models.ItemCreate{Title: "Plain title", Content: "one " + match + " line\n"})
			if err != nil {
				t.Fatal(err)
			}
			body := item.Content + "two\n"
			if _, err = s.UpdateItem(item.ID, models.ItemUpdate{Content: &body, ForceVersion: true}); err != nil {
				t.Fatal(err)
			}
			m, err := CompileRedactMatcher(match, false, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			res, _, err := s.RedactItem(context.Background(), RedactParams{WorkspaceID: ws.ID, ItemID: item.ID, Matcher: m, Actor: models.Activity{Actor: "user", Source: "cli"}})
			if err != nil {
				t.Fatalf("redact: %v", err)
			}
			if res.Counts["content"] != 1 {
				t.Fatalf("content count = %d", res.Counts["content"])
			}
			got, err := s.GetItemIncludeDeleted(item.ID)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(got.Content, match) || got.CollectionSlug != "ledger" {
				t.Fatalf("content or collection slug wrong after redaction: slug=%q", got.CollectionSlug)
			}
		})
	}
}

// Events about the item are owned whole: an app projection beside the
// snapshot carries no item id but holds the item's text.
func TestRedactOwnedJSONWholeEvent(t *testing.T) {
	m, err := CompileRedactMatcher("zqx7k9w2", false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	raw := `{"event":"item.updated","item":{"id":"item-1","title":"zqx7k9w2","collection_slug":"tasks"},"app_projection":{"fields":{"note":"zqx7k9w2"}}}`
	out, n, err := m.rewriteOwnedJSON(raw, "item-1", true)
	if err != nil || n != 2 || strings.Contains(out, "zqx7k9w2") || !strings.Contains(out, `"collection_slug":"tasks"`) {
		t.Fatalf("whole event: n=%d err=%v", n, err)
	}
	// An event about something else keeps the projection it does not own.
	out, n, err = m.rewriteOwnedJSON(raw, "item-1", false)
	if err != nil || n != 1 || !strings.Contains(out, `"note":"zqx7k9w2"`) {
		t.Fatalf("mentioning event: n=%d err=%v", n, err)
	}
}

// A serialized value with no string leaves that still matches is refused,
// never reported as redacted while the text stays.
func TestRedactSerializedScalarRefused(t *testing.T) {
	m, err := CompileRedactMatcher(`\d{5}`, true, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = m.rewriteJSON(`{"answer":"12345"}`)
	var re *RedactError
	if !errors.As(err, &re) || re.Code != "redact_structured_field" || re.Field != "answer" {
		t.Fatalf("err=%v", err)
	}
}

func TestRedactOtherItemsFindsCommentOnlyMatches(t *testing.T) {
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Other items")
	col := createTestCollection(t, s, ws.ID, "Tasks")
	item := createTestItem(t, s, ws.ID, col.ID, "zqx7k9w2", "zqx7k9w2")
	inComment := createTestItem(t, s, ws.ID, col.ID, "Commented", "plain")
	createTestItem(t, s, ws.ID, col.ID, "Untouched", "plain")
	for _, body := range []string{"plain", "zqx7k9w2", "zqx7k9w2 again"} {
		if _, err := s.CreateComment(ws.ID, inComment.ID, "", models.CommentCreate{Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.CreateComment(ws.ID, item.ID, "", models.CommentCreate{Body: "zqx7k9w2"}); err != nil {
		t.Fatal(err)
	}
	m, _ := CompileRedactMatcher("zqx7k9w2", false, time.Now())
	r, _, err := s.RedactItem(context.Background(), RedactParams{WorkspaceID: ws.ID, ItemID: item.ID, Matcher: m, DryRun: true, Actor: models.Activity{Actor: "user", Source: "cli"}})
	if err != nil {
		t.Fatal(err)
	}
	if r.OtherItems == nil || r.OtherItems.Count != 1 || len(r.OtherItems.Refs) != 1 || r.OtherItems.Refs[0] != inComment.Ref {
		t.Fatalf("other items = %+v", r.OtherItems)
	}
}
