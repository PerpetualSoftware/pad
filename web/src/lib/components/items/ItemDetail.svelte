<script lang="ts">
	import { viaAppTitle } from '#lib/utils/viaApp.ts';
	import ItemAppActions from './ItemAppActions.svelte';
	import ItemCommitmentPanel from './ItemCommitmentPanel.svelte';
	import ItemCommitmentLinks from './ItemCommitmentLinks.svelte';
	import type { ItemCommitmentSnapshot } from '#lib/commitment.ts';
	import { LINK_DIRECTIONS, linkDirection, linkEnds, linkSentence } from '#lib/items/linkDirections.ts';
	import { safeString, safeText } from '#lib/fields/fieldShape.ts';
	import { page, navigating } from '$app/state';
	import { tick, onMount, onDestroy, untrack } from 'svelte';
	// Its own statement, so units that only use tick/untrack keep their reviewed hash.
	import { flushSync } from 'svelte';
	import { api, PadApiError, isUpdateConflictError, type ImportURLResponse } from '#lib/api/client.ts';
	// Its own statement, so units that only use `api` keep their reviewed hash.
	import { isSupersededWriteError } from '#lib/api/client.ts';
	import { isMoveNeedsValueRefusal } from '#lib/api/client.ts';
	import { isContentNotAppliedUnconfirmed, isEditsNotStoredRefusal, pendingEditsReason, prunedEditsNotice, stillOnBase } from '#lib/items/contentWrite.ts';
	import type { PendingEditsReason } from '#lib/stores/pendingEditsDialog.svelte.ts';
	import { pendingEditsDialog } from '#lib/stores/pendingEditsDialog.svelte.ts';
	import { registerSignOutGuard, signOutDiscarding } from '#lib/stores/signOutGuard.svelte.ts';
	import ItemHistory from '#lib/components/layout/ItemHistory.svelte';
	import { itemHistory } from '#lib/stores/itemHistory.svelte.ts';
	import { itemAtRetiredAddress, retireAddress } from '#lib/stores/itemHistoryStorage.ts';
	import { recentItems } from '#lib/stores/recentItems.svelte.ts';
	import { registerCrashDraftKeeper, keeperOwnsDraft } from '#lib/items/crashDraft.ts';
	import { registerSessionExpiryKeeper } from '#lib/stores/sessionExpiryKeep.ts';
	import {
		keepOneShotDraft,
		readRefusedRawDraft,
		clearRefusedRawDraft,
		offerKeptDraft,
		resolveKeptDraft,
		type RefusedRawDraft,
		type RefusedRawDraftSlot,
	} from '#lib/items/refusedRawDraft.ts';
	import { nextClientWrite } from '#lib/items/clientWrite.ts';
	import { SaveTracker, type SaveToken } from '#lib/items/saveTracker.svelte.ts';
	import { confirmOpenChildrenOrThrow, isOpenChildrenError } from '#lib/items/openChildrenError.ts';
	import { WriteOrder, fieldWriteTarget, rederiveListWrite, submitOrderedOCC } from '#lib/items/fieldWriteOrder.ts';
	import { isMultiRelationType } from '#lib/items/relationFieldTypes.ts';
	import { isOlderSnapshot } from '#lib/items/itemSnapshotOrder.ts';
	import { occTokenFor, type OCCToken } from '#lib/items/occToken.ts';
	import { marked } from 'marked';
	import { collectionStore } from '#lib/stores/collections.svelte.ts';
	import { pushEscapeHandler, ESCAPE_PRIORITY } from '#lib/stores/escapeStack.ts';
	import { localIndex } from '#lib/stores/localIndex.svelte.ts';
	import { chatSurface, navigated, STRIP_NEW_KEY } from '#lib/stores/chatSurface.svelte.ts';
	import { currentHref, currentSearch } from '#lib/utils/pageLocation.ts';
	import { createBurstDirty } from '#lib/items/editorBurstDirty.ts';
	import { createChangeContext } from '#lib/timeline/changeContext.ts';
	import { createRenameHealGate, resolveSyncRenameTarget, type RenameHealStrand } from '#lib/collections/renameNav.ts';
	import { shouldAdoptCollection } from '#lib/items/adoptCollection.ts';
	import { syncService } from '#lib/services/sync.svelte.ts';
	import { sseService } from '#lib/services/sse.svelte.ts';
	import { onConnectivityRecovered } from '#lib/services/connectivity.svelte.ts';
	import { visibility } from '#lib/services/visibility.svelte.ts';
	import Editor from '#lib/components/editor/Editor.svelte';
	import StaleBodyNotice from '#lib/components/common/StaleBodyNotice.svelte';
	import RefusedRawDraftNotice from './RefusedRawDraftNotice.svelte';
	import RestoredDraftResult from './RestoredDraftResult.svelte';
	import { restoreEdits, draftAppliesAsPatch, restoreMayReplaceElsewhere, restoreReadsLive, restoreOutcome } from '#lib/items/draftPatch.ts';
	import { createConfirmedBaseTracker, providerConfirmed, registerRefreshBeforeLocalChange, restoreWaitsForEditor, RESTORE_WAITS_FOR_EDITOR } from '#lib/items/confirmedBase.ts';
	import { isBodyStale, isSetAside } from '#lib/items/staleBody.ts';
	import EditorBubbleMenu from '#lib/components/editor/EditorBubbleMenu.svelte';
	import EditorLinkPopover from '#lib/components/editor/EditorLinkPopover.svelte';
	import RawMarkdownEditor from '#lib/components/editor/RawMarkdownEditor.svelte';
	import { createRawBase, isOwnBody, rawCrashDraftBase } from '#lib/items/rawBase.ts';
	import { openTabForms } from '#lib/items/rawCanonical.ts';
	import type { Editor as EditorType } from '@tiptap/core';
	import * as Y from 'yjs';
	import { CollabProvider, type CollabConnectionState } from '#lib/collab/wsProvider.svelte.ts';
	import { userColor } from '#lib/collab/cursorColor.ts';
	import { createCollabFlusher, type CollabFlushContext } from '#lib/collab/collabFlush.svelte.ts';
	import { createWatermarkStamper } from '#lib/collab/watermarkStamper.ts';
	import { createContentSaver } from '#lib/items/contentSaver.svelte.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import FieldEditor from '#lib/components/fields/FieldEditor.svelte';
	import TagInput from '#lib/components/fields/TagInput.svelte';
	import ItemTimeline from '#lib/components/timeline/ItemTimeline.svelte';
	import HistoryView from '#lib/components/timeline/HistoryView.svelte';
	import { groupHistory, itemNoun } from '#lib/components/timeline/historyEvents.ts';
	import {
		COMMENT_KINDS,
		HISTORY_KINDS,
		type TimelineFeed
	} from '#lib/components/timeline/feed.ts';
	import ChildItems from '#lib/components/ChildItems.svelte';
	import BacklinksPanel from '#lib/components/BacklinksPanel.svelte';
	import RelationBacklinksPanel from '#lib/components/RelationBacklinksPanel.svelte';
	import { goto } from '$app/navigation';
	import { beforeNavigate } from '$app/navigation';
	import { relativeTime, wikiLinksToMarkdown, markdownToWikiLinks, cleanBrokenLinks, unescapeDocLinks } from '#lib/utils/markdown.ts';
	import { toEditorMarkdown } from '#lib/utils/markdown.ts';
	import { planPatch, patchTransaction } from '#lib/collab/patchApply.ts';
	import { canonicalEditorMarkdown } from '#lib/collab/canonicalMarkdown.ts';
	import { toastStore } from '#lib/stores/toast.svelte.ts';
	import { commentTargetFromUrl } from '#lib/items/commentTarget.ts';
	import { confirmDialog } from '#lib/stores/confirmDialog.svelte.ts';
	import SaveSyncStatus from './SaveSyncStatus.svelte';
	import { titleEditError, titleLengthState } from '#lib/items/titleLimit.ts';
	import { editorStore } from '#lib/stores/editor.svelte.ts';
	import type { Item, Collection, CollectionSettings, QuickAction, ItemLink, AgentRole, PaneTarget, ResolvedItemIdentity, ItemCopyResult } from '#lib/types/index.ts';
	import type { ItemVerification } from '#lib/types/index.ts';
	import type { ItemCopyPreflight } from '#lib/types/index.ts';
	import { parseFields, parseSchema, parseSettings, parseTags, formatItemRef, itemUrlId, type ItemIndexRow } from '#lib/types/index.ts';
	import ItemPicker from './ItemPicker.svelte';
	import QuickActionsMenu from '#lib/components/common/QuickActionsMenu.svelte';
	import BottomSheet from '#lib/components/common/BottomSheet.svelte';
	import Menu from '#lib/components/common/Menu.svelte';
	import MenuItem from '#lib/components/common/MenuItem.svelte';
	import { viewport } from '#lib/stores/breakpoint.svelte.ts';
	import { touchEditSetting } from '#lib/stores/touchEditSetting.svelte.ts';
	import { computeBodyReadMode, showBodyEditFab, planReadonlyLinkTap } from './touchEditMode';
	import { useViewportFit } from '#lib/chat/viewportOwner.svelte.ts';
	// Its own statement, so units that only use the other helpers keep their reviewed hash.
	import { editCaretPoint } from './touchEditMode';
	import { createOneShotFlag } from './oneShotFlag.svelte';
	import ContentSkeleton from '#lib/components/common/ContentSkeleton.svelte';
	import ContentError from '#lib/components/common/ContentError.svelte';
	import EditCollectionModal from '#lib/components/collections/EditCollectionModal.svelte';
	import ShareDialog from '#lib/components/ShareDialog.svelte';
	import CopyItemDialog from '#lib/components/items/CopyItemDialog.svelte';
	import { moveLosses, moveLossLabels } from '#lib/items/moveLosses.ts';
	import { copyResultToast } from '#lib/items/copyResultToast.ts';
	import PushToAgentDialog from '#lib/components/items/PushToAgentDialog.svelte';
	import {
		insertAttachmentIntoEditor,
		PAD_ATTACHMENT_DRAG_MIME,
		resolveBodyInsert,
		type BodyInsertPort,
		type BodyInsertSubject,
	} from '#lib/attachments/bodyInsert.ts';
	import ItemAttachmentStrip from '#lib/components/items/ItemAttachmentStrip.svelte';
	import DecisionChips from '#lib/components/items/DecisionChips.svelte';
	import AcceptanceVerdictFeed from '#lib/components/items/AcceptanceVerdictFeed.svelte';
	import BuiltinUpdateNotice from '#lib/components/items/BuiltinUpdateNotice.svelte';
	import AttachmentSurfaceHost from '#lib/components/attachments/AttachmentSurfaceHost.svelte';
	import {
		announceAttachmentParentRestored,
		createAttachmentHostToken,
	} from '#lib/attachments/events.ts';
	import { uploadFilesToItem } from '#lib/attachments/uploadToItem.ts';
	import { reconcileArchivedState } from '#lib/attachments/archivedItemRegistry.ts';
	import { createViewerResourceGen } from '#lib/attachments/viewerResource.svelte.ts';
	import { copyToClipboard } from '#lib/utils/clipboard.ts';
	import { leaveQuestion, offlineRecoveryOnForceRefresh, unloadLosesEdits, type OfflineRecovery } from '#lib/collab/offlineEdits.ts';
	import OfflineRecoveryNotice from './OfflineRecoveryNotice.svelte';
	import { repairDeadItemLastRoute } from '#lib/collections/paneUrlParams.ts';
	import { isSamePaneTarget, breadcrumbParentTarget } from '#lib/collections/paneTarget.ts';
	import { readPaneState } from '#lib/collections/paneController.ts';
	import { computeMutationsEnabled } from './mutationGate';
	import { shouldOpenInPane } from '#lib/components/collections/itemCardClick.ts';
	import { starredStore } from '#lib/stores/starred.svelte.ts';
	import { titleStore } from '#lib/stores/title.svelte.ts';
	import { tabUnread } from '#lib/stores/tabUnread.svelte.ts';
	import { workspaceScope } from '#lib/stores/workspaceScope.svelte.ts';
	import { tabsStore } from '#lib/stores/tabs.svelte.ts';
	import { createLinksRetry, type LinksRetryTarget } from '#lib/items/linksRetry.ts';
	import { rawSeedDecision } from '#lib/items/rawSeed.ts';
	import { characterKey } from '#lib/a11y/characterShortcuts.svelte.ts';

	type RelationshipEntry = {
		key: string;
		label: string;
		href: string | null;
		status?: string;
		linkId?: string;
		// PaneTarget metadata (TASK-2159) — carried alongside `href` so the
		// in-pane click interceptor can build a precise `PaneTarget` (ref/slug
		// preferred over parsing href's trailing segment) without a re-lookup.
		ref?: string;
		slug?: string;
		collectionSlug?: string;
	};

	type RelationshipGroup = {
		label: string;
		tone: 'default' | 'blocks' | 'wiki' | 'lineage';
		entries: RelationshipEntry[];
		closureSummary?: string;
	};

	// Props (PLAN-2105 / TASK-2106). ItemDetail is the shared, embeddable
	// item body. The full-page route (`[slug]/+page.svelte`) renders it as a
	// thin wrapper passing `page.params`; `embedded=false` reproduces today's
	// full-page behavior byte-for-byte. A future split pane (TASK-2112) mounts
	// it with `embedded=true` and injected route-away callbacks.
	//
	// Route-away navigation is parameterized so the pane can stay in-place
	// instead of hard-navigating. The `embedded=false` defaults reproduce the
	// exact `goto`s the full-page route did before extraction (full callback
	// wiring for the pane is TASK-2107). `onReady` threads scroll-restoration
	// readiness back to the wrapper, which owns `export const snapshot`
	// (a SvelteKit route-module concern that cannot live in a child).
	let {
		username,
		wsSlug,
		collSlug,
		ref,
		embedded = false,
		peeking = false,
		onClose,
		onGone,
		onNavigateAway,
		onReady,
		onIdentity,
		onOpenTarget,
		onBack,
	}: {
		username: string;
		wsSlug: string;
		collSlug: string;
		ref: string;
		embedded?: boolean;
		// PLAN-2154 Phase 2 / D2 (TASK-2172): retain-alive master freeze. When
		// the full-page host mounts a detail pane beside this master it sets
		// `peeking={!!openItemRef}` (wired in TASK-2174), turning the master
		// read-only WITHOUT tearing down its live collab provider. Drives
		// `mutationsEnabled` below (gates every mutation surface), the editor's
		// `editable`/remount, and the timeline/ChildItems freeze. Defaults false
		// so every existing (non-host) caller is byte-identical.
		peeking?: boolean;
		onClose?: () => void;
		onGone?: () => void;
		onNavigateAway?: (url: string) => void;
		onReady?: (ready: boolean) => void;
		// PLAN-2154 Architecture E bullet 4 / TASK-2173: emit the LOADED item's
		// resolved {id, ref, slug} (or null while unresolved) so a host can enforce
		// the `?item == master` guard even when a slug-path and a ref-query alias
		// the same item. Fires on the same switch boundary as `onReady`
		// (`itemMatchesRef`). The full-page pane host (TASK-2174) uses it to no-op /
		// strip a `?item=` that resolves to the master itself. Additive — existing
		// callers that don't pass it are byte-identical.
		onIdentity?: (identity: ResolvedItemIdentity | null) => void;
		// PLAN-2154 Architecture B / TASK-2158: the seam content-link surfaces
		// (relationships, breadcrumb, editor wiki-links, the graph drawer)
		// fire, via the internal `fireOpenTarget` wrapper below, to drill the
		// pane in place instead of a hard navigation. Callers hand up a
		// `PaneTarget` (ref/slug/href/collection metadata only — never a full
		// `Item`); the collection host resolves it (`resolvePaneTarget`,
		// `#lib/collections/paneTarget.ts`) and drives its pane controller's
		// `navigatePaneTo`. Wired through to the editor's content-body/wiki-
		// links via `EditorLinkPopover.handleHrefClick` (TASK-2160, Architecture
		// B.3) — the single chokepoint editor-anchor navigation ever fires
		// through. Relationships/breadcrumb/graph land separately
		// (TASK-2159/2161ff).
		onOpenTarget?: (target: PaneTarget) => void;
		// PLAN-2154 Architecture C / TASK-2164: fired by the pane chrome's Back
		// chevron (rendered only at depth>0 — see `paneDepth` below). The host
		// owns the actual traversal (its fenced `paneHistoryGo`/`paneNavInFlight`
		// — R14), so this stays a plain notify, mirroring `onClose`/`onOpenTarget`.
		onBack?: () => void;
	} = $props();

	// Rights and collections come from the item's workspace: the route's on a
	// workspace route, the pane's own scope on home (TASK-4902).
	const scope = workspaceScope();

	// PLAN-2154 Architecture C / TASK-2164: in-pane drill depth, read
	// reactively from SvelteKit's `page.state` accessor (never raw
	// `history.state` — Kit nests app state under `sveltekit:states`). Depth
	// is the single source of truth for the pane chrome's Back chevron —
	// hidden at depth 0 (first-open, or a cold-loaded shared `?item=` that
	// starts at depth 0 by construction, `readPaneState`'s base default),
	// shown once a drill (`navigatePaneTo`) has pushed depth>0. Shared with
	// the collection host's own `currentPaneState()` via the same
	// `#lib/collections/paneController.ts` module.
	let paneDepth = $derived(readPaneState(page.state).paneDepth);

	// itemSlug is the identity that drives loadData + the whole collabKey
	// chain. It derives from the `ref` prop (NOT page.params) so a `?item=`
	// change in the embedded pane re-targets the component without a remount.
	let itemSlug = $derived(ref ?? '');

	// Route-away navigation, parameterized (PLAN-2105 / TASK-2106). The
	// full-page (embedded=false) defaults reproduce the pre-extraction `goto`
	// behavior exactly. When embedded, the pane injects handlers so an exit
	// clears `?item=` in place instead of hard-navigating (TASK-2107).
	function navigateToCollectionRoot() {
		// effectiveCollSlug (not the raw prop) so a cross-tab rename that
		// retargeted `renameOverride` lands on the LIVE collection root, not the
		// dead old slug (BUG-2272). Full-page only — embedded uses onGone/onClose.
		goto(`/${username}/${wsSlug}/${effectiveCollSlug}`);
	}
	// Fired when the open item disappears (archived mid-edit, hard delete,
	// deleted). Full-page → collection root. Embedded → the pane's onGone,
	// falling back to onClose (clearing the pane is the natural "gone").
	const handleGone = () => (onGone ?? onClose ?? navigateToCollectionRoot)();
	// Fired for the move-to-a-different-collection case, which must navigate
	// even in the pane (the target collection differs). Full-page → the same
	// replaceState goto as before.
	const handleNavigateAway = (url: string) =>
		(
			onNavigateAway ??
			((u: string) => {
				// It may run after Chat has closed, so it is fenced like any continuation.
				const identity = captureIdentity();
				chatSurface.runAfterClose(() => {
					if (!identityHeld(identity)) return false;
					return navigated(goto(u, { replaceState: true }));
				});
			})
		)(url);

	let item = $state<Item | null>(null);
	// The wsSlug the currently-held `item` was actually loaded under. Stamped
	// lock-stepped with every `item` adoption in loadData, so it can never
	// disagree with `item`'s workspace. Folded into `itemMatchesRef` below so the
	// switch boundary is workspace-aware: on a REUSED (no-{#key}) ItemDetail
	// instance, a cross-workspace nav that preserves `?item=<ref>` for a ref both
	// workspaces own (ws1?item=TASK-1 → ws2?item=TASK-1) would otherwise keep the
	// predicate true across the switch — leaving `collabKey` pinned to ws1's
	// item.id and rawMode carried over until ws2's load resolves (IDEA-2135).
	// In single-workspace usage this always equals `wsSlug` → byte-identical.
	let loadedItemWsSlug = $state('');
	// The address the held item was loaded by, and that item's id, stamped with
	// it. A rename gives the item a new slug while the address keeps the old one
	// (BUG-5575); this pair is what still ties the two together.
	let loadedAddress = $state.raw<{ ref: string; itemId: string } | null>(null);
	let collection = $state<Collection | null>(null);
	let loading = $state(true);
	let error = $state('');
	// Whether `error` is the item GET's own not-found. Plain: only the
	// connection-recovery listener reads it.
	let errorIsNotFound = false;
	// The route a load was last STARTED for (TASK-2228). The route effect that
	// calls `loadData` runs after the render that carries the new `ref`, so for
	// one render the body was mounted for the new ref with the previous item
	// still loaded: every panel under `{#key itemSlug}` mounted and fetched for
	// the wrong item, then unmounted behind the skeleton when `loading` flipped,
	// and fetched again when the load landed. A switch fetched the timelines,
	// children and backlinks twice. `routePending` covers that render: it is
	// true from the moment the route changes until `loadData` starts for it.
	let startedRouteKey = $state('');
	let routeKey = $derived(wsSlug && collSlug && itemSlug ? `${wsSlug}\u0000${collSlug}\u0000${itemSlug}` : '');
	let routePending = $derived(routeKey !== '' && routeKey !== startedRouteKey);

	// Monotonic load generation. The split pane re-drives loadData on every
	// `ref` change (rapid j/k A→B→C paging), so overlapping loads can resolve
	// out of order — a slower A response must NOT clobber B's item/collection/
	// links/error/loading after `ref` moved on. Each load captures its
	// generation and bails at every await-resume once a newer load has
	// started; onDestroy also bumps it so an in-flight load can't write global
	// stores after unmount (PLAN-2105 / TASK-2112). Plain
	// counter — not reactive; it only fences async writes.
	let loadGeneration = 0;
	// The identity this component's editor contents belong to (BUG-3005).
	// Captured at load rather than at save: the markdown in the editor was
	// typed under whoever was signed in when the item was loaded, and that is
	// the identity a pending write may legitimately be persisted as.
	let identityEpochAtLoad = authStore.identityEpoch;

	// UNIFIED collection-snapshot generation (BUG-2265): bumped by EVERY
	// operation that assigns `collection` — loadData's collection fetch, the SSE
	// collection_updated refresh, and the quick-action / edit-modal callbacks —
	// so the last-STARTED write wins and a stale in-flight continuation can't
	// revert a newer snapshot (its token included). `loadGeneration` still
	// fences the ITEM load; this token is dedicated to the `collection` object.
	// Plain counter — not reactive; it only fences writes.
	let collectionGen = 0;

	/**
	 * Single write path for the `collection` snapshot (BUG-2602). Every
	 * assignment routes through here so the SEMANTIC invariant — the pane
	 * renders the LIVE item's collection — is asserted at write time, not
	 * left to per-site generation ordering. `shouldAdoptCollection`
	 * (pure, unit-tested) folds in the generation order for
	 * same-collection refreshes and the legitimate cross-collection
	 * correction the old loadData escape hatch existed for, minus its
	 * defect: a continuation spanning a cross-collection move can no
	 * longer restore the source collection over the adopted target, and
	 * a reused-slug fetch that returned a FOREIGN collection is vetoed
	 * outright. Returns whether the snapshot was adopted.
	 */
	function adoptCollection(fetched: Collection, collGen: number): boolean {
		const ok = shouldAdoptCollection({
			fetchedId: fetched.id,
			// `|| null`, not `?? null`: an empty-string collection_id (a
			// malformed row) must read as "no anchor", not as a real id
			// that vetoes every collection.
			liveItemCollectionId: item?.collection_id || null,
			currentCollectionId: collection?.id ?? null,
			genFresh: collGen === collectionGen,
		});
		if (ok) collection = fetched;
		return ok;
	}

	/**
	 * loadData's collection adoption + the veto's convergence fallback
	 * (BUG-2602). When adoptCollection rejects the load's fetched
	 * collection, the usual cause is a cross-collection MOVE that landed
	 * while the load was in flight: the live item (itemGen-fenced) is on
	 * the target, the fetched collection is the pre-move location, and —
	 * on a freshly (re)mounted pane — `collection` is still null, so
	 * refreshCollectionIfMoved's `!collection` guard skipped too. Without
	 * a fallback the veto would leave the pane schema-less. EMBEDDED
	 * panes converge on the live item's collection (the same policy
	 * refreshCollectionIfMoved implements for the steady-state case);
	 * non-embedded masters stay route-authoritative (see the policy note
	 * on refreshCollectionIfMoved) and keep what they show — except a
	 * COLD mount with nothing shown, where the caller surfaces the
	 * schema-less outcome as a load error rather than a blank pane.
	 */
	async function adoptOrConvergeToLiveCollection(
		fetched: Collection,
		collGen: number,
		myGen: number,
	) {
		if (adoptCollection(fetched, collGen)) return;
		if (!embedded) return;
		const liveSlug = item?.collection_slug;
		if (!liveSlug || liveSlug === fetched.slug) return;
		// Ordering: capture the generation BEFORE the fetch — a fresher collection write landing during it must win, and
		// bumping on completion would have overwritten it with this older
		// snapshot.
		const convergeGen = ++collectionGen;
		try {
			const liveColl = await api.collections.get(wsSlug, liveSlug);
			if (myGen !== loadGeneration) return;
			adoptCollection(liveColl, convergeGen);
		} catch {
			// Best-effort here; the caller surfaces the schema-less outcome.
		}
	}

	// UNIFIED item-snapshot generation (BUG-2265): bumped by EVERY
	// async operation that assigns `item` from a fetch — loadData's item load,
	// the SSE item_updated/archived/restored refetches, the onSync refetches,
	// the collab refresh, the migration item-refetch, and the user-write adopts
	// (title/field/tag saves) — so the last-STARTED write wins and a stale
	// in-flight continuation can't revert a newer item snapshot. Distinct from
	// loadGeneration (which also fences the whole load's collection/links/
	// members writes) so a same-item refetch doesn't need a full reload to be
	// ordered against another. Every `item = <fetched>` gates on this + the item
	// id; synchronous optimistic writes bump it so a stale refetch can't revert
	// them. Plain counter — not reactive.
	let itemGen = 0;

	// R9 teardown ownership (TASK-2172). The onDestroy clear-if-owner compares
	// the global `collectionStore.activeItem` against the id THIS instance last
	// set active — NOT against the reactive `item`, which a cross-collection load
	// reassigns BEFORE it resolves (and may fail to resolve) the collection,
	// leaving `item` ahead of `activeItem` and desyncing the compare. Tracking
	// the id we actually set active keeps single-instance teardown byte-identical
	// (always clears, like the pre-R9 unconditional clear) while still not
	// nulling a DIFFERENT instance's activeItem on the full-page host. Plain
	// `let` — a handler-only tracker, never reactive.
	let activeItemOwnedId: string | null = null;

	// Per-switch fetch memoization (TASK-2120). The workspace's members and
	// agent roles are workspace-invariant, yet loadData re-fetched them on
	// every row-click and every j/k keystroke. Cache them on this persistent
	// (no-{#key}) pane instance, keyed by wsSlug, and reuse on a cache-key hit
	// so a switch only pays for the genuinely per-item reads (item / progress /
	// links) plus the collection. Plain `let` — not reactive; they seed the
	// reactive `workspaceMembers` / `agentRoles` state below.
	//
	// The collection schema is DELIBERATELY NOT cached here. Unlike members /
	// roles, it has a live mutation surface — the in-pane edit modal + quick-
	// actions menu, the host collection page's own edit controls, and cross-tab
	// edits — and none of those reliably reach a pane-local cache (the in-pane
	// callbacks are switch-fenced and can be dropped mid-PATCH; the host edits
	// never touch the pane at all). A stale schema is not cosmetic: a later
	// updateField() would write field JSON against the wrong shape and clobber
	// migrated values. Refetching it per switch keeps it self-healing and cheap
	// (one request), which is the correct trade for a schema that can change out
	// from under the pane.
	let cachedMembers:
		| { user_id: string; user_name: string; user_email: string; role: string }[]
		| null = null;
	let cachedMembersWs: string | null = null;
	let cachedRoles: AgentRole[] | null = null;
	let cachedRolesWs: string | null = null;

	// True when a captured (item, generation) snapshot is no longer the one on
	// screen — the uniform fence for DROPPING a post-await write/feedback after
	// a no-{#key} pane switch (PLAN-2105 / TASK-2112). Checks BOTH the
	// item id (cheap) AND the load generation, which closes the A→B→A gap where
	// the returning id matches but a newer load replaced the item in between.
	function switchedAway(targetItem: Item, gen: number): boolean {
		return gen !== loadGeneration || item?.id !== targetItem.id;
	}

	// The identity fence, for the commit points NO generation reaches (BUG-3084
	// checkpoint 32). Everything `switchedAway` and the item/collection
	// generations guard is already refused on an identity change, because the
	// identity listener below runs `loadData`, which bumps all three. These two
	// exist only for the sites whose staleness checks are keyed on something an
	// identity change does not move — an item id, a workspace slug, a route.
	//
	// NOT `identityEpochAtLoad`. That one answers "whose typing is in the
	// editor" and is re-stamped by a load; these answer "is the identity that
	// STARTED this handler still signed in", captured at the handler's entry.
	function captureIdentity(): number {
		return authStore.identityEpoch;
	}

	function identityHeld(captured: number): boolean {
		return authStore.identityEpoch === captured;
	}

	// Bumped by the identity listener. Children that call back into this
	// component after their own awaits are mounted inside `{#key identityKey}`
	// with `{@const handedDown = identityKey}`, and each such callback refuses
	// when `handedDown !== identityKey` (BUG-3084 checkpoint 36).
	// The `{@const}` FREEZES there because the key remounts the block on exactly
	// the change the check guards — measured for a callback fired after an await
	// from a destroyed instance. BUG-2129's "a template snapshot does not freeze"
	// is about a block that is NOT remounted, where the prop getter re-reads it.
	// The remount is also the children's recovery: they reload for the new
	// identity. The requests those children issue THEMSELVES are BUG-3095.
	let identityKey = $state(0);

	// The `onOpenTarget` seam's same-item guard (PLAN-2154 / TASK-2158). Every
	// content-link interceptor calls `fireOpenTarget(target)` instead of
	// `onOpenTarget?.(target)` directly — the TASK-2159 anchor surfaces
	// (relationships / Children / graph "Open") AND the TASK-2160 editor
	// content-body/wiki-link popover — so a link that names THIS item (by ref,
	// slug, id, or an href built from either — even when it differs from
	// however the pane's own `?item=` names it) is dropped here rather than
	// round-tripping to the host only to become a no-op there. `isSamePaneTarget`
	// is the same reusable check `resolvePaneTarget` (`#lib/collections/paneTarget.ts`)
	// applies when a caller passes it a `current` item.
	function fireOpenTarget(target: PaneTarget) {
		if (isSamePaneTarget(target, item)) return;
		onOpenTarget?.(target);
	}

	// The callback threaded down to every content-link surface: the
	// anchor-based ones (relationships, `ChildItems`/`NestedChildren`,
	// `ItemGraph`'s "Open" anchor — TASK-2159) and the editor content-body/
	// wiki-link popover (`EditorLinkPopover` — TASK-2160). `undefined` — not
	// `fireOpenTarget` — when no host wired `onOpenTarget` (e.g. the full-page
	// route with no pane): those surfaces gate their click interception on
	// `!!onOpenTarget` (mirroring `ItemCard`'s `shouldOpenInPane` contract,
	// itemCardClick.ts), so passing a function that would just silently no-op
	// after already having called `preventDefault()` would swallow the click
	// with nothing happening. Passing `undefined` instead lets it fall through
	// to the anchor's plain `href` navigation, same as before this task.
	let paneOpenTarget = $derived(onOpenTarget ? fireOpenTarget : undefined);

	// Cross-collection `?item=` safety (PLAN-2105 / TASK-2112). A stale /
	// shared / hand-crafted `?item=REF` in the split pane could reference an
	// item that lives in a DIFFERENT collection than the route's `collSlug`
	// prop. When embedded, trust the LOADED item's `collection_slug` for
	// schema selection (loadData refetches the right collection below) and
	// for building any collection-scoped URL — never the possibly-wrong
	// route prop. Full-page keeps `collSlug` (the route is authoritative).
	//
	// BUG-2272: a remote rename of THIS collection in another tab leaves the
	// full-page route's `collSlug` prop (page.params.collection) frozen at the
	// DEAD old slug until a real navigation — so breadcrumbs + a hard reload
	// resolve a 404. On such a rename the SSE handler below records the renamed
	// collection's stable id + {from,to} slugs here and `goto`s the live URL;
	// this override retargets the effective slug (breadcrumbs +
	// navigateToCollectionRoot + item URLs) to the new slug while the goto is in
	// flight. Applied ONLY when ALL of:
	//   - `collectionId === collection?.id` — we still DISPLAY the very collection
	//     that was renamed. Slugs are reusable: after X renames A→B, a DIFFERENT
	//     collection Y can later adopt the freed slug A; without this identity
	//     scope a persistent full-page route sitting on Y at `/…/A/…` would match
	//     `from === collSlug` and wrongly resolve to B. Also guards X being renamed
	//     AGAIN out of band (we navigate to X's newest slug before the event lands).
	//   - `from === collSlug` — the route prop is still the pre-rename slug; the
	//     moment the goto commits (prop advances to the new slug) or a real
	//     navigation moves it, the guard fails and the derived falls through to
	//     the live prop. So the override is self-expiring — no stale value survives
	//     and no reset effect is needed.
	// A subsequent B→C for the SAME collection id re-records the override to C
	// (chained renames intact). Embedded panes never touch this branch — they
	// trust `item.collection_slug` (PLAN-2154, no goto).
	let renameOverride = $state<{ collectionId: string; from: string; to: string } | null>(null);
	let effectiveCollSlug = $derived(
		embedded && item?.collection_slug
			? item.collection_slug
			: renameOverride &&
				  renameOverride.from === collSlug &&
				  renameOverride.collectionId === collection?.id
				? renameOverride.to
				: collSlug,
	);
	// BUG-2272: the override is a SPENT-ONCE bridge, not a dormant persistent
	// pair — null it the instant the route prop leaves the pre-rename slug (the
	// goto it triggered committed, so `collSlug === to`, OR a real navigation
	// moved on). Clearing it — rather than leaving it dormant behind the guards —
	// closes a TRANSIENT: after X/B settled, an X/B → Y/A navigation (Y reusing
	// X's freed slug A) sets `collSlug === A` synchronously while Y's collection
	// fetch is still async, so `collection` is briefly the stale X snapshot and
	// BOTH guards (`from === collSlug` AND `collectionId === collection.id`) would
	// pass again, misdirecting to B until Y loads. A cleared override can't
	// reactivate. The legit window still holds: the rename handler sets the
	// override while `collSlug` is still `from`, so this keeps it until the goto
	// commits; chained A→B→C stays intact (the burst is synchronous, `collSlug`
	// unchanged until the final goto commits).
	$effect(() => {
		if (renameOverride && collSlug !== renameOverride.from) {
			renameOverride = null;
		}
	});

	// BUG-5059: both heals track their navigation here, so the ?new=1 strip made
	// while one is in flight waits for it (holdStripForHeal) instead of
	// superseding it from the dead slug.
	const renameHeal = createRenameHealGate();
	// BUG-5060: the last heal that installed the renamed snapshot and did not
	// commit, by the collection and the slug it left the route on. The snapshot
	// then names the new slug while the route is on the dead one, so the sync
	// reconcile passes `from` as resolveSyncRenameTarget's renamedFromSlug. A
	// plain let: no effect reads it. Cleared when a heal claims.
	let healStrand: RenameHealStrand | null = null;

	/**
	 * BUG-2601: sync-pass fallback for a MISSED collection-rename SSE on
	 * the FULL-PAGE item route — the bug body's own example
	 * (`/user/ws/OLDSLUG/item-slug`). The SSE branch above is the primary
	 * recovery; when the event never arrived, the route keeps the dead
	 * collection segment and a reload 404s the collection fetch. Same
	 * pure decision as the collection page's sync heal; on a hit, mirror
	 * the SSE branch exactly: renameOverride bridge, row retag, sidebar
	 * refresh, replaceState goto preserving item slug + query. Full-page
	 * only — callers gate on `!embedded`.
	 */
	async function reconcileCollectionSegment() {
		const ws = wsSlug;
		const routeColl = collSlug;
		const itemRef = itemSlug;
		const snap = collection;
		const believed = effectiveCollSlug;
		if (!ws || !routeColl || !itemRef || !snap) return;
		// Every check below is keyed on the route and the collection id, which a
		// same-item reload after an identity change leaves equal (BUG-3084): the
		// previous identity's collection list would retag the index and navigate.
		const identity = captureIdentity();
		// Fence captured BEFORE the await (bumping after
		// it made the check tautological): a newer collection write during
		// the list fetch supersedes this heal's snapshot refresh.
		const collGen = ++collectionGen;
		try {
			const list = await api.collections.list(ws);
			// Persistent-host discipline: the instance may have unmounted
			// (destroyed), the route or snapshot may have moved — a stale
			// continuation must not retag, refresh, or goto.
			if (destroyed) return;
			if (!identityHeld(identity)) return;
			if (ws !== wsSlug || routeColl !== collSlug || itemRef !== itemSlug) return;
			if (!collection || collection.id !== snap.id) return;
			// A heal of this collection left the route here without committing (BUG-5060).
			const stranded = healStrand?.collectionId === snap.id && healStrand.from === routeColl;
			const target = resolveSyncRenameTarget({
				collectionId: snap.id,
				loadedCollectionSlug: snap.slug,
				// `believed` folds in a pending renameOverride: mid-goto the
				// target slug is live in the list, so the helper skips —
				// same no-dueling property renameNav gives the list route.
				// A stranded route is the dead slug itself: the bridge kept
				// by a cancelled SSE heal names a slug the route never reached.
				routeSlug: stranded ? routeColl : believed,
				collections: list,
				renameNav: null,
				renamedFromSlug: stranded ? routeColl : null,
			});
			if (!target) return;
			// A user navigation already in flight would be ABORTED by our
			// goto (route props lag until commit).
			if (navigating.to) return;
			renameOverride = { collectionId: snap.id, from: routeColl, to: target };
			healStrand = null;
			// Read back the installed value: `renameOverride` is $state, so
			// the assignment wraps the literal in a reactive proxy — the raw
			// object would never compare === to it. The
			// proxy identity is stable across reads, so this is the token
			// the rejection cleanup below can safely compare.
			const bridge = renameOverride;
			// The missed SSE also means the layout's global retag never ran.
			localIndex.retagCollection(ws, snap.id, target, authStore.user?.id ?? null);
			void scope.reloadCollections(ws);
			const fresh = list.find((c) => c.id === snap.id);
			if (fresh) {
				adoptCollection(fresh, collGen);
			}
			// was noScroll alone: kit 3 has no scroll-only option (TASK-3423)
			// A dead slug cannot wait: with Chat open this closes it first (never dropped).
			chatSurface.runAfterClose(() => {
				if (!identityHeld(identity)) return false;
				return renameHeal.track(target, navigated(
					goto(`/${username}/${ws}/${target}/${itemRef}${chatSurface.searchForHeal(currentSearch())}`, {
						replaceState: true,
						reset: false,
					})
				).then((ok) => {
					// A failed/cancelled navigation (a guard cancels without rejecting)
					// must not leave the override bridging to a URL we never reached.
					// Identity compare (this heal's own bridge object) so a cancelled
					// older navigation can't clear a newer bridge to the same slug.
					// The snapshot adopted above already names the new slug, so the
					// strand is recorded for the next sync pass (BUG-5060).
					if (!ok && renameOverride === bridge) {
						renameOverride = null;
						healStrand = { collectionId: snap.id, from: routeColl };
					}
					return ok;
				}));
			});
		} catch {
			// Best-effort heal — the next sync pass retries.
		}
	}

	// ── Scroll position restoration readiness (BUG-1425) ───────────────
	// The route wrapper (`[slug]/+page.svelte`) owns `createScrollRestoration`
	// + `export const snapshot` — a SvelteKit route-module concern that can't
	// live in a child component. We compute the readiness predicate here
	// (only ItemDetail knows the loaded item's identity) and thread it back
	// to the wrapper via `onReady`, which un-parks the parked scroll offset.
	//
	// `ready` requires the loaded item's identity to match the URL ref —
	// otherwise a same-instance route change (item A → wiki-link to B → back
	// to A) would fire the restore against B's still-rendered content. The
	// match accepts the slug form, the issue ref (e.g. `TASK-123`), OR the raw
	// item UUID: `itemUrlId()` (in `#lib/types/index.ts`) prefers refs over
	// slugs when building links (so most app URLs are `/tasks/TASK-123`), but the
	// server ALSO resolves a bare item id (internal/store/items.go) and app toast
	// links use UUIDs — without the `item.id` arm a UUID route would never satisfy
	// `itemMatchesRef`, so scroll-readiness, `onIdentity`, and the collab gate
	// would silently never fire on it (BUG-1425; UUID arm added
	// for the full-page pane host's `onIdentity` guard).
	//
	// Embedded panes don't pass `onReady` — they manage their own scroll
	// container (TASK-2112), not the route-level snapshot.
	//
	// itemMatchesRef is true once the LOADED item's identity matches the
	// requested ref/slug — i.e. loadData for the current `itemSlug` has
	// resolved and we're not still rendering the PREVIOUS item mid-switch.
	// It's the switch boundary for the no-{#key} prop update: reused by
	// scrollReady AND by the collab lifecycle gate (collabKey below), so a
	// stale provider for the previous item tears down the instant `ref`
	// changes — before the new fetch resolves — instead of lingering with a
	// destroyed editor (PLAN-2105 / TASK-2112 switch-safety).
	// The workspace arm (`loadedItemWsSlug === wsSlug`) makes the switch boundary
	// workspace-aware (IDEA-2135): a reused instance navigating ws1→ws2 with the
	// same `?item=<ref>`, where both workspaces own that ref, flips the predicate
	// false the instant `wsSlug` changes — before ws2's load resolves — so
	// `collabKey`/`scrollReady`/`resolvedIdentity` and the rawMode-reset gate all
	// tighten together instead of lingering on the previous workspace's item.
	let addressNamesItem = $derived(
		item !== null &&
			(item.id === itemSlug ||
				item.slug === itemSlug ||
				`${item.collection_prefix}-${item.item_number}` === itemSlug),
	);
	// The second arm is a renamed item still open at its old slug (BUG-5575). It
	// compares the address too, so it turns false the instant that changes.
	let itemMatchesRef = $derived(
		item !== null &&
			loadedItemWsSlug === wsSlug &&
			(addressNamesItem ||
				(loadedAddress?.ref === itemSlug && loadedAddress.itemId === item.id)),
	);
	// What requests name the item by. The server no longer resolves a slug the
	// item was renamed away from, and may give it to another item, so from then
	// on it is the id. `itemSlug` stays the identity the `{#key}` blocks use: a
	// rename must not remount them.
	let requestRef = $derived(item && itemMatchesRef && !addressNamesItem ? item.id : itemSlug);
	let scrollReady = $derived(!loading && itemMatchesRef);
	// The address a rename left behind still has to open the item after a reload
	// or Back (BUG-5576), so this tab keeps which item it was.
	$effect(() => {
		if (!item || !scrollReady || addressNamesItem) return;
		retireAddress(untrack(() => authStore.userId) || '', wsSlug, itemSlug, item.id);
	});
	$effect(() => {
		onReady?.(scrollReady);
	});

	// Viewer-resource generation (PLAN-2392 / TASK-2428). A DEDICATED reactive
	// counter that advances only when the LOADED item resource actually changes
	// — the item this instance is showing, workspace included (IDEA-2135's
	// same-ref-different-workspace case), and only once it matches the requested
	// ref rather than mid-switch.
	//
	// It exists because neither of the two counters already here can be used:
	// `loadGeneration` is a plain non-reactive fence bumped by EVERY loadData()
	// — including the same-item reload after a collection schema edit — so a
	// consumer keyed on it would tear down on a refresh that changed nothing it
	// can see, and `itemGen` is bumped by every optimistic item write. The route
	// is not usable either: a collection-only or username-only URL change
	// preserves the item.
	//
	// Derived-then-observed rather than incremented at each `item = ...` site:
	// there are ~30 of those and most are same-item writes. One key comparison
	// states the rule once and cannot be forgotten by a future assignment.
	//
	// Both the rule and the effect that applies it live in
	// `#lib/attachments/viewerResource.ts*` so they are unit-testable: inline here
	// they could only be exercised through the host's props, which are handed the
	// answer and so cannot tell a correct counter from one that never moves.
	// The self-write discipline this effect needs — never read
	// `gen` in the tracked scope — is documented and pinned there.
	const viewerResource = createViewerResourceGen(() => ({
		workspaceSlug: loadedItemWsSlug,
		itemId: item?.id,
		loaded: itemMatchesRef && item !== null,
	}));

	// Resolved identity for the host's `?item == master` guard (TASK-2173). Non-
	// reactive-write $derived (CONVE-1688: the emit effect below only READS it):
	// the loaded item's {id, ref, slug} once it matches the requested ref/slug,
	// else null. `ref` is the canonical PREFIX-NUMBER the same way `itemMatchesRef`
	// computes it, so a host comparing its `?item=` target against any of the
	// three fields catches the slug-path/ref-query alias of the same item.
	let resolvedIdentity = $derived<ResolvedItemIdentity | null>(
		item !== null && itemMatchesRef
			? {
					id: item.id,
					ref: `${item.collection_prefix}-${item.item_number}`,
					slug: item.slug,
				}
			: null,
	);
	$effect(() => {
		onIdentity?.(resolvedIdentity);
	});

	let editorInstance = $state<EditorType | null>(null);

	// Shadow of the live rich editor's markdown, captured on every edit
	// (handleContentUpdate). The teardown flush (readEditorMarkdown, below)
	// falls back to this when it can't read the live editor — which is the
	// COMMON case on unmount: Svelte destroys the child <Editor> BEFORE this
	// component's top-level collab $effect cleanup runs (top-level $effects
	// are deferred to component pop(), so they sit AFTER the template render
	// effect in teardown order — confirmed by
	// src/lib/collab/teardownOrder/order.svelte.test.ts, and by TASK-2117's
	// e2e). Reading `editorInstance.storage` after `editor.destroy()` happens
	// to still return cached markdown in the current Tiptap, but that's an
	// implementation detail we must not depend on. Capturing at edit time
	// makes the flush correct-by-construction regardless of destroy order or
	// Tiptap's post-destroy behavior. Plain var, NOT $state (CONVE-1688): it's
	// a handler-only tracker; a $state written in a handler that an $effect
	// also read would wedge the effect scheduler in prod.
	let lastEditorMarkdown: string | null = null;
	// The Editor delivers markdown COALESCED (TASK-2232: serializing a large
	// document per keystroke cost 48-73 ms p95, 190-260 ms throttled). Its
	// `drain` delivers a pending change at once. READ THE SHADOW ONLY THROUGH
	// `currentEditorMarkdown()`, which drains first, so no reader sees text
	// older than the editor holds; itemDetailShadowReads.test.ts refuses any
	// other read of `lastEditorMarkdown`.
	let drainEditorUpdate: (() => void) | null = null;
	function currentEditorMarkdown(): string | null {
		drainEditorUpdate?.();
		return lastEditorMarkdown;
	}

	let editingTitle = $state(false);
	let titleDraft = $state('');
	/** Live length feedback for the title being edited (BUG-2836). */
	let titleLength = $derived(titleLengthState(titleDraft, item?.title ?? ''));
	// BUG-3115: why the title in the editor was refused. Rendered only while
	// the editor is open, so every path that closes it hides this too.
	let titleError = $state<string | null>(null);
	let titleInputEl = $state<HTMLTextAreaElement>();

	let fields = $derived<Record<string, any>>(item ? parseFields(item) : {});
	// Tags live on item.tags (a JSON-array string), NOT in the schema.
	// parseTags is defensive (tolerates empty/garbage) and dedupes
	// case-insensitively so rendering keys stay unique.
	let tags = $derived(parseTags(item));
	let tagSuggestions = $state<string[]>([]);
	let schema = $derived(collection ? parseSchema(collection) : { fields: [] });
	// Timeline change pills render a relation as the target rather than the
	// item ID it stores (BUG-2872). Built here, where the schema and the stores
	// already are, and handed to both timeline lists.
	const timelineChangeContext = createChangeContext(
		() => wsSlug ?? '',
		(key) => schema.fields.find((f) => f.key === key),
		() => scope.collections,
	);
	let settings = $derived<CollectionSettings>(collection ? parseSettings(collection) : { layout: 'balanced', default_view: 'board' });
	let layout = $derived(settings.layout);
	let quickActions = $derived<QuickAction[]>(settings.quick_actions ?? []);

	// Convert wiki-links to markdown links for the editor
	let editorContent = $derived.by(() => {
		if (!item) return '';
		return toEditorMarkdown(item.content ?? '', localIndex.getAll(wsSlug), wsSlug, username);
	});

	let contentDebounceTimer: ReturnType<typeof setTimeout> | undefined;
	// The text the armed contentDebounceTimer will save, so a refusal resend of
	// the same text can drop it rather than send it twice (TASK-2232).
	let contentDebounceMarkdown: string | null = null;
	// The save indicator counts the writes OUTSTANDING (BUG-3044): every
	// `saves.begin()` below is settled in a `finally`, so a superseded or
	// fenced-off write still counts down. `saveStatus` stays the name the SSE
	// gates read.
	const saves = new SaveTracker();
	const saveStatus = $derived(saves.status);
	// The raw body's last save failed and its text is still pending. Apart from
	// `saves`, which reports the newest write, so another field's "Saved" cannot
	// hide it. Written only by rawContentSaver's onFailedChange.
	let rawSaveFailed = $state(false);
	// Counts the loads that dropped the text the editor held, for the crash
	// keeper (BUG-5601). Plain: no effect needs to re-run on it.
	let editorTextLoad = 0;

	// Per-instance shadow of editorStore.dirty/lastSaveTime (PLAN-2154 Phase 0 /
	// R4, TASK-2156). editorStore is a module singleton — with a second
	// concurrently-mounted ItemDetail (the future full-page-host + pane, D2),
	// one instance's edits would flip the SHARED dirty flag, which the OTHER
	// instance's SSE archive/delete guards below also read. A frozen/background
	// master could then self-redirect off a pane edit it has nothing to do
	// with. localDirty/localLastSaveTime mirror every editorStore.setDirty /
	// setLastSaveTime call this instance makes (see handleContentUpdate,
	// handleRawContentUpdate, the collab/raw savers, and the load/destroy
	// resets below) so this instance's own guards can branch on ITS edits only.
	// editorStore itself is left untouched — other consumers (ChildItems,
	// +layout.svelte) still read/write it; ChildItems is rerouted to instance-
	// scoped props below, +layout.svelte's single-instance self-save
	// suppression is out of this task's scope.
	let localDirty = $state(false);
	let localLastSaveTime = $state(0);
	let deleting = $state(false);
	let restoring = $state(false);
	let rawMode = $state(false);
	// Verdict rows for the body's acceptance criteria chips (TASK-5074), written
	// only by AcceptanceVerdictFeed and read only by the <Editor> mounts.
	let acVerdicts = $state<ItemVerification[]>([]);
	// The item the touch-device Edit mode last unlocked (TASK-4988 / TASK-4990),
	// by id, so a different item is locked again without anything having to clear
	// it. The reset below also drops it on a switch and back, which the compare
	// alone would not (A unlocked, then B, then A again), and when the signed-in
	// user changes under the same mounted item, so a new user never inherits the
	// previous user's unlock.
	let bodyUnlockedFor = $state<string | null>(null);
	// Plain `let` edge trackers: the effect below must not read bodyUnlockedFor.
	let lastLockItemId: string | undefined;
	let lastLockUserId: string | undefined;
	$effect(() => {
		const id = item?.id;
		const userId = authStore.userId;
		if (id === lastLockItemId && userId === lastLockUserId) return;
		lastLockItemId = id;
		lastLockUserId = userId;
		untrack(() => {
			bodyUnlockedFor = null;
		});
	});
	// Pane ⋯ overflow (PLAN-2290 Phase 4 PR B): graph / move / share /
	// delete consolidate here per the mock; 'move' and 'delete' are
	// drill-down views inside the same panel (LaneActionsMenu precedent).
	// 'delete' is the destructive-confirm step — it replaced the inline
	// `.delete-confirm` band that used to live in `.meta-actions`, which
	// couldn't survive a 360px pane (PLAN-2326 DR-6). It doubles as the
	// armed-confirmation state, so it MUST be reset wherever an
	// item-scoped control is dismissed (item switch, peek freeze, close).
	let paneMenuOpen = $state(false);
	let paneMenuTrigger = $state<HTMLElement | undefined>(undefined);
	let paneMenuView = $state<'root' | 'move' | 'delete'>('root');
	let moving = $state(false);
	let itemLinks = $state<ItemLink[]>([]);

	/**
	 * The links refresh this pane still owes after a failure (BUG-2992; the
	 * schedule, and why the sync cursor cannot carry it, are in `linksRetry.ts`).
	 * The attempt is `retryLinks`, declared beside the helper that records the
	 * debt.
	 */
	const linksRetry = createLinksRetry((target) => retryLinks(target));
	let workspaceMembers = $state<{ user_id: string; user_name: string; user_email: string; role: string }[]>([]);
	// The History tab's feed, mirrored out of a HEADLESS <ItemTimeline> that
	// fetches only HISTORY_KINDS (PLAN-2348 U3). The comments <ItemTimeline>
	// on Details fetches only comments. They were one feed (IDEA-2843), and a
	// comment-heavy item's History then opened on a page of comments it drops,
	// painting nothing but "Load more". Two instances, one composer: SSE is
	// the shared sseService, so the second subscription is one more listener.
	let timelineFeed = $state<TimelineFeed | undefined>(undefined);
	// The owning <ItemTimeline>, so the selection toolbar can quote into its
	// composer (IDEA-2843). Rebinds on the comments section's {#key itemSlug}
	// remount, which is what keeps a quote from landing in the previous item's
	// composer after a switch.
	let timelineRef = $state<
		| {
				quoteIntoComposer: (markdown: string) => boolean;
				revealComment: (id: string) => Promise<'found' | 'missing' | 'aborted'>;
		  }
		| undefined
	>();

	let shareDialogOpen = $state(false);
	let editCollectionOpen = $state(false);

	// Per-item dependency graph drawer (PLAN-1780 / TASK-1784). The renderer
	// (and its dagre layout lib) are dynamically imported on first open so they
	// stay out of the item-page bundle.
	let showGraph = $state(false);

	// ── Pane tabs (PLAN-2290 Phase 4 / TASK-2294) ─────────────────────────
	// Details / Relationships / Activity / Versions. HARD RULE: panels are
	// CSS-hidden (`.tab-hidden`), NEVER `{#if}`-unmounted — the collab
	// editor, ChildItems/ItemTimeline SSE subscriptions, and BacklinksPanel's
	// count callback all carry mount-time side effects that must survive tab
	// switches (see the section-map recon on TASK-2294). Tab switching stays
	// interactive while `peeking` (view-only, side-independent — same class
	// as star/quick-action prompts). Resets to Details on item switch so a
	// retargeted pane never opens on a stale tab.
	type PaneTab = 'details' | 'relationships' | 'history';
	let activeTab = $state<PaneTab>('details');
	// Stable per-instance suffix so tab/panel aria-controls pairs stay unique
	// when TWO ItemDetail instances mount (full-page master + docked pane).
	const uid = $props.id();
	const PANE_TABS: Array<{ id: PaneTab; label: string }> = [
		{ id: 'details', label: 'Details' },
		{ id: 'relationships', label: 'Relationships' },
		{ id: 'history', label: 'History' }
	];
	// PLAN-2348 U3: the History tab's events, grouped from the one feed. The
	// tab's count is this length, so it counts what the tab shows.
	const historyRows = $derived(groupHistory(timelineFeed?.entries ?? []));

	// The action-bar jump buttons scroll to sections that may live in a
	// hidden tab: switch first, let the panel become visible, then scroll.
	async function jumpToSection(tab: PaneTab, anchorId: string) {
		activeTab = tab;
		await tick();
		document.getElementById(anchorId)?.scrollIntoView({ behavior: 'smooth' });
	}

	// Phones collapse the properties to one row in every layout, so the body
	// starts on the first screen. The rows are hidden with CSS only, never unmounted: an unsaved
	// draft and a pending save live in them, and print shows them all. The
	// reader's choice belongs to this item, is not stored, and resets with
	// activeTab below. It writes nothing, so viewers have it too.
	let propsOverride = $state<boolean | undefined>(undefined);
	const propsOpen = $derived(!viewport.isPhone || (propsOverride ?? false));
	const keptFieldKey = $derived(
		(schema.fields.find((f) => f.key === 'status') ?? schema.fields.find((f) => !f.computed))?.key,
	);

	// Item switch (the no-{#key} A→B retarget) lands on Details — mirrors
	// the fields/data-panels {#key itemSlug} remounts. Guarded write: only
	// touches activeTab when the slug actually changed (no read-write loop;
	// lastTabSlug is a plain let, not $state).
	let lastTabSlug: string | undefined;
	$effect(() => {
		if (itemSlug !== lastTabSlug) {
			lastTabSlug = itemSlug;
			activeTab = 'details';
			propsOverride = undefined;
		}
	});
	// The graph focuses by issue ref (e.g. TASK-5); null when the item has no
	// number (shouldn't happen, but gates the button so we never focus on '').
	let graphFocusRef = $derived(item ? formatItemRef(item) : null);
	let ItemGraphComp = $state<
		typeof import('#lib/components/graph/ItemGraph.svelte').default | null
	>(null);
	let graphLoadError = $state(false);
	async function ensureGraphComp() {
		if (!ItemGraphComp) {
			try {
				ItemGraphComp = (await import('#lib/components/graph/ItemGraph.svelte')).default;
			} catch {
				graphLoadError = true;
			}
		}
	}
	// ?graph=1 is the SINGLE SOURCE OF TRUTH for the drawer's open state, so it
	// follows navigation, browser back/forward, and search-param-only URL changes
	// uniformly — and data refreshes (which don't touch the URL) never affect it.
	// This effect only reads the URL and writes showGraph; the lazy component load
	// is deferred to a microtask so reading ItemGraphComp inside ensureGraphComp
	// isn't captured as a dependency of this effect.
	$effect(() => {
		// Embedded panes drive the drawer from local `showGraph` state and
		// never touch the collection route's URL (see setGraphParam below) —
		// so this URL-watching effect is full-page-only.
		if (embedded) return;
		const wantGraph = page.url.searchParams.get('graph') === '1';
		if (wantGraph) {
			graphLoadError = false;
			showGraph = true;
			void Promise.resolve().then(ensureGraphComp);
		} else {
			showGraph = false;
		}
	});
	// ?comment=<id> (TASK-5031): a Needs You mention link. Once the item and
	// its comments timeline are up, switch to Details and reveal the comment.
	// Full-page only, like ?graph above. Keyed per item+comment in a plain let
	// so each target is jumped to once per visit; a URL without a target
	// clears it, so coming back to the same link jumps again. Never reads
	// activeTab (it writes it, and reading it here would self-invalidate the
	// effect).
	const commentTarget = $derived(embedded ? null : commentTargetFromUrl(page.url));
	let lastCommentJump = '';
	$effect(() => {
		const id = commentTarget;
		if (!id) {
			lastCommentJump = '';
			return;
		}
		const ref = timelineRef;
		const matched = itemMatchesRef;
		const jumpItem = item;
		if (!id || !ref || !matched || !jumpItem) return;
		const key = `${jumpItem.id}:${id}`;
		if (key === lastCommentJump) return;
		lastCommentJump = key;
		untrack(() => {
			activeTab = 'details';
			const itemId = jumpItem.id;
			const identity = captureIdentity();
			void ref.revealComment(id).then((result) => {
				if (!identityHeld(identity) || item?.id !== itemId) return;
				if (result === 'missing') toastStore.show("Couldn't find that comment. It may have been deleted.", 'info');
			});
		});
	});
	// Toggle the drawer by changing the param; the effect above reflects it.
	// Uses replaceState — an ephemeral drawer toggle deliberately doesn't push a
	// history entry. No-op when already in the desired state to avoid a redundant
	// navigation (e.g. clicking open while already deep-linked with ?graph=1).
	function setGraphParam(open: boolean) {
		// Embedded: the drawer is local component state so it never lands a
		// `?graph=1` param on the COLLECTION url (where loadUrlFilters would
		// misread it as a phantom schema-field filter). Mirror the full-page
		// side effects (lazy component load, error reset) locally instead.
		if (embedded) {
			if (showGraph === open) return;
			showGraph = open;
			if (open) {
				graphLoadError = false;
				void Promise.resolve().then(ensureGraphComp);
			}
			return;
		}
		// The drawer is derived from page.url, so a held write would not open it: close Chat first.
		if (chatSurface.closeThen(() => setGraphParam(open))) return;
		const has = page.url.searchParams.get('graph') === '1';
		if (has === open) return;
		const url = new URL(page.url.href);
		if (open) url.searchParams.set('graph', '1');
		else url.searchParams.delete('graph');
		// This same-page toggle can PRESERVE an open pane's `?item=` (on the
		// full-page host, Q1/Phase 2), so re-emit the current `page.state` to
		// keep the pane depth+ownership stamp intact — a bare replaceState would
		// blank it and desync the close arithmetic (PLAN-2154 R13). A no-op when
		// there's no pane state to carry.
		goto(url, { replaceState: true, reset: false, state: page.state });
	}
	function openGraph() {
		setGraphParam(true);
	}
	function closeGraph() {
		setGraphParam(false);
	}
	// Retry the lazy component import after a load failure. The ?graph param is
	// already set (the drawer is open showing the error), so setGraphParam would
	// no-op — re-run the import directly.
	function retryGraphLoad() {
		graphLoadError = false;
		void ensureGraphComp();
	}
	// Build an item URL for the graph's open links. Rendered as real <a href> in
	// ItemGraph so cmd/ctrl-click opens in a new tab; a plain click is a normal
	// SvelteKit navigation, and the new route (no ?graph) closes the drawer via
	// the URL-watching effect.
	function graphItemHref(ref: string, collection?: string): string {
		return `/${username}/${wsSlug}/${collection ?? effectiveCollSlug}/${ref}`;
	}
	// The dependency-graph drawer routes ESC through the shared escape stack as
	// the highest-priority (innermost) layer — for BOTH the embedded pane AND the
	// full-page (non-embedded) master. One ESC closes exactly one layer, composing
	// with the pane + list-focus layers (PLAN-2105 / TASK-2118). The full-page
	// master USED to keep its own `window` keydown listener on the assumption that
	// "there's no pane/list contention on the full-page route" — but the full-page
	// pane host (PLAN-2154 / TASK-2174) now mounts a pane beside a non-embedded
	// master, and an uncoordinated window listener double-closed the master graph
	// alongside the pane's own depth-aware ESC (it ignored preventDefault, text-
	// edit / open-dialog / held-key guards, and the pane's precedence). Registering
	// in the stack instead fixes that: the host's single top-level keydown
	// (`handleHostKeydown` → `runTopEscape`) invokes it, exactly as the collection
	// host does for the embedded pane. Only the `[collection]/[slug]` route mounts
	// a non-embedded ItemDetail, and it owns that top-level listener, so there is
	// no full-page surface left without one.
	$effect(() => {
		if (!showGraph) return;
		return pushEscapeHandler(() => {
			closeGraph();
			return true;
		}, ESCAPE_PRIORITY.graphDrawer);
	});

	// On a phone the workspace header already carries Back and the item's ref, so
	// the pane takes the full page's breadcrumb row and no buttons of its own
	// (TASK-5313). Home, Needs you and Agenda have no Back in their header: a pane
	// there keeps its own.
	const phonePane = $derived(embedded && viewport.isMobile && !!page.params.workspace);

	// ── Embedded pane chrome (PLAN-2105 / TASK-2113) ───────────────────
	// The embedded pane hides the full-page breadcrumb, so ItemDetail
	// renders its own compact header (expand ⤢ / popout ↗ / collapse ✕).
	// The expand + popout targets are built from the LOADED item's OWN
	// collection (effectiveCollSlug — cross-collection-safe) so a stale or
	// hand-crafted ?item= pointing at a different collection still resolves
	// to the correct full-page route. itemUrlId() is the SAME vocabulary the
	// full-page [slug] route resolves, so ?item= and the full-page URL share
	// one ref (PLAN-2105).
	let fullPageUrl = $derived(
		item ? `/${username}/${wsSlug}/${effectiveCollSlug}/${itemUrlId(item)}` : '',
	);
	// Expand ⤢ — leave the pane for the full-page route (a real navigation;
	// the pane unmounts as ?item= drops out of the URL).
	function expandToFullPage() {
		if (!item) return;
		goto(fullPageUrl);
	}
	// Pane-close ESC is registered by the PaneHost shell that mounts this
	// component embedded (BUG-3148): ItemDetail loads on demand, so a handler
	// registered here did not exist yet for the first moments of a cold open.
	let editCollectionSection = $state<'general' | 'fields' | 'display' | 'actions' | undefined>(undefined);
	let agentRoles = $state<AgentRole[]>([]);
	// The rows the collapsed panel hides: the other fields, Tags, and the
	// assignment rows that are rendered.
	const hiddenRowCount = $derived(
		schema.fields.length - (keptFieldKey === undefined ? 0 : 1) + 1
			+ (workspaceMembers.length > 0 ? 1 : 0) + (agentRoles.length > 0 ? 1 : 0),
	);
	let childItemIds = $state<Set<string>>(new Set());
	let hasChildren = $state(false);
	let copied = $state(false);

	// PLAN-1593 / TASK-1596: count of inbound `[[...]]` references to
	// this item, surfaced as a mention badge near the title. Driven by
	// BacklinksPanel via its onCountChange callback so the badge and
	// panel stay consistent — when the panel loads zero rows it
	// notifies us and the badge hides.
	let backlinksCount = $state(0);
	let commitmentSnapshot = $state.raw<{ identity: number; snapshot: ItemCommitmentSnapshot } | null>(null);
	// TASK-4600: the header's "+ Add date" opens the commitment panel's dialog.
	// The panel owns the dialog and every write; this flag is all it hands down.
	let addDateOpen = $state(false);
	// Offered only from the current identity's snapshot of THIS item: no
	// commitment, and the server's editable hint. Absent, stale or failed hides it.
	const canAddDate = $derived.by(() => {
		const published = commitmentSnapshot?.identity === identityKey ? commitmentSnapshot.snapshot : null;
		// A peeking master is view-only (TASK-2172), like every other edit surface here.
		return !peeking && !!published && published.view === null && published.editable === true
			&& published.wsSlug === wsSlug && published.itemSlug === requestRef && published.itemId === item?.id
			&& published.authEpoch === authStore.identityEpoch;
	});

	const commitmentPanelMounted = $derived(item && itemMatchesRef && visibility.seenVisible);
	const addDatePending = $derived.by(() => {
		const published = commitmentSnapshot?.identity === identityKey ? commitmentSnapshot.snapshot : null;
		return !peeking && canEdit && commitmentPanelMounted && (!published
			|| published.wsSlug !== wsSlug || published.itemSlug !== requestRef || published.itemId !== item?.id
			|| published.authEpoch !== authStore.identityEpoch
			|| (published.view === undefined && !published.failed));
	});

	// Drives BottomSheet vs popover branching for mobile-only surfaces on this
	// page (currently the "Move to…" menu) via the shared breakpoint store
	// (TASK-2028).

	async function handleCopyRef() {
		if (!item) return;
		const targetItem = item;
		const gen = loadGeneration;
		const ref = formatItemRef(targetItem);
		if (!ref) return;
		const success = await copyToClipboard(ref);
		// Don't flip the "Copied!" checkmark on a different item if the pane
		// switched during the async clipboard write.
		if (success && !switchedAway(targetItem, gen)) {
			copied = true;
			setTimeout(() => {
				if (!switchedAway(targetItem, gen)) copied = false;
			}, 1500);
		}
	}
	let relationshipGroups = $derived(item ? buildRelationshipGroups(item, itemLinks, childItemIds) : []);
	let codeContext = $derived(item?.code_context ?? null);
	// isOwner comes from the workspace scope's /me answer (PLAN-1100 /
	// TASK-1101, TASK-4902). workspaceMembers is still loaded for the assignee
	// dropdown.
	let isOwner = $derived(scope.isOwner);
	// Archived ("soft-deleted") items are returned read-only by the API
	// (HTTP 200 with deleted_at populated) so they can be reviewed and
	// restored. TASK-1829.
	let isArchived = $derived(!!item?.deleted_at);
	// Per-item edit predicate (PLAN-1100 / TASK-1105). Mirrors the server's
	// ResolveUserPermission cascade: owner → item grant → collection grant
	// → role + visibility. Drives title / content / FieldEditor / delete /
	// status affordance gating below. Folds in the archived gate (TASK-1829)
	// so every edit affordance disables while the item is archived.
	let canEdit = $derived(item && !item.deleted_at ? scope.canEditItem(item) : false);
	// Restore requires edit permission server-side, independent of the
	// archived gate that forces canEdit false — otherwise the Restore CTA
	// would render for read-only viewers and just 403 on click.
	let canRestore = $derived(item ? scope.canEditItem(item) : false);
	// PLAN-2154 Phase 2 / D2 / R12 (TASK-2172): the master-freeze gate. Every
	// local/user-originated mutation surface below (title / fields / assign /
	// move / delete / relationships / ChildItems / raw editor / editor mutation
	// UI / timeline) gates on this instead of raw `canEdit`, so a peeking master
	// (full-page host with a pane open) is a complete read-only freeze while its
	// collab provider stays LIVE. Single source of truth: `computeMutationsEnabled`
	// (unit-tested). `peeking` defaults false → `mutationsEnabled === canEdit` for
	// every non-host caller (byte-identical).
	let mutationsEnabled = $derived(computeMutationsEnabled(canEdit, peeking));
	// Touch-device read mode (TASK-4988 / TASK-4990): with the preference on and
	// a coarse PRIMARY pointer (viewport.isCoarsePointer, not uiStore.isTouch, so
	// a touch laptop stays a fine-pointer device), the body is read-only until
	// unlocked for this item via the floating Edit button or a double-tap on the
	// body. It rides the editor's existing reactive freeze (`editable` below):
	// the same editor and Y.Doc stay alive, so nothing is remounted and the
	// document shape is untouched.
	let bodyReadMode = $derived(
		computeBodyReadMode({
			pref: touchEditSetting.editButton,
			coarse: viewport.isCoarsePointer,
			canEdit,
			rawMode,
			unlocked: !!item && bodyUnlockedFor === item.id
		})
	);

	// A tap on a link in a body that cannot be edited (a viewer's, or one held
	// read-only above). Decided on the parsed URL by `planReadonlyLinkTap`. An
	// external link opens as a comment link does: a new tab with rel
	// noopener noreferrer, the same `window.open` call as the link popover's Open
	// and the pull-request chip.
	function handleBodyLinkTap(e: MouseEvent, href: string) {
		const plan = planReadonlyLinkTap(e, href, {
			hasOnOpenTarget: !!paneOpenTarget,
			wsSlug,
			collectionPrefixes: collectionPrefixMap,
			base: currentHref()
		});
		switch (plan.kind) {
			case 'pane':
				paneOpenTarget?.({ href: plan.href });
				break;
			case 'goto':
				void goto(plan.href);
				break;
			case 'external':
				window.open(plan.href, '_blank', 'noopener,noreferrer');
				break;
			case 'assign':
				window.location.assign(plan.href);
				break;
			default:
				break;
		}
	}

	// PLAN-2392 DR-8 (TASK-2421): this mount's identity on the module-global
	// attachment event bus. The pane host mounts ItemDetail MORE THAN ONCE at
	// a time (a master plus a peeked pane), so an open-panel event addressed
	// only by `itemId` would be consumed by BOTH — two panels for one tap, and
	// one of them permissioned by the wrong host's `mutationsEnabled`.
	//
	// ONE token per host, not one per component: it is passed to every
	// attachment surface this host owns — the strip, the body Editor, and
	// every CommentEditor under ItemTimeline — so all of them address THIS
	// mount and nothing else does. Deliberately a plain `const`, not `$state`
	// or `$derived`: it must be stable for the whole mount, including across
	// the no-{#key} A→B item switch this pane is built around. (The `itemId`
	// half of the address changes with the item; the token does not, and does
	// not need to — the pair is what disambiguates.)
	const attachmentHostToken = createAttachmentHostToken();

	// The pane can still show the previous item while the next one loads.
	const attachmentItemId = $derived(
		mutationsEnabled && !isArchived && wsSlug && itemMatchesRef ? item?.id : null
	);
	let attachmentInput = $state<HTMLInputElement>();
	let dropZone = $state<'header' | 'fields' | 'strip' | null>(null);

	/** A dragged tile is the body's to take, even if the browser adds Files for its image. */
	function carriesFiles(event: DragEvent) {
		const types = event.dataTransfer?.types;
		return !!types?.includes('Files') && !types.includes(PAD_ATTACHMENT_DRAG_MIME);
	}

	function attachFiles(files: FileList | null) {
		if (attachmentItemId && files?.length) {
			void uploadFilesToItem(wsSlug, attachmentItemId, Array.from(files));
		}
	}

	function handleAttachmentDrag(event: DragEvent, zone: 'header' | 'fields' | 'strip') {
		if (!attachmentItemId || !event.dataTransfer || !carriesFiles(event)) return;
		event.preventDefault();
		event.dataTransfer.dropEffect = 'copy';
		dropZone = zone;
	}

	function handleAttachmentLeave(event: DragEvent) {
		if (event.relatedTarget instanceof Node && (event.currentTarget as HTMLElement).contains(event.relatedTarget)) return;
		dropZone = null;
	}

	function handleAttachmentDrop(event: DragEvent) {
		dropZone = null;
		if (!attachmentItemId || !event.dataTransfer || !carriesFiles(event)) return;
		event.preventDefault();
		attachFiles(event.dataTransfer.files);
	}

	/**
	 * Archive → restore, announced on the attachment bus (BUG-2509).
	 *
	 * While an item is archived the server 404s its attachments (DR-13), so any
	 * attachment surface that PROBES inside that window observes exactly what a
	 * deletion produces and latches it as permanent. The strip and the timeline
	 * already reconcile this themselves — they take `parentArchived` as a prop and
	 * carry their own epoch + no-store re-probe (`ItemTimeline`'s
	 * `pendingRestoreNoStore`). The editor NodeViews could not: their latch is
	 * closure-private state inside a Tiptap view, unreachable from a prop, so they
	 * needed a channel. This is that channel's one emitter.
	 *
	 * WHY THE EMIT IS NEEDED AT ALL WHEN THE EDITOR REMOUNTS: `canEdit` is forced
	 * false while archived (see above), so an edit-permissioned user's restore
	 * flips the content branch and builds a FRESH editor — which does not help,
	 * because the shared HEAD cache memoized the archived window's 404 for the
	 * page lifetime and the new NodeViews read it on construction. The announce
	 * drops that cache as well as signalling the mounted views; both halves have
	 * their own population (see `announceAttachmentParentRestored`).
	 *
	 * The decision is NOT an edge on the local level — see `archivedItemRegistry`
	 * for why a per-mount latch both over- and under-fires (it announces on every
	 * navigation away from an archived item, and misses a restore that happens
	 * while the pane is showing something else). The registry is keyed by item and
	 * outlives the mount; this effect is its adapter.
	 *
	 * `untrack` + no `$state` written here: a `$state` read AND written inside one
	 * tracked scope self-depends, which aborts the flush and silently strands
	 * unrelated reactivity nearby (CONVE-1688).
	 */
	$effect(() => {
		const matched = itemMatchesRef;
		const archived = isArchived;
		const id = item?.id ?? '';
		const ws = wsSlug;
		untrack(() => {
			const { restoredItemId } = reconcileArchivedState({ matched, archived, itemId: id });
			// Only the restore direction is announced. An ARCHIVE needs none: the
			// surfaces that must react to it already take it as a prop, and a
			// NodeView that has not probed yet gets an honest 404 on its own.
			if (!restoredItemId || !ws) return;
			announceAttachmentParentRestored(ws, restoredItemId);
		});
	});

	/**
	 * The editor's LIVE markdown, or null when there is no live editor to
	 * read. Consumed by every attachment surface that warns "this file is
	 * still used in this item's content" — the strip's tile delete and the
	 * options panel's (TASK-2423).
	 *
	 * The persisted `item.content` lags the editor by design (written on
	 * flush, not per keystroke), so an image inserted moments ago wouldn't
	 * trip that warning for exactly the attachment a user is most likely to
	 * delete by mistake. Callers fall back to `item.content` when this
	 * returns null.
	 */
	// ── Offline edits a reload discarded (TASK-2199) ─────────────────────────
	// A reconnect can't always carry a tab's offline edits: a force_refresh
	// (the server pruned or rebuilt the op-log while the tab was away), a stale
	// cursor=0, or an overflowing pre-anchor buffer rebuilds the editor from
	// the server's text, and old-doc updates can't be applied to the new doc.
	// So the tab's version is captured before the rebuild and handed back:
	// a notice with Copy, never a write over the server's text. Until it is
	// copied or dismissed, leaving the item or closing the tab asks first.
	let offlineRecovery = $state<OfflineRecovery | null>(null);

	// In-app navigation (another item, another page) with offline edits still
	// at risk asks first. Closing or reloading the tab is the beforeunload
	// handler's job, so a 'leave' navigation is left to it.
	beforeNavigate((nav) => {
		// A shallow navigation (Chat over the item) leaves the editor mounted.
		if (nav.shallow) return;
		if (nav.type === 'leave') return;
		const question = leaveQuestion({
			// BUG-3556: also typing on a socket that closed unconfirmed, or
			// resent after a failed op-log append.
			unsentLocalEdits: collabProvider?.editsAtRiskOnClose ?? false,
			recovery: offlineRecovery
		});
		if (!question) return;
		if (!confirm(question)) {
			nav.cancel();
			return;
		}
		offlineRecovery = null;
	});

	function liveEditorMarkdown(): string | null {
		if (!editorInstance || editorInstance.isDestroyed) return null;
		try {
			return (editorInstance.storage as any).markdown?.getMarkdown?.() ?? null;
		} catch {
			return null;
		}
	}
	/**
	 * The PERSISTED item body as a stable getter (TASK-2474). The strip and panel
	 * host take the raw value inline (`itemContent`), but the viewer toolbar's
	 * contract is the panel's getter pattern — `getItemContent?: () => string |
	 * null` — so it reads through this. `itemMatchesRef`-gated exactly as the
	 * value form is, so a mid-switch read returns null rather than the outgoing
	 * item's content.
	 */
	function itemPersistedMarkdown(): string | null {
		return (itemMatchesRef ? item?.content : null) ?? null;
	}
	// THE ROUTE IS THE LOAD'S ONLY TRIGGER (BUG-3192). The three reads below are
	// the effect's whole dependency set; `loadData` runs under `untrack`.
	//
	// It used to run in this effect's tracking scope, so every reactive read in
	// its synchronous prefix was a dependency too. `localIndex.bootstrap()` is
	// called in that prefix and reads the workspace's `bootstrapState`, then
	// writes it — `'cold'` → `'loading'` before its first await, `'loading'` →
	// `'ready'` when the index lands — and each write re-ran this effect. A cold
	// item page fetched the item and its collection three times (runs measured
	// at 447, 466 and 1017 ms). Untracking the call alone would have hidden that
	// AND the route with it; the identity stays explicit so navigating between
	// items still reloads (itemDetailLoadsOnce.svelte.test.ts).
	$effect(() => {
		const ws = wsSlug;
		const coll = collSlug;
		const slug = itemSlug;
		if (ws && coll && slug) {
			untrack(() => loadData());
		}
	});

	// AN IDENTITY CHANGE IS A LOAD on this surface (BUG-3084 checkpoints 32-33). `loadData` bumps the load, item and collection generations,
	// so every continuation fenced by `switchedAway` or a generation check is
	// refused by construction, and it resets the transient page state — and it
	// is the recovery: the item reloads for whoever is signed in now, so the pane
	// keeps working instead of latching.
	//
	// Fires on every transition `notifyIdentityChange` reports: a sign-in from
	// anonymous (which does not reload the tab), a sign-out (whose own
	// navigation tears this down, after the pre-navigation window), and a swap
	// (which reloads the tab, after the pre-reload window). Without a route
	// there is nothing to load. With the item no longer visible — a sign-out on
	// a private item — the load lands in its error state like any failed load.
	//
	// EXPLICIT, not a side effect of a tracked read: the epoch read in
	// `loadData` used to make the effect above depend on it, which reloaded by
	// accident and would reload TWICE beside this listener. It is untracked
	// there now, and the guard holds both halves.
	const stopIdentityLoad = authStore.onIdentityChange((previousUserId) => {
		// BUG-3571 part 2: FIRST, before anything below drops or reloads state:
		// text the previous user had not saved is kept in this browser under
		// THEIR id. Nothing else can save it now (every write path refuses a
		// changed epoch, rightly), and the kept-draft offer gives it back to
		// them alone on their next open. A sign-in from anonymous has no
		// previous user and keeps nothing.
		if (previousUserId) keepAtRiskText(previousUserId);
		if (!(wsSlug && collSlug && itemSlug)) return;
		// The member and role lists are cached per workspace, and the load below
		// would otherwise reuse the previous identity's (BUG-3084).
		cachedMembers = null;
		cachedMembersWs = null;
		cachedRoles = null;
		cachedRolesWs = null;
		// Retire the collab context BEFORE anything re-runs its effect: its
		// cleanup is where the old draft would be flushed.
		if (activeCollabContext) activeCollabContext.retired = true;
		identityKey++;
		addDateOpen = false;
		loadData();
		void loadTagSuggestions(wsSlug);
	});
	onDestroy(stopIdentityLoad);

	// A failed load retries when the connection returns (TASK-5298). A healthy
	// page must not reload: it may hold an open editor and unsaved text.
	const stopRecoveryLoad = onConnectivityRecovered(() => {
		if (!(wsSlug && collSlug && itemSlug)) return;
		// Sent before the server came back, so it may still fail: ask again.
		if (loading) return Promise.resolve(false);
		if (!error || errorIsNotFound) return;
		const route = routeKey;
		return loadData().then(() => route !== routeKey || !error);
	});
	onDestroy(stopRecoveryLoad);

	// Surface the item's ref (e.g. IDEA-592) in the browser tab title.
	// Clear the section so the format reads "{REF} · {Workspace} · Pad".
	//
	// Title precedence (PLAN-2105 / TASK-2112): the paned item's title WINS
	// the tab title while a pane is open. This effect owns the title whenever
	// ItemDetail is mounted — full-page (the only writer) and embedded alike.
	// The collection page gates its OWN title writer on `!openItemRef`, so it
	// yields while the pane is mounted and reclaims the tab title the instant
	// the pane closes and this component unmounts. (Embedded ItemDetail is
	// only ever mounted when `?item=` is set, so the two never write at once.)
	//
	// R11 (TASK-2172): on the full-page host a peeking master and its embedded
	// pane are BOTH mounted ItemDetail instances that would write the tab title.
	// The pane wins — so the peeking master yields here (mirrors the collection
	// page's `!openItemRef` gate). `peeking` defaults false, so the non-host
	// full-page view still owns the title exactly as before.
	// Derive primitive ref/id so refetching the same item on SSE item_updated
	// does not re-run the title effect and clear the accumulated unread count.
	let titleItemRef = $derived(item ? (formatItemRef(item) || null) : null);
	let titleItemId = $derived(item?.id ?? null);
	$effect(() => {
		if (peeking) return;
		titleStore.setPageTitle({
			section: null,
			item: titleItemRef,
		});
		const unreadId = titleItemId;
		untrack(() => tabUnread.setTarget(unreadId));
		return () => {
			tabUnread.release(unreadId);
		};
	});

	// PLAN-2154 Phase 2 (TASK-2172): master-freeze TRANSITION effects.
	//   • Peeking BEGIN (R6): the raw-markdown editor goes read-only, but a save
	//     it queued just BEFORE the freeze is still sitting in the
	//     `rawContentSaver` debounce. Drain it synchronously (flushNow) and
	//     cancel the debounce so no REST `item.content` write lands mid-freeze.
	//     Also close any open in-place title edit so its textarea can't linger
	//     editable behind the freeze.
	//   • Peeking END (R9): the master never re-runs loadData on pane close, so
	//     it must reclaim the shared `collectionStore.activeItem` the pane's
	//     clear-if-owner teardown nulled — otherwise layout self-save suppression
	//     and ChildItems.defaultCollSlug degrade.
	// Only `peeking` is a tracked dep — `wasPeeking` is a plain prev-flag (not
	// $state, so CONVE-1688 doesn't apply) and `item`/saver reads are untracked.
	// For non-host callers `peeking` is constant false, so this runs once at
	// mount and does nothing (byte-identical).
	let wasPeeking = false;
	$effect(() => {
		const nowPeeking = !!peeking;
		const began = !wasPeeking && nowPeeking;
		const ended = wasPeeking && !nowPeeking;
		wasPeeking = nowPeeking;
		if (began) {
			untrack(() => {
				// Freeze blocks NEW edits (HT-2176 Option A). Dismiss any open
				// mutation surface so no new edit can be COMPLETED while peeking —
				// an in-place title edit and the share / edit-collection / move /
				// add-relationship menus. A debounced save the user INITIATED before
				// the pane opened is deliberately NOT touched here: it completes
				// normally (it persists the master's own pre-pane content, doesn't
				// collide with the pane, and — confirmed — never tears down the
				// collab provider). TASK-2172.
				editingTitle = false;
				shareDialogOpen = false;
				editCollectionOpen = false;
				paneMenuOpen = false;
				paneMenuView = 'root';
				showAddLink = false;
				addDateOpen = false;
			});
		} else if (ended) {
			untrack(() => {
				// Un-peek: this side is now the active/editable one, so it reclaims the
				// shared activeItem (R9). Nothing to re-flush — under Option A pre-pane
				// saves already completed on their own while peeking; the freeze only
				// ever blocked NEW edits. Gate on `itemMatchesRef` (PLAN-2179 / TASK-2181): during a retarget (a drill that flips this side active
				// while `ref` already points at the NEXT item but `item` still holds the
				// previous one) reclaiming `item` would point activeItem at a stale item.
				// Skip until the load resolves — loadData's now-unfrozen `!peeking`
				// setActiveItem then claims the freshly-loaded item.
				if (item && itemMatchesRef) {
					collectionStore.setActiveItem(item);
					activeItemOwnedId = item.id;
					// This side owns the singleton editorStore now too — restore its
					// scalars from THIS instance's own shadow so +layout's self-save
					// suppression reads the ACTIVE side's real dirty/save state, not the
					// side we just froze (PLAN-2179 / TASK-2181). Mirrors the
					// load-time / teardown ownership gates.
					editorStore.setDirty(localDirty);
					editorStore.setLastSaveTime(localLastSaveTime);
				}
			});
		}
	});

	// Sync coordinator — refresh item data on tab resume
	let unsubscribeSync: (() => void) | null = null;
	let unsubscribeSSE: (() => void) | null = null;
	let unsubscribeBeforePrint: (() => void) | null = null;

	// Print header/footer state (PLAN-620 / TASK-623). Initialized on mount
	// and refreshed on `beforeprint` so the printed page reflects the
	// actual moment of print, not whenever the page last loaded.
	let printDate = $state('');
	let printUrl = $state('');

	function refreshPrintMeta() {
		if (typeof window === 'undefined') return;
		printDate = new Date().toLocaleDateString(undefined, {
			year: 'numeric',
			month: 'long',
			day: 'numeric'
		});
		printUrl = currentHref();
	}

	onMount(() => {
		refreshPrintMeta();
		const handler = () => refreshPrintMeta();
		window.addEventListener('beforeprint', handler);
		unsubscribeBeforePrint = () => window.removeEventListener('beforeprint', handler);

		// Live SSE updates for THIS item's title / fields / archive state.
		// Mirrors the onSync handler below — same edit-conflict guards
		// (saveStatus / editingTitle) and same content-preservation
		// pattern (the editor owns content; replacing it would clobber
		// in-flight edits). The detail page previously had no live
		// subscription, so title/field changes from another client (or
		// session) didn't propagate until a manual refresh — TASK-1243.
		//
		// Comments, reactions, timeline events, and child-item updates
		// already have their own subscriptions inside ItemTimeline.svelte
		// and ChildItems.svelte respectively — we
		// only handle item_updated / item_archived / item_restored for
		// the parent item itself here.
		//
		// KNOWN LIMITATION: live content-sync is intentionally NOT handled.
		// Replacing item.content while the editor is mounted would clobber
		// the user's in-flight document. A proper fix needs editor-dirty-
		// state integration; tracked separately.
		unsubscribeSSE = sseService.onItemEvent(async (event) => {
			// The load this event arrived under (BUG-3084). The
			// collection branch awaits a fetch and then captures `itemGen` for
			// its item refresh, so an identity change inside that fetch was
			// invisible to the item fence; the identity listener's load bumps
			// this, and every await below is checked against it.
			const callbackGen = loadGeneration;
			// BUG-2265 sibling broadcast: another ItemDetail / collection page
			// changed THIS collection's settings/schema. This instance holds
			// its OWN independent `collection` snapshot (the full-page pane
			// host renders a master + a pane, each with its own copy), so
			// refresh it here — a subsequent quick-action / edit save then
			// sends a fresh expected_updated_at instead of clobbering the
			// sibling's write. `collection_updated` carries no item_id, so this
			// branch must run BEFORE the item-id guard below.
			if (event.type === 'collection_updated') {
				const snap = collection;
				// Match by STABLE id, not slug: a replayed rename
				// event's old slug can be re-owned by a DIFFERENT collection, so a
				// slug match could load the wrong schema into this pane.
				if (!snap) {
					// No collection installed yet: a load is in flight. A schema
					// migration that changed item values would otherwise be lost
					// when the load installs an item read before it (BUG-3198), so record the collection it names.
					if (event.items_changed && event.collection_id) noteChangeDuringLoad([], false, [event.collection_id]);
					return;
				}
				if (event.collection_id !== snap.id) return;
				const slug = snap.slug;
				// Set once this event's fetch below installs the renamed snapshot.
				let adopted = false;
				// BUG-2272: on the FULL-PAGE item route, retarget the URL +
				// breadcrumb to the collection's NEW slug on a remote rename.
				// `collSlug` (page.params.collection) is frozen at the dead old
				// slug until a navigation, so a hard reload / breadcrumb click
				// would 404. Record the {from,to} override — which drives
				// effectiveCollSlug → breadcrumb + navigateToCollectionRoot
				// immediately — and `goto` the live URL, PRESERVING the query
				// string so an open pane (?item=) survives. `effectiveCollSlug` is
				// the slug we currently believe this route is on (the pending
				// rename target while a goto is in flight, else the live prop; its
				// self-expiring guard drops a stale override once the user
				// navigates elsewhere). Match the event's OLD slug
				// (event.collection) against it so chained renames (A→B→C) advance
				// in order and a late/duplicate replay of an already-applied rename
				// can't yank us back to a dead intermediate slug. ONLY when
				// !embedded — the embedded pane's URL segment is a PLAN-2154
				// concern; it retargets via item.collection_slug / injected
				// callbacks, never a goto.
				if (!embedded && event.new_slug) {
					const believed = effectiveCollSlug;
					if (event.collection === believed && event.new_slug !== believed) {
						// Scope to the renamed collection's stable id (=== snap.id,
						// guarded above) so a later reuse of the old slug by a
						// DIFFERENT collection can't re-trigger this override.
						renameOverride = {
							collectionId: event.collection_id ?? snap.id,
							from: collSlug,
							to: event.new_slug,
						};
						// The installed (proxied) value, as in reconcileCollectionSegment: the
						// token the cleanups below compare, so they never clear a newer bridge.
						const bridge = renameOverride;
						healStrand = null;
						// was noScroll alone: kit 3 has no scroll-only option (TASK-3423)
						// A dead slug cannot wait: with Chat open this closes it first (never dropped).
						chatSurface.runAfterClose(() => {
							// Skipped because its load is gone: release the bridge (BUG-4377),
							// unless this event already installed the renamed snapshot. Then the
							// bridge is what keeps effectiveCollSlug on the live slug.
							if (callbackGen !== loadGeneration) {
								if (!adopted && renameOverride === bridge) renameOverride = null;
								// Kept with the renamed snapshot, the route stays on the dead slug (BUG-5060).
								if (adopted && renameOverride === bridge) healStrand = { collectionId: bridge.collectionId, from: bridge.from };
								return false;
							}
							return renameHeal.track(bridge.to, navigated(
								goto(`/${username}/${wsSlug}/${event.new_slug}/${itemSlug}${chatSurface.searchForHeal(currentSearch())}`, {
									replaceState: true,
									reset: false,
								})
							).then((ok) => {
								// A guard cancelled it (Stay): the bridge is kept, the route stays on the dead slug (BUG-5060).
								if (!ok && renameOverride === bridge) healStrand = { collectionId: bridge.collectionId, from: bridge.from };
								return ok;
							}));
						});
					}
				}
				// On a rename, refetch by the NEW slug (the old one is dead) so
				// this pane's collection reference — used to build quick-action /
				// edit writes — stays valid.
				// Fetch the collection's CURRENT slug. A rename carries new_slug;
				// a settings update that follows a rename routes by (and carries in
				// `collection`) the NEW slug — so prefer new_slug, THEN event's own
				// slug, THEN the pane's snapshot slug. Using `slug` alone would make
				// a post-rename settings update request the DEAD old slug and bump
				// collectionGen, cancelling the valid rename fetch.
				const targetSlug = event.new_slug || event.collection || slug;
				// Unified generation: bumped here AND by loadData / the
				// quick-action + edit-modal callbacks, so the last-started write
				// wins and neither a stale refresh nor a stale load can revert a
				// newer snapshot.
				const collGen = ++collectionGen;
				try {
					const fresh = await api.collections.get(wsSlug, targetSlug);
					if (callbackGen !== loadGeneration) return;
					// Persistent pane host has no {#key} remount — drop if the
					// loaded collection changed IDENTITY during the fetch (compare
					// by stable id, not slug, so a rename still applies); adoptCollection folds in the generation order AND
					// the live-item semantic veto, which also covers the fetched
					// snapshot itself being foreign (a reused targetSlug after a
					// rename returns a different collection — BUG-2602).
					if (collection && collection.id === snap.id) {
						adopted = adoptCollection(fresh, collGen);
					}
				} catch {
					// Best-effort — a stale snapshot just means the next save
					// may 409 and self-heal via QuickActionsMenu's retry.
				}
				// After the try/catch, not only inside the success arm (BUG-3084): a REJECTED collection fetch otherwise fell through
				// into the item refresh below and adopted it under the new identity.
				if (callbackGen !== loadGeneration) return;
				// BUG-2265: if the schema migration mutated item field
				// values, THIS pane's `item` (loaded via api.items.get, NOT from
				// the localIndex that the workspace deltaSync reconciles) may hold
				// stale field JSON, so the pane would render pre-migration values
				// until something reloaded it. Refetch it. Skip while mid-edit
				// (saving/title-editing): refetching would clobber the editor.
				//
				// The reason this refetch was originally load-bearing is GONE, and
				// the note that used to sit here said otherwise. It read: a later
				// full-fields save would UNDO the migration, and updateField's
				// full-blob write lacks item-level OCC. Both halves are now false —
				// updateField has sent `fields_patch` + `expected_updated_at` since
				// TASK-2022, and BUG-3049 converted the last full-blob writer in
				// this component (source-URL stamping). No write from this pane can
				// carry a stale field value back to the server, because no write
				// names a key the user did not edit. What remains is a display
				// concern, which is what this refetch now serves.
				// Mid-edit, the refetch is OWED rather than skipped (BUG-3036): a
				// skip dropped the change until some unrelated event came along.
				if (event.items_changed && (!item || !itemMatchesRef)) {
					// The same migration, arriving while a load (or a switch) is in
					// flight: recorded for the load to check (BUG-3198).
					noteChangeDuringLoad([], false, [snap.id]);
				} else if (event.items_changed && item && itemMatchesRef && (saveStatus === 'saving' || editingTitle)) {
					refreshOwed = true;
				} else if (event.items_changed && item && itemMatchesRef) {
					const reqItemId = item.id;
					const reqWsSlug = wsSlug;
					// Dedicated item-snapshot gen: the migration refetch
					// and loadData no longer share loadGeneration, so a stale
					// loadData response can't overwrite the migrated item (and
					// vice-versa).
					const myItemGen = ++itemGen;
					try {
						const updated = await api.items.get(reqWsSlug, reqItemId);
						if (item && item.id === reqItemId && myItemGen === itemGen) {
							item = adoptServerItem(updated);
						}
					} catch {
						// Best-effort — the next event / tab-resume sync catches up.
					}
				}
				return;
			}
			// Only these events change the item row. Comments and reactions belong
			// to ItemTimeline and must not advance itemGen or record a refresh.
			if (event.type !== 'item_updated' && event.type !== 'item_archived' && event.type !== 'item_restored') return;
			// No item of the REQUESTED ref is installed yet (a first load, or
			// mid-switch A→B with `item` still A): an event cannot be applied,
			// and a stale archive/delete event for A must not call handleGone()
			// and close B's just-opening pane (PLAN-2105 / TASK-2112). It
			// is RECORDED rather than dropped (BUG-3198): the in-flight load's
			// item read may predate this change, so "the new load refetches
			// fresh state" is not true, and the load checks this record when it
			// installs its item.
			if (!item || !itemMatchesRef) {
				if (event.item_id) noteChangeDuringLoad([event.item_id]);
				return;
			}
			if (event.item_id !== item.id) return;
			// Item writes below are ordered via the dedicated itemGen,
			// captured per-refetch just before the fetch so a switch / a newer
			// item write (load, migration, another SSE/onSync refetch) drops the
			// stale continuation. Identity is always checked by item id.

			// Archive is destructive and must NOT be gated by the
			// edit-conflict guard below — a user editing a since-archived
			// item should be redirected immediately. Their in-flight save
			// will fail against the archived row, and silently keeping
			// them on a non-existent item is worse than discarding the
			// edit.
			if (event.type === 'item_archived') {
				// The open item was archived (another tab / user). GET still
				// returns soft-deleted items (deleted_at set, #733), so re-fetch
				// and show the in-place Archived banner instead of yanking the
				// user back to the collection (TASK-1833). Two cases keep the
				// prior redirect: mid-edit (an in-flight save will fail against
				// the archived row and re-fetching would clobber the editor —
				// the same reasoning still holds there), and a re-fetch
				// 404 (item hard-deleted — gone for real).
				// localDirty catches unsaved content BEFORE the 1.2s debounced
				// save flips saveStatus to 'saving' — without it a live archive
				// in that window would re-fetch and clobber the user's
				// in-progress edit. Reads the PER-INSTANCE shadow
				// (TASK-2156), not the global editorStore.dirty singleton — a
				// concurrently-mounted pane's edits must not trip THIS
				// instance's redirect (PLAN-2154 D2 / R4).
				if (saveStatus === 'saving' || editingTitle || localDirty) {
					handleGone();
					return;
				}
				const archItemId = item.id;
				const archWsSlug = wsSlug;
				const myItemGen = ++itemGen;
				try {
					const archived = await api.items.get(archWsSlug, archItemId);
					if (!item || item.id !== archItemId || myItemGen !== itemGen) return;
					item = withInflightTags(archived);
				} catch {
					if (!item || item.id !== archItemId || myItemGen !== itemGen) return;
					handleGone();
				}
				return;
			}

			// Non-destructive updates: DEFER while the user is actively editing
			// the title or has a save in flight. The re-read runs once that ends
			// (`refreshOwed`, BUG-3036). It used to be skipped outright and wait
			// for "the next idle event", which may never come: the pane stayed
			// behind the server, and the save's own response then installed a
			// row older than the change it had skipped.
			if (saveStatus === 'saving' || editingTitle) {
				refreshOwed = true;
				return;
			}

			// Capture the item this event was scoped to *before* awaiting.
			// Otherwise a navigation that completes during the in-flight
			// request would let the resolved fetch clobber the new item
			// (TASK-754-style race guard, mirrored from loadData()).
			const reqItemId = item.id;
			const reqWsSlug = wsSlug;
			// One switch case runs per event, so bump the item-snapshot gen once.
			const myItemGen = ++itemGen;

			switch (event.type) {
				case 'item_updated': {
					try {
						const updated = await api.items.get(reqWsSlug, reqItemId);
						// Bail if the user navigated away before this resolved.
						if (!item || item.id !== reqItemId || myItemGen !== itemGen) return;
						// Drop TASK-1243's conservative content-skip
						// when collab is active (TASK-1262). Under
						// collab the editor reads from Y.Doc, NOT
						// from the `content` prop — Editor.svelte's
						// `if (ydoc) return` gate at the prop $effect
						// makes adopting updated.content harmless to
						// the live editor while keeping item.content
						// fresh for downstream consumers (UI summaries,
						// search index hints, etc.).
						//
						// Non-collab still preserves the local content
						// to avoid clobbering an unsaved typing burst —
						// the saveStatus guard above already skips when
						// a debounced save is in flight, but a user
						// mid-keystroke with no save yet pending would
						// still lose chars without this branch.
						//
						// The follow-ups read `item`, the row actually INSTALLED,
						// not `updated`: an older row than the one shown is
						// refused by withInflightTags (BUG-3036), and its stale
						// collection and slug must not drive them.
						item = adoptServerItem(updated);
						void refreshCollectionIfMoved(item);
						const links = await refreshLinksPreservingOnFailure(reqWsSlug, item.id);
						if (!item || item.id !== reqItemId || myItemGen !== itemGen) return;
						itemLinks = links;
					} catch {
						// Ignore — will catch up on next event
					}
					break;
				}
				case 'item_restored': {
					try {
						const updated = await api.items.get(reqWsSlug, reqItemId);
						if (!item || item.id !== reqItemId || myItemGen !== itemGen) return;
						item = adoptServerItem(updated);
					} catch {
						// Ignore — will catch up on next event
					}
					break;
				}
			}
		});

		unsubscribeSync = syncService.onSync(async (result) => {
			// Same reason as the SSE callback's `callbackGen` (BUG-3084): reconciliation below is awaited, its own identity fence
			// only stops ITSELF, and everything after it captures `itemGen`
			// fresh and would adopt this result under whoever signed in during it.
			const callbackGen = loadGeneration;
			if (!wsSlug || !itemSlug) return;
			// A result names the workspace it was SYNCED FOR (TASK-2921).
			if (result.workspace !== wsSlug) return;
			// No item of the requested ref is installed yet (a first load, or
			// mid-switch with `item` still A): a stale delete/refresh must not
			// close B's pane or clobber it (PLAN-2105 / TASK-2112), so the
			// result is not APPLIED here. It is RECORDED (BUG-3198): measured, a
			// bulk archive landed after this load's item read and before the
			// load installed `item` (it waits on the index bootstrap), its sync
			// arrived in that window, and dropping it left the Archived item
			// rendered live with nothing left to correct it.
			if (!item || !itemMatchesRef) {
				if (result.type === 'incremental') {
					noteChangeDuringLoad([
						...result.changes.deleted,
						...result.changes.updated.map((u) => u.id),
					]);
				} else if (result.type === 'full_refresh') {
					noteChangeDuringLoad([], true);
				}
				return;
			}
			// A sync result means the tab came back from an absence, which is
			// when a spent links retry should try again (BUG-2992). Before the
			// caught_up return on purpose: link changes do not touch the item,
			// so a gap that held only link changes reports caught_up.
			linksRetry.kick();
			// Item writes below are ordered via the dedicated itemGen,
			// bumped per-refetch; a switch is caught by the item-id check.

			// BUG-2601: reconcile the FULL-PAGE route's collection segment
			// BEFORE the caught_up short-circuit — renames don't appear in
			// /changes, so a rename-only gap reports caught_up and the dead
			// segment would never heal (the bug body's own example is this
			// route). Embedded panes retarget via item.collection_slug
			// (PLAN-2154), never a goto.
			if (!embedded) {
				await reconcileCollectionSegment();
				if (callbackGen !== loadGeneration) return;
			}

			if (result.type === 'caught_up') return;

			// Deletion is destructive and must run even if the user is
			// editing — same reasoning as the SSE handler's archive case.
			// Check this BEFORE the edit-conflict guard so a deleted item
			// doesn't sit there gated by an in-flight save.
			if (result.type === 'incremental' && result.changes.deleted.includes(item.id)) {
				// Archived or hard-deleted while we were away. GET returns
				// soft-deleted items (deleted_at set) but 404s on a hard delete,
				// so re-fetch: an archived item shows the in-place banner, a
				// hard-deleted one redirects (TASK-1833). Keep the prior redirect
				// when mid-edit (don't clobber an in-flight save against a
				// now-archived row).
				// localDirty catches unsaved content BEFORE the 1.2s debounced
				// save flips saveStatus to 'saving' — without it a live archive
				// in that window would re-fetch and clobber the user's
				// in-progress edit. Reads the PER-INSTANCE shadow
				// (TASK-2156), not the global editorStore.dirty singleton — a
				// concurrently-mounted pane's edits must not trip THIS
				// instance's redirect (PLAN-2154 D2 / R4).
				if (saveStatus === 'saving' || editingTitle || localDirty) {
					handleGone();
					return;
				}
				const delItemId = item.id;
				const delWsSlug = wsSlug;
				const myItemGen = ++itemGen;
				try {
					const refreshed = await api.items.get(delWsSlug, delItemId);
					if (!item || item.id !== delItemId || myItemGen !== itemGen) return;
					item = withInflightTags(refreshed);
				} catch {
					if (!item || item.id !== delItemId || myItemGen !== itemGen) return;
					handleGone();
				}
				return;
			}

			// Don't refresh non-destructive updates if the user is actively
			// editing — DEFER it until they stop (BUG-3036, as the SSE handler).
			if (saveStatus === 'saving' || editingTitle) {
				refreshOwed = true;
				return;
			}

			// Capture the item this sync was scoped to *before* awaiting.
			// Same race guard as the SSE handler above and loadData() —
			// a navigation that completes mid-flight must not let a stale
			// resolution clobber the newly-loaded item.
			const reqItemId = item.id;
			const reqWsSlug = wsSlug;

			if (result.type === 'incremental') {
				// Check if our item is in the changed set
				const updated = result.changes.updated.find(i => i.id === reqItemId);
				if (updated) {
					// Merge server state without disrupting the editor.
					// Same collab-aware adoption rule as the SSE
					// handler above (TASK-1262).
					if (!item || item.id !== reqItemId) return;
					// An OLDER row than the one shown is dropped, and BEFORE the
					// bump: bumping for it would cancel a fresher in-flight refetch
					// and then install nothing (BUG-3036).
					if (isOlderSnapshot(item, updated)) return;
					// Bump the item-snapshot gen so an in-flight refetch drops.
					const myItemGen = ++itemGen;
					item = adoptServerItem(updated);
					void refreshCollectionIfMoved(updated);
					const links = await refreshLinksPreservingOnFailure(reqWsSlug, updated.id);
					if (!item || item.id !== reqItemId || myItemGen !== itemGen) return;
					itemLinks = links;
				}
				return;
			}

			// Full refresh fallback
			const myItemGen = ++itemGen;
			try {
				const updated = await api.items.get(reqWsSlug, reqItemId);
				if (!item || item.id !== reqItemId || myItemGen !== itemGen) return;
				item = adoptServerItem(updated);
				// Same collection-moved handling as the SSE + incremental
				// adoptions above — a long tab absence can span a move too.
				// The follow-ups read `item`, the row actually
				// INSTALLED: an older row than the one shown is refused by
				// withInflightTags (BUG-3036), and the screen is then at least as
				// new as this read — so the cursor below may still advance.
				void refreshCollectionIfMoved(item);
				const links = await refreshLinksPreservingOnFailure(reqWsSlug, item.id);
				if (!item || item.id !== reqItemId || myItemGen !== itemGen) return;
				itemLinks = links;
				// No cursor write here (BUG-3207). This reload read ONE item, and
				// the cursor is shared across the workspace: advancing it would
				// vouch for every other item's changes, including when the
				// layout's workspace reconcile FAILED and deliberately left the
				// cursor alone. The layout is the only full_refresh cursor writer.
			} catch {
				// Ignore — will catch up on next event
			}
		});
	});

	// Set synchronously by onDestroy, checked by callbacks that can still be
	// invoked AFTER this instance is torn down (a lingering closure from a
	// still-pending promise — e.g. <EditCollectionModal>'s onupdated after
	// the pane closed or the whole page navigated away mid-save). Unlike
	// loadGeneration (which is about "has a NEWER load superseded this
	// one" and gets reused/rechecked across the instance's live), this is
	// a one-way "am I even still alive" flag — never reset, checked first
	// by any handler whose global side effects (goto, collectionStore
	// writes) would be wrong to run against a dead instance's stale
	// closure-captured props.
	let destroyed = false;

	const historyToken = Symbol();
	onDestroy(() => {
		itemHistory.release(historyToken);
		destroyed = true;
		// A held strip must not run for the unmounted instance when a heal settles.
		renameHeal.reset();
		linksRetry.cancel();
		unsubscribeSync?.();
		unsubscribeSSE?.();
		unsubscribeBeforePrint?.();
		// Invalidate any in-flight loadData so a request that resolves AFTER
		// this instance is torn down (pane closed mid-load) can't reach its
		// global-store writes — collectionStore.setActiveItem / editorStore —
		// and clobber the next view's state. Bumping the generation makes the
		// pending load bail at its next await-resume guard, before those calls
		// (PLAN-2105 / TASK-2112). onDestroy runs
		// synchronously on unmount, before the awaited fetch continuations.
		loadGeneration++;
		// A FROZEN (peeking) instance is NOT the active editor — it never owned the
		// singleton `editorStore`, so its teardown must not reset the scalars the
		// ACTIVE side owns (PLAN-2179 / TASK-2181). Closing a read-only
		// preview beside a dirty editable master would otherwise wipe the master's
		// global dirty flag and degrade +layout's self-save suppression. Symmetric
		// with the load-time gate and the clear-if-owner for activeItem below.
		// `wasPeeking` (the transition effect's plain prev-flag) is this instance's
		// last frozen state; constant false for every non-host caller → resetForDoc
		// runs, byte-identical.
		if (!wasPeeking) {
			editorStore.resetForDoc();
		}
		localDirty = false;
		// R9 (TASK-2172): clear-if-owner. `collectionStore.activeItem` is a
		// module singleton shared with the layout (self-save suppression) and
		// ChildItems (defaultCollSlug). On the full-page host the docked PANE and
		// the master are two ItemDetail instances; the pane's teardown must NOT
		// null the master's activeItem. Only clear it when THIS instance still
		// owns it — the master's own teardown (page nav) still clears, and its
		// un-peek effect re-asserts (below). Pre-host callers own it uniquely, so
		// this stays a plain clear for them.
		if (collectionStore.activeItem?.id === activeItemOwnedId) {
			collectionStore.setActiveItem(null);
		}
	});

	async function loadData() {
		const myGen = ++loadGeneration;
		// The item whose links `itemLinks` currently describes, captured BEFORE
		// this load can replace `item`. `loadData` is not only a first load or a
		// switch: the edit-collection handler calls it for a SAME-item reload
		// after a schema change (see the `itemMatchesRef` gate below, which
		// exists for that case). On such a reload a failed links request must
		// keep the links it has, for the same reason the three refresh callers
		// do — and on a real switch it must NOT, or one item's relationships
		// render under another's title (BUG-2871).
		//
		// READ THROUGH `untrack`, and that is not a style choice (CONVE-1688).
		// The route effect now calls `loadData` under `untrack` (BUG-3192), so
		// no caller tracks this read today. It stays untracked because a caller
		// that runs `loadData` in a tracking scope again would reintroduce the
		// failure below. `loadData` WRITES `item` further down, so a tracked
		// read here adds `item` to that caller's dependencies, making the
		// effect self-invalidating: dev throws `effect_update_depth_exceeded`,
		// and the PRODUCTION build silently wedges the global effect scheduler,
		// so the app stops re-rendering with no error at all. That is what this
		// line did on its first version — the whole e2e suite failed, the
		// attachment viewer included, because nothing downstream ever rendered.
		const linksHeldForItemId = untrack(() => item?.id ?? null);
		// Join the unified collection-snapshot fence so this load's `collection`
		// write is dropped if a newer SSE refresh / callback landed a fresher
		// snapshot while this load was in flight (separate lifecycle
		// from loadGeneration).
		const collGen = ++collectionGen;
		// Join the item-snapshot fence so this load's `item` write is
		// dropped if a newer item write (e.g. the migration refetch, or another
		// load/refetch) landed a fresher item while this load was in flight —
		// they no longer share loadGeneration.
		const myItemGen = ++itemGen;
		startedRouteKey = untrack(() => routeKey);
		loading = true;
		error = '';
		errorIsNotFound = false;
		// Clear per-item state that must NOT leak across navigation.
		// Without this, navigating from item A (mid-raw-edit) to item B
		// would either (a) seed B's raw editor with A's live markdown
		// via rawSeedMarkdown, or (b) cause flushRawIfPending on B to
		// PATCH A's queued markdown into B. Cancel any in-flight raw
		// debounce too.
		clearTimeout(contentDebounceTimer);
		contentDebounceTimer = undefined;
		collabFlusher.cancel();
		rawSeedMarkdown = null;
		// Raw-mode data-loss guard (PLAN-2105 / TASK-2112).
		// In raw mode there is NO collab cleanup flush, so switching A→B within
		// the 1.2s debounce would silently DROP A's pending markdown at
		// clearPending() below. `item` still holds the OLD item here (B's fetch
		// hasn't resolved — this runs at the top of loadData, before Promise.all),
		// so flush the pending edit with keepalive (fire-and-forget, survives the
		// swap) FIRST. The saver's `save` callback captures the live item.id (the
		// old item) internally, so the PATCH targets the right item.
		//
		// UNTRACK: flushNow synchronously invokes the save callback,
		// which reads `item`. Under a tracking caller that read would make
		// `item` a dependency → loadData would re-fire on every item mutation
		// (SSE / field edit), a duplicate-load loop. The route effect untracks
		// the whole call since BUG-3192; this stays as the same defence as the
		// `linksHeldForItemId` read above.
		untrack(() => {
			// Not on a reload of the same item in rich mode: its editor keeps
			// the text, so the crash keeper goes on tracking it (BUG-5601).
			if (!itemMatchesRef || rawContentSaver.dirty) editorTextLoad++;
			if (rawContentSaver.dirty && item) {
				rawContentSaver.flushNow({ keepalive: true });
			}
		});
		// Cancel the raw saver's debounce and drop its pending edit so a
		// stale queued markdown from item A can't PATCH into item B.
		rawContentSaver.cancel();
		rawContentSaver.clearPending();
		// BUG-3540: the base belonged to the item being left (its keepalive
		// flush above already read it).
		rawBase.reset();
		// Re-stamp the identity this editor's contents belong to (BUG-3005). A
		// load is where the contents are replaced, so it is where the claim
		// "this markdown was typed by the current user" becomes true again.
		//
		// AFTER the flush and the clear above, never before them (BUG-3084
		// checkpoints 32-33). The keepalive flush persists markdown typed under
		// the identity of the PREVIOUS load, and the saver's `save` refuses it
		// when `identityEpoch !== identityEpochAtLoad`. Re-stamping first made
		// those two equal before the check ran, so a load triggered by an
		// identity change PATCHed the previous user's pending draft under the
		// new user's cookie. Still before the first await, so every
		// continuation of this load sees the new stamp.
		//
		// UNTRACKED: when `loadData` ran inside the route effect, a tracked read
		// here made that effect re-run on every identity change (BUG-3084
		// checkpoint 33). The route effect untracks the whole call since
		// BUG-3192; this stays as defence. The identity listener is the one
		// mechanism that reloads on an identity change.
		identityEpochAtLoad = untrack(() => authStore.identityEpoch);
		// Reset raw mode on an actual item-switch (TASK-2124 decision #1). rawMode
		// is a per-item view choice, not a session-wide one: without this,
		// switching A→B while A is in raw-markdown mode carries raw into B. Two
		// reasons to reset it:
		//   1. Correctness of the raw-flush safety net. Raw mode has NO collab
		//      teardown flush (the $effect cleanup skips flush when rawMode is
		//      true) — its only cross-switch data-loss guard is the keepalive
		//      flush a few lines above. Carrying raw into B *amplifies* that
		//      exposure: every subsequent switch stays on the thinner raw guard
		//      instead of the robust rich/collab path (5s idle + teardown +
		//      beforeunload flushes). Resetting confines raw-mode exposure to the
		//      single item the user explicitly toggled.
		//   2. Expected default. Opening B fresh should render its content, not
		//      inherit A's editing mode.
		// GATE on a real switch. loadData() also runs for SAME-item
		// reloads — the edit-collection handler's `void loadData()` after a schema
		// change. There `item` still matches `itemSlug` (itemMatchesRef stays
		// true), so flipping rawMode→false would SYNCHRONOUSLY flip collabKey from
		// null to item.id and mount a collab provider against possibly-stale
		// item.content WHILE the keepalive raw PATCH above is still in flight —
		// the lazy-seed / 5s flush could then clobber the pending raw edit.
		//
		// Key the gate off `itemMatchesRef` (the TASK-2112 switch boundary) — the
		// SAME predicate that gates collabKey. Reusing it (not a private copy of
		// the slug/ref compare) guarantees the reset can never disagree with the
		// provider-mount gate: on any load where itemMatchesRef is still false
		// (genuine A→B switch, or a differently-addressed reload), collabKey is
		// ALSO null, so resetting rawMode mounts nothing to race — B just opens in
		// rich/collab mode once it resolves. On a true same-item reload
		// itemMatchesRef stays true and we preserve raw mode. untrack so reading
		// the derived here can't enter a tracking caller's dep set (the
		// duplicate-load loop the keepalive flush above is untracked to avoid).
		untrack(() => {
			if (!itemMatchesRef) rawMode = false;
		});
		// Reset item-scoped ephemeral UI so an armed / open control from the
		// PREVIOUS item can't act on the newly-loaded one across the no-{#key}
		// prop-update switch (PLAN-2105 / TASK-2112).
		// The armed delete confirmation is the dangerous one — armed on A,
		// switch to B, and a confirming click would delete B. It now lives in
		// the ⋯ menu as `paneMenuView === 'delete'`, so the paneMenuOpen /
		// paneMenuView reset below covers it (PLAN-2326 DR-6). Every open menu
		// / dialog / drawer, the in-place title edit, and the add-relationship
		// search box are likewise item-scoped and must not survive the swap.
		// The in-flight operation flags (deleting / moving / restoring) are
		// cleared too: they gate the CURRENTLY-shown item's buttons, so B must
		// start clean — the previous item's op continues under its own
		// switch-fenced handler, whose finally settles the flag again
		// harmlessly.
		deleting = false;
		moving = false;
		restoring = false;
		refreshing = false;
		copied = false;
		editingTitle = false;
		paneMenuOpen = false;
		paneMenuView = 'root';
		// Closing the form unmounts the picker; its query/results/timer go with
		// it, so this flag is the whole reset.
		showAddLink = false;
		shareDialogOpen = false;
		// The copy dialog is {#key itemSlug}-remounted, but `open` is owned
		// HERE — leaving it true would tear down A's dialog and immediately
		// re-open a fresh one pointed at B, silently retargeting a mutation the
		// user set up for A.
		copyDialogOpen = false;
		// Same ownership story for the push composer, and the same failure if
		// it is skipped: the dialog is {#key itemSlug}-remounted, so a stale
		// `true` silently reopens it pointed at B carrying A's typed message.
		pushDialogOpen = false;
		editCollectionOpen = false;
		showGraph = false;
		backlinksCount = 0;
		addDateOpen = false;
		// lastFlushedContent is per-item; resetting prevents the
		// dedupe from incorrectly suppressing the first flush on
		// the next item (which happens to share the same markdown
		// as the last flush of the previous item — vanishingly
		// unlikely but trivial to defend).
		collabFlusher.resetDedup();
		// Reset transient save UI state too. Without this, a stale
		// raw PATCH that gets discarded by the new race guard
		// (item.id mismatch) leaves saveStatus pinned at 'saving' on
		// the next item, which then suppresses SSE/sync refreshes
		// (the `if (saveStatus === 'saving')` guards above).
		// Cleared BEFORE the status goes idle: a refresh owed to the previous
		// item must not fire against this one when the effect below sees the
		// status drop (BUG-3036).
		refreshOwed = false;
		// A change recorded for the PREVIOUS load's item is not this load's
		// (BUG-3198): the record describes what arrived while this load runs.
		changedDuringLoad = emptyChangedDuringLoad();
		// Forgets every write still out for the previous item: their settles
		// carry the old epoch and are ignored (BUG-3044).
		saves.reset();
		// Capture the URL parts this load was scoped to. Used in the catch
		// path to detect whether the user has navigated away before this
		// request rejected — without this the stale catch would clobber a
		// fresh last route for {wsSlug} noted by the workspace +layout
		// effect after the user moved on (TASK-754 race guard).
		const reqUsername = username;
		const reqWsSlug = wsSlug;
		const reqCollSlug = collSlug;
		const reqItemSlug = itemSlug;
		const reqEmbedded = embedded;
		const reqIdentity = authStore.identityEpoch;
		// Set by the item GET's OWN rejection handler (below) so the catch can
		// tell an item-not-found — the item is genuinely gone, so its dead route
		// should be scrubbed — from a collection/index failure or any transient
		// error that merely rejected the shared Promise.all first. `Promise.all`
		// surfaces only the first rejection, so keying the scrub off the outer
		// error's code would (a) scrub a VALID item's route on a collection
		// `not_found` and (b) miss a dead item when the collection/index errors
		// first. Classifying the item request separately fixes both.
		let itemFetchNotFound = false;
		try {
			// The workspace item index is needed for wiki-link resolution
			// at Y.Doc seed time (the $effect ~line 904 below) and for the
			// non-collab editorContent derived (~line 103 above). Both
			// silently fall back to raw markdown when the index is empty,
			// baking literal `[[X]]` text into the Y.Doc the first time a
			// fresh item with wiki-links is opened (BUG-1461). We fold the
			// load into this Promise.all and AWAIT it before `item` is set
			// so the downstream readers always see a populated index.
			//
			// We resolve links from the shared local-first read model
			// (localIndex), the SAME source the collection list pages use —
			// it carries the body-stripped /items-index projection (no rich
			// content), is IndexedDB-cached, and bootstrap() is idempotent
			// (a no-op when already hydrated). This replaced a detail-page-
			// only 4.7MB full-content /items load that timed the page out on
			// large workspaces; warm navigations now do ZERO extra fetch.
			//
			// POPULATED is the requirement, not caught-up (BUG-3473). On an
			// index that is already `ready`, `bootstrap` with a pending resync
			// runs a reconcile and returns ITS promise, and that loop reads
			// /items-changes until a page comes back empty: in a workspace
			// others are writing to, it chased new rows for seconds and the
			// pane sat on its skeleton the whole time. So the call is made
			// either way (it is what schedules the catch-up), and awaited only
			// when it is what populates the index. Read after the call, whose
			// synchronous prefix resets a state left by another user, so a
			// switched user still waits for its own index. Untracked for the
			// reason `linksHeldForItemId` above is.
			const indexBoot = localIndex.bootstrap(wsSlug, {
				userId: authStore.userId || null,
			});
			const itemsPromise =
				untrack(() => localIndex.bootstrapStateFor(wsSlug)) === 'ready'
					? // The background pass reports its own failures (an auth
						// error reaches the global handler inside bootstrap).
						(indexBoot.catch(() => {}), undefined)
					: indexBoot;
			const [itemData, collData] = await Promise.all([
				api.items.get(wsSlug, untrack(() => requestRef)).catch((err) => {
					// An address the item was renamed away from in this tab (BUG-5576).
					// Asked only after the server knows no item there: a slug given to
					// another item since then opens that one.
					if (!identityHeld(reqIdentity)) throw err;
					if (!(err instanceof PadApiError) || err.code !== 'not_found') throw err;
					const retiredId = itemAtRetiredAddress(authStore.userId || '', reqWsSlug, reqItemSlug);
					if (!retiredId) throw err;
					return api.items.get(reqWsSlug, retiredId);
				}).catch((err) => {
					// Tag an item-specific not-found for the catch's cache scrub,
					// then re-throw so the load still fails as before.
					if (err instanceof PadApiError && err.code === 'not_found') {
						itemFetchNotFound = true;
						// Not fenced on myGen: the answer is as true when Back was pressed first.
						if (identityHeld(reqIdentity)) recentItems.forgetItem(reqWsSlug, reqItemSlug);
					}
					throw err;
				}),
				api.collections.get(wsSlug, collSlug),
				itemsPromise
			]);
			// A newer load superseded this one while awaiting (fast A→B pane
			// switch) — bail before clobbering the current item/collection.
			if (myGen !== loadGeneration) return;
			// Overlay any in-flight optimistic tag edit so navigating away and
			// back mid-save can't show (and then let a follow-up edit overwrite
			// with) stale server tags. See withInflightTags (PR #659).
			// Gate the ITEM snapshot on itemGen too: a newer item write (e.g. the
			// migration refetch) that bumped itemGen but not loadGeneration must
			// not be reverted by this in-flight load.
			// Stamp the workspace this item was loaded under in lockstep with the
			// item adoption (IDEA-2135) — same gate, so `loadedItemWsSlug` and
			// `item` can never disagree about which workspace `item` belongs to.
			// `reqWsSlug` (captured at load start) is authoritative here: `myGen`
			// was already checked above, so no newer load has moved `wsSlug` on.
			if (myItemGen === itemGen) {
				item = withInflightTags(itemData);
				loadedItemWsSlug = reqWsSlug;
				loadedAddress = { ref: reqItemSlug, itemId: itemData.id };
			}
			// Recently viewed (TASK-5099), for the search palette's number
			// group. After the myGen gate, so a superseded load records nothing;
			// an identity change reloads through loadData, superseding this one. The workspace
			// name is not in scope here; the palette reads it from its results.
			const { status: loadedStatus } = parseFields(itemData);
			recentItems.recordView({
				ws: reqWsSlug,
				owner_username: reqUsername,
				ws_name: '',
				item_id: itemData.id,
				ref: formatItemRef(itemData) ?? '',
				title: itemData.title,
				collection_slug: itemData.collection_slug ?? reqCollSlug,
				collection_name: itemData.collection_name ?? '',
				icon: itemData.collection_icon ?? '',
				status: typeof loadedStatus === 'string' ? loadedStatus : undefined,
			});
			itemHistory.viewed(historyToken, {
				item_id: itemData.id, ws: reqWsSlug, owner_username: reqUsername
			}, embedded);
			// A change to THIS item delivered while the load was in flight
			// (BUG-3198): the read above may predate it, so read again. One read,
			// issued now, after the change. OUTSIDE the itemGen gate on purpose:
			// a newer item write that bumped itemGen installs
			// its own row and skips the install above, and a check inside the
			// gate would then leave the record unconsumed and the change
			// unapplied. Keyed on the item actually installed, whoever
			// installed it.
			if (
				item &&
				item.id === itemData.id &&
				(changedDuringLoad.full ||
					changedDuringLoad.ids.has(itemData.id) ||
					changedDuringLoad.collIds.has(itemData.collection_id))
			) {
				changedDuringLoad = emptyChangedDuringLoad();
				void runOwedRefresh();
			}
			// Cross-collection `?item=` safety (PLAN-2105 / TASK-2112). The
			// Promise.all above optimistically fetched the collection by the
			// route's `collSlug` — correct for the common (row-click) case,
			// which is always same-collection. But an embedded pane can be
			// driven by a stale / hand-crafted `?item=REF` whose item actually
			// lives in a DIFFERENT collection; rendering its fields against the
			// route collection's schema would be wrong. Refetch the item's
			// real collection so `schema`/`settings` match the loaded item.
			// Only pays the extra request on an actual mismatch.
			if (embedded && itemData.collection_slug && itemData.collection_slug !== collSlug) {
				try {
					const realColl = await api.collections.get(wsSlug, itemData.collection_slug);
					if (myGen !== loadGeneration) return;
					// adoptOrConvergeToLiveCollection replaces the old escape
					// hatch (`collGen === collectionGen || collection?.id !==
					// realColl.id`), which admitted ANY generation-stale
					// cross-collection write — including a pre-move continuation
					// restoring the SOURCE collection over the move target
					// (BUG-2602). The live item (written above, itemGen-fenced)
					// is the anchor: the legitimate correction still lands, the
					// stale revert is vetoed, and a vetoed embedded pane
					// converges on the live item's collection instead.
					await adoptOrConvergeToLiveCollection(realColl, collGen, myGen);
					// The converge fallback awaited — a route switch during it
					// must stop this load before the global writes below.
					if (myGen !== loadGeneration) return;
					// Veto + failed convergence = a schema-less pane. Surface
					// it like the old fetch-failure path did instead of
					// reporting a successful load with no fields.
					if (!collection) {
						error = 'Failed to load this item’s collection';
						return;
					}
				} catch {
					if (myGen !== loadGeneration) return;
					// Can't resolve the item's REAL collection. Surface the
					// failure instead of falling back to the route collection's
					// schema — rendering another collection's fields is exactly
					// the mismatch the cross-collection guard exists to prevent.
					error = 'Failed to load this item’s collection';
					return;
				}
			} else {
				// Same hatch shape, same fix (BUG-2602) — see above.
				await adoptOrConvergeToLiveCollection(collData, collGen, myGen);
				if (myGen !== loadGeneration) return;
				// Same schema-less surfacing as the realColl branch: a veto + failed/skipped convergence on a cold
				// mount must not report a successful load with no fields.
				if (!collection) {
					error = 'Failed to load this item’s collection';
					return;
				}
			}
			// A FROZEN (peeking) instance must NOT write the SINGLETON global stores
			// the ACTIVE side owns (PLAN-2179 DR-2 / TASK-2181). Both are module
			// singletons shared across the two concurrently-mounted ItemDetail
			// instances (master + docked pane):
			//   • `collectionStore.activeItem` — feeds the layout self-save-suppression
			//     + ChildItems.defaultCollSlug, which must track the EDITABLE side.
			//   • `editorStore` scalars (mode/dirty/externalChange) — `resetForDoc()`
			//     clears `dirty`; a frozen preview opening beside a DIRTY editable
			//     master would otherwise wipe the master's dirty flag and degrade
			//     +layout's self-save suppression.
			// On the focus-follows host the pane LOADS while the master stays active
			// (`activePane='master'`); without this gate the pane's load would clobber
			// both singletons. The freeze END transition reclaims them the instant THIS
			// side becomes editable, so ownership always follows the active side.
			// `peeking` defaults false → byte-identical for every non-host caller (the
			// collection-route pane included — it never peeks). The per-instance
			// `localDirty` shadow (below) resets unconditionally — it's what THIS
			// instance's own SSE guards read (TASK-2156).
			if (!peeking && myItemGen === itemGen) {
				// itemGen re-check: the collection adoption
				// above AWAITS (realColl fetch, possibly the convergence
				// fallback), and an SSE item write during that window bumps
				// itemGen — this load's itemData is then stale and must not
				// claim the singletons with it.
				collectionStore.setActiveItem(itemData);
				activeItemOwnedId = itemData.id;
				editorStore.resetForDoc();
				// resetForDoc() clears mode/dirty/externalChange but NOT lastSaveTime,
				// so a load-time ownership claim would otherwise inherit the PREVIOUS
				// owner's save timestamp (e.g. a pane activated mid-load — when the END
				// reclaim was skipped by the itemMatchesRef gate — inheriting the frozen
				// master's). Establish THIS instance's own lastSaveTime, mirroring the
				// END reclaim. For a single-instance caller this is a
				// no-op: localLastSaveTime already equals editorStore.lastSaveTime (they
				// mirror on every write) → byte-identical for the collection route.
				editorStore.setLastSaveTime(localLastSaveTime);
			}
			localDirty = false;

			// Fetch child item progress for any item (generalized parent/child).
			// Ticketed like every /progress read (BUG-3192): a child-change
			// re-read issued after this one may already have landed.
			//
			// Progress and links are independent reads, so both are issued here and
			// awaited in turn (TASK-2228): the switch pays one round trip for the
			// pair instead of two. Each settles into a result, so the one awaited
			// second can never surface as an unhandled rejection.
			//
			// Members and roles start here too, on a cache miss (TASK-5422), and
			// are applied after links. `listsWs` is the workspace they were asked
			// for, so a cached list is always keyed by its own workspace.
			const progressTicket = ++progressIssued;
			const progressRead = api.items.progress(wsSlug, itemData.id).then(
				(value) => ({ ok: true as const, value }),
				() => ({ ok: false as const }),
			);
			const linksRead = api.links.list(wsSlug, itemData.id).then(
				(value) => ({ ok: true as const, value }),
				() => ({ ok: false as const }),
			);
			const listsWs = wsSlug;
			const membersHit = cachedMembersWs === listsWs ? cachedMembers : null;
			const membersRead = membersHit
				? null
				: api.members.list(listsWs).then(
						(value) => ({ ok: true as const, value }),
						() => ({ ok: false as const }),
					);
			const rolesHit = cachedRolesWs === listsWs ? cachedRoles : null;
			const rolesRead = rolesHit
				? null
				: api.agentRoles.list(listsWs).then(
						(value) => ({ ok: true as const, value }),
						() => ({ ok: false as const }),
					);
			const progressResult = await progressRead;
			if (myGen !== loadGeneration) return;
			if (progressResult.ok) {
				applyProgress(progressTicket, progressResult.value);
			} else {
				if (progressTicket > progressApplied) {
					hasChildren = false;
					computedOverrides = {};
					// Re-asked on ChildItems' first report of this load
					// (handleChildrenChange). It cannot have reported yet: the page
					// renders the skeleton until this load's `finally`. A failed
					// re-ask does not re-arm, so this cannot loop.
					progressFailedGen = loadGeneration;
				}
			}

			// Items for wiki-link resolution are now loaded as part of the
			// Promise.all above so they're awaited before `item` is set
			// (BUG-1461 — previously this was a fire-and-forget call here,
			// which raced the Y.Doc seed and could bake `[[X]]` text in).

			// Load links for this item.
			//
			// This failure path clears CONDITIONALLY, and the condition is the
			// point. `loadData` runs for a first load, for a switch to a
			// DIFFERENT item, and — via the edit-collection handler after a
			// schema change — for a SAME-item reload. Keeping the previous list
			// across a switch would render one item's relationships under
			// another item's title; clearing it on a same-item reload destroys
			// good rows and takes any click straddling it with them, which is
			// the whole defect. So the test is `linksHeldForItemId`, not which
			// function we are in (BUG-2871; the first version of this fix
			// cleared unconditionally here).
			const linksResult = await linksRead;
			if (myGen !== loadGeneration) return;
			if (linksResult.ok) {
				itemLinks = linksResult.value;
				linksRetry.succeeded(itemData.id);
			} else {
				// Owed either way: kept rows are stale, cleared rows are missing.
				linksRetry.failed({ itemId: itemData.id, ws: wsSlug });
				// Clear only when the rows we hold belong to a DIFFERENT item (or
				// to no item yet). A same-item reload keeps them, matching the
				// three refresh callers; the asymmetry is about whose rows they
				// are, not about which function is running.
				if (linksHeldForItemId !== itemData.id) itemLinks = [];
			}

			// Apply workspace members and agent roles for the assignment picker.
			// Both are workspace-invariant, so a same-workspace switch reuses the
			// cached copy and only a cache miss was requested above (TASK-2120).
			// A cache hit is a synchronous assignment (no await), so it needs no
			// generation fence — the last await above already bailed if a newer
			// load started. A failed read leaves its cache unset, so the next
			// load asks again.
			if (membersRead) {
				const membersResult = await membersRead;
				if (myGen !== loadGeneration) return;
				if (membersResult.ok) {
					workspaceMembers = membersResult.value.members ?? [];
					cachedMembers = workspaceMembers;
					cachedMembersWs = listsWs;
				} else {
					workspaceMembers = [];
				}
			} else if (membersHit) {
				workspaceMembers = membersHit;
			}
			if (rolesRead) {
				const rolesResult = await rolesRead;
				if (myGen !== loadGeneration) return;
				if (rolesResult.ok) {
					agentRoles = rolesResult.value;
					cachedRoles = rolesResult.value;
					cachedRolesWs = listsWs;
				} else {
					agentRoles = [];
				}
			} else if (rolesHit) {
				agentRoles = rolesHit;
			}
		} catch (e: any) {
			// A newer load (or an onDestroy teardown bump) owns the state — don't
			// let this superseded/abandoned load overwrite it. This guard also
			// fences the last-route scrub below: ONLY the current live load may
			// touch the cache. A superseded or torn-down load can't tell a dead
			// route from one another load — even a later component instance
			// (workspace re-entry) — just revived, so scrubbing on its stale
			// rejection risks clobbering a valid cached pane. The current live
			// load has no such ambiguity: it is failing right now, so its route
			// is dead right now (TASK-2123).
			if (myGen !== loadGeneration) return;
			error = e.message ?? 'Failed to load item';
			errorIsNotFound = itemFetchNotFound;
			// Scrub the dead item from the workspace's last-route cache so the
			// workspace switcher (TASK-754) doesn't keep restoring it on re-entry.
			// An embedded pane persists the collection route with `?item=<ref>`;
			// a full page persists the item's own path. `repairDeadItemLastRoute`
			// handles both shapes: strip only the dead `?item=` param (keeping the
			// collection's view/sort/filter state) for a pane, or drop the whole
			// entry for a full page — and returns `undefined` (no write) when the
			// entry no longer points at this failed URL, so we never clobber a
			// route a concurrent navigation just wrote (TASK-2123 / TASK-754).
			//
			// A dead route abandoned by a switch-away (deleted while the pane was
			// closed / in another tab) is cleaned on the NEXT visit instead: the
			// switcher restores it, this pane reloads it, that load fails as the
			// current load, and lands right here. Self-healing and instance-safe.
			//
			// Gate on the ITEM GET's own not-found (`itemFetchNotFound`, set in
			// the Promise.all above) — the item is genuinely gone. A TRANSIENT
			// failure (offline, 429 rate-limit, 5xx, auth), a collection/index
			// error, or a first-to-reject sibling in the Promise.all never strips
			// a still-valid cached pane (incl. one another live tab wrote to the
			// shared localStorage). Those errors still surface via `error` above;
			// they just don't touch the cache.
			if (itemFetchNotFound) {
				// The read + write below is one synchronous block, so no same-tab
				// interleaving is possible. Across tabs the stored route is
				// best-effort (last-writer-wins, no CAS — as the +layout writer
				// already is): a concurrent write in another tab could
				// momentarily win or lose one update, self-healed by the next
				// navigation. Accepted, pre-existing property — not worth
				// cross-tab coordination for a convenience restore cache.
				// `tabsStore` decides where the route lives (TASK-3271).
				const repaired = repairDeadItemLastRoute(tabsStore.routeFor(reqWsSlug), {
					username: reqUsername,
					wsSlug: reqWsSlug,
					collSlug: reqCollSlug,
					itemSlug: reqItemSlug,
					embedded: reqEmbedded,
				});
				if (repaired !== undefined) tabsStore.setRoute(reqWsSlug, repaired);
			}
		} finally {
			// Only the CURRENT (newest) load owns the shared loading / pending
			// flags — a superseded load's finally (it early-returned above)
			// must not clear the newer load's skeleton or fire its ?new intent
			// (PLAN-2105 / TASK-2112).
			if (myGen === loadGeneration) {
				loading = false;

				// Capture the auto-edit intent — actual trigger lives in the
				// $effect below so it can fire even if /me (which feeds canEdit)
				// resolves AFTER loadData() finishes. One-shot. Always reassign
				// (true OR false) so a stale flag from a previous ?new=1 load
				// can't fire on a subsequent non-new item load.
				// `?new=1` create-intent is a full-page-only flow (create stays
				// full-page for v1 — PLAN-2105). When embedded, `page.url` is the
				// COLLECTION route, so never read it there.
				pendingNewItemEdit = !embedded && page.url.searchParams.get('new') === '1';
			}
		}
	}

	// ── Yjs / collab provider lifecycle (PLAN-1248 / TASK-1259) ────────
	// Per loaded item with edit access, mint a fresh Y.Doc and attach a
	// CollabProvider that opens a WebSocket to /api/v1/collab/{itemID}.
	// The Y.Doc is passed down to <Editor /> via the `ydoc` prop, which
	// disables StarterKit history and registers the Collaboration
	// extension instead (TASK-1258 wiring).
	//
	// The lifecycle is keyed on `${item.id}:${canEdit}` — the same key
	// used to re-mount <Editor /> below. When either changes (item swap
	// or permission flip) the previous Y.Doc + provider tear down
	// cleanly and a new pair is constructed. The cleanup function on
	// $effect runs both on key change and on page unmount.
	//
	// View-only viewers (canEdit === false) get the legacy non-collab
	// editor; they can still observe the markdown snapshot persisted
	// by the canonical 5s flush (TASK-1260). Wiring a read-only
	// y-binding for them is a polish step deferred to TASK-1266.
	// rawMode is included in the collab key because raw-markdown saves
	// bypass the y-binding entirely (PATCH writes to items.content
	// directly). Leaving the provider connected during raw mode would
	// (a) tell the server an applier exists for the item, (b) leave
	// the in-memory Y.Doc holding pre-raw-save state, and (c) on the
	// next 5s flush after toggling back, push that stale Y.Doc state
	// over the user's fresh raw save. Destroying the provider while
	// rawMode is active gives the CLI/MCP applier path the right
	// "no active room" answer and lets the regular direct-write path
	// take care of items.content. Switching back mints a fresh Y.Doc
	// + reseeds via op-log replay (and TASK-1261's lazy seed for the
	// post-raw-save markdown).
	let ydoc = $state<Y.Doc | null>(null);
	let collabProvider = $state<CollabProvider | null>(null);
	// forceRefreshNonce drives Y.Doc/provider recreation when the
	// server signals our resume cursor was stale (TASK-1319). The
	// collab $effect reads it as a reactive dependency, so bumping
	// the value tears down the current provider+doc and rebuilds
	// from items.content via the lazy-seed path. The previous
	// provider's onForceRefresh handler does the bumping.
	let forceRefreshNonce = $state(0);
	// skipFlushOnNextCleanup is the flag the provider's onForceRefresh
	// handler sets so the next collab $effect cleanup tears down
	// without flushing the (known-stale) Y.Doc-derived markdown.
	// Reset at the start of each cleanup so a subsequent normal
	// teardown still runs its flush (TASK-1319).
	let skipFlushOnNextCleanup = false;
	// forceRefreshInFlight blocks any new collab-snapshot flush from
	// being scheduled (or surviving) while the page is mid-recovery
	// from a server force_refresh. Without it, an in-flight refetch +
	// pending nonce bump leaves the stale editor mounted; a local
	// edit during that window arms a NEW collabFlushTimer that fires
	// before cleanup runs and PATCHes stale Y.Doc-derived markdown
	// back to canonical items.content. Reset to false at the END of
	// the new collab $effect run (after rebuild completes) (TASK-1319).
	let forceRefreshInFlight = false;
	// The editor is read-only from a force_refresh until the rebuilt provider
	// is wired, and stays so if the refetch fails (BUG-3697). The provider is
	// destroyed by then, so a keystroke in that window reaches no Y.Doc, is not
	// in the recovery copy captured at the start, and vanishes on the rebuild.
	// $state, unlike forceRefreshInFlight, because the editor's `editable`
	// reads it; Svelte applies it in the microtask after the handler, before
	// any later keystroke event can run.
	let recoveryFrozen = $state(false);
	// A frozen editor is contenteditable=false with no tabindex, so the browser
	// drops its focus to <body>, outside the pane, and the shortcut guards
	// (isInputFocused, the collection page's `.item-pane` check) no longer see
	// a text field: a user typing through the recovery got the quick-add dialog
	// on `c`, holding the rest of what they typed, and an arrow or Enter would
	// move the pane to another item (BUG-3786). While frozen the editor stays
	// focusable, which keeps it inside the pane's guards, and a typed character
	// stops at it: whatever `characterKey` returns, which is what every
	// single-key shortcut reads, and nothing else. Every other key (Escape,
	// Tab, arrows, Enter, space, chords) still reaches its window owners —
	// DockedSheet, scroll restore — as it does from an
	// editable editor (BUG-3786). ProseMirror's own listener sits
	// on this same node, so it still sees every key.
	$effect(() => {
		const dom = editorInstance?.view?.dom;
		if (!dom || !recoveryFrozen) return;
		const hadTabIndex = dom.hasAttribute('tabindex');
		if (!hadTabIndex) dom.tabIndex = -1;
		const hold = (e: KeyboardEvent) => {
			if (characterKey(e) !== null) e.stopPropagation();
		};
		dom.addEventListener('keydown', hold);
		return () => {
			dom.removeEventListener('keydown', hold);
			if (!hadTabIndex) dom.removeAttribute('tabindex');
		};
	});

	let attachmentStrip = $state<{ stripAttachment(id: string): BodyInsertSubject | null } | undefined>();
	// Whether the body may be edited, for every control outside the editor that writes to it.
	const bodyEditable = $derived(
		mutationsEnabled && !recoveryFrozen && !rawMode && !bodyReadMode && !!editorInstance
	);

	// Each pane resolves membership and the live body through its own mounted components.
	const bodyInsert: BodyInsertPort = {
		candidate(id) {
			return resolveBodyInsert({
				mutationsEnabled,
				recoveryFrozen,
				rawMode,
				itemMatchesRef,
				editor: editorInstance,
				member: attachmentStrip?.stripAttachment(id) ?? null,
				liveMarkdown: liveEditorMarkdown(),
			}, id);
		},
		insert(id, target) {
			const verdict = bodyInsert.candidate(id);
			if (!verdict.ok) return verdict.reason;
			return editorInstance && insertAttachmentIntoEditor(editorInstance, verdict.subject, target)
				? 'inserted'
				: 'unavailable';
		},
	};

	// The button is rendered outside the loaded-item branch (it is fixed, so it
	// must not scroll with the body), so it repeats that branch's condition: no
	// button over the skeleton or the error state, where `item` can still be
	// the previous one and no body is on screen.
	let bodyOnScreen = $derived(!loading && !routePending && !error && !!item && !!collection);
	let showFab = $derived(
		bodyOnScreen &&
		showBodyEditFab({
			pref: touchEditSetting.editButton,
			coarse: viewport.isCoarsePointer,
			canEdit,
			rawMode,
			peeking,
			recoveryFrozen,
			chatOpen: chatSurface.isOpen
		})
	);
	const viewportFit = useViewportFit();
	let fabTop = $derived(
		viewportFit.box ? `${Math.max(8, viewportFit.box.top + viewportFit.box.height - 56 - 16)}px` : null
	);

	function onFabClick() {
		if (!item) return;
		if (bodyReadMode) {
			const id = item.id;
			flushSync(() => {
				bodyUnlockedFor = id;
			});
			// Caret on the first text in view, without scrolling: focus() alone
			// restores the start of the document and scrolls a reader deep in
			// the body back to the top.
			const view = editorInstance?.view;
			const point = view ? editCaretPoint(view.dom.getBoundingClientRect(), window.innerHeight) : null;
			let pos: number | null = null;
			if (view && point) {
				try {
					pos = view.posAtCoords(point)?.pos ?? null;
				} catch {
					pos = null;
				}
			}
			if (pos === null) editorInstance?.commands.focus();
			else editorInstance?.commands.focus(pos, { scrollIntoView: false });
		} else {
			bodyUnlockedFor = null;
			editorInstance?.commands.blur();
		}
	}

	function handleBodyDoubleTap(pos: number | null) {
		if (!item || !bodyReadMode || peeking || recoveryFrozen) return;
		const id = item.id;
		flushSync(() => {
			bodyUnlockedFor = id;
		});
		editorInstance?.commands.focus(pos ?? undefined);
	}

	// IDEA-5053: repeated single taps on a locked body (Editor's
	// onReadonlyTapHint) say how to edit and shake the floating Edit button
	// once. The shake clears on animationend, or after 700 ms when no animation
	// runs (reduced motion).
	const fabShake = createOneShotFlag(700);
	onDestroy(() => fabShake.clear());

	function handleBodyTapHint() {
		if (!bodyReadMode || !showFab || peeking || recoveryFrozen) return;
		toastStore.show('Double-tap or tap Edit', 'info');
		fabShake.trigger();
	}
	// Gated on `itemMatchesRef` (PLAN-2105 / TASK-2112 switch-safety): the
	// instant `ref` changes, `item` still holds the PREVIOUS item until the
	// new fetch resolves, so without this gate collabKey would stay the old
	// item id — leaving the old provider connected while its editor is
	// unmounted (a stale applier would then ACK success against a destroyed
	// editor). Going null tears the old provider down (its $effect cleanup
	// still flushes the Y.Doc) until the new item loads. Same-item reloads
	// keep the provider (item.slug still matches itemSlug).
	const collabKey = $derived(item && itemMatchesRef && canEdit && !rawMode ? item.id : null);

	// Local user identity broadcast over awareness for the
	// CollaborationCaret extension (TASK-1263). Colour is a
	// deterministic hash of user.id so the same user gets the same
	// hue across sessions / tabs / devices. The route is gated by
	// the root auth check, so by the time the editor mounts
	// `authStore.user` is reliably populated; we still return
	// `undefined` for the unauthenticated path so the editor can
	// safely omit the cursor extension. If the auth race ever does
	// matter in practice we'd add `authStore.user?.id` to the
	// Editor's `{#key}` so a late user load remounts with cursors
	// enabled.
	const collabUserState = $derived(
		authStore.user
			? {
					name: authStore.user.name || authStore.user.username || 'Someone',
					color: userColor(authStore.user.id),
				}
			: undefined,
	);

	// Per-provider latch — true once the current provider has synced
	// at least once. Prevents a mid-session `reconnecting` from
	// re-showing the skeleton over already-rendered content.
	let hasEverSynced = $state(false);

	// Reset latch + null editorInstance whenever the provider INSTANCE
	// changes — covers every way a fresh unsynced Y.Doc gets mounted
	// under the same page component:
	//   1. Item navigation (collabKey derives from item.id; SvelteKit
	//      reuses +page.svelte across [slug] changes).
	//   2. Raw → Rich mode toggle (collabKey derives from rawMode).
	//   3. forceRefreshNonce bump (server force_refresh OR TASK-1376
	//      retryCollabSync), which tears down + rebuilds the provider
	//      against the same item.
	// Reading `collabProvider` registers it as a reactive dep; the
	// void cast silences "unused expression" lint. Source order
	// before the flip effect so a synchronous reset never clobbers a
	// fresh-provider sync that already landed in the same tick. Per
	// CONVE-606 (split route-change-equivalent resets from reactive-
	// state-sync flips).
	//
	// `editorInstance` is nulled alongside the latch because
	// `onEditor` only fires on mount — it does NOT re-fire with null
	// on unmount. During the connecting-skeleton window for a same-
	// item rebuild (rawMode toggle, force_refresh), the old <Editor>
	// is unmounted but `editorInstance` would otherwise still point
	// at the previous (destroyed) instance. An `applier_request`
	// frame arriving on the new provider in that window would then
	// `setContent` on the wrong editor (or a destroyed one) instead
	// of falling through to the server's direct-write fallback. The
	// new editor's mount callback sets `editorInstance` again once
	// the skeleton phase ends (TASK-1375).
	$effect(() => {
		void collabProvider;
		hasEverSynced = false;
		editorInstance = null;
		drainEditorUpdate = null;
		// Reset the markdown shadow alongside editorInstance: a new provider
		// means a new editor session, so any prior shadow belongs to a
		// now-gone editor (item swap, raw↔rich, force_refresh). This runs
		// AFTER the outgoing provider's collab $effect cleanup (which sets
		// collabProvider, triggering this), so the outgoing teardown flush
		// still reads the outgoing item's shadow before it's cleared — and a
		// fresh item can never fall back to the previous item's markdown
		// (which would be a cross-write in the readEditorMarkdown fallback).
		lastEditorMarkdown = null;
	});

	// Flip the latch on the live provider's first sync.
	$effect(() => {
		if (collabProvider?.synced) hasEverSynced = true;
	});

	// Stuck-connecting timeout — if the provider stays in
	// `connecting` for >10s without ever syncing, surface the same
	// ContentError UI as `offline`. Unconditional reset at the top
	// of each effect run gives every fresh provider its own 10s
	// grace (covers item navigation, rawMode toggle, force_refresh,
	// and retry-driven rebuilds — without this, a stuck-connecting
	// flag from a previous provider would carry over and the new
	// provider would immediately show error UI). Only the timer
	// can flip it back to true.
	let staleConnecting = $state(false);
	$effect(() => {
		if (!collabProvider) return;
		staleConnecting = false;
		if (collabProvider.state !== 'connecting' || hasEverSynced) {
			return;
		}
		const t = setTimeout(() => {
			if (collabProvider?.state === 'connecting' && !hasEverSynced) {
				staleConnecting = true;
			}
		}, 10_000);
		return () => clearTimeout(t);
	});

	// Manual recovery from the initial-connect failure modes
	// (staleConnecting / offline-while-!hasEverSynced). The template
	// gate restricts retry to cases where `!hasEverSynced`, which
	// means the current Y.Doc has never received a sync and therefore
	// cannot hold user edits — tearing down the provider is safe.
	// (Offline AFTER a successful sync keeps the editor mounted; see
	// the gate comment in the template for why.)
	//
	// Bumps forceRefreshNonce so the collab $effect tears down the
	// dead provider and rebuilds. We deliberately do NOT refetch
	// items.content here — the lazy-seed on the new Y.Doc reads from
	// the already-cached item.content, and the new provider's WS
	// replay reconciles against canonical server state via the
	// op-log. If the cursor is below MIN the server sends a real
	// force_refresh which goes through onForceRefresh (which DOES
	// refetch — correctly, because the server is the source of truth
	// in that case) (TASK-1376).
	function retryCollabSync() {
		if (!item) return;
		// Master-freeze / R14 (TASK-2172): the retry bumps forceRefreshNonce,
		// whose $effect cleanup FLUSHES + DESTROYS the provider/Y.Doc — a teardown
		// D2 forbids while peeking (retain-alive). Refuse it; the affordance is
		// also hidden below (onRetry passed undefined while peeking).
		if (peeking) return;
		staleConnecting = false;
		forceRefreshNonce += 1;
	}

	$effect(() => {
		if (!collabKey) return;
		// The provider and its Y.Doc belong to ONE identity (BUG-3084). `collabKey` does not move on an identity change, so without
		// this dependency the previous identity's provider survived the
		// identity-triggered load: its applier and force-refresh callbacks, the
		// idle collab save and the mode toggles all kept consuming the old
		// document. Reading the key re-runs this effect on the change; the
		// cleanup's flush is refused by the context's mint-time stamp, and a
		// provider is minted for whoever is signed in now.
		void identityKey;
		const itemId = collabKey;
		// Track forceRefreshNonce so a bump from the provider's
		// onForceRefresh handler tears this effect's old provider+doc
		// down via the cleanup return and rebuilds fresh. Reading
		// the rune is enough — Svelte 5 records the dependency. The
		// _ underscore name silences "unused" lints; the side effect
		// is the dependency tracking itself. Per TASK-1319.
		const _refreshNonce = forceRefreshNonce;
		void _refreshNonce;
		// Snapshot the workspace alongside the itemId. activeCollabContext
		// is what the timer-driven + cleanup-driven flushes target so
		// they always PATCH the right URL even after navigation.
		//
		// `baseline` is the content the item loaded with — i.e. what the
		// server already has. It rides on the per-item context (not the
		// global `lastFlushedContent`, which the next item's load resets to
		// null before this item's unmount-flush runs) so a no-edit VIEW can
		// be deduped: opening an item seeds the editor from server state and
		// arms a 5s / on-unmount snapshot flush; without a baseline that
		// flush re-PATCHes identical content, bumping updated_at/seq and
		// floating the item to the top of manual-sorted lists (BUG-1899).
		//
		// Read item.content UNTRACKED: this effect's lifecycle is keyed on
		// `collabKey` (= item.id) only. Tracking the full `item` here would
		// rebuild the provider/Y.Doc on any same-item refresh (SSE adoption,
		// title/tag/field edits), dropping in-flight edits and interrupting
		// active editing. collabKey just changed to this itemId, so item is
		// the freshly-loaded item for it.
		const baseline = untrack(() => (item && item.id === itemId ? item.content ?? '' : ''));
		// The items.content generation this Y.Doc is being seeded from (same
		// untracked item snapshot as `baseline`). Announced to the server as
		// ?content_seq= so a restore can force_refresh a connection whose seed
		// predates it (BUG-2264). Untracked for the same reason as `baseline`:
		// tracking `item.seq` would rebuild the provider on every seq bump.
		const seedSeq = untrack(() => (item && item.id === itemId ? item.seq ?? 0 : 0));
		// Eager, all-tabs seedMd (BUG-1941 follow-up — only the multi-tab-election WINNER got a captured seed via
		// the lazy-seed effect below; a second tab on the same item, or
		// simply reopening an item that already has collab history, never
		// lazy-seeds and was left with seedMd stuck at null). This
		// eagerly projects `baseline` (the SAME item.content @ load that
		// the pre-existing storage-space dedupe already trusts) into
		// editor-markdown space via the identical transform the lazy-seed
		// effect uses, so every tab gets a best-effort seed regardless of
		// whether it wins any election.
		//
		// False-dedupe safety: if this projection doesn't match what
		// actually ends up in the Y.Doc (index drift since load, or a
		// concurrently-live unflushed peer edit this tab's REST fetch
		// didn't see), the comparison in runCollabFlush just MISSES —
		// falling through to the existing baseline compare, never masking
		// a real edit. See flushDedupe.ts's doc comment for the full
		// revert-safety argument, which is unchanged by this addition.
		//
		// MUST stay untracked, and the untrack must wrap the ENTIRE index
		// read + transform below, not just localIndex.getAll: this effect
		// OWNS the collab provider's construction and teardown (see the
		// cleanup below), and localIndex.getAll reads a live reactive
		// SvelteMap. A tracked read here would rebuild (tear down and
		// reconnect) the provider on every index mutation elsewhere in
		// the workspace — a title rename, an inline [[-picker create,
		// bootstrap's reconcile loop — which would be a far worse
		// regression than the bug this fixes. Mirrors the untracked
		// `baseline` read directly above for the same reason.
		const seedMd = untrack(() => {
			return unescapeDocLinks(toEditorMarkdown(baseline, localIndex.getAll(wsSlug), wsSlug, username));
		});
		// The lazy-seed effect below OVERWRITES this with its own value
		// when (and only when) it actually calls setContent — its capture
		// reflects the EXACT text written into the Y.Doc at that later
		// moment and takes precedence for the winning tab. This eager
		// value is the fallback for every other case: a losing tab in a
		// multi-tab race, or (more commonly) any reopen of an item whose
		// Y.Doc already has established content, where the lazy-seed
		// effect never fires at all. It does not cover the case where the
		// established Y.Doc holds link text rendered under a PAST index
		// that differs from this load's current-index projection of
		// item.content — that falls through safely to the baseline
		// compare, and its visible symptom (a re-float) is covered by the
		// Manual-comparator tiebreak below.
		const ctx: {
			wsSlug: string;
			itemId: string;
			baseline: string;
			seedMd: string | null;
			seedCanonical?: string;
			identityEpoch: number;
			retired: boolean;
		} = {
			wsSlug,
			itemId,
			baseline,
			seedMd,
			// The identity this editor's Y.Doc is typed under, fixed for the
			// context's life (BUG-3084). NOT `identityEpochAtLoad`:
			// a load re-stamps that, and the identity listener runs a load, so a
			// context minted before an identity change would read as the new
			// user's and its teardown flush would PATCH the previous user's rich
			// draft on the new cookie. Read untracked — this runs in the collab
			// effect, and the effect must not re-run on an identity change.
			identityEpoch: untrack(() => authStore.identityEpoch),
			// Set by the identity listener, synchronously, on the change itself.
			// The epoch comparison alone is NOT enough for the effect cleanup:
			// measured on a mount, the cleanup that runs in the effect flush after
			// an identity change read the epoch's PREVIOUS value, matched the
			// stamp, and flushed the old draft. A flag written in the listener has
			// no such window (BUG-3084).
			retired: false,
		};
		activeCollabContext = ctx;
		primeCanonicalSeed();
		collabFlusher.beginOwed(itemId, untrack(() => item?.id === itemId && item.content_state === 'applied_pending_flush'));

		const doc = new Y.Doc();
		const provider = new CollabProvider(itemId, doc, {
			onRemoteChange: () => collabFlusher.noteOwed(itemId),
			// The items.content generation this Y.Doc is seeded from, announced
			// as ?content_seq= so a version restore can force_refresh this
			// connection if its seed predates the restore (BUG-2264). The
			// force_refresh recovery below refetches a fresh item and rebuilds
			// this provider, so the rebuilt provider announces the new seq.
			contentSeq: seedSeq,
			// Designated-applier handler: when a CLI / MCP / API caller
			// PATCHes content while this tab is connected, the server
			// asks one tab to apply the markdown via the editor's
			// y-tiptap binding (which translates setContent into Y.Doc
			// ops, propagating to all peers without overwriting the
			// canonical items.content from a stale source). Returning
			// `true` triggers an applier_ack so the server's PATCH
			// returns 200 immediately instead of waiting for the
			// applier-timeout fallback (~30s) and then writing
			// items.content directly. The full ExpiresAtMillis-driven
			// late-apply guard is TASK-1262's concern.
			onApplierRequest: (markdown, _requestID, expiresAtMillis) => {
				// Reject unless we can apply into the LIVE editor for THIS
				// provider's item. The no-{#key} pane switch can leave
				// editorInstance pointing at a destroyed editor, or this
				// provider stale (superseded / item moved on), in which case
				// setContent would silently ACK success while applying no
				// Yjs transaction. Falling through to `false` lets the
				// server's direct-write fallback own the PATCH instead
				// (PLAN-2105 / TASK-2112).
				if (!editorInstance || editorInstance.isDestroyed) return false;
				if (collabProvider !== provider) return false;
				if (!item || item.id !== itemId) return false;
				// Pre-mutation late-apply guard. The provider already
				// gates the ack on expiry but the actual setContent
				// is owned here; gating the mutation itself is the
				// only way to truly prevent a stale apply when the
				// handler crosses the deadline — the provider's post-check alone only
				// suppresses the ack, not the side effect.
				if (expiresAtMillis > 0 && Date.now() > expiresAtMillis) {
					return false;
				}
				try {
					// BUG-3582: the same conversion the load and the seed apply, or
					// an agent's [[REF]] lands as literal bracket text.
					editorInstance.commands.setContent(toEditorMarkdown(markdown, localIndex.getAll(wsSlug), wsSlug, username));
					// Brief notification so users see WHY their editor
					// just changed under them. The applier path is
					// triggered by external (CLI / MCP / API) writes
					// — a silent setContent would otherwise look like
					// a glitch. Per TASK-1262 acceptance criteria.
					toastStore.show('External edit applied', 'info');
					return true;
				} catch (err) {
					console.warn('collab: setContent failed', err);
					return false;
				}
			},
			// PLAN-3578 step 2: a content-anchored patch, applied as a narrowed
			// replace of exactly the blocks it changes, so it merges with typing
			// here and elsewhere and leaves cursors where they are. Planned first:
			// a refusal touches nothing. The canonical form is the flush pipeline's,
			// so anchors are matched against what an agent reads; parsing goes
			// through toEditorMarkdown, as setContent's does.
			onApplierPatch: (edits, _requestID, expiresAtMillis, openBracket) => {
				if (!editorInstance || editorInstance.isDestroyed) return null;
				if (collabProvider !== provider) return null;
				if (!item || item.id !== itemId) return null;
				if (expiresAtMillis > 0 && Date.now() > expiresAtMillis) return null;
				const ws = wsSlug;
				const ctx = {
					toCanonical: (raw: string) => {
						const all = localIndex.getAll(ws);
						let md = unescapeDocLinks(raw);
						if (all.length > 0) md = markdownToWikiLinks(md, all);
						return cleanBrokenLinks(md);
					},
					toEditor: (stored: string) => toEditorMarkdown(stored, localIndex.getAll(ws), ws, username),
				};
				try {
					const plan = planPatch(editorInstance, edits, ctx);
					if (!plan.ok) return plan;
					openBracket();
					const tr = patchTransaction(editorInstance.state, plan.hunks);
					if (tr) editorInstance.view.dispatch(tr);
					toastStore.show('External edit applied', 'info');
					return { ok: true, before: plan.before, after: plan.after };
				} catch (err) {
					console.warn('collab: patch apply failed', err);
					return null;
				}
			},
			// Force-refresh handler (TASK-1319). Fires when the
			// server detects our `?since=<id>` is below the current
			// MIN(item_yjs_updates.id) — the rows we expected to
			// replay have been pruned (op-log GC, schema rebuild,
			// PruneAndApply), so reconnecting from local state
			// would corrupt the Y.Doc. Recovery: bump the
			// `collabKey` so the $effect cleanup tears down the
			// provider+doc, then a fresh provider+doc rebuilds from
			// items.content via the lazy-seed path (TASK-1261).
			//
			// We don't explicitly call `provider.destroy()` here —
			// the WS is already closing on the server side and the
			// $effect cleanup runs that destroy as part of swapping
			// in the new provider.
			// BUG-3124: a cursor advance with no editor update (a reconnect
			// replay of frames this tab already had, its own trailing sync
			// frames) would otherwise never reach the flusher, so the item kept
			// reading "pending" forever. Settle arms an idle flushNow, which
			// either flushes a real difference or dedupes and stamps.
			onOpLogCursor: () => settleCollabIfCurrent(ctx),
			// BUG-3850: the confirmed base, taken before any later keystroke.
			onConfirmed: () => confirmedBase.refresh(),
			onLocalSend: () => {
				for (const fn of localSendListeners) fn();
			},
			onForceRefresh: () => {
				// BUG-3697: no keystroke is accepted that this recovery would
				// then discard. Frozen in the same task as the capture below.
				recoveryFrozen = true;
				// TASK-2199: local edits this rebuild discards are captured first
				// and handed back, never written over the server's text.
				const recovered = offlineRecoveryOnForceRefresh({
					// BUG-3526: an edit sent on a socket that died unconfirmed
					// counts too, not only one made offline.
					unsentLocalEdits: provider.editsMayBeMissing,
					liveMarkdown: liveEditorMarkdown(),
					storedContent: item?.content ?? '',
					itemId: ctx.itemId
				});
				if (recovered) offlineRecovery = recovered;
				toastStore.show(
					'Editor refreshed — rejoining with the latest content from the server.',
					'info',
				);
				// Mark this provider's effect cleanup as a
				// force-refresh tear-down so the cleanup path
				// SKIPS the trailing collab-snapshot flush (TASK-1319): a
				// force_refresh means the local Y.Doc state is
				// known stale (its cursor was below MIN, so the
				// rows it would replay no longer exist); flushing
				// the Y.Doc-derived markdown would overwrite the
				// canonical items.content the fresh provider is
				// supposed to lazy-seed from.
				skipFlushOnNextCleanup = true;
				forceRefreshInFlight = true;
				// Cancel any in-flight 5s flush timer too. The
				// cleanup-skip flag only covers the cleanup path;
				// a timer that already armed before force_refresh
				// fired would otherwise PATCH the (stale) Y.Doc-
				// derived markdown after the cleanup ran.
				collabFlusher.cancel();
				// Refresh items.content from the server BEFORE
				// rebuilding the Y.Doc. Without this, the lazy
				// seed (TASK-1261) on the new doc reads the
				// possibly-stale page-state cache of item.content
				// and re-encodes that into a fresh op-log; the
				// next flush then overwrites canonical server
				// content with our stale view. The await is
				// fire-and-forget at the call site; we bump the
				// nonce only after the GET resolves so the
				// cleanup→rebuild sequence sees fresh content. A
				// failed fetch falls through to the bump anyway
				// (better an editor session against possibly-
				// stale content than no editor session at all);
				// the user is already showing the toast about a
				// refresh.
				const refreshCtx = ctx;
				const refreshGen = loadGeneration;
				// Order the `item` write against every other item-snapshot write
				// via the dedicated itemGen; refreshGen still guards the
				// collab provider + nonce rebuild.
				const myItemGen = ++itemGen;
				void api.items
					.get(refreshCtx.wsSlug, refreshCtx.itemId)
					.then((fresh) => {
						// Only act if THIS provider is still the active one and
						// we haven't switched items. A pane switch already tore
						// this provider down; bumping the nonce would rebuild the
						// NEW item's provider needlessly and stamp A's content
						// into the wrong slot (PLAN-2105 / TASK-2112).
						if (collabProvider !== provider || refreshGen !== loadGeneration) return;
						if (item && item.id === refreshCtx.itemId && myItemGen === itemGen) {
							item = withInflightTags(fresh);
						}
						// Refetch succeeded → safe to rebuild.
						forceRefreshNonce += 1;
					})
					.catch((err) => {
						// Suppress the error toast for a superseded provider —
						// the switch already replaced this editor session.
						if (collabProvider !== provider || refreshGen !== loadGeneration) return;
						// Refetch failed — we cannot guarantee the
						// cached `item.content` reflects canonical
						// server state. Rebuilding here would
						// lazy-seed a fresh Y.Doc from the cached
						// (possibly-stale) content, then the next
						// flush would PATCH that stale content
						// back to the server — recreating the
						// corruption force_refresh was meant to
						// prevent. Surface a hard error and ask
						// the user to reload manually instead.
						// The provider is already destroyed and
						// recoveryFrozen stays true, so the editor
						// stays read-only (BUG-3697: it used to stay
						// editable, and typing here was lost);
						// forceRefreshInFlight stays true so any
						// in-flight or scheduled flush is blocked (TASK-1319).
						console.warn(
							'collab: force_refresh item refetch failed; refusing to auto-rebuild',
							err,
						);
						toastStore.show(
							'Could not refresh editor — please reload the page.',
							'error',
						);
					});
			},
		});

		ydoc = doc;
		collabProvider = provider;
		// A fresh provider has been wired; the force-refresh
		// recovery window (if any) has closed. Local edits from
		// this point can safely schedule flushes again (TASK-1319).
		forceRefreshInFlight = false;
		recoveryFrozen = false;

		return () => {
			// Best-effort flush of items.content BEFORE we tear the
			// provider down. The Y.Doc + op-log are canonical, but
			// downstream consumers (search, share-page, exports,
			// API readers) read items.content; without this flush a
			// user closing the tab right after typing would leave
			// items.content frozen at the prior 5s tick. We pass
			// the captured ctx (NOT live reactive state) so a
			// navigation that already updated `item` and `wsSlug`
			// doesn't mis-route this flush to a different item.
			// keepalive=true lets the request outlive the page
			// lifecycle. Per TASK-1260.
			//
			// FLUSH-ON-PANE-CLOSE POLICY (TASK-2124 decision #2). Closing
			// the split pane unmounts this embedded ItemDetail, firing this
			// same cleanup. The question was whether pane-close needs a
			// FOREGROUND-AWAITED flush (so items.content is guaranteed fresh
			// the instant the pane vanishes) or whether this keepalive,
			// fire-and-forget flush suffices. Decision: keepalive suffices —
			// no foreground await added. Rationale: a foreground flush only
			// earns its latency if something the user is about to look at
			// reads items.content synchronously on close. The collection list
			// behind the pane does NOT: its rows come from localIndex, which
			// carries content='' by design (see the collection +page.svelte
			// `items` derived — rows are widened to Item with an empty body),
			// and none of the list/board/table views render a content-derived
			// preview. So there is no on-close consumer racing this flush. The
			// deferred readers that DO use items.content (search index,
			// share-page, exports, REST/MCP API, the full-page item route,
			// which rehydrates content on open) all tolerate the sub-second
			// keepalive settle. If a future change adds a content-derived
			// snippet to the list rows, revisit: route pane-close through a
			// foreground `await collabFlusher.flushNow(ctx, false)` before
			// clearing `?item=`.
			//
			// EXCEPTION: skip the flush if the cleanup is firing
			// because the user just toggled INTO raw mode. The
			// raw-button onclick already pre-populated
			// rawPendingMarkdown with the live editor markdown, so
			// the 1.2s raw debounce will land items.content cleanly.
			// A keepalive collab-snapshot PATCH from here is
			// fire-and-forget and can arrive AFTER the raw save —
			// clobbering newer raw edits with the older Y.Doc
			// snapshot. The other cleanup triggers (item nav,
			// canEdit flip, page unmount) all benefit from the
			// flush.
			// Force-refresh tear-down skips the flush — the local
			// Y.Doc is known stale and flushing it would overwrite
			// canonical items.content (TASK-1319).
			const skipFlush = skipFlushOnNextCleanup;
			skipFlushOnNextCleanup = false;
			// The same discard rule as the beforeunload handler and the raw
			// saver (BUG-3005): this cleanup also runs on an identity change,
			// and a Y.Doc snapshot written then carries the wrong user's
			// cookie.
			const held = !ctx.retired && authStore.identityEpoch === ctx.identityEpoch;
			if (!rawMode && !skipFlush && held) {
				collabFlusher.flushNow(ctx, true);
			}
			provider.destroy();
			doc.destroy();
			if (activeCollabContext === ctx) activeCollabContext = null;
			// Reset seededProvider so a future provider for this
			// item (e.g. raw→rich toggle) is re-eligible for the
			// lazy seed if its op-log was pruned in the interim.
			if (seededProvider === provider) seededProvider = null;
			// Defensive — only clear the slot if it still holds the
			// pair we created. A reactive churn that swapped a new
			// pair in before this cleanup ran shouldn't get clobbered.
			if (ydoc === doc) ydoc = null;
			if (collabProvider === provider) collabProvider = null;
		};
	});

	// TEARDOWN FLUSH ON THE EVENTS A SUSPENDED TAB ACTUALLY DELIVERS (BUG-3030).
	//
	// This used to be registered on `beforeunload` alone. That is the event
	// LEAST likely to fire on the platforms that lose data: mobile
	// backgrounding, tab discard under memory pressure, and bfcache navigation
	// can all end a page without it. The file next door already compensates for
	// exactly that behaviour — wsProvider's reconnect logic exists because "iOS
	// Safari (and other mobile suspends) can silently kill the WS transport" —
	// so one module was recovering from suspension while this one depended on
	// an event suspension skips. The last tab could close with items.content
	// still behind the op-log, which is BUG-3000's stale window arriving
	// through ordinary use rather than through a crash.
	//
	// WHAT IS MEASURED HERE AND WHAT IS NOT. Measured, in jsdom: that each of
	// these events routes through the one guarded flush, that it fires ONCE per
	// teardown, and that a restore re-arms it. NOT measured by anything in this
	// repo: the web-platform claim underneath — that `beforeunload` is
	// unreliable on mobile and these are the events that survive. That is
	// asserted from the platform's documented lifecycle, not from a run against
	// a device. So the honest claim is "the flush now also runs on the events a
	// suspended tab does deliver", not "this fixes mobile".
	//
	// `beforeunload` STAYS rather than being replaced, and the reason is the
	// PROMPT, not preference: it is the only one of these that can raise the
	// native unsaved-changes dialog via preventDefault(). Dropping it to buy
	// bfcache eligibility would trade a user-visible protection for a benefit
	// this unit cannot measure.
	let teardownFlushed = false;

	// ONE function, called by every entry point, rather than the same guard
	// copied into each handler — three copies of a guard is how the third ends
	// up missing it, and a source guard cannot see the copy that was never
	// written.
	function runTeardownFlush(): void {
		// BUG-3571: the user chose to sign out and discard: write nothing.
		if (signOutDiscarding()) return;
		// ONCE PER TEARDOWN, and this latch is load-bearing rather than tidy.
		// MEASURED (BUG-3030): three lifecycle events produce THREE identical
		// PATCHes when the save is still in flight, and only one when it
		// resolves between them. The flusher's dedupe compares against
		// `lastFlushedContent`, which is seeded only from a RESOLVED save — and
		// the teardown path is deliberately fire-and-forget under keepalive, so
		// on a real teardown it has not resolved. A desktop tab close fires
		// visibilitychange→hidden, pagehide AND beforeunload, so without this
		// the dedupe absorbs nothing precisely where it is needed.
		if (teardownFlushed) return;
		// The same discard rule as the $effect cleanup and the raw saver
		// (BUG-3005): a teardown write after an identity change carries the
		// wrong user's cookie, and both paths below use `keepalive`, a request
		// built to outlive the page. Guarding here covers every entry point by
		// construction.
		if (authStore.identityEpoch !== identityEpochAtLoad) return;
		teardownFlushed = true;

		// Collab path: flush the live Y.Doc snapshot.
		// The rich flush is held to the identity its context was minted under,
		// which the load re-stamp above does not move (BUG-3084).
		const ctx = activeCollabContext;
		if (ctx && !ctx.retired && ctx.identityEpoch === authStore.identityEpoch) collabFlusher.flushNow(ctx, true);

		// Raw-markdown path (BUG-2024). The saver's pending markdown is the
		// exact debounced-but-unsaved edit; when dirty there is up to ~1.2s of
		// typing the collab flush above never sees. flushNow cancels the queued
		// debounce (so it can't fire a second, older-content PATCH) and fires an
		// immediate keepalive PATCH that survives page teardown.
		if (rawContentSaver.dirty && item) {
			rawContentSaver.flushNow({ keepalive: true });
		}
	}

	$effect(() => {
		if (typeof window === 'undefined') return;
		const onBeforeUnload = (event: BeforeUnloadEvent) => {
			// WHEN THE IDENTITY MOVED, THIS HANDLER DOES NOTHING AT ALL
			// (BUG-3005). `runTeardownFlush` carries the same
			// check for the WRITE half; this one is not redundant with it,
			// because it guards a second and different thing: the PROMPT.
			// `preventDefault()` on a dirty editor raises the native "unsaved
			// changes" dialog, and "Stay" CANCELS an identity reload — leaving
			// the new user in the previous user's page shell with the stores
			// already cleared and no remount left to rebuild it. The prompt
			// protects the author's unsaved work, and after an identity change
			// the author is not the one sitting here.
			if (authStore.identityEpoch !== identityEpochAtLoad) return;
			// BUG-3571: signing out was confirmed as a discard, so neither ask
			// again on the navigation to /login nor keep anything.
			if (signOutDiscarding()) return;

			runTeardownFlush();

			// The prompt is decided INDEPENDENTLY of the latch. If an earlier
			// pagehide already flushed, `dirty` is still true — the saver clears
			// it only when the PATCH lands — so the user is still warned about
			// work that has not been confirmed saved. Tying the prompt to the
			// latch would silently stop warning whenever a visibilitychange
			// happened to fire first.
			// TASK-2199: collab edits the server hasn't been sent, and an offline
			// version a reload handed back that hasn't been copied, are lost on
			// close the same way.
			if (
				unloadLosesEdits({
					rawDirty: rawContentSaver.dirty && !!item,
					unsentLocalEdits: collabProvider?.editsAtRiskOnClose ?? false, // BUG-3556
					recovery: offlineRecovery
				})
			) {
				event.preventDefault();
				event.returnValue = '';
			}

			// RE-ARM IF THE PAGE SURVIVES THIS.
			//
			// `beforeunload` is the one teardown event that can be CANCELLED:
			// preventDefault raises the native dialog and "Stay" leaves the page
			// alive, visible, and never firing `pageshow` or `visibilitychange`
			// — so neither re-arm above can reach it. Without this the latch
			// stays true for the rest of the page's life, and every later edit
			// and every later close flushes NOTHING. That is a worse data loss
			// than the one this whole change exists to fix, reachable by the
			// ordinary act of changing your mind about closing a tab.
			//
			// A macrotask is the discriminator, and it needs no guess about
			// which choice the user made: if the navigation proceeds the page is
			// gone and this never runs; if it was cancelled the event loop keeps
			// turning and the latch re-arms. Re-arming is safe either way — the
			// flush already dispatched, and a second teardown SHOULD flush
			// again, because by then the content may have changed.
			setTimeout(() => {
				teardownFlushed = false;
			}, 0);
		};
		// The two events a suspended or discarded tab actually delivers.
		const onPageHide = () => runTeardownFlush();
		const onVisibilityChange = () => {
			if (document.visibilityState === 'hidden') runTeardownFlush();
			else teardownFlushed = false;
		};
		// A page restored from bfcache is alive again and will be torn down
		// again later, so the latch must re-arm or that second teardown flushes
		// nothing. `pageshow` covers the bfcache restore; the visible branch
		// above covers a tab the user simply switched back to.
		const onPageShow = () => {
			teardownFlushed = false;
		};
		window.addEventListener('beforeunload', onBeforeUnload);
		window.addEventListener('pagehide', onPageHide);
		window.addEventListener('pageshow', onPageShow);
		document.addEventListener('visibilitychange', onVisibilityChange);
		return () => {
			window.removeEventListener('beforeunload', onBeforeUnload);
			window.removeEventListener('pagehide', onPageHide);
			window.removeEventListener('pageshow', onPageShow);
			document.removeEventListener('visibilitychange', onVisibilityChange);
		};
	});

	// Lazy seed (TASK-1261 / PLAN-1248). When a fresh collab session
	// completes its initial sync against an EMPTY op-log, the editor
	// renders a blank document — even if items.content holds existing
	// markdown. This effect fires once per provider, after the
	// `synced` reactive flag flips true: if the Y.Doc fragment is
	// genuinely empty AND items.content is non-empty, it calls
	// editor.commands.setContent with the markdown. The y-tiptap
	// binding turns that into Y.Doc ops which persist to the op-log
	// + propagate to peers — so subsequent connects (and other live
	// peers) see the content via the normal replay path.
	//
	// Idempotence: seededProvider tracks which provider instance we
	// already tried. A new provider (item swap, canEdit flip, etc.)
	// resets eligibility automatically because its reference !==
	// seededProvider.
	//
	// Multi-tab race: if two tabs finish their initial sync in the
	// same microsecond and both find the fragment empty, both fire
	// setContent. Y.Doc CRDT merges the two replace-ops with
	// last-write-wins semantics on the same content — the worst-case
	// outcome is one wasted op. Acceptable for v1; a designated-
	// seeder lock (Y.Map flag) is a follow-up if observed in the
	// wild.
	$effect(() => {
		if (!collabProvider || !ydoc || !editorInstance || !item) return;
		// The replay must be APPLIED before the fragment can be judged empty
		// (BUG-3240): `synced` also flips on a peer's syncStep2, which can
		// land while this connection's replay is still in flight.
		if (!collabProvider.replayComplete) return;
		if (ydoc.getXmlFragment('default').length > 0) {
			untrack(() => {
				if (activeCollabContext) collabFlusher.noteReplayed(activeCollabContext, liveEditorMarkdown);
			});
		}
		// The server elects ONE seeder per room (BUG-3240). Two tabs electing
		// by awareness both seeded a fresh doc half the time and stored the
		// body twice. Only when the post-replay cursor frame never arrived
		// (the provider's safety net) is the grant unknowable, and the
		// awareness election below is the fallback. A grant can also arrive
		// LATER, when the previous seeder leaves; this effect re-runs on it.
		if (!collabProvider.seedGranted && !collabProvider.seedByElection) return;
		if (seededProvider === collabProvider) return;
		seededProvider = collabProvider;

		// Y.Doc emptiness check. The Collaboration extension binds
		// to the fragment named 'default' (TASK-1258 / Editor.svelte
		// configure). Length 0 means no XML nodes — i.e. the
		// underlying ProseMirror doc is empty.
		const fragment = ydoc.getXmlFragment('default');
		if (fragment.length > 0) return;

		const seedRaw = item.content ?? '';
		if (!seedRaw.trim()) return;

		// Multi-tab seed election: among connected peers visible
		// in awareness, only the lowest clientID seeds. Yjs
		// concurrent inserts MERGE rather than dedupe, so two
		// tabs both calling setContent would produce duplicated
		// content. Election + recheck shrink the race window to
		// the time between checking awareness and dispatching
		// setContent.
		const localId = ydoc.clientID;
		if (collabProvider.seedByElection) {
			const peerIds = Array.from(collabProvider.awareness.getStates().keys());
			// Awareness must include at least our own ID; if it's
			// empty the awareness handshake hasn't completed yet —
			// skip this tick and let the next $effect run try again
			// (a peer's awareness arrival re-triggers via the
			// `synced` dependency edge).
			if (peerIds.length === 0) return;
			const lowestId = peerIds.reduce((min, id) => (id < min ? id : min), peerIds[0]);
			if (lowestId !== localId) return;
		}

		// Match Editor's onUpdate path: seed in URL-form markdown so
		// wiki-links resolve to clickable refs. The 5s flush will
		// later round-trip back to canonical [[wiki-link]] form via
		// markdownToWikiLinks.
		const seedMd = toEditorMarkdown(seedRaw, localIndex.getAll(wsSlug), wsSlug, username);

		// Snapshot activeCollabContext now so the microtask below can
		// record the seed onto the SAME ctx object the flush path reads
		// (BUG-1941). By the time this effect runs, the ctx-creating
		// $effect above has already set activeCollabContext for this
		// item — see the ordering note there.
		const ctx = activeCollabContext;

		// Microtask-yield + recheck: a concurrent peer's seed may
		// have already propagated and just hasn't been applied to
		// our fragment yet. Yielding once gives the y-protocol
		// inbound queue a tick to flush. After yield, re-check
		// emptiness AND re-check election (peer set may have
		// changed).
		queueMicrotask(() => {
			// Before the editor write, not after it (BUG-3084): the
			// seed belongs to the identity this context was minted under.
			if (!ctx || ctx.retired || ctx.identityEpoch !== authStore.identityEpoch) return;
			if (fragment.length > 0) return;
			if (collabProvider!.seedByElection) {
				const peerIds2 = Array.from(collabProvider!.awareness.getStates().keys());
				if (peerIds2.length === 0) return;
				const lowest2 = peerIds2.reduce((min, id) => (id < min ? id : min), peerIds2[0]);
				if (lowest2 !== localId) return;
			}
			seeding = true;
			try {
				editorInstance!.commands.setContent(seedMd);
				// Overwrite the ctx-creation effect's eager (best-effort)
				// seedMd with the EXACT markdown that just landed in the
				// Y.Doc, in the same normalized space runCollabFlush compares
				// against (unescapeDocLinks — see flushDedupe.ts and the
				// +page.svelte PR notes for the escaping-space equivalence).
				// This is strictly more precise than the eager value (it's
				// what was actually written, not a projection), so the
				// winning tab always ends up with this one. Guarded on
				// `activeCollabContext === ctx` so a losing multi-tab election
				// peer (which never reaches this point, and so keeps its
				// eager value) or a superseded item-load can't stamp a seed
				// nobody actually wrote. Per BUG-1941.
				if (ctx && activeCollabContext === ctx) {
					ctx.seededHere = true;
					ctx.seedMd = unescapeDocLinks(seedMd);
					ctx.seedCanonical = undefined;
					ctx.seedFlat = undefined;
					ctx.legacyFlat = false;
					collabFlusher.prime(ctx);
				}
			} finally {
				seeding = false;
			}
		});
	});

	// Handle the ?new=1 auto-edit-title flow reactively. canEdit may flip
	// from false → true after loadData() resolves (workspace layout fires
	// workspaceStore.setCurrent without awaiting it, so /me can land after
	// the page mounts).
	let pendingNewItemEdit = $state(false);
	$effect(() => {
		if (pendingNewItemEdit && item && canEdit && !loading) {
			pendingNewItemEdit = false;
			// was noScroll alone: kit 3 has no scroll-only option (TASK-3423)
			// The strip is only the address; it waits while Chat is open.
			const stripNew = () => goto(`/${username}/${wsSlug}/${collSlug}/${itemSlug}`, { replaceState: true, reset: false });
			// And it waits for an in-flight rename heal (BUG-5059).
			const writeStrip = () => (holdStripForHeal(writeStrip) ? undefined : stripNew());
			if (!untrack(() => chatSurface.deferPageWrite(STRIP_NEW_KEY, writeStrip))) void writeStrip();
			startEditTitle();
		}
	});

	// While a rename heal is in flight collSlug still names the dead slug, and the
	// strip built from it would supersede the heal (BUG-5059). Hold it until the
	// heal settles, then write it again, live: on the new slug when the heal
	// committed, on the same route when it did not. Dropped if this instance is
	// gone or the identity, the workspace, the item or the collection moved
	// anywhere else meanwhile (mirrors the collection page's holdWriteForHeal).
	function holdStripForHeal(rerun: () => void | Promise<unknown>): boolean {
		const ws = wsSlug;
		const slug = collSlug;
		const ref = itemSlug;
		const identity = captureIdentity();
		return renameHeal.hold((committed) => {
			if (destroyed || !identityHeld(identity) || ws !== wsSlug || ref !== itemSlug) return;
			if (collSlug !== slug && collSlug !== committed) return;
			if (!chatSurface.deferPageWrite(STRIP_NEW_KEY, rerun)) void rerun();
		});
	}

	async function startEditTitle() {
		if (!item || !canEdit) return;
		titleDraft = item.title;
		titleError = null;
		editingTitle = true;
		// Wait for the DOM to render the textarea, then focus + select all
		await tick();
		if (titleInputEl) {
			autoResizeTitle(titleInputEl);
			titleInputEl.focus();
			titleInputEl.setSelectionRange(0, titleInputEl.value.length);
		}
	}

	function autoResizeTitle(el: HTMLTextAreaElement) {
		el.style.height = 'auto';
		el.style.height = el.scrollHeight + 'px';
	}

	// PLAN-2154 Architecture C / R1 — the Back chevron's onclick. A plain
	// notify: the host (`[collection]/+page.svelte::handlePaneBack`) owns the
	// fenced `paneHistoryGo(-1)` traversal AND the focus-per-hop restore.
	//
	// TASK-2164 originally kept focus restoration HERE — an armed
	// `pendingBackFocus` intent that, once the pop's reload settled, focused
	// this component's Back/Close button. That inference-from-load-settling
	// design carried a documented, deliberately-deferred edge (a Back
	// immediately reversed by Forward could coalesce to a net no-op that left
	// the intent armed, so the next unrelated navigation stole focus onto a
	// pane control by coincidence) whose real fix TASK-2164 identified as "an
	// explicit 'did this traversal resolve' signal from the host, not
	// inference from elapsed time." TASK-2162 supplies exactly that: the host
	// moves focus into the STABLE pane region SYNCHRONOUSLY at each hop (drill
	// AND back), so there is no armed intent left to mis-fire — the edge is
	// dissolved, not patched. See `focusPaneRegion` in the host for the full
	// "focus per hop" rationale. This component therefore no longer restores
	// focus itself; `onBack` is a pure notify like `onClose`/`onOpenTarget`.
	function handleBackClick() {
		onBack?.();
	}

	/**
	 * Records that THIS write succeeded. The indicator shows "Saved" once the
	 * last outstanding write settles, and only if the newest one issued is this
	 * kind of success (BUG-3044); see `SaveTracker`.
	 */
	function showSaved(saveTok: SaveToken) {
		saves.succeed(saveTok);
	}

	async function saveTitle() {
		// BUG-3115: a title the server would refuse is refused HERE, with the
		// editor left open on the typed text. Closing it first (as every other
		// outcome does) would lose that text: reopening re-seeds the draft from
		// the stored title.
		if (canEdit && item && titleDraft.trim() !== item.title) {
			const limitError = titleEditError(titleDraft.trim(), item.title);
			if (limitError) {
				titleError = limitError;
				return;
			}
		}
		editingTitle = false;
		// Title edits are a single-item REST PATCH — side-independent, server-gated,
		// no shared-content collision — so they are NOT frozen while peeking (BUG-2263):
		// the freeze is invisible and gates only the content editor. Permission alone.
		if (!canEdit) return;
		if (!item || titleDraft.trim() === item.title) return;
		// Capture the target item + generation BEFORE the await. A blur-fired
		// saveTitle can resolve AFTER the pane switched to another item (click
		// row B while editing A's title); dropping the write then keeps the
		// pane from showing A under ?item=B (PLAN-2105 / TASK-2112). The PATCH itself targets `targetItem.id` (captured, = A).
		// The text this PATCH sends, kept to put back in the editor if it is
		// refused (BUG-3115). Read with no await before the send, so it is the
		// same string the request carries.
		const sent = titleDraft.trim();
		const targetItem = item;
		const gen = loadGeneration;
		const saveTok = saves.begin();
		try {
			const updated = await api.items.update(wsSlug, targetItem.id, { title: titleDraft.trim() });
			if (gen !== loadGeneration || item?.id !== targetItem.id) return;
			item = withInflightTags(updated);
			showSaved(saveTok);
		} catch (err: any) {
			if (gen !== loadGeneration || item?.id !== targetItem.id) return;
			const reason = err?.message || 'Failed to update title';
			// BUG-3115: put the refused text back in the editor, with the reason,
			// unless the user has already reopened it and typed something else.
			// Reopened-but-untouched still holds the stored title startEditTitle
			// seeded, which is not what they wrote. Focus is deliberately left
			// where it is: Enter moved it to the body, where they may be typing.
			if (!editingTitle || titleDraft === targetItem.title) {
				titleDraft = sent;
				titleError = reason;
				editingTitle = true;
				await tick();
				if (gen === loadGeneration && titleInputEl) autoResizeTitle(titleInputEl);
			} else {
				toastStore.show(reason, 'error');
			}
		} finally {
			saves.settle(saveTok);
		}
	}

	function handleTitleKeydown(e: KeyboardEvent) {
		if (e.key === 'Enter') {
			e.preventDefault();
			saveTitle();
			// Refused before sending (BUG-3115): stay in the title, not the body.
			if (titleError && editingTitle) return;
			// Move focus to the editor so you can start writing immediately.
			// The editor lives under the Details tab — surface it first or the
			// focus lands on a display:none node (PR #1027).
			activeTab = 'details';
			tick().then(() => requestAnimationFrame(() => editorInstance?.commands.focus()));
		} else if (e.key === 'Escape') {
			editingTitle = false;
		}
	}

	/**
	 * Ordering for concurrent writes to ONE field of one item (PLAN-2857 U4). `stillCurrent()` below fences a write against an ITEM
	 * SWITCH; it says nothing about two writes to the SAME field of the SAME
	 * item, which is the whole of a `multi_relation` edit's exposure — every
	 * chip removal sends the entire remaining list, so an older list re-sent by
	 * the OCC retry silently resurrects the element the user just removed.
	 *
	 * Instance state rather than module state: two panes open on two items must
	 * not share a counter, and a plain `let` rather than `$state` because
	 * nothing renders it.
	 */
	const fieldWrites = new WriteOrder();

	async function updateField(key: string, value: any) {
		// NO freeze recheck (BUG-2263): field editing is invisible to the freeze —
		// FieldEditor stays interactive on the peeking side (`readonly={!canEdit}`),
		// and a field write is a single-item, server-gated REST PATCH with a
		// field-level MERGE, so it is side-independent and cannot collide with the
		// active editor. Permission is enforced at the UI (readonly) and server-side.
		// (This also lets a pre-flip pending onchange from FieldEditor's 500ms
		// debounce complete rather than being suppressed.)
		if (!item) return;
		// BUG-2273: field edits use fields_patch + optimistic concurrency instead
		// of a full-blob replace. Only the single changed key travels; the server
		// MERGES it into the row read under its write lock (mergeFieldsPatch), so a
		// concurrent write to OTHER fields — or a schema MIGRATION committing while
		// this save is in flight — is no longer silently undone. `expected_updated_at`
		// makes a stale write fail with a 409 `update_conflict` we refetch-and-retry
		// below (IDEA-1480 / MCP v0.14, finally adopted by the web editor).
		let patch: Record<string, any> = { [key]: value };
		const targetItem = item;
		const targetWs = wsSlug;
		// BUG-3038: a WHOLE-LIST field's value is the result of a gesture applied
		// to the list on THIS row, so a conflict retry must re-apply the gesture to
		// the fresh row rather than re-send the result (see `rederiveListWrite`).
		// The base is captured HERE, at dispatch: by retry time `item` may be a
		// different row entirely, since BUG-3036's order guard and every other
		// writer can move it in between.
		const wholeList = isMultiRelationType(schema.fields.find((f) => f.key === key)?.type);
		const dispatchedBase = wholeList ? parseFields(targetItem)[key] : undefined;
		// Generation + id fence. A plain id check has an A→B→A gap (the
		// returning id matches but the response is stale) and would also leak
		// A's save/error feedback (showSaved / saveStatus / toasts) onto B.
		// `stillCurrent()` gates EVERY post-await branch — success, the
		// open-children force-retry, the decline, and the error paths — so a
		// switch mid-request completes silently.
		const gen = loadGeneration;
		const stillCurrent = () => gen === loadGeneration && item?.id === targetItem.id;
		// Taken BEFORE the first send, so a second edit to the same field while
		// this one is in flight is visible to every post-await branch below.
		const ticket = fieldWrites.take(fieldWriteTarget(targetItem.id, key));
		const saveTok = saves.begin();

		// One PATCH attempt: single-key merge, OCC-guarded by the caller-supplied
		// token. `force` overrides the open-children guard (BUG-1538).
		//
		// BUG-3037: the token is the row's `seq` when the row has one, not its
		// `updated_at`. `updated_at` is second-resolution, so two saves inside one
		// second both match it and NEITHER conflicts — the retry below never runs
		// and the loser's value is silently gone. `seq` is bumped on every
		// mutation under the server's write lock, so it discriminates them.
		//
		// The `updated_at` arm is not a fallback for taste: a row read from the
		// local-first cache before this shipped has no `seq` at all, and sending
		// `expected_seq: 0` would be refused (the server rejects a seq below 1,
		// since it never issues one). Sending the old token is strictly better
		// than sending none — it still catches a slow concurrent write — and the
		// row gains a seq the next time it is read from the server.
		const doUpdate = (force: boolean, expected: OCCToken) =>
			api.items.update(targetWs, targetItem.id, {
				fields_patch: patch,
				...(expected.kind === 'seq'
					? { expected_seq: expected.value }
					: { expected_updated_at: expected.value }),
				...(force ? { force: true } : {})
			});

		// Bound on OCC refetch-and-retry cycles per save (a hot item shouldn't spin).
		const MAX_FIELD_OCC_RETRIES = 2;
		// The freshest server item seen during OCC refetches — adopted to show
		// server truth if we ultimately give up (so the field snaps to reality,
		// not to our un-landed optimistic value).
		let lastServerItem: Item | null = null;

		// Submit the single-key patch, transparently refetch-and-retrying on a
		// 409 `update_conflict`. Because only `key` is ever in `fields_patch`, a
		// retry re-applies THIS delta against the freshly-read row without
		// clobbering whatever another writer changed — the whole point of BUG-2273.
		//
		// EXCEPT when the delta has itself been superseded. "Re-apply THIS
		// delta" is safe while the delta is a change to a value nobody else in
		// this pane is also changing; a whole-list field breaks that premise,
		// because the newer write is a different value for the SAME key and the
		// retry would put back exactly what the newer write removed. So the retry
		// asks whether a newer write for this field has been dispatched, and
		// abandons rather than re-sending a list the user has already replaced.
		// This is the one place a DISPATCH count is the right question: nothing
		// here discards a response, it declines to create a new send of an old
		// body.
		const submitWithOCC = (force: boolean): Promise<Item> =>
			submitOrderedOCC<Item, OCCToken>({
				order: fieldWrites,
				ticket,
				maxRetries: MAX_FIELD_OCC_RETRIES,
				initialExpected: occTokenFor(targetItem),
				tokenOf: occTokenFor,
				send: (expected) => doUpdate(force, expected),
				refetch: () => api.items.get(targetWs, targetItem.id),
				isConflict: isUpdateConflictError,
				stillCurrent,
				onRefetched: (latest) => {
					lastServerItem = latest;
					// Runs after the refetch and before the re-send, with no await
					// between, so the re-sent body is derived from exactly the row
					// whose token it carries.
					if (wholeList) {
						patch = { [key]: rederiveListWrite(dispatchedBase, value, parseFields(latest)[key]) };
					}
				}
			});

		try {
			const fresh = await submitWithOCC(false);
			if (!stillCurrent()) return;
			// Newest-wins among responses that resolve out of order: two writes
			// to this field can be answered in either order, and the older row
			// looks exactly as healthy as the newer one.
			if (!fieldWrites.claim(ticket)) return;
			item = withInflightTags(fresh);
			showSaved(saveTok);
		} catch (e) {
			// A newer write for this field was dispatched while this one was in
			// flight, so this one's outcome is not the one the user is waiting
			// on — including the 409 the retry above abandoned rather than
			// replaying. Fail silently: the newer write owns the toast, the save
			// indicator and the value on screen.
			if (fieldWrites.superseded(ticket)) return;
			// BUG-1538 / TASK-1539: same open-children-guard recovery
			// path as the collection page's handleStatusChange. When the
			// user is editing the done-field (status) inline on the
			// detail page, surface the structured 409 and offer to
			// force-override instead of toasting a vague "Failed to
			// save".
			if (isOpenChildrenError(e) || (e instanceof PadApiError && e.code === 'schedule_active')) {
				// Don't even OPEN the confirm dialog if the pane already switched
				// items while the 409 was in flight — A's dialog must not appear
				// over B. The retry callback is likewise fenced so a force-PATCH
				// can't fire for a no-longer-shown item.
				if (!stillCurrent()) return;
				const parentRef = formatItemRef(targetItem) ?? targetItem.slug;
				let forced;
				try {
					forced = await confirmOpenChildrenOrThrow(e, parentRef, () => {
						if (!stillCurrent()) throw new Error('switched away');
						// The dialog can sit open for as long as the user takes,
						// and this callback SENDS. Checking supersession only
						// after it returns suppresses the display of a write that
						// has already gone to the server — the retry guard's own
						// rule, at the one door that reaches the network without
						// passing through it.
						if (fieldWrites.superseded(ticket)) throw new Error('superseded');
						return submitWithOCC(true);
					},
					// Still worth ASKING if the prompt waits in the queue (BUG-3046):
					// the same two fences the retry checks.
					() => stillCurrent() && !fieldWrites.superseded(ticket));
				} catch (retryErr) {
					// The force retry itself failed (network / 500 /
					// fresh validation error after the override).
					if (!stillCurrent()) return;
					// The confirm modal is an await long enough for the user to
					// change this field again behind it, so the supersession
					// question is re-asked here rather than inherited from the
					// check at the top of this catch.
					if (fieldWrites.superseded(ticket)) return;
					const msg = retryErr instanceof Error ? retryErr.message : 'Failed to save';
					console.error('Forced field update failed:', retryErr);
					toastStore.show(msg, 'error');
					return;
				}
				// Switched items while the confirm modal was up — complete
				// silently rather than stamping A's result onto B.
				if (!stillCurrent() || !item) return;
				if (forced) {
					// Gated on CLAIM alone, never on supersession. A forced write
					// that SUCCEEDED has changed the row, and the newer write may
					// have failed without writing anything — discarding this
					// response on the strength of a dispatch would then leave the
					// server holding the confirmed value and the pane showing the
					// old one, with nothing left to correct it. `claim` asks the
					// question that matters: has anything newer actually written?
					if (!fieldWrites.claim(ticket)) return;
					item = withInflightTags(forced);
					showSaved(saveTok);
					return;
				}
				// User declined to override. Snap the on-page field back
				// to its prior value by leaving `item.fields` untouched
				// (FieldEditor re-renders from `value` prop) and drop
				// the in-flight save indicator. Force `item` to a fresh
				// reference so child components re-prop unambiguously
				// even if they cache by identity.
				// NO claim here, and the reason is worth stating because the
				// first version of this change had one. Declining writes NOTHING
				// to the server: this re-props the client value it already had.
				// Claiming advanced the applied mark all the same, so a write
				// that had genuinely COMMITTED and was still in flight lost its
				// claim on return — server changed, pane showing the old value,
				// and nothing left to correct it. A branch that asserts no new
				// server truth must not take the mark for one.
				item = { ...item };
				toastStore.show('Status change canceled', 'info');
				return;
			}
			// BUG-2273: OCC retries were exhausted (or a conflict raced a pane
			// switch). Don't clobber — adopt the freshest server truth we saw so
			// the field snaps to reality rather than to our un-landed value, and
			// tell the user to reconcile.
			if (isUpdateConflictError(e)) {
				if (!stillCurrent() || !item) return;
				if (!fieldWrites.claim(ticket)) return;
				// `lastServerItem` is only ever assigned inside the submitWithOCC
				// closure, so TS's control-flow narrows it to `null` here — the
				// assertion restores the real union type it actually holds.
				const server = lastServerItem as Item | null;
				if (server && server.id === item.id) {
					item = withInflightTags(server);
				} else {
					item = { ...item };
				}
				toastStore.show('This item was changed elsewhere — reload to see the latest.', 'error');
				return;
			}
			// Any other failure mode — network, validation, 500, etc.
			if (!stillCurrent()) return;
			console.error('Failed to save field:', e);
			toastStore.show('Failed to save', 'error');
		} finally {
			// EVERY path, the superseded early returns included: a superseded
			// write that never settled would pin 'saving' for the item (BUG-3044).
			saves.settle(saveTok);
		}
	}

	// Serialized, coalescing tag saver. Tags are a top-level item column
	// (item.tags), not a schema field, and the chip input makes rapid edits
	// easy — so instead of firing concurrent PATCHes and guarding the races,
	// we keep ONE save in flight per item and coalesce to the latest desired
	// set. This structurally removes the overlap class: no stale completion
	// can clobber a newer set, and `confirmed` always tracks the last
	// server-acknowledged tags so a failed save reverts to server truth (not
	// to an optimistic, unconfirmed value). Scoped by item id so a save still
	// draining for a previous item can't touch the current one (PR #659).
	type TagSaver = {
		itemId: string;
		ws: string;
		pending: string[] | null; // latest desired set not yet sent (coalesced)
		desired: string[]; // latest desired set (in-flight OR pending) for reload reapply
		running: boolean;
		confirmed: string; // last server-acknowledged tags JSON (revert target)
		// BUG-3143: the set the next send re-derives from. The row's tags when the
		// burst started, then the `desired` each landed batch was built from:
		// (base, desired) is the user's delta the server does not have yet.
		base: string[];
		// The version token of the row whose tags are `confirmed`. Sent on every
		// PATCH, so a write that landed since is REFUSED (409) rather than
		// overwritten; before this the tag PATCH carried no token at all.
		token: OCCToken;
		// The identity this burst was typed under (BUG-3084). A same-item reload
		// after an identity change passes every item-id check below, so the
		// drain would otherwise send the previous user's queued tags on the new
		// cookie and commit the echo.
		epoch: number;
	};
	// Keyed by item id so each item's in-flight saver stays discoverable across
	// navigation — navigating away from A and back must find A's running saver
	// and coalesce into it, not spawn a second concurrent A saver (PR #659).
	const tagSavers = new Map<string, TagSaver>();
	// Refetch-and-retry cycles per tag batch on a 409 — the same bound
	// updateField uses for a field write.
	const MAX_TAG_OCC_RETRIES = 2;

	function updateTags(newTags: string[]) {
		if (!item || !canEdit) return;
		const targetItem = item;
		const targetWs = wsSlug;
		// Optimistic so chips react instantly.
		item = { ...item, tags: JSON.stringify(newTags) };

		// Coalesce into this item's running saver if one exists; otherwise
		// start a fresh one. The currently-displayed item is the only one whose
		// tags can be edited, so targetItem.id keys the right saver.
		const existing = tagSavers.get(targetItem.id);
		// Coalesce only into a burst typed under THIS identity: a running saver
		// from before an identity change is draining towards a refusal, and
		// handing it this edit would drop it with that burst.
		if (existing && existing.running && existing.epoch === captureIdentity()) {
			existing.pending = newTags;
			existing.desired = newTags;
			return;
		}
		const saver: TagSaver = {
			itemId: targetItem.id,
			ws: targetWs,
			pending: newTags,
			desired: newTags,
			running: false,
			confirmed: targetItem.tags, // confirmed baseline captured at burst start
			base: parseTags(targetItem),
			token: occTokenFor(targetItem),
			epoch: captureIdentity()
		};
		tagSavers.set(targetItem.id, saver);
		void flushTagSaver(saver);
	}

	/**
	 * Send one batch of a tag burst, re-deriving it and retrying on a conflict
	 * (BUG-3143). Answers the row the write produced, or null when the identity
	 * changed inside the conflict path — the caller's own check then stops the
	 * drain.
	 *
	 * Every send carries the version token of the row whose tags are
	 * `confirmed`, so a write that landed since is REFUSED instead of
	 * overwritten; before this the tag PATCH carried no token. And every send is
	 * the unsent GESTURE applied to that row — rederiveListWrite(base, desired,
	 * confirmed) — not the absolute set the display produced: the display can
	 * lack a tag another writer added, and a batch after a 409 goes out with a
	 * CURRENT token, so replaying the display's set there would erase that tag
	 * with no conflict at all. With no other writer, confirmed == base on the
	 * first send and this is exactly `desired`.
	 *
	 * A batch that lands moves `base` to the `desired` it was built from, so a
	 * queued edit that undoes it is sent as a change. Not to the returned tags:
	 * a tag another writer added is in neither `base` nor `desired`, and with it
	 * in `base` alone the next batch would remove it.
	 *
	 * BUG-3084's invariant holds here as in the drain: the first PATCH is issued
	 * synchronously after the drain's own check; the conflict refetch is a
	 * request issued after an await, so it is checked BEFORE; and the re-send
	 * follows a check with no await between.
	 */
	async function sendTagBatch(saver: TagSaver): Promise<Item | null> {
		for (let attempt = 0; ; attempt++) {
			const desired = saver.desired;
			const toSave = rederiveListWrite(saver.base, desired, parseTags({ tags: saver.confirmed }));
			const token = saver.token;
			try {
				const updated = await api.items.update(saver.ws, saver.itemId, {
					tags: JSON.stringify(toSave),
					...(token.kind === 'seq' ? { expected_seq: token.value } : { expected_updated_at: token.value })
				});
				saver.base = desired;
				return updated;
			} catch (e) {
				if (!isUpdateConflictError(e) || attempt >= MAX_TAG_OCC_RETRIES) throw e;
				if (!identityHeld(saver.epoch)) return null;
				const latest = await api.items.get(saver.ws, saver.itemId);
				if (!identityHeld(saver.epoch)) return null;
				saver.confirmed = latest.tags;
				saver.token = occTokenFor(latest);
			}
		}
	}

	async function flushTagSaver(saver: TagSaver) {
		saver.running = true;
		const saveTok = saves.begin();
		try {
			while (saver.pending !== null) {
				// NO freeze recheck in the drain (BUG-2263): tag editing is invisible
				// to the freeze (TagInput stays interactive via `readonly={!canEdit}`)
				// and a tag write is a side-independent single-item REST PATCH, so it
				// runs from either side; `updateTags` gates on canEdit (permission).
				saver.pending = null;
				const fresh = await sendTagBatch(saver);
				// After the await and before BOTH the commit and the next send: a
				// second batch is only ever sent from here, with no await between
				// this check and it, so one check covers every send after the first
				// (and the first is issued synchronously by the handler that
				// captured the identity). A check at the top of the loop was
				// written first and could never fire (BUG-3084 mutation matrix).
				if (!identityHeld(saver.epoch)) {
					saver.pending = null;
					return;
				}
				// sendTagBatch answers null only when the identity was lost inside
				// its conflict path, which the check above has already caught.
				if (fresh === null) return;
				saver.confirmed = fresh.tags;
				saver.token = occTokenFor(fresh);
				// Reconcile the UI to server truth only when nothing newer is
				// queued (avoids flicker) and we're still on this item. Route
				// through adoptServerItem so the tag PATCH echo can't clobber
				// unsaved editor content — its response carries the server's
				// `content`, and non-collab editors mirror item.content (PR #659).
				if (saver.pending === null) {
					// Nothing queued, so the burst's gesture is fully applied and
					// the returned row IS its result — including any tag another
					// writer added, which `desired` never had. Rebase the burst
					// onto it: withInflightTags overlays `desired` on every snapshot
					// while this saver runs, and the adopt below would otherwise
					// hide that tag until the next refresh (BUG-3143).
					saver.base = saver.desired = parseTags(fresh);
				}
				if (saver.pending === null && item && item.id === saver.itemId) {
					item = adoptServerItem(fresh);
				}
			}
			if (item && item.id === saver.itemId) showSaved(saveTok);
			// A newly-created tag should appear in autocomplete next time.
			void loadTagSuggestions(saver.ws);
		} catch (e) {
			console.error('Failed to save tags:', e);
			saver.pending = null;
			if (!identityHeld(saver.epoch)) return;
			if (item && item.id === saver.itemId) {
				// Revert to the last server-confirmed tags, not the optimistic set.
				item = { ...item, tags: saver.confirmed };
				toastStore.show('Failed to save', 'error');
			}
		} finally {
			saves.settle(saveTok);
			saver.running = false;
			// Drop the entry once fully drained so the map doesn't accumulate
			// stale savers; guard on identity so a newer saver isn't evicted.
			if (saver.pending === null && tagSavers.get(saver.itemId) === saver) {
				tagSavers.delete(saver.itemId);
			}
		}
	}

	// Overlay an in-flight optimistic tag edit onto any server snapshot of an
	// item before it's assigned to `item`. EVERY `item = <server data>`
	// assignment (realtime SSE/sync, content-save echo, post-action refresh,
	// initial load) must route through this: a tag PATCH owns `item.tags` until
	// it drains, and the refresh handlers' `saveStatus === 'saving'` guard is
	// racy (checked before their own await, not after), so overlaying the
	// saver's latest desired set at assignment time is the only race-free
	// guarantee that a concurrent snapshot can't drop the unsaved tags (PR #659).
	//
	// It is also where a snapshot OLDER than the one on screen is refused
	// (BUG-3036): every writer in this pane answers with the whole row, so a
	// response that is merely slow would otherwise put an earlier row over a later
	// one while the server keeps the later. Ordered by the row's `seq` — see
	// `itemSnapshotOrder.ts` for why that and not a dispatch count. A refused
	// snapshot returns the item already shown, so `item = withInflightTags(x)`
	// leaves it untouched; a site that goes on to USE `x` after assigning it asks
	// `isOlderSnapshot` itself first.
	function withInflightTags(next: Item): Item {
		const shown = untrack(() => item);
		if (shown && isOlderSnapshot(shown, next)) return shown;
		const saver = tagSavers.get(next.id);
		// Only a burst typed under the CURRENT identity owns `item.tags` (BUG-3084): the identity listener's load would otherwise render the
		// previous user's pending tags. Untracked because some callers run inside
		// reactive scopes and this must not make them depend on the epoch.
		const ours = saver?.running && saver.epoch === untrack(() => captureIdentity());
		return ours ? { ...next, tags: JSON.stringify(saver.desired) } : next;
	}

	// Realtime-refresh convenience: applies the content-adoption rule (under
	// collab the editor reads Y.Doc so adopt server content verbatim; otherwise
	// preserve the live local content unless a clean raw editor or a clean
	// read-only pane follows the row) and the tag overlay. The kept body keeps
	// ITS `content_state` (BUG-3050 U3): the new row's marker describes the new
	// row's body, and a render reading it would label a body it was not about.
	function adoptServerItem(updated: Item): Item {
		// BUG-4996: after Reload/restore the clean, unseeded raw editor mirrors
		// item.content. Adopt the received seq AND body before its first edit
		// seeds rawBase; never pair a new seq with a locally retained old body.
		// Pending typing and the rich-to-raw seed still own their shown text.
		if (collabProvider || item?.content == null || (rawMode && rawSeedMarkdown === null && rawContentSaver.pending === null)) return withInflightTags(updated);
		// A read-only pane with no unsaved edit has no typing to protect.
		if (!rawMode && !canEdit && !localDirty && rawContentSaver.pending === null) return withInflightTags(updated);
		return withInflightTags({ ...updated, content: item.content, content_state: item.content_state });
	}

	/**
	 * A re-read an SSE event or sync pass asked for while a save was in flight or
	 * the title was being edited (BUG-3036). Those used to be SKIPPED, so a change
	 * made elsewhere during a save was dropped until something unrelated caused a
	 * refresh, and the save's response then installed its own older row.
	 *
	 * Deferring is safe only because of the snapshot order in `withInflightTags`:
	 * the re-read may resolve before or after the save it waited on, and an older
	 * row cannot replace a newer one either way.
	 *
	 * A plain `let`, like `hasPending` in FieldEditor: the effect below reads it,
	 * and making it reactive would have the effect's own write retrigger it.
	 */
	let refreshOwed = false;

	/**
	 * Item changes delivered while no item of the current load is installed
	 * (BUG-3198). `loadData` installs `item` only after its item read AND the
	 * index bootstrap resolve, and the bootstrap is the slow leg, so a change
	 * can land after the item read and be delivered before `item` exists. The
	 * handlers record the ids such a delivery names (or `full` for a
	 * full_refresh) instead of dropping them, and `loadData` refetches the item
	 * once if the record names the item it installed. That re-read is issued
	 * AFTER the change, so no ask is answered by an older read (BUG-3192
	 * Unit A's invariant). Reset at the start of every load. A plain `let`,
	 * like `refreshOwed`: nothing renders from it.
	 */
	let changedDuringLoad: ChangedDuringLoad = emptyChangedDuringLoad();

	/** `collIds`: collections whose schema migration changed item values (a
	 *  `collection_updated` with `items_changed`), which names no item. */
	type ChangedDuringLoad = { ids: Set<string>; full: boolean; collIds: Set<string> };

	function emptyChangedDuringLoad(): ChangedDuringLoad {
		return { ids: new Set(), full: false, collIds: new Set() };
	}

	function noteChangeDuringLoad(ids: Iterable<string>, full = false, collIds: Iterable<string> = []) {
		for (const id of ids) changedDuringLoad.ids.add(id);
		if (full) changedDuringLoad.full = true;
		for (const id of collIds) changedDuringLoad.collIds.add(id);
	}

	async function runOwedRefresh() {
		if (destroyed || !item) return;
		const reqItemId = item.id;
		const reqWsSlug = wsSlug;
		const myItemGen = ++itemGen;
		try {
			const updated = await api.items.get(reqWsSlug, reqItemId);
			// `destroyed` after every await too (BUG-3198): the
			// load path now calls this, and a pane closed mid-read bumps
			// loadGeneration but not itemGen, so the item fence alone let the
			// response land in a destroyed instance.
			if (destroyed || !item || item.id !== reqItemId || myItemGen !== itemGen) return;
			// Follow-ups read the row actually installed (see the SSE re-read).
			item = adoptServerItem(updated);
			void refreshCollectionIfMoved(item);
			const links = await refreshLinksPreservingOnFailure(reqWsSlug, item.id);
			if (destroyed || !item || item.id !== reqItemId || myItemGen !== itemGen) return;
			itemLinks = links;
		} catch {
			// Best-effort, as the refreshes it stands in for.
		}
	}

	$effect(() => {
		// Tracks the two conditions the refreshes were deferred on, and nothing
		// else: `refreshOwed` is plain, and the re-read runs untracked.
		if (saveStatus === 'saving' || editingTitle) return;
		if (!refreshOwed) return;
		refreshOwed = false;
		untrack(() => void runOwedRefresh());
	});

	// BUG-2178: an SSE / delta-sync adoption can change the item's
	// COLLECTION — a cross-collection move by another user/tab, or this pane's
	// own move when the full-page host's retarget same-ref-guards to a noop
	// (a same-workspace move keeps the slug). `collection` — and the schema
	// derived from it — would silently keep the OLD collection's shape, so
	// fields rendered/validated against the wrong schema. Refetch by the
	// adopted slug when it diverges, fenced with the same collectionGen every
	// other collection write uses (last-started wins).
	async function refreshCollectionIfMoved(adopted: Item) {
		// EMBEDDED only: the pane derives its collection context from
		// item.collection_slug (effectiveCollSlug), so a moved item must get
		// the target collection's schema. A NON-embedded master keeps the
		// route-authoritative collSlug on a remote move (the route itself is
		// stale — a bigger, separately-tracked problem), and refreshing its
		// collection object there would render the target collection's
		// name/icon under the source route's URL — mixed state worse than
		// consistently stale.
		if (!embedded) return;
		const newSlug = adopted.collection_slug;
		if (!newSlug || !collection || collection.slug === newSlug) return;
		const collGen = ++collectionGen;
		// `adoptCollection` deliberately accepts a STALE generation when it
		// corrects the shown collection to the live item's, so it is not a fence
		// against an identity change (BUG-3084). This one is.
		const gen = loadGeneration;
		try {
			const fresh = await api.collections.get(wsSlug, newSlug);
			if (gen !== loadGeneration) return;
			// adoptCollection carries BOTH fences this site pioneered
			// (BUG-2178): generation order for same-collection
			// refreshes, and the live-item semantic check — now anchored on
			// stable collection_id rather than slug, so a reused slug can't
			// satisfy it (BUG-2602).
			adoptCollection(fresh, collGen);
		} catch {
			// Ignore — the next event / reload catches up.
		}
	}

	// Load the workspace's distinct tags for autocomplete. Pure data-fetch
	// keyed on the workspace slug (see the $effect below) — kept separate from
	// the item-load path per the Svelte 5 effect-splitting convention.
	async function loadTagSuggestions(ws: string) {
		if (!ws) return;
		// Keyed on the workspace alone below, which an identity change does not
		// move (BUG-3084): the previous user's tag vocabulary would land in the
		// new user's autocomplete. The identity listener re-runs this.
		const identity = captureIdentity();
		try {
			const all = await api.tags.list(ws);
			// Drop stale results: if the workspace changed while this request
			// was in flight (page instance reused across navigation, or a
			// post-save reload for a now-previous workspace), don't overwrite
			// the current workspace's suggestions (PR #659).
			if (ws !== wsSlug || !identityHeld(identity)) return;
			tagSuggestions = all.map((t) => t.tag);
		} catch {
			if (ws === wsSlug && identityHeld(identity)) tagSuggestions = [];
		}
	}

	$effect(() => {
		// `wsSlug` is the dependency; the entry capture inside is not, or this
		// effect would re-run on every identity change beside the listener.
		const ws = wsSlug;
		untrack(() => loadTagSuggestions(ws));
	});

	// stampSourceUrl writes the pad_source_url + pad_imported_at orphan
	// keys into the item's `fields` JSON. The keys aren't declared in
	// any collection schema — `internal/items/validate.go` only iterates
	// declared fields, so unknown keys round-trip through PATCH without
	// migration. See PLAN-1467's ghost-field design.
	//
	// Keys are namespaced with the `pad_` prefix so they cannot collide
	// with a user-defined `source_url` field — without the prefix, an
	// existing collection with that key in its schema would conflict
	// both at validate time and at chip-render time.
	//
	// Race: this used to send the FULL fields blob, merged onto a
	// snapshot re-fetched immediately before the PATCH. A re-read
	// narrows the window and cannot close it, so a concurrent field
	// edit landing inside it was reverted (BUG-3049). The write is now
	// a `fields_patch` of exactly the two keys this function owns —
	// the server merges per key, so no other field can be reverted
	// regardless of timing, and the re-fetch is gone with the blob it
	// existed to build. No `expected_updated_at`: there is nothing to
	// guard, since a concurrent write to these two keys does not exist
	// (nothing else writes them) and the token could not discriminate
	// one inside the same second anyway (BUG-3037).
	//
	// Item identity is captured before the await so a navigation
	// during the in-flight PATCH cannot stamp the WRONG item with
	// the source URL: the assignment to `item` is gated on the
	// page still showing the same item we started with.
	async function stampSourceUrl(meta: ImportURLResponse) {
		if (!item) return;
		const targetItem = item;
		const targetWs = wsSlug;
		// Generation fence closes the A→B→A gap the id-only check missed — a
		// stale GET could otherwise issue a full-fields PATCH against a
		// re-shown item.
		const gen = loadGeneration;
		try {
			// HT-2176 Option A (TASK-2172): NO peeking recheck. New imports are
			// blocked at the trigger (refreshFromSource / handleImportInserted gate
			// on `mutationsEnabled`); this only ever runs as the automatic
			// continuation of an import the user STARTED before the pane opened, so
			// it completes normally (stamping the master's own pre-pane content).
			const fresh = await api.items.update(targetWs, targetItem.id, {
				fields_patch: {
					pad_source_url: meta.source_url,
					pad_imported_at: meta.fetched_at
				}
			});
			if (switchedAway(targetItem, gen)) return;
			item = withInflightTags(fresh);
		} catch (err) {
			// Non-fatal: the content was inserted regardless of whether
			// the stamping succeeded. Toast so the user knows the
			// "Refresh from source" affordance won't be available.
			console.warn('failed to stamp source_url', err);
			if (switchedAway(targetItem, gen)) return;
			toastStore.show(
				'Imported, but source_url not saved — refresh affordance disabled',
				'error'
			);
		}
	}

	// handleImportInserted runs after the modal splices markdown into
	// the editor. Per PLAN-1467 we only stamp source_url when (a) the
	// item had no prior content and (b) source_url is not already set.
	//
	// `ctx.wasEmpty` comes from the modal which captured editor.isEmpty
	// BEFORE inserting. Under collab the editor reflects the
	// authoritative Y.Doc — which can hold user edits that haven't yet
	// been flushed to item.content (the database snapshot). Checking
	// item.content here would let a mixed/manual document be stamped
	// as source-backed if it happened to not have synced yet.
	function handleImportInserted(meta: ImportURLResponse, ctx: { wasEmpty: boolean }) {
		if (!item || !mutationsEnabled) return;
		const alreadyStamped =
			typeof fields.pad_source_url === 'string' && fields.pad_source_url.length > 0;
		if (!ctx.wasEmpty || alreadyStamped) return;
		void stampSourceUrl(meta);
	}

	// "Refresh from source" affordance. Re-fetches the source URL,
	// asks the user to confirm (the action is destructive — it
	// replaces the editor's content), then runs the same insert
	// pipeline as the modal: marked → HTML → editor.insertContent.
	// Diff-preview is intentionally deferred (see PLAN-1467 risks);
	// the Yjs op-log provides recoverable history.
	let refreshing = $state(false);
	async function refreshFromSource() {
		const url = fields.pad_source_url;
		if (!url || typeof url !== 'string' || !item || !editorInstance || !mutationsEnabled) return;
		// Capture the item + editor instance before any awaits. A user
		// who confirms the refresh and then navigates to another item
		// before the fetch returns would otherwise have their NEW item
		// clobbered with the OLD item's source content. After each
		// await we re-check the captured values match the live state
		// and bail if not.
		const targetItem = item;
		const targetEditor = editorInstance;
		// Generation fence alongside the item/editor identity checks —
		// closes the A→B→A gap and keeps A's spinner/toast off B.
		const gen = loadGeneration;
		// The shared dialog, not a native confirm() (TASK-2221, audit C39).
		const ok = await confirmDialog.request({
			title: 'Refresh from source?',
			message:
				`Replace the current content with a fresh fetch from:\n${url}\n\n` +
				'Your existing content will be replaced. Undo is available via the editor history.',
			confirmLabel: 'Replace content',
			danger: true
		});
		if (!ok) return;
		// The dialog is an await: the same fence the fetch below takes.
		if (switchedAway(targetItem, gen) || editorInstance !== targetEditor) return;
		refreshing = true;
		try {
			const resp = await api.importURL(url);
			// Bail if the user navigated to a different item — applying
			// the refresh now would target the wrong document AND stamp
			// the wrong source URL. The `editorInstance !== targetEditor` arm
			// still guards genuine editor remounts (item switch /
			// forceRefreshNonce). The `!targetEditor.isEditable` arm is the
			// master-freeze backstop (PLAN-2179 DR-1 / TASK-2180): `peeking` no
			// longer remounts the editor, so a source-refresh confirmed pre-pane
			// keeps the SAME live `targetEditor` — but that editor is now frozen,
			// and this full content REPLACE is exactly the mutation the freeze
			// forbids. Drop it (the old peeking `{#key}` remount dropped it via the
			// identity arm); no crash, no committed-content loss (the doc is in the
			// retained Y.Doc).
			if (switchedAway(targetItem, gen) || editorInstance !== targetEditor || !targetEditor) {
				return;
			}
			// Frozen: the replace is dropped, and the user is told rather than
			// left to find the old content (BUG-2177). Not
			// replayed on thaw: a whole-document replace landing minutes later,
			// while the user is not looking, is worse than asking them to repeat it.
			if (!targetEditor.isEditable) {
				toastStore.show('The refresh from source was interrupted because the editor became read-only before it finished (for example, a pane opened over it). Try it again.', 'error');
				return;
			}
			const html = marked.parse(resp.markdown, { async: false }) as string;
			// Replace the entire document: select all, delete, insert.
			// Under collab the Y.Doc tracks each transaction so peers
			// converge on the new state.
			targetEditor
				.chain()
				.focus()
				.selectAll()
				.deleteSelection()
				.insertContent(html)
				.run();
			// Bump imported_at and refresh source_url in case it
			// resolved through a different final URL on this fetch.
			// stampSourceUrl's own guard re-checks identity.
			await stampSourceUrl(resp);
			if (!switchedAway(targetItem, gen)) {
				toastStore.show('Refreshed from source', 'success');
			}
		} catch (err) {
			if (!switchedAway(targetItem, gen)) {
				toastStore.show(err instanceof Error ? err.message : 'Refresh failed', 'error');
			}
		} finally {
			// Clear the spinner for the originating item only. loadData resets
			// `refreshing` on a switch so B always starts clean; guarding here
			// stops a superseded refresh from clearing a NEWER item's spinner.
			// Navigating away already signals "user moved on".
			if (!switchedAway(targetItem, gen)) refreshing = false;
		}
	}

	async function updateAssignedUser(userId: string | null) {
		if (!item || !canEdit) return;
		// Capture target + generation before the await; drop the post-await
		// write if the pane switched items mid-request (PLAN-2105 / TASK-2112).
		const targetItem = item;
		const gen = loadGeneration;
		const saveTok = saves.begin();
		try {
			const update: Record<string, any> = {};
			if (userId) {
				update.assigned_user_id = userId;
			} else {
				update.clear_assigned_user = true;
			}
			const updated = await api.items.update(wsSlug, targetItem.id, update);
			if (gen !== loadGeneration || item?.id !== targetItem.id) return;
			item = withInflightTags(updated);
			showSaved(saveTok);
		} catch {
			if (gen !== loadGeneration || item?.id !== targetItem.id) return;
			toastStore.show('Failed to update assignment', 'error');
		} finally {
			saves.settle(saveTok);
		}
	}

	async function updateAgentRole(roleId: string | null) {
		if (!item || !canEdit) return;
		// Capture target + generation before the await; drop the post-await
		// write if the pane switched items mid-request (PLAN-2105 / TASK-2112).
		const targetItem = item;
		const gen = loadGeneration;
		const saveTok = saves.begin();
		try {
			const update: Record<string, any> = {};
			if (roleId) {
				update.agent_role_id = roleId;
			} else {
				update.clear_agent_role = true;
			}
			const updated = await api.items.update(wsSlug, targetItem.id, update);
			if (gen !== loadGeneration || item?.id !== targetItem.id) return;
			item = withInflightTags(updated);
			showSaved(saveTok);
		} catch {
			if (gen !== loadGeneration || item?.id !== targetItem.id) return;
			toastStore.show('Failed to update role', 'error');
		} finally {
			saves.settle(saveTok);
		}
	}

	// The 5s-idle debounce timer, the per-item `lastFlushedContent` dedupe
	// state, and the two-stage dedupe decision for the collab-snapshot flush
	// path all live in `collabFlusher` (createCollabFlusher, defined below,
	// TASK-2082). It's distinct from contentDebounceTimer (which the legacy
	// non-collab and raw-mode paths still use) so the two firings don't trample
	// each other on rapid mode toggles.

	// The Editor's synchronous dirty signal (TASK-2232): the same marks
	// handleContentUpdate sets, set at the keystroke rather than when the
	// coalesced markdown arrives, so an SSE refresh in between still sees the
	// pane dirty. Peeking-gated on the singleton exactly as below.
	// The dirty marks for an editor burst (TASK-2232): raised at the keystroke,
	// and put back if the burst settles on unchanged markdown (see
	// createBurstDirty). The singleton is touched only by the active side, as
	// handleContentUpdate does.
	const burstDirty = createBurstDirty({
		localDirty: () => localDirty,
		setLocalDirty: (v) => { localDirty = v; },
		ownsStore: () => !collabProvider || !peeking,
		storeDirty: () => editorStore.dirty,
		setStoreDirty: (v) => editorStore.setDirty(v),
	});
	function handleEditorDirty() {
		burstDirty.changed();
	}
	function handleEditorUnchanged() {
		burstDirty.settledUnchanged();
	}

	function handleLocalChange() {
		if (seeding) return;
		const ctx = activeCollabContext;
		if (collabProvider && ctx && !ctx.retired) collabFlusher.noteOwed(ctx.itemId);
	}

	function handleContentUpdate(markdown: string) {
		// Capture the latest editor markdown for the teardown-flush fallback
		// (readEditorMarkdown). onUpdate fires on every transaction, so this
		// shadow always holds the newest edit — captured while the editor is
		// live, before any unmount tears it down (TASK-2117).
		lastEditorMarkdown = markdown;
		// A real change: the dirty marks this burst raised are now owed a save.
		burstDirty.delivered();
		// Collab-active path: 5s idle flush of items.content via the
		// `?source=collab-snapshot` bypass (server skips the applier
		// loop, writes items.content directly). Y.Doc op-log is
		// canonical for live state; items.content stays "reasonably
		// fresh" for search / share-page / API consumers. Per
		// TASK-1260 / PLAN-1248.
		//
		// Deliberately NOT peeking-gated (TASK-2172 / D2): while peeking the
		// editor is `editable=false`, so the USER can't type — this fires only
		// for REMOTE collab ops syncing into the still-live Y.Doc. Persisting
		// that canonical remote state as a background snapshot is exactly the
		// retain-alive posture (the acceptance carves out remote sync); gating
		// it here would half-tear-down the provider the freeze must keep whole.
		// The per-instance SHADOW (`localDirty`) likewise updates unconditionally.
		// But the SINGLETON `editorStore.dirty` IS peeking-gated (PLAN-2179 DR-2 /
		// TASK-2181): it's owned by the ACTIVE side, so a FROZEN instance's remote
		// traffic must not flip it — else a preview's background sync corrupts
		// +layout's self-save suppression for the ACTIVE item.
		if (collabProvider) {
			if (!peeking) editorStore.setDirty(true);
			localDirty = true;
			collabFlusher.schedule(activeCollabContext, markdown);
			return;
		}
		clearTimeout(contentDebounceTimer);
		// Cancel any pending RAW-mode saver debounce too — this legacy
		// non-collab path and the raw saver shared one timer before
		// TASK-2029 split them; cancelling both preserves the mode-toggle
		// non-trample the single shared timer guaranteed.
		rawContentSaver.cancel();
		editorStore.setDirty(true);
		localDirty = true;
		contentDebounceMarkdown = markdown;
		contentDebounceTimer = setTimeout(() => {
			if (!item) return;
			// Capture identity at fire time. loadData cancels this timer on a
			// switch, so it normally can't fire for a stale item — but an
			// already-dispatched PATCH resolving late must not leak its
			// saved/error feedback onto a switched-in item.
			const reqItem = item;
			const gen = loadGeneration;
			const saveTok = saves.begin();
			// Set lastSaveTime BEFORE the API call so the SSE guard works
			// even if the SSE event arrives before the response.
			editorStore.setLastSaveTime(Date.now());
			localLastSaveTime = Date.now();
			const allItems = localIndex.getAll(wsSlug);
			let toSave = markdown;
			if (allItems.length > 0) {
				toSave = markdownToWikiLinks(toSave, allItems);
			}
			toSave = cleanBrokenLinks(toSave);
			// Stamped, like every content write this pane sends (BUG-3080), and
			// refused rather than replacing another tab's unstored edits
			// (BUG-3230 U0); overwrite is the user's answer, resent once.
			const send = (overwrite: boolean) =>
				api.items.update(wsSlug, reqItem.id, {
					content: toSave,
					client_write: nextClientWrite(),
					refuse_pending_edits: true,
					...(overwrite ? { overwrite_pending_edits: true } : {}),
				});
			send(false).catch(async (e) => {
				if (switchedAway(reqItem, gen) || !isEditsNotStoredRefusal(e)) throw e;
				const overwrite = await askToOverwritePendingEdits(reqItem.id, gen, pendingEditsReason(e));
				if (!overwrite || switchedAway(reqItem, gen)) return null;
				// Newer typing since this save was armed has its own debounced
				// save, which asks again; resending this older text would
				// replace it.
				if (currentEditorMarkdown() !== markdown) return null;
				// Reading the current text may have delivered the editor's pending
				// change, re-arming the debounce with this same text (typed away
				// and back inside the window). This resend carries it; drop the
				// second save rather than send it twice.
				if (contentDebounceMarkdown === markdown) {
					clearTimeout(contentDebounceTimer);
					contentDebounceTimer = undefined;
					contentDebounceMarkdown = null;
				}
				return send(true);
			}).then((sent) => {
				if (switchedAway(reqItem, gen)) return;
				// Kept: the text was not stored, so the pane stays dirty.
				if (sent === null) return;
				// BUG-3230 U2: an overwrite that deleted another tab's edits says so.
				const discarded = prunedEditsNotice(sent);
				if (discarded) toastStore.show(discarded, 'info');
				// Don't overwrite item -- resetting editorContent would
				// clobber anything typed since the debounce started.
				editorStore.setLastSaveTime(Date.now());
				localLastSaveTime = Date.now();
				editorStore.setDirty(false);
				localDirty = false;
				showSaved(saveTok);
			}).catch((e) => {
				if (switchedAway(reqItem, gen)) return;
				// A newer write of this tab already landed and owns the outcome.
				if (isSupersededWriteError(e)) return;
				toastStore.show('Failed to save content', 'error');
			}).finally(() => saves.settle(saveTok));
		}, 1200);
	}

	// activeCollabContext holds the (workspace, item) the currently-
	// connected provider was minted against. Capturing this at
	// $effect-body time (NOT at flush time) makes the flush path
	// resistant to navigation: if the user moves to a new item
	// between schedule and fire, the timer-driven and cleanup-driven
	// flushes still PATCH the OLD item's URL with its OLD markdown,
	// so we never cross-write one item's content into another.
	let activeCollabContext: (CollabFlushContext & { identityEpoch: number; retired: boolean }) | null = null;

	// Provider we've already attempted the lazy seed against. Reset
	// implicitly when collabProvider is replaced (the new provider
	// !== seededProvider, so the seed effect re-fires). Per
	// TASK-1261 / PLAN-1248.
	let seededProvider: CollabProvider | null = null;
	let seeding = false;

	// collabFlusher (TASK-2082) owns the collab-snapshot flush's scheduling,
	// 5s debounce, per-item `lastFlushedContent` dedupe state, and the
	// two-stage dedupe decision (editor-space short-circuit + storage-space
	// compare). Everything Svelte-reactive / API / editor-coupled the module
	// can't own is injected below:
	//
	//   - schedule() replaces the old `scheduleCollabFlush` (5s idle arm).
	//   - flush()    replaces the old `runCollabFlush` (called directly by the
	//                rich→raw toggle, acting on the returned outcome).
	//   - flushNow() replaces the old `flushCollabNow` (editor teardown +
	//                beforeunload; reads the live editor markdown then flushes).
	//   - cancel()/resetDedup() replace the inline `clearTimeout(collabFlushTimer)`
	//     / `lastFlushedContent = null` sites.
	//
	// The PATCH + all reactive bookkeeping (saveStatus / editorStore / toast /
	// showSaved), the op-log-cursor read, and the post-await force_refresh check
	// stay HERE in the injected `save` — the module owns none of it. This
	// mirrors contentSaver's split: the module owns timing/dedup; the page owns
	// the effectful bits it's coupled to.
	// BUG-3124 unit B: see watermarkStamper.ts.
	const stampCollabWatermark = createWatermarkStamper({
		cursorFor: (itemId) =>
			collabProvider && collabProvider.itemID === itemId ? collabProvider.lastOpLogID : 0,
		isRecovering: () => forceRefreshInFlight,
		send: (ws, itemId, cursor, contentSHA256, keepalive) =>
			api.items.stampCollabWatermark(ws, itemId, cursor, contentSHA256, { keepalive }),
	});

	// A cursor advance with no editor update never reaches the flusher (BUG-3124);
	// settle it, for the context that is still current and still this user's.
	// Component-level rather than inline in the provider's $effect, so the
	// identity read is not lexically inside a reactive scope.
	function settleCollabIfCurrent(ctx: NonNullable<typeof activeCollabContext>): void {
		if (activeCollabContext === ctx && !ctx.retired && identityHeld(ctx.identityEpoch)) {
			collabFlusher.settle(ctx);
		}
	}

	// Memoize the active context's canonical seed while the editor is alive
	// (BUG-3197): the teardown flush runs after the child editor is destroyed.
	// Called from the editor-mount callback and at context creation, whichever
	// comes second finds both present. Untracked, because both callers must
	// not depend on editorInstance: the collab effect owns the provider, and a
	// tracked read there would rebuild it when the editor mounts.
	function primeCanonicalSeed(): void {
		untrack(() => {
			if (activeCollabContext && editorInstance) collabFlusher.prime(activeCollabContext);
		});
	}

	const collabFlusher = createCollabFlusher({
		idleMs: 5_000,
		// Force-refresh recovery gate: while in flight, any Y.Doc-derived
		// markdown is stale relative to canonical server content, so both
		// scheduling and running bail (TASK-1319).
		isRecovering: () => forceRefreshInFlight,
		normalize: (markdown) => unescapeDocLinks(markdown),
		// Serialize against the CAPTURED workspace (the item being flushed),
		// not the live route `wsSlug`. A background/unmount flush can fire
		// after navigating to another workspace; the PATCH already targets
		// `ws`, so the link index must match it.
		serialize: (normalizedMarkdown, ws) => {
			const allItems = localIndex.getAll(ws);
			let toSave = normalizedMarkdown;
			if (allItems.length > 0) {
				toSave = markdownToWikiLinks(toSave, allItems);
			}
			return cleanBrokenLinks(toSave);
		},
		// Markdown for a flush-now (editor teardown + beforeunload). Prefer
		// the LIVE editor's storage, but fall back to `lastEditorMarkdown`
		// (the shadow captured on every edit) when the editor can't be read.
		//
		// The fallback is load-bearing, NOT belt-and-suspenders. On BOTH
		// teardown paths — item switch (the {#key `${item.id}...`} re-key)
		// and full pane-close (<ItemDetail> unmount) — Svelte destroys the
		// child <Editor> BEFORE this component's top-level collab $effect
		// cleanup runs: top-level $effects are deferred to component pop(),
		// so in teardown order they sit AFTER the template render effect that
		// owns the <Editor> branch (confirmed by
		// src/lib/collab/teardownOrder/order.svelte.test.ts). So at flush time
		// `editorInstance` points at an already-destroyed Tiptap. It happens
		// to still return cached markdown today, but that's a Tiptap
		// implementation detail; the shadow makes the flush correct even if a
		// Tiptap upgrade clears storage on destroy. Both paths are locked by
		// e2e/pane-collab-teardown.spec.ts (type + close/switch within the
		// idle window → the edit reaches items.content). Returns null only
		// when the editor is unreadable AND no edit was ever captured, so
		// flushNow no-ops (nothing to lose).
		readEditorMarkdown: () => {
			// Only read live storage while the editor is genuinely alive. On
			// the teardown paths the <Editor> is already destroyed by the time
			// this runs (see the shadow comment above), so we take the shadow —
			// which is why the shadow, not Tiptap's post-destroy cache, is the
			// tested teardown path. `beforeunload` fires while the editor is
			// still alive, so it reads live storage.
			if (editorInstance && !editorInstance.isDestroyed) {
				try {
					const md = (editorInstance.storage as any).markdown?.getMarkdown?.();
					if (md != null) return md;
				} catch {
					// Live read failed — fall through to the shadow.
				}
			}
			return currentEditorMarkdown();
		},
		// Gate per-item lastFlushedContent seeding: only record the flush if
		// the item we flushed is still active, else a stale flush pollutes the
		// new page's dedupe state.
		isActiveItem: (itemId) => !!item && item.id === itemId,
		// BUG-3124 unit B: a deduped flush proves this tab's document renders to
		// the body the server holds; stamp the flush watermark (no PATCH, so no
		// version row and no seq bump). Rules live in watermarkStamper.ts.
		stampWatermark: (input) => stampCollabWatermark(input),
		// The editor's own serialization of the seed (BUG-3197), so a view of a
		// body the editor does not reproduce byte for byte still dedupes.
		canonicalize: (markdown) => {
			if (!editorInstance) return null;
			try {
				return canonicalEditorMarkdown(editorInstance, markdown);
			} catch {
				return null;
			}
		},
		canonicalizeFlat: (markdown) => {
			if (!editorInstance) return null;
			try {
				return canonicalEditorMarkdown(editorInstance, markdown, { flatSoftBreaks: true });
			} catch {
				return null;
			}
		},
		// The actual PATCH + reactive bookkeeping. Owns saveStatus /
		// editorStore / toast / showSaved, the op-log-cursor read, and the
		// post-await force_refresh check (returns 'skipped' when it fires so
		// the module doesn't record a known-stale base as lastFlushedContent).
		save: async ({ ws, itemId, toSave, keepalive }) => {
			// Snapshot the load generation at flush-start so the UI-feedback
			// gate below also closes the A→B→A gap (id re-matches but a newer
			// load replaced the item). The PATCH itself still targets
			// the captured `itemId`/`ws` (never-cross-write, unchanged).
			const genAtFlush = loadGeneration;
			// UI mutations only fire when:
			//   - This is a foreground (user-driven) flush (!keepalive), AND
			//   - The user is still looking at the item we're flushing, AND
			//   - No newer load has superseded this generation.
			// Background (keepalive=true) cleanup flushes after navigation MUST
			// NOT touch saveStatus / lastSaveTime — those slots belong to
			// whatever item the user is now on, and stamping them from a stale
			// flush leaves the new page pinned in 'Saving...' indefinitely.
			const isForegroundCurrent = (): boolean =>
				!keepalive && !!item && item.id === itemId && genAtFlush === loadGeneration;

			// Only a foreground flush owns the indicator; a keepalive flush after
			// navigation begins nothing, so it settles nothing.
			let saveTok: SaveToken | null = null;
			if (isForegroundCurrent()) {
				saveTok = saves.begin();
				localLastSaveTime = Date.now();
				// Singleton editorStore is owned by the ACTIVE side only: a FROZEN
				// (peeking) instance stamps its own shadow above but must not touch the
				// singleton (PLAN-2179 DR-2 / TASK-2181). `saveStatus` is per-instance.
				if (!peeking) editorStore.setLastSaveTime(Date.now());
			}
			try {
				// Pass the provider's per-tab op-log cursor (TASK-1319) so the
				// server can advance the GC watermark when this tab is caught
				// up to MAX(op-log.id). When the cursor is below MAX (peer ops
				// not yet applied here) the server leaves the watermark
				// untouched — the GC sweeper must not delete rows this markdown
				// doesn't reflect. The cursor reflects the provider tracking
				// THIS item; if a navigation has already swapped to another
				// item the foreground flush path bails earlier on dedupe and
				// this code doesn't run.
				const opLogCursor =
					collabProvider && collabProvider.itemID === itemId
						? collabProvider.lastOpLogID
						: undefined;
				await api.items.flushCollabContent(ws, itemId, toSave, {
					keepalive,
					opLogCursor,
					// BUG-3080: two teardown flushes are both dispatched before
					// either answers, so only the server can order them — by
					// this stamp. Deliberately NO expected_seq here: both would
					// carry the same one, and the older landing first would get
					// the NEWER refused.
					clientWrite: nextClientWrite(),
				});
				// Post-await force_refresh check: a force_refresh frame can
				// arrive WHILE the PATCH is in flight (server already accepted,
				// items.content already overwritten — the server-side gate
				// covers the happens-before case where MIN had advanced past
				// our cursor by the time the request landed). Refuse to record
				// this flush as authoritative locally — returning 'skipped'
				// stops the flusher seeding lastFlushedContent from a
				// known-stale base and skips the saveStatus update.
				if (forceRefreshInFlight) return 'skipped';
				if (isForegroundCurrent()) {
					localLastSaveTime = Date.now();
					localDirty = false;
					// Singleton editorStore: active side only (PLAN-2179 / TASK-2181) —
					// a frozen preview's remote-op flush updates only its shadow above.
					if (!peeking) {
						editorStore.setLastSaveTime(Date.now());
						editorStore.setDirty(false);
					}
					if (saveTok) showSaved(saveTok);
				}
				return 'flushed';
			} catch (e) {
				// Superseded (BUG-3080): a newer flush of this tab already
				// landed. Not an error, and not recorded as the last flushed
				// content either — this body is not what the server holds.
				// Classified inline rather than by a call: this catch runs after an
				// await with no fence of its own, and the answer is needed on
				// every arm, foreground or not.
				if (e instanceof PadApiError && e.code === 'superseded_write') return 'skipped';
				if (isForegroundCurrent()) {
					toastStore.show('Failed to save content', 'error');
				}
				return 'failed';
			} finally {
				// The force_refresh and superseded returns included (BUG-3044).
				if (saveTok) saves.settle(saveTok);
			}
		},
	});

	// The raw-markdown content saver (TASK-2029, extracted from this page).
	// Owns the 1.2s debounce, the "pending markdown" dirty tracker (was
	// `rawPendingMarkdown`), and flush-now for the keepalive-on-unload
	// (BUG-2024) + rich↔raw toggle-drain paths. `saver.pending` is tracked
	// alongside contentDebounceTimer so toggling out of raw mode (via
	// flushRawIfPending below) can synchronously land the pending edit
	// BEFORE the collab provider mints — otherwise the debounced PATCH
	// fires after the provider is up, gets routed through the applier path,
	// and races peer state. The PATCH + all
	// reactive bookkeeping stays here as the injected `save`.
	const rawContentSaver = createContentSaver({
		debounceMs: 1200,
		onFailedChange: (failed) => {
			rawSaveFailed = failed;
		},
		save: (markdown, { keepalive }) => {
			if (!item) return;
			// DISCARD RATHER THAN PERSIST WHEN THE IDENTITY MOVED (BUG-3005).
			//
			// This markdown was typed by whoever was signed in when they typed
			// it. If a different user is signed in now, writing it means one
			// account's unsaved edit is persisted as another's — a WRITE under
			// the wrong identity, which is a different class from the display
			// leaks the rest of that fix is about.
			//
			// The keepalive path is why this is load-bearing rather than
			// theoretical: an identity change RELOADS this tab, the reload fires
			// `beforeunload`, and that handler flushes pending raw markdown with
			// `keepalive: true` — a request deliberately built to outlive the
			// page, and it would go out carrying the NEW user's cookie. The fix
			// that reloads is what makes this reachable, so it ships with it.
			//
			// Compared against the epoch captured when this item was LOADED,
			// which is the identity the editor's contents belong to.
			if (authStore.identityEpoch !== identityEpochAtLoad) return;
			// HT-2176 Option A (TASK-2172): NO peeking recheck here. NEW raw input
			// is blocked at the editor (`readonly={!canEdit || peeking}`), so this
			// only ever fires for a debounced save the user INITIATED before the
			// pane opened — which is allowed to complete (persists the master's own
			// pre-pane content; no provider teardown).
			// Capture the item id this PATCH was scoped to so a
			// late-arriving response after navigation to a new item
			// can't apply the old item's snapshot to the new page
			// state (cross-item bleed).
			// The load generation is captured alongside it to close the
			// A→B→A gap the id-only check missed — a returning id can match a
			// re-shown item that a newer load already replaced.
			const reqItemId = item.id;
			const genAtSave = loadGeneration;
			if (keepalive) {
				// BUG-2024 keepalive-on-unload path. Fire an immediate
				// keepalive PATCH so the edit survives page teardown
				// (keepalive holds the request open past unload). If the
				// user cancels the navigation ("Stay"), clear the dirty
				// state once it lands so a later unload doesn't re-prompt
				// / re-PATCH already-saved content.
				//
				// BUG-3230 U0: it asks to be REFUSED rather than delete another
				// tab's unstored edits, and nobody is here to answer a dialog,
				// so the text is kept in this browser BEFORE the request goes
				// out (the page may be gone before any answer) and removed only
				// when a response says it landed. The next open offers it.
				const draftUser = authStore.userId;
				// BUG-3540: the base this text was seeded from; a stale one is
				// refused (update_conflict) and the kept draft is offered back.
				const keepaliveBase = rawBase.current;
				noteRawSend(markdown);
				keepOneShotDraft(draftUser, reqItemId, markdown, keepaliveBase ? { seq: keepaliveBase.seq, body: keepaliveBase.content } : null);
				return api.items
					.update(
						wsSlug,
						reqItemId,
						{
							content: markdown,
							client_write: nextClientWrite(),
							refuse_pending_edits: true,
							...(keepaliveBase ? { expected_seq: keepaliveBase.seq } : {}),
						},
						{ keepalive: true },
					)
					.then(() => {
						clearRefusedRawDraft(draftUser, reqItemId, markdown);
						if (item && item.id === reqItemId && genAtSave === loadGeneration && rawContentSaver.pending === markdown) {
							rawContentSaver.clearPending();
							editorStore.setDirty(false);
							localDirty = false;
						}
					})
					.catch((e) => {
						// The user stayed on the page: its text is still unsaved.
						if (
							!isSupersededWriteError(e) &&
							item && item.id === reqItemId && genAtSave === loadGeneration &&
							rawContentSaver.pending === markdown
						) {
							rawContentSaver.saveFailed();
						}
						// Superseded: a newer write of this tab landed, so this text
						// is not what the item should hold.
						if (isSupersededWriteError(e)) clearRefusedRawDraft(draftUser, reqItemId, markdown);
						else if (isUpdateConflictError(e)) {
							toastStore.show(
								'Your markdown edits were not saved: this item changed after you opened the raw editor. They are kept in this browser, and opening the item offers them back.',
								'error',
							);
						} else if (isEditsNotStoredRefusal(e)) {
							toastStore.show(
								pendingEditsReason(e) === 'set_aside'
									? 'Your markdown edits were not saved: this item has edits an editor upgrade set aside. They are kept in this browser, and opening the item offers them back.'
									: 'Your markdown edits were not saved: another tab has edits to this item that are not stored yet. They are kept in this browser, and opening the item offers them back.',
								'error',
							);
						}
					});
			}
			// Debounced raw save.
			const saveTok = saves.begin();
			editorStore.setLastSaveTime(Date.now());
			localLastSaveTime = Date.now();
			// Raw mode: content is already in storage format (with [[wiki links]])
			const toSave = markdown;
			// BUG-3230 U0: refused, not replaced, while another tab holds edits
			// the row does not; the user's overwrite answer arms one resend.
			const overwrite = rawOverwriteArmed;
			rawOverwriteArmed = false;
			// BUG-3540: sent with the base this text was seeded from.
			const sendBase = rawBase.current;
			noteRawSend(toSave);
			return api.items.update(wsSlug, reqItemId, {
				content: toSave,
				client_write: nextClientWrite(),
				refuse_pending_edits: true,
				...(overwrite ? { overwrite_pending_edits: true } : {}),
				...(sendBase ? { expected_seq: sendBase.seq } : {}),
			}).then((updated) => {
				if (!item || item.id !== reqItemId || genAtSave !== loadGeneration) return;
				// The row now holds this text at the returned seq: the base moves
				// with it, and the one-rebase allowance is renewed.
				rawBase.landed(updated.seq ?? 0, toSave);
				rawStaleRebased = false;
				// BUG-3230 U2: an overwrite that deleted another tab's edits says so.
				const discarded = prunedEditsNotice(updated);
				if (discarded) toastStore.show(discarded, 'info');
				editorStore.setLastSaveTime(Date.now());
				localLastSaveTime = Date.now();
				// Raw saves change items.content via a path the
				// collab dedupe doesn't see. Without resetting the
				// flusher's dedupe baseline, a later collab flush could
				// dedupe a content == lastFlushedContent that no
				// longer reflects server state and skip the PATCH,
				// leaving items.content stuck on the raw save.
				collabFlusher.resetDedup();
				// Stale-response guard: only swap in the server's
				// snapshot when no newer raw edit landed during the
				// PATCH. Otherwise RawMarkdownEditor's content-prop
				// mirror would reset the textarea mid-keystroke and
				// drop the queued edit. Mirrors the same fix in
				// flushRawIfPending.
				if (rawContentSaver.pending === toSave) {
					item = withInflightTags(updated);
					rawContentSaver.clearPending();
					editorStore.setDirty(false);
					localDirty = false;
					showSaved(saveTok);
				} else {
					// Newer pending edit; keep local content, adopt
					// server-side metadata only. The next debounce
					// cycle will land the queued edit.
					rawContentSaver.saveLanded();
					item = withInflightTags({ ...updated, content: item.content, content_state: item.content_state });
				}
			}).catch((e) => {
				if (!item || item.id !== reqItemId || genAtSave !== loadGeneration) return;
				// A newer write of this tab already landed and owns the outcome.
				if (isSupersededWriteError(e)) return;
				// BUG-3540: the row changed since this text's base. Resolved by
				// reading the item: a body this tab already has rebases and
				// resends once, anything else asks the user.
				if (isUpdateConflictError(e)) {
					// An Overwrite answer stays armed across a silent rebase (TASK-3548).
					void resolveRawStale(reqItemId, genAtSave, overwrite);
					return;
				}
				// BUG-3230 U0: the text stays pending (and the pane dirty) unless
				// the user chooses to overwrite, which resends it once.
				if (isEditsNotStoredRefusal(e)) {
					// Not stored while the question is open, nor if the answer is no.
					rawContentSaver.saveFailed();
					void askToOverwritePendingEdits(reqItemId, genAtSave, pendingEditsReason(e)).then(async (ok) => {
						if (!ok || !item || item.id !== reqItemId || genAtSave !== loadGeneration) return;
						// TASK-3548: an unconfirmed-edits refusal moved the row's seq;
						// while the body is still this save's base, the resend carries
						// the fresh seq (a newer landed save already moved the base).
						const fresh = sendBase && isContentNotAppliedUnconfirmed(e) ? await api.items.get(wsSlug, reqItemId) : null;
						if (!item || item.id !== reqItemId || genAtSave !== loadGeneration) return;
						if (fresh && sendBase && stillOnBase(fresh, sendBase.content) && rawBase.current?.seq === sendBase.seq) {
							rawBase.landed(fresh.seq ?? 0, sendBase.content);
						}
						rawOverwriteArmed = true;
						if (!rawContentSaver.flushNow()) rawOverwriteArmed = false;
					});
					return;
				}
				rawContentSaver.saveFailed();
				toastStore.show('Failed to save content', 'error');
			}).finally(() => saves.settle(saveTok));
		},
	});

	// BUG-3230 U0: the next raw save sends overwrite_pending_edits, because the
	// user answered the pending-edits dialog with overwrite. Consumed at send.
	let rawOverwriteArmed = false;
	// BUG-3540: the raw editor's base (see rawBase.ts). Plain, not $state: read
	// only when a save goes out or is refused.
	const rawBase = createRawBase();
	// BUG-4995: raw sends stale the keeper's draft immediately, like collab.
	function noteRawSend(text: string): void {
		rawBase.noteSent(text);
		for (const fn of localSendListeners) fn();
	}
	// One silent rebase per conflict; renewed when a save lands.
	let rawStaleRebased = false;
	// One stale-body question at a time from this pane's raw saves.
	let rawStalePromptOpen = false;

	// BUG-3540: a raw save was refused because the row moved past its base.
	// Reads the item: a body this tab already has (exactly) is
	// rebased once ('rebased'); otherwise the user chooses. 'gone' means the
	// pane moved on. The base is updated for 'rebased' and 'overwrite'; the
	// caller resends for those two. 'reload' has already replaced the text.
	async function decideRawStale(reqItemId: string, gen: number): Promise<'rebased' | 'overwrite' | 'reload' | 'dismiss' | 'gone'> {
		const fresh = await api.items.get(wsSlug, reqItemId);
		if (!item || item.id !== reqItemId || gen !== loadGeneration) return 'gone';
		const stored = fresh.content ?? '';
		// Our own texts, and the form an open rich tab stores for each (the
		// BUG-2995 round trip; rawCanonical.ts). Both compared EXACTLY.
		const own = rawBase.ownTexts();
		// BUG-3582: an open tab's applier converts wiki-links before its
		// setContent, so the texts are converted the same way, here, before
		// the await, against this read's workspace and index.
		const linkIndex = localIndex.getAll(wsSlug);
		const ownForEditor = own.map((t) => toEditorMarkdown(t, linkIndex, wsSlug, username));
		const forms = stored === '' || own.includes(stored) ? [] : await openTabForms(ownForEditor, linkIndex);
		if (!item || item.id !== reqItemId || gen !== loadGeneration) return 'gone';
		if (!rawStaleRebased && isOwnBody(stored, [...own, ...forms])) {
			rawStaleRebased = true;
			rawBase.landed(fresh.seq ?? 0, stored);
			return 'rebased';
		}
		const answer = await pendingEditsDialog.requestStale(formatItemRef(item) || item.title);
		if (!item || item.id !== reqItemId || gen !== loadGeneration) return 'gone';
		if (answer === 'overwrite') {
			// An explicit, current-token overwrite against the row just shown.
			rawBase.landed(fresh.seq ?? 0, stored);
		} else if (answer === 'reload') {
			rawContentSaver.cancel();
			rawContentSaver.clearPending();
			rawBase.reset();
			rawSeedMarkdown = null;
			item = withInflightTags(fresh);
			editorStore.setDirty(false);
			localDirty = false;
		}
		return answer;
	}

	async function resolveRawStale(reqItemId: string, gen: number, rearmOverwrite = false) {
		if (rawStalePromptOpen) return;
		rawStalePromptOpen = true;
		try {
			const outcome = await decideRawStale(reqItemId, gen);
			if (!item || item.id !== reqItemId || gen !== loadGeneration) return;
			// A refused save that carried the user's Overwrite answer resends with
			// it after a silent rebase, or the answer is lost (TASK-3548).
			if (outcome === 'rebased' && rearmOverwrite) rawOverwriteArmed = true;
			if (outcome === 'rebased' || outcome === 'overwrite') {
				if (!rawContentSaver.flushNow()) rawOverwriteArmed = false;
			}
			if (outcome === 'dismiss') rawContentSaver.saveFailed();
		} catch {
			if (!item || item.id !== reqItemId || gen !== loadGeneration) return;
			rawContentSaver.saveFailed();
			toastStore.show('Failed to save content', 'error');
		} finally {
			rawStalePromptOpen = false;
		}
	}
	// One pending-edits question at a time from this pane's raw saves: an
	// overlapping refused save while it is open leaves its text pending.
	let rawPendingPromptOpen = false;

	/**
	 * Ask whether a refused raw-mode or fallback write may overwrite another tab's unstored
	 * edits (BUG-3230 U0). False when a question is already open, when the user
	 * keeps the edits, or when the pane moved to another item or load meanwhile.
	 */
	async function askToOverwritePendingEdits(reqItemId: string, gen: number, reason: PendingEditsReason): Promise<boolean> {
		if (rawPendingPromptOpen || !item) return false;
		rawPendingPromptOpen = true;
		try {
			const overwrite = await pendingEditsDialog.request(formatItemRef(item) || item.title, 'save', reason);
			if (!item || item.id !== reqItemId || gen !== loadGeneration) return false;
			return overwrite;
		} finally {
			rawPendingPromptOpen = false;
		}
	}

	// BUG-3230 U0: markdown an unload save could not store, offered back when
	// this browser next shows the item. The kept text equal to the stored body
	// means the unload request landed after its page was gone: cleared silently.
	let refusedDraft = $state<RefusedRawDraft | null>(null);
	let refusedDraftBusy = $state(false);
	// TASK-3607: a kept draft whose own changes could not be anchored in the
	// newer body (keyed to the draft it was computed for), and the diff a
	// successful patch restore answered with. Neither is read by the effect
	// below; each renders only for the item and draft it names.
	let refusedDraftConflict = $state<{ itemId: string; savedAt: number; base: string } | null>(null);
	let restoredDraftResult = $state<{ itemId: string; diff: string } | null>(null);
	// BUG-3863: the slot the shown draft is stored in. A draft from before
	// this tab's keeper is held, so newer kept text cannot replace it.
	let refusedDraftSlot: RefusedRawDraftSlot = 'pending';
	$effect(() => {
		// Losing edit permission keeps the unsaved text just before this runs
		// (BUG-5524), so it is offered without a reload.
		void canEdit;
		const id = item && itemMatchesRef ? item.id : null;
		const body = item?.content ?? '';
		const userId = authStore.userId;
		untrack(() => {
			if (!id) {
				refusedDraft = null;
				return;
			}
			const shown = offerKeptDraft(userId, id, body, (md) => keeperOwnsDraft(userId, id, md));
			refusedDraftSlot = shown?.slot ?? 'pending';
			// Text this tab's editor still holds needs no offer (BUG-5600). The
			// keeper clears it once it is saved. Without edit permission, or once
			// the editor was reloaded without it, it is offered.
			const stillOpen =
				shown?.slot === 'pending' && canEdit && unsavedTextOpen() && keeperOwnsDraft(userId, id, shown.draft.markdown);
			refusedDraft = stillOpen ? null : (shown?.draft ?? null);
		});
	});

	function discardRefusedDraft() {
		const d = refusedDraft;
		if (!d || !item) return;
		resolveKeptDraft(authStore.userId, item.id, d.markdown);
		refusedDraft = null;
	}

	async function copyRefusedDraft() {
		const d = refusedDraft;
		if (!d) return;
		try {
			await navigator.clipboard.writeText(d.markdown);
			toastStore.show('Copied the kept markdown', 'success');
		} catch {
			toastStore.show('Could not copy to the clipboard', 'error');
		}
	}

	// BUG-3850 (decision 0337bf77): a rich draft's changes are anchored in
	// the editor's form, and only an open editor applies a patch to the
	// document in that form; the stored row may hold raw-only forms (a
	// trailing newline, underscore emphasis) the anchors miss. So the patch
	// restore waits until this tab's editor is mounted and its CURRENT
	// connection is synced, and says why. Copy is always offered. A stale base
	// patches only against the live document (TASK-3855), so it waits for the
	// same editor; any other stale base goes straight to the conflict notice.
	// Without edit permission the kept text is still shown, to copy (BUG-5524).
	let restoreBlocked = $derived(
		refusedDraft && !canEdit
			? "You can't edit this item now, so this can't be restored. You can still copy it."
			: refusedDraft && (!refusedDraft.baseStale || restoreReadsLive(refusedDraft, item?.seq ?? 0)) && !rawMode && draftAppliesAsPatch(refusedDraft, item?.seq ?? 0) && restoreWaitsForEditor(collabProvider, !!editorInstance)
			? RESTORE_WAITS_FOR_EDITOR
			: null,
	);

	// TASK-3607 (PLAN-3578): send only base→draft, anchored on the base's text.
	// The server rebases over the newer writes when every anchor still matches;
	// when one does not, nothing is written and the user gets the diff to
	// re-apply by hand, with Copy. The draft is cleared only on success.
	async function applyRefusedDraftChanges(d: RefusedRawDraft & { baseSeq: number; baseBody: string }) {
		if (!item) return;
		const reqItemId = item.id;
		const gen = loadGeneration;
		const userId = authStore.userId;
		// An identity change need not move loadGeneration before the reload:
		// the draft, the toast and the result belong to this user.
		const identity = captureIdentity();
		const stale = () => !item || item.id !== reqItemId || gen !== loadGeneration || !identityHeld(identity);
		// BUG-3850 (decision baa63dc3): a base that predates a remote update
		// never patches from itself. TASK-3855: it reconciles against the live
		// document, read here synchronously from this item's synced editor, and
		// takes the conflict notice when the server holds anything the draft's
		// own changes do not explain.
		const ctx = activeCollabContext;
		const live =
			restoreReadsLive(d, item.seq ?? 0) && !rawMode && !restoreWaitsForEditor(collabProvider, !!editorInstance) && ctx && !ctx.retired && ctx.itemId === item.id
				? collabFlusher.snapshot(ctx)
				: null;
		const edits = restoreEdits(d, live);
		if (edits === null) {
			refusedDraftConflict = { itemId: reqItemId, savedAt: d.savedAt, base: d.baseBody };
			return;
		}
		if (edits.length === 0 && live !== null) {
			// The live document already holds the draft.
			resolveKeptDraft(userId, reqItemId, d.markdown);
			refusedDraft = null;
			toastStore.show('Nothing to restore: the item already has these changes', 'info');
			return;
		}
		if (edits.length === 0) {
			// The draft is its base: none of the user's text is missing.
			resolveKeptDraft(userId, reqItemId, d.markdown);
			refusedDraft = null;
			toastStore.show('Nothing to restore: the kept text has no changes of yours', 'info');
			return;
		}
		refusedDraftBusy = true;
		try {
			// Stable per draft, so a retry after an unknown outcome is answered,
			// not applied twice (TASK-3585).
			const opKey = `restore-${reqItemId}-${d.savedAt}`;
			const res = await api.items.patch(wsSlug, reqItemId, { edits, expected_seq: d.baseSeq, op_key: opKey });
			if (stale()) return;
			// TASK-3855: the edits were computed on the live read; a change that
			// moved the patched region (or its line numbers) between that read
			// and the apply shows in the diff, and then the draft is kept. The
			// patch has landed either way.
			const outcome = live === null ? 'clean' : restoreOutcome(res, live, d.markdown);
			if (outcome === 'clean') {
				resolveKeptDraft(userId, reqItemId, d.markdown);
				refusedDraft = null;
				restoredDraftResult = { itemId: reqItemId, diff: res.diff };
				toastStore.show('Applied your kept changes', 'success');
			} else {
				restoredDraftResult = { itemId: reqItemId, diff: res.diff };
				toastStore.show('Your kept changes were applied, but the item changed at the same moment. Check the result below; your kept text is still here.', 'info');
			}
			if (res.content_state !== 'applied_pending_flush') {
				// No editor: the row has it now. The patch has landed whatever this
				// read does, so its failure is not the restore's.
				let fresh: Item;
				try {
					fresh = await api.items.get(wsSlug, reqItemId);
				} catch {
					if (stale()) return;
					toastStore.show('Your changes were applied; reload the item to see them.', 'info');
					return;
				}
				if (stale()) return;
				if (rawMode) rawSeedMarkdown = null;
				item = withInflightTags(fresh);
				return;
			}
			// An open editor applied it, and the row catches up on its flush. The
			// rich editor shows the room's document already. The raw editor shows
			// its seed ahead of the row, so drop the seed unless the
			// user has typed since (that save is guarded by its own base,
			// BUG-3540); it then follows the row, which the SSE refresh moves
			// when the flush lands.
			if (rawMode && rawContentSaver.pending === null) rawSeedMarkdown = null;
		} catch (e) {
			if (stale()) return;
			// TASK-3855: a reused op_key means an earlier attempt for this draft
			// sent other edits (the live body moved since); its outcome is not
			// this one's.
			if (e instanceof PadApiError && (e.code === 'patch_anchor_missing' || e.code === 'patch_anchor_ambiguous' || e.code === 'idempotency_key_reused')) {
				refusedDraftConflict = { itemId: reqItemId, savedAt: d.savedAt, base: d.baseBody };
				return;
			}
			if (e instanceof PadApiError && e.code === 'patch_room_open') {
				toastStore.show('This item is open in an editor that cannot take your changes yet. Copy them, or restore once it closes.', 'info');
				return;
			}
			toastStore.show('Failed to apply the kept changes', 'error');
		} finally {
			refusedDraftBusy = false;
		}
	}

	// Restore sends the kept text as the body, under the same refusal as every
	// raw save; the user answers the dialog if another tab still holds edits.
	// A crash draft the item has moved on from goes as a patch of the user's
	// own changes instead (TASK-3607).
	async function restoreRefusedDraft() {
		const shown = refusedDraft;
		if (!shown || !item || !canEdit || refusedDraftBusy) return;
		// TASK-3856: the crash keeper rewrites a draft it kept as
		// stale when this tab sends, and that write does not refresh the copy
		// shown here. For a patch restore the stored one decides; a stale one
		// re-renders the notice without Restore, and nothing is written. A
		// whole-body restore does not read the base, so it goes ahead.
		// TASK-3855: so does a rich one that now reconciles against the live
		// document, when that document can be read.
		const stored = readRefusedRawDraft(authStore.userId, item.id, Date.now(), refusedDraftSlot);
		let d = shown;
		if (stored && stored.markdown === shown.markdown && stored.baseStale && !shown.baseStale && draftAppliesAsPatch(shown, item.seq ?? 0)) {
			refusedDraft = stored;
			const ctx = activeCollabContext;
			if (stored.patchOnly && restoreReadsLive(stored, item.seq ?? 0) && !rawMode && !restoreWaitsForEditor(collabProvider, !!editorInstance) && ctx && !ctx.retired && ctx.itemId === item.id) {
				d = stored;
			} else {
				return;
			}
		}
		if (rawMode && rawContentSaver.pending !== null) {
			toastStore.show('Wait for your current edits to save, then restore.', 'info');
			return;
		}
		if (draftAppliesAsPatch(d, item.seq ?? 0)) {
			if (restoreBlocked) return;
			await applyRefusedDraftChanges(d);
			return;
		}
		const reqItemId = item.id;
		const gen = loadGeneration;
		const userId = authStore.userId;
		// The kept text and the result are this user's (TASK-3607).
		const identity = captureIdentity();
		// BUG-3540: the restore replaces the body the user is looking
		// at, so it is sent against that row. A body changed since is refused,
		// shown, and the draft kept: the user restores again, deliberately.
		let shownSeq = item.seq ?? 0;
		const shownContent = item.content ?? '';
		refusedDraftBusy = true;
		try {
			let overwrite = false;
			for (;;) {
				try {
					const updated = await api.items.update(wsSlug, reqItemId, {
						content: d.markdown,
						client_write: nextClientWrite(),
						refuse_pending_edits: true,
						expected_seq: shownSeq,
						...(overwrite ? { overwrite_pending_edits: true } : {}),
					});
					if (!item || item.id !== reqItemId || gen !== loadGeneration || !identityHeld(identity)) return;
					resolveKeptDraft(userId, reqItemId, d.markdown);
					refusedDraft = null;
					// BUG-3230 U2: an overwrite that deleted another tab's edits says so.
					const discarded = prunedEditsNotice(updated);
					if (discarded) toastStore.show(discarded, 'info');
					// The raw editor shows its seed over item.content; drop it so
					// the restored body is what it shows.
					if (rawMode) rawSeedMarkdown = null;
					item = withInflightTags(updated);
					toastStore.show('Restored the kept markdown', 'success');
					return;
				} catch (e) {
					if (!item || item.id !== reqItemId || gen !== loadGeneration || !identityHeld(identity)) return;
					if (!overwrite && isEditsNotStoredRefusal(e)) {
						const answer = await askToOverwritePendingEdits(reqItemId, gen, pendingEditsReason(e));
						if (!answer || !item || item.id !== reqItemId || gen !== loadGeneration || !identityHeld(identity)) return;
						// TASK-3548: an unconfirmed-edits refusal moved the row's seq;
						// resend with the fresh one while the body is still the one shown.
						const fresh = isContentNotAppliedUnconfirmed(e) ? await api.items.get(wsSlug, reqItemId) : null;
						if (!item || item.id !== reqItemId || gen !== loadGeneration || !identityHeld(identity)) return;
						if (fresh && stillOnBase(fresh, shownContent)) shownSeq = fresh.seq ?? shownSeq;
						overwrite = true;
						continue;
					}
					if (isUpdateConflictError(e)) {
						const fresh = await api.items.get(wsSlug, reqItemId);
						if (!item || item.id !== reqItemId || gen !== loadGeneration || !identityHeld(identity)) return;
						if (rawMode) rawSeedMarkdown = null;
						item = withInflightTags(fresh);
						toastStore.show('This item changed since it was shown. Review it, then restore the kept markdown again.', 'info');
						return;
					}
					toastStore.show('Failed to restore the kept markdown', 'error');
					return;
				}
			}
		} finally {
			refusedDraftBusy = false;
		}
	}

	// One-shot seed for the raw editor when toggling from rich+collab.
	// items.content stays stale under collab (handleContentUpdate is
	// suppressed when the provider is active); without this seed,
	// RawMarkdownEditor would mount with the pre-collab markdown and
	// any subsequent save would silently lose the live Y.Doc state.
	// Reset to null on rich-mode toggle and on item swap.
	let rawSeedMarkdown = $state<string | null>(null);

	function handleRawContentUpdate(markdown: string) {
		// Master-freeze guard (TASK-2172 / R6): the raw editor is `readonly` while
		// peeking, so this shouldn't fire — but drop any straggler so no queued
		// REST `item.content` save is armed behind the freeze.
		if (!mutationsEnabled) return;
		// Cancel any pending LEGACY (non-collab rich) debounce so it can't
		// fire a stale save over this raw edit — preserves the shared-timer
		// non-trample the two paths had before TASK-2029 split the raw
		// debounce into the saver.
		clearTimeout(contentDebounceTimer);
		// BUG-3540: the base is the row the editor's text came from. With no raw
		// seed, a CLEAN editor mirrors item.content, so the base follows the item
		// up to this edit; otherwise it holds (the toggle's seed, or the last
		// save that landed, is what the editor shows).
		if (item) {
			if (rawSeedMarkdown === null && rawContentSaver.pending === null) rawBase.seed(item.seq ?? 0, item.content ?? '');
			else rawBase.noteEdit(item.seq ?? 0, rawSeedMarkdown ?? item.content ?? '');
		}
		editorStore.setDirty(true);
		localDirty = true;
		rawContentSaver.queue(markdown);
	}

	// True while flushRawIfPending is awaiting a PATCH response.
	// Used to make the Rich-mode toggle re-entrant-safe and to
	// surface the in-flight state in the UI on rapid double-clicks.
	let rawFlushInFlight = false;

	// Cap on flushRawIfPending's drain loop. If the user is typing
	// fast enough to keep the saver's pending markdown non-null across
	// this many PATCH round-trips, return false and force them to click
	// again — better than spinning indefinitely.
	const RAW_FLUSH_DRAIN_CAP = 5;

	// flushRawIfPending drains every queued raw edit SYNCHRONOUSLY
	// (one PATCH per drained snapshot, awaited) and returns true
	// only when the saver's pending markdown is null on exit. Callers
	// are expected to gate state transitions (e.g. enabling collab) on
	// the return value — a stale pending edit left over from a fast
	// typist or a failed PATCH would otherwise re-introduce the
	// "collab active with unsaved raw edit" race the guard is meant to
	// prevent.
	async function flushRawIfPending(): Promise<boolean> {
		if (!item) return rawContentSaver.pending === null;

		// Re-entrancy: another flush is already running. Wait for
		// it to settle, then re-evaluate from scratch.
		if (rawFlushInFlight) {
			while (rawFlushInFlight) {
				await new Promise((r) => setTimeout(r, 50));
			}
			return rawContentSaver.pending === null;
		}

		if (rawContentSaver.pending === null) return true;

		rawFlushInFlight = true;
		// Capture the item id + load generation once for the entire drain. If
		// the user navigates away mid-flush, every iteration's stale response
		// (including the in-flight one) is discarded so it can't clobber the
		// newly-loaded item. The generation closes the A→B→A id-reuse gap the
		// id-only check missed (PLAN-2105 switch-
		// safety).
		const reqItemId = item.id;
		const genAtFlush = loadGeneration;
		let lastError = false;
		// ONE indicator write for the whole drain, begun before its first await
		// and settled in the finally below (BUG-3044). That is the truthful
		// status for a drain: it IS saving until its last PATCH settles, so the
		// indicator stays 'saving' across every pass and shows "Saved" once, when
		// the drain empties, as it always did. A token per pass would flicker
		// between passes while the drain is still sending.
		const saveTok = saves.begin();
		// BUG-3230 U0: set when the user answers a refusal with overwrite.
		let overwriteNext = false;
		// What the last PATCH carried, for the refusal handling below (TASK-3548).
		let lastOverwrite = false;
		let lastBase: { seq: number; content: string } | null = null;
		try {
			for (let i = 0; i < RAW_FLUSH_DRAIN_CAP; i++) {
				const markdown: string | null = rawContentSaver.pending;
				if (markdown === null) break;
				rawContentSaver.cancel();
				try {
					editorStore.setLastSaveTime(Date.now());
					localLastSaveTime = Date.now();
					const overwrite = overwriteNext;
					overwriteNext = false;
					// BUG-3540: sent with the base this text was seeded from.
					const drainBase = rawBase.current;
					lastOverwrite = overwrite;
					lastBase = drainBase;
					noteRawSend(markdown);
					const updated = await api.items.update(wsSlug, reqItemId, {
						content: markdown,
						client_write: nextClientWrite(),
						refuse_pending_edits: true,
						...(overwrite ? { overwrite_pending_edits: true } : {}),
						...(drainBase ? { expected_seq: drainBase.seq } : {}),
					});
					if (!item || item.id !== reqItemId || genAtFlush !== loadGeneration) {
						// Navigation completed during the await;
						// abort and let the new item's state take
						// over.
						return false;
					}
					rawBase.landed(updated.seq ?? 0, markdown);
					rawStaleRebased = false;
					// BUG-3230 U2: an overwrite that deleted another tab's edits says so.
					const discarded = prunedEditsNotice(updated);
					if (discarded) toastStore.show(discarded, 'info');
					editorStore.setLastSaveTime(Date.now());
					localLastSaveTime = Date.now();
					// Raw saves change items.content via a path the
					// collab dedupe doesn't see; reset the flusher's
					// dedupe baseline so a future collab flush
					// can't skip a real PATCH.
					collabFlusher.resetDedup();
					// Only swap in the server's snapshot when no
					// newer raw edit arrived during the await.
					// RawMarkdownEditor mirrors `item.content` into
					// its textarea unconditionally, so assigning a
					// stale snapshot here would reset the textarea
					// from under the user's keystrokes and lose the
					// queued edit.
					if (rawContentSaver.pending === markdown) {
						item = withInflightTags(updated);
						rawContentSaver.clearPending();
					} else {
						// Newer edit pending — keep our local
						// content but adopt server-side metadata
						// (timestamps, version, modified_by).
						rawContentSaver.saveLanded();
						item = withInflightTags({ ...updated, content: item.content, content_state: item.content_state });
					}
				} catch (e) {
					// Don't surface A's save failure over B (a superseded
					// drain must not reset the current item's saveStatus /
					// toast).
					if (!item || item.id !== reqItemId || genAtFlush !== loadGeneration) return false;
					// BUG-3080: a newer write of this tab already landed, so this
					// markdown is not what the server should hold and is not a
					// failure. Stop draining it; a newer pending edit, if any, is
					// sent on the next pass — after the fence above, so a switch
					// during the await never reaches another send.
					if (isSupersededWriteError(e)) {
						if (rawContentSaver.pending === markdown) rawContentSaver.clearPending();
						continue;
					}
					// BUG-3540: the row moved past this text's base. Rebased or
					// overwrite resends; reload drops the text (the switch then
					// proceeds on the stored body); dismiss stays in raw mode.
					if (isUpdateConflictError(e)) {
						const outcome = await decideRawStale(reqItemId, genAtFlush);
						if (outcome === 'gone' || genAtFlush !== loadGeneration || !item || item.id !== reqItemId) return false;
						// An Overwrite answer stays armed across a silent rebase (TASK-3548).
						if (outcome === 'rebased' && lastOverwrite) overwriteNext = true;
						if (outcome === 'rebased' || outcome === 'overwrite') continue;
						if (outcome === 'reload') break;
						rawContentSaver.saveFailed();
						lastError = true;
						break;
					}
					// BUG-3230 U0: another tab holds unstored edits. Overwrite
					// resends; keeping them leaves this text pending and the
					// pane in raw mode.
					if (isEditsNotStoredRefusal(e)) {
						const overwrite = await askToOverwritePendingEdits(reqItemId, genAtFlush, pendingEditsReason(e));
						if (genAtFlush !== loadGeneration || !item || item.id !== reqItemId) return false;
						if (overwrite) {
							// TASK-3548: an unconfirmed-edits refusal moved the row's seq;
							// while the body is still this drain's base, resend with the fresh one.
							const base = lastBase;
							const fresh = base && isContentNotAppliedUnconfirmed(e) ? await api.items.get(wsSlug, reqItemId) : null;
							if (genAtFlush !== loadGeneration || !item || item.id !== reqItemId) return false;
							if (fresh && base && stillOnBase(fresh, base.content) && rawBase.current?.seq === base.seq) {
								rawBase.landed(fresh.seq ?? 0, base.content);
							}
							overwriteNext = true;
							continue;
						}
						rawContentSaver.saveFailed();
						lastError = true;
						break;
					}
					rawContentSaver.saveFailed();
					toastStore.show('Failed to save content', 'error');
					lastError = true;
					break;
				}
			}
			if (!lastError && rawContentSaver.pending === null) {
				editorStore.setDirty(false);
				localDirty = false;
				showSaved(saveTok);
				return true;
			}
			return false;
		} catch {
			// A refusal's re-read of the item failed: the text is still unsaved.
			if (!item || item.id !== reqItemId || genAtFlush !== loadGeneration) return false;
			rawContentSaver.saveFailed();
			toastStore.show('Failed to save content', 'error');
			return false;
		} finally {
			saves.settle(saveTok);
			rawFlushInFlight = false;
		}
	}

	// The save indicator's Retry: the same drain that leaving raw mode uses.
	const retryRawSave = () => {
		void flushRawIfPending();
	};

	let computedOverrides = $state<Record<string, any>>({});

	// IDEA-2133: child completion count surfaced as a "🌳 done/total" jump
	// badge in the action bar (mirrors the "📎 N" backlinks badge). Derived
	// from computedOverrides — the same source that feeds the Properties
	// progress bar and is kept in sync with the ChildItems section header
	// (via handleChildrenChange below) — so the badge always matches the
	// section it scrolls to. No dedicated state / switch-reset is needed:
	// the whole action bar is replaced by <ContentSkeleton> while loading
	// and computedOverrides is refreshed before loading clears, so a pane
	// item-switch never flashes the previous item's count.
	let childDone = $derived<number>(computedOverrides._progressDone ?? 0);
	let childTotal = $derived<number>(computedOverrides._progressTotal ?? 0);

	// The children signature (ids + statuses) last reported for this load, and
	// the load generation it belongs to. Plain, not $state: nothing renders
	// from them.
	let childrenSig: string | null = null;
	let childrenSigGen = -1;

	/**
	 * Re-read the SERVER's progress for the current item (BUG-3192). The
	 * server's count is the definition — each child collection's own done
	 * field, terminal and abandoned options, and only the children the caller
	 * may see — so the client never computes it. Fenced on the load
	 * generation and slug, like every other write of `computedOverrides`.
	 */
	async function refreshProgress() {
		const gen = loadGeneration;
		const reqWs = wsSlug;
		const reqSlug = itemSlug;
		const ticket = ++progressIssued;
		try {
			const p = await api.items.progress(reqWs, requestRef);
			if (gen !== loadGeneration || reqSlug !== itemSlug || reqWs !== wsSlug) return;
			applyProgress(ticket, p);
		} catch {
			// Keep the last known numbers; the next change or load asks again.
		}
	}

	// ORDERING for /progress reads (BUG-3192): two child-change
	// re-reads can be in flight together under one load generation (two quick
	// SSE child updates), and the generation fence cannot order them. (The
	// load's own read cannot overlap one: ChildItems is not mounted until the
	// load's `finally` lifts the skeleton.) Each read takes
	// a ticket when ISSUED; a response writes only if its ticket is above the
	// highest one already applied, so an older answer landing last never
	// overwrites a newer one. Plain counters, not $state.
	let progressIssued = 0;
	let progressApplied = 0;
	// The load generation whose own /progress read failed, so the first
	// children report of that load asks again instead of leaving no numbers.
	let progressFailedGen = -1;

	function applyProgress(ticket: number, p: { total: number; done: number; percentage: number }) {
		if (ticket <= progressApplied) return;
		progressApplied = ticket;
		hasChildren = p.total > 0;
		computedOverrides = p.total > 0
			? { progress: p.percentage, _progressDone: p.done, _progressTotal: p.total }
			: {};
	}

	function handleChildrenChange(items: Item[]) {
		// Track child IDs for deduplication in the relationships section
		childItemIds = new Set(items.map(i => i.id));
		hasChildren = items.length > 0;

		// PROGRESS IS THE SERVER'S (BUG-3192). This used to recompute
		// computedOverrides from `items` with the union of the children's
		// status terminal_options, racing the load's GET /progress. The two
		// disagree (2 of 3 done: server 66%, client 67%, and a collection whose
		// done field is not `status` counts differently), and whichever landed
		// last won. Now a change re-reads /progress instead: only when the
		// children's ids or statuses actually CHANGED within this load. The
		// first report of a load is ChildItems' initial fetch, which the load's
		// own GET /progress already answers, so a load issues no extra request.
		const sig = items
			// safeText (BUG-3052): `${}` threw on a stored `{"toString":0}`.
			.map((i) => `${i.id}:${safeText(parseFields(i).status)}`)
			.sort()
			.join('|');
		const sameLoad = childrenSigGen === loadGeneration;
		const changed = sameLoad && childrenSig !== sig;
		// The load's own read FAILED: without a re-ask the numbers stay absent
		// for the whole load. Once, then it is a normal load.
		const owed = progressFailedGen === loadGeneration;
		childrenSig = sig;
		childrenSigGen = loadGeneration;
		if (owed) progressFailedGen = -1;
		if (changed || owed) void refreshProgress();
		// Per-row done styling (ChildItems, NestedChildren, ChildChart) asks
		// childProgress's hub about each child's own collection; a union of
		// terminal statuses gathered here used to feed it (TASK-3537).
	}

	function fieldValue(key: string): any {
		if (key in computedOverrides) return computedOverrides[key];
		return fields[key] ?? '';
	}

	function formatFieldDisplay(value: any): string {
		if (value === null || value === undefined || value === '') return '—';
		// safeText (BUG-3052): String threw on a stored `{"toString":0}`.
		return safeText(value).replace(/_/g, ' ').replace(/\b\w/g, c => c.toUpperCase());
	}

	function relationLabel(ref?: string, title?: string, fallback?: string): string {
		if (ref && title) return `${ref} ${title}`;
		if (ref) return ref;
		if (title) return title;
		return fallback || 'Unknown item';
	}

	/**
	 * Refresh this item's links, KEEPING the current list if the request fails.
	 *
	 * The three same-item refresh callers used `.catch(() => [])`, which threw
	 * away rows that were on screen and correct: a failed request says nothing
	 * about the links it did not fetch. Two reasons that mattered beyond the
	 * lost data.
	 *
	 * An empty list collapses `{#if relationshipGroups.length > 0}`, which sits
	 * ABOVE both `{#each}` keys — so keying the rows protects nothing here, and
	 * the whole section is destroyed and later rebuilt. A click straddling that
	 * loses its target the same way BUG-2871's Children rows did: no navigation,
	 * no error, because a click needs mousedown and mouseup on ONE node.
	 *
	 * And silence on a failed same-item refresh is the intended behaviour (BUG-2871
	 * trail): last-good rows are valid data. That only holds if the rows
	 * actually survive the failure — which is the half this closes, exactly as
	 * the Children fix had to cover its error branch as well as its loading one.
	 *
	 * A FAILURE IS OWED A RETRY, and this is where it is recorded. The shared
	 * sync cursor still advances on the workspace layout's clean reconcile (the
	 * pane itself no longer writes it, BUG-3207), and a non-structural
	 * link change emits no event to ask again on, so without it stale links
	 * could persist indefinitely (BUG-2992). `linksRetry` below schedules that
	 * retry; every success here clears it.
	 *
	 * Callers still re-check item identity after awaiting, since this returns
	 * links for whatever item id they asked about.
	 */
	async function refreshLinksPreservingOnFailure(ws: string, itemId: string): Promise<ItemLink[]> {
		// Every caller asks about the item on screen, so it names the debt.
		const forItemId = untrack(() => item?.id ?? null);
		try {
			const links = await api.links.list(ws, itemId);
			if (forItemId) linksRetry.succeeded(forItemId);
			return links;
		} catch {
			if (forItemId) linksRetry.failed({ itemId: forItemId, ws });
			// The current list, so the assignment at the call site is a no-op
			// rather than a destructive one.
			return itemLinks;
		}
	}

	/**
	 * `linksRetry`'s attempt: re-fetch the links a failed refresh left stale.
	 *
	 * Answers "fresh" only when it installed the links, or when the target no
	 * longer applies (another item, workspace, or a destroyed pane). A NEWER
	 * write in the meantime is not fresh, and the answer is `false` so it is
	 * retried: a bumped `itemGen` may be an SSE re-read whose item GET failed
	 * before it reached the links, and a replaced `itemLinks` may be a local add
	 * or remove that changed one row, not the stale rest. Installing over either
	 * would let the older response win. A successful refresh clears the debt
	 * through `refreshLinksPreservingOnFailure` instead.
	 *
	 * The `itemGen` check is also the identity fence: the identity listener runs
	 * `loadData`, which bumps it (see `captureIdentity`).
	 */
	async function retryLinks(target: LinksRetryTarget): Promise<boolean> {
		if (destroyed || !item || item.id !== target.itemId || wsSlug !== target.ws) return true;
		const reqItemId = item.id;
		const myItemGen = itemGen;
		const linksAtIssue = itemLinks;
		let links: ItemLink[];
		try {
			links = await api.links.list(target.ws, item.id);
		} catch {
			return false;
		}
		if (destroyed || !item || item.id !== reqItemId || wsSlug !== target.ws) return true;
		if (myItemGen !== itemGen || itemLinks !== linksAtIssue) return false;
		itemLinks = links;
		return true;
	}

	function relationHref(collectionSlug?: string, refOrSlug?: string): string | null {
		if (!collectionSlug || !refOrSlug) return null;
		return `/${username}/${wsSlug}/${collectionSlug}/${refOrSlug}`;
	}

	function linkEntry(link: ItemLink, useSource: boolean): RelationshipEntry {
		const ref = useSource ? link.source_ref : link.target_ref;
		const title = useSource ? link.source_title : link.target_title;
		const status = useSource ? link.source_status : link.target_status;
		const id = useSource ? link.source_id : link.target_id;
		const slug = useSource ? link.source_slug : link.target_slug;
		const collectionSlug = useSource ? link.source_collection_slug : link.target_collection_slug;
		const href = relationHref(collectionSlug, ref ?? slug);
		return {
			key: `${link.id}:${useSource ? 'source' : 'target'}`,
			label: relationLabel(ref, title, id),
			href,
			status,
			linkId: link.id,
			ref,
			slug,
			collectionSlug
		};
	}

	function buildRelationshipGroups(currentItem: Item, links: ItemLink[], excludeChildIds: Set<string> = new Set()): RelationshipGroup[] {
		const grouped = new Map<string, RelationshipGroup>();
		const definitions: Record<string, { label: string; tone: RelationshipGroup['tone'] }> = {
			parent_of: { label: 'Children', tone: 'default' },
			child_of: { label: 'Child of', tone: 'default' },
			blocks: { label: 'Blocks', tone: 'blocks' },
			blocked_by: { label: 'Blocked by', tone: 'blocks' },
			links_to: { label: 'Links to', tone: 'wiki' },
			referenced_by: { label: 'Referenced by', tone: 'wiki' },
			split_from: { label: 'Split from', tone: 'lineage' },
			split_into: { label: 'Split into', tone: 'lineage' },
			supersedes: { label: 'Supersedes', tone: 'lineage' },
			superseded_by: { label: 'Superseded by', tone: 'lineage' },
			implements: { label: 'Implements', tone: 'lineage' },
			implemented_by: { label: 'Implemented by', tone: 'lineage' },
			related: { label: 'Related', tone: 'default' }
		};
		const order = ['parent_of', 'child_of', 'blocks', 'blocked_by', 'links_to', 'referenced_by', 'split_from', 'split_into', 'supersedes', 'superseded_by', 'implements', 'implemented_by', 'related'];

		function addEntry(groupKey: string, entry: RelationshipEntry) {
			const definition = definitions[groupKey];
			if (!definition) return;
			if (!grouped.has(groupKey)) {
				grouped.set(groupKey, { label: definition.label, tone: definition.tone, entries: [] });
			}
			grouped.get(groupKey)?.entries.push(entry);
		}

		for (const link of links) {
			const isSource = link.source_id === currentItem.id;
			switch (link.link_type) {
				case 'parent':
				case 'phase': {
					// If this item is the parent and the child is already shown in ChildItems, skip it
					if (!isSource && excludeChildIds.has(link.source_id)) break;
					addEntry(isSource ? 'child_of' : 'parent_of', linkEntry(link, !isSource));
					break;
				}
				case 'blocks':
					addEntry(isSource ? 'blocks' : 'blocked_by', linkEntry(link, !isSource));
					break;
				case 'wiki_link':
					addEntry(isSource ? 'links_to' : 'referenced_by', linkEntry(link, !isSource));
					break;
				case 'split_from':
					addEntry(isSource ? 'split_from' : 'split_into', linkEntry(link, !isSource));
					break;
				case 'supersedes':
					addEntry(isSource ? 'supersedes' : 'superseded_by', linkEntry(link, !isSource));
					break;
				case 'implements': {
					// If this item is the target (implemented by) and the source is already shown in ChildItems, skip it
					if (!isSource && excludeChildIds.has(link.source_id)) break;
					addEntry(isSource ? 'implements' : 'implemented_by', linkEntry(link, !isSource));
					break;
				}
				default:
					addEntry('related', linkEntry(link, !isSource));
					break;
			}
		}

		// Annotate the matching relationship group with closure summary
		if (currentItem.derived_closure) {
			const closureGroupKey: Record<string, string> = {
				superseded_by: 'superseded_by',
				implemented_by: 'implemented_by',
				split_into: 'split_into'
			};
			const key = closureGroupKey[currentItem.derived_closure.kind];
			if (key && grouped.has(key)) {
				grouped.get(key)!.closureSummary = currentItem.derived_closure.summary;
			}
		}

		return order
			.map((key) => grouped.get(key))
			.filter((group): group is RelationshipGroup => Boolean(group && group.entries.length > 0));
	}

	function handleVersionRestore(updatedItem: Item) {
		// The restore's await lives in the descendant TimelineVersionCard, which
		// can resolve + invoke this callback AFTER a no-{#key} switch to another
		// item (the destroyed card still fires its parent callback). Fence in
		// the parent: only adopt the restored version if it's for the item
		// currently shown — otherwise A's restore would render permanently under
		// ?item=B (PLAN-2105 / TASK-2112). The descendant also
		// fences its own onRestore by itemSlug (belt-and-suspenders).
		// HT-2176 Option A (TASK-2172): NO peeking guard. NEW restores are blocked
		// at the card (hidden while `frozen`); this callback only adopts the result
		// of a restore the user CONFIRMED before the pane opened — a completed
		// server-side action whose result must land, not be discarded.
		if (!item || item.id !== updatedItem.id) return;
		// The Markdown editor shows its seed over item.content, so an accepted
		// restore drops the seed and its base. Pending typing keeps both.
		if (rawMode && rawContentSaver.pending === null && !isOlderSnapshot(item, updatedItem)) {
			rawSeedMarkdown = null;
			rawBase.reset();
		}
		item = withInflightTags(updatedItem);
		// BUG-3230 U2: a restore the user confirmed over another session's
		// unsaved edits says how many it discarded, as a body save does. Here,
		// not in the card: this pane owns the item-scoped toasts.
		const discarded = prunedEditsNotice(updatedItem);
		if (discarded) toastStore.show(discarded, 'info');
	}

	// BUG-2271: flush the LIVE collab editor's markdown into items.content BEFORE
	// a version restore issues its POST. The restore's server-side undo-point
	// ("Restored from…") is captured from the CURRENT persisted items.content
	// inside the restore tx; a live collab editor may hold edits still sitting in
	// the Y.Doc/op-log within the ~5s flush-debounce window (not yet PATCHed).
	// Those edits would be lost after the restore prunes the op-log + reseeds all
	// peers (BUG-2264). The collab server is a dumb relay with no Yjs decoder, so
	// it CANNOT render the live Y.Doc to markdown — the only place that can is
	// this initiating client. So we drain the live editor into items.content here
	// (via the same `?source=collab-snapshot` flush the idle timer uses); with no
	// restore boundary set yet, the flush passes and the undo-point then reflects
	// the true pre-restore live state. Threaded down to TimelineVersionCard, which
	// awaits it immediately before `api.versions.restore`.
	//
	// RESIDUAL (accepted, do NOT try to close): only THIS client's editor is
	// flushed. An edit a peer typed but that hasn't yet synced over the WS to this
	// initiator (sub-second window) still isn't captured — this narrows BUG-2271
	// from the ~5s debounce window to the sub-second sync window, the accepted
	// trade of the client-side approach (the relay can't decode the Y.Doc).
	async function flushCollabBeforeRestore(): Promise<void> {
		// No LIVE collab editor to drain: non-collab item, raw mode (provider
		// destroyed), a viewer (no provider/editor), or the editor isn't mounted.
		// In every such case items.content is already canonical, so no-op.
		if (!collabProvider || !editorInstance || editorInstance.isDestroyed || !item) return;
		// Its only post-await commit is a toast, and nothing else here moves on an
		// identity change (BUG-3084): the warning would reach whoever signed in.
		const identity = captureIdentity();
		// Flush against the context the connected provider was minted with (captured
		// at $effect-body time, NOT live route state), so the PATCH is self-routing
		// and can never cross-write another item. Switch-safety: activeCollabContext
		// and the live editor are minted together for the shown item and reset
		// together on a no-{#key} pane switch, so require they still agree with the
		// shown item before flushing (mirrors the rich→raw toggle fences —
		// TASK-2112 / TASK-2172). A stale ctx is skipped rather than mis-flushed.
		const ctx = activeCollabContext;
		if (!ctx || ctx.itemId !== item.id) return;
		// Read the live editor's markdown; fall back to the per-edit shadow if the
		// live read throws (mirrors the flusher's readEditorMarkdown injection).
		let md: string | null = null;
		try {
			const raw = (editorInstance.storage as any).markdown?.getMarkdown?.();
			if (typeof raw === 'string') md = raw;
		} catch {
			// Live read failed — fall through to the shadow.
		}
		if (md == null) md = currentEditorMarkdown();
		if (md == null) return;
		// keepalive=false — this is a foreground flush the user is waiting on (the
		// restore blocks on it). The flusher's own dedupe short-circuits to a no-op
		// when there are no unflushed edits, so a clean view costs at most one
		// deduped call. We await so items.content is updated before the restore
		// captures the undo-point. The flush ctx is self-routing (PATCHes ctx's
		// item), so a same-item provider replacement during the await can't
		// cross-write, and the only post-await action is an informational toast —
		// switch-safe regardless of where the pane is now.
		const result = await collabFlusher.flush(ctx, md, false);
		// Non-silent failure (#994). Warn ONLY on 'failed' — an
		// attempted, non-deduped snapshot PATCH the server rejected (e.g. the
		// restore-boundary 409 in the narrow post-reconnect cursor-0 window; see
		// the residual note below), so the live edit did NOT land in items.content
		// and the undo-point won't capture it. The other outcomes are NOT losses:
		// 'flushed' landed it; 'deduped' means the server already has this exact
		// markdown; 'skipped' is force-refresh recovery which either attempted no
		// PATCH (nothing to lose) OR the PATCH already succeeded before
		// forceRefreshInFlight flipped (content IS in items.content + the
		// undo-point) — so warning on 'skipped' would mis-fire on ordinary
		// restores. The restore itself is never blocked (the caller proceeds).
		if (result === 'failed' && identityHeld(identity)) {
			toastStore.show(
				'Your most recent edits may not be included in the restore point.',
				'error',
			);
		}
		// RESIDUAL (accepted): in the narrow window where the provider has just
		// reconnected and the editor is exposed BEFORE the new connection's
		// op_log_cursor anchor arrives (cursor still 0), a flush against an item
		// with a prior DURABLE restore boundary is rejected (cursor < boundary →
		// 409) and lands as 'failed' above — the user is warned rather than
		// silently losing the edit. We deliberately do NOT pre-wait for the anchor:
		// the anchor flag is lifetime-scoped (stays true across reconnects), so a
		// wait wouldn't actually gate the NEW connection, and per-connection
		// scoping would entangle the delicate TASK-1319 pre-anchor buffering /
		// force-refresh machinery. The warn-only path is the proportionate outcome
		// for this narrow case.
	}

	// ── Cross-workspace copy / move dialog (PLAN-2373 / TASK-2355) ──────────

	let copyDialogOpen = $state(false);
	/**
	 * The collection the copy dialog opens on. Empty for the ⋯ entry; set when
	 * a pane-menu move would lose field values (BUG-5520), or was refused for a
	 * value only the user can supply (BUG-3200), so the dialog previews that
	 * move at once.
	 */
	let copyDialogInitialCollection = $state('');

	/**
	 * Close the copy dialog and put focus back on the ⋯ pane-menu trigger.
	 *
	 * Modal restores focus to whatever was focused when it OPENED, and only if
	 * that node is still connected — but the launcher here is a menu item that
	 * the menu unmounts on close, so the generic restore lands on nothing. The
	 * ⋯ button is the stable anchor, and this runs on EVERY close path (Escape,
	 * backdrop, Cancel, success, failure) because it is the dialog's only
	 * `onclose`.
	 *
	 * The `await tick()` matters: while the native dialog is still open the rest
	 * of the document is inert, so focusing the trigger before Modal's effect
	 * has run `close()` would be a no-op.
	 */
	async function closeCopyDialog() {
		copyDialogOpen = false;
		await tick();
		paneMenuTrigger?.focus();
	}

	// ── Push to agent (PLAN-2558 S3 / IDEA-2544 Phase 3) ────────────────────

	let pushDialogOpen = $state(false);

	/**
	 * Whether to offer "Push to agent…" at all. Push is SELF-ADDRESSED — the
	 * server always targets the caller's own user id, never a request-supplied
	 * one — so the gate is "is there a resolved user", not `canEdit`: a viewer
	 * pushing an item into their own session is reading, not writing. Without a
	 * resolved user (a workspace-scoped token, a share-link guest, the
	 * fresh-install no-auth window) the endpoint 401s, so the row would be a
	 * button that cannot work.
	 */
	const supportView = $derived(!!scope.currentMembership?.support_view);
	let canPush = $derived(authStore.authenticated && !supportView);

	/** Same focus-restore contract as `closeCopyDialog` — see its doc comment
	 *  for why the ⋯ trigger, and why the `tick()` is load-bearing. */
	async function closePushDialog() {
		pushDialogOpen = false;
		await tick();
		paneMenuTrigger?.focus();
	}

	/**
	 * Foreground-flush whatever the user has typed into `items.content` before a
	 * copy previews or commits. Resolves false when the flush FAILED, which
	 * blocks the copy: the cross-workspace copy reads `items.content`, and under
	 * live collab that can lag the authoritative Y.Doc by the full 5s debounce.
	 * Silently copying content the user just typed but that never reached the
	 * server is the worst outcome this dialog can produce.
	 *
	 * Mirrors `flushCollabBeforeRestore`'s fences (captured ctx, id agreement)
	 * and adds the raw-markdown path, which has its own pending-save queue.
	 */
	async function flushContentBeforeCopy(): Promise<boolean> {
		if (!item) return false;
		// Raw markdown mode: no collab provider; drain the debounced PATCH queue.
		if (rawMode) return await flushRawIfPending();
		// No LIVE collab editor to drain (non-collab item, viewer, editor not
		// mounted): items.content is already canonical.
		if (!collabProvider || !editorInstance || editorInstance.isDestroyed) return true;
		const ctx = activeCollabContext;
		if (!ctx || ctx.itemId !== item.id) return true;
		let md: string | null = null;
		try {
			const raw = (editorInstance.storage as any).markdown?.getMarkdown?.();
			if (typeof raw === 'string') md = raw;
		} catch {
			// Live read failed — fall through to the per-edit shadow.
		}
		if (md == null) md = currentEditorMarkdown();
		if (md == null) return true;
		const result = await collabFlusher.flush(ctx, md, false);
		// 'deduped' — the server already has this markdown. 'skipped' —
		// force-refresh recovery, where the local Y.Doc is the stale side and
		// items.content is canonical, so the copy would read the right thing
		// either way. Only an attempted-and-rejected PATCH is a loss.
		return result !== 'failed';
	}

	/**
	 * A cross-workspace copy (or move) committed. The parent owns the feedback.
	 *
	 * Deliberately does NOT wait for SSE: the browser holds one workspace's SSE
	 * connection at a time, so while we sit in the source workspace we can never
	 * receive the destination's `item_created`. A plain copy changes nothing
	 * here and needs no invalidation at all; a move re-fetches the source so its
	 * archived + provenance banners render now rather than on the next load.
	 */
	async function handleCopied(result: ItemCopyResult) {
		// A value dropped as NOT UNIQUE (BUG-2367) and a source body behind its
		// live document (BUG-3230 U1) are named, not folded into a clean success.
		const done = copyResultToast(result);
		if (done.duration === undefined) toastStore.show(done.message, done.type);
		else toastStore.show(done.message, done.type, done.duration);
		if (!result.source.archived) return;
		const targetItem = item;
		if (!targetItem) return;
		const gen = loadGeneration;
		const ws = wsSlug;
		try {
			const refreshed = await api.items.get(ws, targetItem.id);
			if (switchedAway(targetItem, gen)) return;
			// Don't clobber a NEWER snapshot: an SSE/sync update (or another
			// client restoring the source) can land while this GET is in flight,
			// and `seq` is the workspace-scoped mutation cursor stamped on every
			// write. Equal seq is fine to adopt — it's the same revision.
			if ((item?.seq ?? 0) > (refreshed.seq ?? 0)) return;
			item = adoptServerItem(refreshed);
		} catch {
			// Non-fatal: the archived state surfaces on the next load.
		}
	}

	async function handleDelete() {
		if (!item || !canEdit) return;
		// Capture identity before the await. The DELETE targets `targetItem.id`
		// (= A), but the post-await feedback must be fenced: if the pane
		// switched to B while A's delete was in flight, calling handleGone()
		// would close B's pane (embedded onGone = closeItemPane) and the toast
		// would show over B. A was deleted regardless — the list reflects it via
		// SSE (PLAN-2105 / TASK-2112).
		const targetItem = item;
		const gen = loadGeneration;
		deleting = true;
		try {
			await api.items.delete(wsSlug, targetItem.id);
			if (switchedAway(targetItem, gen)) return;
			toastStore.show('Item deleted', 'success');
			handleGone();
		} catch {
			if (switchedAway(targetItem, gen)) return;
			toastStore.show('Failed to delete item', 'error');
			deleting = false;
			// Disarm and dismiss the ⋯ menu's delete drill-down: the toast
			// carries the failure, and leaving a primed confirmation open over
			// it invites a second blind click. The confirming row is unmounting
			// here, so hand focus back to the trigger rather than letting it
			// fall to <body> (PLAN-2326 DR-6).
			paneMenuOpen = false;
			paneMenuView = 'root';
			paneMenuTrigger?.focus();
		}
	}

	// Restore a soft-deleted ("archived") item. Standalone async handler
	// (not folded into a route-change $effect — CONVE-606/CONVE-1688) that
	// mutates `item` directly: on success it re-fetches via api.items.get so
	// the archived banner disappears and `canEdit` re-enables. The restore
	// endpoint can 409 if the slug/invocation_slug was reclaimed while
	// archived — surface that message the same way other handlers do. TASK-1829.
	async function handleRestore() {
		// `canEdit` is forced false for an archived item, so restore gates on
		// `canRestore` (checked at the render site). Restore is a single-item REST
		// mutation — side-independent — so it is NOT frozen while peeking (BUG-2263).
		if (!item || restoring) return;
		// Capture target + generation before the awaits; drop the post-await
		// write if the pane switched items mid-request (PLAN-2105 / TASK-2112).
		const targetItem = item;
		const gen = loadGeneration;
		restoring = true;
		try {
			await api.items.restore(wsSlug, targetItem.id);
			// Before the follow-up GET, not only after it: a request issued
			// after a switch or an identity change goes out on whatever cookie
			// is current (BUG-3084).
			if (switchedAway(targetItem, gen)) return;
			const refreshed = await api.items.get(wsSlug, targetItem.id);
			if (switchedAway(targetItem, gen)) return;
			item = withInflightTags(refreshed);
			toastStore.show('Item restored', 'success');
		} catch (e: any) {
			if (switchedAway(targetItem, gen)) return;
			toastStore.show(e.message ?? 'Failed to restore item', 'error');
		} finally {
			// Don't clobber a NEWER item's restore flag: loadData already reset
			// `restoring` for the new item on switch, so a superseded restore's
			// finally must leave it alone.
			if (!switchedAway(targetItem, gen)) restoring = false;
		}
	}

	// Only a list loaded for this item's workspace: another workspace's
	// collections are not move targets.
	let allCollections = $derived(scope.collectionsAreFreshFor(wsSlug) ? (scope.collections ?? []) : []);
	// Exclude the item's ACTUAL collection (effectiveCollSlug), not the route
	// prop — a cross-collection `?item=` in the pane could otherwise offer a
	// no-op "move" to the item's own collection (PLAN-2105 / TASK-2112).
	let moveTargets = $derived(allCollections.filter(c => c.slug !== effectiveCollSlug));

	// The workspace's collection slug → ref-prefix map — passed to
	// EditorLinkPopover so it can confirm an editor content-link's href points
	// at a WELL-FORMED item in THIS workspace (current wsSlug + a known
	// collection whose prefix matches the ref) before drilling the pane, rather
	// than misrouting a cross-workspace plain path, a non-item route, or a
	// self-inconsistent collection/ref path into `?item=` (PLAN-2154
	// Architecture B.3 / TASK-2160).
	//
	// Gated on `collectionsAreFreshFor(wsSlug)`: on a workspace route the
	// scope's collections are the global store's single slot that retains the PREVIOUS workspace's data while
	// a workspace switch's `loadCollections()` is in flight, so pairing it with
	// the current `wsSlug` unguarded could validate a link against another
	// workspace's prefixes. An empty map during that window makes the gate
	// decline (fall back to a normal `goto`) — the safe default.
	let collectionPrefixMap = $derived(
		scope.collectionsAreFreshFor(wsSlug)
			? new Map(allCollections.map((c) => [c.slug, c.prefix]))
			: new Map<string, string>(),
	);

	// In-pane drill interception for a relationship's `<a class="link-target">`
	// (TASK-2159 / PLAN-2154 Architecture B.1). Sits as a SIBLING of the
	// delete button (`.link-row-actions .link-delete-btn`), not a descendant,
	// so a delete click never bubbles through this anchor in the first place;
	// `shouldOpenInPane`'s `defaultPrevented` check is still applied as the
	// same backstop every other interceptor uses.
	function handleRelationshipClick(e: MouseEvent, entry: RelationshipEntry) {
		if (!shouldOpenInPane(e, !!paneOpenTarget)) return;
		e.preventDefault();
		paneOpenTarget?.({ ref: entry.ref, slug: entry.slug, href: entry.href ?? undefined, collectionSlug: entry.collectionSlug });
	}

	// The structural-parent breadcrumb target (PLAN-2154 Architecture C / D3,
	// TASK-2165) — `undefined` when the item has no structural parent, in
	// which case the embedded pane's breadcrumb doesn't render at all (the
	// pane chrome header above already surfaces the current item's own ref).
	// `breadcrumbParentTarget` reads only the loaded item's own `parent_*`
	// fields (zero new fetches), so this is correct even on a cold-loaded
	// shared `?item=` pane URL.
	let breadcrumbTarget = $derived(breadcrumbParentTarget(item));

	// In-pane drill interception for the structural parent-breadcrumb hop.
	// Mirrors `handleRelationshipClick`'s interception order: modifier/
	// middle-click still falls through to the plain `<a href>` popout.
	function handleBreadcrumbParentClick(e: MouseEvent) {
		if (!breadcrumbTarget || !shouldOpenInPane(e, !!paneOpenTarget)) return;
		e.preventDefault();
		paneOpenTarget?.(breadcrumbTarget);
	}

	// The collection crumb in the phone pane: when that collection is the page
	// behind the item, closing the item shows it with its filters and position.
	function handleCollectionCrumbClick(e: MouseEvent & { currentTarget: HTMLAnchorElement }) {
		if (!phonePane || e.currentTarget.pathname !== page.url.pathname || !shouldOpenInPane(e, !!onClose)) return;
		e.preventDefault();
		onClose?.();
	}

	async function handleDeleteLink(linkId?: string) {
		if (!linkId || !item || !canEdit) return;
		// Capture identity BEFORE the awaits. The refresh GET must use the
		// captured slug (not the live `itemSlug`, which an A→B→C switch would
		// have advanced) and the result must be dropped if we switched away —
		// otherwise B's refresh could land under C's ref, carrying the current
		// item's content.
		const targetItem = item;
		const targetWs = wsSlug;
		const gen = loadGeneration;
		try {
			await api.links.delete(targetWs, linkId);
			if (switchedAway(targetItem, gen)) return;
			itemLinks = itemLinks.filter(l => l.id !== linkId);
			// Refresh item to update parent info
			const refreshed = await api.items.get(targetWs, targetItem.id);
			if (switchedAway(targetItem, gen) || !item) return;
			item = withInflightTags({ ...refreshed, content: item.content, content_state: item.content_state });
			toastStore.show('Relationship removed', 'success');
		} catch (e: any) {
			if (switchedAway(targetItem, gen)) return;
			toastStore.show(e.message ?? 'Failed to remove relationship', 'error');
		}
	}

	// ── Add Relationship ─────────────────────────────────────────────────────
	//
	// The search box is `ItemPicker` (PLAN-2857 U3 / TASK-2862). It owns the
	// query state, the debounce, the per-query fence and the result rendering
	// that used to live here inline; this component keeps only what is its own
	// — which link type to create, and the write itself. The item-switch fence
	// is unchanged and structural: the picker mounts inside the
	// `{#key itemSlug}` block below (PLAN-2105 / TASK-2112), so a switch
	// destroys it and any continuation it holds.
	let showAddLink = $state(false);
	// A DIRECTION, not a type (TASK-2217): `blocked_by` is a `blocks` link
	// created from the picked item. See lib/items/linkDirections.ts.
	let addLinkType = $state('related');
	let addLinkDirection = $derived(linkDirection(addLinkType));

	// Rows the picker must not offer: this item, and anything already linked to
	// it in either direction. Same exclusion the inline search applied.
	let addLinkExcludeIds = $derived([
		...(item ? [item.id] : []),
		...itemLinks.flatMap((l) => [l.source_id, l.target_id]),
	]);

	async function handleCreateLink(target: ItemIndexRow) {
		if (!item || !canEdit) return;
		// Capture the SOURCE item (the one being edited) + generation before the
		// awaits. `target` is the link target chosen from search; `sourceItem`
		// is the current item. Use the captured slug for the refresh GET and
		// drop the result if we switched away.
		const sourceItem = item;
		const targetWs = wsSlug;
		const gen = loadGeneration;
		const direction = addLinkDirection;
		const ends = linkEnds(direction, { id: sourceItem.id }, { id: target.id });
		try {
			const newLink = await api.links.create(targetWs, ends.fromId, {
				target_id: ends.targetId,
				link_type: direction.type
			});
			if (switchedAway(sourceItem, gen)) return;
			// A refresh that read after the create may already hold it (TASK-3539).
			if (!itemLinks.some((l) => l.id === newLink.id)) itemLinks = [...itemLinks, newLink];
			// Closing the form unmounts the picker, which cancels its own
			// pending/in-flight search in onDestroy — nothing to clear here.
			showAddLink = false;
			// Refresh item to update parent info
			const refreshed = await api.items.get(targetWs, sourceItem.id);
			if (switchedAway(sourceItem, gen) || !item) return;
			item = withInflightTags({ ...refreshed, content: item.content, content_state: item.content_state });
			toastStore.show('Relationship added', 'success');
		} catch (e: any) {
			if (switchedAway(sourceItem, gen)) return;
			toastStore.show(e.message ?? 'Failed to add relationship', 'error');
		}
	}

	/**
	 * Move the item to another collection IN THIS WORKSPACE.
	 *
	 * Two call sites: the pane menu's move drill-down, which passes no
	 * overrides and so first asks the preflight what the move would lose,
	 * handing any loss to the copy dialog (BUG-5520); and
	 * CopyItemDialog when the chosen destination workspace IS this one (DR-18) —
	 * which finally passes `fieldOverrides`, closing the intra-workspace dead
	 * end where the server's `missing_required_fields` refusal became an
	 * unactionable toast because this call site hardcoded `undefined`.
	 *
	 * The outcome is RETURNED (rather than only toasted) so the dialog can
	 * decide whether to close; the toasts, the open-children force retry, and
	 * `navIfStillCurrent`'s route-identity fencing are unchanged.
	 */
	/**
	 * The move's success toast. A value the destination refused as NOT UNIQUE
	 * was dropped from the moved item, and for an invocation slug that means
	 * the item no longer answers to it, so the toast says so rather than
	 * reporting a clean move (BUG-2367).
	 */
	function showMovedToast(targetSlug: string, moved: Item) {
		const notUnique = moved.warnings?.not_unique ?? [];
		if (notUnique.length === 0) {
			toastStore.show(`Moved to ${targetSlug}`, 'success');
			return;
		}
		toastStore.show(
			`Moved to ${targetSlug}, without: ${notUnique.map((d) => d.message).join('; ')}`,
			'info',
			10000
		);
	}

	async function handleMove(
		targetSlug: string,
		fieldOverrides?: Record<string, unknown>,
	): Promise<{ status: 'ok' | 'cancelled' | 'failed'; message?: string }> {
		if (!item || moving || !canEdit) {
			return { status: 'failed', message: moving ? 'A move is already in progress.' : undefined };
		}
		moving = true;
		paneMenuOpen = false;
		paneMenuView = 'root';
		// Capture FULL route identity (workspace, username, source
		// slug, source item id, parent ref) at the moment the user
		// kicked off the move. If the user navigates while the
		// open-children modal is up, we don't want a confirmed force
		// retry to fire against the new route's workspace — that
		// could move the wrong item.
		const sourceItem = item;
		const sourceWs = wsSlug;
		const sourceUsername = username;
		const sourceCollSlug = collSlug;
		const sourceItemSlug = itemSlug;
		const parentRef = formatItemRef(sourceItem) ?? sourceItem.slug;
		const sourceFields = parseFields(sourceItem);
		const sourceSchemaFields = schema.fields;
		const identity = captureIdentity();
		// Generation fence for the toasts (the nav is separately guarded by
		// navIfStillCurrent below). If the pane switched to another item while
		// the move was in flight, A's move feedback must not surface over B.
		// `stillOnSource()` also implicitly guarantees item !== null.
		const gen = loadGeneration;
		const stillOnSource = () => !switchedAway(sourceItem, gen);
		const doMove = (force: boolean) =>
			api.items.move(sourceWs, sourceItem.id, targetSlug, fieldOverrides, force ? { force: true } : undefined);
		// After the modal resolves, only honor the success path's
		// navigation/toast if the page is STILL on the source item.
		// We check both `item.id` (cheap object-identity guard) AND
		// the route params (page.params.{username,workspace,
		// collection,slug}) — during same-component navigation `item`
		// can briefly still hold the old object while the URL has
		// already advanced. Comparing both closes that race.
		// Stale resolutions complete
		// silently rather than yanking the user back.
		const navIfStillCurrent = (toSlug: string) => {
			// stillOnSource() folds in the load-generation check, so an A→B→A
			// that re-matches the id can't let a superseded move navigate.
			const itemStillCurrent = stillOnSource();
			const routeStillCurrent =
				wsSlug === sourceWs &&
				username === sourceUsername &&
				collSlug === sourceCollSlug &&
				itemSlug === sourceItemSlug;
			if (itemStillCurrent && routeStillCurrent) {
				handleNavigateAway(`/${sourceUsername}/${sourceWs}/${targetSlug}/${toSlug}`);
			}
		};
		try {
			// The menu's move drops what the destination cannot hold, so ask
			// first (BUG-5520). The dialog's own call passes overrides: its
			// preview has already shown the losses.
			if (fieldOverrides === undefined) {
				let preflight: ItemCopyPreflight;
				try {
					preflight = await api.items.copyPreflight(sourceWs, sourceItem.id, {
						target_workspace: sourceWs,
						target_collection: targetSlug,
						archive_source: false,
					});
				} catch (e) {
					if (!identityHeld(identity)) return { status: 'cancelled' };
					console.error('Move preflight failed:', e);
					const message = `Could not check what this move would change, so ${parentRef} was not moved. Try again.`;
					// Names the item, so it is safe to show over another one.
					toastStore.show(message, 'error');
					return { status: 'failed', message };
				}
				if (!identityHeld(identity)) return { status: 'cancelled' };
				const losses = moveLosses(preflight, sourceFields, sourceSchemaFields);
				if (losses.length > 0) {
					if (stillOnSource()) {
						copyDialogInitialCollection = targetSlug;
						copyDialogOpen = true;
					} else {
						toastStore.show(
							`${parentRef} was not moved: it would lose ${moveLossLabels(losses)}. Open it to review the move.`,
							'info',
							10000
						);
					}
					return { status: 'cancelled' };
				}
				// Nothing lost: move, even if the pane has since switched items.
				// An invalid preflight is left for the server to refuse below.
			}
			const moved = await doMove(false);
			if (stillOnSource()) showMovedToast(targetSlug, moved);
			navIfStillCurrent(moved.slug);
			return { status: 'ok' };
		} catch (e: any) {
			// BUG-1538: the server's
			// open-children guard also fires on POST /move when the
			// move would land the parent terminal in the target
			// collection. Wire the same modal + ?force=true override
			// path used for PATCH status changes.
			if (isOpenChildrenError(e)) {
				// Don't open the confirm dialog (or fire its forced retry) if the
				// pane already switched away from the source item.
				if (!stillOnSource()) return { status: 'cancelled' };
				let forced;
				try {
					forced = await confirmOpenChildrenOrThrow(
						e,
						parentRef,
						() => {
							if (!stillOnSource()) throw new Error('switched away');
							return doMove(true);
						},
						// Still worth asking if it waits in the queue (BUG-3046).
						stillOnSource
					);
				} catch (retryErr: any) {
					console.error('Forced move failed:', retryErr);
					if (stillOnSource()) toastStore.show(retryErr?.message ?? 'Failed to move item', 'error');
					// outer finally still resets `moving`
					return { status: 'failed', message: retryErr?.message ?? 'Failed to move item' };
				}
				if (forced) {
					if (stillOnSource()) showMovedToast(targetSlug, forced);
					navIfStillCurrent(forced.slug);
					return { status: 'ok' };
				}
				if (stillOnSource()) {
					toastStore.show('Move canceled', 'info');
				}
				return { status: 'cancelled' };
			}
			// The pane menu's move (no overrides) refused for a value only the
			// user can supply: hand it to the copy dialog, whose same-workspace
			// path (DR-18) runs the preflight and collects that value, instead of
			// a toast with no way forward (BUG-3200). The dialog's own call passes
			// overrides and keeps its inline error, so it never re-opens itself.
			if (stillOnSource() && fieldOverrides === undefined && isMoveNeedsValueRefusal(e)) {
				copyDialogInitialCollection = targetSlug;
				copyDialogOpen = true;
				return { status: 'cancelled' };
			}
			if (stillOnSource()) toastStore.show(e.message ?? 'Failed to move item', 'error');
			return { status: 'failed', message: e?.message ?? 'Failed to move item' };
		} finally {
			// Guard against clobbering a NEWER item's move: a superseded move's
			// finally must not clear the flag the current item's handler set.
			if (!switchedAway(sourceItem, gen)) moving = false;
		}
	}

	// TASK-1264: human-readable label + tooltip for the four-state
	// CollabConnectionState. Centralized here so the markup branches on
	// the variant only once.
	function collabStateLabel(s: CollabConnectionState): string {
		switch (s) {
			case 'synced': return 'Synced';
			case 'connecting': return 'Connecting…';
			case 'reconnecting': return 'Reconnecting…';
			case 'offline': return 'Offline';
		}
	}
	function collabStateTitle(s: CollabConnectionState): string {
		switch (s) {
			case 'synced': return 'Real-time collaboration active. Changes sync instantly.';
			case 'connecting': return 'Connecting to the collaboration server…';
			case 'reconnecting': return 'Connection dropped. Trying to reconnect… Your edits are kept in this tab until then; closing the tab loses them.';
			// TASK-2199: they are held in THIS TAB only (no browser storage). If
			// the item changed on the server meanwhile, the reload hands them
			// back to copy instead.
			case 'offline': return "Can't reach the server. Your edits are kept in this tab and will sync when the connection returns. Closing the tab before then loses them.";
		}
	}

	// BUG-3571 part 2: keep the text this item would lose, as a kept raw draft
	// for `userId` (decision R1: rich text is kept as its serialized markdown, so
	// the existing offer and its version-checked restore give it back; a
	// stored Y update is refused, since prune, set-aside and compaction break
	// it). Called where the text can no longer be saved under its author's
	// session: an identity change this tab did not start, and a session-expiry
	// redirect. Never on a confirmed sign-out, which is the user choosing to
	// discard. `richAtRisk` says whether the rich editor's text needs keeping.
	function keepAtRiskText(userId: string, richAtRisk = (p: CollabProvider): boolean => p.editsAtRiskOnClose): void {
		if (!userId || signOutDiscarding()) return;
		if (rawContentSaver.dirty && item && rawContentSaver.pending !== null) {
			const b = rawBase.current;
			keepOneShotDraft(userId, item.id, rawContentSaver.pending, b ? { seq: b.seq, body: b.content } : null);
			return;
		}
		const ctx = activeCollabContext;
		if (!ctx || ctx.retired || !collabProvider || !richAtRisk(collabProvider)) return;
		const md = collabFlusher.snapshot(ctx);
		const c = confirmedBase.current();
		if (md !== null) keepOneShotDraft(userId, ctx.itemId, md, c ? { seq: c.seq, body: c.markdown } : null);
	}

	// TASK-3606: a crash-safe recovery draft. While this item holds edits the
	// server may not have, its markdown is kept every couple of seconds, with
	// the seq and body it was edited from, so a tab that dies outright (no
	// unload prompt, no teardown flush) still offers them on the next open.
	function crashDraftSnapshot(): { markdown: string; baseSeq: number; baseBody: string; baseStale?: boolean; patchOnly?: boolean } | null {
		if (!item) return null;
		// Whose typing is in the editor (the teardown flush's fence): after an
		// identity change and before the reload re-stamps it, the text is the
		// previous user's, and the keeper would file it under the new user's
		// key. The identity listener already kept it for its author.
		if (authStore.identityEpoch !== identityEpochAtLoad) return null;
		const base = { baseSeq: item.seq ?? 0, baseBody: item.content ?? '' };
		if (rawContentSaver.dirty && rawContentSaver.pending !== null) return { markdown: rawContentSaver.pending, ...rawCrashDraftBase(rawBase, { seq: item.seq ?? 0, content: item.content ?? '' }) };
		const ctx = activeCollabContext;
		if (!ctx || ctx.retired || ctx.itemId !== item.id) return null;
		const md = collabFlusher.snapshot(ctx);
		if (md === null) return null;
		// BUG-3850: rich text is anchored on the editor's own last confirmed
		// snapshot, in the serialization a flush writes. No confirmed snapshot
		// yet: the row, flagged stale. It was read before the provider's sync,
		// so this tab cannot say the server holds nothing it lacks (decision
		// baa63dc3); such a draft restores through the conflict
		// notice.
		// BUG-3854: rich crash drafts carry patchOnly, so a fresh, anchorable base
		// restores by patch even when seq == baseSeq; a stale base or edits that
		// cannot be anchored at an unchanged seq restore whole only behind the
		// notice's may-replace warning.
		const confirmed = confirmedBase.current();
		if (!confirmed) return { markdown: md, ...base, baseStale: true, patchOnly: true };
		return { markdown: md, baseSeq: confirmed.seq, baseBody: confirmed.markdown, ...(confirmed.remoteAfter || confirmed.sentAfter ? { baseStale: true } : {}), patchOnly: true };
	}
	// Whether the open editor holds text the server may not have.
	function unsavedTextOpen(): boolean {
		return (collabProvider?.editsAtRiskOnClose ?? false) || (rawContentSaver.dirty && !!item);
	}
	const confirmedBase = createConfirmedBaseTracker({
		context: () => {
			const ctx = activeCollabContext;
			return ctx && !ctx.retired && item && ctx.itemId === item.id && !rawMode ? ctx : null;
		},
		confirmed: () => providerConfirmed(collabProvider),
		version: () => collabProvider?.docVersion ?? 0,
		remoteVersion: () => collabProvider?.remoteDocVersion ?? 0,
		sentVersion: () => collabProvider?.localSentVersion ?? 0,
		snapshot: () => (activeCollabContext ? collabFlusher.snapshot(activeCollabContext) : null),
		seq: () => item?.seq ?? 0,
	});
	// BUG-5524: edit permission lost while typing. The provider is about to be
	// torn down and the server drops what it still sends, so the text is kept
	// first. An $effect.pre runs before the template swaps the editor and before
	// the collab $effect's cleanup. editsMayBeMissing, not editsAtRiskOnClose:
	// the latter leaves out text typed in the last seconds. Only for the item
	// shown, and only while the text is this user's (crashDraftSnapshot's fence).
	$effect.pre(() => {
		if (canEdit) return;
		untrack(() => {
			const ctx = activeCollabContext;
			if (!item || !ctx || ctx.retired || ctx.itemId !== item.id) return;
			if (authStore.identityEpoch !== identityEpochAtLoad) return;
			keepAtRiskText(authStore.userId, (p) => p.editsMayBeMissing);
		});
	});
	// BUG-3850 (decision c9db9612): the base is refreshed before the first
	// local keystroke after a collaborator's change, while the editor still
	// holds the document without it.
	$effect(() => {
		const ed = editorInstance;
		if (!ed) return;
		return registerRefreshBeforeLocalChange(ed as never, confirmedBase.refresh);
	});
	// BUG-3850: the provider's pre-send hook reaches the keeper through this.
	const localSendListeners = new Set<() => void>();
	$effect(() => {
		return registerCrashDraftKeeper({
			userId: () => authStore.userId,
			itemId: () => item?.id ?? null,
			atRisk: unsavedTextOpen,
			load: () => editorTextLoad,
			writable: () => canEdit,
			snapshot: crashDraftSnapshot,
			observe: confirmedBase.refresh,
			discarding: signOutDiscarding,
			// Raw mode: its pending string; rich: the doc's update counter.
			version: () => (rawContentSaver.dirty ? rawContentSaver.pending : `doc:${collabProvider?.docVersion ?? 0}`),
			onSent: (fn) => {
				localSendListeners.add(fn);
				return () => localSendListeners.delete(fn);
			},
		});
	});

	// The session-expiry redirect does not move the identity, so the user the
	// text belongs to is still the signed-in one (BUG-3571 part 2).
	$effect(() => {
		return registerSessionExpiryKeeper(() => keepAtRiskText(authStore.userId));
	});

	// BUG-3571: signing out asks first while this item holds edits the server
	// may not have; a confirm discards them and keeps nothing (the guard's
	// signOutDiscarding() then stands down this item's saves and prompts).
	$effect(() => {
		return registerSignOutGuard({
			atRisk: unsavedTextOpen,
			discard: () => {
				rawContentSaver.cancel();
				if (item) clearRefusedRawDraft(authStore.userId, item.id);
			},
		});
	});
</script>

<!-- Embedded pane, whenever the full header can't render: a minimal header so
     the pane stays closable during a slow or failed deep link — including an
     A→B switch, where `loading` is true while `item` still holds the previous
     item (the skeleton renders, not the full header), and ESC isn't reachable
     on touch (PLAN-2105 / TASK-2113). This condition is the
     exact negation of the loaded branch's `!loading && !routePending && !error
     && item && collection`, so it never double-renders with the full header.
     Not in the phone pane, where the header's Back closes it. -->
{#if embedded && !phonePane && (loading || routePending || error || !item || !collection)}
	<header class="pane-header pane-header--minimal" aria-label="Item pane">
		<div class="pane-header-actions">
			<!-- Back chevron (PLAN-2154 Architecture C / TASK-2164):
			     every drill sets `loading = true`, landing here — WITHOUT this, a
			     slow or failed drilled item would strand the user with no way back
			     (only Close), especially on mobile where ESC isn't reachable. Same
			     depth gate + `onBack` notify as the loaded header's chevron. -->
			{#if paneDepth > 0}
				<button
					type="button"
					class="pane-header-btn pane-back-btn"
					onclick={handleBackClick}
					title="Back"
					aria-label="Back"
				>‹</button>
			{/if}
			<button
				type="button"
				class="pane-header-btn"
				onclick={() => onClose?.()}
				title="Close pane"
				aria-label="Close pane"
			>✕</button>
		</div>
	</header>
{/if}
{#if loading || routePending}
	<ContentSkeleton variant="page" />
{:else if error}
	<ContentError
		title="Could not load item"
		detail={error}
		onRetry={loadData}
	/>
{:else if item && collection}
	<!-- Print-only footer (hidden on screen, fixed-positioned in print).
	     The repeating print-header was removed as part of BUG-626: a
	     clean page-1-only document header is rendered inside the normal
	     flow by `.title-row` + `.meta-info`. Page number comes from
	     `@page { @bottom-right ... }` in app.css. -->
	<div class="print-footer" aria-hidden="true">
		<span class="print-footer-date">Printed {printDate}</span>
		<span class="print-footer-url">{printUrl}</span>
	</div>

	<div class="item-page" class:has-body-edit-fab={showFab}>
		<!-- Breadcrumb — route-owner chrome. Hidden when embedded in the
		     docked pane (the pane header replaces it — PLAN-2105), shown in the
		     phone pane, which looks like the item's own page (TASK-5313). This
		     is the one place "renders identically" legitimately does not
		     apply: chrome is a route-owner concern; the content body is not. -->
		{#if !embedded || phonePane}
			<div class="sticky-header">
				<nav class="breadcrumb">
					<a class="crumb-home" href="/{username}/{wsSlug}">Home</a>
					<span class="sep">/</span>
					{#if item.parent_collection_slug && item.parent_slug}
						{@const parentCollSlug = item.parent_collection_slug}
						{@const parentColl = allCollections.find(c => c.slug === parentCollSlug)}
						<a href="/{username}/{wsSlug}/{parentCollSlug}" onclick={handleCollectionCrumbClick}>{parentColl?.icon ?? ''} {parentColl?.name ?? parentCollSlug}</a>
						<span class="sep">/</span>
						<a href="/{username}/{wsSlug}/{item.parent_collection_slug}/{item.parent_slug}" onclick={phonePane ? handleBreadcrumbParentClick : undefined}>{item.parent_ref || item.parent_title}</a>
						<span class="sep">/</span>
					{:else}
						<a href="/{username}/{wsSlug}/{effectiveCollSlug}" onclick={handleCollectionCrumbClick}>{collection.icon} {collection.name}</a>
						<span class="sep">/</span>
					{/if}
					<span class="current">{formatItemRef(item) || item.title}</span>
					{#if formatItemRef(item)}
						<button class="copy-ref-btn" onclick={handleCopyRef} title="Copy item ID" aria-label="Copy item ID">
							{#if copied}
								<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polyline points="20 6 9 17 4 12"></polyline></svg>
								<span class="copied-tooltip">Copied!</span>
							{:else}
								<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="9" y="9" width="13" height="13" rx="2" ry="2"></rect><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"></path></svg>
							{/if}
						</button>
					{/if}
					<SaveSyncStatus {saveStatus} collabState={collabProvider?.state ?? null} bodyUnsaved={rawSaveFailed} onRetryBody={retryRawSave} />
					<!-- Not over a list: the header's Back is the one Back there. -->
					{#if viewport.isMobile && !embedded}<ItemHistory />{/if}
				</nav>
			</div>
		{:else}
			<!-- Pane chrome (PLAN-2105 / TASK-2113). Replaces the full-page
			     breadcrumb (hidden above) inside the narrow docked pane: expand
			     to the full page, pop out to a new tab, or collapse the pane —
			     plus, once drilled (PLAN-2154 / TASK-2164), a Back chevron to pop
			     one level. The ref label + copy button mirror the full-page
			     identity; these controls are the pane's route-owner chrome. -->
			<header class="pane-header" aria-label="Item pane">
				<div class="pane-header-ref">
					<!-- Back chevron (PLAN-2154 Architecture C / TASK-2164) — shown
					     only once the pane has drilled past its base (depth>0).
					     Pops exactly one level per press; the host owns the actual
					     traversal (fenced `paneHistoryGo`/`paneNavInFlight`, mirroring
					     the depth-aware ESC handler) so this is a plain notify. -->
					{#if paneDepth > 0}
						<button
							type="button"
							class="pane-header-btn pane-back-btn"
							onclick={handleBackClick}
							title="Back"
							aria-label="Back"
						>‹</button>
					{/if}
					<span class="pane-header-ref-text">{formatItemRef(item) || item.title}</span>
					{#if formatItemRef(item)}
						<button class="copy-ref-btn" onclick={handleCopyRef} title="Copy item ID" aria-label="Copy item ID">
							{#if copied}
								<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polyline points="20 6 9 17 4 12"></polyline></svg>
								<span class="copied-tooltip">Copied!</span>
							{:else}
								<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="9" y="9" width="13" height="13" rx="2" ry="2"></rect><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"></path></svg>
							{/if}
						</button>
					{/if}
				</div>
				<SaveSyncStatus {saveStatus} collabState={collabProvider?.state ?? null} bodyUnsaved={rawSaveFailed} onRetryBody={retryRawSave} />
				<div class="pane-header-actions">
					<button
						type="button"
						class="pane-header-btn"
						onclick={expandToFullPage}
						title="Expand to full page"
						aria-label="Expand to full page"
					>⤢</button>
					<a
						class="pane-header-btn"
						href={fullPageUrl}
						target="_blank"
						rel="noopener"
						title="Open in a new tab"
						aria-label="Open in a new tab"
					>↗</a>
					<button
						type="button"
						class="pane-header-btn"
						onclick={() => onClose?.()}
						title="Close pane"
						aria-label="Close pane"
					>✕</button>
				</div>
			</header>
			<!-- Structural parent breadcrumb (PLAN-2154 Architecture C / D3,
			     TASK-2165) — un-hidden for the embedded pane. Single parent hop
			     for v1: rendered only when the item HAS a structural parent
			     (`parent_collection_slug` + `parent_slug`), reconstructed
			     entirely from the item's own fields with zero new fetches, so
			     it's correct even on a cold-loaded shared `?item=` pane URL.
			     The pane chrome above already surfaces the current item's own
			     ref/title, so there's nothing useful to add here when there's
			     no parent to show. The parent hop routes through
			     `paneOpenTarget` (drills the pane); `href` is preserved so a
			     modifier/middle-click still pops it out to a new tab. -->
			{#if breadcrumbTarget}
				{@const parentCollSlug = breadcrumbTarget.collectionSlug}
				{@const parentColl = allCollections.find(c => c.slug === parentCollSlug)}
				<nav class="breadcrumb pane-breadcrumb" aria-label="Breadcrumb">
					<a class="crumb-home" href="/{username}/{wsSlug}">Home</a>
					<span class="sep">/</span>
					<a href="/{username}/{wsSlug}/{parentCollSlug}">{parentColl?.icon ?? ''} {parentColl?.name ?? parentCollSlug}</a>
					<span class="sep">/</span>
					<a
						href="/{username}/{wsSlug}/{parentCollSlug}/{breadcrumbTarget.ref ?? breadcrumbTarget.slug}"
						onclick={(e) => handleBreadcrumbParentClick(e)}
					>{item.parent_ref || item.parent_title}</a>
					<span class="sep">/</span>
					<span class="current">{formatItemRef(item) || item.title}</span>
				</nav>
			{/if}
		{/if}

		<!-- Archived banner (TASK-1829) — read-only notice shown above the
		     title/content when the item is soft-deleted. Restore re-enables
		     editing by re-fetching the (now active) item. -->
		{#if isArchived}
			<div class="archived-banner" role="status">
				<svg class="archived-icon" width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="21 8 21 21 3 21 3 8"></polyline><rect x="1" y="3" width="22" height="5"></rect><line x1="10" y1="12" x2="14" y2="12"></line></svg>
				<div class="archived-text">
					<strong>This item is archived</strong>
					{#if item.deleted_at}
						<span class="archived-date" title={new Date(item.deleted_at).toLocaleString()}>Archived {relativeTime(item.deleted_at)}</span>
					{/if}
					<span class="archived-hint">It's read-only until restored.</span>
				</div>
				{#if canRestore}
					<button class="archived-restore-btn" onclick={handleRestore} disabled={restoring}>
						{restoring ? 'Restoring…' : 'Restore'}
					</button>
				{/if}
			</div>
		{/if}

		<!--
			Moved-to PROVENANCE banner (PLAN-2357 / TASK-2359, DR-2a).

			Wording is deliberate: "was moved to", never "lives at". The server
			returns the ACL-FILTERED set of destinations, newest-first, with no
			"current" marker — a marker would itself announce that a newer
			destination exists and is being withheld, which is the leak the
			set-return exists to avoid. So this is history, not a redirect.

			Renders ONLY what the server supplied. `moved_to` is absent (key
			omitted) whenever there is nothing this caller may see, and there is
			no client-side reconstruction or second lookup — absent means
			"nothing to show", and it must not be distinguishable from "there is
			one you may not see", because there isn't a distinction.
		-->
		{#if item.moved_to && item.moved_to.length > 0}
			<div class="moved-banner" role="status">
				<span class="moved-icon" aria-hidden="true">⧉</span>
				<div class="moved-text">
					<strong
						>This item was moved to {item.moved_to.length === 1
							? 'another workspace'
							: 'other workspaces'}</strong
					>
					<ul class="moved-list">
						{#each item.moved_to as dest (dest.workspace_slug + '/' + dest.item_slug)}
							{@const href =
								dest.workspace_owner_username && dest.collection_slug
									? `/${dest.workspace_owner_username}/${dest.workspace_slug}/${dest.collection_slug}/${dest.ref ?? dest.item_slug}`
									: null}
							<li>
								{#if href}
									<a {href}>{dest.ref ? `${dest.ref} — ` : ''}{dest.title}</a>
								{:else}
									<span>{dest.ref ? `${dest.ref} — ` : ''}{dest.title}</span>
								{/if}
								<span class="moved-ws">in {dest.workspace_name ?? dest.workspace_slug}</span>
								{#if dest.moved_at}
									<span class="moved-when" title={new Date(dest.moved_at).toLocaleString()}
										>{relativeTime(dest.moved_at)}</span
									>
								{/if}
							</li>
						{/each}
					</ul>
				</div>
			</div>
		{/if}

		<div
			class="attachment-drop-zone"
			role="group"
			aria-label="Item header"
			ondragover={(event) => handleAttachmentDrag(event, 'header')}
			ondragleave={handleAttachmentLeave}
			ondrop={handleAttachmentDrop}
		>
		{#if attachmentItemId && dropZone === 'header'}
			<span class="attachment-drop-hint">Drop to attach</span>
		{/if}
		<!-- Title -->
		<div class="title-row" class:ref-in-breadcrumb={!embedded || phonePane || !!breadcrumbTarget}>
			{#if formatItemRef(item)}
				<span class="item-ref">{formatItemRef(item)}</span>
			{/if}
			{#if editingTitle}
				<div class="title-edit">
				<textarea
					class="title-input"
					aria-label="Item title"
					rows="1"
					bind:this={titleInputEl}
					bind:value={titleDraft}
					onblur={saveTitle}
					onkeydown={handleTitleKeydown}
					oninput={(e) => { titleError = null; autoResizeTitle(e.currentTarget); }}
					aria-invalid={titleError || titleLength.over ? 'true' : undefined}
					aria-describedby={titleError ? 'item-title-error' : titleLength.show ? 'item-title-count' : undefined}
				></textarea>
				{#if titleError}
					<p id="item-title-error" class="title-error" role="alert">{titleError}</p>
				{:else if titleLength.show}
					<!-- BUG-2836: the count WHILE typing, in the server's units (code
					     points after its trim), rather than only on the refused save. -->
					<!-- Not a live region: announcing every keystroke's count is noise.
					     aria-describedby lets a screen reader read it on demand, and
					     only the CROSSING into too-long is announced, below. -->
					<p id="item-title-count" class="title-count" class:over={titleLength.over}>
						{titleLength.count} / {titleLength.max}{titleLength.over ? ' (too long)' : ''}
					</p>
					{#if titleLength.over}
						<span class="sr-only" role="status">Title too long</span>
					{/if}
				{/if}
				</div>
			{:else if canEdit}
				<!-- Editable on BOTH master and pane, even while peeking (BUG-2263):
				     the freeze is invisible. Clicking flips activePane (pointerdown)
				     and startEditTitle opens the editor; the actual PATCH is
				     permission-gated (canEdit), not freeze-gated. -->
				<button class="title" onclick={startEditTitle}>
					{item.title}
				</button>
			{:else}
				<!-- Read-only title for true viewers (no canEdit; PLAN-1100 / TASK-1105). -->
				<h1 class="title title-readonly">{item.title}</h1>
			{/if}
			{#if typeof fields.pad_source_url === 'string' && fields.pad_source_url}
				<!--
					"Refresh from source" chip — visible only when the item
					was created via "Insert from URL" and the modal stamped
					pad_source_url into fields. The `pad_` prefix namespaces
					the ghost-field keys away from any user-defined
					`source_url` column on the collection schema.

					Click re-fetches and replaces editor content; the
					editor's Yjs op-log handles undo. Hidden for view-only
					users (no canEdit) — refresh is a content-replacing
					action that requires write access. Also hidden in
					raw-markdown mode: the rich Editor is unmounted there
					and refreshFromSource() drives content replacement
					through the Tiptap editor instance, which would either
					fail or update the off-screen rich editor. Read-only
					and raw users see the provenance chip without the
					Refresh button so the import history is still
					discoverable.
				-->
				{#if canEdit && !rawMode}
					<!-- Present on both master and pane even while peeking (BUG-2263);
					     the chip's click flips activePane before refreshFromSource runs,
					     whose own `mutationsEnabled` + `isEditable` guards keep the
					     content REPLACE on the now-active editor. -->
					<button
						type="button"
						class="source-chip"
						title={`Source: ${safeString(fields.pad_source_url)}${fields.pad_imported_at ? `\nImported: ${safeString(fields.pad_imported_at)}` : ''}`}
						disabled={refreshing}
						onclick={refreshFromSource}
					>
						<span class="source-chip-icon" aria-hidden="true">🌐</span>
						<span class="source-chip-label">
							{refreshing ? 'Refreshing…' : 'Refresh from source'}
						</span>
					</button>
				{:else}
					<span class="source-chip source-chip-readonly" title={fields.pad_source_url}>
						<span class="source-chip-icon" aria-hidden="true">🌐</span>
						<span class="source-chip-label">Imported from URL</span>
					</span>
				{/if}
			{/if}
		</div>

		{#if tags.length > 0}
			<div class="header-tags">
				{#each tags as tag, i (i)}
					<a class="header-tag" href={`/${username}/${wsSlug}/tags/${encodeURIComponent(tag)}`}>{tag}</a>
				{/each}
			</div>
		{/if}

		<!-- Meta info -->
		<div class="meta-info">
			{#if item.created_by === 'agent' && item.via_app_name}
				<!-- TASK-3980: an app's bot wrote this; name the app, not the
				     generic "agent" that created_by stores. -->
				<span title={new Date(item.created_at).toLocaleString()}>Created {relativeTime(item.created_at)} by <bdi title={viaAppTitle(item.via_app_name)}>{item.via_app_name}</bdi></span>
			{:else}
				<span title={new Date(item.created_at).toLocaleString()}>Created {relativeTime(item.created_at)} by {item.created_by || 'unknown'}</span>
			{/if}
			{#if item.via_app_name && item.created_by !== 'agent'}
				<!-- SPEC-6 U9c: the app the item was created through; a quiet
				     secondary label, never a second author. -->
				<span class="meta-via-app" title={viaAppTitle(item.via_app_name)}>via <bdi>{item.via_app_name}</bdi></span>
			{/if}
			<span class="meta-sep">·</span>
			<span title={new Date(item.updated_at).toLocaleString()}>Updated {relativeTime(item.updated_at)}</span>
			<span class="save-status" class:saving={saveStatus === 'saving'} class:unsaved={rawSaveFailed && saveStatus !== 'saving'} class:saved={saveStatus === 'saved' && !rawSaveFailed} class:visible={saveStatus !== 'idle' || rawSaveFailed}>
				{#if saveStatus === 'saving'}Saving...{:else if rawSaveFailed}Markdown not saved{:else}✓ Saved{/if}
			</span>
			{#if collabProvider}
				<!-- Pending-sync indicator (TASK-1264). Visible only while
				     the WS provider exists, which means: canEdit && !rawMode.
				     Read-only / share-page / raw mode never see this badge.
				     Colour map matches the four-state machine in
				     wsProvider.svelte.ts: green=synced, yellow=connecting/
				     reconnecting, red=offline. -->
				<span
					class="collab-state collab-state-{collabProvider.state}"
					title={collabStateTitle(collabProvider.state)}
				>
					<span class="collab-state-dot" aria-hidden="true"></span>
					<span class="collab-state-label">{collabStateLabel(collabProvider.state)}</span>
				</span>
			{/if}
		</div>

		</div>

		{#if offlineRecovery && item && offlineRecovery.itemId === item.id}
			<!-- TASK-2199: a reload discarded offline edits; hand them back. -->
			<!-- Its copy callbacks run after the clipboard await, so they refuse
			     under another identity (the BUG-3084 class C fence). -->
			{#key identityKey}{@const handedDown = identityKey}
			<OfflineRecoveryNotice
				text={offlineRecovery.text}
				oncopied={(copied) => {
					if (handedDown !== identityKey) return;
					// Only the version that was copied: by now this may be another
					// item's recovery.
					if (offlineRecovery?.text !== copied) return;
					offlineRecovery = null;
					toastStore.show('Your version is on the clipboard.', 'success');
				}}
				oncopyfailed={() => {
					if (handedDown !== identityKey) return;
					toastStore.show('Could not copy. Open "Show your version" and copy it by hand.', 'error');
				}}
				ondismiss={() => (offlineRecovery = null)}
			/>
			{/key}
		{/if}

		<!-- Built-in update nudge (TASK-3462 U3b): a convention or playbook Pad
		     ships whose library text is newer. Renders nothing otherwise; the
		     server's not_builtin answer decides, not the collection, because an
		     origin survives a move and activation can target any collection of
		     the right kind. -->
			<!-- Keyed by item: an item switch remounts it, so nothing from the
			     previous item's preview survives into the next. -->
			{#key item.id}
			{#key identityKey}{@const handedDown = identityKey}
			<BuiltinUpdateNotice
				{wsSlug}
				itemId={item.id}
				itemRef={item.id}
				seq={item.seq ?? 0}
				currentContent={item.content}
				currentFields={item.fields}
				{canEdit}
				hasUnsavedEdits={() => rawContentSaver.dirty || saveStatus === 'saving' || (collabProvider !== null && collabProvider.state !== 'synced')}
				onAccepted={() => { if (handedDown !== identityKey) return; if (collabProvider || rawContentSaver.dirty) return; void loadData(); }}
				flushEdits={() => { const ctx = activeCollabContext; if (!collabProvider || !ctx || ctx.retired) return Promise.resolve('deduped' as const); return collabFlusher.flushAndWait(ctx); }}
			/>
			{/key}
			{/key}

		<!-- Attention signals (TASK-3118); renders nothing without a provider. -->
		{#if visibility.seenVisible}
			<DecisionChips {wsSlug} itemRef={item.id} itemId={item.id} />
			<!-- Renderless: feeds the acceptance criteria verdict chips in the
			     rich editor (TASK-5074); the raw markdown mode shows none. -->
			<AcceptanceVerdictFeed {wsSlug} itemRef={item.id} itemId={item.id} content={item.content} bind:verdicts={acVerdicts} />
		{/if}

		<!-- Actions -->
		<div class="meta-actions">
			{#if !supportView}
				<!-- Star is a per-user, itemId-keyed REST toggle available to viewers too,
				     and cannot collide across sides — so it is NOT frozen while peeking
				     (BUG-2263). No canEdit or peeking gate. -->
				<button
					class="action-btn star-btn"
					class:starred={starredStore.isStarred(item.id)}
					onclick={() => { if (!item) return; starredStore.toggle(wsSlug, item.id); }}
					title={starredStore.isStarred(item.id) ? 'Unstar' : 'Star'}
					aria-label={starredStore.isStarred(item.id) ? 'Unstar' : 'Star'}
				>
					{starredStore.isStarred(item.id) ? '★' : '☆'}
				</button>
				<!-- Installed apps' item actions (SPEC-6 U9d over U11): a link out
				     per action, read-only here, so visible on the peeking side too.
				     Remounted per item and identity like QuickActionsMenu below. -->
				{#key itemSlug}
					{#key identityKey}
						<ItemAppActions {wsSlug} itemId={item.id} />
					{/key}
				{/key}
			{/if}
			<!-- Quick-actions menu: the prompt-copy actions are read-only and stay
			     visible on the peeking side (invisible freeze, BUG-2263). But the
			     owner "New / Manage actions" controls WRITE the whole collection
			     `settings` JSON from this instance's local snapshot with no merge —
			     and master + pane can be DIFFERENT items in the SAME collection, so
			     two concurrent saves are last-write-wins. So `canEdit` (which gates
			     ONLY those write controls) folds in `!peeking`: the collection-config
			     writes are confined to the active side, the prompts stay on both. -->
			{#if collection && (quickActions.length > 0 || isOwner)}
				<!-- {#key itemSlug}: structural containment (PLAN-2105 / TASK-2112).
				     Remount this item-scoped menu on every item switch so the
				     child's OWN local state (open form, in-progress inputs) resets.
				     Keyed on itemSlug (the URL/ref identity), NOT item.id, so it
				     resets the instant the ref changes rather than waiting for B to
				     load. NOTE: the remount does NOT cancel a destroyed instance's
				     in-flight save promise — that promise still fires
				     oncollectionupdated into this persistent parent (see the
				     switch-safety note on the callback). -->
				{#key itemSlug}
					{#key identityKey}
					{@const handedDown = identityKey}
					<QuickActionsMenu
						actions={quickActions}
						{item}
						{collection}
						scope="item"
						copyOnly={supportView}
						{wsSlug}
						canEdit={isOwner && !peeking}
						onmanage={() => {
							editCollectionSection = 'actions';
							editCollectionOpen = true;
						}}
						oncollectionupdated={(updated) => {
							if (handedDown !== identityKey) return;
							// Switch-safety note (BUG-2280 — investigated, NOT a live
							// bug; do NOT add a template-side {@const keyedSlug =
							// itemSlug} "snapshot" fence here). A quick-action save can
							// resolve AFTER an A->B switch and fire this callback from a
							// destroyed {#key} instance, but it's already safe by two
							// independent layers, so no parent fence is needed:
							//   1. QuickActionsMenu's OWN child-side guard
							//      (`collection?.id !== baseCollection.id`, captured
							//      pre-await) drops the callback on a CROSS-collection
							//      switch: a destroyed instance's `collection` prop reads
							//      the LIVE parent value (B's collection), not a frozen
							//      A — so the guard fails and oncollectionupdated is
							//      never invoked. (This note said a {@const} snapshot
							//      would NOT freeze in Svelte 5. That holds for a block
							//      that is not remounted; inside a {#key} that remounts on
							//      the change being guarded it DOES freeze, measured for a
							//      destroyed instance's post-await callback — BUG-3084,
							//      which gates this callback on `handedDown` for that
							//      reason. The slug reasoning below is unchanged.)
							//   2. On a SAME-collection switch the callback DOES fire,
							//      but `updated` is that same collection, so assigning it
							//      is correct; and loadData's collection write
							//      (adoptCollection — BUG-2602 replaced the old
							//      gen/id escape hatch) still lands the right
							//      collection regardless of the collectionGen
							//      bump below, since the live item agrees with it.
							// Bump the unified fence so an in-flight stale load/refresh
							// can't revert this fresh write. adoptCollection adds
							// the live-item semantic veto on top (BUG-2602).
							adoptCollection(updated, ++collectionGen);
						}}
					/>
					{/key}
				{/key}
			{/if}
			{#if childTotal > 0}
				<!--
					Children jump badge (IDEA-2133). Mirrors the "📎 N" backlinks
					badge below: surfaces the child completion count (done/total)
					in the action bar and smooth-scrolls to the Children section.
					Placed before the backlinks badge so the two jump affordances
					match the page's reading order (children → backlinks →
					timeline). Hidden when the item has no children. The count is
					derived from computedOverrides — the same source the ChildItems
					section header renders — so badge and section always agree.
				-->
				<button
					class="action-btn"
					title="{childTotal} child item{childTotal === 1 ? '' : 's'}, {childDone} done"
					aria-label="Jump to Children — {childDone} of {childTotal} done"
					onclick={() => jumpToSection('relationships', 'item-children')}
				>
					🌳 {childDone}/{childTotal}
				</button>
			{/if}
			{#if backlinksCount > 0}
				<!--
					Mention badge (PLAN-1593 / TASK-1596). Surfaces the inbound
					`[[...]]` reference count in the action bar so users can see
					at a glance that this item is referenced from elsewhere AND
					jump straight to the panel without scrolling. Hidden when
					the count is 0 so items with no inbound links don't
					advertise an empty surface. The count is driven by
					BacklinksPanel's onCountChange callback so the two stay in
					sync without a separate API call.
				-->
				<button
					class="action-btn"
					title="Mentioned in {backlinksCount} other item{backlinksCount === 1 ? '' : 's'}"
					aria-label="Mentioned in {backlinksCount} other item{backlinksCount === 1 ? '' : 's'}"
					onclick={() => jumpToSection('relationships', 'item-backlinks')}
				>
					📎 {backlinksCount}
				</button>
			{/if}
			<!-- TASK-4600 / BUG-4972: reserve the slot only for an editor while the
			     read is pending, so the common no-date editor case never moves ⋯.
			     An editor on an item that already has a date sees ⋯ move once when
			     the read lands, at the same moment the When section appears.
			     Both use the same box; the panel below owns the dialog. -->
			{#if canAddDate}
				<button class="action-btn add-date-btn" aria-label="Add date" title="Add date" onclick={() => { addDateOpen = true; }}>📅</button>
			{:else if addDatePending}
				<button class="action-btn add-date-btn" style="visibility: hidden" aria-hidden="true" tabindex="-1" disabled>📅</button>
			{/if}
			<!-- Pane ⋯ overflow (PLAN-2290 Phase 4 PR B): graph / move / share /
			     delete per the mock. Triggers stay LIVE while peeking (BUG-2263 —
			     these dispatch side-independent REST/dialog actions); opening the
			     menu on a peeking side activates it like any other control. -->
			<div class="menu-anchor">
				{#if attachmentItemId}
					{#key attachmentItemId}
						<input
							bind:this={attachmentInput}
							type="file"
							multiple
							hidden
							aria-label="Attach files"
							onchange={(event) => {
								attachFiles(event.currentTarget.files);
								event.currentTarget.value = '';
							}}
						/>
					{/key}
				{/if}
				<button
					class="action-btn pane-more-btn"
					bind:this={paneMenuTrigger}
					aria-haspopup="menu"
					aria-expanded={paneMenuOpen}
					aria-label="More item actions"
					title="More"
					disabled={moving}
					onclick={() => {
						paneMenuView = 'root';
						paneMenuOpen = !paneMenuOpen;
					}}
				>⋯</button>
				<!-- mode=portal (BUG-2610): anchored panels clip against the
				     pane's overflow-y:auto scroll container in split view —
				     see QuickActionsMenu's matching note. -->
				<Menu
					open={paneMenuOpen}
					onclose={() => { paneMenuOpen = false; paneMenuView = 'root'; }}
					trigger={paneMenuTrigger}
					mode="portal"
					width={260}
					sheetOnMobile
					sheetTitle="Item actions"
					ariaLabel="Item actions"
					focusKey={paneMenuView}
				>
					{#if paneMenuView === 'root'}
						{#if attachmentItemId}
							<MenuItem icon="📎" onclick={() => { paneMenuOpen = false; attachmentInput?.click(); }}>
								Attach file…
							</MenuItem>
						{/if}
						{#if graphFocusRef}
							<MenuItem icon="🕸" onclick={() => { paneMenuOpen = false; openGraph(); }}>
								Dependency graph
							</MenuItem>
						{/if}
						{#if canEdit}
							<MenuItem icon="⇄" hint="›" onclick={() => (paneMenuView = 'move')} disabled={moving}>
								{moving ? 'Moving…' : 'Move to collection…'}
							</MenuItem>
							<!-- Launcher only — the review step itself is a Modal (PLAN-2373).
							     Stays `canEdit`-gated like the move row: that correctly admits
							     an item-edit-grant guest, which the server also admits. The
							     DESTINATION side is gated separately, inside the dialog. -->
							<MenuItem
								icon="⧉"
								onclick={() => {
									paneMenuOpen = false;
									paneMenuView = 'root';
									copyDialogInitialCollection = '';
									copyDialogOpen = true;
								}}
								disabled={moving}
							>
								Copy or move to workspace…
							</MenuItem>
						{/if}
						{#if canPush}
							<!-- Launcher only; the composer is a Modal. Gated on a
							     resolved user rather than `canEdit` — the push is
							     addressed to the caller's OWN sessions, so a viewer
							     qualifies (see `canPush`). -->
							<MenuItem
								icon="➤"
								onclick={() => {
									paneMenuOpen = false;
									paneMenuView = 'root';
									pushDialogOpen = true;
								}}
							>
								Push to agent…
							</MenuItem>
						{/if}
						{#if isOwner}
							<MenuItem icon="⇗" onclick={() => { paneMenuOpen = false; shareDialogOpen = true; }}>
								Share…
							</MenuItem>
						{/if}
						{#if canEdit}
							<div class="menu-divider" role="separator"></div>
							<!-- Drill down rather than close: the confirmation is a
							     'delete' sub-view of THIS panel (PLAN-2326 DR-6), so
							     the menu stays open and Menu's focusKey hands focus
							     to the sub-view's first row. -->
							<MenuItem icon="🗑" danger hint="›" onclick={() => (paneMenuView = 'delete')}>
								Delete…
							</MenuItem>
						{/if}
					{:else if paneMenuView === 'move'}
						<MenuItem icon="‹" onclick={() => (paneMenuView = 'root')}>Back</MenuItem>
						<div class="menu-divider" role="separator"></div>
						{#each moveTargets as target (target.slug)}
							<MenuItem
								icon={target.icon || '📁'}
								disabled={moving}
								onclick={() => handleMove(target.slug)}
							>
								{target.name}
							</MenuItem>
						{/each}
					{:else if paneMenuView === 'delete'}
						<!--
							Delete confirmation, as a drill-down view (PLAN-2326 DR-6).
							Cancel comes FIRST so the focusKey handoff lands keyboard
							focus on the non-destructive row — Enter on arrival must
							never delete.

							The prompt carries `role="presentation"`: a `role="menu"`
							owns menuitem / separator / group children, and this says
							explicitly that the prompt is none of them rather than
							leaving an undeclared div among them (the `.menu-divider`
							below is the separator case).

							It is NOT what keeps the prompt out of Menu's arrow-key
							walk — that selector is `[role^="menuitem"]`, so a bare div
							was already excluded. The consequence that matters is the
							same either way: the prompt is never announced on its own,
							hence the aria-describedby pointing back at it from the
							destructive row. `role="presentation"` drops the element's
							own semantics but NOT its text, so that description still
							computes — verified against the rendered a11y tree, where
							the row reports name "Delete item" / description "Delete
							this item?" and Cancel reports no description.
						-->
						<div class="menu-confirm-note" role="presentation" id="delete-confirm-note-{uid}">
							Delete this item?
						</div>
						<MenuItem icon="‹" onclick={() => (paneMenuView = 'root')}>Cancel</MenuItem>
						<div class="menu-divider" role="separator"></div>
						<MenuItem
							icon="🗑"
							danger
							describedBy="delete-confirm-note-{uid}"
							disabled={deleting || !canEdit}
							onclick={handleDelete}
						>
							{deleting ? 'Deleting…' : 'Delete item'}
						</MenuItem>
					{/if}
				</Menu>
			</div>
		</div>

		<!-- Pane tabs (PLAN-2290 Phase 4). Panels below are CSS-hidden, never
		     unmounted — see the PaneTab block in the script. -->
		<div
			class="pane-tabs"
			role="tablist"
			aria-label="Item sections"
			tabindex={-1}
			onkeydown={(e) => {
				if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return;
				const tabs = Array.from(
					(e.currentTarget as HTMLElement).querySelectorAll<HTMLElement>('[role="tab"]')
				);
				const idx = tabs.indexOf(document.activeElement as HTMLElement);
				if (idx === -1) return;
				e.preventDefault();
				const next = e.key === 'ArrowRight'
					? (idx + 1) % tabs.length
					: (idx - 1 + tabs.length) % tabs.length;
				// Automatic activation: panels are display-toggles (always
				// mounted), so activating on arrow-focus is free and keeps the
				// roving tabindex consistent (tabindex derives from activeTab).
				activeTab = PANE_TABS[next].id;
				tabs[next].focus();
			}}
		>
			{#each PANE_TABS as t (t.id)}
				<!-- pointerdown + click both activate (idempotent): pointerdown wins
				     the race against the focus-follows activation cascade — on a
				     peeking master the pointerdown-triggered re-render can swallow
				     the subsequent click on slow machines (CI caught it; same
				     same-click detach class as BUG-2281). click remains for
				     keyboard (Enter/Space). -->
				<button
					class="pane-tab"
					class:on={activeTab === t.id}
					role="tab"
					aria-label={t.id === 'history' && historyRows.length > 0
						? `${t.label}, ${historyRows.length} ${historyRows.length === 1 ? 'entry' : 'entries'}`
						: undefined}
					aria-selected={activeTab === t.id}
					aria-controls={`pane-panel-${t.id}-${uid}`}
					tabindex={activeTab === t.id ? 0 : -1}
					onpointerdown={(e) => {
						// Mouse only: touch pointerdown fires on scroll-start, and a
						// drag beginning on a tab must not switch panels.
						// Mobile has no peeking master, so the click-swallow race
						// this guards against doesn't exist there.
						if (e.pointerType === 'mouse') activeTab = t.id;
					}}
					onclick={() => (activeTab = t.id)}
				>
					{t.label}{#if t.id === 'history' && historyRows.length > 0}<span class="tab-count"
							>{historyRows.length}</span
						>{/if}
				</button>
			{/each}
		</div>

		<div class="tab-panel" class:tab-hidden={activeTab !== 'details'} role="tabpanel" id="pane-panel-details-{uid}" aria-label="Details">
		{#if codeContext}
			<div class="code-context-section">
				<h3 class="section-title">Code Context</h3>
				<div class="code-context-card">
					<div class="code-context-meta">
						<span class="code-provider">{formatFieldDisplay(codeContext.provider)}</span>
						{#if codeContext.repo}
							<span class="code-chip">{codeContext.repo}</span>
						{/if}
						{#if codeContext.branch}
							<span class="code-chip">{codeContext.branch}</span>
						{/if}
					</div>
					{#if codeContext.pull_request}
						<div class="code-pr-row">
							<a href={codeContext.pull_request.url} class="code-pr-link" target="_blank" rel="noreferrer">
								PR #{codeContext.pull_request.number}: {codeContext.pull_request.title}
							</a>
							<span class="code-pr-state">{formatFieldDisplay(codeContext.pull_request.state)}</span>
						</div>
						{#if codeContext.pull_request.updated_at}
							<div class="code-pr-updated">
								Updated {relativeTime(codeContext.pull_request.updated_at)}
							</div>
						{/if}
					{/if}
				</div>
			</div>
		{/if}

		<!-- Layout wrapper -->
		<div class="item-body layout-{layout}">
			<!-- Fields — {#key itemSlug}: structural containment (PLAN-2105 /
			     TASK-2112). The fields sidebar (FieldEditor debounces, assignment
			     selects) remounts on every item switch so a stale field
			     continuation is discarded. The SIBLING .content-panel (the collab
			     Editor) is deliberately OUTSIDE this key so it never remounts.
			     Keyed on itemSlug (URL/ref identity), not item.id, so it resets
			     the instant the ref changes. -->
			{#key itemSlug}
			<div
				class="fields-panel attachment-drop-zone"
				class:props-collapsed={!propsOpen}
				id="item-fields-{uid}"
				role="group"
				aria-label="Item properties"
				ondragover={(event) => handleAttachmentDrag(event, 'fields')}
				ondragleave={handleAttachmentLeave}
				ondrop={handleAttachmentDrop}
			>
				{#if attachmentItemId && dropZone === 'fields'}
					<span class="attachment-drop-hint">Drop to attach</span>
				{/if}
				{#if commitmentPanelMounted}
					{#key identityKey}
					{@const handedDown = identityKey}
					<ItemCommitmentPanel {wsSlug} itemSlug={requestRef} {item} {collection}
						onSnapshot={(snapshot) => {
							if (handedDown !== identityKey || !itemMatchesRef || snapshot.wsSlug !== wsSlug || snapshot.itemId !== item?.id || snapshot.itemSlug !== requestRef || snapshot.authEpoch !== authStore.identityEpoch) return;
							commitmentSnapshot = { identity: handedDown, snapshot };
						}}
						{addDateOpen}
						readOnly={!!peeking || supportView}
						onAddDateClose={() => { if (handedDown !== identityKey) return; addDateOpen = false; }}
					/>
					{/key}
				{/if}
				{#if viewport.isPhone}
					<button
						type="button"
						class="fields-header fields-toggle"
						aria-expanded={propsOpen}
						aria-controls="item-fields-{uid}"
						onclick={() => (propsOverride = !propsOpen)}
					>
						<span>Properties{#if !propsOpen}<span class="fields-more">, {hiddenRowCount} more</span>{/if}</span>
						<svg class="fields-chevron" class:open={propsOpen} width="14" height="14" viewBox="0 0 12 12" fill="none" aria-hidden="true">
							<path d="M3 4.5L6 7.5L9 4.5" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" />
						</svg>
					</button>
				{:else}
					<div class="fields-header">Properties</div>
				{/if}
				{#each schema.fields as field (field.key)}
					{#if field.computed}
						<div class="field-row" class:row-kept={field.key === keptFieldKey}>
							<span class="field-label">{field.label}</span>
							<div class="field-value">
								{#if field.type === 'number' && field.suffix === '%'}
									{@const pct = Math.min(100, Math.max(0, Number(fieldValue(field.key)) || 0))}
									{@const done = computedOverrides._progressDone}
									{@const total = computedOverrides._progressTotal}
									<div class="progress-bar">
										<div class="progress-fill" style:width="{pct}%"></div>
										<span class="progress-text">
											{#if total != null}
												{done}/{total} tasks · {pct}%
											{:else}
												{pct}%
											{/if}
										</span>
									</div>
								{:else}
									<span class="computed-value">{formatFieldDisplay(fieldValue(field.key))}</span>
								{/if}
							</div>
						</div>
					{:else}
						{@const rawFieldValue = fieldValue(field.key)}
						{@const isFieldEmpty = rawFieldValue == null
							|| rawFieldValue === ''
							|| (Array.isArray(rawFieldValue) && rawFieldValue.length === 0)}
						<div class="field-row" class:row-kept={field.key === keptFieldKey} class:print-empty={isFieldEmpty}>
							<span class="field-label">{field.label}</span>
							<div class="field-value">
								<FieldEditor
									ariaLabel={field.label}
									{field}
									value={rawFieldValue}
									onchange={(v) => updateField(field.key, v)}
									readonly={!canEdit}
									{wsSlug}
									{username}
									onOpenTarget={paneOpenTarget}
									itemId={item?.id}
								/>
							</div>
						</div>
					{/if}
				{/each}

				<!-- Tags (item.tags — spans collections, not a schema field) -->
				<div class="field-row">
					<span class="field-label">Tags</span>
					<div class="field-value">
						<TagInput
							{tags}
							suggestions={tagSuggestions}
							onchange={updateTags}
							readonly={!canEdit}
						/>
					</div>
				</div>

				<!-- Assignment: user + role -->
				{#if workspaceMembers.length > 0 || agentRoles.length > 0}
					<div class="fields-header" style="margin-top: var(--space-4)">Assignment</div>
				{/if}
				{#if workspaceMembers.length > 0}
					<div class="field-row">
						<span class="field-label">Assigned to</span>
						<div class="field-value">
							{#if canEdit}
								<select aria-label="Assigned to"
									class="assignment-select"
									value={item.assigned_user_id ?? ''}
									onchange={(e) => {
										const val = (e.target as HTMLSelectElement).value;
										updateAssignedUser(val || null);
									}}
								>
									<option value="">Unassigned</option>
									{#each workspaceMembers as member (member.user_id)}
										<option value={member.user_id}>{member.user_name}</option>
									{/each}
								</select>
							{:else}
								<!-- Read-only display (PLAN-1100 / TASK-1105). Assignment
								     mutations go through api.items.update which is
								     server-gated on edit permission. -->
								<span class="assignment-readonly">
									{#if item?.assigned_user_id}
										{workspaceMembers.find(m => m.user_id === item!.assigned_user_id)?.user_name ?? '—'}
									{:else}
										Unassigned
									{/if}
								</span>
							{/if}
						</div>
					</div>
				{/if}
				{#if agentRoles.length > 0}
					<div class="field-row">
						<span class="field-label">Role</span>
						<div class="field-value">
							{#if canEdit}
								<select aria-label="Agent role"
									class="assignment-select"
									value={item.agent_role_id ?? ''}
									onchange={(e) => {
										const val = (e.target as HTMLSelectElement).value;
										updateAgentRole(val || null);
									}}
								>
									<option value="">No role</option>
									{#each agentRoles as role (role.id)}
										<option value={role.id}>{role.icon ? role.icon + ' ' : ''}{role.name}</option>
									{/each}
								</select>
							{:else}
								<span class="assignment-readonly">
									{#if item?.agent_role_id}
										{@const r = agentRoles.find(r => r.id === item!.agent_role_id)}
										{r ? `${r.icon ? r.icon + ' ' : ''}${r.name}` : '—'}
									{:else}
										No role
									{/if}
								</span>
							{/if}
						</div>
					</div>
				{/if}
			</div>
			{/key}

			<!-- Attachment strip (PLAN-2382 / TASK-2383) — deliberately OUTSIDE
			     the {#key itemSlug} above, so it owns its own generation fence
			     for the A→B switch rather than remounting. Renders nothing when
			     the item has no attachments.
			     itemMatchesRef, not a bare `item?.id`: loadData deliberately
			     RETAINS the previous item while the new ref's request is in
			     flight, so `item.id` alone still reads A mid-switch and A's
			     tiles would linger under B. Gating on the same switch boundary
			     the collab lifecycle uses nulls the prop the instant the ref
			     changes. -->
			<!-- canDelete uses mutationsEnabled, NOT raw canEdit: a peeking master
			     is a complete read-only freeze, so it shows tiles without the
			     delete control (PLAN-2382 DR-6). itemContent feeds the
			     "still used in this item's content" confirm only — the strip's
			     contents are keyed on item_id, never on body refs (DR-1). -->
			{#snippet stripDropHint()}
				<span class="attachment-drop-hint">Drop to attach</span>
			{/snippet}
			{#if visibility.seenVisible}
			<ItemAttachmentStrip
				dropHint={attachmentItemId && dropZone === 'strip' ? stripDropHint : undefined}
				ondragover={(event) => handleAttachmentDrag(event, 'strip')}
				ondragleave={handleAttachmentLeave}
				ondrop={handleAttachmentDrop}
				bind:this={attachmentStrip}
				canInsertIntoBody={bodyEditable}
				{bodyInsert}
				{wsSlug}
				{username}
				itemId={itemMatchesRef ? item?.id : null}
				hostToken={attachmentHostToken}
				canDelete={mutationsEnabled}
				itemContent={itemMatchesRef ? item?.content : null}
				liveContent={liveEditorMarkdown}
				parentArchived={itemMatchesRef && isArchived}
			/>
			{/if}

			<!-- The unified attachment surface host is mounted at the TOP LEVEL, not
			     here — see the `AttachmentSurfaceHost` mount below the `{/if}`. It
			     replaced the separate panel host that used to sit beside the strip
			     (3c-ii T2b): one host for every open, so there is no per-channel mount
			     inside this branch anymore. -->

			<!-- Content editor — OUTSIDE the {#key itemSlug} above: the collab
			     Editor, EditorBubbleMenu, provider, collabKey and SSE stay
			     persistent across an A→B item switch (the no-{#key} perf premise). -->
			<div class="content-panel" class:body-read-mode={bodyReadMode}>
				{#if refusedDraft}
					<!-- Without edit permission nothing can be restored, so nothing
					     is said about what restoring would do (BUG-5524). -->
					<RefusedRawDraftNotice
						savedAt={refusedDraft.savedAt}
						busy={refusedDraftBusy}
						restoreBlocked={restoreBlocked}
						newer={canEdit && refusedDraft.baseSeq !== undefined && (item?.seq ?? 0) > refusedDraft.baseSeq}
						appliesChanges={draftAppliesAsPatch(refusedDraft, item?.seq ?? 0)}
						baseStale={refusedDraft.baseStale === true && (rawMode || !restoreReadsLive(refusedDraft, item?.seq ?? 0))}
						mayReplaceElsewhere={canEdit && restoreMayReplaceElsewhere(refusedDraft, item?.seq ?? 0)}
						partlyLanded={!rawMode && restoreReadsLive(refusedDraft, item?.seq ?? 0)}
						conflict={refusedDraftConflict && refusedDraftConflict.itemId === item?.id && refusedDraftConflict.savedAt === refusedDraft.savedAt && refusedDraftConflict.base === refusedDraft.baseBody
							? { base: refusedDraftConflict.base, draft: refusedDraft.markdown }
							: null}
						onrestore={restoreRefusedDraft}
						oncopy={copyRefusedDraft}
						ondismiss={discardRefusedDraft}
					/>
				{/if}
				{#if restoredDraftResult && restoredDraftResult.itemId === item?.id}
					<RestoredDraftResult diff={restoredDraftResult.diff} ondismiss={() => (restoredDraftResult = null)} />
				{/if}
				<!-- BUG-2263 invisible freeze: the Rich⇄Markdown toggle renders on
				     BOTH sides. It IS a provider-LIFECYCLE control (Markdown flushes,
				     nulls collabKey, DESTROYS the retained provider), but a click
				     activates THIS side first (pointerdown → activePane flip →
				     peeking=false) before the flip runs, so the teardown only ever
				     happens on the now-ACTIVE side — never while peeking. The onclick
				     `peeking` guards below stay as the backstop for a re-peek DURING the
				     async flush (e.g. the user clicks the other side mid-flip). -->
				<div class="editor-mode-toggle">
					<button
						class="mode-btn"
						class:active={!rawMode}
						onclick={async () => {
							// DELIBERATE exception to HT-2176 Option A (TASK-2172): the
							// Rich⇄Markdown mode flip mints/tears-down the collab provider
							// (raw mode nulls collabKey → provider.destroy). Option A lets
							// pre-pane SAVES complete, but a provider-DESTROYING mode change
							// while peeking would violate retain-alive (D2). So the toggle
							// is a NEW action blocked here + hidden while peeking; the raw/
							// collab CONTENT still flushes below — only the mode FLIP is
							// deferred to un-peek.
							if (peeking) return;
							// Flush any pending raw debounce SYNCHRONOUSLY
							// before the collab provider mints; otherwise
							// the deferred PATCH fires post-mint and gets
							// routed through the applier path.
							// Stay in raw mode if the flush failed — the
							// user retains their unsaved edits to retry
							// or copy out.
							//
							// Editor-write residue (this button writes rawMode
							// on the PERSISTENT editor subtree — NOT inside the
							// {#key}). Capture item+generation before the await:
							// flushRawIfPending's re-entrancy waiter can resolve
							// `true` AFTER a switch, and flipping rawMode then
							// would apply to the WRONG item (PLAN-2105 / TASK-2112).
							const startItemId = item?.id;
							const startGen = loadGeneration;
							const ok = await flushRawIfPending();
							// Freeze recheck (TASK-2172 / Option A): the mode toggle is a
							// NEW UI action that changes the PROVIDER lifecycle (raw⇄rich
							// mints/tears down the collab provider). It's hidden while
							// peeking, but a click landed pre-pane can resolve here after
							// peeking began — the pending raw SAVE (flushRawIfPending) is
							// allowed to complete, but the mode FLIP is blocked so the
							// frozen master's provider lifecycle isn't changed. No data
							// loss (content saved); the flip is just deferred to un-peek.
							if (startGen !== loadGeneration || item?.id !== startItemId || peeking) return;
							if (ok) {
								rawSeedMarkdown = null;
								rawBase.reset();
								rawMode = false;
							}
						}}
						title="Rich text editor"
					>Rich</button>
					<button
						class="mode-btn"
						class:active={rawMode}
						onclick={async () => {
							// DELIBERATE exception to Option A (TASK-2172): see the Rich
							// button above — switching to raw nulls collabKey and DESTROYS
							// the retained provider, which retain-alive (D2) forbids while
							// peeking. The collab CONTENT still flushes below (the pre-pane
							// save completes); only the provider-destroying mode FLIP is
							// blocked + deferred to un-peek.
							if (peeking) return;
							// Toggle rich+collab → raw. We need to
							// land the live Y.Doc state in
							// items.content BEFORE activating raw
							// mode so the raw editor (and any
							// subsequent navigation) sees the
							// current markdown. The provider stays
							// connected during the await, which means
							// a concurrent peer (e.g. same user's
							// other tab) can keep editing the Y.Doc
							// while we flush — those edits would be
							// lost from the seed if we captured md
							// once. Loop-flush until stable: re-read
							// the editor's current markdown after
							// each PATCH; if it changed, flush again.
							// Capped at 3 iterations to bound the
							// transition under aggressive concurrent
							// typing.
							// What the raw-seed decision needs (BUG-3050 U1,
							// #lib/items/rawSeed.ts): the editor as it stands after the
							// flush loop, and the last text the loop flushed.
							let liveNow: string | undefined;
							let lastFlushedOut: string | null = null;
							if (collabProvider && editorInstance && item) {
								const ws = wsSlug;
								const itemId = item.id;
								const genAtToggle = loadGeneration;
								const baseline = item.content ?? '';
								const ed = editorInstance;
								try {
									// keepalive=false on the explicit
									// toggle — the await is
									// foreground/synchronous and
									// keepalive's ~64KB body cap can
									// reject larger payloads,
									// silently leaving items.content
									// stale. Cleanup-driven flushes
									// still use keepalive=true; this
									// path doesn't need it because
									// the user clicked a button and
									// is expecting to wait.
									let md = (ed.storage as any).markdown?.getMarkdown?.();
									let lastFlushed: string | null = null;
									let aborted = false;
									for (let i = 0; i < 3; i++) {
										if (typeof md !== 'string') break;
										const result = await collabFlusher.flush(
											{ wsSlug: ws, itemId, baseline, seedMd: null },
											md,
											false,
										);
										// Fence IMMEDIATELY after the awaited flush,
										// before inspecting `result`: if the pane
										// switched items during this iteration, don't
										// show B a recovery toast, keep looping, or
										// fall through to rawMode=true for the wrong
										// item (PLAN-2105 / TASK-2112).
										// `|| peeking` (TASK-2172 / R14): peeking can begin
										// mid-loop; bail before the NEXT flush dispatch so a
										// frozen master issues no further collab PATCH.
										if (!item || item.id !== itemId || genAtToggle !== loadGeneration || peeking) return;
										if (result === 'failed' || result === 'skipped') {
											// 'failed' — PATCH errored;
											//   runCollabFlush already
											//   surfaced the toast.
											// 'skipped' — force_refresh
											//   recovery is in flight,
											//   the Y.Doc-derived md is
											//   known stale (TASK-1319); seeding
											//   raw mode from it would
											//   silently overwrite the
											//   canonical server content
											//   on the next raw save.
											// Either way, refuse to
											// enter raw mode.
											if (result === 'skipped') {
												toastStore.show(
													'Editor is recovering — try Markdown again in a moment.',
													'info',
												);
											}
											aborted = true;
											break;
										}
										// 'flushed' or 'deduped' —
										// items.content matches md.
										// Treat both as a successful
										// flush for seeding purposes.
										lastFlushed = md;
										if (result === 'deduped') break;
										const mdAfter = (ed.storage as any).markdown?.getMarkdown?.();
										if (mdAfter === md) break;
										md = mdAfter;
									}
									if (aborted) return;
									// Bail if the user navigated to a
									// different item while we were
									// awaiting flushes — applying
									// rawMode + rawSeedMarkdown to
									// the new page would be wrong.
									// The load-generation check closes BOTH the
									// mid-switch A→B gap (loaded item still A but
									// ref already B) AND the A→B→A gap the id-only
									// check missed (id matches again but a newer
									// load replaced the item) — without it B would
									// mount in rawMode seeded with A's content and
									// the new flusher would be cancelled
									// (PLAN-2105 / TASK-2112).
									if (!item || item.id !== itemId || genAtToggle !== loadGeneration) return;
									if (lastFlushed !== null) {
										// The raw editor saves its text verbatim, so it starts
										// from the storage form of the document (BUG-5418): wiki
										// links, not the editor's expanded URLs and markers. No
										// await since the last read, and the check below refuses
										// the switch unless this document is the flushed one.
										const stored = collabFlusher.snapshot({ wsSlug: ws, itemId, baseline, seedMd: null });
										if (stored === null) {
											toastStore.show('Editor is recovering — try Markdown again in a moment.', 'info');
											return;
										}
										rawSeedMarkdown = stored;
									}
									// BUG-3540: the raw text's base is this seed at the row's seq
									// now (older than the flush's at worst: a refusal over our own
									// seed then rebases silently).
									rawBase.seed(item.seq ?? 0, rawSeedMarkdown ?? item.content ?? '');
									lastFlushedOut = lastFlushed;
									const read = (ed.storage as any).markdown?.getMarkdown?.();
									liveNow = typeof read === 'string' ? read : undefined;
								} catch {
									// Fall through so RawMarkdownEditor
									// seeds from item.content — BUT still
									// bail on a switch: an exception here
									// must not let the trailing
									// collabFlusher.cancel() + rawMode=true
									// apply to a DIFFERENT item (incl.
									// A→B→A).
									if (!item || item.id !== itemId || genAtToggle !== loadGeneration) return;
								}
							}
							// Freeze recheck (TASK-2172): peeking can begin DURING the
							// awaited flush loop. Switching to rawMode nulls collabKey
							// and DESTROYS the retained provider — a retain-alive
							// violation. Bail before the mode flip; the flush already
							// landed items.content, so nothing is lost.
							if (peeking) return;
							// Cancel any pending timer-driven flush
							// scheduled by edits during the await
							// window — left armed, it would fire
							// post-rawMode and PATCH a stale rich
							// markdown over a subsequent raw save.
							collabFlusher.cancel();
							// BUG-3050 U1: the raw editor would start from a stored
							// body that is behind an open tab's edits, and its
							// saves carry no version token by design (BUG-3080
							// orders them with client_write), so the first raw
							// save would replace those edits. Refuse the switch
							// instead of seeding it.
							if (item && rawSeedDecision({ liveNow, lastFlushed: lastFlushedOut, stored: item.content ?? '', contentState: item.content_state }).refuse) {
								toastStore.show(
									isSetAside(item.content_state)
										? "Raw mode isn't available: this item has edits an editor upgrade set aside, and every raw save would be refused until they are discarded."
										: "Raw mode isn't available yet: this item has edits in an open tab that are not stored, and the raw editor would start from the older body.",
									'error'
								);
								return;
							}
							rawMode = true;
						}}
						title="Raw markdown editor"
					>Markdown</button>
				</div>
				{#if rawMode}
					{#key item.id}
						<!-- Master-freeze (TASK-2172, HT-2176 Option A): a peeking
						     master's raw editor is read-only, so NO NEW raw edit can be
						     entered. A save the user debounced BEFORE the pane opened
						     completes normally (it persists the master's own pre-pane
						     content; not suppressed). -->
						<RawMarkdownEditor content={rawSeedMarkdown ?? item.content ?? ''} onUpdate={handleRawContentUpdate} readonly={!canEdit || peeking} />
					{/key}
				{:else}
					<!--
						Key on canEdit so the Editor is reconstructed when the user
						gains/loses edit permission. BlockDragHandle (and any future
						extensions whose registration is gated on `editable`) are
						decided at construction time — without re-keying, an editor
						mounted before /me resolves would never gain the drag handle
						even after canEdit flips true.
					-->
					<!--
						Editable users mount the Editor only AFTER the Y.Doc
						is constructed by the $effect above — Editor.svelte
						decides its extension list once at onMount time
						(StarterKit history vs Collaboration), so a mount
						with `ydoc=undefined` would never gain Collaboration
						even after the prop later flips. The conditional
						gate adds at most a single sub-frame delay (the
						$effect runs in the same reactive cycle) and
						guarantees the first mount has the binding
						registered.

						View-only viewers (canEdit === false) keep mounting
						immediately under the legacy non-collab path; their
						read-only y-binding is deferred to TASK-1266.
					-->
					{#if !canEdit}
						{#if isBodyStale(item)}<StaleBodyNotice />{/if}
						{#key `${item.id}:false:${identityKey}`}
							<Editor
								content={editorContent}
								onUpdate={handleContentUpdate}
								onLocalChange={handleLocalChange}
								editable={false}
								itemId={item.id}
								hostToken={attachmentHostToken}
								onDirty={handleEditorDirty}
								onSettledUnchanged={handleEditorUnchanged}
								onEditor={(e, drain) => { editorInstance = e; drainEditorUpdate = drain; primeCanonicalSeed(); }}
								onImportInserted={handleImportInserted}
								onReadonlyLinkTap={handleBodyLinkTap}
								acceptanceVerdicts={acVerdicts}
							/>
						{/key}
					{:else if ydoc}
						<!--
							Error gate FIRST so a stuck-connecting condition surfaces
							error UI instead of a perpetual shimmer. Both branches
							that fire here imply `!hasEverSynced` (staleConnecting's
							effect only arms its timer when !hasEverSynced; offline +
							hasEverSynced is handled below). That invariant is what
							makes `retryCollabSync` safe to call: with no prior sync,
							the current Y.Doc cannot hold user edits, so tearing down
							the provider can't lose unflushed work. The offline +
							hasEverSynced case deliberately KEEPS the editor mounted
							— the corner badge (line ~1700) already signals offline,
							the existing reconnect loop in CollabProvider keeps
							trying, and any in-progress user edits remain bound to
							the live Y.Doc (TASK-1376).
						-->
						{#if (collabProvider?.state === 'offline' && !hasEverSynced) || staleConnecting}
							<ContentError
								title="Content unavailable"
								detail="Could not sync with the server. Reload the editor to try again."
								onRetry={peeking ? undefined : retryCollabSync}
							/>
						{:else if collabProvider?.state === 'connecting' && !hasEverSynced}
							<ContentSkeleton variant="inline" />
						{:else}
							<!--
								Master-freeze (TASK-2154 D2 / TASK-2172 / PLAN-2179
								DR-1 / TASK-2180): the `editable={!peeking}` freeze is
								now PURELY REACTIVE — `peeking` is NO LONGER in the
								{#key} (only item.id + forceRefreshNonce remount), so a
								freeze/un-freeze keeps the SAME editor VIEW alive: no
								teardown, no reconstruction, no orphaned in-flight action
								(strictly improves BUG-2177). BlockDragHandle — the ONLY
								construction-gated freeze surface — is now runtime
								editable-aware (Editor.svelte registers it
								unconditionally; block-drag-handle.ts chokes the handle
								+ bails every mutation dispatch on `editorView.editable`,
								flipped synchronously by Editor's editable $effect).
								Everything else the old remount cited is ALREADY reactive
								and needs no remount: attachment paste/drop/toolbar
								(editable-gated, TASK-2172), clipboard cut/paste, image
								rotate/crop, htmlBlock, slash/`[[` pickers (inert on a
								contentEditable=false view), mobile/table toolbars ({#if
								editable}), bubble/link popover (host-gated by {#if
								mutationsEnabled} below). Defaults false → editable=true,
								byte-identical for non-host callers.
							-->
							{#key `${item.id}:true:${forceRefreshNonce}:${identityKey}`}
								<Editor
									content={editorContent}
									onUpdate={handleContentUpdate}
									onLocalChange={handleLocalChange}
									editable={!peeking && !recoveryFrozen && !bodyReadMode}
									{bodyInsert}
									bodyEditable={() => bodyEditable}
									itemId={item.id}
									hostToken={attachmentHostToken}
									ydoc={ydoc}
									awareness={collabProvider?.awareness}
									collabUser={collabUserState}
									onDirty={handleEditorDirty}
									onSettledUnchanged={handleEditorUnchanged}
									onEditor={(e, drain) => { editorInstance = e; drainEditorUpdate = drain; primeCanonicalSeed(); }}
									onImportInserted={handleImportInserted}
									onReadonlyLinkTap={bodyReadMode ? handleBodyLinkTap : undefined}
									onReadonlyDoubleTap={bodyReadMode ? handleBodyDoubleTap : undefined}
									onReadonlyTapHint={bodyReadMode ? handleBodyTapHint : undefined}
									acceptanceVerdicts={acVerdicts}
								/>
							{/key}
						{/if}
					{/if}
					{#if mutationsEnabled && !bodyReadMode}
						<!-- Editor mutation UI — gated on the master-freeze predicate
						     (TASK-2172): a peeking master shows no bubble/link popover.
						     Not while the touch-device Edit button holds the body
						     read-only either (TASK-4988): a tap opens a link, it does
						     not raise the editing popover.

						     The Comment action (IDEA-2843) rides the SAME gate, though it
						     writes nothing to the document. It was briefly gated
						     peek-independently, on the theory that a peeking master can
						     comment (BUG-2263) but could not act on a selection. That case
						     does not exist: a drag-selection in a peeking master
						     re-activates it (focus-follows-editing, PLAN-2179 DR-2), so
						     there is no state where a selection exists in a frozen master.
						     Measured, not reasoned — e2e/selection-comment-peek.spec.ts.

						     Commenting also requires edit permission today, in
						     ItemTimeline's composer gate and in the server's
						     handleCreateComment (requireEditPermission), so this gate is
						     not narrower than the composer's either. -->
						<EditorBubbleMenu
							editor={editorInstance}
							{wsSlug}
							collections={allCollections}
							onItemCreated={(item, ws, epoch) => localIndex.upsert(ws, item, epoch)}
							onComment={(markdown) => timelineRef?.quoteIntoComposer(markdown) ?? false}
						/>
						<EditorLinkPopover
							editor={editorInstance}
							onOpenTarget={paneOpenTarget}
							{wsSlug}
							collectionPrefixes={collectionPrefixMap}
						/>
					{/if}
				{/if}
			</div>
		</div>

		<!-- Comments, under the content (IDEA-2843 / GitHub #1228). They were
		     reachable only through the Activity tab, which was a
		     regression: reviewing an agent-written doc means many small
		     comments, and every one cost a trip away from the passage being
		     commented on. TASK-2294's own spec had an activity preview on this
		     panel; it never shipped, and this is that half.

		     This is THE mounted ItemTimeline — the single owner of the fetch,
		     the SSE subscription, pagination and every mutation. The Activity
		     and Versions panels render the same feed from `timelineFeed`.

		     {#key itemSlug}: structural containment (PLAN-2105 / TASK-2112),
		     the same remount the timeline had inside the panel block below —
		     it cancels in-flight loads and resets the composer on an item
		     switch. Moving out of that block without bringing the key would
		     have dropped the guard silently. It wraps ONLY the timeline: the
		     collab editor above must never be keyed.

		     COMMENTS/REACTIONS are per-item / per-user REST entities,
		     side-independent, so they are NOT frozen while peeking (BUG-2263) —
		     composer + controls stay live on the passive side. -->
		{#key itemSlug}
			<!-- ITEM IDENTITY PROPS ARE GATED ON itemMatchesRef.
			     During an A→B navigation `item` still holds A while loadData
			     fetches B, so itemId/collectionId would describe A while itemSlug
			     describes B — and an attachment dropped in the composer during
			     that window is associated with the WRONG item. Honest inputs
			     rather than a new gate: with no itemId/collectionId,
			     ItemTimeline's canEdit derives false and the composer hides until
			     the identities agree.

			     Pre-existing wiring, identical on main — the EXPOSURE is what
			     changed. The composer used to sit behind the Activity tab, and
			     tabs reset to Details on an item switch, so reaching it inside
			     the load window took a deliberate click. It is now on the tab you
			     land on. -->
			<div id="item-comments" class="timeline-section">
				<!-- Behind visibility.seenVisible (BUG-3192 Unit B): a tab loaded HIDDEN
				     issues these reads when first shown, not at load. One-way, so this
				     never unmounts anything (PLAN-2290's rule stands). -->
				{#if visibility.seenVisible}
				{#key identityKey}
				{@const handedDown = identityKey}
				<ItemTimeline
					bind:this={timelineRef}
					{wsSlug}
					{username}
					itemSlug={requestRef}
					currentContent={item.content ?? ''}
					currentContentStale={isBodyStale(item)}
					items={localIndex.getAll(wsSlug)}
					onRestore={(updated) => { if (handedDown !== identityKey) return; handleVersionRestore(updated); }}
					flushBeforeRestore={flushCollabBeforeRestore}
					itemId={itemMatchesRef ? item.id : undefined}
					hostToken={attachmentHostToken}
					collectionId={itemMatchesRef ? item.collection_id : undefined}
					frozen={false}
					restoreFrozen={peeking || !canEdit /* TASK-2205: viewers; and archived items, whose version restore the server answers 404 (ResolveItem excludes them) */}
					parentArchived={itemMatchesRef && isArchived}
					visibleKinds={[...COMMENT_KINDS]}
					fetchKinds={COMMENT_KINDS}
					title="Comments"
					emptyLabel="No comments yet."
				/>
				<!-- The History tab's feed (PLAN-2348 U3): renders nothing here;
				     HistoryView renders `timelineFeed` in the History panel. Mounted
				     beside the comments instance so it shares its visibility gate and
				     identity key. -->
				<ItemTimeline
					headless
					bind:feed={timelineFeed}
					{wsSlug}
					{username}
					itemSlug={requestRef}
					itemId={itemMatchesRef ? item.id : undefined}
					currentContent={item.content ?? ''}
					fetchKinds={HISTORY_KINDS}
				/>
				{/key}
				{/if}
			</div>
		{/key}
		</div><!-- /tab-panel Details -->

		<!-- {#key itemSlug}: structural containment (PLAN-2105 / TASK-2112).
		     Remounts the item-scoped data panels below (relationships, add-link
		     form, ChildItems, BacklinksPanel, ItemTimeline incl. its comment
		     composer + version cards) on every item switch, structurally
		     cancelling their in-flight async loads/continuations. Keyed on
		     itemSlug (URL/ref identity) so they reset — showing loading/empty —
		     the instant the ref changes, before B's data resolves. -->
		{#key itemSlug}
		<!-- Capture the item identity at THIS render (frozen for this {#key}
		     instance) so the PARENT-side guards on ChildItems.onChildrenChange
		     and BacklinksPanel.onCountChange below drop a callback that a
		     destroyed A-instance's in-flight load fires after the pane switched
		     to B — the child's OWN prop check can't catch it (its prop is frozen
		     at A). PLAN-2105 / TASK-2112. -->
		{@const keyedSlug = itemSlug}
		<div class="tab-panel" class:tab-hidden={activeTab !== 'relationships'} role="tabpanel" id="pane-panel-relationships-{uid}" aria-label="Relationships">
		{#if relationshipGroups.length > 0}
			<div class="relationships-section">
				<h3 class="section-title">Relationships</h3>
				<div class="relationship-groups">
					{#each relationshipGroups as group (group.label)}
						<div class="relationship-group">
							<h4 class="relationship-group-title">{group.label}</h4>
							{#if group.closureSummary}
								<p class="closure-inline-summary">✓ {group.closureSummary}</p>
							{/if}
							<div class="links-list">
								{#each group.entries as entry (entry.key)}
									<div class="link-row" class:tone-blocks={group.tone === 'blocks'} class:tone-wiki={group.tone === 'wiki'} class:tone-lineage={group.tone === 'lineage'}>
										{#if entry.href}
											<a href={entry.href} class="link-target" onclick={(e) => handleRelationshipClick(e, entry)}>{entry.label}</a>
										{:else}
											<span class="link-target">{entry.label}</span>
										{/if}
										<span class="link-row-actions">
											{#if entry.status}
												<span class="link-status">{formatFieldDisplay(entry.status)}</span>
											{/if}
											{#if entry.linkId && canEdit}
												<button class="link-delete-btn" title="Remove relationship" aria-label="Remove relationship" onclick={() => handleDeleteLink(entry.linkId)}>×</button>
											{/if}
										</span>
									</div>
								{/each}
							</div>
						</div>
					{/each}
				</div>
			</div>
		{/if}

		{#if item && itemMatchesRef && visibility.seenVisible}
			<ItemCommitmentLinks {wsSlug} {username} itemSlug={requestRef} itemId={item.id} snapshot={commitmentSnapshot?.identity === identityKey ? commitmentSnapshot.snapshot : null} onOpenTarget={paneOpenTarget} />
		{/if}

		<!-- Add Relationship — a source-item-scoped REST link create, side-independent,
		     so it stays available on the peeking side too (BUG-2263). Permission-gated
		     on canEdit; the add-link box is dismissed by the peek-begin transition when
		     this side goes passive. -->
		{#if item && canEdit}
			<div class="add-relationship-section">
				{#if !showAddLink}
					<button class="add-relationship-btn" onclick={() => { showAddLink = true; }}>
						+ Add relationship
					</button>
				{:else}
					<div class="add-link-form">
						<div class="add-link-header">
							<h4>Add Relationship</h4>
							<button class="add-link-close" aria-label="Close" onclick={() => { showAddLink = false; }}>×</button>
						</div>
						<div class="add-link-controls">
							<select aria-label="Link type" aria-describedby="add-link-reads" bind:value={addLinkType} class="add-link-type-select">
								{#each LINK_DIRECTIONS as d (d.value)}
									<option value={d.value}>{d.label}</option>
								{/each}
							</select>
							<div class="add-link-picker">
								<!-- Unscoped: a relationship can target any collection. A
								     relation FIELD passes `collection` here instead.
								     `source="server"` keeps this box on `/search`, whose FTS
								     also matches item BODY CONTENT — how you find the item
								     you remember a phrase from rather than one you can name.
								     The local index strips `content`, so it can never answer
								     that; a relation field wants the index's model instead
								     and takes the default. -->
								<ItemPicker
									{wsSlug}
									excludeIds={addLinkExcludeIds}
									source="server"
									label="Search items to link"
									autofocus
									onselect={handleCreateLink}
									oncancel={() => { showAddLink = false; }}
								/>
							</div>
						</div>
						<!-- Which way the link points (TASK-2217). -->
						<p class="add-link-reads" id="add-link-reads">{linkSentence(addLinkDirection, formatItemRef(item) ?? 'This item')}</p>
					</div>
				{/if}
			</div>
		{/if}

		<!-- Child Items: always mounted so SSE subscriptions stay active even when starting with 0 children -->
		<!-- Wrapper carries the #item-children scroll target for the "🌳 N/M"
		     action-bar jump badge (IDEA-2133); scroll-margin-top clears the
		     sticky page/pane header. Plain wrapper — does not affect the
		     always-mounted SSE guarantee below. -->
		{#if item && visibility.seenVisible}
			<div id="item-children" class="children-anchor">
				<!-- ChildItems takes the REAL `canEdit` and is NOT frozen while peeking
				     (BUG-2263): add-child (create/link) and reorder are side-independent
				     REST ops, so they stay live on the peeking side. `frozen={false}`
				     also stops the dndzone from re-initing on activePane flips — removing
				     a source of drill-click swallowing. -->
				{#key identityKey}
				{@const handedDown = identityKey}
				<ChildItems {wsSlug} {username} itemSlug={requestRef} itemId={item.id} parentFields={fields} onChildrenChange={(children) => { if (keyedSlug !== itemSlug || handedDown !== identityKey) return; handleChildrenChange(children); }} {canEdit} frozen={false} selfDirty={localDirty} selfLastSaveTime={localLastSaveTime} onOpenTarget={paneOpenTarget} progress={computedOverrides._progressTotal !== undefined ? { done: computedOverrides._progressDone, total: computedOverrides._progressTotal, percentage: computedOverrides.progress } : undefined} />
				{/key}
			</div>
		{/if}

		<!--
			Mentioned-in panel (PLAN-1593 / TASK-1596). Placed between
			child items and the timeline so the reading order matches the
			page's narrative arc: this item, its decomposition (children),
			what references it (backlinks), then the activity stream. The
			panel collapses entirely when there are zero backlinks — no
			empty header, no whitespace waste — and notifies the badge via
			the count callback. Anchor id is referenced by the "📎 N"
			action button's smooth scroll.
		-->
		{#if item && visibility.seenVisible}
			<div id="item-backlinks">
				{#key identityKey}
				{@const handedDown = identityKey}
				<BacklinksPanel
					{wsSlug}
					{username}
					itemSlug={requestRef}
					itemId={item.id}
					onCountChange={(n) => { if (keyedSlug !== itemSlug || handedDown !== identityKey) return; backlinksCount = n; }}
				/>
				{/key}
			</div>
			<!--
				Referenced-by panel (PLAN-2857 U5). Sits beside the
				mentioned-in panel rather than inside it: a `[[wiki-link]]` in
				prose and a typed `relation` FIELD value are different
				relationships, and merging them would produce a list where
				half the entries have a snippet and half have a field name.
				Its own count is the VIEWER'S count, not the true one.
			-->
			<div id="item-relation-backlinks">
				<RelationBacklinksPanel
					{wsSlug}
					{username}
					itemSlug={requestRef}
					itemId={item.id}
				/>
			</div>
		{/if}
		</div><!-- /tab-panel Relationships -->

		<!-- History — a SECOND VIEW of the one feed (IDEA-2843, PLAN-2348 U3).
		     The owning <ItemTimeline> lives under the content on Details; this
		     renders the same entries grouped into events (`historyRows`), so
		     there is still exactly one subscription and one composer. Comments
		     are not here: they render on Details.

		     VERSION RESTORE stays frozen while peeking: it REST-writes this
		     item's `items.content` directly (not via the Y.Doc applier), so on
		     a peeking side whose Y.Doc is retained-alive a later collab flush
		     could overwrite it — a same-item collision (BUG-2263).

		     `note` / `decision` are in HISTORY_KINDS. That list is the ONLY gate
		     on them: omitting them renders them nowhere, which is exactly how
		     the feature shipped invisible the first time (BUG-2301). -->
		<div
			class="tab-panel"
			class:tab-hidden={activeTab !== 'history'}
			role="tabpanel"
			id="pane-panel-history-{uid}"
			aria-label="History"
		>
		<div id="item-timeline" class="timeline-section">
			{#if timelineFeed}
				<!-- Loading and error are the owner's states, mirrored so this view
				     does not render a FAILED load as an empty history — "nothing
				     happened yet" and "the server did not answer" look identical
				     otherwise, and only one of them is the reader's problem. -->
				{#if timelineFeed.loading && timelineFeed.entries.length === 0}
					<div class="feed-loading">Loading history...</div>
				{/if}
				{#if timelineFeed.error}
					<div class="feed-error">{timelineFeed.error}</div>
				{/if}
				{#key identityKey}
				{@const handedDown = identityKey}
				<HistoryView
					rows={historyRows}
					itemNoun={itemNoun(collection?.name)}
					showEmpty={historyRows.length === 0 &&
						!timelineFeed.loading &&
						!timelineFeed.error &&
						!timelineFeed.hasMore}
					{wsSlug}
					itemSlug={requestRef}
					currentContent={item.content ?? ''}
					currentContentStale={isBodyStale(item)}
					changeContext={timelineChangeContext}
					onRestore={(updated) => { if (handedDown !== identityKey) return; handleVersionRestore(updated); }}
					flushBeforeRestore={flushCollabBeforeRestore}
					restoreFrozen={peeking || !canEdit}
				/>
				{/key}
				<!-- Pagination belongs to the ONE feed, so this asks the OWNER for
				     the next page. Without it this tab could show older entries
				     only by visiting Details and paging there. -->
				{#if timelineFeed.hasMore}
					<button
						class="load-more-btn"
						type="button"
						disabled={timelineFeed.loadingMore}
						onclick={() => timelineFeed?.loadMore(HISTORY_KINDS)}
					>
						{timelineFeed.loadingMore ? 'Loading...' : 'Load more'}
					</button>
				{/if}
			{/if}
		</div>
		</div><!-- /tab-panel History -->
		{/key}

	</div>

	{#if item}
		<!--
			Cross-workspace copy / move dialog (PLAN-2373 / TASK-2355).

			{#key itemSlug}: this pane is persistent (no {#key} of its own), so
			remount the dialog on an item switch — its destination selection,
			entered override values and preview all belong to ONE source item.
			Note the dialog itself is NOT wrapped in {#if open}: Modal is always
			mounted and driven by its `open` prop (its consumer contract).
		-->
		{#key itemSlug}
			{#key identityKey}
			{@const handedDown = identityKey}
			<CopyItemDialog
				open={copyDialogOpen}
				onclose={closeCopyDialog}
				sourceWsSlug={wsSlug}
				sourceCollectionSlug={effectiveCollSlug}
				{item}
				sourceRef={formatItemRef(item) || item.slug}
				sourceUnavailable={isArchived}
				flushContent={flushContentBeforeCopy}
				initialCollection={copyDialogInitialCollection}
				sourceSchemaFields={schema.fields}
				onmove={(targetSlug, fieldOverrides) =>
					handedDown !== identityKey
						? Promise.resolve({ status: 'cancelled' as const })
						: handleMove(targetSlug, fieldOverrides)}
				oncopied={(result) => { if (handedDown !== identityKey) return; void handleCopied(result); }}
			/>
			{/key}
		{/key}
	{/if}

	{#if canPush && item}
		<!--
			Push-to-agent composer (PLAN-2558 S3).

			{#key itemSlug}: same reasoning as the copy dialog above — this pane is
			persistent, and the composed message belongs to ONE item. Remounting on
			switch also drops the presence poll's interval with the old instance.
			Not wrapped in {#if open}: Modal's consumer contract.
		-->
		{#key itemSlug}
			<PushToAgentDialog
				open={pushDialogOpen}
				onclose={closePushDialog}
				{wsSlug}
				itemId={item.id}
				itemRef={formatItemRef(item) || item.slug}
				itemTitle={item.title}
			/>
		{/key}
	{/if}

	<!-- Owner-gated block wrapping a STATEFUL dialog: an unmount here destroys
	     whatever the user has typed into it, and the returning true cannot
	     restore it. What keeps that from happening is a guarantee in the STORE,
	     not anything local — `membershipKnown` never drops to false for a
	     workspace the session has already answered, so a REPEAT resolution leaves
	     `isOwner` alone. Before TASK-2988 it did not, and this block unmounted
	     mid-edit; the reachable route is `recoverIfMissing`, which the workspace
	     layout calls on every sync result and which re-resolves whenever `current`
	     names a different workspace — as it does after a create. These four gates
	     are the consumers relying on that guarantee; if it ever moves, they are
	     what to re-check. -->
	{#if isOwner && item}
		<!-- {#key itemSlug}: remount the item-scoped share dialog on switch. -->
		{#key itemSlug}
			<ShareDialog
				{wsSlug}
				type="item"
				targetSlug={item.id}
				targetName={formatItemRef(item) || item.title}
				bind:open={shareDialogOpen}
			/>
		{/key}
	{/if}

	{#if showGraph && item && graphFocusRef}
		<!-- Per-item dependency graph drawer (PLAN-1780 / TASK-1784). -->
		<div
			class="graph-drawer-backdrop"
			role="button"
			tabindex="-1"
			aria-label="Close dependency graph"
			onclick={closeGraph}
			onkeydown={(e) => {
				if (e.key === 'Enter' || e.key === ' ') closeGraph();
			}}
		></div>
		<aside class="graph-drawer" aria-label="Dependency graph">
			<header class="graph-drawer-header">
				<span class="graph-drawer-title">🕸 {graphFocusRef} — dependency graph</span>
				<button class="action-btn" onclick={closeGraph}>Close ✕</button>
			</header>
			<div class="graph-drawer-body">
				{#if graphLoadError}
					<div class="graph-drawer-state">
						<p>Couldn’t load the graph view.</p>
						<button class="action-btn" onclick={retryGraphLoad}>Retry</button>
					</div>
				{:else if ItemGraphComp}
					{@const Graph = ItemGraphComp}
					<Graph workspace={wsSlug} focusRef={graphFocusRef} itemHref={graphItemHref} onOpenTarget={paneOpenTarget} />
				{:else}
					<div class="graph-drawer-state">Loading graph…</div>
				{/if}
			</div>
		</aside>
	{/if}

	<!-- Owner-gated block wrapping a STATEFUL dialog: an unmount here destroys
	     whatever the user has typed into it, and the returning true cannot
	     restore it. What keeps that from happening is a guarantee in the STORE,
	     not anything local — `membershipKnown` never drops to false for a
	     workspace the session has already answered, so a REPEAT resolution leaves
	     `isOwner` alone. Before TASK-2988 it did not, and this block unmounted
	     mid-edit; the reachable route is `recoverIfMissing`, which the workspace
	     layout calls on every sync result and which re-resolves whenever `current`
	     names a different workspace — as it does after a create. These four gates
	     are the consumers relying on that guarantee; if it ever moves, they are
	     what to re-check. -->
	{#if isOwner && collection}
		<!-- {#key itemSlug}: remount the owner collection-editor modal on item
		     switch (it's closed on switch anyway; keeps its async loads scoped
		     and its OWN in-progress edits from leaking across items). The
		     onupdated fence below does NOT depend on this remount for
		     correctness — a stale instance's in-flight save keeps running
		     after this block is torn down regardless, same as any other JS
		     promise; the fence works off `editedCollectionSlug`, which
		     EditCollectionModal echoes back rather than us trying to freeze
		     anything on this side (see its Props.onupdated doc comment: a
		     template-side {@const}/closure "snapshot" doesn't actually
		     freeze in Svelte 5 — BUG-2129 — when the block is NOT remounted;
		     the `handedDown` identity gate below freezes because its own
		     {#key identityKey} remounts on the change it guards, BUG-3084). -->
		{#key itemSlug}
		{#key identityKey}
		{@const handedDown = identityKey}
		<EditCollectionModal
			bind:open={editCollectionOpen}
			{collection}
			{wsSlug}
			initialSection={editCollectionSection}
			onupdated={(updated, editedCollectionId, editedCollectionSlug, editedWsSlug) => {
				// This callback can fire long after this ItemDetail instance
				// (and everything it's part of — the pane, the whole page)
				// was torn down — e.g. the user closed the pane, or
				// navigated away entirely, before a pending save resolved.
				// The closure still runs (JS doesn't cancel promises on
				// unmount), so without this guard a dead instance's stale
				// props could still call goto()/collectionStore writes,
				// visibly affecting whatever the user has since navigated
				// to.
				if (destroyed) return;
				if (handedDown !== identityKey) return;
				if (!editedCollectionId || !editedCollectionSlug || !editedWsSlug) return;
				// Collection slugs are workspace-scoped (two workspaces can
				// both have a "docs" collection) — guard against a reused
				// instance (workspace switched without a remount) matching
				// on slug alone.
				if (wsSlug !== editedWsSlug) return;
				// Keep the scope's collections list (on a workspace route the
				// global one: sidebar, pickers, etc.) fresh regardless of
				// whether this pane/item is even affected.
				void scope.reloadCollections(wsSlug);

				// Fence (BUG-2129): only act further if the CURRENT ROUTE is
				// still showing the collection this save/archive targeted.
				// Compared against `collSlug` — a plain reactive prop
				// derived straight from the route params — rather than
				// `item`/`collection` (this component's OWN loaded state).
				// item/collection lag behind an in-flight loadData() call
				// (item can still hold the PREVIOUS item's data for a beat
				// after a route change), so comparing against them risks a
				// mixed stale/fresh read: pass the check on stale data,
				// then build a navigation URL from the ALREADY-updated
				// collSlug/itemSlug and hijack to a mismatched URL.
				// collSlug has no such lag — it updates synchronously with
				// the route — so this fence is correct regardless of
				// whether loadData() has caught up yet, with no separate
				// itemMatchesRef gate needed:
				//   - still on the original item: collSlug trivially
				//     matches (unchanged since the modal opened).
				//   - superseded, SAME collection (embedded pane switch —
				//     collSlug is fixed per pane/page, so it's unchanged):
				//     matches — apply the full handling below (previously
				//     dropped outright, leaving stale fields — the literal
				//     BUG-2129 gap — and any pending rename/archive
				//     unhandled).
				//   - superseded, DIFFERENT collection (full-page
				//     cross-collection navigation — collSlug updates the
				//     instant the route changes): no match — a completed
				//     edit for an abandoned collection must not touch
				//     whatever the user has already navigated to.
				//
				// KNOWN LIMITATION (documented, not fixed here — deferred to
				// PLAN-2154 Phase 1's TASK-2167 fence sweep): an embedded
				// pane can be driven by a hand-crafted `?item=REF` whose
				// item lives in a DIFFERENT collection than the host page's
				// `collSlug` (loadData()'s cross-collection `?item=` safety
				// refetch above handles this for rendering). Editing THAT
				// item's real collection through this modal won't match
				// `collSlug` and so won't trigger a reload here — a
				// pre-existing edge case this fix doesn't regress against
				// (the prior fence was dead code and refreshed
				// unconditionally for ANY collection edit, relevant or
				// not) but also doesn't newly solve.
				if (collSlug !== editedCollectionSlug) return;
				if (!updated) {
					// Archive case — the collection is gone. Navigate away
					// from this now-invalid item route rather than leaving
					// the user with stale state that would hit deleted
					// resources. Route-away is parameterized (PLAN-2105 /
					// TASK-2112): an embedded pane closes in place (the
					// collection page reconciles the archive itself)
					// instead of hard-navigating the whole page; full-page
					// returns to the workspace root.
					if (embedded) {
						handleGone();
					} else {
						void goto(`/${username}/${wsSlug}`);
					}
					return;
				}
				// Bump the unified fence so an in-flight stale load/refresh can't
				// revert this fresh edit-modal write. adoptCollection adds
				// the live-item semantic veto on top (BUG-2602).
				adoptCollection(updated, ++collectionGen);
				// If the owner renamed the collection, its slug may have
				// changed. The current `/[collection]/[slug]` URL still
				// points at the old slug and subsequent loadData() calls
				// (which fetch by collSlug) would 404. Navigate to the new
				// slug while preserving the item slug — routed through
				// handleNavigateAway (PLAN-2105 / TASK-2112) so an embedded
				// pane re-targets its host collection page (keeping the
				// pane open via `?item=`) instead of hard-navigating to the
				// full-page item route. The destination triggers a fresh
				// loadData() on arrival, so no explicit refresh here. Reads
				// `itemSlug` live (always current, whether or not
				// loadData() has caught up) — correct for both the
				// still-current and superseded-same-collection cases.
				if (updated.slug !== collSlug && itemSlug) {
					handleNavigateAway(
						embedded
							? `/${username}/${wsSlug}/${updated.slug}?item=${encodeURIComponent(itemSlug)}`
							: `/${username}/${wsSlug}/${updated.slug}/${itemSlug}`,
					);
					return;
				}
				// Non-navigating update: schema or field mappings may have
				// changed (rename / migration), so reload the item so
				// fields reflect the new shape. Without this, a subsequent
				// updateField() would write stale fields JSON back and
				// clobber migrated values. Always safe to call even if
				// another load is already in flight — loadData() is
				// idempotent and gen-fenced against any in-flight load, so
				// this can only supersede it with fresher data, never
				// regress correctness.
				void loadData();
			}}
			onclose={() => {
				// Archive calls onupdated THEN onclose after its await; the second
				// must refuse too, or the previous identity's modal closes the new
				// one (BUG-3084).
				if (handedDown !== identityKey) return;
				editCollectionOpen = false;
				editCollectionSection = undefined;
			}}
		/>
		{/key}
		{/key}
	{/if}
{/if}

<!-- THE ONE attachment surface host (PLAN-2392 phase 3c-ii / TASK-2488, the
     atomic cutover; the legacy-channel bridge retired in TASK-2490). It replaces
     the two hosts that used to live here — the options panel host (beside the
     strip) and the image viewer host — with a single `AttachmentSurfaceHost` that
     opens ANY attachment (image, file, unresolved) on the grown `Lightbox`. Every
     producer emits on the one surface channel; the host consumes only that. One
     token per HOST, threaded to `Lightbox` for the delete-warning + permission
     exactly as before.

     TOP LEVEL, not inside the `{:else if item && collection}` branch, and that
     placement is the whole lifecycle rule: every `loadData()` sets
     `loading = true`, which swaps that subtree for the skeleton — a surface
     mounted in there would be destroyed by a background refresh that changed
     nothing the user can see. Out here it survives and closes on exactly one
     thing: a resource switch (`itemId` change or `resourceGen` advance).

     Prop set. `itemId` is gated on `itemMatchesRef` (the TASK-2112 switch
     boundary) so a mid-switch host addresses nothing; `resourceGen` (from the
     retired viewer host) advances only on a real loaded-item resource change,
     never on `loadGeneration`; `parentArchived` (from the retired panel host,
     DR-14) closes the surface on archive and revalidates on restore. The host no
     longer takes a `wsSlug` — the surface channel captures its own workspace at
     emit. -->
<AttachmentSurfaceHost
	{bodyInsert}
	itemId={itemMatchesRef ? item?.id : null}
	hostToken={attachmentHostToken}
	resourceGen={viewerResource.current}
	{mutationsEnabled}
	{bodyEditable}
	getItemContent={itemPersistedMarkdown}
	getLiveContent={liveEditorMarkdown}
	parentArchived={itemMatchesRef && isArchived}
/>

{#if showFab}
	<button
		type="button"
		class="body-edit-fab"
		class:shake={fabShake.active}
		data-body-edit-fab
		aria-label={bodyReadMode ? 'Edit' : 'Done'}
		style:top={fabTop}
		style:bottom={fabTop ? 'auto' : null}
		onclick={onFabClick}
		onanimationend={() => fabShake.clear()}
	>
		{#if bodyReadMode}
			<svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
				<path d="M17 3a2.85 2.83 0 1 1 4 4L7.5 20.5 2 22l1.5-5.5Z"></path>
			</svg>
		{:else}
			<svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
				<polyline points="20 6 9 17 4 12"></polyline>
			</svg>
		{/if}
	</button>
{/if}

<style>
	.center-message {
		display: flex;
		align-items: center;
		justify-content: center;
		height: 50vh;
		color: var(--text-muted);
	}

	/* ── Pane tabs (PLAN-2290 Phase 4) ────────────────────────────────── */
	.pane-tabs {
		display: flex;
		gap: 2px;
		border-bottom: 1px solid var(--border-subtle);
		margin: var(--space-4) 0 var(--space-4);
	}

	.pane-tab {
		padding: 7px 11px 9px;
		font-size: 0.92em;
		font-weight: 550;
		color: var(--text-muted);
		background: none;
		border: none;
		border-bottom: 2px solid transparent;
		margin-bottom: -1px;
		border-radius: var(--radius-sm) var(--radius-sm) 0 0;
		cursor: pointer;
	}

	.pane-tab:hover {
		color: var(--text-secondary);
		background: var(--bg-hover);
	}

	.pane-tab.on {
		color: var(--text-primary);
		border-bottom-color: var(--accent-primary, var(--accent-blue));
	}

	.tab-count {
		margin-left: 0.4em;
		font-size: 0.85em;
		font-weight: 500;
		color: var(--text-muted);
	}

	/* Hidden tab panels stay MOUNTED (collab editor, SSE feeds, backlink
	   counts — see the PaneTab script block). display:none only. */
	.tab-hidden {
		display: none;
	}

	/* Print renders the full document: every panel visible, no tab chrome. */
	@media print {
		.tab-hidden {
			display: block !important;
		}
		.pane-tabs {
			display: none !important;
		}
	}

	.item-page {
		max-width: var(--content-max-width);
		margin: 0 auto;
		padding: var(--space-6) var(--space-6) var(--space-10);
	}
	.item-page.has-body-edit-fab {
		padding-bottom: calc(var(--space-10) + 88px);
	}

	.sticky-header {
		position: sticky;
		top: 0;
		z-index: 10;
		background: var(--bg-primary);
		margin: 0 calc(-1 * var(--space-6));
		padding: var(--space-2) var(--space-6);
		border-bottom: 1px solid transparent;
		transition: border-color 0.15s ease;
	}

	/* IDEA-2133: the "🌳 N/M" action-bar badge scrolls here. Offset the
	   scroll target so the Children heading lands clear of the sticky
	   page/pane header (both docked at top: 0) instead of underneath it. */
	.children-anchor {
		scroll-margin-top: calc(var(--space-10) + var(--space-2));
	}
	/*
		Historical note (TASK-1124): there used to be a `@media (max-width:
		768px) { .sticky-header { top: 45px; } }` rule here that pushed the
		breadcrumb 45px below the top of its scroll container — to clear the
		old slim `.mobile-header` (hamburger + switcher) that lived inside
		.main-content on mobile. After the IDEA-1121 mobile chrome
		consolidation, that header no longer exists; the topbar is now
		`position: fixed` outside .main-content and .app-layout pads itself
		by --topbar-height on mobile, so the breadcrumb's scroll container
		already starts below the topbar. `top: 0` is correct on both
		surfaces now — the override is removed to close the gap that the
		stale 45px offset was producing.
	*/

	/* Pane chrome (PLAN-2105 / TASK-2113) — embedded-only header docked at
	   the top of the split pane, replacing the full-page breadcrumb.

	   Sticky (IDEA-2134): the header stays pinned to the top of the pane's
	   scroll container (`.item-pane`) so the item ref + expand / popout /
	   close controls remain visible while the body scrolls. The negative side
	   margins bleed the opaque background out over `.item-page`'s horizontal
	   padding so scrolling content is covered edge-to-edge, mirroring the
	   full-page `.sticky-header` pattern above. */
	.pane-header {
		position: sticky;
		top: 0;
		z-index: 10;
		background: var(--bg-primary);
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-3);
		margin: 0 calc(-1 * var(--space-6)) var(--space-3);
		padding: var(--space-2) var(--space-6);
	}
	/* Loading / error variant: only the close button, right-aligned. Renders
	   OUTSIDE the padded `.item-page` wrapper, so it drops the negative bleed
	   and keeps its own edge padding — but stays sticky so the close control
	   survives a tall loading skeleton. */
	.pane-header--minimal {
		justify-content: flex-end;
		margin: 0;
		padding: var(--space-4) var(--space-4) 0;
	}
	.pane-header-ref {
		display: flex;
		align-items: center;
		gap: var(--space-1);
		min-width: 0;
	}
	.pane-header-ref-text {
		font-size: 0.85em;
		font-weight: 600;
		color: var(--text-secondary);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.pane-header-actions {
		display: flex;
		align-items: center;
		gap: var(--space-1);
		flex-shrink: 0;
	}
	.pane-header-btn {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 28px;
		height: 28px;
		padding: 0;
		border-radius: var(--radius-sm);
		border: 1px solid transparent;
		background: transparent;
		color: var(--text-secondary);
		font-size: 0.95rem;
		line-height: 1;
		cursor: pointer;
		text-decoration: none;
		transition: background 0.12s, color 0.12s;
	}
	.pane-header-btn:hover {
		background: var(--bg-hover);
		color: var(--text-primary);
	}
	/* Back chevron (PLAN-2154 / TASK-2164) — sits inside `.pane-header-ref`
	   alongside the ref label, so it needs a touch more breathing room than
	   the trailing action icons, and the glyph itself renders small at the
	   shared 0.95rem size. */
	.pane-back-btn {
		flex-shrink: 0;
		font-size: 1.25rem;
	}

	/* Breadcrumb */
	.breadcrumb {
		display: flex;
		align-items: center;
		gap: var(--space-1);
		font-size: 0.85em;
		color: var(--text-muted);
		margin-bottom: 0;
	}
	.breadcrumb a {
		color: var(--text-secondary);
		text-decoration: none;
	}
	@media (max-width: 768px) {
		.sticky-header .breadcrumb a, .sticky-header .breadcrumb .current {
			min-width: 0;
			overflow: hidden;
			text-overflow: ellipsis;
			white-space: nowrap;
		}
	}
	.breadcrumb a:hover {
		color: var(--accent-blue);
		text-decoration: underline;
	}
	.sep { color: var(--text-muted); }
	.current { color: var(--text-primary); }

	/* Pane breadcrumb (PLAN-2154 / TASK-2165) — reuses `.breadcrumb`'s look
	   but sits below the (already sticky) `.pane-header` as a plain block,
	   not sticky itself: it's a single parent hop, short enough that it
	   doesn't need to stay pinned while the body scrolls, and staying
	   non-sticky avoids stacking two opaque sticky bars at the top of a
	   narrow pane. */
	.pane-breadcrumb {
		flex-wrap: wrap;
		margin: 0 0 var(--space-3);
	}
	.copy-ref-btn {
		position: relative;
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 24px;
		height: 24px;
		padding: 0;
		margin-left: 2px;
		background: none;
		border: none;
		border-radius: var(--radius-sm);
		color: var(--text-muted);
		cursor: pointer;
		transition: color 0.15s ease, background 0.15s ease;
	}
	.copy-ref-btn:hover {
		color: var(--text-primary);
		background: var(--bg-tertiary);
	}
	.copied-tooltip {
		position: absolute;
		top: 100%;
		left: 50%;
		transform: translateX(-50%);
		margin-top: 4px;
		padding: 2px 8px;
		font-size: 0.75em;
		font-family: var(--font-sans);
		color: var(--text-on-accent);
		background: var(--accent-green, #22c55e);
		border-radius: var(--radius-sm);
		white-space: nowrap;
		pointer-events: none;
		z-index: 20;
	}

	/* Title */
	.attachment-drop-zone:has(> .attachment-drop-hint) {
		position: relative;
	}
	.attachment-drop-hint {
		position: absolute;
		inset: 0;
		z-index: 1;
		pointer-events: none;
		display: grid;
		place-items: center;
		border: 2px dashed var(--accent-blue);
		border-radius: var(--radius);
		background: color-mix(in srgb, var(--accent-blue) 8%, var(--bg-secondary));
		color: var(--text-primary);
		font-weight: 600;
	}
	.title-row { margin-bottom: var(--space-2); display: flex; align-items: baseline; gap: var(--space-2); }
	.header-tags {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-1, 0.25rem);
		margin-bottom: var(--space-2);
	}
	.header-tag {
		display: inline-flex;
		align-items: center;
		padding: 0.1em 0.55em;
		font-size: 0.75em;
		line-height: 1.5;
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-radius: 999px;
		color: var(--text-secondary);
		text-decoration: none;
		white-space: nowrap;
	}
	.header-tag:hover {
		color: var(--text-primary);
		border-color: var(--text-tertiary, var(--text-secondary));
	}
	.item-ref {
		font-family: var(--font-mono);
		font-size: 0.85em;
		color: var(--text-muted);
		background: var(--bg-tertiary);
		padding: 2px 8px;
		border-radius: var(--radius-sm);
		white-space: nowrap;
		flex-shrink: 0;
	}
	.title {
		display: block;
		font-size: 1.6em;
		font-weight: 700;
		cursor: text;
		border-radius: var(--radius);
		padding: 2px 4px;
		margin: -2px -4px;
		text-align: left;
		width: 100%;
		color: var(--text-primary);
		background: none;
		border: none;
	}
	.title:hover {
		background: var(--bg-secondary);
	}
	/* Read-only title for users without canEditItem (PLAN-1100 / TASK-1105).
	   Removes the click-to-edit affordance: no hover background, no
	   text-cursor, default heading flow. */
	.title-readonly {
		cursor: default;
		margin: 0;
		font-weight: 700;
	}
	.title-readonly:hover {
		background: none;
	}
	/* Assignment fallback display for read-only mode. Mirrors the height
	   and padding of the live `.assignment-select` so the row doesn't
	   reflow when the user gains/loses edit permission. */
	.assignment-readonly {
		display: inline-flex;
		align-items: center;
		min-height: 30px;
		color: var(--text-primary);
		font-size: 0.88em;
	}
	.title-edit { flex: 1; min-width: 0; }
	.title-error {
		margin: var(--space-1, 0.25rem) 0 0;
		font-size: 0.85em;
		color: var(--accent-red);
	}
	/* Live title length (BUG-2836): muted until the title would be refused. */
	.title-count {
		margin: var(--space-1, 0.25rem) 0 0;
		font-size: 0.8em;
		color: var(--text-muted);
	}
	.title-count.over {
		color: var(--accent-red);
	}
	/* Visually hidden, read by assistive tech: the too-long announcement (BUG-2836). */
	.sr-only {
		position: absolute;
		width: 1px;
		height: 1px;
		padding: 0;
		margin: -1px;
		overflow: hidden;
		clip: rect(0, 0, 0, 0);
		white-space: nowrap;
		border: 0;
	}
	.title-input {
		--touch-field-font-size: 1.6em;
		font-size: var(--touch-field-font-size);
		font-weight: 700;
		width: 100%;
		background: var(--bg-secondary);
		border: 1px solid var(--accent-blue);
		border-radius: var(--radius);
		padding: 2px 4px;
		color: var(--text-primary);
		resize: none;
		overflow: hidden;
		line-height: 1.3;
		font-family: inherit;
	}

	/* Refresh-from-source chip (TASK-1474). Lives in .title-row right
	   of the title; small, unobtrusive, click to re-fetch. */
	.source-chip {
		display: inline-flex;
		align-items: center;
		gap: 4px;
		padding: 2px 8px;
		border-radius: 999px;
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		font-size: 0.75em;
		color: var(--text-secondary);
		cursor: pointer;
		font-family: inherit;
	}
	.source-chip:hover:not(:disabled) {
		background: var(--bg-tertiary, var(--bg-secondary));
		color: var(--text-primary);
	}
	.source-chip:disabled {
		opacity: 0.6;
		cursor: progress;
	}
	.source-chip-readonly {
		cursor: default;
	}
	.source-chip-icon {
		font-size: 0.9em;
		line-height: 1;
	}

	/* Meta */
	.meta-info {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		font-size: 0.8em;
		color: var(--text-muted);
		margin-bottom: var(--space-2);
		flex-wrap: wrap;
	}
	.meta-via-app {
		color: var(--text-muted);
		min-width: 0;
		overflow-wrap: anywhere;
	}
	.meta-sep { color: var(--text-muted); }
	.save-status {
		font-size: 0.85em;
		margin-left: var(--space-2);
		opacity: 0;
		transition: opacity 0.2s;
	}
	.save-status.visible { opacity: 1; }
	.save-status.saving { color: var(--text-muted); }
	.save-status.saved { color: var(--accent-green); }
	.save-status.unsaved { color: var(--accent-red); }

	/* Collab connection state badge (TASK-1264). Always-visible while
	   the WS provider exists; colour communicates state. The dot is the
	   primary signal, the label exists for accessibility and clarity
	   but is small and unobtrusive per the Plan body's "no flashing,
	   green dot" guidance. */
	.collab-state {
		display: inline-flex;
		align-items: center;
		gap: 0.35em;
		font-size: 0.85em;
		margin-left: var(--space-2);
		color: var(--text-secondary);
	}
	.collab-state-dot {
		width: 0.55em;
		height: 0.55em;
		border-radius: 50%;
		background: var(--text-muted);
	}
	.collab-state-synced { color: var(--text-secondary); }
	.collab-state-synced .collab-state-dot { background: var(--accent-green); }
	.collab-state-connecting,
	.collab-state-reconnecting { color: var(--text-secondary); }
	.collab-state-connecting .collab-state-dot,
	.collab-state-reconnecting .collab-state-dot {
		background: var(--accent-yellow, #d4a017);
	}
	.collab-state-offline { color: var(--text-secondary); }
	.collab-state-offline .collab-state-dot {
		background: var(--accent-red);
	}

	/* Layout variants */
	.item-body {
		display: flex;
		flex-direction: column;
		gap: var(--space-6);
	}

	/* TASK-2209: the balanced grid answers to the BODY's width, not the
	   viewport's. The docked pane is ~400px on a 1440px screen, so a
	   viewport query kept two columns there and the right one ran off
	   screen. Only `container-type` here: `contain`, `transform` or `filter`
	   would trap the mobile BottomSheet's `position: fixed`. */
	.item-body.layout-balanced {
		container-type: inline-size;
		container-name: item-body-balanced;
	}
	.layout-balanced .fields-panel {
		display: grid;
		/* `minmax(0, …)`: a bare `1fr` has an `auto` minimum, so a select's or
		   the tag input's min-content widened the grid past its panel. */
		grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
		gap: 0 var(--space-6);
		padding-bottom: var(--space-4);
		border-bottom: 1px solid var(--border);
	}
	/* After the base rule on purpose: a container query adds no specificity,
	   so source order decides. */
	@container item-body-balanced (max-width: 559.98px) {
		.layout-balanced .fields-panel {
			grid-template-columns: minmax(0, 1fr);
		}
	}
	.layout-balanced .fields-header {
		grid-column: 1 / -1;
	}
	.layout-balanced .field-row:last-child {
		border-bottom: none;
	}

	.layout-fields-primary .fields-panel {
		order: -1;
	}

	/* Content-primary: fields as compact horizontal row */
	.layout-content-primary .fields-panel {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-2);
		padding-bottom: var(--space-4);
		border-bottom: 1px solid var(--border);
	}
	.layout-content-primary .fields-header {
		display: none;
	}
	.layout-content-primary .field-row {
		flex-direction: row;
		align-items: center;
		gap: var(--space-2);
		padding: 0;
		border: none;
	}
	.layout-content-primary .field-label {
		font-size: 0.75em;
		white-space: nowrap;
	}
	/* Fields panel */
	.fields-panel {
		display: flex;
		flex-direction: column;
		gap: 0;
	}
	.fields-header {
		font-size: 0.7em;
		font-weight: 600;
		text-transform: uppercase;
		letter-spacing: 0.05em;
		color: var(--text-muted);
		padding: var(--space-2) 0;
		margin-bottom: var(--space-1);
	}
	.field-row {
		display: flex;
		align-items: center;
		gap: var(--space-3);
		padding: var(--space-2) 0;
		border-bottom: 1px solid color-mix(in srgb, var(--border) 50%, transparent);
	}
	.field-row:last-child {
		border-bottom: none;
	}
	.field-label {
		font-size: 0.82em;
		color: var(--text-secondary);
		font-weight: 500;
		width: 90px;
		flex-shrink: 0;
	}
	.field-value {
		flex: 1;
		min-width: 0;
	}
	.computed-value {
		font-size: 0.88em;
		color: var(--text-secondary);
	}
	.assignment-select {
		width: 100%;
		padding: 5px 8px;
		font-size: 0.88em;
		font-family: inherit;
		color: var(--text-primary);
		background: var(--bg-tertiary);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		cursor: pointer;
		appearance: auto;
	}
	.assignment-select:hover {
		border-color: var(--accent-blue);
	}
	.assignment-select:focus {
		outline: 2px solid var(--accent-blue);
		outline-offset: -1px;
	}
	.progress-bar {
		position: relative;
		height: 22px;
		background: var(--bg-tertiary);
		border-radius: var(--radius-sm);
		overflow: hidden;
	}
	.progress-fill {
		height: 100%;
		background: var(--accent-blue);
		opacity: 0.25;
		border-radius: var(--radius-sm);
		transition: width 0.3s ease;
	}
	.progress-text {
		position: absolute;
		inset: 0;
		display: flex;
		align-items: center;
		justify-content: center;
		font-size: 0.8em;
		font-weight: 500;
		color: var(--text-primary);
	}

	/* Content */
	.content-panel {
		min-height: 300px;
	}
	.body-read-mode {
		touch-action: manipulation;
	}

	.editor-mode-toggle {
		display: flex;
		gap: 1px;
		margin-bottom: var(--space-3);
		background: var(--bg-tertiary);
		border-radius: var(--radius-sm);
		padding: 2px;
		width: fit-content;
	}

	.mode-btn {
		padding: var(--space-1) var(--space-3);
		font-size: 0.75em;
		font-weight: 500;
		color: var(--text-muted);
		background: none;
		border: none;
		border-radius: var(--radius-sm);
		cursor: pointer;
		transition: color 0.15s, background 0.15s;
	}

	.mode-btn:hover {
		color: var(--text-secondary);
	}

	/* Selected segment: a 1px accent ring (BUG-3420). Background alone measured
	   1.05-1.16:1 against its neighbours in both themes; the ring is >= 4.4:1. */
	.mode-btn.active {
		background: var(--bg-secondary);
		color: var(--text-primary);
		box-shadow: inset 0 0 0 1px var(--accent-primary);
	}

	/* Code context */
	.code-context-section {
		margin-bottom: var(--space-6);
	}
	.code-context-card {
		padding: var(--space-4);
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		display: flex;
		flex-direction: column;
		gap: var(--space-3);
	}
	.code-context-meta {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-2);
		align-items: center;
	}
	.code-provider {
		font-size: 0.8em;
		font-weight: 700;
		text-transform: uppercase;
		letter-spacing: 0.04em;
		color: var(--accent-blue);
	}
	.code-chip {
		font-family: var(--font-mono);
		font-size: 0.8em;
		color: var(--text-secondary);
		background: var(--bg-tertiary);
		padding: 2px 8px;
		border-radius: 999px;
	}
	.code-pr-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-3);
		flex-wrap: wrap;
	}
	.code-pr-link {
		font-weight: 600;
		color: var(--text-primary);
		text-decoration: none;
	}
	.code-pr-link:hover {
		color: var(--accent-blue);
		text-decoration: underline;
	}
	.code-pr-state {
		font-size: 0.75em;
		font-weight: 600;
		color: var(--text-muted);
		background: var(--bg-tertiary);
		padding: 2px 8px;
		border-radius: 999px;
	}
	.code-pr-updated {
		font-size: 0.8em;
		color: var(--text-muted);
	}

	.closure-inline-summary {
		margin: 0 0 var(--space-2) 0;
		font-size: 0.8em;
		color: var(--accent-green);
		font-weight: 500;
	}

	/* Relationships */
	.relationships-section {
		margin-top: var(--space-6);
		padding-top: var(--space-6);
		border-top: 1px solid var(--border);
	}
	.section-title {
		font-size: 0.8em;
		font-weight: 600;
		text-transform: uppercase;
		letter-spacing: 0.06em;
		color: var(--text-muted);
		margin-bottom: var(--space-3);
	}
	.links-list {
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
	}
	.relationship-groups {
		display: flex;
		flex-direction: column;
		gap: var(--space-4);
	}
	.relationship-group {
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
	}
	.relationship-group-title {
		margin: 0;
		font-size: 0.95em;
		font-weight: 600;
		color: var(--text-secondary);
	}
	/* Archived banner (TASK-1829) — accent-bordered callout matching the
	   .link-row.tone-* idiom; Restore uses the same accent-orange
	   outline-fills-on-hover treatment. */
	.archived-banner {
		display: flex;
		align-items: center;
		gap: var(--space-3);
		margin-bottom: var(--space-4);
		padding: var(--space-3);
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-left: 3px solid var(--accent-orange);
		border-radius: var(--radius);
	}
	.archived-icon {
		flex-shrink: 0;
		color: var(--accent-orange);
	}
	.archived-text {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		gap: var(--space-1) var(--space-2);
		font-size: 0.9em;
		color: var(--text-secondary);
	}
	.archived-text strong {
		color: var(--text-primary);
	}
	.archived-date,
	.archived-hint {
		color: var(--text-muted);
	}
	.archived-restore-btn {
		margin-left: auto;
		flex-shrink: 0;
		padding: var(--space-1) var(--space-3);
		border-radius: var(--radius);
		font-size: 0.85em;
		font-weight: 500;
		cursor: pointer;
		border: 1px solid var(--accent-orange);
		background: var(--bg-secondary);
		color: var(--accent-orange);
	}
	.archived-restore-btn:hover:not(:disabled) {
		background: var(--accent-orange);
		color: #fff;
	}
	.archived-restore-btn:disabled {
		opacity: 0.5;
		cursor: not-allowed;
	}
	.moved-banner {
		display: flex;
		align-items: flex-start;
		gap: var(--space-3);
		margin-bottom: var(--space-4);
		padding: var(--space-3);
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-left: 3px solid var(--accent-primary);
		border-radius: var(--radius);
	}
	.moved-icon {
		flex-shrink: 0;
		color: var(--accent-primary);
	}
	.moved-text {
		display: flex;
		flex-direction: column;
		gap: var(--space-1);
		font-size: 0.9em;
		color: var(--text-secondary);
		min-width: 0;
	}
	.moved-text strong {
		color: var(--text-primary);
	}
	.moved-list {
		margin: 0;
		padding-left: var(--space-4);
		display: flex;
		flex-direction: column;
		gap: var(--space-1);
	}
	.moved-ws,
	.moved-when {
		color: var(--text-muted);
	}
	.link-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-3);
		padding: var(--space-2) var(--space-3);
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		font-size: 0.9em;
		flex-wrap: wrap;
	}
	.link-row.tone-blocks {
		border-left: 3px solid var(--accent-orange);
	}
	.link-row.tone-wiki {
		border-left: 3px solid var(--accent-blue);
	}
	.link-row.tone-lineage {
		border-left: 3px solid var(--accent-green);
	}
	.link-target {
		font-weight: 500;
		color: var(--text-primary);
		text-decoration: none;
	}
	.link-target:hover {
		color: var(--accent-blue);
		text-decoration: underline;
	}
	.link-status {
		font-size: 0.75em;
		font-weight: 600;
		color: var(--text-muted);
		background: var(--bg-tertiary);
		padding: 2px 8px;
		border-radius: 999px;
		white-space: nowrap;
	}
	.link-row-actions {
		display: flex;
		align-items: center;
		gap: var(--space-2);
	}
	.link-delete-btn {
		display: none;
		background: none;
		border: none;
		color: var(--text-muted);
		cursor: pointer;
		padding: 0 var(--space-1);
		font-size: 1rem;
		line-height: 1;
	}
	.link-delete-btn:hover {
		color: var(--danger);
	}
	.link-row:hover .link-delete-btn {
		display: inline;
	}

	/* Add Relationship */
	.add-relationship-section {
		margin-top: var(--space-4);
	}
	.add-relationship-btn {
		background: none;
		border: 1px dashed var(--border);
		color: var(--text-muted);
		padding: var(--space-2) var(--space-3);
		border-radius: var(--radius-md);
		cursor: pointer;
		font-size: 0.85rem;
		width: 100%;
		text-align: left;
	}
	.add-relationship-btn:hover {
		color: var(--text-primary);
		border-color: var(--text-muted);
	}
	.add-link-form {
		border: 1px solid var(--border);
		border-radius: var(--radius-md);
		padding: var(--space-3);
		background: var(--bg-secondary);
	}
	.add-link-header {
		display: flex;
		justify-content: space-between;
		align-items: center;
		margin-bottom: var(--space-2);
	}
	.add-link-header h4 {
		margin: 0;
		font-size: 0.85rem;
		font-weight: 600;
	}
	.add-link-close {
		background: none;
		border: none;
		color: var(--text-muted);
		cursor: pointer;
		font-size: 1.2rem;
		padding: 0;
		line-height: 1;
	}
	.add-link-controls {
		display: flex;
		/* The picker is a COLUMN (input, then its result list), so the row's
		   default `stretch` made the type-select as tall as the whole picker
		   once the results opened. Before the extraction the results were a
		   sibling of this row and the question never arose. */
		align-items: flex-start;
		gap: var(--space-2);
		margin-bottom: var(--space-2);
	}
	.add-link-reads {
		margin: 0 0 var(--space-2);
		font-size: 0.75rem;
		color: var(--text-muted);
	}
	.add-link-type-select {
		padding: var(--space-1) var(--space-2);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		background: var(--bg-primary);
		color: var(--text-primary);
		font-size: 0.8rem;
		min-width: 120px;
	}
	/* Wrapper for the extracted ItemPicker (TASK-2862). Sets the picker's
	   scale for this host — the component sizes everything in `em` — and gives
	   it the flex row's remaining width, which is what `.add-link-search` used
	   to hold. The result-list rules that lived here moved into the picker,
	   because Svelte scopes styles per component and a class name does not
	   cross the boundary (see the note just below). */
	.add-link-picker {
		flex: 1;
		min-width: 0;
		font-size: 0.8rem;
	}

	/* Copied from ItemTimeline, not shared: Svelte scopes styles per component,
	   so reusing the class NAME across the boundary gets browser-default
	   styling and nothing warns — the button just looks wrong.
	   Kept as a copy rather than promoted to app.css because the button exists
	   in exactly these two places; if a third appears, promote it. */
	.load-more-btn {
		display: block;
		width: 100%;
		padding: var(--space-2) var(--space-4);
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		color: var(--text-muted);
		font-size: 0.85em;
		font-weight: 500;
		cursor: pointer;
		text-align: center;
	}

	.load-more-btn:hover:not(:disabled) {
		color: var(--text-primary);
		border-color: var(--accent-blue);
	}

	.load-more-btn:disabled {
		opacity: 0.5;
		cursor: not-allowed;
	}

	.feed-loading {
		padding: var(--space-4);
		color: var(--text-muted);
		font-size: 0.9em;
	}

	.feed-error {
		padding: var(--space-3);
		background: color-mix(in srgb, var(--accent-red) 12%, transparent);
		border-radius: var(--radius);
		color: var(--accent-red);
		font-size: 0.85em;
	}

	/* Timeline */
	.timeline-section {
		margin-top: var(--space-6);
		padding-top: var(--space-6);
		border-top: 1px solid var(--border);
	}

	/* History */
	.meta-actions {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		margin-bottom: var(--space-6);
		/* Single row at every container width. The band lives in the docked
		   pane (user-draggable, 312-672px) as well as the full page, so the
		   old `wrap` gave back a whole row of vertical space the moment the
		   pane got narrow. Buttons compress instead — see the
		   `.meta-actions .action-btn` flex rule below. */
		flex-wrap: nowrap;
		/* Query container for the narrow-width padding tightening below. Keyed
		   off the BAND, not the viewport, because the docked pane's width is
		   user-dragged and decoupled from it (PLAN-2326 DR-2).

		   Safe for the two menus this band contains, but NOT for the reason
		   DR-3 gives. DR-3 says `inline-size` implies
		   `contain: layout style inline-size`; that is wrong, and it's the
		   dangerous direction to be wrong in. `container-type: inline-size`
		   applies STYLE and INLINE-SIZE containment only — NOT layout
		   containment (css-conditional-5 §container-type). Layout containment
		   is the thing that would make this band a containing block for
		   fixed-position descendants, and both menus render a non-portaled
		   `position: fixed` BottomSheet on mobile, so under DR-3's reading the
		   mobile sheet would collapse into a ~342x34 strip.

		   It doesn't, and the absence of layout containment is why. Do not add
		   `contain: layout` (or a transform/filter, which create a containing
		   block by a different route) to this element — that WOULD trap the
		   sheet. e2e/item-action-bar-band.spec.ts pins this and was
		   mutation-tested against exactly that change. */
		container-type: inline-size;
		container-name: item-action-bar;
	}
	.action-btn {
		padding: var(--space-1) var(--space-3);
		min-width: 70px;
		text-align: center;
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		color: var(--text-secondary);
		font-size: 0.85em;
		cursor: pointer;
		/* Was `all 0.1s`, which is fine for a hover but wrong now that width
		   and padding are width-derived: dragging the pane animated every
		   button's padding, so the row visibly wobbled behind the drag and
		   settled ~100ms late. Enumerate the hover properties instead. */
		transition:
			background 0.1s,
			color 0.1s,
			border-color 0.1s;
		white-space: nowrap;
	}
	.action-btn:hover {
		background: var(--bg-tertiary);
		color: var(--text-primary);
	}
	.action-btn.active {
		background: var(--accent-blue);
		border-color: var(--accent-blue);
		color: #fff;
	}

	/* Fluid action-bar buttons. Scoped to `.meta-actions` on purpose: the
	   graph drawer's `.action-btn`s ("Close ✕", "Retry") are wider than 70px
	   and must keep the plain `min-width` floor, not a 70px flex basis.

	   `flex-basis: 70px` reproduces the old comfortable width when there is
	   room, so nothing moves on a wide container. `flex-shrink: 1` lets the
	   row compress when there isn't. `min-width: auto` (NOT 0) is what makes
	   this safe — a flex item's automatic minimum is its content size, so
	   shrinking stops at the label rather than clipping "🌳 12/34" down to
	   nothing. Overriding the 70px floor above is the whole point; without
	   this line the floor and the basis are the same number and nothing
	   shrinks.

	   Applies to the DIRECT-child buttons (star, 🌳, 📎) plus the ⚡ trigger's
	   wrapper, so every labelled control in the band is one width. The ⚡ is
	   the reason this list isn't just `.action-btn`: it belongs to
	   QuickActionsMenu and never carried `.action-btn`, so it rendered 41x22
	   against its neighbours' 70x26 — a different width AND height. */
	.meta-actions > .action-btn,
	.meta-actions > :global(div.quick-actions-menu) {
		flex: 0 1 70px;
		min-width: auto;
	}
	/* Both of these wrap a button in a plain div, which would otherwise be a
	   block-layout flex item: the basis above only applies to a flex ITEM, so
	   without `display: flex` here the ⋯ and ⚡ triggers sit at their
	   block min-content width and refuse to participate in the compression.
	   `.menu-anchor` keeps `position: relative` — Menu's anchored mode
	   positions against it.

	   The `div` qualifier on the ⚡ wrapper is load-bearing, not stylistic.
	   QuickActionsMenu sets `.quick-actions-menu { display:
	   inline-block }`, which Svelte scopes to `.quick-actions-menu.svelte-hash`
	   — also (0,2,0). A bare `:global(.quick-actions-menu)` here would TIE it
	   and be settled by cross-file stylesheet order, so a chunking change could
	   silently restore `inline-block`: the wrapper would still take the 70px
	   basis while the ⚡ inside it snapped back to intrinsic width, quietly
	   undoing the uniform width and shrinking the touch target. The element
	   selector takes this to (0,2,1) and wins outright. */
	.menu-anchor,
	.meta-actions :global(div.quick-actions-menu) {
		display: flex;
	}
	/* Fill the wrapper the basis was applied to, and match `.action-btn`'s box
	   metrics exactly — the trigger's own rule uses `2px` block padding, which
	   is what made it 4px shorter than everything beside it.

	   Specificity: the child component's scoped rule compiles to
	   `.trigger-btn.svelte-<hash>` (0,2,0), so a bare `:global(.trigger-btn)`
	   would TIE and be resolved by cross-file source order — unreliable. The
	   child combinator takes this to 0,3,0 and wins outright. */
	.meta-actions :global(.quick-actions-menu > .trigger-btn) {
		flex: 1 1 auto;
		min-width: auto;
	}
	/* One height for every control in the band, set in one place — the ⚡
	   trigger's own rule used 2px block padding against `.action-btn`'s 4px,
	   which is why it sat 4px shorter than its neighbours.

	   `line-height` is pinned so glyph metrics can't leak into the height:
	   "⋯" and "☆" resolved 1px apart, which `align-items: center` then showed
	   as a misaligned row. 1.35 reproduces the line box the band had before
	   this change (1.2 measured 24.3px tall overall).

	   `--space-1` keeps the band's original 26.1px control height (16.1px line +
	   8px padding + 2px border) on every surface. A `--space-2` variant was
	   tried at 34.1px (+30%) and rejected as too tall — desktop first, then
	   mobile too, so there is deliberately no per-breakpoint split here. It is
	   padding rather than a fixed height so the box still grows if a label ever
	   wraps to a second line or the root font size changes. */
	.meta-actions > .action-btn,
	.meta-actions .pane-more-btn,
	.meta-actions :global(.quick-actions-menu > .trigger-btn) {
		line-height: 1.35;
		padding-block: var(--space-1);
	}
	/* Floating Edit/Done button for touch read mode (TASK-4990).
	   Offsets account for: safe-area insets and the desktop Chat dock on the
	   right (--chat-dock-width), the fixed mobile bottom bar
	   (body.has-bottom-nav), and the soft keyboard via inline `top`
	   (`bottom: auto`). */
	.body-edit-fab {
		position: fixed;
		right: calc(16px + env(safe-area-inset-right, 0px) + var(--chat-dock-width, 0px));
		bottom: calc(16px + env(safe-area-inset-bottom, 0px));
		z-index: 41; /* above page content and the bottom bar band (40), under sheets (45+) and modals */
		width: 56px;
		height: 56px;
		border-radius: 50%;
		display: inline-flex;
		align-items: center;
		justify-content: center;
		border: none;
		padding: 0;
		cursor: pointer;
		background: var(--accent-primary);
		color: var(--text-on-accent);
		box-shadow: var(--shadow-lg);
		touch-action: manipulation;
	}
	/* It edits the body, and with the keyboard up it would sit on the comment button. */
	:global(body:has(.comment-editor:focus-within)) .body-edit-fab {
		display: none;
	}
	.body-edit-fab:focus-visible {
		outline: 2px solid var(--accent-primary-soft);
		outline-offset: 3px;
	}
	.body-edit-fab.shake {
		animation: body-edit-fab-shake 450ms ease-in-out;
	}
	@keyframes body-edit-fab-shake {
		0%, 100% { transform: translateX(0); }
		20% { transform: translateX(-5px); }
		40% { transform: translateX(5px); }
		60% { transform: translateX(-4px); }
		80% { transform: translateX(3px); }
	}
	@media (prefers-reduced-motion: reduce) {
		.body-edit-fab.shake {
			animation: none;
		}
	}
	/* The phone bottom bar is fixed at the bottom: sit above it. */
	:global(body.has-bottom-nav) .body-edit-fab {
		bottom: calc(var(--bottom-nav-height) + env(safe-area-inset-bottom, 0px) + 16px);
	}
	/* The overflow trigger is the deliberate exception to the uniform width
	   (user's call): it's a control rather than a labelled value, so it sizes
	   to its glyph instead of padding out to 70px.

	   `min-width: auto` is required, not decorative: `.action-btn`'s base
	   `min-width: 70px` reaches this button too (it is a grandchild, so the
	   direct-child override above misses it), and a 70px floor kept it padded
	   out to 70px no matter what flex-basis said. */
	.meta-actions > .menu-anchor,
	.meta-actions .pane-more-btn {
		flex: 0 0 auto;
		min-width: auto;
	}

	/* Last resort before overflow. Once every control has shrunk to its own
	   label the row can still exceed a 264px band (a 312px pane — the draggable
	   minimum — with star + ⚡ + 🌳 + 📎 + ⋯ measured -3.4px, and -29.8px with a
	   3-digit child count). Reclaiming 4px of padding per side per control buys
	   ~40px, which clears both. Deliberately NOT `overflow-x: auto` here: a
	   scrollport under `scrollbar-width: none` is what made controls silently
	   unreachable the first time round (DR-12).

	   Two-selector specificity (0,2,0) on purpose — `@container` contributes
	   none of its own, so a bare `.action-btn` here would tie with the base
	   rule above and be decided by source order. */
	@container item-action-bar (max-width: 339.98px) {
		.meta-actions .action-btn,
		.meta-actions :global(.quick-actions-menu > .trigger-btn) {
			padding-inline: var(--space-2);
		}
	}

	/* Per-item dependency graph drawer (PLAN-1780 / TASK-1784). Right-docked
	   panel with a dimming backdrop; on narrow viewports it fills the screen. */
	.graph-drawer-backdrop {
		position: fixed;
		inset: 0;
		background: color-mix(in srgb, #000 55%, transparent);
		backdrop-filter: blur(2px);
		z-index: 90;
		border: 0;
		cursor: pointer;
	}
	.graph-drawer {
		position: fixed;
		top: 0;
		right: 0;
		bottom: 0;
		width: min(1500px, 94vw);
		box-sizing: border-box;
		padding-top: var(--safe-top);
		display: flex;
		flex-direction: column;
		background: var(--bg-primary);
		border-left: 1px solid var(--border);
		box-shadow: -8px 0 32px rgba(0, 0, 0, 0.4);
		z-index: 91;
	}
	.graph-drawer-header {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-2);
		padding: var(--space-3) var(--space-4);
		border-bottom: 1px solid var(--border);
		flex: 0 0 auto;
	}
	.graph-drawer-title {
		font-weight: 600;
		font-size: 0.95em;
		color: var(--text-primary);
	}
	.graph-drawer-body {
		flex: 1 1 auto;
		min-height: 0;
		position: relative;
	}
	.graph-drawer-state {
		display: flex;
		flex-direction: column;
		align-items: center;
		justify-content: center;
		gap: var(--space-3);
		height: 100%;
		color: var(--text-secondary);
	}
	@media (max-width: 640px) {
		.graph-drawer {
			width: 100vw;
			border-left: 0;
		}
	}
	.star-btn.starred {
		color: var(--accent-amber);
	}
	.star-btn:hover {
		color: var(--accent-amber);
	}
	/* Pane ⋯ overflow anchor (PLAN-2290 Phase 4 PR B) — Menu's anchored
	   mode positions against the nearest relative ancestor. */
	.menu-anchor {
		position: relative;
	}
	.menu-divider {
		border-top: 1px solid var(--border-subtle);
		margin: 5px 4px;
	}
	/* Prompt line of the ⋯ menu's 'delete' drill-down (PLAN-2326 DR-6).
	   Presentational only — the actionable rows beneath it are MenuItems,
	   so Menu's `[role^="menuitem"]` arrow-key walk skips this. */
	.menu-confirm-note {
		padding: 6px 9px 4px;
		font-size: calc(12.5px * var(--text-scale, 1));
		line-height: 1.35;
		font-weight: 500;
		color: var(--accent-orange);
	}
	@media (max-width: 768px) {
		.layout-balanced .fields-panel {
			grid-template-columns: 1fr;
		}
	}

	/* ── Touch targets: 44x44 with a coarse pointer ───────────────────────
	   The look stays; an invisible extender makes the area. Every gap between
	   two extended areas is at least 1px. */
	@media (pointer: coarse) {
		.pane-tab,
		.mode-btn,
		.pane-header-btn,
		.meta-actions .action-btn,
		.meta-actions :global(.quick-actions-menu > .trigger-btn) {
			position: relative;
		}
		.pane-tab::after,
		.mode-btn::after,
		.pane-header-btn::after,
		.meta-actions .action-btn::after,
		.meta-actions :global(.quick-actions-menu > .trigger-btn::after) {
			content: '';
			position: absolute;
			left: 0;
			right: 0;
			top: 50%;
			height: 44px;
			transform: translateY(-50%);
		}
		.mode-btn {
			min-width: 44px;
		}
		.pane-header-btn {
			width: 44px;
		}
		.pane-header {
			min-height: 45px;
		}
		.pane-header-actions {
			gap: 1px;
		}
		/* A zero-height strut: the label's own width can be under 44px once the
		   band is narrow, and a min-width here would stop a longer label from
		   holding its button open. */
		.meta-actions .action-btn::before,
		.meta-actions :global(.quick-actions-menu > .trigger-btn::before) {
			content: '';
			display: block;
			width: calc(44px - 2 * var(--space-2) - 2px);
			height: 0;
		}
		.sticky-header .breadcrumb {
			min-height: 30px;
		}
		/* The margin clears the extender's overhang on the right. */
		.copy-ref-btn {
			flex-shrink: 0;
			margin-right: 7px;
		}
		.copy-ref-btn::after {
			content: '';
			position: absolute;
			left: 50%;
			top: 50%;
			width: 44px;
			height: 44px;
			transform: translate(-50%, -50%);
		}
		/* No hover reveals it on touch. Inside the row's padding. */
		.link-delete-btn,
		.link-row:hover .link-delete-btn {
			display: inline-flex;
			align-items: center;
			justify-content: center;
			width: 44px;
			height: 44px;
			margin-block: calc(-1 * var(--space-2));
		}
	}
	@media screen and (pointer: coarse) {
		.field-row {
			padding-block: 4px;
		}
		.assignment-select {
			min-height: 44px;
		}
	}

	/* ── Phones: the compact page ─────────────────────────────────────────
	   PHONE_MEDIA_QUERY in stores/breakpoint.svelte.ts. */
	@media (pointer: coarse) and (max-width: 640px), (pointer: coarse) and (max-height: 480px) {
		.item-page {
			padding-top: 8px;
			padding-inline: 16px;
		}
		.sticky-header,
		.pane-header:not(.pane-header--minimal) {
			margin-inline: -16px;
			padding-inline: 16px;
		}
		.crumb-home,
		.crumb-home + .sep {
			display: none;
		}
		/* The ref is the one crumb that must stay whole. */
		.sticky-header .breadcrumb .current:has(+ .copy-ref-btn) {
			flex-shrink: 0;
		}
		.title {
			overflow-wrap: anywhere;
		}
		/* The header chip already says it. In this line its changing width
		   rewraps the text, and the shift moved the Properties toggle out from
		   under the tap whose blur had started the save. */
		.save-status {
			display: none;
		}
		/* Buttons shrink to their labels before the band wraps, and grow back
		   to the usual 70px where there is room. The gaps below fit the
		   extenders of the band and of the tabs. */
		.meta-actions {
			flex-wrap: wrap;
			row-gap: 19px;
			margin-bottom: var(--space-4);
		}
		.meta-actions > .action-btn,
		.meta-actions > :global(div.quick-actions-menu) {
			flex: 1 1 44px;
			min-width: min-content;
			max-width: 70px;
		}
		.pane-tabs {
			flex-wrap: wrap;
			row-gap: 9px;
			margin-block: var(--space-4) var(--space-2);
		}
		/* A row's min-content (a number input, a long option) must not widen
		   the page at the largest text. A phone on its side keeps two columns. */
		@media (max-width: 640px) {
			.layout-balanced .fields-panel {
				grid-template-columns: minmax(0, 1fr);
			}
		}
		.layout-content-primary .field-row {
			max-width: 100%;
		}
		.fields-toggle {
			display: flex;
			align-items: center;
			justify-content: space-between;
			width: 100%;
			min-height: 44px;
			margin-bottom: 0;
			padding: 0;
			background: none;
			border: none;
			font-family: inherit;
			text-align: left;
			cursor: pointer;
		}
		.layout-content-primary .fields-toggle {
			display: flex;
			flex: 1 0 100%;
		}
		.fields-chevron {
			flex-shrink: 0;
			transition: transform 0.15s;
		}
		.fields-chevron.open {
			transform: rotate(180deg);
		}
		/* Screen only, so printing from a phone still shows every row. */
		@media screen {
			.title-row.ref-in-breadcrumb > .item-ref,
			.props-collapsed > .field-row:not(.row-kept),
			.props-collapsed > .fields-header:not(.fields-toggle) {
				display: none;
			}
		}
	}

	/* Print footer (fixed-positioned, visible only in print). The
	   page-1 document header lives in normal flow via `.title-row` +
	   `.meta-info` — no repeating print header. See BUG-626. */
	.print-footer {
		display: none;
	}

	/* =============================================================
	   PRINT — item detail page (PLAN-620 / TASK-622).
	   Layout-level chrome is hidden by app.css's base @media print
	   block (TASK-621); this block formats the item page CONTENT:
	   title, metadata, properties-as-definition-list, markdown body.
	   Comments / activity / version history are stripped. Relationships
	   and code context stay because they're document-level context.
	   ============================================================= */
	@media print {
		.item-page {
			max-width: none;
			margin: 0;
			padding: 0;
		}

		/* Hide interactive / screen-only chrome inside the item page. */
		.sticky-header,
		.pane-header,
		.meta-actions,
		.body-edit-fab,
		.editor-mode-toggle,
		.add-relationship-section,
		.save-status,
		.collab-state,
		.copy-ref-btn,
		.copied-tooltip,
		.link-delete-btn {
			display: none !important;
		}
		#item-timeline,
		.timeline-section {
			display: none !important;
		}

		/* Title row — page-1 document header block (BUG-626).
		   DOM order is [item-ref, title]; in print we want [title, ref]
		   visually, so `order` flips the display sequence without
		   touching the template. Title takes the remaining width and
		   wraps naturally; `.item-ref` stays compact on the right,
		   baseline-aligned to the title's first line. */
		.title-row {
			display: flex;
			justify-content: flex-start;
			align-items: baseline;
			gap: 12pt;
			margin: 0 0 4pt 0;
			padding: 0;
			border: none;
		}
		.title-row .item-ref {
			order: 2;
			flex: 0 0 auto;
			font-size: 10pt;
			font-weight: 500;
			color: #555;
			margin-left: auto;
			padding: 0;
			background: transparent;
			border: none;
			letter-spacing: 0.03em;
			font-variant-numeric: tabular-nums;
			white-space: nowrap;
		}
		.title-row .title,
		.title-row .title-input {
			order: 1;
			flex: 1 1 auto;
			display: block;
			font-size: 20pt;
			font-weight: 700;
			color: #000;
			background: transparent;
			border: none;
			padding: 0;
			margin: 0;
			text-align: left;
			cursor: default;
			line-height: 1.25;
			-webkit-appearance: none;
			appearance: none;
			resize: none;
			outline: none;
			box-shadow: none;
			overflow: visible;
			width: auto;
			min-width: 0;
			font-family: inherit;
			white-space: pre-wrap;
		}

		/* Meta info subtitle (created / updated by). Border-bottom
		   separates the page-1 document header block from the
		   properties card below. BUG-626. */
		.meta-info {
			font-size: 9pt;
			color: #555;
			margin: 0 0 12pt 0;
			padding: 0 0 10pt 0;
			border: none;
			border-bottom: 1px solid #ccc;
			display: block;
		}
		.meta-info .meta-sep { color: #888; }

		/* Code context section — compact. */
		.code-context-section {
			margin: 0 0 12pt 0;
			page-break-inside: avoid;
			break-inside: avoid;
		}
		.code-context-section .section-title {
			font-size: 10pt;
			font-weight: 600;
			text-transform: uppercase;
			letter-spacing: 0.05em;
			color: #333;
			margin: 0 0 4pt 0;
		}
		.code-context-card {
			border: 1px solid #ccc !important;
			background: #fafafa !important;
			padding: 6pt 8pt !important;
			border-radius: 3pt;
			font-size: 9.5pt;
		}

		/* Body: stack fields + content vertically instead of side-by-side. */
		.item-body,
		.item-body.layout-balanced,
		.item-body.layout-focus {
			display: block !important;
			grid-template-columns: none !important;
			gap: 0 !important;
		}

		/* Properties panel → definition-list style block under the title. */
		.fields-panel {
			border: 1px solid #ccc !important;
			background: #fafafa !important;
			padding: 8pt 10pt !important;
			margin: 0 0 14pt 0 !important;
			border-radius: 3pt;
			page-break-inside: avoid;
			break-inside: avoid;
			grid-template-columns: none !important;
			display: block !important;
		}
		.fields-header {
			font-size: 9pt !important;
			font-weight: 600 !important;
			text-transform: uppercase;
			letter-spacing: 0.05em;
			color: #333 !important;
			margin: 0 0 4pt 0 !important;
			padding: 0;
			border: none;
		}
		.fields-panel > .fields-header ~ .fields-header {
			margin-top: 8pt !important;
		}
		/* The phone toggle prints as the plain header. */
		.fields-toggle {
			min-height: 0;
			background: none;
		}
		.fields-more,
		.fields-chevron {
			display: none;
		}
		.field-row {
			display: grid;
			grid-template-columns: minmax(80pt, 120pt) 1fr;
			gap: 6pt;
			padding: 1.5pt 0;
			border: none !important;
			font-size: 10pt;
			align-items: baseline;
		}
		/* Non-computed fields whose raw value is blank (null / "" / []) —
		   skip the whole row in print so we don't print a label with no
		   value (e.g. an unset "Category"). Flag applied at the template
		   level because :empty can't see the FieldEditor child. BUG-626. */
		.field-row.print-empty {
			display: none !important;
		}
		.field-label {
			color: #555 !important;
			font-weight: 500;
			font-size: 9.5pt;
		}
		.field-value {
			color: #000 !important;
			font-size: 10pt;
		}

		/* Form-widget strip rules for .field-value are in app.css
		   (global) because most of those controls render inside the
		   FieldEditor child component and Svelte scoped selectors
		   from this file don't cross component boundaries. Keep the
		   assignment-select rule here since those selects are inline
		   in this template. */
		.assignment-select {
			appearance: none !important;
			-webkit-appearance: none !important;
			background: transparent !important;
			border: none !important;
			padding: 0 !important;
			margin: 0 !important;
			color: #000 !important;
			font: inherit !important;
			cursor: default !important;
			pointer-events: none;
			box-shadow: none !important;
		}

		/* Progress bar → compact text percentage. */
		.progress-bar {
			background: #eee !important;
			border: 1px solid #ccc !important;
			height: 10pt;
			overflow: hidden;
			position: relative;
		}
		.progress-fill {
			background: #888 !important;
		}
		.progress-text {
			color: #000 !important;
			font-size: 8.5pt;
		}

		/* Content panel: full width, no padding from screen. */
		.content-panel {
			padding: 0 !important;
			margin: 0;
		}

		/* Relationships: keep but compact. */
		.relationships-section {
			margin: 14pt 0 0 0 !important;
			padding: 8pt 0 0 0 !important;
			border-top: 1px solid #ccc !important;
			page-break-inside: avoid;
			break-inside: avoid;
		}
		.relationships-section .section-title {
			font-size: 10pt;
			font-weight: 600;
			text-transform: uppercase;
			letter-spacing: 0.05em;
			color: #333;
			margin: 0 0 4pt 0;
		}
		.relationship-groups {
			display: block !important;
		}
		.relationship-group {
			margin: 0 0 6pt 0 !important;
		}
		.relationship-group-title {
			font-size: 9.5pt;
			font-weight: 600;
			color: #333;
			margin: 0 0 2pt 0;
		}
		.links-list {
			margin: 0;
			padding: 0;
		}
		.link-row {
			display: block !important;
			padding: 1pt 0 !important;
			border: none !important;
			background: transparent !important;
			font-size: 9.5pt;
		}
		.link-target {
			color: #000 !important;
			text-decoration: none;
		}

		/* -------------------------------------------------------------
		   TASK-623 / BUG-626 — rendered footer on every printed page.
		   The repeating print-header was removed as part of BUG-626;
		   only the fixed footer (date + URL) remains. Page number
		   lives in `@page @bottom-right` (see app.css). @page margins
		   are owned globally in app.css.
		   ------------------------------------------------------------- */
		.print-footer {
			display: flex;
			position: fixed;
			left: 0;
			right: 0;
			bottom: 0;
			box-sizing: border-box;
			padding: 10pt 1.2in 10pt 0.6in;
			background: #fff;
			color: #555;
			font-size: 9pt;
			line-height: 1.35;
			gap: 6pt;
			align-items: center;
			z-index: 1000;
			border-top: 1px solid #ccc;
			justify-content: space-between;
		}
		.print-footer-date {
			white-space: nowrap;
			color: #555;
		}
		.print-footer-url {
			flex: 1;
			text-align: center;
			padding: 0 8pt;
			color: #666;
			font-size: 8pt;
			word-break: break-all;
			/* Clamp to a single line so long URLs don't push the footer
			   height, which would otherwise overlap the body content. */
			white-space: nowrap;
			overflow: hidden;
			text-overflow: ellipsis;
		}
	}
</style>
