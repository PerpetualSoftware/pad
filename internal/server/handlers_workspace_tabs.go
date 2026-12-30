package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

// The per-user open set of workspace tabs (PLAN-3002 U1 / TASK-3256):
// /api/v1/me/workspace-tabs. User-scoped, so it sits outside the /{slug}
// access subrouter, like PUT /workspaces/reorder, and every handler resolves
// the workspace against the caller's OWN visible set instead. Web client
// only: no CLI or MCP surface (CONVE-191).
//
// Every response that lists tabs lists only tabs whose workspace is in that
// visible set, so a tab never names a workspace the caller cannot open, even
// for a loss path that never deleted its row.

// maxWorkspaceTabLastRouteLen bounds a stored last_route. A route is a path
// plus a short query; 2048 is the conventional URL ceiling and far above any
// route the web app builds.
const maxWorkspaceTabLastRouteLen = 2048

type workspaceTabsResponse struct {
	Tabs []models.WorkspaceTab `json:"tabs"`
	// Revision orders list responses (BUG-3285): a higher one was processed
	// later, and equal ones hold the same rows. Read with the rows in one
	// statement; a write's is the revision that write produced. Visibility
	// is filtered after, so two answers at one revision can differ only in
	// which rows the caller could see when each was served.
	//
	// KNOWN LIMIT, accepted (BUG-3285): the revision only
	// rises in normal operation, but a database restored from a backup, or
	// rebuilt by any path that does not carry the column's value, can serve
	// a LOWER revision than an open page already committed. That
	// page then refuses every list until it reloads, so its bar freezes; no
	// data is lost, and a reload recovers it.
	Revision int64 `json:"revision"`
}

// tabsVisibleWorkspaces is the set every tab read and write is checked
// against: the caller's workspaces (members and guests, live only), narrowed
// by an OAuth token's allow-list exactly as GET /workspaces narrows it. Read
// without item activity: a tab's updated_at is the tab row's own.
func (s *Server) tabsVisibleWorkspaces(r *http.Request, userID string) ([]models.Workspace, error) {
	visible, err := s.store.GetUserWorkspacesWithoutActivityQ(s.store.DB(), userID)
	if err != nil {
		return nil, err
	}
	return filterWorkspacesByTokenAllowlist(r.Context(), visible), nil
}

func (s *Server) findVisibleWorkspace(visible []models.Workspace, slug string) (*models.Workspace, error) {
	for i := range visible {
		if visible[i].Slug == slug {
			return &visible[i], nil
		}
	}
	if len(visible) == 0 {
		return nil, nil
	}
	ws, err := s.store.GetWorkspaceBySlug(slug)
	if err != nil || ws == nil {
		return nil, err
	}
	for i := range visible {
		if visible[i].ID == ws.ID {
			return &visible[i], nil
		}
	}
	return nil, nil
}

// writeWorkspaceTabs answers with list, the caller's open set as a write
// left it (or as a read found it), filtered to the visible set. Every write
// answers with it, so the client never needs a second round trip to learn
// what the write did.
//
// The visible set is read AGAIN here rather than reused from the request's
// start: access revoked while the write ran must not be served from the
// earlier snapshot (TASK-3256). A row the write left for a
// workspace revoked in that window stays stored and is hidden by this filter
// on every read, which is the design's read-side invariant.
func (s *Server) writeWorkspaceTabs(w http.ResponseWriter, r *http.Request, userID string, list store.WorkspaceTabList) {
	visible, err := s.tabsVisibleWorkspaces(r, userID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, workspaceTabsResponse{
		Tabs:     store.VisibleWorkspaceTabs(list.Rows, visible),
		Revision: list.Revision,
	})
}

// readWorkspaceTabs answers with the stored open set, for a request that
// wrote nothing.
func (s *Server) readWorkspaceTabs(w http.ResponseWriter, r *http.Request, userID string) {
	list, err := s.store.ListWorkspaceTabs(userID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	s.writeWorkspaceTabs(w, r, userID, list)
}

// tabsCaller returns the user and their visible set, or writes the refusal.
func (s *Server) tabsCaller(w http.ResponseWriter, r *http.Request) (string, []models.Workspace, bool) {
	userID := currentUserID(r)
	if userID == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Authentication required")
		return "", nil, false
	}
	visible, err := s.tabsVisibleWorkspaces(r, userID)
	if err != nil {
		writeInternalError(w, err)
		return "", nil, false
	}
	return userID, visible, true
}

