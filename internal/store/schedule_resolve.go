package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/schedule"
)

// Resolving a schedule's outstanding occurrence (TASK-4103 C2b, DOC-4098).
//
// done and skip close the occurrence and advance the schedule to the next one.
// Snooze changes reminder timing; move changes the target. A past move arms
// only the next future occurrence. Everything is ONE transaction: the optional comment and its activity,
// the occurrence rows, the schedule and the managed reminder commit together or
// not at all.
//
// LOCK ORDER (Postgres): resolve enters through the same pin statement as a
// fire (item, workspace, schedule, in the OF-list order), so a fire and a
// resolve of one schedule conflict at the first lock and the loser waits there
// holding nothing the winner needs. After the pin it takes the comment and
// activity inserts (their FK locks are on rows already held), the occurrence
// rows (FK parent: the held schedule), the schedule UPDATE and the managed row,
// the order every schedule writer uses. Nothing requests an item or workspace
// row after the schedule. Two resolves serialise on the pin and the second
// finds the advanced schedule and is stale; the exactly-once guarantee rests on
// the pin and the stale check inside the transaction, not on a unique index.

// maxResolveUntil bounds how far ahead a snooze or move may land.
const maxResolveUntil = 366 * 24 * time.Hour

var (
	// ErrScheduleNotFound is the answer when the item has no schedule.
	ErrScheduleNotFound = errors.New("item has no schedule")
	// ErrCommitmentPreviewRequired redirects linked resolves that need review.
	ErrCommitmentPreviewRequired = errors.New("this linked change needs a commitment move preview before applying")
)

// ErrTargetAfterDeadline requires explicit consent to move a target past its own deadline.
type ErrTargetAfterDeadline struct{ Deadline time.Time }

func (e *ErrTargetAfterDeadline) Error() string {
	return fmt.Sprintf("This moves the target past its hard deadline (%s). Confirm to move it anyway: send confirm_past_deadline: true.", e.Deadline.UTC().Format(time.RFC3339))
}

// ErrStaleOccurrence is the answer when the occurrence_at a caller names is not
// the schedule's outstanding one (already resolved, moved on, the schedule
// ended, or a floating one read in another zone). Schedule is the current
// state, so the caller can retry with the occurrence it carries.
type ErrStaleOccurrence struct {
	Schedule *models.ItemSchedule
}

func (e *ErrStaleOccurrence) Error() string { return "occurrence is not the outstanding one" }

// Ended reports whether the schedule has no outstanding occurrence.
func (e *ErrStaleOccurrence) Ended() bool {
	return e.Schedule.EndedAt != nil || e.Schedule.NextAt == nil
}

// ErrScheduleBroken is the answer for a schedule whose stored rule no longer
// compiles (error_code is set). Nothing is advanced or ended silently; a timing
// edit clears it.
type ErrScheduleBroken struct {
	Code string
}

func (e *ErrScheduleBroken) Error() string { return "schedule rule is broken: " + e.Code }

// ResolveComment is the optional comment of a resolution: written in the same
// transaction, with the activity row it links to.
type ResolveComment struct {
	UserID   string
	Input    models.CommentCreate
	Activity models.Activity
}

// ResolveInput is what a caller resolves: the occurrence it saw and what to do.
type ResolveInput struct {
	ConfirmPastDeadline    bool
	undo                   *resolutionUndo
	CommitmentAccessLoader CommitmentAccessLoader `json:"-"`
	// ActorUserID identifies the human separately from the journal actor kind.
	// It excludes their own move notice and records acknowledgement provenance.
	ActorUserID  string
	AgentName    string
	LinkAccess   models.CommitmentAccess
	ActualDoneAt *time.Time
	OccurrenceAt time.Time
	State        string     // done | skip | snooze | move | ack
	Until        *time.Time // snooze: the re-fire instant. move: the new due instant
	// View is the caller's own zone: the caller must pass ITS zone, not the
	// recipient's (the HTTP handler passes viewerZone(r).Loc). A floating occurrence that has not fired is
	// read in the zone of whoever looks, so the instant the caller saw is
	// accepted in either its zone or the recipient's.
	View    *time.Location
	Actor   string // schedule_occurrences.actor: "user" or "agent"
	Comment *ResolveComment
	// MaySkipBeforeDeadline is the caller's decision that the actor may skip an
	// occurrence of a native row whose deadline has not passed (the assignee, a
	// workspace owner, or any editor on an unassigned item). ExpectedAssignee
	// guards that decision as DeleteScheduleChecked's does: nil means it does not
	// depend on assignment.
	MaySkipBeforeDeadline bool
	ExpectedAssignee      *string
	// EndSchedule is the caller's consent to a done or skip that ends the
	// schedule while the item is still open. The zero value refuses that with
	// ErrScheduleWouldEnd; it has no effect when a next occurrence exists or the
	// item is closed.
	EndSchedule bool
	// DismissEnded consents to ending an open item's schedule on its last
	// occurrence and dismisses the ending from Outstanding in the same
	// transaction (TASK-4806).
	DismissEnded bool
}

// ResolveResult is the committed resolution.
type ResolveResult struct {
	Schedule       *models.ItemSchedule
	Comment        *models.Comment
	AckChanged     bool
	MissedRecorded int
	// TargetAfterDeadline is set by a move that put the target after the row's
	// own deadline. The move is saved; the deadline and its miss are unchanged.
	TargetAfterDeadline bool
	// EndedItemOpen is set when the resolution ended the schedule, with the
	// caller's consent, while the item stayed open.
	EndedItemOpen bool
	// EndedDismissed is set when the resolution ended the schedule with the item
	// open and dismissed it from Outstanding in the same transaction.
	EndedDismissed bool
}

// ErrScheduleWouldEnd refuses a done or skip of the last occurrence of an open
// item's schedule when the caller did not consent to ending it. Nothing is
// written. Fired and Acknowledged describe the occurrence, so a caller can
// offer an acknowledgement instead.
type ErrScheduleWouldEnd struct {
	Fired        bool
	Acknowledged bool
	DoneField    string
	CloseOptions []string
}

func (e *ErrScheduleWouldEnd) Error() string {
	return "the schedule ends with this occurrence and the item is still open"
}

// ErrSkipDeadlineAuthority refuses a skip of an occurrence whose hard deadline
// has not passed when the actor may not drop that promise.
var ErrSkipDeadlineAuthority = errors.New("only the assignee or a workspace owner can skip this occurrence before its hard deadline")

// ResolveOccurrence resolves the outstanding occurrence of an item's schedule.
func (s *Store) ResolveOccurrence(workspaceID, itemID string, in ResolveInput) (*ResolveResult, error) {
	return s.resolveOccurrenceAt(workspaceID, itemID, in, time.Now())
}

