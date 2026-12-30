package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/schedule"
	"github.com/PerpetualSoftware/pad/internal/store"
	"github.com/PerpetualSoftware/pad/internal/usertz"
	"github.com/PerpetualSoftware/pad/internal/watchevents"
	"github.com/go-chi/chi/v5"
)

// Item schedule handlers (TASK-4102 PR2). HTTP only: the store owns every
// check (store.compileScheduleSpec is the single door), so this file maps
// requests onto it and its errors back onto the API's vocabulary. It adds no
// second parser for rules or walls.

// scheduleOccurrenceView is next_occurrence.
type scheduleOccurrenceView struct {
	State          string                 `json:"state"`
	AcknowledgedAt *string                `json:"acknowledged_at,omitempty"`
	AcknowledgedBy *models.AcknowledgedBy `json:"acknowledged_by,omitempty"`
	At             string                 `json:"at"`
	Wall           string                 `json:"wall"`
}

// scheduleView is the API shape of a schedule. It is NOT models.ItemSchedule,
// which carries workspace_id, item_id and the internal floating bound (next_at).
type scheduleView struct {
	SnoozedUntil   string                  `json:"snoozed_until,omitempty"`
	ID             string                  `json:"id"`
	ItemRef        string                  `json:"item_ref"`
	Dtstart        string                  `json:"dtstart"`
	Tz             *string                 `json:"tz,omitempty"`
	Floating       bool                    `json:"floating"`
	Rrule          *string                 `json:"rrule,omitempty"`
	RDates         []string                `json:"rdates"`
	ExDates        []string                `json:"exdates"`
	Anchor         string                  `json:"anchor"`
	Audience       string                  `json:"audience"`
	LeadMinutes    int                     `json:"lead_minutes"`
	NextOccurrence *scheduleOccurrenceView `json:"next_occurrence,omitempty"`
	NextOverrideAt *string                 `json:"next_override_at,omitempty"`
	// MissedCount is the occurrences that passed unresolved AFTER the
	// outstanding one (it is not counted), computed on read. Stale is
	// MissedCount >= 2. Truncated says the count is a floor (TASK-4103).
	MissedCount     int     `json:"missed_count,omitempty"`
	MissedTruncated bool    `json:"missed_truncated,omitempty"`
	Stale           bool    `json:"stale,omitempty"`
	EndedAt         *string `json:"ended_at,omitempty"`
	// EndedDismissedAt is when an editor dismissed the ended schedule from
	// Outstanding while the item stayed open (TASK-4537).
	EndedDismissedAt *string `json:"ended_dismissed_at,omitempty"`
	ErrorCode        *string `json:"error_code,omitempty"`
	ReminderID       *string `json:"reminder_id,omitempty"`
	CreatedAt        string  `json:"created_at"`
	UpdatedAt        string  `json:"updated_at"`
	TimezoneNote     string  `json:"timezone_note,omitempty"`
}

