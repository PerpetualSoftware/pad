package server

import (
	"encoding/json"
	"fmt"
	"github.com/PerpetualSoftware/pad/internal/store"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// handleListItemTimeline returns a unified, chronological timeline for an item,
// newest first, with cursor-based pagination.
//
// Request: `limit=N` (default 50) and the cursor pair `before=<RFC3339>` +
// `before_id=<id>`, which select entries strictly older than that position —
// created_at first, id as the tie-break, because several entries can share a
// whole second.
//
// Response: when `has_more` is true the body also carries `next_before` and
// `next_before_id`, and a client MUST page with those two rather than deriving
// a cursor from the last entry it received. They are not the same value. This
// handler over-fetches per source and drops rows that cannot render, so a page
// can carry fewer entries than the rows it consumed — or none, with history
// still behind them — and it can deliberately resume at a position it has
// already covered when one source's window ran out before another's. A
// consumer that pages from its last visible entry therefore either cannot form
// a cursor at all or re-requests the same window forever (BUG-2765), and one
// that forwards only `next_before` without `next_before_id` can repeat or skip
// entries sharing that second. Send both fields, or neither.
//
// The two one-sided forms are NOT symmetric, and the validation reflects that
// rather than the slogan (BUG-2774). `before` alone is accepted: it is the
// external-client shape the id sentinel below exists to serve, at the cost of
// the same-second ambiguity just described. `before_id` alone is REFUSED with
// 400 — the id is only ever the tie-break at the cursor instant, so on its own
// it matches nothing and silently pages from the beginning.
//
// `kinds=<k>[,<k>...]` (PLAN-2348 U3) restricts the page to those entry kinds
// (comment, activity, version, note, decision), so a view that renders a
// subset pages through its own entries instead of through ones it discards: a
// comment-heavy item's History used to open on a page of comments it drops.
// Absent or empty means every kind, as before; an unknown kind is a 400. The
// cursor rules are unchanged, since each source is still read under the same
// predicate. One guard is lost when comments are left out: buildTimeline's
// read-skew backstop against comment-linked activity is built from the
// fetched comments, so without them only ListDocumentActivityBeforeTime's
// query-time exclusion applies. That exclusion is the primary mechanism;
// the backstop covers a comment deleted between the two reads.
//
// `summary=true` leaves out version bodies: `content` is "" and `is_diff` is
// false on every version entry, as on the version list. Entries, order,
// grouping and cursors are the same. The body of one version, or its change,
// comes from the version and diff endpoints.
func (s *Server) handleListItemTimeline(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	itemSlug := chi.URLParam(r, "itemSlug")
	item, err := s.store.ResolveItemIncludeDeleted(workspaceID, itemSlug)
	if err != nil || item == nil {
		writeError(w, http.StatusNotFound, "not_found", "Item not found")
		return
	}
	if !s.requireItemVisible(w, r, workspaceID, item) {
		return
	}

	want, kindsOK := parseTimelineKinds(r.URL.Query().Get("kinds"))
	if !kindsOK {
		writeError(w, http.StatusBadRequest, "validation_error",
			"kinds must be a comma-separated list of: comment, activity, version, note, decision")
		return
	}

	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}

	// Cursor: fetch entries before this (timestamp, id) pair.
	//
	// Three cases:
	//   1. Neither before nor before_id supplied (true first page) →
	//      beforeID = "" tells the store to drop the id predicate entirely.
	//   2. Both before and before_id supplied (normal cursor pagination) →
	//      passed straight through.
	//   3. before supplied without before_id (malformed/external client) →
	//      use a UUID-safe upper-bound sentinel ("g" sorts after any
	//      lowercase-hex UUID character in every reasonable collation) so
	//      same-second entries aren't silently dropped.
	//
	// Case 3 carries an ASSUMPTION, not a guarantee: "g" keeps same-second
	// entries only for ids drawn from the lowercase-hex UUID alphabet. Any
	// source whose ids can sort ABOVE "g" is silently dropped at the cursor
	// instant instead — and a source with ids on BOTH sides is split in half
	// on their first character. That is not hypothetical: the structured
	// kinds' `note-…` / `decision-…` ids straddle it exactly that way
	// (BUG-2301), which is what `sentinelBeforeID` below exists to handle.
	// If you add a source whose ids are not UUIDs, this is the line to check.
	//
	// The previous code defaulted beforeID to "\xff" in all three cases.
	// That worked on SQLite but a UTF8 Postgres rejects "\xff" as an invalid
	// UTF-8 byte sequence (SQLSTATE 22021), causing every timeline load to
	// 500. (A SQL_ASCII database accepts it — see bindableText's measured
	// table in middleware_request_text.go. The synthesized sentinel was
	// wrong on any encoding; the 500 is what a UTF8 one turned it into.)
	// See BUG-1086.
	before := time.Now().UTC().Add(time.Minute)
	beforeID := ""
	hasBefore := false
	// Whether beforeID below is the synthetic sentinel rather than a real id
	// the client sent. The structured sources need to know, because the
	// sentinel encodes "keep every entry at this instant" and only does so by
	// accident for ids drawn from the lowercase-hex UUID alphabet.
	sentinelBeforeID := false
	if v := r.URL.Query().Get("before"); v != "" {
		if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
			before = t
			hasBefore = true
		} else if t, err := time.Parse(time.RFC3339, v); err == nil {
			before = t
			hasBefore = true
		}
	}
	if v := r.URL.Query().Get("before_id"); v != "" {
		// UNREACHABLE FROM THE WIRE since BUG-2784: ValidateQuery applies the
		// same predicate to every decoded query value at the root router, so a
		// before_id that fails here was already answered 400 invalid_query
		// before this handler ran. Kept rather than deleted because it is the
		// handler's own precondition and costs one comparison, and because
		// the transport rule's scope is a routing decision this file does not
		// own. Not defence in depth against the same threat twice: the guard
		// is a statement about what this handler requires of its input, and
		// the tests that used to reach it now assert the transport's answer
		// (handlers_timeline_cursor_validation_test.go records that).
		if !validCursorID(v) {
			writeError(w, http.StatusBadRequest, "invalid_cursor",
				"before_id must be valid UTF-8 with no NUL byte")
			return
		}
		// The id is the tie-break AT the cursor instant, so on its own it can
		// never match anything: `before` defaults to now+1m and no row shares
		// that timestamp. It was therefore accepted and silently ignored, and
		// the caller paged from the beginning believing they had a cursor.
		// The documented contract is both fields or neither.
		//
		// The other direction stays supported on purpose: `before` alone is
		// the external-client case the sentinel above exists for.
		if !hasBefore {
			writeError(w, http.StatusBadRequest, "invalid_cursor",
				"before_id requires before — send both fields of the cursor or neither")
			return
		}
		beforeID = v
	}
	if hasBefore && beforeID == "" {
		// > any UUID character lex-wise; valid UTF-8. Non-UUID ids are NOT
		// covered by that — see the assumption note above.
		beforeID = "g"
		sentinelBeforeID = true
	}

	// Over-fetch per source (3x limit) to compensate for entries removed by
	// buildTimeline's dedup/filtering (empty-metadata updates, read actions, etc.).
	perSource := limit * 3

	var comments []models.Comment
	if want("comment") {
		comments, err = s.store.ListCommentsBeforeTime(item.ID, before, beforeID, perSource)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		s.hydrateCommentsAppAttribution(comments) // SPEC-6 U9c
	}

	// Bulk-load reactions for fetched comments.
	if len(comments) > 0 {
		commentIDs := make([]string, len(comments))
		for i, c := range comments {
			commentIDs[i] = c.ID
		}
		reactionsMap, rerr := s.store.ListReactionsByComments(commentIDs)
		if rerr == nil && reactionsMap != nil {
			for i := range comments {
				if reactions, ok := reactionsMap[comments[i].ID]; ok {
					comments[i].Reactions = reactions
				}
			}
		}
	}

	var activities []models.Activity
	if want("activity") {
		activities, err = s.store.ListDocumentActivityBeforeTime(item.ID, before, beforeID, perSource)
		if err != nil {
			writeInternalError(w, err)
			return
		}
	}

	var versions []models.Version
	if want("version") {
		listVersions := s.store.ListItemVersionsBeforeTime
		if r.URL.Query().Get("summary") == "true" {
			listVersions = s.store.ListItemVersionSummariesBeforeTime
		}
		versions, err = listVersions(item.ID, before, beforeID, perSource)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		s.hydrateVersionsAppAttribution(versions) // SPEC-6 U9c
	}

	// Implementation notes and decision-log entries live inside the item's
	// own fields blob (hydrated by the store on resolve), not in a table, so
	// there is no cursor query to run — every entry is already in hand. They
	// still have to be filtered through the SAME (created_at, id) predicate
	// the SQL above uses, or paging would show them on every page instead of
	// exactly one (BUG-2301).
	notes, decisions := structuredTimelineEntries(item, before, beforeID, sentinelBeforeID)
	if !want("note") {
		notes = nil
	}
	if !want("decision") {
		decisions = nil
	}

	// A reply nested under a comment past `limit` would be cut with it, and
	// the cursor is already older than the reply, so no later page could
	// return it. Rebuild with such comments marked until none is left: a
	// promoted reply can push another parent past the limit.
	cutParents := map[string]bool{}
	entries := buildTimeline(comments, activities, versions, notes, decisions, cutParents)
	for markCutParents(entries, limit, cutParents) {
		entries = buildTimeline(comments, activities, versions, notes, decisions, cutParents)
	}

	// Determine if there are more entries beyond this page, and where the
	// next one starts. The cursor is the server's to compute: it over-fetched
	// per source and dropped rows above, so the client cannot see the
	// position it must continue from (BUG-2765).
	// Two independent reasons the next page must not start further back than
	// a given position, and the cursor is the NEWEST of them:
	//
	//   - truncation: entries past `limit` were rendered and then cut, so they
	//     have to be re-delivered — the cursor cannot be older than the last
	//     entry KEPT.
	//   - an exhausted window: a source that filled its over-fetch has rows
	//     older than its tail that were never examined — the cursor cannot be
	//     older than that tail, or those rows fall between the two pages and
	//     are never fetched by either.
	//
	// Both can hold at once, and the second is not implied by the first: a
	// source whose rows all DROP contributes nothing to `entries`, so the
	// truncation cursor can easily sit older than its tail. Taking the newest
	// candidate re-covers ground the client dedups away; taking anything
	// older loses rows permanently.
	cursorAt, cursorID, hasMore := exhaustedWindowCursor(comments, activities, versions, perSource)
	if len(entries) > limit {
		entries = entries[:limit]
		hasMore = true
		last := entries[len(entries)-1]
		if cursorID == "" || last.CreatedAt.After(cursorAt) ||
			(last.CreatedAt.Equal(cursorAt) && last.ID > cursorID) {
			cursorAt, cursorID = last.CreatedAt, last.ID
		}
	}

	// Never `null`: with a kinds filter an empty page is ordinary (an item
	// with no comments, asked for comments), and clients read `entries` as an
	// array. Unfiltered, every item had at least its create activity, so a
	// nil slice never reached the wire before the filter existed.
	if entries == nil {
		entries = []models.TimelineEntry{}
	}
	resp := models.TimelineResponse{
		Entries: entries,
		HasMore: hasMore,
	}
	if hasMore {
		resp.NextBefore = cursorAt.UTC().Format(time.RFC3339Nano)
		resp.NextBeforeID = cursorID
	}
	writeJSON(w, http.StatusOK, resp)
}

