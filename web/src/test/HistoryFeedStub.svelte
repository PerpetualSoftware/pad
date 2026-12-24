<!-- Stands in for ItemTimeline: the headless mount publishes the feed a suite
     put on `globalThis.__historyEntries`. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import type { TimelineFeed } from '#lib/components/timeline/feed.ts';

	let { headless = false, feed = $bindable() }: { headless?: boolean; feed?: TimelineFeed } = $props();
	untrack(() => {
		if (!headless) return;
		const entries = (globalThis as { __historyEntries?: TimelineFeed['entries'] }).__historyEntries ?? [];
		feed = { entries, loading: false, error: '', hasMore: false, loadingMore: false, loadMore: async () => {} };
	});
</script>
