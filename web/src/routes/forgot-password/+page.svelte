<script lang="ts">
	import { onMount } from 'svelte';
	import { api } from '#lib/api/client.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import AuthHeader from '#lib/components/auth/AuthHeader.svelte';
	import AuthFooter from '#lib/components/auth/AuthFooter.svelte';
	import { autofocus } from '#lib/a11y/autofocus.ts';

	let email = $state('');
	let error = $state('');
	let loading = $state(false);
	let sent = $state(false);

	// When a self-host instance has no email provider, no reset link can be
	// sent — so we hide the form and explain the host-side recovery path
	// instead of letting the user submit into a void. Cloud always has email,
	// and emailConfigured defaults to true until the session loads, so the
	// normal form is what renders first / on cloud.
	const noEmailRecovery = $derived(!authStore.cloudMode && !authStore.emailConfigured);

	onMount(() => {
		// Re-populate authStore if a prior logout cleared it (see auth.svelte.ts
		// ensureLoaded). Without this, authStore.cloudMode would stay false here
		// on Pad Cloud after a logout → /forgot-password SPA navigation, and the
		// legal footer would silently disappear. Swallow fetch errors — the page
		// remains functional for users who can't reach the session endpoint.
		authStore.ensureLoaded().catch(() => {});
	});

	async function handleSubmit() {
		error = '';
		if (!email) {
			error = 'Please enter your email.';
			return;
		}

		loading = true;
		try {
			await api.auth.forgotPassword(email);
			sent = true;
		} catch (err: unknown) {
			if (err instanceof Error) {
				error = err.message || 'Something went wrong.';
			} else {
				error = 'Something went wrong.';
			}
		} finally {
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

		{#if noEmailRecovery}
			<p class="subtitle">Reset your password</p>
			<p class="message">
				This Pad instance has no email provider configured, so it can't send reset
				links. Ask whoever runs the server to recover your account from the host:
			</p>
			<pre class="recovery-cmd">pad auth reset-password {email || 'you@example.com'}</pre>
			<p class="message">
				That prints a one-time reset link (or, with <code>--temp-password</code>, a
				temporary password) for them to share with you. It only works when run on
				the server itself.
			</p>
			<p class="back-link">
				<a href="/login">Back to sign in</a>
			</p>
		{:else if sent}
			<p class="subtitle">Check your email</p>
			<p class="message">
				If an account with that email exists, we've sent a password reset link. Check your inbox and spam folder.
			</p>
			<p class="back-link">
				<a href="/login">Back to sign in</a>
			</p>
		{:else}
			<p class="subtitle">Reset your password</p>
			<p class="message">
				Enter your email address and we'll send you a link to reset your password.
			</p>

			<form class="form" method="post" novalidate onsubmit={(e) => { e.preventDefault(); handleSubmit(); }}>
				<label class="field-label" for="forgot-email">Email</label>
				<input
					id="forgot-email"
					name="email"
					use:autofocus
					type="email"
					placeholder="you@example.com"
					bind:value={email}
					disabled={loading}
					autocomplete="email"
				/>

				{#if error}
					<p class="error" role="alert">{error}</p>
				{/if}

				<button type="submit" disabled={loading}>
					{#if loading}
						Sending...
					{:else}
						Send reset link
					{/if}
				</button>
			</form>

			<p class="back-link">
				<a href="/login">Back to sign in</a>
			</p>
		{/if}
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
		margin-bottom: var(--space-4);
	}

	.message {
		color: var(--text-secondary);
		font-size: 0.88rem;
		line-height: 1.5;
		margin-bottom: var(--space-6);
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

	.recovery-cmd {
		text-align: left;
		background: var(--bg-tertiary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		padding: var(--space-3) var(--space-4);
		margin-bottom: var(--space-6);
		font-family: var(--font-mono, monospace);
		font-size: 0.82rem;
		color: var(--text-primary);
		white-space: pre-wrap;
		word-break: break-all;
	}

	.message code {
		font-family: var(--font-mono, monospace);
		font-size: 0.82rem;
		background: var(--bg-tertiary);
		padding: 0.1em 0.35em;
		border-radius: var(--radius-sm, 4px);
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
