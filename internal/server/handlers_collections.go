package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/PerpetualSoftware/pad/internal/events"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

// reservedSchemaFieldKeys are collection schema field keys a schema may not
// declare. Two unrelated groups, for two unrelated reasons — see below.
//
// parent / plan collide
// with the parent/plan extraction at handlers_items.go:584 (create),
// :851 (PATCH), and :2147 (list filter). A schema field keyed exactly
// "parent" or "plan" makes schemaHasField (handlers_items.go:2190) return
// true, which makes those sites silently skip fields-JSON extraction —
// disabling subtask linking for the collection with no error anywhere
// (TASK-1912, stage 1 of the IDEA-1746 consolidation plan).
// The system-metadata keys (implementation_notes, decision_log, github_pr,
// convention) are reserved here for a DIFFERENT reason, added with BUG-2674.
// They are written by Pad itself and deliberately live outside every schema —
// MigrateFields now carries them across a move by identity rather than
// schema-matching them. A schema that declares one of those keys re-creates
// the collision the carry-through exists to avoid: the migrated array arrives
// at ValidateFieldsDetailed, which now DOES see the key (it iterates
// schema.Fields), and a `text` FieldDef rejects an array — turning a move that
// previously destroyed the notes into one that fails outright. Forbidding the
// declaration is the honest fix; coercing or silently skipping validation for
// a key the schema genuinely declares would be guessing at which meaning the
// author wanted.
var reservedSchemaFieldKeys = append([]string{"parent", "plan"}, models.ReservedItemFieldKeys()...)

// validateNoReservedFieldKeys rejects a schema that newly introduces a
// field keyed "parent" or "plan". prevSchema is nil on collection create
// (nothing to grandfather); on update it's the collection's schema before
// this request, so a reserved key already present there is grandfathered
// in rather than rejected, letting existing workspaces keep working.
//
// Matching is exact and case-sensitive, mirroring schemaHasField (which
// does a plain f.Key == key comparison, no case-folding). Do not make this
// case-insensitive: the web layer's RESERVED_FIELD_KEYS check lowercases
// before comparing, which is stricter than this server-side check — that
// asymmetry is intentional (a client stricter than the server is safe;
// the reverse would mean a field the server rejects could still reach
// schemaHasField's exact-match guard under a different case).
func validateNoReservedFieldKeys(schema models.CollectionSchema, prevSchema *models.CollectionSchema) error {
	for _, f := range schema.Fields {
		for _, reserved := range reservedSchemaFieldKeys {
			if f.Key != reserved {
				continue
			}
			if prevSchema != nil && schemaHasField(*prevSchema, reserved) {
				continue
			}
			return fmt.Errorf("field key %q is reserved and cannot be used in a collection schema", reserved)
		}
	}
	return nil
}

