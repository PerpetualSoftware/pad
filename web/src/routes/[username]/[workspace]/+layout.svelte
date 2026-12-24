<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { createKeyedCoalescer, CoalescerCancelled } from '#lib/utils/keyedCoalescer.ts';
	import { onMount, onDestroy, untrack } from 'svelte';
	import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
	import { tabsStore } from '#lib/stores/tabs.svelte.ts';
	import { lastWorkspace } from '#lib/stores/lastWorkspace.svelte.ts';
	import { collectionStore } from '#lib/stores/collections.svelte.ts';
	import { editorStore } from '#lib/stores/editor.svelte.ts';
	import { sseService } from '#lib/services/sse.svelte.ts';
	import { syncService } from '#lib/services/sync.svelte.ts';
	import { reloadFailedOnRecovery } from '#lib/services/connectivity.svelte.ts';
	import { api } from '#lib/api/client.ts';
	import { toastStore, quietExternalToasts } from '#lib/stores/toast.svelte.ts';
	import { createdToast, foldCreated } from '#lib/items/createdToast.ts';
	import { starredStore } from '#lib/stores/starred.svelte.ts';
	import { localIndex } from '#lib/stores/localIndex.svelte.ts';
	import { titleStore } from '#lib/stores/title.svelte.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { registerWorkspaceTools, type WebMcpHandle } from '#lib/webmcp/register.ts';
	import { paneOverlay } from '#lib/stores/paneOverlay.svelte.ts';
	import { coveredPage } from '#lib/stores/coveredPage.svelte.ts';
	import ConnectBanner from '#lib/components/ConnectBanner.svelte';
	import OpenInAppBanner from '#lib/components/OpenInAppBanner.svelte';
	import SupportAccessBanner from '#lib/components/SupportAccessBanner.svelte';
	import VerifyEmailBanner from '#lib/components/VerifyEmailBanner.svelte';
	import BottomNav from '#lib/components/layout/BottomNav.svelte';
	import MobileContextBar from '#lib/components/layout/MobileContextBar.svelte';

	let { children } = $props();

	let wsSlug = $derived(page.params.workspace ?? '');
	let username = $derived(page.params.username ?? '');
	let unsubscribeSSE: (() => void) | null = null;
	let unsubscribeSync: (() => void) | null = null;
	let webmcpTeardown: WebMcpHandle | null = null;
	let webmcpToken = 0;

	onMount(() => {
		// Initialize the sync coordinator (sets up visibilitychange listener once)
		syncService.init();

		// Listen for sync results to refresh collection metadata, and to DRIVE
		// THE WORKSPACE RECONCILE (TASK-2921 / IDEA-2901).
		//
		// The reconcile used to be driven from the collection route, so a
		// `sync_required` arriving while the user sat on item detail, the graph,
		// the copy dialog or any other workspace route reached nothing — the
		// index was still live and still being READ (ItemPicker reads it from
		// the copy dialog, which is not a collection route) with nothing
		// reconciling it. This layout is mounted for every route under
		// `[username]/[workspace]` and it is where the signal source itself
		// lives — `syncService.init()` and `connectSSE()` below, `disconnect()`
		// in onDestroy — so it is the owner whose lifetime actually matches the
		// signal's. A store-owned subscription would have outlived its source.
		unsubscribeSync = syncService.onSync(async (result) => {
			// The workspace this result was SYNCED FOR, off the result itself.
			// Capturing `wsSlug` at callback entry — which is
			// what an earlier fix did — is not enough: it names the workspace the
			// user is on when the result is DELIVERED, and a sync issued for A
			// and delivered after a switch to B reads as B's from both ends.
			// Only the service knows, so the service now stamps it.
			const ws = result.workspace;
			if (!ws) return;
			// Nothing to do for a workspace this layout is not showing. The
			// reconcile is still safe to skip: whichever layout instance IS
			// showing that workspace has its own subscription.
			if (ws !== wsSlug) return;
			// RECOVERY, on EVERY result type and gated on the CONDITION rather
			// than on the signal (TASK-2200). A cold load during a server
			// outage leaves workspace identity and the collection list missing
			// with nothing to retry either: the root layout attempts `loadAll`
			// once per auth resolution, and `setCurrent` / `loadCollections`
			// run once from an effect keyed on a slug that does not change. The
			// board could then recover — its own Retry, and the items cache —
			// inside a shell with no navigation, because the sidebar builds its
			// links from `workspaceStore.current` and the collection list.
			//
			// Not gated on `full_refresh`, and that is the measured part: when
			// the server comes back, `/changes` usually SUCCEEDS with nothing to
			// report, so the result is `caught_up`. The type meaning "nothing
			// was missed" is exactly the one that arrives when everything was,
			// whenever the cursor was seeded before the outage (a never-seeded
			// tab answers full_refresh since BUG-3207; this handles both). Both
			// calls below are no-ops when nothing is missing.
			try {
				await workspaceStore.recoverIfMissing(ws);
			} catch {
				// Still unreachable. The next sync result asks again; throwing
				// out of a subscriber would take the other subscribers with it.
			}
			// ONE collection call, and WHICH one is the caller's intent.
			// Two reasons to want the list, and they are not
			// the same request:
			//
			//   - the server says the list CHANGED, so a fetch issued before
			//     that change cannot answer it — `loadCollections`, always a
			//     real request;
			//   - we simply do not HAVE this workspace's list, which a request
			//     already in flight answers perfectly — `ensureCollections`,
			//     which joins it instead of issuing a second one.
			//
			// Asking them as two separate `if`s fired two requests whenever both
			// were true, and the recovery arm alone still raced the
			// workspace effect's own in-flight load. The store owns
			// the join because only the store can see what is in flight.
			const collectionsChanged =
				result.type === 'full_refresh' ||
				(result.type === 'incremental' && result.changes.collections_changed);
			const collectionWork = collectionsChanged
				? collectionStore.loadCollections(ws)
				: collectionStore.ensureCollections(ws);
			collectionWork.catch(() => {
				// Same posture as the identity recovery above: the next sync
				// result asks again, and throwing out of a subscriber would take
				// the other subscribers with it.
			});
			// Always reconcile, even for `caught_up` — SSE delivers events, not
			// delta data, and a previous failure won't recover without a fresh
			// attempt. The localIndex cursor is independent of
			// syncService.lastSyncTime and per-row seq guards make repeated
			// calls idempotent.
			// The server time this reload vouches for, taken BEFORE its reads so
			// a change committed during them is re-delivered rather than skipped
			// (BUG-3207). Only a full_refresh advances the cursor below.
			const syncStamp = result.type === 'full_refresh' ? await syncService.stamp() : null;
			let caughtUp = false;
			try {
				caughtUp = await localIndex.reconcile(ws);
			} catch {
				// 401/403 purge and the error banner are handled where the cache
				// state is read — `bootstrapState` and `pendingResyncFor`. There
				// is nothing route-specific to do here, and throwing out of a
				// subscriber would take the other subscribers with it.
			}
			// `markSynced` advances syncService's OWN cursor and is workspace-
			// level, so it moves here with the outcome it depends on. Only on a
			// clean catch-up: a failed reconcile leaves the cursor where it is
			// so the next tab-resume retries.
			// `markSynced` advances a SHARED, workspace-agnostic cursor, so it
			// must not be advanced on the strength of a result for a workspace
			// the user has since left — the reconcile that vouched for it was
			// about a different cache.
			// This is the ONLY full_refresh cursor writer: a single item's reload
			// cannot vouch for the workspace (BUG-3207).
			if (caughtUp && result.type === 'full_refresh' && wsSlug === ws) {
				syncService.markSynced(syncStamp);
			}
		});

		connectSSE();
	});

	onDestroy(() => {
		unsubscribeSSE?.();
		unsubscribeSync?.();
		sseService.disconnect();
		titleStore.clearPageTitle();
		webmcpToken++;        // invalidate any in-flight registration
		webmcpTeardown?.();
		webmcpTeardown = null;
	});

	// A role read that failed in an outage hides the owner controls, and no sync
	// result reliably follows a server restart, so ask again on recovery.
	onDestroy(reloadFailedOnRecovery({
		key: () => (wsSlug ? `${authStore.userId}\n${wsSlug}` : ''),
		loading: () => !workspaceStore.membershipKnown,
		failed: () => workspaceStore.membershipReadFailed(wsSlug),
		load: () => selectWorkspace(wsSlug, username),
	}));

	// These two effects are split on purpose:
	//
	// 1. Workspace-name sync: runs whenever `workspaceStore.current` resolves
	//    or changes. It only touches `workspace` — if it also cleared
	//    section/item, an async workspace-name arrival AFTER a leaf page had
	//    set its section/item would wipe that context.
	//
	// 2. Route-change clear: depends only on `page.url.pathname`, so it runs
	//    exactly once per SPA navigation and clears section/item. Leaf pages
	//    wired to the title store (workspace home, collection list, item
	//    detail, activity) re-set their parts in child `$effect`s that run
	//    after this one — Svelte 5 guarantees parent effects run before
	//    child effects. Unwired routes (settings, roles, etc.) inherit the
	//    cleared state and fall back to `{Workspace} · Pad`.
	$effect(() => {
		titleStore.setPageTitle({ workspace: workspaceStore.current?.name ?? null });
	});
	// THE ROUTE-CHANGE CLEAR IS GONE (TASK-2245). It used to live here as an
	// `$effect` reading `page.url.pathname`, and it was a race this layout could
	// lose three ways: it fired on SEARCH-only changes (pane open/close, view
	// switch) because reading `page.url.pathname` tracks the whole reactive
	// `page.url`; as an effect it could run AFTER the leaf's effect, since the
	// parent-before-child guarantee covers mount order and not re-runs; and as a
	// `beforeNavigate` hook it fired for navigations this app then CANCELLED —
	// `[collection]/+page.svelte` cancels to prompt about an unsaved draft —
	// clearing the title of a page the user never left.
	//
	// `titleStore` now stamps `section`/`item` with the pathname they were set
	// for and ignores them elsewhere, so a stale part cannot leak into another
	// route and nothing has to run at the right moment. Unwired routes still
	// fall back to `{Workspace} · Pad`, which was this clear's whole purpose.

	// Persist the user's last-visited route per workspace so the workspace
	// switcher (WorkspaceSwitcher.svelte) can restore it on switch instead
	// of always landing on the dashboard. Implements IDEA-753 / TASK-754.
	//
	// We persist `pathname + search` so URL-carried state (collection
	// view mode, sort, group-by, filters, search query — see e.g.
	// `/[collection]/+page.svelte` which mutates `?view=...`) is part of
	// the restored location.
	//
	// Per CONVE-606, this is its own effect with a clean dependency list
	// (wsSlug + pathname + search). Combining with the title sync above
	// would re-run it on async workspace-name resolution and could
	// overwrite the saved route at unexpected times. The route is stored on
	// the workspace's tab row (TASK-3271); the landing effect below opens
	// that row when the workspace has none (TASK-3279).
	$effect(() => {
		if (!wsSlug) return;
		const route = page.url.pathname + page.url.search;
		// The store reads `tabs`, which must not become a dependency here: a
		// tabs commit would re-note the same route.
		untrack(() => tabsStore.noteRoute(wsSlug, route));
		// /messages sits outside any workspace; its Back link returns here.
		untrack(() => lastWorkspace.note(username, wsSlug));
	});

	async function selectWorkspace(requested: string, routeUser: string) {
		const workspace = await workspaceStore.setCurrent(requested);
		if (!workspace || workspace.slug === requested || page.state?.chatDepth ||
			page.params.workspace !== requested || page.params.username !== routeUser) return;

		const url = new URL(page.url.href);
		const parts = url.pathname.split('/');
		parts[2] = encodeURIComponent(workspace.slug);
		url.pathname = parts.join('/');
		await goto(url, { replaceState: true });
	}

	// Initialize workspace, load collections, and reconnect SSE when the
	// workspace slug changes. The body is wrapped in `untrack` because
	// `workspaceStore.setCurrent(wsSlug)` synchronously reads
	// `workspaces.find(...)`, which would otherwise establish a reactive
	// dependency on the entire workspaces array. With that dependency,
	// any reorder via the topbar (which calls `workspaceStore.loadAll()`
	// after persisting) re-runs this whole effect — re-initializing
	// the SSE callback and reassigning `workspaceStore.current` to a
	// fresh object — and the resulting reactivity cascade flickers the
	// current page. Wrapping in untrack keeps the only tracked dep the
	// `wsSlug` read in the if-check, matching the comment's intent.
	$effect(() => {
		if (wsSlug) {
			untrack(() => {
				void selectWorkspace(wsSlug, username).catch(() => {});
				// The page handles refusal. Sync recovers a transient list failure.
				void collectionStore.loadCollections(wsSlug).catch(() => {});
				starredStore.load(wsSlug);
				syncService.setWorkspace(wsSlug);
				connectSSE();
			});
		}
	});

	// A LANDING opens the workspace as an ephemeral tab when it is not already
	// open (TASK-3279, PLAN-3002 U5). Deep links, `/-/r/` redirects, guest
	// landings, accepted invitations and restores all arrive here. Tracked:
	// the slug and whether there is a signed-in user, since on a cold load the
	// slug is known before auth resolves. NOT tracked: the open set itself, so
	// closing this workspace's tab does not reopen it before the close
	// navigates away.
	$effect(() => {
		if (!wsSlug || !authStore.authenticated) return;
		const slug = wsSlug;
		untrack(() => void tabsStore.land(slug).catch(() => {}));
	});

	// CLOSE THE STREAM, and let the reload do the rest (BUG-3005).
	//
	// A real identity change reloads this tab — see `reloadForIdentityChange`
	// in the root layout for why the fix stopped being per-surface. So this
	// listener no longer re-runs the layout's per-workspace work: the page is
	// going away, and a reload does it properly.
	//
	// The SSE disconnect STAYS, and is the reason this listener still exists.
	// `sseService.connect` is idempotent per workspace, so the EventSource A
	// opened would otherwise keep delivering into this tab for the whole
	// pre-reload window. Signing in as B now destroys A's session row
	// (BUG-3011), so BUG-3007's server-side close does end that stream, but
	// only on its next revalidation tick, and a server without BUG-3011
	// never ends it at all. Closing it here bounds that window to zero
	// rather than to however long the tick or the reload takes.
	const stopIdentityWatch = authStore.onIdentityChange(() => {
		sseService.disconnect();
	});
	onDestroy(stopIdentityWatch);

	// Re-attempt WebMCP registration when the auth gate resolves. The
	// workspace $effect above runs inside untrack() (so a workspace switch
	// doesn't drag in the whole workspaces array as a dep), which means it
	// does NOT react to auth loading. On a cold load where auth resolves
	// after the workspace effect has already run, this effect re-runs
	// connectWebMCP() once `webmcp_enabled` + `user` are present. Reading
	// both here establishes the reactive deps; connectWebMCP() is
	// idempotent (tears down any prior registration) and re-gated inside
	// registerWorkspaceTools(), so re-running it is safe.
	$effect(() => {
		// Establish reactive deps on the auth gate.
		const enabled = authStore.session?.webmcp_enabled;
		const user = authStore.user;
		if (!enabled || !user) return;
		connectWebMCP();
	});

	// SSE BURSTS COALESCE (TASK-2224). An agent's 20 updates in a second used
	// to cost 20 /items-changes reconciles and 20 /collections reloads. Both
	// now run once per burst: 300 ms after the last event, and never more than
	// 1 s after the first, so a stream cannot defer them (the BUG-3447 live
	// bound is 2.5 s). Every event still awaits the reconcile that covers it.
	// A collections reload is for the workspace on screen: one whose run fires
	// after a switch is dropped, because collectionStore is global.
	const sseCoalesceTiming = { waitMs: 300, maxWaitMs: 1000 };
	const reconcileSoon = createKeyedCoalescer((ws: string) => localIndex.reconcile(ws), sseCoalesceTiming);
	const collectionsSoon = createKeyedCoalescer(async (ws: string) => {
		if (ws === wsSlug) await collectionStore.loadCollections(ws);
	}, sseCoalesceTiming);
	// Fire-and-forget: a cancelled run (the layout went away) or a failed
	// reload is nothing for an SSE callback to act on.
	const reloadCollectionsSoon = (ws: string) => void collectionsSoon.run(ws).catch(() => {});
	onDestroy(() => {
		reconcileSoon.cancelAll();
		collectionsSoon.cancelAll();
	});

	function connectSSE() {
		unsubscribeSSE?.();
		if (!wsSlug) return;

		sseService.connect(wsSlug);

		unsubscribeSSE = sseService.onItemEvent(async (event) => {
			const activeItem = collectionStore.activeItem;
			const isExternal = event.source !== 'web';

			// Pull the row data for this event into the local index (TASK-2921).
			// The SSE payload carries metadata only, so the reconcile is the only
			// thing that fetches rows; `classifySSEEvent` short-circuits the
			// duplicates the server's replay buffer re-delivers after a
			// tab-resume. Deliberately NOT filtered by collection — an item moved
			// into or out of any collection still needs its delta applied. This
			// ran on the collection route until this unit, which is why an item
			// created elsewhere never reached the index of a user sitting on a
			// non-collection route.
			// Captured for the same reason as the sync handler above: this
			// callback awaits, and `wsSlug` is derived from the route.
			//
			// Used for the WHOLE callback, not just the reconcile.
			// The later `loadCollections` / `api.items.get` / link-building
			// calls read the reactive slug after their own awaits and predate
			// this unit — but the reconcile added ANOTHER await in front of all
			// of them, so an event for workspace A crossing a switch to B now has
			// a wider window to load B's collections off A's event. Every use in
			// here means "the workspace this event arrived for", which is what
			// the subscription was opened on.
			const eventWs = wsSlug;
			if (eventWs && localIndex.classifySSEEvent(eventWs, event) !== 'stale') {
				try {
					await reconcileSoon.run(eventWs);
				} catch (err) {
					// Cancelled: the layout was destroyed inside the coalescing
					// window, and nothing below is this callback's to do any more:
					// carrying on reloaded the old workspace's
					// collections and toasted onto the next screen.
					if (err instanceof CoalescerCancelled) return;
					// Otherwise as above: the cache-state readers own the reaction.
				}
			}

			// THE INDEX IS PER-WORKSPACE; THE UI BELOW IS NOT.
			// `localIndex` is keyed by workspace, so reconciling `eventWs` above
			// is right whatever route the user is on now. `collectionStore` and
			// the toasts are GLOBAL — they describe the ONE workspace being
			// looked at — so applying A's event to them while B is on screen
			// corrupts B's UI with A's data, and capturing the slug does not help
			// because the slug was never the problem for these.
			//
			// So: reconcile first, unconditionally, then bail if the route moved.
			// The two halves want opposite things and the await between them is
			// what makes the distinction visible at all.
			if (wsSlug !== eventWs) return;

			switch (event.type) {
				case 'item_created': {
					// Reload collections to update counts
					reloadCollectionsSoon(eventWs);
					try {
						const item = await api.items.get(eventWs, event.item_id);
						collectionStore.addItem(item);
					} catch {
						// Item might not be fetchable by event ID, refresh collection
					}
					// `quietExternalToasts` is the BUG-2334 e2e kill switch for exactly
					// this toast — the one place another actor's SSE traffic becomes a
					// click-intercepting surface. See its doc in the toast store.
					if (isExternal && !quietExternalToasts()) {
						const who = event.actor === 'agent' ? 'Agent' : (event.actor_name || 'CLI');
						const link = event.collection ? `/${username}/${eventWs}/${event.collection}/${event.item_id}` : undefined;
						// One toast per burst from one actor (TASK-3593), and it counts
						// toward unread: it is another actor's work, not a confirmation.
						toastStore.showGrouped(
							// Owner AND slug: two owners can each have a workspace of one slug.
							`created:${username}/${eventWs}:${event.actor ?? ''}:${event.actor_name ?? ''}`,
							{ title: event.title, collection: event.collection, link },
							foldCreated,
							(burst) => createdToast(who, burst, `/${username}/${eventWs}`),
							'info',
							4000,
							{ unread: true },
						);
					}
					break;
				}

				case 'item_updated': {
					// Skip all side-effects for self-triggered content saves
					const isSelfSave = activeItem
						&& activeItem.id === event.item_id
						&& (editorStore.dirty || Date.now() - editorStore.lastSaveTime < 5000);

					if (isSelfSave) break;

					// Only reload collections for external/non-editor updates
					// (e.g. status changes, field edits from another tab)
					reloadCollectionsSoon(eventWs);

					if (activeItem && activeItem.id === event.item_id) {
						if (editorStore.dirty) {
							editorStore.setExternalChange(true);
						} else {
							try {
								const updated = await api.items.get(eventWs, activeItem.id);
								// Fence the late continuation (PLAN-2179 / TASK-2181): on the
								// focus-follows-editing host `collectionStore.activeItem`
								// ping-pongs master↔pane on each click, so the active item may
								// have SWITCHED during this await. Don't clobber the new active
								// side's reclaim with the item this event was for; the list
								// refresh below is still valid for the fetched item regardless.
								if (collectionStore.activeItem?.id === activeItem.id) {
									collectionStore.setActiveItem(updated);
								}
								collectionStore.updateItemInList(updated);
							} catch {}
						}
					} else {
						// Update the item in the store's items list even if it's not the active item
						const existing = collectionStore.items.find(i => i.id === event.item_id);
						if (existing) {
							try {
								const updated = await api.items.get(eventWs, existing.id);
								collectionStore.updateItemInList(updated);
							} catch {}
						}
					}
					break;
				}

				case 'item_archived': {
					reloadCollectionsSoon(eventWs);
					collectionStore.removeItem(event.item_id);
					break;
				}

				case 'item_restored': {
					reloadCollectionsSoon(eventWs);
					break;
				}

				case 'collection_updated': {
					// BUG-2601: a RENAME changes the collection's slug without
					// touching its items, so no /items-changes delta ever
					// re-stamps the cached rows' `collection_slug` — after any
					// rename, `getByCollection(newSlug)` returns [] and the
					// renamed collection renders an empty board (sidebar still
					// counts the items) until each item is individually
					// modified. Retag the rows by STABLE collection id here,
					// on the workspace-global subscriber, so the heal applies
					// regardless of which route is open when the event lands.
					// Route re-targeting stays with the per-page handlers
					// (collection page + ItemDetail); this case owns the DATA.
					if (event.new_slug && event.collection_id) {
						localIndex.retagCollection(
							eventWs,
							event.collection_id,
							event.new_slug,
							authStore.user?.id ?? null,
						);
					}
					// Refresh sidebar/pickers for EVERY collection_updated —
					// icon / name / sort-order changes matter to the nav
					// even without a rename.
					reloadCollectionsSoon(eventWs);
					break;
				}
			}
		});
	}

	function connectWebMCP() {
		webmcpTeardown?.();
		webmcpTeardown = null;
		const token = ++webmcpToken;
		if (!wsSlug || !workspaceStore.membershipKnown || workspaceStore.currentMembership?.support_view) return;

		registerWorkspaceTools(wsSlug)
			.then((handle) => {
				// A newer registration superseded this one while the async
				// tool-surface fetch was in flight — discard the stale tools.
				if (token !== webmcpToken) {
					handle();
					return;
				}
				webmcpTeardown = handle;
			})
			.catch(() => {});
	}

	// TASK-3520: see the wrappers below.
	const coverAroundNav = $derived(coveredPage.active && coveredPage.keepsBottomNav);