// buildScheduleView renders a stored schedule. A pinned schedule's next_at is
// the occurrence itself. An ARMED floating one stores only the earliest instant
// any zone could give next_wall, which is never shown: next_occurrence.at is
// the wall read in the CALLER's zone (the tick uses the recipient's). Once
// fired, next_at is the exact instant and is what is shown.
func (s *Server) buildScheduleView(r *http.Request, item *models.Item, sc *models.ItemSchedule) (scheduleView, error) {
	ref := item.Ref
	if ref == "" {
		ref = item.Slug // a legacy item with no ref (see handleCreateItemReminder's resolver)
	}
	snoozedUntil, err := s.store.ReadScheduleSnoozedUntil(sc, time.Now())
	if err != nil {
		return scheduleView{}, err
	}
	v := scheduleView{
		SnoozedUntil: agendaOptionalInstant(snoozedUntil, time.UTC),
		ID:           sc.ID, ItemRef: ref, Dtstart: sc.Dtstart,
		Tz: sc.Tz, Floating: sc.Floating, Rrule: sc.Rrule,
		RDates: nonNilStrings(sc.RDates), ExDates: nonNilStrings(sc.ExDates),
		Anchor: sc.Anchor, Audience: sc.Audience, LeadMinutes: sc.LeadMinutes,
		NextOverrideAt: sc.NextOverrideAt, EndedAt: sc.EndedAt, EndedDismissedAt: sc.EndedDismissedAt, ErrorCode: sc.ErrorCode,
		ReminderID: sc.ReminderID, CreatedAt: sc.CreatedAt, UpdatedAt: sc.UpdatedAt,
	}
	if sc.EndedAt == nil && sc.NextWall != nil {
		// One reading with the reminder reads (store.OutstandingInstant): a
		// FIRED floating schedule shows the instant it fired for, not today's
		// reading of the wall.
		view := viewerZone(r).Loc
		if at, ok, err := store.OutstandingInstant(sc, view); err == nil && ok {
			v.NextOccurrence = &scheduleOccurrenceView{At: at.Format(time.RFC3339), Wall: *sc.NextWall, State: sc.OccurrenceState(), AcknowledgedAt: sc.AcknowledgedAt, AcknowledgedBy: sc.AcknowledgedBy}
		}
		if n, truncated, err := store.ScheduleMissed(sc, view, time.Now()); err != nil {
			// The view still answers without the count. A rule that compiles but
			// hits a cap fails the same way on every read, so the warning is
			// logged once per schedule edit, not once per GET (TASK-4103 C2b-4).
			if s.firstMissedWarning(sc.ID, sc.UpdatedAt) {
				slog.Warn("schedule view: missed count failed", "schedule_id", sc.ID, "error", err)
			}
		} else {
			s.missedWarned.LoadAndDelete(sc.ID) // recovered: a later failure warns afresh
			v.MissedCount, v.MissedTruncated, v.Stale = n, truncated, n >= 2
		}
	}
	return v, nil
}

// firstMissedWarning reports whether this read is the first to see the missed
// count fail at this edit of the schedule, recording it if so. Atomic, so
// concurrent reads log once; and it only moves forward, so a read of an older
// snapshot (updated_at is RFC3339 to the second, which orders as a string)
// neither logs nor undoes a newer edit's record (TASK-4103 C2b-i r1-1).
func (s *Server) firstMissedWarning(scheduleID, updatedAt string) bool {
	for {
		prev, loaded := s.missedWarned.LoadOrStore(scheduleID, updatedAt)
		if !loaded {
			return true
		}
		if p, _ := prev.(string); p >= updatedAt {
			return false
		}
		if s.missedWarned.CompareAndSwap(scheduleID, prev, updatedAt) {
			return true
		}
	}
}

// writeScheduleNotFound is the 404 for an item with no schedule.
func writeScheduleNotFound(w http.ResponseWriter) {
	writeError(w, http.StatusNotFound, "not_found", "Schedule not found")
}

func writeScheduleBodyError(w http.ResponseWriter) {
	writeError(w, http.StatusBadRequest, "invalid_body", "Request body must be JSON")
}

func writeScheduleRequired(w http.ResponseWriter, field string) {
	writeError2(w, http.StatusBadRequest, "validation_error",
		"schedule "+field+" cannot be null",
		map[string]interface{}{"field": field, "code": "required"})
}

// itemClosedMessage answers a new schedule on a closed item (BUG-5062).
const itemClosedMessage = "The item is closed, so a reminder or schedule on it would never fire or appear on the agenda. " +
	"Reopen the item first."