func (s *Server) handleListCollections(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	colls, err := s.store.ListCollections(workspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if colls == nil {
		colls = []models.Collection{}
	}

	// Filter by collection visibility
	visibleIDs, err := s.visibleCollectionIDs(r, workspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if visibleIDs != nil {
		filtered := make([]models.Collection, 0, len(colls))
		for _, c := range colls {
			if isCollectionVisible(c.ID, visibleIDs) {
				filtered = append(filtered, c)
			}
		}
		colls = filtered
		if err := s.scopeCollectionCountsToGrants(r, workspaceID, colls); err != nil {
			writeInternalError(w, err)
			return
		}
	}

	writeJSON(w, http.StatusOK, colls)
}

// scopeCollectionCountsToGrants rewrites item_count and active_item_count on
// the collections the caller sees only because they hold an item grant inside
// them (BUG-3331). The store counts every item in a collection, and such a
// caller may see only the granted ones, so the whole-collection numbers would
// tell them how much hidden work the collection holds. Collections the caller
// sees in full keep the store's counts. The same leak is why bootstrap
// recomputes its counts (handlers_bootstrap.go).
func (s *Server) scopeCollectionCountsToGrants(r *http.Request, workspaceID string, colls []models.Collection) error {
	fullCollIDs, grantedItemIDs, err := s.guestResourceFilter(r, workspaceID)
	if err != nil || len(grantedItemIDs) == 0 {
		return err
	}
	full := make(map[string]bool, len(fullCollIDs))
	for _, id := range fullCollIDs {
		full[id] = true
	}
	count := func(nonTerminal bool) (map[string]int, error) {
		items, err := s.store.ListItems(workspaceID, models.ItemListParams{
			CollectionIDs: []string{},
			ItemIDs:       grantedItemIDs,
			NonTerminal:   nonTerminal,
			NoContent:     true,
		})
		if err != nil {
			return nil, err
		}
		out := map[string]int{}
		for _, it := range items {
			out[it.CollectionID]++
		}
		return out, nil
	}
	total, err := count(false)
	if err != nil {
		return err
	}
	active, err := count(true)
	if err != nil {
		return err
	}
	for i := range colls {
		if full[colls[i].ID] {
			continue
		}
		colls[i].ItemCount = total[colls[i].ID]
		colls[i].ActiveItemCount = active[colls[i].ID]
	}
	return nil
}

// validateCollectionTraits parses and validates an inbound traits blob.
// An empty blob is legal — most collections declare nothing. TASK-2657.
func validateCollectionTraits(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	traits, err := models.ParseCollectionTraits(raw)
	if err != nil {
		return err
	}
	return traits.Validate()
}

// checkTraitConflicts refuses a declaration that would make a workspace-level
// resolution ambiguous: two collections declaring the same artifact_kind, or
// two declaring invocation_field.
//
// SPEC-0 L6 — conflicts fail loud, never silent merges. Without this the
// resolvers still have to pick one, and they pick by collection order, so
// which collection receives an imported artifact or answers `/pad <slug>`
// would depend on sort_order and creation time. That is a coin flip wearing a
// rule's clothes.
//
// NOT THE GUARANTEE — say so plainly rather than let the name imply more than
// it delivers. This reads and then writes without holding a
// lock across both, so two concurrent owner-level writes can both pass it, and
// a rename that frees a canonical slug can produce a duplicate with no write
// to this path at all.
//
// What backs it is migration 087's two partial unique indexes (TASK-2710),
// which turned the rule into a database invariant for LIVE collections. This
// gate survives them for the message: a unique violation is a 409 saying a
// name is taken unless something tells the handler otherwise, and "rename your
// collection" is useless advice when the name is fine and the DECLARATION is
// taken. So the pre-check produces the friendly, specific refusal in the
// common case and the index is what actually holds — the same division
// checkUniqueFields and the invocation_slug index already use. A violation
// that reaches the handler anyway is translated by
// uniqueCollectionConflictMessage rather than mis-labelled.
//
// Two things it is still worth knowing this gate does not cover. Workspace
// IMPORT does not call it: an archive arrives whole and is often the only copy
// of a workspace, so import DE-DUPLICATES on the way in (see
// dropDuplicateImportDeclarations) rather than refusing the restore. And
// ARCHIVED collections are outside the invariant entirely — both indexes carry
// AND deleted_at IS NULL, and every trait resolver filters the same way, so a
// soft-deleted row may hold a declaration a live one also holds.
//
// excludeCollID is the collection being updated, so a collection never
// conflicts with itself.
func (s *Server) checkTraitConflicts(workspaceID, raw, excludeCollID string) error {
	traits, err := models.ParseCollectionTraits(raw)
	if err != nil || traits.IsZero() {
		return nil
	}
	existing, err := s.store.ListTraitedCollections(workspaceID)
	if err != nil {
		return err
	}
	for _, other := range existing {
		if other.ID == excludeCollID {
			continue
		}
		if traits.ArtifactKind != nil && other.Traits.ArtifactKind != nil &&
			other.Traits.ArtifactKind.Kind == traits.ArtifactKind.Kind {
			return fmt.Errorf("collection %q already declares artifact_kind %q; two collections declaring one kind would make imports and exports depend on collection order", other.Slug, traits.ArtifactKind.Kind)
		}
		if traits.InvocationField != "" && other.Traits.InvocationField != "" {
			return fmt.Errorf("collection %q already declares invocation_field; two invocation-routing collections would make playbook resolution depend on collection order", other.Slug)
		}
	}
	return nil
}

func (s *Server) handleCreateCollection(w http.ResponseWriter, r *http.Request) {
	if !requireMinRole(w, r, "owner") {
		return
	}
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	var input models.CollectionCreate
	if err := decodeJSON(r, &input); err != nil {
		// IDEA-1488: surface the domain-level error from
		// CollectionCreate.UnmarshalJSON without the "invalid JSON: ..."
		// wrapper from decodeJSON (mirrors handlers_items.go:641
		// precedent).
		if errors.Is(err, models.ErrInvalidSettingsType) {
			writeError(w, http.StatusBadRequest, "bad_request", models.ErrInvalidSettingsType.Error())
			return
		}
		if errors.Is(err, models.ErrInvalidTraitsType) {
			writeError(w, http.StatusBadRequest, "bad_request", models.ErrInvalidTraitsType.Error())
			return
		}
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}

	input.Name = strings.TrimSpace(input.Name)
	if input.Name == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "Name is required")
		return
	}
	if err := models.ValidateTracksWorkSetting(input.Settings); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := models.ValidateAwaitsHumanSetting(input.Settings); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := models.ValidateNewItemsSetting(input.Settings); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}

	if input.Schema != "" {
		var schema models.CollectionSchema
		if err := json.Unmarshal([]byte(input.Schema), &schema); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "Invalid schema JSON")
			return
		}
		if err := validateNoReservedFieldKeys(schema, nil); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		if err := models.ValidateAbandonedOptions(schema); err != nil {
			writeError(w, http.StatusBadRequest, "validation_error", err.Error())
			return
		}
		if err := models.ValidateAwaitsHumanOptions(schema); err != nil {
			writeError(w, http.StatusBadRequest, "validation_error", err.Error())
			return
		}
		// TASK-3539: a repeated or empty field key or option, named.
		if err := models.ValidateSchemaKeysAndOptions(schema); err != nil {
			writeError(w, http.StatusBadRequest, "validation_error", err.Error())
			return
		}
	}

	// Kernel traits are declarations that switch on kernel behavior, so a
	// malformed one must be refused rather than stored: a stored blob that
	// fails to parse degrades to "declares nothing", which is silently the
	// wrong behavior instead of a loud error (SPEC-0 L6). TASK-2657.
	if err := validateCollectionTraits(input.Traits); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	// BUG-2896: traits that repeat a JSON member are stored as the parsed
	// declaration's own encoding, BEFORE the conflict check, so the check,
	// the unique index and the resolver all read one declaration. The
	// object wire form was already re-encoded this way; the string form
	// stored the raw bytes, and SQLite's index then read the FIRST repeat.
	var collapsed []string
	if canon, key, cerr := models.CanonicalTraitsIfDuplicated(input.Traits); cerr != nil {
		writeError(w, http.StatusBadRequest, "bad_request", cerr.Error())
		return
	} else if key != "" {
		input.Traits = canon
		collapsed = []string{key}
	}
	if err := s.checkTraitConflicts(workspaceID, input.Traits, ""); err != nil {
		writeError(w, http.StatusConflict, "conflict", err.Error())
		return
	}

	// Provenance from the auth shape, never the body (BUG-3447): an agent's
	// collection is agent activity for the launchpad and the connect banner.
	_, input.Source = actorFromRequest(r)
	coll, err := s.store.CreateCollection(workspaceID, input)
	if err != nil {
		if isUniqueViolation(err) {
			writeError(w, http.StatusConflict, "conflict", uniqueCollectionConflictMessage(err))
			return
		}
		// A refusal about what the CALLER asked for is a 400 carrying the
		// store's own text (BUG-2951). Without this arm the prefix-grammar
		// refusal — the one message that names the rule and an example — fell
		// into writeInternalError and reached the caller as "An internal
		// error occurred", which reads as an outage rather than as "fix your
		// input". Reason, never err.Error(): the latter carries the sentinel
		// prefix and any wrapping the call path added.
		if v, ok := store.AsValidationError(err); ok {
			writeError(w, http.StatusBadRequest, "bad_request", v.Reason)
			return
		}
		// BUG-3976, defensive: unreachable over HTTP today, because
		// CollectionCreate.UnmarshalJSON refuses settings that are not an
		// object (IDEA-1488) and reads whitespace-only as "" (BUG-3985).
		// Kept so the create door answers like update if that ever changes.
		if errors.Is(err, models.ErrSettingsNotObject) {
			writeError(w, http.StatusBadRequest, "validation_error", err.Error())
			return
		}
		writeInternalError(w, err)
		return
	}

	// A create is announced as the existing collection_updated kind (BUG-3447,
	// preferring an existing kind), carrying the new collection's stable id
	// and slug. Open tabs reload their collection list on it, which is what
	// lets the first-run launchpad show a collection an agent just made
	// instead of waiting for some other event to refresh the sidebar.
	s.publishCollectionEvent(events.CollectionUpdated, workspaceID, coll.ID, coll.Slug, "", false)

	if len(collapsed) > 0 {
		coll.Warnings = &models.CollectionWriteWarnings{CollapsedDuplicateKeys: collapsed}
	}
	writeJSON(w, http.StatusCreated, coll)
}

