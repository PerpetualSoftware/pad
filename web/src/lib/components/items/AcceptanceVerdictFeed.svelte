<script lang="ts">
	// The verdict rows behind the acceptance criteria chips in the body editor
	// (TASK-5074). Renderless: it reads GET /items/{ref}/verifications and hands
	// the rows up through `verdicts`, which the host passes to <Editor>.
	//
	// It reads only when the body has an "Acceptance criteria" heading
	// (hasAcceptanceHeading follows the server's rule), so an item without one
	// makes no request. It re-reads, debounced, on this item's item_updated (a
	// POST to verifications publishes one, and so does every body save) and on
	// an SSE resync. It holds its own SSE subscription, only while the heading
	// is there, rather than riding the host's. A failed read shows no chips
	// and raises nothing of its own.
	import { onMount, untrack } from 'svelte';
	import { api } from '#lib/api/client.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { sseService } from '#lib/services/sse.svelte.ts';
	import { hasAcceptanceHeading } from '#lib/items/acceptance.ts';
	import type { ItemVerification } from '#lib/types/index.ts';

	interface Props {
		wsSlug: string;
		itemRef: string;
		itemId: string;
		/** The item body as stored; only its headings are read. */
		content: string | null | undefined;
		verdicts?: ItemVerification[];
	}
	let { wsSlug, itemRef, itemId, content, verdicts = $bindable([]) }: Props = $props();

	// Trailing debounce for SSE-driven re-reads: every save of a body with
	// criteria publishes item_updated, and a burst needs one read.
	const REFETCH_DEBOUNCE_MS = 300;

	const hasHeading = $derived(hasAcceptanceHeading(content));

	// Plain lets, not $state: handler-only trackers (CLAUDE.md Svelte 5 trap).
	// `latest` is a monotonic request token: a response for an item, heading
	// state or identity the feed has since moved off must not paint.
	let latest = 0;
	let timer: ReturnType<typeof setTimeout> | null = null;
	let disposed = false;
	// The (ws, ref, item, heading) the effect last acted on, read by the
	// SSE handlers so they re-read only what is on screen.
	let current = { ws: '', ref: '', id: '', epoch: -1, heading: false };

	function clearTimer() {
		if (timer !== null) clearTimeout(timer);
		timer = null;
	}

	function load() {
		const { ws, ref, heading } = current;
		const token = ++latest;
		if (!ws || !ref || !heading) {
			verdicts = [];
			return;
		}
		// `latest` answers "is this still the item on screen", which a sign-out
		// or account swap does not change (BUG-3130), so the identity is fenced
		// separately.
		const isSameIdentity = authStore.identityFence();
		api.items
			.verifications(ws, ref)
			.then((res) => {
				if (token === latest && !disposed && isSameIdentity()) verdicts = res.verifications ?? [];
			})
			.catch((err) => {
				if (token === latest && !disposed && isSameIdentity()) verdicts = [];
				console.warn('acceptance verdicts: read failed', err);
			});
	}

	function scheduleLoad() {
		if (disposed || !current.heading) return;
		clearTimer();
		timer = setTimeout(() => {
			timer = null;
			if (!disposed) load();
		}, REFETCH_DEBOUNCE_MS);
	}

	// Reads the identity and heading state; writes only through untrack, so it
	// never reads what it writes.
	$effect(() => {
		const next = { ws: wsSlug, ref: itemRef, id: itemId, epoch: authStore.identityEpoch, heading: hasHeading };
		untrack(() => {
			// Another item, workspace or identity must not show these chips
			// while its own read is in flight.
			if (next.ws !== current.ws || next.ref !== current.ref || next.id !== current.id || next.epoch !== current.epoch) verdicts = [];
			current = next;
			clearTimer();
			load();
		});
	});

	// Subscribed only while the body has the heading: an item without
	// criteria holds no SSE listener at all, as it makes no request.
	$effect(() => {
		if (!hasHeading) return;
		return untrack(() => {
			const offItem = sseService.onItemEvent((event) => {
				if (event.type !== 'item_updated' || !current.id || event.item_id !== current.id) return;
				scheduleLoad();
			});
			const offSync = sseService.onSyncRequired(() => scheduleLoad());
			return () => {
				clearTimer();
				offItem();
				offSync();
			};
		});
	});

	onMount(() => () => {
		disposed = true;
		latest++;
		clearTimer();
	});
</script>
