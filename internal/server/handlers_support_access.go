package server

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
	"github.com/go-chi/chi/v5"
)

const (
	defaultSupportAccessSweepInterval = time.Minute
	defaultSupportAccessDuration      = "24h"
)

var supportAccessDurations = map[string]time.Duration{
	"1h":  time.Hour,
	"24h": 24 * time.Hour,
	"3d":  3 * 24 * time.Hour,
	"7d":  7 * 24 * time.Hour,
}

type supportAccessSweepConfig struct {
	mu       sync.Mutex
	interval time.Duration
	stop     chan struct{}
	running  bool
}

// now returns the server's current UTC time, honoring the optional test clock.
func (s *Server) now() time.Time {
	if fn := s.clock.Load(); fn != nil && *fn != nil {
		return (*fn)().UTC()
	}
	return time.Now().UTC()
}

func (s *Server) checkSupportViewFault() error {
	if fn := s.supportViewFault.Load(); fn != nil && *fn != nil {
		return (*fn)()
	}
	return nil
}

func (s *Server) checkSupportUseRecordFault() error {
	if fn := s.supportUseRecordFault.Load(); fn != nil && *fn != nil {
		return (*fn)()
	}
	return nil
}

// supportGrantFrom returns the active support access grant stashed on r by
// RequireWorkspaceAccess, or nil when the request is not under a support view.
func supportGrantFrom(r *http.Request) *models.SupportAccessGrant {
	if r == nil {
		return nil
	}
	g, _ := r.Context().Value(ctxSupportGrant).(*models.SupportAccessGrant)
	return g
}

// supportViewQ is the single server entry point to the store's support-access
// rule. Callers must fail closed on any non-nil error.
func (s *Server) supportViewQ(q store.Queryer, r *http.Request, workspaceID string) (*models.SupportAccessGrant, error) {
	if r == nil {
		return nil, nil
	}
	if err := s.checkSupportViewFault(); err != nil {
		return nil, err
	}
	return s.store.SupportViewQ(q, workspaceID, currentUser(r), isBearerAuth(r), s.now())
}

// matchSupportAccessRoute matches r against the root chi router with a fresh
// route context (using RawPath when set, matching chi's own routing) because
// subrouter middleware runs before chi resolves the inner pattern.
func (s *Server) matchSupportAccessRoute(r *http.Request) (pattern string, kind string, rctx *chi.Context, ok bool) {
	if s.router == nil {
		return "", "", nil, false
	}
	rctx = chi.NewRouteContext()
	matchPath := r.URL.RawPath
	if matchPath == "" {
		matchPath = r.URL.Path
	}
	if !s.router.Match(rctx, r.Method, matchPath) {
		// Root middleware.StripSlashes normalizes trailing slashes on live
		// requests, so a RawPath carrying a trailing slash should match the
		// stripped form too; a non-match still refuses.
		if trimmed := strings.TrimRight(matchPath, "/"); trimmed != "" && trimmed != matchPath {
			rctx = chi.NewRouteContext()
			if !s.router.Match(rctx, r.Method, trimmed) {
				return "", "", nil, false
			}
		} else {
			return "", "", nil, false
		}
	}
	pattern = rctx.RoutePattern()
	kind, ok = supportAccessAllowedRoutes[pattern]
	if !ok && !strings.HasSuffix(pattern, "/") {
		// chi.Walk appends "/" for subrouter root handlers (r.Get("/", ...))
		// while RoutePattern() omits it when matched without a trailing slash.
		kind, ok = supportAccessAllowedRoutes[pattern+"/"]
	}
	if !ok {
		return pattern, "", rctx, false
	}
	return pattern, kind, rctx, true
}

// resolveSupportUseTarget extracts the stored object_id (item or attachment
// UUID) and audit item_ref for an allow-listed support-access request. Never
// places raw request text into object_id or item_ref.
func (s *Server) resolveSupportUseTarget(workspaceID, kind string, rctx *chi.Context) (objectID, itemRef string, err error) {
	switch kind {
	case models.SupportAccessKindList, models.SupportAccessKindSearch:
		return "", "", nil
	case models.SupportAccessKindAttachment:
		attID := rctx.URLParam("attachmentID")
		if attID == "" {
			return "", "", nil
		}
		att, err := s.store.GetAttachment(attID)
		if err != nil {
			return "", "", err
		}
		if att == nil || att.WorkspaceID != workspaceID {
			return "", "", nil
		}
		return att.ID, "", nil
	case models.SupportAccessKindItem:
		if itemSlug := rctx.URLParam("itemSlug"); itemSlug != "" {
			item, err := s.store.ResolveItemIncludeDeleted(workspaceID, itemSlug)
			if err != nil {
				return "", "", err
			}
			if item == nil {
				return "", "", nil
			}
			return item.ID, itemRefOrSlug(*item), nil
		}
		if ref := rctx.URLParam("ref"); ref != "" {
			item, err := s.resolvePlaybook(workspaceID, ref, nil)
			if err != nil || item == nil {
				return "", "", nil
			}
			return item.ID, itemRefOrSlug(*item), nil
		}
		if docID := rctx.URLParam("docID"); docID != "" {
			doc, err := s.store.GetDocument(docID)
			if err != nil {
				return "", "", err
			}
			if doc == nil || doc.WorkspaceID != workspaceID {
				return "", "", nil
			}
			return doc.ID, "", nil
		}
		return "", "", nil
	default:
		return "", "", nil
	}
}

