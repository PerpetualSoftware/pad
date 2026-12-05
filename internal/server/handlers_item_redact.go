package server

import (
	"errors"
	"net/http"
	"time"

	"github.com/PerpetualSoftware/pad/internal/collab"
	"github.com/PerpetualSoftware/pad/internal/events"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
	"github.com/go-chi/chi/v5"
)

func (s *Server) handleRedactItem(w http.ResponseWriter, r *http.Request) {
	_, remote := remoteMCPCaller(r)
	if appContextFrom(r) != nil || remote {
		writeError(w, 403, "session_required", "Redaction requires a signed-in session")
		return
	}
	switch authKind(r) {
	case authKindSessionCookie, authKindSessionBearer:
	case "":
		writeError(w, 401, "unauthorized", "Authentication required")
		return
	default:
		writeError(w, 403, "session_required", "Redaction requires a signed-in session")
		return
	}
	if agentNameFromRequest(r) != "" {
		writeError(w, 403, "human_required", "Redaction requires a human; run it from a terminal outside any agent harness, or from the web UI")
		return
	}
	ws, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}
	if !requireMinRole(w, r, "owner") {
		return
	}
	if !s.requireUnrestrictedAccess(w, r, ws, "Redaction requires unrestricted workspace access") {
		return
	}
	// The web UI grants instance admins an implicit owner role in every
	// workspace; redaction is irreversible, so it needs an owner membership.
	user := currentUser(r)
	if user == nil {
		writeError(w, 401, "unauthorized", "Authentication required")
		return
	}
	member, err := s.store.GetWorkspaceMember(ws, user.ID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if member == nil || member.Role != "owner" {
		writeError(w, 403, "forbidden", "Redaction requires the workspace owner")
		return
	}
	body, err := strictPushBody[models.RedactRequest](r)
	if err != nil {
		writeError(w, 400, "validation_error", "Invalid redaction request")
		return
	}
	if body.ExpectedTotal != nil && *body.ExpectedTotal < 0 {
		writeError(w, 400, "validation_error", "Invalid expected total")
		return
	}
	matcher, err := store.CompileRedactMatcher(body.Match, body.Regex, time.Now())
	if err != nil {
		writeRedactError(w, err)
		return
	}
	item, err := s.store.ResolveItemIncludeDeleted(ws, chi.URLParam(r, "itemSlug"))
	if err != nil || item == nil {
		writeError(w, 404, "not_found", "Item not found")
		return
	}
	actor, source := actorFromRequest(r)
	p := store.RedactParams{WorkspaceID: ws, ItemID: item.ID, Matcher: matcher, DryRun: body.DryRun, OverwritePending: body.OverwritePendingEdits, ExpectedTotal: body.ExpectedTotal, Actor: models.Activity{Actor: actor, Source: source, UserID: currentUserID(r)}}
	noMatch := errors.New("redaction has no matches")
	var result, prepared *models.RedactResult
	var baseline, maxID int64
	var content string
	captured := false
	p.Prepared = func(seq int64, body string, res *models.RedactResult, op int64) {
		baseline, content, prepared, maxID, captured = seq, body, res, op, true
	}
	if s.collab != nil && !body.DryRun {
		var reconcile func() (collab.RestoreReconcileResult, error)
		if s.store.D().Driver() == store.DriverPostgres {
			reconcile = func() (collab.RestoreReconcileResult, error) {
				if !captured {
					return collab.RestoreReconcileResult{Landed: false}, nil
				}
				res, _, e := s.reconcileRestoreCommit(item.ID, content, baseline, captured)
				if e == nil && res.Landed {
					result = prepared
				}
				return res, e
			}
		}
		err = s.collab.ForceRefreshRoom(item.ID, func() (int64, int64, error) {
			var e error
			result, maxID, e = s.store.RedactItem(r.Context(), p)
			if e != nil {
				return 0, 0, e
			}
			if result.Total == 0 {
				return 0, 0, noMatch
			}
			return maxID, result.Seq, nil
		}, reconcile)
	} else {
		result, _, err = s.store.RedactItem(r.Context(), p)
	}
	if errors.Is(err, noMatch) {
		err = nil
	}
	if err != nil {
		if e, ok := store.AsContentPendingFlushError(err); ok {
			writeRestorePendingFlushError(w, item.Ref, e)
		} else {
			writeRedactError(w, err)
		}
		return
	}
	if !body.DryRun && result.Total > 0 && s.events != nil {
		s.publishActivityEvent(events.Event{Type: sseItemUpdated, WorkspaceID: ws, Collection: item.CollectionSlug, ItemID: item.ID, Title: matcher.Replace(item.Title), Seq: result.Seq})
	}
	writeJSON(w, 200, result)
}

func writeRedactError(w http.ResponseWriter, err error) {
	var e *store.RedactError
	if errors.As(err, &e) {
		details := map[string]any{}
		if e.Reason != "" {
			details["reason"] = e.Reason
		}
		if e.Field != "" {
			details["field"] = e.Field
		}
		if e.Code == "redact_count_changed" {
			details["expected_total"] = e.Expected
			details["total"] = e.Total
		}
		messages := map[string]string{"validation_error": "Invalid redaction match", "redact_structured_field": "Redaction would change a structured field", "redact_too_many_matches": "Too many replacements", "redact_count_changed": "Redaction count changed; run a new preview", "redact_incomplete": "Redaction could not be completed"}
		writeJSON(w, e.Status, map[string]any{"error": map[string]any{"code": e.Code, "message": messages[e.Code], "details": details}})
		return
	}
	// Database errors may contain rejected values. Do not expose or log them.
	writeError(w, 500, "redact_incomplete", "Redaction could not be completed")
}
