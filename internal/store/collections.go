package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/PerpetualSoftware/pad/internal/artifact"
	"github.com/PerpetualSoftware/pad/internal/collections"
	"github.com/PerpetualSoftware/pad/internal/models"
)

// CollectionUpdateConflictError is returned by UpdateCollection when the
// caller supplied CollectionUpdate.ExpectedUpdatedAt and it no longer matches
// the collection's current updated_at — another writer changed the row first
// (BUG-2265, optimistic concurrency; mirrors items.go's UpdateConflictError
// for the item path from IDEA-1480/TASK-2022). The check runs under the same
// workspace write lock as the mutation, so a matching timestamp is a genuine
// guarantee that nothing slipped in between. The handler maps this to the same
// pad-structured-error/v1 conflict envelope (HTTP 409, code "update_conflict")
// the item path emits.
type CollectionUpdateConflictError struct {
	CollectionID      string
	ExpectedUpdatedAt string
	ActualUpdatedAt   time.Time
}

func (e *CollectionUpdateConflictError) Error() string {
	return fmt.Sprintf(
		"collection %s was modified by another writer (expected updated_at %s, actual %s)",
		e.CollectionID, e.ExpectedUpdatedAt, e.ActualUpdatedAt.UTC().Format(time.RFC3339),
	)
}

func (s *Store) CreateCollection(workspaceID string, input models.CollectionCreate) (*models.Collection, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	id, err := s.createCollectionTx(tx, workspaceID, input, "")
	if err != nil {
		return nil, err
	}
	// Read back INSIDE the transaction, before the commit (TASK-3406, the
	// BUG-3405 shape): a deletion landing after the commit (an account
	// deletion, a revoke, a cascade) cannot turn a successful write into
	// a nil result.
	out, err := s.GetCollectionQ(tx, id)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit collection create: %w", err)
	}
	afterCommitReadback("collection", id)
	return out, nil
}

// createCollectionTx is CreateCollection on the caller's transaction, so the
// app installer creates companion collections in its one provisioning
// transaction (TASK-3397, U8b). viaApp stamps collections.via_app with the
// creating install; "" leaves it NULL. It returns the new collection's id.
func (s *Store) createCollectionTx(tx *sql.Tx, workspaceID string, input models.CollectionCreate, viaApp string) (string, error) {
	id := newID()
	ts := now()

	schema := input.Schema
	if schema == "" {
		schema = `{"fields":[]}`
	}
	if err := models.CheckSettingsObject(input.Settings); err != nil {
		return "", err
	}
	settings := input.Settings
	if settings == "" {
		settings = "{}"
	}
	// A new collection says whether it tracks work (PLAN-3535): the creator's
	// value if given, else system collections are reference and others are
	// work iff their done field can finish.
	if input.TracksWork != nil {
		set, err := models.SetTracksWork(settings, *input.TracksWork)
		if err != nil {
			return "", err
		}
		settings = set
	}
	settings = models.WithTracksWorkDefault(settings, schema, input.IsSystem)
	if input.AwaitsHuman != nil {
		set, err := models.SetAwaitsHuman(settings, *input.AwaitsHuman)
		if err != nil {
			return "", err
		}
		settings = set
	}
	// Traits default to "{}" (declares nothing), which is correct for every
	// ordinary collection — kernel traits are opt-in and absence is never an
	// error. The column is NOT NULL, so the empty case must be a real object.
	traits := input.Traits
	if strings.TrimSpace(traits) == "" {
		traits = "{}"
	}
	icon := input.Icon
	description := input.Description

	prefix := input.Prefix
	if prefix != "" {
		// AN EXPLICIT PREFIX IS VALIDATED (BUG-2943). The caller typed this
		// one, so a refusal is actionable — unlike the derived path, where
		// nobody chose the characters. Without this the door that mints most
		// collections was the only one enforcing the grammar, and
		// `--prefix "AB!"` still produced items whose printed issue ID no
		// surface could resolve.
		if !collections.IsValidPrefix(prefix) {
			return "", invalidf("invalid prefix %q: a collection prefix must start with an uppercase letter and contain only uppercase letters or digits (e.g. TASK, AB1)", prefix)
		}
	} else {
		prefix = collections.DerivePrefix(input.Name)
	}
	if prefix == "" {
		prefix = "ITEM"
	}

	baseSlug := input.Slug
	if baseSlug == "" {
		baseSlug = slugify(input.Name)
	}
	if baseSlug == "" {
		baseSlug = "collection"
	}
	// Avoid slugs that collide with workspace-level UI routes
	if isReservedCollectionSlug(baseSlug) {
		baseSlug = baseSlug + "-collection"
	}

	// LOCK ORDER: workspace advisory lock FIRST, then the INSERT (whose only
	// row lock is the FK key-share on the workspaces row). That is the same
	// first step item-create (tryCreateItem) and rename (UpdateCollection)
	// take, so this path adds no new edge to the ordering those two already
	// keep. No collection row is locked here — a create has none of its own
	// yet — which is exactly why the lock is needed (BUG-2875): a rename's
	// relation-repoint scan holds every EXISTING sibling row FOR UPDATE, and a
	// row that does not exist yet cannot be held. Without this lock a create
	// naming the old slug lands between that scan and the rename's commit,
	// invisible to the scan and unrepointed. With it the create queues behind
	// the rename, so whatever validates its relation targets (TASK-2878) sees
	// committed state rather than a snapshot from before the rename.
	//
	// The slug is allocated UNDER the same lock, in the same transaction as
	// the INSERT, exactly as createItemTx does (IDEA-2874's create-side half):
	// the collision scan is serialized against every other collection slug
	// writer in the workspace, so two creates (or a create racing a rename)
	// deriving the same base get `x` and `x-2` rather than one of them
	// failing on the UNIQUE index. On SQLite both the lock and the ordering
	// come free from the single BEGIN IMMEDIATE write lock; the advisory lock
	// is a no-op there.
	if err := s.acquireWorkspaceSeqLock(tx, workspaceID); err != nil {
		return "", err
	}

	slug, err := s.uniqueSlugQ(tx, "collections", "workspace_id", workspaceID, baseSlug)
	if err != nil {
		return "", fmt.Errorf("unique slug: %w", err)
	}
	// An app's companion collection keeps exactly the slug it declared: the
	// manifest, its artifacts and the app's own calls address it by that slug,
	// so a de-collided `x-2` would be a collection nobody can name. The
	// installer checks the slug is free under this same lock first; this
	// refuses rather than diverging if that check and this scan ever disagree.
	// Compared with the slug the app DECLARED, not baseSlug: a reserved slug
	// is rewritten to `<slug>-collection` above, which is just as unaddressable
	// to the app as a de-collided one.
	if viaApp != "" && slug != input.Slug {
		return "", fmt.Errorf("%w: collection slug %q is not available", ErrAppCollectionSlugTaken, input.Slug)
	}

	// A new collection goes after the workspace's last live one. Read under the
	// same lock, so two creates cannot take the same position (BUG-5295).
	// An update accepts any position, so the next one is clamped like an item's.
	var lastSortOrder int
	if err := tx.QueryRow(s.q(`
		SELECT COALESCE(MAX(sort_order), -1) FROM collections
		WHERE workspace_id = ? AND deleted_at IS NULL
	`), workspaceID).Scan(&lastSortOrder); err != nil {
		return "", fmt.Errorf("last collection sort_order: %w", err)
	}

	var via any
	if viaApp != "" {
		via = viaApp
	}
	_, err = tx.Exec(s.q(`
		INSERT INTO collections (id, workspace_id, name, slug, prefix, icon, description, schema, settings, traits, sort_order, is_default, is_system, via_app, source, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`), id, workspaceID, input.Name, slug, prefix, icon, description, schema, settings, traits, bottomSortOrder(lastSortOrder), s.dialect.BoolToInt(input.IsDefault), s.dialect.BoolToInt(input.IsSystem), via, input.Source, ts, ts)
	if err != nil {
		return "", fmt.Errorf("insert collection: %w", err)
	}
	return id, nil
}

// collectionColumns is the ONE full-row projection of the collections table.
// Every accessor that hydrates a COMPLETE models.Collection from a single row
// selects exactly this list, in this order, and scans it through
// scanCollectionRow — so adding a stored column to those accessors is a single
// edit rather than a hunt for copies that silently drift apart (TASK-2368).
//
// SCOPE: the single-row accessors — GetCollection, GetCollectionAnyState, and
// the transactional getCollectionInWorkspaceTx. ListCollections is
// deliberately NOT folded in and remains a separate projection: it is an
// aggregate multi-row query with table-aliased columns, a trailing
// COUNT(i.id), and no deleted_at (its WHERE already excludes deleted rows).
// Sharing a list across those shapes would need a second, count-aware scanner
// and would reshape a hot aggregate for no correctness gain.
//
// SO IF YOU ARE ADDING A STORED COLLECTION COLUMN, this list is one of four
// edits, not the only one. The others are ListCollections (above), and
// ExportWorkspace / ImportWorkspace in export.go, which carry their own
// projection over models.CollectionExport — a portability format, deliberately
// not this model: it omits workspace_id because an import assigns a fresh
// workspace. It DOES carry deleted_at (BUG-2884): the export used to skip
// deleted collections while exporting their still-live items, so the bundle
// named a collection it did not contain and the importer dropped those items
// silently. A column added here but not there hydrates everywhere and still
// vanishes on export/import.
const collectionColumns = `id, workspace_id, name, slug, prefix, icon, description, schema, settings, traits, sort_order, is_default, is_system, created_at, updated_at, deleted_at`

// collectionSelect is the shared prefix each single-row accessor completes
// with its own predicate. Assembled from constants, so the full statement is
// built at COMPILE time — no per-call concatenation on GetCollection's hot
// path, and no runtime-assembled SQL fragment for s.q to rewrite.
const collectionSelect = `SELECT ` + collectionColumns + ` FROM collections WHERE `