func (s *Store) resolveOccurrenceAt(workspaceID, itemID string, in ResolveInput, nowT time.Time) (*ResolveResult, error) {
	// Every stamp and walk of a resolve is a whole second: the engine's walls
	// are, and an elapsed grid must read back exactly from its start.
	// The past-target checks read the clock as it is: a fraction of a second
	// matters to "has this instant gone by".
	clock := nowT.UTC()
	nowT = clock.Truncate(time.Second)
	actual, actualSource := nowT, "recorded_now"
	if in.ActualDoneAt != nil {
		if in.State != "done" {
			return nil, fieldErr("actual_done_at", "combination", "actual completion is for done")
		}
		if in.ActualDoneAt.IsZero() {
			return nil, fieldErr("actual_done_at", "range", "actual completion cannot be zero")
		}
		reported := in.ActualDoneAt.UTC().Truncate(time.Second)
		if reported.After(nowT) {
			return nil, fieldErr("actual_done_at", "range", "actual completion cannot be in the future")
		}
		actual, actualSource = reported, "reported"
	}
	if in.State == "ack" {
		if in.Comment != nil {
			return nil, fieldErr("comment", "combination", "comment cannot be set with ack")
		}
		if in.OccurrenceAt.Nanosecond() != 0 {
			return nil, fieldErr("occurrence_at", "format", "occurrence_at must use whole seconds")
		}
	}
	switch in.State {
	case "done", "skip", "ack":
		if in.Until != nil {
			return nil, fieldErr("until", "combination", "until is for snooze and move")
		}
	case "snooze", "move":
		if in.Until == nil {
			return nil, fieldErr("until", "required", "snooze and move need until")
		}
		if in.State == "snooze" && !in.Until.After(clock) {
			return nil, fieldErr("until", "range", "until must be after now and within 366 days")
		}
		if in.Until.After(nowT.Add(maxResolveUntil)) {
			return nil, fieldErr("until", "range", "until must be within 366 days")
		}
	default:
		return nil, fieldErr("state", "enum", "state must be one of done, skip, snooze, move, ack")
	}

	// The terminal filter reads through the pool, which can be one connection, so
	// it is loaded before the transaction holds it (as renegotiation does).
	var openFilter string
	var openArgs []any
	if in.State == "skip" || in.State == "move" {
		openFilter, openArgs = s.nonTerminalFilter(workspaceID, "i")
	}
	moveChecksDeadline := false
	if s.beforeCommitmentPin != nil && (in.State == "skip" || in.State == "done") {
		s.beforeCommitmentPin() // test seam: the item changes between the handler's read and the lock
	}

	var budget *linkBudget
	if in.State == "move" {
		budget = s.newLinkBudget()
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("resolve schedule: %w", err)
	}
	defer tx.Rollback()

	if err := s.pinScheduleTx(tx, workspaceID, itemID); err != nil {
		return nil, err
	}
	sc, err := s.getScheduleQ(tx, workspaceID, itemID, false)
	if err != nil {
		return nil, err
	}
	if sc == nil {
		return nil, ErrScheduleNotFound
	}
	if in.CommitmentAccessLoader != nil {
		in.LinkAccess, err = in.CommitmentAccessLoader(tx)
		if err != nil {
			return nil, err
		}
	}
	var component *commitmentComponent
	if in.State == "move" {
		component, err = s.cascadeLinkedTx(tx, sc, openFilter, openArgs, "")
		if err != nil {
			return nil, err
		}
		if component != nil {
			if err := s.setTxTimeoutsCtx(budget.ctx, tx, linkTxBudget, linkTxBudget); err != nil {
				return nil, err
			}
		}
	}

	if in.ActualDoneAt != nil {
		created, err := time.Parse(time.RFC3339Nano, sc.CreatedAt)
		if err != nil {
			return nil, fmt.Errorf("parse schedule created_at: %w", err)
		}
		if actual.Before(created.Truncate(time.Second)) {
			return nil, fieldErr("actual_done_at", "range", "actual completion cannot be before schedule creation; the earliest allowed is "+created.UTC().Truncate(time.Second).Format(time.RFC3339))
		}
	}
	var moveRoles *scheduleRoles
	if in.State == "move" {
		roles, err := s.scheduleRolesOf(tx, sc)
		if err != nil {
			return nil, err
		}
		moveRoles = &roles
	}

	if sc.EndedAt != nil || sc.NextAt == nil || sc.NextWall == nil {
		if in.State == "done" {
			return s.completeLapsedOccurrenceTx(tx, sc, in, in.OccurrenceAt.UTC().Truncate(time.Second), nowT, actual, actualSource)
		}
		return nil, &ErrStaleOccurrence{Schedule: sc}
	}
	var rec *time.Location // the recipient's zone; nil for a pinned schedule
	if sc.Floating {
		if rec, err = s.scheduleRecipientZone(tx, itemID); err != nil {
			return nil, err
		}
	}
	cands := []*time.Location{rec}
	if sc.Floating && !sc.ReminderFired && sc.NextOverrideAt == nil && in.View != nil {
		cands = append(cands, in.View)
	}
	want := in.OccurrenceAt.UTC().Truncate(time.Second)
	var x, xRec time.Time // xRec: the recipient's reading, the first candidate
	matched := false
	for i, v := range cands {
		cur, ok, err := OutstandingInstant(sc, v)
		if err != nil {
			return nil, err
		}
		if i == 0 && ok {
			xRec = cur.Truncate(time.Second)
		}
		if ok && cur.Truncate(time.Second).Equal(want) {
			x, matched = cur.Truncate(time.Second), true
			break
		}
	}
	if !matched {
		if in.State == "done" {
			return s.completeLapsedOccurrenceTx(tx, sc, in, want, nowT, actual, actualSource)
		}
		return nil, &ErrStaleOccurrence{Schedule: sc}
	}
	if sc.ErrorCode != nil {
		return nil, &ErrScheduleBroken{Code: *sc.ErrorCode}
	}
	if in.State == "ack" {
		res, err := s.ackOccurrenceTx(tx, sc, in, x, nowT)
		if err != nil {
			return nil, err
		}
		return s.commitResolve(tx, workspaceID, itemID, res, commitResolution)
	}
	// Every write below stores the recipient's reading; the caller's zone only
	// gated acceptance. A snooze or move that kept the caller's reading would
	// pin next_at, and its history row, to the caller's instant (TASK-4446).
	if !xRec.IsZero() {
		x = xRec
	}
	if moveRoles != nil && moveRoles.DeadlineDays != nil {
		// Move policy speaks only for an occurrence the caller really named.
		if moveRoles.Origin != "native" {
			// The evaluator does not run on a legacy row, so its target is the
			// only date anything enforces, and renegotiation refuses it too.
			return nil, fieldErr("state", "combination", "a legacy hard deadline cannot be moved; PATCH .../commitment naming a role converts the row to native roles, after which the target can be moved")
		}
		// A native deadline is its own role: a move changes the target only.
		// A move into the past would arm the next occurrence and drop this
		// occurrence's deadline unrecorded, so it is refused as snooze is.
		if !in.Until.After(clock) {
			return nil, fieldErr("until", "range", "until must be after now on a schedule with a hard deadline")
		}
		moveChecksDeadline = true
	}

	res := &ResolveResult{}
	var pastDeadline *ErrTargetAfterDeadline
	if moveChecksDeadline {
		// The deadline is read through the evaluator's own candidate, so a
		// per-occurrence override counts. A move does not change it.
		d, _, err := s.deadlineStateTx(tx, sc.ID)
		if err != nil {
			return nil, err
		}
		if d != nil && in.Until.After(d.at) {
			res.TargetAfterDeadline = true
			pastDeadline = &ErrTargetAfterDeadline{Deadline: d.at}
		}
	}

	// Settle and close due lapsing occurrences before the optional comment: a
	// refused move must not commit a comment alongside its lapse.
	var linked *linkedPlan
	if component != nil {
		until, _ := time.Parse(time.RFC3339, NormalizeInstant(*in.Until))
		linked, err = s.planLinkedTx(tx, component, workspaceID, itemID, schedule.RoleTarget, until, true)
		if err != nil {
			return nil, err
		}
		reason := ""
		if in.Comment != nil {
			reason = strings.TrimSpace(in.Comment.Input.Body)
		}
		if _, _, err := s.settleLinkedPlan(linked, budget, linkedOptions{actor: in.Actor, reason: reason, access: in.LinkAccess, resolve: true}); err != nil {
			return nil, err
		}
	}
	// Linked preview requirements take precedence, but refusal precedes lapse,
	// undo capture and every resolution write.
	if pastDeadline != nil && !in.ConfirmPastDeadline {
		return nil, pastDeadline
	}
	if linked != nil {
		if lapsed, err := s.lapseDueInPlanTx(tx, linked, nowT); err != nil {
			return nil, err
		} else if lapsed {
			if err := budget.commit(tx); err != nil {
				return nil, err
			}
			return nil, ErrCommitmentChanged
		}
	}
	undo, err := s.captureResolutionUndoTx(tx, sc, in.State, in.Actor, in.ActorUserID, x, nowT)
	if err != nil {
		return nil, err
	}
	in.undo = undo

	if in.State == "skip" {
		if err := s.skipDeadlineGuardTx(tx, itemID, sc, in, nowT, openFilter, openArgs); err != nil {
			return nil, err
		}
	}

	before, err := s.scheduleSnapshotTx(tx, sc.ID)
	if err != nil {
		return nil, err
	}
	ts := nowT.Format(time.RFC3339)
	commentID := ""
	if in.Comment != nil && (in.State != "move" || strings.TrimSpace(in.Comment.Input.Body) != "") {
		in.Comment.Input.ActivityID, err = s.createActivityQ(tx, in.Comment.Activity)
		if err != nil {
			return nil, fmt.Errorf("insert activity for resolution: %w", err)
		}
		if commentID, err = s.createCommentTx(tx, workspaceID, itemID, in.Comment.UserID, in.Comment.Input); err != nil {
			return nil, err
		}
		if res.Comment, err = s.getCommentQ(tx, commentID); err != nil {
			return nil, err
		}
	}
	undo.CommentID = commentID
	xAt, xWall := x.Format(time.RFC3339), *sc.NextWall

	if in.State == "snooze" || in.State == "move" {
		if linked != nil {
			reason := ""
			if in.Comment != nil {
				reason = strings.TrimSpace(in.Comment.Input.Body)
			}
			noticeActor := in.Actor
			if in.Actor == "user" {
				noticeActor = in.ActorUserID
				if noticeActor == "" && in.Comment != nil {
					noticeActor = in.Comment.UserID
				}
			}
			linked.undo = undo
			if err := s.applyLinkedPlanTx(tx, linked, in.Actor, noticeActor, reason, "Moved with a linked date", nowT, budget); err != nil {
				return nil, err
			}
			if commentID != "" {
				// The row the cascade wrote, at the recipient's instant.
				at := linked.nodes[linked.root].x.Format(time.RFC3339)
				if err := s.upsertOccurrenceTx(tx, sc.ID, at, xWall, "moved", commentID, in.Actor, ts); err != nil {
					return nil, err
				}
			}
			if err := s.finishResolutionUndoTx(tx, sc, undo); err != nil {
				return nil, err
			}
			return s.commitResolve(tx, workspaceID, itemID, res, budget.commit)
		}
		until := time.Time{}
		if p, err := time.Parse(time.RFC3339, NormalizeInstant(*in.Until)); err == nil {
			until = p
		}
		override := until // move: the new DUE instant, the lead is subtracted at fire
		if in.State == "snooze" {
			// A snooze names the RE-FIRE instant: the lead is added back so
			// fireInstant, unchanged, lands exactly on until.
			override = until.Add(time.Duration(sc.LeadMinutes) * time.Minute)
		}
		fire, err := reminderFireAt(sc, rec, x, xWall, override, in.State == "move", until, nowT)
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(s.q(`UPDATE item_schedules SET next_at = ?, next_override_at = ?, updated_at = ? WHERE id = ?`),
			xAt, override.UTC().Format(time.RFC3339), ts, sc.ID); err != nil {
			return nil, fmt.Errorf("snooze schedule: %w", err)
		}
		key, role := OccurrenceKey(sc, xAt, xWall), ""
		if in.State == "move" {
			role = "target"
			if err := s.upsertOccurrenceTx(tx, sc.ID, xAt, xWall, "moved", commentID, in.Actor, ts); err != nil {
				return nil, err
			}
			if err := s.upsertScheduleOverrideTx(tx, sc.ID, key, role, until, nil); err != nil {
				return nil, err
			}
		}
		if in.State == "move" && !until.After(nowT) {
			n, err := s.armAfterPastMoveTx(tx, sc, rec, x, nowT, ts, undo)
			if err != nil {
				return nil, err
			}
			res.MissedRecorded += n
			if err := s.openGatesForBlockerTx(tx, sc.WorkspaceID, sc.ItemID); err != nil {
				return nil, err
			}
		} else if err := s.armManagedReminderTx(tx, sc, NormalizeInstant(fire)); err != nil {
			return nil, err
		}
		reason, source := "", "system"
		if in.State == "move" {
			reason = "Rescheduled"
		}
		if in.Comment != nil && strings.TrimSpace(in.Comment.Input.Body) != "" {
			reason, source = in.Comment.Input.Body, "user"
		}
		after, err := s.scheduleSnapshotTx(tx, sc.ID)
		if err != nil {
			return nil, err
		}
		if err := s.journalResolutionTx(tx, undo, sc.ID, in.State, key, role, before, after, in.Actor, reason, source); err != nil {
			return nil, err
		}
		if err := s.finishResolutionUndoTx(tx, sc, undo); err != nil {
			return nil, err
		}
		return s.commitResolve(tx, workspaceID, itemID, res, commitResolution)
	}

	closed, err := s.closeOccurrenceTx(tx, sc, in, rec, x, nowT, actual, actualSource, commentID, before)
	if err != nil {
		return nil, err
	}
	res.MissedRecorded += closed.MissedRecorded
	res.EndedItemOpen = closed.EndedItemOpen
	res.EndedDismissed = closed.EndedDismissed
	if in.State == "skip" {
		// A skip cancels the occurrence: a link under the cancel policy marks its
		// paired child occurrence No longer needed, in this transaction.
		if err := s.markChildrenNoLongerNeededTx(tx, sc, in.Actor, nowT, openFilter, openArgs, in.LinkAccess); err != nil {
			return nil, err
		}
	}
	if err := s.finishResolutionUndoTx(tx, sc, undo); err != nil {
		return nil, err
	}
	return s.commitResolve(tx, workspaceID, itemID, res, commitResolution)
}

