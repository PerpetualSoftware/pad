package server

import (
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

// The caller's recently viewed items (TASK-5110): /api/v1/me/recent-items.
//
// WHO MAY READ IT: the owner's browser session and nobody else. No request can
// name another user, and any bearer credential is refused, so neither a token
// nor an agent holding one learns what a person has been looking at.
//
// WHAT COUNTS AS A VIEW: only an explicit POST from the web client. Reading an
// item records nothing, because the CLI, MCP, prefetches and refreshes read
// items too.
//
// The wire carries ages, not times, so a wrong device clock does not matter.

// recentItemsMaxAge bounds a reported age. An age outside 0..recentItemsMaxAge
// is clamped, never refused: one bad cached entry would otherwise keep a
// client's whole queue from being accepted.
const recentItemsMaxAge = 366 * 24 * time.Hour

// expectedUserHeader names the user a browser page believes is signed in. Tabs
// share one session cookie, so a page can still show one user after another tab
// signed in as someone else. Without this it would file its views in the new
// user's list, show that list as its own, or clear it.
const expectedUserHeader = "X-Pad-Expected-User"

type recentItemWorkspace struct {
	Slug          string `json:"slug"`
	Name          string `json:"name"`
	OwnerUsername string `json:"owner_username"`
}

type recentItemResponse struct {
	ItemID         string              `json:"item_id"`
	Ref            string              `json:"ref"`
	Title          string              `json:"title"`
	CollectionSlug string              `json:"collection_slug"`
	CollectionName string              `json:"collection_name"`
	Icon           string              `json:"icon"`
	Status         string              `json:"status,omitempty"`
	Workspace      recentItemWorkspace `json:"workspace"`
	AgeMS          int64               `json:"age_ms"`
}

type recentItemsResponse struct {
	Items []recentItemResponse `json:"items"`
}

// readableRecentItem is a listed row with the workspace it was admitted through.
type readableRecentItem struct {
	store.RecentItem
	Workspace models.Workspace
}

// recentItemsBrowserSession reports whether the request may carry recently
// viewed items at all: not for an app, and not for any bearer credential.
func recentItemsBrowserSession(r *http.Request) bool {
	return appContextFrom(r) == nil && !isBearerAuth(r)
}

// browserSessionCaller returns the signed-in user for a browser-session-only
// endpoint, or writes the refusal. An app principal is answered first, since
// app contexts also set a current user.
func browserSessionCaller(w http.ResponseWriter, r *http.Request, msg string) (*models.User, bool) {
	if appContextFrom(r) != nil {
		writeError(w, http.StatusNotFound, "not_found", "Not found")
		return nil, false
	}
	user := currentUser(r)
	if user == nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Authentication required")
		return nil, false
	}
	if !recentItemsBrowserSession(r) {
		writeError(w, http.StatusForbidden, "session_required", msg)
		return nil, false
	}
	if expected := r.Header.Get(expectedUserHeader); expected != "" && expected != user.ID {
		writeError(w, http.StatusConflict, "user_mismatch", "This browser is now signed in as another user")
		return nil, false
	}
	return user, true
}

// recentItemsCaller returns the signed-in user, or writes the refusal.
func recentItemsCaller(w http.ResponseWriter, r *http.Request) (*models.User, bool) {
	return browserSessionCaller(w, r, "Recently viewed items require a signed-in browser session")
}

// readableItemPlaces returns, by item id, the workspace of every place user may
// read now. It is the one access rule for lists of items kept per user across
// workspaces: recording and listing recently viewed items go through it, and so
// do the recently viewed and starred items of the account export.
//
// The rule is evaluated for user, not for whoever the request context names:
// the account export can resolve its user from the session cookie alone.
func (s *Server) readableItemPlaces(r *http.Request, user *models.User, places []store.ItemPlace) (map[string]models.Workspace, error) {
	out := map[string]models.Workspace{}
	if user == nil || len(places) == 0 {
		return out, nil
	}
	r = r.WithContext(WithCurrentUser(r.Context(), user))
	q := s.store.QContext(r.Context())
	byWorkspace := map[string][]store.ItemPlace{}
	var ids []string
	for _, p := range places {
		if _, ok := byWorkspace[p.WorkspaceID]; !ok {
			ids = append(ids, p.WorkspaceID)
		}
		byWorkspace[p.WorkspaceID] = append(byWorkspace[p.WorkspaceID], p)
	}
	workspaces, err := s.store.GetWorkspacesByIDsQ(q, ids)
	if err != nil {
		return nil, err
	}
	for i := range workspaces {
		ws := workspaces[i]
		access, err := s.searchAccessForQ(q, r, &ws)
		if err != nil {
			return nil, err
		}
		for _, p := range byWorkspace[ws.ID] {
			if access.allows(p.CollectionID, p.ItemID) {
				out[p.ItemID] = ws
			}
		}
	}
	return out, nil
}

// readableRecentItems is user's list, newest first, without the rows they
// cannot read now. A hidden row stays stored and shows again if access returns.
func (s *Server) readableRecentItems(r *http.Request, user *models.User) ([]readableRecentItem, error) {
	list, err := s.store.ListRecentItems(r.Context(), user.ID)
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
	out := make([]readableRecentItem, 0, len(list))
	for _, it := range list {
		if ws, ok := readable[it.ItemID]; ok {
			out = append(out, readableRecentItem{it, ws})
		}
	}
	return out, nil
}

