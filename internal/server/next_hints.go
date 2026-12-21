package server

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/PerpetualSoftware/pad/internal/hints"
	"github.com/PerpetualSoftware/pad/internal/models"
)

const (
	nextStepsHeader       = "X-Pad-Next-Steps"
	maxShowBlockerLinks   = 10
	maxShowChildrenWindow = 100
)

// nextHintsWanted reports whether the request opted into advisory next-step
// hints via X-Pad-Hints: next (trimmed, case-insensitive) without also sending
// X-Pad-Hints: off.
func nextHintsWanted(r *http.Request) bool {
	if r == nil {
		return false
	}
	wanted := false
	for _, v := range r.Header.Values("X-Pad-Hints") {
		for _, part := range strings.Split(v, ",") {
			tok := strings.TrimSpace(part)
			if strings.EqualFold(tok, "off") {
				return false
			}
			if strings.EqualFold(tok, "next") {
				wanted = true
			}
		}
	}
	return wanted
}

// writeNextSteps encodes steps into the X-Pad-Next-Steps response header when
// non-empty and within the 1 KB ASCII header bound.
func writeNextSteps(w http.ResponseWriter, wsSlug string, steps []hints.Next) {
	if encoded, ok := hints.EncodeHeader(hints.NextSet{WS: wsSlug, Next: steps}); ok {
		w.Header().Set(nextStepsHeader, encoded)
	}
}

// isListParamsUnfiltered reports whether params carry no narrowing filters
// after resolveParentFilter. Allowed pass-through controls are non_terminal,
// include_archived, sort, limit, and offset.
func isListParamsUnfiltered(p models.ItemListParams) bool {
	return len(p.Fields) == 0 &&
		len(p.FieldsAnyOf) == 0 &&
		p.FieldKeyPresent == "" &&
		p.FieldDateWindow == nil &&
		len(p.FieldRanges) == 0 &&
		len(p.FieldSpans) == 0 &&
		p.Search == "" &&
		p.ParentID == "" &&
		p.ParentLinkID == "" &&
		p.Tag == "" &&
		p.AssignedUserID == "" &&
		p.AgentRoleID == "" &&
		!p.Unparented
}

func (s *Server) checkNextHintFault(stage string) error {
	if s.nextHintFault != nil {
		return s.nextHintFault(stage)
	}
	return nil
}

// attachListNextSteps computes and writes X-Pad-Next-Steps for handleListItems
// and handleListCollectionItems. Does zero extra work unless the request opted
// in, and isolates all errors so the response status and body never change.
func (s *Server) attachListNextSteps(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID, collID, collSlug string,
	params models.ItemListParams,
	items []models.Item,
	visibleIDs, fullCollIDs, grantedItemIDs []string,
) {
	if !nextHintsWanted(r) {
		return
	}
	hasMore := w.Header().Get(itemListHasMoreHeader) == "true"
	wsSlug, steps, err := s.computeListNextSteps(r, workspaceID, collID, collSlug, params, items, hasMore, visibleIDs, fullCollIDs, grantedItemIDs)
	if err != nil {
		slog.Debug("list next-step hints unavailable", "workspace_id", workspaceID, "error", err)
		return
	}
	writeNextSteps(w, wsSlug, steps)
}

