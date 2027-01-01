package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// Focus-mode bounds for the per-item neighborhood view (PLAN-1780 /
// TASK-1781). defaultFocusDepth is the BFS hop count when ?depth is
// omitted; maxFocusDepth caps it so a deep chain can't expand into the
// whole workspace. maxFocusNodes caps the neighborhood size — when the
// BFS would exceed it, expansion stops (closest nodes first) and the
// response is flagged truncated so the client can offer expand-on-click.
const (
	defaultFocusDepth = 2
	maxFocusDepth     = 5
)

// maxFocusNodes caps the focus-mode neighborhood size — when the BFS
// would exceed it, expansion stops (closest nodes first) and the
// response is flagged truncated so the client can offer expand-on-click.
// A var, not a const, so tests can lower it without standing up hundreds
// of items (which would trip the per-IP create rate limiter).
var maxFocusNodes = 200

// GraphNode is one item in the workspace graph
// (GET /workspaces/{ws}/graph — PLAN-1730 / TASK-1731). Nodes are
// keyed by ref (TASK-5) rather than UUID: refs are what the web UI's
// force-graph uses for display, deep links, and edge endpoints.
type GraphNode struct {
	// ID is the item UUID. The graph view needs it to correlate SSE
	// item events (which carry item_id, not ref) with rendered nodes
	// for the live glow/pulse layer (TASK-1736).
	ID         string    `json:"id"`
	Ref        string    `json:"ref"`
	Title      string    `json:"title"`
	Collection string    `json:"collection"`
	Status     string    `json:"status,omitempty"`
	IsTerminal bool      `json:"is_terminal"`
	ChildCount int       `json:"child_count"`
	UpdatedAt  time.Time `json:"updated_at"`
	// Role is the assigned agent-role slug, when set. Feeds the graph
	// view's role filter (TASK-1735).
	Role string `json:"role,omitempty"`
}

// GraphEdge is one typed relationship between two graph nodes. Source
// and target are refs. Type is one of 'parent' | 'blocks' |
// 'implements' | 'related' | 'split-from' | 'supersedes' |
// 'wiki-link' (the canonical item_links vocabulary, hyphenated — see
// store.graphEdgeType — plus synthesized wiki-link edges from the
// PLAN-1593 reverse index). For 'parent', source is the child and
// target is the parent (matching item_links semantics); for 'blocks',
// source blocks target.
type GraphEdge struct {
	Source string `json:"source"`
	Target string `json:"target"`
	Type   string `json:"type"`
}

// GraphResponse is the payload of GET /workspaces/{ws}/graph — the
// whole workspace as {nodes, edges} in one call, feeding the 3D graph
// view (PLAN-1730) and the per-item neighborhood view (PLAN-1780).
type GraphResponse struct {
	Nodes []GraphNode `json:"nodes"`
	Edges []GraphEdge `json:"edges"`
	// Truncated is set in focus mode when the neighborhood hit
	// maxFocusNodes and BFS expansion stopped early — the client should
	// offer expand-on-click rather than treat the graph as complete.
	// Omitted (false) for the unbounded whole-workspace view so its
	// payload shape is unchanged.
	Truncated bool `json:"truncated,omitempty"`
}

