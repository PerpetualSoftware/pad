<!--
	AttachmentAltForm — the viewer's alt text form, shown where its toolbar was.
	It renders; `surfaceAltText.svelte.ts` holds the state and writes the text.
-->
<script lang="ts">
	import { onMount, untrack } from 'svelte';
	import Button from '#lib/components/common/Button.svelte';
	import { takeFormKey } from '#lib/attachments/formKeys.ts';

	interface Props {
		/** The alt text the form starts from. */
		start: string;
		/** Why the last save did not write. */
		message: string | null;
		onsave: (typed: string) => void;
		oncancel: () => void;
	}

	let { start, message, onsave, oncancel }: Props = $props();

	const uid = $props.id();
	let typed = $state(untrack(() => start));
	let formEl: HTMLFormElement;
	let fieldEl: HTMLTextAreaElement;

	onMount(() => {
		fieldEl.focus({ preventScroll: true });
		fieldEl.select();
	});

	// The answer to a refused save is given in the field, so focus goes there from
	// Save, but not from somewhere the person has since moved to.
	$effect(() => {
		if (!message) return;
		const active = document.activeElement;
		if (!active || active === document.body || formEl.contains(active)) {
			fieldEl.focus({ preventScroll: true });
		}
	});

	function onFormKeydown(e: KeyboardEvent) {
		takeFormKey(e, oncancel);
	}

	// Alt text is one line, so Enter saves as it does in a one-line field.
	function onFieldKeydown(e: KeyboardEvent) {
		if (e.key !== 'Enter' || e.isComposing || e.keyCode === 229) return;
		e.preventDefault();
		formEl.requestSubmit();
	}

	function onsubmit(e: SubmitEvent) {
		e.preventDefault();
		onsave(typed);
	}
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions (Escape from any control in it) -->
<form bind:this={formEl} class="attachment-alt" aria-label="Edit alt text" {onsubmit} onkeydown={onFormKeydown}>
	<label for="{uid}-alt">Alt text</label>
	<textarea
		bind:this={fieldEl}
		bind:value={typed}
		id="{uid}-alt"
		rows="3"
		maxlength="1000"
		dir="auto"
		enterkeyhint="done"
		aria-describedby="{message ? `${uid}-message ` : ''}{uid}-note"
		onkeydown={onFieldKeydown}
	></textarea>
	{#if message}
		<p class="attachment-alt-message" id="{uid}-message" role="alert">{message}</p>
	{/if}
	<p class="attachment-alt-note" id="{uid}-note">
		Only this image in the text changes. If empty, reading views use the file name.
	</p>
	<div class="attachment-alt-buttons">
		<Button touch onclick={oncancel}>Cancel</Button>
		<Button touch variant="primary" type="submit">Save</Button>
	</div>
</form>

<style>
	.attachment-alt {
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
		margin: 0;
		min-width: 0;
	}

	label {
		font-size: calc(13px * var(--text-scale, 1));
		font-weight: 600;
	}

	textarea {
		width: 100%;
		min-width: 0;
		box-sizing: border-box;
		padding: 6px 10px;
		font-family: inherit;
		font-size: calc(14px * var(--text-scale, 1));
		line-height: 1.4;
		resize: vertical;
		/* The viewer turns selection off for its gestures. Safari would refuse typing too. */
		user-select: text;
		-webkit-user-select: text;
	}

	p {
		margin: 0;
		font-size: calc(12px * var(--text-scale, 1));
		line-height: 1.35;
		overflow-wrap: anywhere;
	}

	.attachment-alt-note {
		color: var(--text-secondary);
	}

	/* It quotes a text of any length. */
	.attachment-alt-message {
		max-height: 30vh;
		overflow-y: auto;
		color: var(--accent-red);
	}

	.attachment-alt-buttons {
		display: flex;
		justify-content: flex-end;
		gap: var(--space-2);
	}

	/* The size at which iOS does not zoom into a field. */
	@media (max-width: 768px), (pointer: coarse) {
		textarea {
			font-size: max(16px, calc(14px * var(--text-scale, 1)));
		}
	}
</style>
