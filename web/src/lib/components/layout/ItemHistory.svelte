<script lang="ts">
	import { onDestroy } from 'svelte';
	import Menu from '#lib/components/common/Menu.svelte';
	import MenuItem from '#lib/components/common/MenuItem.svelte';
	import { portal } from '#lib/utils/portalAction.ts';
	import { storeWorkspaceName } from '#lib/stores/workspaceScope.svelte.ts';
	import { itemHistory } from '#lib/stores/itemHistory.svelte.ts';
	import { itemHistorySetting } from '#lib/stores/itemHistorySetting.svelte.ts';

	let trigger: HTMLButtonElement | undefined = $state();
	let openedBy = $state<'hover' | 'press' | 'keyboard' | null>(null);
	let timer: ReturnType<typeof setTimeout>;
	let held = false;
	const back = $derived(itemHistory.back);
	const forward = $derived(itemHistory.forward);
	const backLabel = $derived(back ? `Back to ${back.ref} ${back.title}`.replace('  ', ' ') : 'Back');
	const forwardLabel = $derived(forward ? `Forward to ${forward.ref} ${forward.title}`.replace('  ', ' ') : 'Forward');

	function cancel() {
		clearTimeout(timer);
	}
	onDestroy(cancel);

	function startPress(event: PointerEvent) {
		held = false;
		if (event.button === 0 && (event.pointerType === 'touch' || event.pointerType === 'pen')) {
			schedule('press');
		} else {
			cancel();
		}
	}

	function schedule(source: 'hover' | 'press') {
		cancel();
		timer = setTimeout(() => {
			if (!back) return;
			held = source === 'press';
			// A touch hold opens before the native click can focus the sheet's return target.
			if (held) trigger?.focus({ preventScroll: true });
			openedBy = source;
		}, source === 'press' ? 500 : 350);
	}

	function step(target: typeof back) {
		cancel();
		openedBy = null;
		if (target) void itemHistory.go(target);
	}

	function handleKey(event: KeyboardEvent) {
		if (event.key !== 'ArrowDown') return;
		event.preventDefault();
		event.stopPropagation();
		cancel();
		openedBy = 'keyboard';
	}
</script>

{#if itemHistorySetting.enabled}
	<div class="history" role="group" aria-label="Item history">
		<button
			bind:this={trigger}
			type="button"
			title={backLabel}
			aria-label={backLabel}
			aria-haspopup="menu"
			aria-expanded={!!openedBy}
			disabled={!back}
			onpointerenter={(event) => { if (event.pointerType === 'mouse' && !openedBy) schedule('hover'); }}
			onpointerleave={cancel}
			onpointerdown={startPress}
			onpointerup={cancel}
			onpointercancel={cancel}
			oncontextmenu={(e) => e.preventDefault()}
			onkeydown={handleKey}
			onclick={() => {
				if (!held) step(back);
				held = false;
			}}
		>
			<svg aria-hidden="true" viewBox="0 0 24 24"><path d="M20 12H4m7-7-7 7 7 7" /></svg>
		</button>
		<button type="button" title={forwardLabel} aria-label={forwardLabel} disabled={!forward} onclick={() => step(forward)}>
			<svg aria-hidden="true" viewBox="0 0 24 24"><path d="M4 12h16m-7-7 7 7-7 7" /></svg>
		</button>
		{#if openedBy && back}
			<div use:portal>
				<Menu open {trigger} onclose={() => openedBy = null} mode="portal" align="left" width={300}
					hover={openedBy === 'hover'} sheetOnMobile={openedBy !== 'hover'} sheetMenu
					ariaLabel="Previous items" sheetTitle="Previous items">
					{#each itemHistory.backList as row (row.item_id)}
						<MenuItem onclick={() => step(row)} hint={row.ws_name || storeWorkspaceName(row.ws, row.owner_username)} title={row.title}>
							<span class="ref">{row.ref}</span> {row.title}
						</MenuItem>
					{/each}
				</Menu>
			</div>
		{/if}
	</div>
{/if}

<style>
	.history {
		display: flex;
		flex: none;
		align-items: center;
		gap: 2px;
	}
	button {
		display: grid;
		place-items: center;
		width: 28px;
		height: 28px;
		padding: 0;
		border: none;
		border-radius: var(--radius-sm);
		background: transparent;
		color: var(--text-secondary);
		cursor: pointer;
		touch-action: manipulation;
		-webkit-touch-callout: none;
	}
	button:disabled { color: var(--text-muted); opacity: 0.45; cursor: default; }
	button:enabled:hover, button[aria-expanded="true"] { background: var(--bg-hover); color: var(--text-primary); }
	svg {
		width: 17px;
		height: 17px;
		fill: none;
		stroke: currentColor;
		stroke-width: 1.8;
		stroke-linecap: round;
		stroke-linejoin: round;
	}
	.ref { color: var(--text-muted); }
	@media (max-width: 768px) {
		button { width: 36px; height: 36px; }
		svg { width: 19px; height: 19px; }
	}

	/* Touch: 44 wide, and 44 tall through an extender, so the bar the arrows
	   sit in keeps its height. */
	@media (pointer: coarse) {
		button {
			position: relative;
			width: 44px;
		}
		button::after {
			content: '';
			position: absolute;
			left: 0;
			right: 0;
			top: 50%;
			height: 44px;
			transform: translateY(-50%);
		}
	}
</style>
