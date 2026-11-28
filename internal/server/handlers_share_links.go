package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/secret"
	"github.com/PerpetualSoftware/pad/internal/server/render"
	"github.com/PerpetualSoftware/pad/internal/store"
	"github.com/go-chi/chi/v5"
)

// publicCollectionSettings is the anonymous-viewer projection of
// models.CollectionSettings exposed on the public share-link DTO
// (TASK-1678). It carries only the presentation fields a read-only
// viewer needs to reproduce the owner's view type and grouping; the
// authoring affordances on the full struct (quick_actions,
// content_template) are intentionally excluded from the public path.
type publicCollectionSettings struct {
	Layout       string `json:"layout,omitempty"`
	DefaultView  string `json:"default_view,omitempty"`
	BoardGroupBy string `json:"board_group_by,omitempty"`
	ListSortBy   string `json:"list_sort_by,omitempty"`
	ListGroupBy  string `json:"list_group_by,omitempty"`
}

// publicShareView is the anonymous-viewer projection of models.View
// exposed on the public collection share-link DTO (TASK-1681). It carries
// only the presentation fields the read-only view switcher needs; internal
// UUIDs (id, workspace_id, collection_id) and timestamps are stripped so
// the public payload leaks nothing addressable. Config is emitted as a
// parsed JSON object (not the raw stored string) to match how settings/
// schema are projected.
type publicShareView struct {
	Name      string          `json:"name"`
	Slug      string          `json:"slug"`
	ViewType  string          `json:"view_type"`
	Config    json.RawMessage `json:"config"`
	IsDefault bool            `json:"is_default"`
	SortOrder int             `json:"sort_order"`
}

// publicShareViewType is the view_type a public payload carries. A calendar
// view has no public renderer, so a shared reader gets the list (TASK-4239);
// the calendar route itself is not reachable through a share token.
func publicShareViewType(viewType string) string {
	if viewType == models.CalendarViewType {
		return "list"
	}
	return viewType
}

// validateShareLinkOpts checks that share link creation constraints are sane.
// Returns an error message string (empty if valid).
func validateShareLinkOpts(expiresAt *string, maxViews *int) string {
	if expiresAt != nil {
		if _, err := time.Parse(time.RFC3339, *expiresAt); err != nil {
			return "expires_at must be a valid RFC3339 timestamp"
		}
	}
	if maxViews != nil && *maxViews <= 0 {
		return "max_views must be a positive integer"
	}
	return ""
}

// handleCreateShareLink creates a new share link for an item or collection.
// POST /workspaces/{ws}/items/{slug}/share-links or
// POST /workspaces/{ws}/collections/{collSlug}/share-links
func (s *Server) handleCreateItemShareLink(w http.ResponseWriter, r *http.Request) {
	if !requireMinRole(w, r, "owner") {
		return
	}
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	itemSlug := chi.URLParam(r, "itemSlug")
	// Creating a share link is a mutation: reject archived items with 409
	// (a public link to an archived item would 404 at resolve time anyway,
	// since the public resolver excludes soft-deleted items).
	item, err := s.store.ResolveItem(workspaceID, itemSlug)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if item == nil {
		s.writeItemResolveError(w, r, workspaceID, itemSlug)
		return
	}
	// BUG-1920: a workspace-role "owner" can be independently restricted
	// via collection_access="specific". Without this check, a restricted
	// owner could mint a public share-link token for an item in a
	// collection hidden from them — an exfiltration path.
	if !s.requireItemVisible(w, r, workspaceID, item) {
		return
	}

	var input struct {
		Password        secret.Secret `json:"password,omitempty"`
		ExpiresAt       *string       `json:"expires_at,omitempty"`
		MaxViews        *int          `json:"max_views,omitempty"`
		RequireAuth     bool          `json:"require_auth,omitempty"`
		RestrictToEmail string        `json:"restrict_to_email,omitempty"`
	}
	if err := decodeJSON(r, &input); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "bad_request", "Invalid JSON body")
		return
	}

	// Normalize and force require_auth when restrict_to_email is set —
	// otherwise the email restriction would be silently ignored.
	if input.RestrictToEmail != "" {
		input.RestrictToEmail = strings.ToLower(strings.TrimSpace(input.RestrictToEmail))
		input.RequireAuth = true
	}

	if msg := validateShareLinkOpts(input.ExpiresAt, input.MaxViews); msg != "" {
		writeError(w, http.StatusBadRequest, "bad_request", msg)
		return
	}

	if len(input.Password.Reveal()) > 72 {
		writeError(w, http.StatusBadRequest, "bad_request", "Share password must be at most 72 bytes")
		return
	}

	opts := &store.ShareLinkOptions{
		Password:        input.Password.Reveal(),
		ExpiresAt:       input.ExpiresAt,
		MaxViews:        input.MaxViews,
		RequireAuth:     input.RequireAuth,
		RestrictToEmail: input.RestrictToEmail,
	}

	link, err := s.store.CreateShareLink(workspaceID, "item", item.ID, "view", currentUserID(r), opts)
	if writeAccountDisabledIf(w, err) {
		return
	}
	if err != nil {
		writeInternalError(w, err)
		return
	}

	if s.baseURL != "" {
		link.URL = s.baseURL + "/s/" + link.Token
	}
	link.TargetTitle = item.Title

	writeJSON(w, http.StatusCreated, link)
}

