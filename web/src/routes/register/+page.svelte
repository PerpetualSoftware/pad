<script lang="ts">
	import PasswordRuleHint from '#lib/components/auth/PasswordRuleHint.svelte';
	import { isPasswordRuleError, localPasswordProblem, passwordDescribedBy } from '#lib/auth/passwordRule.ts';
	import { onMount, tick } from 'svelte';
	import { page } from '$app/state';
	import { api } from '#lib/api/client.ts';
	import SetupRequiredNotice from '#lib/components/auth/SetupRequiredNotice.svelte';
	import AuthHeader from '#lib/components/auth/AuthHeader.svelte';
	import AuthFooter from '#lib/components/auth/AuthFooter.svelte';
	import { claudeButtonVisible } from '#lib/auth/claudeSignIn.ts';
	import AuthOAuthButtons from '#lib/components/auth/AuthOAuthButtons.svelte';
	import AuthIntentBanner from '#lib/components/auth/AuthIntentBanner.svelte';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import {
		recordAuthMethod,
		getLastAuthMethod,
		type AuthMethod
	} from '#lib/auth/lastMethod.ts';
	import { navigateToRedirectTarget, postSignupTarget, redirectQueryFragment, validateRedirect } from '#lib/auth/redirect.ts';
	import { autofocus } from '#lib/a11y/autofocus.ts';

	let name = $state('');
	let username = $state('');
	let email = $state('');
	let password = $state('');
	let confirmPassword = $state('');
	let error = $state('');
	// A refusal for the password itself, shown on the field (TASK-2260).
	let passwordError = $state('');
	let setupRequired = $state(false);
	let setupMethod = $state<'local_cli' | 'docker_exec' | 'cloud' | 'logs_token' | 'open' | undefined>(undefined);
	let loading = $state(false);

	// Cloud self-serve signups (PLAN-1933 DR-1 model b / TASK-1940) create an
	// UNVERIFIED account: it can log in + read but can't create/share until the
	// emailed link is confirmed. When that happens we swap the form for a
	// "check your email" state instead of dropping the user into the app and
	// implying full access. Every other path (self-host, invited, admin-created)
	// returns a verified user and navigates straight in.
	let registered = $state(false);
	let registeredEmail = $state('');
	// Where this signup goes once it is done (TASK-3595); set from the register response.
	let signupTarget = $state<string | null>(null);
	// The username field is a customization, closed until asked for (TASK-3595).
	let usernameOpen = $state(false);

	// A taken generated name opens the field for good: editing it resets the
	// availability check, and the field must not vanish under the typing.
	// Writes only usernameOpen, which it does not read.
	$effect(() => {
		if (usernameAvailable === false) usernameOpen = true;
	});

	// Opened by a click: focus follows into the field. Opened because the
	// generated name is taken: focus stays where the user is typing.
	async function openUsername() {
		usernameOpen = true;
		await tick();
		document.getElementById('register-username')?.focus();
	}
	let resendState = $state<'idle' | 'sending' | 'sent' | 'error'>('idle');

	let usernameManuallyEdited = $state(false);
	let usernameChecking = $state(false);
	let usernameAvailable = $state<boolean | null>(null);
	let usernameError = $state('');
	let checkTimeout: ReturnType<typeof setTimeout> | null = null;

	// Last-used auth method (TASK-923 / TASK-1000) — populated on mount,
	// drives the "Last used" pill on whichever SSO button matches. Same
	// behavior as /login for cross-page consistency.
	let lastMethod = $state<AuthMethod | null>(null);
	const showClaude = $derived(claudeButtonVisible(authStore.session?.claude_signin, page.url.searchParams));

	// Validated redirect target. /register supports `?redirect=` for the
	// register-during-OAuth flow: agent clients send unauth users to
	// /register?redirect=/oauth/authorize?... and we hand the param off
	// to /auth/<provider> so pad-cloud's callback (TASK-998) can return
	// the user to /oauth/authorize after SSO. Falls back to / for
	// missing or invalid values.
	const redirectTarget = $derived(validateRedirect(page.url.searchParams.get('redirect')));
	// Forward redirect= onto the "Sign in" cross-link so a user mid-OAuth flow
	// can hop /register ↔ /login without dropping their original destination.
	const loginRedirectQuery = $derived(redirectQueryFragment(redirectTarget, '?'));

	onMount(async () => {
		// Read the last-used method on mount so the "Last used" pill on the
		// SSO buttons paints with the form. Fails silent in SSR / private mode
		// (the helper returns null).
		const last = getLastAuthMethod();
		if (last) lastMethod = last.method;

		try {
			// Route session fetch through authStore so authStore.cloudMode is
			// populated after a logout → /register navigation (the root layout's
			// authStore.load() only runs once, so the store can be cleared and
			// never re-filled without this). ensureLoaded is a no-op when the
			// store already has a session.
			const session = await authStore.ensureLoaded();
			if (session?.setup_required) {
				setupRequired = true;
				setupMethod = session.setup_method;
				return;
			}
			if (session?.authenticated) {
				await navigateToRedirectTarget(redirectTarget);
				return;
			}
		} catch {}
	});

	// OAuth completion happens entirely outside the SPA (provider → pad-cloud
	// callback → server-set session cookie → server-driven redirect). There's
	// no JS callback to hang the localStorage write on, so record speculatively
	// on click. Same approach as /login. If the user bails at the provider's
	// consent screen, the value still reflects "what the user tried last",
	// which is the right answer for the next-visit banner.
	function handleOAuthClick(provider: AuthMethod) {
		recordAuthMethod(provider);
	}

	function generateUsername(name: string): string {
		let u = name.toLowerCase().trim();
		u = u.replace(/[^a-z0-9-]+/g, '-');
		u = u.replace(/-{2,}/g, '-');
		u = u.replace(/^-|-$/g, '');
		if (u.length > 39) u = u.substring(0, 39).replace(/-$/, '');
		return u;
	}

	function handleNameInput() {
		if (!usernameManuallyEdited) {
			username = generateUsername(name);
			checkUsernameAvailability();
		}
	}

	function handleUsernameInput() {
		usernameManuallyEdited = username !== '' && username !== generateUsername(name);
		checkUsernameAvailability();
	}

	function checkUsernameAvailability() {
		if (checkTimeout) clearTimeout(checkTimeout);
		usernameAvailable = null;
		usernameError = '';

		if (!username || username.length < 3) {
			usernameChecking = false;
			return;
		}

		usernameChecking = true;
		checkTimeout = setTimeout(async () => {
			try {
				const result = await api.auth.checkUsername(username);
				usernameAvailable = result.available;
				usernameError = result.message || '';
			} catch {
				usernameError = '';
				usernameAvailable = null;
			} finally {
				usernameChecking = false;
			}
		}, 400);
	}

	function validate(): string | null {
		if (!name.trim()) return 'Please enter your name.';
		if (username && username.length < 3) return 'Username must be at least 3 characters.';
		if (usernameAvailable === false) return usernameError || 'Username is not available.';
		if (!email.trim()) return 'Please enter your email.';
		const emailRegex = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
		if (!emailRegex.test(email)) return 'Please enter a valid email address.';
		if (password !== confirmPassword) return 'Passwords do not match.';
		return null;
	}

	async function handleSubmit() {
		error = '';
		passwordError = '';
		const validationError = validate();
		if (validationError) {
			error = validationError;
			return;
		}
		// The password rule, on its field, once the fields above it are filled in.
		passwordError = localPasswordProblem(password) ?? '';
		if (passwordError) return;

		loading = true;
		try {
			const res = await api.auth.register(email, name, password, username || undefined);
			recordAuthMethod('password');
			// TASK-3595: a first signup lands in its new workspace unless
			// something asked to go elsewhere. Kept for continueToPad too.
			signupTarget = postSignupTarget(redirectTarget, res);
			// Refresh the store from the freshly-set session cookie (same as
			// /login) BEFORE navigating. navigateToRedirectTarget uses SPA
			// goto() for workspace routes, and the root layout's one-shot auth
			// load won't rerun — so without this authStore.user stays null and
			// VerifyEmailBanner's `cloudMode && user && !emailVerified` gate
			// never fires after the user continues in.
			await authStore.load();
			// Cloud self-serve signup landed unverified → show the "check your
			// email" state instead of navigating in. The server only returns
			// email_verified === false on the cloud self-serve path, but we
			// gate on cloudMode too so the verified default can never trap a
			// self-host/invited registration here.
			if (authStore.cloudMode && res.user?.email_verified === false) {
				registeredEmail = email;
				registered = true;
				return;
			}
			await navigateToRedirectTarget(signupTarget);
		} catch (err: unknown) {
			if (err instanceof Error && isPasswordRuleError(err.message)) {
				passwordError = err.message;
			} else if (err instanceof Error) {
				error = err.message || 'Registration failed.';
			} else {
				error = 'Registration failed.';
			}
		} finally {
			loading = false;
		}
	}

	async function resendVerification() {
		if (!registeredEmail || resendState === 'sending') return;
		resendState = 'sending';
		try {
			// Enumeration-safe (always 200); treat any non-throw as "sent".
			await api.auth.resendVerification(registeredEmail);
			resendState = 'sent';
		} catch {
			resendState = 'error';
		}
	}

	async function continueToPad() {
		// The account is already signed in (register set a session cookie), so
		// this drops the user into the app to read/look around — they just
		// can't create or share until they verify.
		await navigateToRedirectTarget(signupTarget ?? redirectTarget);
	}
