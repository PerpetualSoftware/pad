<!--
	BottomSheet — mobile-first modal primitive.

	Intentionally simple: mirrors the working CreateCollectionModal pattern
	(overlay + inner panel with stopPropagation) so event handling behaves
	exactly like every other modal in the app on mobile.

	Minimal usage:

	```svelte
	<script>
		let open = $state(false);
	</script>
	<BottomSheet {open} onclose={() => (open = false)} title="Example">
		<p>Sheet content here</p>
	</BottomSheet>
	```
-->
<script lang="ts">
	import type { Snippet } from 'svelte';
	import { paneFocusables, nextTrapTarget } from '#lib/collections/paneFocus.ts';
	import { isBlockedByModal } from '#lib/a11y/viewerBackdrop.ts';
	import { backdropDismiss } from '#lib/utils/backdropDismiss.ts';
	import { createFocusReturn } from '#lib/a11y/focusReturn.ts';

	interface Props {
		open: boolean;
		onclose: () => void;
		title?: string;
		/** Changes to this value re-run the focus handoff while the sheet
		 *  STAYS open. A consumer that swaps its content in place (a
		 *  drill-down sub-view) unmounts the focused control, dropping focus
		 *  to <body>; pass the view identity here so focus returns to the
		 *  sheet. PLAN-2326 DR-8. */
		focusKey?: string | number;
		children: Snippet;
	}

	let { open, onclose, title, focusKey, children }: Props = $props();

	// Stable per-instance heading id so aria-labelledby can point at the
	// visible title when one is provided. $props.id() must be the direct
	// initializer of a top-level const, so we bind it to `uid` and compose
	// the full id separately.
	const uid = $props.id();
	const headingId = `bottom-sheet-heading-${uid}`;

	// bind:this the sheet panel so the open/close effect can move focus INTO it
	// and the Tab handler can cycle focus WITHIN it. `$state` so the effect
	// re-runs once the `{#if open}` block mounts the element (mirrors
	// Modal.svelte's `dialogEl`).
	let sheetEl = $state<HTMLElement>();

	// Focus bookkeeping (TASK-2235: shared with Modal and the other surfaces
	// that take focus). Not $state, per CONVE-1688.
	const focusReturn = createFocusReturn();
	const restoreFocus = () => focusReturn.restore();

	// Move focus INTO the sheet when it opens, and restore it to the trigger on
	// close (BUG-2130). Without this the sheet is a `role="dialog"` that never
	// takes focus: ESC reaches the trigger's layer underneath (closing THAT),
	// and Tab escapes the sheet. Reads `open` (prop) + `sheetEl` ($state); writes
	// only the plain `focusReturn` closure, so no $state is both read and written
	// here and the effect can't self-invalidate (mirrors Modal.svelte).
	//
	// `focusKey` is read purely for dependency tracking: a consumer that swaps
	// its content IN PLACE (Menu's drill-down sub-views) leaves `open` and
	// `sheetEl` untouched while unmounting the focused control, so without this
	// read the effect wouldn't re-run and focus would sit on <body>
	// (PLAN-2326 DR-8). The `el.contains(document.activeElement)` guard below
	// keeps the re-run a no-op whenever focus is still inside the sheet.
	$effect(() => {
		focusKey;
		const el = sheetEl;
		if (open && el) {
			focusReturn.save();
			// Focus the panel itself (tabindex=-1) rather than a control inside —
			// avoids implying a selection in the option-list sheets, and lets a
			// screen reader announce the dialog. Tab then steps to the first
			// control. Guarded so a benign effect re-run can't yank focus back off
			// a control the user has already tabbed to.
			if (!el.contains(document.activeElement)) {
				el.focus({ preventScroll: true });
			}
		} else if (!open) {
			restoreFocus();
		}
	});

	// If the component is torn down while open (e.g. a consumer that only mounts
	// the sheet on mobile), still return focus to the trigger.
	$effect(() => () => restoreFocus());

	// Is this the FRONTMOST open sheet — the only one that should act on
	// Escape/Tab? Every open sheet listens on `window`, so without a gate a
	// single Escape closes every open layer at once (BUG-2130 layer isolation).
	// The realistic multi-sheet case is nesting (a control inside a sheet opens
	// another — e.g. the emoji picker inside Quick Actions), where the child
	// renders DOM-INSIDE our content; a sheet that contains a deeper open sheet
	// is never frontmost. Among the remaining leaf sheets (the theoretical
	// sibling case — two full-screen overlays can't both be reached by the user,
	// but stay robust anyway) the last in document order paints on top at the
	// shared z-index, so it's the frontmost. Recomputed per keydown, so it's
	// order-independent (a `defaultPrevented` check can't work: the outer sheet's
	// window listener is registered first and fires before the inner's). The
	// single-sheet path short-circuits to `true` — no behavior change there.
	function isFrontmostSheet(): boolean {
		if (!sheetEl) return false;
		const open = Array.from(document.querySelectorAll<HTMLElement>('.bs-sheet'));
		if (open.length <= 1) return true;
		if (sheetEl.querySelector('.bs-sheet')) return false; // we contain a deeper sheet
		const leaves = open.filter((s) => !s.querySelector('.bs-sheet'));
		return leaves[leaves.length - 1] === sheetEl;
	}

	function handleKeydown(e: KeyboardEvent) {
		if (!open) return;
		// A HELD Escape auto-repeats as FRESH event objects, which the viewer's
		// per-event mark (BUG-2441) cannot cover once its lease is released —
		// a hold would close the viewer and then this sheet. Only the initial
		// press acts, matching the route guards (TASK-2448).
		if (e.key === 'Escape' && e.repeat) return;
		// TASK-2430 — front layer wins. `isFrontmostSheet()` only arbitrates
		// between SHEETS; a body-portaled viewer (or a native `showModal()`
		// dialog) sits above every sheet and is invisible to that check, so ask
		// the shared arbitration helper as well. The argument is this sheet — the
		// surface asking to act — not `event.target`: a viewer launched FROM this
		// sheet still has the sheet as the keydown target.
		//
		// Empty stack + no native modal ⇒ `false`, so with no viewer open both
		// the Escape close and the Tab trap behave exactly as before.
		//
		// DELIBERATE, NAMED BEHAVIOUR CHANGE (TASK-2448 / BUG-2441) — the FOURTH
		// named parity exception of PLAN-2392 phase 3a. The `event` argument makes
		// the question EVENT-SCOPED as well as live: the viewer's escape handler
		// runs earlier in this same dispatch and releases its lease synchronously,
		// so the live question answers "nothing in front of you" and this sheet
		// closes as a second layer on one press. A viewer that consumed the press
		// marks it, and the mark outlives the lease.
		//
		// This is NOT the `defaultPrevented` bail TASK-2430 shipped and reverted:
		// that fired with no viewer present. This marker is only ever set by a
		// frontmost viewer, so with an empty lease stack it is unreachable and
		// this line behaves exactly as `isBlockedByModal(sheetEl)` did.
		if (isBlockedByModal(sheetEl, e)) return;
		if (!isFrontmostSheet()) return;
		if (e.key === 'Escape') {
			e.preventDefault();
			onclose();
			return;
		}
		// Trap Tab within the sheet: without this, Tab past the last control
		// escapes into the obscured content behind it (BUG-2130). Reuses the
		// pane's tested trap math (paneFocus.ts) so the two focus traps can't
		// drift.
		if (e.key === 'Tab' && sheetEl) {
			const target = nextTrapTarget(
				paneFocusables(sheetEl),
				document.activeElement,
				e.shiftKey,
				sheetEl
			);
			if (target) {
				e.preventDefault();
				target.focus({ preventScroll: true });
			}
		}
	}
