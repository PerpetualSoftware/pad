// Shared types + helpers for the public read-only collection view renderers
// (TASK-1679 / PLAN-1677).
//
// These renderers consume the share-link payload produced by TASK-1678 (which
// ships in parallel), so EVERYTHING here parses defensively: `settings`,
// `schema`, and per-item `fields` may arrive as a JSON string OR an
// already-parsed object. We never assume; we coerce. TASK-1680 reconciles
// against the final wire shape — until then these helpers are the single
// choke-point for tolerating either form.
//
// Deliberately decoupled from `#lib/types/index.ts`' `Item`/`Collection` DB row shapes
// and from the interactive BoardView/ListView/TableView (which depend on
// `page.params`, internal links, and mutation handlers — exactly what a
// logged-out, read-only audience must not see). The color/label vocabularies
// mirror the in-app helpers so a shared kanban looks like the owner's kanban.

import type { FieldDef } from '#lib/types/index.ts';
import { normalizeSchemaForRender } from '#lib/types/index.ts';
import { isRelationType, relationValuesOf } from '#lib/items/relationFieldTypes.ts';
import { UNPARENTED_FILTER_FIELD } from '#lib/collections/unparentedFilter.ts';
import { fieldMatches, safeString, safeText } from '#lib/fields/fieldShape.ts';
import { isBodyStale } from '#lib/items/staleBody.ts';

// Re-exported so existing/future imports of `UNPARENTED_FILTER_FIELD` from
// this module keep working — the canonical definition lives in
// `#lib/collections/unparentedFilter.ts` (shared with the interactive
// collection page) so the reserved field name can't drift between the two
// evaluation paths.
export { UNPARENTED_FILTER_FIELD };

/** Collection settings as understood by the public renderers. View-type +
 *  grouping/sort knobs only — interactive-only settings are ignored. */
export interface PublicViewSettings {
	default_view: 'list' | 'board' | 'table';
	board_group_by?: string;
	list_sort_by?: string;
	list_group_by?: string;
	layout?: string;
}

/** The collection branch of the share payload. `settings`/`schema` are
 *  parsed defensively from string-or-object by `parsePublicCollection`. */
export interface PublicCollection {
	name: string;
	icon?: string;
	description?: string;
	settings: PublicViewSettings;
	fields: FieldDef[];
}

/** One item in the share payload, normalized. `fields` is parsed from
 *  string-or-object; `content` is the raw markdown body (rendering is the
 *  renderer's concern — kept here so a future inline expand (TASK-1684) has
 *  the body without a re-fetch). `key` is a stable, unique identity assigned
 *  at parse time (the item's position in the payload) — refs may be empty and
 *  titles aren't unique, so renderers key `{#each}` blocks on this instead. */
export interface PublicItem {
	key: string;
	title: string;
	ref: string;
	fields: Record<string, unknown>;
	content: string;
	/** True when the server marked `content` as behind the live document
	 *  (`content_state`, BUG-3000); renderers say so (BUG-3050 U3). */
	contentStale: boolean;
}

// ── Defensive parsing ───────────────────────────────────────────────────────

/** Accept a value that may be a JSON string, an object, or null/undefined and
 *  return a plain record. Never throws. */
export function coerceObject(value: unknown): Record<string, unknown> {
	if (value == null) return {};
	if (typeof value === 'string') {
		const trimmed = value.trim();
		if (!trimmed) return {};
		try {
			const parsed = JSON.parse(trimmed);
			return parsed && typeof parsed === 'object' && !Array.isArray(parsed)
				? (parsed as Record<string, unknown>)
				: {};
		} catch {
			return {};
		}
	}
	if (typeof value === 'object' && !Array.isArray(value)) {
		return value as Record<string, unknown>;
	}
	return {};
}

/** Pull a `fields` array out of a schema that may be a JSON string, an object
 *  with a `fields` array, or already an array of FieldDef. Returns a clean
 *  FieldDef[] (entries missing a `key` are dropped). */
