<script lang="ts">
	import { api } from '#lib/api/client.ts';
	import { relativeTime } from '#lib/utils/markdown.ts';
	import { activityVerb } from '#lib/activity/activityVerb.ts';
	import { parseFieldChanges } from '#lib/utils/activityChanges.ts';
	import { foldItemCards, type ItemCard } from '#lib/utils/activityEpisodes.ts';
	import EmptyState from '#lib/components/common/EmptyState.svelte';
	import type { Activity } from '#lib/types/index.ts';

	interface Props {
		activities: Activity[];
		wsSlug: string;
		username: string;
	}

	let { activities, wsSlug, username }: Props = $props();

	const rowLimit = 5;
	let expanded = $state<Record<string, boolean>>({});
	let cards = $derived(foldItemCards(activities));
	let liveCards = $derived(cards.filter((card) => card.live));
	let earlierCards = $derived(cards.filter((card) => !card.live));

	function changeText(metadata: string): string {
		try {
			const changes = JSON.parse(metadata)?.changes;
			if (typeof changes !== 'string') return '';
			return parseFieldChanges(changes)
				.map(({ field, from, to }) => `${field}: ${from} → ${to}`)
				.join(', ');
		} catch {
			return '';
		}
	}

	let checkpoints = $state<Record<string, string>>({});
	const requested = new Map<string, string>();

	$effect(() => {
		for (const card of liveCards.filter((card) => card.itemSlug).slice(0, 4)) {
			if (requested.get(card.key) === card.latest.id) continue;
			requested.set(card.key, card.latest.id);
			loadCheckpoint(card);
		}
	});

	async function loadCheckpoint(card: ItemCard) {
		if (!card.itemSlug) return;
		const eventId = card.latest.id;
		try {
			const comments = await api.comments.list(wsSlug, card.latest.document_id || card.itemRef || card.itemSlug);
			if (requested.get(card.key) !== eventId) return;
			if (!comments || comments.length === 0) return;
			let newest = comments[0];
			for (const c of comments) {
				if (c.created_at > newest.created_at) newest = c;
			}
			const line = newest.body.split('\n')[0].slice(0, 160).trim();
			if (line) checkpoints[card.key] = line;
		} catch {
			// Keep the previous checkpoint if the refresh fails.
		}
	}
</script>

