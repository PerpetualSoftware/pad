<script lang="ts">
	import { onDestroy, tick, untrack } from 'svelte';
	import { api } from '#lib/api/client.ts';
	import { sseService } from '#lib/services/sse.svelte.ts';
	import { createThrottledRefresh } from '#lib/utils/throttledRefresh.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { confirmDialog } from '#lib/stores/confirmDialog.svelte.ts';
	import { workspaceScope } from '#lib/stores/workspaceScope.svelte.ts';
	import type { TimelineEntry, TimelineResponse, Item } from '#lib/types/index.ts';
	import { attachmentRefsIn } from '#lib/utils/commentAttachments.ts';
	import {
		fetchAttachmentMetadata,
		revalidateAttachmentMetadata,
		invalidateAttachmentMetadata
	} from '#lib/components/editor/attachment-metadata.ts';
	import { attachmentDownloadUrl, type AttachmentMeta } from '#lib/markdown/attachments.ts';
	import { canOpenInViewer } from '#lib/attachments/display.ts';
	import { isEditorOwnedImage } from '#lib/attachments/editorOwnedImage.ts';
	// One declaration of the surface set's image shape, on the channel (TASK-2431).
	import {
		notifyAttachmentSurfaceOpen,
		registerAttachmentDeletionListener,
		registerAttachmentRestoredListener,
		type LightboxImage
	} from '#lib/attachments/events.ts';
	import { viewIdentity, createPaintFence } from '#lib/attachments/viewFence.ts';
	import TimelineEntryList from './TimelineEntryList.svelte';
	import type { TimelineFeed } from './feed';
	import CommentEditor from '#lib/components/CommentEditor.svelte';
	import { viewport } from '#lib/stores/breakpoint.svelte.ts';

	interface Props {
		wsSlug: string;
		/**
		 * Workspace owner's username — needed so comment wiki-links render
		 * with the full `/{username}/{workspace}/...` href. Without it the
		 * links resolve visually but navigate to a dead 3-segment route
		 * (BUG-1744 verification finding).
		 */
		username?: string;
		itemSlug: string;
		currentContent: string;
		/** The server marked `currentContent` as behind the live document
		 *  (BUG-3000 `content_state`); the diff says so (BUG-3050 U3). */
		currentContentStale?: boolean;
		items?: Item[];
		onRestore?: (item: Item) => void;
		/**
		 * itemId + collectionId let the timeline answer
		 * the workspace scope's `canEditItem(...)` for write-affordance gating.
		 * Optional — when missing, the composer / reply / reaction / delete
		 * controls fall back to "no edit" (PLAN-1100 / TASK-1107). The slug
		 * page already has the full item, so always passes both.
		 */
		itemId?: string;
		collectionId?: string;
		/**
		 * Which entry kinds render (undefined = all). Filter-only: the merged
		 * feed still fetches every kind, so switching kinds never refetches.
		 * The list here has cards for comments and versions only; HistoryView
		 * renders the other kinds.
		 */
		visibleKinds?: Array<'comment' | 'activity' | 'version' | 'note' | 'decision'>;
		/**
		 * `frozen` freezes the COMMENT/REACTION surfaces (composer, reply, edit,
		 * delete, reaction). These are per-item / per-user REST entities, so under
		 * the invisible-freeze model (BUG-2263) the full-page host leaves this
		 * `false` even while peeking — comments stay live on the passive side.
		 * Defaults false → byte-identical for every existing caller.
		 */
		frozen?: boolean;
		/**
		 * `restoreFrozen` freezes ONLY version restore. Unlike comments, a restore
		 * REST-writes this item's `items.content` directly (not via the Y.Doc
		 * applier), so on a peeking side whose Y.Doc is retained-alive it can be
		 * overwritten by a later collab flush — a SAME-ITEM collision the
		 * different-master/pane premise does NOT cover (BUG-2263). The
		 * host passes `restoreFrozen={peeking}` so restore stays confined to the
		 * active editor. Defaults false → byte-identical for every existing caller.
		 */
		restoreFrozen?: boolean;
		/**
		 * BUG-2271: forwarded verbatim to TimelineVersionCard so the initiating
		 * client can flush its LIVE collab editor markdown into items.content
		 * BEFORE a restore captures the server-side undo-point (otherwise in-flight
		 * edits still in the ~5s flush-debounce window are lost). Threaded from
		 * ItemDetail, which owns the collab flusher. Unset → no-op for non-collab
		 * callers, so existing usage is unaffected.
		 */
		flushBeforeRestore?: () => Promise<void>;
		/**
		 * Identity of the `ItemDetail` mount that owns this timeline
		 * (PLAN-2392 DR-8 / TASK-2421). Forwarded verbatim to every
		 * CommentEditor this timeline mounts — the composer here, and the
		 * edit/reply composers inside TimelineCommentCard — so an attachment
		 * chip in a comment body can address the ONE host that owns it. A
		 * master and a peeked pane are both mounted on the same module-global
		 * bus, so `itemId` alone is not an address. Empty (the default, for
		 * callers outside an ItemDetail) disables addressing.
		 */
		hostToken?: string;
		/**
		 * PLAN-2392 3c-iii U1 (TASK-2510). The archive LEVEL of the item whose
		 * `ItemDetail` owns this timeline, threaded from `ItemDetail` exactly as the
		 * attachment surface host takes it (DR-14). Two jobs:
		 *  - LEVEL: while true, every attachment probe goes through the no-store
		 *    revalidation primitive, so an archived parent's genuine 404 lands as
		 *    "missing" and a stale cached `ok` cannot repaint a broken `<img>`.
		 *  - EDGES: false→true drops this item's cached attachment metadata + probe
		 *    marks (so a re-render degrades to the missing path, not a broken image)
		 *    and bumps the lifecycle epoch; true→false re-probes the unresolved set
		 *    no-store so a restore escapes a `missing` cached while archived.
		 * Item scoping is inherent to the prop — no SSE filter changes here, which is
		 * what lets it cover BULK archive/restore (whose `items_bulk_updated` carries
		 * no item_id). Defaults false → byte-identical for every existing caller.
		 */
		parentArchived?: boolean;
		/**
		 * Read-only mirror of the feed, for a SECOND view rendered elsewhere in
		 * the DOM (IDEA-2843). Comments live under the item content while
		 * changes and versions live in the pane's tabs, and one component
		 * cannot be in two places — so this component stays the single owner of
		 * fetching, SSE, pagination and mutations, and hands a host the values
		 * a second `TimelineEntryList` needs to render from the SAME feed.
		 *
		 * Bound rather than fetched again: a second subscription would double
		 * the SSE traffic and give the two views independently stale windows.
		 * `loadMore` is included because pagination is a property of the ONE
		 * feed — a view that can show older entries but not ask for them is a
		 * dead end, and today both tabs page through the same cursor.
		 */
		feed?: TimelineFeed;
		/**
		 * PLAN-2348 U3: ask the server for only these kinds, so pages are spent
		 * on what this instance's views render. Undefined = every kind. Unlike
		 * `visibleKinds` this changes what is FETCHED, so a feed filtered here
		 * cannot serve a view that renders other kinds.
		 */
		fetchKinds?: readonly string[];
		/**
		 * Render nothing: the instance exists to own a feed (fetch, SSE refresh,
		 * pagination) that a host renders elsewhere through `feed`.
		 */
		headless?: boolean;
		/** Heading for this view — it renders a slice, not "the timeline". */
		title?: string;
		/** Empty-state line, phrased for the kinds this view renders. */
		emptyLabel?: string;
	}

	let { wsSlug, username = '', itemSlug, currentContent, currentContentStale = false, items = [], onRestore, itemId, collectionId, frozen = false, restoreFrozen = false, flushBeforeRestore, visibleKinds, hostToken = '', parentArchived = false, feed = $bindable(), fetchKinds, headless = false, title = 'Timeline', emptyLabel = 'No timeline entries yet.' }: Props = $props();
	const scope = workspaceScope();

	// Resolve canEditItem reactively; falls to false if itemId/collectionId
	// aren't supplied (e.g. an older caller). Folds in the master-freeze gate
	// (TASK-2172): while `frozen`, the composer / reply / reaction / delete
	// affordances all disable through this single derived.
	let canEdit = $derived(
		!frozen &&
		(itemId && collectionId
			? scope.canEditItem({ id: itemId, collection_id: collectionId })
			: false)
	);

	let entries: TimelineEntry[] = $state([]);

	// Render-side filter over the one merged feed. The instance stays
	// mounted across filter changes (SSE subscriptions live on) — ItemDetail
	// passes comments only (PLAN-2290 Phase 4, IDEA-2843). undefined = all.
	let visibleEntries = $derived(
		visibleKinds ? entries.filter((e) => visibleKinds.includes(e.kind)) : entries
	);
	let showComposer = $derived(!visibleKinds || visibleKinds.includes('comment'));
	let hasMore: boolean = $state(false);
	// Server-supplied position of the next page; see cursorFrom (BUG-2765).
	let nextCursor: { before: string; before_id: string } | null = $state(null);
	let loading: boolean = $state(false);
	let loadingMore: boolean = $state(false);
	let error: string = $state('');

	// Resolver for `pad-attachment:UUID` references in comment bodies.
	// Metadata (MIME + size) is fetched lazily per UUID via a HEAD probe and
	// cached here; renderMarkdown reads it through the derived resolver so a
	// newly-resolved attachment re-renders its comment inline.
	let attMeta = $state<Map<string, AttachmentMeta>>(new Map());
	let attachmentResolver = $derived((uuid: string) => attMeta.get(uuid) ?? null);

	// In-flight / settled UUIDs — a non-reactive guard so the probe effect
	// fires one HEAD per attachment without re-triggering on attMeta writes.
	const probed = new Set<string>();

	// UUIDs whose last probe did NOT yield metadata — a genuine `missing` (404)
	// or a `transient` failure. Tracked EXPLICITLY because `probed` is
	// non-reactive and a `missing` writes nothing to `attMeta`, so "clear a Set"
	// alone would re-probe nothing on restore (PLAN-2392 3c-iii U1). The restore
	// edge re-probes exactly this set.
	const unresolved = new Set<string>();

	// Deleted UUIDs — the deletion bus's authoritative, latched fact. A HEAD
	// that resolves `ok` AFTER the delete must not repopulate `attMeta`, and the
	// tombstone covers EVERY deleted id, not only ones already cached: a delayed
	// probe for a not-yet-populated id must refuse to write too. Per-id, NOT the
	// epoch — a single deletion must not fence the OTHER attachments' in-flight
	// probes (PLAN-2392 3c-iii U1).
	const tombstoned = new Set<string>();

	// Per-id generation for the attachment-restore re-probe (Undo of a delete).
	// Bumped by every restore signal AND every deletion of the id, so an older
	// re-probe answering after a newer delete (or a newer restore) is dropped:
	// a delete that lands while the re-probe is out wins. Plain, non-reactive.
	const restoreGen = new Map<string, number>();
	function bumpRestoreGen(uuid: string): number {
		const gen = (restoreGen.get(uuid) ?? 0) + 1;
		restoreGen.set(uuid, gen);
		return gen;
	}

	// The per-timeline LIFECYCLE epoch — a plain `let` (non-reactive: read at
	// probe dispatch, checked before write). Bumped by BOTH archive/restore prop
	// edges. `revalidateAttachmentMetadata` invalidates the shared cache map but
	// cannot cancel an already-dispatched promise, so a pre-archive `ok` or a
	// pre-restore `missing` could otherwise overwrite the post-edge state — the
	// epoch fence refuses any authoritative result whose dispatch epoch is stale.
	let lifecycleEpoch = 0;

	// Reactive re-probe trigger. The probe effect tracks this; the restore edge
	// bumps it so the effect re-runs for exactly the unresolved set (clearing the
	// non-reactive `probed` Set alone re-probes nothing — the effect tracks only
	// `entries`).
	let probeNonce = $state(0);

	// Set true by the restore edge just before it bumps `probeNonce`, consumed
	// (and reset) by the probe effect's next run: the restore re-probe must be
	// no-store to ESCAPE a `missing` cached while the parent was archived, even
	// though `parentArchived` is already false again by then. Plain `let`,
	// read/written only under `untrack` — never a tracked-scope self-write.
	let pendingRestoreNoStore = false;

	// The attachment UUIDs referenced by the current comment/reply bodies. One
	// definition, shared by the probe effect and the archive/restore edges so
	// each targets exactly this item's attachments.
	function referencedAttachmentIds(): Set<string> {
		const ids = new Set<string>();
		for (const entry of entries) {
			if (entry.kind !== 'comment' || !entry.comment) continue;
			for (const id of attachmentRefsIn(entry.comment.body)) ids.add(id);
			for (const reply of entry.comment.replies ?? []) {
				for (const id of attachmentRefsIn(reply.body)) ids.add(id);
			}
		}
		return ids;
	}

	function probeAttachment(uuid: string, noStore: boolean) {
		if (probed.has(uuid)) return;
		probed.add(uuid);
		// Capture the workspace identity AND the lifecycle epoch before the HEAD.
		// `attMeta` is a workspace-scoped attachment cache; ItemDetail reuses this
		// panel across a no-{#key} item switch (its wsSlug/itemSlug props just
		// change), so a probe resolving after a workspace switch must NOT write the
		// old workspace's metadata into the new item's cache (TASK-2112). The epoch
		// is the same discipline for archive/restore (PLAN-2392 3c-iii U1).
		const reqWs = wsSlug;
		const reqEpoch = lifecycleEpoch;
		// IDENTITY fence (BUG-3105). The probe is a HEAD made with the CALLER's
		// credentials, so an `ok` belongs to whoever could read the row when it
		// was asked. Neither the workspace nor the epoch moves on a sign-out.
		// A `.then` continuation, which the population guard does not model
		// (its declared gap (f)), so this one was found by enumeration.
		const isSameIdentity = authStore.identityFence();
		// LEVEL rule: while the parent is archived (or forced by a restore edge),
		// bypass the shared module cache with a no-store revalidation so a stale
		// cached `ok` cannot repaint a broken `<img>` and a genuine 404 lands as
		// missing honestly. Otherwise the plain, cache-sharing HEAD.
		const urlFor = (id: string, variant?: 'thumb-sm' | 'thumb-md' | 'original') =>
			attachmentDownloadUrl(wsSlug, id, variant);
		const probe = noStore
			? revalidateAttachmentMetadata(wsSlug, uuid, urlFor, { cache: 'no-store' })
			: fetchAttachmentMetadata(wsSlug, uuid, urlFor);
		probe.then((m) => {
			// A delete (tombstone) or a workspace switch makes this answer
			// irrelevant — ignore it entirely.
			if (tombstoned.has(uuid)) return;
			if (reqWs !== wsSlug) return;
			// Released rather than latched: the next identity's own probe may
			// answer differently, so the id must stay eligible for it.
			if (!isSameIdentity()) {
				probed.delete(uuid);
				return;
			}
			// A transient failure (5xx / network) is not evidence about the row,
			// and the helper deliberately doesn't cache it — so drop the probed
			// mark, leaving the attachment eligible again on the NEXT run of the
			// probe effect (a new comment, an edit, a remount, a restore bump). It
			// does not schedule a retry of its own (PLAN-2392 DR-17).
			if (m.status === 'transient') {
				probed.delete(uuid);
				unresolved.add(uuid);
				return;
			}
			// An authoritative ok/missing that lands AFTER a lifecycle edge must
			// not overwrite the post-edge state (the epoch fence).
			if (reqEpoch !== lifecycleEpoch) return;
			if (m.status !== 'ok') {
				// `missing` is authoritative: latch it unresolved and clear any
				// stale entry so the renderer degrades to the missing placeholder.
				unresolved.add(uuid);
				if (attMeta.has(uuid)) {
					const next = new Map(attMeta);
					next.delete(uuid);
					attMeta = next;
				}
				return;
			}
			unresolved.delete(uuid);
			const next = new Map(attMeta);
			// filename is left empty — the markdown alt text is the chip/img
			// label, and renderAttachmentImage only falls back to filename
			// when alt is blank.
			// `derived` carries the server's answer about thumbnail availability
			// (BUG-2964); `'unknown'` becomes `undefined` so the renderer falls back
			// to the old MIME-prefix behaviour against an older server.
			next.set(uuid, {
				id: uuid,
				mime_type: m.mime,
				filename: '',
				size_bytes: m.size,
				derived_variants: m.derived === 'unknown' ? undefined : m.derived
			});
			attMeta = next;
		});
	}

	// Probe every attachment referenced by a comment or reply as the timeline
	// loads / changes. Tracks `entries` (new/edited comments) and `probeNonce`
	// (the restore re-probe trigger). `parentArchived` is read NON-reactively:
	// the LEVEL is a dispatch-time decision, and the archive/restore EDGES are
	// owned by the dedicated edge effect below — reading it reactively here would
	// re-run (and needlessly re-probe) on every lifecycle flip.
	$effect(() => {
		void probeNonce;
		const ids = referencedAttachmentIds();
		untrack(() => {
			const noStore = parentArchived === true || pendingRestoreNoStore;
			pendingRestoreNoStore = false;
			for (const id of ids) probeAttachment(id, noStore);
		});
	});

	// External attachment deletion (the app-wide bus, PLAN-2382). Drop the cached
	// entry AND its probe mark so the comment-HTML renderer re-renders the
	// reference through the missing path, and TOMBSTONE the id so an in-flight
	// HEAD that resolves `ok` after the delete can't repopulate it. Self-broadcast
	// is idempotent (the deleting surface already reconciled).
	$effect(() => {
		return registerAttachmentDeletionListener((uuid) => {
			if (!uuid) return;
			tombstoned.add(uuid);
			if (restoreGen.has(uuid)) bumpRestoreGen(uuid);
			probed.delete(uuid);
			unresolved.delete(uuid);
			if (attMeta.has(uuid)) {
				const next = new Map(attMeta);
				next.delete(uuid);
				attMeta = next;
			}
		});
	});

	// Attachment restore (Undo of a delete). The signal is not a verdict: the
	// tombstone and the missing state stay until a no-store re-probe answers
	// `ok`, and a `missing` / `transient` answer changes nothing. Only ids this
	// timeline holds state for are re-asked; an id it never saw probes fresh
	// when referenced (the announce dropped the shared cached answer).
	$effect(() => {
		return registerAttachmentRestoredListener((event) => {
			const uuid = event.attachmentId;
			if (event.workspaceSlug !== wsSlug) return;
			if (!tombstoned.has(uuid) && !unresolved.has(uuid)) return;
			const gen = bumpRestoreGen(uuid);
			const reqWs = wsSlug;
			const reqEpoch = lifecycleEpoch;
			const isSameIdentity = authStore.identityFence();
			const urlFor = (id: string, variant?: 'thumb-sm' | 'thumb-md' | 'original') =>
				attachmentDownloadUrl(reqWs, id, variant);
			void revalidateAttachmentMetadata(reqWs, uuid, urlFor, { cache: 'no-store' }).then((m) => {
				if (restoreGen.get(uuid) !== gen) return;
				if (reqWs !== wsSlug || reqEpoch !== lifecycleEpoch || !isSameIdentity()) return;
				if (m.status !== 'ok') return;
				tombstoned.delete(uuid);
				unresolved.delete(uuid);
				probed.add(uuid);
				const next = new Map(attMeta);
				next.set(uuid, {
					id: uuid,
					mime_type: m.mime,
					filename: '',
					size_bytes: m.size,
					derived_variants: m.derived === 'unknown' ? undefined : m.derived
				});
				attMeta = next;
			});
		});
	});

	// Archive/restore LIFECYCLE edges (PLAN-2392 3c-iii U1 / DR-14). Threaded as a
	// PROP from ItemDetail rather than an SSE subscription: the bulk
	// archive/restore endpoints emit `items_bulk_updated` with NO item_id (routed
	// only to sync_required), which a timeline-side item_archived/item_restored
	// filter would miss — but ItemDetail reconciles `deleted_at` through BOTH the
	// per-item events and the bulk sync path, and passes the settled level down.
	// Edge-triggered off a LATCHED previous value (plain `let` + untrack — a
	// $state read+written in one effect aborts its flush, CONVE-1688). Seeded from
	// the initial prop so a mount on an already-archived item is a LEVEL, not an
	// edge (the LEVEL rule in the probe effect covers it).
	let prevArchived = untrack(() => parentArchived === true);
	$effect(() => {
		const archived = parentArchived === true;
		untrack(() => {
			if (archived === prevArchived) return;
			prevArchived = archived;
			lifecycleEpoch += 1;
			// Every id this timeline holds ANY state for — referenced by the current
			// comments, cached in `attMeta`, probed, or latched unresolved. BOTH edges
			// reconcile over this whole set, not just the currently-referenced ids: an
			// attachment resolved-then-unreferenced (or a probe still in flight) keeps
			// `attMeta`/`probed` state that a later re-reference would otherwise replay
			// — a stale `ok` painting a broken `<img>` against an archived parent, or a
			// stale probe mark skipping the restore re-probe. All of
			// `attMeta`/`probed`/`unresolved` describe THIS
			// timeline instance's own probes (UUIDs are globally unique), so the union
			// never misattributes an entry to another item. After a no-{#key} workspace
			// switch the union may still carry a PRIOR workspace's id (attMeta persists
			// across the switch by design); discarding it from THIS instance's caches is
			// benign (it re-probes on switch-back), and the shared-cache invalidate below
			// keys on the CURRENT `wsSlug`, so a foreign id hits a `wsSlug:id` key that
			// never exists — a no-op that correctly leaves the other workspace's (still
			// valid) cache entry untouched.
			const referenced = referencedAttachmentIds();
			const tracked = new Set<string>(referenced);
			for (const id of attMeta.keys()) tracked.add(id);
			for (const id of probed) tracked.add(id);
			for (const id of unresolved) tracked.add(id);
			if (archived) {
				// false→true: a cached `ok` renders a plain `<img>` with no error bridge
				// to the missing presentation, so ANY tracked entry against the archived
				// parent would show a BROKEN image on (re-)render. Drop every cached
				// entry + probe mark and invalidate the shared cache so a re-render /
				// re-reference goes through the no-store probe → missing path honestly.
				// Already-painted thumbs keep their decoded bytes until re-render (the
				// DR-14 posture); no eager re-probe.
				for (const id of tracked) {
					probed.delete(id);
					unresolved.add(id);
					invalidateAttachmentMetadata(wsSlug, id);
				}
				// `tracked` ⊇ every `attMeta` key, so this drops exactly the tracked
				// cached entries — i.e. all of them.
				if (attMeta.size) attMeta = new Map();
			} else {
				// true→false: re-probe every NOT-yet-resolved tracked id NO-STORE so a
				// `missing` cached while archived is escaped; leave resolved `ok` entries
				// alone (they survive archive, and re-probing them would be a redundant
				// HEAD). Clearing the probe mark + invalidating for a not-currently-
				// referenced id too is what lets a re-reference AFTER the restore
				// re-probe instead of skipping on a stale probe mark / stale cached
				// `missing`. The probe effect iterates only
				// CURRENTLY-referenced ids, so bump the reactive nonce (which forces this
				// run no-store) when a referenced id needs re-probing; the rest re-probe
				// when they are next referenced.
				let bump = false;
				for (const id of tracked) {
					if (attMeta.has(id)) continue;
					probed.delete(id);
					unresolved.add(id);
					invalidateAttachmentMetadata(wsSlug, id);
					if (referenced.has(id)) bump = true;
				}
				if (bump) {
					pendingRestoreNoStore = true;
					probeNonce += 1;
				}
			}
		});
	});

	let entryListEl: HTMLElement | undefined = $state();
	// The rendered section, searched by revealComment (TASK-5031).
	let sectionEl: HTMLElement | undefined = $state();

	// STALE-ACTIVATION FENCE (T4a, TASK-2489). The timeline is reused across a
	// no-`{#key}` item / workspace switch, so a thumbnail activated after a switch
	// must not emit against the new view. `paint` records the (ws, item) whose
	// thumbnails are on screen — re-recorded only when `entries` actually change
	// (a bare view change without a reload keeps the old paint), so `isCurrent()`
	// at emit refuses a stale click. The captured `workspaceSlug` on the event is
	// the same DR-16 protection carried onto the wire.
	const timelineView = viewIdentity(() => ({ ws: wsSlug, item: itemSlug }));
	const paint = createPaintFence(timelineView);
	$effect(() => {
		void entries;
		// Capture the view NON-reactively: this must fire only when the rendered
		// entries change (a current load set them), never on a bare `wsSlug` change
		// that has not yet reloaded — that is the window a stale click lives in.
		untrack(() => paint.record(timelineView.capture()));
	});

	/**
	 * The DR-16 open gate, applied to ONE rendered thumbnail (TASK-2431).
	 *
	 * Returns the viewer's own record for an `<img data-attachment-id>`, or
	 * null when that image may not be opened. Null is the answer in two
	 * different situations and deliberately does not distinguish them:
	 *
	 *  - the MIME is known and is not on the allowlist. `image/svg+xml` is the
	 *    one that matters — SVG carries active content, and the markdown
	 *    renderer emits an `<img>` for ANY `image/*` (`markdown/attachments.ts`
	 *    `isImageMime`), which is the correct decision for RENDERING and the
	 *    wrong one for OPENING. That difference is the whole reason this
	 *    function exists rather than a `startsWith('image/')` test.
	 *  - the MIME is not known yet. Fail SAFE: an unresolved probe is not
	 *    evidence that a file is a PNG. It costs nothing, because an image
	 *    whose metadata has not resolved is not rendered as an `<img>` at all
	 *    (the renderer shows a "missing" placeholder until `attMeta` has the
	 *    row), so there is no cold-start case where this refuses something the
	 *    user can see and could previously open. A later probe re-runs the
	 *    semantics effect below and the thumbnail becomes clickable then.
	 *
	 * Read straight off the CACHED metadata — never a fresh HEAD per click.
	 * `attMeta` is the same map the renderer resolved the image through, so the
	 * gate and the picture on screen are answering from one source.
	 */
	function viewerImageFor(el: HTMLElement): LightboxImage | null {
		const id = el.getAttribute('data-attachment-id') ?? '';
		if (!id) return null;
		const meta = attMeta.get(id);
		if (!meta || !canOpenInViewer(meta.mime_type)) return null;
		return {
			id,
			alt: el.getAttribute('alt') ?? '',
			// The probe leaves filename empty (see probeAttachment) and HEAD
			// carries no intrinsic dimensions, so most of these are null here.
			// That is what nullable means on this type; the strip fills them.
			filename: meta.filename || null,
			mime_type: meta.mime_type,
			size_bytes: meta.size_bytes ?? null,
			width: meta.width ?? null,
			height: meta.height ?? null,
		};
	}

	/**
	 * Open the viewer on an activated thumbnail, with its siblings in the same
	 * comment/reply body so ←/→ can page them.
	 *
	 * THE WHOLE LIST IS GATED, not just the clicked image (TASK-2431). Before
	 * this, the set was built from every `img[data-attachment-id]` in scope with
	 * no MIME consulted at all, so opening a safe PNG and pressing → could land
	 * on an SVG: gating the click alone is not a gate.
	 *
	 * And the index is derived from the clicked attachment's ID, not from its
	 * position among the DOM elements — filtering reindexes everything after the
	 * first refusal, so a DOM index would silently open the wrong image. When the
	 * clicked image is itself refused it is not in the list, `findIndex` returns
	 * -1, and nothing opens.
	 */
	function openLightboxFromImg(imgEl: HTMLElement): boolean {
		// ENTRY fence (T4a): a thumbnail activated after a view switch must not emit.
		if (!paint.isCurrent()) return false;
		const clickedId = imgEl.getAttribute('data-attachment-id') ?? '';
		if (!clickedId) return false;
		const scope = imgEl.closest('.comment-body, .reply-body') ?? imgEl.parentElement;
		const els = scope
			? Array.from(scope.querySelectorAll<HTMLElement>('img[data-attachment-id]'))
			: [imgEl];
		const list = els
			.map((el) => viewerImageFor(el))
			.filter((x): x is LightboxImage => x !== null);
		// A body can legitimately embed the same attachment twice; the first
		// occurrence wins, which shows the image the user asked for.
		const index = list.findIndex((x) => x.id === clickedId);
		if (index < 0) return false;
		// Emit on the surface channel (T4a) — the host owns the mount. The set + its
		// index ARE the capture (the notify snapshots them); `workspaceSlug` is
		// captured here so the host serves this view's images from this workspace.
		const target = list[index];
		notifyAttachmentSurfaceOpen({
			attachmentId: clickedId,
			workspaceSlug: wsSlug,
			itemId: itemId ?? '',
			hostToken,
			images: list,
			index,
			invoker: imgEl,
			filename: target.filename,
			mime_type: target.mime_type,
			size_bytes: target.size_bytes,
		});
		return true;
	}

	// BOTH activation routes go through the one gated opener — a filter applied
	// to the mouse path only would be no filter at all.
	//
	// `preventDefault` is now conditional on actually opening: swallowing the
	// event for a thumbnail the viewer refuses would leave the click doing
	// nothing at all, including whatever the surrounding markup would have done
	// with it.
	/**
	 * The image this delegated event is about, or null when the event is not
	 * ours to act on.
	 *
	 * The entry list contains LIVE CommentEditor instances, whose inline images
	 * are AttachmentImage NodeViews that own their own activation, semantics and
	 * propagation (TASK-2432). They render the same `img[data-attachment-id]`
	 * this selector matches, so without the ownership check this delegation acts
	 * on elements belonging to another component — see `isEditorOwnedImage` for
	 * the two failures that produced.
	 */
	function delegatedThumb(e: Event): HTMLElement | null {
		const imgEl = (e.target as HTMLElement | null)?.closest(
			'img[data-attachment-id]'
		) as HTMLElement | null;
		if (!imgEl || isEditorOwnedImage(imgEl)) return null;
		return imgEl;
	}

	function onThumbClick(e: MouseEvent) {
		const imgEl = delegatedThumb(e);
		if (!imgEl) return;
		if (openLightboxFromImg(imgEl)) e.preventDefault();
	}

	function onThumbKeydown(e: KeyboardEvent) {
		if (e.key !== 'Enter' && e.key !== ' ') return;
		// A modified key is a shortcut, not an activation — the same guard the
		// NodeView carries. Cmd/Ctrl+Enter is CommentEditor's submit binding.
		if (e.ctrlKey || e.metaKey || e.altKey || e.shiftKey) return;
		const imgEl = delegatedThumb(e);
		if (!imgEl) return;
		// Space would otherwise scroll the page — but only suppress it when the
		// key actually did something.
		if (openLightboxFromImg(imgEl)) e.preventDefault();
	}

	// Delegated click + keydown on the entry list (rather than declarative
	// handlers on the static container, which the a11y lint would flag).
	$effect(() => {
		const el = entryListEl;
		if (!el) return;
		el.addEventListener('click', onThumbClick);
		el.addEventListener('keydown', onThumbKeydown);
		return () => {
			el.removeEventListener('click', onThumbClick);
			el.removeEventListener('keydown', onThumbKeydown);
		};
	});

	// Inline attachment images come from sanitized {@html}, so we can't wrap
	// them in a <button> at render time. Instead make each one a focusable,
	// announced control imperatively so keyboard users can open the lightbox.
	// Depends on BOTH `entries` (new comments) AND `attMeta` (an image only
	// renders as an <img> once its metadata resolves — before that it's a
	// "missing" placeholder span — so the pass must re-run on resolution).
	//
	// THE SEMANTICS ARE CONDITIONAL ON THE SAME GATE THE OPENER USES
	// (TASK-2431). Previously every `image/*` thumbnail got `role="button"`, a
	// tabindex and a "View image" name; with the opener now refusing the ones
	// outside the allowlist, that would leave an SVG as a focus stop announced
	// as a button whose activation does nothing — a worse outcome than the hole
	// it replaces, and the reason this pass has to be able to take semantics
	// BACK OFF an element (a probe can resolve a MIME that turns a thumbnail
	// from viewable-by-assumption into refused).
	$effect(() => {
		// `visibleEntries`, NOT `entries`: a caller's `visibleKinds`
		// filters the rendered set without refetching, so flipping away from
		// comments and back DESTROYS and rebuilds every comment card while
		// `entries` never changes. Tracking the raw list left those rebuilt
		// images mouse-openable (the delegated listeners live on the container,
		// which survives) but with no role, no tabindex and no name — openable
		// by mouse only, which is the dead-control failure in its other
		// direction. Reading the derived also reads `entries`,
		// so nothing is lost by not naming it too.
		void visibleEntries;
		void attMeta;
		const el = entryListEl;
		if (!el) return;
		// The DOM pass is deferred a tick, so it can land after an item /
		// workspace switch has already replaced what it was written for. Nothing
		// it does is destructive, but a cancelled continuation is the local house
		// rule for every await-then-write here (TASK-2112).
		let cancelled = false;
		tick().then(() => {
			if (cancelled) return;
			for (const img of el.querySelectorAll<HTMLElement>('img[data-attachment-id]')) {
				// A live editor's NodeView owns its own semantics (TASK-2432) and
				// `attMeta` is probed from SAVED bodies only — so every image in a
				// DRAFT comment looks unresolved here, and this pass would strip
				// the role/tabindex the NodeView just set.
				if (isEditorOwnedImage(img)) continue;
				if (viewerImageFor(img) === null) {
					img.removeAttribute('role');
					img.removeAttribute('tabindex');
					img.removeAttribute('aria-label');
					continue;
				}
				if (img.getAttribute('role') === 'button') continue;
				img.setAttribute('role', 'button');
				img.setAttribute('tabindex', '0');
				const alt = img.getAttribute('alt');
				img.setAttribute('aria-label', alt ? `View image: ${alt}` : 'View attachment image');
			}
		});
		return () => {
			cancelled = true;
		};
	});

	// Current user ID for reaction toggle — read from the global auth store.
	let currentUserId = $derived(authStore.userId);

	// Whether this mount has issued its first load; revealComment (TASK-5031)
	// waits for it. Plain let: no effect reads it.
	let loadStarted = false;

	async function loadTimeline() {
		loadStarted = true;
		// Capture the request identity (item + workspace) BEFORE the await.
		// ItemDetail reuses this panel across a no-{#key} item switch (its
		// itemSlug/wsSlug props just change), so a slower A load must NOT
		// overwrite B's entries / error / spinner (TASK-2112).
		const reqSlug = itemSlug;
		const reqWs = wsSlug;
		// IDENTITY fence (BUG-3105). The capture above is a NAVIGATION fence: it
		// asks whether the view still shows the same item in the same workspace.
		// Neither value moves when the SIGNED-IN USER changes on the same item,
		// which is the whole defect — a timeline is per-item, per-user REST data
		// (own reactions, own edit affordances, comments visible to that user),
		// so the previous identity's feed would paint into the next one's view.
		const isSameIdentity = authStore.identityFence();
		loading = true;
		error = '';
		// Paging state belongs to the page-1 fetch below and is unknown until
		// it lands. Clearing it BEFORE the await matters because the entries
		// from the previous load stay on screen while this one is in flight
		// (`{#if !loading || entries.length > 0}`), so Load More is still
		// clickable — and its cursor would be the OLD item's position sent
		// against the NEW one. This function replaces entries
		// with page 1 when it resolves anyway, so there is no deeper paging
		// state being thrown away that would have survived.
		nextCursor = null;
		hasMore = false;
		// A paging request in flight belongs to the view being replaced. Its
		// own cleanup is guarded on item + workspace, so if it resolves while the reader
		// is on another item nothing ever clears this and the button comes
		// back permanently disabled.
		loadingMore = false;
		const ticket = ++viewDispatch;
		// Whether this request owns the view right now: it either WROTE (in
		// which case it also moved the high-water mark, so a bare comparison
		// against that mark would read as stale — the trap the first version
		// of this fell into, blocking its own spinner clear and leaving an
		// empty page under a permanent one) or nothing newer has written since
		// it started.
		let owned = false;
		try {
			const resp: TimelineResponse = fetchKinds
				? await api.timeline.list(reqWs, reqSlug, { kinds: fetchKinds })
				: await api.timeline.list(reqWs, reqSlug);
			if (reqSlug !== itemSlug || reqWs !== wsSlug) return;
			if (!isSameIdentity()) return;
			if (ticket <= viewApplied) return;
			owned = true;
			viewApplied = ticket;
			entries = resp.entries;
			hasMore = resp.has_more;
			nextCursor = cursorFrom(resp, resp.entries);
		} catch (err: any) {
			if (reqSlug !== itemSlug || reqWs !== wsSlug) return;
			// The error string is a commit too — a failure belonging to the
			// previous identity's request must not surface in the next one's view.
			if (!isSameIdentity()) return;
			// A newer load or refresh has landed since; its error state, or
			// its success, is the one that counts.
			if (!owned && ticket <= viewApplied) return;
			error = err?.message ?? 'Failed to load timeline';
		} finally {
			// Item/workspace AND ownership: a stale request's cleanup must not clear
			// the spinner a newer one owns.
			if (reqSlug === itemSlug && reqWs === wsSlug && (owned || ticket > viewApplied)) {
				loading = false;
			}
		}
	}

	/**
	 * Where the next page starts. The SERVER decides this (BUG-2765): it
	 * over-fetches per source and drops rows that cannot render, so a page can
	 * carry fewer entries than the rows it consumed — or none, with more
	 * history behind them. Deriving the cursor from the last rendered entry
	 * then either cannot be done (an empty page) or does not advance (a page
	 * whose rows all dropped), and the same window is requested forever.
	 *
	 * The fallback to the last entry is for a server that predates the field;
	 * it is exactly what this component did before, including its wedge.
	 */
	function cursorFrom(
		resp: TimelineResponse,
		known: TimelineEntry[]
	): { before: string; before_id: string } | null {
		if (!resp.has_more) return null;
		if (resp.next_before && resp.next_before_id) {
			return { before: resp.next_before, before_id: resp.next_before_id };
		}
		const last = known[known.length - 1];
		return last ? { before: last.created_at, before_id: last.id } : null;
	}

	/**
	 * How many pages one press of Load More may walk through while every row
	 * comes back droppable. This is a UX bound, not the fix: the cursor above
	 * is what makes paging complete, and a single hop is already correct. It
	 * exists so a user crossing a long run of `read` activity sees entries
	 * appear rather than a spinner and nothing, and it is small so a
	 * pathological item cannot turn one click into an unbounded request fan.
	 */
	// Mirror the feed out for a host-rendered second view (IDEA-2843).
	//
	// Writes `feed`, reads everything else — no self-write, so this cannot
	// abort its own flush. A fresh object per change is deliberate: the host
	// holds it in `$state`, and identity change is what tells it to re-render.
	// `loadMore` rides along because pagination belongs to the ONE feed; a
	// second view that can show older entries but not ask for them is a dead
	// end, and both tabs page through the same cursor today.
	$effect(() => {
		feed = { entries, loading, error, hasMore, loadingMore, loadMore };
	});

	const MAX_EMPTY_HOPS = 5;

	/**
	 * The server's own ordering: created_at descending, id descending as the
	 * tie-break. Applied wherever entries from two fetches are combined, since
	 * neither side can assume the other's are strictly older or strictly newer
	 * — the paging cursor deliberately re-covers ground, and a structured note
	 * can carry a backdated timestamp.
	 *
	 * Compared as INSTANTS, not as strings. Every timestamp this endpoint
	 * emits is currently whole-second — the store writes RFC3339 seconds and
	 * the handler truncates the structured kinds' hand-written ones to match —
	 * so a string comparison would work TODAY. It is not what the ordering
	 * means, though, and nothing enforces the uniform precision it depends on:
	 * lexicographically `…:05.123Z` sorts BEFORE `…:05Z`, so the day one
	 * writer stops truncating, a string sort silently reorders. Correcting a
	 * claim this comment used to make: sub-second values are not reachable
	 * from the current server (BUG-2773).
	 */
	function byNewestFirst(list: TimelineEntry[]): TimelineEntry[] {
		return [...list].sort((a, b) => {
			const at = new Date(a.created_at).getTime();
			const bt = new Date(b.created_at).getTime();
			if (at !== bt) return bt - at;
			return a.id < b.id ? 1 : a.id > b.id ? -1 : 0;
		});
	}

	/**
	 * Combines entries from two fetches. The server nests a reply only when its
	 * parent is on the same page, so one fetch can hold a reply under its parent
	 * and another hold it as an entry of its own. The entry wins; the nested
	 * copy is dropped so the reply shows once.
	 */
	function mergeEntries(list: TimelineEntry[]): TimelineEntry[] {
		const ids = new Set(list.map((e) => e.id));
		return byNewestFirst(list).map((e) =>
			e.comment?.replies?.some((r) => ids.has(r.id))
				? { ...e, comment: { ...e.comment, replies: e.comment.replies.filter((r) => !ids.has(r.id)) } }
				: e
		);
	}

	/**
	 * `forKinds` is the CALLER's view filter (IDEA-2843).
	 *
	 * The hop loop below used to stop as soon as a page added any entry of any
	 * kind. One feed now serves views that render different kinds, so a page of
	 * pure comments ends the loop having added nothing to a changes view — a
	 * button that visibly does nothing. Whoever pressed the button says what
	 * counts as progress; it defaults to this component's own `visibleKinds`,
	 * which is what its own button wants.
	 *
	 * MAX_EMPTY_HOPS still bounds the walk, so a filter that matches nothing
	 * left in the feed costs a fixed number of pages, not the whole timeline.
	 */
	async function loadMore(forKinds?: readonly string[]) {
		if (loadingMore || !nextCursor) return;
		// Capture the item + workspace before the await so a switch mid-flight can't append
		// A's older page onto B's entries (TASK-2112).
		const reqSlug = itemSlug;
		const reqWs = wsSlug;
		// IDENTITY fence (BUG-3105), checked on EVERY hop below rather than once:
		// this handler awaits inside a loop, so a sign-out between hop 2 and hop 3
		// would otherwise append the previous identity's older page onto the next
		// identity's entries. The capture is taken once, at handler entry.
		const isSameIdentity = authStore.identityFence();
		loadingMore = true;
		// A successful page clears a previous failure. Without this the banner
		// outlives the problem and sits next to the entries it claims did not
		// load — newly visible because the error is mirrored to the tabs now.
		error = '';
		try {
			for (let hop = 0; hop < MAX_EMPTY_HOPS && nextCursor; hop++) {
				// Fence the DISPATCH, not just the merge (BUG-3105). Hop 0 runs
				// under the caller's identity, but every later hop is reached
				// across the previous hop's await, so the back edge of this loop is
				// itself a suspension point: without this, a sign-out mid-walk
				// would issue the next page request on behalf of a user who is
				// gone. The check below the await guards the COMMITS; this one
				// guards the SEND, and they are different moments.
				if (!isSameIdentity()) return;
				const cursor = nextCursor;
				// A refresh applying while this page is in flight makes the
				// page STALE: it was assembled before the refresh and can
				// still contain an entry the refresh has since removed as
				// deleted, which appending would put back on screen.
				// Discard such a page rather than merge it — the
				// cursor is untouched, so the button is still there and the
				// next click fetches the same page against the current view.
				const appliedAtDispatch = viewApplied;
				const resp: TimelineResponse = await api.timeline.list(reqWs, reqSlug, {
					before: cursor.before,
					before_id: cursor.before_id,
					...(fetchKinds ? { kinds: fetchKinds } : {})
				});
				if (reqSlug !== itemSlug || reqWs !== wsSlug) return;
				if (!isSameIdentity()) return;
				if (viewApplied !== appliedAtDispatch) return;
				// Deduplicate by ID to handle boundary overlap from <= queries,
				// and because the server's cursor can deliberately re-cover rows
				// an earlier page already rendered (see cursorFrom).
				const existingIds = new Set(entries.map((e) => e.id));
				const newEntries = resp.entries.filter((e) => !existingIds.has(e.id));
				// Merge, do not concatenate. The server's cursor deliberately
				// re-covers ground when one source's window ran out before
				// another's, so a later page can carry entries NEWER than the
				// oldest one already shown — appending those would print them
				// below it. Same order the server sorts by:
				// created_at descending, id descending as the tie-break.
				//
				// Ordering lives in byNewestFirst, which compares instants
				// rather than strings — see the note there, including the
				// correction that sub-second timestamps are not reachable from
				// today's server.
				entries = mergeEntries([...entries, ...newEntries]);
				hasMore = resp.has_more;
				nextCursor = cursorFrom(resp, entries);
				// Stop as soon as the press produced something THE CALLER can see.
				// Counting every kind is what made this a dead button on a
				// filtered view.
				const wanted = forKinds ?? visibleKinds;
				const newVisible = wanted
					? newEntries.filter((e) => wanted.includes(e.kind))
					: newEntries;
				if (newVisible.length > 0) break;
				// A cursor that did not move cannot make progress, so asking
				// again would only repeat this request. Reachable against a
				// server that predates next_before: the fallback re-derives
				// the same last entry every time, and without this the hop
				// loop turns one click into five identical requests instead of
				// the single one this component used to make.
				if (
					nextCursor &&
					nextCursor.before === cursor.before &&
					nextCursor.before_id === cursor.before_id
				) {
					break;
				}
			}
		} catch (err: any) {
			if (reqSlug !== itemSlug || reqWs !== wsSlug) return;
			if (!isSameIdentity()) return;
			error = err?.message ?? 'Failed to load more';
		} finally {
			if (reqSlug === itemSlug && reqWs === wsSlug) loadingMore = false;
		}
	}

	/**
	 * The view the currently painted timeline belongs to. Plain `let` + untrack,
	 * NOT `$state`: the effect below both reads and writes it, and a `$state`
	 * read inside its own writing effect self-depends, aborts the flush and
	 * silently strands unrelated reactivity (CONVE-1688). Seeded from the
	 * initial props so a fresh mount is not treated as a switch — there is
	 * nothing to tear down on the first run.
	 */
	// The two parts are joined with a separator that cannot occur in a slug,
	// so no pair of (workspace, item) values can collide into one key.
	$effect(() => {
		void wsSlug;
		void itemSlug;
		// A→B LIFECYCLE (TASK-2431 / T4a). This component is reused across an item /
		// workspace switch (no `{#key}`). The open surface is the HOST's now, and it
		// closes on the resource switch (T4a), so the timeline no longer clears a
		// `lightbox` of its own — a stale click is refused by the `paint` fence at
		// emit, and a stale OPEN is closed by the host.
		//
		// `attMeta` is deliberately NOT cleared on the switch. It is keyed by a bare
		// uuid where the shared HEAD cache is keyed `ws:uuid`, which looks like a
		// workspace-scoped cache leaking across the switch — but an attachment id is
		// a UUID belonging to exactly one workspace, so an entry can only ever answer
		// for the id it describes. Clearing it would buy nothing and cost something
		// real: the probe effect refills it only when `entries` next changes, so a
		// FAILED load after the switch would leave every already-rendered image
		// permanently un-openable for the rest of the mount.
		loadTimeline();
	});

	// Comment/reaction events refresh on a 500ms debounce. item_updated does NOT
	// join that path: it fires on every item PATCH, including the collab tab's
	// ~5s content flush, and refreshing on each one caused visible shakiness and
	// rate-limit errors from rapid SSE replay. It gets its own THROTTLED path
	// below instead (BUG-3160) — see `updatedRefresh`.
	//
	// The `note` / `decision` kinds (BUG-2301) inherit this deliberately. They
	// are written by `pad item note` / `pad item decide`, which PATCH the item
	// and so emit `item_updated` — an open History tab will not show a new one
	// until the next natural refresh. That is the same staleness version
	// entries have always had, and these kinds have no web writer at all, so no
	// user performs the action and then waits on this view. Flagged twice in
	// review and declined twice: admitting `item_updated` HERE would trade a
	// bounded, documented staleness for the shakiness and rate-limit errors
	// this exclusion exists to prevent. BUG-3160 closed that staleness without
	// reopening them, through the throttled path below.
	const relevantEvents = new Set([
		'comment_created',
		'comment_updated',
		'comment_deleted',
		'reaction_added',
		'reaction_removed'
	]);

	// Debounce SSE-driven refreshes so rapid-fire event replays (e.g. on
	// page reconnect) don't hammer the timeline endpoint.
	let sseRefreshTimer: ReturnType<typeof setTimeout> | undefined;
	/** Backoff before the single retry a failed SSE refresh gets (BUG-2508). */
	const SSE_REFRESH_RETRY_MS = 2000;
	/** Set by onDestroy; checked by every continuation that outlives the mount. */
	let destroyed = false;
	/**
	 * Request ordering for everything that can REPLACE what is on screen — a
	 * full reload or an SSE refresh. `viewDispatch` hands each one a unique
	 * increasing ticket at dispatch; `viewApplied` is the highest ticket that
	 * has actually WRITTEN. A response may write only if its ticket beats
	 * `viewApplied`, and then owns it.
	 *
	 * Two counters rather than one, because one cannot express both halves and
	 * each single-counter version failed a different way:
	 * counting DISPATCHES let a refresh that then FAILED invalidate an
	 * in-flight reload, leaving its good response discarded; counting APPLIES
	 * let an OLDER response landing first claim the view and discard the newer
	 * one behind it. Ticket-versus-high-water gives newest-wins among
	 * concurrent responses AND costs nothing for a request that never lands.
	 *
	 * Plain `let`s, not `$state`: read and written inside the same
	 * continuations, and a `$state` written by an effect that also reads it
	 * self-invalidates (CONVE-1688).
	 */
	let viewDispatch = 0;
	let viewApplied = 0;


	// Named rather than inline so the failure path can re-invoke it once. The
	// `isRetry` flag is what bounds that to ONE extra attempt.
	async function refreshFromSSE(isRetry = false) {
		if (destroyed) return;
		// Capture the item + workspace before the await — this same panel instance
		// serves the next item after a no-{#key} switch, so a debounced
		// refresh resolving late must not merge A's entries into B (TASK-2112).
		const reqSlug = itemSlug;
		const reqWs = wsSlug;
		// IDENTITY fence (BUG-3105). An SSE-driven refresh is the path most likely
		// to be in flight across a sign-out, because nothing the reader does
		// dispatches it — it fires on a server event and on a 2s retry timer, so
		// it can be mid-await at an instant no user action marks.
		const isSameIdentity = authStore.identityFence();
		// FRESHNESS, not just item/workspace. The navigation check below catches
		// a switch, but two refreshes of the SAME item can be in flight at
		// once — the retry path fires 2s after a failure while a newly
		// debounced one is already running — and they can resolve out of
		// order. An older response applying last re-adds an entry the newer
		// one removed, or removes one it added, and the view then disagrees
		// with the server until something else redraws it. A response may
		// write only if its ticket beats what has already written, so the
		// NEWEST response wins whichever order they land in — an older one
		// arriving first does write, and is then replaced.
		const ticket = ++viewDispatch;
		try {
			const resp: TimelineResponse = fetchKinds
				? await api.timeline.list(reqWs, reqSlug, { kinds: fetchKinds })
				: await api.timeline.list(reqWs, reqSlug);
			if (destroyed) return;
			if (reqSlug !== itemSlug || reqWs !== wsSlug) return;
			if (!isSameIdentity()) return;
			if (ticket <= viewApplied) return;
			viewApplied = ticket;
			// This refresh has produced the view, so it owns the spinner an
			// overlapped initial load will now decline to clear —
			// otherwise an empty result sits under a permanent one.
			loading = false;
			const freshIds = new Set(resp.entries.map((e) => e.id));
			const existingIds = new Set(entries.map((e) => e.id));

			// Genuinely new entries. Normally these ARE the newest — the
			// refresh re-fetches the newest window — but "normally" is not
			// "always": the structured kinds carry a hand-written created_at
			// and can arrive BACKDATED — truncated to whole seconds, but not
			// forced to be recent — so they are merged into order rather than
			// prepended on the assumption (BUG-2765).
			const newEntries = resp.entries.filter((e) => !existingIds.has(e.id));

			// Update existing entries from the fresh response (e.g., reaction
			// changes), and drop the ones that were genuinely deleted.
			//
			// ABSENT FROM THE FRESH PAGE IS NOT THE SAME AS DELETED (BUG-2773).
			// The refresh re-fetches the FIRST page, which is the newest N
			// entries — so once enough newer entries exist, an entry that is
			// perfectly alive ROLLS OFF that window. Treating its absence as a
			// deletion made it disappear from the reader's view, and for
			// anyone who had pressed Load More it vanished from the MIDDLE of
			// a timeline whose neighbours on both sides were still shown. A
			// full reload brought it back, which is the tell that this was
			// display state and not data.
			//
			// So deletion is inferred only for a position the fresh page still
			// COVERS: at or newer than its oldest entry, compared in the same
			// (created_at, id) space the server's cursor uses. Anything older
			// is out of window and left alone. An empty fresh page covers
			// nothing and therefore deletes nothing — it means every row in
			// that window was dropped as unrenderable, not that the item's
			// history was erased.
			// HOW FAR BACK THIS PAGE ACTUALLY LOOKED. The server's own cursor
			// says it exactly — `next_before` is the position the next page
			// starts strictly before, so everything at or newer than it was
			// examined — and that is NOT the same as the oldest row it
			// RETURNED. The handler over-fetches per source and drops what
			// cannot render, and when one source exhausts its window while
			// another returns an older row, the cursor sits NEWER than the
			// oldest entry on the page. Treating the returned floor as the
			// boundary then judges a live entry from the exhausted source —
			// one this page never reached — as deleted.
			//
			// The fallback is that returned floor, for a server predating
			// BUG-2765's cursor. It is the old, slightly-too-eager rule, and
			// it is still narrower than the one this unit replaces.
			const sortedFresh = byNewestFirst(resp.entries);
			const returnedFloor = sortedFresh[sortedFresh.length - 1] ?? null;
			const coverageFloor =
				resp.next_before && resp.next_before_id
					? { created_at: resp.next_before, id: resp.next_before_id }
					: returnedFloor;
			const hasMoreInFresh = resp.has_more;
			const coveredByFreshPage = (e: { created_at: string; id: string }) => {
				// A final page covers the WHOLE history: has_more false means
				// the server reached the end of the item's rows — it may have
				// dropped some as unrenderable on the way, which is exactly
				// why "not returned" still means "not on this timeline" — so
				// an entry it does not contain is gone rather than out of
				// window. This is also what makes an empty
				// final page clear the view rather than freeze it, while an
				// empty page with more behind it still deletes nothing.
				if (!hasMoreInFresh) return true;
				if (!coverageFloor) return false;
				const et = new Date(e.created_at).getTime();
				const ft = new Date(coverageFloor.created_at).getTime();
				if (et !== ft) return et > ft;
				// Same instant: the id is the tie-break, descending, exactly as
				// the cursor predicate orders it. The `>=` vs `>` distinction
				// is unobservable from here — the floor is by construction one
				// of the fresh page's own entries, so it never reaches this
				// branch — and is written inclusive to match the ordering
				// rather than because a case depends on it.
				return e.id >= coverageFloor.id;
			};

			// COVERAGE REPLACES THE OLD "was it on the first page" GATE, and
			// deliberately so. That gate existed to protect entries loaded via
			// Load More from a first-page-shaped comparison, which coverage
			// now does directly and better: an older-page entry sits below the
			// floor and is left alone, while one INSIDE the fresh page's
			// coverage that the page does not contain is gone regardless of
			// which page first delivered it. Keeping both would also have been
			// a slow leak — an entry preserved as a roll-off dropped out of
			// the tracked set, so a later window that expanded back over it
			// could never remove it again.
			// WHAT INFERENCE CANNOT DO, stated so the next reader does not take
			// this for a complete reconciliation (left open deliberately:
			// this unit takes option 1, and option 2, honouring deletion
			// EVENTS, is out of scope because it changes the SSE contract):
			//
			//   - An entry deleted BELOW a non-final page's floor is never
			//     inspected again, so it stays on screen until a reload. The
			//     old rule removed it — by removing every rolled-off entry
			//     with it, which is the bug being fixed. Strictly better, not
			//     complete.
			//   - Whether a row renders can depend on the WINDOW it was
			//     fetched in: an `updated` activity is suppressed when a
			//     version snapshot shares its second, and that needs both rows
			//     in the same fetch. (Comment-linked activities are NOT such a
			//     case — the store excludes them in SQL whether or not the
			//     comment is in the window.) So an entry that rendered on an
			//     older page can be absent-and-covered here and will be
			//     dropped, which matches what a fresh load shows — the ceiling
			//     for any first-page comparison.
			const freshById = new Map(resp.entries.map((e) => [e.id, e]));
			const updatedExisting = entries
				.filter((e) => !(!freshIds.has(e.id) && coveredByFreshPage(e)))
				.map((e) => freshById.get(e.id) ?? e);

			entries = mergeEntries([...newEntries, ...updatedExisting]);
		} catch (err) {
			// A failed SSE-driven refresh is not fatal — the timeline keeps
			// showing what it already has — but silently dropping it leaves
			// the panel quietly missing a comment somebody else just posted,
			// with nothing indicating it and NO RETRY: the next refresh only
			// comes with the next relevant SSE event, which may never arrive
			// (BUG-2508).
			//
			// So log it, and retry ONCE on a longer delay. Deliberately not an
			// `error` banner: this is a background refresh, and a
			// modal-weight failure surface for it would be worse than the bug
			// it reports. Deliberately not unbounded retries either — the
			// debounce exists because SSE replay can hammer this endpoint, and
			// a retry loop would reintroduce exactly that.
			if (destroyed) return;
			if (reqSlug !== itemSlug || reqWs !== wsSlug) return;
			// A newer refresh has already written the view, so this failure
			// has nothing left to repair: retrying it would be traffic for a
			// question that has been answered, and its answer would arrive
			// staler than what is on screen.
			if (ticket <= viewApplied) return;
			// The RETRY below is a send, and scheduling it is the commit this
			// fence guards (BUG-3105). A failure belonging to the previous
			// identity must not re-issue itself 2s later against the next one's
			// session — the refetch would be dispatched by nobody, on behalf of a
			// user who is gone, and would land in a view it has no claim to.
			if (!isSameIdentity()) return;
			console.error('[timeline] SSE-driven refresh failed', err);
			if (isRetry) return;
			clearTimeout(sseRefreshTimer);
			sseRefreshTimer = setTimeout(() => void refreshFromSSE(true), SSE_REFRESH_RETRY_MS);
		}
	}

	// BUG-3160: an update can create an activity row, or MERGE into an existing
	// one and restamp it (the debounce merge), and neither showed here until
	// a reload. item_updated for THIS item now re-reads the head, capped at one
	// re-read per 10s per mounted timeline, trailing, and never while the tab is
	// hidden (the cap is what keeps an edit burst from becoming the
	// shakiness the exclusion above exists to prevent). Filtered by item id:
	// onItemEvent is workspace-wide, and without an id there is nothing to
	// filter on, so no item_updated refresh at all. The re-read is
	// refreshFromSSE, so it inherits its ordering and its rule that a row absent
	// from the fresh page is not a deleted one.
	const updatedRefresh = createThrottledRefresh(() => void refreshFromSSE(), { intervalMs: 10_000 });
	function onVisibilityChange() {
		if (document.visibilityState === 'visible') updatedRefresh.onVisible();
	}
	if (typeof document !== 'undefined') document.addEventListener('visibilitychange', onVisibilityChange);

	const unsubscribe = sseService.onItemEvent((event) => {
		// A comment or reaction on ANOTHER item is not this timeline's
		// (TASK-2224): onItemEvent is workspace-wide, and these events carry
		// the item they belong to. An event with no item_id still refreshes.
		if (relevantEvents.has(event.type) && itemId && event.item_id && event.item_id !== itemId) return;
		if (relevantEvents.has(event.type)) {
			clearTimeout(sseRefreshTimer);
			sseRefreshTimer = setTimeout(() => void refreshFromSSE(), 500);
		} else if (event.type === 'item_updated' && itemId && event.item_id === itemId) {
			updatedRefresh.trigger();
		}
	});

	onDestroy(() => {
		unsubscribe();
		updatedRefresh.dispose();
		if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', onVisibilityChange);
		// The debounce timer AND the retry timer both live in `sseRefreshTimer`,
		// and a rejected request can schedule a retry from its own catch AFTER
		// teardown — the navigation fence (reqSlug/reqWs) is not a teardown fence,
		// since a remounted panel can legitimately hold the same item. Clear
		// the timer and latch `destroyed` so neither a pending debounce nor a late
		// failure can fire into a dead component (found in review of BUG-2508).
		destroyed = true;
		clearTimeout(sseRefreshTimer);
	});

	let composerRef = $state<{ appendMarkdown: (markdown: string) => boolean } | undefined>();

	/**
	 * Push a quote into the live composer from the selection toolbar
	 * (IDEA-2843). Forwards to `CommentEditor.appendMarkdown`, which appends
	 * after a blank line rather than replacing an in-progress draft.
	 *
	 * Returns false when there is no composer to reach — the user cannot
	 * comment, or the composer is filtered out of this view — so the caller can
	 * report that instead of appearing to have quoted into nothing. The
	 * toolbar's Comment action is gated on the same permission, so a false here
	 * means the two gates have drifted apart.
	 */
	export function quoteIntoComposer(markdown: string): boolean {
		return composerRef?.appendMarkdown(markdown) ?? false;
	}

	const MAX_REVEAL_PAGES = 20;
	const REVEAL_BUDGET_MS = 15000;
	// Matches the 4s comment-flash animation in app.css; removing the class
	// earlier would cut the fade short.
	const FLASH_MS = 4000;

	function holdsComment(id: string): boolean {
		return entries.some(
			(e) => e.kind === 'comment' && !!e.comment && (e.comment.id === id || !!e.comment.replies?.some((r) => r.id === id))
		);
	}

	/**
	 * Pages back until the comment (or reply) `id` is loaded, then scrolls it
	 * into view, flashes it and focuses it (TASK-5031, the Needs You mention
	 * link). 'aborted' when the item, workspace or signed-in identity changes
	 * mid-search, or a page fails; 'missing' when the feed runs out, the page
	 * bound or the time budget is hit, or the element never renders.
	 */
	export async function revealComment(id: string): Promise<'found' | 'missing' | 'aborted'> {
		const reqSlug = itemSlug;
		const reqWs = wsSlug;
		const isSameIdentity = authStore.identityFence();
		const changed = () => reqSlug !== itemSlug || reqWs !== wsSlug || !isSameIdentity();
		const deadline = Date.now() + REVEAL_BUDGET_MS;
		const sleep = (ms: number) => new Promise<void>((r) => setTimeout(r, ms));
		let pages = 0;
		for (;;) {
			if (changed()) return 'aborted';
			if (Date.now() >= deadline) return 'missing';
			if (loading || !loadStarted) {
				// Polled rather than woken from loadTimeline's finally: a wake-up
				// there is a call past its await with no identity fence, which the
				// BUG-3095 population guard refuses. The budget bounds the wait.
				await sleep(50);
				continue;
			}
			if (holdsComment(id)) break;
			if (error) return 'aborted';
			if (!nextCursor || pages >= MAX_REVEAL_PAGES) return 'missing';
			if (loadingMore) {
				await sleep(100);
				continue;
			}
			pages++;
			await loadMore(['comment']);
			if (changed()) return 'aborted';
			if (error) return 'aborted';
		}
		await tick();
		if (changed()) return 'aborted';
		// Compared through dataset, never built into a selector from the id.
		let el: HTMLElement | null = null;
		for (const c of sectionEl?.querySelectorAll<HTMLElement>('[data-comment-id]') ?? []) {
			if (c.dataset.commentId === id) {
				el = c;
				break;
			}
		}
		if (!el) return 'missing';
		const reduce = typeof window !== 'undefined' && !!window.matchMedia?.('(prefers-reduced-motion: reduce)').matches;
		el.scrollIntoView({ block: 'center', behavior: reduce ? 'auto' : 'smooth' });
		el.classList.add('comment-flash');
		const flashed = el;
		setTimeout(() => flashed.classList.remove('comment-flash'), FLASH_MS);
		el.setAttribute('tabindex', '-1');
		el.focus({ preventScroll: true });
		return 'found';
	}

	let submitting: boolean = $state(false);

	// Posts a new comment. Throws on every failure, also after the reader has left
	// the item, so CommentEditor preserves the draft; clears itself on success.
	async function submitComment(body: string) {
		// Capture the item + workspace before the await so a mid-flight item switch can't
		// leak A's error into B's view or refresh B off A's mutation (TASK-2112).
		// `submitting` is a composer busy flag (not item-scoped load state), so
		// it's always cleared in finally — the switched-to composer must not
		// stay stuck spinning.
		const reqSlug = itemSlug;
		const reqWs = wsSlug;
		// IDENTITY fence (BUG-3105). `await loadTimeline()` below is a SEND, not
		// just a repaint — it is the shape the guard's own header calls out as the
		// commonest post-await send in this codebase, and the reason a scanner
		// matching only `api.*` reported these six handlers as having no send at
		// all. Refusing the CALL is what matters: loadTimeline captures its own
		// fence at ITS entry, which is already the new identity by then.
		const isSameIdentity = authStore.identityFence();
		submitting = true;
		error = '';
		try {
			await api.comments.create(reqWs, reqSlug, {
				body,
				created_by: 'user',
				source: 'web'
			});
			if (reqSlug !== itemSlug || reqWs !== wsSlug) return;
			if (!isSameIdentity()) return;
			await loadTimeline();
		} catch (err: any) {
			if (reqSlug === itemSlug && reqWs === wsSlug && isSameIdentity()) {
				error = err?.message ?? 'Failed to post comment';
			}
			throw err;
		} finally {
			submitting = false;
		}
	}

	async function handleReply(commentId: string, body: string) {
		const reqSlug = itemSlug;
		const reqWs = wsSlug;
		// IDENTITY fence (BUG-3105) — see submitComment for why the refusal is on
		// the CALL to loadTimeline rather than inside it.
		const isSameIdentity = authStore.identityFence();
		try {
			await api.comments.reply(reqWs, commentId, {
				body,
				created_by: 'user',
				source: 'web'
			});
			if (reqSlug !== itemSlug || reqWs !== wsSlug) return;
			if (!isSameIdentity()) return;
			await loadTimeline();
		} catch (err: any) {
			if (reqSlug !== itemSlug || reqWs !== wsSlug) return;
			if (!isSameIdentity()) return;
			error = err?.message ?? 'Failed to post reply';
			throw err; // let CommentEditor keep the draft
		}
	}

	// Edits a comment or reply (author enforced server-side). Throws on
	// failure so the inline CommentEditor preserves the draft.
	async function handleEdit(commentId: string, body: string) {
		const reqSlug = itemSlug;
		const reqWs = wsSlug;
		// IDENTITY fence (BUG-3105) — see submitComment.
		const isSameIdentity = authStore.identityFence();
		try {
			await api.comments.update(reqWs, commentId, { body });
			if (reqSlug !== itemSlug || reqWs !== wsSlug) return;
			if (!isSameIdentity()) return;
			await loadTimeline();
		} catch (err: any) {
			if (reqSlug !== itemSlug || reqWs !== wsSlug) return;
			if (!isSameIdentity()) return;
			error = err?.message ?? 'Failed to edit comment';
			throw err;
		}
	}

	async function handleDelete(commentId: string) {
		const reqSlug = itemSlug;
		const reqWs = wsSlug;
		// IDENTITY fence (BUG-3105) — see submitComment.
		const isSameIdentity = authStore.identityFence();
		// The shared dialog, not a native confirm() (TASK-2221, audit C39). It is
		// an await, so the request is captured before it and checked after it:
		// the answer belongs to the item and the user it was asked about.
		const ok = await confirmDialog.request({
			title: 'Delete this comment?',
			message: 'This cannot be undone. A comment with replies leaves a placeholder they stay under.',
			confirmLabel: 'Delete',
			danger: true
		});
		if (!ok) return;
		if (reqSlug !== itemSlug || reqWs !== wsSlug || !isSameIdentity()) return;
		try {
			await api.comments.delete(reqWs, commentId);
			if (reqSlug !== itemSlug || reqWs !== wsSlug) return;
			if (!isSameIdentity()) return;
			await loadTimeline();
		} catch (err: any) {
			if (reqSlug !== itemSlug || reqWs !== wsSlug) return;
			if (!isSameIdentity()) return;
			error = err?.message ?? 'Failed to delete comment';
		}
	}

	async function handleReaction(commentId: string, emoji: string) {
		const reqSlug = itemSlug;
		const reqWs = wsSlug;
		// IDENTITY fence (BUG-3105). A reaction is attributed to the signed-in
		// user server-side, so the response reflects whoever the session names at
		// request time; painting it into the next identity's view shows them a
		// reaction they did not leave and cannot remove.
		const isSameIdentity = authStore.identityFence();
		try {
			await api.comments.addReaction(reqWs, commentId, emoji);
			if (reqSlug !== itemSlug || reqWs !== wsSlug) return;
			if (!isSameIdentity()) return;
			await loadTimeline();
		} catch (err: any) {
			if (reqSlug !== itemSlug || reqWs !== wsSlug) return;
			if (!isSameIdentity()) return;
			error = err?.message ?? 'Failed to add reaction';
		}
	}

	async function handleRemoveReaction(commentId: string, emoji: string) {
		const reqSlug = itemSlug;
		const reqWs = wsSlug;
		// IDENTITY fence (BUG-3105) — see handleReaction.
		const isSameIdentity = authStore.identityFence();
		try {
			await api.comments.removeReaction(reqWs, commentId, emoji);
			if (reqSlug !== itemSlug || reqWs !== wsSlug) return;
			if (!isSameIdentity()) return;
			await loadTimeline();
		} catch (err: any) {
			if (reqSlug !== itemSlug || reqWs !== wsSlug) return;
			if (!isSameIdentity()) return;
			error = err?.message ?? 'Failed to remove reaction';
		}
	}