func (s *Server) handleCreateCollectionShareLink(w http.ResponseWriter, r *http.Request) {
	if !requireMinRole(w, r, "owner") {
		return
	}
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	collSlug := chi.URLParam(r, "collSlug")
	coll, err := s.store.GetCollectionBySlug(workspaceID, collSlug)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if coll == nil {
		writeError(w, http.StatusNotFound, "not_found", "Collection not found")
		return
	}
	if !s.requireCollectionFullyVisible(w, r, workspaceID, coll) {
		return
	}

	var collInput struct {
		Password        secret.Secret `json:"password,omitempty"`
		ExpiresAt       *string       `json:"expires_at,omitempty"`
		MaxViews        *int          `json:"max_views,omitempty"`
		RequireAuth     bool          `json:"require_auth,omitempty"`
		RestrictToEmail string        `json:"restrict_to_email,omitempty"`
	}
	if err := decodeJSON(r, &collInput); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "bad_request", "Invalid JSON body")
		return
	}

	// Normalize and force require_auth when restrict_to_email is set
	if collInput.RestrictToEmail != "" {
		collInput.RestrictToEmail = strings.ToLower(strings.TrimSpace(collInput.RestrictToEmail))
		collInput.RequireAuth = true
	}

	if msg := validateShareLinkOpts(collInput.ExpiresAt, collInput.MaxViews); msg != "" {
		writeError(w, http.StatusBadRequest, "bad_request", msg)
		return
	}

	if len(collInput.Password.Reveal()) > 72 {
		writeError(w, http.StatusBadRequest, "bad_request", "Share password must be at most 72 bytes")
		return
	}

	collOpts := &store.ShareLinkOptions{
		Password:        collInput.Password.Reveal(),
		ExpiresAt:       collInput.ExpiresAt,
		MaxViews:        collInput.MaxViews,
		RequireAuth:     collInput.RequireAuth,
		RestrictToEmail: collInput.RestrictToEmail,
	}

	link, err := s.store.CreateShareLink(workspaceID, "collection", coll.ID, "view", currentUserID(r), collOpts)
	if writeAccountDisabledIf(w, err) {
		return
	}
	if err != nil {
		writeInternalError(w, err)
		return
	}

	if s.baseURL != "" {
		link.URL = s.baseURL + "/s/" + link.Token
	}
	link.TargetTitle = coll.Name

	writeJSON(w, http.StatusCreated, link)
}

