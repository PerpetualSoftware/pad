<script lang="ts">
	import { rawText, readAs, safeText } from '#lib/fields/fieldShape.ts';
	import type { Item, Collection, FieldDef } from '#lib/types/index.ts';
	import { isRelationType, relationValuesOf } from '#lib/items/relationFieldTypes.ts';
	import { narrowRelationRow, relationChipFor, UNRESOLVED_TITLE } from '#lib/collections/relationGroups.ts';
	import { localIndex } from '#lib/stores/localIndex.svelte.ts';
	import { collectionStore } from '#lib/stores/collections.svelte.ts';
	import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
	import { parseSchema, parseFields, formatItemRef, itemUrlId } from '#lib/types/index.ts';
	import { itemComparator, isReorderable, type SortMode } from '#lib/collections/itemSort.ts';
	import { laneOrderAfterMove, disabledDirections, type ReorderDirection } from '#lib/collections/reorder.ts';
	import { page } from '$app/state';
	import { canonicalValueColor, formatFieldLabel as formatLabel } from '#lib/utils/fieldColors.ts';
	import Chip from '#lib/components/common/Chip.svelte';
	import StatusPicker from './StatusPicker.svelte';
	import EmptyState from '../common/EmptyState.svelte';
	import ItemActionsMenu from './ItemActionsMenu.svelte';

	interface Props {
		items: Item[];
		collection: Collection;
		wsSlug?: string;
		onStatusChange?: (item: Item, newStatus: string) => void | Promise<void>;
		oncreate?: () => void;
		itemProgress?: Record<string, { total: number; done: number }>;
		progressLabel?: string;
		/**
		 * Reorder plumbing (IDEA-1898). Unlike List/Board, the table had no
		 * manual-order surface — it only column-header-sorts ephemerally. To
		 * support the reorder menu it now honors the page-wide `sortMode`
		 * (manual ⇒ stored sort_order) when no column-header sort is active,
		 * and persists moves through `onReorder`.
		 */
		onReorder?: (updates: { slug: string; sort_order: number }[], movedId?: string) => void;
		canEdit?: boolean;
		preserveOrder?: boolean;
		sortMode?: SortMode;
		sortReversed?: boolean;
		/**
		 * Opt-in split-pane open (PLAN-2105 / TASK-2111). When set, a plain
		 * left-click on the title link opens the item in the collection page's
		 * detail pane; modifier/middle clicks fall through to the `href`
		 * (full-page popout). Omitted everywhere except the collection page.
		 */
		onItemOpen?: (item: Item) => void;
		/**
		 * Reports the ids of the rows this view RENDERS, in on-screen order
		 * (BUG-3492). The page's j/k step this list: re-deriving the order
		 * there had the list rendered in sortMode order while j/k walked
		 * `filteredItems` (updated order), so j landed on a row that was not
		 * the one below.
		 */
		onOrderRendered?: (ids: string[]) => void;
		/**
		 * Highlights the row whose detail pane is open (PLAN-2105 / TASK-2112),
		 * mirroring the focused-row marker List/Board already show. Null =
		 * nothing highlighted.
		 */
		focusedItemId?: string | null;
	}

	let {
		items,
		collection,
		wsSlug = '',
		onStatusChange,
		oncreate,
		itemProgress,
		progressLabel,
		onReorder,
		canEdit = true,
		preserveOrder = false,
		sortMode = 'manual',
		sortReversed = false,
		onItemOpen,
		onOrderRendered,
		focusedItemId = null
	}: Props = $props();

	// Split-pane row-click interception (PLAN-2105 / TASK-2111). Mirrors
	// ItemCard: only a plain left-click opens the pane; modifier/middle
	// clicks fall through to the native <a href> (full-page popout / SSR /
	// right-click-copy).
	function handleTitleClick(e: MouseEvent, item: Item) {
		if (!onItemOpen) return;
		if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
		if (e.defaultPrevented) return;
		e.preventDefault();
		onItemOpen(item);
	}

	let resolvedWsSlug = $derived(wsSlug || page.params.workspace || '');
	let resolvedUsername = $derived(page.params.username || '');
	let schema = $derived(parseSchema(collection));
	let visibleFields = $derived(schema.fields.filter((f) => !f.computed));

	/**
	 * Resolving a relation CELL, with the same two narrowings every other
	 * relation surface uses (BUG-3016).
	 *
	 * The table was the fifth and last surface in the relation family still
	 * printing the stored value: a relation holds an item ID, so a column showed
	 * a UUID where the properties chip, the board lane, the list group heading
	 * and the filter chip all show `REF · title`. It resolves through the SAME
	 * `narrowRelationRow` those four call — id-only (never slug) and scoped to
	 * the field's declared target collection — because a private copy of those
	 * rules shows up as two surfaces disagreeing about what one id is called.
	 */
	let knownCollectionSlugs = $derived(new Set(collectionStore.collections.map((c) => c.slug)));
	let resolveRelation = $derived((id: string, declaredCollection: string | undefined) =>
		resolvedWsSlug
			? narrowRelationRow(
					localIndex.findByIdOrSlug(resolvedWsSlug, id),
					id,
					declaredCollection,
					knownCollectionSlugs,
				)
			: null,
	);

	let sortKey = $state('');
	let sortDir = $state<'asc' | 'desc'>('asc');

	/** A header's aria-sort: set on the sorted column, absent on the rest. */
	function ariaSort(key: string): 'ascending' | 'descending' | undefined {
		if (sortKey !== key) return undefined;
		return sortDir === 'asc' ? 'ascending' : 'descending';
	}

	let sortedItems = $derived.by(() => {
		// No column-header sort active: fall back to the page-wide sort so
		// the table reflects the same order as List/Board (manual ⇒ stored
		// sort_order). `preserveOrder` (search active) keeps the parent's
		// relevance order untouched.
		if (!sortKey) {
			return preserveOrder ? items : [...items].sort(itemComparator(sortMode, collection, sortReversed));
		}

		const sorted = [...items].sort((a, b) => {
			let aVal: any;
			let bVal: any;

			if (sortKey === 'title') {
				aVal = a.title;
				bVal = b.title;
			} else {
				const aFields = parseFields(a);
				const bFields = parseFields(b);
				aVal = aFields[sortKey] ?? '';
				bVal = bFields[sortKey] ?? '';
			}

			if (typeof aVal === 'number' && typeof bVal === 'number') {
				return sortDir === 'asc' ? aVal - bVal : bVal - aVal;
			}

			// safeText (BUG-3052): String threw on a stored `{"toString":0}`, which
			// broke the whole sort, and so the table.
			const aStr = safeText(aVal).toLowerCase();
			const bStr = safeText(bVal).toLowerCase();
			const cmp = aStr.localeCompare(bStr);
			return sortDir === 'asc' ? cmp : -cmp;
		});

		return sorted;
	});

	// The rows on screen, in order, for the page's j/k (BUG-3492).
	$effect(() => {
		onOrderRendered?.(sortedItems.map((i) => i.id));
	});

	function toggleSort(key: string) {
		if (sortKey === key) {
			sortDir = sortDir === 'asc' ? 'desc' : 'asc';
		} else {
			sortKey = key;
			sortDir = 'asc';
		}
	}

	// Reorder is only meaningful in manual sort with no column-header
	// override (a column sort would immediately re-order the rows) and not
	// while search preserves relevance order. A column-header click thus
	// transparently hides the menu until the user clears it back to the
	// default (manual) order. The table is a flat list, so the group is the
	// whole displayed set.
	let canReorder = $derived(canEdit && isReorderable(sortMode, sortReversed) && !sortKey && !preserveOrder && !!onReorder);

	function reorderItem(item: Item, dir: ReorderDirection) {
		if (!onReorder) return;
		const lane = laneOrderAfterMove(sortedItems, item.id, dir);
		if (lane.length > 0) onReorder(lane, item.id);
	}

	function relativeTime(dateStr: string): string {
		const now = Date.now();
		const then = new Date(dateStr).getTime();
		const diff = now - then;
		const minutes = Math.floor(diff / 60000);
		if (minutes < 1) return 'just now';
		if (minutes < 60) return `${minutes}m ago`;
		const hours = Math.floor(minutes / 60);
		if (hours < 24) return `${hours}h ago`;
		const days = Math.floor(hours / 24);
		if (days < 30) return `${days}d ago`;
		return new Date(dateStr).toLocaleDateString();
	}

	/**
	 * Virtualization (TASK-1348 / PLAN-1343 Phase 1).
	 *
	 * Each row gets `content-visibility: auto` so the browser skips
	 * layout/style/paint for off-screen rows. The catch: CSS
	 * Containment L2 §4.4 makes layout/paint containment a no-op on
	 * internal table boxes (table-row, table-cell, etc.), and
	 * content-visibility's skip behavior depends on size containment,
	 * which also no-ops on table rows. So the table-row branch of CSS
	 * Containment defeats the trick that worked for ListView (PR #488)
	 * and BoardView (PR #489).
	 *
	 * Fix: render the table as a CSS Grid (`<div role="table">` /
	 * `<div role="row">`) instead of `<table>`. The grid layout
	 * preserves the table's column alignment, sticky header, hover
	 * states, and visual fidelity. Rows are no longer "internal table
	 * boxes," so content-visibility / containment apply normally. ARIA
	 * roles preserve assistive-tech semantics (PR #490 traced the spec citation to this conclusion).
	 *
	 * The grid template is built dynamically because `visibleFields`
	 * depends on the collection schema. Fixed-width Ref / Updated
	 * columns bracket a `minmax(200px, 1fr)` Title and `auto`-sized
	 * field columns, matching the pre-refactor `.col-*` widths.
	 */
	/* Field columns are EXTRINSIC (minmax + fr, no `auto`): every row
	 * resolves the same track list against the same width, so per-row
	 * `grid-template-columns: inherit` aligns identically WITHOUT subgrid.
	 * That matters because content-visibility:auto implies layout
	 * containment, which disables subgrid on the same element per spec —
	 * rows collapsed to a single stacked column in Chromium (TASK-2208). */
	let gridTemplate = $derived(
		[
			'70px',
			'minmax(200px, 1fr)',
			...visibleFields.map(() => 'minmax(90px, 0.55fr)'),
			'90px',
			...(canReorder ? ['44px'] : [])
		].join(' ')
	);
