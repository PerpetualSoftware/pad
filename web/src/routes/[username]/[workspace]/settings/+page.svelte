<script lang="ts">
	import { themeStore } from '#lib/stores/theme.svelte.ts';
	import { page } from '$app/state';
	import { chatSurface } from '#lib/stores/chatSurface.svelte.ts';
	import { titleStore } from '#lib/stores/title.svelte.ts';
	import { goto } from '$app/navigation';
	import { onMount, onDestroy, untrack } from 'svelte';
	import { api, isPlanLimitError } from '#lib/api/client.ts';
	import { PadApiError } from '#lib/api/client.ts';
	import { showPlanLimitToast } from '#lib/billing/planLimitToast.ts';
	import PlanLimitPrompt from '#lib/components/billing/PlanLimitPrompt.svelte';
	import { sseService } from '#lib/services/sse.svelte.ts';
	import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import MoveToCloudLink from '#lib/components/workspaces/MoveToCloudLink.svelte';
	import type { Collection, WorkspaceContext } from '#lib/types/index.ts';
	import type { WorkspaceApp } from '#lib/types/index.ts';
	import { parseSchema } from '#lib/types/index.ts';
	import CreateCollectionModal from '#lib/components/collections/CreateCollectionModal.svelte';
	import EditCollectionModal from '#lib/components/collections/EditCollectionModal.svelte';
	import ArchivedCollections from '#lib/components/collections/ArchivedCollections.svelte';
	import SupportAccessSettings from '#lib/components/settings/SupportAccessSettings.svelte';
	import StorageTab from '#lib/components/settings/StorageTab.svelte';
	import AppsTab from '#lib/components/settings/apps/AppsTab.svelte';
	import Chip from '#lib/components/common/Chip.svelte';
	import Button from '#lib/components/common/Button.svelte';
	import ContentError from '#lib/components/common/ContentError.svelte';
	import { loadFailure } from '#lib/api/loadFailure.ts';
	import { reloadFailedOnRecovery } from '#lib/services/connectivity.svelte.ts';
	import { collectionStore } from '#lib/stores/collections.svelte.ts';
	import { toastStore } from '#lib/stores/toast.svelte.ts';
	import { confirmDialog } from '#lib/stores/confirmDialog.svelte.ts';
	import { copyToClipboard } from '#lib/utils/clipboard.ts';
	import { exportErrorMessage } from '#lib/workspaces/exportError.ts';
	import PartialImportBanner from '#lib/components/PartialImportBanner.svelte';

	/**
	 * BUG-3006: the page's identity fence.
	 *
	 * Every handler here is its own async function with its own awaits and its
	 * own toast, and the BUG-2991 fix fences only the LOAD effect — so after a
	 * logout/login an in-flight or still-clickable handler could report the
	 * previous session's result to whoever is signed in now, commit it into the
	 * settings UI, or act on intent captured for a different account.
	 *
	 * TWO CAPTURES, because there are two different questions and one of them
	 * cannot be answered by the other:
	 *
	 *   `identityHeld(captured)` — "has the identity moved since THIS WORK
	 *   started?" Each handler captures at ENTRY, before its first await, and
	 *   passes that value. An earlier version compared against the page's load
	 *   epoch instead, which is wrong in a reachable way: an identity change
	 *   fires the page's own load effect, `load()` RE-STAMPS the load epoch to
	 *   the new value, and an older in-flight mutation then compared new
	 *   against new and committed. The handler's own entry is the only capture
	 *   that cannot be re-stamped underneath it.
	 *
	 *   `pageIdentityHeld()` — "does this PAGE still belong to the signed-in
	 *   user?" For a control that is still clickable because it was rendered
	 *   from the previous session's data, the intent was formed at LOAD, and by
	 *   the time the click arrives the epoch has already moved — so an entry
	 *   capture is the current epoch and cannot detect it. The markup's
	 *   copy-link button is that shape.
	 *
	 * COMMIT POINT, not entry: the check belongs immediately before anything
	 * that writes page state, writes a store, shows a toast, navigates, or
	 * touches the clipboard — and AFTER EACH await, not once per handler, since
	 * an identity can change during the second await as easily as the first.
	 *
	 * Neither is a navigation fence, and neither replaces `loadGen` /
	 * `collectionsGen`. Those answer "which workspace does this answer
	 * describe"; these answer "who asked". A workspace switch under one identity
	 * leaves the epoch alone, and a re-login on one workspace leaves the
	 * generations alone. Both, or neither is covered — `authStore.identityFence`
	 * makes the same point one layer down.
	 *
	 * The delete-workspace Undo toast uses NEITHER, because it outlives the
	 * page: it captures its own epoch at delete time and compares at click time.
	 * See `handleDeleteWorkspace`.
	 */
	let identityEpochAtLoad = authStore.identityEpoch;

	/** The epoch as of now — captured at a handler's entry, before its awaits. */
	function captureIdentity(): number {
		return authStore.identityEpoch;
	}

	function identityHeld(captured: number): boolean {
		return authStore.identityEpoch === captured;
	}

	function pageIdentityHeld(): boolean {
		return authStore.identityEpoch === identityEpochAtLoad;
	}

	let wsSlug = $derived(page.params.workspace ?? '');
	let username = $derived(page.params.username ?? '');
	/**
	 * Item-scoped handoff from the item attachment strip's "View all (N)" link
	 * (PLAN-2392 DR-18): `?attachment_item=<uuid>#storage`. Passed straight
	 * through to StorageTab, which seeds its `item_id` filter from it — without
	 * it, "item-scoped" would just be a workspace-wide list.
	 */
	let attachmentItemId = $derived(page.url.searchParams.get('attachment_item') ?? '');

	/**
	 * Drop the item scope from the URL when StorageTab's "Show all" is used.
	 * A real (replacing) navigation rather than history.replaceState: only a
	 * navigation updates `page.url`, and this route derives the prop from it —
	 * with a bare history write the scope would come straight back on the next
	 * tab switch or remount. The route has no load function,
	 * so this is a cheap client-side URL swap.
	 */
	function clearAttachmentItem() {
		const url = new URL(page.url.href);
		if (!url.searchParams.has('attachment_item')) return;
		// attachmentItemId derives from page.url, so a held write would not apply: close Chat first.
		if (chatSurface.closeThen(clearAttachmentItem)) return;
		url.searchParams.delete('attachment_item');
		void goto(`${url.pathname}${url.search}${url.hash}`, {
			replaceState: true,
			reset: false,
		});
	}
	let loading = $state(true);
	let collections = $state<Collection[]>([]);
	// The collections list's own failure, set only while no list has been read
	// for this user and workspace: a failed refresh keeps the list on screen.
	let collectionsError = $state<unknown>(null);
	let collectionsRead = false;
	// A retry of the failed list is in flight; collectionsRetry marks the latest.
	let collectionsLoading = $state(false);
	let collectionsRetry = 0;
	let wsName = $state('');
	let savingName = $state(false);
	let nameStatus = $state<'idle' | 'saved' | 'error'>('idle');
	let theme = $derived(themeStore.current);
	let showCreateModal = $state(false);
	let editingCollection = $state<Collection | null>(null);
	let contextEditor = $state('{}');
	let savingContext = $state(false);
	let contextStatus = $state<'idle' | 'saved' | 'error'>('idle');
	let contextError = $state('');

	// Members
	let members = $state<{ user_id: string; user_name: string; user_email: string; role: string }[]>([]);
	// TASK-2203: the members list's own failure, so the tab never answers a
	// refusal (a guest always gets 403) or a blip with "No members yet."
	let membersError = $state<unknown>(null);
	// True only while retryMembers() runs; the first load has the page spinner.
	let membersLoading = $state(false);
	// The latest members read. An older one that answers late writes nothing.
	let membersGen = 0;
	let invitations = $state<{ id: string; email: string; role: string; code: string; join_url?: string }[]>([]);
	// Installed apps' bot principals (TASK-3392): listed apart from members and
	// not seats (SPEC-6 §11 Q2); shown in their own section (SPEC-6 U9c).
	let workspaceApps = $state<WorkspaceApp[]>([]);
	let inviteEmail = $state('');
	let inviteRole = $state('editor');
	let inviting = $state(false);
	// Which invite is the latest: a slow clipboard write of an earlier one must not rewrite the
	// newer one's message or release its busy flag.
	let inviteSeq = 0;
	let inviteResult = $state<{ message: string; type: 'success' | 'error' } | null>(null);
	let createdInvite = $state<{ email: string; url: string } | null>(null);
	// Current-user role + isOwner now come from workspaceStore (PLAN-1100 / TASK-1101)
	// — populated by workspaceStore.setCurrent via the /me endpoint.

	// Collection Access
	let expandedAccessUserId = $state<string | null>(null);
	let accessMode = $state<'all' | 'specific'>('all');
	let accessCollectionIds = $state<string[]>([]);
	let accessLoading = $state(false);
	// Keep the default access mode hidden and unsavable after a failed read.
	let accessLoadFailed = $state(false);
	let accessSaving = $state(false);
	// Bumped whenever the open access panel changes (open, close, Cancel), so a
	// read or save answered for one member never paints the panel of another
	// (BUG-3698). Plain, not $state: only the async handlers read it.
	let accessPanelGen = 0;

	function setAccessPanel(userId: string | null) {
		accessPanelGen++;
		expandedAccessUserId = userId;
	}

	// The panel a request was made for is still the one on screen.
	function accessPanelHeld(gen: number, userId: string, ws: string): boolean {
		return gen === accessPanelGen && expandedAccessUserId === userId && ws === wsSlug;
	}

	// Tabs \u2014 Danger Zone is owner-only (PLAN-1100 / TASK-1102). All other
	// tabs remain visible to every member; their content is gated within.
	let activeTab = $state('general');
	const allTabs = [
		{ id: 'general', label: 'General', icon: '\u2699\uFE0F', ownerOnly: false },
		{ id: 'members', label: 'Members', icon: '\uD83D\uDC65', ownerOnly: false },
		{ id: 'collections', label: 'Collections', icon: '\uD83D\uDCC1', ownerOnly: false },
		{ id: 'storage', label: 'Storage', icon: '\uD83D\uDCBE', ownerOnly: false },
		// SPEC-6 U9a (TASK-3413): installed apps, owner-only like the server's doors.
		{ id: 'apps', label: 'Apps', icon: '\uD83E\uDDE9', ownerOnly: true },
		{ id: 'danger', label: 'Danger Zone', icon: '\u26A0\uFE0F', ownerOnly: true },
	];
	// BUG-2978: gate the owner-only tab on a STICKY read of the permission, not
	// on `workspaceStore.canEditWorkspace` directly.
	//
	// `setCurrent` clears `currentMembership` to null before `/me` resolves, and
	// the permission helpers treat unknown as no-access by design. This route
	// calls it twice per load — once from the workspace layout, once from this
	// page's own `load()` — so `canEditWorkspace` reads true -> false -> true on
	// an ordinary owner page load. Measured on the trail: the effect below
	// applied `#danger` correctly at 219ms and the false window at 244ms snapped
	// it back to General, with `pendingHash` already consumed, so the tab was
	// lost for good and 0/10 deep links landed.
	//
	// Same two-effect shape the dashboard uses for its owner-gated CTA, and for
	// the same reason (CONVE-606: reset on a real workspace switch, update only
	// when membership is definitively known). Default false so owner-only chrome
	// never flashes before `/me` confirms; the server-side owner check remains
	// the enforcement boundary, this is a stability fix.
	// Memoised so the effects below re-run on a change of USER and not on every
	// replacement of the session object (BUG-2991).
	// `authStore.userId` reads the reactive `session`, so any `authStore.load()`
	// — the routine same-user refetch included — assigns a new object and would
	// otherwise re-fire them. A `$derived` propagates only on a real change.
	let sessionUserId = $derived(authStore.userId);

	let canEditWs = $state(false);
	// Same treatment, same reason: read straight from the store these flip false
	// during that window too, so on an ordinary owner load the Save buttons, the
	// invite form and the delete controls go readonly and then come back.
	let isOwner = $state(false);
	let canExport = $state(false);
	// Workspace bundle export (TASK-4845). exportSeq marks the latest export
	// click, so a slow preflight of an earlier one, or of another workspace,
	// neither downloads nor writes this one's message.
	let exportNoVersions = $state(false);
	let exportBusy = $state(false);
	let exportError = $state<string | null>(null);
	let exportSeq = 0;
	// The current export's preflight, so Cancel and the page reset can abort
	// it. Plain, not $state: only event handlers and the reset touch it.
	let exportAbort: AbortController | null = null;
	// KEYED ON (USER, WORKSPACE), not on workspace alone (BUG-2991). Same hole the dashboard had, for the same reason and found in
	// the same sweep: since BUG-2991 the store drops membership to UNKNOWN when
	// the signed-in user changes, unknown deliberately does not update these
	// caches, and keyed on slug alone the previous user's answers survive a
	// same-route sign-in as somebody else.
	//
	// NOT COVERED BY A DISCRIMINATING TEST, and that is stated here rather than
	// left for a reader to discover. The defect is MASKED on this page: an
	// identity change re-fires the load effect below, which sets `loading` and
	// swaps the whole page for the loading branch, so the owner-only chrome
	// vanishes during the unknown window whether or not the key carries
	// identity. A mutant dropping identity from this key SURVIVES every DOM
	// assertion available here — a test asserting the Danger Zone tab is gone
	// passes against a page that is rendering nothing at all, which is the
	// vacuous-fixture shape (CONVE-34).
	//
	// (An earlier version of this comment blamed a null `workspaceStore
	// .current`. That was wrong — rendering is gated on `loading` alone — and
	// the claim was written from an observation rather than from reading the
	// template. The observation was right and the mechanism was not, which is
	// the more dangerous half to leave behind.)
	//
	// The guard stays because the class does: the dashboard's instance IS
	// discriminated (`workspaceDashboardOwnerDenial` — that page keeps its own
	// data on screen through the window and so can tell the two apart), the two
	// pages are the same pattern, and the masking here depends on a rendering
	// decision nobody promised to preserve.
	let lastPermKey: string | null = null;
	$effect(() => {
		const key = `${sessionUserId}\n${wsSlug}`;
		if (key !== lastPermKey) {
			lastPermKey = key;
			// ONE reset for every sticky permission on this page. A second
			// effect testing the same key could never fire — whichever ran
			// first would have already updated the marker.
			canEditWs = false;
			isOwner = false;
			canExport = false;
			exportSeq++;
			exportAbort?.abort();
			exportAbort = null;
			exportBusy = false;
			exportError = null;
		}
	});
	$effect(() => {
		// Read through the store's getters rather than re-deriving the cascade —
		// they mirror the server's ResolveUserPermission and must not be forked.
		//
		// Gated on `membershipKnown`, NOT on `currentMembership !== null`. Null means both "not fetched yet" and "no access", and gating
		// on non-null would hold the last good answer forever once the answer
		// became a denial: an owner removed from the workspace, or a `/me` that
		// 403s, would keep the Save buttons, the invite form and the Danger Zone
		// tab on screen indefinitely. `membershipKnown` is false for the span of
		// any call that will replace membership — workspace resolution and
		// creation included, not only the `/me` request — which is exactly the
		// window this cache exists to ride out.
		if (workspaceStore.membershipKnown) {
			canEditWs = workspaceStore.canEditWorkspace;
			isOwner = workspaceStore.isOwner;
			// The server lets only an owner with unrestricted access download
			// the bundle. This used to say editor+, and an editor clicking it
			// got a raw 403 (BUG-3614).
			canExport = workspaceStore.canExportWorkspace;
		}
	});
	let tabs = $derived(allTabs.filter(t => !t.ownerOnly || canEditWs));
	let validTabIds = $derived(tabs.map(t => t.id));

	// Owner-only tabs and the support section may mount after /me settles.
	let pendingHash = '';
	let requestedHash = $state('');
	function restoreHash() {
		const hash = window.location.hash.slice(1);
		requestedHash = hash;
		pendingHash = hash === 'support-access' ? 'members' : hash;
		applyHash(validTabIds);
	}

	function applyHash(ids: string[]) {
		if (!ids.includes(activeTab)) activeTab = 'general';
		if (pendingHash && ids.includes(pendingHash)) {
			activeTab = pendingHash;
			pendingHash = '';
		}
	}

	$effect(() => {
		const ids = validTabIds;
		untrack(() => applyHash(ids));
	});

	$effect(() => {
		page.url.hash;
		untrack(restoreHash);
	});

	function switchTab(tabId: string) {
		pendingHash = '';
		requestedHash = tabId;
		activeTab = tabId;
		// Under an open Chat the current entry is Chat's, so the raw write waits (tab is already shown).
		// It passes history.state through: null would blank SvelteKit's history/navigation index and page.state.
		const writeHash = () => history.replaceState(history.state, '', `#${tabId}`);
		if (!chatSurface.deferPageWrite(`${page.url.pathname}#tab`, writeHash)) writeHash();
	}

	// Arrow keys on the tab list (TASK-2238): the next/previous tab, wrapping,
	// or the first/last, selected and focused.
	function handleTabKeydown(e: KeyboardEvent) {
		const ids = tabs.map((t) => t.id);
		const at = ids.indexOf(activeTab);
		let next = -1;
		if (e.key === 'ArrowRight') next = (at + 1) % ids.length;
		else if (e.key === 'ArrowLeft') next = (at - 1 + ids.length) % ids.length;
		else if (e.key === 'Home') next = 0;
		else if (e.key === 'End') next = ids.length - 1;
		if (next < 0) return;
		e.preventDefault();
		switchTab(ids[next]);
		// Every tab button is always rendered, so focus moves now; its
		// tabindex follows on the next render.
		document.getElementById(`settings-tab-${ids[next]}`)?.focus();
	}

	// Keyed on (USER, WORKSPACE) (BUG-2991). This page's own data
	// — workspace name, members, invitations, collections, the context editor —
	// is local state that the store's identity reset does not touch, so a
	// sign-in as somebody else on the same route would otherwise leave the
	// previous user's MEMBERS LIST on screen.
	//
	// It already re-fired by ACCIDENT: `load` calls `workspaceStore.setCurrent`,
	// which synchronously reads `workspaces` before its first await, so emptying
	// that array on the reset happened to invalidate this effect. That is a
	// dependency nobody declared, and the dashboard's twin deliberately
	// suppresses exactly it with `untrack`. Naming the real key makes the
	// behaviour survive someone fixing the accident.
	//
	// The DATA IS DROPPED before the reload, not merely hidden behind `loading`.
	// `load`'s catch allows a partial render and its `finally`
	// clears `loading` regardless, so a FAILED load for the new user left the
	// previous user's name, members and invitations on screen the moment the
	// spinner went away.
	let lastLoadKey: string | null = null;
	// Which stay on which workspace this is. The route component is reused across workspaces, so a
	// save that answers after the reset below compares this before it writes the page (TASK-5426).
	let pageVisit = 0;
	$effect(() => {
		const key = `${sessionUserId}\n${wsSlug}`;
		if (key === lastLoadKey) return;
		lastLoadKey = key;
		untrack(() => {
			pageVisit++;
			wsName = '';
			contextEditor = '';
			nameEdited = false;
			contextEdited = false;
			savingName = false;
			nameStatus = 'idle';
			savingContext = false;
			contextStatus = 'idle';
			contextError = '';
			showCreateModal = false;
			editingCollection = null;
			collections = [];
			collectionsError = null;
			collectionsRead = false;
			collectionsLoading = false;
			collectionsRetry++;
			members = [];
			membersLoading = false;
			membersGen++;
			invitations = [];
			inviteResult = null;
			createdInvite = null;
			// An invite started under the previous (user, workspace) is retired, not just ignored while
			// away: coming back to the same workspace must not let its late write land on a fresh page, and
			// the form here must not stay busy for a request that no longer belongs to this page.
			inviteSeq++;
			inviting = false;
			// So is a half-filled one: its email and role, Owner included, were meant for the workspace
			// that was left (BUG-5388).
			inviteEmail = '';
			inviteRole = 'editor';
			workspaceApps = [];
			// An access panel belongs to the workspace it was opened in
			// (BUG-3698): closing it also retires any read or save
			// still in flight for it.
			setAccessPanel(null);
			if (wsSlug) load(wsSlug);
		});
	});

	// The name and context fields are SEEDED FROM THE STORE, reactively, not
	// snapshotted inside load() (BUG-3260). load() used to read
	// `workspaceStore.current` right after `await setCurrent(slug)`. But a
	// setCurrent that a concurrent call supersedes (the layout makes one for
	// the same slug on every cold load) returns BEFORE it writes `current`. So
	// the snapshot read an unset store: an empty name, and a `{}` context that
	// saveContext would then have written back as "no context".
	//
	// Seeded only once the store has SETTLED for this user
	// (`membershipKnown`) and holds this workspace, so a previous identity's
	// workspace is never shown. Re-seeded whenever `current` changes, unless
	// the user has typed in that field since the page's (user, workspace) key
	// last changed.
	let nameEdited = false;
	let contextEdited = false;
	$effect(() => {
		void sessionUserId;
		const cur = workspaceStore.current;
		if (!workspaceStore.membershipKnown || !cur || cur.slug !== wsSlug) return;
		untrack(() => {
			if (!nameEdited) wsName = cur.name;
			if (!contextEdited) contextEditor = formatContextEditor(cur.context);
		});
	});

	// BUG-2265: keep the collections list fresh when another client changes a
	// collection, so opening the edit modal seeds a CURRENT
	// expected_updated_at instead of a stale one. UNIFIED generation:
	// EVERY collections-list write — load(), create/update handlers, and the
	// SSE refresh — bumps this and gates its assignment, so a stale in-flight
	// fetch (e.g. a slow load for workspace A) can't revert a newer one.
	let collectionsGen = 0;
	// Dedicated fence for the whole load() path (name/context/collections/
	// members; membersGen also fences the members write). Bumped only by load()
	// (each workspace switch re-runs it), so a slow load for workspace A can't
	// resume after B's load and clobber B — and,
	// unlike collectionsGen (which an SSE refresh also bumps), an SSE
	// collections-refresh mid-load doesn't drop load()'s name/members writes.
	let loadGen = 0;
	function commitCollections(list: Collection[]) {
		collections = list;
		collectionsRead = true;
		collectionsError = null;
		collectionsLoading = false;
	}
	async function refreshCollections(ws: string) {
		if (!ws) return;
		// Captured at ENTRY, before any await: the only epoch that cannot be
		// re-stamped by a concurrent load.
		const epochAtEntry = captureIdentity();
		const gen = ++collectionsGen;
		try {
			const fresh = await api.collections.list(ws);
			// Drop if a newer write superseded us, the workspace changed, OR the
			// signed-in identity moved. The first two are the same navigation
			// question asked two ways; the third is a different question and
			// neither of the others answers it.
			if (gen !== collectionsGen || ws !== wsSlug) return;
			if (!identityHeld(epochAtEntry)) return;
			commitCollections(fresh);
			// If the edit modal is open, feed it the refreshed object for the
			// SAME id so a concurrent rename updates its `collection` prop and
			// its same-id-rename retarget branch fires — otherwise the modal
			// keeps PATCHing the dead old slug → 404.
			if (editingCollection) {
				const refreshed = fresh.find((c) => c.id === editingCollection!.id);
				if (refreshed) editingCollection = refreshed;
			}
		} catch (err) {
			// Best-effort over a loaded list; a stale token just yields a
			// recoverable 409. With no list yet, the tab shows the failure.
			if (gen !== collectionsGen || ws !== wsSlug) return;
			if (!identityHeld(epochAtEntry)) return;
			if (!collectionsRead) collectionsError = err;
		}
	}
	// Try again and recovery reload one failed list, without the page spinner.
	async function retryCollections() {
		if (!wsSlug) return;
		const epochAtEntry = captureIdentity();
		const mine = ++collectionsRetry;
		collectionsLoading = true;
		await refreshCollections(wsSlug);
		if (mine === collectionsRetry && identityHeld(epochAtEntry)) collectionsLoading = false;
	}
	let unsubscribeSSE: (() => void) | null = null;

	onMount(() => {
		restoreHash();
		window.addEventListener('hashchange', restoreHash);
		unsubscribeSSE = sseService.onItemEvent((event) => {
			if (event.type === 'collection_updated') void refreshCollections(wsSlug);
		});
	});

	onDestroy(() => {
		window.removeEventListener('hashchange', restoreHash);
		unsubscribeSSE?.();
		// Leaving the page retires an in-flight export: the abort stops the
		// server's spool, and the seq bump keeps a late answer from starting
		// a download on whatever page the user moved to.
		exportSeq++;
		exportAbort?.abort();
		exportAbort = null;
	});
	onDestroy(reloadFailedOnRecovery({
		key: () => (wsSlug ? `${sessionUserId}\n${wsSlug}` : ''),
		loading: () => loading || membersLoading,
		failed: () => !!membersError && loadFailure('', membersError).retryable,
		load: retryMembers
	}));
	onDestroy(reloadFailedOnRecovery({
		key: () => (wsSlug ? `${sessionUserId}\n${wsSlug}` : ''),
		loading: () => loading || collectionsLoading,
		failed: () => !!collectionsError && loadFailure('', collectionsError).retryable,
		load: retryCollections
	}));
	async function load(slug: string) {
		loading = true;
		// Capture generations at ENTRY — BEFORE any await (including setCurrent)
		// — and fence EVERY continuation. A slow load for
		// workspace A that resumes after B's load is superseded (myLoad !==
		// loadGen) and drops all its writes, so it can't clobber B's
		// name/context/collections/members. The collections write ALSO respects
		// collectionsGen so it doesn't revert a fresher SSE refresh.
		const myLoad = ++loadGen;
		// Another workspace's members failure is not this one's (TASK-2203).
		membersError = null;
		const myColl = ++collectionsGen;
		// RE-STAMPED HERE, before any await, exactly as ItemDetail's loadData
		// does: the epoch that matters is the one current when this page's data
		// was loaded, not the one current when the module first evaluated. A
		// route component that survives an identity change without remounting
		// would otherwise keep comparing against a stale epoch for ever.
		//
		// STAMPING AT ENTRY, BEFORE THE DATA LANDS, IS SAFE HERE, and only
		// because of two OTHER mechanisms (BUG-3237). The roles board and the
		// library call this ordering a defect, because there the stamp vouches
		// for data the round-trip has not yet replaced. On this page nothing is
		// left to vouch for:
		//   1. the (user, workspace)-keyed load effect clears name, context,
		//      collections, members and invitations BEFORE it calls load(),
		//      and a real identity change moves the user id with the epoch;
		//   2. `loading = true` above swaps the whole page for the spinner, so
		//      no control rendered from any list is clickable mid-load.
		// EACH ONE ALONE covers the other's removal, and removing both lets a
		// Copy invite link click copy the previous session's join URL.
		// Removing one because the other "covers it" leaves no margin at all.
		// `settingsLoadIdentityOrder.svelte.test.ts` is the pin: it is the only
		// test that fails with both removed.
		identityEpochAtLoad = authStore.identityEpoch;
		try {
			await workspaceStore.setCurrent(slug);
			if (myLoad !== loadGen) return;
			// The name and context are seeded by the effect after the load key
			// (BUG-3260), not read here: `current` may not be set yet.
			// Its own try, so a failure here does not skip the members read.
			try {
				const fresh = await api.collections.list(slug);
				if (myLoad !== loadGen) return;
				if (myColl === collectionsGen) commitCollections(fresh);
			} catch (err) {
				if (myLoad !== loadGen) return;
				if (myColl === collectionsGen && !collectionsRead) collectionsError = err;
			}
			await loadMembers(slug, () => myLoad === loadGen);
		} catch { /* allow partial render */
		} finally {
			if (myLoad === loadGen) loading = false;
		}
	}
	// `current` is the caller's own fence, checked with membersGen after the read.
	async function loadMembers(slug: string, current: () => boolean) {
		const gen = ++membersGen;
		try {
			const memberData = await api.members.list(slug);
			if (gen !== membersGen || !current()) return;
			members = memberData.members ?? [];
			applyInvitations(memberData.invitations ?? []);
			workspaceApps = memberData.apps ?? [];
			membersError = null;
			// Note: current-user role no longer derived here. workspaceStore.setCurrent
			// fetches /me and pins workspaceStore.isOwner / .currentRole.
		} catch (err) {
			if (gen !== membersGen || !current()) return;
			members = [];
			invitations = [];
			workspaceApps = [];
			membersError = err;
		}
	}
	async function retryMembers() {
		const slug = wsSlug;
		if (!slug) return;
		const epochAtEntry = captureIdentity();
		// An outage fails the role read too, which hides the owner controls.
		if (!workspaceStore.currentMembership) void workspaceStore.setCurrent(slug);
		// The error stays set, so an answer that is dropped leaves it showing.
		membersLoading = true;
		const read = loadMembers(slug, () => identityHeld(epochAtEntry) && slug === wsSlug);
		const gen = membersGen;
		await read;
		if (gen === membersGen) membersLoading = false;
	}
	async function saveName() {
		if (!wsName.trim() || savingName) return;
		// Captured at ENTRY, before any await: the only epoch that cannot be
		// re-stamped by a concurrent load.
		const epochAtEntry = captureIdentity();
		const visit = pageVisit;
		savingName = true;
		nameStatus = 'idle';
		try {
			const updated = await api.workspaces.update(wsSlug, { name: wsName.trim() });
			if (!identityHeld(epochAtEntry)) return;
			// Before the visit check: the store needs the new name even when the
			// user has already moved on (BUG-5568).
			workspaceStore.applyUpdate(updated);
			if (visit !== pageVisit) return;
			nameStatus = 'saved';
			// The TIMER is its own commit point. It fires two seconds after the
			// await returned, so a check at the await tells you nothing about
			// who is signed in when this runs.
			setTimeout(() => {
				if (!identityHeld(epochAtEntry)) return;
				if (visit !== pageVisit) return;
				nameStatus = 'idle';
			}, 2000);
		} catch {
			if (!identityHeld(epochAtEntry)) return;
			if (visit !== pageVisit) return;
			nameStatus = 'error';
		} finally {
			// `savingName` is the button's own disabled flag, not a report about
			// the request — leaving it stuck true would strand the new user's
			// UI, so no identity check on purpose. A new visit already
			// cleared it, and may have a save of its own running.
			if (visit === pageVisit) savingName = false;
		}
	}

	function formatContextEditor(value: WorkspaceContext | null | undefined) {
		return JSON.stringify(value ?? {}, null, 2);
	}

	function resetContextEditor() {
		contextEdited = false;
		contextEditor = formatContextEditor(workspaceStore.current?.context);
		contextError = '';
		contextStatus = 'idle';
	}

	function clearContextEditor() {
		contextEdited = true;
		contextEditor = '{}';
		contextError = '';
		contextStatus = 'idle';
	}

	function stripContextFromSettings(raw: string | undefined) {
		if (!raw) return '{}';
		try {
			const parsed = JSON.parse(raw) as Record<string, unknown>;
			delete parsed.context;
			return JSON.stringify(parsed);
		} catch {
			return '{}';
		}
	}

	async function saveContext() {
		if (savingContext) return;
		// Captured at ENTRY, before any await: the only epoch that cannot be
		// re-stamped by a concurrent load.
		const epochAtEntry = captureIdentity();
		contextError = '';
		contextStatus = 'idle';

		let parsed: unknown;
		try {
			parsed = JSON.parse(contextEditor.trim() || '{}');
		} catch {
			contextError = 'Context must be valid JSON.';
			contextStatus = 'error';
			return;
		}

		if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
			contextError = 'Context must be a JSON object.';
			contextStatus = 'error';
			return;
		}

		const visit = pageVisit;
		const reqWs = wsSlug;
		savingContext = true;
		try {
			const hasKeys = Object.keys(parsed as Record<string, unknown>).length > 0;
			const updated = hasKeys
				? await api.workspaces.update(reqWs, { context: parsed as WorkspaceContext })
				: await api.workspaces.update(reqWs, {
					settings: stripContextFromSettings(workspaceStore.current?.settings)
				});

			// CHECKED AFTER THE FIRST AWAIT AND BEFORE THE SECOND: applyUpdate
			// and setCurrent write a SHARED store, so committing under a changed
			// identity pushes the previous session's workspace into the new
			// one's app, not merely into this page.
			if (!identityHeld(epochAtEntry)) return;
			workspaceStore.applyUpdate(updated);
			// The list takes the answer wherever the user is now, or coming back would show the old
			// text (BUG-5568). The SELECTION follows the URL: a save that answers after the user moved
			// to another workspace must not select the old one again.
			if (page.params.workspace !== reqWs) return;
			await workspaceStore.setCurrent(updated);
			if (!identityHeld(epochAtEntry)) return;
			if (visit !== pageVisit) return;
			contextEditor = formatContextEditor(updated.context);
			contextStatus = 'saved';
			setTimeout(() => {
				if (!identityHeld(epochAtEntry)) return;
				if (visit !== pageVisit) return;
				if (contextStatus === 'saved') contextStatus = 'idle';
			}, 2000);
		} catch (err: unknown) {
			if (!identityHeld(epochAtEntry)) return;
			if (visit !== pageVisit) return;
			contextError = err instanceof Error ? err.message : 'Failed to save workspace context';
			contextStatus = 'error';
		} finally {
			if (visit === pageVisit) savingContext = false;
		}
	}
	async function handleCollectionCreated() {
		// Captured at ENTRY, before any await: the only epoch that cannot be
		// re-stamped by a concurrent load.
		const epochAtEntry = captureIdentity();
		const visit = pageVisit;
		await refreshCollections(wsSlug);
		// refreshCollections fences its OWN commit; this one is for the two
		// writes below it, which are this function's and not its callee's.
		if (!identityHeld(epochAtEntry)) return;
		if (visit !== pageVisit) return;
		collectionStore.loadCollections(wsSlug);
		showCreateModal = false;
	}
	async function handleCollectionUpdated() {
		// Captured at ENTRY, before any await: the only epoch that cannot be
		// re-stamped by a concurrent load.
		const epochAtEntry = captureIdentity();
		const visit = pageVisit;
		editingCollection = null;
		await refreshCollections(wsSlug);
		if (!identityHeld(epochAtEntry)) return;
		if (visit !== pageVisit) return;
		collectionStore.loadCollections(wsSlug);
	}
	// BUG-4343: replace `invitations` from a SUCCESSFUL members-list response, and drop the
	// retained join link once its email is no longer pending there (accepted, expired or revoked
	// elsewhere). A failed load never calls this, so a network blip keeps the link.
	function applyInvitations(next: typeof invitations) {
		invitations = next;
		if (!createdInvite) return;
		const email = createdInvite.email.trim().toLowerCase();
		if (!next.some((inv) => inv.email.trim().toLowerCase() === email)) createdInvite = null;
	}
	async function handleInvite() {
		if (!inviteEmail.trim() || inviting) return;
		// Captured at ENTRY, before any await: the only epoch that cannot be
		// re-stamped by a concurrent load.
		const epochAtEntry = captureIdentity();
		// The workspace too: the route component is reused across workspaces on the same identity,
		// and the join link minted here belongs to this one only.
		const reqWs = wsSlug;
		const mySeq = ++inviteSeq;
		inviting = true;
		inviteResult = null;
		createdInvite = null;
		let myInvite: { email: string; url: string } | null = null;
		try {
			const result = await api.members.invite(reqWs, inviteEmail.trim(), inviteRole);
			// The invite response writes the page, and one
			// branch writes the CLIPBOARD — a side effect that leaves the page
			// entirely and would hand the new user a join link minted for the
			// previous one.
			if (!identityHeld(epochAtEntry) || wsSlug !== reqWs || mySeq !== inviteSeq) return;
			// A list asked for before this invite existed would drop its join link.
			membersGen++;
			membersLoading = false;
			if (result.added) {
				inviteResult = { message: `Added ${result.name || result.email} as ${result.role}`, type: 'success' };
			} else {
				createdInvite = result.join_url ? { email: result.email, url: result.join_url } : null;
				// Read back (the stored proxy), so the copy outcome below can tell its invitation is still the shown one.
				myInvite = createdInvite;
				inviteResult = {
					message: `Invitation created for ${result.email}.` + (!result.join_url && result.code ? ` Join code: ${result.code}` : ''),
					type: 'success'
				};
			}
			inviteEmail = '';
			inviteRole = 'editor';
			// The write starts here, straight after the response, because the browser's user-gesture
			// window is short; the reload below runs beside it. A write that waits on a permission
			// prompt must hold neither the list nor the form.
			const copying = !result.added && result.join_url ? copyToClipboard(result.join_url).catch(() => false) : null;
			// The reload has its own try, so a failed reload cannot rewrite the outcome of an
			// invitation that was created (the link is already on screen).
			try {
				const memberData = await api.members.list(reqWs);
				// Check again after the reload: an identity can change during it as
				// easily as during the first, and this commit is member state.
				if (!identityHeld(epochAtEntry) || wsSlug !== reqWs || mySeq !== inviteSeq) return;
				// The newest read: an older retry must not overwrite it.
				membersGen++;
				members = memberData.members ?? [];
				applyInvitations(memberData.invitations ?? []);
				workspaceApps = memberData.apps ?? [];
				membersError = null;
				membersLoading = false;
			} catch {
				if (!identityHeld(epochAtEntry) || wsSlug !== reqWs || mySeq !== inviteSeq) return;
			}
			if (copying) {
				// Released before the wait: the form is usable while a prompt is open.
				if (mySeq === inviteSeq) inviting = false;
				const ok = await copying;
				if (!identityHeld(epochAtEntry) || wsSlug !== reqWs || mySeq !== inviteSeq) return;
				// Cancelled, or dropped by a refreshed list, while the write was pending: no outcome for it.
				if (!myInvite || createdInvite !== myInvite) return;
				inviteResult = {
					message: `Invitation created for ${result.email}. ` + (ok ? 'Link copied' : 'Couldn’t copy the invitation link. Copy it below and send it to the invitee.'),
					type: ok ? 'success' : 'error'
				};
			}
		} catch (err: unknown) {
			if (!identityHeld(epochAtEntry) || wsSlug !== reqWs || mySeq !== inviteSeq) return;
			if (isPlanLimitError(err)) {
				showPlanLimitToast(err, { scope: 'invite', blocked: 'invite a member' });
			} else {
				inviteResult = { message: err instanceof Error ? err.message : 'Failed to invite', type: 'error' };
			}
		} finally {
			if (mySeq === inviteSeq) inviting = false;
		}
	}

	async function handleCopyInvitation() {
		if (!pageIdentityHeld() || !createdInvite) return;
		const epochAtEntry = captureIdentity();
		const reqWs = wsSlug;
		const ok = await copyToClipboard(createdInvite.url).catch(() => false);
		if (!identityHeld(epochAtEntry) || !pageIdentityHeld() || wsSlug !== reqWs) return;
		toastStore.show(ok ? 'Link copied' : 'Couldn’t copy the invitation link. Copy it below and send it to the invitee.', ok ? 'success' : 'error');
	}

	async function startExport() {
		if (!pageIdentityHeld()) return;
		const epochAtEntry = captureIdentity();
		const reqWs = wsSlug;
		const opts = { includeVersions: !exportNoVersions };
		const mySeq = ++exportSeq;
		exportAbort?.abort();
		const controller = new AbortController();
		exportAbort = controller;
		exportError = null;
		exportBusy = true;
		try {
			// The preflight lets a refusal (422 export_too_large) show here
			// instead of as a failed browser download. Accepted residual: on
			// success the server spools the metadata twice (preflight, then the
			// real download), and a workspace that passes the limit in between
			// still fails as a plain failed download.
			await api.workspaces.preflightExport(reqWs, opts, controller.signal);
			if (!identityHeld(epochAtEntry) || wsSlug !== reqWs || mySeq !== exportSeq) return;
			// A real link click, so the browser streams the bundle to disk.
			const a = document.createElement('a');
			a.href = api.workspaces.exportUrl(reqWs, opts);
			a.download = `${reqWs}-export.tar.gz`;
			a.style.display = 'none';
			document.body.appendChild(a);
			a.click();
			a.remove();
		} catch (err) {
			if (!identityHeld(epochAtEntry) || wsSlug !== reqWs || mySeq !== exportSeq) return;
			exportError = exportErrorMessage(err);
		} finally {
			if (exportAbort === controller) exportAbort = null;
			if (mySeq === exportSeq) exportBusy = false;
		}
	}

	// A cancel is the user's choice, so it writes no message. Bumping
	// exportSeq retires the cancelled export: its rejection then writes
	// nothing and clicks no link.
	function cancelExport() {
		exportSeq++;
		exportAbort?.abort();
		exportAbort = null;
		exportBusy = false;
		exportError = null;
	}

	async function handleRemoveMember(userId: string, name: string) {
		// Captured at ENTRY, before any await (the confirmation is one): the
		// only epoch that cannot be re-stamped by a concurrent load. The workspace too, so a yes given after the page moved to
		// another workspace's settings removes nobody (TASK-3543).
		const epochAtEntry = captureIdentity();
		const reqWs = wsSlug;
		const ok = await confirmDialog.request({
			title: 'Remove member?',
			message: `Remove ${name} from this workspace?`,
			confirmLabel: 'Remove',
			danger: true
		});
		if (!ok || !identityHeld(epochAtEntry) || reqWs !== wsSlug) return;
		try {
			await api.members.remove(reqWs, userId);
			if (!identityHeld(epochAtEntry) || wsSlug !== reqWs) return;
			members = members.filter(m => m.user_id !== userId);
			toastStore.show(`Removed ${name}`, 'success');
		} catch (err) {
			// The FAILURE report is fenced too. A toast naming another
			// workspace's member is the half the server cannot bound: the
			// request is refused for the new user, and the message still
			// reaches them.
			if (!identityHeld(epochAtEntry) || wsSlug !== reqWs) return;
			toastStore.show(memberChangeFailure(err, 'Failed to remove member'), 'error');
		}
	}

	async function handleCancelInvitation(invId: string, email: string) {
		// Captured at ENTRY, before the confirmation's await (see
		// handleRemoveMember).
		const epochAtEntry = captureIdentity();
		const reqWs = wsSlug;
		const ok = await confirmDialog.request({
			title: 'Cancel invitation?',
			message: `Cancel the invitation for ${email}?`,
			confirmLabel: 'Cancel invitation',
			cancelLabel: 'Keep invitation',
			danger: true
		});
		if (!ok || !identityHeld(epochAtEntry) || reqWs !== wsSlug) return;
		try {
			await api.members.cancelInvitation(reqWs, invId);
			// The cancellation happened server-side; this page is only told about it while it is still
			// the workspace it was made in (a same-email invite made elsewhere meanwhile is not ours to touch).
			if (!identityHeld(epochAtEntry) || wsSlug !== reqWs) return;
			invitations = invitations.filter(i => i.id !== invId);
			if (createdInvite?.email === email) createdInvite = null;
			toastStore.show(`Invitation canceled for ${email}`, 'success');
		} catch {
			if (!identityHeld(epochAtEntry) || wsSlug !== reqWs) return;
			toastStore.show('Failed to cancel invitation', 'error');
		}
	}

	// TASK-2190: a refused member change says why. The server refuses
	// demoting or removing the workspace's owner (canonical_owner) or its last
	// owner (last_owner), and removing yourself, each with a message for the
	// person; a bare "Failed to ..." used to hide it.
	function memberChangeFailure(err: unknown, fallback: string): string {
		return err instanceof PadApiError && err.message ? err.message : fallback;
	}

	async function handleChangeRole(userId: string, newRole: string, select?: HTMLSelectElement) {
		const previous = members.find((m) => m.user_id === userId)?.role;
		// The select shows the person's choice before the server has agreed
		// to it; put the stored role back whenever the change does not land.
		const revert = () => {
			if (select && previous) select.value = previous;
		};
		// TASK-2190: demoting YOURSELF from owner takes away your own access to
		// members, collections and settings here, so it is confirmed first.
		// Captured at ENTRY, before any await (the confirmation below is one):
		// the only epoch that cannot be re-stamped by a concurrent load.
		const epochAtEntry = captureIdentity();
		const reqWs = wsSlug;
		if (userId === sessionUserId && previous === 'owner' && newRole !== 'owner') {
			const ok = await confirmDialog.request({
				title: 'Give up your owner role?',
				message: 'You will no longer be able to manage members, collections or settings in this workspace.',
				confirmLabel: 'Give up owner role',
				danger: true
			});
			if (!identityHeld(epochAtEntry) || reqWs !== wsSlug) return;
			if (!ok) {
				revert();
				return;
			}
		}
		try {
			await api.members.updateRole(reqWs, userId, newRole);
			if (!identityHeld(epochAtEntry) || wsSlug !== reqWs) return;
			members = members.map(m => m.user_id === userId ? { ...m, role: newRole } : m);
			toastStore.show('Role updated', 'success');
		} catch (err) {
			if (!identityHeld(epochAtEntry) || wsSlug !== reqWs) return;
			revert();
			toastStore.show(memberChangeFailure(err, 'Failed to update role'), 'error');
		}
	}

	let nonSystemCollections = $derived(collections.filter(c => !c.is_system));
	let systemCollections = $derived(collections.filter(c => c.is_system));

	function toggleAccessPanel(userId: string) {
		if (expandedAccessUserId === userId) {
			setAccessPanel(null);
			return;
		}
		loadAccessPanel(userId);
	}

	async function loadAccessPanel(userId: string) {
		// Captured at ENTRY, before any await: the only epoch that cannot be
		// re-stamped by a concurrent load.
		const epochAtEntry = captureIdentity();
		setAccessPanel(userId);
		const gen = accessPanelGen;
		const reqWs = wsSlug;
		accessLoading = true;
		accessLoadFailed = false;
		accessMode = 'all';
		accessCollectionIds = [];
		try {
			const data = await api.members.getMemberCollectionAccess(reqWs, userId);
			// A READ, and it still commits: this paints one member's access
			// rights into the panel. Under a changed identity that is the
			// previous session's answer rendered to whoever is signed in now;
			// under a changed panel it is one member's access shown, and then
			// saved, as another's (BUG-3698).
			if (!identityHeld(epochAtEntry) || !accessPanelHeld(gen, userId, reqWs)) return;
			accessMode = data.collection_access === 'specific' ? 'specific' : 'all';
			accessCollectionIds = data.collection_ids ?? [];
		} catch {
			if (!identityHeld(epochAtEntry) || !accessPanelHeld(gen, userId, reqWs)) return;
			accessLoadFailed = true;
		} finally {
			// Only the current panel's read may end its loading state: a stale
			// one clearing it would show the default 'all' form, with Save
			// enabled, while this member's access is still on its way.
			if (gen === accessPanelGen) accessLoading = false;
		}
	}

	function toggleAccessCollection(collId: string) {
		if (accessCollectionIds.includes(collId)) {
			accessCollectionIds = accessCollectionIds.filter(id => id !== collId);
		} else {
			accessCollectionIds = [...accessCollectionIds, collId];
		}
	}

	async function saveCollectionAccess() {
		if (!expandedAccessUserId || accessSaving || accessLoading || accessLoadFailed) return;
		// Captured at ENTRY, before any await: the only epoch that cannot be
		// re-stamped by a concurrent load.
		const epochAtEntry = captureIdentity();
		accessSaving = true;
		const userId = expandedAccessUserId;
		const gen = accessPanelGen;
		const reqWs = wsSlug;
		const prevMode = accessMode;
		const prevIds = [...accessCollectionIds];
		try {
			const result = await api.members.setMemberCollectionAccess(
				reqWs,
				userId,
				accessMode,
				accessMode === 'specific' ? accessCollectionIds : []
			);
			if (!identityHeld(epochAtEntry)) return;
			toastStore.show('Collection access updated', 'success');
			// The save landed for `userId` either way; the form is refreshed
			// only while that member's panel is still the one open.
			if (!accessPanelHeld(gen, userId, reqWs)) return;
			accessMode = result.collection_access === 'specific' ? 'specific' : 'all';
			accessCollectionIds = result.collection_ids ?? [];
		} catch {
			// The REVERT is a commit like any other, and a worse one to leave
			// unfenced: `prevMode` / `prevIds` were captured before the await,
			// under the PREVIOUS identity, so restoring them writes one
			// session's view of another member's access into the new session.
			if (!identityHeld(epochAtEntry)) return;
			toastStore.show('Failed to update collection access', 'error');
			// Reverting another member's panel to this one's values is the
			// BUG-3698 overwrite in its failure form.
			if (!accessPanelHeld(gen, userId, reqWs)) return;
			accessMode = prevMode;
			accessCollectionIds = prevIds;
		} finally {
			accessSaving = false;
		}
	}


	let confirmDelete = $state(false);
	let deleting = $state(false);
	let deleteInput = $state('');

	async function handleDeleteWorkspace() {
		if (deleteInput !== wsSlug) return;
		// Capture identity before any redirect — the Undo toast fires after
		// we've navigated away, so its callback must close over the deleted
		// workspace's slug/name/owner rather than the reactive page params
		// (which change once / loads).
		const deletedSlug = wsSlug;
		const deletedName = wsName;
		const owner = username;
		// CAPTURED AT DELETE TIME, which is this handler's entry, and used for
		// both halves — this handler's own continuation and the toast callback
		// it hands out. The callback outlives the PAGE,
		// so it cannot use `pageIdentityHeld` — that reads a variable whose page
		// may be gone, and re-stamped by a later load if it is not — and it
		// cannot use the page epoch for the same reason. It carries this value
		// with it, exactly as it carries slug/name/owner.
		const epochAtDelete = captureIdentity();
		deleting = true;
		try {
			await api.workspaces.delete(deletedSlug);
			if (!identityHeld(epochAtDelete)) return;
			// Longer duration + inline Undo so the user has time to reverse a
			// mistaken delete. The toast store is global, so this survives the
			// post-delete redirect to /. Undo restores the soft-deleted
			// workspace (still inside its 28-day purge window).
			toastStore.show(`Workspace "${deletedName}" deleted`, 'success', 12000, undefined, {
				label: 'Undo',
				onAction: () => {
					// CHECKED AT CLICK TIME, against the epoch captured at
					// delete time. This is the worst case in BUG-3006: the
					// toast survives the goto below, so without this a
					// different signed-in user can click A's Undo, restore A's
					// workspace if they happen to have rights there, and be
					// navigated to A's owner URL — and even when the server
					// refuses, they are shown the workspace's name.
					if (authStore.identityEpoch !== epochAtDelete) return;
					undoDeleteWorkspace(deletedSlug, deletedName, owner, epochAtDelete);
				}
			});
			goto('/');
		} catch {
			if (!identityHeld(epochAtDelete)) return;
			toastStore.show('Failed to delete workspace', 'error');
			deleting = false;
		}
	}

	/**
	 * `epochAtDelete` is REQUIRED and is captured by the caller, not here: this
	 * function runs when the Undo toast is clicked, which may be minutes after
	 * the delete and in a different page. Capturing at ITS entry would capture
	 * the clicker's identity and compare it with itself. An earlier version made
	 * the parameter optional "for a future non-toast caller", which is a default
	 * that silently disables the check for whoever forgets it.
	 */
	async function undoDeleteWorkspace(slug: string, name: string, owner: string, epochAtDelete: number) {
		// The click-time check in the toast's onAction is the gate; this is the
		// check AFTER the await, because the identity can move between the click
		// and the response.
		try {
			const restored = await api.workspaces.restore(slug);
			if (!identityHeld(epochAtDelete)) return;
			toastStore.show(`Workspace "${restored.name || name}" restored`, 'success');
			// Navigate back into the freshly restored workspace to confirm it.
			goto(`/${owner}/${restored.slug || slug}`);
		} catch {
			if (!identityHeld(epochAtDelete)) return;
			toastStore.show(`Failed to restore "${name}"`, 'error');
		}
	}

	let createdDate = $derived(
		workspaceStore.current?.created_at
			? new Date(workspaceStore.current.created_at).toLocaleDateString('en-US', {
					year: 'numeric',
					month: 'long',
					day: 'numeric'
				})
			: ''
	);

	let contextSummary = $derived.by(() => {
		const context = workspaceStore.current?.context;
		if (!context) return [] as { label: string; value: string }[];

		const summary: { label: string; value: string }[] = [];
		if (context.repositories?.length) summary.push({ label: 'Repositories', value: String(context.repositories.length) });
		if (context.commands) {
			const configured = Object.entries(context.commands).filter(([, value]) => Boolean(value)).length;
			if (configured) summary.push({ label: 'Commands', value: String(configured) });
		}
		if (context.stack?.languages?.length) summary.push({ label: 'Languages', value: context.stack.languages.join(', ') });
		if (context.deployment?.mode) summary.push({ label: 'Deployment', value: context.deployment.mode });
		if (context.assumptions?.length) summary.push({ label: 'Assumptions', value: String(context.assumptions.length) });
		return summary;
	});

	// The browser tab names this section (TASK-2261, audit C99). Pathname is
	// read so a reuse across workspaces re-sets it (see activity/+page.svelte).
	$effect(() => {
		page.url.pathname;
		titleStore.setPageTitle({ section: 'Settings', item: null });
	});
