<script lang="ts">
	import { onMount, tick } from 'svelte';
	import Button from '#lib/components/common/Button.svelte';
	import Modal from '#lib/components/common/Modal.svelte';
	import type { LegalNotice, LegalNoticeDocument } from '#lib/types/index.ts';

	let { notice, ondismiss }: { notice: LegalNotice; ondismiss: () => void } = $props();
	const DISMISS_GUARD_MS = 1000;
	let mountedAt: number;
	let heading = $state<HTMLHeadingElement>();

	const title = $derived.by(() => {
		const privacy = notice.documents.includes('privacy');
		const terms = notice.documents.includes('terms');
		if (privacy && terms) return "We've updated our privacy policy and terms";
		if (privacy) return "We've updated our privacy policy";
		if (terms) return "We've updated our terms";
		return "We've updated our policies";
	});

	const effective = $derived.by(() => {
		// Date-only ISO strings parse as UTC. Keep both dates at local midnight.
		const [year, month, day] = notice.effective_date.split('-').map(Number);
		const date = new Date(year, month - 1, day);
		const today = new Date();
		today.setHours(0, 0, 0, 0);
		const label = date.toLocaleDateString('en-US', { dateStyle: 'long' });
		return `${date < today ? 'Took' : 'Takes'} effect ${label}.`;
	});

	onMount(async () => {
		mountedAt = performance.now();
		await tick();
		// The notice can open while someone is typing. Keep focus off the buttons.
		heading?.focus();
	});

	function handleModalClose() {
		if (performance.now() - mountedAt < DISMISS_GUARD_MS) return;
		ondismiss();
	}
</script>

{#snippet documentLink(doc: LegalNoticeDocument, label: string, url?: string)}
	{#if url && notice.documents.includes(doc)}
		<a href={url} target="_blank" rel="noopener noreferrer">{label}</a>
	{/if}
{/snippet}

<Modal open onclose={handleModalClose} labelledby="legal-notice-title" maxWidth="500px">
	<div class="modal-header">
		<h2 id="legal-notice-title" tabindex="-1" bind:this={heading}>{title}</h2>
		<Button variant="ghost" touch aria-label="Close" onclick={ondismiss}>&#10005;</Button>
	</div>
	<div class="modal-body">
		<p>{notice.summary}</p>
		<p>{effective}</p>
		<div class="links">
			{@render documentLink('privacy', 'Privacy policy', notice.privacy_url)}
			{@render documentLink('terms', 'Terms of service', notice.terms_url)}
			{@render documentLink('privacy', 'Previous privacy policy', notice.privacy_previous_url)}
			{@render documentLink('terms', 'Previous terms', notice.terms_previous_url)}
			{@render documentLink('dpa', 'Data processing agreement', notice.dpa_url)}
			{@render documentLink('subprocessors', 'Sub-processors', notice.subprocessors_url)}
		</div>
	</div>
	<div class="modal-footer">
		<Button variant="primary" touch onclick={ondismiss}>Got it</Button>
	</div>
</Modal>

<style>
	.modal-header,
	.modal-footer {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-2);
		padding: var(--space-4) var(--space-6);
	}
	.modal-header {
		border-bottom: 1px solid var(--border);
	}
	h2 {
		margin: 0;
		font-size: 1.05em;
		font-weight: 600;
	}
	h2:focus {
		outline: none;
	}
	.modal-body {
		padding: var(--space-5) var(--space-6);
		overflow-y: auto;
		overflow-wrap: anywhere;
		color: var(--text-secondary);
	}
	p {
		margin: 0 0 var(--space-3);
	}
	.links {
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: var(--space-2);
	}
	.modal-footer {
		justify-content: flex-end;
		border-top: 1px solid var(--border);
	}
	@media (max-width: 600px) {
		.modal-header,
		.modal-body,
		.modal-footer {
			padding-inline: var(--space-4);
		}
	}
</style>