// handleListItemShareLinks lists share links for an item.
func (s *Server) handleListItemShareLinks(w http.ResponseWriter, r *http.Request) {
	if !requireMinRole(w, r, "owner") {
		return
	}
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	itemSlug := chi.URLParam(r, "itemSlug")
	// Listing share links is read-only, so an archived item resolves (200)
	// like the main GET; a genuinely-missing item still 404s.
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

	links, err := s.store.ListShareLinks("item", item.ID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if links == nil {
		links = []models.ShareLink{}
	}
	writeJSON(w, http.StatusOK, links)
}

func (s *Server) handleListCollectionShareLinks(w http.ResponseWriter, r *http.Request) {
	if !requireMinRole(w, r, "owner") {
		return
	}
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	collSlug := chi.URLParam(r, "collSlug")
	coll, err := s.store.GetCollectionBySlug(workspaceID, collSlug)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if coll == nil {
		writeError(w, http.StatusNotFound, "not_found", "Collection not found")
		return
	}
	if !s.requireCollectionFullyVisible(w, r, workspaceID, coll) {
		return
	}

	links, err := s.store.ListShareLinks("collection", coll.ID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if links == nil {
		links = []models.ShareLink{}
	}
	writeJSON(w, http.StatusOK, links)
}

// handleDeleteShareLink deletes a share link.
func (s *Server) handleDeleteShareLink(w http.ResponseWriter, r *http.Request) {
	if !requireMinRole(w, r, "owner") {
		return
	}
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	linkID := chi.URLParam(r, "linkID")

	// BUG-1923: this handler operated on the link ID directly with no
	// visibility check on the underlying target — a restricted owner who
	// knew a link ID could delete a share link on a hidden item/collection.
	// Resolve the link and its target before deleting.
	link, err := s.store.GetShareLink(linkID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if link == nil || link.WorkspaceID != workspaceID {
		writeError(w, http.StatusNotFound, "not_found", "Share link not found")
		return
	}
	if !s.requireShareLinkTargetVisible(w, r, workspaceID, link) {
		return
	}

	if err := s.store.DeleteShareLink(linkID, workspaceID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "not_found", "Share link not found")
		} else {
			writeInternalError(w, err)
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// requireShareLinkTargetVisible resolves a share link's target (item or
// collection) and gates on the appropriate visibility check (BUG-1923).
// Item-scoped links go through requireItemVisible; collection-scoped links
// go through the STRICTER requireCollectionFullyVisible, matching the
// minting/listing gates (BUG-1920) so an item-level grant can't promote to
// collection-wide share-link operations. Writes a 404 and returns false if
// the target is missing (never existed / wrong workspace) or not visible;
// callers should invoke this immediately after confirming the link belongs
// to the workspace.
//
// Both target lookups deliberately include soft-deleted parents
// (GetItemIncludeDeleted / GetCollectionAnyState, not their deleted_at-
// filtered counterparts): DeleteItem/DeleteCollection soft-delete and do
// NOT cascade-delete share_links, so a share link on an archived item or
// collection must stay both revocable (handleDeleteShareLink) and
// inspectable (handleShareLinkViews) — gating on the filtered getters would
// permanently strand the link the moment its target is archived.
func (s *Server) requireShareLinkTargetVisible(w http.ResponseWriter, r *http.Request, workspaceID string, link *models.ShareLink) bool {
	switch link.TargetType {
	case "item":
		item, err := s.store.GetItemIncludeDeleted(link.TargetID)
		if err != nil {
			writeInternalError(w, err)
			return false
		}
		if item == nil {
			writeError(w, http.StatusNotFound, "not_found", "Share link not found")
			return false
		}
		return s.requireItemVisible(w, r, workspaceID, item)
	case "collection":
		coll, err := s.store.GetCollectionAnyState(link.TargetID)
		if err != nil {
			writeInternalError(w, err)
			return false
		}
		if coll == nil {
			writeError(w, http.StatusNotFound, "not_found", "Share link not found")
			return false
		}
		return s.requireCollectionFullyVisible(w, r, workspaceID, coll)
	default:
		// Fail closed on an unrecognized target type rather than assume
		// visibility — the model only allows "item"/"collection" today.
		writeError(w, http.StatusNotFound, "not_found", "Share link not found")
		return false
	}
}

// publicShareItemDTO projects an item down to the fields an ANONYMOUS visitor
// may see. It is an explicit allow-list and must stay one: this payload is
// served to whoever holds the link, with no membership, no grants and no
// consent scope behind it.
//
// It exists as a named function rather than an inline literal so the
// projection can be exercised directly — a test can hand it an item with
// privileged fields already populated and assert they do not come out the
// other side. Inline, the only reachable test was an end-to-end one against
// whatever the store happened to return, which passes vacuously whenever the
// fixture cannot populate the field under suspicion.
//
// NEVER replace this with the item itself. In particular it must never carry
// models.Item.MovedTo, the ACL-gated cross-workspace destination pointer
// (PLAN-2357 / TASK-2359): that block is revealed only after authorizing a
// specific caller's read access to the destination ITEM, and an anonymous
// share-link visitor has no identity to authorize. Swapping this for
// `writeJSON(w, ..., item)` would publish destinations on every public share
// link. TestMovedTo_ShareLinkNeverCarriesPointer pins both the key set and
// that specific omission.
// publicShareFieldDef is what a single-item share tells its reader about one
// field (TASK-2248 U3, audit C121). The direct item share used to carry no
// schema at all, so its field chips printed raw keys (`in_progress`) with no
// colour, while the same item expanded in a COLLECTION share rendered them
// properly. It is deliberately NOT the FieldDef: a link to one item never
// disclosed its collection's schema, so this carries only what renders the
// values the item already shows. There are no option lists, no relation
// target, no defaults and no validation rules. TerminalOptions is at most the
// item's own current value, and only when that value is terminal, because
// that is the one fact the chip colour needs.
type publicShareFieldDef struct {
	Key             string   `json:"key"`
	Label           string   `json:"label"`
	Type            string   `json:"type"`
	TerminalOptions []string `json:"terminal_options,omitempty"`
}

// publicShareFieldDefs returns, in schema order, the defs for the fields the
// item CARRIES A VALUE for. Computed fields are left out, as the collection
// share's expansion leaves them out. Returns nil when there is nothing to
// describe, or when the schema or the fields do not parse, so the caller omits
// the key and the page falls back to printing the values as it always did.
func publicShareFieldDefs(schemaJSON, fieldsJSON string) []publicShareFieldDef {
	s := strings.TrimSpace(schemaJSON)
	f := strings.TrimSpace(fieldsJSON)
	if s == "" || f == "" {
		return nil
	}
	var schema models.CollectionSchema
	if err := models.UnmarshalItemFieldSchema([]byte(s), &schema); err != nil {
		return nil
	}
	var values map[string]any
	if err := json.Unmarshal([]byte(f), &values); err != nil {
		return nil
	}
	var defs []publicShareFieldDef
	for _, fd := range schema.Fields {
		if fd.Computed {
			continue
		}
		v, ok := values[fd.Key]
		if !ok || v == nil {
			continue
		}
		if str, isStr := v.(string); isStr && strings.TrimSpace(str) == "" {
			continue
		}
		def := publicShareFieldDef{Key: fd.Key, Label: fd.Label, Type: fd.Type}
		if str, isStr := v.(string); isStr {
			for _, t := range fd.TerminalOptions {
				if t == str {
					def.TerminalOptions = []string{str}
					break
				}
			}
		}
		defs = append(defs, def)
	}
	return defs
}

func publicShareItemDTO(item *models.Item) map[string]interface{} {
	dto := map[string]interface{}{
		"title":           item.Title,
		"content":         item.Content,
		"fields":          item.Fields,
		"ref":             item.Ref,
		"collection_name": item.CollectionName,
		"collection_icon": item.CollectionIcon,
	}
	// BUG-3000. This DTO is an explicit allow-list, so it does NOT inherit
	// models.Item's staleness marker the way every struct-serialising door does —
	// and a public share is the door whose reader is LEAST able to notice on their
	// own: an anonymous viewer has no editor, no op-log, and nothing to compare
	// against.
	//
	// Added only when set, which keeps the key set byte-identical in the common
	// case — the property TestMovedTo_ShareLinkNeverCarriesPointer pins, and which
	// this must not disturb.
	if item.ContentState != "" {
		dto["content_state"] = item.ContentState
	}
	return dto
}

// handleResolveShareLink is the /s/{token} route. It resolves a share link
// token and returns the shared content. Anonymous users are ALWAYS read-only (D8).
func (s *Server) handleResolveShareLink(w http.ResponseWriter, r *http.Request) {
	// Never cacheable, on every answer (BUG-3339): a cached 200 would keep
	// serving content after its workspace is deleted without reaching the
	// lookup below, and a cached 404 would outlive a restore. The attachment
	// route sets the same header.
	w.Header().Set("Cache-Control", "private, no-store")
	token := chi.URLParam(r, "token")
	if token == "" {
		writeError(w, http.StatusNotFound, "not_found", "Not found")
		return
	}

	// Look up the share link by token hash
	link, err := s.store.GetShareLinkByToken(token)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if link == nil {
		// Generic 404 — no info leakage about valid tokens
		writeError(w, http.StatusNotFound, "not_found", "Not found")
		return
	}

	// Validate constraints (expiry, max views)
	if err := s.store.ValidateShareLink(link); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "Not found")
		return
	}

	// Auth check first — prevent unauthenticated callers from probing
	// passwords (which burns bcrypt CPU) before being rejected by the gate.
	if link.RequireAuth {
		// A token pinned to another workspace counts as signed out here
		// (BUG-3982).
		user := signedInFor(r, link.WorkspaceID)
		if user == nil {
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"require_auth": true,
				"message":      "Authentication required to view this content",
			})
			return
		}
		// Restrict to specific email (stored normalized; normalize user email too).
		// BUG-3348: the address must be VERIFIED — anyone can register an
		// account under an address they do not own.
		if link.RestrictToEmail != "" && (!user.IsEmailVerified() || strings.ToLower(strings.TrimSpace(user.Email)) != link.RestrictToEmail) {
			writeError(w, http.StatusForbidden, "forbidden", "This link is restricted")
			return
		}
	}

	// Password check — via X-Share-Password header (never query string, to
	// avoid leaking passwords in logs, browser history, and referrers).
	if link.HasPassword {
		password := secret.New(r.Header.Get("X-Share-Password"))
		if password.IsZero() {
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"require_password": true,
				"message":          "Password required to view this content",
			})
			return
		}
		// Brute-force defense, two limiters charged BEFORE the bcrypt compare so
		// no keying trades one failure mode for another:
		//
		//   1. Per-share+IP bucket. Rejects a single grinder's flood cheaply
		//      (protecting bcrypt CPU) and turns the offline-fast attack into an
		//      online crawl. Keyed on SHA-256(share ID)+client address so the
		//      map holds no secret; clientIP reads the trusted-proxy value, so
		//      it can't be spoofed. The address is rateLimitAddr's: an IPv4
		//      address or an IPv6 /64 (BUG-3308), so viewers sharing one
		//      share one bucket, as viewers behind one NAT always did. Because
		//      it caps each address at a small burst, one caller can't drain
		//      the link-wide bucket below.
		//   2. Per-share AGGREGATE bucket (all IPs), keyed on SHA-256(share ID),
		//      charged only after the per-IP gate passes. A botnet rotating
		//      addresses gets a fresh per-IP burst from each, so the per-IP
		//      layer alone can't cap link-wide guessing — this does, capping the
		//      guess rate (and bcrypt CPU) at the bucket's rate across all IPs.
		//      Charging it before the compare (like login's per-email AuthEmail
		//      gate) means an exhausted link blocks even a would-be-correct
		//      guess, so there's no password oracle. Its burst is sized so
		//      ordinary multi-viewer traffic never trips it, and the per-IP gate
		//      ahead of it means exhausting it takes a genuine botnet, not one
		//      caller — the residual lockout is a self-healing botnet-only case,
		//      the same bounded tradeoff AuthEmail accepts.
		shareKeyHash := sha256.Sum256([]byte(link.ID))
		shareKeyHex := hex.EncodeToString(shareKeyHash[:])
		if s.rateLimiters != nil && s.rateLimiters.SharePasswordIP != nil {
			key := "sp:" + shareKeyHex + ":" + rateLimitAddr(clientIP(r))
			if !s.rateLimiters.SharePasswordIP.allow(key) {
				slog.Warn("rate limited", "share_link_id", link.ID, "limiter", "share_password_ip")
				writeRateLimitResponse(w, s.rateLimiters.SharePasswordIP.config)
				return
			}
		}
		if s.rateLimiters != nil && s.rateLimiters.SharePasswordShare != nil {
			key := "sps:" + shareKeyHex
			if !s.rateLimiters.SharePasswordShare.allow(key) {
				slog.Warn("rate limited", "share_link_id", link.ID, "limiter", "share_password_share")
				writeRateLimitResponse(w, s.rateLimiters.SharePasswordShare.config)
				return
			}
		}
		if !s.store.ValidateShareLinkPassword(link, password.Reveal()) {
			writeError(w, http.StatusForbidden, "forbidden", "Incorrect password")
			return
		}
	}

	// The target must be live BEFORE a view is charged (BUG-3635): an archived
	// item or collection serves nothing, and a refused request must not spend
	// max_views, or restoring the target would leave the link exhausted.
	liveItem, ok := s.shareTargetLive(link)
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "Not found")
		return
	}

	// Atomically record the view and enforce max_views
	fingerprint := clientIP(r)
	userID := ""
	if user := signedInFor(r, link.WorkspaceID); user != nil {
		userID = user.ID
	}
	allowed, err := s.store.RecordShareLinkView(link.ID, fingerprint, userID, link.MaxViews)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if !allowed {
		// max_views reached — treat as expired
		writeError(w, http.StatusNotFound, "not_found", "Not found")
		return
	}

	// Resolve and return the shared content using public DTOs
	// to avoid leaking internal IDs, creator info, and other sensitive fields.
	switch link.TargetType {
	case "item":
		// Live item AND live collection, checked above by shareTargetLive: the
		// same check the attachment endpoint uses, so the two public doors
		// cannot disagree (BUG-3635).
		item := liveItem
		resp := map[string]interface{}{
			"type":       "item",
			"item":       publicShareItemDTO(item),
			"permission": "view",
			"share_link": map[string]interface{}{
				"target_type": link.TargetType,
			},
		}
		// Renderable image-attachment refs embedded in the item's content
		// (BUG-2389 2b / TASK-2637). Omitted entirely when nothing is
		// renderable, so the page falls back to the honest placeholder.
		if refs := s.mintShareAttachmentRefs(r.Context(), link, item.Content); refs != nil {
			resp["attachment_refs"] = refs
		}
		// Beside the item, not inside it: the item DTO's key set is pinned
		// (TestMovedTo_ShareLinkNeverCarriesPointer). Scoped by the item's
		// own collection ID. A lookup failure omits the key rather than
		// failing the share, which then renders exactly as it did before U3.
		if coll, err := s.store.GetCollection(item.CollectionID); err == nil && coll != nil {
			if defs := publicShareFieldDefs(coll.Schema, item.Fields); defs != nil {
				resp["field_defs"] = defs
			}
		}
		writeJSON(w, http.StatusOK, resp)

	case "collection":
		coll, err := s.store.GetCollection(link.TargetID)
		if err != nil || coll == nil {
			writeError(w, http.StatusNotFound, "not_found", "Not found")
			return
		}
		// Scoped by the link's collection ID, never its slug: a slug freed
		// and re-taken by another collection would otherwise serve that
		// collection's items through a public link (BUG-2631).
		// The owner's arranged order (BUG-3530): the manual order every
		// collection page opens in, sort_order then oldest first then id, the
		// web comparator's and the server's child-list order (BUG-3527). The
		// share page renders items in the order they arrive, because the public
		// payload carries no sort columns. ListItems' default (pinned, then
		// updated_at DESC) reshuffled a shared collection on every edit.
		// Bounded and paged (BUG-3792): an anonymous reader used to get every
		// item with its body in one response. The order ends on the id, so
		// offset pages neither repeat nor skip rows. _num (the item number)
		// comes first, so same-second ties match the board's manual order
		// (BUG-4005).
		limit, offset := parseListWindow(r)
		items, err := s.store.ListItems(link.WorkspaceID, models.ItemListParams{
			ScopeCollectionID: coll.ID,
			Sort:              "sort_order:asc,created_at:asc,_num:asc,_id:asc",
			Limit:             limit + 1,
			Offset:            offset,
		})
		if err != nil {
			writeInternalError(w, err)
			return
		}
		hasMore := len(items) > limit
		items = setListWindowHeaders(w, items, limit, offset)
		// Build public item list with only safe fields. content is the
		// item's markdown body, included so the public viewer can render an
		// inline read-only row expand (TASK-1678 / TASK-1684) without a
		// second round-trip. No internal IDs, creator, or timestamps.
		publicItems := make([]map[string]interface{}, 0, len(items))
		for _, it := range items {
			publicItem := map[string]interface{}{
				"title":   it.Title,
				"ref":     it.Ref,
				"fields":  it.Fields,
				"content": it.Content,
			}
			// BUG-3000, and the SAME door class as publicShareItemDTO above — this
			// one was missed when that one was folded in. Both build an explicit
			// allow-list, so neither inherits models.Item's staleness marker the way
			// a struct-serialising door does, and both serve an ANONYMOUS reader who
			// has no editor, no op-log and nothing to compare against.
			//
			// Set only when non-empty, exactly as its sibling: the key set stays
			// byte-identical whenever the row is current, which is the common case.
			//
			// If a third allow-list over item bodies ever appears, these should
			// become one helper rather than a third copy of this comment.
			if it.ContentState != "" {
				publicItem["content_state"] = it.ContentState
			}
			publicItems = append(publicItems, publicItem)
		}

		// Public collection DTO. settings/schema are emitted as parsed JSON
		// objects (not raw strings) so the public viewer can render the
		// owner's chosen view type, grouping, labels, and status colors.
		// settings is projected to the presentation-only view fields —
		// quick_actions and content_template are deliberately omitted, as
		// they're authoring affordances an anonymous viewer has no use for.
		publicCollection := map[string]interface{}{
			"name":        coll.Name,
			"icon":        coll.Icon,
			"description": coll.Description,
		}
		if s := strings.TrimSpace(coll.Settings); s != "" {
			var settings models.CollectionSettings
			if err := json.Unmarshal([]byte(s), &settings); err == nil {
				publicCollection["settings"] = publicCollectionSettings{
					Layout:       settings.Layout,
					DefaultView:  settings.DefaultView,
					BoardGroupBy: settings.BoardGroupBy,
					ListSortBy:   settings.ListSortBy,
					ListGroupBy:  settings.ListGroupBy,
				}
			}
		}
		if s := strings.TrimSpace(coll.Schema); s != "" {
			var schema models.CollectionSchema
			if err := models.UnmarshalItemFieldSchema([]byte(s), &schema); err == nil {
				publicCollection["schema"] = schema
			}
		}

		// Saved views power the read-only view switcher (TASK-1681 →
		// TASK-1682). Projected to a public shape — internal UUIDs and
		// timestamps stripped, config parsed to an object. ListViews returns
		// them ordered by sort_order; we always emit an array (never null) so
		// the switcher can fall back to settings.default_view when empty.
		views, err := s.store.ListViews(link.WorkspaceID, coll.ID)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		publicViews := make([]publicShareView, 0, len(views))
		for _, v := range views {
			config := json.RawMessage("{}")
			publicConfig := stripReservedUnparentedViewFilter(v.Config)
			if c := strings.TrimSpace(publicConfig); c != "" && json.Valid([]byte(c)) {
				config = json.RawMessage(c)
			}
			publicViews = append(publicViews, publicShareView{
				Name:      v.Name,
				Slug:      v.Slug,
				ViewType:  publicShareViewType(v.ViewType),
				Config:    config,
				IsDefault: v.IsDefault,
				SortOrder: v.SortOrder,
			})
		}
		publicCollection["views"] = publicViews

		collResp := map[string]interface{}{
			"type":       "collection",
			"collection": publicCollection,
			"items":      publicItems,
			// The page's place in the list (BUG-3792); the viewer asks again
			// with ?offset=next_offset until has_more is false.
			"has_more":    hasMore,
			"next_offset": offset + len(items),
			"permission":  "view",
			"share_link": map[string]interface{}{
				"target_type": link.TargetType,
			},
		}
		// Renderable image-attachment refs across every shared item's content
		// (BUG-2389 2b / TASK-2637). Anchoring for a collection share accepts
		// any item IN the collection, enforced per-attachment in
		// shareAttachmentAnchors.
		contents := make([]string, 0, len(items))
		for _, it := range items {
			contents = append(contents, it.Content)
		}
		if refs := s.mintShareAttachmentRefs(r.Context(), link, contents...); refs != nil {
			collResp["attachment_refs"] = refs
		}
		writeJSON(w, http.StatusOK, collResp)

	default:
		writeError(w, http.StatusNotFound, "not_found", "Not found")
	}
}