// completeLapsedOccurrenceTx records work delivered after an obligation closed.
// It updates history only; the current occurrence and managed reminder stay armed.
func (s *Store) completeLapsedOccurrenceTx(tx *sql.Tx, sc *models.ItemSchedule, in ResolveInput, want, nowT, actual time.Time, actualSource string) (*ResolveResult, error) {
	var at, wall string
	err := tx.QueryRow(s.q(`SELECT occurrence_at,occurrence_wall FROM schedule_occurrences WHERE schedule_id=? AND occurrence_at=? AND state='lapsed'`), sc.ID, NormalizeInstant(want)).Scan(&at, &wall)
	if errors.Is(err, sql.ErrNoRows) && sc.Floating && in.View != nil {
		start, parseErr := schedule.ParseWall(sc.Dtstart)
		if parseErr != nil {
			return nil, parseErr
		}
		w := wallOf(want.In(in.View))
		w.AllDay = start.AllDay
		err = tx.QueryRow(s.q(`SELECT occurrence_at,occurrence_wall FROM schedule_occurrences WHERE schedule_id=? AND occurrence_wall=? AND state='lapsed'`), sc.ID, w.String()).Scan(&at, &wall)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &ErrStaleOccurrence{Schedule: sc}
	}
	if err != nil {
		return nil, err
	}
	undo, err := s.captureHistoryUndoTx(tx, sc, at, wall, in.Actor, in.ActorUserID, nowT)
	if err != nil {
		return nil, err
	}
	res := &ResolveResult{}
	commentID := ""
	if in.Comment != nil {
		in.Comment.Input.ActivityID, err = s.createActivityQ(tx, in.Comment.Activity)
		if err != nil {
			return nil, fmt.Errorf("insert activity for resolution: %w", err)
		}
		commentID, err = s.createCommentTx(tx, sc.WorkspaceID, sc.ItemID, in.Comment.UserID, in.Comment.Input)
		if err != nil {
			return nil, err
		}
		res.Comment, err = s.getCommentQ(tx, commentID)
		if err != nil {
			return nil, err
		}
	}
	undo.CommentID = commentID
	if _, err := tx.Exec(s.q(`UPDATE schedule_occurrences SET state='done',comment_id=?,actor=?,resolved_at=?,actual_done_at=?,actual_source=? WHERE schedule_id=? AND occurrence_at=? AND state='lapsed'`), nilIfEmpty(commentID), in.Actor, nowT.Format(time.RFC3339), NormalizeInstant(actual), actualSource, sc.ID, at); err != nil {
		return nil, err
	}
	// The row keeps the offsets the lapse stamped; only a row that somehow
	// lacks a stamp takes the current ones.
	if err := s.stampOccurrenceRolesTx(tx, sc.ID, "occurrence_at", at); err != nil {
		return nil, err
	}
	if err := s.openGatesForBlockerTx(tx, sc.WorkspaceID, sc.ItemID); err != nil {
		return nil, err
	}
	key := OccurrenceKey(sc, at, wall)
	if err := s.snapshotMilestoneEvidenceTx(tx, sc.WorkspaceID, sc.ID, key); err != nil {
		return nil, err
	}
	if in.ActualDoneAt != nil {
		// Correction must judge the closed occurrence wall, including on a
		// one-off whose current next_wall is now NULL.
		history := *sc
		history.NextAt, history.NextWall = &at, &wall
		if err := s.recordOnTimeCorrectionTx(tx, &history, key, actual, undo); err != nil {
			return nil, err
		}
	}
	if err := s.journalResolutionTx(tx, undo, sc.ID, "done", key, "", "", "", in.Actor, "", "system"); err != nil {
		return nil, err
	}
	if err := s.finishResolutionUndoTx(tx, sc, undo); err != nil {
		return nil, err
	}
	return s.commitResolve(tx, sc.WorkspaceID, sc.ItemID, res, commitResolution)
}

