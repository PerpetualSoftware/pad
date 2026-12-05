package server

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/PerpetualSoftware/pad/internal/attachments"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

// storageInfoTTL is the cache lifetime for workspace storage usage
// summaries. Settings → Storage hits the endpoint on every page load,
// and other surfaces (admin user-detail, soon dashboard widgets) can
// poll it too — caching for a short window collapses repeated SUMs +
// owner lookups to a single DB round-trip per workspace.
//
// 30s is short enough that a freshly uploaded file appears in the bar
// within one refresh cycle even without explicit invalidation, and
// long enough to absorb a burst of reloads from the same client.
const storageInfoTTL = 30 * time.Second

// storageInfoCache memoizes WorkspaceStorageInfo results keyed by
// workspace ID. Invalidation is implicit via TTL expiry rather than
// coupling the upload/delete paths to a cache invalidation callback —
// the eventual-consistency window is bounded by storageInfoTTL.
type storageInfoCache struct {
	mu      sync.RWMutex
	entries map[string]storageInfoCacheEntry
	ttl     time.Duration
	now     func() time.Time // injected for tests; nil falls back to time.Now
}

type storageInfoCacheEntry struct {
	info      *store.WorkspaceStorageInfo
	expiresAt time.Time
}

func newStorageInfoCache(ttl time.Duration) *storageInfoCache {
	return &storageInfoCache{
		entries: make(map[string]storageInfoCacheEntry),
		ttl:     ttl,
	}
}

func (c *storageInfoCache) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// get returns a cached entry if present and unexpired. A nil result
// means the caller must recompute and call set.
func (c *storageInfoCache) get(workspaceID string) *store.WorkspaceStorageInfo {
	c.mu.RLock()
	defer c.mu.RUnlock()
	e, ok := c.entries[workspaceID]
	if !ok {
		return nil
	}
	if c.clock().After(e.expiresAt) {
		return nil
	}
	// Defensive copy: callers may mutate the returned pointer (e.g.
	// admin-only fields stripped before write). Without this, a single
	// admin-stripped read could poison the cache for non-admin readers.
	cp := *e.info
	return &cp
}

func (c *storageInfoCache) set(workspaceID string, info *store.WorkspaceStorageInfo) {
	if info == nil {
		return
	}
	cp := *info
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[workspaceID] = storageInfoCacheEntry{
		info:      &cp,
		expiresAt: c.clock().Add(c.ttl),
	}
}

// invalidate clears the cached entry for a workspace. Call after any
// mutation that changes used_bytes (uploads, deletes, transforms) so
// the next GET sees the fresh value without waiting for TTL expiry.
func (c *storageInfoCache) invalidate(workspaceID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, workspaceID)
}