func (s *Server) handleGetCollection(w http.ResponseWriter, r *http.Request) {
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

	// Check collection visibility
	visibleIDs, visErr := s.visibleCollectionIDs(r, workspaceID)
	if visErr != nil {
		writeInternalError(w, visErr)
		return
	}
	if !isCollectionVisible(coll.ID, visibleIDs) {
		writeError(w, http.StatusNotFound, "not_found", "Collection not found")
		return
	}

	writeJSON(w, http.StatusOK, coll)
}

func (s *Server) handleUpdateCollection(w http.ResponseWriter, r *http.Request) {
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

	var input models.CollectionUpdate
	if err := decodeJSON(r, &input); err != nil {
		// IDEA-1488: surface the domain-level error from
		// CollectionUpdate.UnmarshalJSON without the "invalid JSON: ..."
		// wrapper from decodeJSON (mirrors handlers_items.go:641
		// precedent).
		if errors.Is(err, models.ErrInvalidSettingsType) {
			writeError(w, http.StatusBadRequest, "bad_request", models.ErrInvalidSettingsType.Error())
			return
		}
		if errors.Is(err, models.ErrInvalidTraitsType) {
			writeError(w, http.StatusBadRequest, "bad_request", models.ErrInvalidTraitsType.Error())
			return
		}
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}

	// BUG-3689, BUG-4907: mirror create's trimmed name check.
	if input.Name != nil {
		trimmed := strings.TrimSpace(*input.Name)
		if trimmed == "" {
			writeError(w, http.StatusBadRequest, "bad_request", "Name is required")
			return
		}
		input.Name = &trimmed
	}

	if input.Settings != nil {
		if err := models.ValidateTracksWorkSetting(*input.Settings); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		if err := models.ValidateAwaitsHumanSetting(*input.Settings); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		if err := models.ValidateNewItemsSetting(*input.Settings); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
	}

	var updateCollapsed []string
	// Same fail-loud gate as create: a malformed declaration is refused, not
	// stored as a blob that silently parses to "declares nothing". A nil
	// Traits (every pre-TASK-2657 client) skips this and leaves the stored
	// declarations untouched.
	if input.Traits != nil {
		if err := validateCollectionTraits(*input.Traits); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		// BUG-2896: see create.
		if canon, key, cerr := models.CanonicalTraitsIfDuplicated(*input.Traits); cerr != nil {
			writeError(w, http.StatusBadRequest, "bad_request", cerr.Error())
			return
		} else if key != "" {
			input.Traits = &canon
			updateCollapsed = []string{key}
		}
		// TASK-4920: an app companion cannot become the playbook kind, which
		// would put an app's collection on the session-start path. The
		// holder is checked in any install state: an orphaned companion is
		// one a reinstall adopts.
		if t, perr := models.ParseCollectionTraits(*input.Traits); perr == nil && t.ArtifactKind != nil && t.ArtifactKind.Kind == "playbook" {
			owners, oerr := s.store.CollectionSlugOwners(workspaceID, []string{coll.Slug})
			if oerr != nil {
				writeInternalError(w, oerr)
				return
			}
			if owners[coll.Slug].InstallID != "" {
				writeError(w, http.StatusConflict, "conflict", fmt.Sprintf("collection %q belongs to an app; an app companion collection cannot declare artifact_kind \"playbook\"", coll.Slug))
				return
			}
		}
		if err := s.checkTraitConflicts(workspaceID, *input.Traits, coll.ID); err != nil {
			writeError(w, http.StatusConflict, "conflict", err.Error())
			return
		}
	}

	// BUG-2265: validate the optimistic-concurrency token's format at the
	// boundary so a malformed value is a clean 400 rather than surfacing from
	// the store as a generic 500. The store re-parses (guaranteed to succeed)
	// and does the actual under-lock comparison. Mirrors handlers_items.go's
	// handleUpdateItem boundary check.
	if input.ExpectedUpdatedAt != "" {
		if _, perr := time.Parse(time.RFC3339, input.ExpectedUpdatedAt); perr != nil {
			writeError(w, http.StatusBadRequest, "bad_request",
				"expected_updated_at must be an RFC3339 timestamp")
			return
		}
	}

	// TASK-2188: the schemas before and after, kept for the orphan report
	// on the response.
	var prevSchemaForOrphans, nextSchemaForOrphans models.CollectionSchema
	if input.Schema != nil {
		var schema models.CollectionSchema
		if err := json.Unmarshal([]byte(*input.Schema), &schema); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "Invalid schema JSON")
			return
		}
		// prevSchema is best-effort: a parse failure on the collection's
		// existing (already-stored) schema falls back to the zero value,
		// which grandfathers nothing — the newer/incoming schema is then
		// held to the stricter no-grandfathering rule rather than risking
		// a false grandfather off of unparsable state.
		var prevSchema models.CollectionSchema
		_ = json.Unmarshal([]byte(coll.Schema), &prevSchema)
		if err := validateNoReservedFieldKeys(schema, &prevSchema); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		if err := models.ValidateAbandonedOptions(schema); err != nil {
			writeError(w, http.StatusBadRequest, "validation_error", err.Error())
			return
		}
		if err := models.ValidateAwaitsHumanOptions(schema); err != nil {
			writeError(w, http.StatusBadRequest, "validation_error", err.Error())
			return
		}
		// TASK-3539: a repeated or empty field key or option, named.
		if err := models.ValidateSchemaKeysAndOptions(schema); err != nil {
			writeError(w, http.StatusBadRequest, "validation_error", err.Error())
			return
		}
		prevSchemaForOrphans, nextSchemaForOrphans = prevSchema, schema
	}

	// Field-value migrations (select-option renames) are applied ATOMICALLY
	// inside UpdateCollection's transaction (BUG-2265) — a migration
	// failure rolls back the schema change AND the concurrency-token advance,
	// so nothing is committed and the caller's retry works cleanly. Leave them
	// on the input rather than extracting + running them as a separate,
	// non-atomic write.
	// items_changed is set from whether a field MIGRATION WAS REQUESTED, NOT
	// how many rows actually changed: an item-grant
	// subscriber receives this flag, so keying it off the affected-row count
	// would let a subscriber whose OWN items were unaffected infer that HIDDEN
	// items matched the migrated value — an info leak. "Migration requested"
	// leaks nothing about hidden item values. Captured before the store call
	// (input is passed by value, but read it here for clarity).
	migrationRequested := len(input.Migrations) > 0

	updated, err := s.store.UpdateCollection(coll.ID, input)
	if err != nil {
		// BUG-2265: an optimistic-concurrency loss → structured 409, same
		// wire shape as the item path, BEFORE the generic internal-error path.
		if conflict, ok := asCollectionUpdateConflictError(err); ok {
			writeCollectionUpdateConflictError(w, coll.Slug, conflict)
			return
		}
		// A unique violation reaching here is a RACE past checkTraitConflicts
		// and the slug pre-check — that gate reads then writes without holding
		// a lock across both, which is why TASK-2710 made the constraint the
		// real guarantee. This path recognised NEITHER driver's text and
		// answered 500; it now matches create.
		if isUniqueViolation(err) {
			writeError(w, http.StatusConflict, "conflict", uniqueCollectionConflictMessage(err))
			return
		}
		// Same arm as create, and this is the door BUG-2951 was measured on:
		// `pad collection update docs --prefix "ab1"` answered "An internal
		// error occurred" while the store had composed the rule and an example.
		if v, ok := store.AsValidationError(err); ok {
			writeError(w, http.StatusBadRequest, "bad_request", v.Reason)
			return
		}
		// BUG-3976: a typed tracks_work / awaits_human member over STORED
		// settings that are not an object (a hand edit, an old row). The
		// caller's input is fine but the write cannot be done; a full
		// settings write repairs the row.
		if errors.Is(err, models.ErrSettingsNotObject) {
			writeError(w, http.StatusBadRequest, "validation_error", err.Error())
			return
		}
		writeInternalError(w, err)
		return
	}
	if updated == nil {
		writeError(w, http.StatusNotFound, "not_found", "Collection not found")
		return
	}

	// BUG-2265 (part 3): broadcast a collection.updated event so sibling
	// ItemDetails / collection pages in this workspace refresh their own
	// independent Collection snapshot proactively — shrinking the window in
	// which another client would send a stale expected_updated_at and 409.
	// Published AFTER the fully-atomic update+migration committed, so a failed
	// migration (which rolled everything back) does NOT emit a spurious refresh.
	//
	// ALWAYS routed by the OLD slug (coll.Slug) — the slug sibling tabs still
	// address. On a rename the event carries the NEW slug so those tabs can
	// re-target instead of silently hitting the dead old slug on their next
	// action. No actor/source: an item-grant subscriber receives
	// this event, so it must not leak the owner's identity/source.
	//
	// items_changed: a requested field migration mutates
	// item `fields` JSON and advances item `seq`. Rather than a SEPARATE
	// items_bulk_updated event (which carries op/count for items an item-grant
	// subscriber can't see, and isn't rename-routed), fold a SANITIZED bool onto
	// this already item-grant-delivered, old-slug-routed event. The client
	// triggers a /items-changes deltaSync (server-filtered to the caller's
	// grants) + refetches an open item, so open views reconcile the migrated
	// field JSON — closing the clobber where a stale full-fields item update
	// would UNDO the migration.
	//
	// The event carries the STABLE collection ID: slugs are
	// mutable and reusable, and events replay, so a stale rename event could
	// otherwise pass a subscriber's slug-based match for a DIFFERENT collection
	// now owning the old slug. Clients match by collection_id, not slug (the
	// slug(s) stay only for the rename-navigation URL).
	newSlug := ""
	if updated.Slug != coll.Slug {
		newSlug = updated.Slug
	}
	s.publishCollectionEvent(events.CollectionUpdated, workspaceID, updated.ID, coll.Slug, newSlug, migrationRequested)

	if len(updateCollapsed) > 0 {
		updated.Warnings = &models.CollectionWriteWarnings{CollapsedDuplicateKeys: updateCollapsed}
	}
	// TASK-2188: a schema edit that removed a field or a select option names
	// how many live items still hold what it removed. The edit is accepted
	// either way; this is so the caller (an agent above all, which has no
	// dialog to warn it) sees what it did. Read AFTER the commit, so a value
	// an option rename migrated is not reported. The caller passed the same
	// owner and full-visibility gates as the count endpoint, so the counts
	// disclose nothing it could not read. A failed scan omits the report
	// rather than failing a write that already committed.
	if input.Schema != nil {
		if orphans := s.orphanedBySchemaEdit(coll.ID, prevSchemaForOrphans, nextSchemaForOrphans); len(orphans) > 0 {
			if updated.Warnings == nil {
				updated.Warnings = &models.CollectionWriteWarnings{}
			}
			updated.Warnings.Orphaned = orphans
		}
	}
	writeJSON(w, http.StatusOK, updated)
}