// closeOccurrenceTx is the shared done, skip and lapse advance path. The caller
// holds the schedule pin and commits the occurrence, schedule and reminder together.
func (s *Store) closeOccurrenceTx(tx *sql.Tx, sc *models.ItemSchedule, in ResolveInput, rec *time.Location, x, nowT, actual time.Time, actualSource, commentID, before string) (*ResolveResult, error) {
	if in.undo == nil {
		var err error
		in.undo, err = s.captureResolutionUndoTx(tx, sc, in.State, in.Actor, in.ActorUserID, x, nowT)
		if err != nil {
			return nil, err
		}
	}
	xAt, xWall := x.Format(time.RFC3339), *sc.NextWall
	ts := nowT.Format(time.RFC3339)
	res := &ResolveResult{}
	completion := nowT
	if in.State == "done" {
		completion = actual
	}
	advanceNow := nowT
	if in.State == "lapsed" && sc.Anchor != "completion" {
		// nextAfterResolve floors its search at both now-1s and the occurrence.
		// A calendar lapse must take the next grid instance, even if it is past.
		advanceNow = x
	}
	occ, found, anchorWall, c, err := s.nextAfterResolve(sc, rec, x, advanceNow, completion)
	if err != nil && in.State == "lapsed" {
		// Expansion failed before any closure writes; keep the miss and leave
		// the occurrence outstanding until the schedule can be repaired.
		return nil, nil
	}
	var capErr *schedule.CapError
	if in.ActualDoneAt != nil && sc.Anchor == "completion" && errors.As(err, &capErr) {
		return nil, fieldErr("actual_done_at", "range", "actual completion exceeds schedule expansion limits")
	}
	if errors.Is(err, errNoExactStart) {
		// Unreachable for a real zone (see exactElapsedStart): the schedule goes
		// to its error state, like a stored rule that no longer compiles, not a 500.
		tx.Rollback()
		code := string(schedule.CodeUnsupported)
		// Guarded by the snapshot read: a timing edit landing after the rollback is not marked broken.
		if _, uerr := s.db.Exec(s.q(`UPDATE item_schedules SET error_code = ?, updated_at = ? WHERE id = ? AND updated_at = ?`), code, ts, sc.ID, sc.UpdatedAt); uerr != nil {
			return nil, fmt.Errorf("record schedule error_code: %w", uerr)
		}
		return nil, &ErrScheduleBroken{Code: code}
	}
	if err != nil {
		return nil, err
	}
	endedItemOpen := false
	endedDismissed := false
	var dismissedAt any
	if !found && (in.State == "done" || in.State == "skip") {
		// The last occurrence: ending the schedule of an open item drops it from
		// every dated view, so it needs the caller's consent. The item is read
		// under the pin, after any concurrent close or reopen committed.
		filter, err := s.itemDoneFilterTx(tx, sc.ItemID)
		if err != nil {
			return nil, err
		}
		if len(filter.writableTerminals) == 0 {
			// The item cannot reach a terminal state, so ending the schedule needs
			// neither consent nor an Outstanding entry.
			dismissedAt = ts
		} else {
			doneExpr, args := s.buildChildrenDoneExpr([]collectionDoneFilter{filter}, "i")
			open, err := s.itemOpenTx(tx, sc.ItemID, "NOT "+doneExpr, args)
			if err != nil {
				return nil, err
			}
			if open && !in.EndSchedule && !in.DismissEnded {
				return nil, &ErrScheduleWouldEnd{Fired: sc.ReminderFired, Acknowledged: sc.ReminderAckedAt != nil, DoneField: filter.doneKey, CloseOptions: filter.closeOptions()}
			}
			endedItemOpen = open
			if open && in.DismissEnded {
				dismissedAt = ts
				endedDismissed = true
			}
		}
	}
	if in.State != "lapsed" {
		// Done and skip record passed-over instances. Lapse judges each
		// occurrence's own deadline instead, in the evaluator.
		passedBy := nowT
		if found && occ.At.Before(nowT) {
			// A backdated completion can arm a past occurrence. It is still
			// waiting, so neither it nor anything after it has been missed.
			passedBy = occ.At
		}
		missed, _, err := missedOccurrences(sc, rec, passedBy)
		if err != nil {
			return nil, err
		}
		for _, m := range missed {
			n, err := s.insertMissedTx(tx, sc.ID, m, ts, in.undo)
			if err != nil {
				return nil, err
			}
			res.MissedRecorded += n
		}
	}
	state := "done"
	if in.State == "skip" {
		state = "skipped"
	} else if in.State == "lapsed" {
		state = "lapsed"
	}
	if err := s.upsertOccurrenceTx(tx, sc.ID, xAt, xWall, state, commentID, in.Actor, ts); err != nil {
		return nil, err
	}
	if err := s.openGatesForBlockerTx(tx, sc.WorkspaceID, sc.ItemID); err != nil {
		return nil, err
	}

	if in.State == "done" {
		column, identity := "occurrence_at", xAt
		if len(xWall) == 10 {
			column, identity = "occurrence_wall", xWall
		}
		if _, err := tx.Exec(s.q(`UPDATE schedule_occurrences SET actual_done_at=?,actual_source=? WHERE schedule_id=? AND `+column+`=?`), NormalizeInstant(actual), actualSource, sc.ID, identity); err != nil {
			return nil, err
		}
		if err := s.snapshotMilestoneEvidenceTx(tx, sc.WorkspaceID, sc.ID, OccurrenceKey(sc, xAt, xWall)); err != nil {
			return nil, err
		}
		if in.ActualDoneAt != nil {
			if err := s.recordOnTimeCorrectionTx(tx, sc, OccurrenceKey(sc, xAt, xWall), actual, in.undo); err != nil {
				return nil, err
			}
		}
	}
	var nextAt, nextWall, endedAt any
	var remindAt string
	if found {
		roles, err := s.scheduleRolesOf(tx, sc)
		if err != nil {
			return nil, err
		}
		arm, err := armSchedule(c, occ, sc.LeadMinutes, roles.target(), nil)
		if err != nil {
			return nil, err
		}
		nextAt, nextWall, remindAt = NormalizeInstant(arm.NextAt), arm.NextWall.String(), NormalizeInstant(arm.RemindAt)
	} else {
		endedAt = ts
	}
	if _, err := tx.Exec(s.q(`
		UPDATE item_schedules SET next_at = ?, next_wall = ?, next_override_at = NULL, anchor_wall = ?, ended_at = ?, ended_dismissed_at = ?, updated_at = ?
		WHERE id = ?`), nextAt, nextWall, nullStr(anchorWall), endedAt, dismissedAt, ts, sc.ID); err != nil {
		return nil, fmt.Errorf("advance schedule: %w", err)
	}
	if !found {
		if err := s.deleteManagedReminderTx(tx, sc.ID); err != nil {
			return nil, err
		}
	} else if ok, err := s.rearmManagedReminderTx(tx, sc.ID, remindAt); err != nil {
		return nil, err
	} else if !ok {
		if err := s.insertManagedReminderTx(tx, sc.WorkspaceID, sc.ItemID, sc.ID, remindAt); err != nil {
			return nil, err
		}
	}
	change := in.State
	if change == "lapsed" {
		// The miss journal is the evidence; reuse the skip journal change type.
		change = "skip"
	}
	if endedItemOpen {
		// The consent is the journal reason, so a later undo can tell the
		// ending was chosen with the item open.
		after, err := s.scheduleSnapshotTx(tx, sc.ID)
		if err != nil {
			return nil, err
		}
		if err := s.journalResolutionTx(tx, in.undo, sc.ID, change, OccurrenceKey(sc, xAt, xWall), "", before, after, in.Actor, "ended_item_open", "system"); err != nil {
			return nil, err
		}
		res.EndedItemOpen = true
		res.EndedDismissed = endedDismissed
		return res, nil
	}
	after, err := s.scheduleSnapshotTx(tx, sc.ID)
	if err != nil {
		return nil, err
	}
	if err := s.journalResolutionTx(tx, in.undo, sc.ID, change, OccurrenceKey(sc, xAt, xWall), "", before, after, in.Actor, "", "system"); err != nil {
		return nil, err
	}
	if in.State == "lapsed" {
		if err := s.finishResolutionUndoTx(tx, sc, in.undo); err != nil {
			return nil, err
		}
	}
	return res, nil
}