// recordSupportUse writes a deduplicated hourly support_access_uses row and,
// when newly written, its companion support_access.used activity row in one
// transaction. Metadata carries only grant_id, kind, and (for item) item_ref —
// never a title, search text, note, or attachment name.
func (s *Server) recordSupportUse(r *http.Request, grant *models.SupportAccessGrant, kind, objectID, itemRef string) error {
	if err := s.checkSupportUseRecordFault(); err != nil {
		return err
	}
	user := currentUser(r)
	if grant == nil || user == nil {
		return store.ErrSupportGrantNotOpen
	}
	metaMap := map[string]string{
		"grant_id": grant.ID,
		"kind":     kind,
	}
	if kind == models.SupportAccessKindItem && itemRef != "" {
		metaMap["item_ref"] = itemRef
	}
	_, err := s.store.RecordSupportUseWithAudit(
		grant.ID,
		grant.WorkspaceID,
		user.ID,
		kind,
		objectID,
		auditMeta(metaMap),
		clientIP(r),
		requestUserAgent(r),
		s.now(),
	)
	return err
}

func writeSupportAccessUnavailable(w http.ResponseWriter) {
	writeError(w, http.StatusServiceUnavailable, "support_access_unavailable", "Support access could not be recorded.")
}

// requireSupportAccessCookieSession rejects bearer credentials and app
// principals with 403 session_required.
func (s *Server) requireSupportAccessCookieSession(w http.ResponseWriter, r *http.Request) (*models.User, bool) {
	user := currentUser(r)
	if appContextFrom(r) != nil || isBearerAuth(r) || (user != nil && user.IsApp()) {
		writeError(w, http.StatusForbidden, "session_required", "Support access requires a browser session")
		return nil, false
	}
	if user == nil {
		writeError(w, http.StatusForbidden, "session_required", "Support access requires a browser session")
		return nil, false
	}
	return user, true
}

type supportAccessUseResponse struct {
	AdminName string `json:"admin_name"`
	Kind      string `json:"kind"`
	ItemRef   string `json:"item_ref"`
	At        string `json:"at"`
}

type supportAccessGrantResponse struct {
	ID            string                     `json:"id"`
	Note          string                     `json:"note"`
	GrantedByName string                     `json:"granted_by_name"`
	CreatedAt     string                     `json:"created_at"`
	ExpiresAt     string                     `json:"expires_at"`
	EndedAt       *string                    `json:"ended_at"`
	EndReason     *string                    `json:"end_reason"`
	EndedByName   string                     `json:"ended_by_name"`
	Uses          []supportAccessUseResponse `json:"uses"`
}

type supportAccessWorkspaceResponse struct {
	Open    *supportAccessGrantResponse  `json:"open"`
	History []supportAccessGrantResponse `json:"history"`
}

