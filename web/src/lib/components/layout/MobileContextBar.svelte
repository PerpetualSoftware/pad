<!--
	MobileContextBar — the unified mobile top bar (PLAN-1694 Phase 2,
	TASK-1700; generalized to all screens in IDEA-1835).

	Originally a detail-only back+title bar. IDEA-1835 promoted it to a
	persistent top bar shown on EVERY mobile screen inside a workspace so the
	workspace switcher (moved here from the bottom nav) is always visible and
	the collection/item name reads the same everywhere. Layout is
	`[back?] [title] [workspace switcher]`:
	  - back affordance shows only when there's a parent to return to (i.e.
	    not on the workspace home/root, where `segments` is empty). With an
	    item open over a list it undoes one step in the item, then closes it;
	  - title is the page's own title (item ref → section → humanized last
	    segment), so collection lists show the collection name and item
	    details show the ref — no per-page in-page header needed;
	  - the workspace switcher (name + chevron) opens a BottomSheet to switch.

	Mounted in the workspace layout next to <BottomNav />. While shown it
	toggles `body.has-context-bar`, which app.css uses to pad .main-content top.
-->
<script lang="ts">
	import { onDestroy } from 'svelte';
	import { page } from '$app/state';
	import { goto, afterNavigate } from '$app/navigation';
	import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
	import { titleStore } from '#lib/stores/title.svelte.ts';
	import { paneOverlay } from '#lib/stores/paneOverlay.svelte.ts';
	import { uiStore } from '#lib/stores/ui.svelte.ts';
	import { coveredPage } from '#lib/stores/coveredPage.svelte.ts';
	import AccountButton from './AccountButton.svelte';
	import WorkspaceSwitcher from '#lib/components/layout/WorkspaceSwitcher.svelte';
	import { workspacePrefix } from '#lib/utils/workspace-route.ts';
	import { fixedTop, visibleArea } from '#lib/components/editor/visibleArea.ts';

	// Count in-app page changes so goBack() knows whether history.back() stays
	// inside Pad. One that keeps the path does not count: opening an item over a
	// list and closing it can leave no entry behind. history.length is unreliable — a deep link opened from
	// another site/app still has prior history (PLAN-1694).
	let inAppNavs = $state(0);
	afterNavigate((nav) => {
		if (nav.shallow) return;
		if (nav.type !== 'enter' && nav.from?.url.pathname !== nav.to?.url.pathname) inAppNavs += 1;
	});

	function humanize(seg: string | undefined): string {
		if (!seg) return '';
		let s = seg;
		try {
			s = decodeURIComponent(seg);
		} catch {
			// leave as-is on malformed escape sequences
		}
		return s.replace(/[-_]/g, ' ');
	}

	// '' when no link can be built (BUG-4802), which reads as "no workspace".
	let wsPrefix = $derived(workspacePrefix(workspaceStore.current, page.params));

	// Segments past the workspace prefix. Empty ⇒ the workspace home/root.
	let segments = $derived.by(() => {
		const path = page.url.pathname;
		if (!wsPrefix || !path.startsWith(`${wsPrefix}/`)) return [];
		return path.slice(wsPrefix.length + 1).split('/').filter(Boolean);
	});

	// Shown on every mobile screen inside a workspace (IDEA-1835) — the home
	// (path === wsPrefix) plus any deeper route. The back affordance is gated
	// separately so the root screen doesn't offer a dead-end "back".
	let inWorkspace = $derived(
		!!wsPrefix &&
			(page.url.pathname === wsPrefix || page.url.pathname.startsWith(`${wsPrefix}/`))
	);
	let show = $derived(uiStore.isMobile && inWorkspace);
	let canGoBack = $derived(segments.length >= 1);

	// Deterministic parent (drop the last path segment) — used as a safe
	// fallback when there's no in-app history to go back to (deep link).
	let parentHref = $derived.by(() => {
		const parts = page.url.pathname.split('/');
		parts.pop();
		return parts.join('/') || wsPrefix || '/';
	});

	// Prefer the page's own title; fall back to the section, then a humanized
	// last path segment so pages that don't wire titleStore (e.g. /tags/[tag],
	// playbook detail) still show context instead of a blank bar.
	let title = $derived(titleStore.item ?? titleStore.section ?? humanize(segments.at(-1)));
	// A cut item ref names nothing, so it keeps its width (see .is-ref).
	let isRef = $derived(/^[A-Z][A-Z0-9]*-\d+$/.test(title));

	$effect(() => {
		if (typeof document === 'undefined') return;
		document.body.classList.toggle('has-context-bar', show);
	});
	onDestroy(() => {
		if (typeof document !== 'undefined') document.body.classList.remove('has-context-bar');
	});

	// With the keyboard up, iOS scrolls the window and takes a fixed `top: 0` off screen.
	// Null leaves the stylesheet's top.
	let keyboardTop = $state.raw<number | null>(null);
	$effect(() => {
		const vv = window.visualViewport;
		if (!show || !uiStore.keyboardVisible || !vv) return;
		let frame = 0;
		const place = () => {
			frame = 0;
			const area = visibleArea();
			// Pinch zoom shrinks the visual viewport too, and must not move the bar.
			const zoomed = Math.abs(vv.scale - 1) > 0.01;
			keyboardTop = area && !zoomed ? fixedTop(area.top) || null : null;
		};
		const schedule = () => {
			if (!frame) frame = requestAnimationFrame(place);
		};
		vv.addEventListener('resize', schedule);
		vv.addEventListener('scroll', schedule);
		window.addEventListener('scroll', schedule);
		place();
		return () => {
			vv.removeEventListener('resize', schedule);
			vv.removeEventListener('scroll', schedule);
			window.removeEventListener('scroll', schedule);
			if (frame) cancelAnimationFrame(frame);
			keyboardTop = null;
		};
	});

	function goBack() {
		if (paneOverlay.top) return paneOverlay.top.back();
		// history.back() restores the list's scroll/filter state when we got
		// here via in-app navigation; fall back to the computed parent on a
		// deep link (no in-app history to pop) (PLAN-1694).
		if (inAppNavs > 0 && typeof history !== 'undefined') {
			history.back();
		} else {
			goto(parentHref);
		}
	}
