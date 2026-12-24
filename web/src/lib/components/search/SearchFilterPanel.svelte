<script lang="ts" module>
	export type FilterSectionId = 'workspace' | 'collection' | 'status';

	export interface FilterOption {
		/** null is the section's "any" row (All workspaces, All types, Any status). */
		value: string | null;
		label: string;
		icon?: string;
		/** A colour for a status dot. */
		dot?: string;
		/** A hit count from the current response; absent when it has none. */
		count?: number;
	}

	export interface FilterSection {
		id: FilterSectionId;
		label: string;
		options: FilterOption[];
		selected: string | null;
	}

	export type SortMode = 'relevance' | 'updated_at';
</script>

<script lang="ts">
	// The search palette's Filter panel (TASK-5099). It holds no filter state:
	// picking a value hands it to the palette, which writes the token into the
	// query text, and the panel re-renders from the parsed query. Desktop: a
	// layer attached under the search row. Phone (<=768px): a bottom sheet with
	// 44px rows and a sticky footer. One component; the CSS switches.
	import { onMount } from 'svelte';
	import { pushEscapeHandler, runTopEscape, ESCAPE_PRIORITY } from '#lib/stores/escapeStack.ts';

	interface Props {
		id: string;
		sections: FilterSection[];
		sortMode: SortMode;
		total: number;
		/** Token syntax for the current filters, shown as a hint ("in:pad status:open"). */
		example: string;
		/** `is:open` is applied: only items not in a terminal state (TASK-5111). */
		nonTerminal: boolean;
		onpick: (section: FilterSectionId, value: string | null) => void;
		/** Toggle the `is:open` token. */
		ontoggleopen: () => void;
		onsort: (mode: SortMode) => void;
		onclear: () => void;
		onclose: () => void;
	}

	let { id, sections, sortMode, total, example, nonTerminal, onpick, ontoggleopen, onsort, onclear, onclose }: Props =
		$props();

	/** Rows shown per section before "Show N more". */
	const VISIBLE = 6;

	let rootEl = $state<HTMLElement>();
	let expanded = $state<Record<string, boolean>>({});

	function shown(s: FilterSection): FilterOption[] {
		if (expanded[s.id] || s.options.length <= VISIBLE) return s.options;
		const head = s.options.slice(0, VISIBLE);
		// The picked value stays visible even when it ranks below the cut.
		const picked = s.options.find((o) => o.value === s.selected);
		if (picked && !head.includes(picked)) head.push(picked);
		return head;
	}

	// Esc closes the panel only: the palette yields to this entry while the
	// panel is open, and a second press reaches the palette.
	$effect(() =>
		pushEscapeHandler(() => {
			onclose();
			return true;
		}, ESCAPE_PRIORITY.searchFilterPanel),
	);

	// Focus lands on the selected option of the first section.
	onMount(() => {
		const first = rootEl?.querySelector<HTMLElement>('[role="radiogroup"] [role="radio"][aria-checked="true"]');
		first?.focus();
	});

	function handleKeydown(e: KeyboardEvent) {
		if (e.key === 'Escape') {
			e.preventDefault();
			runTopEscape(e);
			return;
		}
		if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return;
		const target = e.target as HTMLElement | null;
		if (target?.getAttribute('role') !== 'radio') return;
		const group = target.closest('[role="radiogroup"]');
		if (!group) return;
		e.preventDefault();
		const radios = Array.from(group.querySelectorAll<HTMLElement>('[role="radio"]'));
		const i = radios.indexOf(target);
		const next = e.key === 'ArrowDown' ? Math.min(i + 1, radios.length - 1) : Math.max(i - 1, 0);
		radios[next]?.focus();
	}
</script>

<!-- svelte-ignore a11y_click_events_have_key_events -->
<!-- svelte-ignore a11y_no_static_element_interactions -->
<div class="fp-scrim" onclick={onclose}></div>
<div
	bind:this={rootEl}
	{id}
	class="filter-panel"
	role="dialog"
	aria-label="Filter results"
	tabindex="-1"
	onkeydown={handleKeydown}
