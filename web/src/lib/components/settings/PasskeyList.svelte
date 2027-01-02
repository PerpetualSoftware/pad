<!--
	The account's passkeys, inside the Two-Factor Authentication card
	(TASK-5609). Mounted only while 2FA is on: turning it off deletes them.
-->
<script lang="ts">
	import { onDestroy, onMount, tick } from 'svelte';
	import { api, PadApiError } from '#lib/api/client.ts';
	import { addPasskey, passkeySupported } from '#lib/auth/passkey.ts';
	import { toastStore } from '#lib/stores/toast.svelte.ts';
	import Button from '#lib/components/common/Button.svelte';
	import StepUpPrompt from '#lib/components/auth/StepUpPrompt.svelte';
	import type { Passkey, PasskeyList, StepUpStatus } from '#lib/types/index.ts';

	let { list = $bindable(null), onsigninagain }: {
		/** What the server last answered; null until it has. */
		list?: PasskeyList | null;
		/** Signs out and comes back here through /login. Rejects if it could not. */
		onsigninagain: () => Promise<void>;
	} = $props();

	// The server's cap on one account's passkeys.
	const MAX_PASSKEYS = 20;
	const uid = $props.id();

	let loading = $state(false);
	let loadFailed = $state(false);
	let adding = $state(false);
	let addError = $state('');
	let stepUp = $state<StepUpStatus | null>(null);
	let editing = $state<{ id: string; mode: 'rename' | 'remove' } | null>(null);
	let newName = $state('');
	let saving = $state(false);
	let rowError = $state('');
	let root = $state<HTMLDivElement>();
	const prompt = new AbortController();
	onDestroy(() => prompt.abort());

	const passkeys = $derived(list?.passkeys ?? []);
	// Passkeys work at one address, and this page may be open at another.
	const canAdd = $derived(
		!!list && list.available && list.origin === location.origin && list.add !== 'totp_required' && passkeySupported()
	);
	const visible = $derived(loadFailed || canAdd || passkeys.length > 0);

	async function load() {
		if (loading) return;
		loading = true;
		try {
			list = await api.auth.passkeys.list();
			loadFailed = false;
		} catch (err) {
			// A server without passkeys, and a session that may not see them, show nothing.
			const absent = err instanceof PadApiError
				? err.code === 'session_required' || err.code === 'not_found'
				: err instanceof Error && err.message === 'API error: 404';
			loadFailed = !absent;
		} finally {
			loading = false;
		}
	}
	onMount(() => { void load(); });

	async function focusIn(selector: string) {
		await tick();
		root?.querySelector<HTMLElement>(selector)?.focus();
	}

	async function startAdd() {
		addError = '';
		if (list?.add === 'step_up') await verifyThenAdd();
		else await add(true);
	}

	async function verifyThenAdd() {
		adding = true;
		try {
			const status = await api.auth.stepUp.status();
			if (!(status.active_until && Date.parse(status.active_until) > Date.now())) {
				stepUp = status;
				return;
			}
		} catch {
			addError = "That didn't work. Try again.";
			return;
		} finally {
			adding = false;
		}
		await add(false);
	}

	function verified() {
		stepUp = null;
		if (list) list = { ...list, add: 'ready' };
		void add(false);
	}

	function cancelStepUp() {
		stepUp = null;
		void focusIn('.add button');
	}

	async function add(mayVerify: boolean) {
		adding = true;
		addError = '';
		try {
			const passkey = await addPasskey(prompt.signal);
			if (prompt.signal.aborted) return;
			if (list) list = { ...list, passkeys: [...list.passkeys, passkey] };
			toastStore.show('Passkey added.', 'success');
		} catch (err) {
			if (prompt.signal.aborted) return;
			if (err instanceof PadApiError) {
				// What the page knew has gone stale: ask for what the server wants now.
				if (err.code === 'step_up_required' && mayVerify) {
					await verifyThenAdd();
					return;
				}
				await load();
			}
			addError = err instanceof DOMException && err.name === 'InvalidStateError'
				? 'This device already has a passkey for Pad.'
				: "That didn't work. Try again.";
		} finally {
			adding = false;
		}
		void focusIn('.add button');
	}

	async function signInAgain() {
		addError = '';
		adding = true;
		try {
			await onsigninagain();
		} catch (err) {
			addError = err instanceof Error ? err.message : "That didn't work. Try again.";
		} finally {
			adding = false;
		}
	}

	function open(passkey: Passkey, mode: 'rename' | 'remove') {
		editing = { id: passkey.id, mode };
		newName = passkey.name;
		rowError = '';
		void focusIn(mode === 'rename' ? '.rename input' : '.confirm button');
	}

	function close() {
		const edited = editing;
		editing = null;
		rowError = '';
		if (edited) void focusIn(`[data-passkey="${edited.id}"] [data-action="${edited.mode}"]`);
	}

	async function rename(event: SubmitEvent) {
		event.preventDefault();
		const id = editing?.id;
		const name = newName.trim();
		if (!id || !name || saving) return;
		saving = true;
		rowError = '';
		try {
			const renamed = await api.auth.passkeys.rename(id, name);
			if (list) list = { ...list, passkeys: list.passkeys.map((p) => (p.id === id ? renamed : p)) };
			close();
		} catch (err) {
			rowError = err instanceof Error ? err.message : "That didn't work. Try again.";
		} finally {
			saving = false;
		}
	}

	async function remove(id: string) {
		if (saving) return;
		saving = true;
		rowError = '';
		try {
			await api.auth.passkeys.remove(id);
			if (list) list = { ...list, passkeys: list.passkeys.filter((p) => p.id !== id) };
			editing = null;
			toastStore.show('Passkey removed.', 'success');
			void focusIn('h3');
		} catch (err) {
			rowError = err instanceof Error ? err.message : "That didn't work. Try again.";
		} finally {
			saving = false;
		}
	}

	function formatDate(date: string): string {
		return new Date(date).toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' });
	}

	function usedText(passkey: Passkey): string {
		if (!passkey.usable) return `For ${passkey.rp_id}`;
		if (!passkey.last_used_at) return 'Not used yet';
		const used = new Date(passkey.last_used_at);
		return used.toDateString() === new Date().toDateString() ? 'Last used today' : `Last used ${formatDate(passkey.last_used_at)}`;
	}