// writeScheduleError maps a store error from a schedule write onto the API and
// reports whether it handled err. Nothing is persisted on any of these.
func writeScheduleError(w http.ResponseWriter, err error) bool {
	var mal *schedule.MalformedError
	var capErr *schedule.CapError
	var fld *store.ScheduleFieldError
	var closed *store.ErrItemClosed
	switch {
	case err == nil:
		return false
	case errors.As(err, &closed):
		writeError2(w, http.StatusConflict, "item_closed", itemClosedMessage,
			map[string]interface{}{"done_field": closed.DoneField, "item_status": closed.ItemStatus})
	case errors.As(err, &mal):
		writeError2(w, http.StatusBadRequest, "validation_error", mal.Error(),
			map[string]interface{}{"code": string(mal.Code), "part": mal.Part, "value": mal.Value})
	case errors.As(err, &capErr):
		switch capErr.Kind {
		case schedule.CapScan, schedule.CapStall:
			// Input-caused: the same rule fails the same way every time.
			writeError2(w, http.StatusBadRequest, "validation_error", capErr.Error(),
				map[string]interface{}{"code": "cap_" + string(capErr.Kind)})
		case schedule.CapTime:
			// Load-dependent, so not a property of the input.
			w.Header().Set("Retry-After", "1")
			writeError(w, http.StatusServiceUnavailable, "schedule_busy",
				"The schedule could not be computed in time; retry")
		default:
			// window and instances cannot happen on a write (NextAfter only);
			// anything softer would hide a bug.
			writeInternalError(w, err)
		}
	case errors.As(err, &fld):
		writeError2(w, http.StatusBadRequest, "validation_error", fld.Error(),
			map[string]interface{}{"field": fld.Field, "code": fld.Code})
	case errors.Is(err, store.ErrScheduleExhausted):
		writeError2(w, http.StatusBadRequest, "validation_error",
			"The rule has no occurrence at or after now",
			map[string]interface{}{"code": "exhausted"})
	case errors.Is(err, store.ErrScheduleItemGone):
		writeError(w, http.StatusNotFound, "not_found", "Item not found")
	case errors.Is(err, store.ErrScheduleExists):
		writeError(w, http.StatusConflict, "schedule_exists",
			"This item already has a schedule. PATCH changes it and DELETE removes it.")
	case errors.Is(err, store.ErrReminderManaged):
		writeReminderManaged(w, "")
	case errors.Is(err, store.ErrHardDeadlineRenegotiate):
		writeError2(w, http.StatusConflict, "hard_deadline",
			"A hard deadline changes only by renegotiation: POST .../commitment/renegotiate, with a reason",
			map[string]interface{}{"field": "deadline", "code": "combination"})
	default:
		writeInternalError(w, err)
	}
	return true
}

// writeScheduleItemGone answers a write whose item went away under it (a move
// archived it while the write waited): the answer the door's own pre-check gives,
// 409 archived; 404 only if it is truly gone. It reports whether it answered.
func (s *Server) writeScheduleItemGone(w http.ResponseWriter, r *http.Request, workspaceID string, err error) bool {
	if !errors.Is(err, store.ErrScheduleItemGone) {
		return false
	}
	s.writeItemResolveError(w, r, workspaceID, chi.URLParam(r, "itemSlug"))
	return true
}

// defaultScheduleZone is the creator's zone for a schedule that names neither
// a zone nor floating. It returns the zone name and the note that explains an
// unset account zone ("" when one is set).
func defaultScheduleZone(r *http.Request) (name, note string) {
	z := viewerZone(r)
	return z.Name, usertz.Note(z)
}

// strictScheduleBody decodes a request body with the transport rules every
// decodeJSON caller gets, then refuses a member T does not declare, so a typo
// such as `rrulee` is a 400 rather than a one-shot schedule.
func strictScheduleBody[T any](r *http.Request) (T, error) {
	raw, err := readBodyForDecode(r, defaultJSONBodyLimit)
	if err != nil {
		var out T
		return out, err
	}
	return scheduleBodyBytes[T](raw)
}

var errScheduleBodyNotObject = errors.New("schedule body is not a JSON object")