>
	<div class="fp-head">
		<span class="fp-title">Filter</span>
		<button type="button" class="fp-link" onclick={onclear}>Clear all</button>
	</div>
	<div class="fp-sections">
		{#each sections as s (s.id)}
			{@const rows = shown(s)}
			<div class="fp-section">
				<div class="fp-section-label" id="{id}-{s.id}">{s.label}</div>
				{#if s.id === 'status'}
					<!-- A checkbox beside the status radios, not one of them:
					     is:open and status: combine by AND (TASK-5111). -->
					<button
						type="button"
						class="fp-option fp-toggle"
						class:checked={nonTerminal}
						role="checkbox"
						aria-checked={nonTerminal}
						onclick={ontoggleopen}
					>
						<span class="fp-check" aria-hidden="true">
						{#if nonTerminal}
							<svg class="fp-tick" viewBox="0 0 12 12" aria-hidden="true" focusable="false">
								<path d="M2.5 6.2 5 8.6 9.5 3.6" />
							</svg>
						{/if}
					</span>
						<span class="fp-label">Not done</span>
					</button>
				{/if}
				<div role="radiogroup" aria-labelledby="{id}-{s.id}">
					{#each rows as o (o.value ?? '')}
						{@const checked = o.value === s.selected}
						<button
							type="button"
							class="fp-option"
							class:checked
							role="radio"
							aria-checked={checked}
							tabindex={checked ? 0 : -1}
							onclick={() => onpick(s.id, o.value)}
						>
							<span class="fp-radio" aria-hidden="true"></span>
							{#if o.dot}<span class="fp-dot" style:background={o.dot} aria-hidden="true"></span>{/if}
							{#if o.icon}<span class="fp-icon" aria-hidden="true">{o.icon}</span>{/if}
							<span class="fp-label">{o.label}</span>
							{#if o.count !== undefined}<span class="fp-count">{o.count}</span>{/if}
						</button>
					{/each}
				</div>
				{#if rows.length < s.options.length}
					<button type="button" class="fp-more" onclick={() => (expanded = { ...expanded, [s.id]: true })}>
						Show {s.options.length - rows.length} more
					</button>
				{/if}
			</div>
		{/each}
	</div>
	<div class="fp-footer">
		<span class="fp-sort-label" id="{id}-sort">Sort</span>
		<div class="fp-sort" role="radiogroup" aria-labelledby="{id}-sort">
			{#each [{ v: 'relevance', l: 'Best match' }, { v: 'updated_at', l: 'Recent' }] as m (m.v)}
				<button
					type="button"
					class="fp-sort-opt"
					class:checked={sortMode === m.v}
					role="radio"
					aria-checked={sortMode === m.v}
					tabindex={sortMode === m.v ? 0 : -1}
					onclick={() => onsort(m.v as SortMode)}>{m.l}</button
				>
			{/each}
		</div>
		<button type="button" class="fp-link fp-clear-desk" onclick={onclear}>Clear all</button>
		{#if example}
			<span class="fp-example">or type <code>{example}</code></span>
		{/if}
		<button type="button" class="fp-show" onclick={onclose}>
			Show {total} result{total === 1 ? '' : 's'}
		</button>
	</div>
</div>

<style>
	.fp-scrim {
		display: none;
	}
	.filter-panel {
		margin: var(--space-2);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		background: var(--bg-tertiary);
		flex-shrink: 0;
		max-height: 50vh;
		overflow-y: auto;
	}
	.filter-panel:focus {
		outline: none;
	}
	.fp-head {
		display: none;
	}
	.fp-sections {
		display: grid;
		grid-template-columns: repeat(3, minmax(0, 1fr));
		gap: var(--space-2);
		padding: var(--space-3) var(--space-3) var(--space-2);
	}
	.fp-section-label {
		font-size: 0.72em;
		font-weight: 600;
		letter-spacing: 0.04em;
		text-transform: uppercase;
		color: var(--text-muted);
		padding: 0 var(--space-2) var(--space-1);
	}
	.fp-option {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		width: 100%;
		text-align: left;
		padding: 4px var(--space-2);
		border: 1px solid transparent;
		border-radius: var(--radius-sm);
		background: none;
		color: var(--text-secondary);
		font-size: 0.85em;
		cursor: pointer;
	}
	.fp-option:hover {
		background: var(--bg-hover);
	}
	.fp-option.checked {
		color: var(--text-primary);
		font-weight: 600;
	}
	.fp-radio {
		width: 13px;
		height: 13px;
		border-radius: 50%;
		border: 1.5px solid var(--border-strong);
		flex-shrink: 0;
		box-sizing: border-box;
	}
	.fp-option.checked .fp-radio {
		border-color: var(--accent-primary);
		background: radial-gradient(circle, var(--accent-primary) 0 3px, transparent 3.5px);
	}
	.fp-check {
		width: 13px;
		height: 13px;
		border-radius: 3px;
		border: 1.5px solid var(--border-strong);
		flex-shrink: 0;
		box-sizing: border-box;
		display: inline-flex;
		align-items: center;
		justify-content: center;
	}
	.fp-toggle.checked .fp-check {
		border-color: var(--accent-primary);
		background: var(--accent-primary);
	}
	.fp-tick {
		width: 100%;
		height: 100%;
		fill: none;
		stroke: var(--text-on-accent);
		stroke-width: 1.8;
		stroke-linecap: round;
		stroke-linejoin: round;
	}
	.fp-toggle {
		margin-bottom: var(--space-1);
	}
	.fp-dot {
		width: 6px;
		height: 6px;
		border-radius: 50%;
		flex-shrink: 0;
	}
	.fp-icon {
		flex-shrink: 0;
	}
	.fp-label {
		flex: 1;
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.fp-count {
		font-size: 0.85em;
		font-weight: 400;
		color: var(--text-muted);
		flex-shrink: 0;
	}
	.fp-more {
		border: none;
		background: none;
		padding: 4px var(--space-2);
		font-size: 0.8em;
		color: var(--text-muted);
		cursor: pointer;
	}
	.fp-more:hover {
		color: var(--text-primary);
	}
	.fp-footer {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		padding: var(--space-2) var(--space-3);
		border-top: 1px solid var(--border);
		font-size: 0.8em;
	}
	.fp-sort-label {
		color: var(--text-muted);
	}
	.fp-sort {
		display: inline-flex;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		overflow: hidden;
	}
	.fp-sort-opt {
		border: none;
		background: none;
		padding: 3px 10px;
		color: var(--text-secondary);
		cursor: pointer;
	}
	.fp-sort-opt.checked {
		background: color-mix(in srgb, var(--accent-primary) 18%, transparent);
		color: var(--text-primary);
		font-weight: 600;
	}
	.fp-link {
		border: none;
		background: none;
		padding: 3px 6px;
		color: var(--text-muted);
		cursor: pointer;
		border-radius: var(--radius-sm);
	}
	.fp-link:hover {
		color: var(--text-primary);
		background: var(--bg-hover);
	}
	.fp-example {
		margin-left: auto;
		color: var(--text-muted);
	}
	.fp-example code {
		font-family: var(--font-mono);
		color: var(--text-secondary);
	}
	.fp-show {
		display: none;
	}

	@media (max-width: 768px) {
		.fp-scrim {
			display: block;
			position: fixed;
			inset: 0;
			background: var(--scrim);
			z-index: 1;
		}
		.filter-panel {
			position: fixed;
			left: 0;
			right: 0;
			bottom: 0;
			margin: 0;
			z-index: 2;
			max-height: 85dvh;
			display: flex;
			flex-direction: column;
			border: none;
			border-radius: var(--radius-lg) var(--radius-lg) 0 0;
			background: var(--bg-secondary);
			box-shadow: 0 -16px 48px rgba(0, 0, 0, 0.45);
			padding-bottom: env(safe-area-inset-bottom, 0px);
			overflow: hidden;
		}
		.fp-head {
			display: flex;
			align-items: center;
			justify-content: space-between;
			padding: var(--space-3) var(--space-4) var(--space-2);
			flex-shrink: 0;
		}
		.fp-title {
			font-weight: 600;
		}
		.fp-head .fp-link {
			color: var(--accent-primary);
			font-size: 0.95em;
		}
		.fp-sections {
			display: block;
			overflow-y: auto;
			flex: 1;
			min-height: 0;
			padding: 0 var(--space-2);
			overscroll-behavior: contain;
		}
		.fp-section {
			padding: var(--space-2) 0;
			border-top: 1px solid var(--border);
		}
		.fp-option {
			min-height: 44px;
			font-size: 1em;
		}
		.fp-radio,
		.fp-check {
			width: 18px;
			height: 18px;
		}
		.fp-more {
			min-height: 44px;
			color: var(--accent-primary);
			font-size: 0.95em;
		}
		.fp-footer {
			flex-wrap: wrap;
			flex-shrink: 0;
			padding: var(--space-3) var(--space-4);
			font-size: 1em;
		}
		.fp-sort {
			flex: 1;
		}
		.fp-sort-opt {
			flex: 1;
			min-height: 40px;
		}
		.fp-clear-desk,
		.fp-example {
			display: none;
		}
		.fp-show {
			display: block;
			width: 100%;
			min-height: 44px;
			border: none;
			border-radius: var(--radius);
			background: var(--accent-primary);
			color: var(--text-on-accent);
			font-weight: 600;
			cursor: pointer;
		}
	}
</style>