// itemDoneFilterTx resolves the collection of the pinned item using the same
// rules as nonTerminalFilter, without reading through the connection pool.
func (s *Store) itemDoneFilterTx(tx *sql.Tx, itemID string) (collectionDoneFilter, error) {
	return s.itemDoneFilterQ(tx, itemID)
}

func (s *Store) itemDoneFilterQ(q Queryer, itemID string) (collectionDoneFilter, error) {
	var id, schemaJSON, settingsJSON string
	if err := q.QueryRow(s.q(`SELECT c.id, c.schema, c.settings FROM collections c JOIN items i ON i.collection_id=c.id WHERE i.id=?`), itemID).Scan(&id, &schemaJSON, &settingsJSON); err != nil {
		return collectionDoneFilter{}, fmt.Errorf("item done filter: %w", err)
	}
	return resolveCollectionDoneFilter(id, schemaJSON, settingsJSON), nil
}

// itemOpenTx reads whether the pinned item is non-terminal through the given filter.
func (s *Store) itemOpenTx(tx *sql.Tx, itemID, openFilter string, openArgs []any) (bool, error) {
	if openFilter == "" {
		return false, fmt.Errorf("item open check: no terminal filter loaded")
	}
	var open bool
	if err := tx.QueryRow(s.q(`SELECT `+openFilter+` FROM items i WHERE i.id=?`), append(append([]any{}, openArgs...), itemID)...).Scan(&open); err != nil {
		return false, fmt.Errorf("item open check: %w", err)
	}
	return open, nil
}