// scheduleBodyBytes also refuses a body that is not an object: a top-level
// null decodes into a struct as a no-op, so it would read as {} (TASK-4102
// PR2 r2, H-Q1). strictBodyBytes is shared with push devices and left as is.
func scheduleBodyBytes[T any](raw []byte) (T, error) {
	if t := bytes.TrimLeft(raw, " \t\r\n"); len(t) == 0 || t[0] != '{' {
		var out T
		return out, errScheduleBodyNotObject
	}
	return strictBodyBytes[T](raw)
}

// scheduleActivityMeta is the names-only metadata of a schedule write.
func scheduleActivityMeta(kind string, fields []string) string {
	m := map[string]any{"kind": kind}
	if fields != nil {
		m["fields"] = fields
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// recordScheduleWrite logs the activity and publishes the item event. Both are
// best-effort and non-transactional, like a verification. An item_updated SSE
// event rides the existing type; a schedule write does not bump the item seq.
func (s *Server) recordScheduleWrite(r *http.Request, workspaceID string, item *models.Item, action, meta string) {
	s.logActivityWithMeta(workspaceID, item.ID, action, r, meta)
	s.publishItemUpdatedFromRequest(workspaceID, item, r, true)
}

func isJSONNull(raw json.RawMessage) bool { return string(raw) == "null" }

func scheduleUpdateFromMembers(w http.ResponseWriter, raws map[string]json.RawMessage) (upd models.ScheduleUpdate, fields []string, ok bool) {
	names := make([]string, 0, len(raws))
	for name := range raws {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		raw := raws[name]
		if raw == nil {
			continue
		}
		fields = append(fields, name)
		null := isJSONNull(raw)
		clearable := name == "rrule" || name == "rdates" || name == "exdates"
		if null && !clearable {
			writeScheduleRequired(w, name)
			return upd, nil, false
		}
		var err error
		switch name {
		case "dtstart", "tz", "anchor", "audience", "rrule":
			var v string
			if !null {
				err = json.Unmarshal(raw, &v)
			}
			p := &v
			switch name {
			case "dtstart":
				upd.Dtstart = p
			case "tz":
				upd.Tz = p
			case "anchor":
				upd.Anchor = p
			case "audience":
				upd.Audience = p
			case "rrule":
				upd.Rrule = p
			}
		case "floating":
			var v bool
			err = json.Unmarshal(raw, &v)
			upd.Floating = &v
		case "lead_minutes":
			var v int
			err = json.Unmarshal(raw, &v)
			upd.LeadMinutes = &v
		case "rdates", "exdates":
			v := []string{}
			if !null {
				err = json.Unmarshal(raw, &v)
			}
			if v == nil {
				v = []string{}
			}
			if name == "rdates" {
				upd.RDates = &v
			} else {
				upd.ExDates = &v
			}
		}
		if err != nil {
			writeScheduleBodyError(w)
			return upd, nil, false
		}
	}
	return upd, fields, true
}

// handleDeleteItemCommitment removes an item's schedule and its managed reminder.
// DELETE /api/v1/workspaces/{slug}/items/{itemSlug}/commitment
func (s *Server) handleDeleteItemCommitment(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}
	item := s.resolveVisibleItem(w, r, workspaceID)
	if item == nil {
		return
	}
	if !s.requireEditPermission(w, r, workspaceID, item.ID, item.CollectionID) {
		return
	}
	cur, err := s.store.GetSchedule(workspaceID, item.ID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if cur == nil {
		writeScheduleNotFound(w)
		return
	}
	// Deleting a native schedule that has a deadline, then posting a new one,
	// would be a way around the renegotiation rule: the same people who may
	// renegotiate may remove it. The store reads the deadline under the
	// schedule's lock; the item's own delete is a different door.
	allowed, err := s.canRenegotiateCommitment(r, workspaceID, item)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	removed, err := s.store.DeleteScheduleChecked(workspaceID, item.ID, allowed, commitmentAssigneeGuard(r, item))
	if s.writeScheduleItemGone(w, r, workspaceID, err) {
		return
	}
	if errors.Is(err, store.ErrDeadlineDeleteChanged) {
		writeCommitmentChanged(w)
		return
	}
	if errors.Is(err, store.ErrDeadlineDeleteAuthority) {
		writeDeadlineOwnerRequired(w)
		return
	}
	if s.writeScheduleError(w, r, err) {
		return
	}
	if !removed {
		writeScheduleNotFound(w)
		return
	}
	s.missedWarned.Delete(cur.ID)
	s.recordScheduleWrite(r, workspaceID, item, "schedule_deleted", scheduleActivityMeta(cur.Kind, nil))
	writeJSON(w, http.StatusOK, map[string]any{"id": cur.ID, "deleted": true})
}

// scheduleResolveBody is POST .../commitment/resolve. Every member is a pointer so
// a missing one is told apart from an empty one.
type scheduleResolveBody struct {
	ConfirmPastDeadline *bool   `json:"confirm_past_deadline"`
	OccurrenceAt        *string `json:"occurrence_at"`
	State               *string `json:"state"`
	Comment             *string `json:"comment"`
	Until               *string `json:"until"`
	// EndSchedule consents to a done or skip that ends the schedule while the
	// item stays open (TASK-4537).
	EndSchedule *bool `json:"end_schedule"`
	// DismissEnded consents to ending an open item's schedule on its last
	// occurrence and dismisses it from Outstanding in the same transaction
	// (TASK-4806).
	DismissEnded *bool `json:"dismiss_ended"`
}

func writeResolveField(w http.ResponseWriter, field, code, msg string) {
	writeError2(w, http.StatusBadRequest, "validation_error", msg,
		map[string]interface{}{"field": field, "code": code})
}

// writeResolveError maps the errors only a resolve raises, then the shared
// schedule vocabulary. A stale answer carries the CURRENT outstanding
// occurrence so the caller can retry with it; a floating one is read in the
// caller's zone, like the view.
func writeResolveError(w http.ResponseWriter, r *http.Request, err error) bool {
	var stale *store.ErrStaleOccurrence
	var broken *store.ErrScheduleBroken
	switch {
	case errors.Is(err, store.ErrOccurrenceNotFired):
		writeError(w, http.StatusConflict, "not_fired", store.ErrOccurrenceNotFired.Error())
		return true
	case errors.As(err, &stale):
		details := map[string]interface{}{"ended": stale.Ended()}
		if !stale.Ended() && stale.Schedule.NextWall != nil {
			if at, ok, err := store.OutstandingInstant(stale.Schedule, viewerZone(r).Loc); err == nil && ok {
				details["next_occurrence"] = scheduleOccurrenceView{At: at.Format(time.RFC3339), Wall: *stale.Schedule.NextWall, State: stale.Schedule.OccurrenceState(), AcknowledgedAt: stale.Schedule.AcknowledgedAt, AcknowledgedBy: stale.Schedule.AcknowledgedBy}
			}
		}
		writeError2(w, http.StatusConflict, "stale",
			"That is not the schedule's outstanding occurrence; it was resolved, moved or ended since you read it", details)
		return true
	case errors.As(err, &broken):
		writeError2(w, http.StatusConflict, "schedule_error",
			"The schedule's rule no longer works; change its timing to repair it",
			map[string]interface{}{"error_code": broken.Code})
		return true
	case errors.Is(err, store.ErrScheduleNotFound):
		writeScheduleNotFound(w)
		return true
	}
	return writeScheduleError(w, err)
}

// parseResolveInstant reads an RFC3339 instant member.
func parseResolveInstant(w http.ResponseWriter, field string, raw *string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, *raw)
	if err != nil {
		writeResolveField(w, field, "format", field+" must be an RFC3339 instant")
		return time.Time{}, false
	}
	return t, true
}

// untilMalformedRefusal answers a snooze or move until that is neither an
// RFC3339 instant nor a bare date (TASK-4723).
const untilMalformedRefusal = "until must be an RFC3339 instant (e.g. 2026-08-01T09:00:00Z) or a bare date (YYYY-MM-DD), which lands at the start of your day in your account time zone"

// untilNoZoneRefusal answers a bare until from a caller with no account zone.
const untilNoZoneRefusal = "A bare date lands at the start of your day in your account time zone, and you have no account time zone. Set one with pad auth timezone <IANA> (or in the web settings), or give until as an RFC3339 instant (e.g. 2026-08-01T09:00:00Z)"

// resolveUntil reads a resolve's until. An RFC3339 instant is read as before.
// On snooze and move a bare YYYY-MM-DD (TASK-4723) lands at the CALLER's day
// start in the CALLER's account zone (callerDayStartInstant), and placed
// reports it. Refusals, written here (ok=false), are 400 validation_error on
// field until: a bare date on any other state, or on an agent-audience
// schedule, answers main's format refusal unchanged (the state check comes
// first, so done and skip do no lookup); a malformed snooze or move until
// names both forms; a bare date from a caller with no account zone is
// zone_unset, naming pad auth timezone.
func (s *Server) resolveUntil(w http.ResponseWriter, r *http.Request, workspaceID, itemID, state, raw string) (until time.Time, placed, ok bool) {
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t, false, true
	}
	if state != "snooze" && state != "move" {
		writeResolveField(w, "until", "format", "until must be an RFC3339 instant")
		return time.Time{}, false, false
	}
	day, bare := isBareDate(raw)
	if !bare {
		writeResolveField(w, "until", "format", untilMalformedRefusal)
		return time.Time{}, false, false
	}
	sc, err := s.store.GetSchedule(workspaceID, itemID)
	if err != nil {
		writeInternalError(w, err)
		return time.Time{}, false, false
	}
	if sc != nil && sc.Audience == "agent" {
		writeResolveField(w, "until", "format", "until must be an RFC3339 instant")
		return time.Time{}, false, false
	}
	if !viewerZone(r).Set {
		writeResolveField(w, "until", "zone_unset", untilNoZoneRefusal)
		return time.Time{}, false, false
	}
	return callerDayStartInstant(r, day), true, true
}

