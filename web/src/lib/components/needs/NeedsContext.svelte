<script lang="ts">
	import { untrack } from 'svelte';
	import Button from '#lib/components/common/Button.svelte';
	import Chip from '#lib/components/common/Chip.svelte';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import type { NeedsRow } from '#lib/types/index.ts';
	import { relativeTime } from '#lib/utils/markdown.ts';
	import { loadContext, type Context } from './needsContext';
	import NeedsPreview from './NeedsPreview.svelte';

	/** The item's own body, next to the comment ids. */
	const BODY = 'item';

	interface Props {
		row: NeedsRow;
		/**
		 * What is open, for a parent that holds it: null while the context is
		 * closed, else the keys of the previews shown whole (`item` for the body, or
		 * a comment's id). Without `onopened` this component holds it.
		 */
		opened?: readonly string[] | null;
		onopened?: (full: readonly string[] | null) => void;
		/** An open context has loaded, or failed to. */
		onloaded?: () => void;
	}
	let { row, opened = null, onopened, onloaded }: Props = $props();
	const panelId = $props.id();
	let own = $state.raw<readonly string[] | null>(null);
	const full = $derived(onopened ? opened : own);
	const expanded = $derived(full !== null);
	function open(next: readonly string[] | null) {
		if (onopened) onopened(next);
		else own = next;
	}
	const showWhole = (key: string, whole: boolean) => open([...(full ?? []).filter((k) => k !== key), ...(whole ? [key] : [])]);
	const textOf = (from: Context | undefined, key: string) =>
		key === BODY ? from?.item?.content : from?.comments.find((c) => c.id === key)?.body;
	/** A preview whose text has changed is cut again. */
	function replace(next: Context | undefined) {
		const before = context;
		context = next;
		if (!before || !full) return;
		const same = full.filter((key) => textOf(before, key) === textOf(next, key));
		if (same.length < full.length) open(same);
	}
	let context = $state.raw<Context>();
	let failed = $state(false);
	let attempt = $state(0);
	// A quiet refresh replaces the objects even if nothing changed.
	const revision = $derived(JSON.stringify([row.item.seq, row.why, row.because]));
	let cachedRevision: string | undefined;

	$effect(() => {
		const version = revision;
		const wanted = expanded;
		attempt;
		if (version === cachedRevision) return;
		cachedRevision = undefined;
		failed = false;
		// NeedsRow keys this component by identity, workspace and item.
		// Keep the open preview in place until its replacement arrives.
		if (!wanted) {
			context = undefined;
			return;
		}

		let canceled = false;
		const sameIdentity = authStore.identityFence();
		const current = () => !canceled && sameIdentity();
		untrack(() => {
			loadContext(row, current).then(result => {
				if (!current()) return;
				cachedRevision = version;
				replace(result);
				onloaded?.();
			}).catch(() => {
				if (!current()) return;
				replace(undefined);
				failed = true;
				onloaded?.();
			});
		});
		return () => { canceled = true; };
	});
</script>

<div class="disclosure">
	<Button variant="ghost" size="sm" touch
		aria-label={`${expanded ? 'Hide' : 'Show'} context for ${row.item.ref}`}
		title={expanded ? 'Hide context' : 'Show context'}
		aria-expanded={expanded} aria-controls={panelId} onclick={() => open(expanded ? null : [])}>
		<svg width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
			<path d={expanded ? 'M3 6l5 5 5-5' : 'M6 3l5 5-5 5'} />
		</svg>
	</Button>
</div>
<div id={panelId} class="context" hidden={!expanded}>
	{#if expanded}
		{#if failed}
			<span role="alert">Couldn’t load context.</span>
			<Button variant="ghost" size="sm" touch onclick={() => attempt++}>Try again</Button>
		{:else if !context}
			<div class="loading" role="status">Loading context…</div>
		{:else}
			{@const opening = context.item?.content}
			{#if context.unavailable}
				<p>This comment is no longer available.</p>
			{/if}
			{#if opening?.trim()}
				{#key opening}
					<NeedsPreview {row} item={context.item} text={opening}
						full={full?.includes(BODY)} onfull={whole => showWhole(BODY, whole)} />
				{/key}
			{:else if !context.comments.length && !context.unavailable}
				<p>No description or comments.</p>
			{/if}
			{#each context.comments as comment (comment.id)}
				<div class="comment">
					<div class="byline">
						{#if row.why.rule !== 'mentioned'}<Chip size="sm">Latest comment</Chip>{/if}
						<bdi>{comment.author || comment.created_by}</bdi>
						<time datetime={comment.created_at} title={new Date(comment.created_at).toLocaleString()}>{relativeTime(comment.created_at)}</time>
						{#if row.item.path}
							<a href={`${row.item.path}?comment=${encodeURIComponent(comment.id)}`}>Open comment</a>
						{/if}
					</div>
					{#key comment.body}
						<NeedsPreview {row} item={context.item} text={comment.body} comment
							full={full?.includes(comment.id)} onfull={whole => showWhole(comment.id, whole)} />
					{/key}
				</div>
			{/each}
			{#if context.more}
				{#if row.item.path}<a href={row.item.path}>See all mentions on {row.item.ref}</a>
				{:else}More mentions on {row.item.ref}{/if}
			{/if}
		{/if}
	{/if}
</div>

<style>
	.disclosure { grid-column: 1; grid-row: 1; }
	.disclosure :global(.btn.sm) { padding: var(--space-1); }
	.context {
		grid-column: 1 / -1;
		min-width: 0;
		margin-top: var(--space-2);
		padding: var(--space-3);
		border-radius: var(--radius);
		background: var(--bg-primary);
		color: var(--text-secondary);
		font-size: 0.85rem;
	}
	.context:not([hidden]) { display: grid; grid-template-columns: minmax(0, 1fr); gap: var(--space-2); justify-items: start; }
	.context > :global(*) { max-width: 100%; }
	.loading { min-height: 3rem; color: var(--text-muted); }
	.comment { width: 100%; }
	.comment + .comment { border-top: 1px solid var(--border); padding-top: var(--space-2); }
	.byline {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-2);
		margin-bottom: var(--space-1);
		font-size: 0.78rem;
	}
	bdi { font-weight: 600; }
	time { color: var(--text-muted); }
	a { color: var(--accent-primary); }
	.byline a { margin-left: auto; }
	@media (prefers-reduced-motion: reduce) {
		.disclosure :global(.btn), .context :global(.btn) { transition: none; }
	}
</style>