</script>

{#if visible}
	<div class="passkeys" bind:this={root}>
		<h3 id="{uid}-title" tabindex="-1">Passkeys</h3>
		{#if loadFailed}
			<p class="error" role="alert">Couldn’t load your passkeys.</p>
			<div><Button onclick={load} disabled={loading}>{loading ? 'Retrying…' : 'Retry'}</Button></div>
		{:else}
			{#if passkeys.length > 0}
				<ul aria-labelledby="{uid}-title">
					{#each passkeys as passkey (passkey.id)}
						<li data-passkey={passkey.id}>
							{#if editing?.id === passkey.id && editing.mode === 'rename'}
								<form class="rename" onsubmit={rename}>
									<input type="text" aria-label="Passkey name" maxlength="60" bind:value={newName} disabled={saving} />
									<div class="actions">
										<Button variant="primary" size="sm" touch type="submit" disabled={saving || !newName.trim()}>Save</Button>
										<Button variant="secondary" size="sm" touch onclick={close} disabled={saving}>Cancel</Button>
									</div>
								</form>
							{:else if editing?.id === passkey.id}
								<div class="confirm" role="group" aria-labelledby="{uid}-confirm">
									<p class="name" id="{uid}-confirm">Remove “{passkey.name}”?</p>
									<div class="actions">
										<Button variant="danger" size="sm" touch onclick={() => remove(passkey.id)} disabled={saving}>Remove</Button>
										<Button variant="secondary" size="sm" touch onclick={close} disabled={saving}>Cancel</Button>
									</div>
								</div>
							{:else}
								<div class="info">
									<span class="name">{passkey.name}</span>
									<span class="meta">Added {formatDate(passkey.created_at)} · {usedText(passkey)}</span>
								</div>
								<div class="actions">
									<Button size="sm" touch data-action="rename" aria-label="Rename {passkey.name}" onclick={() => open(passkey, 'rename')} disabled={saving}>Rename</Button>
									<Button variant="danger" size="sm" touch data-action="remove" aria-label="Remove {passkey.name}" onclick={() => open(passkey, 'remove')} disabled={saving}>Remove</Button>
								</div>
							{/if}
							{#if rowError && editing?.id === passkey.id}<p class="error" role="alert">{rowError}</p>{/if}
						</li>
					{/each}
				</ul>
			{/if}
			{#if canAdd}
				{#if passkeys.length >= MAX_PASSKEYS}
					<p class="note">You have {MAX_PASSKEYS} passkeys. Remove one to add another.</p>
				{:else if stepUp}
					<StepUpPrompt factor={stepUp.factor} unavailableReason={stepUp.unavailable_reason} passkey={stepUp.passkey} description="" onverified={verified} oncancel={cancelStepUp} />
				{:else if list?.add === 'sign_in_again'}
					<p class="note">Sign in again to add a passkey.</p>
					{#if addError}<p class="error" role="alert">{addError}</p>{/if}
					<div class="add"><Button onclick={signInAgain} disabled={adding}>Sign in again</Button></div>
				{:else}
					{#if addError}<p class="error" role="alert">{addError}</p>{/if}
					<div class="add"><Button variant="primary" onclick={startAdd} disabled={adding}>Add a passkey</Button></div>
				{/if}
			{/if}
		{/if}
	</div>
{/if}

<style>
	.passkeys {
		display: flex;
		flex-direction: column;
		gap: var(--space-3);
	}

	h3 {
		margin: 0;
		font-size: 0.85rem;
		font-weight: 600;
		color: var(--text-primary);
		outline: none;
	}

	ul {
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
		margin: 0;
		padding: 0;
		list-style: none;
	}

	li {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-3);
		padding: var(--space-3) var(--space-4);
		background: var(--bg-tertiary);
		border-radius: var(--radius);
	}

	.info {
		display: flex;
		flex-direction: column;
		gap: 2px;
		flex: 1 1 0;
		min-width: 0;
	}

	.name {
		margin: 0;
		font-weight: 500;
		font-size: 0.85rem;
		color: var(--text-primary);
		overflow-wrap: anywhere;
	}

	.meta {
		font-size: 0.75rem;
		color: var(--text-muted);
	}

	.rename, .confirm {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-3);
		width: 100%;
	}

	.rename input {
		flex: 1;
		min-width: 0;
		padding: var(--space-2) var(--space-3);
		background: var(--bg-primary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		color: var(--text-primary);
		font-size: 0.9rem;
		font-family: var(--font-ui);
		outline: none;
	}

	.rename input:focus {
		border-color: var(--accent-blue);
	}

	.actions {
		display: flex;
		flex-shrink: 0;
		gap: var(--space-2);
	}

	.note {
		margin: 0;
		font-size: 0.85rem;
		color: var(--text-secondary);
	}

	.error {
		margin: 0;
		width: 100%;
		color: var(--accent-red);
		font-size: 0.85rem;
	}

	@media (max-width: 640px) {
		li, .rename, .confirm {
			flex-direction: column;
			align-items: stretch;
		}

		.add {
			display: flex;
			flex-direction: column;
		}
	}
</style>
