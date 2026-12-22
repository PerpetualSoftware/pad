<script lang="ts">
	import { singularCollectionName } from '$lib/collections/singularName';
	import { focusMain } from '$lib/a11y/focusMain';
	import { confirmSignOut, signOutLogout } from '$lib/stores/signOutGuard.svelte';
	import { modKeyLabel } from '$lib/utils/platform';
	import { bindingLabel } from '$lib/keybindings/dispatch';
	import { onMount, tick } from 'svelte';
	import YouNav from './YouNav.svelte';
	import WorkspaceSwitcher from './WorkspaceSwitcher.svelte';
	import QuickCaptureSheet from './QuickCaptureSheet.svelte';
	import { lastWorkspace } from '$lib/stores/lastWorkspace.svelte';
	import { pickShellWorkspace } from '$lib/stores/shellWorkspace';
	import { tabsStore } from '$lib/stores/tabs.svelte';
	import { page } from '$app/state';
	import { dndzone } from 'svelte-dnd-action';
	import type { DndEvent } from 'svelte-dnd-action';
	import { workspaceStore } from '$lib/stores/workspace.svelte';
	import { collectionStore } from '$lib/stores/collections.svelte';
	import { uiStore } from '$lib/stores/ui.svelte';
	import { GITHUB_REPO_URL } from '$lib/brand/links';
	import { authStore } from '$lib/stores/auth.svelte';
	import { chatStore } from '$lib/stores/chat.svelte';
	import { chatSetting } from '$lib/stores/chatSetting.svelte';
	import { chatSurface } from '$lib/stores/chatSurface.svelte';
	import UnreadBadge from '$lib/components/chat/UnreadBadge.svelte';
	import { goto } from '$app/navigation';
	import { api, isPlanLimitError } from '$lib/api/client';
	import { showPlanLimitToast } from '$lib/billing/planLimitToast';
	import PlanLimitPrompt from '$lib/components/billing/PlanLimitPrompt.svelte';
	import { parseSettings, itemUrlId, isAgentCollection } from '$lib/types';
	import { createDefaultFields } from '$lib/collections/createDefaults';
	import { getActiveKey } from '$lib/nav/destinations';
	import type { Collection } from '$lib/types';
	import { toastStore } from '$lib/stores/toast.svelte';
	import { announceCaptured, capturedLabel } from '$lib/items/quickCapture';
	import { titleLimitError } from '$lib/items/titleLimit';
	import NotificationPanel from '$lib/components/common/NotificationPanel.svelte';
	import CreateCollectionModal from '$lib/components/collections/CreateCollectionModal.svelte';
	import { isBlockedByModal } from '$lib/a11y/viewerBackdrop';
	import Modal from '$lib/components/common/Modal.svelte';
	import { coveredPage } from '$lib/stores/coveredPage.svelte';
	import { workspacePrefix } from '$lib/utils/workspace-route';

	const toggleShortcut = $derived(bindingLabel('toggle-chrome'));
	const searchShortcut = $derived(bindingLabel('open-search'));

	let notificationPanelOpen = $state(false);
	let showCreateCollection = $state(false);
	let quickAddCollection = $state<Collection | null>(null);
	let quickAddTitle = $state('');
	let quickAddInputEl = $state<HTMLTextAreaElement>();
	// BUG-3115: a refused create keeps the dialog and the typed title, with
	// the reason shown here rather than in a toast over a closed dialog.
	let quickAddError = $state<string | null>(null);
	let quickAddSubmitting = $state(false);
	// Which opening of the dialog a submission belongs to. The collection is
	// not enough: dismissing and reopening the SAME collection mid-request
	// would let the old response clear the new text (BUG-3115).
	let quickAddSession = 0;
	let pickerOpen = $state(false);
	let pickerHighlight = $state(0);
	let pillRef = $state<HTMLButtonElement>();
	let pickerRef = $state<HTMLDivElement>();

	let shellWorkspace = $derived(!uiStore.isMobile && !page.params.workspace
		? pickShellWorkspace(workspaceStore.workspaces, lastWorkspace.current, tabsStore.tabs) ?? workspaceStore.current
		: workspaceStore.current);
	let captureOpen = $state(false);
	let wsSlug = $derived(shellWorkspace?.slug);
	// '' when no link can be built (BUG-4802): no workspace link renders then.
	let wsPrefix = $derived(workspacePrefix(shellWorkspace, page.params));
	const supportView = $derived(!!page.params.workspace && !!workspaceStore.currentMembership?.support_view);
	let isGuest = $derived(shellWorkspace?.is_guest ?? false);
	// Active-state derives from the shared nav source so the Sidebar and the
	// mobile BottomNav/More sheet can't drift (PLAN-1694 DR-1).
	let activeKey = $derived(wsPrefix && page.url.pathname.startsWith(wsPrefix) ? getActiveKey(page.url.pathname, wsPrefix) : null);
	let isDashboardPage = $derived(activeKey === 'dashboard');
	let isInsightsPage = $derived(activeKey === 'insights');
	let isGraphPage = $derived(activeKey === 'graph');
	let isRolesPage = $derived(activeKey === 'roles');
	let isActivityPage = $derived(activeKey === 'activity');
	let isStarredPage = $derived(activeKey === 'starred');
	let isTagsPage = $derived(activeKey === 'tags');
	let isMessagesPage = $derived(page.url.pathname === '/messages' || page.url.pathname.startsWith('/messages/'));

	let activeCollectionSlug = $derived(
		activeKey && activeKey.startsWith('collection:') ? activeKey.slice('collection:'.length) : null
	);

	let activeColl = $derived(
		activeCollectionSlug
			? collectionStore.collections.find(c => c.slug === activeCollectionSlug)
			: null
	);

	// Swipe tracking for mobile
	let touchStartX = $state(0);
	let touchCurrentX = $state(0);
	let isSwiping = $state(false);
	let sidebarEl = $state<HTMLElement>();

	// Check focus before inert takes it away. The desktop opener mounts
	// on collapse. Workspace phones have no hamburger, so use main there.
	$effect.pre(() => {
		if (uiStore.sidebarOpen || !sidebarEl?.contains(document.activeElement)) return;
		const focused = document.activeElement;
		void tick().then(() => {
			if (uiStore.sidebarOpen || coveredPage.active) return;
			if (document.activeElement !== focused && document.activeElement !== document.body) return;
			const opener = document.querySelector<HTMLElement>('.sidebar-expand-btn, .mobile-hamburger');
			if (opener) opener.focus({ preventScroll: true });
			else focusMain(document.getElementById('main-content'), { preventScroll: true });
		});
	});

	const swipeThreshold = 80;

	// Swipe-to-open tracking (separate from swipe-to-close)
	let openSwipeStartX = $state(0);
	let openSwipeStartY = $state(0);
	let openSwipeTracking = $state(false);
	let openSwipeLocked = $state(false); // true once we confirm it's a horizontal swipe
	const openSwipeMinDistance = 50; // minimum rightward distance to trigger open

	// Drag-and-drop reordering state
	let sidebarCollections: Collection[] = $state([]);
	let isDraggingSidebar = $state(false);
	let reorderGeneration = 0;
	const flipDurationMs = 150;

	// Agent-facing collections are those DECLARING a bootstrap_include trait
	// (SPEC-5) — i.e. whose items load into an agent's boot context — rather
	// than a hardcoded slug list, which mis-grouped any workspace that renamed
	// them and could never see a third one. TASK-2657.
	let regularCollections = $derived(
		collectionStore.collections.filter(c => !isAgentCollection(c))
	);
	let agentCollections = $derived(
		collectionStore.collections.filter(c => isAgentCollection(c))
	);

	// Create targets are the collections the caller may create in, grant-aware
	// (BUG-3258). The server refuses the rest, so offering them only let a user
	// type a title and then be refused.
	let creatableCollections = $derived(
		regularCollections.filter(c => workspaceStore.canEditCollection(c.id))
	);
	let pickerCollections = $derived(creatableCollections);
	let canSwitchCollection = $derived(pickerCollections.length > 1);

	$effect(() => {
		if (!isDraggingSidebar) {
			sidebarCollections = [...regularCollections];
		}
	});

	function handleCollectionConsider(e: CustomEvent<DndEvent<Collection>>) {
		sidebarCollections = e.detail.items;
		isDraggingSidebar = true;
	}

	async function handleCollectionFinalize(e: CustomEvent<DndEvent<Collection>>) {
		const reordered = e.detail.items;
		sidebarCollections = reordered;
		const generation = ++reorderGeneration;

		if (!wsSlug || !workspaceStore.isOwner) {
			isDraggingSidebar = false;
			return;
		}

		try {
			await Promise.all(
				reordered.map((coll, i) =>
					coll.sort_order !== i
						? api.collections.update(wsSlug, coll.slug, { sort_order: i })
						: Promise.resolve()
				)
			);

			await collectionStore.loadCollections(wsSlug);
		} finally {
			if (reorderGeneration === generation) {
				isDraggingSidebar = false;
			}
		}
	}

	function startQuickAdd(coll: Collection) {
		quickAddSession++;
		quickAddSubmitting = false;
		quickAddCollection = coll;
		quickAddTitle = '';
		quickAddError = null;
		pickerOpen = false;
	}

	// Watch for Cmd-N quick-add requests from the layout.
	//
	// A request is consumed at once, even while membership is still loading, in
	// which case no collection reads as creatable and it does nothing. Holding
	// it until membership settled was tried (BUG-3258) and withdrawn: the
	// request is one global flag with no workspace identity, so every hold
	// had a new cross-workspace timing hole. The window is only a workspace's
	// FIRST resolution in a session; a repeat resolution serves the prior
	// answer (TASK-2988).
	$effect(() => {
		if (uiStore.quickAddRequested) {
			const targetSlug = uiStore.quickAddTargetSlug;
			uiStore.clearQuickAddRequest();
	if (!uiStore.isMobile && !page.params.workspace) { captureOpen = true; return; }
			// Only a collection the caller may create in (BUG-3258); with none,
			// Cmd-N does nothing.
			const creatable = (c: Collection | null | undefined) =>
				c && creatableCollections.some(x => x.id === c.id) ? c : null;
			const target = (targetSlug ? creatable(regularCollections.find(c => c.slug === targetSlug)) : null)
				?? creatable(activeColl)
				?? creatableCollections.find(c => c.slug === 'tasks')
				?? creatableCollections[0];
			if (target) startQuickAdd(target);
		}
	});

	function autofocus(node: HTMLElement) {
		requestAnimationFrame(() => node.focus());
	}

	function cancelQuickAdd() {
		quickAddSession++;
		// The in-flight create belongs to the opening just closed; a new one
		// must not wait on it.
		quickAddSubmitting = false;
		quickAddCollection = null;
		quickAddTitle = '';
		quickAddError = null;
		pickerOpen = false;
	}

	// `open`: Cmd/Ctrl+Enter, "add and open" (today's behaviour). Plain Enter
	// adds and stays: the dialog clears and keeps focus for the next capture,
	// and a toast says what was added, with an Open action (TASK-3590).
	async function submitQuickAdd(open = false) {
		if (!wsSlug || !quickAddCollection || !quickAddTitle.trim() || quickAddSubmitting) return;
		const coll = quickAddCollection;
		const title = quickAddTitle.trim();
		// Permission can change while the dialog is open (BUG-3258); the
		// dialog keeps the collection it opened on.
		if (!workspaceStore.canEditCollection(coll.id)) {
			quickAddError = `You can't create items in ${coll.name}.`;
			return;
		}
		// BUG-3115: this used to close the dialog and clear the text BEFORE the
		// create, so a refused title was simply gone. The dialog now stays up
		// until the create lands, and a too-long title is refused here without
		// a round-trip.
		const limitError = titleLimitError(title);
		if (limitError) {
			quickAddError = limitError;
			quickAddInputEl?.focus();
			return;
		}
		quickAddError = null;
		quickAddSubmitting = true;
		const session = quickAddSession;
		// The workspace the item is created in, prefix and all: a switch while
		// the create is in flight must not point the link elsewhere (TASK-3599).
		const ws = wsSlug;
		const prefix = wsPrefix;
		try {
			const settings = parseSettings(coll);
			// BUG-3078: the status default goes through the declared type.
			const defaultFields: Record<string, any> = createDefaultFields(coll);
			const item = await api.items.create(ws, coll.slug, {
				title,
				content: settings.content_template || '',
				fields: JSON.stringify(defaultFields),
				source: 'web'
			});
			// With no prefix (BUG-4802) there is no link to build: confirm and stay.
			const url = prefix ? `${prefix}/${coll.slug}/${itemUrlId(item)}?new=1` : '';
			if (!open || !url) {
				if (url) announceCaptured(item, url);
				else toastStore.show(`Added ${capturedLabel(item)}`, 'success');
				// Only the dialog this submission came from is readied for the
				// next capture: one dismissed or reopened since is the user's.
				if (quickAddSession === session) {
					quickAddTitle = '';
					quickAddError = null;
					if (quickAddInputEl) quickAddInputEl.style.height = 'auto';
					requestAnimationFrame(() => quickAddInputEl?.focus());
				}
				return;
			}
			// Only close the dialog this submission came from: one the user has
			// since dismissed or reopened is theirs, not ours.
			if (quickAddSession === session) cancelQuickAdd();
			uiStore.onNavigate();
			goto(url);
		} catch (err: any) {
			if (isPlanLimitError(err)) {
				showPlanLimitToast(err, { scope: 'new-item-quick-add', blocked: 'add an item' });
			} else if (quickAddSession === session) {
				// Still open on the text that was refused: say why, in place.
				quickAddError = err?.message || 'Failed to create item';
				quickAddInputEl?.focus();
			} else {
				toastStore.show(err?.message || 'Failed to create item', 'error');
			}
		} finally {
			if (quickAddSession === session) quickAddSubmitting = false;
		}
	}

	function handleQuickAddKeydown(e: KeyboardEvent) {
		if (e.key === 'Enter') {
			e.preventDefault();
			submitQuickAdd(e.metaKey || e.ctrlKey);
		} else if (e.key === 'Escape') {
			// preventDefault on both paths (TASK-2235): quick-add is a native
			// <dialog> now, and an Escape keydown left un-prevented also fires
			// its `cancel`, which would close the whole dialog when this press
			// was only meant to close the picker.
			e.preventDefault();
			if (pickerOpen) {
				pickerOpen = false;
				return;
			}
			cancelQuickAdd();
		}
	}

	function togglePicker() {
		if (!canSwitchCollection || quickAddSubmitting) return;
		pickerOpen = !pickerOpen;
		if (pickerOpen) {
			const i = pickerCollections.findIndex(c => c.id === quickAddCollection?.id);
			pickerHighlight = i >= 0 ? i : 0;
			requestAnimationFrame(() => pickerRef?.focus());
		}
	}

	function selectCollection(coll: Collection) {
		// While a create is in flight the dialog is read-only: what was sent is
		// what the result lands on.
		if (quickAddSubmitting) return;
		quickAddCollection = coll;
		pickerOpen = false;
		requestAnimationFrame(() => quickAddInputEl?.focus());
	}

	function handlePillKeydown(e: KeyboardEvent) {
		if (e.key === 'Enter' || e.key === ' ' || e.key === 'ArrowDown') {
			e.preventDefault();
			if (!pickerOpen) togglePicker();
		} else if (e.key === 'Escape' && pickerOpen) {
			e.preventDefault();
			pickerOpen = false;
		}
	}

	function handlePickerKeydown(e: KeyboardEvent) {
		if (e.key === 'Escape') {
			e.preventDefault();
			e.stopPropagation();
			pickerOpen = false;
			requestAnimationFrame(() => pillRef?.focus());
		} else if (e.key === 'ArrowDown') {
			e.preventDefault();
			pickerHighlight = (pickerHighlight + 1) % pickerCollections.length;
		} else if (e.key === 'ArrowUp') {
			e.preventDefault();
			pickerHighlight = (pickerHighlight - 1 + pickerCollections.length) % pickerCollections.length;
		} else if (e.key === 'Home') {
			e.preventDefault();
			pickerHighlight = 0;
		} else if (e.key === 'End') {
			e.preventDefault();
			pickerHighlight = pickerCollections.length - 1;
		} else if (e.key === 'Enter') {
			e.preventDefault();
			const coll = pickerCollections[pickerHighlight];
			if (coll) selectCollection(coll);
		}
	}

	$effect(() => {
		if (!pickerOpen) return;
		function onDocMouseDown(e: MouseEvent) {
			const t = e.target as Node | null;
			if (!t) return;
			if (pickerRef?.contains(t)) return;
			if (pillRef?.contains(t)) return;
			pickerOpen = false;
		}
		document.addEventListener('mousedown', onDocMouseDown);
		return () => document.removeEventListener('mousedown', onDocMouseDown);
	});

	let versionLabel = $state('');

	async function handleLogout() {
		// BUG-3571: unsaved edits in an open item are asked about first.
		if (!(await confirmSignOut())) return;
		try {
			await signOutLogout(() => api.auth.logout());
			window.location.href = '/login';
		} catch {
			// The helper has reset the discard; staying put is the whole answer.
		}
	}

	let currentTheme = $state<'dark' | 'light'>('dark');

	function toggleTheme() {
		currentTheme = currentTheme === 'dark' ? 'light' : 'dark';
		document.documentElement.setAttribute('data-theme', currentTheme);
		localStorage.setItem('pad-theme', currentTheme);
	}

	onMount(async () => {
		const saved = localStorage.getItem('pad-theme');
		if (saved === 'light' || saved === 'dark') {
			currentTheme = saved;
		} else if (window.matchMedia('(prefers-color-scheme: light)').matches) {
			currentTheme = 'light';
		}

		try {
			const health = await api.health();
			if (health.version) {
				const v = health.version === 'dev' ? 'dev' : `v${health.version}`;
				versionLabel = health.commit ? `${v} (${health.commit.slice(0, 7)})` : v;
			}
		} catch {}
	});

	/**
	 * TASK-2430 — the sidebar's swipe gestures are global surfaces: the OPEN
	 * swipe is a `<svelte:window>` touch handler that fires anywhere on the page,
	 * and the CLOSE swipe rides on the `<aside>` itself. Both must stand down
	 * while a viewer (or a native `showModal()` dialog) is in front — opening or
	 * closing app chrome underneath a modal surface is exactly the deference this
	 * task is about.
	 *
	 * The owner is the sidebar element, i.e. the surface asking to act, not
	 * `event.target`. `isBlockedByModal` returns false on an empty stack, so with
	 * no viewer open both gestures behave exactly as before.
	 */
	function swipeBlocked(): boolean {
		return isBlockedByModal(sidebarEl ?? null);
	}

	function cancelCloseSwipe() {
		isSwiping = false;
		if (sidebarEl) {
			sidebarEl.style.transform = '';
			sidebarEl.style.transition = '';
		}
	}

	function handleTouchStart(e: TouchEvent) {
		// Gesture START gate.
		if (swipeBlocked()) return;
		// Don't initiate swipe-to-close if the touch started inside a
		// horizontally scrollable element (e.g. the mobile workspace list)
		let el = e.target as HTMLElement | null;
		while (el && el !== sidebarEl) {
			if (el.scrollWidth > el.clientWidth + 1) return;
			el = el.parentElement;
		}
		touchStartX = e.touches[0].clientX;
		touchCurrentX = touchStartX;
		isSwiping = true;
	}

	function handleTouchMove(e: TouchEvent) {
		if (!isSwiping) return;
		// STRADDLE gate — a swipe that began before the viewer opened keeps
		// delivering moves to its original target afterwards. Abandon it and undo
		// the in-progress transform rather than keep dragging the drawer.
		if (swipeBlocked()) {
			cancelCloseSwipe();
			return;
		}
		touchCurrentX = e.touches[0].clientX;

		const delta = touchCurrentX - touchStartX;
		if (delta < 0 && sidebarEl) {
			const translate = Math.max(delta, -300);
			sidebarEl.style.transform = `translateX(${translate}px)`;
			sidebarEl.style.transition = 'none';
		}
	}

	function handleTouchEnd() {
		if (!isSwiping || !sidebarEl) return;
		// STRADDLE gate on the terminal event — this is the one that would
		// actually call `closeSidebar()`.
		if (swipeBlocked()) {
			cancelCloseSwipe();
			return;
		}
		isSwiping = false;

		const delta = touchCurrentX - touchStartX;
		sidebarEl.style.transform = '';
		sidebarEl.style.transition = '';

		if (delta < -swipeThreshold) {
			uiStore.closeSidebar();
		}
	}