// timelineKinds is every entry kind the timeline serves.
var timelineKinds = map[string]bool{"comment": true, "activity": true, "version": true, "note": true, "decision": true}

// parseTimelineKinds reads the `kinds` filter. Empty means every kind. It
// reports false for any piece that is not a known kind, blank pieces
// included, so a typo is refused rather than read as "nothing".
func parseTimelineKinds(v string) (func(string) bool, bool) {
	if v == "" {
		return func(string) bool { return true }, true
	}
	set := map[string]bool{}
	for _, k := range strings.Split(v, ",") {
		if !timelineKinds[k] {
			return nil, false
		}
		set[k] = true
	}
	return func(k string) bool { return set[k] }, true
}

// structuredTimelineEntries turns the item's implementation notes and
// decision-log entries into timeline entries, applying the same cursor
// predicate the SQL sources use: keep an entry strictly older than the
// cursor, or at the cursor instant with a lower id.
//
// The two structured kinds are stored as JSON inside items.fields rather than
// as rows, which makes three things representable that a table would not:
//
//   - a missing created_at (both structs mark it omitempty). Such an entry has
//     no place of its own in a chronological feed, so it is anchored at the
//     item's creation instant — the earliest moment it could have existed.
//     Anchoring at Go's zero time instead would date the entry to year 1 and
//     sort it below everything real.
//   - a missing id. The id is the sort tie-breaker and the cursor's second
//     term, so a blank one gets a positional fallback, keeping the ordering
//     total and paging stable.
//   - a field that is not an array at all. models.ExtractItem* returns nil for
//     those, so they arrive here as an empty slice and simply contribute
//     nothing. See BUG-2627 for a live instance.
//   - duplicate ids. Nothing validates them on write, and a duplicate id is
//     not merely untidy: it collides in the client's keyed {#each}, and the
//     cursor cannot page past a pair of entries it cannot tell apart. Repeats
//     get the same positional suffix an absent id gets.
//
// `sentinelBeforeID` says the caller synthesized beforeID rather than
// receiving it, which means "keep every entry at this instant" — see the
// comparison note inside.
func structuredTimelineEntries(item *models.Item, before time.Time, beforeID string, sentinelBeforeID bool) ([]models.TimelineEntry, []models.TimelineEntry) {
	if item == nil {
		return nil, nil
	}

	// Compare in the SAME space the SQL sources do: RFC3339 text, whole
	// seconds. The store formats the cursor with time.Format(time.RFC3339)
	// and compares it against the stored text column, so a Go-side comparison
	// on full-precision time.Time is a DIFFERENT predicate — a structured
	// entry carrying sub-second precision (a hand-written created_at, or the
	// item's own createdAt used as the undated fallback) could then sit on a
	// page boundary that the SQL sources resolve the other way, dropping or
	// repeating entries around it. Formatting both sides removes the seam
	// instead of trying to compensate for it. UTC, as the store does: a client
	// may send the cursor with an offset, and offset text does not sort with
	// UTC text.
	beforeText := before.UTC().Format(time.RFC3339)

	keep := func(at time.Time, id string) bool {
		atText := at.Format(time.RFC3339)
		if atText < beforeText {
			return true
		}
		if atText != beforeText {
			return false
		}
		// At the cursor instant the id decides. The sentinel is not a real
		// id: it exists so same-second entries are NOT dropped, and it
		// achieves that for UUIDs only because every lowercase-hex character
		// sorts below "g". Structured ids are `note-…` / `decision-…`, so
		// comparing against it would drop every note ("n" > "g") while
		// keeping every decision ("d" < "g") — an arbitrary split. Honour
		// what the sentinel MEANS rather than how it happens to sort.
		if sentinelBeforeID {
			return true
		}
		return beforeID != "" && id < beforeID
	}

	// Assign a stable, unique entry id: the entry's own id when it has one
	// and no earlier entry claimed it, otherwise a positional fallback.
	// Notes and decisions share this map — they land in one merged stream and
	// a collision ACROSS the two kinds breaks the client exactly as one
	// within a kind does.
	//
	// WHAT IS CLOSED, enumerated so the next reader does not have to re-derive
	// it (BUG-2783):
	//
	//   - structured raw vs structured raw ....... the `!usedIDs[raw]` guard
	//   - structured raw vs derived, same kind ... divert on the prefix
	//   - structured raw vs derived, cross kind .. models.StructuredEntryIDKey
	//   - derived vs derived ..................... equal only if raws are
	//   - structured vs a row id ................. divert on UUID shape
	//   - fallback vs anything ................... the `for usedIDs[id]` loop
	//
	// WHAT IS NOT, deliberately and with somewhere to read about it:
	//
	//   - the positional fallback encodes an ARRAY INDEX, so an entry with no
	//     usable id of its own could be renumbered by an insert or delete
	//     earlier in the blob, and the id is the cursor's tie-breaker. BUG-2788
	//     CLOSED this for every row this server writes: the append helpers and
	//     workspace import persist an id, and a startup backfill persisted one
	//     on every existing row, so nothing reaches the fallback except a blob
	//     that escaped both (see the POSITIONAL FALLBACK note in entryID).
	//   - a row id that is not a UUID is outside what the shape test diverts,
	//     and two rows in DIFFERENT tables are not deduped against each other
	//     at all. Both are properties of the writers rather than of this
	//     function, both are unreachable through any current write or import
	//     path, and neither can be detected here without the row lookup this
	//     design exists to avoid. See models.StructuredEntryIDKey.
	usedIDs := make(map[string]bool, len(item.ImplementationNotes)+len(item.DecisionLog))
	entryID := func(raw, prefix string, i int) string {
		// The kept / diverted-to-derived / unusable decision is
		// models.StructuredEntryIDKey, shared with the persisted-id repair
		// (BUG-2788) so the two cannot disagree about which entries need an id.
		if key, usable := models.StructuredEntryIDKey(raw, prefix); usable && !usedIDs[key] {
			usedIDs[key] = true
			return key
		}
		// POSITIONAL FALLBACK. Since BUG-2788 every write path persists a
		// usable, unique id (the append helpers and workspace import repair
		// the blob, and a startup backfill repaired every existing row), so
		// this is unreachable by construction for anything written through
		// this server. It stays as the defence for a blob that escaped, e.g.
		// one written by a server older than the backfill after it ran.
		id := fmt.Sprintf("%s-idx-%d", prefix, i)
		for usedIDs[id] {
			id += "x"
		}
		usedIDs[id] = true
		return id
	}

	// Parse an entry timestamp, falling back to the item's own creation
	// instant when it is absent or malformed, and TRUNCATE to whole seconds.
	//
	// Truncation is not cosmetic. The SQL sources store and compare
	// second-precision RFC3339 text, so a structured entry that kept
	// sub-second precision would be in a different space than every other
	// entry in the merged stream, in three places at once: the sort would
	// interleave it against same-second rows by a component they do not have;
	// the client echoes the last entry's created_at back as the next cursor,
	// where the store formats it down to the second and would then EXCLUDE
	// same-second rows that were still owed; and the filter's own comparison
	// would disagree with the SQL one. Landing the entry in the shared space
	// at the point it is built fixes all three at once — filtering in the
	// formatted space alone (which is what the first pass at this did) leaves
	// the sort and the emitted cursor wrong.
	stamp := func(raw string) time.Time {
		parsed := item.CreatedAt
		if raw != "" {
			if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
				parsed = t
			} else if t, err := time.Parse(time.RFC3339, raw); err == nil {
				parsed = t
			}
		}
		return parsed.UTC().Truncate(time.Second)
	}

	var notes []models.TimelineEntry
	for i := range item.ImplementationNotes {
		n := item.ImplementationNotes[i]
		id := entryID(n.ID, "note", i)
		at := stamp(n.CreatedAt)
		if !keep(at, id) {
			continue
		}
		notes = append(notes, models.TimelineEntry{
			ID:        id,
			Kind:      "note",
			CreatedAt: at,
			Actor:     n.CreatedBy,
			Source:    "structured",
			Note:      &item.ImplementationNotes[i],
		})
	}

	var decisions []models.TimelineEntry
	for i := range item.DecisionLog {
		d := item.DecisionLog[i]
		id := entryID(d.ID, "decision", i)
		at := stamp(d.CreatedAt)
		if !keep(at, id) {
			continue
		}
		decisions = append(decisions, models.TimelineEntry{
			ID:        id,
			Kind:      "decision",
			CreatedAt: at,
			Actor:     d.CreatedBy,
			Source:    "structured",
			Decision:  &item.DecisionLog[i],
		})
	}

	return notes, decisions
}

