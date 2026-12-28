package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// RedactParams carries the transient matcher; it must never be persisted.
type RedactParams struct {
	snapshotTitle            string
	WorkspaceID, ItemID      string
	Matcher                  *RedactMatcher
	DryRun, OverwritePending bool
	ExpectedTotal            *int
	Actor                    models.Activity
	// Prepared runs under the transaction lock, only immediately before commit.
	// It lets the collab caller reconcile a lost PostgreSQL commit acknowledgement.
	Prepared func(baselineSeq int64, content string, result *models.RedactResult, maxOpID int64)
}

type redactColumn struct {
	name      string
	json      bool
	ownedOnly bool
}
type redactStore struct {
	table, key, count, where string
	args                     []any
	columns                  []redactColumn
}
type redactWrite struct {
	query string
	args  []any
}

// Redaction population (JSON always preserves identity and structural values).
// Column | Whose data | Scope | Why
// items.title | subject | plain text of an item-owned row | selected by item id
// items.content | subject | plain text of an item-owned row | selected by item id
// items.fields | subject fields, notes, decisions | whole row is the item's | schema check protects typed values; entry ids are structural
// items.tags | subject tags | whole row is the item's | selected by item id
// item_versions.change_summary | subject history | plain text of an item-owned row | selected by item_id; resolved bodies are handled by the version planner
// comments.body | subject comments, including tombstones | plain text of an item-owned row | selected by item_id
// activities.metadata | subject and comment activity, possibly nested snapshots | owned subtrees only | document_id/comment activity_id establish root ownership; foreign snapshots stay intact
// event_outbox.payload (subject rows) | subject/comment snapshots and projections | owned subtrees only | subject_id establishes root ownership, including projections without ids
// event_outbox.payload (mention rows) | mixed item snapshots | owned subtrees only | LIKE finds candidates but does not establish root ownership
// item_patches.edits | subject body edits | whole row is the item's | patch item_id owns old/new text
// idempotency_keys.response (item rows) | answer about the subject (patch, append, copy, push) | whole row is the item's | item_id or patch_id establishes ownership
// idempotency_keys.base_body (patch rows) | subject patch base body | plain text of an item-owned row | item_id or patch_id establishes ownership
// idempotency_keys.response (mention rows) | snapshots inside answers about other items, in any workspace | owned subtrees only | LIKE is only a candidate filter; base_body is not owned
// item_verifications.evidence | subject verification text | plain text of an item-owned row | selected by item_id
// item_verifications.evidence_url | subject verification URL | plain text of an item-owned row | selected by item_id
// item_decisions.answer | subject decision answer | whole row is the item's | selected by item_id; numeric leaves and kind stay intact
// item_builtin_origin.seed_content | subject seed body | plain text of an item-owned row | selected by item_id
// item_builtin_origin.seed_fields | subject seed fields and entries | whole row is the item's | selected by item_id; entry ids stay intact
// attachments.filename | subject attachment or its variant | plain text of an item-owned row | item_id or parent attachment establishes ownership
// progress_snapshots.phase_data | workspace plan titles and metrics | exact-title entries only | entries have no ids; only the original subject title identifies a copy
// schedule_changes.reason | subject schedule reason/comment copy | plain text of an item-owned row | selected by item_id
// schedule_changes.before_json | subject schedule and copied row images | owned subtrees only | item_id establishes root ownership; foreign snapshots and structural values stay intact
// schedule_changes.after_json | subject schedule and copied row images | owned subtrees only | same scope as before_json, including removed effects
// schedule_reopen_checkpoints.before_json | subject resolution and row images | owned subtrees only | schedule belongs to subject; nested item ownership still applies
// schedule_reopen_checkpoints.after_json | subject resolution row images | owned subtrees only | schedule belongs to subject; nested item ownership still applies
// milestone_children.reason | subject schedule waiver | plain text of an item-owned row | schedule_id owns the reason, not the referenced child
// decision_jobs.last_error | subject decision failure text | plain text of an item-owned row | selected by item_id
func (s *Store) redactStores(p RedactParams) []redactStore {
	id, ws := p.ItemID, p.WorkspaceID
	text := func(names ...string) []redactColumn {
		out := make([]redactColumn, len(names))
		for i, n := range names {
			out[i] = redactColumn{name: n}
		}
		return out
	}
	js := func(names ...string) []redactColumn {
		out := text(names...)
		for i := range out {
			out[i].json = true
		}
		return out
	}
	owned := func(names ...string) []redactColumn {
		out := js(names...)
		for i := range out {
			out[i].ownedOnly = true
		}
		return out
	}
	return []redactStore{
		{"items", "id", "title", "id=?", []any{id}, text("title")},
		{"items", "id", "content", "id=?", []any{id}, text("content")},
		{"items", "id", "fields", "id=?", []any{id}, js("fields")},
		{"items", "id", "tags", "id=?", []any{id}, js("tags")},
		{"item_versions", "id", "versions", "item_id=?", []any{id}, text("change_summary")},
		{"comments", "id", "comments", "item_id=?", []any{id}, text("body")},
		{"activities", "id", "activities", "document_id=? OR id IN (SELECT activity_id FROM comments WHERE item_id=?)", []any{id, id}, js("metadata")},
		// Payload ownership also covers deleted reminders and old bulk snapshots.
		// Events about the item or its comments are owned whole (an app
		// projection sits beside the snapshot, without the item id).
		{"event_outbox", "id", "outbox_events", "workspace_id=? AND (subject_id=? OR subject_id IN (SELECT id FROM comments WHERE item_id=?))", []any{ws, id, id}, js("payload")},
		// Other events that mention the item: only its own snapshots inside them.
		{"event_outbox", "id", "outbox_events", "workspace_id=? AND NOT (COALESCE(subject_id,'')=? OR COALESCE(subject_id,'') IN (SELECT id FROM comments WHERE item_id=?)) AND CAST(payload AS TEXT) LIKE ?", []any{ws, id, id, "%" + id + "%"}, owned("payload")},
		{"item_patches", "id", "item_patches", "item_id=?", []any{id}, js("edits")},
		{"idempotency_keys", "workspace_id,user_id,key", "idempotency_keys", "workspace_id=? AND (item_id=? OR patch_id IN (SELECT id FROM item_patches WHERE item_id=?))", []any{ws, id, id}, append(js("response"), text("base_body")...)},
		// Other cached answers holding a snapshot of the item, in any workspace: a
		// copy's answer is stored in the source item's workspace.
		{"idempotency_keys", "workspace_id,user_id,key", "idempotency_keys", "(item_id IS NULL OR item_id<>?) AND (patch_id IS NULL OR patch_id NOT IN (SELECT id FROM item_patches WHERE item_id=?)) AND response LIKE ?", []any{id, id, "%" + id + "%"}, owned("response")},
		{"item_verifications", "id", "verifications", "item_id=?", []any{id}, text("evidence", "evidence_url")},
		{"item_decisions", "id", "decisions", "item_id=?", []any{id}, js("answer")},
		{"item_builtin_origin", "item_id", "builtin_seed", "item_id=?", []any{id}, append(text("seed_content"), js("seed_fields")...)},
		{"attachments", "id", "attachment_filenames", "item_id=? OR parent_id IN (SELECT id FROM attachments WHERE item_id=?)", []any{id, id}, text("filename")},
		{"progress_snapshots", "id", "progress_snapshots", "workspace_id=?", []any{ws}, js("phase_data")},
		{"schedule_changes", "id", "schedule_changes", "item_id=?", []any{id}, append(text("reason"), js("before_json", "after_json")...)},
		{"schedule_reopen_checkpoints", "schedule_id", "schedule_reopen_checkpoints", "schedule_id IN (SELECT id FROM item_schedules WHERE item_id=?)", []any{id}, js("before_json", "after_json")},
		{"milestone_children", "id", "milestone_children", "schedule_id IN (SELECT id FROM item_schedules WHERE item_id=?)", []any{id}, text("reason")},
		{"decision_jobs", "item_id,question_set", "decision_jobs", "item_id=?", []any{id}, text("last_error")},
	}
}