func (s *Server) writeRecentItems(w http.ResponseWriter, r *http.Request, user *models.User) {
	list, err := s.readableRecentItems(r, user)
	if err != nil {
		writeStoreErrorR(w, r, err, http.StatusInternalServerError, "internal_error", "Failed to read recently viewed items")
		return
	}
	now := s.agendaNow()
	out := recentItemsResponse{Items: make([]recentItemResponse, 0, len(list))}
	for _, it := range list {
		status, _ := rowStatusPriority(it.Fields)
		out.Items = append(out.Items, recentItemResponse{
			ItemID: it.ItemID, Ref: it.Ref, Title: it.Title,
			CollectionSlug: it.CollectionSlug, CollectionName: it.CollectionName, Icon: it.Icon, Status: status,
			Workspace: recentItemWorkspace{Slug: it.Workspace.Slug, Name: it.Workspace.Name, OwnerUsername: it.Workspace.OwnerUsername},
			AgeMS:     max(0, now.Sub(it.ViewedAt).Milliseconds()),
		})
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, out)
}

// handleListRecentItems: GET /me/recent-items.
func (s *Server) handleListRecentItems(w http.ResponseWriter, r *http.Request) {
	if !s.recentItemsSync() {
		writeError(w, http.StatusNotFound, "not_found", "Not found")
		return
	}
	user, ok := recentItemsCaller(w, r)
	if !ok {
		return
	}
	s.writeRecentItems(w, r, user)
}

// handleRecordRecentItems: POST /me/recent-items {views:[{item_id, age_ms}]}.
// It answers with the list after the write.
//
// Ids the caller cannot read are dropped BEFORE the write, and an unknown, an
// archived and a forbidden id are dropped alike: nothing in the answer says an
// id was dropped, so the door does not tell whether an item exists.
func (s *Server) handleRecordRecentItems(w http.ResponseWriter, r *http.Request) {
	if !s.recentItemsSync() {
		writeError(w, http.StatusNotFound, "not_found", "Not found")
		return
	}
	user, ok := recentItemsCaller(w, r)
	if !ok {
		return
	}
	var input struct {
		Views []struct {
			ItemID string `json:"item_id"`
			// A float, so a fractional or very large age is clamped, not refused.
			AgeMS float64 `json:"age_ms"`
		} `json:"views"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if n := len(input.Views); n < 1 || n > store.RecentItemsCap {
		writeError(w, http.StatusBadRequest, "validation_error", "views must hold 1 to 50 entries")
		return
	}
	now := s.agendaNow()
	viewedAt := map[string]time.Time{}
	var ids []string
	for _, v := range input.Views {
		// Clamped before the conversion, which would overflow on a huge age.
		ms := min(max(v.AgeMS, 0), float64(recentItemsMaxAge/time.Millisecond))
		at := now.Add(-time.Duration(ms) * time.Millisecond)
		prev, seen := viewedAt[v.ItemID]
		if !seen {
			ids = append(ids, v.ItemID)
		}
		if !seen || at.After(prev) {
			viewedAt[v.ItemID] = at
		}
	}

	places, err := s.store.LiveItemPlaces(r.Context(), ids)
	if err == nil {
		var readable map[string]models.Workspace
		if readable, err = s.readableItemPlaces(r, user, places); err == nil {
			views := make([]store.RecentItemView, 0, len(readable))
			for id := range readable {
				views = append(views, store.RecentItemView{ItemID: id, ViewedAt: viewedAt[id]})
			}
			err = s.store.RecordRecentItems(user.ID, views)
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Authentication required")
		return
	}
	if err != nil {
		writeStoreErrorR(w, r, err, http.StatusInternalServerError, "internal_error", "Failed to record recently viewed items")
		return
	}
	// Access is checked again for the answer, never reused from before the write.
	s.writeRecentItems(w, r, user)
}

// handleClearRecentItems: DELETE /me/recent-items. Idempotent.
func (s *Server) handleClearRecentItems(w http.ResponseWriter, r *http.Request) {
	if !s.recentItemsSync() {
		writeError(w, http.StatusNotFound, "not_found", "Not found")
		return
	}
	user, ok := recentItemsCaller(w, r)
	if !ok {
		return
	}
	if err := s.store.ClearRecentItems(user.ID); err != nil {
		writeStoreErrorR(w, r, err, http.StatusInternalServerError, "internal_error", "Failed to clear recently viewed items")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// accountExportRecentItem is one recently viewed item in the account export,
// which carries a time where the API carries an age.
type accountExportRecentItem struct {
	ItemID        string    `json:"item_id"`
	Ref           string    `json:"ref"`
	Title         string    `json:"title"`
	WorkspaceSlug string    `json:"workspace_slug"`
	ViewedAt      time.Time `json:"viewed_at"`
}

// accountExportRecentItems is user's list for the account export, through the
// same access rule as the API.
func (s *Server) accountExportRecentItems(r *http.Request, user *models.User) ([]accountExportRecentItem, error) {
	if !s.recentItemsSync() {
		return []accountExportRecentItem{}, nil
	}
	list, err := s.readableRecentItems(r, user)
	if err != nil {
		return nil, err
	}
	out := make([]accountExportRecentItem, 0, len(list))
	for _, it := range list {
		out = append(out, accountExportRecentItem{ItemID: it.ItemID, Ref: it.Ref, Title: it.Title,
			WorkspaceSlug: it.Workspace.Slug, ViewedAt: it.ViewedAt.UTC()})
	}
	return out, nil
}
