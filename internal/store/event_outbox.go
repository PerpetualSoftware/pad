package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/PerpetualSoftware/pad/internal/kernelevents"
	"github.com/PerpetualSoftware/pad/internal/models"
)

// The transactional event outbox (SPEC-3 §choke point, TASK-2658).
//
// WHY THE WRITE LIVES IN THE STORE AND TAKES A *sql.Tx.
//
// Before this file, events were emitted from HTTP handlers after the store
// call returned — outside any transaction, and in a layer that has to infer
// what happened from what it asked for. Both halves were wrong:
//
//   - Outside the transaction, a commit followed by a crash loses the event
//     with nothing recording that it should have existed, and an emit followed
//     by a later failure leaks an event for a mutation that never committed.
//   - Outside the store, the caller does not actually know what the mutation
//     DID. Whether an update changed status — the difference between
//     item.updated and the first-class item.status_changed — is known here,
//     where the old and new rows are both in hand, and is guesswork anywhere
//     else.
//
// So the outbox write is a plain INSERT on the caller's transaction. It has no
// retry, no fallback, and no error swallowing: if the outbox INSERT fails, the
// mutation must fail with it. That is the entire guarantee. A "best-effort"
// outbox write would be strictly worse than no outbox at all, because it would
// look durable while silently reintroducing the loss it exists to prevent.

// OutboxEvent is one row of the event outbox — a canonical events/1 event
// awaiting dispatch.
type OutboxEvent struct {
	ID          string
	WorkspaceID string
	EventType   string
	SubjectKind string
	SubjectID   string
	Payload     []byte
	Hop         int
	OccurredAt  string

	// BatchID correlates every event of ONE handler-path bulk operation.
	// Empty on every single-item mutation, which is almost all of them.
	//
	// SPEC-3 v1.5: the drain folds a batch into one wire item.bulk_updated
	// while the member rows stay individually addressable for bindings. The
	// correlation is RECORDED here rather than inferred at delivery, because
	// a wire event saying "these five items changed together" is only true if
	// something recorded that they did — grouping pending rows by a time
	// window would fold two unrelated updates into somebody's bulk event.
	BatchID string

	// PayloadFamily is the shape the caller marshalled into Payload. It is a
	// WRITE-SIDE assertion, checked against the taxonomy and never stored:
	// the event name already determines the shape, so persisting it would
	// create a second source of truth that could disagree with the first.
	PayloadFamily string

	// Attempts and LastError are drain bookkeeping, populated on read.
	Attempts  int
	LastError string

	// ClaimToken identifies the claim pass that holds this row, populated by
	// ClaimPendingOutboxEvents. Ack and release are conditioned on it — see
	// MarkOutboxDispatched.
	ClaimToken string
}

// MutationOption tunes the event side of a store mutation. Nothing about the
// mutation itself changes — these options exist so a CALLER that knows
// something the store cannot (that this write is one member of a bulk
// operation) can say so.
//
// Variadic rather than new required parameters: every existing call site is a
// single-item mutation that has nothing to declare, and making all of them
// pass a zero value would bury the one case that matters.
type MutationOption func(*mutationOptions)

type mutationOptions struct {
	batchID   string
	planLimit bool
	// validatedSchema is the target schema bytes a move's caller validated
	// against (BUG-3407); nil skips the check.
	validatedSchema *string
}

// WithValidatedSchema hands MoveItemWithPreCheck the exact bytes of the
// target collection's schema its caller validated the moved fields against
// (BUG-3407). See models.ItemUpdate.ValidatedSchema.
func WithValidatedSchema(schema string) MutationOption {
	return func(o *mutationOptions) { o.validatedSchema = &schema }
}

// WithRestorePlanLimit makes RestoreItem enforce the workspace's
// items_per_workspace cap before it un-deletes the row, counted in its own
// transaction under the workspace seq lock (BUG-3101). A restore raises the
// live count exactly as a create does. RestoreItem is the only mutation that
// reads this option; the server passes it in cloud mode only.
func WithRestorePlanLimit() MutationOption {
	return func(o *mutationOptions) { o.planLimit = true }
}

// WithEventBatch marks every canonical event this mutation emits as a member
// of the named batch.
//
// The caller mints the id per bulk OPERATION, not per item — that is the whole
// content of the correlation. See the batch_id column comment (migration 082)
// for why the drain cannot work this out for itself.
func WithEventBatch(batchID string) MutationOption {
	return func(o *mutationOptions) { o.batchID = batchID }
}

func newMutationOptions(opts []MutationOption) mutationOptions {
	var o mutationOptions
	for _, fn := range opts {
		if fn != nil {
			fn(&o)
		}
	}
	return o
}

// maxOutboxHop is SPEC-3 §L5's synchronous cascade bound: a binding-triggered
// mutation inherits hop+1 and the kernel drops past depth 4.
//
// NOT YET EXERCISED IN PRODUCTION, and worth saying so rather than letting the
// paragraph below read as a description of running behaviour. There is no
// binding kernel yet (phase 2+), so nothing propagates a hop and every
// production write leaves Hop at 0 — this bound and the column behind it are
// the contract's shape, landed with the schema so the field does not have to
// be retrofitted onto rows later. Its enforcement is covered by tests only.
// Per-pack quota accounting, the other half of §L5, is likewise unimplemented.
//
// The rule it will enforce: bounds SYNCHRONOUS cascades only, deliberately —
// a queued playbook run executed later, or a webhook consumer calling back
// through the API, legitimately starts fresh at hop 0. Pretending otherwise
// would be unenforceable, which is why SPEC-3 pairs it with per-pack quotas on
// durable output rather than resting containment on the hop count alone.
const maxOutboxHop = 4

// MaxOutboxPayloadBytes is the largest payload a single outbox row may carry.
//
// A BACKSTOP, NOT THE MEMORY BOUND, and the distinction is the whole reason
// this number is as large as it is. The measurement that set it (BUG-2827,
// taken against an 8,434-item instance):
//
//   - The widest wiki-title cascade on that instance is 23 members / 175.6 KiB
//     of member bodies; the widest wiki-ref cascade is 50 members / 365.5 KiB.
//   - The collection-option arm is the big one, because its member set is
//     every row carrying the renamed value: renaming the tasks.status option
//     "done" covers 4,429 members / 7.34 MiB of bodies.
//   - Marshalled payload runs ~1.46x the body sum (measured: item.updated
//     payloads mean 3,518 B against an item body mean of 2,416 B), so that
//     rename emits ~11 MiB in ONE row, today, from a user clicking rename in
//     the collection editor.
//
// So a bound tight enough to bound the drain's memory would refuse routine
// work. The drain protects itself instead (see maxOutboxClaimBytes), and this
// constant is set by the DIALECT CEILING: SQLite refuses a value over 1 GB
// with SQLITE_TOOBIG, and Postgres somewhere in (512 MB, 1 GB] with an error
// that poisons the enclosing transaction (25P02) so the failure surfaces as an
// unrelated "current transaction is aborted". 64 MiB would already be ~5.8x
// the largest legitimate payload the measured instance can produce; 128 MiB
// is ~11.6x it and still 4x under the lowest ceiling, so what a caller hits
// is always the named refusal below and never the opaque one.
//
// IT MUST ALSO CLEAR MaxItemRenameCascadeBytes, which is why it is not simply
// 64 MiB. That constant (wiki_links.go, BUG-2804) bounds the wiki-title rename
// cascade at 64 MiB of source bodies and answers a refusal with
// rename_cascade_too_large — a message that names the actual operation and
// tells the user what to do about it. Marshalling runs ~1.46x, so a cascade
// that squeaks under that bound can produce a payload near 96 MiB. A 64 MiB
// cap here would let the vaguer refusal fire FIRST on the very renames the
// more specific bound was written to describe. At 128 MiB the specific bound
// always wins, and this stays what it is meant to be: the backstop for the
// arms that have no bound of their own — principally the collection-option
// rename, whose member set is every row carrying the renamed value and which
// is bounded by nothing today.
//
// RESIDUAL, said plainly because it has no fix here: a workspace that outgrows
// this cannot shrink its own cascade, so the refusal leaves the user with no
// recourse. The real answer is chunking one bulk event across rows sharing a
// batch_id — the drain already folds those back into one wire event — and that
// is a follow-up, not something to improvise inside a bound.
const MaxOutboxPayloadBytes = 128 << 20

// OversizedOutboxPayloadError reports an outbox write refused for size.
//
// THREE SITES RAISE IT, against two different limits, which is why Measured
// exists: the pre-marshal early-out charges member content against the write
// cap, writeOutboxTx charges the marshalled payload against the same cap, and
// the post-insert check charges the stored row against the CLAIM ceiling.
//
// A distinct type rather than a formatted error because the HTTP layer maps it
// to a 4xx: the mutation was well-formed and the server is refusing it under a
// stated rule, which is not a 500. Carrying the two numbers lets the message
// name the rule AND the distance from it, so an operator can tell "just over"
// from "wildly over" without reading the row.
type OversizedOutboxPayloadError struct {
	EventType string
	Bytes     int
	Limit     int
	// Measured names WHAT Bytes counted, because the two refusal sites count
	// different things against different limits and saying "a %d-byte
	// payload" for both was untrue of one of them.
	//
	// The early-out charges the members' own bytes, which is a LOWER BOUND on
	// the payload, against the write cap. The post-insert check charges the
	// row exactly as the database stored it, against the claim ceiling. A
	// caller comparing two refusals without this cannot tell why the same
	// mutation reports different numbers on retry.
	Measured string
}

func (e *OversizedOutboxPayloadError) Error() string {
	measured := e.Measured
	if measured == "" {
		measured = "payload"
	}
	return fmt.Sprintf("outbox: event %s exceeds the %d-byte limit: %s is %d bytes",
		e.EventType, e.Limit, measured, e.Bytes)
}

// The three things OversizedOutboxPayloadError.Measured can name.
const (
	measuredMemberBodies = "the member content, a lower bound on the payload it would marshal to"
	measuredStoredRow    = "the row as the database will hand it back"
	measuredGoPayload    = "the marshalled payload"
)

// maxOutboxClaimBytes is how many payload bytes ONE claim pass may take.
//
// THIS is the memory bound, not MaxOutboxPayloadBytes — and it has to exist
// separately because the two protect against different things. The row cap
// governs what a current binary may WRITE; this governs what any binary may
// READ, including rows a pre-cap binary already wrote, which no write-side
// rule can reach retroactively.
//
// It is needed because the drain's row limit does not bound bytes and never
// did: ClaimPendingOutboxEvents took `limit` oldest rows AND every claimable
// sibling of any batch they touched, then outboxEventsClaimedBy Scanned every
// one of those payloads into memory. (The sibling half is now capped by this
// budget and by maxOutboxClaimRows — that is this constant working, not a
// second mechanism.) At the default limit of 100 that is 100
// unbounded reads per tick, which is the crash loop BUG-2827 reports — and it
// is self-sustaining, because runOutboxDrainTick runs retention AFTER the
// claim, so a pass that dies claiming never reaches the prune that would have
// cleared the row.
//
// SMALLER THAN MaxOutboxPayloadBytes, which means one row can legally exceed
// a whole pass's budget. That is handled by always taking the first candidate
// whatever it costs, and the alternative is worse: a row written legitimately
// under the cap but too large for any pass would be claimed by no pass ever —
// permanently starved by the bound meant to keep the drain alive. Taking it
// alone costs one pass its batching, once.
//
// So a pass retains ~64 MiB in the normal case and at most one row's payload
// above that in the worst. One transient sits on top of that, bounded by it
// rather than open-ended: FoldBulkHeader builds one wire payload out of a
// batch's header plus its members while still holding them. (The scan itself
// adds nothing — outboxEventsClaimedBy reads each payload straight into
// []byte.) Peak is therefore a small multiple of this number, not a multiple
// of the queue depth, which is the property that was missing.
const maxOutboxClaimBytes = 64 << 20

// maxOutboxClaimRows bounds how many ROWS one pass claims, alongside the byte
// budget, because a budget in bytes alone does not bound the per-row cost.
//
// The path that made it necessary is the batch scan: siblings are collected
// past the row limit by design, so a batch of a million tiny rows fits the
// byte budget comfortably while its ids, maps, OutboxEvent structs and folded
// delivery do not. Roughly 200 bytes of overhead per row means the byte
// budget alone admits hundreds of megabytes of it.
//
// 5,000 is chosen so it binds only on that pathological shape: at the measured
// payload mean of ~3.5 KB, 5,000 rows is ~17 MiB, well inside the byte budget,
// which stays the operative bound for real traffic. It is also ~1,000 events
// per second against the 5s tick, orders above anything measured.
const maxOutboxClaimRows = 5000

// MaxOutboxClaimableBytes is the per-row size above which the claim refuses to
// read a row at all. It is NOT MaxOutboxPayloadBytes, and the gap between them
// is a dialect fact rather than slack.
//
// The write cap measures the Go bytes json.Marshal produced. The claim
// measures what the driver will hand to Scan, which on Postgres is the JSONB
// — text rendering of a reparsed document. Those two numbers differ, and they
// differ WITHOUT BOUND: whitespace after colons and commas is the small part,
// while numeric normalization is unbounded (measured on Postgres 16,
// {"a":1e-3000} is 13 bytes stored as 3009, and the exponent can grow). See
// writeOutboxTx, which is where that gap is actually closed.
//
// So this constant is NOT a proof that everything writable is claimable — no
// multiplier could be. That property is established at the write instead:
// writeOutboxTx measures the row AS STORED, via RETURNING, and refuses against
// THIS number. The multiplier's only job is to leave ordinary payloads
// comfortable room above the write cap so the two rules do not fight over
// rounding; the real payloads measured for this unit expand by well under a
// percent.
//
// What it excludes is what it is for: rows left by a binary older than any of
// this, which can be hundreds of megabytes.
const MaxOutboxClaimableBytes = 2 * MaxOutboxPayloadBytes

