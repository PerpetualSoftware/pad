<script lang="ts">
	import Modal from './Modal.svelte';
	import CharacterShortcutsToggle from './CharacterShortcutsToggle.svelte';
	import { characterShortcuts } from '#lib/a11y/characterShortcuts.svelte.ts';
	import { ACTIONS } from '#lib/keybindings/actions.ts';
	import { advertised } from '#lib/keybindings/bindings.svelte.ts';
	import { comboToken, formatCombo, hasModOrAlt } from '#lib/keybindings/combo.ts';
	import { detectPlatform } from '#lib/utils/platform.ts';

	interface Props {
		visible: boolean;
		onclose: () => void;
	}

	let { visible, onclose }: Props = $props();

	const platform = detectPlatform() === 'macos' ? 'mac' : 'other';
	const groups = [...new Set(ACTIONS.map((action) => action.group))].map((title) => ({
		title,
		actions: ACTIONS.filter((action) => action.group === title)
	}));

	function singleKeyOff(combo: string) {
		return !characterShortcuts.enabled && !hasModOrAlt(combo) && comboToken(combo).length === 1;
	}
</script>

<!-- The native <dialog> (via <Modal>) owns Escape, backdrop dismiss, the focus
     trap, and focus save/restore — the hand-rolled listeners this component
     used to carry are gone. placement/shadow overrides keep the original
     centered look (the pre-migration backdrop was flex-centered). -->
<Modal
	open={visible}
	{onclose}
	labelledby="keyboard-shortcuts-title"
	maxWidth="500px"
	placement="center"
	--modal-shadow="0 8px 32px rgba(0, 0, 0, 0.3)"
>
	<div class="header">
		<h2 class="title" id="keyboard-shortcuts-title">Keyboard Shortcuts</h2>
		<button class="close-btn" onclick={onclose} aria-label="Close">
			<svg width="16" height="16" viewBox="0 0 16 16" fill="none">
				<path d="M4 4L12 12M12 4L4 12" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />
			</svg>
		</button>
	</div>
	<div class="body">
		{#each groups as group (group.title)}
			<div class="group">
				<h3 class="group-title">{group.title}</h3>
				<div class="shortcut-list">
					{#each group.actions as action (action.id)}
						{@const combos = advertised(action.id)}
						{@const off = action.group !== 'Editor' && combos.length > 0 && combos.every(singleKeyOff)}
						<div class="shortcut-row" class:off>
							<div class="keys">
								{#each combos as combo (combo)}
									<kbd class="key" class:disabled={action.group !== 'Editor' && singleKeyOff(combo)}>
										{formatCombo(combo, platform) || combo}
									</kbd>
								{:else}
									<span class="off-note">Unbound</span>
								{/each}
							</div>
							<span class="description">
								{action.label}{#if off}<span class="off-note"> (single-key shortcuts are off)</span>{/if}
							</span>
						</div>
					{/each}
				</div>
			</div>
		{/each}
		<CharacterShortcutsToggle />
		<a href="/settings/account" onclick={onclose}>Customize shortcuts</a>
	</div>
</Modal>

<style>
	.header {
		display: flex;
		align-items: center;
		justify-content: space-between;
		padding: var(--space-4) var(--space-5);
		border-bottom: 1px solid var(--border);
	}

	.title {
		font-size: 1em;
		font-weight: 600;
		color: var(--text-primary);
	}

	.close-btn {
		display: flex;
		align-items: center;
		justify-content: center;
		width: 28px;
		height: 28px;
		border-radius: var(--radius-sm);
		color: var(--text-secondary);
		cursor: pointer;
		transition: all 0.1s;
	}

	.close-btn:hover {
		background: var(--bg-hover);
		color: var(--text-primary);
	}

	/* The Modal box is overflow:hidden flex-column; the body is the scroll area. */
	.body {
		padding: var(--space-4) var(--space-5);
		display: flex;
		flex-direction: column;
		gap: var(--space-5);
		overflow-y: auto;
	}

	.group-title {
		font-size: 0.75em;
		font-weight: 600;
		text-transform: uppercase;
		letter-spacing: 0.05em;
		color: var(--text-muted);
		margin-bottom: var(--space-2);
	}

	.key.disabled,
	.shortcut-row.off .description {
		opacity: 0.55;
	}

	.off-note {
		color: var(--text-muted);
	}

	.shortcut-list {
		display: flex;
		flex-direction: column;
		gap: var(--space-1);
	}

	.shortcut-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-2);
		padding: var(--space-1) var(--space-2);
		border-radius: var(--radius-sm);
	}

	.shortcut-row:hover {
		background: var(--bg-tertiary);
	}

	.keys {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-1);
	}

	a {
		color: var(--accent-blue);
		font-size: 0.875em;
		align-self: flex-start;
	}

	.key {
		display: inline-block;
		padding: 2px var(--space-2);
		background: var(--bg-primary);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		font-family: var(--font-mono);
		font-size: 0.8em;
		color: var(--text-secondary);
		min-width: 28px;
		text-align: center;
		line-height: 1.6;
	}

	.description {
		color: var(--text-primary);
		font-size: 0.875em;
	}
</style>