</script>

<!-- Swipe from left edge to open (when sidebar is closed on mobile) -->
<!-- Touch zone: 0-16px from left edge only — skip if touch is inside a horizontally scrollable element -->
<svelte:window
	ontouchstart={(e) => {
		if (!uiStore.isMobile || uiStore.sidebarOpen) return;
		// Gesture START gate (TASK-2430) — see `swipeBlocked`.
		if (swipeBlocked()) return;
		const x = e.touches[0].clientX;
		if (x <= 16) {
			// Don't activate if the touch is inside a horizontally scrollable container
			// (e.g. board view with overflow-x: auto)
			let el = e.target as HTMLElement | null;
			while (el) {
				if (el.scrollWidth > el.clientWidth + 1) return;
				el = el.parentElement;
			}
			openSwipeStartX = x;
			openSwipeStartY = e.touches[0].clientY;
			openSwipeTracking = true;
			openSwipeLocked = false;
		}
	}}
	ontouchmove={(e) => {
		if (!openSwipeTracking) return;
		// STRADDLE gate — an edge swipe that began before the viewer opened must
		// not go on to open the sidebar underneath it.
		if (swipeBlocked()) {
			openSwipeTracking = false;
			return;
		}
		const x = e.touches[0].clientX;
		const y = e.touches[0].clientY;
		const dx = x - openSwipeStartX;
		const dy = y - openSwipeStartY;

		if (!openSwipeLocked) {
			// Wait until we have enough movement to determine direction
			if (Math.abs(dx) > 10 || Math.abs(dy) > 10) {
				// Lock in as horizontal-right swipe, or abort
				if (dx > 0 && Math.abs(dx) > Math.abs(dy) * 1.5) {
					openSwipeLocked = true;
				} else {
					openSwipeTracking = false;
					return;
				}
			} else {
				return;
			}
		}

		// Once locked, open as soon as swipe distance is reached
		if (dx >= openSwipeMinDistance) {
			uiStore.openSidebar();
			openSwipeTracking = false;
		}
	}}
	ontouchend={() => {
		openSwipeTracking = false;
	}}
