<script lang="ts">
	import { confirmSignOut, signOutFinished, signOutLogout } from '#lib/stores/signOutGuard.svelte.ts';
	import { onMount } from 'svelte';
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import { api, PadApiError } from '#lib/api/client.ts';
	import type { User } from '#lib/types/index.ts';
	import { requestedLine } from './cliAuthContext';

	let status = $state<
		'loading' | 'pending' | 'approved' | 'expired' | 'error' | 'success' | 'already_approved' | 'denied'
	>('loading');
	let error = $state('');
	let approving = $state(false);
	let denying = $state(false);
	// Who asked (TASK-2253). The agent is requester-controlled text: it is
	// rendered as text, never as markup, and labelled as their claim.
	let requested = $state('');
	let requesterAgent = $state('');
	let switchingAccount = $state(false);
	let currentUser = $state<User | null>(null);

	onMount(async () => {
		const code = page.params.code;
		if (!code) {
			status = 'error';
			error = 'Missing CLI session code.';
			return;
		}

		try {
			const session = await api.auth.cli.getSession(code);

			if (session.status === 'expired') {
				status = 'expired';
				return;
			}

			if (session.status === 'approved') {
				status = 'already_approved';
				return;
			}
			requested = requestedLine(session.created_at, session.requester_ip);
			requesterAgent = session.requester_user_agent ?? '';

			// Session is pending — check if user is logged in
			const authSession = await api.auth.session();
			if (!authSession.authenticated) {
				goto(`/login?redirect=/auth/cli/${code}`, { replaceState: true });
				return;
			}

			// Best-effort load of the current user so we can show which account
			// the CLI session is about to be linked to. If this fails, the chip
			// just won't render but the Approve flow still works.
			try {
				currentUser = await api.auth.me();
			} catch {
				currentUser = null;
			}

			status = 'pending';
		} catch (err: unknown) {
			if (err instanceof PadApiError && err.code === 'cli_auth_denied') {
				status = 'denied';
				return;
			}
			status = 'error';
			error = 'This link is invalid or has expired. Run `pad auth login` again.';
		}
	});

	async function handleApprove() {
		const code = page.params.code;
		if (!code) {
			error = 'Missing CLI session code.';
			return;
		}
		approving = true;
		error = '';

		try {
			await api.auth.cli.approveSession(code);
			status = 'success';
		} catch (err: unknown) {
			if (err instanceof PadApiError && err.code === 'cli_auth_denied') {
				status = 'denied';
			} else if (err instanceof Error) {
				error = err.message || 'Failed to approve session.';
			} else {
				error = 'Failed to approve session.';
			}
		} finally {
			approving = false;
		}
	}

	// TASK-2253: refuse a sign-in this person did not start. The terminal
	// that asked stops waiting on its next poll.
	async function handleDeny() {
		const code = page.params.code;
		if (!code) {
			error = 'Missing CLI session code.';
			return;
		}
		denying = true;
		error = '';
		try {
			await api.auth.cli.denySession(code);
			status = 'denied';
		} catch (err: unknown) {
			if (err instanceof PadApiError && err.code === 'already_approved') {
				status = 'already_approved';
			} else if (err instanceof PadApiError && err.code === 'expired') {
				status = 'expired';
			} else {
				error = err instanceof Error && err.message ? err.message : 'Failed to deny the request.';
			}
		} finally {
			denying = false;
		}
	}

	async function handleSwitchAccount() {
		const code = page.params.code;
		if (!code) {
			error = 'Missing CLI session code.';
			return;
		}
		// BUG-3571: unsaved edits in an open item are asked about first.
		if (!(await confirmSignOut())) return;
		switchingAccount = true;
		error = '';
		try {
			await signOutLogout(() => api.auth.logout());
		} catch (err: unknown) {
			// Surface the failure rather than swallowing it: if the server
			// did not invalidate the session cookie, navigating to /login
			// would bounce straight back here authenticated and "switch
			// accounts" would appear to be a no-op. Showing the error
			// gives the user a clear next step (retry / close the tab).
			switchingAccount = false;
			error =
				err instanceof Error && err.message
					? `Couldn't sign you out: ${err.message}`
					: "Couldn't sign you out. Please try again or close this tab.";
			return;
		}
		await goto(`/login?redirect=/auth/cli/${code}`, { replaceState: true });
		signOutFinished();
	}
</script>