// asCollectionUpdateConflictError reports whether err is (or wraps) a
// store.CollectionUpdateConflictError and returns it. Mirrors
// asUpdateConflictError for the item path (BUG-2265).
func asCollectionUpdateConflictError(err error) (*store.CollectionUpdateConflictError, bool) {
	var conflict *store.CollectionUpdateConflictError
	if errors.As(err, &conflict) {
		return conflict, true
	}
	return nil, false
}

// writeCollectionUpdateConflictError emits the shared update_conflict envelope
// (HTTP 409) for a collection optimistic-concurrency loss. `ref` is the
// collection slug. Reuses writeUpdateConflictEnvelope so the wire shape is
// byte-for-byte identical to the item path's 409 (BUG-2265).
func writeCollectionUpdateConflictError(w http.ResponseWriter, ref string, conflict *store.CollectionUpdateConflictError) {
	writeUpdateConflictEnvelope(w, ref, conflict.ExpectedUpdatedAt, conflict.ActualUpdatedAt)
}

// publishCollectionEvent publishes a real-time collection-level change
// (BUG-2265). collectionID is the STABLE identity clients match on; Collection
// carries the (old) slug so the SSE visibility filter routes it to workspace
// clients who can see the collection; newSlug is set only on a rename;
// itemsChanged is set when a field migration was requested (a SANITIZED
// reconcile bool). Deliberately SANITIZED — no Actor / ActorName / Source, no
// per-item data — because this event is delivered to item-grant subscribers,
// who must not learn the owner's identity/source or
// anything about items they can't see. Clients only need the
// slug(s) + itemsChanged to refresh their snapshot / re-target / reconcile.
func (s *Server) publishCollectionEvent(eventType, workspaceID, collectionID, collectionSlug, newSlug string, itemsChanged bool) {
	if s.events == nil {
		return
	}
	s.publishActivityEvent(events.Event{
		Type:         eventType,
		WorkspaceID:  workspaceID,
		CollectionID: collectionID,
		Collection:   collectionSlug,
		NewSlug:      newSlug,
		ItemsChanged: itemsChanged,
	})
}

