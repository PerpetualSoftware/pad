<script lang="ts">
	import { tick } from 'svelte';
	import { on } from 'svelte/events';
	import type { Snippet } from 'svelte';
	import { escapeLayer } from '#lib/a11y/escapeLayer.ts';
	import { clickOutside } from '#lib/utils/clickOutside.ts';
	import { portal } from '#lib/utils/portalAction.ts';
	import { viewport } from '#lib/stores/breakpoint.svelte.ts';
	import BottomSheet from './BottomSheet.svelte';


	interface Props {
		/** Controlled by the parent (trigger owns the state). */
		open: boolean;
		onclose: () => void;
		/** The trigger element — focus returns here on close and it is
		 *  exempt from outside-click. */
		trigger?: HTMLElement;
		/** Keep focus in place and dismiss after the mouse leaves the trigger and panel. */
		hover?: boolean;
		/** anchored = absolute below a position:relative wrapper;
		 *  portal = fixed coords portaled to <body> (escapes overflow and
		 *  content-visibility containment; flips above when cramped). */
		mode?: 'anchored' | 'portal';
		align?: 'right' | 'left';
		/** Portal mode: panel width used for viewport clamping. */
		width?: number;
		/** Swap to BottomSheet at the mobile breakpoint. */
		sheetOnMobile?: boolean;
		sheetTitle?: string;
		/** Sheet mode only: the content IS a menu (rows are menuitem /
		 *  menuitemradio), so wrap it in role="menu" with arrow-key navigation.
		 *  Opt-in because several sheetOnMobile consumers put non-menu content
		 *  here (a delete confirmation, for one). BUG-3157. */
		sheetMenu?: boolean;
		ariaLabel?: string;
		/** Extra containers that count as "inside" for outside-click
		 *  (e.g. a nested portaled emoji picker). */
		exempt?: () => (Element | null | undefined)[];
		/** Changes to this value re-run the first-row focus handoff while the
		 *  menu STAYS open. Drill-down menus (a sub-view swapped in place)
		 *  unmount the focused MenuItem, which drops keyboard focus to
		 *  <body>; pass the view identity here so focus follows the swap.
		 *  Forwarded to BottomSheet in `sheetOnMobile` mode, which owns focus
		 *  there. PLAN-2326 DR-8. */
		focusKey?: string | number;
		/**
		 * Let the CONSUMER own scrolling instead of the panel (BUG-2985).
		 *
		 * The panel caps itself at 340px and scrolls, which silently truncates
		 * any menu taller than that: the panel's bottom edge looks like the end
		 * of the menu, and overlay scrollbars mean there is no cue at all. The
		 * user menu lost its "Sign out" that way — measured at 393px of content
		 * in a 338px client box, with Sign out rendering at y=409 and the box
		 * ending at 384.
		 *
		 * With this set, the panel keeps its cap but does NOT scroll; the
		 * consumer lays out a scrolling body and whatever must stay visible
		 * beside it. Opt-in, so every other menu keeps today's behaviour.
		 */
		bodyScroll?: boolean;
		/** Portal mode: let the panel grow to the screen's height, and keep all of
		 *  it on screen, so a long menu shows every row. */
		fullHeight?: boolean;
		/** Return true to suppress outside-close for this event (e.g. while
		 *  a drag interaction is in flight — cf. TopBar pill drags). */
		suppressOutside?: () => boolean;
		children: Snippet;
	}

	let {
		open,
		onclose,
		trigger,
		hover = false,
		mode = 'anchored',
		align = 'right',
		width = 220,
		sheetOnMobile = false,
		sheetTitle,
		sheetMenu = false,
		ariaLabel,
		exempt,
		suppressOutside,
		focusKey,
		bodyScroll = false,
		fullHeight = false,
		children
	}: Props = $props();

	let panelEl: HTMLDivElement | undefined = $state(undefined);
	let coords = $state({ top: 0, left: 0 });

	const useSheet = $derived(sheetOnMobile && viewport.isMobile);

	// Portal-mode placement: fixed coords from the trigger rect, flipping
	// above when there's no room below and clamping to the viewport.
	function place() {
		if (!trigger) return;
		const r = trigger.getBoundingClientRect();
		const panelH = panelEl?.offsetHeight ?? 240;
		const below = r.bottom + 6;
		// The phone's clock covers this much of the page.
		const covered = parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--safe-top')) || 0;
		let top = below + panelH > window.innerHeight && r.top - panelH - 6 > covered
			? r.top - panelH - 6
			: below;
		if (fullHeight) top = Math.max(covered + 8, Math.min(top, window.innerHeight - panelH - 8));
		let left = align === 'right' ? r.right - width : r.left;
		left = Math.max(8, Math.min(left, window.innerWidth - width - 8));
		coords = { top, left };
	}

	// Focus the first row, or the panel when every row is disabled, so Escape
	// still reaches onKeydown. Return focus to the trigger on close.
	// Reads `open`/`panelEl`, writes neither.
	//
	// `focusKey` is read purely for dependency tracking: when a drill-down
	// menu swaps its sub-view IN PLACE, `open` never changes, so without this
	// read the effect wouldn't re-run and focus would be stranded on the
	// unmounted MenuItem (PLAN-2326 DR-8). The effect body only performs DOM
	// focus/placement — it writes no reactive state it also reads, so it
	// cannot self-trigger (CONVE-1688).
	$effect(() => {
		focusKey;
		if (open && !useSheet) {
			const takeFocus = !hover;
			tick().then(() => {
				if (mode === 'portal') place();
				if (takeFocus) (firstItem() ?? panelEl)?.focus();
			});
		}
	});

	$effect(() => {
		if (!open || !hover || useSheet || !trigger || !panelEl) return;
		let timer: ReturnType<typeof setTimeout>;
		const enter = (event: PointerEvent) => {
			if (event.pointerType === 'mouse') clearTimeout(timer);
		};
		const leave = (event: PointerEvent) => {
			if (event.pointerType !== 'mouse') return;
			clearTimeout(timer);
			timer = setTimeout(onclose, 250);
		};
		const remove = [trigger, panelEl].flatMap((el) => [
			on(el, 'pointerenter', enter),
			on(el, 'pointerleave', leave)
		]);
		return () => {
			clearTimeout(timer);
			remove.forEach((off) => off());
		};
	});

	// Portal mode: a scroll that can MOVE THE ANCHOR closes the menu
	// (fixed coords would go stale). Scoped to containers that contain
	// the trigger (BUG-2610): the old any-scroll dismissal also fired for
	// scrolls in UNRELATED containers — under live SSE churn a foreign
	// list re-layout scrolling its own column closed an open pane menu
	// mid-interaction (and flaked the capstone move e2e the same way).
	// A container that doesn't contain the trigger cannot move it, so
	// its scrolling never stales the coords. The panel's own internal
	// overflow scroll is likewise exempt. Deliberately onclose() and NOT
	// close(): refocusing the trigger here would scroll the card back
	// into view and fight the user's scroll.
	//
	// A scroll event that was already PENDING when the menu opened is not a
	// scroll of the open menu's anchor (BUG-3278). Scroll events are
	// dispatched at the next rendering step, so a scroll that happened just
	// BEFORE the opening click — a click that first scrolls its card into
	// view, a tap landing as a momentum scroll ends — arrives after the menu
	// opened and closed it in the same frame. So until the first animation
	// frame after opening (which follows that rendering step's scroll
	// dispatch in practice; the ordering is measured, not guaranteed), a
	// scroll is ignored if the trigger has not moved since the menu opened.
	// A scroll that DID move it inside that window still closes the menu,
	// and so does every scroll after it, judged exactly as before — which
	// keeps a sticky trigger's pane scroll closing the menu. Resize is
	// unchanged.
	$effect(() => {
		if (!open || useSheet || mode !== 'portal') return;
		let settled = false;
		const openedAt = trigger?.getBoundingClientRect();
		const frame = requestAnimationFrame(() => (settled = true));
		const dismiss = (e?: Event) => {
			if (e && e.target instanceof Node) {
				const t = e.target;
				if (panelEl?.contains(t)) return;
				// A scrolling exempt surface (e.g. a nested portaled emoji
				// picker) is part of the menu interaction, not a stale-coords
				// signal.
				if (exempt?.().some((el) => el && (el === t || el.contains(t)))) return;
				if (trigger && t !== document && !t.contains(trigger)) return;
			}
			if (e?.type === 'scroll' && !settled && trigger && openedAt) {
				const now = trigger.getBoundingClientRect();
				const edges = ['left', 'top', 'right', 'bottom'] as const;
				if (edges.every((k) => Math.abs(now[k] - openedAt[k]) < 1)) return;
			}
			onclose();
		};
		window.addEventListener('scroll', dismiss, { capture: true, passive: true });
		window.addEventListener('resize', dismiss, { passive: true });
		return () => {
			cancelAnimationFrame(frame);
			window.removeEventListener('scroll', dismiss, { capture: true });
			window.removeEventListener('resize', dismiss);
		};
	});

	function close() {
		// The parent can clear the state that supplies the trigger in onclose.
		const returnTo = !hover || panelEl?.contains(document.activeElement) ? trigger : undefined;
		onclose();
		returnTo?.focus();
	}

	function items(): HTMLElement[] {
		if (!panelEl) return [];
		return Array.from(
			panelEl.querySelectorAll<HTMLElement>('[role^="menuitem"]:not(:disabled)')
		);
	}

	function firstItem(): HTMLElement | undefined {
		return items()[0];
	}

	// A menu owes arrow/Home/End navigation wherever it renders (BUG-3157). In
	// the sheet, Escape stays with BottomSheet, which owns it there along with
	// focus return.
	function onSheetKeydown(e: KeyboardEvent) {
		if (e.key === 'Escape') return;
		onKeydown(e);
	}

	function onKeydown(e: KeyboardEvent) {
		// From a text field in the menu that does not use Escape itself; escapeLayer
		// takes the rest.
		if (e.key === 'Escape') {
			e.stopPropagation();
			close();
			return;
		}
		const list = items();
		if (list.length === 0) return;
		const idx = list.indexOf(document.activeElement as HTMLElement);
		let next = -1;
		if (e.key === 'ArrowDown') next = idx < list.length - 1 ? idx + 1 : 0;
		else if (e.key === 'ArrowUp') next = idx > 0 ? idx - 1 : list.length - 1;
		else if (e.key === 'Home') next = 0;
		else if (e.key === 'End') next = list.length - 1;
		if (next >= 0) {
			e.preventDefault();
			// Portaled panels bubble to <svelte:window> handlers that
			// location-filter on containers the panel no longer lives in —
			// a handled key must not double as a page hotkey (BUG-2610).
			e.stopPropagation();
			list[next].focus();
		}
	}