export function coerceFields(schema: unknown): FieldDef[] {
	let candidate: unknown = schema;
	if (typeof schema === 'string') {
		const trimmed = schema.trim();
		if (!trimmed) return [];
		try {
			candidate = JSON.parse(trimmed);
		} catch {
			return [];
		}
	}
	let arr: unknown;
	if (Array.isArray(candidate)) {
		arr = candidate;
	} else if (candidate && typeof candidate === 'object') {
		arr = (candidate as Record<string, unknown>).fields;
	}
	if (!Array.isArray(arr)) return [];
	return arr.filter(
		(f): f is FieldDef => !!f && typeof f === 'object' && typeof (f as FieldDef).key === 'string'
	);
}

const DEFAULT_SETTINGS: PublicViewSettings = { default_view: 'board' };

/** Normalize raw `settings` (string-or-object) into PublicViewSettings,
 *  validating `default_view` against the known set and defaulting to 'board'. */
export function coerceSettings(settings: unknown): PublicViewSettings {
	const obj = coerceObject(settings);
	const view = obj.default_view;
	const default_view: PublicViewSettings['default_view'] =
		coerceBaseView(view) ?? 'board';
	return {
		default_view,
		board_group_by: typeof obj.board_group_by === 'string' ? obj.board_group_by : undefined,
		list_sort_by: typeof obj.list_sort_by === 'string' ? obj.list_sort_by : undefined,
		list_group_by: typeof obj.list_group_by === 'string' ? obj.list_group_by : undefined,
		layout: typeof obj.layout === 'string' ? obj.layout : undefined
	};
}

/** Normalize the raw collection branch of the share payload into a
 *  PublicCollection. Tolerates `settings` and `schema` arriving as either a
 *  JSON string or an object (TASK-1678 ships in parallel). */
export function parsePublicCollection(raw: unknown): PublicCollection {
	const obj = coerceObject(raw);
	return {
		name: typeof obj.name === 'string' && obj.name ? obj.name : 'Collection',
		icon: typeof obj.icon === 'string' ? obj.icon : undefined,
		description: typeof obj.description === 'string' ? obj.description : undefined,
		settings: coerceSettings(obj.settings),
		fields: coerceFields(obj.schema)
	};
}

/** Normalize one raw item into a PublicItem. `fields` parsed defensively;
 *  `ref` falls back across `ref` / `item_ref`. `index` is the item's position
 *  in the payload, used to derive a stable unique `key`. */
export function parsePublicItem(raw: unknown, index = 0): PublicItem {
	const obj = coerceObject(raw);
	const ref =
		typeof obj.ref === 'string' && obj.ref
			? obj.ref
			: typeof obj.item_ref === 'string'
				? obj.item_ref
				: '';
	return {
		// Refs can be empty and titles aren't unique, so anchor the key on the
		// payload position; prefix the ref when present for readable debugging.
		key: ref ? `${ref}#${index}` : `idx#${index}`,
		title: typeof obj.title === 'string' && obj.title ? obj.title : 'Untitled',
		ref,
		fields: coerceObject(obj.fields),
		content: typeof obj.content === 'string' ? obj.content : '',
		contentStale: isBodyStale(obj as { content_state?: string })
	};
}

export function parsePublicItems(raw: unknown): PublicItem[] {
	if (!Array.isArray(raw)) return [];
	return raw.map((item, i) => parsePublicItem(item, i));
}

// ── Large-collection cap ────────────────────────────────────────────────────

/** Maximum items a public share view renders. A shared collection can hold
 *  thousands of items; rendering them all would blow up an anonymous viewer's
 *  page (and our DOM) for no benefit — the audience is reading a snapshot, not
 *  triaging a backlog. We render the first N (the owner's `sort_order`, the
 *  order the payload arrives in) and surface a visible "showing N of M" banner
 *  so nothing is silently truncated. 200 comfortably covers real shared
 *  collections while bounding the worst case. */