// shareAttachmentRef is the per-attachment entry in a share payload's
// `attachment_refs` map (BUG-2389 2b / TASK-2637). Its PRESENCE (keyed by
// attachment UUID) tells the public share page an embedded reference is
// renderable: it anchors to the shared target, is a live image, and has the
// rendered variant the byte endpoint serves. The frontend builds the
// `<img src>` from the key + Sig; unreferenced/unanchored UUIDs are simply
// absent, and the page renders the honest "not available" placeholder.
type shareAttachmentRef struct {
	// Sig is the signed query fragment ("exp=<unix>&sig=<hex>") a PROTECTED
	// link's asset URL must carry; empty for PLAIN links, which need no
	// signature. The frontend merges it with the variant param.
	Sig string `json:"sig,omitempty"`
	// MimeType / Filename / Width / Height are the minimal metadata the
	// client resolver needs to render the embed (image gate, alt fallback,
	// layout reservation). Width/Height are the VARIANT's dimensions — that
	// is the image actually served — so the reserved box matches the bytes.
	MimeType string `json:"mime_type"`
	Filename string `json:"filename"`
	Width    *int   `json:"width,omitempty"`
	Height   *int   `json:"height,omitempty"`
}

// mintShareAttachmentRefs builds the `attachment_refs` map for a resolved
// share payload. It scans the shared content bodies for pad-attachment
// references and, for each one that ANCHORS to this link's target, is a
// LIVE IMAGE, and HAS the rendered variant the endpoint serves, emits a ref.
// For PROTECTED links each ref carries a short-lived HMAC signature (fork-2
// Option C); for PLAIN links Sig stays empty (fork-1). Returns nil when
// nothing is renderable, so the payload omits the key entirely.
//
// Anchoring reuses shareAttachmentAnchors — the SAME predicate the byte
// endpoint enforces — so the mint side can never advertise a ref the serve
// side would reject, and vice-versa.
func (s *Server) mintShareAttachmentRefs(ctx context.Context, link *models.ShareLink, contents ...string) map[string]shareAttachmentRef {
	seen := make(map[string]struct{})
	var uuids []string
	for _, content := range contents {
		for _, id := range render.ExtractAttachmentRefs(content) {
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			uuids = append(uuids, id)
		}
	}
	if len(uuids) == 0 {
		return nil
	}

	protected := link.HasPassword || link.RequireAuth
	var exp int64
	var expStr string
	if protected {
		exp = time.Now().Add(shareAssetSigTTL).Unix()
		expStr = strconv.FormatInt(exp, 10)
	}

	// One deadline for every decode-slot wait in this resolve: behind a
	// queue of background derives (a bulk upload or import) the page falls
	// back to placeholders rather than stalling. It bounds only the wait;
	// a derive that got its slot runs to completion.
	deriveCtx, cancelDerive := context.WithTimeout(ctx, shareDeriveSlotWait)
	defer cancelDerive()

	refs := make(map[string]shareAttachmentRef)
	for _, id := range uuids {
		att, err := s.store.GetAttachment(id)
		if err != nil || !s.shareAttachmentAnchors(link, att) {
			continue
		}
		variant, err := s.store.GetAttachmentVariant(link.WorkspaceID, att.ID, shareAssetVariant)
		if err == nil && variant == nil {
			// No derived variant yet: a legacy attachment (uploaded before
			// thumb-md was always-derived, or a small source under the old
			// skip rule), or a fresh upload whose background derive has not
			// run. Derive it NOW — synchronously, so this first resolve
			// renders the image rather than a placeholder. deriveThumbnails is
			// idempotent (TASK-2637 / fork-3 Option C: a share viewer must
			// never receive an original, so we derive rather than fall back).
			s.deriveThumbnailsCtx(deriveCtx, att.ID)
			variant, err = s.store.GetAttachmentVariant(link.WorkspaceID, att.ID, shareAssetVariant)
		}
		if err != nil || variant == nil {
			// Still nothing (derivation unsupported/failed, e.g. a format the
			// processor can't decode) — don't advertise it; the page shows the
			// honest placeholder. Never an original.
			continue
		}
		ref := shareAttachmentRef{
			MimeType: att.MimeType,
			Filename: att.Filename,
			Width:    variant.Width,
			Height:   variant.Height,
		}
		if protected {
			sig := signShareAsset(s.shareAssetSecret, link.ID, att.ID, exp)
			if sig == "" {
				// Secret unset (a Server that never had it set; production
				// sets it on every install, BUG-3305): cannot mint a
				// protected ref. Omit it — the page degrades to
				// the #1135 placeholder, NEVER an unsigned bare URL (fork-2
				// fallback boundary).
				continue
			}
			ref.Sig = "exp=" + expStr + "&sig=" + sig
		}
		refs[att.ID] = ref
	}
	if len(refs) == 0 {
		return nil
	}
	return refs
}

