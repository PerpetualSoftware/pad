<script lang="ts">
	import { onMount } from 'svelte';
	import { api } from '#lib/api/client.ts';
	import ContentSkeleton from '#lib/components/common/ContentSkeleton.svelte';
	import PageHeader from '#lib/components/common/PageHeader.svelte';
	import SegmentedControl from '#lib/components/common/SegmentedControl.svelte';
	import type { AdminAnalytics, AdminDailyPoint } from '#lib/types/index.ts';
	import DailyBars from './DailyBars.svelte';
	import { analyticsHistory } from './history';

	const ranges = [7, 30, 90] as const;
	type Days = typeof ranges[number];
	const windows = ranges.map(days => ({ value: String(days), label: `${days} days` }));
	const refusalLabels = {
		disabled: 'Signup switched off',
		rate_limited: 'Rate limited',
		network_cap: 'Network daily cap',
		hourly_cap: 'Hourly cap',
		terms_not_accepted: 'Terms not accepted'
	};
	const surfaces = [
		{ key: 'web', label: 'Web', color: 'var(--status-blue)' },
		{ key: 'app', label: 'App', color: 'var(--accent-green)' },
		{ key: 'cli', label: 'CLI', color: 'var(--accent-amber)' },
		{ key: 'agent', label: 'Agent', color: 'var(--accent-purple)' }
	];

	let days = $state<Days>(30);
	let data = $state.raw<AdminAnalytics | null>(null);
	let error = $state('');
	let latestRequest = 0;

	async function load(windowDays: Days) {
		const request = ++latestRequest;
		days = windowDays;
		data = null;
		error = '';
		try {
			const result = await api.admin.getAnalytics(windowDays);
			if (request === latestRequest) data = result;
		} catch (e) {
			if (request === latestRequest) {
				error = e instanceof Error && e.message ? e.message : 'Failed to load analytics';
			}
		}
	}

	onMount(() => { load(days); });

	function total(points: AdminDailyPoint[]) {
		return points.reduce((sum, point) => sum + point.count, 0);
	}
</script>

<svelte:head>
	<title>Analytics - Pad Admin</title>
</svelte:head>

