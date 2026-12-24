<script lang="ts">
	// Read-only item card for the public board/list renderers (TASK-1679).
	//
	// Strictly presentational: no links, no star, no status cycling, no drag.
	// Renders the title, ref, and a small meta row (status + priority) styled
	// for an anonymous audience. Mirrors the in-app ItemCard's visual language
	// (PLAN-2290 Phase 3: card skin tokens + tinted chip pills for
	// status/priority) without any of its coupling to page.params / mutation
	// handlers.
	//
	// Inline read-only expand (TASK-1684): the optional `onactivate` callback +
	// `expandable` flag turn the card into a button-like toggle affordance. When
	// activated, the card reveals the item's fields + sanitized markdown content
	// inline (PublicItemExpansion). When `expandable`/`onactivate` are omitted
	// (the default), the card is an inert <div> — no interactivity is implied.
	import type { FieldDef } from '#lib/types/index.ts';
	import type { PublicItem } from './shareView';
	import { findField, formatLabel, fieldValueColor, categoricalChipValue } from './shareView';
	import PublicItemExpansion from './PublicItemExpansion.svelte';

	interface Props {
		item: PublicItem;
		fields: FieldDef[];
		/** When true (and onactivate is set), the card advertises itself as an
		 *  expand toggle affordance. */
		expandable?: boolean;
		/** Fired when an expandable card is activated (click / Enter / Space). */
		onactivate?: (item: PublicItem) => void;
		/** `key` of the currently-expanded item; when it matches this card's
		 *  item, the inline expansion renders. */
		expandedKey?: string;
		/** Returns pre-sanitized HTML for the item's markdown body (route-owned
		 *  marked() + sanitizeMarkdownHtml pipeline). */
		renderContent?: (item: PublicItem) => string;
	}

	let { item, fields, expandable = false, onactivate, expandedKey = '', renderContent }: Props =
		$props();

	let interactive = $derived(expandable && !!onactivate);
	let expanded = $derived(interactive && expandedKey === item.key);
	let panelId = $derived(`pub-exp-${item.key.replace(/[^a-zA-Z0-9_-]/g, '-')}`);

	let statusFieldDef = $derived(findField(fields, 'status'));
	let priorityFieldDef = $derived(findField(fields, 'priority'));
	// Asking the SCHEMA, not only the value's shape (BUG-3016): a `status`
	// retyped to a scalar `relation` still holds a string, so the value test
	// alone let an item id render as a status pill. See `categoricalChipValue`.
	let status = $derived(categoricalChipValue(statusFieldDef, item.fields.status));
	let priority = $derived(categoricalChipValue(priorityFieldDef, item.fields.priority));

	function activate() {
		if (interactive) onactivate?.(item);
	}

	function onKey(e: KeyboardEvent) {
		if (!interactive) return;
		if (e.key === 'Enter' || e.key === ' ') {
			e.preventDefault();
			onactivate?.(item);
		}
	}
</script>

<div class="public-card-wrap" class:expanded>
	<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
	<!-- `role` and `tabindex` are correlated at runtime: when tabindex is 0 the
	     role is always 'button' (both gated by `interactive`), so the element is
	     focusable only when it is genuinely interactive. The analyzer can't see
	     that correlation. -->
	<div
		class="public-card"
		class:interactive
		role={interactive ? 'button' : undefined}
		tabindex={interactive ? 0 : undefined}
		aria-expanded={interactive ? expanded : undefined}
		aria-controls={interactive && expanded ? panelId : undefined}
		onclick={interactive ? activate : undefined}
		onkeydown={interactive ? onKey : undefined}
	>
		{#if item.ref}
			<div class="card-top">
				<span class="card-ref">{item.ref}</span>
			</div>
		{/if}

		<div class="card-title">{item.title}</div>

		{#if (statusFieldDef && status) || (priorityFieldDef && priority)}
			<div class="card-meta">
				{#if statusFieldDef && status}
					<span class="meta-status" style:--chip-c={fieldValueColor(statusFieldDef, status)}>
						{formatLabel(status)}
					</span>
				{/if}
				{#if priorityFieldDef && priority}
					<span class="meta-priority" style:--chip-c={fieldValueColor(priorityFieldDef, priority)}>
						{formatLabel(priority)}
					</span>
				{/if}
			</div>
		{/if}
	</div>

	{#if expanded}
		<PublicItemExpansion
			{item}
			{fields}
			html={renderContent?.(item) ?? ''}
			id={panelId}
		/>
	{/if}
</div>

<style>
	.public-card-wrap {
		min-width: 0;
	}

	/* Card skin — same tokens as the in-app ItemCard (PLAN-2290 Phase 3) so a
	   shared board card looks like the owner's. */
	.public-card {
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
		background: var(--card-bg, var(--bg-primary));
		border: 1px solid var(--card-border, var(--border));
		border-radius: var(--radius-lg);
		box-shadow: var(--shadow-card, none);
		padding: var(--space-3) var(--space-4);
		min-width: 0;
	}

	.public-card-wrap.expanded .public-card {
		border-bottom: none;
		border-radius: var(--radius-lg) var(--radius-lg) 0 0;
	}

	.public-card.interactive {
		cursor: pointer;
		transition: background 0.1s, border-color 0.1s;
	}

	.public-card.interactive:hover {
		border-color: var(--border-strong, var(--border));
	}

	.public-card.interactive:focus-visible {
		outline: 2px solid var(--accent-primary, var(--accent-blue));
		outline-offset: -2px;
	}

	.card-top {
		display: flex;
		align-items: center;
		gap: var(--space-2);
	}

	.card-ref {
		font-family: var(--font-mono);
		font-size: 0.72em;
		color: var(--text-muted);
		font-weight: 400;
		white-space: nowrap;
	}

	.card-title {
		font-size: 0.92em;
		color: var(--text-primary);
		line-height: 1.45;
		font-weight: 600;
		overflow-wrap: anywhere;
		min-width: 0;
	}

	.card-meta {
		display: flex;
		align-items: center;
		gap: 5px;
		flex-wrap: wrap;
		min-width: 0;
	}

	/* Status/priority read as tinted chip pills — the in-app Chip primitive's
	   `sm` metrics (padding 1px 6px, radius 6px, 0.8em/500) without its
	   interactivity. `--chip-c` is set inline from fieldValueColor so custom
	   terminal vocabularies keep the owner's palette. */
	.meta-status,
	.meta-priority {
		display: inline-flex;
		align-items: center;
		padding: 1px 6px;
		border-radius: 6px;
		font-size: 0.8em;
		font-weight: 500;
		line-height: 1.5;
		white-space: nowrap;
		background: color-mix(in srgb, var(--chip-c, var(--accent-gray)) var(--chip-alpha, 16%), transparent);
		color: color-mix(in srgb, var(--chip-c, var(--accent-gray)) var(--chip-text-mix, 100%), #000);
	}
</style>
