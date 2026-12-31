<script lang="ts">
	import PasswordRuleHint from '#lib/components/auth/PasswordRuleHint.svelte';
	import { isPasswordRuleError, localPasswordProblem, passwordDescribedBy } from '#lib/auth/passwordRule.ts';
	import { onMount } from 'svelte';
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import { api } from '#lib/api/client.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import AuthHeader from '#lib/components/auth/AuthHeader.svelte';
	import AuthFooter from '#lib/components/auth/AuthFooter.svelte';
	import { autofocus } from '#lib/a11y/autofocus.ts';

	let token = $derived(page.params.token ?? '');

	onMount(() => {
		// Hydrate authStore so AuthHeader can branch on cloudMode. See the
		// matching pattern in /forgot-password — without this, a user landing
		// on a reset-password link after a logout sees the self-hosted layout
		// even on Pad Cloud. Swallow fetch errors so the reset flow stays
		// usable even if the session endpoint is unreachable.
		authStore.ensureLoaded().catch(() => {});
	});

	let password = $state('');
	let confirmPassword = $state('');
	let error = $state('');
	// A refusal for the password itself, shown on the field (TASK-2260).
	let passwordError = $state('');
	let loading = $state(false);

	async function handleSubmit() {
		error = '';
		passwordError = localPasswordProblem(password) ?? '';
		if (passwordError) return;
		if (password !== confirmPassword) {
			error = 'Passwords do not match.';
			return;
		}

		loading = true;
		try {
			const result = await api.auth.resetPassword(token, password);
			// A 2FA account gets no session from a reset (BUG-3322): the
			// new password is set, and the TOTP step happens at sign-in.
			if (result.requires_login) {
				await goto('/login?notice=password_reset', { replaceState: true });
				loading = false;
				return;
			}
			// A full load, because the root layout reads the session only on mount.
			// authStore.load() + goto could show an error after a reset that worked.
			// The form stays busy while the page unloads: the token is spent.
			window.location.replace('/');
		} catch (err: unknown) {
			if (err instanceof Error && isPasswordRuleError(err.message)) {
				passwordError = err.message;
			} else if (err instanceof Error) {
				error = err.message || 'Failed to reset password.';
			} else {
				error = 'Failed to reset password.';
			}
			loading = false;
		}
	}
</script>

<AuthHeader cloudMode={authStore.cloudMode} />

<div class="page" class:cloud-mode={authStore.cloudMode}>
	<div class="card">
		{#if !authStore.cloudMode}
			<h1 class="logo">Pad</h1>
		{/if}
		<p class="subtitle">Set a new password</p>

		<form class="form" method="post" novalidate onsubmit={(e) => { e.preventDefault(); handleSubmit(); }}>
			<label class="field-label" for="reset-password">New password</label>
			<input
				id="reset-password"
				name="new-password"
				use:autofocus
				type="password"
				bind:value={password}
				disabled={loading}
				autocomplete="new-password"
				aria-describedby={passwordDescribedBy('reset-password', passwordError)}
				aria-invalid={passwordError ? 'true' : undefined}
			/>
			<PasswordRuleHint id="reset-password" error={passwordError} />

			<label class="field-label" for="reset-confirm-password">Confirm new password</label>
			<input
				id="reset-confirm-password"
				name="confirm-password"
				type="password"
				bind:value={confirmPassword}
				disabled={loading}
				autocomplete="new-password"
			/>

			{#if error}
				<p class="error" role="alert">{error}</p>
			{/if}

			<button type="submit" disabled={loading}>
				{#if loading}
					Resetting...
				{:else}
					Reset password
				{/if}
			</button>
		</form>

		<p class="back-link">
			<a href="/login">Back to sign in</a>
		</p>
	</div>

	<AuthFooter cloudMode={authStore.cloudMode} />
</div>

<style>
	.page {
		display: flex;
		flex-direction: column;
		align-items: center;
		justify-content: center;
		min-height: 100vh;
		background: var(--bg-primary);
		padding: var(--space-4);
	}

	.page.cloud-mode {
		padding-top: 4rem;
	}

	.card {
		width: 100%;
		max-width: 360px;
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-radius: var(--radius-lg);
		padding: var(--space-10) var(--space-8);
		text-align: center;
	}

	.logo {
		font-size: 2rem;
		font-weight: 700;
		color: var(--text-primary);
		letter-spacing: -0.02em;
		margin-bottom: var(--space-2);
	}

	.subtitle {
		color: var(--text-muted);
		font-size: 0.9rem;
		margin-bottom: var(--space-8);
	}

	.form {
		display: flex;
		flex-direction: column;
		gap: var(--space-4);
	}

	input {
		width: 100%;
		padding: var(--space-3) var(--space-4);
		background: var(--bg-tertiary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		color: var(--text-primary);
		font-size: 0.95rem;
		font-family: var(--font-ui);
		outline: none;
		transition: border-color 0.15s;
	}

	input::placeholder { color: var(--text-muted); }
	input:focus { border-color: var(--accent-blue); }
	input:disabled { opacity: 0.6; }

	.error {
		color: var(--accent-red);
		font-size: 0.85rem;
		text-align: left;
	}

	button {
		width: 100%;
		padding: var(--space-3) var(--space-4);
		background: var(--accent-primary-strong); /* white text: AA in both themes (TASK-3509) */
		color: #fff;
		border: none;
		border-radius: var(--radius);
		font-size: 0.95rem;
		font-weight: 500;
		font-family: var(--font-ui);
		cursor: pointer;
		transition: opacity 0.15s;
	}

	button:hover:not(:disabled) { opacity: 0.9; }
	button:disabled { opacity: 0.6; cursor: not-allowed; }

	.back-link {
		margin-top: var(--space-6);
		color: var(--text-muted);
		font-size: 0.85rem;
	}

	.back-link a {
		color: var(--accent-blue);
		text-decoration: none;
	}

	.back-link a:hover { text-decoration: underline; }
</style>