// handleGetWorkspaceStorageUsage returns the consolidated quota summary
// for the workspace: used bytes, effective limit, the owner's plan,
// and whether a per-user override is configured.
//
// GET /api/v1/workspaces/{ws}/storage/usage
//
// Auth: viewer+. RequireWorkspaceAccess admits item-grant guests
// with workspaceRole=="guest", who shouldn't see workspace-wide
// quota numbers — requireMinRole("viewer") is the explicit gate that
// matches the activity / members / versions read endpoints.
//
// Response: {used_bytes, limit_bytes, plan, override_active}.
//
// limit_bytes == -1 means unlimited (pro / self-hosted plans, or
// workspaces with no owner). The Settings → Storage UI uses this to
// decide whether to render a usage bar (capped) or a counter
// ("3.2 GB used") with no maximum.
func (s *Server) handleGetWorkspaceStorageUsage(w http.ResponseWriter, r *http.Request) {
	if !requireMinRole(w, r, "viewer") {
		return
	}
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	if cached := s.storageInfoCache.get(workspaceID); cached != nil {
		writeJSON(w, http.StatusOK, cached)
		return
	}

	info, err := s.store.WorkspaceStorageInfo(workspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	s.storageInfoCache.set(workspaceID, info)
	writeJSON(w, http.StatusOK, info)
}

// handleListWorkspaceAttachments returns a paginated list of original
// (non-derived) attachments in the workspace. Supports filter +
// sort + pagination via query string:
//
//	GET /api/v1/workspaces/{ws}/attachments
//	    ?category=image|video|audio|document|text|archive|other
//	    &item=attached|unattached
//	    &item_id=<uuid>
//	    &collection=<collection_id>
//	    &sort=size|size_desc|filename|filename_desc|created_at|created_at_desc
//	    &limit=<1..200>
//	    &offset=<n>
//
// Unknown values are silently ignored — the server defaults
// (`created_at_desc`, limit 50, offset 0, no filters) take over.
//
// `item_id` (UUID of a specific parent item) is mutually exclusive
// with `item=unattached`; combining the two yields an empty result
// set. The CLI's `pad attachment list --item REF` resolves the ref
// to a UUID client-side and passes it here.
//
// Auth: viewer+. Same gate as storage/usage — workspace-wide
// attachment metadata leaks the same surface area.
//
// Response: {attachments: [...], total: N, limit, offset}.
func (s *Server) handleListWorkspaceAttachments(w http.ResponseWriter, r *http.Request) {
	if !requireMinRole(w, r, "viewer") {
		return
	}
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	filters := attachmentListFilters(r)

	// Enforce per-user collection + item-level access control. Mirrors
	// the (fullCollIDs, grantedItemIDs) tuple used by handlers_search /
	// handlers_activity for cross-collection lists. nil/nil from
	// guestResourceFilter means admin or full-access member — no
	// restriction. Otherwise a restricted user's view is the union of
	// their member-access collections + any item-level grants.
	fullCollIDs, grantedItemIDs, err := s.guestResourceFilter(r, workspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	restricted := fullCollIDs != nil || grantedItemIDs != nil
	if restricted {
		filters.Restricted = true
		filters.FullCollectionIDs = fullCollIDs
		filters.GrantedItemIDs = grantedItemIDs
		// Restricted users never see orphans (item_id IS NULL) — the
		// store filter already excludes them, so the Unattached
		// filter would always yield zero rows. Short-circuit so the
		// UI sees an immediate empty page rather than firing the SQL.
		if filters.Unattached {
			writeJSON(w, http.StatusOK, map[string]any{
				"attachments": []store.AttachmentListItem{},
				"total":       0,
				"limit":       effectiveLimit(filters.Limit),
				"offset":      effectiveOffset(filters.Offset),
			})
			return
		}
	}

	rows, total, err := s.store.WorkspaceAttachments(workspaceID, filters)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if rows == nil {
		// Marshal `[]` rather than `null` so the UI can iterate
		// without a falsy-check guard on every render.
		rows = []store.AttachmentListItem{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"attachments": rows,
		"total":       total,
		"limit":       effectiveLimit(filters.Limit),
		"offset":      effectiveOffset(filters.Offset),
	})
}

func attachmentListFilters(r *http.Request) store.AttachmentListFilters {
	q := r.URL.Query()
	filters := store.AttachmentListFilters{
		MimeCategory: strings.ToLower(strings.TrimSpace(q.Get("category"))),
		CollectionID: strings.TrimSpace(q.Get("collection")),
		ItemID:       strings.TrimSpace(q.Get("item_id")),
		Sort:         strings.ToLower(strings.TrimSpace(q.Get("sort"))),
	}
	switch strings.ToLower(strings.TrimSpace(q.Get("item"))) {
	case "attached":
		filters.Attached = true
	case "unattached":
		filters.Unattached = true
	}
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			filters.Limit = n
		}
	}
	if v := q.Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			filters.Offset = n
		}
	}

	return filters
}

