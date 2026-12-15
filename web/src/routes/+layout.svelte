<script lang="ts">
	import { focusMain } from '$lib/a11y/focusMain';
	import { isAccountShellPath } from '$lib/utils/isAccountShellPath';
	import { purgeNotUser } from '$lib/chat/chatRecords';
	import { modKeyLabel } from '$lib/utils/platform';
	import '../app.css';
	import { onMount, tick, untrack } from 'svelte';
	import { afterNavigate, goto } from '$app/navigation';
	import { page } from '$app/state';
	import { workspaceStore } from '$lib/stores/workspace.svelte';
	import { tabsStore } from '$lib/stores/tabs.svelte';
	import { accessStream } from '$lib/services/accessStream.svelte';
	import { chatStore } from '$lib/stores/chat.svelte';
	import { chatSetting } from '$lib/stores/chatSetting.svelte';
	import TimezoneSync from '$lib/components/TimezoneSync.svelte';
	import { authStore } from '$lib/stores/auth.svelte';
	import { legalNoticeStore } from '$lib/stores/legalNotice.svelte';
	import {
		reloadForIdentityChange,
		clearPersistentIdentityState,
	} from '$lib/stores/identityReload.svelte';
	import { uiStore } from '$lib/stores/ui.svelte';
	import { coveredPage } from '$lib/stores/coveredPage.svelte';
	import { titleStore } from '$lib/stores/title.svelte';
	import { currentPathSearch } from '$lib/utils/pageLocation';
	import { setAccessRevokedHandler, setRateLimitHandler, setDatabaseBusyHandler, setIdentityProvider, setNetworkUnreachableHandler, setReturnPathProvider } from '$lib/api/client';
	import { notifyServerBusy, notifyDatabaseBusy } from '$lib/api/serverBusyToast';
	import { notifyNetworkUnreachable } from '$lib/api/networkUnreachableToast';
	import { localIndex } from '$lib/stores/localIndex.svelte';
	import { sweepExpiredRefusedRawDrafts } from '$lib/items/refusedRawDraft';
	import { lastWorkspace } from '$lib/stores/lastWorkspace.svelte';
	import { pickShellWorkspace } from '$lib/stores/shellWorkspace';
	import { collectionStore } from '$lib/stores/collections.svelte';
	import { paneOverlay } from '$lib/stores/paneOverlay.svelte';
	import Sidebar from '$lib/components/layout/Sidebar.svelte';
	import TopBar from '$lib/components/layout/TopBar.svelte';
	import ChatHost from '$lib/components/chat/ChatHost.svelte';
	import MobileYouBar from '$lib/components/layout/MobileYouBar.svelte';
	import GlobalBottomBar from '$lib/components/layout/GlobalBottomBar.svelte';
	import CommandPalette from '$lib/components/search/CommandPalette.svelte';
	import ToastContainer from '$lib/components/common/ToastContainer.svelte';
	import PlanLimitPrompt from '$lib/components/billing/PlanLimitPrompt.svelte';
	import CreateWorkspaceModal from '$lib/components/layout/CreateWorkspaceModal.svelte';
	import OpenChildrenDialog from '$lib/components/OpenChildrenDialog.svelte';
	import PendingEditsDialog from '$lib/components/PendingEditsDialog.svelte';
	import ConfirmDialog from '$lib/components/ConfirmDialog.svelte';
	import LegalNoticeDialog from '$lib/components/LegalNoticeDialog.svelte';
	import { isMod, isInputFocused } from '$lib/utils/keyboard';
	import { characterKey } from '$lib/a11y/characterShortcuts.svelte';
	import { isBlockedByModal } from '$lib/a11y/viewerBackdrop';
	import KeyboardShortcuts from '$lib/components/common/KeyboardShortcuts.svelte';

	let { children } = $props();

	let authReady = $state(false);
	// An ATTEMPT has been made, not a load has SUCCEEDED (TASK-2200). The old
	// name said the latter and the code did the former — it is set before the
	// call and never reset, so a `loadAll` that REJECTED read afterwards as a
	// completed load. That was half of the cold-load-during-outage shell brick:
	// the flag it left behind disabled the only automatic retry this effect has.
	//
	// Deliberately still set BEFORE the call, and deliberately not reset on
	// failure. Setting it only on success would re-arm an effect whose guard
	// READS `workspaceStore.loading`, so every failed attempt would flip that
	// dependency and re-run the effect — a hot retry loop against a server that
	// is down. Recovery belongs where it can be gated on a CONDITION rather than
	// on a flag: `workspaceStore.recoverIfMissing`, driven by the workspace
	// layout's sync subscriber.
	// One-shot latch so the effect below issues `loadAll` once per session
	// rather than on every re-run. RE-ARMED ON AN IDENTITY CHANGE (BUG-2991):
	// the workspace store now drops the previous user's list
	// when the signed-in user changes, and this latch is what would otherwise
	// stop the new user's list ever being fetched — logout is an SPA
	// navigation, so this layout stays mounted and the latch stays true. The
	// symptom would be TASK-2200's exactly: an empty sidebar with no links and
	// nothing but F5 to fix it.
	let workspacesRequested = $state(false);
	let authLoadFailed = $state(false);
	let isAuthPage = $derived(
		page.url.pathname === '/login'
		|| page.url.pathname === '/register'
		|| page.url.pathname === '/setup'
		|| page.url.pathname === '/forgot-password'
		|| page.url.pathname.startsWith('/reset-password/')
		|| page.url.pathname.startsWith('/join/')
		|| page.url.pathname.startsWith('/auth/cli/')
		|| page.url.pathname === '/activate'
 || page.url.pathname.startsWith('/claim/')
	);
	let isSharePage = $derived(page.url.pathname.startsWith('/s/'));
	let isConsolePage = $derived(isAccountShellPath(page.url.pathname));
	// Exactly /messages or below it: /messagesfoo is not the chat inbox.
	let isMessagesPage = $derived(
		page.url.pathname === '/messages' || page.url.pathname.startsWith('/messages/')
	);

	// Inside a workspace route ([username]/[workspace]/…) the mobile chrome is
	// the BottomNav + AccountSheet + contextual bar (PLAN-1694 Phase 2-3), so the
	// global mobile <TopBar /> is retired there. It's kept for non-workspace
	// shell pages; You pages use MobileYouBar and the shared bottom bar.
	let inWorkspace = $derived(!!page.params.workspace);
	$effect(() => {
		if (inWorkspace || !authReady || !authStore.authenticated) return;
		const ws = pickShellWorkspace(workspaceStore.workspaces, lastWorkspace.current, tabsStore.tabs);
		if (ws) untrack(() => {
			if (workspaceStore.current?.id !== ws.id) void workspaceStore.setCurrent(ws);
			void collectionStore.ensureCollections(ws.slug).catch(() => {});
		});
	});

	let showMobileTopbar = $derived(uiStore.isMobile && !inWorkspace && !isMessagesPage && !isConsolePage);

	// The desktop opener unmounts on expand. Check focus before it disappears,
	// then wait for the sidebar to stop being inert.
	$effect.pre(() => {
		if (!uiStore.sidebarOpen || !document.activeElement?.matches('.sidebar-expand-btn')) return;
		void tick().then(() => {
			if (!uiStore.sidebarOpen || coveredPage.active || document.activeElement !== document.body) return;
			document.querySelector<HTMLElement>('.collapse-sidebar-btn')?.focus({ preventScroll: true });
		});
	});

	// `body.has-mobile-topbar` gates the .app-layout top padding in app.css so
	// the offset only applies when the fixed mobile TopBar is actually rendered.
	$effect(() => {
		if (typeof document === 'undefined') return;
		document.body.classList.toggle('has-mobile-topbar', showMobileTopbar);
	});

	// Register the 403-purge handler ONCE at app bootstrap (PLAN-1343
	// / TASK-1360). The API client's request() path invokes this on
	// GET/HEAD 403 for workspace-scoped endpoints; we drop the
	// entire workspace cache because Pad's 403 source is the
	// workspace-access middleware, which means access to the whole
	// workspace is gone — purging a single row would leave the rest
	// stale (TASK-1360). Registration lives here
	// instead of inside client.ts to keep client.ts free of a store
	// import that would create a circular dep.
	// Who the API client stamps outgoing requests as (BUG-2983). Registered
	// here, not imported there, for the reason the handler below is: client.ts
	// importing the auth store would make a cycle.
	setIdentityProvider(() => authStore.userId || null);
	// The 401 return-to target is the page, which under an open Chat is not the address bar (TASK-4315).
	setReturnPathProvider(currentPathSearch);

	setAccessRevokedHandler((scope) => {
		// BUG-2983 widened this seam from 403-only to "this workspace is not
		// reachable", because a workspace the caller is not a member of answers
		// 404, not 403 — so this handler never fired for the commonest case
		// there is, and the client re-requested until the rate limiter answered.
		//
		// `markUnreachable` rather than a bare `reset`: reset alone leaves the
		// next bootstrap cold, which refetches, which 404s, which resets. The
		// mark is what makes the refusal terminal for this identity, and it is
		// cleared on identity change.
		// STAMPED IDENTITY, not the current one. A 404 can
		// land after a sign-out or a user switch; recording it against whoever is
		// signed in now would refuse the workspace to a user who never asked and
		// may well be a member — and the identity-change clear has already run by
		// then, so nothing would undo it.
		const issuedAs = scope.identity;
		const now = authStore.userId || null;
		if (issuedAs !== undefined && issuedAs !== now) return;
		localIndex.markUnreachable(scope.workspace, now);
	});

	// Register the "server busy" toast for surfaced 429s (TASK-2080 /
	// PLAN-1984). The API client fires this seam once per surfaced 429;
	// `notifyServerBusy` dedupes a burst down to a single non-alarming toast.
	// Wired here (not inside client.ts) so client.ts stays free of a
	// toast-store import, matching the access-revoked split above.
	setRateLimitHandler((retryAfterMs) => {
		notifyServerBusy(retryAfterMs);
	});
	// The database bound's 503 `database_busy` (TASK-4278): one deduped toast
	// carrying the server's plain sentence ("nothing was saved" for a write).
	setDatabaseBusyHandler(({ message }) => {
		notifyDatabaseBusy(message);
	});
	// A request whose fetch rejected before any response (TASK-2202): one
	// deduped "can't reach the server" error toast, beside whatever the call
	// site shows. Same split as the busy toast above.
	setNetworkUnreachableHandler(() => {
		notifyNetworkUnreachable();
	});

	onMount(() => {
		// Re-arm the one-shot workspace-load latch whenever the signed-in user
		// changes (BUG-2991). Registered here rather than folded
		// into the store's own listener because the latch is THIS component's
		// state: the store drops the list, and the component has to be willing
		// to ask for it again. Returned unsubscribe runs on destroy.
		//
		// Deliberately outside the async body below — an `onMount` that returns
		// a Promise has its resolved value ignored, so a cleanup returned from
		// an async `onMount` is never called.
		return authStore.onIdentityChange((previousUserId) => {
			// Re-armed for the pre-reload window: this latch is THIS component's
			// state and the reload below may not have happened yet.
			workspacesRequested = false;
			// WHAT A REAL IDENTITY CHANGE DOES TO THIS TAB (BUG-3005):
			// clear the persistent state a reload
			// would not drop, then reload.
			//
			// Three successive passes each found another layer of surfaces holding
			// the previous user's data, because the fix was per-surface and the
			// population is "everything in the tab that ever held a fetch". A
			// reload ends the enumeration: every store, component, cache and
			// in-flight request goes at once, and no future surface has to be
			// remembered. What it does NOT drop — localStorage, sessionStorage,
			// IndexedDB — is still an enumeration, but over STORAGE KEYS, which
			// is bounded and greppable.
			// ONLY WHEN SOMEBODY WAS SIGNED IN BEFORE. A sign-IN from an
			// unauthenticated tab changes the identity, but the state it would
			// be dropping is anonymous — nobody's private data — and reloading
			// there puts a full page load in the middle of the login flow.
			if (!previousUserId) return;

			// SIGN-OUT CLEARS BUT DOES NOT RELOAD. Both sign-out sites navigate
			// away by themselves — account delete with `location.href`, console
			// logout with a hard navigation for the same reason — and a reload
			// racing them ABORTS one of the two. That is not a hypothesis: it
			// is `account-delete.spec.ts:147` failing with
			// `net::ERR_ABORTED; maybe frame was detached?`, which is how this
			// branch learned it. The persistent clears still have to happen,
			// because a hard navigation drops the tab's memory and not
			// localStorage, sessionStorage or IndexedDB.
			//
			// A SWAP has no such navigation of its own, so there the reload IS
			// the mechanism.
			//
			// The property is the same either way: every transition away from a
			// real user drops that user's in-tab state.
			if (!authStore.userId) {
				clearPersistentIdentityState();
				return;
			}
			reloadForIdentityChange();
		});
	});

	onMount(async () => {
		// BUG-3571 part 2 follow-up: drop every user's kept drafts past their
		// TTL, which otherwise expire only when read.
		sweepExpiredRefusedRawDrafts();
		// Initialize theme
		const savedTheme = localStorage.getItem('pad-theme');
		if (savedTheme === 'light' || savedTheme === 'dark') {
			document.documentElement.setAttribute('data-theme', savedTheme);
		} else if (window.matchMedia('(prefers-color-scheme: light)').matches) {
			document.documentElement.setAttribute('data-theme', 'light');
		}

		// Share pages bypass auth entirely
		if (isSharePage) {
			authReady = true;
			return;
		}

		// Check auth status before loading the app
		try {
			const auth = await authStore.load();
			if (!auth) {
				if (!isAuthPage) {
					goto('/login', { replaceState: true });
				}
				authReady = true;
				return;
			}
			if (auth.setup_required) {
				if (!isAuthPage) {
					goto('/login', { replaceState: true });
				}
				authReady = true;
				return;
			}
			if (!auth.authenticated) {
				if (!isAuthPage) {
					goto('/login', { replaceState: true });
				}
				authReady = true;
				return;
			}
		} catch {
			// If auth check fails, proceed anyway (server may not support it).
			// Track this so the workspace loader effect below can still fire — in
			// this case authStore.authenticated stays false but we still want to
			// load the workspace list.
			authLoadFailed = true;
		}

		authReady = true;
	});

	// The first identity a tab establishes fires no change event, so sweep other identities' chat
	// records whenever an identity is present. An anonymous page (a session-expiry reload) keeps them.
	$effect(() => {
		const id = authStore.userId;
		if (!authReady || !id) return;
		untrack(() => purgeNotUser(id));
	});

	$effect(() => {
		// Load workspaces once auth is resolved and we're on an app page.
		// This runs after onMount AND on subsequent navigation (e.g., post-login
		// when the user moves from /login → / → /{user}/{workspace}),
		// which a one-shot onMount would miss. Fixes BUG-584.
		//
		// We gate on (authenticated || authLoadFailed) rather than !isAuthPage
		// alone: authReady flips true inside the unauthenticated branches of
		// onMount BEFORE the /login redirect completes, so during that window a
		// logged-out user on a protected route would otherwise fire loadAll()
		// and latch workspacesRequested=true, blocking the retry after login.
		// authLoadFailed covers the deployment case where the auth endpoint is
		// unavailable and authStore.authenticated stays false by design.
		if (
			authReady &&
			(authStore.authenticated || authLoadFailed) &&
			!isAuthPage &&
			!isSharePage &&
			!workspacesRequested &&
			!workspaceStore.loading
		) {
			workspacesRequested = true;
			void workspaceStore.ensureAll().catch(() => {});
			// The open set is per user, so there is none to load without one
			// (the auth-endpoint-unavailable case). Until it answers, and if it
			// fails, every workspace reads as having no stored route.
			if (authStore.authenticated) {
				tabsStore.load().catch(() => {});
				// Live gain/loss of workspaces (TASK-3275). One per tab; start()
				// is idempotent and follows identity changes itself.
				accessStream.start();
			}
		}
	});

	// Not over email verification either, which signed-in people also reach.
	const showNotices = $derived(
		authReady &&
			authStore.authenticated &&
			!isAuthPage &&
			!isSharePage &&
			!page.url.pathname.startsWith('/verify-email/')
	);
	$effect(() => {
		if (!showNotices) return;
		untrack(() => legalNoticeStore.start());
		return () => untrack(() => legalNoticeStore.stop());
	});

	// Resume and poll results wait until the user leaves the current page.
	afterNavigate((nav) => {
		if (!nav.shallow && showNotices) legalNoticeStore.onNavigate();
	});

	// The chat unread count (TASK-4044) runs only while the signed-in user has
	// Chat on. While it is off, signed out or not yet known, the store is
	// STOPPED, not merely unstarted: a never-started store still answers an
	// access-stream resync with a fetch. The first run always calls one of the
	// two (chatGate starts null), so a store is never left unstarted. chatGate
	// is a plain edge tracker and the calls are untracked, so this effect
	// writes nothing it reads.
	let chatGate: boolean | null = null;
	$effect(() => {
		const wanted = authReady && authStore.authenticated && chatSetting.enabled;
		untrack(() => {
			if (wanted === chatGate) return;
			chatGate = wanted;
			if (wanted) chatStore.start();
			else chatStore.stop();
		});
	});

	function handleKeydown(e: KeyboardEvent) {
		// TASK-2430 — the root app-shell shortcuts were entirely unguarded. Every
		// one of them mutates SHELL state (search palette, sidebar/topbar, detail
		// panel, quick-add, collection search, the shortcuts modal) that sits
		// UNDER a frontmost viewer, and `isInputFocused()` cannot help: it only
		// recognises text controls, so a focused viewer BUTTON reads as "not
		// typing" and every shortcut below fires straight through the viewer.
		//
		// The owner argument is `null` on purpose: the surface asking to act is
		// the app shell itself, which by construction is never inside a viewer
		// portal or a top-layer `<dialog>` — so ANY frontmost surface blocks it.
		// That also gives the native-dialog branch its due: a `showModal()` dialog
		// owns the screen, and Cmd+K must not open a search palette behind it.
		//
		// `isBlockedByModal` returns false on an empty stack, so with no viewer
		// and no open native modal every shortcut behaves exactly as before.
		//
		// ONE DELIBERATE COLLATERAL CHANGE, from the native-dialog branch: `?`
		// no longer toggles the Keyboard Shortcuts modal CLOSED from inside
		// itself (it is a `Modal`, i.e. a `showModal()` dialog). Escape and its
		// close button both still dismiss it — `Modal.svelte` owns `cancel` —
		// so nothing becomes undismissable, and a global shortcut acting from
		// inside a modal that owns the screen was the bug, not the feature. The
		// Escape branches below are likewise now unreachable while that modal is
		// up; they remain as the backstop for the non-modal `searchOpen` palette,
		// which is a plain overlay and not a dialog.
		if (isBlockedByModal(null)) return;
		if (isMod(e) && e.key === 'k') {
			e.preventDefault();
			uiStore.toggleSearch();
			return;
		}
		if (isMod(e) && e.key === '\\') {
			e.preventDefault();
			uiStore.toggleChrome();
			return;
		}
		// Nothing here binds Mod+[ or Mod+] (BUG-2666): they are Back/Forward in
		// Chrome and Safari on macOS and in Firefox on macOS and Linux, and a
		// page that prevents them takes the browser's history keys away.
		// Chrome does not reserve them, so it delivers them here, and the ⌘]
		// that used to sit here cancelled Forward to toggle state no component
		// rendered.
		// Quick-add is `c` (BUG-3465). Mod+N stays bound but reaches a page only
		// in an installed-app window: Chrome and Edge reserve it for a new window
		// (Chromium IsReservedCommandOrKey), Firefox declares accel+N
		// reserved="true", and Safari reportedly does not dispatch it (no Apple
		// statement; evidence on BUG-3465).
		if (isMod(e) && e.key === 'n') {
			e.preventDefault();
			uiStore.requestQuickAdd();
			return;
		}
		// Single-character shortcuts go through characterKey(), so the
		// "single-key shortcuts" switch (WCAG 2.1.4) turns every one of them off.
		const ch = characterKey(e);
		if (ch === 'c' && !isInputFocused()) {
			e.preventDefault();
			uiStore.requestQuickAdd();
			return;
		}
		if (isMod(e) && e.key === 'f') {
			// Only intercept Cmd+F if a page has registered a handler (e.g. the
			// collection list page opens its filter search). On other pages —
			// notably item/document views — let it fall through to the browser's
			// native find so users can search the document contents. (BUG-986)
			if (uiStore.hasCollectionSearchHandler) {
				e.preventDefault();
				uiStore.triggerCollectionSearch();
			}
			return;
		}
		if (ch === '?' && !isInputFocused()) {
			e.preventDefault();
			uiStore.toggleShortcuts();
			return;
		}
		if (e.key === 'Escape' && uiStore.shortcutsOpen) {
			uiStore.closeShortcuts();
			return;
		}
		if (e.key === 'Escape' && uiStore.searchOpen) {
			uiStore.closeSearch();
		}
	}