{#snippet timestamp(date: string)}
	<time datetime={date} title={new Date(date).toLocaleString()}>{relativeTime(date)}</time>
{/snippet}

{#snippet itemCard(card: ItemCard)}
	{@const href = card.itemSlug && card.collectionSlug
		? `/${username}/${wsSlug}/${card.collectionSlug}/${card.itemSlug}`
		: undefined}
	{@const isExpanded = expanded[card.key] ?? false}
	<div class="episode-card" class:agent={card.actorKind === 'agent'} class:earlier={!card.live}>
		<div class="ep-main">
			{#if card.reorder}
				<span class="ep-title">{card.count} {card.count === 1 ? 'item' : 'items'}</span>
			{:else if card.key === 'workspace'}
				<span class="ep-title">Workspace</span>
			{:else}
				{#if card.itemRef && href}
					<a class="ep-ref" {href}>{card.itemRef}</a>
				{:else if card.itemRef}
					<span class="ep-ref">{card.itemRef}</span>
				{/if}
				{#if card.itemTitle && !card.itemRef && href}
					<a class="ep-title" {href}>{card.itemTitle}</a>
				{:else if card.itemTitle}
					<span class="ep-title">{card.itemTitle}</span>
				{/if}
				{#if card.collectionSlug}
					<span class="ep-collection">{card.collectionSlug}</span>
				{/if}
			{/if}
			{@render timestamp(card.latest.created_at)}
		</div>
		{#if card.live && checkpoints[card.key]}
			<div class="ep-checkpoint">latest: {checkpoints[card.key]}</div>
		{/if}
		<ul class="ep-events">
			{#each isExpanded ? card.rows : card.rows.slice(0, rowLimit) as row}
				{@const changes = changeText(row.latest.metadata)}
				<li>
					<bdi class="ep-actor" title={row.actorLabel}>{row.actorLabel}</bdi>
					<span class="ep-verb">{activityVerb(row.action).toLowerCase()}</span>
					{#if row.count > 1}
						<span>×{row.count}</span>
					{/if}
					{#if changes}
						<span class="ep-changes" title={changes}>{changes}</span>
					{/if}
					{@render timestamp(row.latest.created_at)}
				</li>
			{/each}
		</ul>
		{#if card.rows.length > rowLimit}
			<button
				type="button"
				aria-expanded={isExpanded}
				onclick={() => (expanded[card.key] = !isExpanded)}
			>
				{isExpanded ? 'Show fewer' : `Show all ${card.rows.length}`}
			</button>
		{/if}
	</div>
{/snippet}

{#if cards.length === 0}
	<EmptyState icon="~" title="No activity yet" />
{:else}
	<div class="episode-feed">
		{#if liveCards.length > 0}
			<div class="feed-section">
				<div class="section-label">
					<span class="live-dot" aria-hidden="true"></span>
					Happening now
				</div>
				<div class="cards">
					{#each liveCards as card (card.key)}
						{@render itemCard(card)}
					{/each}
				</div>
			</div>
		{/if}
		{#if earlierCards.length > 0}
			<div class="feed-section">
				<div class="section-label">Earlier</div>
				<div class="cards">
					{#each earlierCards as card (card.key)}
						{@render itemCard(card)}
					{/each}
				</div>
			</div>
		{/if}
	</div>
{/if}

<style>
	.episode-feed {
		display: flex;
		flex-direction: column;
		gap: var(--space-6);
	}

	.feed-section {
		display: flex;
		flex-direction: column;
		gap: var(--space-3);
	}

	.section-label {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		font-size: calc(11px * var(--text-scale, 1));
		font-weight: 600;
		text-transform: uppercase;
		letter-spacing: 0.06em;
		color: var(--text-muted);
	}

	.live-dot {
		width: 7px;
		height: 7px;
		border-radius: 50%;
		background: var(--accent-green);
		flex-shrink: 0;
	}

	.cards {
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
	}

	.episode-card {
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
		background: var(--card-bg);
		border: 1px solid var(--card-border);
		border-left: 3px solid transparent;
		border-radius: var(--radius-lg);
		padding: var(--space-3) var(--space-4);
	}
	.episode-card.earlier {
		background: var(--bg-secondary);
		border-color: var(--border);
		opacity: 0.85;
	}
	/* After .earlier so agent cards keep the accent edge in both sections. */
	.episode-card.agent {
		border-left-color: var(--accent-primary);
	}

	.ep-main {
		display: flex;
		align-items: baseline;
		flex-wrap: wrap;
		gap: var(--space-1) var(--space-2);
		overflow-wrap: anywhere;
	}
	.ep-collection,
	time {
		font-size: calc(12px * var(--text-scale, 1));
		color: var(--text-muted);
	}
	time {
		margin-left: auto;
		flex-shrink: 0;
		font-variant-numeric: tabular-nums;
		white-space: nowrap;
	}
	.ep-ref {
		font-family: var(--font-mono);
		font-size: calc(11px * var(--text-scale, 1));
		color: var(--accent-primary);
		background: color-mix(in srgb, var(--accent-primary) 12%, transparent);
		padding: 1px 6px;
		border-radius: 5px;
		text-decoration: none;
		max-width: 100%;
	}
	a.ep-ref:hover {
		text-decoration: underline;
	}
	a.ep-title {
		color: inherit;
	}
	a.ep-title:hover {
		text-decoration: underline;
	}
	.ep-title {
		font-size: 0.875em;
		font-weight: 600;
		color: var(--text-primary);
	}

	.ep-events {
		display: flex;
		flex-direction: column;
		gap: var(--space-1);
		margin: 0;
		padding: 0;
		list-style: none;
		font-size: calc(12.5px * var(--text-scale, 1));
		color: var(--text-muted);
	}
	.ep-events li {
		display: flex;
		align-items: baseline;
		gap: var(--space-2);
	}
	.ep-actor {
		max-width: 24ch;
		font-weight: 600;
		color: var(--text-secondary);
	}
	.ep-verb {
		overflow-wrap: anywhere;
	}
	.ep-changes {
		flex: 1 1 0;
	}
	.ep-actor,
	.ep-changes {
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.episode-card button {
		align-self: flex-start;
		background: none;
		border: none;
		padding: var(--space-1) 0;
		color: var(--accent-primary);
		font-size: calc(12px * var(--text-scale, 1));
		cursor: pointer;
	}
	.episode-card button:hover {
		text-decoration: underline;
	}

	@media (max-width: 540px) {
		.ep-events li {
			flex-wrap: wrap;
			row-gap: 0;
		}
		.ep-actor {
			max-width: min(24ch, 35%);
		}
		.ep-changes {
			order: 1;
			flex-basis: 100%;
		}
	}

	.ep-checkpoint {
		font-size: calc(12px * var(--text-scale, 1));
		font-style: italic;
		color: var(--text-secondary);
		border-left: 2px solid var(--border);
		padding-left: 10px;
		overflow-wrap: anywhere;
		display: -webkit-box;
		-webkit-line-clamp: 2;
		line-clamp: 2;
		-webkit-box-orient: vertical;
		overflow: hidden;
	}
</style>
