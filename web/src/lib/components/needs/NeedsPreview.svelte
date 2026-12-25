<script lang="ts">
	import { onMount, tick } from 'svelte';
	import Button from '#lib/components/common/Button.svelte';
	import { fetchAttachmentMetadata } from '#lib/components/editor/attachment-metadata.ts';
	import { attachmentDownloadUrl, type AttachmentMeta } from '#lib/markdown/attachments.ts';
	import { highlightSelfMentionsHtml } from '#lib/mentions/selfMention.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import type { Item, NeedsRow } from '#lib/types/index.ts';
	import { attachmentRefsIn } from '#lib/utils/commentAttachments.ts';
	import { renderMarkdown } from '#lib/utils/markdown.ts';

	let { row, text, item, comment = false, full = false, onfull }: {
		row: NeedsRow;
		text: string;
		item?: Item;
		comment?: boolean;
		/** Shown whole, though it is longer than a preview. */
		full?: boolean;
		onfull: (full: boolean) => void;
	} = $props();

	const limit = 132;
	let prose: HTMLDivElement;
	let overflowing = $state(false);
	let offset = $state(0);
	const clipped = $derived(overflowing && !full);
	let attachments = $state.raw(new Map<string, AttachmentMeta>());

	async function revealFocusedLink({ target }: FocusEvent) {
		// Moving a link between pointer down and up loses the click.
		if (!clipped || !(target instanceof Element) || !target.matches(':focus-visible')) return;
		onfull(true);
		// Dropping a large mention offset can move the link outside the viewport.
		await tick();
		target.scrollIntoView?.({ block: 'nearest' });
	}

	onMount(() => {
		// Observe the natural height so wrapping and late image loads count,
		// even while the outer element is clipped.
		const observer = new ResizeObserver(([entry]) => {
			const height = entry.contentRect.height;
			overflowing = height > limit;
			// Aim a comment preview at the mention, but always start a description at the top.
			const mark = comment && prose.querySelector<HTMLElement>('mark.mention-self');
			// Measured from the prose: a table cell would be the mark's offsetParent.
			const top = mark ? mark.getBoundingClientRect().top - prose.getBoundingClientRect().top : 0;
			offset = Math.max(0, Math.min(height - limit, top - limit / 3));
		});
		observer.observe(prose);

		const ws = row.workspace.slug;
		const sameIdentity = authStore.identityFence();
		let disposed = false;
		for (const id of new Set(attachmentRefsIn(text))) {
			fetchAttachmentMetadata(ws, id, (uuid, variant) => attachmentDownloadUrl(ws, uuid, variant)).then(meta => {
				if (disposed || !sameIdentity() || meta.status !== 'ok') return;
				attachments = new Map(attachments).set(id, {
					id, filename: '', mime_type: meta.mime, size_bytes: meta.size,
					derived_variants: meta.derived === 'unknown' ? undefined : meta.derived
				});
			});
		}
		return () => { disposed = true; observer.disconnect(); };
	});

	// Relative links inside a preview should work just as they do on the item.
	function scopeLinks(html: string, path: string) {
		if (!html.includes('<a ') && !html.includes('<img ')) return html;
		const origin = window.location.origin;
		const template = document.createElement('template');
		template.innerHTML = html;
		for (const node of template.content.querySelectorAll('a, img')) {
			if (!path && node.tagName === 'A') {
				node.replaceWith(...node.childNodes);
				continue;
			}
			const attr = node.tagName === 'A' ? 'href' : 'src';
			const raw = node.getAttribute(attr);
			if (raw === null || /^(?:\/|[a-z][a-z\d+.-]*:)/i.test(raw)) continue;
			try {
				const url = new URL(raw, origin + path);
				if (!path || url.origin !== origin || url.pathname.startsWith('//')) node.removeAttribute(attr);
				else node.setAttribute(attr, url.pathname + url.search + url.hash);
			} catch {
				node.removeAttribute(attr);
			}
		}
		return template.innerHTML;
	}

	const html = $derived.by(() => {
		const rendered = renderMarkdown(text, item ? [item] : [], row.workspace.slug, row.workspace.owner_username,
			undefined, id => attachments.get(id), comment ? 'thumb-sm' : 'thumb-md', true);
		return scopeLinks(highlightSelfMentionsHtml(rendered, authStore.user?.username ?? ''), row.item.path);
	});
</script>

<div class="preview">
	<div class:clipped class:shifted={clipped && offset > 0} style:max-height={clipped ? `${limit}px` : undefined}
		onfocusin={revealFocusedLink}>
		<div class="prose" bind:this={prose} style:top={clipped ? `-${offset}px` : undefined}>{@html html}</div>
	</div>
	{#if overflowing}
		<Button size="sm" variant="ghost" touch aria-expanded={full} onclick={() => onfull(!full)}>{full ? 'Show less' : 'Show all'}</Button>
	{/if}
</div>

<style>
	.preview { width: 100%; min-width: 0; }
	.preview > :global(.btn.sm) {
		padding: 6px 0;
		border-inline: 0;
		justify-content: flex-start;
		line-height: 1;
	}
	/* Unlike hidden, clip prevents focus from scrolling the offset prose. */
	.clipped { overflow: clip; mask-image: linear-gradient(black 75%, transparent); }
	.shifted { mask-image: linear-gradient(transparent, black 18%, black 80%, transparent); }
	.prose {
		position: relative;
		display: flow-root;
		font-size: 0.875rem;
		line-height: 1.5;
		overflow-wrap: anywhere;
	}
	.prose > :global(:first-child) { margin-top: 0; }
	.prose > :global(:last-child) { margin-bottom: 0; }
	.prose :global(pre), .prose :global(table) { display: block; max-width: 100%; overflow-x: auto; }
	.prose :global(img) { max-width: 100%; height: auto; }
</style>
