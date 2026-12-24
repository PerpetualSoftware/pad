<script lang="ts">
	import { onMount } from 'svelte';
	import { api } from '#lib/api/client.ts';
	import Button from '#lib/components/common/Button.svelte';
	import { securityEventDetail, securityEventFrom, securityEventLabel } from '#lib/settings/securityLogLabels.ts';
	import type { SecurityEvent } from '#lib/types/index.ts';
	import { appendUnique, type ActivityCursor } from '#lib/utils/activityPaging.ts';

	const dateTime = new Intl.DateTimeFormat('en-US', { dateStyle: 'medium', timeStyle: 'short' });
	let events = $state<SecurityEvent[]>([]);
	let cursor = $state<ActivityCursor>();
	let loading = $state(true);
	let failed = $state(false);

	async function load() {
		loading = true;
		failed = false;
		try {
			const page = await api.me.securityLog(cursor);
			events = appendUnique(events, page.events);
			cursor = page.next_before && page.next_before_id
				? { before: page.next_before, before_id: page.next_before_id }
				: undefined;
		} catch {
			failed = true;
		} finally {
			loading = false;
		}
	}

	onMount(() => { void load(); });
</script>

<p class="description">Sign-ins and account changes from the last 90 days. IP addresses and browsers show only for actions taken as you.</p>
{#if events.length}
	<table aria-label="Security events">
		<thead>
			<tr>
				<th scope="col">When</th>
				<th scope="col">Event</th>
				<th scope="col">From</th>
			</tr>
		</thead>
		<tbody>
			{#each events as event (event.id)}
				{@const detail = securityEventDetail(event)}
				<tr>
					<td>
						<time datetime={event.created_at} title={event.created_at}>{dateTime.format(new Date(event.created_at))}</time>
					</td>
					<td>
						{securityEventLabel(event)}
						{#if detail}<span class="detail">{detail}</span>{/if}
					</td>
					<td>{securityEventFrom(event)}</td>
				</tr>
			{/each}
		</tbody>
	</table>
{:else if !failed && !loading}
	<p class="description">No security events in the last 90 days.</p>
{/if}

{#if loading}
	<p class="description" role="status">Loading security events...</p>
{/if}
{#if failed}
	<p class="error" role="alert">Could not load security events.</p>
	<div><Button touch onclick={load}>Retry</Button></div>
{:else if cursor}
	<div><Button touch onclick={load} disabled={loading}>Load more</Button></div>
{/if}

<style>
	.description, .error {
		margin: 0;
		font-size: 0.85rem;
		line-height: 1.4;
		color: var(--text-secondary);
	}

	.error {
		color: var(--accent-red);
	}

	table {
		width: 100%;
		table-layout: fixed;
		border-collapse: collapse;
		font-size: 0.8rem;
		line-height: 1.4;
		color: var(--text-secondary);
		overflow-wrap: anywhere;
	}

	th, td {
		text-align: left;
		vertical-align: top;
		padding: var(--space-3) var(--space-2);
	}

	th {
		background: var(--bg-tertiary);
		font-weight: 600;
	}

	th:first-child {
		width: 27%;
	}

	td {
		border-top: 1px solid var(--border);
	}

	td:nth-child(2) {
		color: var(--text-primary);
	}

	.detail {
		display: block;
		margin-top: var(--space-1);
		color: var(--text-muted);
		font-size: 0.75rem;
	}

	@media (max-width: 600px) {
		thead {
			position: absolute;
			clip-path: inset(50%);
			width: 1px;
			overflow: hidden;
		}

		tbody tr {
			display: grid;
			gap: var(--space-1);
			padding: var(--space-3) 0;
			border-top: 1px solid var(--border);
		}

		td {
			border: 0;
			padding: 0;
		}

		td:nth-child(2) {
			font-weight: 500;
			font-size: 0.85rem;
		}
	}
</style>
