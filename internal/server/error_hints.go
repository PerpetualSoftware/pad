package server

import (
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/PerpetualSoftware/pad/internal/hints"
	"github.com/PerpetualSoftware/pad/internal/store"
)

const (
	itemHintMaxCandidates = 5
	itemHintMaxWorkspaces = 3
	collectionHintMaxList = 10
)

type errorHintBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint"`
}

type errorHintEnvelope struct {
	Error errorHintBody `json:"error"`
}

// writeErrorHint writes the standard error envelope with an optional advisory
// hint string. When hint is empty, it delegates to writeError so the response
// bytes remain identical.
func writeErrorHint(w http.ResponseWriter, status int, code, message, hint string) {
	if hint == "" {
		writeError(w, status, code, message)
		return
	}
	writeJSON(w, status, errorHintEnvelope{
		Error: errorHintBody{
			Code:    code,
			Message: message,
			Hint:    hint,
		},
	})
}

// hintsWanted reports whether the request accepts advisory error hints.
// Clients suppress hints by sending "X-Pad-Hints: off" (case-insensitive,
// trimmed).
func hintsWanted(r *http.Request) bool {
	if r == nil {
		return true
	}
	for _, v := range r.Header.Values("X-Pad-Hints") {
		if strings.EqualFold(strings.TrimSpace(v), "off") {
			return false
		}
	}
	return true
}

// writeItemNotFound writes the 404 for GET /workspaces/{ws}/items/{itemSlug},
// attaching an elsewhere-workspace hint when one is authorized. Both the absent
// and not-visible branches call this with identical inputs so the two responses
// are byte-identical.
func (s *Server) writeItemNotFound(w http.ResponseWriter, r *http.Request, wsID, itemSlug string) {
	writeErrorHint(w, http.StatusNotFound, "not_found", "Item not found", s.itemElsewhereHint(r, wsID, itemSlug))
}

// itemElsewhereHint returns an advisory hint when a missing PREFIX-NUMBER item
// ref exists in one to three other workspaces the caller is authorized to read.
// Returns "" for non-ref identifiers (UUIDs, plain slugs), when hints are
// disabled, under a pinned token or app context, when no authorized candidate
// exists, or on any store error.
func (s *Server) itemElsewhereHint(r *http.Request, wsID, slug string) string {
	if !hintsWanted(r) {
		return ""
	}
	prefix, number, ok := store.ParseItemRef(slug)
	if !ok {
		return ""
	}
	user := currentUser(r)
	if user == nil {
		return ""
	}
	if tokenPinFrom(r.Context()) != nil {
		return ""
	}
	if appContextFrom(r) != nil {
		return ""
	}

	if s.itemHintFault != nil {
		if err := s.itemHintFault("candidates"); err != nil {
			slog.Debug("item not-found hint: candidate lookup fault", "error", err)
			return ""
		}
	}
	candidates, err := s.store.FindMemberItemRefCandidates(user.ID, wsID, prefix, number, itemHintMaxCandidates)
	if err != nil {
		slog.Debug("item not-found hint: candidate lookup failed", "error", err)
		return ""
	}
	if len(candidates) == 0 {
		return ""
	}

	allowedWorkspaces := TokenAllowedWorkspaceSet(r.Context())
	slugs := make([]string, 0, itemHintMaxWorkspaces)
	for _, cand := range candidates {
		if allowedWorkspaces != nil {
			if _, ok := allowedWorkspaces[cand.WorkspaceSlug]; !ok {
				continue
			}
		}
		if s.itemHintFault != nil {
			if err := s.itemHintFault("get_item"); err != nil {
				slog.Debug("item not-found hint: item lookup fault", "item_id", cand.ItemID, "error", err)
				return ""
			}
		}
		item, err := s.store.GetItem(cand.ItemID)
		if err != nil {
			slog.Debug("item not-found hint: item lookup failed", "item_id", cand.ItemID, "error", err)
			return ""
		}
		if item == nil {
			continue
		}
		access := s.AuthorizeCrossWorkspaceRead(r, cand.WorkspaceID, CrossWorkspaceItemScope(item))
		if access.Err != nil {
			slog.Debug("item not-found hint: cross-workspace authorization failed", "workspace_id", cand.WorkspaceID, "error", access.Err)
			return ""
		}
		if !access.Allowed {
			continue
		}
		slugs = append(slugs, cand.WorkspaceSlug)
		if len(slugs) == itemHintMaxWorkspaces {
			break
		}
	}
	if len(slugs) == 0 {
		return ""
	}

	slices.Sort(slugs)
	ref := fmt.Sprintf("%s-%d", strings.ToUpper(prefix), number)
	if len(slugs) == 1 {
		return fmt.Sprintf("%s is in workspace %q, which you can read; retry there.", ref, slugs[0])
	}
	quoted := make([]string, len(slugs))
	for i, slug := range slugs {
		quoted[i] = fmt.Sprintf("%q", slug)
	}
	return fmt.Sprintf("%s exists in workspaces you can read: %s; retry in the one you meant.", ref, strings.Join(quoted, ", "))
}

// collectionHint returns an advisory hint naming close matches among the
// collections visible to the caller in wsID, or listing up to 10 visible
// collections in their listed order. Uses only live visible collections so an
// absent slug and a hidden-but-existing slug produce identical responses.
func (s *Server) collectionHint(r *http.Request, wsID, slug string) string {
	if !hintsWanted(r) {
		return ""
	}
	// ListTraitedCollections returns live collections (deleted_at IS NULL) in
	// listed order (sort_order ASC, created_at ASC) without item-count queries.
	colls, err := s.store.ListTraitedCollections(wsID)
	if err != nil {
		slog.Debug("collection not-found hint: list collections failed", "workspace_id", wsID, "error", err)
		return ""
	}
	visibleIDs, err := s.visibleCollectionIDs(r, wsID)
	if err != nil {
		slog.Debug("collection not-found hint: visible collections failed", "workspace_id", wsID, "error", err)
		return ""
	}

	visibleSlugs := make([]string, 0, len(colls))
	for _, c := range colls {
		if isCollectionVisible(c.ID, visibleIDs) {
			visibleSlugs = append(visibleSlugs, c.Slug)
		}
	}
	if len(visibleSlugs) == 0 {
		return ""
	}

	if near := hints.Nearest(slug, visibleSlugs, 3); len(near) > 0 {
		switch len(near) {
		case 1:
			return fmt.Sprintf("Did you mean %q?", near[0])
		case 2:
			return fmt.Sprintf("Did you mean %q or %q?", near[0], near[1])
		default:
			return fmt.Sprintf("Did you mean %q, %q or %q?", near[0], near[1], near[2])
		}
	}

	if len(visibleSlugs) > collectionHintMaxList {
		return fmt.Sprintf("Collections here: %s, ...", strings.Join(visibleSlugs[:collectionHintMaxList], ", "))
	}
	return fmt.Sprintf("Collections here: %s", strings.Join(visibleSlugs, ", "))
}