</script>

{#if !headless}
<section class="timeline" bind:this={sectionEl}>
	<header class="timeline-header">
		<!-- Title and count describe what this view RENDERS, not the whole feed
		     (IDEA-2843). The one feed is now split across views;
		     "Timeline 3" over an empty comments list — three activity entries,
		     no comments — is a count of something the reader cannot see. -->
		<h3 class="timeline-title">{title}</h3>
		<!-- The `+` rides the feed-wide `hasMore`, so "Comments 1+" can appear
		     when the only unfetched entries are activity or versions. Left as
		     is deliberately: `+` reads as a LOWER BOUND, and a
		     lower bound of 1 over exactly one comment is true. The alternative —
		     dropping it unless more of THIS kind exist — cannot be known without
		     fetching the rest of the feed, so it would trade a true imprecise
		     count for a confident wrong one. -->
		{#if visibleEntries.length > 0}
			<span class="entry-count">{visibleEntries.length}{hasMore ? '+' : ''}</span>
		{/if}
	</header>

	<!-- Comment compose — gated on canEditItem (PLAN-1100 / TASK-1107) folded
	     with the master-freeze (`frozen` → canEdit=false, TASK-2172).
	     Read-only viewers / guests with view-only grants see the timeline
	     thread but cannot post; the composer is hidden entirely. Note: an
	     attachment upload the user STARTED in this composer before the pane
	     opened cannot be inserted once the composer unmounts on freeze. The
	     file is stored, so CommentEditor's onNotice tells the user it was not
	     inserted, naming it (BUG-2177); no crash, no committed-content loss. -->
	{#if canEdit && showComposer}
		<div class="compose">
			<CommentEditor
				bind:this={composerRef}
				{wsSlug}
				{itemId}
				draftKey={itemId}
				{hostToken}
				placeholder={viewport.isCoarsePointer ? 'Write a comment…' : 'Write a comment… (paste or drop an image to attach)'}
				submitLabel="Comment"
				{submitting}
				onSubmit={submitComment}
			/>
		</div>
	{/if}

	{#if loading && entries.length === 0}
		<div class="loading">
			<span class="spinner"></span>
			<span class="loading-text">Loading timeline...</span>
		</div>
	{/if}

	{#if error}
		<div class="error">{error}</div>
	{/if}

	{#if !loading || entries.length > 0}
		<TimelineEntryList
			bind:listEl={entryListEl}
			entries={visibleEntries}
			showEmpty={visibleEntries.length === 0 && !loading && !error && !hasMore}
			{emptyLabel}
			{wsSlug}
			{username}
			{items}
			{hostToken}
			{currentUserId}
			{canEdit}
			frozen={frozen || !!scope.currentMembership?.support_view}
			{attachmentResolver}
			onDelete={handleDelete}
			onReply={handleReply}
			onEdit={handleEdit}
			onReaction={handleReaction}
			onRemoveReaction={handleRemoveReaction}
			{itemSlug}
			{currentContent}
			{currentContentStale}
			{onRestore}
			{flushBeforeRestore}
			{restoreFrozen}
		/>

		{#if hasMore}
			<button class="load-more-btn" type="button" disabled={loadingMore} onclick={() => loadMore()}>
				{loadingMore ? 'Loading...' : 'Load more'}
			</button>
		{/if}
	{/if}
</section>
{/if}

<!--
	The timeline no longer mounts `Lightbox` directly (T4a, TASK-2489). An activated
	thumbnail emits on the surface channel (`openLightboxFromImg`) and the ONE
	`AttachmentSurfaceHost` owns the mount, the keyed-per-open remount and the
	lifecycle.
-->

<style>
	.timeline {
		display: flex;
		flex-direction: column;
		gap: var(--space-4);
	}

	.timeline-header {
		display: flex;
		align-items: center;
		gap: var(--space-2);
	}

	.timeline-title {
		margin: 0;
		font-size: 1em;
		font-weight: 600;
		color: var(--text-primary);
	}

	.entry-count {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		min-width: 1.5em;
		padding: 0 var(--space-1);
		background: var(--bg-tertiary);
		border-radius: 9999px;
		font-size: 0.75em;
		font-weight: 600;
		color: var(--text-muted);
		line-height: 1.6;
	}

	/* ── Compose ──────────────────────────────────────────────────────────── */

	.compose {
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
	}

	/* ── Loading / Error ──────────────────────────────────────────────────── */

	.loading {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		padding: var(--space-4);
		justify-content: center;
		color: var(--text-muted);
	}

	.spinner {
		display: inline-block;
		width: 16px;
		height: 16px;
		border: 2px solid var(--border);
		border-top-color: var(--accent-blue);
		border-radius: 50%;
		animation: spin 0.6s linear infinite;
	}

	@keyframes spin {
		to {
			transform: rotate(360deg);
		}
	}

	.loading-text {
		font-size: 0.85em;
	}

	.error {
		padding: var(--space-2) var(--space-3);
		background: color-mix(in srgb, var(--accent-red) 10%, transparent);
		border: 1px solid color-mix(in srgb, var(--accent-red) 30%, transparent);
		border-radius: var(--radius);
		color: var(--accent-red);
		font-size: 0.85em;
	}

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
</style>
