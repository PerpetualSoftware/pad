<script lang="ts">
	import type { AdminDailyPoint } from '$lib/types';

	interface Props {
		label: string;
		points: (AdminDailyPoint & { recorded?: boolean })[];
		color?: string;
	}

	let { label, points, color = 'var(--status-blue)' }: Props = $props();
	const peak = $derived(Math.max(0, ...points.map(point => point.count)));
</script>

<figure>
	<figcaption>
		<strong>{label}</strong>
		{#if points[0]?.recorded === false}
			<span><i class="missing"></i> Not recorded</span>
		{/if}
		<span>Peak {peak}</span>
	</figcaption>
	<div class="bars" style:color>
		{#each points as point (point.date)}
			{@const missing = point.recorded === false}
			{@const title = `${label}, ${point.date}, ${missing ? 'Not recorded' : point.count}`}
			<div role="img" aria-label={title} {title}>
				{#if missing}
					<div class="missing"></div>
				{:else if point.count > 0}
					<div class="bar" style:height={`${100 * point.count / peak}%`}></div>
				{/if}
			</div>
		{/each}
	</div>
	<div class="axis">
		<span>{points[0]?.date}</span>
		<span>{points.at(-1)?.date}</span>
	</div>
</figure>

<style>
	figure {
		margin: 0;
		padding: var(--space-4);
		border: 1px solid var(--border);
		border-radius: var(--radius-lg);
		background: var(--bg-secondary);
	}
	figcaption, .axis {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: var(--space-2);
		font-size: 0.75rem;
		color: var(--text-muted);
	}
	strong { color: var(--text-primary); font-size: 0.85rem; font-weight: 600; margin-right: auto; }
	.bars {
		display: flex;
		gap: min(0.25%, 3px);
		height: 100px;
		margin: var(--space-3) 0 var(--space-2);
		border-bottom: 1px solid var(--border-strong);
	}
	.bars > div { flex: 1; display: flex; align-items: end; justify-content: center; }
	.bars > div:hover { background: var(--bg-hover); }
	.bar {
		width: 100%;
		max-width: 36px;
		min-height: 2px;
		border-radius: 2px 2px 0 0;
		background: currentColor;
	}
	.missing {
		width: 100%;
		height: 100%;
		background: repeating-linear-gradient(135deg, var(--border-strong) 0 2px, transparent 2px 5px);
	}
	i.missing { display: inline-block; width: 1em; height: 1em; vertical-align: middle; }
	.axis { justify-content: space-between; }
</style>