func (s *Server) handleListWorkspaceTabs(w http.ResponseWriter, r *http.Request) {
	userID := currentUserID(r)
	if userID == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Authentication required")
		return
	}
	s.readWorkspaceTabs(w, r, userID)
}

// handleOpenWorkspaceTab: POST {slug, ephemeral}. A workspace outside the
// caller's visible set answers the workspace 404 (BUG-3069), the same answer
// an unknown slug gets.
func (s *Server) handleOpenWorkspaceTab(w http.ResponseWriter, r *http.Request) {
	userID, visible, ok := s.tabsCaller(w, r)
	if !ok {
		return
	}
	var input struct {
		Slug      string `json:"slug"`
		Ephemeral bool   `json:"ephemeral"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if input.Slug == "" {
		writeError(w, http.StatusBadRequest, "validation_error", "slug is required")
		return
	}
	ws, err := s.findVisibleWorkspace(visible, input.Slug)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if ws == nil {
		writeWorkspaceNotFound(w, "Workspace not found")
		return
	}
	list, err := s.store.OpenWorkspaceTab(userID, ws.ID, input.Ephemeral)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// Soft-deleted after the visibility check above: the same answer
			// the check would have given a moment later.
			writeWorkspaceNotFound(w, "Workspace not found")
			return
		}
		writeInternalError(w, err)
		return
	}
	s.writeWorkspaceTabs(w, r, userID, list)
}

// handleReorderWorkspaceTabs: PUT [slug, …], the bar's full order. Slugs the
// caller cannot see, or that are not open, are ignored silently (the answer an
// unknown slug gets from PUT /workspaces/reorder), so the response says
// nothing about which slugs exist.
func (s *Server) handleReorderWorkspaceTabs(w http.ResponseWriter, r *http.Request) {
	userID, visible, ok := s.tabsCaller(w, r)
	if !ok {
		return
	}
	var slugs []string
	if err := decodeJSON(r, &slugs); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	order := make([]string, 0, len(slugs))
	for _, slug := range slugs {
		ws, err := s.findVisibleWorkspace(visible, slug)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		if ws != nil {
			order = append(order, ws.ID)
		}
	}
	list, err := s.store.ReorderWorkspaceTabs(userID, order)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	s.writeWorkspaceTabs(w, r, userID, list)
}

// handleCloseWorkspaceTab: DELETE /{slug}. Closing is idempotent, and a slug
// outside the visible set is a no-op with the same 200, so this door is not
// an existence oracle either.
func (s *Server) handleCloseWorkspaceTab(w http.ResponseWriter, r *http.Request) {
	userID, visible, ok := s.tabsCaller(w, r)
	if !ok {
		return
	}
	ws, err := s.findVisibleWorkspace(visible, chi.URLParam(r, "slug"))
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if ws == nil {
		s.readWorkspaceTabs(w, r, userID)
		return
	}
	list, err := s.store.CloseWorkspaceTab(userID, ws.ID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	s.writeWorkspaceTabs(w, r, userID, list)
}

// handleUpdateWorkspaceTab: PATCH /{slug} {pin?, last_route?}. pin makes an
// ephemeral tab durable (there is no unpin); last_route replaces the stored
// route, and "" or null clears it.
func (s *Server) handleUpdateWorkspaceTab(w http.ResponseWriter, r *http.Request) {
	userID, visible, ok := s.tabsCaller(w, r)
	if !ok {
		return
	}
	var input struct {
		Pin       *bool          `json:"pin"`
		LastRoute optionalString `json:"last_route"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if input.Pin == nil && !input.LastRoute.Set {
		writeError(w, http.StatusBadRequest, "validation_error", "nothing to update: send pin or last_route")
		return
	}
	if input.Pin != nil && !*input.Pin {
		writeError(w, http.StatusBadRequest, "validation_error", "pin can only be true: a kept tab is not made ephemeral again")
		return
	}
	slug := chi.URLParam(r, "slug")
	ws, err := s.findVisibleWorkspace(visible, slug)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if ws == nil {
		writeWorkspaceNotFound(w, "Workspace not found")
		return
	}
	u := store.WorkspaceTabUpdate{Pin: input.Pin != nil && *input.Pin}
	if input.LastRoute.Set {
		route := input.LastRoute.Value
		if route != "" {
			msg := validateWorkspaceTabLastRoute(route, ws.OwnerUsername, ws.Slug)
			if msg != "" && slug != ws.Slug {
				msg = validateWorkspaceTabLastRoute(route, ws.OwnerUsername, slug)
			}
			if msg != "" {
				writeError(w, http.StatusBadRequest, "validation_error", msg)
				return
			}
		}
		u.LastRoute = &route
	}
	list, err := s.store.UpdateWorkspaceTab(userID, ws.ID, u)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "not_found", "This workspace is not open in a tab")
			return
		}
		writeInternalError(w, err)
		return
	}
	s.writeWorkspaceTabs(w, r, userID, list)
}