<div class="login-page">
	<div class="login-card">
		<h1 class="logo">Pad</h1>

		{#if status === 'loading'}
			<p class="subtitle">Verifying session...</p>
		{:else if status === 'error' || status === 'expired'}
			<p class="subtitle">Session unavailable</p>
			<p class="error-message">
				{status === 'expired'
					? 'This link is invalid or has expired. Run `pad auth login` again.'
					: error}
			</p>
		{:else if status === 'already_approved'}
			<p class="subtitle">Already approved</p>
			<p class="success-message">This session has already been approved.</p>
		{:else if status === 'pending'}
			<p class="subtitle">Authorize CLI session</p>
			<p class="description">
				A CLI session is requesting access to your account. Approve this request to sign in from the terminal.
			</p>
			{#if requested || requesterAgent}
				<div class="request-context">
					{#if requested}
						<p class="requested">{requested}</p>
					{/if}
					{#if requesterAgent}
						<p class="agent">
							<span class="agent-text">{requesterAgent}</span>
							<span class="agent-label">reported by the requester</span>
						</p>
					{/if}
				</div>
			{/if}

			{#if currentUser}
				<div class="account-chip">
					{#if currentUser.avatar_url}
						<img
							class="avatar"
							src={currentUser.avatar_url}
							alt=""
							width="32"
							height="32"
						/>
					{/if}
					<div class="account-info">
						<div class="account-name">{currentUser.name || currentUser.username}</div>
						<div class="account-email">{currentUser.email}</div>
					</div>
				</div>
				<button
					type="button"
					class="link-button"
					onclick={handleSwitchAccount}
					disabled={switchingAccount || approving || denying}
				>
					{#if switchingAccount}
						Switching...
					{:else}
						I'm not {currentUser.name || currentUser.username} — switch accounts
					{/if}
				</button>
			{/if}

			{#if error}
				<p class="error" role="alert">{error}</p>
			{/if}

			<p class="warning">Only approve if you just ran <code>pad auth login</code> yourself.</p>

			<div class="actions">
				<button
					type="button"
					class="deny"
					onclick={handleDeny}
					disabled={approving || denying || switchingAccount}
				>
					{denying ? 'Denying...' : 'Deny'}
				</button>
				<button type="button" onclick={handleApprove} disabled={approving || denying || switchingAccount}>
					{approving ? 'Approving...' : 'Approve'}
				</button>
			</div>
		{:else if status === 'success'}
			<p class="subtitle">Authorized</p>
			<p class="success-message">CLI session authorized. You can close this tab.</p>
			<p class="not-you">
				Not you? <a href="/settings/account">Change your password</a>. That signs out every other session,
				including this one.
			</p>
			<a href="/" class="primary-link">Go to your workspaces</a>
		{:else if status === 'denied'}
			<p class="subtitle">Request denied</p>
			<p class="success-message">
				Nothing was approved. The terminal that asked will stop waiting. You can close this tab.
			</p>
		{/if}
	</div>
</div>

<style>
	.login-page {
		display: flex;
		align-items: center;
		justify-content: center;
		min-height: 100vh;
		background: var(--bg-primary);
		padding: var(--space-4);
	}

	.login-card {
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
		margin-bottom: var(--space-6);
	}

	.description {
		color: var(--text-secondary);
		font-size: 0.85rem;
		line-height: 1.5;
		margin-bottom: var(--space-6);
		text-align: left;
	}

	.error-message {
		color: var(--accent-red);
		font-size: 0.85rem;
		line-height: 1.5;
	}

	.error {
		color: var(--accent-red);
		font-size: 0.85rem;
		text-align: left;
		margin-bottom: var(--space-4);
	}

	.success-message {
		color: var(--text-secondary);
		font-size: 0.9rem;
		line-height: 1.5;
	}

	button {
		width: 100%;
		padding: var(--space-3) var(--space-4);
		background: var(--accent-blue);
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

	.primary-link {
		display: block;
		width: 100%;
		padding: var(--space-3) var(--space-4);
		margin-top: var(--space-4);
		background: var(--accent-blue);
		color: #fff;
		border: none;
		border-radius: var(--radius);
		font-size: 0.95rem;
		font-weight: 500;
		font-family: var(--font-ui);
		text-align: center;
		text-decoration: none;
		transition: opacity 0.15s;
	}

	.primary-link:hover {
		opacity: 0.9;
	}

	.account-chip {
		display: flex;
		align-items: center;
		gap: var(--space-3);
		width: 100%;
		padding: var(--space-3);
		background: var(--bg-primary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		margin-bottom: var(--space-3);
		text-align: left;
	}

	.avatar {
		width: 32px;
		height: 32px;
		border-radius: 50%;
		object-fit: cover;
		flex-shrink: 0;
	}

	.account-info {
		display: flex;
		flex-direction: column;
		min-width: 0;
		flex: 1;
	}

	.account-name {
		color: var(--text-primary);
		font-size: 0.9rem;
		font-weight: 500;
		line-height: 1.3;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.account-email {
		color: var(--text-muted);
		font-size: 0.8rem;
		line-height: 1.3;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	button.link-button {
		width: 100%;
		padding: 0;
		background: none;
		color: var(--text-muted);
		border: none;
		border-radius: 0;
		font-size: 0.8rem;
		font-weight: 400;
		font-family: var(--font-ui);
		text-align: center;
		cursor: pointer;
		margin-bottom: var(--space-5);
		transition: color 0.15s;
	}

	button.link-button:hover:not(:disabled) {
		color: var(--text-primary);
		opacity: 1;
		text-decoration: underline;
	}

	.request-context {
		text-align: left;
		margin-bottom: var(--space-5);
		padding: var(--space-3);
		background: var(--bg-primary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		font-size: 0.8rem;
		line-height: 1.4;
	}

	.request-context p {
		margin: 0;
	}

	.requested {
		color: var(--text-secondary);
	}

	.request-context .agent {
		margin-top: var(--space-1);
		color: var(--text-muted);
		display: flex;
		flex-direction: column;
	}

	.agent-text {
		overflow-wrap: anywhere;
		font-family: var(--font-mono);
	}

	.agent-label {
		font-style: italic;
	}

	.warning {
		color: var(--text-primary);
		font-size: 0.85rem;
		font-weight: 500;
		line-height: 1.4;
		text-align: left;
		margin-bottom: var(--space-4);
	}

	.actions {
		display: flex;
		gap: var(--space-3);
	}

	button.deny {
		background: var(--bg-primary);
		color: var(--text-primary);
		border: 1px solid var(--border);
	}

	.not-you {
		color: var(--text-secondary);
		font-size: 0.85rem;
		line-height: 1.5;
		margin-top: var(--space-4);
		text-align: left;
	}

	.not-you a {
		color: var(--accent-primary-strong);
	}

	button.link-button:disabled {
		opacity: 0.6;
		cursor: not-allowed;
	}
</style>