const (
	getCollectionQuery            = collectionSelect + `id = ? AND deleted_at IS NULL`
	getCollectionAnyStateQuery    = collectionSelect + `id = ?`
	getCollectionInWorkspaceQuery = collectionSelect + `id = ? AND workspace_id = ? AND deleted_at IS NULL`
)

// scanCollectionRow reads one collection row through q and hydrates the model.
// The WHERE predicate is the only per-caller difference — scope and
// deleted-state are the callers' decisions, and for the transactional copy
// path the workspace scope is a security boundary, not a hint. Callers pass a
// full constant statement rather than a fragment, so there is no dynamic SQL
// here for a future caller to interpolate into.
//
// Parameterized over rowQueryer (the uniqueSlugQ / validateAssignmentScopeQ
// pattern from TASK-2362) so the same read runs against *sql.DB or inside a
// caller's *sql.Tx, under the locks that transaction already holds. The read
// executes on whatever q is given and never falls back to s.db, so it cannot
// escape the caller's transaction — but rowQueryer accepts both, so CHOOSING
// the wrong one is a semantic error the compiler will not catch. A caller that
// needs the read under its own locks must pass its tx; getCollectionInWorkspaceTx
// is the existing example, and its *sql.Tx signature is what enforces that at
// its call sites.
//
// s.q rewrites the placeholders for the active dialect here, so every caller
// gets that for free and none may skip it.
//
// A MISS IS NOT AN ERROR: sql.ErrNoRows returns (nil, nil), matching every
// caller's contract. Real failures are returned unwrapped so each accessor can
// apply its own distinct error prefix.
func (s *Store) scanCollectionRow(q rowQueryer, query string, args ...any) (*models.Collection, error) {
	var c models.Collection
	var createdAt, updatedAt string
	var deletedAt *string
	var isDefault bool

	err := q.QueryRow(s.q(query), args...).Scan(
		&c.ID, &c.WorkspaceID, &c.Name, &c.Slug, &c.Prefix, &c.Icon, &c.Description,
		&c.Schema, &c.Settings, &c.Traits, &c.SortOrder, &isDefault, &c.IsSystem,
		&createdAt, &updatedAt, &deletedAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	c.IsDefault = isDefault
	c.CreatedAt = parseTime(createdAt)
	c.UpdatedAt = parseTime(updatedAt)
	c.DeletedAt = parseTimePtr(deletedAt)
	return &c, nil
}

func (s *Store) GetCollection(id string) (*models.Collection, error) {
	return s.getCollectionQ(s.db, id)
}

// getCollectionQ is GetCollection against a caller-supplied executor, so an
// in-transaction caller reads through its own transaction instead of asking
// the pool for a second connection while holding the first (BUG-2778).
// GetCollectionQ is the exported getCollectionQ: the app installer's
// normalization runs on the provisioning transaction (TASK-3397, U8b).
func (s *Store) GetCollectionQ(q Queryer, id string) (*models.Collection, error) {
	return s.getCollectionQ(q, id)
}

func (s *Store) getCollectionQ(q Queryer, id string) (*models.Collection, error) {
	c, err := s.scanCollectionRow(q, getCollectionQuery, id)
	if err != nil {
		return nil, fmt.Errorf("get collection: %w", err)
	}
	return c, nil
}

// GetCollectionAnyState is GetCollection without the
// `deleted_at IS NULL` filter — used by the open-children guard
// (IDEA-1494 R3 P3) so a child still attached to a soft-deleted
// collection is evaluated against ITS collection's actual done-field
// schema instead of falling back to the default `status` terminal
// list (which would mis-classify children of custom-done-field
// collections as non-terminal and produce false blockers).
//
// Mirrors the inclusion rule baked into childrenDoneFiltersForParent /
// doneFiltersForWorkspace, both of which already include soft-deleted
// collections for exactly this reason.
func (s *Store) GetCollectionAnyState(id string) (*models.Collection, error) {
	return s.getCollectionAnyStateQ(s.db, id)
}

// GetCollectionAnyStateTx is GetCollectionAnyState through an OPEN
// TRANSACTION. Exported for the open-children guard, which runs inside the
// item-update transaction and must not ask the pool for a second connection
// while that transaction holds the first (BUG-2778).
func (s *Store) GetCollectionAnyStateTx(tx *sql.Tx, id string) (*models.Collection, error) {
	return s.getCollectionAnyStateQ(tx, id)
}

// getCollectionAnyStateQ is GetCollectionAnyState against a caller-supplied
// executor.
func (s *Store) getCollectionAnyStateQ(q Queryer, id string) (*models.Collection, error) {
	c, err := s.scanCollectionRow(q, getCollectionAnyStateQuery, id)
	if err != nil {
		return nil, fmt.Errorf("get collection (any state): %w", err)
	}
	return c, nil
}

// ArchivedCollectionClaimsSlug reports whether a SOFT-DELETED collection in
// the workspace holds this exact slug.
//
// Exists so slug ALIAS resolution can refuse to fall through to a different
// collection when the caller's exact name is taken by an archived one
// (BUG-2578). It answers a boolean rather than returning the row on purpose:
// an archived collection is never a valid target, it only blocks the name.
func (s *Store) ArchivedCollectionClaimsSlug(workspaceID, slug string) (bool, error) {
	var n int
	err := s.db.QueryRow(s.q(`
		SELECT COUNT(*) FROM collections
		WHERE workspace_id = ? AND slug = ? AND deleted_at IS NOT NULL
	`), workspaceID, slug).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("archived collection claims slug: %w", err)
	}
	return n > 0, nil
}

func (s *Store) GetCollectionBySlug(workspaceID, slug string) (*models.Collection, error) {
	var id string
	err := s.db.QueryRow(s.q(`
		SELECT id FROM collections
		WHERE workspace_id = ? AND slug = ? AND deleted_at IS NULL
	`), workspaceID, slug).Scan(&id)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get collection by slug: %w", err)
	}
	return s.GetCollection(id)
}

// ListCollectionsMinimal returns collection rows populated with just the
// fields needed for done-detection context and slug lookups: ID, Slug,
// Schema, Settings, IsSystem (the dashboard's ready fallback keeps system
// collections out, BUG-3453). Skips the per-collection COUNT queries that
// ListCollections runs, which matters on hot paths that only need those
// fields (e.g. handlers that build a ctxMap for isItemDone or an ID→slug
// map). Includes soft-deleted collections so items still attached to them
// can be evaluated.
func (s *Store) ListCollectionsMinimal(workspaceID string) ([]models.Collection, error) {
	rows, err := s.db.Query(
		s.q(`SELECT id, slug, schema, settings, is_system FROM collections WHERE workspace_id = ?`),
		workspaceID,
	)
	if err != nil {
		return nil, fmt.Errorf("list collections minimal: %w", err)
	}
	defer rows.Close()
	var result []models.Collection
	for rows.Next() {
		var c models.Collection
		if err := rows.Scan(&c.ID, &c.Slug, &c.Schema, &c.Settings, &c.IsSystem); err != nil {
			return nil, fmt.Errorf("scan collection minimal: %w", err)
		}
		result = append(result, c)
	}
	return result, rows.Err()
}

// ListTraitedCollections returns every live collection in the workspace paired
// with its parsed kernel traits (SPEC-5). This is the lookup that replaced
// slug literals: a consumer asks which collection DECLARES a behavior rather
// than naming "conventions" or "playbooks", so the behavior survives a rename
// ([[BUG-2702]]).
//
// A collection whose traits blob fails to parse is returned with EMPTY traits
// rather than failing the whole call. One malformed declaration must not take
// down bootstrap, export, or seeding for the entire workspace — it degrades to
// "this collection declares nothing", which is the same as the pre-trait
// behavior for any collection that isn't conventions or playbooks. Declarations
// are validated on the way IN (create/update/seed), so a stored blob that
// doesn't parse means something wrote around those gates. TASK-2657.
// LiveCollectionIDs returns the IDs of the workspace's collections that are
// not soft-deleted. The access epoch fingerprints this set (BUG-3428 phase 2),
// so deleting, restoring or creating a collection tells a warm client to
// resync.
func (s *Store) LiveCollectionIDs(workspaceID string) ([]string, error) {
	return s.LiveCollectionIDsQ(s.db, workspaceID)
}