func (s *Server) computeListNextSteps(
	r *http.Request,
	workspaceID, collID, collSlug string,
	params models.ItemListParams,
	items []models.Item,
	hasMore bool,
	visibleIDs, fullCollIDs, grantedItemIDs []string,
) (string, []hints.Next, error) {
	unfiltered := isListParamsUnfiltered(params)
	_, hasStatusExact := params.Fields["status"]
	_, hasStatusAnyOf := params.FieldsAnyOf["status"]
	hasStatusFilter := hasStatusExact || hasStatusAnyOf
	hasAssignOrRoleFilter := params.AssignedUserID != "" || params.AgentRoleID != ""
	canCreate := requireRole(r, "editor") && appContextFrom(r) == nil

	if len(items) == 0 {
		if collSlug == "" || collID == "" || params.Offset != 0 || !unfiltered || !canCreate {
			return "", nil, nil
		}
		// The create handler's own decision (requireEditPermission): an editor
		// who sees this collection only through item grants cannot create here.
		if err := s.checkNextHintFault("can_edit"); err != nil {
			return "", nil, err
		}
		if !appWriteAllows(r, collID) {
			return "", nil, nil
		}
		ok, err := s.canEditInCollection(r, workspaceID, "", collID)
		if err != nil {
			return "", nil, err
		}
		if !ok {
			return "", nil, nil
		}
		if err := s.checkNextHintFault("workspace"); err != nil {
			return "", nil, err
		}
		ws, err := s.store.GetWorkspaceByID(workspaceID)
		if err != nil || ws == nil {
			return "", nil, err
		}
		return ws.Slug, hints.SelectList(hints.ListInput{
			Collection: collSlug,
			RowCount:   0,
			Offset:     params.Offset,
			HasMore:    hasMore,
			Unfiltered: unfiltered,
			CanCreate:  canCreate,
		}), nil
	}

	if err := s.checkNextHintFault("workspace"); err != nil {
		return "", nil, err
	}
	ws, err := s.store.GetWorkspaceByID(workspaceID)
	if err != nil || ws == nil {
		return "", nil, err
	}

	if err := s.checkNextHintFault("collections"); err != nil {
		return "", nil, err
	}
	colls, err := s.store.ListCollectionsMinimal(workspaceID)
	if err != nil {
		return "", nil, err
	}
	ctxMap := buildDoneContextMap(colls)

	if err := s.checkNextHintFault("blockers"); err != nil {
		return "", nil, err
	}
	blockers, err := s.firstActiveBlockers(r, workspaceID, visibleIDs, fullCollIDs, grantedItemIDs, ctxMap)
	if err != nil {
		return "", nil, err
	}

	var (
		blockedCount       int
		firstBlockedRef    string
		unassignedCount    int
		activeStatusCounts = make(map[string]int)
	)
	for i := range items {
		item := &items[i]
		// Reference rows (tracks_work false) are not work: they never count as
		// blocked, unassigned or in an active status.
		if item.DeletedAt != nil || isReferenceCollection(item.CollectionID, ctxMap) ||
			isItemDone(item.Fields, item.CollectionID, ctxMap) {
			continue
		}
		if _, blocked := blockers[item.ID]; blocked {
			blockedCount++
			if firstBlockedRef == "" && item.Ref != "" {
				firstBlockedRef = item.Ref
			}
		}
		if status := extractFieldValue(item.Fields, "status"); models.IsActiveStatus(status) {
			activeStatusCounts[status]++
		}
		if (item.AssignedUserID == nil || *item.AssignedUserID == "") &&
			(item.AgentRoleID == nil || *item.AgentRoleID == "") {
			unassignedCount++
		}
	}

	var topStatus string
	var topStatusCount int
	for status, cnt := range activeStatusCounts {
		if cnt > topStatusCount || (cnt == topStatusCount && status < topStatus) {
			topStatus = status
			topStatusCount = cnt
		}
	}

	steps := hints.SelectList(hints.ListInput{
		Collection:            collSlug,
		RowCount:              len(items),
		Offset:                params.Offset,
		HasMore:               hasMore,
		Unfiltered:            unfiltered,
		HasStatusFilter:       hasStatusFilter,
		HasAssignOrRoleFilter: hasAssignOrRoleFilter,
		CanCreate:             canCreate,
		BlockedCount:          blockedCount,
		FirstBlockedRef:       firstBlockedRef,
		TopActiveStatus:       topStatus,
		TopActiveStatusCount:  topStatusCount,
		UnassignedCount:       unassignedCount,
	})
	return ws.Slug, steps, nil
}

// attachShowNextSteps computes and writes X-Pad-Next-Steps for handleGetItem.
// Skips archived items, does zero extra work unless requested, and isolates all
// errors so the response status and body never change.
func (s *Server) attachShowNextSteps(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID string,
	item *models.Item,
	visibleIDs []string,
) {
	if !nextHintsWanted(r) || item == nil || item.DeletedAt != nil {
		return
	}
	wsSlug, steps, err := s.computeShowNextSteps(r, workspaceID, item, visibleIDs)
	if err != nil {
		slog.Debug("show next-step hints unavailable", "workspace_id", workspaceID, "item_id", item.ID, "error", err)
		return
	}
	writeNextSteps(w, wsSlug, steps)
}

