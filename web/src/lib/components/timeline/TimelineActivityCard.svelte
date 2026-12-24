<script lang="ts">
	import { resolutionLabel } from '#lib/calendar/undo.ts';
	import type { Activity } from '#lib/types/index.ts';
	import { relativeTime } from '#lib/utils/markdown.ts';
	import { parseFieldChanges } from '#lib/utils/activityChanges.ts';
	import { agentNameOf } from '#lib/utils/agentActor.ts';
	import Chip from '#lib/components/common/Chip.svelte';
	import ActivityChangeValue from './ActivityChangeValue.svelte';
	import type { ChangeContext } from '#lib/timeline/changeContext.ts';

	let {
		activity,
		changeContext,
	}: {
		activity: Activity;
		/** Lets a relation change render as the target rather than the item ID
		 *  it stores (BUG-2872). Absent: every side renders as text. */
		changeContext?: ChangeContext;
	} = $props();

	function parseMetadata(meta: string): Record<string, any> {
		try {
			return JSON.parse(meta);
		} catch {
			return {};
		}
	}

	const metadata = $derived(parseMetadata(activity.metadata));
	// A reorder's direction (TASK-3525): a lower sort_order sorts earlier. Shown
	// only when both values are numbers that differ; anything else says nothing
	// rather than guessing.
	const reorderDirection = $derived.by(() => {
		const raw = (v: unknown) => (typeof v === 'number' || (typeof v === 'string' && v.trim() !== '') ? Number(v) : NaN);
		const from = raw(metadata.sort_order_from);
		const to = raw(metadata.sort_order_to);
		if (!Number.isFinite(from) || !Number.isFinite(to) || from === to) return '';
		return to < from ? 'moved up' : 'moved down';
	});
	const changes = $derived(parseFieldChanges(metadata.changes ?? ''));

	const actionLabels: Record<string, string> = {
		created: 'created',
		updated: 'updated',
		archived: 'archived',
		restored: 'restored',
		moved: 'moved',
		commented: 'commented'
	};

	function getActionLabel(action: string): string {
		if (action === 'schedule_reopened') {
			const operation = resolutionLabel(metadata.state);
			const original = metadata.original_actor;
			// The resolving user's name, when the server resolved one and the
			// undoer is someone else: an agent, or another user (TASK-4580).
			const name = activity.original_actor_name;
			if (original === 'user' && name && (activity.actor !== 'user' || metadata.original_actor_user_id !== activity.user_id)) {
				return operation
					? `Reopened schedule occurrence: undid ${name}'s ${operation}`
					: `Reopened schedule occurrence (resolved by ${name})`;
			}
			const resolvedBy = typeof original === 'string' && original && original !== activity.actor
				? ` (resolved by ${getActorLabel({ actor: original }, {})})` : '';
			return `Reopened schedule occurrence${operation ? `: undid ${operation}` : ''}${resolvedBy}`;
		}
		return actionLabels[action] ?? action;
	}

	function getActionClass(action: string): string {
		if (action === 'created') return 'action-created';
		if (action === 'archived') return 'action-archived';
		return '';
	}

	function getActorLabel(a: Pick<Activity, 'actor'>, meta = metadata): string {
		if (a.actor !== 'agent') return 'User';
		// The agent's own name when it sent one. `actor_name` below stays the
		// human whose credentials the write rode on — the two are rendered
		// side by side rather than merged, because they are different facts.
		return agentNameOf(meta) ?? 'Agent';
	}

	function getSourceLabel(source: string): string {
		const labels: Record<string, string> = {
			cli: 'CLI',
			web: 'Web',
			skill: 'Skill'
		};
		return labels[source] ?? source;
	}
</script>