export const PUBLIC_ITEM_CAP = 200;

export interface CappedItems {
	items: PublicItem[];
	/** Total before capping. */
	total: number;
	/** True when `total > PUBLIC_ITEM_CAP` and `items` was trimmed. */
	capped: boolean;
}

/** Trim an item list to PUBLIC_ITEM_CAP, reporting whether it was capped so
 *  the renderer can show the "showing N of M" banner. */
export function capItems(items: PublicItem[]): CappedItems {
	if (items.length <= PUBLIC_ITEM_CAP) {
		return { items, total: items.length, capped: false };
	}
	return { items: items.slice(0, PUBLIC_ITEM_CAP), total: items.length, capped: true };
}

// ── Saved-view filter evaluation (public shares) ────────────────────────────
//
// `/s/[token]/+page.svelte` overlays an active saved view's `config.filters`
// onto the shared item set (read-only, no server round-trip). These two
// functions are the single evaluation choke-point for that — pulled out of
// the route so the `$unparented` skip (PLAN-2095 DR-5 / TASK-2099) is a
// pure, independently-testable rule rather than logic embedded in a page
// component.

/**
 * True when the filter targets a field present in the public collection
 * schema, so it's meaningful against the shared payload. Malformed/fieldless
 * filters are treated as evaluable so `matchesFilter` can no-op them.
 *
 * The reserved `$unparented` pseudo-filter is ALWAYS excluded here —
 * explicitly, not incidentally. Public shares never carry the structural
 * `is_unparented` projection bit (Phase 1 / TASK-2096 gates it to
 * unrestricted API/local-index callers only, and the share payload doesn't
 * include it at all), so this condition must never filter a public share —
 * including on a grandfathered schema that happens to have a REAL field
 * literally named `unparented` (no `$`), which is a different string and
 * evaluated normally.
 */
export function filterEvaluable(schemaKeys: Set<string>, filter: unknown): boolean {
	if (!filter || typeof filter !== 'object') return true;
	const field = (filter as { field?: unknown }).field;
	if (typeof field !== 'string') return true;
	if (field === UNPARENTED_FILTER_FIELD) return false;
	return schemaKeys.has(field);
}

/**
 * Read-only filter evaluation mirroring the logged-in collection page's
 * `eq` / `in` handling (the only ops saved-view configs emit). Unknown ops
 * pass through (don't hide items we can't reason about).
 *
 * Callers should route filters through `filterEvaluable` first — that's
 * where `$unparented` is actually excluded from the applied set — but this
 * function also refuses to evaluate it directly, so a caller that skips the
 * `filterEvaluable` gate can't accidentally apply it either (defense in
 * depth for DR-5).
 */
export function matchesFilter(
	item: PublicItem,
	filter: unknown,
	fieldTypes?: ReadonlyMap<string, string>,
): boolean {
	if (!filter || typeof filter !== 'object') return true;
	const f = filter as { field?: unknown; op?: unknown; value?: unknown };
	if (typeof f.field !== 'string') return true;
	if (f.field === UNPARENTED_FILTER_FIELD) return true;
	const fieldVal = item.fields[f.field];
	// `safeText` / `safeString`, not `String` (BUG-3052): a stored
	// `{"toString":0}` made `String` throw, which took the whole shared view
	// down. Same comparisons, same answers, for every value `String` handled.
	// `eq` goes through `fieldMatches` (BUG-3052 unit 3), the predicate the
	// logged-in collection page uses, so one saved view keeps the same items
	// on both: a multi_select array matches any one of its values.
	if (f.op === 'eq') {
		return fieldMatches(fieldVal, f.value, fieldTypes?.get(f.field));
	}
	if (f.op === 'in') {
		const wanted = Array.isArray(f.value) ? f.value.map((v) => safeString(v)) : [safeString(f.value)];
		// Tags-style array fields: match if any item value is wanted.
		if (Array.isArray(fieldVal)) {
			return fieldVal.some((v) => wanted.includes(safeString(v)));
		}
		return wanted.includes(safeText(fieldVal));
	}
	return true;
}

