<script lang="ts">
	// Test-only: `keepBoardPlace` needs a component around it.
	import { keepBoardPlace, type LaneWindows } from '../boardPlace.svelte.ts';

	let { group, windows, board }: { group: string; windows: LaneWindows; board: HTMLElement | null } = $props();
	const place = keepBoardPlace({ board: () => board, ready: () => board !== null, group: () => group, windows: () => windows });
	export const wanted = () => place.windows;
</script>
