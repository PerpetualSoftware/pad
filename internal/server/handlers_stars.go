package server

import (
	"database/sql"
	"net/http"
	"time"

	"github.com/PerpetualSoftware/pad/internal/events"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
	"github.com/go-chi/chi/v5"
)

// handleStarItem stars an item for the authenticated user (idempotent).
// POST /api/v1/workspaces/{slug}/items/{itemSlug}/star
func (s *Server) handleStarItem(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	itemSlug := chi.URLParam(r, "itemSlug")
	item, err := s.store.ResolveItem(workspaceID, itemSlug)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if item == nil {
		s.writeItemResolveError(w, r, workspaceID, itemSlug)
		return
	}

	if !s.requireItemVisible(w, r, workspaceID, item) {
		return
	}

	userID := currentUserID(r)
	if userID == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Authentication required")
		return
	}

	if err := s.store.StarItem(userID, item.ID); err != nil {
		writeInternalError(w, err)
		return
	}

	if s.events != nil {
		actor, source := actorFromRequest(r)
		s.publishActivityEvent(events.Event{
			Type:        events.ItemStarred,
			WorkspaceID: workspaceID,
			ItemID:      item.ID,
			Title:       item.Title,
			Collection:  item.CollectionSlug,
			Actor:       actor,
			ActorName:   actorNameFromRequest(r),
			Source:      source,
			UserID:      userID,
		})
	}

	// Return a structured success body so MCP clients consuming this
	// through HTTPHandlerDispatcher get a non-empty signal (BUG-1081).
	// Pre-fix this returned 204 No Content — RESTfully fine, but the
	// MCP transport surfaces empty bodies as empty tool results, which
	// gives agents no confirmation the operation landed. The shape
	// ({ref, starred}) matches BUG-989's original spec for these
	// actions and the broader "return enough info to be the next
	// source of truth" pattern that note/decide adopted.
	writeJSON(w, http.StatusOK, map[string]any{
		"ref":     item.Ref,
		"starred": true,
	})
}

// handleUnstarItem removes a star from an item for the authenticated user.
// DELETE /api/v1/workspaces/{slug}/items/{itemSlug}/star
func (s *Server) handleUnstarItem(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	itemSlug := chi.URLParam(r, "itemSlug")
	item, err := s.store.ResolveItem(workspaceID, itemSlug)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if item == nil {
		s.writeItemResolveError(w, r, workspaceID, itemSlug)
		return
	}

	if !s.requireItemVisible(w, r, workspaceID, item) {
		return
	}

	userID := currentUserID(r)
	if userID == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Authentication required")
		return
	}

	if err := s.store.UnstarItem(userID, item.ID); err != nil {
		if err == sql.ErrNoRows {
			writeError(w, http.StatusNotFound, "not_found", "Item is not starred")
			return
		}
		writeInternalError(w, err)
		return
	}

	if s.events != nil {
		actor, source := actorFromRequest(r)
		s.publishActivityEvent(events.Event{
			Type:        events.ItemUnstarred,
			WorkspaceID: workspaceID,
			ItemID:      item.ID,
			Title:       item.Title,
			Collection:  item.CollectionSlug,
			Actor:       actor,
			ActorName:   actorNameFromRequest(r),
			Source:      source,
			UserID:      userID,
		})
	}

	// Same structured-body pattern as handleStarItem — see BUG-1081
	// rationale there.
	writeJSON(w, http.StatusOK, map[string]any{
		"ref":     item.Ref,
		"starred": false,
	})
}