// skipDeadlineGuardTx judges a skip of a native row's outstanding occurrence
// against its deadline, under the pin, from the evaluator's own decision:
//   - deadline not yet passed: the promise is dropped only by someone who may
//     (DeleteScheduleChecked's shape); a changed assignee is ErrCommitmentChanged;
//   - passed and not yet recorded: an open item's miss is recorded first, in this
//     transaction, so the skip cannot erase it;
//   - passed and already recorded, or before a legacy conversion: nothing.
//
// A legacy row has no evaluated deadline and is unchanged.
func (s *Store) skipDeadlineGuardTx(tx *sql.Tx, itemID string, sc *models.ItemSchedule, in ResolveInput, nowT time.Time, openFilter string, openArgs []any) error {
	d, state, err := s.deadlineStateTx(tx, sc.ID)
	if err != nil || d == nil {
		return err
	}
	if !d.due(nowT) {
		if matches, err := s.commitmentAssigneeMatchesTx(tx, itemID, in.ExpectedAssignee); err != nil {
			return err
		} else if !matches {
			return ErrCommitmentChanged
		}
		if !in.MaySkipBeforeDeadline {
			return ErrSkipDeadlineAuthority
		}
		return nil
	}
	if !d.eligible(nowT, state) {
		return nil
	}
	var open bool
	if err := tx.QueryRow(s.q(`SELECT `+openFilter+` FROM items i WHERE i.id=?`), append(append([]any{}, openArgs...), itemID)...).Scan(&open); err != nil {
		return err
	}
	if !open {
		return nil
	}
	return s.recordDeadlineMissTx(tx, *d)
}

// armAfterPastMoveTx leaves the moved target in history, records the instances
// the move passed over like a done or skip does, and arms the next future one.
func (s *Store) armAfterPastMoveTx(tx *sql.Tx, sc *models.ItemSchedule, rec *time.Location, x, nowT time.Time, ts string, undo *resolutionUndo) (int, error) {
	missed, _, err := missedOccurrences(sc, rec, nowT)
	if err != nil {
		return 0, err
	}
	recorded := 0
	for _, m := range missed {
		n, err := s.insertMissedTx(tx, sc.ID, m, ts, undo)
		if err != nil {
			return 0, err
		}
		recorded += n
	}
	calendar := *sc
	calendar.Anchor = "calendar"
	occ, found, anchor, c, err := s.nextAfterResolve(&calendar, rec, x, nowT.Add(time.Second), nowT)
	if err != nil {
		return 0, err
	}
	if !found {
		return recorded, s.deleteManagedReminderTx(tx, sc.ID)
	}
	roles, err := s.scheduleRolesOf(tx, sc)
	if err != nil {
		return 0, err
	}
	off := roles.target()
	arm, err := armSchedule(c, occ, sc.LeadMinutes, off, nil)
	if err != nil {
		return 0, err
	}
	loc := rec
	if !sc.Floating {
		if loc, err = time.LoadLocation(*sc.Tz); err != nil {
			return 0, err
		}
	}
	fire := fireInstant(occ.At, occ.Wall, loc, sc.LeadMinutes, off, nil)
	if !fire.After(nowT) {
		// Inside the lead: the target itself.
		fire = targetBase(occ.At, occ.Wall, loc, off)
	}
	if _, err := tx.Exec(s.q(`UPDATE item_schedules SET next_at=?,next_wall=?,next_override_at=NULL,anchor_wall=? WHERE id=?`), NormalizeInstant(arm.NextAt), arm.NextWall.String(), nullStr(anchor), sc.ID); err != nil {
		return 0, fmt.Errorf("advance past moved target: %w", err)
	}
	if ok, err := s.rearmManagedReminderTx(tx, sc.ID, NormalizeInstant(fire)); err != nil {
		return 0, err
	} else if !ok {
		return recorded, s.insertManagedReminderTx(tx, sc.WorkspaceID, sc.ItemID, sc.ID, NormalizeInstant(fire))
	}
	return recorded, nil
}

// reminderFireAt is the instant the managed reminder fires for an override of
// the outstanding occurrence: the override less the lead, and for a move that
// would fire at or before now, the moved target itself.
func reminderFireAt(sc *models.ItemSchedule, rec *time.Location, x time.Time, xWall string, override time.Time, move bool, until, nowT time.Time) (time.Time, error) {
	fireLoc := rec
	if !sc.Floating {
		var err error
		if fireLoc, err = time.LoadLocation(*sc.Tz); err != nil {
			return time.Time{}, fmt.Errorf("load schedule zone: %w", err)
		}
	}
	wall, err := schedule.ParseWall(xWall)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse next_wall: %w", err)
	}
	// Bypass of the target offset: an override always replaces the base.
	fire := fireInstant(x, wall, fireLoc, sc.LeadMinutes, targetOffset{}, &override)
	if move && !fire.After(nowT) {
		fire = until
	}
	return fire, nil
}

// armManagedReminderTx re-arms the schedule's managed reminder at remindAt, or
// inserts it when the row is missing. The caller holds the schedule.
func (s *Store) armManagedReminderTx(tx *sql.Tx, sc *models.ItemSchedule, remindAt string) error {
	if ok, err := s.rearmManagedReminderTx(tx, sc.ID, remindAt); err != nil {
		return err
	} else if !ok {
		return s.insertManagedReminderTx(tx, sc.WorkspaceID, sc.ItemID, sc.ID, remindAt)
	}
	return nil
}