/>

{#if uiStore.isMobile && uiStore.sidebarOpen}
	<!-- svelte-ignore a11y_click_events_have_key_events -->
	<!-- svelte-ignore a11y_no_static_element_interactions -->
	<div class="backdrop" onclick={() => uiStore.closeSidebar()}></div>
{/if}

<!--
	BUG-2282: collapsed = off-screen/hidden (mobile drawer slid out via
	translateX; desktop width:0). `pointer-events:none` (see .sidebar.collapsed)
	blocks the mouse but leaves the nav in the a11y tree + tab order — an SR
	virtual cursor / Tab reaches off-screen links. `inert` removes it from both,
	matching the same collapsed condition. The desktop expand button and
	mobile hamburger live outside the aside. Swipe-to-open runs on window.
-->
<aside
	class="sidebar"
	class:collapsed={!uiStore.sidebarOpen}
	class:mobile={uiStore.isMobile}
	inert={!uiStore.sidebarOpen || coveredPage.active}
	bind:this={sidebarEl}
	ontouchstart={handleTouchStart}
	ontouchmove={handleTouchMove}
	ontouchend={handleTouchEnd}
>
	<div class="sidebar-inner">
	{#if !uiStore.isMobile}<YouNav hideCapture={supportView} /><WorkspaceSwitcher current={shellWorkspace} />{/if}
		{#if wsPrefix}
			<!--
				`data-membership` says whether the caller's membership has settled
				(BUG-3267). Every create/edit affordance reads it through the
				store's helpers, which answer "no access" while it is unknown, so an
				absence observed before `known` says nothing about the account.
				The e2e permission walk waits on it; nothing in the app reads it.
			-->
			<nav
				class="collection-nav"
				data-membership={workspaceStore.membershipKnown ? 'known' : 'pending'}
			>
				{#if !isGuest}
				<a
					href="{wsPrefix}"
					class="nav-item dashboard"
					class:active={isDashboardPage}
					aria-current={isDashboardPage ? 'page' : undefined}
					onclick={() => uiStore.onNavigate()}
				>
					<span class="nav-icon">📊</span>
					<span class="nav-label">Dashboard</span>
				</a>
				<a
					href="{wsPrefix}/insights"
					class="nav-item"
					class:active={isInsightsPage}
					aria-current={isInsightsPage ? 'page' : undefined}
					onclick={() => uiStore.onNavigate()}
				>
					<span class="nav-icon">📈</span>
					<span class="nav-label">Insights</span>
				</a>
				<a
					href="{wsPrefix}/graph"
					class="nav-item"
					class:active={isGraphPage}
					aria-current={isGraphPage ? 'page' : undefined}
					onclick={() => uiStore.onNavigate()}
				>
					<span class="nav-icon">🕸</span>
					<span class="nav-label">Graph</span>
				</a>
				<a
					href="{wsPrefix}/roles"
					class="nav-item"
					class:active={isRolesPage}
					aria-current={isRolesPage ? 'page' : undefined}
					onclick={() => uiStore.onNavigate()}
				>
					<span class="nav-icon">🎭</span>
					<span class="nav-label">Roles</span>
				</a>
				<a
					href="{wsPrefix}/activity"
					class="nav-item"
					class:active={isActivityPage}
					aria-current={isActivityPage ? 'page' : undefined}
					onclick={() => uiStore.onNavigate()}
				>
					<span class="nav-icon">📋</span>
					<span class="nav-label">Activity</span>
				</a>
				<a
					href="{wsPrefix}/starred"
					class="nav-item"
					class:active={isStarredPage}
					aria-current={isStarredPage ? 'page' : undefined}
					onclick={() => uiStore.onNavigate()}
				>
					<span class="nav-icon">⭐</span>
					<span class="nav-label">Starred</span>
				</a>
				<a
					href="{wsPrefix}/tags"
					class="nav-item"
					class:active={isTagsPage}
					aria-current={isTagsPage ? 'page' : undefined}
					onclick={() => uiStore.onNavigate()}
				>
					<span class="nav-icon">🏷</span>
					<span class="nav-label">Tags</span>
				</a>
				{/if}
				<!--
					TASK-4044 3c (Option C): the Chat entry. Chat is
					per user, not per workspace, so it is gated on being signed in and
					sits OUTSIDE the `!isGuest` block: a guest member of this workspace
					still has their own chat. href is global, not wsPrefix.
				-->
				{#if uiStore.isMobile && authStore.authenticated && chatSetting.enabled}
					<a
						href="/messages"
						class="nav-item"
						class:active={isMessagesPage}
						aria-current={isMessagesPage ? 'page' : undefined}
						aria-label={chatStore.unreadTotal > 0 ? `Chat, ${chatStore.unreadTotal} unread` : 'Chat'}
						onclick={(e) => {
							uiStore.onNavigate();
							chatSurface.handleLinkClick(e, '/messages');
						}}
					>
						<span class="nav-icon">💬</span>
						<span class="nav-label">Chat</span>
						<UnreadBadge count={chatStore.unreadTotal} />
					</a>
				{/if}

				{#if isGuest}
					<div class="section-header">
						<span class="section-label">Shared with you</span>
					</div>
				{/if}

				{#if sidebarCollections.length > 0}
					{#if !isGuest}
					<div class="section-header">
						<span class="section-label">Collections</span>
						<!-- Collection create is owner-only on the server
						     (handlers_collections.go handleCreateCollection:
						     requireMinRole "owner"), so the button asks the same
						     question. It used to render for every member, and
						     each submit was refused 403 (BUG-3261). -->
						{#if workspaceStore.isOwner}
							<button
								class="section-add-btn"
								type="button"
								onclick={() => { showCreateCollection = true; }}
								title="New collection"
							>+</button>
						{/if}
					</div>
					{/if}
					<!-- svelte-ignore a11y_no_static_element_interactions -->
					<div
						class="nav-section"
						use:dndzone={{items: sidebarCollections, flipDurationMs, type: 'sidebar-collection', dragDisabled: uiStore.isTouch || !workspaceStore.isOwner}}
						onconsider={handleCollectionConsider}
						onfinalize={handleCollectionFinalize}
					>
						{#each sidebarCollections as collection (collection.id)}
							{@const canQuickAdd = workspaceStore.canEditCollection(collection.id)}
							<!-- The row is a wrapper holding the link and the quick-add
							     button as SIBLINGS (TASK-2237, audit C29). The button used
							     to sit inside the <a>: invalid interactive nesting, and a
							     control whose activation was also a link activation. The
							     wrapper is the drag item. -->
							<div class="nav-row" class:has-quick-add={canQuickAdd}>
							<a
								href="{wsPrefix}/{collection.slug}"
								class="nav-item" class:draggable={workspaceStore.isOwner}
								class:active={activeCollectionSlug === collection.slug}
								aria-current={activeCollectionSlug === collection.slug ? 'page' : undefined}
								onclick={() => uiStore.onNavigate()}
							>
								{#if workspaceStore.isOwner}
									<span class="drag-handle" title="Drag to reorder">⠿</span>
								{/if}
								<span class="nav-icon">{collection.icon}</span>
								<span class="nav-label">{collection.name}</span>
								{#if collection.item_count != null && collection.item_count > 0}
									<span class="nav-count">{collection.active_item_count}</span>
								{/if}
							</a>
							{#if canQuickAdd}
								<button
									type="button"
									class="nav-quick-add"
									title="New {singularCollectionName(collection.name)}"
									aria-label="New {singularCollectionName(collection.name)}"
									onclick={(e) => { e.stopPropagation(); e.preventDefault(); startQuickAdd(collection); }}
								>+</button>
							{/if}
							</div>
						{/each}
					</div>
				{/if}

				{#if agentCollections.length > 0 || !isGuest}
					<div class="section-header agent-section">
						<span class="section-label">Agent</span>
					</div>
					{#each agentCollections as collection (collection.id)}
						<a
							href="{wsPrefix}/{collection.slug}"
							class="nav-item"
							class:active={activeCollectionSlug === collection.slug}
							aria-current={activeCollectionSlug === collection.slug ? 'page' : undefined}
							onclick={() => uiStore.onNavigate()}
						>
							<span class="nav-icon">{collection.icon}</span>
							<span class="nav-label">{collection.name}</span>
							{#if collection.item_count != null}
								<span class="nav-count">{collection.item_count}</span>
							{/if}
						</a>
					{/each}
					<!-- The library is where invokable playbooks and conventions are
					     found and activated (TASK-2258, audit C43). Every member may
					     browse it (the page gates activation on edit rights); a guest,
					     who sees only what was shared, does not get the link. -->
					{#if !isGuest}
						<a
							href="{wsPrefix}/library"
							class="nav-item"
							class:active={activeKey === 'library'}
							aria-current={activeKey === 'library' ? 'page' : undefined}
							onclick={() => uiStore.onNavigate()}
						>
							<span class="nav-icon">📚</span>
							<span class="nav-label">Library</span>
						</a>
					{/if}
				{/if}
			</nav>

			{#if activeCollectionSlug && activeColl && !isAgentCollection(activeColl) && workspaceStore.canEditCollection(activeColl.id)}
			<div class="actions">
				<button
					class="new-item-btn"
					onclick={() => startQuickAdd(activeColl)}
				>
					+ New {activeColl.name ? singularCollectionName(activeColl.name) : 'Item'}
				</button>
			</div>
			{/if}
		{/if}

		<div class="sidebar-footer">
			<button class="search-btn" onclick={() => { uiStore.openSearch(); uiStore.onNavigate(); }}>
				🔍 Search {#if searchShortcut}<kbd>{searchShortcut}</kbd>{/if}
			</button>
			<div class="footer-row">
				{#if wsPrefix && !isGuest}
					<a href="{wsPrefix}/settings" class="settings-btn" onclick={() => uiStore.onNavigate()}>
						⚙ {uiStore.isMobile ? 'Settings' : 'Workspace settings'}
					</a>
				{/if}
				{#if !uiStore.isMobile}
					<button
						class="collapse-sidebar-btn"
						onclick={() => uiStore.closeSidebar()}
						title="Hide sidebar{toggleShortcut ? ` (${toggleShortcut} hides both bars)` : ''}"
						aria-label="Hide sidebar"
					>
						<svg width="16" height="16" viewBox="0 0 16 16" fill="none">
							<path d="M11 3L6 8L11 13" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/>
						</svg>
					</button>
				{/if}
				<button
					class="theme-btn"
					onclick={toggleTheme}
					title="{currentTheme === 'dark' ? 'Light' : 'Dark'} mode"
					aria-label="Toggle theme"
				>
					{#if currentTheme === 'dark'}
						<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
							<circle cx="12" cy="12" r="5"/><line x1="12" y1="1" x2="12" y2="3"/><line x1="12" y1="21" x2="12" y2="23"/><line x1="4.22" y1="4.22" x2="5.64" y2="5.64"/><line x1="18.36" y1="18.36" x2="19.78" y2="19.78"/><line x1="1" y1="12" x2="3" y2="12"/><line x1="21" y1="12" x2="23" y2="12"/><line x1="4.22" y1="19.78" x2="5.64" y2="18.36"/><line x1="18.36" y1="5.64" x2="19.78" y2="4.22"/>
						</svg>
					{:else}
						<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
							<path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z"/>
						</svg>
					{/if}
				</button>
				<!--
					THE REPO LINK (IDEA-2711 / GitHub #1168). A running instance had no
					visible connection to the project it is — the only in-app link lived
					inside the user-menu dropdown, so people went to a search engine
					instead, which is what the issue reports. Icon-only here to match the
					collapse / theme / bell controls it sits beside; the accessible name
					carries the destination, since the mark alone does not.

					The URL comes from `$lib/brand/links`, not a literal: it was already
					written twice in UserMenuResources and a third copy is how a rename
					goes half-applied.
				-->
				<a
					class="github-btn"
					href={GITHUB_REPO_URL}
					target="_blank"
					rel="noopener noreferrer"
					title="Pad on GitHub"
					aria-label="Pad on GitHub (opens in a new tab)"
				>
					<svg width="16" height="16" viewBox="0 0 16 16" fill="currentColor" aria-hidden="true">
						<path d="M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82.64-.18 1.32-.27 2-.27s1.36.09 2 .27c1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.01 8.01 0 0 0 16 8c0-4.42-3.58-8-8-8z"/>
					</svg>
				</a>
				<button
					class="bell-btn"
					onclick={() => { notificationPanelOpen = !notificationPanelOpen; }}
					aria-label="Notification history"
				>
					<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
						<path d="M18 8A6 6 0 0 0 6 8c0 7-3 9-3 9h18s-3-2-3-9"/>
						<path d="M13.73 21a2 2 0 0 1-3.46 0"/>
					</svg>
					{#if toastStore.unreadCount > 0}
						<span class="bell-badge">{toastStore.unreadCount > 9 ? '9+' : toastStore.unreadCount}</span>
					{/if}
				</button>
			</div>
			{#if uiStore.isMobile && authStore.user}
				<div class="mobile-user-row">
					<span class="mobile-user-name">{authStore.user.name}</span>
					<button class="mobile-logout-btn" onclick={handleLogout}>Sign out</button>
				</div>
			{/if}
			{#if versionLabel}
				<span class="version-label">{versionLabel}</span>
			{/if}
		</div>
	</div>
</aside>

{#if wsSlug}
	<CreateCollectionModal
		open={showCreateCollection}
		{wsSlug}
		oncreated={() => {
			showCreateCollection = false;
			if (wsSlug) collectionStore.loadCollections(wsSlug);
		}}
		onclose={() => { showCreateCollection = false; }}
	/>
{/if}

<!--
	TASK-2235: quick-add is a real dialog. The Modal primitive (native
	showModal) owns the focus trap, Escape (through `cancel`, which the picker's
	and the title's own Escape handlers pre-empt with preventDefault), the
	backdrop press and focus return to whatever opened it.
-->
<Modal
	open={!!quickAddCollection && !supportView}
	onclose={cancelQuickAdd}
	ariaLabel="Quick add"
	maxWidth="560px"
	class="quick-add-dialog"
>
	{#if quickAddCollection}
		<div class="quick-add-modal">
			<div class="quick-add-header">
				<button
					type="button"
					class="quick-add-pill"
					class:disabled={!canSwitchCollection || quickAddSubmitting}
					onclick={togglePicker}
					onkeydown={handlePillKeydown}
					bind:this={pillRef}
					aria-haspopup="listbox"
					aria-expanded={pickerOpen}
					aria-label="Choose collection"
					disabled={!canSwitchCollection || quickAddSubmitting}
				>
					<span class="quick-add-icon">{quickAddCollection.icon}</span>
					<span class="quick-add-label">New {singularCollectionName(quickAddCollection.name)}</span>
					{#if canSwitchCollection}
						<span class="quick-add-caret" aria-hidden="true">▾</span>
					{/if}
				</button>
				{#if pickerOpen && canSwitchCollection}
					<div
						class="quick-add-picker"
						role="listbox"
						tabindex="-1"
						bind:this={pickerRef}
						onkeydown={handlePickerKeydown}
					>
						{#each pickerCollections as coll, i (coll.id)}
							<button
								type="button"
								role="option"
								class="quick-add-picker-option"
								class:active={coll.id === quickAddCollection.id}
								class:highlighted={i === pickerHighlight}
								aria-selected={coll.id === quickAddCollection.id}
								onclick={() => selectCollection(coll)}
								onmouseenter={() => { pickerHighlight = i; }}
							>
								<span class="quick-add-picker-icon">{coll.icon}</span>
								<span class="quick-add-picker-name">New {singularCollectionName(coll.name)}</span>
							</button>
						{/each}
					</div>
				{/if}
			</div>
			<textarea aria-label="New item title"
				class="quick-add-input"
				rows="1"
				placeholder="What's the title?"
				use:autofocus
				bind:this={quickAddInputEl}
				bind:value={quickAddTitle}
				readonly={quickAddSubmitting}
				onkeydown={handleQuickAddKeydown}
				oninput={(e) => { quickAddError = null; const el = e.currentTarget; el.style.height = 'auto'; el.style.height = el.scrollHeight + 'px'; }}
				aria-invalid={quickAddError ? 'true' : undefined}
				aria-describedby={quickAddError ? 'quick-add-error' : undefined}
			></textarea>
			{#if quickAddError}
				<p id="quick-add-error" class="quick-add-error" role="alert">{quickAddError}</p>
			{/if}
			<PlanLimitPrompt scope="new-item-quick-add" />
			<div class="quick-add-actions">
				<span class="quick-add-hint">Enter to add · {modKeyLabel('Enter')} to add and open · Esc to close</span>
				<!-- Every key path has a button too (TASK-3972), in the mobile
				     capture sheet's order: Close, Add and open, Add. Close, not
				     Cancel (BUG-4004): Add keeps the dialog open for the next item,
				     so this button ends the session rather than undoing anything. -->
				<div class="quick-add-buttons">
					<button class="quick-add-btn secondary quick-add-cancel" type="button" onclick={cancelQuickAdd}>Close</button>
					<button
						class="quick-add-btn secondary quick-add-open"
						type="button"
						disabled={!quickAddTitle.trim() || quickAddSubmitting}
						onclick={() => submitQuickAdd(true)}
					>Add and open</button>
					<button
						class="quick-add-btn quick-add-submit"
						type="button"
						disabled={!quickAddTitle.trim() || quickAddSubmitting}
						onclick={() => submitQuickAdd()}
					>Add</button>
				</div>
			</div>
		</div>
	{/if}
</Modal>

<NotificationPanel visible={notificationPanelOpen} onclose={() => { notificationPanelOpen = false; }} />

<QuickCaptureSheet open={captureOpen && !supportView} onclose={() => captureOpen = false} wsSlug={undefined} wsPrefix="" />

<style>
	.sidebar:not(.mobile) .footer-row { gap: 2px; }
	.sidebar:not(.mobile) .settings-btn { white-space: nowrap; padding: var(--space-2) 2px; font-size: .8rem; }
	.sidebar:not(.mobile) .footer-row button, .sidebar:not(.mobile) .github-btn { width: 24px; min-width: 24px; padding: 4px; }

	.sidebar {
		width: var(--sidebar-width);
		min-width: var(--sidebar-width);
		background: var(--bg-secondary);
		border-right: 1px solid var(--border);
		display: flex;
		flex-direction: column;
		height: 100%;
		overflow: hidden;
		transition: transform 0.25s ease, width 0.25s ease, min-width 0.25s ease;
		transform: translateX(0);
	}
	.sidebar.collapsed {
		transform: translateX(calc(var(--sidebar-width) * -1));
		pointer-events: none;
	}
	/*
		BUG-1651: on desktop the sidebar is a flex child of .app-shell, so the
		collapsed transform alone slides it off-screen but leaves its width
		reserved in the flex row — .main-content can't expand into the gap.
		Releasing width/min-width lets the row reflow so content fills the
		space. Excluded on mobile, where the sidebar is position: fixed (out of
		flow) and the width drives the slide-in drawer.
	*/
	.sidebar.collapsed:not(.mobile) {
		width: 0;
		min-width: 0;
	}
	.sidebar.mobile {
		position: fixed;
		z-index: 30;
		left: 0;
		top: var(--topbar-height);
		height: calc(100vh - var(--topbar-height));
		height: calc(100dvh - var(--topbar-height));
		box-shadow: 4px 0 24px rgba(0, 0, 0, 0.3);
	}
	/*
		The bottom nav is fixed to the viewport bottom above this drawer, and the
		footer is pinned (only the collection list scrolls), so end the drawer at
		the top of the nav or the nav covers the footer user row.
	*/
	:global(body.has-bottom-nav) .sidebar.mobile {
		height: calc(100vh - var(--topbar-height) - var(--bottom-nav-height) - env(safe-area-inset-bottom, 0px));
		height: calc(100dvh - var(--topbar-height) - var(--bottom-nav-height) - env(safe-area-inset-bottom, 0px));
	}
	.sidebar.mobile.collapsed {
		box-shadow: none;
	}
	.backdrop {
		position: fixed;
		top: var(--topbar-height);
		left: 0;
		right: 0;
		bottom: 0;
		background: rgba(0, 0, 0, 0.4);
		z-index: 25;
	}
	.sidebar-inner {
		display: flex;
		flex-direction: column;
		height: 100%;
		padding: var(--space-3);
		gap: var(--space-3);
		overflow: hidden;
		min-height: 0;
	}

	/* Collection navigation */
	.collection-nav {
		display: flex;
		flex-direction: column;
		gap: 2px;
		overflow-y: auto;
		flex: 1;
		min-height: 0;
	}
	/* When the nav overflows (audit C116: at 1440x900 it overflowed right
	   after the Agent header, which then read as an empty section), a short
	   fade sticks to its bottom edge to say there is more below. It is 12px
	   tall and only partly opaque (70% of --bg-secondary at its bottom), so
	   the row the scroll edge cuts stays legible through it: a fully opaque
	   fade painted over that label and made the row look covered by the
	   button below (BUG-5064). When the nav does not overflow, or is scrolled
	   to the end, the fade sits in the space after the last row and covers
	   nothing. */
	.collection-nav::after {
		content: '';
		position: sticky;
		bottom: 0;
		flex-shrink: 0;
		height: 12px;
		background: linear-gradient(to bottom, transparent, var(--bg-secondary));
		opacity: 0.7;
		pointer-events: none;
	}
	.section-header {
		display: flex;
		align-items: center;
		justify-content: space-between;
		padding: var(--space-3) var(--space-3) var(--space-1);
	}
	.section-header.agent-section {
		margin-top: var(--space-2);
		border-top: 1px solid var(--border);
		padding-top: var(--space-3);
	}
	.section-label {
		font-size: 0.7em;
		font-weight: 600;
		color: var(--text-muted);
		text-transform: uppercase;
		letter-spacing: 0.06em;
	}
	.section-add-btn {
		background: none;
		border: none;
		color: var(--text-muted);
		font-size: 0.85em;
		cursor: pointer;
		padding: 0 var(--space-1);
		border-radius: var(--radius-sm);
		line-height: 1;
		/* 0.8, not 0.5 (TASK-2262): an icon-only control needs 3:1 against its
		   background at rest (WCAG 1.4.11). --text-muted at 0.8 measures 3.72:1
		   dark and 3.42:1 light on the sidebar; at 0.5 it was 2.25 / 2.03. */
		opacity: 0.8;
		transition: opacity 0.15s, color 0.15s;
	}
	.section-header:hover .section-add-btn {
		opacity: 1;
	}
	.section-add-btn:hover {
		color: var(--text-primary);
		background: var(--bg-hover);
	}
	.nav-quick-add {
		flex-shrink: 0;
		width: 1.4em;
		height: 1.4em;
		display: flex;
		align-items: center;
		justify-content: center;
		border: none;
		background: none;
		color: var(--text-muted);
		font-size: 0.8em;
		font-weight: 600;
		line-height: 1;
		border-radius: var(--radius-sm);
		cursor: pointer;
		padding: 0;
		/* 0.8, not 0.5 (TASK-2262): an icon-only control needs 3:1 against its
		   background at rest (WCAG 1.4.11). --text-muted at 0.8 measures 3.72:1
		   dark and 3.42:1 light on the sidebar; at 0.5 it was 2.25 / 2.03. */
		opacity: 0.8;
		transition: opacity 0.15s, color 0.15s, background 0.15s;
	}
	/* The button sits over the link's right padding (TASK-2237): a sibling, so
	   it is positioned against the row, and the link reserves the room. */
	.nav-row {
		position: relative;
	}
	.nav-row .nav-quick-add {
		/* 0.8 of the link's 0.875em, the size it had inside the link. */
		font-size: 0.7em;
		position: absolute;
		right: var(--space-3);
		top: 50%;
		transform: translateY(-50%);
	}
	.nav-row.has-quick-add > .nav-item {
		padding-right: calc(var(--space-3) + 1.4em + var(--space-2));
	}
	/* Hovering the button is hovering the row: keep the link highlighted. */
	.nav-row:hover > .nav-item {
		background: var(--bg-hover);
		color: var(--text-primary);
	}
	.nav-row:hover > .nav-item.active {
		background: color-mix(in srgb, var(--accent-blue) 20%, transparent);
		color: var(--accent-blue);
	}
	.nav-row:hover .nav-quick-add,
	.nav-quick-add:focus-visible {
		opacity: 1;
	}
	.nav-quick-add:hover {
		color: var(--text-primary);
		background: var(--bg-hover);
	}
	.nav-section {
		display: flex;
		flex-direction: column;
		gap: 2px;
	}
	.nav-item {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		padding: var(--space-2) var(--space-3);
		border-radius: var(--radius);
		color: var(--text-secondary);
		font-size: 0.875em;
		text-decoration: none;
		transition: background 0.15s ease, color 0.15s ease;
	}
	.nav-item.draggable {
		cursor: grab;
	}
	.nav-item.draggable:active {
		cursor: grabbing;
	}
	.drag-handle {
		flex-shrink: 0;
		width: 1em;
		text-align: center;
		color: var(--text-muted);
		font-size: 0.75em;
		opacity: 0;
		transition: opacity 0.15s;
		cursor: grab;
		user-select: none;
		margin-left: -4px;
		margin-right: -4px;
	}
	.nav-row:hover .nav-item.draggable .drag-handle,
	.nav-item.draggable:hover .drag-handle {
		opacity: 0.5;
	}
	.nav-item.draggable:active .drag-handle {
		opacity: 1;
		cursor: grabbing;
	}
	.nav-item:hover {
		background: var(--bg-hover);
		color: var(--text-primary);
		text-decoration: none;
	}
	.nav-item.active {
		background: color-mix(in srgb, var(--accent-blue) 20%, transparent);
		color: var(--accent-blue);
	}
	.nav-item.dashboard {
		margin-bottom: var(--space-2);
	}
	.nav-icon {
		flex-shrink: 0;
		width: 1.25em;
		text-align: center;
	}
	.nav-label {
		flex: 1;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.nav-count {
		flex-shrink: 0;
		font-size: 0.8em;
		color: var(--text-muted);
		background: var(--bg-tertiary);
		padding: 1px 6px;
		border-radius: 10px;
		min-width: 1.5em;
		text-align: center;
	}
	.nav-item.active .nav-count {
		background: color-mix(in srgb, var(--accent-blue) 15%, transparent);
		color: var(--accent-blue);
	}
	/* Actions */
	.actions {
		flex-shrink: 0;
	}
	.new-item-btn {
		display: block;
		width: 100%;
		padding: var(--space-2);
		background: var(--bg-tertiary);
		border-radius: var(--radius);
		color: var(--text-secondary);
		font-size: 0.85em;
		text-align: center;
		text-decoration: none;
	}
	.new-item-btn:hover {
		background: var(--bg-hover);
		color: var(--text-primary);
		text-decoration: none;
	}
	/* The dialog surface (background, border, radius) is Modal's. Two
	   overrides: the collection picker hangs below the header and must not be
	   clipped by the dialog's overflow:hidden, and quick-add sits lower than
	   the other modals, where its overlay used to put it. */
	:global(dialog.modal.quick-add-dialog) {
		overflow: visible;
		box-shadow: 0 20px 60px rgba(0, 0, 0, 0.5);
	}
	:global(dialog.modal.quick-add-dialog[data-placement='top']) {
		margin-top: 20vh;
	}
	.quick-add-modal {
		padding: var(--space-4) var(--space-5);
		display: flex;
		flex-direction: column;
		gap: var(--space-3);
	}
	.quick-add-header {
		display: flex;
		align-items: center;
		gap: var(--space-2);
	}
	.quick-add-icon {
		font-size: 1.1em;
	}
	.quick-add-label {
		font-size: 0.9em;
		font-weight: 600;
		color: var(--text-secondary);
	}
	.quick-add-input {
		width: 100%;
		padding: var(--space-3);
		background: var(--bg-tertiary);
		border: 1px solid transparent;
		border-radius: var(--radius);
		font-size: 1em;
		color: var(--text-primary);
		outline: none;
		resize: none;
		overflow: hidden;
		line-height: 1.4;
		font-family: inherit;
	}
	.quick-add-input:focus {
		border-color: var(--accent-blue);
	}
	.quick-add-input::placeholder {
		color: var(--text-muted);
	}
	/* Wraps on a narrow screen (TASK-3972): the buttons drop below the
	   hint, and then onto two rows themselves, rather than run past the
	   dialog's edge. */
	.quick-add-actions {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-3);
	}
	.quick-add-hint {
		font-size: 0.75em;
		color: var(--text-muted);
	}
	.quick-add-error {
		margin: var(--space-2) 0 0;
		font-size: 0.8em;
		color: var(--accent-red);
	}
	.quick-add-btn {
		padding: var(--space-2) var(--space-4);
		background: var(--accent-blue);
		/* Transparent, so Add is as tall as the bordered buttons beside it,
		   even alone on its own row when the footer wraps. */
		border: 1px solid transparent;
		border-radius: var(--radius);
		color: #fff;
		font-size: 0.85em;
		font-weight: 500;
		cursor: pointer;
	}
	.quick-add-btn:hover:not(:disabled) {
		filter: brightness(1.1);
	}
	.quick-add-btn:disabled {
		opacity: 0.5;
		cursor: not-allowed;
	}
	.quick-add-buttons {
		display: flex;
		flex-wrap: wrap;
		justify-content: flex-end;
		gap: var(--space-2);
		margin-left: auto;
	}
	.quick-add-buttons .quick-add-btn {
		white-space: nowrap;
	}
	.quick-add-btn.secondary {
		background: transparent;
		border: 1px solid var(--border);
		color: var(--text-primary);
	}
	.quick-add-btn.secondary:hover:not(:disabled) {
		filter: none;
		background: var(--bg-hover);
	}
	.quick-add-header {
		position: relative;
		display: flex;
		align-items: center;
		gap: var(--space-2);
	}
	.quick-add-pill {
		display: inline-flex;
		align-items: center;
		gap: var(--space-2);
		padding: 4px 10px;
		background: var(--bg-tertiary);
		border: 1px solid var(--border);
		border-radius: 999px;
		color: var(--text-secondary);
		font: inherit;
		font-size: 0.9em;
		font-weight: 600;
		cursor: pointer;
	}
	.quick-add-pill:hover:not(.disabled),
	.quick-add-pill:focus-visible {
		border-color: var(--accent-blue);
		color: var(--text-primary);
		outline: none;
	}
	.quick-add-pill.disabled {
		cursor: default;
		opacity: 0.85;
	}
	.quick-add-pill .quick-add-icon {
		font-size: 1.1em;
	}
	.quick-add-pill .quick-add-label {
		font-size: inherit;
		font-weight: inherit;
		color: inherit;
	}
	.quick-add-caret {
		font-size: 0.7em;
		color: var(--text-muted);
		margin-left: 2px;
	}
	.quick-add-picker {
		position: absolute;
		top: calc(100% + 6px);
		left: 0;
		min-width: 200px;
		max-height: 280px;
		overflow-y: auto;
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		box-shadow: 0 8px 24px rgba(0, 0, 0, 0.4);
		z-index: 60;
		padding: 4px;
		outline: none;
		display: flex;
		flex-direction: column;
		gap: 2px;
	}
	.quick-add-picker-option {
		width: 100%;
		display: flex;
		align-items: center;
		gap: var(--space-2);
		padding: 6px 8px;
		background: transparent;
		border: none;
		border-radius: var(--radius);
		color: var(--text-primary);
		font: inherit;
		font-size: 0.9em;
		text-align: left;
		cursor: pointer;
	}
	.quick-add-picker-option.highlighted {
		background: var(--bg-tertiary);
	}
	.quick-add-picker-option.active .quick-add-picker-name {
		color: var(--accent-blue);
		font-weight: 600;
	}
	.quick-add-picker-icon {
		font-size: 1.05em;
	}

	/* Footer */
	.sidebar-footer {
		flex-shrink: 0;
		border-top: 1px solid var(--border);
		padding-top: var(--space-3);
	}
	.search-btn {
		width: 100%;
		display: flex;
		align-items: center;
		justify-content: space-between;
		padding: var(--space-2) var(--space-3);
		background: var(--bg-tertiary);
		border-radius: var(--radius);
		color: var(--text-muted);
		font-size: 0.85em;
	}
	.search-btn:hover { background: var(--bg-hover); color: var(--text-secondary); }
	/*
		BUG-2844. The gap and the Settings padding are both one step tighter
		than the rest of this file's spacing, and that is deliberate rather
		than taste: this row holds five controls in 235px of usable width, and
		it did not fit.

		MEASURED, on the desktop sidebar (--sidebar-width: 260px, less the
		24px of .sidebar-inner padding):

		  before  .settings-btn box 75px, content 51px after its 12px padding;
		          the label "⚙ Settings" needs 56.3px (measured on the mobile
		          arm, where it fits on one line). 5.3px short, so the gear and
		          the word landed on separate lines and the row grew from
		          33.9px to 51.7px.

		Four 32px controls and four gaps are fixed cost; .settings-btn is the
		only flex:1 item, so every pixel recovered from the gaps lands in it.
		space-2 -> space-1 returns 16px and the padding another 8px, giving a
		75px content box against 56.3px of text — a 33% margin rather than the
		5% a single change would have left.

		Only the DESKTOP arm was ever broken. Below 768px the sidebar is 280px
		AND the collapse button is gone, so the row carries four controls in
		255px and the label had 135px to itself; it measured one line box
		before this change and still does.
	*/
	.footer-row {
		display: flex;
		align-items: center;
		gap: var(--space-1);
		margin-top: var(--space-2);
	}
	.settings-btn {
		flex: 1;
		display: flex;
		align-items: center;
		gap: var(--space-2);
		/* Horizontal padding matches the icon controls beside it — see the
		   measurement on .footer-row for why it is not var(--space-3). */
		padding: var(--space-2);
		border-radius: var(--radius);
		color: var(--text-muted);
		font-size: 0.85em;
		text-decoration: none;
	}
	.settings-btn:hover { background: var(--bg-hover); color: var(--text-secondary); text-decoration: none; }
	/* IDEA-2711: sized and coloured off the sibling icon controls in this row so
	   the mark reads as one of them rather than as content. */
	.github-btn {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		/* flex-shrink: 0 like every other control in this row. It was the only
		   one without it; harmless today because its automatic minimum size
		   equals its 32px content box, but it made the row's one shrinkable
		   item ambiguous, and .settings-btn is meant to be that item. */
		flex-shrink: 0;
		padding: var(--space-2);
		border-radius: var(--radius);
		color: var(--text-muted);
		text-decoration: none;
	}
	.github-btn:hover { background: var(--bg-hover); color: var(--text-secondary); text-decoration: none; }
	.version-label {
		display: block;
		text-align: center;
		font-size: 0.7em;
		color: var(--text-muted);
		opacity: 0.6;
		margin-top: var(--space-2);
		user-select: text;
	}
	.theme-btn {
		position: relative;
		display: flex;
		align-items: center;
		justify-content: center;
		width: 32px;
		height: 32px;
		flex-shrink: 0;
		border-radius: var(--radius);
		color: var(--text-muted);
		background: none;
		border: none;
		cursor: pointer;
	}
	.theme-btn:hover {
		background: var(--bg-hover);
		color: var(--text-secondary);
	}
	.collapse-sidebar-btn {
		display: flex;
		align-items: center;
		justify-content: center;
		width: 32px;
		height: 32px;
		flex-shrink: 0;
		border-radius: var(--radius);
		color: var(--text-muted);
		background: none;
		border: none;
		cursor: pointer;
	}
	.collapse-sidebar-btn:hover {
		background: var(--bg-hover);
		color: var(--text-secondary);
	}
	.bell-btn {
		position: relative;
		display: flex;
		align-items: center;
		justify-content: center;
		width: 32px;
		height: 32px;
		flex-shrink: 0;
		border-radius: var(--radius);
		color: var(--text-muted);
		background: none;
		border: none;
		cursor: pointer;
	}
	.bell-btn:hover {
		background: var(--bg-hover);
		color: var(--text-secondary);
	}
	.bell-badge {
		position: absolute;
		top: 2px;
		right: 2px;
		min-width: 16px;
		height: 16px;
		padding: 0 4px;
		background: var(--accent-red);
		color: #fff;
		font-size: 0.65em;
		font-weight: 700;
		line-height: 16px;
		text-align: center;
		border-radius: 8px;
		pointer-events: none;
	}
	/* Mobile sign-out row */
	.mobile-user-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		padding: var(--space-2) var(--space-3);
		margin-top: var(--space-2);
		border-top: 1px solid var(--border);
		font-size: 0.8em;
		color: var(--text-muted);
	}
	.mobile-user-name {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.mobile-logout-btn {
		color: var(--text-muted);
		font-size: 0.85em;
		flex-shrink: 0;
	}
	.mobile-logout-btn:hover {
		color: var(--text-secondary);
	}
	kbd {
		background: var(--bg-primary);
		padding: 1px 5px;
		border-radius: 3px;
		font-size: 0.85em;
		font-family: var(--font-mono);
	}
</style>