// ── Field lookup ──────────────────────────────────────────────────────────

export function findField(fields: FieldDef[], key: string): FieldDef | undefined {
	return fields.find((f) => f.key === key);
}

/** Fields a table/list should show: drop computed fields (they aren't part of
 *  the shared snapshot's meaningful columns). */
export function visibleFields(fields: FieldDef[]): FieldDef[] {
	// Normalised like the authenticated views' parseSchema (TASK-3539): the
	// share payload carries the stored schema's fields, which can repeat a key,
	// and the table columns and field chips are keyed by it.
	return normalizeSchemaForRender({ fields }).fields.filter((f) => !f.computed);
}

/** Resolve the field key to group a board by: explicit `board_group_by`,
 *  else `status` if the schema has one, else the first select field, else ''. */
export function resolveGroupField(collection: PublicCollection): string {
	const explicit = collection.settings.board_group_by;
	// A RELATION FIELD IS NOT GROUPABLE HERE (TASK-2998).
	//
	// The authenticated board resolves a relation value against the local index
	// and labels the lane with the target's ref and title. A public share has
	// neither: the payload carries field VALUES, so grouping by a relation
	// would render a lane per stored id, formatted — a wall of title-cased
	// UUIDs, which is the exact thing this unit exists to stop showing.
	//
	// Falling through to the owner's next grouping is better than one honest-
	// but-useless lane per id, and better than showing ids. The real fix is for
	// the share payload to carry the target's ref and title, which is a server
	// change and a separate unit.
	if (explicit && isPublicGroupable(collection, explicit)) return explicit;
	if (findField(collection.fields, 'status')) return 'status';
	const firstSelect = collection.fields.find((f) => f.type === 'select');
	return firstSelect?.key ?? '';
}

/**
 * A field a PUBLIC view can group by: it exists, and it is not a relation.
 *
 * Exported because the BOARD is not the only door: a saved view
 * with `view_type: "list"` routes its `group_by` to `list_group_by`, and
 * `PublicListView` resolves that key itself. Refusing in one place and not the
 * other left a shared LIST rendering one group per stored id — the same wall of
 * raw ids the board refusal had just closed.
 */
export function isPublicGroupable(collection: PublicCollection, key: string): boolean {
	const field = findField(collection.fields, key);
	// BOTH relation types (U4). A share payload carries field VALUES with no
	// index behind them, which is why grouping by a relation is refused here at
	// all — and a `multi_relation` is strictly worse, since each value is an
	// ARRAY of ids. Left out, a shared view grouped by one would render one
	// group per stringified array.
	return !!field && !isRelationType(field.type);
}

// ── Presentation helpers (mirror the in-app vocabularies) ───────────────────

/**
 * What a PUBLIC surface says in place of a relation VALUE (BUG-3016).
 *
 * A relation stores an item ID and a share payload carries field values with no
 * index behind them, so a public renderer that prints the value shows a UUID —
 * the same wall of raw ids the U4 grouping refusal closed on the public board
 * and list, arriving here through a COLUMN instead of a lane. A column is not
 * refusable the way a grouping is (hiding it silently changes what the owner
 * chose to share), so the cell says what it holds instead: a linked item this
 * share cannot resolve.
 *
 * THE PLACEHOLDER IS A BOUNDARY, NOT A SHRUG, and the boundary is a privacy one
 * (BUG-3016). Hydrating ref+title into the share payload is not a
 * payload question but a VISIBILITY question: the target may live in a
 * collection the owner never shared, and a public viewer is anonymous, so
 * carrying the target's name would hand them the title of an unshared item
 * unless the share path runs the same per-target redaction U4 built for
 * authenticated reads. That is its own unit with its own population — every
 * share DTO that could carry a target — filed as IDEA-3066.
 *
 * The COUNT is deliberate and is not part of that exposure: it describes the
 * shared item's own field, not any unshared target.
 */