</script>

<svelte:head>
	<title>{titleStore.title}</title>
	<meta name="description" content="Project Management for the agent era" />
	<meta property="og:title" content="Pad" />
	<meta property="og:description" content="Project Management for the agent era" />
	<!-- The link-preview card from the brand master (TASK-3514, docs/brand/mark/export.mjs --og). -->
	<meta property="og:image" content="/og-card.png" />
	<meta property="og:image:width" content="1200" />
	<meta property="og:image:height" content="630" />
	<meta property="og:type" content="website" />
</svelte:head>

<svelte:window onkeydown={handleKeydown} />

{#snippet skipLink()}
	<a
		class="skip-link"
		href="#main-content"
		inert={coveredPage.active || paneOverlay.mobileOverlayActive}
		onkeydown={(event) => {
			// Keep the collection's Enter shortcut from opening the selected row.
			if (event.key === 'Enter') event.stopPropagation();
		}}
		onclick={(event) => {
			// The panes own history. A fragment navigation would add an entry.
			event.preventDefault();
			const main = document.getElementById('main-content');
			if (!event.currentTarget.inert && main && !main.inert) focusMain(main);
		}}
	>Skip to content</a>
{/snippet}

{#if !authReady}
	<!-- Auth check in progress — blank screen to avoid flash -->
{:else if isAuthPage || isSharePage}
	{@render children()}
{:else if (isConsolePage || isMessagesPage) && uiStore.isMobile}
	{@render skipLink()}
	<!-- Phone You pages and standalone messages keep the document scroller.
	     The header, chat host, search palette and bar sit outside covered content. -->
	<!-- Inert behind the item pane's phone overlay on home (TASK-4902), as the
	     workspace layout inerts its chrome. -->
	<div style="display: contents" inert={paneOverlay.mobileOverlayActive}>
		{#if isConsolePage}<MobileYouBar />{/if}
	</div>
	<main class="main-content" id="main-content" inert={coveredPage.active}>
		{@render children()}
	</main>
	<ChatHost />
	<CommandPalette />
	<!-- The compact phone bar: a sibling of the host, outside the inert wrapper above, so it stays live under the Chat sheet. -->
	<div style="display: contents" inert={paneOverlay.mobileOverlayActive}>
		<GlobalBottomBar />
	</div>
	<CreateWorkspaceModal
		onWorkspaceCreated={(ws) => uiStore.requestConnectAfterNavigate(ws.slug)}
	/>
	<TimezoneSync />
	<ToastContainer />
	<PlanLimitPrompt />
	<OpenChildrenDialog />
	<PendingEditsDialog />
	<ConfirmDialog />
{:else}
	{@render skipLink()}
	{#if showMobileTopbar}
		<!--
			Inside a workspace the mobile header is retired in favour of BottomNav
			+ AccountSheet + contextual bar (PLAN-1694 Phase 2-3); this is gated on
			`!inWorkspace` so it only serves non-workspace shell pages (the
			workspace picker / user home), which have no BottomNav.

			Mobile chrome: a single, always-rendered <TopBar mobile /> (IDEA-1121 /
			TASK-1122). The previous design rendered TopBar only when the sidebar
			was open and patched in a slim hamburger-only `.mobile-header` inside
			.main-content for the sidebar-closed case. That two-header split meant
			every mobile chrome feature (search, notifications, etc.) had to be
			added in two places. Consolidated to one bar; the hamburger lives in
			the TopBar's .topbar-left slot and toggles the sidebar in both
			directions. .app-layout below pads top by --topbar-height on mobile so
			content doesn't slide under the fixed bar.
		-->
		<div style="display: contents" inert={coveredPage.active}>
			<TopBar mobile />
		</div>
	{/if}
	<!--
		TASK-3520: while an overlay covers the page (the palette, a docked sheet,
		the notification panel), the regions that do not hold it are `inert`, so
		a screen reader's browse cursor cannot walk past the overlay into them.
		<main> is left live when the overlay keeps the bottom nav live (the nav
		and its sheets live inside it); the workspace layout then inerts the page
		around the nav. Sidebar inerts its own <aside>, beside which the panel
		and quick-add render.
	-->
	<div class="app-layout">
		{#if !uiStore.isMobile && uiStore.topbarOpen}
			<div style="display: contents" inert={coveredPage.active}>
				<TopBar />
			</div>
		{/if}
		{#if !uiStore.isMobile && !uiStore.topbarOpen}
			<button
				inert={coveredPage.active}
				class="topbar-expand-btn"
				onclick={() => uiStore.openTopbar()}
				aria-label="Show workspace bar"
				title="Show workspace bar ({modKeyLabel('\\')} shows both bars)"
			>
				<svg width="16" height="16" viewBox="0 0 16 16" fill="none">
					<path d="M3 6L8 11L13 6" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/>
				</svg>
			</button>

		{/if}
		<div class="app-shell">
			<Sidebar />
			{#if !uiStore.isMobile && !uiStore.sidebarOpen}
				<button
					inert={coveredPage.active}
					class="sidebar-expand-btn"
					onclick={() => uiStore.openSidebar()}
					aria-label="Open sidebar"
					title="Open sidebar ({modKeyLabel('\\')} shows both bars)"
				>
					<svg width="16" height="16" viewBox="0 0 16 16" fill="none">
						<path d="M6 3L11 8L6 13" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/>
					</svg>
				</button>
			{/if}
			<!--
				A sheet that keeps the bottom nav live leaves <main> live only inside a
				workspace, where BottomNav is in it. Elsewhere the bar is GlobalBottomBar,
				mounted outside <main>, so <main> goes inert like any covered page.
			-->
			<main class="main-content" id="main-content" inert={coveredPage.active && !(coveredPage.keepsBottomNav && inWorkspace)}>
				{@render children()}
			</main>
		</div>
	</div>

	<ChatHost />
	{#if !inWorkspace}
		<GlobalBottomBar />
	{/if}
	<CommandPalette />
	<!--
		Stage the Connect-modal auto-open signal (PLAN-1519 / TASK-1526)
		from the post-create/import success path. The modal handles its
		own goto() so the signal is sitting on uiStore by the time the
		workspace +page.svelte mounts and consumes it. Import is wired
		intentionally — claim-code value is independent of how the
		workspace got created.
	-->
	<CreateWorkspaceModal
		onWorkspaceCreated={(ws) => uiStore.requestConnectAfterNavigate(ws.slug)}
	/>
	<TimezoneSync />
	<ToastContainer />
	<PlanLimitPrompt />
	<OpenChildrenDialog />
	<PendingEditsDialog />
	<ConfirmDialog />
	<KeyboardShortcuts visible={uiStore.shortcutsOpen} onclose={() => uiStore.closeShortcuts()} />
{/if}

{#if showNotices && legalNoticeStore.notice}
	<LegalNoticeDialog notice={legalNoticeStore.notice} ondismiss={() => legalNoticeStore.dismiss()} />
{/if}

<style>
	.skip-link {
		position: fixed;
		z-index: 100;
		top: calc(env(safe-area-inset-top, 0px) + var(--space-3));
		left: var(--space-3);
		padding: var(--space-2) var(--space-4);
		background: var(--bg-raised);
		color: var(--text-primary);
		border-radius: var(--radius);
		box-shadow: var(--shadow-md);
	}
	.skip-link:not(:focus) {
		clip-path: inset(50%);
		pointer-events: none;
	}
	.skip-link:focus,
	.sidebar-expand-btn:focus-visible {
		outline: 2px solid var(--accent-primary);
		outline-offset: 2px;
	}
	.main-content:focus {
		outline: none;
	}
	.app-layout {
		position: relative;
		display: flex;
		flex-direction: column;
		height: 100vh;
		overflow: hidden;
	}
	.app-shell {
		position: relative;
		display: flex;
		flex: 1;
		min-height: 0;
		overflow: hidden;
	}
	.main-content {
		flex: 1;
		overflow-y: auto;
		min-width: 0;
	}
	/*
		Mobile: the consolidated <TopBar mobile /> is rendered as a sibling
		of .app-layout and uses position: fixed (z-index 35). Without an
		offset the .app-layout content would slide under the bar. Pad the
		layout's top by --topbar-height on the same breakpoint that
		uiStore.isMobile uses (≤768px) so the chrome stacks cleanly. The
		Sidebar already accounts for --topbar-height itself in its mobile
		fixed positioning, so the fix lives here on the layout container.
	*/
	@media (max-width: 768px) {
		/*
			Only offset for the mobile TopBar when it's actually rendered — i.e.
			on non-workspace shell pages. Inside a workspace the TopBar is retired
			(PLAN-1694 Phase 2-3) so the layout runs full-height; the contextual
			detail bar handles its own offset via body.has-context-bar in app.css.
		*/
		:global(body.has-mobile-topbar) .app-layout {
			padding-top: var(--topbar-height);
		}
	}
	/*
		Expand tabs (both .topbar-expand-btn and .sidebar-expand-btn).
		IDEA-757: persistent low-opacity affordance. ⌘\ toggles BOTH the
		sidebar and the topbar at once — a user who hits it accidentally
		needs to see *something* clickable to recover, even before they
		move the mouse. Idle opacity (0.5) keeps the tabs faintly visible
		so the affordance never disappears; hover amplifies to full. The
		button tooltip ("Show workspace bar (⌘\)" / "Open sidebar (⌘\)")
		teaches the shortcut once the user notices the tab.
	*/
	.topbar-expand-btn {
		position: absolute;
		top: 0;
		left: 50%;
		transform: translateX(-50%);
		z-index: 10;
		display: flex;
		align-items: center;
		justify-content: center;
		width: 48px;
		height: 20px;
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-top: none;
		border-radius: 0 0 var(--radius) var(--radius);
		color: var(--text-muted);
		cursor: pointer;
		padding: 0;
		opacity: 0.5;
		transition: opacity 0.2s ease, color 0.15s ease, background 0.15s ease;
	}
	.app-layout:hover .topbar-expand-btn {
		opacity: 1;
	}
	.topbar-expand-btn:hover {
		color: var(--text-primary);
		background: var(--bg-hover);
	}
	.sidebar-expand-btn {
		position: absolute;
		left: 0;
		top: 50%;
		transform: translateY(-50%);
		z-index: 10;
		display: flex;
		align-items: center;
		justify-content: center;
		width: 20px;
		height: 48px;
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-left: none;
		border-radius: 0 var(--radius) var(--radius) 0;
		color: var(--text-muted);
		cursor: pointer;
		padding: 0;
		opacity: 0.5;
		transition: opacity 0.2s ease, color 0.15s ease, background 0.15s ease;
	}
	.app-shell:hover .sidebar-expand-btn,
	.sidebar-expand-btn:focus-visible {
		opacity: 1;
	}
	.sidebar-expand-btn:hover {
		color: var(--text-primary);
		background: var(--bg-hover);
	}
</style>