</script>

{#if show}
	<header class="context-bar" class:over-pane={keyboardTop !== null && !coveredPage.active} style:top={keyboardTop === null ? undefined : `${keyboardTop}px`}>
		{#if canGoBack}
			<button class="cb-back" type="button" onclick={goBack} aria-label="Back">
				<svg width="20" height="20" viewBox="0 0 20 20" fill="none" aria-hidden="true">
					<path
						d="M12.5 4L6.5 10L12.5 16"
						stroke="currentColor"
						stroke-width="1.8"
						stroke-linecap="round"
						stroke-linejoin="round"
					/>
				</svg>
			</button>
		{/if}
		<h1 class="cb-title" class:is-ref={isRef}>{title}</h1>
		<div class="cb-ws">
			<WorkspaceSwitcher mobile={true} />
		</div>
		<AccountButton />
	</header>
{/if}

<style>
	.context-bar {
		position: fixed;
		top: 0;
		left: 0;
		right: 0;
		z-index: 40; /* same band as the bottom nav; opposite edge */
		display: flex;
		align-items: center;
		gap: var(--space-2);
		height: calc(var(--context-bar-height) + var(--safe-top));
		padding-top: var(--safe-top);
		padding-left: var(--space-2);
		padding-right: var(--space-2);
		background: var(--bg-secondary);
		border-bottom: 1px solid var(--border);
	}
	/* The window scroll that moved this bar also slid an open item (PaneHost, 44) up
	   under it. A sheet inside that item still covers the bar. */
	.context-bar.over-pane {
		z-index: 45;
	}
	:global(body:has(.item-pane .bs-overlay)) .context-bar.over-pane {
		z-index: 40;
	}
	.cb-back {
		flex: 0 0 auto;
		display: flex;
		align-items: center;
		justify-content: center;
		width: 40px;
		height: 40px;
		background: none;
		border: none;
		border-radius: var(--radius-sm);
		color: var(--text-primary);
		cursor: pointer;
	}
	.cb-back:hover {
		background: var(--bg-hover);
	}
	.cb-title {
		flex: 1;
		min-width: 0;
		margin: 0;
		font-size: 1.15em;
		font-weight: 600;
		color: var(--text-primary);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	/* Workspace switcher, right-anchored. Capped so a long workspace name
	   can't crowd out the title — the switcher's own `.name` ellipsizes. */
	.cb-ws {
		flex: 0 1 auto;
		min-width: 0;
		max-width: 62%;
	}
	/* Phone text scales up; keep room for a short title or ref beside the
	   switcher (100px is Back, the avatar and the gaps). */
	@media (pointer: coarse) {
		.cb-ws {
			max-width: min(62%, calc(100% - 100px - 5em));
		}
		/* A ref stays whole and the workspace name shortens. The cap leaves
		   the switcher a tappable width beside a very long prefix. */
		.cb-title.is-ref {
			flex: 1 0 auto;
			max-width: calc(100% - 100px - 48px);
		}
	}
	/* The embedded <WorkspaceSwitcher> paints its trigger with the same
	   --bg-secondary as this bar, so it'd vanish. Lift it onto --bg-tertiary
	   and size it to fill the bar's height (without growing the bar) so it
	   reads as a substantial control rather than a small floating chip. */
	.cb-ws :global(.current) {
		max-width: 100%;
		min-height: 34px;
		padding: var(--space-2) var(--space-3);
		background: var(--bg-tertiary);
		font-size: 1em;
	}
	.cb-ws :global(.current:hover) {
		background: var(--bg-hover);
	}

	/* Touch: a 44x44 area around the same look. */
	@media (pointer: coarse) {
		.cb-back {
			position: relative;
		}
		.cb-back::after {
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
