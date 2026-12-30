package server

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	// r.URL.Query() drops a pair it cannot decode (a bad escape, a bare
	// semicolon), which would silently drop a field filter and widen the
	// results (BUG-3711), so a query string that does not parse is refused.
	if _, err := url.ParseQuery(r.URL.RawQuery); err != nil {
		writeError(w, http.StatusBadRequest, "validation_error", "invalid search query: "+err.Error())
		return
	}
	query := r.URL.Query().Get("q")
	if query == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "Query parameter 'q' is required")
		return
	}

	params := store.SearchParams{
		Query:      query,
		Workspace:  r.URL.Query().Get("workspace"),
		Collection: r.URL.Query().Get("collection"),
		// TASK-2864: soft-deleted items too, under the same permission
		// filter, as the item index's include_archived does.
		IncludeArchived: r.URL.Query().Get("include_archived") == "true",
		// TASK-5111: the item list's non_terminal (handlers_items.go,
		// BUG-2001): only items not in their collection's terminal state.
		// Only "true" turns it on, as on list.
		NonTerminal: r.URL.Query().Get("non_terminal") == "true",
	}

	// Parse field filters: status, priority as top-level params,
	// plus generic field.* params (e.g. field.category=backend).
	fieldFilters := make(map[string]string)
	if v := r.URL.Query().Get("status"); v != "" {
		fieldFilters["status"] = v
	}
	if v := r.URL.Query().Get("priority"); v != "" {
		fieldFilters["priority"] = v
	}
	queryParams := r.URL.Query()
	var fieldParamKeys []string
	for key, values := range queryParams {
		if strings.HasPrefix(key, "field.") && len(values) > 0 && values[0] != "" {
			fieldParamKeys = append(fieldParamKeys, key)
		}
	}
	sort.Strings(fieldParamKeys)
	for _, key := range fieldParamKeys {
		fieldKey := strings.TrimPrefix(key, "field.")
		if !store.IsValidFieldKey(fieldKey) {
			writeError(w, http.StatusBadRequest, "validation_error", fmt.Sprintf("invalid search filter %q: a field key may hold only letters, digits, '_' and '-'", fieldKey))
			return
		}
		fieldFilters[fieldKey] = queryParams[key][0]
	}
	if len(fieldFilters) > 0 {
		params.FieldFilters = fieldFilters
	}

	// Parse pagination params
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			params.Limit = n
		}
	}
	if v := r.URL.Query().Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			params.Offset = n
		}
	}

	// Parse sort params
	params.Sort = r.URL.Query().Get("sort")
	params.Order = r.URL.Query().Get("order")

	// Normalize defaults early so early-return paths have correct values.
	params.Normalize()

	// The workspaces this search admitted, by ID, each through
	// searchAccessFor below. A result names its workspace from here and
	// nowhere else (TASK-3604): a row in a workspace not admitted is
	// dropped, not labelled.
	admitted := map[string]*models.Workspace{}
	empty := func() {
		writeJSON(w, http.StatusOK, &store.SearchResponse{
			Results: []store.SearchResult{},
			Limit:   params.Limit,
			Offset:  params.Offset,
		})
	}

	// /search is not behind RequireWorkspaceAccess, so it decides access
	// itself, through searchAccessFor, which reaches the same answer that
	// middleware would for each workspace (BUG-3331). A workspace the caller
	// cannot read contributes nothing; the answer is an empty result, never a
	// 403, so a slug's existence is not confirmed (the BUG-2102 shape).
	if params.Workspace != "" {
		// A workspace-pinned token naming any other workspace is refused
		// (BUG-3982), BEFORE the slug is resolved, so the answer is the same
		// for a workspace that exists and one that does not. This is the one
		// search refusal that is a 403: the caller can fix it, and it learns
		// nothing about the workspace it named. An unscoped search narrows to
		// the pin silently, through the allow-list.
		if pin := tokenPinFrom(r.Context()); pin != nil && !s.pinAdmitsWorkspaceRef(pin, params.Workspace) {
			writeTokenWorkspaceDenied(w, r)
			return
		}
		ws, err := s.store.GetWorkspaceBySlug(params.Workspace)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		if ws == nil {
			empty()
			return
		}
		// OAuth consent scoping (BUG-2102), checked here as well as in
		// searchAccessFor so the enforcement is visible at the handler.
		if !tokenAllowedWorkspaceMatches(r.Context(), ws.Slug) {
			empty()
			return
		}
		// Named-workspace search explicitly honors an open support grant (and
		// records a "search" use, never storing search text). Membership wins
		// inside SupportViewQ; support view wins over shares when not a member.
		// Unscoped fan-out and /me/recent-items never honor support grants.
		var access searchAccess
		grant, svErr := s.supportViewQ(s.store.Q(), r, ws.ID)
		if svErr != nil {
			writeInternalError(w, svErr)
			return
		}
		if grant != nil {
			if recErr := s.recordSupportUse(r, grant, models.SupportAccessKindSearch, "", ""); recErr != nil {
				writeSupportAccessUnavailable(w)
				return
			}
			access = searchAccess{unrestricted: true}
		} else {
			access, err = s.searchAccessFor(r, ws)
			if err != nil {
				writeInternalError(w, err)
				return
			}
		}
		if access.none() {
			empty()
			return
		}
		params.Unrestricted = access.unrestricted
		params.CollectionIDs = access.collectionIDs
		params.ItemIDs = access.itemIDs
		admitted[ws.ID] = ws
	} else {
		workspaces, err := s.searchFanOutWorkspaces(r)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		allUnrestricted := true
		for _, ws := range workspaces {
			access, err := s.searchAccessFor(r, ws)
			if err != nil {
				writeInternalError(w, err)
				return
			}
			if access.none() {
				continue
			}
			params.WorkspaceIDs = append(params.WorkspaceIDs, ws.ID)
			admitted[ws.ID] = ws
			if access.unrestricted {
				// Collection IDs are unique across workspaces, so a full-access
				// workspace joins the union as all of its collections.
				collIDs, err := s.store.LiveCollectionIDs(ws.ID)
				if err != nil {
					writeInternalError(w, err)
					return
				}
				params.CollectionIDs = append(params.CollectionIDs, collIDs...)
				continue
			}
			allUnrestricted = false
			params.CollectionIDs = append(params.CollectionIDs, access.collectionIDs...)
			params.ItemIDs = append(params.ItemIDs, access.itemIDs...)
		}
		if len(params.WorkspaceIDs) == 0 {
			empty()
			return
		}
		if allUnrestricted {
			// Every workspace in scope is fully visible: scope by workspace
			// alone, as the named-workspace path does for full access.
			params.Unrestricted = true
			params.CollectionIDs = nil
			params.ItemIDs = nil
		}
	}

	// BUG-2659: resolve the collection filter the way the item handlers
	// resolve a collection (exact match first, then the singular/alias
	// fallback, an archived name still claiming itself), once per workspace
	// in scope. A literal `c.slug = ?` answered a shorthand with nothing, so
	// clients normalised before sending, which let `tasks` shadow a real
	// collection named `task`.
	if params.Collection != "" {
		ids, rerr := s.resolveSearchCollectionFilter(params)
		if rerr != nil {
			writeInternalError(w, rerr)
			return
		}
		if len(ids) == 0 {
			writeJSON(w, http.StatusOK, &store.SearchResponse{
				Results: []store.SearchResult{},
				Limit:   params.Limit,
				Offset:  params.Offset,
			})
			return
		}
		params.CollectionFilterIDs = ids
		params.Collection = ""
	}

	resp, err := s.store.Search(params)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if resp != nil && resp.Facets != nil && len(resp.Facets.WorkspaceCounts) > 0 {
		wsFacets := make(map[string]int)
		for wsID, count := range resp.Facets.WorkspaceCounts {
			if count <= 0 {
				continue
			}
			ws := admitted[wsID]
			if ws == nil || ws.Slug == "" {
				continue
			}
			wsFacets[ws.Slug] = count
		}
		if len(wsFacets) > 0 {
			resp.Facets.Workspaces = wsFacets
		}
	}
	if resp != nil && len(resp.Results) > 0 {
		resp.Results = s.labelSearchResults(resp.Results, admitted)
	}
	if resp != nil && len(resp.Results) > 0 {
		// SPEC-6 U9c: a result row is the item as a GET serves it.
		items := make([]models.Item, len(resp.Results))
		for i := range resp.Results {
			items[i] = resp.Results[i].Item
		}
		s.hydrateItemsAppAttribution(items)
		for i := range resp.Results {
			resp.Results[i].Item.ViaApp, resp.Results[i].Item.ViaAppName = items[i].ViaApp, items[i].ViaAppName
		}
	}

	writeJSON(w, http.StatusOK, resp)
}