</script>

{#if useSheet}
	{#if open}
		<!-- focusKey forwarded: the sheet owns focus on mobile, so the
		     drill-down handoff (DR-8) has to be re-run there too. -->
		<BottomSheet {open} onclose={onclose} title={sheetTitle} {focusKey}>
			{#if sheetMenu}
				<!-- The rows are menuitem / menuitemradio, which must be owned by
				     a menu; the sheet itself is a dialog (BUG-3157). -->
				<div
					class="menu-sheet-body"
					role="menu"
					aria-label={ariaLabel ?? sheetTitle}
					tabindex="-1"
					bind:this={panelEl}
					onkeydown={onSheetKeydown}
				>
					{@render children()}
				</div>
			{:else}
				{@render children()}
			{/if}
		</BottomSheet>
	{/if}
{:else if open}
	{#if mode === 'portal'}
		<div
			class="menu-panel portal" class:body-scroll={bodyScroll}
			class:full-height={fullHeight}
			style:top="{coords.top}px"
			style:left="{coords.left}px"
			style:width="{width}px"
			role="menu"
			aria-label={ariaLabel}
			tabindex="-1"
			bind:this={panelEl}
			use:portal
			use:clickOutside={{ onOutside: onclose, extra: () => [trigger, ...(exempt?.() ?? [])], suppress: suppressOutside }}
			use:escapeLayer={{ close, fieldOwnsEscape: true }}
			onkeydown={onKeydown}
		>
			{@render children()}
		</div>
	{:else}
		<div
			class="menu-panel anchored"
			class:align-left={align === 'left'}
			class:body-scroll={bodyScroll}
			role="menu"
			aria-label={ariaLabel}
			tabindex="-1"
			bind:this={panelEl}
			use:clickOutside={{ onOutside: onclose, extra: () => [trigger, ...(exempt?.() ?? [])], suppress: suppressOutside }}
			use:escapeLayer={{ close, fieldOwnsEscape: true }}
			onkeydown={onKeydown}
		>
			{@render children()}
		</div>
	{/if}
{/if}

<style>
	.menu-panel {
		background: var(--bg-raised, var(--bg-tertiary));
		border: 1px solid var(--border);
		border-radius: var(--radius-lg);
		box-shadow: var(--shadow-md);
		padding: 5px;
		min-width: 180px;
		max-height: 340px;
		overflow-y: auto;
		z-index: 200;
	}

	.menu-panel.full-height {
		max-height: calc(100vh - var(--safe-top) - 16px);
		max-height: calc(100dvh - var(--safe-top) - 16px);
	}

	/*
	 * The consumer scrolls its own body instead (BUG-2985). The cap STAYS — it
	 * is what keeps a menu from running off a short viewport — but the panel
	 * stops being the scroller, so a consumer can keep a footer visible while
	 * the middle scrolls. `overflow: hidden` rather than `visible`: content
	 * must still be clipped to the panel, or a too-tall menu would paint over
	 * the page with no way to reach the rest.
	 */
	.menu-panel.body-scroll {
		overflow: hidden;
		display: flex;
		flex-direction: column;
	}

	.anchored {
		position: absolute;
		top: calc(100% + 6px);
		right: 0;
	}

	.anchored.align-left {
		right: auto;
		left: 0;
	}

	/* Portaled panels can't use scoped descendant selectors on children —
	   rows are MenuItem components with their own scoped styles, so the
	   panel shell itself is all that needs styling here. */
	.portal {
		position: fixed;
	}
</style>