// effectiveLimit / effectiveOffset mirror the store-side defaults so
// the response carries the canonical values the handler used. Useful
// to the UI when the request omitted them.
func effectiveLimit(n int) int {
	if n <= 0 {
		return 50
	}
	if n > 200 {
		return 200
	}
	return n
}

func effectiveOffset(n int) int {
	if n < 0 {
		return 0
	}
	return n
}

// handleDeleteWorkspaceAttachment soft-deletes an attachment by ID.
// Tombstones the row + every thumbnail variant; the orphan GC reclaims
// the on-disk blob after the grace period (TASK-886).
//
//	DELETE /api/v1/workspaces/{ws}/attachments/{attachmentID}
//
// Auth: per-attachment, not a flat role gate (PLAN-2382 / TASK-2384).
// An ITEM-BOUND attachment requires edit permission on its parent item —
// workspace editor+, or a viewer/guest holding an item- or
// collection-level edit grant, matching what upload already allows
// (BUG-1661) and what the item-detail UI offers. An ORPHAN attachment has
// no item to authorize against and keeps the flat editor+ gate. Either
// way delete is destructive (the bytes go away after GC), so a plain
// view-only member still can't remove what others uploaded.
//
// Cross-workspace requests get 404 (not 403) to avoid leaking which
// IDs exist in other workspaces. Same pattern as the download
// handler.
//
// Returns 204 on success. The storage-usage cache is invalidated
// eagerly so the bar drops within a refresh cycle.
func (s *Server) handleDeleteWorkspaceAttachment(w http.ResponseWriter, r *http.Request) {
	// NOTE: deliberately no top-level requireMinRole("editor") here.
	// Authorization is decided per-attachment below, because the surfaces
	// that offer delete (the item-detail attachment strip) gate their
	// affordance on grant-aware edit permission — a viewer holding an
	// item- or collection-level `edit` grant can edit the item and upload
	// attachments to it (BUG-1661), so they must be able to delete them
	// too. A flat role gate here would render the control and 403 the
	// click. Item-bound attachments go through requireEditPermission;
	// orphans keep the flat editor-role gate (PLAN-2382 DR-4).
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "attachmentID")
	if id == "" {
		writeError(w, http.StatusBadRequest, "missing_id", "Attachment ID required")
		return
	}

	att, err := s.store.GetAttachment(id)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if att == nil || att.WorkspaceID != workspaceID || att.DeletedAt != nil {
		writeAttachmentNotFound(w)
		return
	}
	if !s.authorizeAttachmentWrite(w, r, workspaceID, att) {
		return
	}

	// Refuse to delete derived (thumbnail) rows directly — they're
	// auto-managed and deleting the original cascades. A direct delete
	// here would leave the original without thumbnails until a future
	// "regenerate" job runs.
	//
	// Deliberately AFTER authorization, not before. This 400 is
	// reachable only for a row that exists and is live, so emitting it
	// ahead of the gates let a caller distinguish a guessed live
	// thumbnail id (400) from an absent, foreign, or deleted one (the
	// shared 404) — and hidden-parent and restricted callers got the 400
	// too. Same existence oracle as the read and orphan paths; the
	// classification is a usage error, so it may only be reported to
	// someone already authorized to act on the row.
	if att.ParentID != nil {
		writeError(w, http.StatusBadRequest, "derived_attachment",
			"Cannot delete a thumbnail directly — delete the original.")
		return
	}

	if err := s.store.SoftDeleteAttachment(workspaceID, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeAttachmentNotFound(w)
			return
		}
		writeInternalError(w, err)
		return
	}

	s.storageInfoCache.invalidate(workspaceID)

	w.WriteHeader(http.StatusNoContent)
}

type attachmentWriteVerdict uint8

const (
	attachmentWriteAllow attachmentWriteVerdict = iota
	attachmentWriteHidden
	attachmentWriteNeedsEdit
	attachmentWriteNeedsEditorRole
)