// handleGetWorkspaceGraph serves GET /api/v1/workspaces/{ws}/graph.
//
// Query params:
//   - include_terminal=true — include items in terminal status
//     (done/fixed/archived/...). Default false: the graph view opens
//     showing active work only; large workspaces would otherwise be
//     hairball soup. The focused item itself is always included even
//     when terminal — you asked to look at it.
//   - focus=REF — render only the neighborhood around this item
//     (PLAN-1780). BFS-traverses typed edges out from the ref,
//     undirected, returning nodes reachable within `depth` hops plus the
//     edges among them. An unknown/invisible ref returns 404.
//   - depth=N — focus-mode hop count (default 2, clamped to
//     [1, maxFocusDepth]). Ignored without focus.
//   - blocking_children_of=ID|REF — only the blocks edges into this item's
//     children; see writeBlockingChildrenGraph. 400 together with focus.
//
// Visibility follows the dashboard model exactly: collection-level
// visibility via visibleCollectionIDs, item-level guest grants via
// guestResourceFilter, both pushed into ListItems. Edges are then
// filtered to endpoints present in the visible node set, so a guest
// can't infer the existence of items they can't see from dangling
// edge endpoints.
func (s *Server) handleGetWorkspaceGraph(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}
	includeTerminal := r.URL.Query().Get("include_terminal") == "true"
	focus := r.URL.Query().Get("focus")
	parent := r.URL.Query().Get("blocking_children_of")
	if parent != "" && focus != "" {
		writeError(w, http.StatusBadRequest, "bad_request", "focus and blocking_children_of cannot be used together")
		return
	}
	if parent != "" {
		s.writeBlockingChildrenGraph(w, r, workspaceID, parent, includeTerminal)
		return
	}
	depth := defaultFocusDepth
	if d := r.URL.Query().Get("depth"); d != "" {
		if n, err := strconv.Atoi(d); err == nil {
			depth = n
		}
	}
	if depth < 1 {
		depth = 1
	}
	if depth > maxFocusDepth {
		depth = maxFocusDepth
	}

	collIDs, itemIDs, err := s.graphVisibility(r, workspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}

	// NoContent: nodes read metadata and fields, and edges come from the link
	// tables, so no body is needed.
	items, err := s.store.ListItems(workspaceID, models.ItemListParams{CollectionIDs: collIDs, ItemIDs: itemIDs, NoContent: true})
	if err != nil {
		writeInternalError(w, err)
		return
	}

	// Done-context map from ALL workspace collections (not the
	// visibility-filtered set) so item-level grants from hidden
	// collections still evaluate against their own done rules — same
	// reasoning as buildDashboardResponse.
	allCollections, err := s.store.ListCollectionsMinimal(workspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	ctxMap := buildDoneContextMap(allCollections)

	links, err := s.store.ListWorkspaceGraphLinks(workspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}

	resp := GraphResponse{Nodes: []GraphNode{}, Edges: []GraphEdge{}}

	// Per-item terminal/status data for every visible item, keyed by ID.
	// Computed once; both the whole-workspace path and focus BFS read it.
	metaByID := make(map[string]graphItemMeta, len(items))
	focusID := ""
	for _, item := range items {
		if item.Ref == "" {
			continue
		}
		metaByID[item.ID] = newGraphItemMeta(item, ctxMap)
		if focus != "" && item.Ref == focus {
			focusID = item.ID
		}
	}

	// Decide which item IDs are in the rendered node set.
	included := make(map[string]bool, len(items))
	if focus == "" {
		// Whole-workspace view: every visible item, terminal filtered.
		for id, m := range metaByID {
			if m.terminal && !includeTerminal {
				continue
			}
			included[id] = true
		}
	} else {
		// Focus view: BFS the neighborhood around focusID. An unknown or
		// invisible ref is a 404 — the caller can't tell those apart, by
		// design (no leaking existence of items the user can't see).
		if focusID == "" {
			writeError(w, http.StatusNotFound, "not_found", "focus item not found")
			return
		}
		// Undirected adjacency among visible items only, so the BFS can't
		// hop through (or to) items outside the visible set.
		adj := make(map[string][]string)
		for _, l := range links {
			_, srcOK := metaByID[l.SourceID]
			_, tgtOK := metaByID[l.TargetID]
			if !srcOK || !tgtOK {
				continue
			}
			adj[l.SourceID] = append(adj[l.SourceID], l.TargetID)
			adj[l.TargetID] = append(adj[l.TargetID], l.SourceID)
		}
		// The focus node is always included, even if terminal — you asked
		// to view it. Neighbors honor the terminal filter.
		included[focusID] = true
		frontier := []string{focusID}
		for hop := 0; hop < depth && len(frontier) > 0 && !resp.Truncated; hop++ {
			var next []string
			for _, id := range frontier {
				for _, nb := range adj[id] {
					if included[nb] {
						continue
					}
					if metaByID[nb].terminal && !includeTerminal {
						continue
					}
					if len(included) >= maxFocusNodes {
						resp.Truncated = true
						break
					}
					included[nb] = true
					next = append(next, nb)
				}
				if resp.Truncated {
					break
				}
			}
			frontier = next
		}
	}

	// Child counts: 'parent' and 'implements' edges both render as
	// children in the existing UI surfaces (see wiki_links_test.go's
	// lineage note). Count over the FULL visible item set — NOT the
	// focus-filtered subgraph — so a boundary node whose children fell
	// outside depth/maxFocusNodes still reports its true visible child
	// count. The web UI gates hub-label and children-pill visibility on
	// child_count > 0, so a filtered count would hide those (TASK-1781
	// review). The child (source) honors the terminal filter, matching
	// the whole-workspace semantics this replaces: only children that
	// would themselves be visible are counted.
	childCount := make(map[string]int) // parent item ID → visible child count
	for _, l := range links {
		if l.Type != "parent" && l.Type != "implements" {
			continue
		}
		childMeta, srcOK := metaByID[l.SourceID]
		_, tgtOK := metaByID[l.TargetID]
		if !srcOK || !tgtOK {
			continue
		}
		if childMeta.terminal && !includeTerminal {
			continue
		}
		childCount[l.TargetID]++
	}

	// Build nodes in items order (stable) for the included set; edges are
	// filtered against it so guests never see dangling endpoints.
	refByID := make(map[string]string, len(included))
	for _, item := range items {
		if item.Ref == "" || !included[item.ID] {
			continue
		}
		refByID[item.ID] = item.Ref
		resp.Nodes = append(resp.Nodes, newGraphNode(item, metaByID[item.ID], childCount[item.ID]))
	}

	for _, l := range links {
		srcRef, srcOK := refByID[l.SourceID]
		tgtRef, tgtOK := refByID[l.TargetID]
		if !srcOK || !tgtOK {
			continue
		}
		resp.Edges = append(resp.Edges, GraphEdge{Source: srcRef, Target: tgtRef, Type: l.Type})
	}

	writeJSON(w, http.StatusOK, resp)
}