// handleShareLinkViews returns view history for a share link.
// GET /workspaces/{ws}/share-links/{linkID}/views
func (s *Server) handleShareLinkViews(w http.ResponseWriter, r *http.Request) {
	if !requireMinRole(w, r, "owner") {
		return
	}
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	linkID := chi.URLParam(r, "linkID")
	link, err := s.store.GetShareLink(linkID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if link == nil || link.WorkspaceID != workspaceID {
		writeError(w, http.StatusNotFound, "not_found", "Share link not found")
		return
	}
	// BUG-1923: this handler already resolved the link but never checked
	// visibility on its target — a restricted owner who knew a link ID
	// could read view-history metadata for a hidden item/collection.
	if !s.requireShareLinkTargetVisible(w, r, workspaceID, link) {
		return
	}

	const maxViewLimit = 1000
	limit := 100
	if l := r.URL.Query().Get("limit"); l != "" {
		if parsed, err := strconv.Atoi(l); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	if limit > maxViewLimit {
		limit = maxViewLimit
	}

	views, err := s.store.ListShareLinkViews(linkID, limit)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if views == nil {
		views = []models.ShareLinkView{}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"views":          views,
		"total_views":    link.ViewCount,
		"unique_viewers": link.UniqueViewers,
		"last_viewed_at": link.LastViewedAt,
	})
}
