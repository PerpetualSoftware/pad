<script lang="ts">
	import { onDestroy, onMount, tick } from 'svelte';
	import { api } from '#lib/api/client.ts';
	import { passkeySupported, proveWithPasskey } from '#lib/auth/passkey.ts';
	import { autoSubmitCode } from '#lib/auth/autoSubmitCode.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import Button from '#lib/components/common/Button.svelte';
	import type { StepUpStatus, StepUpProof } from '#lib/types/index.ts';

	let { factor, unavailableReason, passkey = false, onverified, oncancel, formId, description = 'Verify your identity to increase this key’s access. Verification lasts 10 minutes in this session.', busy = $bindable(false), canVerify = $bindable(false) }: {
		factor: StepUpStatus['factor'];
		unavailableReason?: StepUpStatus['unavailable_reason'];
		/** The account has a passkey that can stand in for the code. */
		passkey?: boolean;
		description?: string;
		onverified: () => void;
		/** Without formId: puts a Cancel button beside the prompt's own. */
		oncancel?: () => void;
		/** A hosting dialog supplies its own submit button for this form. */
		formId?: string;
		busy?: boolean;
		canVerify?: boolean;
	} = $props();
	const uid = $props.id();
	const headingId = `${uid}-heading`;
	const errorId = `${uid}-error`;
	let code = $state('');
	let password = $state('');
	let recovery = $state(false);
	// The passkey prompt replaces the code field until the person asks for a code.
	let passkeyGone = $state(false);
	let wantsCode = $state(false);
	const canUsePasskey = $derived(factor === 'totp' && passkey && !passkeyGone && passkeySupported());
	const passkeyMode = $derived(canUsePasskey && !wantsCode);
	// The open passkey try; cleared to make it stale.
	let passkeyTry: AbortController | null = null;
	$effect(() => { canVerify = factor !== 'unavailable' && !busy && (passkeyMode || !!(factor === 'password' ? password : code.trim())); });
	let sent = $state(false);
	let error = $state('');
	let headingEl = $state<HTMLHeadingElement>();
	let passwordEl = $state<HTMLInputElement>();
	let codeEl = $state<HTMLInputElement>();
	let sendEl = $state<HTMLButtonElement>();
	let formEl = $state<HTMLFormElement>();
	let mounted = true;
	// A code and a passkey sent side by side must not both report success.
	let verified = false;
	onDestroy(() => { mounted = false; passkeyTry?.abort(); });

	// The prompt replaces the edit form, so focus would otherwise fall to <body>.
	onMount(() => {
		if (passkeyMode) void focusSubmit();
		else if (factor === 'password') passwordEl?.focus();
		else if (factor === 'totp') codeEl?.focus();
		else if (factor === 'email') sendEl?.focus();
		else headingEl?.focus();
	});

	async function focusCode() {
		await tick();
		if (mounted) codeEl?.focus();
	}
	// The submit button is ours or, with formId, the dialog's.
	async function focusSubmit() {
		await tick();
		if (!mounted) return;
		const submit = [...(formEl?.elements ?? [])].find((el) => el instanceof HTMLButtonElement && el.type === 'submit');
		(submit as HTMLButtonElement | undefined)?.focus();
	}
	function succeed() {
		if (verified) return;
		verified = true;
		password = ''; code = '';
		onverified();
	}
	function useCode() {
		if (passkeyTry) { passkeyTry.abort(); passkeyTry = null; busy = false; }
		error = ''; wantsCode = true;
		void focusCode();
	}
	function usePasskeyInstead() {
		wantsCode = false;
		void verifyPasskey();
	}
	async function verifyPasskey() {
		const sameIdentity = authStore.identityFence();
		const thisTry = new AbortController();
		const isStale = () => !mounted || !sameIdentity() || passkeyTry !== thisTry;
		passkeyTry = thisTry;
		busy = true; error = '';
		let failed = false;
		try {
			const proof = await proveWithPasskey('step_up', thisTry.signal);
			if (isStale()) return;
			if (!proof) {
				passkeyGone = true;
				void focusCode();
				return;
			}
			await api.auth.stepUp.verify({ passkey: proof });
			// Even if the code field was opened meanwhile: the session is verified now.
			if (mounted && sameIdentity()) succeed();
		} catch {
			if (isStale()) return;
			error = "That didn't work. Try again, or use a code.";
			failed = true;
		} finally {
			if (!isStale()) { passkeyTry = null; busy = false; }
		}
		if (failed) void focusSubmit();
	}
	function toggleRecovery() {
		recovery = !recovery; code = ''; error = '';
		void focusCode();
	}
	async function sendCode() {
		const sameIdentity = authStore.identityFence();
		const current = () => mounted && sameIdentity();
		let ok = false;
		busy = true; error = '';
		try {
			await api.auth.stepUp.sendEmailCode();
			if (current()) { sent = true; ok = true; }
		} catch (err) {
			if (current()) error = err instanceof Error ? err.message : 'Could not send the code.';
		} finally {
			if (current()) busy = false;
		}
		// busy disabled Send code, so move focus only once busy has cleared:
		// to the code input on success, back to Send code on failure.
		if (!current()) return;
		if (ok) void focusCode();
		else { await tick(); if (mounted) sendEl?.focus(); }
	}
	async function verify(event: SubmitEvent) {
		event.preventDefault();
		if (busy) return;
		if (passkeyMode) return verifyPasskey();
		const sameIdentity = authStore.identityFence();
		const current = () => mounted && sameIdentity();
		const proof: StepUpProof = factor === 'password' ? { password } : recovery ? { recovery_code: code.trim() } : { code: code.trim() };
		let failed = false;
		busy = true; error = '';
		try {
			await api.auth.stepUp.verify(proof);
			if (!current()) return;
			succeed();
		} catch (err) {
			if (current()) { error = err instanceof Error ? err.message : 'Verification failed.'; failed = true; }
		} finally {
			if (current()) busy = false;
		}
		// busy disabled the focused control, so return focus to the field once it is enabled again.
		if (failed && current()) void focusField();
	}
	async function focusField() {
		await tick();
		if (!mounted) return;
		if (factor === 'password') passwordEl?.focus();
		else codeEl?.focus();
	}