{#snippet stat(label: string, count: number)}
	<div class="card stat">
		<dt>{label}</dt>
		<dd>{count}</dd>
	</div>
{/snippet}

<div>
	<PageHeader title="Analytics">
		{#snippet actions()}
			<SegmentedControl
				label="Analytics window"
				options={windows}
				value={String(days)}
				onchange={value => load(Number(value) as Days)}
			/>
			{#if data}
				<time datetime={data.generated_at}>
					Updated {new Date(data.generated_at).toLocaleTimeString('en-US', { hour: 'numeric', minute: '2-digit' })}
				</time>
			{/if}
		{/snippet}
	</PageHeader>

	{#if error}
		<div class="card error" role="alert">
			{error}
			<button onclick={() => load(days)}>Retry</button>
		</div>
	{:else if !data}
		<ContentSkeleton variant="page" />
	{:else}
		{@const { signups, active, usage, plans } = data}
		{@const live = signups.unclaimed_live}
		{@const history = analyticsHistory(active.dau_series, signups.recording_since)}
		<div class="analytics">
			<section>
				<h2>Signups</h2>
				<dl class="tiles">
					{@render stat('Human signups', total(signups.human))}
					{@render stat('Agent signups', total(signups.agent))}
					{@render stat('Claimed', total(signups.claimed))}
					{@render stat('Expired', total(signups.expired))}
				</dl>
				<div class="pair">
					<DailyBars label="Human signups" points={signups.human} />
					<DailyBars label="Agent signups" points={signups.agent} color="var(--accent-purple)" />
				</div>
				<div class="pair">
					<div class="card">
						<h3>Refusals</h3>
						<dl class="breakdown">
							{#each Object.entries(refusalLabels) as [reason, label]}
								<div><dt>{label}</dt><dd>{signups.refusals.totals[reason]}</dd></div>
							{/each}
						</dl>
						{#if history.refusalNote}<p>{history.refusalNote}</p>{/if}
					</div>
					<div class="card">
						<h3>Live unclaimed trials</h3>
						<dl class="breakdown">
							<div><dt>Total</dt><dd>{live.total}</dd></div>
							<div><dt>Expiring within 1 day</dt><dd>{live.expires_within_1d}</dd></div>
							<div><dt>After 1 day, within 7 days</dt><dd>{live.within_7d}</dd></div>
							<div><dt>Later</dt><dd>{live.later}</dd></div>
						</dl>
					</div>
				</div>
			</section>

			<section>
				<h2>Active users</h2>
				<dl class="tiles">
					{@render stat('DAU', active.dau)}
					{@render stat('WAU', active.wau)}
					{@render stat('MAU', active.mau)}
					{@render stat('New', active.new_active)}
					{@render stat('Returning', active.returning_active)}
				</dl>
				<DailyBars label="Daily active users" points={history.dau} />
			</section>

			<section>
				<h2>Usage</h2>
				<div class="pair">
					<DailyBars label="Workspaces created" points={usage.workspaces_created} />
					<DailyBars label="Items created" points={usage.items_created} />
				</div>
				<div class="writes">
					<div class="card">
						<h3>Writes by surface</h3>
						<div class="proportions" aria-hidden="true">
							{#each surfaces as surface}
								<span style:background={surface.color} style:flex-grow={usage.by_surface[surface.key]}></span>
							{/each}
						</div>
						<dl class="legend">
							{#each surfaces as surface}
								<div>
									<dt><i style:background={surface.color}></i>{surface.label}</dt>
									<dd>{usage.by_surface[surface.key]}</dd>
								</div>
							{/each}
						</dl>
					</div>
					<dl>{@render stat('MCP calls', usage.mcp_calls)}</dl>
				</div>
				<h3 id="top-workspaces">Top workspaces</h3>
				<div class="table-wrap">
					<table aria-labelledby="top-workspaces">
						<thead>
							<tr><th>Slug</th><th>Owner username</th><th>Events</th><th>Items created</th></tr>
						</thead>
						<tbody>
							{#each usage.top_workspaces as workspace}
								<tr>
									<td>{workspace.slug}</td>
									<td>{workspace.owner_username}</td>
									<td>{workspace.events}</td>
									<td>{workspace.items_created}</td>
								</tr>
							{:else}
								<tr><td colspan="4">No workspace activity</td></tr>
							{/each}
						</tbody>
					</table>
				</div>
			</section>

			<section>
				<h2>Plans</h2>
				<div class="table-wrap">
					<table aria-label="Accounts per plan">
						<thead><tr><th>Plan</th><th>Accounts</th></tr></thead>
						<tbody>
							{#each Object.entries(plans.by_plan) as [plan, count]}
								<tr><td>{plan === 'unclaimed' ? 'Unclaimed trial' : plan}</td><td>{count}</td></tr>
							{:else}
								<tr><td>All plans</td><td>0</td></tr>
							{/each}
						</tbody>
					</table>
				</div>
				<!-- Revenue metrics belong below the plan breakdown. -->
			</section>
		</div>
	{/if}
</div>

<style>
	.analytics, section {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-8);
		font-variant-numeric: tabular-nums;
	}
	section { gap: var(--space-4); }
	h2, h3, dl, dd { margin: 0; }
	h2, h3 { font-size: 1.1rem; font-weight: 600; color: var(--text-primary); }
	h3 { font-size: 0.95rem; }
	time, p { font-size: 0.8rem; color: var(--text-muted); }
	p { margin: var(--space-3) 0 0; }
	.tiles, .pair, .writes {
		display: grid;
		gap: var(--space-4);
		grid-template-columns: repeat(auto-fit, minmax(120px, 1fr));
	}
	.pair { grid-template-columns: repeat(2, minmax(0, 1fr)); }
	.writes { grid-template-columns: 3fr 1fr; }
	.card, .table-wrap {
		padding: var(--space-4) var(--space-5);
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-radius: var(--radius-lg);
	}
	.stat {
		display: flex;
		flex-direction: column-reverse;
		justify-content: center;
		gap: var(--space-1);
		height: 100%;
		color: var(--text-muted);
		font-size: 0.8rem;
		overflow-wrap: anywhere;
	}
	.stat dd { color: var(--text-primary); font-size: 1.5rem; font-weight: 700; }
	.breakdown { display: grid; gap: var(--space-2); margin-top: var(--space-3); }
	.breakdown div, .legend, .legend div, .error {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-2);
		font-size: 0.85rem;
	}
	.breakdown dt, .legend dt { color: var(--text-secondary); }
	.breakdown dd, .legend dd { font-weight: 600; }
	.proportions {
		display: flex;
		height: 12px;
		border-radius: var(--radius);
		overflow: hidden;
		background: var(--bg-tertiary);
		margin: var(--space-3) 0;
	}
	.legend { flex-wrap: wrap; }
	.legend i {
		display: inline-block;
		width: 9px;
		height: 9px;
		border-radius: 50%;
		margin-right: var(--space-1);
	}
	.table-wrap { padding: 0; overflow-x: auto; border-radius: var(--radius); }
	table { width: 100%; border-collapse: collapse; font-size: 0.85rem; white-space: nowrap; }
	th, td { padding: var(--space-2) var(--space-3); text-align: left; }
	th {
		font-weight: 600;
		font-size: 0.78rem;
		color: var(--text-muted);
		text-transform: uppercase;
		letter-spacing: 0.04em;
		background: var(--bg-tertiary);
	}
	td { border-top: 1px solid var(--border); }
	tr > :last-child:not([colspan]), tr > :nth-child(3) { text-align: right; }
	.error { color: var(--accent-red); }
	button {
		padding: var(--space-2) var(--space-4);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		background: var(--bg-secondary);
		color: var(--text-primary);
		cursor: pointer;
	}
	button:hover { background: var(--bg-tertiary); }
	@media (max-width: 640px) {
		.tiles { grid-template-columns: repeat(2, minmax(0, 1fr)); gap: var(--space-2); }
		.tiles > :first-child:nth-last-child(odd) { grid-column: 1 / -1; }
		.pair, .writes { grid-template-columns: minmax(0, 1fr); }
		.card { padding: var(--space-3); }
	}
</style>