func (s *Server) handleDeleteCollection(w http.ResponseWriter, r *http.Request) {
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

	// Optimistic-concurrency token (BUG-2265): a caller that
	// resolved the collection by stable id passes the updated_at it read so the
	// delete 409s if a concurrent RENAME re-owned this slug with a DIFFERENT
	// collection (or the collection changed) — never archiving the wrong one.
	// Validated at the boundary (clean 400 on a malformed value).
	expectedUpdatedAt := r.URL.Query().Get("expected_updated_at")
	if expectedUpdatedAt != "" {
		if _, perr := time.Parse(time.RFC3339, expectedUpdatedAt); perr != nil {
			writeError(w, http.StatusBadRequest, "bad_request",
				"expected_updated_at must be an RFC3339 timestamp")
			return
		}
	}

	before := s.collectionGrantReach(workspaceID, coll.ID)
	if err := s.store.DeleteCollection(coll.ID, expectedUpdatedAt); err != nil {
		if conflict, ok := asCollectionUpdateConflictError(err); ok {
			writeCollectionUpdateConflictError(w, coll.Slug, conflict)
			return
		}
		if err == sql.ErrNoRows {
			writeError(w, http.StatusNotFound, "not_found", "Collection not found")
			return
		}
		// Was a strings.Contains match on the store's error text (BUG-2951):
		// a reworded refusal silently became a 500, and prose matching is the
		// stopgap this unit exists to stop building on.
		//
		// It renders v.Reason rather than a wording of its own, so ONE rule
		// holds at every door: the caller sees the store's message. Keeping a
		// handler-side sentence here would have been wrong for a second
		// reason — DeleteCollection can also refuse a malformed
		// expected_updated_at, and a fixed string would have answered that
		// refusal with the default-collection message. The store's Reason
		// carries the caller-facing wording, so the text is unchanged.
		if v, ok := store.AsValidationError(err); ok {
			writeError(w, http.StatusBadRequest, "bad_request", v.Reason)
			return
		}
		writeInternalError(w, err)
		return
	}
	// TASK-3365: the collection's grants stop applying and its items leave
	// every view, so connections on this workspace re-check now.
	s.invalidateWorkspaceAccess(coll.WorkspaceID)
	s.publishReachChanges(r, workspaceID, before)

	w.WriteHeader(http.StatusNoContent)
}