// LiveCollectionIDsQ is LiveCollectionIDs parameterized over its executor
// (see Queryer).
func (s *Store) LiveCollectionIDsQ(q Queryer, workspaceID string) ([]string, error) {
	rows, err := q.Query(s.q(`SELECT id FROM collections WHERE workspace_id = ? AND deleted_at IS NULL`), workspaceID)
	if err != nil {
		return nil, fmt.Errorf("live collection ids: %w", err)
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) ListTraitedCollections(workspaceID string) ([]collections.TraitedCollection, error) {
	return s.ListTraitedCollectionsQ(s.db, workspaceID)
}

// ListTraitedCollectionsQ is ListTraitedCollections on a caller-supplied
// executor (TASK-3397, U8b: the installer's in-transaction normalization).
func (s *Store) ListTraitedCollectionsQ(q Queryer, workspaceID string) ([]collections.TraitedCollection, error) {
	rows, err := q.Query(
		s.q(`SELECT id, slug, traits FROM collections WHERE workspace_id = ? AND deleted_at IS NULL ORDER BY sort_order ASC, created_at ASC, name ASC, slug ASC`),
		workspaceID,
	)
	if err != nil {
		return nil, fmt.Errorf("list traited collections: %w", err)
	}
	defer rows.Close()
	var out []collections.TraitedCollection
	for rows.Next() {
		var id, slug, raw string
		if err := rows.Scan(&id, &slug, &raw); err != nil {
			return nil, fmt.Errorf("scan traited collection: %w", err)
		}
		traits, perr := models.ParseCollectionTraits(raw)
		if perr != nil {
			traits = models.CollectionTraits{}
		}
		out = append(out, collections.TraitedCollection{ID: id, Slug: slug, Traits: traits})
	}
	return out, rows.Err()
}

// ListLiveCollections returns the workspace's live collections in the same
// order and with the same columns as ListCollections, but leaves ItemCount and
// ActiveItemCount at zero: it is one query, where ListCollections adds an
// aggregate over the items and one count per collection. Use it wherever the
// counts are not read. ListCollectionsMinimal is the variant that also returns
// soft-deleted collections.
func (s *Store) ListLiveCollections(workspaceID string) ([]models.Collection, error) {
	rows, err := s.db.Query(s.q(`
		SELECT id, workspace_id, name, slug, prefix, icon, description,
		       schema, settings, traits, sort_order, is_default, is_system, created_at, updated_at
		FROM collections
		WHERE workspace_id = ? AND deleted_at IS NULL
		ORDER BY sort_order ASC, created_at ASC, name ASC, slug ASC
	`), workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list live collections: %w", err)
	}
	defer rows.Close()

	var result []models.Collection
	for rows.Next() {
		var c models.Collection
		var createdAt, updatedAt string
		if err := rows.Scan(
			&c.ID, &c.WorkspaceID, &c.Name, &c.Slug, &c.Prefix, &c.Icon, &c.Description,
			&c.Schema, &c.Settings, &c.Traits, &c.SortOrder, &c.IsDefault, &c.IsSystem,
			&createdAt, &updatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan live collection: %w", err)
		}
		c.CreatedAt = parseTime(createdAt)
		c.UpdatedAt = parseTime(updatedAt)
		result = append(result, c)
	}
	return result, rows.Err()
}

func (s *Store) ListCollections(workspaceID string) ([]models.Collection, error) {
	return s.ListCollectionsQ(s.db, workspaceID)
}

// ListCollectionsQ is ListCollections on a caller-supplied executor, so it can
// read inside a snapshot transaction (BUG-3659: the account export reads a
// workspace's collections and items from one snapshot).
func (s *Store) ListCollectionsQ(q Queryer, workspaceID string) ([]models.Collection, error) {
	rows, err := q.Query(s.q(`
		SELECT c.id, c.workspace_id, c.name, c.slug, c.prefix, c.icon, c.description,
		       c.schema, c.settings, c.traits, c.sort_order, c.is_default, c.is_system, c.created_at, c.updated_at,
		       COUNT(i.id) as item_count
		FROM collections c
		LEFT JOIN items i ON i.collection_id = c.id AND i.deleted_at IS NULL
		WHERE c.workspace_id = ? AND c.deleted_at IS NULL
		GROUP BY c.id
		ORDER BY c.sort_order ASC, c.created_at ASC, c.name ASC, c.slug ASC
	`), workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list collections: %w", err)
	}
	defer rows.Close()

	var result []models.Collection
	for rows.Next() {
		var c models.Collection
		var createdAt, updatedAt string
		var isDefault bool
		if err := rows.Scan(
			&c.ID, &c.WorkspaceID, &c.Name, &c.Slug, &c.Prefix, &c.Icon, &c.Description,
			&c.Schema, &c.Settings, &c.Traits, &c.SortOrder, &isDefault, &c.IsSystem,
			&createdAt, &updatedAt, &c.ItemCount,
		); err != nil {
			return nil, err
		}
		c.IsDefault = isDefault
		c.CreatedAt = parseTime(createdAt)
		c.UpdatedAt = parseTime(updatedAt)
		result = append(result, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Compute active_item_count per collection using that collection's own
	// done-field + terminal options from its schema + settings (not the
	// global default list, and not hardcoded to `status`). See TASK-604:
	// collections whose board is grouped by e.g. `resolution` have
	// done-detection follow that field naturally.
	for idx := range result {
		c := &result[idx]
		var schema models.CollectionSchema
		if err := models.UnmarshalItemFieldSchema([]byte(c.Schema), &schema); err != nil {
			schema = models.CollectionSchema{}
		}
		var settings models.CollectionSettings
		if c.Settings != "" {
			_ = json.Unmarshal([]byte(c.Settings), &settings)
		}
		doneKey, termPlaceholders, termArgs := models.TerminalPlaceholdersForDoneField(schema, settings)
		jsonExtractDone := s.dialect.LowerText(fmt.Sprintf("COALESCE(%s, '')", s.dialect.JSONFieldText("i.fields", doneKey)))
		args := append([]any{c.ID}, termArgs...)
		err := q.QueryRow(s.q(fmt.Sprintf(`
			SELECT COUNT(*) FROM items i
			WHERE i.collection_id = ? AND i.deleted_at IS NULL
			AND %s NOT IN (%s)
		`, jsonExtractDone, termPlaceholders)), args...).Scan(&c.ActiveItemCount)
		if err != nil {
			return nil, fmt.Errorf("count active items for collection %s: %w", c.Slug, err)
		}
	}

	return result, nil
}

// applyCollectionSettingFlags merges an update's dedicated setting flags
// (tracks_work, awaits_human) into settings, leaving every other key as is.
func applyCollectionSettingFlags(settings string, input models.CollectionUpdate) (string, error) {
	if input.TracksWork != nil {
		set, err := models.SetTracksWork(settings, *input.TracksWork)
		if err != nil {
			return "", err
		}
		settings = set
	}
	if input.AwaitsHuman != nil {
		set, err := models.SetAwaitsHuman(settings, *input.AwaitsHuman)
		if err != nil {
			return "", err
		}
		settings = set
	}
	return settings, nil
}

func (s *Store) UpdateCollection(id string, input models.CollectionUpdate) (*models.Collection, error) {
	existing, err := s.GetCollection(id)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, nil
	}

	// Sub-second timestamp (BUG-2265): collections.updated_at doubles as the
	// concurrency token, so it must differ between two writes in the same
	// wall-clock second. nowNano() makes that near-certain without a schema
	// change (the column is TEXT on both dialects and never lexically compared
	// — only via time.Equal and for display).
	ts := nowNano()
	sets := []string{"updated_at = ?"}
	args := []interface{}{ts}

	// A rename re-slugifies, and the new slug is what strands relation fields
	// (BUG-2873): `models.FieldDef.Collection` holds the target's SLUG and is
	// the only pointer a relation has — there is no id beside it — so a rename
	// leaves every field aimed here pointing at a name that no longer resolves.
	//
	// Only the BASE is derived here. The unique slug is ALLOCATED inside the
	// transaction below, after the workspace lock and the row lock are held
	// (IDEA-2874): allocating on the pool up front let two renames deriving
	// the same base both scan an unlocked snapshot, both choose `gamma`, and
	// the loser fail on the UNIQUE index — on Postgres after first BLOCKING on
	// that index until the winner committed. Under the lock the second scan
	// sees the first's slug and steps to `gamma-2`, matching documents.go and
	// items.go, which have always allocated under their transactions.
	renaming := input.Name != nil
	var renameBase string
	if renaming {
		sets = append(sets, "name = ?")
		args = append(args, *input.Name)
		renameBase = slugify(*input.Name)
		if renameBase == "" {
			renameBase = "collection"
		}
		if isReservedCollectionSlug(renameBase) {
			renameBase = renameBase + "-collection"
		}
	}
	if input.Prefix != nil {
		// Same grammar as create (BUG-2943). An update is the door a user
		// reaches for to FIX a bad prefix, so it has to reject a bad
		// replacement rather than swap one unresolvable id-space for another.
		if !collections.IsValidPrefix(*input.Prefix) {
			return nil, invalidf("invalid prefix %q: a collection prefix must start with an uppercase letter and contain only uppercase letters or digits (e.g. TASK, AB1)", *input.Prefix)
		}
		sets = append(sets, "prefix = ?")
		args = append(args, *input.Prefix)
	}
	if input.Icon != nil {
		sets = append(sets, "icon = ?")
		args = append(args, *input.Icon)
	}
	if input.Description != nil {
		sets = append(sets, "description = ?")
		args = append(args, *input.Description)
	}
	if input.Schema != nil {
		sets = append(sets, "schema = ?")
		args = append(args, *input.Schema)
	}
	// Traits are updated ONLY when explicitly supplied. Every existing client
	// rebuilds schema/settings without knowing traits exist, so a nil here is
	// overwhelmingly "this caller doesn't know about traits" rather than
	// "clear them" — and treating it as a clear would silently disarm the
	// kernel behaviors a collection declares. Clearing is still reachable:
	// send an explicit "{}". TASK-2657.
	if input.Traits != nil {
		traits := strings.TrimSpace(*input.Traits)
		if traits == "" {
			traits = "{}"
		}
		sets = append(sets, "traits = ?")
		args = append(args, traits)
	}
	// Settings are computed UNDER the row lock, from the row as it stands
	// there (PLAN-3535): the tracks_work carry-over must not restore a
	// value a concurrent writer changed after the pre-transaction read.
	if input.SortOrder != nil {
		sets = append(sets, "sort_order = ?")
		args = append(args, *input.SortOrder)
	}

	// `args` is not closed with the row id here — the slug (if renaming) is
	// still to be appended under the lock below, and the statement is built
	// after that.

	// BUG-2265: collections.updated_at doubles as the optimistic-concurrency
	// token (no schema migration — it's the existing column). For that to be
	// reliable it must satisfy two invariants that a plain
	// `UPDATE ... SET updated_at = now()` doesn't, so EVERY update (guarded or
	// not) runs through one small transaction that re-reads the row and derives
	// the new timestamp atomically:
	//
	//   1. Serialized check-and-set. The re-read happens under a lock, so a
	//      concurrent writer can't slip between it and the UPDATE. SQLite gets
	//      this from the db-wide BEGIN IMMEDIATE write lock (_txlock=immediate);
	//      Postgres needs an explicit `FOR UPDATE` row lock (it rejects `FOR
	//      UPDATE` on SQLite syntactically, hence the driver gate). This also
	//      closes the tokenless-writer race the advisory lock could NOT (an
	//      advisory lock only serializes writers that also take it).
	//
	//   2. Strictly monotonic token. Sub-second nowNano() makes same-second
	//      collisions near-impossible, but a coarse platform clock (or an NTP
	//      step-back) could still return a value <= the row's current one, which
	//      would let a tokenless or racing write keep/regress the token and a
	//      stale reader clobber newer data. Guard it: when the fresh timestamp
	//      doesn't already exceed the row's current value, advance by a single
	//      NANOSECOND past it. That keeps the token strictly increasing on every
	//      writer while bounding any drift to nanoseconds — no meaningful
	//      advance-into-the-future even under sustained writes.
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// LOCK ORDER. When this update also migrates item
	// field values it locks TWO things: the workspace advisory/seq lock (for
	// the per-row seq bumps) and the collection ROW (FOR UPDATE, below). Item
	// creation locks the same pair in the order [workspace advisory lock
	// (tryCreateItem) → collection-row FK key-share lock (on INSERT)], so we
	// MUST take the workspace lock FIRST here too — grabbing the row lock first
	// would ABBA-deadlock against a concurrent item-create. Acquired on the
	// migration path and on renames (below); a plain update just takes the row
	// lock and can't deadlock. On SQLite both are no-ops under the single
	// BEGIN IMMEDIATE write lock. CreateCollection takes this same lock as ITS
	// first step (BUG-2875), so creates serialize with renames too.
	// The comment above orders the workspace lock against ONE collection row
	// lock, because until BUG-2873 nothing took more than one. Migrating relation
	// targets writes SIBLING collection rows, so two concurrent renames of
	// mutually-referencing collections would take those row locks in opposite
	// orders and ABBA-deadlock — a hazard the existing comment reads as though it
	// had already settled. Serializing renames under the workspace lock closes it
	// without inventing a second ordering rule to keep in sync with the first,
	// and it is taken BEFORE the row lock, preserving the order this comment
	// exists to protect.
	// The relation reverse index is rebuilt below whenever the SCHEMA moves,
	// and that rebuild must not interleave with item writes: an item
	// transaction that read the OLD schema can commit its own relation hook
	// after the reindex has run, leaving the index matching neither the old
	// shape nor the new one. So the same workspace lock the
	// migrations take is taken for a schema change too. Prefix updates also
	// take it to serialize departing refs with item creation and moves.
	//
	// Gated rather than unconditional, and that is a cost decision as much as
	// a correctness one: an icon or description edit changes nothing the index
	// depends on, and reindexing a 10k-item collection for it would put ~1.8s
	// on an update that has no business paying it.
	// CHANGE-SENSITIVE, not merely "a schema pointer was supplied". A client
	// that round-trips the collection and submits identical schema bytes would
	// otherwise pay the whole-collection reindex for a no-op, which is the
	// same cost the icon-edit gate above exists to avoid — and an earlier
	// version of this line claimed to test movement while only testing
	// presence.
	//
	// BUG-3407: the LOCK is taken whenever a schema is supplied,
	// not only when it looks moved. Whether it moved is decided below from
	// the schema re-read under the locks, never from the pre-transaction
	// `existing`: a concurrent update can change the row in between, and a
	// write judged a no-op against the stale read would otherwise put bytes
	// back without the lock an item write's schema compare relies on. The
	// lock is cheap; the REINDEX is what the gate saves, and it stays gated.
	if len(input.Migrations) > 0 || renaming || input.Schema != nil || input.Prefix != nil {
		if err := s.acquireWorkspaceSeqLock(tx, existing.WorkspaceID); err != nil {
			return nil, err
		}
	}

	// `slug` is re-read alongside the token, not taken from the pre-tx
	// `existing` snapshot. Two tokenless concurrent renames
	// both read the ORIGINAL slug outside the lock; the second would then
	// retarget relations from a slug the first already migrated away from,
	// missing them entirely and stranding them at an intermediate name. The
	// value under the lock is the only one that describes what the relations
	// currently point at.
	//
	// This is the READ of the old slug; the ALLOCATION of the new one follows
	// it, under the same locks (IDEA-2874, below).
	reread := "SELECT updated_at, slug, schema, settings, prefix FROM collections WHERE id = ? AND deleted_at IS NULL"
	if s.dialect.Driver() == DriverPostgres {
		reread += " FOR UPDATE"
	}
	var currentUpdatedAt string
	var lockedSlug string
	var lockedSchema string
	var lockedSettings sql.NullString
	var lockedPrefix string
	rerr := tx.QueryRow(s.q(reread), id).Scan(&currentUpdatedAt, &lockedSlug, &lockedSchema, &lockedSettings, &lockedPrefix)
	if rerr == sql.ErrNoRows {
		// Deleted between the pre-tx GetCollection and here — treat as not-found.
		return nil, nil
	}
	if rerr != nil {
		return nil, fmt.Errorf("re-read collection under lock: %w", rerr)
	}
	// Preserve every departing ref, including archived items, before the
	// prefix changes. The workspace lock excludes item creation and moves.
	if input.Prefix != nil && *input.Prefix != lockedPrefix {
		if _, err := tx.Exec(s.q(`INSERT INTO item_ref_aliases
			(workspace_id, prefix, item_number, item_id, provenance, created_at)
			SELECT workspace_id, UPPER(?), item_number, id, 'prefix_change', ?
			FROM items WHERE collection_id = ? AND workspace_id = ? AND item_number IS NOT NULL
			ON CONFLICT DO NOTHING`), lockedPrefix, ts, id, existing.WorkspaceID); err != nil {
			return nil, fmt.Errorf("record prefix change aliases: %w", err)
		}
		// DO NOTHING is idempotent only for the same owner. A reservation
		// owned by another item refuses the entire transaction.
		var conflict bool
		if err := tx.QueryRow(s.q(`SELECT EXISTS (
			SELECT 1 FROM items i JOIN item_ref_aliases a
			ON a.workspace_id = i.workspace_id AND a.prefix = UPPER(?) AND a.item_number = i.item_number
			WHERE i.collection_id = ? AND i.workspace_id = ? AND a.item_id <> i.id
		)`), lockedPrefix, id, existing.WorkspaceID).Scan(&conflict); err != nil {
			return nil, fmt.Errorf("check prefix change alias owners: %w", err)
		}
		if conflict {
			return nil, fmt.Errorf("prefix change ref alias is reserved by another item")
		}
	}
	current := parseTime(currentUpdatedAt)

	// Settings, against the row as it stands under the locks (PLAN-3535).
	if input.Settings != nil {
		if err := models.CheckSettingsObject(*input.Settings); err != nil {
			return nil, err
		}
		// The supplied settings are merged onto the stored ones (TASK-4732):
		// a key they do not mention is kept, a key sent as null is deleted,
		// and "" (the empty sentinel) changes nothing. Clients rebuild
		// settings from the keys they know, so a wholesale write would drop
		// every key another client owns, tracks_work and awaits_human
		// included. The merge always yields a JSON object, so the column
		// never receives `""` (Postgres rejects it; SQLite would store
		// invalid JSON).
		settings, err := models.MergeCollectionSettings(lockedSettings.String, *input.Settings)
		if err != nil {
			return nil, err
		}
		set, err := applyCollectionSettingFlags(settings, input)
		if err != nil {
			return nil, err
		}
		sets = append(sets, "settings = ?")
		args = append(args, set)
	} else if input.TracksWork != nil || input.AwaitsHuman != nil {
		// Only the flags: merge them into the stored settings.
		set, err := applyCollectionSettingFlags(lockedSettings.String, input)
		if err != nil {
			return nil, err
		}
		sets = append(sets, "settings = ?")
		args = append(args, set)
	}

	// Moved against the schema as it stands under the locks (see above).
	schemaMoved := input.Schema != nil && *input.Schema != lockedSchema
	reindexRelations := schemaMoved || len(input.Migrations) > 0

	// Allocate the new slug UNDER the workspace lock and this row's lock
	// (IDEA-2874). The scan runs on `tx`, not the pool — a pool read from
	// inside a lock-holding transaction needs a second connection and can
	// deadlock in the application when the pool is saturated by callers
	// waiting on the very lock this transaction holds (see
	// uniqueSlugExcluding). Serialized by the workspace lock against every
	// other rename and every create in this workspace (CreateCollection takes
	// the same lock first, BUG-2875), so the count it reads is the count that
	// will hold at commit.
	var renamedTo string
	if renaming {
		newSlug, err := s.uniqueSlugExcluding(tx, "collections", "workspace_id", existing.WorkspaceID, renameBase, id)
		if err != nil {
			return nil, fmt.Errorf("unique slug: %w", err)
		}
		sets = append(sets, "slug = ?")
		args = append(args, newSlug)
		renamedTo = newSlug
	}

	args = append(args, id)
	query := fmt.Sprintf("UPDATE collections SET %s WHERE id = ?", strings.Join(sets, ", "))

	// Optimistic-concurrency guard — only when the caller opted in by sending
	// the token it last read. Compared with time.Equal (format-agnostic).
	if input.ExpectedUpdatedAt != "" {
		expected, perr := time.Parse(time.RFC3339, input.ExpectedUpdatedAt)
		if perr != nil {
			return nil, invalidf("expected_updated_at must be an RFC3339 timestamp, got %q", input.ExpectedUpdatedAt)
		}
		if !current.Equal(expected) {
			return nil, &CollectionUpdateConflictError{
				CollectionID:      id,
				ExpectedUpdatedAt: input.ExpectedUpdatedAt,
				ActualUpdatedAt:   current,
			}
		}
	}

	// Monotonic advance (invariant 2 above). args[0] is the `updated_at = ?`
	// bind built first, so overwrite it in place. A one-nanosecond step keeps
	// the token strictly increasing without drifting meaningfully ahead of
	// wall-clock.
	if !parseTime(ts).After(current) {
		args[0] = fixedNano(current.Add(time.Nanosecond))
	}

	if _, err := tx.Exec(s.q(query), args...); err != nil {
		return nil, fmt.Errorf("update collection: %w", err)
	}

	// Apply field-value migrations (select-option renames) in the SAME tx as
	// the schema change (BUG-2265): a migration failure rolls back the
	// schema AND the concurrency-token advance, so the row is untouched and the
	// caller's retry works cleanly — no committed-schema/stale-items split and
	// no guaranteed-409. The workspace seq lock was already taken above (before
	// the row lock) to preserve the item-create lock order.
	if len(input.Migrations) > 0 {
		before := collectionShapeOf(lockedSchema, lockedSettings.String)
		after, err := s.readCollectionShapeTx(tx, id)
		if err != nil {
			return nil, err
		}
		if _, err := s.applyFieldMigrationsTx(tx, id, existing.WorkspaceID, input.Migrations, before, after); err != nil {
			return nil, fmt.Errorf("apply field migrations: %w", err)
		}
	}

	// Re-point relation fields at the new slug, in the SAME tx as the rename for
	// the same reason the field migrations are: a failure must roll the rename
	// back rather than leave committed collections pointing at a slug that no
	// longer exists.
	if renamedTo != "" && lockedSlug != renamedTo {
		if err := s.retargetRelationFieldsTx(tx, existing.WorkspaceID, lockedSlug, renamedTo, args[0]); err != nil {
			return nil, fmt.Errorf("retarget relation fields: %w", err)
		}
	}

	// Rebuild this collection's relation reverse index, LAST in the tx so it
	// sees both the new schema and any field-value migration above
	// (PLAN-2857 U5). A schema change can move which keys ARE
	// relations without touching a single item, so nothing else in this
	// transaction would repair the index — and the next per-item write never
	// comes for items nobody edits.
	//
	// Only when the schema or the field VALUES actually moved — see the
	// workspace-lock note above for why this is gated.
	if reindexRelations {
		if err := s.ReindexCollectionRelationLinks(tx, id, existing.WorkspaceID); err != nil {
			return nil, fmt.Errorf("reindex relation links: %w", err)
		}
	}

	// Read back INSIDE the transaction, before the commit (TASK-3406, the
	// BUG-3405 shape): a deletion landing after the commit (an account
	// deletion, a revoke, a cascade) cannot turn a successful write into
	// a nil result.
	out, err := s.GetCollectionQ(tx, id)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit collection update: %w", err)
	}
	afterCommitReadback("collection", id)
	return out, nil
}

// DeleteCollection soft-deletes a collection by id. When expectedUpdatedAt is
// non-empty it opts into optimistic-concurrency control (BUG-2265): the row's
// updated_at is re-read UNDER A LOCK and the delete is rejected with a
// CollectionUpdateConflictError when it no longer matches. This closes the
// archive TOCTOU where the handler resolved a collection by its (mutable) slug
// but a concurrent RENAME re-owned that slug with a DIFFERENT collection before
// the delete landed — the token mismatch 409s instead of archiving the wrong
// collection. Empty token keeps the legacy unconditional soft-delete (CLI/API
// callers that don't opt in).
func (s *Store) DeleteCollection(id string, expectedUpdatedAt string) error {
	// Check if it's a default collection
	var isDefault bool
	err := s.db.QueryRow(s.q("SELECT is_default FROM collections WHERE id = ? AND deleted_at IS NULL"), id).Scan(&isDefault)
	if err == sql.ErrNoRows {
		return sql.ErrNoRows
	}
	if err != nil {
		return fmt.Errorf("check collection: %w", err)
	}
	if isDefault {
		return invalidf("Cannot delete a default collection")
	}

	ts := now()

	if expectedUpdatedAt != "" {
		expected, perr := time.Parse(time.RFC3339, expectedUpdatedAt)
		if perr != nil {
			return invalidf("expected_updated_at must be an RFC3339 timestamp, got %q", expectedUpdatedAt)
		}
		tx, terr := s.db.Begin()
		if terr != nil {
			return terr
		}
		defer tx.Rollback()

		reread := "SELECT updated_at FROM collections WHERE id = ? AND deleted_at IS NULL"
		if s.dialect.Driver() == DriverPostgres {
			reread += " FOR UPDATE"
		}
		var currentUpdatedAt string
		rerr := tx.QueryRow(s.q(reread), id).Scan(&currentUpdatedAt)
		if rerr == sql.ErrNoRows {
			return sql.ErrNoRows
		}
		if rerr != nil {
			return fmt.Errorf("re-read collection under lock: %w", rerr)
		}
		if actual := parseTime(currentUpdatedAt); !actual.Equal(expected) {
			return &CollectionUpdateConflictError{
				CollectionID:      id,
				ExpectedUpdatedAt: expectedUpdatedAt,
				ActualUpdatedAt:   actual,
			}
		}
		if _, err := tx.Exec(s.q(`UPDATE collections SET deleted_at = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`), ts, ts, id); err != nil {
			return fmt.Errorf("delete collection: %w", err)
		}
		return tx.Commit()
	}

	result, err := s.db.Exec(s.q(`
		UPDATE collections SET deleted_at = ?, updated_at = ?
		WHERE id = ? AND deleted_at IS NULL
	`), ts, ts, id)
	if err != nil {
		return fmt.Errorf("delete collection: %w", err)
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// MigrateItemFieldValues bulk-updates items in a collection when select
// options are renamed. Each entry in renames maps old_value → new_value
// for the given field key.
//
// Each affected row gets its OWN fresh seq (no two share the same
// value) so /items-changes pagination is correct even when a
// rename touches more rows than the page limit. We do this with a
// per-row UPDATE loop: an earlier single-statement bulk UPDATE gave
// every row the same MAX(seq)+1, which broke the cursor contract —
// `limit=N` could cut through an equal-seq group, the cursor would
// advance to that shared seq, and the next `seq > cursor` poll
// would permanently miss the remaining rows in the group
// (TASK-1354).
//
// Trade-off: O(N) statements instead of O(1) for the bulk path.
// A schema-option rename is an admin one-off, so even a few
// thousand rows is acceptable (~1s/1000 rows on a warm SQLite
// connection). If a future use case demands a higher row budget,
// switch to an UPDATE..FROM with a ROW_NUMBER() CTE that assigns
// sequential per-row seqs in a single statement.
func (s *Store) MigrateItemFieldValues(collectionID string, migrations []models.FieldMigration) (int64, error) {
	if len(migrations) == 0 {
		return 0, nil
	}

	// Look up the workspace for advisory locking + scoping the seq
	// subquery. If the collection has vanished out from under the
	// caller we can short-circuit.
	var workspaceID string
	if err := s.db.QueryRow(s.q(`SELECT workspace_id FROM collections WHERE id = ?`), collectionID).Scan(&workspaceID); err != nil {
		if err == sql.ErrNoRows {
			return 0, nil
		}
		return 0, fmt.Errorf("lookup workspace for migrate: %w", err)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	if err := s.acquireWorkspaceSeqLock(tx, workspaceID); err != nil {
		return 0, err
	}

	// Only values move here, so the shape is the same before and after.
	shape, err := s.readCollectionShapeTx(tx, collectionID)
	if err != nil {
		return 0, err
	}
	totalAffected, err := s.applyFieldMigrationsTx(tx, collectionID, workspaceID, migrations, shape, shape)
	if err != nil {
		return totalAffected, err
	}

	// This function has no non-test caller today, and the hook is here anyway
	// (PLAN-2857 U5). It rewrites field VALUES in bulk, so wiring it to a door
	// later without this line would stale the relation index for a whole
	// collection — a trap that costs one line to remove now and a debugging
	// session to find later.
	if err := s.ReindexCollectionRelationLinks(tx, collectionID, workspaceID); err != nil {
		return totalAffected, err
	}

	if err := tx.Commit(); err != nil {
		return totalAffected, err
	}
	return totalAffected, nil
}

// applyFieldMigrationsTx runs the per-row field-value migration loop on an
// EXISTING transaction. Extracted so UpdateCollection can run the schema
// change and its item migrations ATOMICALLY in one tx (BUG-2265: a
// migration failure must roll back the schema AND the concurrency token, or a
// 500 leaves the row changed and every client retry blind-409s). Callers must
// already hold the workspace seq lock (acquireWorkspaceSeqLock) so the per-row
// seq bumps serialize on Postgres. before and after are the collection's schema
// and settings around the change; they decide which status history follows the
// rename (historyRenames).
func (s *Store) applyFieldMigrationsTx(tx *sql.Tx, collectionID, workspaceID string, migrations []models.FieldMigration, before, after collectionShape) (int64, error) {
	ts := now()
	var totalAffected int64

	// TASK-2658: this loop rewrites items.fields on every row carrying the old
	// option value — a real change to item state that consumers cache — and it
	// emitted nothing before. It is a SINGLE-TRANSACTION bulk mutation, so it
	// gets one in-tx item.bulk_updated rather than per-row item.updated: a user
	// renaming one select option must not arrive at a webhook consumer as
	// hundreds of deliveries (TASK-1668 / SPEC-3 v1.1).
	var touchedIDs []string
	var renames []map[string]any

	for _, m := range migrations {
		// A rename map is applied SIMULTANEOUSLY (BUG-3224): every
		// match for every old value is collected BEFORE any row is written,
		// so a stored value is mapped at most once. Applied one rename at a
		// time, a→b then b→c turned "a" into "c", and b→c then a→b into "b",
		// decided by map iteration order; the editor builds such chains
		// whenever options shift position.
		olds := make([]string, 0, len(m.RenameOptions))
		for oldVal, newVal := range m.RenameOptions {
			if oldVal != newVal {
				olds = append(olds, oldVal)
			}
		}
		if len(olds) == 0 {
			continue
		}
		sort.Strings(olds)
		jsonSet := s.dialect.JSONSet("fields", m.Field)

		// Phase 1a: scalar matches. SELECT inside the same transaction as
		// the UPDATEs, so we observe a consistent snapshot of who needs to
		// migrate.
		type scalarHit struct{ id, oldVal string }
		var scalarHits []scalarHit
		for _, oldVal := range olds {
			// BUG-3221: matched by JSON type, so the same rows migrate on
			// both dialects.
			matchOld, matchArgs := s.dialect.JSONFieldEquals("fields", m.Field, oldVal)
			idRows, err := tx.Query(s.q(fmt.Sprintf(`
				SELECT id FROM items
				WHERE collection_id = ?
				  AND %s
				  AND deleted_at IS NULL
			`, matchOld)), append([]any{collectionID}, matchArgs...)...)
			if err != nil {
				return totalAffected, fmt.Errorf("migrate field %s (%s → %s) list: %w", m.Field, oldVal, m.RenameOptions[oldVal], err)
			}
			for idRows.Next() {
				var id string
				if err := idRows.Scan(&id); err != nil {
					idRows.Close()
					return totalAffected, fmt.Errorf("migrate field %s scan: %w", m.Field, err)
				}
				scalarHits = append(scalarHits, scalarHit{id, oldVal})
			}
			if err := idRows.Err(); err != nil {
				idRows.Close()
				return totalAffected, fmt.Errorf("migrate field %s rows: %w", m.Field, err)
			}
			idRows.Close()
		}
		// Phase 1b: array (multi_select) values holding any old option.
		arrayRows, err := s.arrayRowsHoldingTx(tx, collectionID, m.Field, olds)
		if err != nil {
			return totalAffected, err
		}

		// Phase 2: write. Each UPDATE is a separate statement, so MAX(seq)
		// advances between them inside the transaction — every row ends up
		// with a unique sequential seq.
		// NOT a decision enqueue door (TASK-3117 decision 3). This is a system
		// fan-out rewrite: one field migration touches every matching item, so an enqueue
		// per row would be an unbounded provider bill for one action. The rewrite
		// DOES change hashed decision state, so each touched item's stored
		// answers read current=false until its next direct write re-evaluates.
		updateSQL := s.q(fmt.Sprintf(`
			UPDATE items
			SET fields = %s,
			    updated_at = ?,
			    seq = `+nextWorkspaceSeqSubquery+`
			WHERE id = ?
		`, jsonSet))
		applied := map[string]bool{}
		for _, h := range scalarHits {
			newVal := m.RenameOptions[h.oldVal]
			result, err := tx.Exec(updateSQL, newVal, ts, workspaceID, h.id)
			if err != nil {
				return totalAffected, fmt.Errorf("migrate field %s (%s → %s) row %s: %w", m.Field, h.oldVal, newVal, h.id, err)
			}
			n, _ := result.RowsAffected()
			totalAffected += n
			if n > 0 {
				touchedIDs = append(touchedIDs, h.id)
				applied[h.oldVal] = true
			}
		}
		arrayIDs, arrayOlds, err := s.writeRenamedArraysTx(tx, workspaceID, m.Field, arrayRows, m.RenameOptions, ts)
		if err != nil {
			return totalAffected, err
		}
		totalAffected += int64(len(arrayIDs))
		touchedIDs = append(touchedIDs, arrayIDs...)
		for _, o := range arrayOlds {
			applied[o] = true
		}
		for _, oldVal := range olds {
			if applied[oldVal] {
				renames = append(renames, map[string]any{
					"field": m.Field,
					"from":  oldVal,
					"to":    m.RenameOptions[oldVal],
				})
			}
		}
		if err := s.renameStatusHistoryTx(tx, workspaceID, collectionID, m.Field, historyRenames(m, before, after)); err != nil {
			return totalAffected, err
		}
	}

	// Snapshots are read AFTER every UPDATE in this transaction, so a row
	// touched by two migrations in one call is carried once, in its final
	// state, rather than twice in intermediate ones.
	// Report ZERO on failure, not totalAffected. Every error out of this
	// function rolls the caller's transaction back, so the row count describes
	// writes that did not commit — a caller observing (N, err) would be reading
	// a number for changes that never happened.
	members, err := s.outboxMemberSnapshotsTx(tx, touchedIDs)
	if err != nil {
		return 0, err
	}
	if err := s.emitBulkItemEventTx(tx, workspaceID, members, map[string]any{
		"kind":    "field_option_renamed",
		"renames": renames,
	}); err != nil {
		return 0, err
	}

	return totalAffected, nil
}

// SeedDefaultCollections rescues a workspace that ended up with zero
// collections by seeding it with the standard Software-shape Defaults().
// It is intentionally a no-op for workspaces that already have any
// collections — those have an established shape (from a template or
// user edits) that the rescue must not clobber.
//
// No longer called automatically at server startup (removed in
// IDEA-1479); preserved as a building block for any future explicit
// rescue command or migration that wants this behavior.
func (s *Store) SeedDefaultCollections(workspaceID string) error {
	// Use a direct COUNT query rather than ListCollectionsMinimal: the
	// rescue gate only needs to know whether ANY collection exists, and
	// the minimal lister's SELECT touches JSON/JSONB columns whose
	// COALESCE expression doesn't round-trip cleanly on Postgres
	// (BUG triggered in the IDEA-1479 PR's first Postgres CI run).
	// COUNT(*) sidesteps that path entirely and is also cheaper.
	var existing int
	if err := s.db.QueryRow(
		s.q(`SELECT COUNT(*) FROM collections WHERE workspace_id = ?`),
		workspaceID,
	).Scan(&existing); err != nil {
		return fmt.Errorf("check existing collections for rescue seed: %w", err)
	}
	if existing > 0 {
		// Workspace already has collections — its shape was set by a
		// template (default, blank, hiring, etc.) or by manual user
		// edits. Either way, the rescue path doesn't apply.
		return nil
	}
	return s.SeedCollectionsFromTemplate(workspaceID, "")
}

// SeedCollectionsFromTemplate seeds the workspace with collections from the
// named template. An empty template name materializes the default collections
// without any seed items or starter pack — this preserves backward
// compatibility for callers that don't opt into a template. An explicit
// template name (including "startup") additionally seeds the template's
// SeedItems, Conventions, and Playbooks as items in the new workspace.
//
// WithPlanLimit enforces the workspace item cap. Seeding stops at the first
// plan-limit refusal and returns nil, keeping all collections and schemas
// and any items already seeded. Without options, item seeding is unlimited.
// Other errors are returned.
//
// Seeding is idempotent per-item by title: existing collections are skipped,
// and existing items (matched by title within their target collection) are
// skipped. That design lets the server's startup auto-upgrade re-run safely
// AND lets a partial init (e.g. DB error after some items were seeded) be
// recovered by simply retrying — the retry fills in missing items instead
// of stopping at the first "collection already exists" signal.
func (s *Store) SeedCollectionsFromTemplate(workspaceID string, templateName string, opts ...MintOption) error {
	if templateName == "" {
		// Empty template = backward-compatible, no starter pack.
		return s.seedFromTemplate(workspaceID, "", nil, opts...)
	}
	tmpl := collections.GetTemplate(templateName)
	if tmpl == nil {
		return fmt.Errorf("unknown workspace template: %s", templateName)
	}
	return s.seedFromTemplate(workspaceID, templateName, tmpl, opts...)
}

// seedFromTemplate is SeedCollectionsFromTemplate's body, for a template
// already resolved: a nil tmpl seeds the default collections and nothing
// else.
func (s *Store) seedFromTemplate(workspaceID, templateName string, tmpl *collections.WorkspaceTemplate, opts ...MintOption) error {
	var defs []collections.DefaultCollection
	var seedItems []collections.SeedItem
	var seedConventions []collections.SeedConvention
	var seedPlaybooks []collections.SeedPlaybook

	if tmpl == nil {
		defs = collections.Defaults()
	} else {
		defs = tmpl.Collections
		seedItems = tmpl.SeedItems
		seedConventions = tmpl.Conventions
		seedPlaybooks = tmpl.Playbooks
	}

	for _, def := range defs {
		existing, err := s.GetCollectionBySlug(workspaceID, def.Slug)
		if err != nil {
			return fmt.Errorf("check existing collection %s: %w", def.Slug, err)
		}
		if existing != nil {
			continue
		}

		// A collection can be missing BY SLUG and still be present by
		// DECLARATION: renaming re-slugs, so a workspace whose `conventions`
		// became `house-rules` looks slug-empty here while its artifact kind is
		// still claimed. Creating the definition anyway used to mint a silent
		// duplicate — the reproduction TASK-2710 exists to repair — and since
		// that task's partial unique index it would fail this whole seed
		// instead. Skip and say so: the point of seeding is that the template's
		// collections EXIST, and by declaration this one does.
		//
		// Reachable in production only through a future re-seed door — both of
		// today's callers seed a workspace they just created — but the seeder
		// should not be the thing that discovers the invariant the hard way.
		if taken, takenBy, which, terr := s.traitDeclarationTaken(workspaceID, def.Traits); terr != nil {
			return fmt.Errorf("check trait declarations for %s: %w", def.Slug, terr)
		} else if taken {
			slog.Info("seed: skipping a template collection whose declaration is already held",
				"workspace_id", workspaceID, "skipped_slug", def.Slug, "declaration", which, "declared_by", takenBy)
			continue
		}

		schemaJSON, err := json.Marshal(def.Schema)
		if err != nil {
			return fmt.Errorf("marshal schema for %s: %w", def.Slug, err)
		}
		settingsJSON, err := json.Marshal(def.Settings)
		if err != nil {
			return fmt.Errorf("marshal settings for %s: %w", def.Slug, err)
		}
		// Validate the template's own trait declarations on the way in. A
		// malformed declaration in first-party template code would otherwise
		// seed a workspace whose kernel behaviors silently never fire — the
		// exact failure mode traits exist to remove. Fail at seed time
		// instead (SPEC-0 L6, fail loud). TASK-2657.
		if err := def.Traits.Validate(); err != nil {
			return fmt.Errorf("invalid traits for %s: %w", def.Slug, err)
		}
		traitsJSON, err := def.Traits.JSON()
		if err != nil {
			return fmt.Errorf("marshal traits for %s: %w", def.Slug, err)
		}

		_, err = s.CreateCollection(workspaceID, models.CollectionCreate{
			Name:        def.Name,
			Slug:        def.Slug,
			Prefix:      def.Prefix,
			Icon:        def.Icon,
			Description: def.Description,
			Schema:      string(schemaJSON),
			Settings:    string(settingsJSON),
			Traits:      traitsJSON,
			IsDefault:   true,
			IsSystem:    def.IsSystem,
		})
		if err != nil {
			return fmt.Errorf("create default collection %s: %w", def.Slug, err)
		}
	}

	// Routed through the seam so a test can make this seed fail on a fresh
	// workspace, which nothing else in the tree can do (BUG-3087). Nil in
	// production. Placed here — collections exist, no items yet — so the
	// injected failure has the partial-init shape a real one would.
	if s.failSeedCollections != nil {
		if err := s.failSeedCollections(workspaceID, templateName); err != nil {
			return err
		}
	}

	// existingTitles caches the items already present in a collection, title
	// -> ref, so repeated seed calls against the same collection don't
	// re-query. Lazily populated on first use per slug.
	existingTitles := make(map[string]map[string]string)

	// refs is seed key -> the ref of the item that seed made or already had,
	// and titles is seed key -> title for every keyed seed, the fallback when
	// the seed made no item (TASK-4918). A body's {{ref:<key>}} placeholders
	// resolve against both before it is created.
	refs := map[string]string{}
	titles := map[string]string{}
	if tmpl != nil {
		for _, it := range seedItems {
			if it.Key != "" {
				titles[it.Key] = it.Title
			}
		}
		for _, c := range seedConventions {
			if c.Key != "" {
				titles[c.Key] = c.Title
			}
		}
		for _, p := range seedPlaybooks {
			if p.Key != "" {
				titles[p.Key] = p.Title
			}
		}
	}

	// seedItem inserts a seed item if no item with the same title already
	// exists in the target collection. Missing target collections (a
	// template-authoring mistake) are silently skipped; real DB errors are
	// propagated so callers can detect partial init failures and retry.
	// builtinKey is the seed's built-in key (TASK-3462), "" for a sample item.
	// A seed with one records it as the item's origin, with the hash of the
	// text it was given, unless its body carries a {{ref:}} placeholder: the
	// body it is given then depends on this workspace, so it is no built-in
	// text (TASK-4918). refKey is the seed's key for placeholders; the ref of
	// the item made, or of an existing same-titled item, is recorded under
	// it. An existing item's body is never rewritten.
	seedItem := func(collSlug, refKey, builtinKey, title, content, fields string) error {
		coll, err := s.GetCollectionBySlug(workspaceID, collSlug)
		if err != nil {
			return fmt.Errorf("lookup %s collection for seeding %q: %w", collSlug, title, err)
		}
		if coll == nil {
			return nil
		}

		existing, ok := existingTitles[collSlug]
		if !ok {
			items, err := s.ListItems(workspaceID, models.ItemListParams{CollectionSlug: collSlug})
			if err != nil {
				return fmt.Errorf("list existing items in %s: %w", collSlug, err)
			}
			existing = make(map[string]string, len(items))
			for _, it := range items {
				if _, seen := existing[it.Title]; !seen {
					existing[it.Title] = it.Ref
				}
			}
			existingTitles[collSlug] = existing
		}
		if ref, seeded := existing[title]; seeded {
			if refKey != "" {
				refs[refKey] = ref
			}
			return nil // already seeded (idempotent + retry-safe)
		}

		body, err := collections.RenderRefs(content, refs, titles)
		if err != nil {
			return fmt.Errorf("seed item %q in %s: %w", title, collSlug, err)
		}
		// The one-per-scope start rule applies to a seed as to any write
		// (TASK-4918): a seeded start playbook whose scope (the workspace-wide
		// one; seeds carry no role) is already held lands without start. The
		// owner-only half needs no check: every caller seeds a workspace its
		// owner is creating.
		if fields, err = s.seedStartIfFree(workspaceID, coll, title, fields); err != nil {
			return err
		}
		created, err := s.CreateItem(workspaceID, coll.ID, models.ItemCreate{
			Title:     title,
			Content:   body,
			Fields:    fields,
			CreatedBy: "system",
			Source:    "template",
			Append:    true,
			BuiltinOrigin: func() *models.BuiltinOrigin {
				if builtinKey == "" || collections.HasRefPlaceholder(content) {
					return nil
				}
				entry := collections.BuiltinEntry{Key: builtinKey, Content: content, Fields: fields}
				return &models.BuiltinOrigin{Key: builtinKey, SeedHash: entry.Hash(), SeedContent: content, SeedFields: fields}
			}(),
		}, opts...)
		if err != nil {
			return fmt.Errorf("seed item %q in %s: %w", title, collSlug, err)
		}
		existing[title] = created.Ref
		if refKey != "" {
			refs[refKey] = created.Ref
		}
		return nil
	}

	err := func() error {
		// Sample items
		for _, item := range seedItems {
			if err := seedItem(item.CollectionSlug, item.Key, "", item.Title, item.Content, item.Fields); err != nil {
				return err
			}
		}
		// Starter conventions and playbooks route by TRAIT, not by slug: the
		// destination is whichever collection declares it holds items of that
		// artifact kind. A template that renames its conventions collection still
		// gets its starter pack seeded into the right place. TASK-2657.
		traited, err := s.ListTraitedCollections(workspaceID)
		if err != nil {
			return fmt.Errorf("resolve collection traits for seeding: %w", err)
		}
		conventionsSlug := ""
		if c := collections.FindByArtifactKind(traited, string(artifact.KindConvention)); c != nil {
			conventionsSlug = c.Slug
		}
		playbooksSlug := ""
		if c := collections.FindByArtifactKind(traited, string(artifact.KindPlaybook)); c != nil {
			playbooksSlug = c.Slug
		}

		// Starter conventions
		if conventionsSlug != "" {
			for _, conv := range seedConventions {
				if err := seedItem(conventionsSlug, conv.Key, conv.Key, conv.Title, conv.Content, conv.Fields); err != nil {
					return err
				}
			}
		}
		// Starter playbooks
		if playbooksSlug != "" {
			for _, pb := range seedPlaybooks {
				if err := seedItem(playbooksSlug, pb.Key, pb.Key, pb.Title, pb.Content, pb.Fields); err != nil {
					return err
				}
			}
		}

		// Universal onboard playbook (PLAN-1496 / TASK-1500). Auto-seeded
		// into every workspace created via a real template — including
		// `blank` (where it's the only payload) and the opinionated
		// software/people templates (where it complements the seeded
		// starter pack with the "/pad onboard" entry point for further
		// adaptation).
		//
		// Skipped when templateName == "" — that's the explicit
		// backward-compat escape hatch for tests and direct API callers
		// who want a bare workspace with default system collections and
		// NO seeded content. cmd/pad/init.go ALWAYS supplies a non-empty
		// template (interactive picker or defaultTemplateName), so real
		// user-facing workspace creation always lands here.
		//
		// Seeded last so any future template that ships its own
		// "Onboard a workspace"-titled playbook can take precedence —
		// the seedItem helper is idempotent by title inside a collection.
		if templateName != "" && playbooksSlug != "" {
			onboardSeed := collections.OnboardSeedPlaybook()
			if err := seedItem(playbooksSlug, onboardSeed.Key, onboardSeed.Key, onboardSeed.Title, onboardSeed.Content, onboardSeed.Fields); err != nil {
				return err
			}
		}

		return nil
	}()
	var ple *PlanLimitError
	if errors.As(err, &ple) {
		slog.Info("seed: stopping items at the workspace plan limit",
			"workspace_id", workspaceID, "limit", ple.Result.Limit)
		return nil
	}
	return err
}

// seedStartIfFree returns a seed's fields, without start when the seed
// designates a start playbook and the slot in its scope is already held
// (StartSlotHolderQ), logging what it dropped. A collection without the
// start select keeps start as ordinary data.
func (s *Store) seedStartIfFree(workspaceID string, coll *models.Collection, title, fields string) (string, error) {
	if fields == "" || !collections.IsStartSlotCollection(coll) {
		return fields, nil
	}
	values := map[string]any{}
	if err := models.DecodeJSONKeepingNumbers([]byte(fields), &values); err != nil {
		return "", fmt.Errorf("seed item %q in %s: %w", title, coll.Slug, err)
	}
	if v, _ := values["start"].(string); v == "" {
		return fields, nil
	}
	holder, err := s.StartSlotHolderQ(s.db, workspaceID, coll.ID, "", "")
	if err != nil {
		return "", fmt.Errorf("check start slot for seeding %q: %w", title, err)
	}
	if holder == "" {
		return fields, nil
	}
	delete(values, "start")
	encoded, err := json.Marshal(values)
	if err != nil {
		return "", fmt.Errorf("seed item %q in %s: %w", title, coll.Slug, err)
	}
	slog.Warn("seed: start slot already held; seeding the playbook without start",
		"workspace_id", workspaceID, "collection", coll.Slug, "title", title, "holder_ref", holder)
	return string(encoded), nil
}

// reservedCollectionSlugs are workspace-level UI route paths that must not
// be used as collection slugs, to avoid routing collisions.
var reservedCollectionSlugs = map[string]bool{
	"settings": true,
	"activity": true,
	"roles":    true,
	"starred":  true,
	"tags":     true, // Tag pages: /{ws}/tags and /{ws}/tags/{tag} (PLAN-1652)
	"library":  true,
	"insights": true, // Insights analytics page route (PLAN-1628 / TASK-1633)
	"graph":    true, // 3D workspace graph page route (PLAN-1730 / TASK-1733)
	"new":      true,
	// "ref" is reserved for the cross-workspace wiki-link resolver route
	// (IDEA-1492): GET /{username}/{workspace}/ref/{REF} → 302 to the
	// canonical item URL. A collection slug of "ref" would intercept every
	// item URL under that collection (the resolver's `{ref}` segment can't
	// match an arbitrary slug shape), so we forbid it at create time
	// rather than tolerate silent 404s after the fact.
	"ref": true,
}

// isReservedCollectionSlug checks whether a slug would collide with a
// workspace-level UI route.
// IsReservedCollectionSlug reports whether a slug collides with a
// workspace-level UI route; the app installer refuses such a companion slug.
func IsReservedCollectionSlug(slug string) bool { return isReservedCollectionSlug(slug) }

func isReservedCollectionSlug(slug string) bool {
	return reservedCollectionSlugs[strings.ToLower(slug)]
}

// retargetRelationFieldsTx re-points every `relation` field in the workspace
// from `oldSlug` to `newSlug` after a collection rename (BUG-2873), stamping
// each rewritten row's `updated_at` with the same token as the rename itself.
//
// WHY THIS EXISTS. `models.FieldDef.Collection` stores the target's SLUG, and it
// is the only pointer a relation field carries — there is no id beside it to
// fall back on. `UpdateCollection` re-slugifies on rename, so without this every
// relation field aimed at the renamed collection is stranded: the picker filters
// on a slug that resolves to nothing, and the field silently stops being
// fillable. The new slug is allocated inside this same transaction, under the
// same locks (IDEA-2874) — it used to be allocated on the pool before the
// transaction opened.
//
// THREE THINGS IT DOES THAT AN OBVIOUS VERSION DOES NOT:
//
//  1. It LOCKS the rows it will rewrite (`FOR UPDATE`, ordered by id, on
//     Postgres). Without that a concurrent schema update to a sibling can commit
//     between the scan and the rewrite, and this transaction then overwrites the
//     newer schema with its own stale copy. Ordering by id keeps the multi-row
//     acquisition deterministic; renames additionally serialize on the workspace
//     lock taken before the row lock in the caller.
//
//  2. It ADVANCES `updated_at` on every row it rewrites. `collections.updated_at`
//     doubles as the optimistic-concurrency token (BUG-2265), so leaving it
//     unchanged would let a client still holding the pre-rename schema — and a
//     token that still matches — write it straight back and undo the migration.
//     The rename's own token is reused so the whole rename shares one instant.
//
//  3. It mutates the RAW JSON rather than round-tripping through
//     `models.CollectionSchema`. That struct has fixed fields, so unmarshal +
//     marshal silently drops any property it does not know about — a rename
//     would quietly erase forward-compatible metadata from every
//     relation-containing schema in the workspace. Editing the decoded map
//     touches `fields[i].collection` and leaves everything else byte-intact
//     (key ORDER is not preserved, which JSON does not make meaningful).
//
// WHY IT PARSES AT ALL, rather than string-replacing: a schema's JSON contains
// the old slug in places that must NOT move — a text field's `default`, a
// select's `options`, a label. Only `collection` on a `relation` field is a
// reference to the collection. Export's `remapFieldIDs` gets away with a blind
// replace because it substitutes UUIDs, which cannot collide with prose; a slug
// is a word.
//
// The renamed collection is included deliberately — a relation targeting ITSELF
// needs the same rewrite — and this runs AFTER the caller's own `schema` write in
// the transaction, so a simultaneous schema edit composes rather than reverting.
func (s *Store) retargetRelationFieldsTx(tx *sql.Tx, workspaceID, oldSlug, newSlug string, updatedAt interface{}) error {
	listQ := "SELECT id, schema, updated_at FROM collections WHERE workspace_id = ? AND deleted_at IS NULL ORDER BY id"
	if s.dialect.Driver() == DriverPostgres {
		listQ += " FOR UPDATE"
	}
	rows, err := tx.Query(s.q(listQ), workspaceID)
	if err != nil {
		return fmt.Errorf("list collections: %w", err)
	}

	type pending struct {
		id      string
		schema  string
		stampAt string
	}
	var updates []pending

	renameToken := parseTime(fmt.Sprint(updatedAt))

	for rows.Next() {
		var id, raw, rowUpdatedAt string
		if err := rows.Scan(&id, &raw, &rowUpdatedAt); err != nil {
			rows.Close()
			return fmt.Errorf("scan collection: %w", err)
		}
		rewritten, changed, err := retargetRelationsInSchemaJSON(raw, oldSlug, newSlug)
		if err != nil {
			// A schema this store cannot parse is not one this migration can
			// safely rewrite. Skipping leaves it exactly as it was — stranded,
			// but not corrupted by a guess.
			continue
		}
		if !changed {
			continue
		}
		// Never REGRESS a token. A sibling updated between this rename's
		// timestamp and the scan already holds a NEWER one, and stamping the
		// rename's value on it would move the optimistic-concurrency token
		// backwards — breaking the strictly-increasing invariant the guard above
		// this transaction exists to maintain, and re-validating a token a
		// client should have lost.
		stamp := fmt.Sprint(updatedAt)
		if cur := parseTime(rowUpdatedAt); !renameToken.After(cur) {
			stamp = fixedNano(cur.Add(time.Nanosecond))
		}
		updates = append(updates, pending{id: id, schema: rewritten, stampAt: stamp})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("iterate collections: %w", err)
	}
	rows.Close()

	// Writes happen after the cursor is closed: SQLite will not accept an UPDATE
	// on a table with an open SELECT cursor over it, the same caution
	// BackfillWikiLinks documents.
	for _, u := range updates {
		if _, err := tx.Exec(
			s.q("UPDATE collections SET schema = ?, updated_at = ? WHERE id = ?"),
			u.schema, u.stampAt, u.id,
		); err != nil {
			return fmt.Errorf("rewrite schema for %s: %w", u.id, err)
		}
	}
	return nil
}

// retargetRelationsInSchemaJSON rewrites `collection` on every `relation` field
// in a raw schema document, preserving every other property including ones this
// binary does not know about. Returns the new JSON and whether anything changed.
func retargetRelationsInSchemaJSON(raw, oldSlug, newSlug string) (string, bool, error) {
	if strings.TrimSpace(raw) == "" {
		return raw, false, nil
	}
	// `UseNumber` keeps integers as their literal text. A plain unmarshal into
	// `interface{}` decodes every number as float64, so a large integer in a
	// property this binary does not know about would come back CHANGED —
	// 9007199254740993 is not representable — and a rename would silently
	// corrupt it.
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var doc map[string]interface{}
	if err := dec.Decode(&doc); err != nil {
		return raw, false, err
	}
	// `Decode` stops at the end of the FIRST value and ignores whatever follows,
	// where `json.Unmarshal` would have refused it. Re-marshaling such a document
	// would silently drop the trailing bytes, so treat it as unparseable and
	// leave the row alone — the same posture as any other schema this migration
	// cannot faithfully rewrite.
	if _, err := dec.Token(); err != io.EOF {
		return raw, false, fmt.Errorf("trailing content after schema object")
	}
	fields, ok := doc["fields"].([]interface{})
	if !ok {
		return raw, false, nil
	}
	changed := false
	for _, entry := range fields {
		f, ok := entry.(map[string]interface{})
		if !ok {
			continue
		}
		// BOTH relation types (U4). A `multi_relation` declares its target
		// exactly as a `relation` does — cardinality is a property of the
		// VALUE, not of the declaration — so a rename that skipped it would
		// leave the field pointing at a slug that no longer names a
		// collection. That failure is silent in the worst way: nothing errors,
		// the schema still parses, and every subsequent write to the field is
		// refused with `target_missing` for a rename the author never
		// connected to it.
		if t, _ := f["type"].(string); t != "relation" && t != "multi_relation" {
			continue
		}
		if c, _ := f["collection"].(string); c != oldSlug {
			continue
		}
		f["collection"] = newSlug
		changed = true
	}
	if !changed {
		return raw, false, nil
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return raw, false, err
	}
	return string(encoded), true, nil
}

// traitDeclarationTaken reports whether some live collection in the workspace
// already holds either declaration carried by def's traits — the artifact kind
// or invocation routing — and which collection holds it.
//
// BOTH, not just the kind. The playbooks definition
// declares artifact_kind AND invocation_field, and TASK-2710 adds a unique
// index for each; checking only the kind left the invocation index reachable,
// so a workspace whose invocation-routing collection had been renamed would
// still have failed its seed. A definition is skipped when EITHER is held: the
// workspace already has a collection doing that job, which is what seeding is
// for.
//
// Exists so SeedCollectionsFromTemplate can skip rather than collide with those
// indexes. Deliberately a read on the same rule they enforce rather than a
// second spelling of it.
func (s *Store) traitDeclarationTaken(workspaceID string, traits models.CollectionTraits) (bool, string, string, error) {
	declaresKind := traits.ArtifactKind != nil && traits.ArtifactKind.Kind != ""
	if !declaresKind && traits.InvocationField == "" {
		return false, "", "", nil
	}
	live, err := s.ListTraitedCollections(workspaceID)
	if err != nil {
		return false, "", "", err
	}
	if declaresKind {
		if owner := collections.FindByArtifactKind(live, traits.ArtifactKind.Kind); owner != nil {
			return true, owner.Slug, "artifact_kind=" + traits.ArtifactKind.Kind, nil
		}
	}
	if traits.InvocationField != "" {
		if owners := collections.FindByInvocationField(live); len(owners) > 0 {
			return true, owners[0].Slug, "invocation_field", nil
		}
	}
	return false, "", "", nil
}