// graphVisibility is the caller's reach over the graph's items, as the
// CollectionIDs and ItemIDs pair ListItems takes: nil collIDs with no itemIDs is
// every item, otherwise an item in one of the collections OR one of the items.
func (s *Server) graphVisibility(r *http.Request, workspaceID string) (collIDs, itemIDs []string, err error) {
	visibleIDs, err := s.visibleCollectionIDs(r, workspaceID)
	if err != nil {
		return nil, nil, err
	}
	fullCollIDs, grantedItemIDs, err := s.guestResourceFilter(r, workspaceID)
	if err != nil {
		return nil, nil, err
	}
	if len(grantedItemIDs) > 0 {
		return fullCollIDs, grantedItemIDs, nil
	}
	return visibleIDs, nil, nil
}

// graphItemMeta is the state of one item that its node shows.
type graphItemMeta struct {
	terminal bool
	status   string
}

func newGraphItemMeta(item models.Item, ctxMap map[string]doneContext) graphItemMeta {
	var fields map[string]any
	_ = json.Unmarshal([]byte(item.Fields), &fields)
	status, _ := fields["status"].(string)
	return graphItemMeta{terminal: isItemDone(item.Fields, item.CollectionID, ctxMap), status: status}
}

func newGraphNode(item models.Item, m graphItemMeta, childCount int) GraphNode {
	return GraphNode{
		ID:         item.ID,
		Ref:        item.Ref,
		Title:      item.Title,
		Collection: item.CollectionSlug,
		Status:     m.status,
		IsTerminal: m.terminal,
		ChildCount: childCount,
		UpdatedAt:  item.UpdatedAt,
		Role:       item.AgentRoleSlug,
	}
}

// writeBlockingChildrenGraph answers the blocks edges whose target is a visible
// child of the parent, and only the nodes those edges name. Neither the items
// nor the links of the whole workspace are read, so child_count is not computed
// and stays 0.
//
// The parent is resolved as the children door does it: an archived one still
// answers, and a hidden one answers like a missing one. An edge with an end the
// caller may not see is left out with its node, whichever end it is.
func (s *Server) writeBlockingChildrenGraph(w http.ResponseWriter, r *http.Request, workspaceID, parentRef string, includeTerminal bool) {
	parent, err := s.store.ResolveItemIncludeDeleted(workspaceID, parentRef)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if parent == nil {
		writeError(w, http.StatusNotFound, "not_found", "Item not found")
		return
	}
	if !s.requireItemVisible(w, r, workspaceID, parent) {
		return
	}
	collIDs, itemIDs, err := s.graphVisibility(r, workspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	links, err := s.store.ListChildBlockLinks(workspaceID, parent.ID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	ends := make([]string, 0, 2*len(links))
	for _, l := range links {
		ends = append(ends, l.SourceID, l.TargetID)
	}
	slices.Sort(ends)
	// By id alone: ListItems reads CollectionIDs and ItemIDs together as one
	// permission, so the caller's reach is applied to the rows below.
	items, err := s.store.ListGraphItemsByID(workspaceID, slices.Compact(ends))
	if err != nil {
		writeInternalError(w, err)
		return
	}
	// All collections, as for the whole workspace: an item granted on its own
	// is judged by its collection's rules even when that collection is hidden.
	allCollections, err := s.store.ListCollectionsMinimal(workspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	ctxMap := buildDoneContextMap(allCollections)

	nodeByID := make(map[string]GraphNode, len(items))
	for _, item := range items {
		visible := (collIDs == nil && len(itemIDs) == 0) || slices.Contains(collIDs, item.CollectionID) || slices.Contains(itemIDs, item.ID)
		if !visible || item.Ref == "" {
			continue
		}
		m := newGraphItemMeta(item, ctxMap)
		if m.terminal && !includeTerminal {
			continue
		}
		nodeByID[item.ID] = newGraphNode(item, m, 0)
	}

	resp := GraphResponse{Nodes: []GraphNode{}, Edges: []GraphEdge{}}
	named := make(map[string]bool, len(nodeByID))
	for _, l := range links {
		source, srcOK := nodeByID[l.SourceID]
		target, tgtOK := nodeByID[l.TargetID]
		if !srcOK || !tgtOK {
			continue
		}
		resp.Edges = append(resp.Edges, GraphEdge{Source: source.Ref, Target: target.Ref, Type: l.Type})
		for _, node := range []GraphNode{source, target} {
			if !named[node.ID] {
				named[node.ID] = true
				resp.Nodes = append(resp.Nodes, node)
			}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}