// commitResolve reads the resolved schedule on the writing transaction, then
// commits. A read after the commit could return another writer's row, or none.
func (s *Store) commitResolve(tx *sql.Tx, workspaceID, itemID string, res *ResolveResult, commit func(*sql.Tx) error) (*ResolveResult, error) {
	var err error
	if res.Schedule, err = s.getScheduleQ(tx, workspaceID, itemID, false); err != nil {
		return nil, err
	}
	if err := commit(tx); err != nil {
		return nil, err
	}
	if s.afterScheduleWriteCommit != nil {
		s.afterScheduleWriteCommit()
	}
	return res, nil
}

func commitResolution(tx *sql.Tx) error {
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("resolve schedule: %w", err)
	}
	return nil
}

// nextAfterResolve is the occurrence a done or skip advances to, and the
// anchor_wall to store. A calendar schedule takes the first instance after both
// now-1s and the resolved occurrence (so an early resolve does not return the
// occurrence it just closed, and an instance at exactly now-1s is missed, never
// also next). A completion schedule takes an interval from actual completion. Both
// walk the Compiled built from anchor_wall, never from a dtstart years back.
func (s *Store) nextAfterResolve(sc *models.ItemSchedule, rec *time.Location, x, nowT, actual time.Time) (schedule.Occurrence, bool, *string, *schedule.Compiled, error) {
	anchorWall := sc.AnchorWall
	if sc.Anchor == "completion" {
		var hasDates = len(sc.RDates) > 0 || len(sc.ExDates) > 0
		rule, plain, err := plainInterval(derefStr(sc.Rrule), hasDates)
		if err != nil {
			return schedule.Occurrence{}, false, nil, nil, err
		}
		if plain {
			// A legacy row that is not a plain interval falls through to the
			// calendar path rather than being stranded.
			return s.nextAfterCompletion(sc, rule, rec, x, actual)
		}
	}
	start := sc.Dtstart
	if sc.AnchorWall != nil {
		start = *sc.AnchorWall
	}
	c, err := compileScheduleSpec(storedSpecInput(sc, start))
	if err != nil {
		return schedule.Occurrence{}, false, nil, nil, err
	}
	// Like the fire, a calendar resolve moves the start to the occurrence it
	// closes where that provably changes nothing, so a rule that is always
	// resolved early still walks from near now, not from a dtstart years back.
	loc := rec
	if !sc.Floating {
		if loc, err = time.LoadLocation(c.Spec().Zone); err != nil {
			return schedule.Occurrence{}, false, nil, nil, fmt.Errorf("load schedule zone: %w", err)
		}
	}
	if w, err := schedule.ParseWall(*sc.NextWall); err == nil {
		if cand := reanchorCandidate(sc, c.Spec(), w, x, loc); cand != nil {
			c, anchorWall = cand, ptr(w.String())
		}
	}
	o, _, err := walkOrigin(sc, rec)
	if err != nil {
		return schedule.Occurrence{}, false, nil, nil, err
	}
	t := nowT.Add(-time.Second)
	if o.After(t) {
		t = o
	}
	occ, found, err := c.NextAfter(t, rec, schedule.DefaultLimits)
	return occ, found, anchorWall, c, err
}

func (s *Store) nextAfterCompletion(sc *models.ItemSchedule, rule schedule.Rule, rec *time.Location, x, actual time.Time) (schedule.Occurrence, bool, *string, *schedule.Compiled, error) {
	none := func(err error) (schedule.Occurrence, bool, *string, *schedule.Compiled, error) {
		return schedule.Occurrence{}, false, nil, nil, err
	}
	if rule.Freq == "" { // a one-shot: done ends it
		c, err := compileScheduleSpec(storedSpecInput(sc, sc.Dtstart))
		return schedule.Occurrence{}, false, nil, c, err
	}
	loc := rec
	if !sc.Floating {
		var err error
		if loc, err = time.LoadLocation(*sc.Tz); err != nil {
			return none(fmt.Errorf("load schedule zone: %w", err))
		}
	}
	w, ok, err := completionWall(sc, rule, loc, actual)
	if err != nil {
		return none(err)
	}
	if !ok {
		c, err := compileScheduleSpec(storedSpecInput(sc, sc.Dtstart))
		return schedule.Occurrence{}, false, nil, c, err
	}
	// The grid is re-phased to the completion. A calendar-unit rule starts at
	// the candidate; an elapsed grid starts at an instant whose wall reads back
	// exactly (see exactElapsedStart), and still contains done+span.
	span := completionSpan(rule)
	if span > 0 {
		st, ok := exactElapsedStart(loc, span, actual)
		if !ok {
			return none(errNoExactStart)
		}
		w = wallOf(st.In(loc))
	}
	start := w.String()
	c, err := compileScheduleSpec(storedSpecInput(sc, start))
	var mal *schedule.MalformedError
	if errors.As(err, &mal) && mal.Part == "UNTIL" {
		// The candidate is already past the rule's UNTIL: nothing follows.
		old, oerr := compileScheduleSpec(storedSpecInput(sc, sc.Dtstart))
		return schedule.Occurrence{}, false, nil, old, oerr
	}
	if err != nil {
		return none(err)
	}
	// HOURLY and MINUTELY are exact: the floor is done+span itself, since
	// Resolve of its wall reads a fall-back hour's wall as the earlier half.
	// Every search is also floored at X, so the next is strictly after the
	// occurrence this resolve closed, as on the calendar path.
	floor := schedule.Resolve(loc, w)
	if span > 0 {
		floor = actual.Add(span)
	}
	floor = floor.Add(-time.Second)
	if x.After(floor) {
		floor = x
	}
	occ, found, err := c.NextAfter(floor, rec, schedule.DefaultLimits)
	if err != nil || !found {
		return none(err)
	}
	return occ, true, &start, c, nil
}

var errNoExactStart = errors.New("no elapsed start reads back exactly")