// isUniqueViolation recognises a unique-index violation from EITHER driver.
//
// The collection handlers used to check only SQLite's "UNIQUE constraint", so
// the identical race answered 409 on SQLite and 500 on Postgres — and the
// update path checked neither. Every item handler already tests both strings;
// this is that test, named, so the next handler needing it does not invent a
// third spelling.
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint") || strings.Contains(msg, "duplicate key")
}

// uniqueCollectionConflictMessage distinguishes the indexes a collection write
// can violate, because "a collection with this name already exists" is
// actively misleading for a TASK-2710 trait conflict: the NAME is fine, the
// DECLARATION is taken, and a user told to rename would rename forever.
func uniqueCollectionConflictMessage(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "idx_collections_artifact_kind_per_workspace"):
		return "Another collection in this workspace already declares this artifact kind"
	case strings.Contains(msg, "idx_collections_invocation_field_per_workspace"):
		return "Another collection in this workspace already handles invocation routing"
	case strings.Contains(msg, "collections"):
		// Names the collections table or its slug constraint
		// (collections_workspace_id_slug_key on Postgres, "UNIQUE constraint
		// failed: collections.workspace_id, collections.slug" on SQLite).
		return "A collection with this name already exists"
	default:
		// Reached because a collection UPDATE can migrate ITEM field values,
		// and an item-level unique index can fail there — invocation_slug is
		// the live example. Telling that caller their collection NAME is taken
		// sends them to rename something that is not the problem, so the
		// message stays honest about what it does not know.
		return "This change conflicts with an existing unique value"
	}
}