// resolveItemSchedule resolves through the commitment door and publishes the
// existing schedule and comment side effects.
func (s *Server) resolveItemSchedule(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}
	item := s.resolveVisibleItem(w, r, workspaceID)
	if item == nil {
		return
	}
	if !s.requireEditPermission(w, r, workspaceID, item.ID, item.CollectionID) {
		return
	}
	raw, err := readBodyForDecode(r, defaultJSONBodyLimit)
	if err != nil {
		writeScheduleBodyError(w)
		return
	}
	b, err := scheduleBodyBytes[commitmentResolveBody](raw)
	body, actualDoneAt := b.scheduleResolveBody, b.ActualDoneAt
	if err != nil {
		writeScheduleBodyError(w)
		return
	}
	if body.OccurrenceAt == nil {
		writeResolveField(w, "occurrence_at", "required", "occurrence_at is required")
		return
	}
	if body.State == nil {
		writeResolveField(w, "state", "required", "state is required")
		return
	}
	in := store.ResolveInput{State: *body.State, View: viewerZone(r).Loc}
	if in.OccurrenceAt, ok = parseResolveInstant(w, "occurrence_at", body.OccurrenceAt); !ok {
		return
	}
	if in.State == "ack" {
		if in.OccurrenceAt.Nanosecond() != 0 || strings.ContainsAny(*body.OccurrenceAt, ".,") {
			writeResolveField(w, "occurrence_at", "format", "occurrence_at must use whole seconds")
			return
		}
		// A member is present if any key matches it without regard to case, as
		// the decoder matches them, or if the decoder filled it; an explicit null
		// counts as present too.
		var members map[string]json.RawMessage
		_ = json.Unmarshal(raw, &members)
		decoded := map[string]bool{"until": body.Until != nil, "actual_done_at": actualDoneAt != nil, "comment": body.Comment != nil, "end_schedule": body.EndSchedule != nil, "dismiss_ended": body.DismissEnded != nil}
		for _, name := range []string{"until", "actual_done_at", "comment", "end_schedule", "dismiss_ended"} {
			present := decoded[name]
			for key := range members {
				if strings.EqualFold(key, name) {
					present = true
				}
			}
			if present {
				writeResolveField(w, name, "combination", name+" cannot be set with ack")
				return
			}
		}
	}
	if body.ConfirmPastDeadline != nil && *body.ConfirmPastDeadline {
		if in.State != "move" {
			writeResolveField(w, "confirm_past_deadline", "combination", "confirm_past_deadline is for move")
			return
		}
		in.ConfirmPastDeadline = true
	}
	if body.EndSchedule != nil {
		if in.State == "snooze" || in.State == "move" {
			writeResolveField(w, "end_schedule", "combination", "end_schedule is for done and skip")
			return
		}
		in.EndSchedule = *body.EndSchedule
	}
	if body.DismissEnded != nil {
		if in.State == "snooze" || in.State == "move" {
			writeResolveField(w, "dismiss_ended", "combination", "dismiss_ended is for done and skip")
			return
		}
		if *body.DismissEnded && body.EndSchedule != nil && !*body.EndSchedule {
			writeResolveField(w, "dismiss_ended", "combination", "dismiss_ended cannot be combined with end_schedule: false")
			return
		}
		in.DismissEnded = *body.DismissEnded
	}
	untilPlaced := false
	if body.Until != nil {
		u, placed, ok := s.resolveUntil(w, r, workspaceID, item.ID, in.State, *body.Until)
		if !ok {
			return
		}
		in.Until, untilPlaced = &u, placed
	}
	if actualDoneAt != nil {
		actual, ok := parseResolveInstant(w, "actual_done_at", actualDoneAt)
		if !ok {
			return
		}
		if in.State != "done" {
			writeResolveField(w, "actual_done_at", "state", "actual_done_at cannot be set unless state is done")
			return
		}
		in.ActualDoneAt = &actual
	}
	in.Actor, _ = actorFromRequest(r)
	in.ActorUserID = currentUserID(r)
	in.AgentName = agentNameFromRequest(r)
	var commentInput models.CommentCreate
	if body.Comment != nil && strings.TrimSpace(*body.Comment) != "" {
		commentInput.Body = *body.Comment
		stampCommentAttribution(r, &commentInput)
		in.Actor = commentInput.CreatedBy
		in.Comment = &store.ResolveComment{
			UserID:   currentUserID(r),
			Input:    commentInput,
			Activity: s.activityForRequest(workspaceID, item.ID, "commented", r, ""),
		}
	}

	if in.State == "skip" {
		// The same authority as renegotiate and DELETE; the store applies it only
		// to a native row whose deadline has not passed.
		allowed, err := s.canRenegotiateCommitment(r, workspaceID, item)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		in.MaySkipBeforeDeadline = allowed
		in.ExpectedAssignee = commitmentAssigneeGuard(r, item)
	}

	in.LinkAccess, err = s.buildCommitmentAccess(r, s.store.Q(), workspaceID, item.ID, commitmentAccessLive)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	in.CommitmentAccessLoader = func(q store.Queryer) (models.CommitmentAccess, error) {
		return s.buildCommitmentAccess(r, q, workspaceID, item.ID, commitmentAccessLive)
	}
	res, err := s.store.ResolveOccurrence(workspaceID, item.ID, in)
	if errors.Is(err, store.ErrDeadlineApprovalRequired) && in.State == "move" && in.Until != nil {
		reason := ""
		if in.Comment != nil {
			reason = in.Comment.Input.Body
		}
		s.afterCommitmentRefusal(r, workspaceID, commitmentRefusalAttempt{move: &models.LinkedMoveInput{ItemID: item.ID, Role: "target", To: in.Until.UTC().Format(time.RFC3339), Actor: in.Actor, ActorUserID: in.ActorUserID, Reason: reason}})
	}
	if errors.Is(err, store.ErrSkipDeadlineAuthority) {
		writeSkipDeadlineOwnerRequired(w)
		return
	}
	if errors.Is(err, store.ErrCommitmentChanged) {
		writeSkipCommitmentChanged(w)
		return
	}
	var wouldEnd *store.ErrScheduleWouldEnd
	if errors.As(err, &wouldEnd) {
		s.writeItemStillOpen(w, r, item, in, wouldEnd)
		return
	}
	if s.writeScheduleItemGone(w, r, workspaceID, err) || s.writeResolveError(w, r, err) {
		return
	}

	if in.State == "ack" {
		if res.AckChanged {
			s.recordScheduleWrite(r, workspaceID, item, "schedule_acknowledged", resolveActivityMeta(res.Schedule.Kind, in.State))
		}
	} else {
		s.recordScheduleWrite(r, workspaceID, item, "schedule_resolved", resolveActivityMeta(res.Schedule.Kind, in.State))
	}
	resolution := map[string]any{
		"occurrence_at":   in.OccurrenceAt.UTC().Format(time.RFC3339),
		"state":           in.State,
		"missed_recorded": res.MissedRecorded,
	}
	if res.Comment != nil {
		resolution["comment_id"] = res.Comment.ID
		s.touchUserWrite(r, writeKindComment)
		s.publishCommentEvent(r.Context(), sseCommentCreated, workspaceID, item.ID, res.Comment.ID, item.Title, item.CollectionSlug, commentInput.CreatedBy, commentInput.Source)
		s.publishWatchNotification(watchevents.Notification{
			WorkspaceID:  workspaceID,
			ItemID:       item.ID,
			CollectionID: item.CollectionID,
			ItemRef:      item.Ref,
			Kind:         watchevents.KindComment,
			Actor:        commentInput.CreatedBy,
			ActorName:    actorNameFromRequest(r),
			Summary:      truncateForSummary(res.Comment.Body, 120),
		})
	}
	if res.TargetAfterDeadline {
		resolution["warning"] = "target_after_deadline"
	}
	if res.EndedItemOpen {
		resolution["item_still_open"] = true
	}
	if res.EndedDismissed {
		resolution["ended_dismissed"] = true
		s.recordScheduleEndDismissedActivity(r, workspaceID, item, res.Schedule.Kind)
	}
	if untilPlaced {
		resolution["until"] = in.Until.UTC().Format(time.RFC3339)
		resolution["resolved_from"] = resolvedFromDayStart
	}
	v, err := s.buildCommitmentView(r, workspaceID, item, res.Schedule, "")
	if errors.Is(err, store.ErrScheduleNotFound) {
		writeScheduleNotFound(w)
		return
	}
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if in.State == "snooze" || in.State == "move" {
		if v.MovesSummary != "" {
			resolution["moves_summary"] = v.MovesSummary
		}
		if in.Comment == nil {
			resolution["reason_hint"] = resolveReasonHint
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"commitment": v, "resolution": resolution})
}

// The hints name the member that carries a reason; it is never required.
const (
	resolveReasonHint = "No reason was given. The comment field records one."
	moveReasonHint    = "No reason was given. The reason field records one."
)

// resolveActivityMeta is the names-only metadata of a resolution: the schedule's
// kind and the state chosen. No comment text, wall, instant or rule.
func resolveActivityMeta(kind, state string) string {
	b, _ := json.Marshal(map[string]string{"kind": kind, "state": state})
	return string(b)
}
