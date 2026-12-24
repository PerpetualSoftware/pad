<script lang="ts">
	import { classify } from '#lib/calendar/audience.ts';
	import type { AgendaEntry } from '#lib/types/index.ts';
	import AudienceGlyph from './AudienceGlyph.svelte';
	let { entry }: { entry: AgendaEntry } = $props();
</script>

{#if classify(entry) === 'agents' && entry.agent_role_name}
	<span class="owner"><AudienceGlyph />{entry.agent_role_name}</span>
{/if}

<style>
	.owner { display: inline-flex; align-items: center; gap: 4px; color: var(--text-secondary); font-size: calc(12px * var(--text-scale, 1)); font-weight: 400; margin-left: 4px; }
</style>