</script>

<div class="step-up">
	<h3 id={headingId} bind:this={headingEl} tabindex="-1">Verify it’s you</h3>
	{#if factor === 'unavailable'}
		{#if unavailableReason === 'sign_in_again'}
			<p>This session started before you turned on two-factor authentication. Sign out and sign in again, then retry within 10 minutes.</p>
		{:else}
			<p>No verification method is available for this account. Sign out and sign in again, then retry within 10 minutes, or turn on two-factor authentication.</p>
		{/if}
		{#if oncancel}<div class="actions"><Button variant="secondary" onclick={oncancel}>Cancel</Button></div>{/if}
	{:else}
		<form id={formId} bind:this={formEl} onsubmit={verify} aria-labelledby={headingId}>
			{#if description && !passkeyMode}<p>{description}</p>{/if}
			{#if passkeyMode}
				{#if !formId}
					<div class="actions">
						<Button variant="primary" type="submit" disabled={!canVerify}>{busy ? 'Waiting for your passkey…' : 'Use your passkey'}</Button>
						{#if oncancel}<Button variant="secondary" onclick={oncancel}>Cancel</Button>{/if}
					</div>
				{/if}
				<div class="toggle-row"><Button variant="ghost" onclick={useCode}>Use a code instead</Button></div>
			{:else if factor === 'password'}
				<label for="step-up-password">Password</label>
				<input id="step-up-password" type="password" autocomplete="current-password" bind:this={passwordEl} bind:value={password} disabled={busy} required aria-invalid={error ? 'true' : undefined} aria-describedby={error ? errorId : undefined} />
			{:else}
				{#if factor === 'email'}
					<p class="email-note">A single-use code will be emailed to you. It expires in 10 minutes.</p>
					<div class="send-row">
						<Button variant="secondary" bind:element={sendEl} onclick={sendCode} disabled={busy}>{sent ? 'Send another code' : 'Send code'}</Button>
						{#if sent}<p role="status" class="status">Code sent. Check your email.</p>{/if}
					</div>
				{/if}
				<label for="step-up-code">{recovery ? 'Recovery code' : factor === 'totp' ? 'Authenticator code' : 'Email code'}</label>
				<input id="step-up-code" type="text" inputmode={recovery ? 'text' : 'numeric'} autocomplete="one-time-code" bind:this={codeEl} bind:value={code} use:autoSubmitCode={!recovery} disabled={busy} required aria-invalid={error ? 'true' : undefined} aria-describedby={error ? errorId : undefined} />
				{#if factor === 'totp'}
					<div class="toggle-row">
						<Button variant="ghost" onclick={toggleRecovery} disabled={busy}>{recovery ? 'Use an authenticator code' : 'Use a recovery code'}</Button>
						{#if canUsePasskey}<Button variant="ghost" onclick={usePasskeyInstead} disabled={busy}>Use your passkey</Button>{/if}
					</div>
				{/if}
			{/if}
			{#if error}<p id={errorId} role="alert" class="error">{error}</p>{/if}
			{#if !formId && !passkeyMode}
				<div class="actions">
					<Button variant="primary" type="submit" disabled={!canVerify}>{busy ? 'Verifying…' : 'Verify'}</Button>
					{#if oncancel}<Button variant="secondary" onclick={oncancel} disabled={busy}>Cancel</Button>{/if}
				</div>
			{/if}
		</form>
	{/if}
</div>

<style>
	h3 { margin: 0 0 .25rem; font-size: 1rem; font-weight: 600; }
	h3:focus { outline: none; }
	h3:focus-visible { outline: 2px solid var(--accent-primary); outline-offset: 2px; }
	label { display: block; margin: 1rem 0 .4rem; font-weight: 500; }
	input { width: 100%; box-sizing: border-box; padding: .6rem; border: 1px solid var(--border); border-radius: 6px; background: var(--bg-primary); color: var(--text-primary); }
	p { line-height: 1.5; }
	.email-note { margin: .5rem 0 0; }
	.send-row { display: flex; flex-direction: column; align-items: flex-start; gap: .5rem; margin-top: .75rem; }
	.send-row .status { margin: 0; }
	.toggle-row { display: flex; flex-wrap: wrap; margin-top: .5rem; }
	.error { margin: .5rem 0 0; color: var(--accent-red); }
	.actions { display: flex; gap: var(--space-2); margin-top: 1rem; }
</style>