// handleListArchivedCollections answers GET /workspaces/{ws}/archived-collections
// (TASK-2189): the workspace's archived collections with their item counts.
// Owner-only, like the archive it lists.
func (s *Server) handleListArchivedCollections(w http.ResponseWriter, r *http.Request) {
	if !requireMinRole(w, r, "owner") {
		return
	}
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}
	list, err := s.store.ListArchivedCollections(workspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	// The live list's visibility rule (a restricted owner sees only the
	// collections granted to them), so this is not a door onto hidden ones.
	visibleIDs, err := s.visibleCollectionIDs(r, workspaceID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if visibleIDs != nil {
		kept := list[:0]
		for _, a := range list {
			if isCollectionVisible(a.ID, visibleIDs) {
				kept = append(kept, a)
			}
		}
		list = kept
	}
	writeJSON(w, http.StatusOK, list)
}

// handleRestoreCollection answers POST
// /workspaces/{ws}/archived-collections/{collRef}/restore (TASK-2189), by id or
// slug: it
// un-archives the collection, and its items come back with it, since the
// archive never deleted them. 404 for an id that is not an archived collection
// of this workspace. Owner-only, like the archive it reverses.
func (s *Server) handleRestoreCollection(w http.ResponseWriter, r *http.Request) {
	if !requireMinRole(w, r, "owner") {
		return
	}
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}
	const notArchived = "No archived collection with that slug or id in this workspace"
	id, err := s.store.ResolveArchivedCollection(workspaceID, chi.URLParam(r, "collRef"))
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", notArchived)
		return
	}
	if err != nil {
		writeInternalError(w, err)
		return
	}
	// The archive's own visibility rule: a collection the caller could not
	// archive (hidden from a restricted owner) is not theirs to restore, and
	// answers the same 404 as one that does not exist.
	visible, err := s.checkCollectionFullyVisible(r, workspaceID, id)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if !visible {
		writeError(w, http.StatusNotFound, "not_found", notArchived)
		return
	}
	before := s.collectionGrantReach(workspaceID, id)
	coll, err := s.store.RestoreCollection(workspaceID, id)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", notArchived)
		return
	}
	if err != nil {
		writeInternalError(w, err)
		return
	}
	// The archive's own side effect, reversed: the collection's grants apply
	// again and its items re-enter views, so connections re-check (TASK-3365).
	// The event tells open clients to refetch collections; the item-sync
	// epoch fingerprints the live collection set, so delta clients resync and
	// receive the restored items (BUG-3428).
	s.invalidateWorkspaceAccess(workspaceID)
	s.publishReachChanges(r, workspaceID, before)
	s.publishCollectionEvent(events.CollectionUpdated, workspaceID, coll.ID, coll.Slug, "", true)
	writeJSON(w, http.StatusOK, coll)
}