func (s *Server) computeShowNextSteps(
	r *http.Request,
	workspaceID string,
	item *models.Item,
	visibleIDs []string,
) (string, []hints.Next, error) {
	if err := s.checkNextHintFault("workspace"); err != nil {
		return "", nil, err
	}
	ws, err := s.store.GetWorkspaceByID(workspaceID)
	if err != nil || ws == nil {
		return "", nil, err
	}

	if err := s.checkNextHintFault("collections"); err != nil {
		return "", nil, err
	}
	colls, err := s.store.ListCollectionsMinimal(workspaceID)
	if err != nil {
		return "", nil, err
	}
	ctxMap := buildDoneContextMap(colls)

	if err := s.checkNextHintFault("links"); err != nil {
		return "", nil, err
	}
	links, err := s.store.GetItemLinks(item.ID)
	if err != nil {
		return "", nil, err
	}

	visible := s.contextRelatedVisible(r, workspaceID)
	var (
		examined         int
		moreBlockerLinks bool
		openBlockers     int
	)
	for _, l := range links {
		if l.LinkType != models.ItemLinkTypeBlocks || l.TargetID != item.ID || l.SourceID == item.ID {
			continue
		}
		// Only links the caller can see count toward the cap, so the floor
		// never reveals that hidden blocker links exist.
		if !visible(l.SourceID) {
			continue
		}
		if examined >= maxShowBlockerLinks {
			moreBlockerLinks = true
			break
		}
		examined++
		if err := s.checkNextHintFault("blocker_item"); err != nil {
			return "", nil, err
		}
		other, err := s.store.GetItem(l.SourceID)
		if err != nil {
			return "", nil, err
		}
		if other == nil || other.DeletedAt != nil || other.WorkspaceID != workspaceID {
			continue
		}
		if !isItemDone(other.Fields, other.CollectionID, ctxMap) {
			openBlockers++
		}
	}

	if err := s.checkNextHintFault("children"); err != nil {
		return "", nil, err
	}
	childParams := models.ItemListParams{
		ParentLinkID:  item.ID,
		NonTerminal:   true,
		Limit:         maxShowChildrenWindow + 1,
		CollectionIDs: visibleIDs,
	}
	fullCollIDs, grantedItemIDs, err := s.guestResourceFilter(r, workspaceID)
	if err != nil {
		return "", nil, err
	}
	if len(grantedItemIDs) > 0 {
		childParams.CollectionIDs = fullCollIDs
		childParams.ItemIDs = grantedItemIDs
	}
	children, err := s.store.ListItems(workspaceID, childParams)
	if err != nil {
		return "", nil, err
	}
	// Children in reference collections (tracks_work false) are not open
	// work, as progress logic treats them.
	openChildren := 0
	for i := range children {
		if !isReferenceCollection(children[i].CollectionID, ctxMap) {
			openChildren++
		}
	}
	openChildrenFloor := false
	if len(children) > maxShowChildrenWindow {
		openChildrenFloor = true
	}
	if openChildren > maxShowChildrenWindow {
		openChildren = maxShowChildrenWindow
		openChildrenFloor = true
	}

	if err := s.checkNextHintFault("comments"); err != nil {
		return "", nil, err
	}
	commentCount, err := s.store.CountComments(item.ID)
	if err != nil {
		return "", nil, err
	}

	steps := hints.SelectShow(hints.ShowInput{
		ItemRef:           item.Ref,
		Archived:          item.DeletedAt != nil,
		OpenBlockers:      openBlockers,
		OpenBlockersFloor: moreBlockerLinks && openBlockers > 0,
		OpenChildren:      openChildren,
		OpenChildrenFloor: openChildrenFloor,
		CommentCount:      commentCount,
		ParentRef:         item.ParentRef,
	})
	return ws.Slug, steps, nil
}
