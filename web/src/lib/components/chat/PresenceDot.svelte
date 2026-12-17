<script lang="ts">
	import { activityAgo, activityClock } from '$lib/chat/activityTime';
	import { presenceState, type AgentPresence } from '$lib/chat/presence';

	let {
		state,
		showLabel = false,
		detail = ''
	}: { state: AgentPresence; showLabel?: boolean; detail?: string } = $props();

	const LABELS = {
		online: 'Live · armed',
		connected_not_accepting: 'Connected · not accepting',
		offline: 'Offline',
		unknown: 'Status unknown'
	};

	const SHAPES = {
		online: 'solid',
		active: 'ring',
		connected_not_accepting: 'square',
		offline: 'solid',
		unknown: 'dashed'
	};

	let kind = $derived(presenceState(state));
	let label = $derived.by(() => {
		if (typeof state === 'string') return LABELS[state];
		const ago = activityAgo(state.at, $activityClock);
		return state.count > 1 ? `${state.count} sessions active · latest ${ago}` : `Active ${ago} · armed`;
	});
	let title = $derived.by(() => {
		if (kind === 'active') {
			return 'Last prompt or tool call this session reported to Pad. It does not mean the agent has read or is acting on your message.';
		}
		return detail ? `${label}. ${detail}` : label;
	});
</script>

{#if showLabel}
	<span class="presence-wrap" role="img" aria-label={label} {title}>
		<span class="presence-dot {kind}" data-shape={SHAPES[kind]} aria-hidden="true"></span>
		<span class="presence-label">{label}</span>
	</span>
{:else}
	<span class="presence-dot {kind}" data-shape={SHAPES[kind]} role="img" aria-label={label} {title}></span>
{/if}

<style>
	/* Centring the dot on the label's line box left it 1-2px below the text's
	   optical middle. Instead the dot sits on the label's baseline and drops by
	   half its height less half the label's x-height, which centres it on the
	   lowercase letters whatever the font. */
	.presence-wrap {
		display: inline-flex;
		align-items: baseline;
		gap: var(--space-2);
		min-width: 0;
	}
	.presence-wrap .presence-dot {
		position: relative;
		/* ex must be the label's, so match .presence-label's font-size (the dot is sized in rem). */
		font-size: 0.8rem;
		top: calc(0.325rem - 0.5ex);
	}
	.presence-label {
		color: var(--text-secondary);
		font-size: 0.8rem;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.presence-dot {
		display: inline-block;
		box-sizing: border-box;
		width: 0.65rem;
		height: 0.65rem;
		border-radius: 50%;
		vertical-align: middle;
		flex-shrink: 0;
	}
	.online {
		background: var(--accent-green);
	}
	.active {
		border: 2px solid var(--accent-amber);
	}
	.connected_not_accepting {
		border-radius: 2px;
		background: var(--accent-cyan);
	}
	.offline {
		background: var(--accent-gray);
	}
	.unknown {
		border: 1.5px dashed var(--text-muted);
	}
</style>