// buildTimeline merges comments, activities, versions, implementation notes,
// and decision-log entries into a single chronological stream, applying
// deduplication and collapsing logic. Replies to a comment in cutParents are
// emitted as top-level entries. It resets comments' Replies, so it can be
// called again on the same slices; entries from an earlier call are then stale.
func buildTimeline(comments []models.Comment, activities []models.Activity, versions []models.Version, notes, decisions []models.TimelineEntry, cutParents map[string]bool) []models.TimelineEntry {
	// Activities the fetched comments link to, skipped below. This is NOT the
	// mechanism that keeps a comment-linked activity off the timeline —
	// ListDocumentActivityBeforeTime excludes those at the query, which is
	// the only place the check is exact: comments and activities arrive
	// through separately bounded windows, and a guard built from the
	// comments in hand cannot see an activity whose comment fell outside the
	// comment window (TASK-2760). What this set covers is the
	// read skew between the two queries: the sources are read at separate
	// instants with no shared snapshot (see TimelineEntry's doc), so a
	// comment fetched here and hard-deleted before the activity query runs
	// leaves its activity eligible again while the stale comment is still in
	// memory, and both would render once. Two guards, two
	// distinct failure modes; neither substitutes for the other. The same
	// skew runs the other way too: a comment created between the two reads
	// is in neither — its activity is excluded by the query, and the comment
	// missed the earlier read. Before the exclusion that
	// window showed a ghost "commented" card with no comment behind it; now
	// it shows nothing, and the next fetch (or the comment.created SSE
	// event) is consistent. Neither guard can close a gap that lives between
	// two reads with no shared snapshot; TimelineEntry's doc states the
	// class.
	//
	// Like the query, it spares an "updated" row that records a change: the
	// comment card does not render it (PLAN-2348 checkpoint 2, defect 5).
	commentActivityIDs := make(map[string]bool)
	for _, c := range comments {
		if c.ActivityID != "" {
			commentActivityIDs[c.ActivityID] = true
		}
	}

	var entries []models.TimelineEntry

	// Add comment entries (only top-level; replies are nested under parents).
	commentsByID := make(map[string]*models.Comment, len(comments))
	for i := range comments {
		comments[i].Replies = nil
		commentsByID[comments[i].ID] = &comments[i]
	}
	for i := range comments {
		c := comments[i]
		// Nest a reply only under a parent this page returns. If the parent was
		// not fetched, or is cut from the page, the reply is a top-level entry
		// so it doesn't silently vanish.
		if c.ParentID != "" {
			if parent, ok := commentsByID[c.ParentID]; ok && !cutParents[c.ParentID] {
				// An answer to a reply goes under the same top-level entry as
				// the reply: clients draw one level of replies. The hop bound
				// only guards against a cycle in stored parents.
				for hops := 0; hops < len(comments) && parent.ParentID != ""; hops++ {
					up, ok := commentsByID[parent.ParentID]
					if !ok || cutParents[parent.ParentID] {
						break
					}
					parent = up
				}
				parent.Replies = append(parent.Replies, c)
				continue
			}
			// Parent not on this page — fall through and add as top-level.
		}
		entry := models.TimelineEntry{
			ID:        c.ID,
			Kind:      "comment",
			CreatedAt: c.CreatedAt,
			Actor:     c.CreatedBy,
			ActorName: c.Author,
			// Derived from the nested comment (see TimelineEntry.AgentName);
			// the store's join is the only writer of the value being copied.
			AgentName: c.AgentName,
			// A comment an update carried links to the update's activity; one
			// written on its own links to its own "commented" row (BUG-3437).
			CommentOnUpdate: c.LinkedActivityAction != "" && c.LinkedActivityAction != "commented",
			Source:          c.Source,
			Comment:         &comments[i],
		}
		entries = append(entries, entry)
	}

	// Add activity entries, skipping activities a fetched comment links to
	// (the read-skew guard described at the top of the function) and
	// "updated" rows that say nothing a version does not.
	for i := range activities {
		a := activities[i]

		// Skip "read" and "searched" actions — not useful in item timeline.
		if a.Action == "read" || a.Action == "searched" {
			continue
		}

		changed := a.Action == "updated" && activityChangesText(a.Metadata) != ""
		if commentActivityIDs[a.ID] && !changed {
			continue
		}

		// An "updated" row renders when it carries anything beyond
		// attribution, and never otherwise. This replaces two skips: "a
		// version shares its second", which also dropped every FIELD change
		// sent in the same request as a body edit (PLAN-2348 checkpoint 2,
		// defect 5), and "the metadata is empty". A row that says nothing is
		// what a body edit leaves — no metadata for a human, only the agent's
		// name for an agent — and the version card is that edit's record. Base
		// showed an agent's such row as an empty card whenever its version
		// fell in a different second, so whether it rendered depended on a
		// clock boundary (PLAN-2348 checkpoint 8).
		if a.Action == "updated" && !activityRecordsMore(a.Metadata) {
			continue
		}

		entry := models.TimelineEntry{
			ID:        a.ID,
			Kind:      "activity",
			CreatedAt: a.CreatedAt,
			Actor:     a.Actor,
			ActorName: a.ActorName,
			Source:    a.Source,
			Activity:  &activities[i],
		}
		entries = append(entries, entry)
	}

	// Add version entries.
	for i := range versions {
		v := versions[i]
		entry := models.TimelineEntry{
			ID:        v.ID,
			Kind:      "version",
			CreatedAt: v.CreatedAt,
			Actor:     v.CreatedBy,
			Source:    v.Source,
			Version:   &versions[i],
		}
		entries = append(entries, entry)
	}

	// Add the structured kinds. They are already TimelineEntry-shaped and
	// cursor-filtered; the sort below is what places them in the stream.
	entries = append(entries, notes...)
	entries = append(entries, decisions...)

	// Sort chronologically (newest first), with ID as tie-breaker for same-second entries.
	// This must match the SQL ORDER BY (created_at DESC, id DESC) used by the cursor queries.
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].CreatedAt.Equal(entries[j].CreatedAt) {
			return entries[i].ID > entries[j].ID
		}
		return entries[i].CreatedAt.After(entries[j].CreatedAt)
	})

	return collapseAutosaveBursts(entries)
}

