<script lang="ts">
	/**
	 * The viewer's player for one audio or video attachment (TASK-5336).
	 *
	 * The browser streams the canonical URL itself, with range requests: nothing is
	 * fetched here, so there is no size cap and no loader. What this component owns is
	 * STOPPING. A detached media element can keep playing, so every way out (close,
	 * another attachment, another type, a missing file) goes through `player`'s destroy.
	 */
	import { api } from '#lib/api/client.ts';
	import AttachmentIcon from '#lib/attachments/icons/AttachmentIcon.svelte';

	interface Props {
		kind: 'audio' | 'video';
		wsSlug: string;
		attachmentId: string;
		mime: string | null;
		/** The accessible name, already isolated for bidi by the host. */
		label: string;
		/** A bump means the file may be reachable again: forget an earlier failure. */
		revalidateToken?: number;
		/** Called with the player just before the message replaces it, to rehome focus. */
		onfail?: (player: HTMLMediaElement) => void;
	}

	let { kind, wsSlug, attachmentId, mime, label, revalidateToken = 0, onfail }: Props = $props();

	let src = $derived(api.attachments.downloadUrl(wsSlug, attachmentId));
	// One element per file and type. The token is left out: a file that is playing
	// must not restart because its item was restored.
	let playerKey = $derived(`${kind}:${mime ?? ''}:${src}`);
	let failed = $derived.by(() => {
		void playerKey;
		void revalidateToken;
		return false;
	});

	function player(node: HTMLMediaElement) {
		function onError() {
			onfail?.(node);
			failed = true;
		}
		node.addEventListener('error', onError);
		return {
			destroy() {
				// First, so an error the teardown raises cannot reach the next player.
				node.removeEventListener('error', onError);
				node.pause();
				node.removeAttribute('src');
				node.load();
			}
		};
	}
</script>

<div class="attachment-media-preview">
	{#if failed}
		<p class="attachment-media-error" role="alert">This browser can't play this file. You can still download it.</p>
	{:else}
		{#key playerKey}
			{#if kind === 'video'}
				<!-- svelte-ignore a11y_media_has_caption (an attachment carries no caption track) -->
				<video class="attachment-media-player" use:player {src} controls playsinline preload="metadata" aria-label={label}></video>
			{:else}
				<div class="attachment-media-player attachment-media-audio">
					<span class="attachment-media-icon" aria-hidden="true"><AttachmentIcon id="audio" size={72} /></span>
					<audio use:player {src} controls preload="metadata" aria-label={label}></audio>
				</div>
			{/if}
		{/key}
	{/if}
</div>

<style>
	/* Takes no pointer events, so a click beside the player still closes the viewer. */
	.attachment-media-preview {
		display: flex;
		align-items: center;
		justify-content: center;
		width: 100%;
		height: 100%;
		min-height: 0;
		pointer-events: none;
	}
	.attachment-media-player {
		pointer-events: auto;
		cursor: default;
		border-radius: var(--radius);
	}
	/* Never above its natural size; the two maxima keep the aspect ratio. */
	video {
		flex: none;
		max-width: 100%;
		max-height: 100%;
		object-fit: contain;
	}
	.attachment-media-audio {
		box-sizing: border-box;
		display: flex;
		flex-direction: column;
		align-items: center;
		gap: var(--space-4);
		width: min(480px, 100%);
		padding: var(--space-4);
		background: var(--bg-primary);
		color: var(--text-secondary);
	}
	.attachment-media-icon {
		display: inline-flex;
	}
	audio {
		width: 100%;
	}
	/* The plate the viewer's other status lines carry. */
	.attachment-media-error {
		margin: 0;
		max-width: 40ch;
		padding: var(--space-3) var(--space-4);
		border-radius: var(--radius);
		background: var(--bg-primary);
		color: var(--text-primary);
		font-size: 0.95rem;
		line-height: 1.5;
		text-align: center;
	}
</style>