<div class="card">
	<div class="row">
		<!-- The label DOES clip (see .actor-label), so it carries its full value
		     in a title. An earlier round removed this attribute on the grounds
		     that the chip never clipped; a later round added the width bound and
		     made that premise false. -->
		<Chip
			size="sm"
			color={activity.actor === 'agent' ? 'var(--accent-purple)' : 'var(--status-blue)'}
			><bdi class="actor-label" title={getActorLabel(activity)}
				>{getActorLabel(activity)}</bdi
			></Chip
		>
		{#if activity.actor_name}
			<bdi class="actor-name">{activity.actor_name}</bdi>
		{/if}
		<span class="action-label {getActionClass(activity.action)}">{getActionLabel(activity.action)}</span>
		{#if activity.action === 'moved' && metadata.from_collection && metadata.to_collection}
			<span class="move-detail">
				{metadata.from_collection} &rarr; {metadata.to_collection}
			</span>
		{/if}
		{#if activity.action === 'reordered' && reorderDirection}
			<!-- sort_order is a gapped sort key, not a position (TASK-3525): its
			     raw values mean nothing to a reader, but a lower one sorts
			     earlier, so the direction does. -->
			<span class="move-detail">{reorderDirection}</span>
		{/if}
		<Chip size="sm">{getSourceLabel(activity.source)}</Chip>
		<span class="spacer"></span>
		<span class="timestamp" title={new Date(activity.created_at).toLocaleString()}>{relativeTime(activity.created_at)}</span>
	</div>
	{#if changes.length > 0}
		<div class="changes">
			{#each changes as change, i (i)}
				<span class="change-pill">
					<span class="change-field">{change.field}:</span>
					<span class="change-from"><ActivityChangeValue text={change.from} field={changeContext?.fieldFor(change.field)} context={changeContext} /></span>
					<span class="change-arrow">&rarr;</span>
					<span class="change-to"><ActivityChangeValue text={change.to} field={changeContext?.fieldFor(change.field)} context={changeContext} /></span>
				</span>
			{/each}
		</div>
	{/if}
	<!--
		BUG-2674. A move can discard field values the destination schema has no
		home for. The server has always computed that list and now records it in
		the move's audit metadata; without this row it stayed invisible to the
		one surface most likely to be asked "what happened to my item", which
		would leave the loss silent in exactly the place the fix exists to make
		it loud. Server joins the keys, so this renders a string, not an array.
	-->
	{#if activity.action === 'moved' && metadata.dropped_fields}
		<div class="dropped">
			<span class="dropped-label">Dropped on move:</span>
			<span class="dropped-keys">{metadata.dropped_fields}</span>
		</div>
	{/if}
	<!--
		BUG-2367. Why a value was dropped when the destination declares the
		field unique: the server writes one sentence per drop, naming the value
		and, when the actor may see it, the item that holds it.
	-->
	<!--
		BUG-3446. A create can add a library trigger or scope to its collection's
		options (a blank workspace seeds one of each). This row is the record the
		owner reads: which words were added, to which collection, by this write.
	-->
	{#if activity.action === 'created' && metadata.options_added}
		<div class="dropped">
			<span class="dropped-label">Added to {metadata.options_added_collection || 'collection'} options:</span>
			<span class="dropped-keys">{metadata.options_added}</span>
		</div>
	{/if}
	{#if activity.action === 'moved' && metadata.not_unique}
		<div class="dropped">
			<span class="dropped-label">Not unique:</span>
			<span class="dropped-keys">{metadata.not_unique}</span>
		</div>
	{/if}
</div>

<style>
	.card {
		display: flex;
		flex-direction: column;
		gap: var(--space-1);
		padding: var(--space-2) var(--space-3);
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
	}

	.row {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		flex-wrap: wrap;
		min-width: 0;
	}

	.actor-name {
		font-size: 0.85em;
		color: var(--text-primary);
		font-weight: 500;
	}

	/* An agent's label is arbitrary client-supplied text. <bdi> keeps a bidi
	   control character inside it from reordering the rest of the row, and the
	   bound stops one very long name from widening a card that lives in a pane
	   whose width is not the card's to negotiate. 24ch matches the activity
	   page's badge, where the number's reasoning and its limits are written
	   out. */
	.actor-label {
		display: inline-block;
		max-width: 24ch;
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
		vertical-align: bottom;
	}

	.action-label {
		font-size: 0.85em;
		color: var(--text-muted);
	}

	.action-label.action-created {
		color: var(--accent-green);
		font-weight: 500;
	}

	.action-label.action-archived {
		color: var(--accent-red);
		font-weight: 500;
	}

	.move-detail {
		font-size: 0.8em;
		color: var(--text-muted);
	}

	.spacer {
		flex: 1;
	}

	.timestamp {
		font-size: 0.8em;
		color: var(--text-muted);
		white-space: nowrap;
	}

	.changes {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-1);
		padding-left: var(--space-1);
	}

	.dropped {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		gap: 0.3em;
		padding-left: var(--space-1);
		font-size: 0.75em;
		color: var(--text-muted);
	}

	.dropped-label {
		font-weight: 600;
	}

	.dropped-keys {
		/* Long key lists wrap rather than widening the card, which lives in
		   a pane whose width is not the card's to negotiate. */
		min-width: 0;
		overflow-wrap: anywhere;
	}

	.change-pill {
		display: inline-flex;
		align-items: center;
		gap: 0.3em;
		padding: var(--space-1) var(--space-2);
		background: var(--bg-tertiary);
		border-radius: var(--radius-sm);
		font-size: 0.75em;
		color: var(--text-muted);
	}

	.change-field {
		font-weight: 600;
		color: var(--text-primary);
	}

	.change-arrow {
		opacity: 0.5;
	}

	.change-to {
		color: var(--text-primary);
	}
</style>