// markCutParents adds to cutParents every comment past `limit` that has nested
// replies, and reports whether it added any.
func markCutParents(entries []models.TimelineEntry, limit int, cutParents map[string]bool) bool {
	marked := false
	for i := limit; i < len(entries); i++ {
		if c := entries[i].Comment; c != nil && len(c.Replies) > 0 {
			cutParents[c.ID] = true
			marked = true
		}
	}
	return marked
}

// autosaveBurstWindow is how close two collab-snapshot versions must be (with no
// other event between them) to collapse into a single timeline entry. The web
// editor flushes a collab-snapshot every ~5s while a user types, so without this
// every editing session litters the item timeline with near-identical "Content
// updated" cards (BUG-1612). We keep the newest snapshot of each burst as the
// restore point and drop the rest.
const autosaveBurstWindow = 10 * time.Minute

// isAutosaveVersion reports whether an entry is a collab-snapshot version row
// (the web editor's 5s auto-flush). These are the only versions we collapse —
// manual web/CLI/skill saves stay individual.
func isAutosaveVersion(e models.TimelineEntry) bool {
	return e.Kind == "version" && e.Version != nil && e.Version.Source == "collab-snapshot"
}

// collapseAutosaveBursts walks the newest-first entries and drops a
// collab-snapshot version when the previous kept entry is also a collab-snapshot
// version by the same writer within autosaveBurstWindow — i.e. an uninterrupted
// burst of one person's autosaves collapses to its newest row. Any non-autosave
// entry between two autosaves breaks the run, so each distinct editing session
// still leaves one restore point.
//
// The kept row carries an AutosaveRun describing the rows it stands for
// (PLAN-2348 U3), so the History tab can say "4 autosaves by Alice · 1:02–1:14"
// and diff the whole run. A lone autosave carries none. The run is keyed on
// the writer too: two people's autosaves are two runs, because the History
// card names one person.
func collapseAutosaveBursts(entries []models.TimelineEntry) []models.TimelineEntry {
	if len(entries) == 0 {
		return entries
	}
	kept := entries[:0:0]
	var lastAutosaveAt time.Time
	runHead := -1 // index in kept of the current run's newest row
	for _, e := range entries {
		if isAutosaveVersion(e) {
			// An imported row never folds into a native one or back (BUG-3379):
			// both often have no user id, and the run keeps only its head's
			// provenance.
			if runHead >= 0 && kept[runHead].Version.UserID == e.Version.UserID &&
				kept[runHead].Version.Imported == e.Version.Imported &&
				lastAutosaveAt.Sub(e.CreatedAt) <= autosaveBurstWindow {
				// Same burst as the autosave we already kept — fold this older one in.
				lastAutosaveAt = e.CreatedAt
				foldAutosave(&kept[runHead], e)
				continue
			}
			lastAutosaveAt = e.CreatedAt
			kept = append(kept, e)
			runHead = len(kept) - 1
			continue
		}
		// A non-autosave event ends the current burst.
		lastAutosaveAt = time.Time{}
		runHead = -1
		kept = append(kept, e)
	}
	return kept
}

