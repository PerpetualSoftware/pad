<script lang="ts">
	import Button from '#lib/components/common/Button.svelte';
	import Chip from '#lib/components/common/Chip.svelte';
	import { ACTIONS, getAction } from '#lib/keybindings/actions.ts';
	import { keybindings } from '#lib/keybindings/bindings.svelte.ts';
	import { formatCombo, normalizeEvent } from '#lib/keybindings/combo.ts';
	import { classifyCombo } from '#lib/keybindings/reserved.ts';
	import { detectPlatform } from '#lib/utils/platform.ts';

	const platform = detectPlatform() === 'macos' ? 'mac' : 'other';
	const actions = ACTIONS.filter((action) => action.remappable);
	const reserved = 'That shortcut is reserved by the browser or the app.';
	const conflicts = $derived(keybindings.conflicts());
	const hasOverrides = $derived(actions.some(({ id }) => keybindings.hasOverride(id)));

	let capturing = $state<string | null>(null);
	let pending = $state<{ combo: string; owner: string } | null>(null);
	let error = $state('');
	let warning = $state<string | null>(null);
	const addButtons = $state<Record<string, HTMLButtonElement>>({});

	function clearFeedback(focusId?: string) {
		capturing = null;
		pending = null;
		error = '';
		warning = null;
		if (focusId) addButtons[focusId].focus();
	}

	function toggleCapture(id: string) {
		const cancel = capturing === id;
		clearFeedback(id);
		if (!cancel) capturing = id;
	}

	function remove(id: string, combo: string) {
		keybindings.setBindings(id, keybindings.effective(id).filter((key) => key !== combo));
	}

	function save(id: string, combo: string, owner?: string) {
		// Validate and save the destination before taking a shortcut from its owner.
		const current = keybindings.effective(id);
		const result = keybindings.setBindings(id, current.includes(combo) ? current : [...current, combo]);
		clearFeedback(id);
		if (!result.ok) {
			capturing = id;
			error = result.reason === 'too-many' ? 'Up to 4 shortcuts per action.' : reserved;
			return;
		}
		if (owner) remove(owner, combo);
		if (classifyCombo(combo, id) === 'warn') warning = id;
	}

	function capture(event: KeyboardEvent, id: string) {
		if (capturing !== id) return;
		const combo = normalizeEvent(event);
		if (combo === 'Tab' || combo === 'Shift+Tab') return;
		if (combo === 'Enter' || combo === 'Space') return;
		// While confirming, keep normal keyboard navigation and button activation.
		if (!combo || (pending && combo !== 'Escape')) return;
		event.preventDefault();
		event.stopPropagation();
		if (combo === 'Escape') {
			clearFeedback(id);
			return;
		}

		if (
			classifyCombo(combo, id) === 'refuse' ||
			ACTIONS.some((action) => !action.remappable && action.defaults.includes(combo))
		) {
			error = reserved;
			return;
		}
		const owner = keybindings.actionForCombo(combo);
		if (owner && owner !== id) {
			error = '';
			pending = { combo, owner };
			return;
		}
		save(id, combo);
	}
</script>

{#each actions as { id, label } (id)}
	{@const active = capturing === id}
	{@const replacement = active && pending}
	<div class="row" role="group" aria-label={label}>
		<span class="label">{label}</span>
		{#if conflicts.some(({ ids }) => ids.includes(id))}
			<Chip size="sm" color="var(--accent-amber)">Conflict</Chip>
		{/if}
		{#each keybindings.effective(id) as combo (combo)}
			{@const formatted = formatCombo(combo, platform)}
			<Chip
				ariaLabel={`Remove ${formatted} from ${label}`}
				onclick={() => { remove(id, combo); clearFeedback(id); }}
			>
				<kbd>{formatted}</kbd><span aria-hidden="true">×</span>
			</Chip>
		{:else}
			<span class="muted">Unbound</span>
		{/each}
		<Button
			bind:element={addButtons[id]}
			size="sm"
			aria-describedby={active ? `capture-${id}` : undefined}
			onclick={() => toggleCapture(id)}
			onkeydown={(e) => capture(e, id)}
			onblur={() => { if (active && !pending) clearFeedback(); }}
		>{active ? 'Cancel' : 'Add'}</Button>
		{#if replacement}
			<Button
				size="sm"
				variant="primary"
				onkeydown={(e) => capture(e, id)}
				onclick={() => save(id, replacement.combo, replacement.owner)}
			>
				Replace
			</Button>
		{/if}
		{#if keybindings.hasOverride(id)}
			<Button size="sm" variant="ghost" onclick={() => { keybindings.reset(id); clearFeedback(id); }}>
				Reset
			</Button>
		{/if}
		<p id="capture-{id}" role="status" class:sr-only={!active && warning !== id}>
			{#if replacement}
				Already used by {getAction(replacement.owner)?.label}.
			{:else if active}
				Press a shortcut, or Esc to cancel
			{:else if warning === id}
				This may override a browser or editor shortcut.
			{/if}
		</p>
		<p class="error" class:sr-only={!active || !error} aria-live="polite">{active ? error : ''}</p>
	</div>
{/each}
{#if hasOverrides}
	<div class="reset-all">
		<Button size="sm" onclick={() => { keybindings.resetAll(); clearFeedback(actions[0].id); }}>
			Reset all
		</Button>
	</div>
{/if}

<style>
	.row {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-2);
		padding-top: var(--space-4);
		border-top: 1px solid var(--border);
		color: var(--text-primary);
		font-size: 0.9rem;
	}

	.label {
		flex: 1 1 12rem;
		font-weight: 500;
	}

	kbd {
		font-family: var(--font-mono);
	}

	.muted, p {
		color: var(--text-muted);
		font-size: 0.85rem;
	}

	p {
		flex-basis: 100%;
	}

	.error {
		color: var(--accent-red);
	}

	.reset-all {
		align-self: flex-end;
	}
</style>
