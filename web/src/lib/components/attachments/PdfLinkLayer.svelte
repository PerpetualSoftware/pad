<script lang="ts">
	import type { PdfLink, PdfNav } from '#lib/attachments/pdfLinks.ts';

	let { links, onpage, onnav }: {
		links: PdfLink[];
		onpage: (page: number) => void;
		onnav: (action: PdfNav) => void;
	} = $props();

	const labels = { next: 'Next page', prev: 'Previous page', first: 'First page', last: 'Last page' };
</script>

<div class="attachment-pdf-links">
	{#each links as link}
		{@const box = link.box}
		{#if link.kind === 'external'}
			<a
				href={link.href}
				target="_blank"
				rel="noopener noreferrer nofollow"
				referrerpolicy="no-referrer"
				data-sveltekit-preload-data="off"
				title={link.href}
				aria-label={`Open link: ${link.href}`}
				style:left={`${box.left}%`}
				style:top={`${box.top}%`}
				style:width={`${box.width}%`}
				style:height={`${box.height}%`}
			></a>
		{:else}
			<button
				type="button"
				aria-label={link.kind === 'page' ? `Go to page ${link.page}` : labels[link.action]}
				onclick={() => link.kind === 'page' ? onpage(link.page) : onnav(link.action)}
				style:left={`${box.left}%`}
				style:top={`${box.top}%`}
				style:width={`${box.width}%`}
				style:height={`${box.height}%`}
			></button>
		{/if}
	{/each}
</div>

<style>
	.attachment-pdf-links {
		position: absolute;
		inset: 0;
		pointer-events: none;
		z-index: 2;
	}
	.attachment-pdf-links > :is(a, button) {
		position: absolute;
		display: block;
		pointer-events: auto;
		cursor: pointer;
		appearance: none;
		background: transparent;
		border: 0;
		border-radius: 0;
		box-shadow: none;
		padding: 0;
		margin: 0;
	}
	.attachment-pdf-links > :is(a, button):hover {
		background: rgb(0 90 255 / 0.12);
	}
	.attachment-pdf-links > :is(a, button):focus-visible {
		outline: 2px solid var(--accent, #2563eb);
		outline-offset: -2px;
	}
</style>