// validateWorkspaceTabLastRoute accepts only a same-workspace path: the
// workspace's own /{owner}/{ws} or anything under /{owner}/{ws}/, with an
// optional query or fragment. Anything else would turn the stored route into
// an open redirect when the client navigates to it. It returns "" when the
// route is acceptable, else the refusal message.
func validateWorkspaceTabLastRoute(route, owner, slug string) string {
	if len(route) > maxWorkspaceTabLastRouteLen {
		return "last_route is too long"
	}
	if owner == "" || slug == "" {
		return "this workspace has no route prefix to store a last_route under"
	}
	for _, c := range route {
		if c == '\\' || unicode.IsControl(c) || unicode.IsSpace(c) {
			return "last_route must be a plain path"
		}
	}
	path := route
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		path = path[:i]
	}
	// Checked on the DECODED path too. A URL parser reads %2e%2e as a ..
	// segment (TASK-3256), so the literal checks below alone
	// let /{owner}/{ws}/%2e%2e/other through to navigate out of the
	// workspace. Decoding everything is a superset of the dot-segment rule,
	// and an escape that does not decode is refused. So is a '%' that SURVIVES
	// one decode: %252e%252e decodes to %2e%2e, which any layer
	// decoding once more reads as .. again. The web app's routes are slugs and
	// refs, so a path never needs one; the query is not checked.
	decoded, err := url.PathUnescape(path)
	if err != nil {
		return "last_route must be a valid path"
	}
	if strings.Contains(decoded, "%") {
		return "last_route must not be encoded twice"
	}
	for _, c := range decoded {
		if c == '\\' || unicode.IsControl(c) || unicode.IsSpace(c) {
			return "last_route must be a plain path"
		}
	}
	prefix := "/" + owner + "/" + slug
	if path != prefix && !strings.HasPrefix(path, prefix+"/") {
		return "last_route must be a path inside this workspace"
	}
	for _, p := range []string{path, decoded} {
		for _, seg := range strings.Split(p[1:], "/") {
			if seg == "." || seg == ".." {
				return "last_route must not contain . or .. segments"
			}
		}
		if strings.Contains(p, "//") {
			return "last_route must not contain an empty segment"
		}
	}
	return ""
}

// optionalString tells an absent JSON member (Set false) from a present one.
// null and "" both decode to a present empty string, which clears.
type optionalString struct {
	Set   bool
	Value string
}

func (o *optionalString) UnmarshalJSON(b []byte) error {
	o.Set = true
	if string(b) == "null" {
		o.Value = ""
		return nil
	}
	return json.Unmarshal(b, &o.Value)
}

// accountExportWorkspaceTab is one open workspace tab in the account export.
type accountExportWorkspaceTab struct {
	WorkspaceSlug string    `json:"workspace_slug"`
	Position      int       `json:"position"`
	Ephemeral     bool      `json:"ephemeral"`
	LastRoute     string    `json:"last_route,omitempty"`
	OpenedAt      time.Time `json:"opened_at"`
}

// accountExportWorkspaceTabs is the user's tabs in bar order, through the same
// visible set as the tab endpoints, with every read bound to ctx. The visible
// set is read after the rows, so access lost in between is not exported.
func (s *Server) accountExportWorkspaceTabs(ctx context.Context, userID string) ([]accountExportWorkspaceTab, error) {
	list, err := s.store.ListWorkspaceTabsCtx(ctx, userID)
	if err != nil {
		return nil, err
	}
	visible, err := s.store.GetUserWorkspacesWithoutActivityQ(s.store.QContext(ctx), userID)
	if err != nil {
		return nil, err
	}
	tabs := store.VisibleWorkspaceTabs(list.Rows, filterWorkspacesByTokenAllowlist(ctx, visible))
	out := make([]accountExportWorkspaceTab, 0, len(tabs))
	for _, t := range tabs {
		out = append(out, accountExportWorkspaceTab{WorkspaceSlug: t.Slug, Position: t.Position, Ephemeral: t.Ephemeral,
			LastRoute: t.LastRoute, OpenedAt: t.CreatedAt.UTC()})
	}
	return out, nil
}