// outboxRowCap and outboxClaimBudget read the bounds THROUGH the test seams,
// so every enforcement site gets the override and none can be missed by a test
// that lowers one. Zero override means the production constant.
func (s *Store) outboxRowCap() int {
	if s.outboxRowCapOverride > 0 {
		return s.outboxRowCapOverride
	}
	return MaxOutboxPayloadBytes
}

// outboxClaimableRowCap is the claim-side per-row ceiling, kept at the same
// multiple of the write cap under the test seam as it is in production so a
// lowered seam cannot accidentally test a pairing production never has.
func (s *Store) outboxClaimableRowCap() int { return 2 * s.outboxRowCap() }

func (s *Store) outboxClaimRows() int {
	if s.outboxClaimRowsOverride > 0 {
		return s.outboxClaimRowsOverride
	}
	return maxOutboxClaimRows
}

func (s *Store) outboxClaimBudget() int {
	if s.outboxClaimBudgetOverride > 0 {
		return s.outboxClaimBudgetOverride
	}
	return maxOutboxClaimBytes
}

// Batch bounds for ScrubOutboxUserRefsTx's candidate read.
//
// Same byte figure as the claim path and for the same reason — it is the
// answer to "how many payload bytes may one read pass hold", and the scrub is
// a read pass. The row cap is the second half of the same question: a budget
// in bytes alone still admits an unbounded number of tiny rows, whose per-row
// struct and slice overhead is what would then dominate.
const (
	maxOutboxScrubBytes = maxOutboxClaimBytes
	maxOutboxScrubRows  = 500
)

// outboxScrubBytes deliberately reads the CLAIM budget: maxOutboxScrubBytes is
// defined as maxOutboxClaimBytes, so giving the scrub a second seam would let
// a test move one without the other and assert against a pairing production
// never has.
func (s *Store) outboxScrubBytes() int {
	if s.outboxClaimBudgetOverride > 0 {
		return s.outboxClaimBudgetOverride
	}
	return maxOutboxScrubBytes
}

func (s *Store) outboxScrubRows() int {
	if s.outboxScrubRowsOverride > 0 {
		return s.outboxScrubRowsOverride
	}
	return maxOutboxScrubRows
}

// writeOutboxTx appends one canonical event to the outbox on the caller's
// transaction.
//
// Two rejections, both deliberately hard errors that fail the enclosing
// mutation rather than dropping the event:
//
//   - A non-canonical event name. The events/1 set is closed (SPEC-3
//     §Taxonomy); a name outside it is a programming error, and letting it
//     through would put a name on the PUBLIC webhook surface that no consumer
//     recognizes and no version note explains.
//   - A nil/empty payload. Binding predicates evaluate against the payload
//     snapshot and never against the live store, so an event with no snapshot
//     is undeliverable by construction — better to fail the mutation now than
//     to dispatch something no consumer can act on.
//
// A hop past the cascade bound is NOT an error: it is the bound working. The
// event is dropped and the mutation stands, because the mutation itself was
// legitimate — only the cascade it would extend is not.
func writeOutboxTx(tx *sql.Tx, s *Store, ev OutboxEvent) error {
	if !kernelevents.IsCanonical(ev.EventType) {
		return fmt.Errorf("outbox: %q is not a canonical events/1 event", ev.EventType)
	}
	// The caller declares which payload shape it just marshalled, and the
	// taxonomy says which shape this event carries. Canonical membership only
	// ever validated the NAME; without this, item.created could be stored with
	// a ref-only deletion payload and the write would be accepted. Pairing them
	// here means an event and a payload that were not meant
	// for each other cannot reach the table at all.
	want, known := kernelevents.PayloadFamilies(ev.EventType)
	if !known || len(want) == 0 {
		// FAIL CLOSED on an event the taxonomy cannot describe. Discarding the
		// ok meant an unknown family resolved to "", which a caller declaring
		// nothing would then MATCH — the check passing precisely when it had
		// no idea what the answer should be.
		//
		// UNREACHABLE TODAY, and said plainly rather than left to imply it is
		// the protection: the canonical table co-locates subject kind and
		// payload family in one entry, so a canonical event cannot be missing
		// a family, and IsCanonical above has already rejected everything
		// else. Verified by mutation — disabling this arm changes no test,
		// because the mismatch check below catches the reachable cases. It
		// stays as the guard for a future table that separates the two again.
		return fmt.Errorf("outbox: event %s has no declared payload family", ev.EventType)
	}
	if !kernelevents.AllowsPayload(ev.EventType, ev.PayloadFamily) {
		return fmt.Errorf("outbox: event %s carries a %q payload, want one of %v",
			ev.EventType, ev.PayloadFamily, want)
	}
	if len(ev.Payload) == 0 {
		return fmt.Errorf("outbox: event %s has an empty payload", ev.EventType)
	}
	// Validate here rather than leaning on the column type, because the column
	// types DISAGREE: Postgres stores payload as JSONB and rejects malformed
	// JSON at the INSERT, SQLite stores it as unconstrained TEXT and accepts
	// it. Without this, the same bad payload fails a mutation on one backend
	// and silently persists an undeliverable event on the other — a
	// dual-dialect divergence in the one place the whole design is trying to
	// make trustworthy. Validating in Go makes the failure
	// identical on both.
	if !json.Valid(ev.Payload) {
		return fmt.Errorf("outbox: event %s has a malformed JSON payload", ev.EventType)
	}
	if ev.Hop > maxOutboxHop {
		// Cascade bound reached: drop the event, keep the mutation. No
		// production caller can reach this today (see maxOutboxHop — nothing
		// propagates a hop yet); it is here so the bound exists before the
		// thing that needs it.
		//
		// When it does become reachable, a silent drop would make a runaway
		// binding indistinguishable from one that never fired, so surfacing it
		// is owed then — via the dispatcher's quota accounting, which is also
		// still unimplemented. Recorded as an obligation rather than described
		// as if it were already in place.
		return nil
	}

	// AFTER THE HOP DROP, deliberately. An event past the cascade bound is not
	// written at all, so refusing it for size would fail a mutation over a row
	// that was never going to exist — and the hop bound's whole disposition is
	// that the mutation stands. Unreachable today, since nothing propagates a
	// hop yet, which is exactly why the ordering is worth getting right before
	// something does.
	//
	// SIZE IS CHECKED HERE, at the one choke point every outbox row passes
	// through, rather than at the bulk emitter that motivated it. The bulk
	// emitter is the only caller that can currently build a payload this
	// large, but "currently" is a property of today's callers and the next one
	// would inherit the ceiling silently (CONVE-18).
	//
	// REFUSING FAILS THE MUTATION, deliberately, and this is the fork worth
	// naming: the hop bound above drops the event and keeps the mutation,
	// which is right there because the cascade is what is illegitimate. Here
	// the mutation and the event are the same fact. Dropping the event would
	// let a rename cascade across thousands of items with no record that it
	// happened, which is exactly the silent loss the outbox exists to prevent
	// — and it is also what the v1 doc on emitBulkItemEventTx rejects when it
	// refuses to cap the member list or omit content.
	if len(ev.Payload) > s.outboxRowCap() {
		return &OversizedOutboxPayloadError{
			EventType: ev.EventType,
			Bytes:     len(ev.Payload),
			Limit:     s.outboxRowCap(),
			Measured:  measuredGoPayload,
		}
	}

	if ev.ID == "" {
		ev.ID = newID()
	}
	// occurred_at is STAMPED HERE, never accepted from the caller — same
	// reasoning as subject_kind, applied to the rest of the class rather than
	// waiting for a review to name the next member (CONVE-18).
	//
	// SPEC-3 §Bindings pins time-relative predicates (`within`) to this value,
	// so a wrong one silently changes how a predicate evaluates — the same
	// shape of silent harm a wrong subject_kind causes at routing time. No
	// caller sets it today, and "the moment the event was written" is the only
	// honest value while the write is transactional with the mutation.
	//
	// The enumeration, so the next reader does not have to redo it: of the
	// eight fields on OutboxEvent, event_type is validated against the closed
	// set, payload is validated as non-empty JSON, hop is bounded, subject_kind
	// and occurred_at are derived, and id defaults but fails LOUDLY on a
	// duplicate (primary key). That leaves workspace_id and subject_id as
	// genuine caller inputs — neither is derivable, both are checked at their
	// own call sites, and the bulk emitter partitions rather than trusting the
	// workspace it is handed.
	ev.OccurredAt = now()
	// SUBJECT KIND IS DERIVED, NEVER TRUSTED. It is a pure function of the
	// event name, so a caller-supplied value can only ever agree with the
	// taxonomy or be wrong — and a wrong one persists silently and misroutes
	// the event at drain time. Before this, a non-empty value
	// was taken as given, so `item.created` could be stored with
	// subject_kind "comment" and nothing would notice; every test happened to
	// pass either the correct value or none, which is exactly the blind spot
	// that lets a bug like this survive review.
	kind, ok := kernelevents.SubjectKind(ev.EventType)
	if !ok {
		// Unreachable: IsCanonical above already established membership, and
		// both answers come from the same map. Guarded anyway so a future
		// split of those two lookups cannot silently write rows with an empty
		// subject_kind.
		return fmt.Errorf("outbox: no subject kind for canonical event %q", ev.EventType)
	}
	// A caller that supplied a DIFFERENT kind believes something false about
	// the taxonomy. Silently correcting it would fix this row and leave the
	// belief in place, so it is an error rather than an overwrite.
	if ev.SubjectKind != "" && ev.SubjectKind != kind {
		return fmt.Errorf("outbox: event %s has subject kind %q, want %q",
			ev.EventType, ev.SubjectKind, kind)
	}
	ev.SubjectKind = kind

	// RETURNING THE STORED SIZE, and then refusing on it, is what makes "a row
	// this binary wrote is a row this binary can read back" true rather than
	// hoped for.
	//
	// The check above measures the bytes json.Marshal produced. On Postgres
	// that is NOT what gets stored: payload is JSONB, a parsed representation,
	// and its text rendering is what the drain will later Scan. The two differ
	// without limit. Whitespace after colons and commas is the small part;
	// NUMERIC NORMALIZATION is the unbounded one, because Postgres reparses
	// JSON numbers as `numeric` and prints them in positional notation.
	// Measured against Postgres 16:
	//
	//	{"a":1,"b":2}     13 bytes ->    16   (whitespace only, ~1.2x)
	//	{"a":1e-100}      12 bytes ->   109   (~9x)
	//	{"a":1e-3000}     13 bytes ->  3009   (~231x, and the exponent is free
	//	                                       to grow, so this has no ceiling)
	//
	// A Go-side cap therefore bounds the stored size not at all, and no
	// multiple of it is a safe claim ceiling either. Reachable rather than
	// theoretical: item payloads carry `fields` as a JSON *string*, whose
	// contents are escaped text and immune to this, but a bulk delta is a
	// map[string]any and a numeric field value decoded from a request body
	// arrives as a float64 that re-marshals in exponent form.
	//
	// So the size that governs is measured where it is true, by the database,
	// on the row as stored. Refusing here rolls the caller's transaction back
	// exactly as the pre-marshal check does, and the mutation fails with the
	// same named error instead of committing an event the drain would then
	// refuse to read for the rest of its retention window.
	//
	// Charged against the CLAIM ceiling, not the write cap: this number is
	// about what the drain can read, and the drain's predicate is the thing it
	// has to agree with.
	var stored int
	if err := tx.QueryRow(s.q(`
		INSERT INTO event_outbox (id, workspace_id, event_type, subject_kind, subject_id, payload, hop, occurred_at, batch_id)
		VALUES (?, ?, ?, ?, NULLIF(?, ''), ?, ?, ?, NULLIF(?, ''))
		RETURNING `+s.dialect.OctetLength("payload")+`
	`), ev.ID, ev.WorkspaceID, ev.EventType, ev.SubjectKind, ev.SubjectID, string(ev.Payload), ev.Hop, ev.OccurredAt, ev.BatchID).Scan(&stored); err != nil {
		return fmt.Errorf("outbox: write %s: %w", ev.EventType, err)
	}
	if stored > s.outboxClaimableRowCap() {
		return &OversizedOutboxPayloadError{
			EventType: ev.EventType,
			Bytes:     stored,
			Limit:     s.outboxClaimableRowCap(),
			Measured:  measuredStoredRow,
		}
	}
	return nil
}

// marshalEventPayload renders an event payload, returning an error rather than
// an empty payload on failure.
//
// Callers write the result straight into the mutation's transaction, so a
// marshal failure has to propagate: a payload that cannot be rendered is an
// event that cannot be delivered, and swallowing it here would produce exactly
// the silent gap the outbox exists to close.
func marshalEventPayload(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("outbox: marshal payload: %w", err)
	}
	return b, nil
}