export function publicRelationText(field: Pick<FieldDef, 'type'>, value: unknown): string {
	if (!isRelationType(field.type)) return '';
	const count = relationValuesOf(field.type, value).length;
	if (count === 0) return '';
	return count === 1 ? 'Linked item' : `${count} linked items`;
}

/** The tooltip that goes with `publicRelationText` — one sentence, one place. */
export const PUBLIC_RELATION_TITLE =
	'This shared view links to another item. Its name is not part of the share.';

/**
 * The value a categorical chip (status / priority) may show, or '' (BUG-3016).
 *
 * These surfaces read a field BY NAME and then ask the VALUE's shape — "is it a
 * string" — which is the right question for a `multi_relation` (its value is an
 * array, so it falls out) and the WRONG one for a scalar `relation`, whose
 * value IS a string. A `status` retyped to `relation` therefore rendered its
 * stored item id as a status pill, title-cased.
 *
 * The chip is WITHHELD rather than resolved: a share cannot resolve a target at
 * all, and on a card the chip is a categorical summary, not the field's value.
 * Same disposition the board and list take when their lane vocabulary no longer
 * fits the field.
 */
export function categoricalChipValue(field: FieldDef | undefined, raw: unknown): string {
	if (!field || isRelationType(field.type)) return '';
	return typeof raw === 'string' ? raw : '';
}

/** Title-case a snake/kebab field key or value for display. */
export function formatLabel(value: string): string {
	return value.replace(/[_-]/g, ' ').replace(/\b\w/g, (c) => c.toUpperCase());
}

/** Stringify any field value for read-only display: arrays join, objects
 *  JSON-stringify, primitives coerce, null/undefined → ''. */
export function formatFieldValue(value: unknown): string {
	if (value === null || value === undefined) return '';
	if (Array.isArray(value)) return value.map((v) => formatFieldValue(v)).join(', ');
	if (typeof value === 'object') {
		try {
			return JSON.stringify(value);
		} catch {
			return '';
		}
	}
	return String(value);
}

/** Status/priority colors — the canonical palette from #lib/utils/fieldColors.ts,
 *  so a shared board matches the owner's view exactly. Re-exported to keep the
 *  public-share import surface unchanged. */
import { statusColor, priorityColor, hasCanonicalStatus } from '#lib/utils/fieldColors.ts';
export { statusColor, priorityColor };

/** Schema-driven color for a select-field value. Prefers the literal status
 *  vocabulary (so the canonical open/in_progress/done/blocked palette matches
 *  the owner exactly), then falls back to the schema's `terminal_options`: a
 *  value the owner marked terminal (e.g. `shipped`, `closed`, `archived`)
 *  reads as "done" green even though it isn't literally `done`. Non-terminal,
 *  non-canonical values get the neutral muted tone. This keeps colors faithful
 *  to the owner's view while honoring custom status vocabularies that the bare
 *  literal switch would miss. */
export function fieldValueColor(field: FieldDef | undefined, value: string): string {
	if (!value) return 'var(--text-muted)';
	if (field?.key === 'priority') return priorityColor(value);
	// Canonical status palette first — exact owner match.
	if (hasCanonicalStatus(value)) {
		return statusColor(value);
	}
	// Custom vocabulary: terminal options read as "done".
	if (field?.terminal_options?.includes(value)) return 'var(--accent-green)';
	return 'var(--text-muted)';
}

/** Board-column accent class — canonical implementation lives in
 *  #lib/utils/fieldColors.ts (neutral module); re-exported here so the
 *  public-share import surface is unchanged. */
export { columnAccentClassFor } from '#lib/utils/fieldColors.ts';
import { isUngrouped, laneValue } from '#lib/collections/boardColumns.ts';