// foldAutosave records an older collab-snapshot row into the run its newer
// neighbour heads.
func foldAutosave(head *models.TimelineEntry, older models.TimelineEntry) {
	if head.AutosaveRun == nil {
		head.AutosaveRun = &models.AutosaveRun{
			Count:           1,
			FirstAt:         head.CreatedAt,
			OldestVersionID: head.Version.ID,
			LinesAdded:      copyIntPtr(head.Version.LinesAdded),
			LinesRemoved:    copyIntPtr(head.Version.LinesRemoved),
		}
	}
	run := head.AutosaveRun
	run.Count++
	run.FirstAt = older.CreatedAt
	run.OldestVersionID = older.Version.ID
	run.LinesAdded = sumKnown(run.LinesAdded, older.Version.LinesAdded)
	run.LinesRemoved = sumKnown(run.LinesRemoved, older.Version.LinesRemoved)
}

func copyIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// sumKnown adds b to a, and is nil once either side is unknown: a sum over a
// run with an uncounted row would understate the run.
func sumKnown(a, b *int) *int {
	if a == nil || b == nil {
		return nil
	}
	v := *a + *b
	return &v
}

// exhaustedWindowCursor returns the position the next timeline page must start
// strictly before, when the merged page fit inside `limit` but at least one
// source filled its over-fetch window.
//
// WHICH tail is the subtle part. A source that returned fewer than `perSource`
// rows is EXHAUSTED — there is nothing older than its tail to come back for —
// so it puts no constraint on the cursor. A source that filled its window has
// unexamined rows strictly older than its own tail. Resuming at the NEWEST
// such tail therefore skips nothing: every full source is picked up exactly
// where it stopped, and the sources whose tails are older simply get rows
// re-examined that this page already rendered. Choosing the oldest tail
// instead would step over the newer source's unexamined rows and lose them
// permanently, which is the failure this cursor exists to prevent — repeats
// are absorbed by the client's dedup-by-id, gaps are not recoverable.
//
// Progress is guaranteed because every candidate is a row this page FETCHED,
// and the store's cursor predicate is strict: any tail is strictly older than
// the cursor that produced it, so the next request cannot re-ask this one.
//
// The structured kinds (notes, decisions) are deliberately absent: they live
// in the item's fields blob, are filtered by the same cursor predicate, and
// arrive complete rather than windowed — there is never an unexamined
// remainder of them to page toward.
func exhaustedWindowCursor(
	comments []models.Comment,
	activities []models.Activity,
	versions []models.Version,
	perSource int,
) (time.Time, string, bool) {
	var at time.Time
	var id string
	found := false

	consider := func(t time.Time, rowID string, full bool) {
		if !full {
			return
		}
		if !found || t.After(at) || (t.Equal(at) && rowID > id) {
			at, id, found = t, rowID, true
		}
	}

	if n := len(comments); n > 0 {
		consider(comments[n-1].CreatedAt, comments[n-1].ID, n >= perSource)
	}
	if n := len(activities); n > 0 {
		consider(activities[n-1].CreatedAt, activities[n-1].ID, n >= perSource)
	}
	if n := len(versions); n > 0 {
		consider(versions[n-1].CreatedAt, versions[n-1].ID, n >= perSource)
	}

	return at, id, found
}