// exactElapsedStart is the start of an HOURLY or MINUTELY completion grid. The
// engine reads a Start as Resolve(loc, wall), the EARLIER half of a repeated
// wall, so a start must read back to itself. The first of done, done+span and
// done-k*span (k*span >= 1h, one step back out of a repeated hour) that does is
// taken; each has done+span on its grid. None can fail for a real zone, whose
// repeated walls are at most an hour wide.
func exactElapsedStart(loc *time.Location, span time.Duration, done time.Time) (time.Time, bool) {
	for _, s := range []time.Time{done, done.Add(span), done.Add(-span * ((time.Hour + span - 1) / span))} {
		if schedule.Resolve(loc, wallOf(s.In(loc))).Equal(s) {
			return s, true
		}
	}
	return time.Time{}, false
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// pinScheduleTx holds the item, the workspace and the schedule for the rest of
// the transaction, in that order, in one statement: the same shape as a fire's
// pin, so the two conflict at the first lock. SQLite serialises writers and
// takes no lock clause. It answers ErrScheduleItemGone when the item is not live
// and ErrScheduleNotFound when it has no schedule.
func (s *Store) pinScheduleTx(tx *sql.Tx, workspaceID, itemID string) error {
	lock := ""
	if s.dialect.Driver() == DriverPostgres {
		lock = ` FOR NO KEY UPDATE OF i, w, sc`
	}
	var id string
	err := tx.QueryRow(s.q(`
		SELECT sc.id FROM item_schedules sc
		JOIN items i ON i.id = sc.item_id AND i.workspace_id = sc.workspace_id
		JOIN workspaces w ON w.id = i.workspace_id
		WHERE sc.item_id = ? AND sc.workspace_id = ? AND i.deleted_at IS NULL AND w.deleted_at IS NULL`+lock),
		itemID, workspaceID).Scan(&id)
	switch {
	case err == nil:
		return nil
	case !errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("pin schedule: %w", err)
	}
	var one int
	switch err := tx.QueryRow(s.q(`SELECT 1 FROM items WHERE id = ? AND workspace_id = ? AND deleted_at IS NULL`),
		itemID, workspaceID).Scan(&one); {
	case errors.Is(err, sql.ErrNoRows):
		return ErrScheduleItemGone
	case err != nil:
		return fmt.Errorf("check schedule item: %w", err)
	}
	return ErrScheduleNotFound
}

// upsertOccurrenceTx writes the resolved occurrence's row, replacing a `moved`
// row an earlier move left for it. The identity is the UTC instant; an all-day
// occurrence is also identified by its date, because its instant shifts with the
// zone (the partial unique index).
func (s *Store) upsertOccurrenceTx(tx *sql.Tx, scheduleID, at, wall, state, commentID, actor, ts string) error {
	// An all-day row is matched on its date first and on the instant only when
	// no row has that date, so the UPDATE can never meet two rows (one by
	// instant, one by date) and set a duplicate wall.
	keys := []struct{ col, val string }{{"occurrence_at", at}}
	if len(wall) == 10 {
		keys = []struct{ col, val string }{{"occurrence_wall", wall}, {"occurrence_at", at}}
	}
	// A rewritten row drops any earlier snapshot; a non-moved state takes the
	// offsets in force now.
	for _, k := range keys {
		res, err := tx.Exec(s.q(`
			UPDATE schedule_occurrences SET occurrence_wall = ?, state = ?, comment_id = ?, actor = ?, resolved_at = ?, actual_done_at = NULL, actual_source = NULL,
				`+occurrenceRolesNull+`
			WHERE schedule_id = ? AND `+k.col+` = ?`), wall, state, nilIfEmpty(commentID), actor, ts, scheduleID, k.val)
		if err != nil {
			return fmt.Errorf("update occurrence: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n > 0 {
			return s.stampOccurrenceRolesTx(tx, scheduleID, k.col, k.val)
		}
	}
	if _, err := tx.Exec(s.q(`
		INSERT INTO schedule_occurrences (id, schedule_id, occurrence_at, occurrence_wall, state, comment_id, actor, resolved_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`),
		newID(), scheduleID, at, wall, state, nilIfEmpty(commentID), actor, ts); err != nil {
		return fmt.Errorf("insert occurrence: %w", err)
	}
	return s.stampOccurrenceRolesTx(tx, scheduleID, "occurrence_at", at)
}

const occurrenceRolesNull = `roles_target_days = NULL, roles_target_secs = NULL, roles_earliest_days = NULL, roles_earliest_secs = NULL,
	roles_deadline_days = NULL, roles_deadline_secs = NULL, roles_deadline_behavior = NULL, roles_occupied_days = NULL, roles_occupied_secs = NULL`

// stampOccurrenceRolesTx records on a resolved row the role offsets its
// schedule has now, so a later series change does not move it (TASK-4714). A
// moved row is still owed and stays unstamped; a row already stamped keeps its
// stamp. col names the identity column matched against val; "" stamps every
// unstamped resolved row of the schedule (a bundle carrying none). The caller
// holds the schedule pin, so the offsets read are the ones in force.
func (s *Store) stampOccurrenceRolesTx(tx *sql.Tx, scheduleID, col, val string) error {
	where, args := "", []any{scheduleID}
	switch col {
	case "":
	case "occurrence_at", "occurrence_wall":
		where, args = " AND "+col+" = ?", append(args, val)
	default:
		return fmt.Errorf("stamp occurrence roles: unknown identity column %q", col)
	}
	if _, err := tx.Exec(s.q(`
		UPDATE schedule_occurrences SET
			(roles_target_days, roles_target_secs, roles_earliest_days, roles_earliest_secs,
			 roles_deadline_days, roles_deadline_secs, roles_deadline_behavior,
			 roles_occupied_days, roles_occupied_secs) =
			(SELECT sc.target_days, sc.target_secs, sc.earliest_days, sc.earliest_secs,
			        sc.deadline_days, sc.deadline_secs, sc.deadline_behavior,
			        sc.occupied_days, sc.occupied_secs
			 FROM item_schedules sc WHERE sc.id = schedule_occurrences.schedule_id)
		WHERE schedule_id = ?`+where+` AND state <> 'moved' AND roles_target_days IS NULL`), args...); err != nil {
		return fmt.Errorf("stamp occurrence roles: %w", err)
	}
	return nil
}

// insertMissedTx records one passed-over instance; ON CONFLICT DO NOTHING covers
// both unique indexes, so a row already there is left alone. It reports whether
// a row was written.
func (s *Store) insertMissedTx(tx *sql.Tx, scheduleID string, o schedule.Occurrence, ts string, undo ...*resolutionUndo) (int, error) {
	res, err := tx.Exec(s.q(`
		INSERT INTO schedule_occurrences (id, schedule_id, occurrence_at, occurrence_wall, state, comment_id, actor, resolved_at)
		VALUES (?, ?, ?, ?, 'missed', NULL, '', ?)
		ON CONFLICT DO NOTHING`),
		newID(), scheduleID, o.At.UTC().Format(time.RFC3339), o.Wall.String(), ts)
	if err != nil {
		return 0, fmt.Errorf("insert missed occurrence: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if n > 0 {
		if err := s.stampOccurrenceRolesTx(tx, scheduleID, "occurrence_at", o.At.UTC().Format(time.RFC3339)); err != nil {
			return 0, err
		}
		var floating bool
		if err := tx.QueryRow(s.q(`SELECT floating FROM item_schedules WHERE id=?`), scheduleID).Scan(&floating); err != nil {
			return 0, err
		}
		sc := &models.ItemSchedule{Floating: floating}
		id := newID()
		if len(undo) > 0 && undo[0] != nil {
			undo[0].JournalIDs = append(undo[0].JournalIDs, id)
		}
		if err := s.journalScheduleChangeRowTx(tx, id, scheduleID, "missed_recorded", OccurrenceKey(sc, NormalizeInstant(o.At), o.Wall.String()), "", "", "", "system", "", "system", "", ""); err != nil {
			return 0, err
		}
	}
	return int(n), nil
}