// itemEventPayload is the wire shape of an item-subject event payload.
//
// models.Item is EMBEDDED rather than nested under an "item" key, deliberately.
// SPEC-3 §Bindings says predicates are query/1 #where fragments applied
// verbatim — no second filter language — and query/1 addresses item fields by
// their own names. Nesting the snapshot would force every predicate to carry an
// "item." prefix that exists nowhere else in the query grammar, which is how a
// second dialect gets invented by accident. Embedding promotes the snapshot's
// fields to the top level, so a predicate that works against an item in a query
// works unchanged against an item in an event.
//
// prior_status sits alongside them as the envelope pseudo-field SPEC-3 names,
// which is what makes "nonterminal → terminal" filterable.
//
// A POINTER, not a string with omitempty, and the distinction is the whole
// point. An item can transition FROM no status at all — "" → "open" is a real
// status change and item.status_changed fires for it — so with omitempty on a
// plain string that transition dropped the key entirely, leaving a predicate
// unable to tell "the prior status was empty" from "this event has no prior
// status".
//
// So: nil on every event that has no prior status, and present-and-possibly-
// empty on item.status_changed, where the empty value is data.
type itemEventPayload struct {
	*models.Item
	PriorStatus *string `json:"prior_status,omitempty"`
	// AppProjection is the event-time block apps are served from (TASK-3389;
	// see app_projection.go). Stripped before any owner-webhook delivery.
	AppProjection *itemAppProjection `json:"app_projection,omitempty"`
}