// RedactItem plans, rewrites and verifies the complete logical population in
// one transaction. The workspace scan and physical cleanup run after it ends.
func (s *Store) RedactItem(ctx context.Context, p RedactParams) (result *models.RedactResult, maxOpID int64, err error) {
	if p.Matcher == nil {
		return nil, 0, redactValidation("match_length")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	if err = s.setTxTimeouts(tx, 5*time.Minute, 30*time.Second); err != nil {
		return nil, 0, err
	}
	if err = s.acquireWorkspaceSeqLock(tx, p.WorkspaceID); err != nil {
		return nil, 0, err
	}
	if err = s.lockCommentsRootFirstTx(tx, "item_id", p.ItemID); err != nil {
		return nil, 0, err
	}
	lock := "SELECT id FROM items WHERE id=? AND workspace_id=?"
	if s.dialect.Driver() == DriverPostgres {
		lock += " FOR NO KEY UPDATE"
	}
	var locked string
	if err = tx.QueryRow(s.q(lock), p.ItemID, p.WorkspaceID).Scan(&locked); err != nil {
		return nil, 0, err
	}
	item, err := s.GetItemIncludeDeletedQ(tx, p.ItemID)
	if err != nil {
		return nil, 0, err
	}
	p.snapshotTitle = item.Title
	r := &models.RedactResult{DryRun: p.DryRun, Ref: item.Ref, Marker: p.Matcher.Marker(), Counts: map[string]int{}, CascadedRefs: []string{}, Seq: item.Seq}
	pending, err := s.CountPendingContentRowsTx(tx, p.ItemID)
	if err != nil {
		return nil, 0, err
	}
	sa, err := s.CountYjsSetAsideTx(tx, p.ItemID)
	if err != nil {
		return nil, 0, err
	}
	if (pending > 0 || sa > 0) && !p.OverwritePending {
		return nil, 0, &ContentPendingFlushError{ItemID: p.ItemID, PendingRows: pending, SetAsideRows: sa}
	}
	r.Unscannable.SetAsideRows = sa
	if err = tx.QueryRow(s.q(`SELECT COUNT(*) FROM item_yjs_updates WHERE item_id=?`), p.ItemID).Scan(&r.Unscannable.OpLogRows); err != nil {
		return nil, 0, err
	}
	if err = tx.QueryRow(s.q(`SELECT COUNT(*) FROM attachments WHERE item_id=? OR parent_id IN (SELECT id FROM attachments WHERE item_id=?)`), p.ItemID, p.ItemID).Scan(&r.Unscannable.Attachments); err != nil {
		return nil, 0, err
	}
	if err = s.redactStructuredCheck(tx, p, item); err != nil {
		return nil, 0, err
	}
	writes, comments, err := s.planRedact(tx, p, item, r.Counts)
	if err != nil {
		return nil, 0, err
	}
	for _, n := range r.Counts {
		r.Total += n
	}
	if r.Total > 10000 {
		return nil, 0, &RedactError{Status: 422, Code: "redact_too_many_matches"}
	}
	if p.ExpectedTotal != nil && *p.ExpectedTotal != r.Total {
		return nil, 0, &RedactError{Status: 409, Code: "redact_count_changed", Expected: *p.ExpectedTotal, Total: r.Total}
	}
	if r.Total > 0 {
		maxOpID, _, err = s.MaxOpLogIDTx(tx, p.ItemID)
		if err != nil {
			return nil, 0, err
		}
		if err = s.StampRestoreBoundaryOpIDTx(tx, p.ItemID, maxOpID+1); err != nil {
			return nil, 0, err
		}
		if err = s.PruneItemOpLogTx(tx, p.ItemID); err != nil {
			return nil, 0, err
		}
		if sa > 0 {
			if _, err = s.DeleteYjsSetAsideTx(tx, p.ItemID); err != nil {
				return nil, 0, err
			}
		}
		for _, w := range writes {
			if _, err = tx.Exec(s.q(w.query), w.args...); err != nil {
				return nil, 0, err
			}
		}
		if r.Counts["title"] > 0 {
			title := p.Matcher.Replace(item.Title)
			base := slugify(title)
			if base == "" {
				base = "untitled"
			}
			slug, e := s.uniqueSlugExcluding(tx, "items", "workspace_id", p.WorkspaceID, base, p.ItemID)
			if e != nil {
				return nil, 0, e
			}
			if _, err = tx.Exec(s.q(`UPDATE items SET slug=? WHERE id=?`), slug, p.ItemID); err != nil {
				return nil, 0, err
			}
			r.SlugChanged = slug != item.Slug
			if r.SlugChanged {
				if err = s.redactTabRoutes(tx, p.WorkspaceID, item.Slug, slug); err != nil {
					return nil, 0, err
				}
			}
			// Observe actual body changes; the existing cascade retains all its effects.
			before, e := s.redactBacklinks(tx, p.ItemID)
			if e != nil {
				return nil, 0, e
			}
			if err = s.cascadeTitleRename(tx, p.ItemID, p.WorkspaceID, item.Title, title, true); err != nil {
				return nil, 0, err
			}
			for _, b := range before {
				fresh, e := s.GetItemIncludeDeletedQ(tx, b.ID)
				if e != nil {
					return nil, 0, e
				}
				if fresh.Content != b.Content {
					r.CascadedRefs = append(r.CascadedRefs, fresh.Ref)
				}
			}
		}
		if err = s.replaceWikiLinks(tx, p.ItemID, p.WorkspaceID, p.Matcher.Replace(item.Content)); err != nil {
			return nil, 0, err
		}
		if _, err = tx.Exec(s.q(`UPDATE items SET seq=`+nextWorkspaceSeqSubquery+` WHERE id=?`), p.WorkspaceID, p.ItemID); err != nil {
			return nil, 0, err
		}
		if _, err = tx.Exec(s.q(`UPDATE items SET last_restore_seq=seq WHERE id=?`), p.ItemID); err != nil {
			return nil, 0, err
		}
		fresh, e := s.GetItemIncludeDeletedQ(tx, p.ItemID)
		if e != nil {
			return nil, 0, e
		}
		r.Seq = fresh.Seq
		if err = s.emitItemEventTx(tx, "item.updated", fresh, nil, ""); err != nil {
			return nil, 0, err
		}
		for _, id := range comments {
			c, e := s.getCommentQ(tx, id)
			if e != nil {
				return nil, 0, e
			}
			if err = s.emitCommentEventTx(tx, "comment.updated", c); err != nil {
				return nil, 0, err
			}
		}
		// The post-check runs before the audit row exists: the audit metadata
		// holds fixed strings (mode, store names) that a match could hit.
		check := map[string]int{}
		if _, _, err = s.planRedact(tx, p, fresh, check); err != nil {
			return nil, 0, err
		}
		for k, n := range check {
			if n > 0 {
				slog.Error("redaction post-check failed", "store", k)
				return nil, 0, &RedactError{Status: 500, Code: "redact_incomplete"}
			}
		}
		stores := map[string]int{}
		for k, n := range r.Counts {
			if n > 0 {
				stores[k] = n
			}
		}
		mode := "exact"
		if p.Matcher.regex {
			mode = "regex"
		}
		metadata, _ := json.Marshal(map[string]any{"occurrences": r.Total, "mode": mode, "stores": stores, "attachments_untouched": r.Unscannable.Attachments, "op_log_rows_pruned": r.Unscannable.OpLogRows})
		audit := p.Actor
		audit.WorkspaceID = p.WorkspaceID
		audit.DocumentID = p.ItemID
		audit.Action = "redacted"
		audit.Metadata = string(metadata)
		a, e := s.createActivityQ(tx, audit)
		if e != nil {
			return nil, 0, e
		}
		r.ActivityID = a
		if !p.DryRun && p.Prepared != nil {
			p.Prepared(item.Seq, fresh.Content, r, maxOpID)
		}
	}
	if p.DryRun {
		if err = tx.Rollback(); err != nil {
			return nil, 0, err
		}
		r.ActivityID = ""
		if s.redactOtherItemsHook != nil {
			s.redactOtherItemsHook()
		}
		r.OtherItems, err = s.redactOtherItems(ctx, p)
		return r, maxOpID, err
	}
	if err = tx.Commit(); err != nil {
		return nil, 0, err
	}
	if r.Total > 0 {
		r.ResiduePurged = s.redactPurge(r.Counts)
	}
	return r, maxOpID, nil
}

func (s *Store) planRedact(tx *sql.Tx, p RedactParams, item *models.Item, counts map[string]int) ([]redactWrite, []string, error) {
	var writes []redactWrite
	var comments []string
	for _, st := range s.redactStores(p) {
		counts[st.count] += 0
		names := []string{st.key}
		for _, c := range st.columns {
			names = append(names, c.name)
		}
		rows, err := tx.Query(s.q("SELECT "+strings.Join(names, ",")+" FROM "+st.table+" WHERE "+st.where+" ORDER BY "+st.key), st.args...)
		if err != nil {
			return nil, nil, err
		}
		keys := strings.Split(st.key, ",")
		for rows.Next() {
			vals := make([]sql.NullString, len(keys)+len(st.columns))
			dest := make([]any, len(vals))
			for i := range vals {
				dest[i] = &vals[i]
			}
			if err = rows.Scan(dest...); err != nil {
				rows.Close()
				return nil, nil, err
			}
			for i, c := range st.columns {
				raw := vals[len(keys)+i]
				if !raw.Valid || raw.String == "" {
					continue
				}
				var out string
				var n int
				if c.json {
					if st.table == "progress_snapshots" {
						out, n, err = p.Matcher.rewriteSnapshotTitles(raw.String, p.snapshotTitle)
					} else {
						out, n, err = p.Matcher.rewriteOwnedJSONAt(raw.String, p.ItemID, !c.ownedOnly, redactFieldMapKey(c.name))
					}
				} else {
					n, err = p.Matcher.Count(raw.String)
					out = p.Matcher.Replace(raw.String)
				}
				if err != nil {
					rows.Close()
					return nil, nil, err
				}
				counts[st.count] += n
				if n == 0 {
					continue
				}
				predicates := make([]string, len(keys))
				args := []any{out}
				for j, k := range keys {
					predicates[j] = k + "=?"
					args = append(args, vals[j].String)
				}
				writes = append(writes, redactWrite{"UPDATE " + st.table + " SET " + c.name + "=? WHERE " + strings.Join(predicates, " AND "), args})
				if st.table == "comments" {
					comments = append(comments, vals[0].String)
				}
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, nil, err
		}
	}
	rows, err := tx.Query(s.q(`SELECT id,content,is_diff,is_create,COALESCE(body_sha256,'') FROM item_versions WHERE item_id=? ORDER BY version_seq DESC,created_at DESC,id DESC`), p.ItemID)
	if err != nil {
		return nil, nil, err
	}
	var chain []versionRow
	for rows.Next() {
		var v versionRow
		if err = rows.Scan(&v.id, &v.stored, &v.isDiff, &v.isCreate, &v.hash); err != nil {
			rows.Close()
			return nil, nil, err
		}
		chain = append(chain, v)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, nil, err
	}
	// The shared resolver visits the current body once and each version once.
	// Current content is already counted above.
	first := true
	var matchErr error
	versions, _ := planVersionChainRewrite(p.WorkspaceID, p.ItemID, item.Content, chain, func(v string) string {
		if first {
			first = false
		} else {
			n, e := p.Matcher.Count(v)
			counts["versions"] += n
			if e != nil {
				matchErr = e
			}
		}
		return p.Matcher.Replace(v)
	}, true)
	if matchErr != nil {
		return nil, nil, matchErr
	}
	for _, v := range versions {
		q := `UPDATE item_versions SET content=?,is_diff=?,body_sha256=?`
		args := []any{v.content, s.dialect.BoolToInt(v.isDiff), nullIfEmpty(v.bodySHA256)}
		if v.recount {
			q += `,lines_added=?,lines_removed=?`
			args = append(args, v.linesAdded, v.linesRemoved)
		}
		writes = append(writes, redactWrite{q + ` WHERE id=?`, append(args, v.id)})
	}
	return writes, comments, nil
}

func (s *Store) redactStructuredCheck(tx *sql.Tx, p RedactParams, item *models.Item) error {
	var schema string
	if err := tx.QueryRow(s.q(`SELECT schema FROM collections WHERE id=?`), item.CollectionID).Scan(&schema); err != nil {
		return err
	}
	var def models.CollectionSchema
	var fields map[string]json.RawMessage
	if models.UnmarshalItemFieldSchema([]byte(schema), &def) != nil || json.Unmarshal([]byte(item.Fields), &fields) != nil {
		return &RedactError{Status: 500, Code: "redact_incomplete"}
	}
	for _, f := range def.Fields {
		switch f.Type {
		case "select", "multi_select", "number", "date", "checkbox", "relation", "multi_relation":
			if raw, ok := fields[f.Key]; ok {
				_, n, err := p.Matcher.rewriteJSON(string(raw))
				if f.Type == "number" || f.Type == "checkbox" {
					n, err = p.Matcher.Count(string(raw))
				}
				if err != nil {
					return err
				}
				if n > 0 {
					return &RedactError{Status: 422, Code: "redact_structured_field", Field: p.Matcher.Replace(f.Key)}
				}
			}
		}
	}
	for _, q := range []string{`SELECT from_status,to_status FROM status_transitions WHERE item_id=?`, `SELECT done_value,done_value FROM milestone_completion_evidence WHERE child_item_id=? OR schedule_id IN (SELECT id FROM item_schedules WHERE item_id=?)`} {
		args := []any{p.ItemID}
		if strings.Contains(q, " OR ") {
			args = append(args, p.ItemID)
		}
		rows, err := tx.Query(s.q(q), args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var a, b sql.NullString
			if err = rows.Scan(&a, &b); err != nil {
				rows.Close()
				return err
			}
			for _, v := range []string{a.String, b.String} {
				n, e := p.Matcher.Count(v)
				if e != nil {
					rows.Close()
					return e
				}
				if n > 0 {
					rows.Close()
					return &RedactError{Status: 422, Code: "redact_structured_field", Field: p.Matcher.Replace("status")}
				}
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) redactBacklinks(tx *sql.Tx, id string) ([]*models.Item, error) {
	rows, err := tx.Query(s.q(`SELECT DISTINCT source_item_id FROM item_wiki_links WHERE target_item_id=? AND target_kind='title' AND target_workspace_id IS NULL AND source_item_id<>? ORDER BY source_item_id`), id, id)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var v string
		if err = rows.Scan(&v); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, v)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	var items []*models.Item
	for _, v := range ids {
		it, e := s.GetItemIncludeDeletedQ(tx, v)
		if e != nil {
			return nil, e
		}
		if it.DeletedAt == nil {
			items = append(items, it)
		}
	}
	return items, nil
}
func (s *Store) redactTabRoutes(tx *sql.Tx, ws, oldSlug, newSlug string) error {
	rows, err := tx.Query(s.q(`SELECT user_id,last_route FROM user_workspace_tabs WHERE workspace_id=? ORDER BY user_id`), ws)
	if err != nil {
		return err
	}
	var writes []redactWrite
	for rows.Next() {
		var user string
		var route sql.NullString
		if err = rows.Scan(&user, &route); err != nil {
			rows.Close()
			return err
		}
		path, suffix := route.String, ""
		if i := strings.IndexAny(path, "?#"); i >= 0 {
			path, suffix = path[:i], path[i:]
		}
		parts := strings.Split(path, "/")
		changed := false
		for i, v := range parts {
			decoded, decodeErr := url.PathUnescape(v)
			if i >= 4 && decodeErr == nil && decoded == oldSlug {
				parts[i] = newSlug
				changed = true
			}
		}
		if changed {
			writes = append(writes, redactWrite{`UPDATE user_workspace_tabs SET last_route=? WHERE user_id=? AND workspace_id=?`, []any{strings.Join(parts, "/") + suffix, user, ws}})
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, w := range writes {
		if _, err = tx.Exec(s.q(w.query), w.args...); err != nil {
			return err
		}
	}
	return nil
}
func (s *Store) redactOtherItems(ctx context.Context, p RedactParams) (*models.RedactOtherItems, error) {
	out := &models.RedactOtherItems{Refs: []string{}}
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT i.id,c.prefix,i.item_number,i.title,i.content FROM items i JOIN collections c ON c.id=i.collection_id WHERE i.workspace_id=? AND i.id<>? ORDER BY i.id`), p.WorkspaceID, p.ItemID)
	if err != nil {
		return nil, err
	}
	type candidate struct {
		id, ref string
		found   bool
	}
	var all []candidate
	for rows.Next() {
		var id, prefix, title, body string
		var number int
		if err = rows.Scan(&id, &prefix, &number, &title, &body); err != nil {
			rows.Close()
			return nil, err
		}
		it := models.Item{CollectionPrefix: prefix, ItemNumber: &number}
		it.ComputeRef()
		all = append(all, candidate{id, it.Ref, p.Matcher.re.MatchString(title) || p.Matcher.re.MatchString(body)})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	// One pass over the workspace comments, not one query per item.
	inComments := map[string]bool{}
	rr, err := s.db.QueryContext(ctx, s.q(`SELECT c.item_id,c.body FROM comments c JOIN items i ON i.id=c.item_id WHERE i.workspace_id=? AND c.item_id<>?`), p.WorkspaceID, p.ItemID)
	if err != nil {
		return nil, err
	}
	for rr.Next() {
		var id, body string
		if err = rr.Scan(&id, &body); err != nil {
			rr.Close()
			return nil, err
		}
		if !inComments[id] && p.Matcher.re.MatchString(body) {
			inComments[id] = true
		}
	}
	err = rr.Err()
	rr.Close()
	if err != nil {
		return nil, err
	}
	for _, it := range all {
		found := it.found || inComments[it.id]
		if found {
			out.Count++
			if len(out.Refs) < 20 {
				out.Refs = append(out.Refs, it.ref)
			}
		}
	}
	return out, nil
}
func (s *Store) redactPurge(counts map[string]int) bool {
	if s.dialect.Driver() != DriverSQLite {
		return false
	}
	ok := true
	for _, st := range []struct {
		table   string
		changed bool
	}{{"items_fts", counts["title"]+counts["content"]+counts["fields"]+counts["tags"] > 0}, {"item_entries_fts", counts["fields"] > 0}, {"comments_fts", counts["comments"] > 0}} {
		if st.changed {
			if err := s.redactOptimize(st.table); err != nil {
				slog.Warn("redaction residue cleanup failed", "store", st.table)
				ok = false
			}
		}
	}
	var busy, logFrames, checkpointed int
	if err := s.db.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &checkpointed); err != nil || busy != 0 {
		slog.Warn("redaction residue cleanup failed", "store", "wal")
		ok = false
	}
	return ok
}

func (s *Store) redactOptimize(table string) error {
	if s.redactPurgeStep != nil {
		return s.redactPurgeStep(table)
	}
	_, err := s.db.Exec("INSERT INTO " + table + "(" + table + ") VALUES('optimize')")
	return err
}