</script>

<svelte:window onkeydown={handleKeydown} />

{#if open}
	<!-- svelte-ignore a11y_click_events_have_key_events -->
	<!-- svelte-ignore a11y_no_static_element_interactions -->
	<div class="bs-overlay" use:backdropDismiss={{ onDismiss: onclose }}>
		<div
			bind:this={sheetEl}
			class="bs-sheet"
			role="dialog"
			aria-modal="true"
			aria-labelledby={title ? headingId : undefined}
			aria-label={title ? undefined : 'Dialog'}
			tabindex="-1"
			onclick={(e) => e.stopPropagation()}
		>
			{#if title}
				<header class="bs-header">
					<h2 id={headingId} class="bs-title">{title}</h2>
					<button class="bs-close" type="button" onclick={onclose} aria-label="Close">
						&#10005;
					</button>
				</header>
			{/if}
			<div class="bs-content">
				{@render children()}
			</div>
		</div>
	</div>
{/if}

<style>
	.bs-overlay {
		position: fixed;
		inset: 0;
		background: rgba(0, 0, 0, 0.5);
		z-index: 50;
		display: flex;
		justify-content: center;
		align-items: flex-end;
	}

	.bs-sheet {
		width: 100%;
		max-height: 85vh;
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-bottom: none;
		border-radius: var(--radius-lg) var(--radius-lg) 0 0;
		box-shadow: 0 -12px 40px rgba(0, 0, 0, 0.4);
		overflow: hidden;
		display: flex;
		flex-direction: column;
	}

	.bs-header {
		display: flex;
		align-items: center;
		justify-content: space-between;
		padding: var(--space-3) var(--space-5);
		border-bottom: 1px solid var(--border);
		flex-shrink: 0;
	}

	.bs-title {
		margin: 0;
		font-size: 1.05em;
		font-weight: 600;
		color: var(--text-primary);
	}

	.bs-close {
		background: none;
		border: none;
		color: var(--text-muted);
		font-size: 1em;
		cursor: pointer;
		padding: var(--space-1) var(--space-2);
		border-radius: var(--radius-sm);
		line-height: 1;
	}

	.bs-close:hover {
		color: var(--text-primary);
		background: var(--bg-hover);
	}

	.bs-content {
		padding: var(--space-3) 0;
		overflow-y: auto;
		flex: 1 1 auto;
		min-height: 0;
	}

	/* Desktop: center the panel as a modal rather than docking to bottom. */
	@media (min-width: 640px) {
		.bs-overlay {
			align-items: flex-start;
			padding: 10vh var(--space-4) var(--space-4);
		}
		.bs-sheet {
			max-width: 520px;
			border: 1px solid var(--border);
			border-radius: var(--radius-lg);
		}
	}

	/* Touch: a 44x44 area around the same look. */
	@media (pointer: coarse) {
		.bs-close {
			position: relative;
		}
		.bs-close::after {
			content: '';
			position: absolute;
			left: 50%;
			top: 50%;
			width: 44px;
			height: 44px;
			transform: translate(-50%, -50%);
		}
	}
</style>