/** Group `items` by `groupField` value, in option order with any extra values
 *  appended (sorted), and ungrouped ('') last when present. Mirrors
 *  ListView/BoardView grouping so a shared view preserves the owner's columns. */
export function groupItems(
	items: PublicItem[],
	groupField: string,
	optionOrder: string[]
): { value: string; items: PublicItem[] }[] {
	const buckets = new Map<string, PublicItem[]>();
	for (const opt of optionOrder) buckets.set(opt, []);

	const extras: string[] = [];
	let hasUngrouped = false;
	for (const item of items) {
		// The SAME normalise-then-ask pair the in-app views use (BUG-3053). This
		// function carried its own inlined copy of both, and it was correct — but
		// only because it stringified BEFORE testing, which is exactly the step
		// ListView skipped in one of its two passes. A third private copy of a
		// question two views had already answered differently is how that happens
		// again, so it reads the shared one now.
		const value = laneValue(item.fields[groupField]);
		if (isUngrouped(value)) {
			hasUngrouped = true;
			if (!buckets.has('')) buckets.set('', []);
			buckets.get('')!.push(item);
			continue;
		}
		if (!buckets.has(value)) {
			buckets.set(value, []);
			extras.push(value);
		}
		buckets.get(value)!.push(item);
	}

	const order = [...optionOrder, ...extras.sort()];
	if (hasUngrouped) order.push('');
	// Dedupe while preserving order (an option could also appear in extras edge cases).
	const seen = new Set<string>();
	const result: { value: string; items: PublicItem[] }[] = [];
	for (const v of order) {
		if (seen.has(v)) continue;
		seen.add(v);
		result.push({ value: v, items: buckets.get(v) ?? [] });
	}
	return result;
}

/** One field chip as a share renders it (see `fieldChips`). */
export interface FieldChip {
	field: FieldDef;
	/** What the chip prints: label-cased for a categorical value, with any suffix. */
	text: string;
	/** A relation, which a share cannot resolve; printed as a note (BUG-3016). */
	placeholder: boolean;
	color?: string;
}

// Categorical fields (status/priority/select) carry kebab/snake option keys
// the owner sees as title-cased labels, so those are label-formatted and
// coloured. Everything else is a LITERAL value (dates, IDs, slugs, URLs, free
// text) and renders verbatim: title-casing `2026-05-31` or `api_token` would
// corrupt it.
function isCategorical(field: FieldDef): boolean {
	return field.key === 'status' || field.key === 'priority' || field.type === 'select';
}

/**
 * The chips a shared item shows: schema fields carrying a value, in schema
 * order, computed fields dropped. ONE rule for both share views (TASK-2248
 * U3). The collection inline-expand and the direct item share used to
 * disagree, and the direct share printed raw keys (`in_progress`) with no
 * colour. A relation never prints its stored value, which is an item id a
 * share has no index for (BUG-3016).
 */
export function fieldChips(values: Record<string, unknown>, fields: FieldDef[]): FieldChip[] {
	const out: FieldChip[] = [];
	for (const field of visibleFields(fields)) {
		const raw = values[field.key];
		if (isRelationType(field.type)) {
			const text = publicRelationText(field, raw);
			if (text !== '') out.push({ field, text, placeholder: true });
			continue;
		}
		const value = formatFieldValue(raw);
		if (value === '') continue;
		const categorical = isCategorical(field);
		const base = categorical ? formatLabel(value) : value;
		out.push({
			field,
			text: field.suffix ? `${base} ${field.suffix}` : base,
			placeholder: false,
			color: categorical && typeof raw === 'string' ? fieldValueColor(field, raw) : undefined,
		});
	}
	return out;
}

export function coerceBaseView(value: unknown): 'list' | 'board' | 'table' | null {
 if (value === 'calendar') return 'list';
 if (value === 'kanban') return 'board';
 return value === 'list' || value === 'board' || value === 'table' ? value : null;
}