</script>

<!--
	App-shell chrome (PLAN-2105 / TASK-2131). While a mobile detail-pane overlay
	is up (`paneOverlay.mobileOverlayActive`, set by PaneHost) every app-shell
	sibling the layout renders sits BEHIND the full-screen modal, so all of them
	are marked `inert` — out of the focus order and the screen-reader tree.
	`aria-modal` on the pane isn't reliably honored on its own, so the background
	must physically leave the a11y tree; that has to cover the banners
	(VerifyEmailBanner's Resend, ConnectBanner's action) as well as the context
	bar / bottom nav, or their controls stay reachable behind the modal. Only
	`{@render children()}` — which contains the pane itself — is left interactive.
	`display: contents` wrappers carry the `inert` (which cascades to descendants)
	without adding a box, so the fixed chrome renders exactly as before. Off mobile
	/ pane closed the signal is false and the attribute is absent — no desktop change.
-->
<!--
	TASK-3520: an overlay that keeps the bottom nav live (a docked sheet, or the
	palette docked above the nav) leaves the root layout's <main> live, so the
	page around the nav is made inert here instead: the banners and context bar
	above, and the page itself. The nav's own wrapper stays pane-only.
-->
<div style="display: contents" inert={paneOverlay.mobileOverlayActive || coverAroundNav}>
	<VerifyEmailBanner />
	{#if workspaceStore.current?.slug === wsSlug && workspaceStore.currentMembership}
		{#key wsSlug + ':' + authStore.identityEpoch}
			<SupportAccessBanner slug={wsSlug} {username} membership={workspaceStore.currentMembership} />
		{/key}
		{#if !workspaceStore.currentMembership.support_view}
			<ConnectBanner
				{wsSlug}
				serverUrl={typeof window !== 'undefined' ? window.location.origin : ''}
				workspaceName={workspaceStore.current.name}
			/>
		{/if}
	{/if}
	<OpenInAppBanner />

	<MobileContextBar />
</div>

<div style="display: contents" inert={coverAroundNav}>
	{@render children()}
</div>

<div style="display: contents" inert={paneOverlay.mobileOverlayActive}>
	<BottomNav />
</div>