// decideAttachmentWrite is the authorization ladder shared by attachment
// delete and restore, after the caller has loaded the row and checked that it
// belongs to workspaceID, and by the deleted-attachments list, which reports
// the verdict as can_restore instead of writing a refusal. The doors must
// answer every caller identically, so they share this one copy; only the
// tombstone check before it differs: delete refuses a tombstone, restore
// accepts one. authorizeAttachmentWrite turns a verdict into the refusal bytes.
func (s *Server) decideAttachmentWrite(r *http.Request, workspaceID string, att *models.Attachment) (attachmentWriteVerdict, *models.Item, error) {
	// includeArchived=true here, and NOWHERE else: the storage list
	// intentionally surfaces attachments whose parent item is soft-deleted
	// — they're still consuming quota and the user needs a path to delete
	// the blob. The collection_id stays set after a soft delete, so the
	// visibility predicate still works. The read and transform paths pass
	// false, where an archived parent means "refuse" (DR-13).
	item, outcome, err := s.resolveAttachmentParentItem(att, true)
	if err != nil {
		return attachmentWriteHidden, nil, err
	}
	switch outcome {
	case attachmentParentOK:
		// checkItemVisible (the predicate), not requireItemVisible: the
		// latter writes its own "Item not found" body, which would make an
		// invisible parent distinguishable from a missing attachment — the
		// existence oracle the read and transform paths closed by funnelling
		// every denial through writeAttachmentNotFound.
		visible, err := s.checkItemVisible(workspaceID, item, currentUser(r), workspaceRole(r), isBearerAuth(r))
		if err != nil {
			return attachmentWriteHidden, item, err
		}
		if !visible {
			return attachmentWriteHidden, item, nil
		}
		// Edit permission on the PARENT ITEM, checked strictly AFTER
		// visibility: an attachment on an item the caller can't see must
		// keep returning 404 (non-disclosure), not the 403 a failed edit
		// check emits. These two checks are requireEditPermission's, split
		// out so the list can report them without writing.
		if !appWriteAllows(r, item.CollectionID) {
			return attachmentWriteNeedsEdit, item, nil
		}
		editable, err := s.canEditInCollection(r, workspaceID, item.ID, item.CollectionID)
		if err != nil {
			return attachmentWriteHidden, item, err
		}
		if !editable {
			return attachmentWriteNeedsEdit, item, nil
		}
	case attachmentParentOrphan:
		// Orphan attachments carry no item context to authorize against,
		// so they keep the flat workspace editor-role gate, but the
		// full-access check comes FIRST (PLAN-2382 DR-4). Getting the order
		// backwards is a live oracle: the role refusal is a 403 reachable
		// only once the row has been loaded, so a restricted caller who
		// guesses an orphan's UUID would get 403 where a bad UUID gets 404.
		// attachmentCallerIsRestricted's contract requires it AHEAD of any
		// role gate that would answer 403.
		restricted, err := s.attachmentCallerIsRestricted(r, workspaceID)
		if err != nil {
			return attachmentWriteHidden, nil, err
		}
		if restricted {
			return attachmentWriteHidden, nil, nil
		}
		if !requireRole(r, "editor") {
			return attachmentWriteNeedsEditorRole, nil, nil
		}
	default: // Gone (hard-deleted out from under us), Foreign
		// Foreign matters even with includeArchived: a row in workspace A
		// can carry an item id belonging to workspace B (the upload handler
		// authorizes against a workspace-scoped ResolveItem but stores the
		// raw value), and neither downstream check catches it:
		// checkItemVisible admits any collection id for an unrestricted
		// caller, and ResolveUserPermission matches item grants by item_id
		// alone with no workspace scoping (store/grants.go). Without this,
		// an edit grant on a foreign item would authorize acting on an
		// attachment in THIS workspace.
		return attachmentWriteHidden, nil, nil
	}
	return attachmentWriteAllow, item, nil
}