// commentPayloadWithProjection is a comment snapshot plus its app-projection
// block. It cannot be a struct embedding *models.Comment: Comment has its own
// MarshalJSON, which an embedding promotes, and the promoted method marshals
// the comment ALONE and silently drops every sibling field (the census test
// caught exactly that). So the comment is marshaled on its own and the block
// is added as one more top-level key.
func commentPayloadWithProjection(comment *models.Comment, proj *commentAppProjection) (any, error) {
	base, err := json.Marshal(comment)
	if err != nil {
		return nil, fmt.Errorf("outbox: marshal comment: %w", err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(base, &doc); err != nil {
		return nil, fmt.Errorf("outbox: reopen comment payload: %w", err)
	}
	if proj != nil {
		raw, err := json.Marshal(proj)
		if err != nil {
			return nil, fmt.Errorf("outbox: marshal app projection: %w", err)
		}
		doc[appProjectionKey] = raw
	}
	return doc, nil
}

// scrubItemPII returns a copy of the item with the JOIN-POPULATED assignee
// identity removed, for storage in an event payload.
//
// An outbox payload is a FROZEN snapshot that outlives its subject by design.
// Account deletion's de-identify posture (DeleteAccountAtomic) nulls
// comments.user_id, items.created_by_user_id and so on precisely so a departed
// user's identity stops being readable while the rows survive — but it reaches
// only LIVE rows. A frozen payload keeps whatever it captured, so an assignee's
// NAME AND EMAIL ADDRESS would remain legible in the outbox after the account
// that owned them was deleted. TASK-2714 added the drain and both prunes, so
// the window is now BOUNDED rather than unbounded — but bounded is not zero,
// and an undelivered row keeps its payload for the whole max-age window, which
// is why the scrub is still the thing doing the work here.
//
// THE RULE APPLIED, stated as the rule rather than as a proxy for it: remove
// DIRECTLY IDENTIFYING personal data — a human name, an email address — and
// keep opaque identifiers and row state. assigned_user_id stays AT EMIT TIME:
// a binding predicate filters on it, and while the account exists it is the
// row's own state. The name and email are denormalized lookups a consumer can
// resolve for itself if it is entitled to.
//
// SUPERSEDED AT DELETION TIME (TASK-2719). This comment
// originally kept assigned_user_id unconditionally, reasoning that after the
// account is gone it is "a dangling reference to nobody rather than a way to
// identify anyone". That engineering call LOST to the account-deletion requirement:
// "delete my account" means prompt erasure of the frozen user id too, so
// ScrubOutboxUserRefsTx (called from DeleteAccountAtomic) removes it — and
// every other frozen user-id key — from already-written payloads. Emit-time
// keep and deletion-time scrub are both in force; the deletion requirement is the
// winner wherever they would disagree.
//
// Deliberately NOT scrubbed: collection_*/ref and the parent fields, which are
// derived metadata rather than identity — predicates address items by
// collection, so removing them would cost real expressiveness for no privacy
// gain.
//
// POPULATION, enumerated rather than fixed one instance at a time (CONVE-18).
// Five payload shapes carry data into the outbox:
//
//	item (single)   — JOIN-populated assignee name + email. SCRUBBED, here.
//	item (bulk)     — same snapshots, same scrub, applied in outboxMemberSnapshotsTx.
//	comment         — `author` is the comments table's OWN column, and account
//	                  de-identification does not clear it on live rows either
//	                  (it nulls user_id only), so a frozen copy is no more
//	                  legible than the live row. Left alone deliberately.
//	attachment      — uploaded_by, the attachments table's own column. Same.
//	member.joined   — user_id only, an opaque identifier.
//
// So exactly one shape needed scrubbing, and the reason it stood out is that
// it was the only one carrying a JOIN rather than the row.
func scrubItemPII(item *models.Item) *models.Item {
	clone := *item
	clone.AssignedUserName = ""
	clone.AssignedUserEmail = ""
	return &clone
}

// outboxUserRefKeys are the payload keys that can hold a bare user id, per the
// frozen-user-id population enumerated on TASK-2719 (CONVE-18):
//
//	assigned_user_id — item snapshots: single (itemEventPayload embeds
//	                   models.Item) and batch (bulkItemEventPayload members).
//	user_id          — comment snapshots (models.Comment) and member payloads
//	                   (memberEventPayload).
//	uploaded_by      — attachment snapshots (models.Attachment).
//
// The other families carry no user id: ref_only is ids of non-user subjects,
// and the batch header is op + item ids (member snapshots join it only at fold
// time, from member rows scrubbed here in their own right).
//
// BOUNDARY, stated so the next reader knows what this deliberately does not
// reach: the scrub matches these keys at any JSON depth, but an item's
// `fields` value is a JSON-ENCODED STRING and the walk does not enter it — a
// legacy stray assigned_user_id INSIDE the blob survives, exactly as it
// survives on the live row (DeleteAccountAtomic's de-identify list does not
// rewrite fields blobs either). Same-posture-as-live-rows is the contract.
var outboxUserRefKeys = map[string]bool{
	"assigned_user_id": true,
	"user_id":          true,
	"uploaded_by":      true,
}

// scrubUserRefsFromPayload returns the payload with every user-ref key whose
// value IS the given user id removed, and whether anything changed.
//
// KEY-SCOPED AND VALUE-MATCHED, both deliberately. Key-scoped so an unrelated
// field that happens to hold a uuid is never touched; value-matched so a
// payload naming a DIFFERENT user is returned byte-identical — the negative
// control the tests pin. Removal rather than emptying: every model behind
// these keys unmarshals an absent key to its zero value, and an absent key
// reads as "scrubbed" where an empty string reads as ambiguous data.
//
// An unchanged payload is returned as the ORIGINAL bytes. A changed one is
// re-marshalled, which normalizes key order at the rewritten levels; numeric
// literals survive verbatim via json.Number, so the rewrite cannot corrupt a
// seq (or any future int64) by way of float64.
func scrubUserRefsFromPayload(payload []byte, userID string) ([]byte, bool, error) {
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, false, fmt.Errorf("outbox: parse payload for scrub: %w", err)
	}
	if !scrubUserRefsInNode(doc, userID) {
		return payload, false, nil
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return nil, false, fmt.Errorf("outbox: re-marshal scrubbed payload: %w", err)
	}
	return out, true, nil
}

// scrubAppProjectionCreator erases the deleted user's identity from an
// app-projection block's creator: the user_id, and the display beside it,
// which no key match could tie to the account. Nothing else in the block is
// touched.
func scrubAppProjectionCreator(proj map[string]any, userID string) bool {
	creator, ok := proj["creator"].(map[string]any)
	if !ok {
		return false
	}
	if s, ok := creator["user_id"].(string); !ok || s != userID {
		return false
	}
	delete(creator, "user_id")
	delete(creator, "display")
	return true
}

func scrubUserRefsInNode(node any, userID string) bool {
	changed := false
	switch v := node.(type) {
	case map[string]any:
		for k, val := range v {
			// The app-projection block (TASK-3389) is scrubbed by PATH, not
			// walked: its creator carries identity, and its fields are the
			// item's own data, where a declared field may well be called
			// user_id.
			if k == appProjectionKey {
				if proj, ok := val.(map[string]any); ok && scrubAppProjectionCreator(proj, userID) {
					changed = true
				}
				continue
			}
			if outboxUserRefKeys[k] {
				if s, ok := val.(string); ok && s == userID {
					delete(v, k)
					changed = true
					continue
				}
			}
			if scrubUserRefsInNode(val, userID) {
				changed = true
			}
		}
	case []any:
		for _, e := range v {
			if scrubUserRefsInNode(e, userID) {
				changed = true
			}
		}
	}
	return changed
}

// ScrubOutboxUserRefsTx erases a deleted account's user id from every frozen
// outbox payload and from the subject_id column, on the caller's transaction.
// The account-deletion counterpart of scrubItemPII's emit-time scrub — see the
// SUPERSEDED note there for the decision that reversed emit-time's
// assigned_user_id decision (TASK-2719).
//
// UNIFORM OVER DISPATCHED AND UNDISPATCHED ROWS, deleting neither (TASK-2719):
// erasure is this scrub's job and row LIFECYCLE is
// retention's (TASK-2714) — deleting an undispatched row would break the
// outbox durability guarantee for zero erasure gain over scrubbing it. A
// scrubbed member row degrades from a delta to a resync signal ("a membership
// changed in this workspace at this seq"), which stays parseable:
// memberEventPayload unmarshals an absent user_id to "", and the drain treats
// payloads as opaque bytes.
//
// Candidate rows are found by `subject_id = ?` (catches every member row,
// whose subject IS the user) OR a payload substring prefilter. NEITHER arm is
// indexed — migrations 081/082/083/220 index (occurred_at,id), dispatched_at,
// (workspace_id,occurred_at), batch_id, (claimed_at,occurred_at) and
// (attempts,occurred_at,id), and nothing on subject_id — so this is a scan
// over the retention window either way. An earlier version of this note called
// subject_id indexed; it is not.
// The CAST
// is load-bearing: payload is JSONB on Postgres and TEXT on SQLite, and LIKE
// on jsonb is not a thing. A uuid carries no LIKE metacharacters and is
// specific enough that false positives are rare — and harmless, because the Go
// rewrite is a no-op when no matching key holds the id. Two invariants the
// prefilter leans on, named so they are checkable rather than assumed:
// user ids are newID() uuids (hex + dashes — no LIKE metacharacters,
// no characters JSON escapes, so the id appears verbatim in the stored text on
// both dialects), and a payload is a SINGLE valid JSON value (writeOutboxTx
// rejects anything json.Valid refuses, which includes concatenated values), so
// the decoder cannot stop early with unscanned trailing content. The scan is
// bounded by TASK-2714's retention window, not the table's lifetime; its cost
// inside the deletion transaction is accepted un-measured for a
// once-per-account-deletion path (option (b) on the TASK-2719 trail, where (a)
// full-scan and (c) a side-table were weighed).
//
// RESIDUAL WINDOW, stated rather than discovered in an audit:
// the candidate read is one snapshot inside the deletion transaction,
// so a row emitted CONCURRENTLY can commit after it and keep the id. SQLite's
// single writer serializes the whole race away. On Postgres three paths stay
// open, all bounded by TASK-2714's retention exactly like every pre-scrub
// payload was: (a) a mutation that re-freezes an EXISTING reference without
// re-checking it — a title update on an item still assigned to the dying user
// touches no users row and sails through; (b) a new FK-checked reference whose
// KEY SHARE landed BEFORE the deletion reached DELETE FROM users — the
// deletion is what waits in that ordering, and the emit commits first (with
// SET NULL FKs the deletion then still succeeds); (c) attachments.uploaded_by
// has NO foreign key at all (migrations 047/026), so an in-flight upload can
// emit attachment.added naming the user even after the users row is gone —
// new emits post-commit are NOT structurally clean, that column just carries
// whatever the request handler resolved before the account died. Closing any
// of these outright would take a table lock on a once-per-account path, which
// is the disproportion this note exists to record.
//
// READ FULLY, THEN WRITE. Both halves run on the one deletion transaction, and
// issuing tx.Exec while a tx.Query cursor is open is the BUG-2409 shape — a
// deadlock on SQLite's single-connection transactions. The collect-then-close
// ordering is a precondition, not a style choice.
func (s *Store) ScrubOutboxUserRefsTxCtx(ctx context.Context, tx *sql.Tx, userID string) error {
	if userID == "" {
		// An empty id would value-match nothing but LIKE-match every row —
		// a full-table parse for a caller bug. Refuse instead.
		return fmt.Errorf("outbox: scrub user refs: no user id")
	}
	// ORDER BY id: same reason as the attachment remap (BUG-2778 class
	// sweep) — the scan order is the lock order for the per-row UPDATEs
	// below, and two scrubs whose LIKE matches overlap must not take those
	// locks in opposite orders. Scoped to those per-row updates: any bulk
	// statement elsewhere in this transaction takes its own locks in its own
	// order.
	// BATCHED, because the collect this replaces held every matching payload
	// in memory at once and nothing bounded how many that was. The filter is a
	// substring match over the whole retention window, so on an instance
	// carrying large bulk payloads one account deletion could allocate the
	// matched set in a single go — the unbounded-read shape of BUG-2827
	// reached through a different door.
	//
	// WHAT BATCHING DOES TO THE RESIDUAL WINDOW, stated because it is natural to ask
	// whether keyset paging over random uuids can miss a row.
	// It cannot miss a row that EXISTED when the scan began: ids are
	// fixed, the walk is ascending over every matching row above the cursor,
	// and a row only stops matching once it has been scrubbed. What changes is
	// concurrent commits, and it changes them in the SAFE direction — the
	// single query missed every row committed after it, while this one still
	// catches those that sort above the cursor. Coverage is a superset of what
	// the unbatched version had, so the note above stays true and gets
	// narrower rather than wider.
	//
	// A SNAPSHOT OF IDS FIRST would make the window describable without
	// reference to uuid order, and was tried and rejected: it holds every
	// matching id at once, which is an unbounded allocation of the same shape
	// this change exists to remove — smaller per row, still O(matches).
	//
	// READ FULLY, THEN WRITE holds PER BATCH: each pass closes its cursor
	// before issuing any Exec, so the BUG-2409 deadlock shape never appears.
	// The keyset cursor also keeps the per-row UPDATEs in ascending id order
	// across batches, which is the lock ordering the note above requires —
	// batching must not become a quiet way to reintroduce the deadlock it was
	// written to avoid.
	type candidate struct {
		id      string
		payload string
	}
	cursor := ""
	for {
		rows, err := tx.QueryContext(ctx, s.q(`
			SELECT id, payload FROM event_outbox
			WHERE (subject_id = ? OR CAST(payload AS TEXT) LIKE ?)
			  AND id > ?
			ORDER BY id
			LIMIT ?
		`), userID, "%"+userID+"%", cursor, s.outboxScrubRows())
		if err != nil {
			return fmt.Errorf("outbox: scrub user refs: find rows: %w", err)
		}
		var candidates []candidate
		held := 0
		for rows.Next() {
			var c candidate
			if err := rows.Scan(&c.id, &c.payload); err != nil {
				rows.Close()
				return fmt.Errorf("outbox: scrub user refs: scan row: %w", err)
			}
			candidates = append(candidates, c)
			held += len(c.payload)
			// Checked AFTER appending, so a single payload larger than the
			// whole budget is still processed rather than skipped forever.
			// Erasure has no size exemption: a payload too big to batch with
			// others is exactly as much of a privacy obligation as a small
			// one, and the drain's cap does not apply here because these rows
			// may predate it.
			if held >= s.outboxScrubBytes() {
				break
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return fmt.Errorf("outbox: scrub user refs: iterate rows: %w", err)
		}
		rows.Close()

		if len(candidates) == 0 {
			break
		}
		for _, c := range candidates {
			if err := s.scrubOutboxRowTxCtx(ctx, tx, c.id, c.payload, userID); err != nil {
				return err
			}
		}
		// Advance past the last row READ, not the last row rewritten. A
		// candidate the Go rewrite left untouched (a LIKE false positive) is
		// still consumed, so the cursor always moves and the loop terminates.
		if s.afterOutboxScrubBatch != nil {
			s.afterOutboxScrubBatch(len(candidates))
		}
		cursor = candidates[len(candidates)-1].id
	}

	// The COLUMN half: member rows carry the user id as their subject —
	// indexed, outside the JSON, and missed by anything that only rewrites
	// payloads (TASK-2719). Value
	// equality is the precise predicate: item/comment/attachment subjects are
	// their own row ids, never a user's.
	if _, err := tx.ExecContext(ctx, s.q(`
		UPDATE event_outbox SET subject_id = NULL WHERE subject_id = ?
	`), userID); err != nil {
		return fmt.Errorf("outbox: scrub user refs: clear subject ids: %w", err)
	}
	return nil
}

// ScrubOutboxUserRefsTx is ScrubOutboxUserRefsTxCtx without a deadline.
func (s *Store) ScrubOutboxUserRefsTx(tx *sql.Tx, userID string) error {
	return s.ScrubOutboxUserRefsTxCtx(context.Background(), tx, userID)
}

// scrubOutboxRowTx rewrites one candidate row, retrying against concurrent
// writers.
//
// A REWRITE ONLY EVER SHRINKS A ROW, and the claim path depends on it. Sizes
// are measured when candidates are selected and the claim UPDATE that follows
// rechecks only lease and dispatch state, so a writer that GREW a payload in
// between could push a row past the ceiling after it had been judged under it
// No such writer exists: this is the only UPDATE of payload in
// the tree, and it removes keys and re-marshals compactly, so the result is
// strictly smaller. Shrinking is harmless — a row already judged claimable
// stays claimable. Stated here rather than left implicit because it is the
// reason the claim needs no size revalidation, and pinned by
// TestScrubOnlyEverShrinksAPayload.
//
// THE UPDATE IS A COMPARE-AND-SWAP, not a blind write, because two account
// deletions can hold one payload at once: a bulk payload naming users A and B
// is a candidate for both, and on Postgres READ COMMITTED both transactions
// can read the ORIGINAL before either commits — a blind rewrite by the later
// committer would then reintroduce the earlier deletion's id from its stale
// copy. Conditioning on the payload we read makes the stale
// write match zero rows; we re-read and redo against the fresh bytes. SQLite
// never takes the retry path (one writer at a time), and on Postgres the
// text parameter coerces to jsonb, so the equality is the column's own.
// Dialect-uniform on purpose — the same reasoning as claimOutboxIDs' arbiter.
//
// The retry bound is generous for its worst case (every concurrent deletion
// of a user sharing this payload commits between our read and our write, per
// attempt) and exists so a livelock bug fails loudly instead of spinning.
func (s *Store) scrubOutboxRowTxCtx(ctx context.Context, tx *sql.Tx, id, payload, userID string) error {
	for attempt := 0; attempt < 5; attempt++ {
		scrubbed, changed, err := scrubUserRefsFromPayload([]byte(payload), userID)
		if err != nil {
			// A payload this transaction cannot parse is one the scrub cannot
			// honestly claim to have erased — fail the deletion rather than
			// skip the row silently.
			return fmt.Errorf("outbox: scrub user refs: row %s: %w", id, err)
		}
		if !changed {
			return nil
		}
		res, err := tx.ExecContext(ctx, s.q(`
			UPDATE event_outbox SET payload = ? WHERE id = ? AND payload = ?
		`), string(scrubbed), id, payload)
		if err != nil {
			return fmt.Errorf("outbox: scrub user refs: rewrite row %s: %w", id, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("outbox: scrub user refs: rewrite row %s: %w", id, err)
		}
		if n > 0 {
			return nil
		}
		// Lost the race: someone rewrote (or pruned) the row since our read.
		var fresh sql.NullString
		err = tx.QueryRowContext(ctx, s.q(`SELECT payload FROM event_outbox WHERE id = ?`), id).Scan(&fresh)
		if err == sql.ErrNoRows {
			// Pruned between read and write — nothing left to scrub.
			return nil
		}
		if err != nil {
			return fmt.Errorf("outbox: scrub user refs: re-read row %s: %w", id, err)
		}
		payload = fresh.String
	}
	return fmt.Errorf("outbox: scrub user refs: row %s: contended past retry bound", id)
}

// scrubOutboxRowTx is scrubOutboxRowTxCtx without a deadline.
func (s *Store) scrubOutboxRowTx(tx *sql.Tx, id, payload, userID string) error {
	return s.scrubOutboxRowTxCtx(context.Background(), tx, id, payload, userID)
}

// emitItemEventTx writes one item-subject event to the outbox on the caller's
// transaction, carrying the post-mutation snapshot.
//
// The snapshot must be read back INSIDE the transaction before this is called.
// A snapshot assembled from the caller's input rather than from the row is the
// bug this design exists to prevent: it would describe what the caller asked
// for, while the event claims to describe what happened.
// priorStatus is a POINTER so a transition from an empty prior status is
// distinguishable from an event that has none — pass nil for every event other
// than item.status_changed.
func (s *Store) emitItemEventTx(tx *sql.Tx, eventType string, item *models.Item, priorStatus *string, batchID string) error {
	return s.emitItemEventAsInstallTx(tx, eventType, item, priorStatus, batchID, "")
}

// emitItemEventAsInstallTx is emitItemEventTx for a write an installed app
// made: actorInstall is frozen into the app-projection block as
// actor_via_app (TASK-3411). Only fenced app writes pass one; every other
// write passes "" through emitItemEventTx.
func (s *Store) emitItemEventAsInstallTx(tx *sql.Tx, eventType string, item *models.Item, priorStatus *string, batchID, actorInstall string) error {
	if item == nil {
		return fmt.Errorf("outbox: %s has no item snapshot", eventType)
	}
	snapshot := scrubItemPII(item)
	proj, err := s.buildItemAppProjectionTx(tx, item)
	if err != nil {
		return err
	}
	if proj != nil {
		proj.ActorViaApp = actorInstall
	}
	payload, err := marshalEventPayload(itemEventPayload{Item: snapshot, PriorStatus: priorStatus, AppProjection: proj})
	if err != nil {
		return err
	}
	return writeOutboxTx(tx, s, OutboxEvent{
		WorkspaceID:   item.WorkspaceID,
		EventType:     eventType,
		SubjectID:     item.ID,
		Payload:       payload,
		PayloadFamily: kernelevents.PayloadItemSnapshot,
		BatchID:       batchID,
	})
}

// emitCommentEventTx writes one comment-subject event to the outbox on the
// caller's transaction.
//
// The subject is the COMMENT, not the item it hangs off. A binding that wants
// "a comment landed on an item matching X" filters the payload's item_id; a
// binding keyed on the item as subject would be unable to distinguish a
// comment from an edit to the item itself.
func (s *Store) emitCommentEventTx(tx *sql.Tx, eventType string, comment *models.Comment) error {
	return s.emitCommentEventAsInstallTx(tx, eventType, comment, "")
}

// emitCommentEventAsInstallTx is emitCommentEventTx for an installed app's
// write; see emitItemEventAsInstallTx.
func (s *Store) emitCommentEventAsInstallTx(tx *sql.Tx, eventType string, comment *models.Comment, actorInstall string) error {
	if comment == nil {
		return fmt.Errorf("outbox: %s has no comment snapshot", eventType)
	}
	proj, err := s.buildCommentAppProjectionTx(tx, comment.ID, comment.ItemID, comment.UserID, comment.Author, comment.CreatedBy, comment.ParentID)
	if err != nil {
		return err
	}
	if proj != nil {
		proj.ActorViaApp = actorInstall
	}
	withProj, err := commentPayloadWithProjection(comment, proj)
	if err != nil {
		return err
	}
	payload, err := marshalEventPayload(withProj)
	if err != nil {
		return err
	}
	return writeOutboxTx(tx, s, OutboxEvent{
		WorkspaceID:   comment.WorkspaceID,
		EventType:     eventType,
		SubjectID:     comment.ID,
		Payload:       payload,
		PayloadFamily: kernelevents.PayloadCommentSnapshot,
	})
}

// emitAttachmentEventTx writes one attachment-subject event to the outbox on
// the caller's transaction.
//
// Callers own the decision about WHICH attachment rows are event-worthy —
// variants and derived rows are attachments too, and this helper deliberately
// does not second-guess that gate, because the caller is the only place that
// knows how the row was produced.
func (s *Store) emitAttachmentEventTx(tx *sql.Tx, eventType string, a *models.Attachment) error {
	if a == nil {
		return fmt.Errorf("outbox: %s has no attachment snapshot", eventType)
	}
	payload, err := marshalEventPayload(a)
	if err != nil {
		return err
	}
	return writeOutboxTx(tx, s, OutboxEvent{
		WorkspaceID:   a.WorkspaceID,
		EventType:     eventType,
		SubjectID:     a.ID,
		Payload:       payload,
		PayloadFamily: kernelevents.PayloadAttachmentSnapshot,
	})
}

// memberEventPayload is the wire shape of a member-subject event.
//
// A hand-built struct rather than a model, because workspace_members has no
// model type — it is a join row. The keys are the row's own columns so a
// binding predicate addresses them by the names they have in the database,
// consistent with how the item payload works.
type memberEventPayload struct {
	WorkspaceID string `json:"workspace_id"`
	UserID      string `json:"user_id"`
	Role        string `json:"role"`
	CreatedAt   string `json:"created_at"`
}

// emitMemberEventTx writes one member-subject event to the outbox on the
// caller's transaction.
//
// The subject id is the USER, which is the only identifier a membership has —
// the row's key is the (workspace, user) pair and the workspace is already on
// the envelope.
func (s *Store) emitMemberEventTx(tx *sql.Tx, eventType, workspaceID, userID, role, ts string) error {
	payload, err := marshalEventPayload(memberEventPayload{
		WorkspaceID: workspaceID,
		UserID:      userID,
		Role:        role,
		CreatedAt:   ts,
	})
	if err != nil {
		return err
	}
	return writeOutboxTx(tx, s, OutboxEvent{
		WorkspaceID:   workspaceID,
		EventType:     eventType,
		SubjectID:     userID,
		Payload:       payload,
		PayloadFamily: kernelevents.PayloadMember,
	})
}

// bulkItemEventPayload is the wire shape of item.bulk_updated (SPEC-3 v1.1):
// member refs, the shared delta, and PER-MEMBER SNAPSHOTS.
//
// The per-member snapshots are not optional decoration. v1.1 makes wire
// delivery batched but binding evaluation PER-MEMBER: a future binding engine
// (phase 2+; none exists today — nothing evaluates selectors yet, and the
// webhook dispatcher only filters on event NAME) must be able to see each
// member, and for a SINGLE-TRANSACTION bulk producer this payload is the only
// place they exist. The handler-path producer solves the same problem
// differently, by leaving each member its own canonical row.
type bulkItemEventPayload struct {
	// Delta describes what the one mutation did, shared across members
	// (e.g. {"kind":"field_option_renamed","field":"status","from":"wip","to":"in-progress"}).
	Delta map[string]any `json:"delta"`

	MemberCount int            `json:"member_count"`
	Members     []*models.Item `json:"members"`
}

// projectedBulkPayloadBytes is a LOWER BOUND on what marshalling this member
// set will produce: the bytes the members already carry.
//
// A lower bound is the only honest thing to compute without doing the marshal,
// and it is the right direction: JSON only adds (quoting, escaping, key names,
// the envelope) and never removes, so a set already over the cap is certainly
// over it after rendering. A set under this is not necessarily under the cap,
// which is why writeOutboxTx still checks the real thing.
func projectedBulkPayloadBytes(members []*models.Item) int {
	n := 0
	for _, m := range members {
		if m == nil {
			continue
		}
		n += len(m.Content) + len(m.Fields) + len(m.Title) + len(m.Slug)
	}
	return n
}

// emitBulkItemEventTx writes one item.bulk_updated event covering every member
// of a single-transaction bulk mutation.
//
// ONE EVENT, NOT N — this is TASK-1668's anti-flood decision, which SPEC-3
// v1.1 made canonical: a mutation the user experiences as ONE action (renaming
// a select option, renaming an item and cascading its backlinks) must not
// arrive at a webhook consumer as hundreds of separate deliveries.
//
// PAYLOAD SIZE WAS DELIBERATELY UNBOUNDED IN V1. SUPERSEDED by BUG-2827: the
// follow-up condition this paragraph names below was met and acted on, and the
// bound now lives at the outbox write itself (MaxOutboxPayloadBytes) rather
// than here. The reasoning is kept verbatim because it still explains what the
// bound does NOT do — it refuses the whole mutation rather than capping the
// member list or dropping content, for exactly the reasons given here.
//
// The original decision, as written: The alternatives both cost correctness: capping the
// member list silently drops binding evaluation for the tail, and omitting
// `content` from the snapshots would break precisely the bindings that matter
// for the wiki-title cascade, whose entire delta IS content. One large row is
// the trade the batch event exists to make — the flood argument was about wire
// deliveries and consumer rate limits, not about a single stored row — and the
// payload is bounded by data the mutation already touched. If a real workspace
// shows this producing unreasonable rows, bounding it is a measured follow-up,
// not a guess made here.
//
// (That follow-up: measurement against an 8,434-item instance found the
// collection-option arm producing ~11 MiB in one row for a routine status
// rename, and the drain reading up to 100 such rows per tick with no byte
// bound at all. The row cap and the drain's claim budget came out of it.)
//
// A bulk mutation that touched nothing writes nothing: an empty member set is
// not an event.
func (s *Store) emitBulkItemEventTx(tx *sql.Tx, workspaceID string, members []*models.Item, delta map[string]any) error {
	if len(members) == 0 {
		return nil
	}

	// PARTITION BY THE MEMBERS' OWN WORKSPACE, never by the caller's.
	//
	// The caller passes the workspace it thinks the mutation belongs to, and
	// for the collection-option rename that is exactly right. The wiki-title
	// cascade is not so obviously safe: its source query selects on
	// `target_item_id` alone and carries each source row's workspace_id
	// per-row rather than assuming the renamed item's — so a member in a
	// different workspace is not excluded by construction.
	//
	// Publishing a member snapshot under someone else's workspace_id would put
	// one workspace's item content on another workspace's webhook. Whether
	// that is reachable today is not the question worth answering: partitioning
	// costs one map and makes it impossible, and "unreachable" is a property of
	// today's queries rather than of this function.
	//
	// The caller's workspaceID is used only when a member somehow carries none.
	byWorkspace := map[string][]*models.Item{}
	var order []string
	for _, m := range members {
		ws := m.WorkspaceID
		if ws == "" {
			ws = workspaceID
		}
		if _, seen := byWorkspace[ws]; !seen {
			order = append(order, ws)
		}
		byWorkspace[ws] = append(byWorkspace[ws], m)
	}

	for _, ws := range order {
		group := byWorkspace[ws]
		// REFUSE BEFORE MARSHALLING. writeOutboxTx enforces the same cap, but
		// it can only see the payload once json.Marshal has already built it,
		// and building it is the expensive allocation: a member set large
		// enough to be refused is large enough that rendering it to be
		// refused is its own memory event.
		//
		// Charged on the members' own bytes, which the marshal can only GROW
		// (JSON adds quoting, escaping and key names and removes nothing), so
		// this never refuses a payload the real check would have accepted. It
		// is an early-out, not a second rule: when it fires, the error says
		// it measured member bodies rather than a payload (Measured, below),
		// and when it does not, writeOutboxTx's refusal against the marshalled
		// and then the stored size is the authoritative one.
		if n := projectedBulkPayloadBytes(group); n > s.outboxRowCap() {
			return &OversizedOutboxPayloadError{
				EventType: kernelevents.ItemBulkUpdated,
				Bytes:     n,
				Limit:     s.outboxRowCap(),
				Measured:  measuredMemberBodies,
			}
		}
		payload, err := marshalEventPayload(bulkItemEventPayload{
			Delta:       delta,
			MemberCount: len(group),
			Members:     group,
		})
		if err != nil {
			return err
		}
		if err := writeOutboxTx(tx, s, OutboxEvent{
			WorkspaceID:   ws,
			EventType:     kernelevents.ItemBulkUpdated,
			Payload:       payload,
			PayloadFamily: kernelevents.PayloadItemBatch,
		}); err != nil {
			return err
		}
	}
	return nil
}

// outboxMemberSnapshotsTx builds the MEMBER LIST FOR AN item.bulk_updated
// PAYLOAD. It is not a general "read these items" helper, and the name says so
// on purpose: it applies three outbox policies a maintainer
// reusing it for ordinary snapshots would not expect and would not see fail —
// it DE-DUPLICATES, it SILENTLY SKIPS rows that no longer resolve, and it
// SCRUBS assignee identity. Any of those makes a general-purpose caller's
// result quietly incomplete rather than wrong-looking.
//
// De-duplication is the point of taking a slice rather than reading as it
// goes: a bulk mutation can touch the same row twice (two option renames on
// different fields of one item), and a member list carrying that row twice —
// once in an intermediate state — would make per-member binding evaluation
// fire twice on one item, the second time against a state that never existed
// as a final value.
//
// COST: one joined read per outboxMemberChunk members, inside the caller's
// transaction and under whatever lock the caller holds. It used to be one read
// PER MEMBER, which roughly doubled an already-N-long lock hold
// — the migration loop this serves issues N sequential UPDATEs under the same
// lock, by design, so each row gets its own seq. BUG-2718 batched it. The
// query is itemSnapshotSelect, the same SELECT and scan a single-item read
// uses, so a batched snapshot cannot differ in shape from any other event's.
func (s *Store) outboxMemberSnapshotsTx(tx *sql.Tx, ids []string) ([]*models.Item, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	// De-duplicate, keeping FIRST-occurrence order: the payload's member order
	// is the caller's order, as it was when this read one id at a time.
	seen := make(map[string]bool, len(ids))
	unique := make([]string, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	byID := make(map[string]*models.Item, len(unique))
	for start := 0; start < len(unique); start += outboxMemberChunk {
		end := min(start+outboxMemberChunk, len(unique))
		chunk := unique[start:end]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := tx.Query(s.q(itemSnapshotSelect+`
			WHERE i.id IN (`+placeholders(len(chunk))+`) AND i.deleted_at IS NULL`), args...)
		if err != nil {
			return nil, fmt.Errorf("outbox: read bulk member snapshots (%d from %s): %w", len(chunk), chunk[0], err)
		}
		for rows.Next() {
			item, err := scanItemSnapshot(rows)
			if err != nil {
				rows.Close()
				return nil, fmt.Errorf("outbox: scan bulk member snapshot (%d from %s): %w", len(chunk), chunk[0], err)
			}
			byID[item.ID] = item
		}
		// A batch has no single member to name, so the error names the
		// chunk: its size and first id (the per-member read named the id).
		if err := rows.Close(); err != nil {
			return nil, fmt.Errorf("outbox: read bulk member snapshots (%d from %s): %w", len(chunk), chunk[0], err)
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("outbox: read bulk member snapshots (%d from %s): %w", len(chunk), chunk[0], err)
		}
	}
	out := make([]*models.Item, 0, len(unique))
	for _, id := range unique {
		item := byID[id]
		if item == nil {
			// Archived or gone between the write and here. Skipping is
			// correct: a member snapshot the event cannot produce is one no
			// predicate could have evaluated anyway, and inventing a
			// placeholder would put a shape in the payload that never existed.
			continue
		}
		// Same scrub the single-item events get — a bulk payload is no less
		// durable, and this is the SECOND of the two places item snapshots
		// enter a payload. Population: 2 producers (emitItemEventTx, here),
		// both scrubbed.
		out = append(out, scrubItemPII(item))
	}
	return out, nil
}

// outboxMemberChunk bounds one IN (...) list in outboxMemberSnapshotsTx.
// Host-parameter limits are build-dependent (historically 999 on SQLite,
// 65535 on Postgres) and a select-option rename in a large collection can
// touch thousands of rows, so the batch is split rather than left to fail.
// Same bound and reasoning as attachmentPlanChunk.
const outboxMemberChunk = 400

// refOnlyDeletionPayload is the wire shape of a hard-delete event
// (comment.deleted, attachment.removed) — SPEC-3 v1.4.
//
// IDS AND PARENT REFS, NEVER CONTENT. A deletion event exists so a consumer
// can reconcile its model; shipping the deleted body or an attachment's
// storage key would hand out a durable copy of exactly what was removed. Every
// field here is an identifier: nothing a consumer did not already receive on
// the create event, and nothing that re-exposes the subject.
type refOnlyDeletionPayload struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	ItemID      string `json:"item_id,omitempty"`
	ParentID    string `json:"parent_id,omitempty"`
	// AppProjection is set on comment.deleted only, computed by DeleteComment
	// BEFORE it reaps any ancestor (TASK-3389). It holds identifiers and the
	// author's display, never the deleted body.
	AppProjection *commentAppProjection `json:"app_projection,omitempty"`
}

// emitRefOnlyDeletionTx writes one ref-only hard-delete event.
//
// Kept as its own helper rather than a flag on the existing emitters so the
// ref-only shape cannot be reached with a full snapshot by accident: there is
// no parameter here that could carry one.
func (s *Store) emitRefOnlyDeletionTx(tx *sql.Tx, eventType, workspaceID, subjectID, itemID, parentID string) error {
	return s.emitRefOnlyDeletionWithProjectionTx(tx, eventType, workspaceID, subjectID, itemID, parentID, nil)
}

// emitRefOnlyDeletionWithProjectionTx is emitRefOnlyDeletionTx carrying a
// comment's app-projection block, which the caller computed before the delete
// changed anything it reads.
func (s *Store) emitRefOnlyDeletionWithProjectionTx(tx *sql.Tx, eventType, workspaceID, subjectID, itemID, parentID string, proj *commentAppProjection) error {
	payload, err := marshalEventPayload(refOnlyDeletionPayload{
		ID:            subjectID,
		WorkspaceID:   workspaceID,
		ItemID:        itemID,
		ParentID:      parentID,
		AppProjection: proj,
	})
	if err != nil {
		return err
	}
	return writeOutboxTx(tx, s, OutboxEvent{
		WorkspaceID:   workspaceID,
		EventType:     eventType,
		SubjectID:     subjectID,
		Payload:       payload,
		PayloadFamily: kernelevents.PayloadRefOnly,
	})
}

// itemDeltaExcludedKeys are the snapshot keys that must not count as a change
// when deciding whether item.updated's slice moved.
//
// AN EXCLUSION LIST, NOT AN INCLUSION LIST, and that direction is the point. A
// new column that REACHES models.Item's JSON is compared by default, so the
// worst such a schema change can do is emit an extra item.updated — visible,
// arguable, fixable. An inclusion list would fail the other way: the new column
// would be silently invisible, and a mutation that changed it would emit
// nothing at all.
//
// THE LIMIT OF THAT GUARANTEE, stated precisely because the sloppy version of
// this comment overclaimed it: the diff sees the SNAPSHOT, not
// the row. A column that models.Item does not carry — or carries as `json:"-"`
// — is invisible here no matter what this list says. `items.last_restore_seq`
// and the content-flush watermarks are exactly that, so a write touching ONLY
// one of them emits nothing. Today that is unreachable in practice: every
// caller that moves them also writes content or fields in the same mutation.
// It is not structurally guaranteed, and a future column added to the table but
// not to the model would inherit the same blind spot — so ADDING A PERSISTED
// COLUMN THAT MATTERS TO CONSUMERS MEANS ADDING IT TO models.Item, not just to
// the schema.
//
// Each exclusion is one of three things: bookkeeping that changes on EVERY
// mutation (updated_at, seq, last_modified_by) and would therefore make the
// disjoint-delta rule vacuous by always reporting a change; a field owned by a
// DIFFERENT canonical event under the rule (collection_id and the derived
// collection_*/ref keys belong to item.moved; deleted_at belongs to
// item.deleted / item.restored); or a value that cannot change after create
// (id, workspace_id, created_at, created_by, item_number).
var itemDeltaExcludedKeys = []string{
	"updated_at",
	"seq",
	"last_modified_by",

	"collection_id",
	"collection_slug",
	"collection_name",
	"collection_icon",
	"collection_prefix",
	"ref",

	"deleted_at",

	"id",
	"workspace_id",
	"created_at",
	"created_by",
	"item_number",
}

// fieldValueIsString reports whether the item's fields blob holds a JSON string
// at key — the only shape extractFieldValue, and therefore the whole
// status-transition path, can read. A missing key counts as a string ("" is
// what extractFieldValue returns for it, and a cleared status is a legitimate
// status transition).
func fieldValueIsString(it *models.Item, key string) bool {
	if it == nil {
		return false
	}
	var f map[string]any
	if err := json.Unmarshal([]byte(it.Fields), &f); err != nil {
		return false
	}
	v, present := f[key]
	if !present || v == nil {
		return true
	}
	_, ok := v.(string)
	return ok
}

// itemUpdatedSliceChanged reports whether anything outside the status and
// location slices differs between two in-transaction snapshots of one item.
//
// Both snapshots MUST come from getItemTx. It is the same SQL that produced
// `existing` under the write lock and `updated` after the write, so
// join-populated fields are rendered identically on both sides and cannot
// register as a spurious delta. Comparing a getItemTx snapshot against one
// from a different query would silently compare rendering differences as if
// they were changes.
func itemUpdatedSliceChanged(before, after *models.Item, statusKey string) (bool, error) {
	// MASK THE DONE KEY ONLY WHEN item.status_changed CAN ACTUALLY SEE IT.
	//
	// The status machinery (extractFieldValue) reads a done-key value only when
	// it is a JSON STRING; anything else — a number, a bool, an object — reads
	// as "". So for a numeric done field, `{"stage":1}` → `{"stage":2}` is a
	// change status_changed will never report. Masking the key unconditionally
	// then deleted it from BOTH snapshots, the remainder compared equal, and the
	// mutation emitted NOTHING AT ALL: a real field change, silently unobservable
	//
	// The rule that fixes it is the disjoint-delta rule read carefully: a slice
	// belongs to status_changed only if status_changed will describe it. When it
	// will not, the change falls back to item.updated's slice, where something
	// can. So mask only when both sides hold a string at that key — which is
	// exactly the condition under which the status delta is visible.
	maskStatus := statusKey == "" ||
		(fieldValueIsString(before, statusKey) && fieldValueIsString(after, statusKey))

	normalize := func(it *models.Item) (string, error) {
		raw, err := json.Marshal(it)
		if err != nil {
			return "", fmt.Errorf("outbox: marshal item snapshot: %w", err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			return "", fmt.Errorf("outbox: re-read item snapshot: %w", err)
		}
		for _, k := range itemDeltaExcludedKeys {
			delete(m, k)
		}
		// The fields blob is compared by VALUE, never as text (BUG-3202).
		// Field writes keep a number's literal, so one value can be stored
		// as 1e3 or 1000; a text comparison reported a rewrite between the
		// two as a change, and so did a blob whose keys were only
		// reordered. It is decoded keeping number literals and every number
		// is put in one exact canonical spelling (a float64 compare would
		// miss a change between two integers above 2^53). The status field
		// lives INSIDE the blob, so masking it is a nested delete, done here
		// only when item.status_changed can see it (maskStatus above).
		if blob, ok := m["fields"].(string); ok {
			if f, err := models.DecodeFieldsJSON([]byte(blob)); err == nil && f != nil {
				if statusKey != "" && maskStatus {
					delete(f, statusKey)
				}
				nb, err := json.Marshal(models.CanonicalJSONNumbers(f))
				if err != nil {
					return "", fmt.Errorf("outbox: re-marshal fields blob: %w", err)
				}
				m["fields"] = string(nb)
			}
			// An unparseable fields blob (an array, a scalar, corrupt JSON)
			// is left verbatim. It compares byte-for-byte on both sides, so
			// a corrupt blob still yields a correct changed / did-not-change
			// answer; it just cannot have the status key masked out of it.
			// Leaving such a change to item.updated is the honest outcome:
			// the status machinery cannot see it either, so item.updated is
			// the only event that can describe it at all.
		}
		// Map marshalling sorts keys, so this is a stable canonical form.
		out, err := json.Marshal(m)
		if err != nil {
			return "", fmt.Errorf("outbox: canonicalize item snapshot: %w", err)
		}
		return string(out), nil
	}

	a, err := normalize(before)
	if err != nil {
		return false, err
	}
	b, err := normalize(after)
	if err != nil {
		return false, err
	}
	return a != b, nil
}

// emitItemUpdateEventsTx writes the canonical event(s) for one item UPDATE,
// applying SPEC-3 v1.3's DISJOINT-DELTA RULE.
//
// Canonical events PARTITION a mutation's delta rather than competing to
// describe it: item.status_changed owns the status field, item.moved owns
// location, item.updated owns everything else. A mutation emits every event
// whose slice actually changed — so a bare status flip emits status_changed
// alone, and a single update that changes status AND priority emits BOTH,
// because two things happened and each event describes its own slice exactly
// once.
//
// The rule is what keeps item.updated honest: it does not mean "changed,
// except status" as a special case, it owns a defined slice the same way the
// others do. It also means the decision here has to DIFF SLICES rather than
// branch on "was this a status update" — branching would drop the item.updated
// half of every mixed update, silently, which is the shape of bug that
// motivated the rule.
//
// hierarchyChanged forces the item.updated half. The disjoint-delta diff
// compares two SNAPSHOTS, and a parent-link write leaves nothing in a snapshot
// to compare: items.parent_id is legacy and untouched, the link lives in its
// own table, and seq/updated_at are excluded from the diff as metadata. So a
// fields_patch carrying only `parent` mutated the row and emitted NOTHING
// The caller knows it performed a hierarchy write; the diff
// cannot see it, and it must not have to.
func (s *Store) emitItemUpdateEventsTx(tx *sql.Tx, before, after *models.Item, statusChanged bool, priorStatus, statusKey, batchID string, hierarchyChanged bool) error {
	return s.emitItemUpdateEventsAsInstallTx(tx, before, after, statusChanged, priorStatus, statusKey, batchID, hierarchyChanged, "")
}

// emitItemUpdateEventsAsInstallTx is emitItemUpdateEventsTx for an installed
// app's write; see emitItemEventAsInstallTx.
func (s *Store) emitItemUpdateEventsAsInstallTx(tx *sql.Tx, before, after *models.Item, statusChanged bool, priorStatus, statusKey, batchID string, hierarchyChanged bool, actorInstall string) error {
	if statusChanged {
		// Taken by address unconditionally: an empty prior status is a real
		// prior status here, not an absent one.
		prior := priorStatus
		if err := s.emitItemEventAsInstallTx(tx, kernelevents.ItemStatusChanged, after, &prior, batchID, actorInstall); err != nil {
			return err
		}
	}

	otherChanged, err := itemUpdatedSliceChanged(before, after, statusKey)
	if err != nil {
		return err
	}
	if otherChanged || hierarchyChanged {
		if err := s.emitItemEventAsInstallTx(tx, kernelevents.ItemUpdated, after, nil, batchID, actorInstall); err != nil {
			return err
		}
	}
	return nil
}

// ListPendingOutboxEvents returns up to limit undispatched events, oldest
// first.
//
// Ordering is (occurred_at, id) and is NOT a delivery-order contract — SPEC-3
// v1 promises at-least-once with duplicates possible, not ordering. It is not
// the drain's order either: the claim puts retries behind new events. The id
// tie break exists so this read is deterministic when timestamps collide, not
// so consumers can infer sequence.
//
// NOT THE DRAIN'S QUERY. The drain claims (ClaimPendingOutboxEvents) so that
// multi-instance deployments do not deliver every row once per instance; this
// unclaimed read survives as the DIAGNOSTIC view — "what is still owed?" — and
// is what tests assert against. Said plainly because a reader finding two
// pending-row readers should not have to guess which one production uses
//
// DELIBERATELY CROSS-WORKSPACE AND UNAUTHORIZED, which is safe only because of
// who may call it. The drain is a single server-internal loop that must serve
// every workspace in the instance; scoping it per workspace would mean asking
// it to enumerate workspaces first, which is both slower and no more secure.
// The authorization boundary for these payloads is the DISPATCHER — it decides
// which surface each event reaches, and a webhook endpoint is registered by the
// workspace's own owner.
//
// The rule that keeps that true: this returns raw payloads containing full item
// content and comment bodies, so it must never be reachable from an HTTP
// handler, an MCP tool, or anything else carrying a user's identity. If you
// find yourself calling it from a request path, the answer is a
// workspace-scoped query with an authorization check, not this.
func (s *Store) ListPendingOutboxEvents(limit int) ([]OutboxEvent, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.Query(s.q(`
		SELECT id, workspace_id, event_type, subject_kind, COALESCE(subject_id, ''), payload, hop, occurred_at, attempts, COALESCE(last_error, ''), COALESCE(batch_id, '')
		FROM event_outbox
		WHERE dispatched_at IS NULL
		ORDER BY occurred_at, id
		LIMIT ?
	`), limit)
	if err != nil {
		return nil, fmt.Errorf("list pending outbox events: %w", err)
	}
	defer rows.Close()

	var out []OutboxEvent
	for rows.Next() {
		var ev OutboxEvent
		var payload string
		if err := rows.Scan(&ev.ID, &ev.WorkspaceID, &ev.EventType, &ev.SubjectKind, &ev.SubjectID,
			&payload, &ev.Hop, &ev.OccurredAt, &ev.Attempts, &ev.LastError, &ev.BatchID); err != nil {
			return nil, fmt.Errorf("scan outbox event: %w", err)
		}
		ev.Payload = []byte(payload)
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate outbox events: %w", err)
	}
	return out, nil
}

// MarkOutboxDispatched stamps events as delivered, for the claim that holds
// them.
//
// Called AFTER the surfaces have been handed the event, never before. The
// ordering is what makes the guarantee at-least-once rather than at-most-once:
// a crash between dispatch and this stamp re-delivers on the next drain, which
// SPEC-3 §Delivery guarantees explicitly permits and consumers dedupe on the
// event id.
//
// CONDITIONED ON THE CLAIM TOKEN, not just on the id. Delivery can outrun the
// lease — a workspace with many slow endpoints is delivered sequentially, and
// the "well under a minute" estimate behind the lease default is an estimate,
// not a bound. Once the lease expires another instance may legitimately claim
// the row; without this condition the first instance's late ack would then
// stamp a row the second instance is mid-delivery on, and its late RELEASE
// would clear a live claim, handing the same event to a third pass.
// A stale ack now matches zero rows, which is exactly right: the
// event is the new claim's problem.
func (s *Store) MarkOutboxDispatched(claimToken string, ids []string) error {
	// TOKEN FIRST, then the empty-id short-circuit. The other order makes the
	// refusal conditional on there being work to do, so a caller with no token
	// gets nil for an empty list and an error otherwise — a contract that
	// depends on the argument it is not about.
	if claimToken == "" {
		return fmt.Errorf("mark outbox dispatched: no claim token")
	}
	if len(ids) == 0 {
		return nil
	}
	ts := now()
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("mark outbox dispatched: %w", err)
	}
	defer tx.Rollback()

	for _, id := range ids {
		if _, err := tx.Exec(s.q(`
			UPDATE event_outbox SET dispatched_at = ?
			WHERE id = ? AND dispatched_at IS NULL AND claimed_by = ?
		`), ts, id, claimToken); err != nil {
			return fmt.Errorf("mark outbox dispatched %s: %w", id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("mark outbox dispatched: %w", err)
	}
	return nil
}

// MarkOutboxAttemptFailed records a failed dispatch attempt, leaving the event
// pending so the next drain retries it.
//
// The CLAIM IS RELEASED here, not left to expire. A transient failure means
// the event is still owed and nothing is in flight for it; holding the claim
// until the lease times out would idle the row for the whole lease window for
// no reason, and on a single-instance deployment that is the only reason it
// would ever wait at all.
//
// Conditioned on the claim token for the same reason as MarkOutboxDispatched:
// releasing a claim that is no longer yours would hand a live delivery's row
// to another pass.
func (s *Store) MarkOutboxAttemptFailed(claimToken, id, reason string) error {
	if claimToken == "" {
		return fmt.Errorf("mark outbox attempt failed: no claim token")
	}
	if _, err := s.db.Exec(s.q(`
		UPDATE event_outbox
		SET attempts = attempts + 1, last_error = ?, claimed_at = NULL, claimed_by = NULL
		WHERE id = ? AND dispatched_at IS NULL AND claimed_by = ?
	`), reason, id, claimToken); err != nil {
		return fmt.Errorf("mark outbox attempt failed %s: %w", id, err)
	}
	return nil
}

// PruneDispatchedOutbox deletes dispatched events stamped before the given
// timestamp, returning how many rows went.
//
// Retention rather than delete-on-dispatch, for two reasons. The table is the
// only durable record that an event existed at all, so keeping a window of it
// is what makes "did this mutation emit?" answerable after the fact. And
// because the outbox intentionally carries no foreign keys — rows outlive
// their subjects by design — retention is also the mechanism that keeps the
// table bounded, which referential integrity would otherwise have done.
func (s *Store) PruneDispatchedOutbox(before string) (int64, error) {
	res, err := s.db.Exec(s.q(`
		DELETE FROM event_outbox WHERE dispatched_at IS NOT NULL AND dispatched_at < ?
	`), before)
	if err != nil {
		return 0, fmt.Errorf("prune dispatched outbox: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		// RowsAffected is advisory here — the DELETE already succeeded, and
		// reporting a count failure as a prune failure would make a caller
		// retry a completed prune.
		return 0, nil
	}
	return n, nil
}

// PruneUndispatchedOutbox deletes events that were never dispatched and are
// older than the given timestamp, returning how many rows went.
//
// This one DROPS COMMITTED EVENTS, which is the opposite of everything else in
// this file, so the reason has to be explicit rather than inferred from the
// name.
//
// SPEC-3 makes payload privacy TEMPORAL: an outbox payload is a frozen
// snapshot, and account deletion's de-identify posture reaches only live rows,
// so a payload that never drains keeps whatever it captured for as long as the
// row survives. PruneDispatchedOutbox cannot reach these — it filters on
// dispatched_at IS NOT NULL — so without this, a row that can never be
// delivered (a workspace whose only webhook was deleted, an endpoint that 4xxs
// forever, an event whose surfaces all reject it) keeps its frozen payload
// indefinitely. The retention window is what makes the privacy claim finite,
// and a window only one of its two halves can close is not a window.
//
// So the trade is stated plainly: at-least-once delivery holds WITHIN the
// retention window and not past it. That is why the caller's max-age must be
// far larger than any retry schedule — the rows this reaches are ones no
// further attempt would help, and the alternative to dropping them is keeping
// user content in a table nothing will ever read.
//
// Deleting is deliberate rather than stamping them dispatched: a dispatched
// stamp would be a lie in the durable record, and this table is the only
// evidence of what the kernel emitted. A row that leaves is honestly absent; a
// row marked delivered that never was would corrupt every later answer to "did
// this mutation emit?".
//
// LIVE CLAIMS ARE EXEMPT. Every instance runs retention, so without the
// leaseCutoff condition one instance's prune could delete a row another is
// mid-delivery on: the delivery would then succeed while the ack matched zero
// rows, and a crash in that window loses an event the outbox had committed
// A row whose claim has expired is fair game — that is what
// expiry means — so this is the same predicate the claim uses, applied to
// deletion.
//
// Callers log the count — an undispatchable event reaching its max age is a
// delivery problem that has been failing for the whole window, and the number
// is the only place it becomes visible.
//
// OWNER ENDPOINTS STILL OWED ARE COUNTED (TASK-3409). This is the point at
// which the outbox gives up on an event, and its webhook_deliveries rows
// cascade away with it, so the durable trace is each hook's dropped_count:
// every row still non-terminal on a deleted event adds one to its hook. The
// events are selected and locked first, counted, then deleted by id, all in
// one transaction, so the counted set is exactly the deleted set. An endpoint
// the drain never attempted for an event has no row and is not counted.
func (s *Store) PruneUndispatchedOutbox(before, leaseCutoff string) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("prune undispatched outbox: %w", err)
	}
	defer tx.Rollback()
	sel := `SELECT id FROM event_outbox
		WHERE dispatched_at IS NULL
		  AND occurred_at < ?
		  AND (claimed_at IS NULL OR claimed_at < ?)`
	if s.dialect.Driver() == DriverPostgres {
		sel += ` FOR UPDATE SKIP LOCKED`
	}
	rows, err := tx.Query(s.q(sel), before, leaseCutoff)
	if err != nil {
		return 0, fmt.Errorf("prune undispatched outbox: select: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, fmt.Errorf("prune undispatched outbox: scan: %w", err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("prune undispatched outbox: rows: %w", err)
	}
	if len(ids) == 0 {
		return 0, tx.Commit()
	}
	var n int64
	for start := 0; start < len(ids); start += pruneOutboxChunk {
		end := start + pruneOutboxChunk
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		marks := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		// Count, per hook, the rows still owed on these events.
		if _, err := tx.Exec(s.q(`UPDATE webhooks SET dropped_count = dropped_count + (
				SELECT COUNT(*) FROM webhook_deliveries d
				WHERE d.webhook_id = webhooks.id AND d.outbox_event_id IN (`+marks+`)
				  AND d.status NOT IN ('delivered', 'permanent', 'refused', 'skipped', 'dropped'))
			WHERE id IN (SELECT d.webhook_id FROM webhook_deliveries d
				WHERE d.outbox_event_id IN (`+marks+`)
				  AND d.status NOT IN ('delivered', 'permanent', 'refused', 'skipped', 'dropped'))`),
			append(append([]any{}, args...), args...)...); err != nil {
			return 0, fmt.Errorf("prune undispatched outbox: count drops: %w", err)
		}
		res, err := tx.Exec(s.q(`DELETE FROM event_outbox WHERE id IN (`+marks+`)`), args...)
		if err != nil {
			return 0, fmt.Errorf("prune undispatched outbox: %w", err)
		}
		if c, err := res.RowsAffected(); err == nil {
			n += c
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("prune undispatched outbox: commit: %w", err)
	}
	return n, nil
}

// pruneOutboxChunk bounds one IN list in PruneUndispatchedOutbox: far under
// SQLite's and Postgres's bind-parameter limits even with the list used twice.
const pruneOutboxChunk = 400

// ClaimPendingOutboxEvents claims up to limit pending events for one drain
// pass and returns them, fewest failed attempts first, then oldest.
//
// ATTEMPTS COME FIRST because a failed event is claimable again at once:
// ordered by age alone, events owed to one failing endpoint would fill every
// pass and hold up every other workspace.
//
// WHY A CLAIM AT ALL. Pad Cloud runs N instances against one database and each
// runs the drain, so an unclaimed pending row is delivered N times BY
// CONSTRUCTION. SPEC-3 permits duplicates — consumers dedupe on the event id —
// but "occasionally, after a crash" and "always, once per instance" are
// different promises, and only the first is one a consumer can budget for.
//
// The arbiter is the CONDITIONAL UPDATE, not the SELECT that finds candidates.
// Two instances reading the same candidate list is expected and harmless: each
// row's UPDATE carries its own claim-availability predicate, so one instance
// writes it and the other matches zero rows. This is BUG-2415's orphan-GC
// protocol, and it is dialect-uniform on purpose — Postgres FOR UPDATE SKIP
// LOCKED plus a separate SQLite path would be two implementations of one
// behaviour, only one of which ever runs where it matters.
//
// leaseCutoff is the claim expiry: a row claimed before it is claimable again,
// because an instance that dies between claiming and dispatching must not
// strand its events. At-least-once is exactly the promise that makes
// re-claiming safe.
//
// BATCHES ARE CLAIMED WHOLE WHERE THEY FIT, past the row limit if necessary.
// The qualifier is load-bearing since BUG-2827: the byte budget and the row
// cap can both stop a sibling scan part-way, so a batch larger than either is
// split deliberately. See pendingClaimCandidates for why a rule that cannot be
// interrupted would make those bounds bypassable, and groupOutboxDeliveries
// for what a consumer sees when it happens.
//
// The original reasoning, which still governs everything inside those bounds: A batch split across
// two passes would be folded into two wire events each reporting a partial
// member count — the limit is a throughput knob, and letting it decide what a
// bulk operation "was" would make the wire event's truth depend on queue depth.
// Rows of a batch another instance already holds are simply not ours; the wire
// payload carries the batch id so a consumer can correlate a split that a
// concurrent claim did produce.
func (s *Store) ClaimPendingOutboxEvents(drainer string, limit int, leaseCutoff string) ([]OutboxEvent, error) {
	if limit <= 0 {
		limit = 100
	}
	// The token, not the drainer name, is what identifies THIS pass: a
	// drainer that claims twice in the same second would otherwise read back
	// its previous pass's rows as well.
	token := drainer + ":" + newID()

	ids, err := s.pendingClaimCandidates(limit, leaseCutoff)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}

	if err := s.claimOutboxIDs(token, ids, leaseCutoff); err != nil {
		return nil, err
	}
	return s.outboxEventsClaimedBy(token)
}

// claimOutboxIDs is the ARBITER: one conditional UPDATE per candidate, each
// carrying its own claim-availability predicate.
//
// Split out from ClaimPendingOutboxEvents so a test can drive it with a
// deliberately STALE candidate list — the race this exists for. Called with
// ids the caller selected earlier, it must claim only those still available,
// which is not observable through the public entry point (whose candidate
// query has already filtered them).
func (s *Store) claimOutboxIDs(token string, ids []string, leaseCutoff string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("claim outbox events: %w", err)
	}
	defer tx.Rollback()
	for _, id := range ids {
		if _, err := tx.Exec(s.q(`
			UPDATE event_outbox
			SET claimed_at = ?, claimed_by = ?
			WHERE id = ?
			  AND dispatched_at IS NULL
			  AND (claimed_at IS NULL OR claimed_at < ?)
		`), now(), token, id, leaseCutoff); err != nil {
			return fmt.Errorf("claim outbox event %s: %w", id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("claim outbox events: %w", err)
	}
	return nil
}

// outboxRetryShare: a claim of limit rows takes up to limit/outboxRetryShare
// retries on top, at least one.
const outboxRetryShare = 10

// pendingClaimCandidates returns the ids a claim pass should attempt: the
// claimable pending rows with the fewest attempts, oldest first among equals
// (idx_event_outbox_claim_order serves that order), then a small share of
// retries, plus as many claimable siblings of any batch they belong to as the
// byte budget and row cap still allow.
//
// The retry share is on top of limit. Without it, a steady flood of new events
// would fill every pass and an event that failed once would never be tried
// again.
func (s *Store) pendingClaimCandidates(limit int, leaseCutoff string) ([]string, error) {
	size := s.dialect.OctetLength("payload")
	// OVERSIZED ROWS ARE EXCLUDED IN SQL, not filtered in Go, and that is the
	// difference between a fix and a second jam. Candidates are the first
	// `limit` claimable rows; a row skipped in Go would still have consumed
	// its slot, so a hundred oversized rows at the head of the queue would
	// return a hundred skips and drain nothing behind them until the 7-day
	// undispatched reaper cleared them. Filtering in the predicate means they
	// never occupy a slot at all.
	//
	// COST NOTE, on Postgres specifically: payload is JSONB there, and
	// octet_length has no jsonb overload, so the ::text cast detoasts the
	// value to measure it. For rows inside the cap that read is one the pass
	// was about to do anyway. For an oversized legacy row it is a transient
	// allocation in the Postgres backend proportional to the row — bounded by
	// Postgres's own 1 GB field limit, and outside the Go heap, so the
	// crash-looping drain this exists to protect stays up either way. Named
	// rather than left for a reader to discover.
	seen := map[string]bool{}
	var ids []string
	budget := s.outboxClaimBudget()
	// Batches are collected as a SET: a 100-row candidate slice drawn from one
	// large batch would otherwise run the same sibling scan 100 times for the
	// same answer.
	seenBatch := map[string]bool{}
	var batches []string
	take := func(minAttempts, limit int) error {
		rows, err := s.db.Query(s.q(`
			SELECT id, COALESCE(batch_id, ''), `+size+`
			FROM event_outbox
			WHERE dispatched_at IS NULL
			  AND attempts >= ?
			  AND (claimed_at IS NULL OR claimed_at < ?)
			  AND `+size+` <= ?
			ORDER BY attempts, occurred_at, id
			LIMIT ?
		`), minAttempts, leaseCutoff, s.outboxClaimableRowCap(), limit)
		if err != nil {
			return fmt.Errorf("list claimable outbox events: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var id, batch string
			var bytes int
			if err := rows.Scan(&id, &batch, &bytes); err != nil {
				return fmt.Errorf("scan claimable outbox event: %w", err)
			}
			if seen[id] {
				continue
			}
			// ALWAYS TAKE THE FIRST ROW, whatever it costs. The budget is smaller
			// than the per-row cap, so a legitimately written row can exceed a whole
			// pass; refusing it here would starve it in every pass forever. Past the
			// first, the budget is what stops a pass accumulating.
			if len(ids) > 0 && (bytes > budget || len(ids) >= s.outboxClaimRows()) {
				break
			}
			budget -= bytes
			seen[id] = true
			ids = append(ids, id)
			if batch != "" && !seenBatch[batch] {
				seenBatch[batch] = true
				batches = append(batches, batch)
			}
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("iterate claimable outbox events: %w", err)
		}
		return nil
	}
	if err := take(0, limit); err != nil {
		return nil, err
	}
	if err := take(1, max(1, limit/outboxRetryShare)); err != nil {
		return nil, err
	}

	// SIBLINGS ARE SPENT FROM THE SAME BUDGET, which knowingly relaxes the
	// "batches are claimed whole" rule above. Taken literally that rule makes
	// the budget bypassable by construction — one batch of ten thousand
	// members is an unbounded read no row limit touches — and a memory bound
	// with a documented way around it is not a bound.
	//
	// The wire consequence is already defined behaviour rather than new
	// damage: groupOutboxDeliveries delivers members of a batch whose header
	// is absent individually, correlated by the batch_id they all carry, and
	// SPEC-3 v1.6 demotes one-wire-event-per-batch to the normal case for
	// exactly this reason. The alternative is a batch that OOMs every pass
	// forever, which delivers nothing at all.
	for _, batch := range batches {
		siblings, err := s.claimableBatchSiblings(batch, leaseCutoff)
		if err != nil {
			return nil, err
		}
		for _, sib := range siblings {
			if seen[sib.id] {
				continue
			}
			if len(ids) >= s.outboxClaimRows() {
				break
			}
			if sib.bytes > budget {
				continue
			}
			budget -= sib.bytes
			seen[sib.id] = true
			ids = append(ids, sib.id)
		}
	}
	return ids, nil
}

// claimableSibling is a batch member and the payload bytes claiming it costs.
type claimableSibling struct {
	id    string
	bytes int
}

// OversizedOutboxRow is a pending row the claim path refuses to read.
type OversizedOutboxRow struct {
	ID        string
	EventType string
	Bytes     int
}

// OversizedPendingOutbox lists undispatched rows over MaxOutboxClaimableBytes.
//
// THE CLAIM'S CEILING, not the write cap, because the question this answers is
// "what will the claim refuse to read" rather than "what would the write have
// rejected". The two differ on purpose; see MaxOutboxClaimableBytes.
//
// EXISTS SO THE EXCLUSION IS NOT SILENT. pendingClaimCandidates drops these in
// the predicate, which is what stops them jamming the queue — but a row this
// binary never claims, never logs, and lets retention reap is an event that
// vanishes with nobody told. It does not filter on claimed_at: a binary older
// than the ceiling may hold a claim on such a row, and the alarm is about what
// THIS binary will do with it, not about who else is touching it. Since writeOutboxTx refuses on the
// STORED size against this same ceiling, only a row left by a binary older
// than that check can be here at all, so this is expected to return nothing
// forever on an instance that never ran one.
//
// Bounded by `limit` because its purpose is to raise an alarm, not to
// enumerate a backlog. The caller additionally throttles how often it runs;
// see the drain, where the reason lives.
func (s *Store) OversizedPendingOutbox(limit int) ([]OversizedOutboxRow, error) {
	if limit <= 0 {
		limit = 5
	}
	size := s.dialect.OctetLength("payload")
	rows, err := s.db.Query(s.q(`
		SELECT id, event_type, `+size+`
		FROM event_outbox
		WHERE dispatched_at IS NULL
		  AND `+size+` > ?
		ORDER BY occurred_at, id
		LIMIT ?
	`), s.outboxClaimableRowCap(), limit)
	if err != nil {
		return nil, fmt.Errorf("list oversized outbox events: %w", err)
	}
	defer rows.Close()
	var out []OversizedOutboxRow
	for rows.Next() {
		var r OversizedOutboxRow
		if err := rows.Scan(&r.ID, &r.EventType, &r.Bytes); err != nil {
			return nil, fmt.Errorf("scan oversized outbox event: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate oversized outbox events: %w", err)
	}
	return out, nil
}

func (s *Store) claimableBatchSiblings(batchID, leaseCutoff string) ([]claimableSibling, error) {
	size := s.dialect.OctetLength("payload")
	rows, err := s.db.Query(s.q(`
		SELECT id, `+size+`
		FROM event_outbox
		WHERE batch_id = ?
		  AND dispatched_at IS NULL
		  AND (claimed_at IS NULL OR claimed_at < ?)
		  AND `+size+` <= ?
		ORDER BY occurred_at, id
		LIMIT ?
	`), batchID, leaseCutoff, s.outboxClaimableRowCap(), s.outboxClaimRows())
	if err != nil {
		return nil, fmt.Errorf("list batch siblings: %w", err)
	}
	defer rows.Close()
	var out []claimableSibling
	for rows.Next() {
		var sib claimableSibling
		if err := rows.Scan(&sib.id, &sib.bytes); err != nil {
			return nil, fmt.Errorf("scan batch sibling: %w", err)
		}
		out = append(out, sib)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate batch siblings: %w", err)
	}
	return out, nil
}

func (s *Store) outboxEventsClaimedBy(token string) ([]OutboxEvent, error) {
	rows, err := s.db.Query(s.q(`
		SELECT id, workspace_id, event_type, subject_kind, COALESCE(subject_id, ''), payload, hop, occurred_at, attempts, COALESCE(last_error, ''), COALESCE(batch_id, '')
		FROM event_outbox
		WHERE claimed_by = ? AND dispatched_at IS NULL
		ORDER BY attempts, occurred_at, id
	`), token)
	if err != nil {
		return nil, fmt.Errorf("read claimed outbox events: %w", err)
	}
	defer rows.Close()

	var out []OutboxEvent
	for rows.Next() {
		var ev OutboxEvent
		// STRAIGHT INTO []byte, not into a string that is then converted. The
		// conversion doubled the transient cost of every row for no gain, and
		// on the largest single row a pass may take that is the difference
		// between one copy and two.
		if err := rows.Scan(&ev.ID, &ev.WorkspaceID, &ev.EventType, &ev.SubjectKind, &ev.SubjectID,
			&ev.Payload, &ev.Hop, &ev.OccurredAt, &ev.Attempts, &ev.LastError, &ev.BatchID); err != nil {
			return nil, fmt.Errorf("scan claimed outbox event: %w", err)
		}
		ev.ClaimToken = token
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate claimed outbox events: %w", err)
	}
	return out, nil
}

// bulkHeaderPayload is the handler-path batch HEADER: what the operation was,
// which items it touched, and the delta they share.
//
// The three legacy keys (op / count / item_ids) are the shape today's webhook
// consumers already receive, kept verbatim so the drain's arrival is not also
// a payload rename. batch_id and delta are additions: batch_id because
// multi-instance claiming can in principle split one operation across two wire
// events and a consumer needs to correlate them (SPEC-3 v1.6 demotes "one wire
// event per batch" to the normal case for exactly this reason), and delta
// because SPEC-3's item_batch payload names it and the handler is the only
// place that knows it.
//
// NO SNAPSHOTS HERE. They live on the member rows until the drain folds them
// in — which is the honest shape, not a gap: at header-write time the loop has
// already committed each member's own event, and re-reading every row to
// duplicate them into the header would double the storage for the same facts
// and give the two copies a chance to disagree.
type bulkHeaderPayload struct {
	BatchID   string            `json:"batch_id"`
	Op        string            `json:"op"`
	Count     int               `json:"count"`
	ItemIDs   []string          `json:"item_ids"`
	Delta     map[string]any    `json:"delta,omitempty"`
	MemberSet []json.RawMessage `json:"members,omitempty"`
}

// EmitBulkHeaderEvent writes the batch header for one handler-path bulk
// operation, in its own transaction after the member loop.
//
// WHY THIS IS NOT A TRANSACTIONAL EMIT, said plainly because the rest of this
// file argues the opposite for everything else: a handler-path bulk mutation
// has no enclosing transaction to write it in. Each member committed
// separately, carrying its own canonical event, and that is what keeps
// per-member binding evaluation free. The header is delivery-side aggregation
// (SPEC-3 v1.6), and its failure mode is bounded accordingly — if the process
// dies between the members committing and this landing, the members simply
// deliver individually. A flood in the crash case, never a loss.
//
// Single-workspace by construction: the bulk endpoint is workspace-scoped, so
// unlike emitBulkItemEventTx there is no member set that could span workspaces
// and nothing to partition.
func (s *Store) EmitBulkHeaderEvent(workspaceID, batchID, op string, itemIDs []string, delta map[string]any) error {
	if batchID == "" {
		return fmt.Errorf("outbox: bulk header has no batch id")
	}
	// A bulk operation that TOUCHED nothing is not an event. Note the verb:
	// this is an empty-member-list guard, not a semantic-change guard, and the
	// difference is visible on the wire. The caller passes every row it mutated without error, which
	// includes rows where the mutation was a no-op — untagging a tag nobody
	// has — and the store emits member events only for real changes. So a
	// header can arrive with a count and no members.
	//
	// Left as-is deliberately: the hand-called webhook this replaced fired on
	// exactly the same condition with exactly the same count (verified against
	// origin/main), so narrowing it now would be a silent wire change to
	// `count` and `item_ids` rather than a bug fix. It belongs with a contract
	// version.
	if len(itemIDs) == 0 {
		return nil
	}
	payload, err := marshalEventPayload(bulkHeaderPayload{
		BatchID: batchID,
		Op:      op,
		Count:   len(itemIDs),
		ItemIDs: itemIDs,
		Delta:   delta,
	})
	if err != nil {
		return err
	}

	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("emit bulk header: %w", err)
	}
	defer tx.Rollback()
	if err := writeOutboxTx(tx, s, OutboxEvent{
		WorkspaceID:   workspaceID,
		EventType:     kernelevents.ItemBulkUpdated,
		SubjectID:     batchID,
		Payload:       payload,
		PayloadFamily: kernelevents.PayloadItemBatchHeader,
		BatchID:       batchID,
	}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("emit bulk header: %w", err)
	}
	return nil
}

// FoldBulkHeader returns the wire payload for a folded batch: the stored
// header enriched with the member snapshots the drain claimed alongside it.
//
// The fold lives here, next to the shape it produces, so the drain does not
// have to know how a header is spelled. It takes the members it was GIVEN
// rather than reading them back: SPEC-3 v1.6 defines the fold as "header plus
// whatever member rows of that batch are still undispatched", so the set the
// drain holds IS the answer — re-reading would quietly re-include members a
// previous tick already delivered individually.
//
// Member payloads are embedded VERBATIM — with ONE exception, named because
// "verbatim" is the kind of word a reader takes literally: when two rows
// describe the same item, dedupeMemberSnapshots re-encodes the survivor to
// carry prior_status across (see mergePriorStatus). Non-duplicate members are
// untouched bytes. Re-marshalling them all through a Go type would let the
// batch and single views of one mutation drift apart, which is what the rule
// is protecting.
func FoldBulkHeader(header []byte, members [][]byte) ([]byte, error) {
	var h bulkHeaderPayload
	if err := json.Unmarshal(header, &h); err != nil {
		return nil, fmt.Errorf("fold bulk header: %w", err)
	}
	for _, m := range dedupeMemberSnapshots(members) {
		h.MemberSet = append(h.MemberSet, json.RawMessage(m))
	}
	return marshalEventPayload(h)
}

// dedupeMemberSnapshots keeps ONE snapshot per item — the last, which is the
// latest state — preserving input order otherwise.
//
// One bulk member can write several rows: the disjoint-delta rule means a move
// that also changes status emits item.moved AND item.status_changed, and a
// mixed update emits status_changed AND item.updated. Appending every row
// would put the same item in `members` two or three times while `count` and
// `item_ids` reported the number of ITEMS, so the payload would contradict
// itself.
//
// The member list answers "what do these items look like now", so duplicates
// are not extra information — they are the same item at two points inside one
// operation. The per-event view is still available in full: each of those rows
// is its own canonical event for bindings; only the WIRE aggregate collapses.
//
// A snapshot whose id cannot be read is kept rather than dropped: it is real
// data the drain does not understand, and silently discarding it would be a
// worse answer than a duplicate.
//
// LAST-WINS ON THE SNAPSHOT, BUT prior_status IS CARRIED FORWARD. The rows
// being collapsed are not interchangeable: item.status_changed carries the
// envelope pseudo-field prior_status and item.updated does not, so plain
// last-wins would keep the later row and silently drop the transition — the
// one piece of information a "nonterminal → terminal" binding needs, lost
// exactly in the mixed update that produces both.
func dedupeMemberSnapshots(members [][]byte) [][]byte {
	lastAt := map[string]int{}
	out := make([][]byte, 0, len(members))
	for _, m := range members {
		var probe struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(m, &probe); err != nil || probe.ID == "" {
			out = append(out, m)
			continue
		}
		if at, seen := lastAt[probe.ID]; seen {
			out[at] = mergePriorStatus(out[at], m)
			continue
		}
		lastAt[probe.ID] = len(out)
		out = append(out, m)
	}
	return out
}

// mergePriorStatus returns next, with prev's prior_status restored when next
// has none.
//
// Deliberately one key. The snapshots describe the same row at two points in
// one operation, so every FIELD is fresher on next; prior_status is not a
// field of the row at all — it is envelope metadata that only one of the two
// events carries, which is why it needs carrying and nothing else does.
//
// On any decode failure this returns next unchanged: the merge is an
// enhancement, and failing the whole fold over it would trade a missing key
// for a missing event.
func mergePriorStatus(prev, next []byte) []byte {
	var prevMap, nextMap map[string]json.RawMessage
	if err := json.Unmarshal(prev, &prevMap); err != nil {
		return next
	}
	prior, had := prevMap["prior_status"]
	if !had {
		return next
	}
	if err := json.Unmarshal(next, &nextMap); err != nil {
		return next
	}
	if _, present := nextMap["prior_status"]; present {
		return next
	}
	nextMap["prior_status"] = prior
	merged, err := json.Marshal(nextMap)
	if err != nil {
		return next
	}
	return merged
}