// orphanedBySchemaEdit is the TASK-2188 report for one committed schema edit.
// It scans only when the edit removed something, so an ordinary edit costs no
// item read.
func (s *Server) orphanedBySchemaEdit(collectionID string, prev, next models.CollectionSchema) []models.OrphanedValue {
	if !store.SchemaEditRemoves(prev, next) {
		return nil
	}
	usage, err := s.store.CollectionFieldUsage(collectionID)
	if err != nil {
		slog.Warn("collection update: orphan report skipped", "collection_id", collectionID, "error", err)
		return nil
	}
	return store.OrphanedBySchemaEdit(prev, next, usage)
}

// handleCollectionFieldUsage answers how many live items hold a value per
// field key, and per string value (TASK-2188): the counts a schema editor
// shows before removing a field or an option. Owner-only and
// full-visibility, the gates of the PATCH it informs, so a caller who cannot
// edit the schema learns nothing about items it may not see.
func (s *Server) handleCollectionFieldUsage(w http.ResponseWriter, r *http.Request) {
	if !requireMinRole(w, r, "owner") {
		return
	}
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}
	coll, err := s.store.GetCollectionBySlug(workspaceID, chi.URLParam(r, "collSlug"))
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
	usage, err := s.store.CollectionFieldUsage(coll.ID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, usage)
}
