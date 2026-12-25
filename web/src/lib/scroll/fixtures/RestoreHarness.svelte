<script lang="ts">
	// Test-only wrapper: `createScrollRestoration` calls `onDestroy`, which needs a
	// real component context (`$effect.root` does not provide one), so the restore
	// integration tests (TASK-2457) mount this and drive the returned snapshot.
	import { createScrollRestoration, type ScrollRestoration } from '../restore.svelte';
	import type { OffsetFrom } from '../stored';
	import type { Snapshot } from '@sveltejs/kit';
	import { untrack } from 'svelte';

	let {
		ready,
		scrollTarget,
		contentStart,
		rowTop,
		rowDone,
		persistKey,
		place,
		expose,
		exposeRestoration,
	}: {
		ready: () => boolean;
		scrollTarget: () => HTMLElement | Window | null;
		contentStart?: () => number;
		rowTop?: (key: string) => number | null;
		rowDone?: () => void;
		persistKey?: () => string | null;
		place?: () => Omit<OffsetFrom, 'y'>;
		expose: (snap: Snapshot<number>) => void;
		exposeRestoration?: (r: ScrollRestoration) => void;
	} = $props();

	// Wrap the prop functions so the factory reads the current prop on each call
	// rather than capturing the init value (state_referenced_locally).
	const restoration = createScrollRestoration({
		ready: () => ready(),
		scrollTarget: () => scrollTarget(),
		contentStart: () => contentStart?.() ?? 0,
		rowTop: (key) => rowTop?.(key) ?? null,
		rowDone: () => rowDone?.(),
		persistKey: () => persistKey?.() ?? null,
		// Left out when not given: the factory writes another format with it.
		place: untrack(() => place) && (() => place!()),
	});
	$effect(() => {
		expose(restoration.snapshot);
		exposeRestoration?.(restoration);
	});
</script>