// resolveSearchCollectionFilter resolves params.Collection in every workspace
// the search is scoped to, and returns the matched collection IDs (at most one
// per workspace). The scope mirrors the store's: a named workspace, else the
// caller's scoped workspace IDs, else (no user: the fresh-install window)
// every workspace. Resolution does not consult visibility; the permission
// filter the store applies alongside it still does, so resolving to a
// collection the caller cannot see yields no rows rather than another
// collection's.
func (s *Server) resolveSearchCollectionFilter(params store.SearchParams) ([]string, error) {
	var wsIDs []string
	switch {
	case params.Workspace != "":
		ws, err := s.store.GetWorkspaceBySlug(params.Workspace)
		if err != nil {
			return nil, err
		}
		if ws != nil {
			wsIDs = []string{ws.ID}
		}
	case len(params.WorkspaceIDs) > 0:
		wsIDs = params.WorkspaceIDs
	default:
		all, err := s.store.ListWorkspaces()
		if err != nil {
			return nil, err
		}
		for _, ws := range all {
			wsIDs = append(wsIDs, ws.ID)
		}
	}
	ids := []string{}
	for _, wsID := range wsIDs {
		coll, err := s.resolveItemCollectionSlug(wsID, params.Collection)
		if err != nil {
			return nil, err
		}
		if coll != nil {
			ids = append(ids, coll.ID)
		}
	}
	return ids, nil
}