</script>

<AuthHeader cloudMode={authStore.cloudMode} />

<div class="register-page" class:cloud-mode={authStore.cloudMode}>
	<div class="register-card">
		{#if !authStore.cloudMode}
			<h1 class="logo">Pad</h1>
		{/if}
		{#if setupRequired}
			<SetupRequiredNotice
				{setupMethod}
				nextStep="After the first admin is created, invitation-based registration will work here."
				actionHref="/login"
				actionLabel="Back to login"
			/>
		{:else if registered}
			<div class="verify-notice">
				<h2>Check your email</h2>
				<p>
					We sent a verification link to <strong>{registeredEmail}</strong>.
					Confirm your email to start creating and sharing.
				</p>
				<p class="verify-hint">
					You can look around now, but you'll need to verify before you can create or share.
				</p>
				{#if resendState === 'sent'}
					<p class="verify-sent">Verification email sent.</p>
				{:else}
					<button
						class="secondary"
						type="button"
						onclick={resendVerification}
						disabled={resendState === 'sending'}
					>
						{#if resendState === 'sending'}
							Sending...
						{:else if resendState === 'error'}
							Something went wrong — retry
						{:else}
							Didn't get it? Resend
						{/if}
					</button>
				{/if}
				<button type="button" onclick={continueToPad}>Continue to Pad</button>
			</div>
		{:else}
			<p class="subtitle">Create your account</p>

			<AuthIntentBanner {redirectTarget} mode="signup" />

			<!-- TASK-3595: the one-click options come first; email signup is the
			     alternative below them. Renders nothing off cloud. -->
			<AuthOAuthButtons
				{showClaude}
				cloudMode={authStore.cloudMode}
				{redirectTarget}
				{lastMethod}
				onProviderClick={handleOAuthClick}
				divider="below"
			/>

			<form class="form" method="post" novalidate onsubmit={(e) => { e.preventDefault(); handleSubmit(); }}>
				<label class="field-label" for="register-name">Name</label>
				<input
					id="register-name"
					name="name"
					use:autofocus
					type="text"
					placeholder="Ada Lovelace"
					bind:value={name}
					oninput={handleNameInput}
					disabled={loading}
					autocomplete="name"
				/>

				<!-- TASK-3595: the username is generated from the name; changing it is
				     an option, not a decision every signup has to make. The field
				     opens when asked for, or by itself when the generated one is taken. -->
				{#if !usernameOpen}
					<p class="username-summary">
						Username: <span class="username-value">{username || '…'}</span>
						<button type="button" class="username-change" onclick={openUsername} disabled={loading}>
							Change
						</button>
					</p>
				{:else}
				<div class="username-field">
					<label class="field-label" for="register-username">Username</label>
					<input
						id="register-username"
						name="username"
						aria-describedby="register-username-status"
						type="text"
						placeholder="ada"
						bind:value={username}
						oninput={handleUsernameInput}
						disabled={loading}
						autocomplete="username"
					/>
					<span id="register-username-status" aria-live="polite">
						{#if usernameChecking}
							<span class="username-status checking">checking...</span>
						{:else if usernameAvailable === true}
							<span class="username-status available">available</span>
						{:else if usernameAvailable === false}
							<span class="username-status taken">{usernameError || 'not available'}</span>
						{/if}
					</span>
				</div>
				{/if}

				<label class="field-label" for="register-email">Email</label>
				<input
					id="register-email"
					name="email"
					type="email"
					placeholder="you@example.com"
					bind:value={email}
					disabled={loading}
					autocomplete="email"
				/>

				<label class="field-label" for="register-password">Password</label>
				<input
					id="register-password"
					name="password"
					type="password"
					bind:value={password}
					disabled={loading}
					autocomplete="new-password"
					aria-describedby={passwordDescribedBy('register-password', passwordError)}
					aria-invalid={passwordError ? 'true' : undefined}
				/>
				<PasswordRuleHint id="register-password" error={passwordError} />

				<label class="field-label" for="register-confirm-password">Confirm password</label>
				<input
					id="register-confirm-password"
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
						Creating account...
					{:else}
						Create account
					{/if}
				</button>

				{#if authStore.cloudMode}
					<p class="consent">
						By creating an account, you agree to our
						<a href="https://getpad.dev/terms" target="_blank" rel="noopener noreferrer">Terms</a>
						and
						<a href="https://getpad.dev/privacy" target="_blank" rel="noopener noreferrer">Privacy Policy</a>.
					</p>
				{/if}
			</form>

			<p class="login-link">
				Already have an account? <a href="/login{loginRedirectQuery}">Sign in</a>
			</p>
		{/if}
	</div>

	<AuthFooter cloudMode={authStore.cloudMode} />
</div>

<style>
	.register-page {
		display: flex;
		flex-direction: column;
		align-items: center;
		justify-content: center;
		min-height: 100vh;
		background: var(--bg-primary);
		padding: var(--space-4);
	}

	.register-page.cloud-mode {
		padding-top: 4rem;
	}

	.register-card {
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

	input::placeholder {
		color: var(--text-muted);
	}

	input:focus {
		border-color: var(--accent-blue);
	}

	input:disabled {
		opacity: 0.6;
	}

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

	button:hover:not(:disabled) {
		opacity: 0.9;
	}

	button:disabled {
		opacity: 0.6;
		cursor: not-allowed;
	}

	.login-link {
		margin-top: var(--space-6);
		color: var(--text-muted);
		font-size: 0.85rem;
	}

	.login-link a {
		color: var(--accent-blue);
		text-decoration: none;
	}

	.login-link a:hover {
		text-decoration: underline;
	}

	.consent {
		margin-top: var(--space-2);
		color: var(--text-muted);
		font-size: 0.78rem;
		line-height: 1.4;
		text-align: center;
	}

	.consent a {
		color: var(--text-secondary);
		text-decoration: underline;
	}

	.consent a:hover {
		color: var(--text-primary);
	}

	.username-field {
		position: relative;
	}

	.username-status {
		position: absolute;
		right: var(--space-3);
		top: 50%;
		transform: translateY(-50%);
		font-size: 0.75rem;
		pointer-events: none;
	}

	.username-status.checking {
		color: var(--text-muted);
	}

	.username-status.available {
		color: #22c55e;
	}

	.username-status.taken {
		color: var(--accent-red);
	}

	.verify-notice {
		display: flex;
		flex-direction: column;
		gap: var(--space-4);
		text-align: left;
	}

	.verify-notice h2 {
		font-size: 1.2rem;
		font-weight: 600;
		color: var(--text-primary);
		margin: 0;
		text-align: center;
	}

	.verify-notice p {
		color: var(--text-secondary);
		font-size: 0.9rem;
		line-height: 1.5;
		margin: 0;
	}

	.verify-hint {
		color: var(--text-muted) !important;
		font-size: 0.82rem !important;
	}

	.verify-sent {
		color: #22c55e !important;
		font-weight: 500;
		text-align: center;
	}

	.verify-notice button.secondary {
		background: var(--bg-tertiary);
		color: var(--text-primary);
		border: 1px solid var(--border);
	}

	/* TASK-3595: the generated username, shown as a line with a Change link. */
	.username-summary {
		margin: 0 0 var(--space-3);
		font-size: 0.85rem;
		color: var(--text-secondary);
	}
	.username-value {
		font-family: var(--font-mono);
		color: var(--text-primary);
	}
	.username-change {
		background: none;
		border: none;
		padding: 0 0 0 var(--space-1);
		color: var(--accent-blue);
		font: inherit;
		cursor: pointer;
	}
	.username-change:hover {
		text-decoration: underline;
	}
</style>
