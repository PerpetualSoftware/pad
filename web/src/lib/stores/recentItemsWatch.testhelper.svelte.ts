// Test helper for recentItems.svelte.test.ts: runs `read` in an effect and
// reports each value. Imported after vi.resetModules(), so its effect and the
// store share one Svelte runtime (a rune compiled into the test file itself
// would use the pre-reset runtime and track nothing).
import { flushSync } from 'svelte';

export function watch<T>(read: () => T): { values: T[]; flush: () => void; stop: () => void } {
	const values: T[] = [];
	const stop = $effect.root(() => {
		$effect(() => {
			values.push(read());
		});
	});
	flushSync();
	return { values, flush: () => flushSync(), stop };
}