// authorizeAttachmentWrite preserves the refusal bytes used by both write doors.
func (s *Server) authorizeAttachmentWrite(w http.ResponseWriter, r *http.Request, workspaceID string, att *models.Attachment) bool {
	verdict, item, err := s.decideAttachmentWrite(r, workspaceID, att)
	if err != nil {
		writeInternalError(w, err)
		return false
	}
	switch verdict {
	case attachmentWriteAllow:
		return true
	case attachmentWriteNeedsEdit:
		s.writeEditRefusal(w, r, item.CollectionID)
	case attachmentWriteNeedsEditorRole:
		writeForbidden(w, "forbidden", "Insufficient permissions", roleGateReason(r))
	default:
		writeAttachmentNotFound(w)
	}
	return false
}

// attachmentRestoreWindow is how long after a delete a restore is promised to
// succeed: the configured GC grace minus orphanGCRefStaleWindow, so a restore
// admitted near the end of the window still lands well before the sweep may
// claim the row, whatever the skew between this node's clock and the
// sweeper's. The grace is floored at orphanGCRefStaleWindow, so the window is
// never negative.
func (s *Server) attachmentRestoreWindow() time.Duration {
	return s.orphanGCGraceConfigured() - orphanGCRefStaleWindow
}

// handleRestoreWorkspaceAttachment clears the tombstone on a deleted
// attachment and its thumbnail variants.
//
//	POST /api/v1/workspaces/{ws}/attachments/{attachmentID}/restore
//
// Authorization is delete's ladder, gate for gate (authorizeAttachmentWrite):
// whoever may delete an attachment may restore it, and every refusal reads
// exactly as delete's does. Unlike delete, a tombstoned row passes the first
// check, since it is restore's whole input.
//
// Answers, after the gates:
//   - 400 derived_attachment for a thumbnail row (after the gates, for the
//     reason delete gives).
//   - 200 with the row: restored, or already live (idempotent).
//   - 404 when the GC claimed the row in the meantime.
//   - 410 attachment_expired, with details.restore_window_seconds, for a
//     tombstone older than the restore window, whether or not GC has
//     reached it yet.
//   - 403 plan_limit_exceeded when the original no longer fits under the
//     storage limit; the row stays deleted.
func (s *Server) handleRestoreWorkspaceAttachment(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "attachmentID")
	if id == "" {
		writeError(w, http.StatusBadRequest, "missing_id", "Attachment ID required")
		return
	}

	att, err := s.store.GetAttachment(id)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if att == nil || att.WorkspaceID != workspaceID {
		writeAttachmentNotFound(w)
		return
	}
	if !s.authorizeAttachmentWrite(w, r, workspaceID, att) {
		return
	}
	if att.ParentID != nil {
		writeError(w, http.StatusBadRequest, "derived_attachment",
			"Cannot restore a thumbnail directly — restore the original.")
		return
	}

	window := s.attachmentRestoreWindow()
	restored, err := s.store.RestoreAttachment(workspaceID, id, time.Now().Add(-window), s.workspaceLimitMintOpts(r)...)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		writeAttachmentNotFound(w)
		return
	case errors.Is(err, store.ErrAttachmentRestoreExpired):
		writeError2(w, http.StatusGone, "attachment_expired",
			"This attachment was deleted too long ago to restore.",
			map[string]interface{}{"restore_window_seconds": int64(window / time.Second)})
		return
	case err != nil:
		if writeStorePlanLimitError(w, r, err, "") {
			return
		}
		writeInternalError(w, err)
		return
	}

	s.storageInfoCache.invalidate(workspaceID)

	// Restoring revives the variants still on record; any the GC already
	// reclaimed are derived again. deriveThumbnails skips the ones present.
	if att.DeletedAt != nil && s.imageProcessor != nil {
		if entry, ok := attachments.LookupMIME(restored.MimeType); ok && entry.Category == attachments.CategoryImage {
			original := restored.ID
			s.goAsync(func() { s.deriveThumbnails(original) })
		}
	}

	writeJSON(w, http.StatusOK, restored)
}
