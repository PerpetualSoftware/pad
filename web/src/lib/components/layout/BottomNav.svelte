<!--
	BottomNav — the phone bar, everywhere a signed-in phone can be (PLAN-1694,
	reworked in TASK-4546).

	Five slots, the same for everyone: Home · Workspace · Quick-capture
	(center ＋) · Recent · Search.
	  - Home links to / and carries the Needs you count; it is active on /,
	    /needs and /agenda, which are reached from it.
	  - Workspace opens WorkspaceSheet (current workspace + Switch, Navigate,
	    Collections) for the current or last workspace; tapping a collection's
	    "+" closes the sheet and opens QuickCaptureSheet targeting that
	    workspace and collection. With no workspace it goes to Home, which also
	    offers workspace creation.
	  - ＋ opens QuickCaptureSheet (BUG-1765) with no preselected collection so
	    the default applies; outside a workspace it captures into the last
	    workspace.
	  - Recent links to /recent, the items viewed last in every workspace, and is
	    active only there. The tap tells that page which item was open.
	  - Search opens the command palette.
	The Account sheet, which holds the Chat row, opens from the avatar in the top
	bar (AccountButton), not from this bar. phoneNav holds which docked sheet is open, so only one is.

	The workspace layout mounts it directly; GlobalBottomBar mounts the same bar
	outside a workspace. Shows only on mobile (uiStore.isMobile) when signed in.
	Toggles `body.has-bottom-nav` so app.css reserves the bar's height.
-->
<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { goto, afterNavigate } from '$app/navigation';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { homeOverview } from '#lib/stores/homeOverview.svelte.ts';
	import { lastWorkspace } from '#lib/stores/lastWorkspace.svelte.ts';
	import { tabsStore } from '#lib/stores/tabs.svelte.ts';
	import { pickShellWorkspace } from '#lib/stores/shellWorkspace.ts';
	import { phoneNav } from './phoneNav.svelte';
	import { page } from '$app/state';
	import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
	import { uiStore } from '#lib/stores/ui.svelte.ts';
	import { avatarColor, avatarInitial } from '#lib/utils/avatar.ts';
	import { getActiveKey } from '#lib/nav/destinations.ts';
	import { recentVisit } from '#lib/stores/recentVisit.svelte.ts';
	import { chatSurface } from '#lib/stores/chatSurface.svelte.ts';
	import QuickCaptureSheet from '#lib/components/layout/QuickCaptureSheet.svelte';
	import WorkspaceSheet from '#lib/components/layout/WorkspaceSheet.svelte';
	import { workspacePrefix } from '#lib/utils/workspace-route.ts';


	let workspace = $derived(workspaceStore.current ?? pickShellWorkspace(workspaceStore.workspaces, lastWorkspace.current, tabsStore.tabs));
	let wsSlug = $derived(workspace?.slug);
	// '' when no link can be built (BUG-4802).
	let wsPrefix = $derived(workspacePrefix(workspace, page.params));
	let inWorkspace = $derived(!!wsPrefix && (page.url.pathname === wsPrefix || page.url.pathname.startsWith(wsPrefix + '/')));
	let wsName = $derived(workspace?.name ?? 'Workspace');
	let activeKey = $derived(getActiveKey(page.url.pathname, wsPrefix));

	let workspaceOpen = $derived(phoneNav.sheet === 'workspace');
	const supportView = $derived(!!workspaceStore.currentMembership?.support_view);
	let captureOpen = $derived(!supportView && phoneNav.sheet === 'capture');
	let capturePreselect = $state<{ workspace: string; collection: string } | null>(null);
	let homeActive = $derived(['/', '/needs', '/agenda'].includes(page.url.pathname));
	let recentActive = $derived(page.url.pathname === '/recent');

	// "Workspace" owns all in-workspace navigation, Activity included, so light it
	// whenever the active page is workspace content.
	let onWorkspaceContent = $derived(!!activeKey && !uiStore.searchOpen && !captureOpen && !chatSurface.isOpen);

	// Tap toggles: a second tap on the active slot closes its surface. Opening
	// any of the bar's surfaces (Workspace / Search / Quick-capture) closes the
	// others, Account and Chat included (BUG-1765).
	function closeAllSurfaces() {
		phoneNav.sheet = null;
		uiStore.closeSearch();
	}
	// With the Chat sheet open, another slot waits for Chat to close (its history
	// entries must not stay under the next surface), then runs. Chat closed: now.
	function afterChat(run: () => void) {
		if (!chatSurface.closeThen(run)) run();
	}
	function toggleWorkspace() {
		afterChat(() => {
			const next = !workspaceOpen;
			closeAllSurfaces();
			if (next) { if (workspace) phoneNav.sheet = 'workspace'; else void goto('/'); }
		});
	}
	function toggleSearch() {
		afterChat(() => {
			const next = !uiStore.searchOpen;
			closeAllSurfaces();
			if (next) uiStore.openSearch();
		});
	}
	function toggleCapture() {
		afterChat(() => {
			const next = !captureOpen;
			closeAllSurfaces();
			capturePreselect = null;
			if (next) phoneNav.sheet = 'capture';
		});
	}
	function captureInto(workspaceSlug: string, collectionSlug: string) {
		closeAllSurfaces();
		capturePreselect = { workspace: workspaceSlug, collection: collectionSlug };
		phoneNav.sheet = 'capture';
	}

	// Home and Recent are links: with Chat closed the browser's own click goes there.
	function openPage(event: MouseEvent, href: '/' | '/recent') {
		if (href === '/recent') recentVisit.tap(page.url, page.params);
		closeAllSurfaces();
		if (chatSurface.closeThen(() => void goto(href))) event.preventDefault();
	}
	// Own Home and Needs arrivals on phone; Agenda waits for its first list read.
	// Match YouNav's refresh policy without tracking loader-owned state.
	let lastPath = '';
	$effect(() => {
		const path = page.url.pathname;
		if (!uiStore.isMobile || !authStore.authenticated) return;
		const arrived = path !== lastPath;
		lastPath = path;
		untrack(() => {
			if (path === '/agenda') return;
			if (homeActive) { if (arrived) void homeOverview.arrive(path); }
			else if (!homeOverview.needs && !homeOverview.agenda && !homeOverview.loading) void homeOverview.load('shell');
		});
	});
	afterNavigate(nav => { if (!nav.shallow && nav.type !== 'enter') phoneNav.sheet = null; });

	// Drive the .main-content reflow only while the bar is actually shown —
	// mobile AND no keyboard up. app.css owns the media-gated padding rule;
	// dropping the class while the keyboard hides the bar avoids a dead gap.
	$effect(() => {
		if (typeof document === 'undefined') return;
		document.body.classList.toggle('has-bottom-nav', uiStore.isMobile && authStore.authenticated && !uiStore.keyboardVisible);
	});
	onDestroy(() => {
		if (typeof document !== 'undefined') document.body.classList.remove('has-bottom-nav');
		phoneNav.sheet = null;
	});
