<!--
	The sign-in card's last step after a code: an offer to add a passkey
	(TASK-5609). The person is already signed in, so every way out of it goes on
	to `onfinished`.
-->
<script lang="ts">
	import { onMount, tick } from 'svelte';
	import { api, PadApiError } from '#lib/api/client.ts';
	import { addPasskey } from '#lib/auth/passkey.ts';

	let { onfinished }: {
		/** Goes on to where the sign-in was headed. Rejects when it could not. */
		onfinished: (added: boolean) => Promise<void>;
	} = $props();

	// The server takes a sign-in as proof for adding a passkey for this long.
	const OFFER_MS = 10 * 60 * 1000;

	const uid = $props.id();
	let view = $state<'offer' | 'expired' | 'continue'>('offer');
	let adding = $state(false);
	let leaving = $state(false);
	let error = $state('');
	let primary = $state<HTMLButtonElement>();
	let added = false;
	let shownAt = 0;
	const prompt = new AbortController();

	// A sleeping computer stops timers, so the clock is read as well.
	const isExpired = () => Date.now() - shownAt >= OFFER_MS;

	onMount(() => {
		shownAt = Date.now();
		primary?.focus();
		const timer = setTimeout(() => {
			if (view === 'offer' && !adding && !leaving) void expire();
		}, OFFER_MS);
		return () => {
			clearTimeout(timer);
			prompt.abort();
		};
	});

	async function focusPrimary() {
		await tick();
		primary?.focus();
	}

	function expire() {
		error = '';
		view = 'expired';
		return focusPrimary();
	}

	async function add() {
		if (isExpired()) return expire();
		adding = true;
		error = '';
		try {
			await addPasskey(prompt.signal);
			if (prompt.signal.aborted) return;
			added = true;
		} catch (err) {
			if (prompt.signal.aborted) return;
			// The server no longer takes this sign-in as proof, so a retry here cannot succeed.
			const tooOld = err instanceof PadApiError && (err.code === 'step_up_required' || err.code === 'reauth_required');
			if (tooOld || isExpired()) return expire();
			error = "That didn't work. Try again?";
			return focusPrimary();
		} finally {
			adding = false;
		}
		await leave();
	}

	async function leave() {
		prompt.abort();
		leaving = true;
		error = '';
		try {
			await onfinished(added);
		} catch (err) {
			error = err instanceof Error && err.message ? err.message : 'Something went wrong. Please try again.';
			view = 'continue';
			leaving = false;
			await focusPrimary();
		}
	}

	function decline() {
		// Going on matters more than the answer: unsaved, the offer comes back.
		api.auth.passkeys.declineOffer().catch(() => {});
		void leave();
	}
</script>

<!-- A direct child of the card, like the other steps' titles, which app.css styles there. -->
{#if view !== 'continue'}
	<p class="subtitle" id={uid}>{view === 'offer' ? 'Use a passkey next time?' : 'You can add one in Settings.'}</p>
{/if}
<div class="offer" role="group" aria-labelledby={view === 'continue' ? undefined : uid}>
	{#if view === 'offer'}
		{#if error}<p class="error" role="alert">{error}</p>{/if}
		<button type="button" bind:this={primary} onclick={add} disabled={adding || leaving}>Add a passkey</button>
		<div class="others">
			<button type="button" class="plain" onclick={leave} disabled={leaving}>Not now</button>
			<button type="button" class="plain" onclick={decline} disabled={leaving}>Don't ask again</button>
		</div>
	{:else}
		{#if error}<p class="error" role="alert">{error}</p>{/if}
		<button type="button" bind:this={primary} onclick={leave} disabled={leaving}>Continue</button>
	{/if}
</div>

<style>
	.offer {
		display: flex;
		flex-direction: column;
		gap: var(--space-4);
	}

	.subtitle {
		margin-bottom: var(--space-8);
		color: var(--text-muted);
		font-size: 0.9rem;
	}

	.others {
		display: flex;
		flex-direction: column;
	}

	.error {
		color: var(--accent-red);
		font-size: 0.85rem;
		text-align: left;
	}

	button {
		width: 100%;
		padding: var(--space-3) var(--space-4);
		background: var(--accent-primary-strong);
		color: #fff;
		border: none;
		border-radius: var(--radius);
		font-size: 0.95rem;
		font-weight: 500;
		font-family: var(--font-ui);
		cursor: pointer;
		transition: opacity 0.15s;
	}

	button:hover:not(:disabled) {
		opacity: 0.9;
	}

	button:disabled {
		opacity: 0.6;
		cursor: not-allowed;
	}

	.plain {
		padding: var(--space-2) var(--space-4);
		background: transparent;
		color: var(--text-muted);
		font-size: 0.85rem;
		font-weight: 400;
	}

	.plain:hover:not(:disabled) {
		color: var(--text-primary);
		opacity: 1;
	}
</style>