</script>

<div class="settings">
	{#if loading}
		<div class="loading">Loading settings...</div>
	{:else if workspaceStore.currentMembership?.support_view && ['apps', 'support-access', 'danger'].includes(requestedHash)}
		<p role="status">Support access does not cover this page.</p>
	{:else}
		<!-- TASK-2255 (C59): two controls both said "Settings" and went to
		     different places. This page is the workspace's; the account's own
		     settings are linked from here, and link back. -->
		<header class="settings-header">
			<h1>Workspace settings</h1>
			<p class="section-note">
				For this workspace and everyone in it. Your own profile, password and sign-in are in
				<a href="/settings/account">Account settings</a>.
			</p>
		</header>

		<!-- Partial-import banner (TASK-896). -->
		<PartialImportBanner
			slug={wsSlug}
			status={workspaceStore.current?.slug === wsSlug ? workspaceStore.current?.import_status : undefined}
			{isOwner}
			ondelete={() => switchTab('danger')}
		/>

		<!-- TASK-2238 (C108): the WAI-ARIA tabs pattern, completed. It declared
		     tablist/tab/aria-selected with no panel, no aria-controls and no arrow
		     keys, so a screen-reader user was promised arrow-key tabs that did
		     nothing. Now: one tabpanel the tabs control, a roving tabindex, and
		     Left/Right/Home/End move between tabs (automatic activation). -->
		<div class="tab-bar" role="tablist" aria-label="Workspace settings" tabindex="-1" onkeydown={handleTabKeydown}>
			{#each tabs as tab (tab.id)}
				<button
					class="tab"
					class:active={activeTab === tab.id}
					class:danger={tab.id === 'danger'}
					role="tab"
					id="settings-tab-{tab.id}"
					aria-selected={activeTab === tab.id}
					aria-controls="settings-tabpanel"
					tabindex={activeTab === tab.id ? 0 : -1}
					onclick={() => switchTab(tab.id)}
				>
					<span class="tab-icon">{tab.icon}</span>
					{tab.label}
				</button>
			{/each}
		</div>

		<div role="tabpanel" id="settings-tabpanel" aria-labelledby="settings-tab-{activeTab}" tabindex="0" class="settings-tabpanel">
		{#if activeTab === 'general'}
			<section class="section">
				<h2>Workspace</h2>
				<div class="card">
					<div class="field-row">
						<label for="ws-name">Name</label>
						<div class="inline-edit">
							<input
								id="ws-name"
								type="text"
								bind:value={wsName}
								oninput={() => (nameEdited = true)}
								readonly={!isOwner}
								onkeydown={(e) => isOwner && e.key === 'Enter' && saveName()}
							/>
							{#if isOwner}
								<Button variant="secondary" size="sm" onclick={saveName} disabled={savingName}>
									{savingName ? 'Saving...' : 'Save'}
								</Button>
								{#if nameStatus === 'saved'}
									<span class="status-saved">Saved</span>
								{:else if nameStatus === 'error'}
									<span class="status-error">Error</span>
								{/if}
							{/if}
						</div>
					</div>
					<div class="field-row">
						<span class="field-label">Slug</span>
						<span class="field-value mono">{wsSlug}</span>
					</div>
					{#if createdDate}
						<div class="field-row">
							<span class="field-label">Created</span>
							<span class="field-value">{createdDate}</span>
						</div>
					{/if}
					{#if canExport}
						<div class="field-row">
							<span class="field-label">Export bundle</span>
							<div class="export-controls">
								<div class="export-actions">
									<Button
										variant="secondary"
										size="sm"
										onclick={startExport}
										disabled={exportBusy}
										title="Includes items, comments, attachment blobs and, unless left out, version history. Re-importable via the Create Workspace dialog."
									>
										{exportBusy ? 'Preparing export…' : 'Download .tar.gz'}
									</Button>
									{#if exportBusy}
										<Button variant="secondary" size="sm" onclick={cancelExport}>Cancel</Button>
									{/if}
									<label class="export-option">
										<input
											type="checkbox"
											bind:checked={exportNoVersions}
											disabled={exportBusy}
											onchange={() => (exportError = null)}
										/>
										<span>Leave out version history</span>
									</label>
								</div>
								<p class="export-hint">Version history is usually the largest part of an export.</p>
								{#if exportError}
									<p class="export-error" role="alert">{exportError}</p>
								{/if}
							</div>
						</div>
						<!-- TASK-3612: the guided path for taking this bundle to Cloud. -->
						<MoveToCloudLink on="self-hosted" />
					{/if}
				</div>
			</section>
			<section class="section">
				<h2>Theme</h2>
				<p class="section-note">Saved in this browser only, for every workspace.</p>
				<div class="card">
					<div class="theme-row">
						<span>Appearance</span>
						<button class="theme-toggle" onclick={themeStore.toggle}>
							<span class="theme-option" class:active={theme === 'light'}>Light</span>
							<span class="theme-option" class:active={theme === 'dark'}>Dark</span>
						</button>
					</div>
				</div>
			</section>
			<section class="section">
				<h2>Workspace Context</h2>
				<p class="section-desc">Machine-readable metadata for repos, commands, stack, deployment, and agent-facing assumptions.</p>
				<div class="card context-card">
					{#if contextSummary.length > 0}
						<div class="context-summary">
							{#each contextSummary as entry (entry.label)}
								<Chip color="var(--accent-gray)">
									<span class="context-chip-label">{entry.label}</span>
									<span class="context-chip-value">{entry.value}</span>
								</Chip>
							{/each}
						</div>
					{/if}
					<label class="context-label" for="workspace-context">Context JSON</label>
					<textarea
						id="workspace-context"
						class="context-editor mono"
						bind:value={contextEditor}
						oninput={() => (contextEdited = true)}
						spellcheck="false"
						readonly={!isOwner}
						rows="18"
					></textarea>
					<p class="context-help">Use a JSON object with keys like <code>repositories</code>, <code>paths</code>, <code>commands</code>, <code>stack</code>, <code>deployment</code>, and <code>assumptions</code>.</p>
					{#if contextError}
						<p class="context-error">{contextError}</p>
					{/if}
					{#if isOwner}
						<div class="context-actions">
							<Button variant="primary" onclick={saveContext} disabled={savingContext}>
								{savingContext ? 'Saving...' : 'Save Context'}
							</Button>
							<Button variant="secondary" onclick={resetContextEditor} disabled={savingContext}>
								Reset
							</Button>
							<Button variant="secondary" onclick={clearContextEditor} disabled={savingContext}>
								Clear
							</Button>
							{#if contextStatus === 'saved'}
								<span class="status-saved">Saved</span>
							{:else if contextStatus === 'error' && !contextError}
								<span class="status-error">Error</span>
							{/if}
						</div>
					{/if}
				</div>
			</section>
		{:else if activeTab === 'members'}
			<section class="section">
				{#if membersLoading}
					<p class="empty-text">Loading members…</p>
				{:else if membersError}
					{@const failure = loadFailure('the members list', membersError)}
					<ContentError
						title={failure.title}
						detail={failure.detail}
						onRetry={failure.retryable ? retryMembers : undefined}
					/>
				{:else if members.length === 0}
					<p class="empty-text">No members yet.</p>
				{:else}
					<div class="members-list">
						{#each members as member (member.user_id)}
							<div class="member-card-wrapper">
								<div class="card member-row">
									<div class="member-info">
										<span class="member-avatar">{member.user_name.charAt(0).toUpperCase()}</span>
										<div class="member-details">
											<span class="member-name">{member.user_name}</span>
											<span class="member-email">{member.user_email}</span>
										</div>
										{#if expandedAccessUserId === member.user_id && !accessLoading && !accessLoadFailed}
											<Chip size="sm" color={accessMode === 'specific' ? 'var(--status-blue)' : 'var(--accent-gray)'}>
												{accessMode === 'all' ? 'All collections' : `${accessCollectionIds.length} collection${accessCollectionIds.length !== 1 ? 's' : ''}`}
											</Chip>
										{/if}
									</div>
									<div class="member-actions">
										{#if isOwner}
											<button
												class="btn btn-small btn-access"
												class:btn-access-active={expandedAccessUserId === member.user_id}
												onclick={() => toggleAccessPanel(member.user_id)}
											>
												Manage access
											</button>
											<select aria-label="Role for {member.user_name}"
												class="role-select"
												value={member.role}
												onchange={(e) => handleChangeRole(member.user_id, (e.target as HTMLSelectElement).value, e.target as HTMLSelectElement)}
											>
												<option value="owner">Owner</option>
												<option value="editor">Editor</option>
												<option value="viewer">Viewer</option>
											</select>
											<!-- TASK-2190: no Remove on your own row; the server refuses it. -->
											{#if member.user_id !== sessionUserId}
												<Button variant="danger" size="sm" onclick={() => handleRemoveMember(member.user_id, member.user_name)}>
													Remove
												</Button>
											{/if}
										{:else}
											<Chip color="var(--accent-gray)">{member.role}</Chip>
										{/if}
									</div>
								</div>
								{#if isOwner && expandedAccessUserId === member.user_id}
									<div class="access-panel">
										{#if accessLoading}
											<p class="access-loading">Loading collection access...</p>
										{:else if accessLoadFailed}
											<p class="access-loading" role="alert">Could not load this member's collection access.</p>
											<div class="access-actions">
												<Button variant="secondary" size="sm" onclick={() => loadAccessPanel(member.user_id)}>
													Try again
												</Button>
												<Button variant="secondary" size="sm" onclick={() => setAccessPanel(null)}>
													Cancel
												</Button>
											</div>
										{:else}
											<div class="access-mode-row">
												<label class="access-mode-label" for="access-mode-{member.user_id}">Collection visibility</label>
												<select
													id="access-mode-{member.user_id}"
													class="role-select"
													value={accessMode}
													onchange={(e) => { accessMode = (e.target as HTMLSelectElement).value as 'all' | 'specific'; }}
												>
													<option value="all">All collections</option>
													<option value="specific">Specific collections</option>
												</select>
											</div>
											{#if accessMode === 'specific'}
												<div class="access-coll-list">
													{#each nonSystemCollections as coll (coll.id)}
														<label class="access-coll-item">
															<input
																type="checkbox"
																checked={accessCollectionIds.includes(coll.id)}
																onchange={() => toggleAccessCollection(coll.id)}
															/>
															<span class="access-coll-icon">{coll.icon || '#'}</span>
															<span class="access-coll-name">{coll.name}</span>
														</label>
													{/each}
													{#each systemCollections as coll (coll.id)}
														<label class="access-coll-item access-coll-system">
															<input
																type="checkbox"
																checked={accessCollectionIds.includes(coll.id)}
																onchange={() => toggleAccessCollection(coll.id)}
															/>
															<span class="access-coll-icon">{coll.icon || '#'}</span>
															<span class="access-coll-name">{coll.name}</span>
															<Chip size="sm" color="var(--accent-gray)">system</Chip>
														</label>
													{/each}
													{#if systemCollections.length > 0}
														<p class="access-coll-hint">
															<!-- TASK-3376/3384: system collections are ordinary choices for a restricted member and start unchecked, like every other collection. -->
															Unchecked, {systemCollections.map((c) => c.name).join(' and ')} stay hidden from this member, and their agents won't load the workspace's conventions or playbooks.
														</p>
													{/if}
												</div>
											{/if}
											<div class="access-actions">
												<Button variant="primary" size="sm" onclick={saveCollectionAccess} disabled={accessSaving}>
													{accessSaving ? 'Saving...' : 'Save'}
												</Button>
												<Button variant="secondary" size="sm" onclick={() => setAccessPanel(null)}>
													Cancel
												</Button>
											</div>
										{/if}
									</div>
								{/if}
							</div>
						{/each}
					</div>
				{/if}

				{#if workspaceApps.length > 0}
					<!-- SPEC-6 U9c: installed apps act as their own principals.
					     They are listed apart from people and are not seats
					     (SPEC-6 §11 Q2). -->
					<div class="invitations-section apps-section" data-testid="members-apps">
						<h3>Apps</h3>
						<p class="apps-note">
							Installed apps act as their own member. They are not seats.
							{#if isOwner}<a href="#apps" onclick={(e) => { e.preventDefault(); switchTab('apps'); }}>Manage apps</a>{/if}
						</p>
						{#each workspaceApps as app (app.id)}
							<div class="app-row">
								<bdi class="app-name">{app.app_name || app.display_name}</bdi>
								<Chip size="sm" color="var(--accent-gray)">{app.role}</Chip>
							</div>
						{/each}
					</div>
				{/if}

				{#if invitations.length > 0}
					<div class="invitations-section">
						<h3>Pending Invitations</h3>
						{#each invitations as inv (inv.id)}
							<div class="card invitation-row">
								<span class="inv-email">{inv.email}</span>
								<Chip color="var(--accent-gray)">{inv.role}</Chip>
								{#if inv.join_url || inv.code}
									<button class="btn btn-small copy-link-btn" onclick={async () => { if (!pageIdentityHeld()) return; const reqWs = wsSlug; const url = inv.join_url || `${window.location.origin}/join/${inv.code}`; const ok = await copyToClipboard(url); if (!pageIdentityHeld() || wsSlug !== reqWs) return; toastStore.show(ok ? 'Link copied' : 'Couldn’t copy the invitation link.', ok ? 'success' : 'error'); }}>
										Copy invite link
									</button>
								{:else}
									<span class="inv-pending-label">Pending acceptance</span>
								{/if}
								{#if isOwner}
									<Button variant="danger" size="sm" onclick={() => handleCancelInvitation(inv.id, inv.email)}>
										Cancel
									</Button>
								{/if}
							</div>
						{/each}
					</div>
				{/if}

				{#if isOwner}
					<div class="invite-form card">
						<h3>Invite Member</h3>
						<div class="invite-row">
							<input aria-label="Email address to invite"
								type="email"
								placeholder="Email address"
								bind:value={inviteEmail}
								onkeydown={(e) => e.key === 'Enter' && handleInvite()}
								disabled={inviting}
							/>
							<select aria-label="Role for the invitee" class="role-select" bind:value={inviteRole}>
								<option value="editor">Editor</option>
								<option value="viewer">Viewer</option>
								<option value="owner">Owner</option>
							</select>
							<Button variant="primary" size="sm" onclick={handleInvite} disabled={inviting || !inviteEmail.trim()}>
								{inviting ? 'Inviting...' : 'Invite'}
							</Button>
						</div>
						<!-- TASK-3601: a member-limit refusal shows here, where the invite was blocked. -->
						<PlanLimitPrompt scope="invite" />
						<!-- TASK-2255 (C60): the roles were never explained, and a wrong
						     guess is an access-control mistake. -->
						<ul class="role-legend">
							<li><strong>Owner</strong>: everything, including members, settings and deleting the workspace.</li>
							<li><strong>Editor</strong>: creates and edits items.</li>
							<li><strong>Viewer</strong>: reads only.</li>
						</ul>
						<!-- Mounted before any result exists: a live region created together with its text is often not announced. -->
						<div class="invite-live" role="status" aria-live="polite">
							{#if inviteResult}
								<p class="invite-result" class:invite-success={inviteResult.type === 'success'} class:invite-error={inviteResult.type === 'error'}>
									{inviteResult.message}
								</p>
							{/if}
						</div>
						{#if createdInvite}
							<div class="invite-row created-invite">
								<input
									type="text"
									aria-label="Invitation link"
									readonly
									value={createdInvite.url}
									onfocus={(event) => event.currentTarget.select()}
								/>
								<Button size="sm" onclick={handleCopyInvitation}>Copy invitation link</Button>
							</div>
						{/if}
					</div>
				{/if}
			</section>
			{#if isOwner && pageIdentityHeld()}
				{#key wsSlug + ':' + authStore.identityEpoch}
					<SupportAccessSettings slug={wsSlug} name={workspaceStore.current?.name ?? wsName}
						targeted={requestedHash === 'support-access'} />
				{/key}
			{/if}
		{:else if activeTab === 'collections'}
			<section class="section">
				{#if collectionsLoading}
					<p class="empty-text">Loading collections…</p>
				{:else if collectionsError}
					{@const failure = loadFailure('collections', collectionsError)}
					<ContentError
						title={failure.title}
						detail={failure.detail}
						onRetry={failure.retryable ? retryCollections : undefined}
					/>
				{:else if collections.length === 0}
					<p class="empty-text">No collections yet.</p>
				{:else}
					<div class="coll-list">
						{#each collections as coll (coll.id)}
							{@const schema = parseSchema(coll)}
							{#snippet collCardBody()}
								<div class="coll-header">
									<span class="coll-icon">{coll.icon || '#'}</span>
									<span class="coll-name">{coll.name}</span>
									<span class="coll-slug mono">/{coll.slug}</span>
									<span class="coll-count">{coll.item_count ?? 0} items</span>
									{#if coll.is_default}
										<Chip size="sm" color="var(--status-blue)">default</Chip>
									{/if}
									{#if isOwner}
										<span class="edit-hint">Edit</span>
									{/if}
								</div>
								{#if schema.fields.length > 0}
									<div class="field-tags">
										{#each schema.fields as field (field.key)}
											<Chip size="sm" color="var(--accent-gray)"><span class="field-tag">{field.key}: {field.type}</span></Chip>
										{/each}
									</div>
								{/if}
							{/snippet}
							<!-- Owner-only: card opens the edit modal. Non-owners see
							     the same card content but as a non-interactive div
							     (server requires owner role for collection update/delete
							     — handlers_collections.go:113, :164). -->
							{#if isOwner}
								<button class="card coll-card coll-card-btn" onclick={() => (editingCollection = coll)}>
									{@render collCardBody()}
								</button>
							{:else}
								<div class="card coll-card">
									{@render collCardBody()}
								</div>
							{/if}
						{/each}
					</div>
				{/if}
				<!-- Server requires owner role for collection create
				     (handlers_collections.go:48). UI matches. -->
				{#if isOwner}
					<button class="btn btn-create" onclick={() => (showCreateModal = true)}>
						+ Create Collection
					</button>
					<CreateCollectionModal
						open={showCreateModal}
						{wsSlug}
						oncreated={handleCollectionCreated}
						onclose={() => (showCreateModal = false)}
					/>
				{/if}
				{#if isOwner}
					<ArchivedCollections
						{wsSlug}
						refreshKey={collections.map((c) => c.id).join(',')}
						onrestored={() => void refreshCollections(wsSlug)}
					/>
				{/if}
				{#if editingCollection && isOwner}
					<EditCollectionModal
						open={true}
						collection={editingCollection}
						{wsSlug}
						onupdated={handleCollectionUpdated}
						onclose={() => (editingCollection = null)}
					/>
				{/if}
			</section>
		{:else if activeTab === 'storage'}
			<section class="section">
				<StorageTab
					{wsSlug}
					{collections}
					readOnly={!!workspaceStore.currentMembership?.support_view}
					initialItemId={attachmentItemId}
					onClearScope={clearAttachmentItem}
				/>
			</section>
		{:else if activeTab === 'apps'}
			<section class="section">
				{#key `${wsSlug}:${authStore.identityEpoch}`}
					<AppsTab {wsSlug} />
				{/key}
			</section>
			<!-- TASK-2255 (C109): plans sell a webhook quota, and the web UI has no
			     webhook screen; say where they are managed. -->
			<section class="section">
				<h2>Webhooks</h2>
				<p class="section-note">
					Webhooks are managed from the command line (<code>pad webhook list</code>,
					<code>create</code>, <code>delete</code>, <code>test</code>) or the REST API, not from this page.
				</p>
			</section>
		{:else if activeTab === 'danger'}
			<section class="section">
				<div class="danger-banner">
					<p>These actions are destructive and cannot be easily reversed.</p>
				</div>
				<div class="card danger-card">
					{#if !confirmDelete}
						<div class="danger-row">
							<div class="danger-info">
								<strong>Delete this workspace</strong>
								<p>This immediately hides the workspace and everything in it — collections, items, documents, and attachments — and permanently deletes it 28 days later. You can restore it any time within those 28 days — from the Undo prompt right after deleting, the workspace switcher's Recently deleted section, or the Deleted workspaces page.</p>
							</div>
							<Button variant="danger" onclick={() => confirmDelete = true}>
								Delete workspace
							</Button>
						</div>
					{:else}
						<div class="danger-confirm">
							<p class="danger-warning">This will delete <strong>{wsName}</strong> and all its contents. It becomes inaccessible immediately and is permanently erased after 28 days. To confirm, type the workspace slug below:</p>
							<div class="danger-input-row">
								<code class="slug-hint">{wsSlug}</code>
								<input aria-label="Workspace slug, to confirm deletion"
									type="text"
									class="danger-input"
									bind:value={deleteInput}
									placeholder="Type workspace slug to confirm"
									onkeydown={(e) => e.key === 'Enter' && handleDeleteWorkspace()}
								/>
							</div>
							<div class="danger-actions">
								<Button variant="danger" onclick={handleDeleteWorkspace} disabled={deleteInput !== wsSlug || deleting}>
									{deleting ? 'Deleting...' : 'Delete this workspace'}
								</Button>
								<Button variant="secondary" onclick={() => { confirmDelete = false; deleteInput = ''; }}>Cancel</Button>
							</div>
						</div>
					{/if}
				</div>
			</section>
		{/if}
		</div>
	{/if}
</div>

<style>
	.settings { max-width: var(--content-max-width); margin: 0 auto; padding: var(--space-8) var(--space-6); }
	.loading { text-align: center; padding-top: 20vh; color: var(--text-muted); }
	.settings-header { margin-bottom: var(--space-4); }
	/* The tabpanel takes focus from Tab after the tab list (TASK-2238); the
	   ring is the browser's, shown only for keyboard focus. */
	.settings-tabpanel:focus:not(:focus-visible) { outline: none; }
	.settings-header h1 { font-size: 1.6em; }
	.section-note { font-size: 0.85em; color: var(--text-secondary); margin: var(--space-1) 0 var(--space-2); }
	/* A link inside running text must not rely on colour alone (axe link-in-text-block). */
	.section-note a { text-decoration: underline; }
	.role-legend { list-style: none; padding: 0; margin: var(--space-2) 0 0; font-size: 0.82em; color: var(--text-secondary); }
	.role-legend li + li { margin-top: 2px; }
	/* ── Tab bar ──── */
	/* C82 (TASK-2245): the five owner tabs are 562px intrinsic while the bar's
	   box is viewport minus the page's 48px of padding, so below ~610px the row
	   overflowed — and with the scrollbar hidden it overflowed INVISIBLY. Measured
	   at 390x844 before the fix: Storage 9.3% visible, Danger Zone 0%, i.e. workspace
	   export and deletion reachable only by a swipe nothing advertised. Wrapping is
	   what makes every label legible at once; a scrolling row that opens at
	   scrollLeft=0 leaves the later tabs clipped in the initial view, which is the
	   view the user is given.
	   Deliberately NOT inside a media query: flex-wrap is inert when the row fits, and
	   that is measured, not assumed — the trail carries the counterfactual at eight
	   widths, where 640/768/1024/1280 stay one row at 34px, identical to the scrolling
	   version, and only 320-430 wrap. */
	.tab-bar {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-1);
		border-bottom: 1px solid var(--border);
		margin-bottom: var(--space-6);
	}
	.tab {
		padding: var(--space-2) var(--space-4);
		font-size: 0.9em;
		color: var(--text-secondary);
		cursor: pointer;
		border: none;
		background: none;
		border-bottom: 2px solid transparent;
		white-space: nowrap;
		transition: color 0.15s, border-color 0.15s;
		display: flex;
		align-items: center;
		gap: var(--space-2);
	}
	.tab:hover { color: var(--text-primary); }
	.tab.active {
		color: var(--text-primary);
		border-bottom-color: var(--accent-blue);
		font-weight: 500;
	}
	.tab-icon { font-size: 0.9em; }
	.tab.danger { color: var(--text-muted); }
	.tab.danger:hover { color: var(--accent-red); }
	.tab.danger.active { color: var(--accent-red); border-bottom-color: var(--accent-red); }
	/* ── Sections ──── */
	.section { margin-bottom: var(--space-8); }
	.apps-note { margin: 0 0 var(--space-2); font-size: 0.85em; color: var(--text-secondary); }
	.app-row { display: flex; align-items: center; gap: var(--space-2); padding: var(--space-1) 0; flex-wrap: wrap; }
	.app-name { font-size: 0.9em; overflow-wrap: anywhere; }
	.section h2 { font-size: 1.1em; color: var(--text-secondary); margin-bottom: var(--space-4); }
	.card { background: var(--bg-secondary); border: 1px solid var(--border); border-radius: var(--radius); padding: var(--space-4); }
	.card + .card { margin-top: var(--space-3); }
	.field-row { display: flex; align-items: center; gap: var(--space-3); padding: var(--space-2) 0; flex-wrap: wrap; }
	.field-row + .field-row { border-top: 1px solid var(--border-subtle); }
	.field-row label, .field-label { width: 80px; font-size: 0.85em; color: var(--text-secondary); flex-shrink: 0; }
	.field-value { font-size: 0.9em; }
	.mono { font-family: var(--font-mono); font-size: 0.85em; }
	.inline-edit { display: flex; align-items: center; gap: var(--space-2); flex: 1; min-width: 0; flex-wrap: wrap; }
	.inline-edit input { flex: 1; min-width: 120px; max-width: 300px; }
	.status-saved { font-size: 0.8em; color: var(--accent-green); }
	.status-error { font-size: 0.8em; color: var(--accent-orange); }
	.export-controls { display: flex; flex-direction: column; gap: var(--space-1); flex: 1; min-width: 0; }
	.export-actions { display: flex; align-items: center; gap: var(--space-3); flex-wrap: wrap; }
	.field-row label.export-option { width: auto; display: inline-flex; align-items: center; gap: var(--space-2); color: var(--text-primary); cursor: pointer; flex-shrink: 1; }
	.export-option input[type="checkbox"] { margin: 0; cursor: pointer; }
	.export-option input[type="checkbox"]:disabled { cursor: default; }
	.export-hint { margin: 0; font-size: 0.8em; color: var(--text-muted); }
	.export-error { margin: 0; font-size: 0.82em; color: var(--accent-red); overflow-wrap: anywhere; }
	/* .btn/.btn-small retained for the remaining non-migrated controls:
	   .btn-access (stateful toggle), .copy-link-btn (accent-outline), and
	   .btn-create (dashed). */
	.btn { padding: var(--space-2) var(--space-4); background: var(--bg-tertiary); border: 1px solid var(--border); border-radius: var(--radius); font-size: 0.85em; cursor: pointer; color: var(--text-primary); }
	.btn:hover { background: var(--bg-hover); }
	.btn-small { padding: var(--space-1) var(--space-3); font-size: 0.8em; }
	.btn-create { margin-top: var(--space-3); width: 100%; padding: var(--space-3); background: var(--bg-secondary); border: 1px dashed var(--border); border-radius: var(--radius); color: var(--text-secondary); font-size: 0.85em; cursor: pointer; }
	.btn-create:hover { border-color: var(--accent-blue); color: var(--accent-blue); }
	.coll-list { display: flex; flex-direction: column; gap: var(--space-3); }
	.coll-card { padding: var(--space-3) var(--space-4); }
	.coll-header { display: flex; align-items: center; gap: var(--space-2); flex-wrap: wrap; }
	.coll-icon { font-size: 1.1em; }
	.coll-name { font-weight: 600; font-size: 0.95em; }
	.coll-slug { color: var(--text-muted); font-size: 0.8em; }
	.coll-card-btn { cursor: pointer; text-align: left; width: 100%; transition: border-color 0.15s; }
	.coll-card-btn:hover { border-color: var(--accent-blue); }
	.edit-hint { font-size: 0.75em; color: var(--text-muted); opacity: 0; transition: opacity 0.15s; }
	.coll-card-btn:hover .edit-hint { opacity: 1; color: var(--accent-blue); }
	.coll-count { margin-left: auto; font-size: 0.8em; color: var(--text-muted); }
	.field-tags { display: flex; flex-wrap: wrap; gap: var(--space-1); margin-top: var(--space-2); }
	.field-tag { font-family: var(--font-mono); }
	.empty-text { color: var(--text-muted); font-size: 0.9em; }
	.theme-row { display: flex; align-items: center; justify-content: space-between; font-size: 0.9em; }
	.theme-toggle { display: flex; background: var(--bg-tertiary); border: 1px solid var(--border); border-radius: var(--radius); overflow: hidden; cursor: pointer; }
	.theme-option { padding: var(--space-1) var(--space-4); font-size: 0.85em; transition: background 0.15s, color 0.15s; }
	.theme-option.active { background: var(--accent-blue); color: #fff; }
	.context-card { display: flex; flex-direction: column; gap: var(--space-3); }
	.context-summary { display: flex; flex-wrap: wrap; gap: var(--space-2); }
	.context-chip-label { color: var(--text-muted); }
	.context-chip-value { color: var(--text-primary); font-weight: 600; }
	.context-label { font-size: 0.82em; color: var(--text-secondary); }
	.context-editor { width: 100%; min-height: 320px; resize: vertical; padding: var(--space-3); background: var(--bg-tertiary); border: 1px solid var(--border); border-radius: var(--radius); color: var(--text-primary); line-height: 1.5; }
	.context-editor:focus { border-color: var(--accent-blue); }
	.context-help { margin: 0; font-size: 0.8em; color: var(--text-muted); }
	.context-help code { font-family: var(--font-mono); font-size: 0.95em; }
	.context-error { margin: 0; font-size: 0.82em; color: var(--accent-red); }
	.context-actions { display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-2); }
	/* ── Members ──── */
	.members-list { display: flex; flex-direction: column; }
	.member-row { display: flex; align-items: center; justify-content: space-between; padding: var(--space-3) var(--space-4); gap: var(--space-3); }
	.member-info { display: flex; align-items: center; gap: var(--space-3); min-width: 0; }
	/* An owner's controls move under the name when the row has no room for both (BUG-5501). */
	.member-row:has(.btn-access) { flex-wrap: wrap; }
	.member-row:has(.btn-access) .member-info { flex: 1 1 260px; }
	.member-avatar { width: 32px; height: 32px; border-radius: 50%; background: var(--accent-blue); color: #fff; display: flex; align-items: center; justify-content: center; font-weight: 600; font-size: 0.85em; flex-shrink: 0; }
	.member-details { display: flex; flex-direction: column; min-width: 0; }
	.member-name { font-weight: 500; font-size: 0.9em; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
	.member-email { font-size: 0.8em; color: var(--text-muted); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
	.member-actions { display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-2); flex-shrink: 0; max-width: 100%; }
	.role-select { background: var(--bg-tertiary); border: 1px solid var(--border); border-radius: var(--radius-sm); padding: var(--space-1) var(--space-2); font-size: 0.8em; color: var(--text-primary); cursor: pointer; }
	/* ── Collection Access ──── */
	.member-card-wrapper { display: flex; flex-direction: column; }
	.member-card-wrapper + .member-card-wrapper { margin-top: var(--space-3); }
	.member-card-wrapper .card.member-row { border-radius: var(--radius); }
	.member-card-wrapper:has(.access-panel) .card.member-row { border-bottom-left-radius: 0; border-bottom-right-radius: 0; border-bottom-color: transparent; }
	.btn-access { color: var(--accent-blue); border-color: var(--accent-blue); background: none; }
	.btn-access:hover { background: color-mix(in srgb, var(--accent-blue) 10%, transparent); }
	.btn-access-active { background: color-mix(in srgb, var(--accent-blue) 15%, transparent); }
	.access-panel { background: color-mix(in srgb, var(--bg-secondary) 80%, var(--bg-tertiary)); border: 1px solid var(--border); border-top: none; border-bottom-left-radius: var(--radius); border-bottom-right-radius: var(--radius); padding: var(--space-4); display: flex; flex-direction: column; gap: var(--space-3); }
	.access-loading { font-size: 0.85em; color: var(--text-muted); margin: 0; }
	.access-mode-row { display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-2) var(--space-3); }
	.access-mode-label { font-size: 0.85em; color: var(--text-secondary); white-space: nowrap; }
	.access-coll-list { display: flex; flex-direction: column; gap: var(--space-1); max-height: 240px; overflow-y: auto; padding: var(--space-2); background: var(--bg-tertiary); border: 1px solid var(--border-subtle); border-radius: var(--radius); }
	.access-coll-item { display: flex; align-items: center; gap: var(--space-2); padding: var(--space-1) var(--space-2); border-radius: var(--radius-sm); cursor: pointer; font-size: 0.85em; }
	.access-coll-item:hover { background: var(--bg-hover); }
	.access-coll-item input[type="checkbox"] { margin: 0; cursor: pointer; }
	.access-coll-icon { font-size: 0.95em; }
	.access-coll-name { flex: 1; }
	.access-coll-hint { margin: var(--space-1) var(--space-2) 0; font-size: 0.8em; color: var(--text-muted); }
	.access-actions { display: flex; align-items: center; gap: var(--space-2); }
	.invitations-section { margin-top: var(--space-4); }
	.invitations-section h3 { font-size: 0.9em; color: var(--text-muted); margin-bottom: var(--space-2); }
	.invitation-row { display: flex; align-items: center; gap: var(--space-3); padding: var(--space-2) var(--space-4); font-size: 0.85em; }
	.inv-email { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; }
	.copy-link-btn { color: var(--accent-blue); border-color: var(--accent-blue); background: none; }
	.copy-link-btn:hover { background: color-mix(in srgb, var(--accent-blue) 15%, transparent); }
	.inv-pending-label { font-size: 0.8em; color: var(--text-muted); font-style: italic; }
	.invite-form { margin-top: var(--space-4); }
	.invite-form h3 { font-size: 0.9em; color: var(--text-secondary); margin-bottom: var(--space-3); }
	.invite-row { display: flex; gap: var(--space-2); align-items: center; flex-wrap: wrap; }
	.invite-row input { flex: 1; min-width: 180px; max-width: 300px; }
	.created-invite { margin-top: var(--space-2); }
	.invite-result { font-size: 0.82em; margin-top: var(--space-2); }
	.invite-success { color: var(--accent-green); }
	.invite-error { color: var(--accent-red); }
	/* ── Danger Zone ──── */
	.danger-banner { background: color-mix(in srgb, var(--accent-red) 8%, var(--bg-secondary)); border: 1px solid color-mix(in srgb, var(--accent-red) 25%, var(--border)); border-radius: var(--radius); padding: var(--space-3) var(--space-4); margin-bottom: var(--space-4); }
	.danger-banner p { font-size: 0.88em; color: var(--accent-red); margin: 0; }
	.danger-card { border-color: color-mix(in srgb, var(--accent-red) 30%, var(--border)); }
	.danger-row { display: flex; align-items: center; justify-content: space-between; gap: var(--space-4); }
	.danger-info { flex: 1; }
	.danger-info strong { font-size: 0.9em; }
	.danger-info p { font-size: 0.8em; color: var(--text-muted); margin: var(--space-1) 0 0; }
	.danger-confirm { display: flex; flex-direction: column; gap: var(--space-3); }
	.danger-warning { font-size: 0.88em; color: var(--text-primary); margin: 0; }
	.danger-warning strong { color: var(--accent-red); }
	.danger-input-row { display: flex; align-items: center; gap: var(--space-2); flex-wrap: wrap; }
	.slug-hint { font-size: 0.82em; padding: var(--space-1) var(--space-2); background: var(--bg-tertiary); border-radius: var(--radius-sm); color: var(--text-muted); font-family: var(--font-mono); }
	.danger-input { flex: 1; min-width: 180px; max-width: 300px; padding: var(--space-2); font-size: 0.88em; background: var(--bg-tertiary); border: 1px solid var(--border); border-radius: var(--radius); color: var(--text-primary); font-family: var(--font-mono); }
	.danger-input:focus { border-color: var(--accent-red); }
	/* The global focus ring (app.css, TASK-2262) in this field's own red (TASK-3461). */
	.danger-input:focus-visible { outline-color: var(--accent-red); }
	.danger-actions { display: flex; gap: var(--space-2); }
	.section-desc { font-size: 0.85em; color: var(--text-muted); margin-bottom: var(--space-3); }
</style>