</script>

{#if uiStore.isMobile && authStore.authenticated}
	<!--
		Hide the bar while the on-screen keyboard is up so it doesn't sit
		stranded above the keyboard (PLAN-1694 Phase 1). The docked sheets
		below stay mounted regardless — QuickCaptureSheet's title input
		raises the keyboard itself, and it must survive that.
	-->
	{#if !uiStore.keyboardVisible}
	<nav class="bottom-nav" aria-label="Primary">
		<a class="bn-item" class:active={homeActive} href="/" aria-current={homeActive ? 'page' : undefined} onclick={(e) => openPage(e, '/')}>
			<span class="bn-icon bn-home" aria-hidden="true">
				<svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
					<path d="M3 10.5 12 3l9 7.5" />
					<path d="M5 9.5V20a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1V9.5" />
					<path d="M9.5 21v-6a1 1 0 0 1 1-1h3a1 1 0 0 1 1 1v6" />
				</svg>
				{#if homeOverview.needs?.total}<span class="needs-count">{homeOverview.needs.total}</span>{/if}
			</span>
			<span class="bn-label">Home</span>
			{#if homeOverview.needs?.total}<span class="sr-only">{homeOverview.needs.total} need you</span>{/if}
		</a>
		<button
			class="bn-item"
			class:active={onWorkspaceContent || workspaceOpen}
			type="button"
			onclick={toggleWorkspace}
			aria-haspopup="dialog"
			aria-expanded={workspaceOpen}
		>
			<span class="bn-avatar" style:background={avatarColor(wsName)} aria-hidden="true">
				{avatarInitial(wsName)}
			</span>
			<span class="bn-label">Workspace</span>
		</button>

		<button
			class="bn-item bn-capture"
			class:active={captureOpen}
			type="button"
			onclick={toggleCapture}
			aria-label="Quick capture"
			disabled={supportView}
			aria-haspopup="dialog"
			aria-expanded={captureOpen}
		>
			<span class="bn-capture-plus" aria-hidden="true">
				<svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
					<path d="M12 5v14M5 12h14" />
				</svg>
			</span>
		</button>

		<a class="bn-item" class:active={recentActive} href="/recent" aria-current={recentActive ? 'page' : undefined} onclick={(e) => openPage(e, '/recent')}>
			<span class="bn-icon" aria-hidden="true">
				<svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
					<circle cx="12" cy="12" r="9" />
					<path d="M12 7v5l3.5 2" />
				</svg>
			</span>
			<span class="bn-label">Recent</span>
		</a>

		<button
			class="bn-item"
			class:active={uiStore.searchOpen}
			type="button"
			onclick={toggleSearch}
			aria-haspopup="dialog"
			aria-expanded={uiStore.searchOpen}
		>
			<span class="bn-icon" aria-hidden="true">
				<svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
					<circle cx="11" cy="11" r="7" />
					<path d="m20 20-3.8-3.8" />
				</svg>
			</span>
			<span class="bn-label">Search</span>
		</button>

	</nav>
	{/if}

	<WorkspaceSheet open={workspaceOpen} onclose={() => (phoneNav.sheet = null)} oncapture={captureInto} />

	<QuickCaptureSheet
		open={captureOpen}
		onclose={() => (phoneNav.sheet = null)}
		wsSlug={inWorkspace ? wsSlug : undefined}
		wsPrefix={inWorkspace ? wsPrefix : ''}
		preselect={capturePreselect}
	/>
{/if}

<style>
	.bn-home { position: relative; }
	.needs-count {
		position: absolute;
		top: -6px;
		left: 60%;
		font-size: max(11px, 0.65rem);
		font-weight: 700;
		line-height: 1.1;
		text-align: center;
		min-width: 18px;
		padding: 2px 4px;
		border-radius: 99px;
		background: var(--accent-amber);
		color: var(--bg-primary);
		pointer-events: none;
	}

	.bottom-nav {
		position: fixed;
		bottom: 0;
		left: 0;
		right: 0;
		z-index: 40; /* above content; sheets dock above at 45/46 but never cover this bar */
		display: flex;
		align-items: stretch;
		height: calc(var(--bottom-nav-height) + env(safe-area-inset-bottom, 0px));
		padding-bottom: env(safe-area-inset-bottom, 0px);
		background: var(--bg-secondary);
		border-top: 1px solid var(--border);
	}
	.bottom-nav :global(.bn-item) {
		font-size: 1rem;
		line-height: 1.2;
	}
	.bn-item {
		flex: 1;
		display: flex;
		flex-direction: column;
		align-items: center;
		justify-content: center;
		gap: 3px;
		background: none;
		border: none;
		cursor: pointer;
		padding: 0;
		color: var(--text-muted);
		text-decoration: none;
		font-family: var(--font-ui);
		min-width: 0;
	}
	.bn-item.active {
		color: var(--accent-primary);
	}
	.bottom-nav :global(.bn-icon) {
		width: 24px;
		height: 24px;
		display: flex;
		align-items: center;
		justify-content: center;
		flex-shrink: 0;
	}
	.bottom-nav :global(.bn-icon svg),
	.bn-capture-plus svg {
		display: block;
		flex-shrink: 0;
	}
	.bn-icon {
		line-height: 1;
	}
	.bn-avatar {
		width: 22px;
		height: 22px;
		margin: 1px 0;
		border-radius: var(--radius-sm);
		display: flex;
		align-items: center;
		justify-content: center;
		flex-shrink: 0;
		color: #fff;
		font-size: 0.72em;
		font-weight: 700;
		line-height: 1;
	}
	.bn-item.active .bn-avatar {
		box-shadow: 0 0 0 2px color-mix(in srgb, var(--accent-blue) 55%, transparent);
	}
	.bn-label {
		font-size: clamp(11px, calc(10px * var(--text-scale, 1)), 12.5px);
		font-weight: 500;
		line-height: 1.2;
		max-width: 100%;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	/* Center capture action — a raised pill so it reads as the primary action. */
	.bn-capture {
		flex: 0 0 auto;
		width: 56px;
	}
	.bn-capture-plus {
		display: flex;
		align-items: center;
		justify-content: center;
		width: 44px;
		height: 44px;
		border-radius: 50%;
		background: var(--accent-blue);
		color: #fff;
		line-height: 1;
		box-shadow: 0 2px 8px rgba(0, 0, 0, 0.35);
	}
	/* Lit while its sheet is open — same ring the Workspace avatar uses. */
	.bn-capture:disabled { opacity: 0.5; cursor: default; }
	.bn-capture.active .bn-capture-plus {
		box-shadow:
			0 0 0 2px color-mix(in srgb, var(--accent-blue) 55%, transparent),
			0 2px 8px rgba(0, 0, 0, 0.35);
	}
	/* Narrow phones (320px): reclaim 10px from the capture slot padding so the
	   "Workspace" label stays untruncated at the 12.5px scale cap. */
	@media (max-width: 360px) {
		.bn-capture {
			width: 46px;
		}
		.bottom-nav :global(.bn-label) {
			letter-spacing: -0.02em;
		}
	}
</style>
