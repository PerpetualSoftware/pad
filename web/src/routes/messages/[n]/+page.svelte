<script lang="ts">
	import { page } from '$app/state';
	import { parseThreadNumber } from '#lib/stores/chatSurface.svelte.ts';
	import ChatThreadView from '#lib/components/chat/ChatThreadView.svelte';

	let raw = $derived(page.params.n ?? '');
	let n = $derived(parseThreadNumber(raw));
</script>

<svelte:head>
	<title>Chat · Pad</title>
</svelte:head>

<ChatThreadView {n} />