// validCursorID reports whether a caller-supplied `before_id` can be bound
// into the cursor predicate at all.
//
// The rule is derived from what the database refuses rather than from what
// an id "should" look like. (It said "exactly what the DATABASE rejects"
// until BUG-2782 checked that claim and found it too strong: Postgres
// refuses INVALID UTF-8 under a UTF8 database encoding but accepts it under
// SQL_ASCII — while refusing a NUL under both, a split BUG-2784 measured
// and bindableText's comment tabulates — and SQLite's bind_text accepts
// arbitrary bytes outright. The
// rule here is unchanged and still right — it is the stricter reading,
// applied so the two backends stop disagreeing — only the sentence was
// wrong. See ValidatePath in middleware_request_text.go, which inherited
// both the rule and the overstatement; bindableText there is this same
// predicate, and BUG-2784 gave it a second caller over the query string.)
// Postgres refuses a text parameter that is not valid UTF-8 when the
// DATABASE encoding is UTF8, and refuses an embedded NUL under every
// encoding tested (SQLSTATE 22021 / 22P05); bindableText's comment carries
// the measurements and is explicit about how far they generalise. pgx
// surfaces either as a query error.
//
// STILL LIVE, despite BUG-2784's transport rule subsuming the query-string
// caller above. Two of this function's three call sites (see entryID's loop
// below) apply it to a structured entry's raw id read from the ITEM'S OWN
// FIELDS BLOB. That blob is not beyond a client's reach — a request BODY
// writes it, and BUG-2803 is exactly that: an escaped NUL through a JSON
// body reaching the store. What it is beyond is the reach of THIS
// middleware, which validates the request path and query string and never
// looks at a body; and the blob is also filled from the database and from
// imported artifacts, which no request-level rule sees at all. Only the
// `before_id` caller is preempted. Deleting this function on the
// strength of that one caller would silently unguard the other two.
//
// What follows is the PRE-BUG-2774 behaviour this guard exists to prevent,
// not what the endpoint does now — the caller above rejects such a cursor
// with a 400 before any query runs. Unguarded, that query error became a
// 500 on Postgres, which an operator's alerting read as the server breaking
// when a client had merely sent a bad cursor; on SQLite the same request
// matched nothing and returned 200. A dialect divergence in the failure
// mode, from one line of unvalidated input. Same failure the BUG-1086
// comment above records, whose fix covered the sentinel this handler
// synthesizes and not the value a caller supplies.
//
// DELIBERATELY NO LENGTH BOUND. The obvious cap is the one thing here that
// could reject a LEGITIMATE cursor: the structured kinds' ids come from the
// item's own fields blob (see entryID below), nothing validates them on
// write, and an imported artifact may carry any string. Real ids are far
// shorter — a UUID is 36 bytes, `note-<nanos>` about 24 — but "far shorter
// than any cap I would pick" is not a guarantee, and the cost of an over-long
// one is a single indexed comparison against a parameter the URL length limit
// already bounds. A bound that can only fire on a valid id is not protection.
func validCursorID(v string) bool {
	return utf8.ValidString(v) && !strings.ContainsRune(v, 0)
}