func (s *Server) formatSupportGrant(r *http.Request, workspaceID string, g models.SupportAccessGrant, uses []models.SupportAccessUse, itemCache map[string]string) supportAccessGrantResponse {
	resp := supportAccessGrantResponse{
		ID:            g.ID,
		Note:          g.Note,
		GrantedByName: g.GrantedByName,
		CreatedAt:     g.CreatedAt.UTC().Format(time.RFC3339),
		ExpiresAt:     g.ExpiresAt.UTC().Format(time.RFC3339),
		EndReason:     g.EndReason,
		EndedByName:   g.EndedByName,
		Uses:          make([]supportAccessUseResponse, 0, len(uses)),
	}
	if g.EndedAt != nil {
		s := g.EndedAt.UTC().Format(time.RFC3339)
		resp.EndedAt = &s
	}
	for _, u := range uses {
		itemRef := ""
		if u.Kind == models.SupportAccessKindItem && u.ObjectID != "" {
			if cached, ok := itemCache[u.ObjectID]; ok {
				itemRef = cached
			} else {
				itemRef = s.visibleSupportUseItemRef(r, workspaceID, u.ObjectID)
				itemCache[u.ObjectID] = itemRef
			}
		}
		resp.Uses = append(resp.Uses, supportAccessUseResponse{
			AdminName: u.AdminName,
			Kind:      u.Kind,
			ItemRef:   itemRef,
			At:        u.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	return resp
}

// visibleSupportUseItemRef resolves an item's ref only when the requesting
// owner can currently see that live item; otherwise returns "".
func (s *Server) visibleSupportUseItemRef(r *http.Request, workspaceID, itemID string) string {
	item, err := s.store.GetItem(itemID)
	if err != nil || item == nil || item.WorkspaceID != workspaceID {
		return ""
	}
	// Check live collection and caller visibility now.
	coll, err := s.store.GetCollection(item.CollectionID)
	if err != nil || coll == nil || coll.WorkspaceID != workspaceID {
		return ""
	}
	visible, err := s.checkItemVisibleClosed(workspaceID, item, currentUser(r), workspaceRole(r), isBearerAuth(r))
	if err != nil || !visible {
		return ""
	}
	return itemRefOrSlug(*item)
}

// handleGetSupportAccess: GET /api/v1/workspaces/{slug}/support-access
func (s *Server) handleGetSupportAccess(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireSupportAccessCookieSession(w, r); !ok {
		return
	}
	if !requireMinRole(w, r, "owner") {
		return
	}
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	open, history, usesByGrant, err := s.store.ListWorkspaceSupportAccess(workspaceID, s.now())
	if err != nil {
		writeInternalError(w, err)
		return
	}

	itemCache := make(map[string]string)
	resp := supportAccessWorkspaceResponse{
		History: make([]supportAccessGrantResponse, 0, len(history)),
	}
	if open != nil {
		formatted := s.formatSupportGrant(r, workspaceID, *open, usesByGrant[open.ID], itemCache)
		resp.Open = &formatted
	}
	for _, g := range history {
		resp.History = append(resp.History, s.formatSupportGrant(r, workspaceID, g, usesByGrant[g.ID], itemCache))
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleCreateSupportAccess: POST /api/v1/workspaces/{slug}/support-access
func (s *Server) handleCreateSupportAccess(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireSupportAccessCookieSession(w, r)
	if !ok {
		return
	}
	if !requireMinRole(w, r, "owner") {
		return
	}
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	var input struct {
		Duration string `json:"duration"`
		Note     string `json:"note"`
	}
	if r.ContentLength != 0 {
		if err := decodeJSON(r, &input); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "validation_error", "Invalid request body")
			return
		}
	}

	durKey := input.Duration
	if durKey == "" {
		durKey = defaultSupportAccessDuration
	}
	dur, validDur := supportAccessDurations[durKey]
	if !validDur {
		writeError(w, http.StatusBadRequest, "validation_error", "duration must be one of 1h, 24h, 3d, or 7d")
		return
	}

	cleanedNote, err := store.CleanSupportGrantNote(input.Note)
	if err != nil {
		writeError(w, http.StatusBadRequest, "validation_error", "note must be at most 500 characters")
		return
	}

	created, expiredPrior, err := s.store.CreateSupportGrant(workspaceID, user.ID, cleanedNote, dur, s.now())
	if err != nil {
		switch {
		case errors.Is(err, store.ErrSupportGrantOpen):
			writeError(w, http.StatusConflict, "support_access_open", "A support access grant is already open for this workspace")
		case errors.Is(err, store.ErrSupportGrantNotOwner):
			writeForbidden(w, "forbidden", "Owner role required", forbiddenReasonRole)
		case errors.Is(err, store.ErrSupportGrantNoteInvalid):
			writeError(w, http.StatusBadRequest, "validation_error", "note must be at most 500 characters")
		default:
			writeInternalError(w, err)
		}
		return
	}

	if expiredPrior != nil {
		s.auditSupportAccessExpired(*expiredPrior)
	}
	if _, aerr := s.store.CreateActivity(models.Activity{
		WorkspaceID: workspaceID,
		Action:      models.ActionSupportAccessGranted,
		Actor:       "user",
		Source:      "web",
		UserID:      user.ID,
		IPAddress:   clientIP(r),
		UserAgent:   requestUserAgent(r),
		Metadata: auditMeta(map[string]string{
			"grant_id":   created.ID,
			"duration":   durKey,
			"expires_at": created.ExpiresAt.UTC().Format(time.RFC3339),
		}),
	}); aerr != nil {
		slog.Warn("support access: failed to write granted audit row", "workspace_id", workspaceID, "grant_id", created.ID, "error", aerr)
	}

	s.invalidateWorkspaceAccess(workspaceID)

	resp := s.formatSupportGrant(r, workspaceID, *created, nil, map[string]string{})
	writeJSON(w, http.StatusCreated, resp)
}

// handleDeleteSupportAccess: DELETE /api/v1/workspaces/{slug}/support-access
func (s *Server) handleDeleteSupportAccess(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireSupportAccessCookieSession(w, r)
	if !ok {
		return
	}
	if !requireMinRole(w, r, "owner") {
		return
	}
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	ended, wasOpen, err := s.store.EndSupportGrant(workspaceID, user.ID, s.now())
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if wasOpen && ended != nil {
		if _, aerr := s.store.CreateActivity(models.Activity{
			WorkspaceID: workspaceID,
			Action:      models.ActionSupportAccessRevoked,
			Actor:       "user",
			Source:      "web",
			UserID:      user.ID,
			IPAddress:   clientIP(r),
			UserAgent:   requestUserAgent(r),
			Metadata:    auditMeta(map[string]string{"grant_id": ended.ID}),
		}); aerr != nil {
			slog.Warn("support access: failed to write revoked audit row", "workspace_id", workspaceID, "grant_id", ended.ID, "error", aerr)
		}
		s.invalidateWorkspaceAccess(workspaceID)
	}
	w.WriteHeader(http.StatusNoContent)
}

type adminOpenSupportGrantResponse struct {
	ID            string `json:"id"`
	WorkspaceID   string `json:"workspace_id"`
	WorkspaceName string `json:"workspace_name"`
	WorkspaceSlug string `json:"workspace_slug"`
	OwnerUsername string `json:"owner_username"`
	GrantedByName string `json:"granted_by_name"`
	Note          string `json:"note"`
	CreatedAt     string `json:"created_at"`
	ExpiresAt     string `json:"expires_at"`
}

// handleAdminListSupportAccess: GET /api/v1/admin/support-access
// Admin browser cookie session only.
func (s *Server) handleAdminListSupportAccess(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireSupportAccessCookieSession(w, r)
	if !ok {
		return
	}
	if user.Role != "admin" {
		writeError(w, http.StatusForbidden, "forbidden", "Admin access required")
		return
	}

	grants, err := s.store.ListOpenSupportGrants(s.now())
	if err != nil {
		writeInternalError(w, err)
		return
	}
	out := make([]adminOpenSupportGrantResponse, 0, len(grants))
	for _, g := range grants {
		out = append(out, adminOpenSupportGrantResponse{
			ID:            g.ID,
			WorkspaceID:   g.WorkspaceID,
			WorkspaceName: g.WorkspaceName,
			WorkspaceSlug: g.WorkspaceSlug,
			OwnerUsername: g.OwnerUsername,
			GrantedByName: g.GrantedByName,
			Note:          g.Note,
			CreatedAt:     g.CreatedAt.UTC().Format(time.RFC3339),
			ExpiresAt:     g.ExpiresAt.UTC().Format(time.RFC3339),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"grants": out})
}

func (s *Server) auditSupportAccessExpired(g models.SupportAccessGrant) {
	if _, err := s.store.CreateActivity(models.Activity{
		WorkspaceID: g.WorkspaceID,
		Action:      models.ActionSupportAccessExpired,
		Actor:       "system",
		Source:      "system",
		UserID:      "",
		Metadata:    auditMeta(map[string]string{"grant_id": g.ID}),
	}); err != nil {
		slog.Warn("support access: failed to write expired audit row", "workspace_id", g.WorkspaceID, "grant_id", g.ID, "error", err)
	}
}

// StartSupportAccessSweep starts the once-a-minute sweeper that expires open
// support grants past expires_at and writes support_access.expired audit rows.
// Idempotent.
func (s *Server) StartSupportAccessSweep() {
	s.supportAccessSweep.mu.Lock()
	if s.supportAccessSweep.running {
		s.supportAccessSweep.mu.Unlock()
		return
	}
	if s.supportAccessSweep.interval == 0 {
		s.supportAccessSweep.interval = defaultSupportAccessSweepInterval
	}
	s.supportAccessSweep.stop = make(chan struct{})
	s.supportAccessSweep.running = true
	interval, stop := s.supportAccessSweep.interval, s.supportAccessSweep.stop
	s.supportAccessSweep.mu.Unlock()

	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		defer s.recoverSweeper("support-access-sweep")
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				s.runSupportAccessSweep()
			}
		}
	}()
}

func (s *Server) stopSupportAccessSweep() {
	s.supportAccessSweep.mu.Lock()
	defer s.supportAccessSweep.mu.Unlock()
	if !s.supportAccessSweep.running {
		return
	}
	close(s.supportAccessSweep.stop)
	s.supportAccessSweep.running = false
}

func (s *Server) runSupportAccessSweep() {
	expired, err := s.store.ExpireSupportGrants(s.now())
	if err != nil {
		slog.Warn("support access: expiry sweep failed", "error", err)
		return
	}
	for _, g := range expired {
		s.auditSupportAccessExpired(g)
		s.invalidateWorkspaceAccess(g.WorkspaceID)
	}
}