// searchAccess is what one caller may read in one workspace through /search
// (BUG-3331): everything, nothing, or the union of whole collections and
// individually granted items.
type searchAccess struct {
	unrestricted  bool
	collectionIDs []string
	itemIDs       []string
}

func (a searchAccess) none() bool {
	return !a.unrestricted && len(a.collectionIDs) == 0 && len(a.itemIDs) == 0
}

// allows reports whether an item in a collection is within the access.
func (a searchAccess) allows(collectionID, itemID string) bool {
	return a.unrestricted || slices.Contains(a.collectionIDs, collectionID) || slices.Contains(a.itemIDs, itemID)
}

// searchAccessFor decides what the caller may read in ws, reaching the same
// answer RequireWorkspaceAccess and the item routes' visibility filters reach,
// because /search is mounted outside that middleware and must not be a wider
// door than the item routes:
//
//   - The fresh-install window (no users at all) reads everything.
//   - A request with no user is a legacy workspace-scoped token: its own
//     workspace in full, nothing else.
//   - A token whose consent allow-list excludes ws reads nothing (BUG-2102),
//     checked before anything else.
//   - A bearer-authenticated platform admin is membership-only: no shares.
//   - A member with "all" collection access reads everything; a restricted
//     member reads their listed collections and anything granted to them.
//     System collections are listed like any other (TASK-3376).
//   - A non-member reads exactly what is granted to them, which with no
//     grants is nothing. Support grants are NOT honored here; only named
//     workspace search in handleSearch checks SupportViewQ explicitly.
func (s *Server) searchAccessFor(r *http.Request, ws *models.Workspace) (searchAccess, error) {
	return s.searchAccessForQ(s.store.Q(), r, ws)
}