// handleListStarredItems returns one bounded page of the authenticated user's starred items in a workspace (BUG-3790).
// GET /api/v1/workspaces/{slug}/starred
// Query params:
//   - include_terminal=true — include items in terminal statuses (default: false)
//   - summary=true — leave out each item's content (TASK-2231). The web
//     client's starred store wants only the ids, in star order, and the page
//     renders cards from the local index; the bodies were most of the bytes.
//     A server that predates it ignores it and sends the bodies, which the
//     client never reads.
func (s *Server) handleListStarredItems(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	userID := currentUserID(r)
	if userID == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Authentication required")
		return
	}

	includeTerminal := r.URL.Query().Get("include_terminal") == "true"

	// Bodies are loaded below for the returned page only (BUG-3790).
	items, err := s.store.ListStarredItemsWithoutBodies(userID, workspaceID, includeTerminal)
	if err != nil {
		writeInternalError(w, err)
		return
	}

	// Apply RBAC visibility filtering (same as handleListItems)
	visibleIDs, err := s.visibleCollectionIDs(r, workspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}

	// Build visibility sets for filtering
	visibleSet := make(map[string]bool, len(visibleIDs))
	if visibleIDs != nil {
		for _, id := range visibleIDs {
			visibleSet[id] = true
		}
	}

	// Apply item-level grant filtering for guests/restricted members
	fullCollIDs, grantedItemIDs, grantErr := s.guestResourceFilter(r, workspaceID)
	if grantErr != nil {
		writeInternalError(w, grantErr)
		return
	}

	fullCollSet := make(map[string]bool, len(fullCollIDs))
	for _, id := range fullCollIDs {
		fullCollSet[id] = true
	}
	grantedItemSet := make(map[string]bool, len(grantedItemIDs))
	for _, id := range grantedItemIDs {
		grantedItemSet[id] = true
	}

	// Filter items by visibility
	filtered := make([]models.Item, 0, len(items))
	for _, item := range items {
		if len(grantedItemIDs) > 0 {
			// Guest with item-level grants: allow if collection has full access OR item is explicitly granted
			if fullCollSet[item.CollectionID] || grantedItemSet[item.ID] {
				filtered = append(filtered, item)
			}
		} else if visibleIDs == nil || visibleSet[item.CollectionID] {
			// Regular member: allow if no visibility filter (full access) or collection is visible
			filtered = append(filtered, item)
		}
	}
	items = filtered

	// The list is bounded and paged like the item lists (BUG-3790). The
	// window comes after the visibility and terminal filters, which run in Go,
	// so has-more counts only rows this caller is served.
	limit, offset := parseListWindow(r)
	if offset >= len(items) {
		items = nil
	} else {
		items = items[offset:min(len(items), offset+limit+1)]
	}
	items = setListWindowHeaders(w, items, limit, offset)

	// Hydrate items with parent links and computed refs
	s.enrichItemsWithParent(r, workspaceID, items, visibleIDs)

	if r.URL.Query().Get("summary") != "true" {
		ids := make([]string, len(items))
		for i := range items {
			ids[i] = items[i].ID
		}
		bodies, err := s.store.ItemBodies(ids)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		for i := range items {
			b := bodies[items[i].ID]
			items[i].Content, items[i].ContentState = b.Content, b.ContentState
		}
	}

	if len(items) == 0 {
		items = []models.Item{}
	}

	writeJSON(w, http.StatusOK, items)
}

// handleGetItemStarStatus returns whether the authenticated user has starred a specific item.
// GET /api/v1/workspaces/{slug}/items/{itemSlug}/star
func (s *Server) handleGetItemStarStatus(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	itemSlug := chi.URLParam(r, "itemSlug")
	item, err := s.store.ResolveItemIncludeDeleted(workspaceID, itemSlug)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if item == nil {
		writeError(w, http.StatusNotFound, "not_found", "Item not found")
		return
	}

	if !s.requireItemVisible(w, r, workspaceID, item) {
		return
	}

	userID := currentUserID(r)
	if userID == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Authentication required")
		return
	}

	starred, err := s.store.IsItemStarred(userID, item.ID)
	if err != nil {
		writeInternalError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]bool{"starred": starred})
}

// accountExportStarredItem is one starred item in the account export.
type accountExportStarredItem struct {
	ItemID        string    `json:"item_id"`
	Ref           string    `json:"ref"`
	Title         string    `json:"title"`
	WorkspaceSlug string    `json:"workspace_slug"`
	StarredAt     time.Time `json:"starred_at"`
}

// accountExportStarredItems is user's stars in every workspace, newest first,
// without the items they cannot read now.
func (s *Server) accountExportStarredItems(r *http.Request, user *models.User) ([]accountExportStarredItem, error) {
	list, err := s.store.ListStarredForExport(r.Context(), user.ID)
	if err != nil {
		return nil, err
	}
	places := make([]store.ItemPlace, len(list))
	for i := range list {
		places[i] = list[i].ItemPlace
	}
	readable, err := s.readableItemPlaces(r, user, places)
	if err != nil {
		return nil, err
	}
	out := make([]accountExportStarredItem, 0, len(readable))
	for _, it := range list {
		if ws, ok := readable[it.ItemID]; ok {
			out = append(out, accountExportStarredItem{ItemID: it.ItemID, Ref: it.Ref, Title: it.Title,
				WorkspaceSlug: ws.Slug, StarredAt: it.StarredAt.UTC()})
		}
	}
	return out, nil
}