// activityRecordsMore reports whether an activity's metadata carries anything
// beyond attribution (the "agent" key agentMeta adds): a change list, a bulk
// op, dropped fields. Metadata that does not parse counts as carrying
// something, so an unreadable row is shown rather than silently dropped.
func activityRecordsMore(metadata string) bool {
	if metadata == "" || metadata == "{}" {
		return false
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(metadata), &m); err != nil {
		return true
	}
	for k, v := range m {
		// body_edited (PLAN-2348 U2) marks a body edit the version throttle
		// wrote no row for. It counts: the History tab (U3) renders it as
		// "edited the body", grouped into the nearest version's event, so a
		// row carrying only the marker is the record of that edit.
		if k == "agent" || activityBookkeepingKeys[k] {
			continue
		}
		if s := strings.TrimSpace(string(v)); s != `""` && s != "null" {
			return true
		}
	}
	return false
}

// activityBookkeepingKeys are metadata keys that record WHERE a write sits,
// not WHAT it changed (PLAN-3578): the seq chain a rebased patch reports
// from, and a patch's id. A row carrying only these has nothing to show; the
// version card is the body edit's record.
var activityBookkeepingKeys = map[string]bool{
	store.ActivityMetaSeq:        true,
	store.ActivityMetaPrevSeq:    true,
	store.ActivityMetaVersionID:  true,
	store.ActivitySeqChainBroken: true,
	"patch_id":                   true,
	"patch_edits":                true,
	"patch_rebased_from_seq":     true,
	"patch_undo_of":              true,
}

// activityChangesText returns the "changes" string an activity's metadata
// carries, or "" when it has none or the metadata does not parse.
func activityChangesText(metadata string) string {
	var m struct {
		Changes string `json:"changes"`
	}
	if err := json.Unmarshal([]byte(metadata), &m); err != nil {
		return ""
	}
	return strings.TrimSpace(m.Changes)
}