</script>

{#snippet relationCell(field: FieldDef, raw: unknown)}
	<!--
		A relation cell, in the chip vocabulary the rest of the app already uses
		(BUG-3016). The invariant, the same one `FieldEditor`'s chip states: a raw
		item ID never reaches the user. One chip for a `relation`, N in stored
		order for a `multi_relation`, an empty cell for no value.

		No link. The row's title is already the navigation affordance here, and a
		link inside a row that itself opens the item on click is two targets for
		one gesture — `FieldEditor` links because its chip is the only way there.
	-->
	{@const values = relationValuesOf(field.type, raw)}
	{#if values.length === 0}
		<span class="cell-value"></span>
	{:else}
		<span class="cell-relations">
			{#each values as value, i (value + '@' + i)}
				{@const chip = relationChipFor(value, (id) => resolveRelation(id, field.collection))}
				{#if !chip}
					<!-- Filtered above; the arm exists so a null can never fall through as blank. -->
				{:else if chip.state === 'unresolved'}
					<span class="cell-relation is-unresolved" title={UNRESOLVED_TITLE}>
						{chip.label}
					</span>
				{:else}
					<span class="cell-relation" class:is-deleted={chip.state === 'deleted'} title={chip.state === 'deleted' ? 'This item has been deleted.' : undefined}>
						{#if chip.ref}<span class="cell-relation-ref">{chip.ref}</span>{/if}
						<span class="cell-relation-title">{chip.title ?? ''}</span>
						{#if chip.state === 'deleted'}<span class="cell-relation-note">(deleted)</span>{/if}
					</span>
				{/if}
			{/each}
		</span>
	{/if}
{/snippet}

{#if items.length === 0}
	<EmptyState {collection} wsSlug={resolvedWsSlug} {oncreate} />
{:else}
<div class="table-scroll">
	<div class="table-view" role="table" style:grid-template-columns={gridTemplate}>
		<div class="table-row table-header" role="row">
			<div class="table-cell col-ref" role="columnheader">Ref</div>
			<!-- aria-sort on the ACTIVE header only (TASK-2237, audit C29): the
			     arrow was the only sign of the sort, and only to the eye. -->
			<div class="table-cell col-title" role="columnheader" aria-sort={ariaSort('title')}>
				<button class="sort-btn" onclick={() => toggleSort('title')}>
					<span class="header-label">Title</span>{#if sortKey === 'title'}<span class="sort-arrow" aria-hidden="true">{sortDir === 'asc' ? '↑' : '↓'}</span>{/if}
				</button>
			</div>
			{#each visibleFields as field (field.key)}
				<div class="table-cell" role="columnheader" aria-sort={ariaSort(field.key)}>
					<!-- BUG-2837: the label wraps to two lines, then ellipsis, and is
					     clipped to its column; the full text is the button's title. The
					     sort arrow is its own span, so a clamped label never hides it. -->
					<button class="sort-btn" title={field.label || field.key} onclick={() => toggleSort(field.key)}>
						<span class="header-label">{field.label || field.key}</span>{#if sortKey === field.key}<span class="sort-arrow" aria-hidden="true">{sortDir === 'asc' ? '↑' : '↓'}</span>{/if}
					</button>
				</div>
			{/each}
			<div class="table-cell col-updated" role="columnheader">Updated</div>
			{#if canReorder}
				<div class="table-cell col-actions" role="columnheader"><span class="sr-only">Reorder</span></div>
			{/if}
		</div>
		{#each sortedItems as item, i (item.id)}
			{@const fields = parseFields(item)}
			<div class="table-row" class:focused={focusedItemId === item.id} role="row" data-item-key={itemUrlId(item)} data-item-slug={item.slug}>
				<div class="table-cell col-ref" role="cell"><span class="ref">{formatItemRef(item) ?? ''}</span></div>
				<div class="table-cell col-title" role="cell">
					<a href="/{resolvedUsername}/{resolvedWsSlug}/{collection.slug}/{itemUrlId(item)}" class="title-link" onclick={(e) => handleTitleClick(e, item)}>{item.title}</a>
					{#if itemProgress?.[item.id]}
						{@const p = itemProgress[item.id]}
						<div class="cell-progress">
							<div class="cell-progress-bar"><div class="cell-progress-fill" style:width="{Math.round((p.done / p.total) * 100)}%"></div></div>
							<span class="cell-progress-text">{p.done}/{p.total}</span>
						</div>
					{/if}
				</div>
				{#each visibleFields as field (field.key)}
					<div class="table-cell" role="cell">
						<!--
							SHAPE, not truthiness (BUG-3041): `field.options` survives a
							retype in the schema editor, so a `status` that is now a
							`multi_relation` still takes this arm, with an ARRAY as its
							value. The chip used to render it and the row threw. A
							non-string falls through to the plain-text arm, which is
							honest about holding something this chip cannot describe.

							ABSENT is admitted alongside a string, and that is not
							sloppiness — it is the affordance this arm exists for. With
							no status stored, the chip renders empty and CLICKING IT sets
							the first option, which is how a row gets its first status.
							The first version of this gate required a string outright and
							silently removed that setter, making `{}` and `{status:''}`
							behave differently for no reason a user could see (an
							enumeration reproduced the difference).
						-->
						<!--
							THE RELATION ARM COMES FIRST, and that ordering is load-bearing
							twice over (BUG-3016). `field.options` survives a retype in the
							schema editor (BUG-3041), so a field keyed `status` that is NOW a
							relation still satisfies the status arm's guard — its value is a
							string — and rendered a clickable status chip whose click writes a
							STATUS STRING into a relation field. That is the defect the board
							and list already withhold their status chip for, arriving here
							through the column rather than through the lane. Asking the SCHEMA
							first answers both: the id never renders, and the setter is not
							offered for a field it cannot write.
						-->
						{#if isRelationType(field.type)}
							{@render relationCell(field, fields[field.key])}
						{:else if field.key === 'status' && field.options?.length && onStatusChange && workspaceStore.canEditItem(item) && (fields[field.key] == null || typeof fields[field.key] === 'string')}
							<!-- BUG-3157: a picker, never a one-tap cycle — see StatusPicker. -->
							<StatusPicker
								value={fields[field.key] ?? ''}
								options={field.options}
								onselect={(next) => onStatusChange(item, next)}
							/>
						{:else if field.options && typeof fields[field.key] === 'string' && fields[field.key]}
							{@const chipColor = canonicalValueColor(fields[field.key])}
							{#if chipColor}
								<Chip size="sm" color={chipColor}>{formatLabel(fields[field.key])}</Chip>
							{:else}
								<span class="cell-value">{fields[field.key]}</span>
							{/if}
						{:else}
							<!-- safeText (BUG-3052): Svelte's text conversion threw on a
							     stored `{"toString":0}` and took the table down. A value
							     whose shape does not match its declared type (unit 2)
							     shows its raw stored text, marked, as FieldEditor does:
							     an object no longer reads `[object Object]`, and `"5"`
							     under a number is visibly not the number 5. -->
							{@const cellShape = readAs(fields[field.key], field.type)}
							{#if cellShape.ok}
								<span class="cell-value">{safeText(fields[field.key])}</span>
							{:else}
								<span class="cell-value cell-mismatch" title="Doesn't match the field type ({field.type})">{rawText(fields[field.key])}<span class="sr-only"> (doesn't match the field type {field.type})</span></span>
							{/if}
						{/if}
					</div>
				{/each}
				<div class="table-cell col-updated" role="cell"><span class="cell-date">{relativeTime(item.updated_at)}</span></div>
				{#if canReorder}
					<div class="table-cell col-actions" role="cell">
						<!-- The column is the table's (collection-level); the menu is
						     the row's, since an item grant beats a collection grant and
						     a view-only row cannot be moved (BUG-3259). -->
						{#if workspaceStore.canEditItem(item)}
							<ItemActionsMenu
								{item}
								label={item.title}
								disabledDirs={disabledDirections(i, sortedItems.length)}
								onReorder={(dir) => reorderItem(item, dir)}
							/>
						{/if}
					</div>
				{/if}
			</div>
		{/each}
	</div>
</div>
{/if}

<style>
	/*
	 * The table's scroller, in BOTH axes (BUG-3164). The collection page makes
	 * this fill the list's visible region in table view, so the rows scroll
	 * vertically HERE and the sticky header row sticks against it. It was
	 * `overflow-x: auto` alone, which computes to auto vertically anyway, so
	 * this box was already the header's scroll container, but it never
	 * scrolled vertically (the page did) and `top: 0` never engaged.
	 * `min-height` keeps a few rows on screen when the page header above takes
	 * most of a short viewport; the list column scrolls in that case.
	 */
	.table-scroll {
		overflow: auto;
		flex: 1 1 auto;
		min-height: 12rem;
		-webkit-overflow-scrolling: touch;
	}

	.table-view {
		display: grid;
		/* grid-template-columns is set inline via style:grid-template-columns
		   because the column count depends on the collection schema. */
		width: 100%;
		font-size: 0.88em;
	}

	/*
	 * Rows inherit the parent's (fully extrinsic) column template instead
	 * of using subgrid: content-visibility:auto implies layout containment,
	 * which DISABLES subgrid on the same element per spec — every row
	 * collapsed to a single stacked column in Chromium (TASK-2208). With
	 * no `auto` tracks in the template, `inherit` yields pixel-identical
	 * columns on every row, and rows stay the unit content-visibility
	 * can skip.
	 */
	.table-row {
		display: grid;
		grid-template-columns: inherit;
		grid-column: 1 / -1;
		border-bottom: 1px solid var(--border-subtle, var(--border));
	}

	.table-row.table-header {
		position: sticky;
		top: 0;
		background: var(--bg-primary);
		z-index: 1;
		border-bottom: 2px solid var(--border);
	}

	/*
	 * Virtualization rule. Applies to every body row (the header row is
	 * excluded so sticky positioning isn't fought by paint skipping).
	 *
	 *   - content-visibility: auto — engine skips work when off-screen
	 *   - contain-intrinsic-size: auto 36px — placeholder height for
	 *     unrendered rows; the `auto` keyword caches measured heights
	 *     so rows with progress bars or wrapped titles keep their real
	 *     size on re-entry
	 *
	 * No DnD, no protruding badges, no absolute-positioned overflow on
	 * cells, so no `overflow-clip-margin` escape hatch is required (cf.
	 * PR #489's pr-badge handling on BoardView).
	 */
	.table-row:not(.table-header) {
		content-visibility: auto;
		contain-intrinsic-size: auto 36px;
	}

	.table-row:not(.table-header):hover {
		background: var(--bg-hover);
	}

	/* Highlight the row whose detail pane is open (PLAN-2105 / TASK-2112).
	   Violet tint + left accent bar — the table-row adaptation of ItemCard's
	   selected ring (PLAN-2290 Phase 3). E2E asserts the .focused CLASS, not
	   these styles — keep the class name stable. */
	.table-row:not(.table-header).focused {
		background: color-mix(in srgb, var(--accent-primary, var(--accent-blue)) 7%, transparent);
		box-shadow: inset 2px 0 0 var(--accent-primary, var(--accent-blue));
	}

	.table-cell {
		padding: var(--space-2) var(--space-3);
		display: flex;
		align-items: center;
		gap: var(--space-2);
		min-width: 0;
	}

	/* BUG-2837: header labels WRAP, to two lines at most, and are clipped to
	   their column. They used to be nowrap with nothing clipping them, and field
	   columns are extrinsic (minmax(90px, 0.55fr), for row alignment), so a label
	   wider than its column painted over the next one. Bottom-aligned, so one-
	   and two-line labels share a baseline; the row takes the tallest label's
	   height, and the sticky header's own background still covers the rows. */
	.table-header .table-cell {
		font-weight: 600;
		font-size: 0.85em;
		color: var(--text-secondary);
		align-items: flex-end;
	}

	.sort-btn {
		background: none;
		border: none;
		color: inherit;
		font: inherit;
		font-weight: 600;
		cursor: pointer;
		padding: 0;
		text-align: left;
		display: flex;
		align-items: flex-end;
		gap: 4px;
		min-width: 0;
		max-width: 100%;
	}

	.header-label {
		display: -webkit-box;
		-webkit-box-orient: vertical;
		-webkit-line-clamp: 2;
		line-clamp: 2;
		overflow: hidden;
		overflow-wrap: anywhere;
		min-width: 0;
	}

	.sort-arrow {
		flex-shrink: 0;
	}

	/* The Title column is a COLUMN flexbox (.col-title), where align-items is
	   horizontal: bottom-align its header label with justify-content, or Title
	   sits one line above a two-line neighbor, and keep it at the left edge,
	   over the titles, against the header cells' flex-end above. */
	.table-header .col-title {
		justify-content: flex-end;
		align-items: flex-start;
	}

	.sort-btn:hover {
		color: var(--accent-blue);
	}

	/* .col-ref and .col-updated widths come from grid-template-columns;
	   .col-title only needs the column-stack treatment for its progress bar. */
	.col-title { min-width: 0; flex-direction: column; align-items: flex-start; }

	.ref {
		font-family: var(--font-mono);
		font-size: 0.85em;
		color: var(--text-muted);
	}

	.title-link {
		color: var(--text-primary);
		text-decoration: none;
		font-weight: 500;
	}

	.title-link:hover {
		color: var(--accent-blue);
	}

	.cell-value {
		color: var(--text-secondary);
		font-size: 0.9em;
	}

	/* A value whose shape does not match its declared type (BUG-3052 unit 2):
	   raw stored text, set apart so it does not read as a well-typed value. */
	.cell-mismatch {
		font-family: var(--font-mono);
		text-decoration: underline dotted var(--text-muted);
		cursor: help;
	}

	/* Relation cells (BUG-3016). Same vocabulary as the properties chip, sized
	   for a table cell: a single row that ellipsises rather than wrapping, so a
	   long title cannot change the row's height. */
	.cell-relations {
		display: flex;
		align-items: baseline;
		gap: var(--space-1);
		min-width: 0;
		overflow: hidden;
	}

	.cell-relation {
		display: inline-flex;
		align-items: baseline;
		gap: var(--space-1);
		min-width: 0;
		padding: 1px var(--space-2);
		border-radius: var(--radius-sm);
		background: var(--bg-hover);
		color: var(--text-primary);
		font-size: 0.85em;
		white-space: nowrap;
	}

	.cell-relation-ref {
		flex-shrink: 0;
		color: var(--text-muted);
		font-family: var(--font-mono);
		font-size: 0.94em;
	}

	.cell-relation-title {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.cell-relation.is-deleted,
	.cell-relation.is-unresolved {
		color: var(--text-muted);
	}

	.cell-relation-note {
		flex-shrink: 0;
		font-style: italic;
	}

	/* Status + recognized select values render as Chip primitives now
	   (tinted pills per the refresh mock); the status chip is a
	   picker trigger (BUG-3157). */

	.cell-date {
		font-size: 0.8em;
		color: var(--text-muted);
		white-space: nowrap;
	}

	.cell-progress {
		display: flex;
		align-items: center;
		gap: 4px;
		margin-top: 2px;
		width: 100%;
	}

	.cell-progress-bar {
		flex: 1;
		height: 3px;
		background: var(--bg-tertiary);
		border-radius: 2px;
		max-width: 60px;
	}

	.cell-progress-fill {
		height: 100%;
		background: var(--accent-green);
		border-radius: 2px;
	}

	.cell-progress-text {
		font-size: 0.7em;
		color: var(--text-muted);
	}

	.col-actions {
		justify-content: center;
		padding-left: 0;
		padding-right: var(--space-2);
	}

	.sr-only {
		position: absolute;
		width: 1px;
		height: 1px;
		padding: 0;
		margin: -1px;
		overflow: hidden;
		clip: rect(0, 0, 0, 0);
		white-space: nowrap;
		border: 0;
	}
</style>
