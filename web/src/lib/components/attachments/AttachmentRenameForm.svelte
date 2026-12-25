<!--
	AttachmentRenameForm — the viewer's rename form, shown where its toolbar was.
	It renders; `surfaceRename.svelte.ts` holds the state and sends the request.

	The file ending cannot change (the server refuses it), so the field holds the
	name without it and the ending stands beside the field.
-->
<script lang="ts">
	import { onMount, untrack } from 'svelte';
	import Button from '#lib/components/common/Button.svelte';
	import { splitFileEnding } from '#lib/attachments/fileEnding.ts';

	interface Props {
		/** The stored name the form starts from. */
		filename: string;
		saving: boolean;
		error: string | null;
		/** `typed` is the field's text, without the fixed ending. */
		onsave: (typed: string) => void;
		oncancel: () => void;
	}

	let { filename, saving, error, onsave, oncancel }: Props = $props();

	const uid = $props.id();
	const start = untrack(() => splitFileEnding(filename));
	let typed = $state(start.stem);
	let formEl: HTMLFormElement;
	let fieldEl: HTMLInputElement;

	onMount(() => {
		fieldEl.focus({ preventScroll: true });
		fieldEl.select();
	});

	// A refused name is fixed in the field, so focus goes there from Save, but not
	// from somewhere the person has since moved to.
	$effect(() => {
		if (!error) return;
		const active = document.activeElement;
		if (!active || active === document.body || formEl.contains(active)) {
			fieldEl.focus({ preventScroll: true });
		}
	});

	function onkeydown(e: KeyboardEvent) {
		// Enter and Escape belong to an input method that is composing. Safari ends
		// the composition before this event and marks it only by keyCode 229, and
		// would submit the form on it.
		if (e.isComposing || e.keyCode === 229) {
			if (e.key === 'Enter') e.preventDefault();
			if (e.key === 'Escape') e.stopPropagation();
			return;
		}
		if (e.key !== 'Escape') return;
		e.preventDefault();
		e.stopPropagation();
		oncancel();
	}

	function onsubmit(e: SubmitEvent) {
		e.preventDefault();
		if (!saving) onsave(typed);
	}
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions (Escape from any control in it) -->
<form bind:this={formEl} class="attachment-rename" aria-label="Rename file" {onsubmit} {onkeydown}>
	<label for="{uid}-name">File name</label>
	<div class="attachment-rename-row">
		<input
			bind:this={fieldEl}
			bind:value={typed}
			id="{uid}-name"
			type="text"
			dir="auto"
			autocomplete="off"
			autocapitalize="off"
			spellcheck="false"
			enterkeyhint="done"
			readonly={saving}
			aria-invalid={error ? 'true' : undefined}
			aria-describedby="{start.ending ? `${uid}-ending ` : ''}{error ? `${uid}-error ` : ''}{uid}-note"
		/>
		{#if start.ending}
			<bdi class="attachment-rename-ending" id="{uid}-ending" title={start.ending}>{start.ending}</bdi>
		{/if}
	</div>
	{#if error}
		<p class="attachment-rename-error" id="{uid}-error" role="alert">{error}</p>
	{/if}
	<p class="attachment-rename-note" id="{uid}-note">Links already in text keep the old name.</p>
	<div class="attachment-rename-buttons">
		<Button touch onclick={oncancel}>Cancel</Button>
		<!-- Not `disabled` while saving: that would drop the focus it holds. -->
		<Button touch variant="primary" type="submit" aria-disabled={saving}>
			{saving ? 'Saving…' : 'Save'}
		</Button>
	</div>
</form>

<style>
	.attachment-rename {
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

	.attachment-rename-row {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		min-width: 0;
	}

	input {
		flex: 1 1 auto;
		min-width: 0;
		box-sizing: border-box;
		padding: 6px 10px;
		font-size: calc(14px * var(--text-scale, 1));
		/* The viewer turns selection off for its gestures. Safari would refuse typing too. */
		user-select: text;
		-webkit-user-select: text;
	}

	input[aria-invalid='true'] {
		border-color: var(--accent-red);
	}

	/* An ending has no length limit of its own, so it gives way before the field does. */
	.attachment-rename-ending {
		flex: 0 1 auto;
		max-width: 40%;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
		color: var(--text-secondary);
	}

	p {
		margin: 0;
		font-size: calc(12px * var(--text-scale, 1));
		line-height: 1.35;
		overflow-wrap: anywhere;
	}

	.attachment-rename-note {
		color: var(--text-secondary);
	}

	.attachment-rename-error {
		color: var(--accent-red);
	}

	.attachment-rename-buttons {
		display: flex;
		justify-content: flex-end;
		gap: var(--space-2);
	}

	/* The size at which iOS does not zoom into a field, and a full touch target. */
	@media (max-width: 768px), (pointer: coarse) {
		input {
			min-height: 44px;
			font-size: max(16px, calc(14px * var(--text-scale, 1)));
		}
	}
</style>
