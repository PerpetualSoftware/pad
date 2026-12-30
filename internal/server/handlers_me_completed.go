package server

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/PerpetualSoftware/pad/internal/store"
)

// meCompletedBudget bounds GET /me/completed on its own: counting completions is
// cheap, so it does not share the 1.5 seconds the schedule expansion needs.
const meCompletedBudget = 5 * time.Second

// meCompletedResponse is the whole answer or none: Total is absent, never
// partial, when Complete is false.
type meCompletedResponse struct {
	From         string        `json:"from"`
	To           string        `json:"to"`
	Tz           string        `json:"tz"`
	TimezoneNote string        `json:"timezone_note,omitempty"`
	Complete     bool          `json:"complete"`
	Total        *int          `json:"total,omitempty"`
	Entries      []agendaEntry `json:"entries"`
}

// parseCompletedLimit reads the optional `limit` parameter, writing the 400
// itself on a refusal. Absent is 0: the total alone.
func parseCompletedLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	query := r.URL.Query()
	if !query.Has("limit") {
		return 0, true
	}
	n, err := strconv.Atoi(strings.TrimSpace(query.Get("limit")))
	if len(query["limit"]) != 1 || err != nil || n < 0 || n > agendaMaxEvents {
		writeAgendaParam(w, "limit", "format", "`limit` must be a whole number from 0 to 500")
		return 0, false
	}
	return n, true
}

// handleMeCompleted serves GET /api/v1/me/completed?from&to&tz&limit: how many
// items were completed in the window across the caller's workspaces, and the
// newest of them.
func (s *Server) handleMeCompleted(w http.ResponseWriter, r *http.Request) {
	user, ok := meAgendaCaller(w, r)
	if !ok {
		return
	}
	from, to, ok := parseAgendaWindow(w, r)
	if !ok {
		return
	}
	zone, note, ok := agendaZone(w, r)
	if !ok {
		return
	}
	limit, ok := parseCompletedLimit(w, r)
	if !ok {
		return
	}
	resp := meCompletedResponse{From: from.Format(time.RFC3339), To: to.Format(time.RFC3339), Tz: zone.Name, TimezoneNote: note, Entries: []agendaEntry{}}
	deadline := s.agendaNow().Add(meCompletedBudget)
	admitted, err := s.needsAdmittedWorkspaces(r, user)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	total, entries := 0, []agendaEntry{}
	for _, ws := range admitted {
		scope, visible, err := s.meAgendaScope(ws.ID, user.ID)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		if !visible {
			continue
		}
		if s.agendaNow().After(deadline) {
			writeJSON(w, http.StatusOK, resp)
			return
		}
		var events []store.AgendaItemEvent
		if limit > 0 {
			if events, err = s.store.ListNewestCompletedForAgenda(ws.ID, scope, from, to, limit); err != nil {
				writeInternalError(w, err)
				return
			}
		}
		// A list that did not reach its limit is every completion there is, so
		// the total and the rows come from one read and always agree.
		count := len(events)
		if count == limit {
			if count, err = s.store.CountCompletedForAgenda(ws.ID, scope, from, to); err != nil {
				writeInternalError(w, err)
				return
			}
		}
		total += count
		if len(events) == 0 {
			continue
		}
		owner, err := s.agendaWorkspaceOwner(ws)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		for _, event := range events {
			e := agendaEventEntry("completed", event, zone.Loc)
			e.Workspace, e.WorkspaceName, e.OwnerUsername = ws.Slug, ws.Name, owner
			entries = append(entries, e)
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		switch {
		case !a.instant.Equal(b.instant):
			return a.instant.After(b.instant)
		case a.Workspace != b.Workspace:
			return a.Workspace < b.Workspace
		case a.ItemRef != b.ItemRef:
			return a.ItemRef < b.ItemRef
		}
		return a.ItemID < b.ItemID
	})
	resp.Complete, resp.Total, resp.Entries = true, &total, entries[:min(limit, len(entries))]
	writeJSON(w, http.StatusOK, resp)
}