// searchAccessForQ is searchAccessFor with the signed-in caller's reads on q,
// so a caller with a deadline can bind them to it.
func (s *Server) searchAccessForQ(q store.Queryer, r *http.Request, ws *models.Workspace) (searchAccess, error) {
	// The consent allow-list first, for every caller, as RequireWorkspaceAccess
	// orders it.
	if !tokenAllowedWorkspaceMatches(r.Context(), ws.Slug) {
		return searchAccess{}, nil
	}
	user := currentUser(r)
	if user == nil {
		count, err := s.store.UserCount()
		if err != nil {
			return searchAccess{}, err
		}
		if count == 0 {
			return searchAccess{unrestricted: true}, nil
		}
		if tokenWsID := tokenWorkspaceID(r); tokenWsID != "" && tokenWsID == ws.ID {
			return searchAccess{unrestricted: true}, nil
		}
		return searchAccess{}, nil
	}
	bearer := isBearerAuth(r)
	member, err := s.store.GetWorkspaceMemberQ(q, ws.ID, user.ID)
	if err != nil {
		return searchAccess{}, err
	}
	if member == nil {
		if user.Role == "admin" && bearer {
			return searchAccess{}, nil
		}
		colls, items, err := s.store.GuestVisibleResourcesQ(q, ws.ID, user.ID)
		if err != nil {
			return searchAccess{}, err
		}
		return searchAccess{collectionIDs: colls, itemIDs: items}, nil
	}
	if member.CollectionAccess == "all" || member.CollectionAccess == "" {
		return searchAccess{unrestricted: true}, nil
	}
	grantColls, itemGrants, err := s.store.GuestVisibleResourcesQ(q, ws.ID, user.ID)
	if err != nil {
		return searchAccess{}, err
	}
	memberColls, err := s.store.GetMemberCollectionAccessQ(q, ws.ID, user.ID)
	if err != nil {
		return searchAccess{}, err
	}
	seen := map[string]bool{}
	var colls []string
	for _, group := range [][]string{memberColls, grantColls} {
		for _, id := range group {
			if !seen[id] {
				seen[id] = true
				colls = append(colls, id)
			}
		}
	}
	return searchAccess{collectionIDs: colls, itemIDs: itemGrants}, nil
}

// searchFanOutWorkspaces lists the workspaces an unscoped search covers: the
// caller's memberships and guest workspaces, narrowed to a token's consent
// allow-list (BUG-2102); for a legacy workspace token with no user, only its
// own workspace; in the fresh-install window, every workspace.
func (s *Server) searchFanOutWorkspaces(r *http.Request) ([]*models.Workspace, error) {
	user := currentUser(r)
	if user == nil {
		count, err := s.store.UserCount()
		if err != nil {
			return nil, err
		}
		if count == 0 {
			all, err := s.store.ListWorkspaces()
			if err != nil {
				return nil, err
			}
			out := make([]*models.Workspace, 0, len(all))
			for i := range all {
				out = append(out, &all[i])
			}
			return out, nil
		}
		tokenWsID := tokenWorkspaceID(r)
		if tokenWsID == "" {
			return nil, nil
		}
		ws, err := s.store.GetWorkspaceByID(tokenWsID)
		if err != nil || ws == nil {
			return nil, err
		}
		return []*models.Workspace{ws}, nil
	}
	memberships, err := s.store.GetUserWorkspacesWithoutActivityQ(s.store.DB(), user.ID)
	if err != nil {
		return nil, err
	}
	memberships = filterWorkspacesByTokenAllowlist(r.Context(), memberships)
	out := make([]*models.Workspace, 0, len(memberships))
	for i := range memberships {
		out = append(out, &memberships[i])
	}
	return out, nil
}

// labelSearchResults gives each result the workspace it lives in, from the
// set the access check admitted (TASK-3604), and drops any row whose
// workspace that set does not hold. The owner's username completes the
// /{owner}/{slug} route; a workspace loaded without it gets it from its
// owner's record, once per workspace.
func (s *Server) labelSearchResults(results []store.SearchResult, admitted map[string]*models.Workspace) []store.SearchResult {
	owners := map[string]string{}
	out := results[:0]
	for _, r := range results {
		ws := admitted[r.Item.WorkspaceID]
		if ws == nil {
			continue
		}
		owner, ok := owners[ws.ID]
		if !ok {
			owner = ws.OwnerUsername
			if owner == "" && ws.OwnerID != "" {
				if u, err := s.store.GetUser(ws.OwnerID); err == nil && u != nil {
					owner = u.Username
				}
			}
			owners[ws.ID] = owner
		}
		r.Workspace = &store.SearchResultWorkspace{Slug: ws.Slug, Name: ws.Name, OwnerUsername: owner}
		out = append(out, r)
	}
	return out
}
