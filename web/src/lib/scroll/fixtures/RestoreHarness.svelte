<script lang="ts">
	// Test-only wrapper: `createScrollRestoration` calls `onDestroy`, which needs a
	// real component context (`$effect.root` does not provide one), so the restore
	// integration tests (TASK-2457) mount this and drive the returned snapshot.
	import { createScrollRestoration, type ScrollRestoration } from '../restore.svelte';
	import type { Snapshot } from '@sveltejs/kit';

	let {
		ready,
		scrollTarget,
		contentStart,
		rowTop,
		rowDone,
		expose,
		exposeRestoration,
	}: {
		ready: () => boolean;
		scrollTarget: () => HTMLElement | Window | null;
		contentStart?: () => number;
		rowTop?: (key: string) => number | null;
		rowDone?: () => void;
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
	});
	$effect(() => {
		expose(restoration.snapshot);
		exposeRestoration?.(restoration);
	});
</script>
