<script lang="ts">
	// TASK-1167 / PLAN-1166 — first-run bootstrap page.
	//
	// This is the browser surface for the one-time logs-token bootstrap that
	// lets a Docker / Unraid operator claim the first admin without
	// `docker exec`. The server prints a token to its container logs, the
	// operator copies it into either:
	//
	//   1. the URL fragment (`/setup#token=<TOKEN>`) — convenient deep link;
	//      we scrub the fragment from the address bar on mount so the secret
	//      doesn't linger in browser history / screenshots (F10), or
	//   2. the paste-prompt input on this page when they navigate here
	//      without a fragment.
	//
	// The token never goes in a query string, never in a request URL — only
	// the X-Bootstrap-Token header on POST /api/v1/auth/bootstrap (see
	// api.auth.bootstrap()). If the token is rejected (403 — expired, already
	// used, or wrong) we clear the in-memory copy and revert to the paste
	// prompt so the operator can grab a fresh token from the logs and recover
	// in place (F12).
	import PasswordRuleHint from '#lib/components/auth/PasswordRuleHint.svelte';
	import { isPasswordRuleError, localPasswordProblem, passwordDescribedBy } from '#lib/auth/passwordRule.ts';
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { api, PadApiError } from '#lib/api/client.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import AuthHeader from '#lib/components/auth/AuthHeader.svelte';
	import AuthFooter from '#lib/components/auth/AuthFooter.svelte';
	import { autofocus } from '#lib/a11y/autofocus.ts';

	// ── Token state ──────────────────────────────────────────────────────────
	//
	// `token` is the only place the bootstrap secret lives in component
	// state. It's never written to a URL, query, or any storage.
	//
	// Read the fragment SYNCHRONOUSLY at component init (gated for SSR) and
	// scrub it from the address bar before the first paint. onMount runs
	// after paint, which would leave a window for the user to copy or
	// screenshot the URL.
	let token = $state('');
	let pastedToken = $state('');

	// nextPath is the local path to navigate to after the admin account is
	// created, passed by the CLI as ?next=… (BUG-1843). The CLI hands us
	// "/auth/cli/<code>" so account creation flows straight into the
	// "Authorize CLI" page in the same tab instead of dumping the operator
	// on the console while a second auth URL waits unseen in the terminal.
	// Empty unless a SAFE local path is supplied — see isSafeLocalPath.
	// Plain (non-reactive) let: it's resolved once during synchronous init
	// and only read later inside onMount/handleSubmit closures, never in the
	// template, so it doesn't need to be a $state rune.
	let nextPath = '';

	// isSafeLocalPath gates the next= target to same-origin paths so the
	// redirect can't be turned into an open redirect (//evil.com, /\evil,
	// or an absolute http(s):// URL). Must be a single leading slash
	// followed by a non-slash, non-backslash char.
	function isSafeLocalPath(p: string): boolean {
		return /^\/[^/\\]/.test(p);
	}

	// openMode is true when the server has been started with
	// PAD_BYPASS_SETUP_TOKEN=true on a self-host deployment with no users
	// yet. The /setup form works directly — no paste-token step, no
	// X-Bootstrap-Token header on the bootstrap POST. Resolved via
	// session.setup_method in onMount; null until the session check
	// completes so the UI doesn't briefly flash the paste prompt and
	// then swap to the form.
	let openMode = $state(false);

	if (typeof window !== 'undefined') {
		// Capture next= BEFORE any fragment scrub below — the scrub rewrites
		// the URL and would otherwise drop the query string with it.
		const rawNext = new URLSearchParams(window.location.search).get('next');
		if (rawNext && isSafeLocalPath(rawNext)) {
			nextPath = rawNext;
		}

		const hash = window.location.hash;
		if (hash.startsWith('#token=')) {
			const raw = hash.slice('#token='.length);
			// decodeURIComponent so an operator who URL-encoded the token
			// (e.g. via a copy/paste tool that escapes special chars) still
			// gets a usable string. Falls back to the raw value if decoding
			// throws on a malformed sequence.
			try {
				token = decodeURIComponent(raw);
			} catch {
				token = raw;
			}
			// Scrub the fragment from the URL bar before paint so the
			// secret doesn't survive in browser history, screen recordings,
			// or screenshots (F10). replaceState keeps the navigation
			// entry — we just rewrite its URL. Preserve next= so a reload
			// (or the post-bootstrap redirect) still has its handoff target.
			// history.state passes through: {} would blank SvelteKit's history/navigation index.
			const scrubbed = nextPath ? `/setup?next=${encodeURIComponent(nextPath)}` : '/setup';
			history.replaceState(history.state, '', scrubbed);
		}
	}

	// ── Form state ───────────────────────────────────────────────────────────
	let email = $state('');
	let name = $state('');
	let password = $state('');
	let confirmPassword = $state('');
	// A refusal for the password itself, shown on the field (TASK-2260).
	let passwordError = $state('');
	let error = $state('');
	let loading = $state(false);
	let sessionChecked = $state(false);

	onMount(async () => {
		// If the user already has a session, /setup is a no-op for them —
		// route to the app root. Mirrors the register page's pattern of
		// going through authStore so a logout → /setup navigation gets
		// fresh session data instead of a stale cached value.
		try {
			const session = await authStore.ensureLoaded();
			if (session?.authenticated) {
				// Already signed in — honor the CLI's next= handoff (e.g. a
				// reload after the admin was created) so a pending CLI auth
				// session still lands on its approval page. BUG-1843.
				await goto(nextPath || '/');
				return;
			}
			// Self-host operators who set PAD_BYPASS_SETUP_TOKEN=true get
			// setup_method=open from the server. Skip the paste-token
			// prompt entirely — the bootstrap POST works without a token.
			if (session?.setup_method === 'open') {
				openMode = true;
			}
		} catch {
			// Network / parse error — treat as unauthenticated and let the
			// user proceed. The bootstrap POST will surface a real error if
			// the server is actually unhealthy.
		} finally {
			sessionChecked = true;
		}
	});

	// The startup banner prints the whole setup URL (`.../setup#token=<TOKEN>`),
	// never a bare token, so the paste step takes either: a pasted URL yields
	// the value after `token=` in its fragment, anything else is the token
	// itself. Decoded the same way as the fragment read at init (BUG-4342).
	function tokenFromPaste(pasted: string): string {
		const match = /^[a-z][a-z0-9+.-]*:\/\/[^\s#]*#(?:[^\s]*&)?token=([^\s&]*)/i.exec(pasted);
		if (!match) return pasted;
		try {
			return decodeURIComponent(match[1]);
		} catch {
			return match[1];
		}
	}

	function handlePasteSubmit() {
		error = '';
		const trimmed = pastedToken.trim();
		if (!trimmed) {
			error = 'Please paste your bootstrap token.';
			return;
		}
		token = tokenFromPaste(trimmed);
		pastedToken = '';
	}

	function validate(): string | null {
		if (!email.trim()) return 'Please enter your email.';
		const emailRegex = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
		if (!emailRegex.test(email)) return 'Please enter a valid email address.';
		if (!name.trim()) return 'Please enter your name.';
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
			await api.auth.bootstrap(email, name, password, token);
			// Bootstrap success — server has set the session cookie. Reload
			// the auth store so subsequent navigations see the new session.
			await authStore.load();
			// Hand off to the CLI's next= target when present (the "Authorize
			// CLI" page), otherwise land on the console. BUG-1843.
			await goto(nextPath || '/');
		} catch (err: unknown) {
			// 403: token rejected (expired / already used / wrong). Clear
			// the in-memory token, drop back to the paste prompt, and
			// surface an actionable message so the operator can grab a
			// fresh token from the container logs (F12). In open-mode
			// (PAD_BYPASS_SETUP_TOKEN=true) a 403 means something else —
			// usually the operator left the bypass off but somehow ended
			// up here, or a user already exists. Surface the server's
			// message verbatim instead of pushing the "paste a token"
			// flow that doesn't apply here.
			if (err instanceof PadApiError && err.code === 'forbidden') {
				if (openMode) {
					error = err.message || 'Bootstrap was rejected by the server.';
				} else {
					token = '';
					password = '';
					confirmPassword = '';
					error =
						'This token is invalid, expired, or already used. Get a fresh token from Pad’s startup output and paste it below.';
				}
			} else if (err instanceof Error && isPasswordRuleError(err.message)) {
				passwordError = err.message;
			} else if (err instanceof Error) {
				error = err.message || 'Bootstrap failed.';
			} else {
				error = 'Bootstrap failed.';
			}
		} finally {
			loading = false;
		}
	}
</script>

<AuthHeader cloudMode={authStore.cloudMode} />

<div class="setup-page" class:cloud-mode={authStore.cloudMode}>
	<div class="setup-card">
		{#if !authStore.cloudMode}
			<h1 class="logo">Pad</h1>
		{/if}

		{#if !sessionChecked}
			<p class="subtitle">Loading…</p>
		{:else if !token && !openMode}
			<p class="subtitle">Paste your bootstrap token</p>
			<p class="hint">
				Paste the token from Pad’s startup output. For Docker, use the container logs.
			</p>

			<form class="form" method="post" novalidate onsubmit={(e) => { e.preventDefault(); handlePasteSubmit(); }}>
				<label class="field-label" for="setup-token">Bootstrap token</label>
				<input
					id="setup-token"
					name="bootstrap-token"
					use:autofocus
					type="text"
					bind:value={pastedToken}
					disabled={loading}
					autocomplete="off"
					spellcheck="false"
				/>

				{#if error}
					<p class="error" role="alert">{error}</p>
				{/if}

				<button type="submit" disabled={loading}>Continue</button>
			</form>
		{:else}
			<p class="subtitle">Create the first admin account</p>
			<p class="hint">
				This account will own the workspace and can invite other users.
			</p>
			{#if openMode}
				<p class="hint open-mode-hint">
					Open setup is enabled on this server
					(<code>PAD_BYPASS_SETUP_TOKEN=true</code>). The first sign-in
					here becomes the admin.
				</p>
			{/if}

			<form class="form" method="post" novalidate onsubmit={(e) => { e.preventDefault(); handleSubmit(); }}>
				<label class="field-label" for="setup-email">Email</label>
				<input
					id="setup-email"
					name="email"
					use:autofocus
					type="email"
					placeholder="you@example.com"
					bind:value={email}
					disabled={loading}
					autocomplete="email"
				/>

				<label class="field-label" for="setup-name">Name</label>
				<input
					id="setup-name"
					name="name"
					type="text"
					placeholder="Ada Lovelace"
					bind:value={name}
					disabled={loading}
					autocomplete="name"
				/>

				<label class="field-label" for="setup-password">Password</label>
				<input
					id="setup-password"
					name="password"
					type="password"
					bind:value={password}
					disabled={loading}
					autocomplete="new-password"
					aria-describedby={passwordDescribedBy('setup-password', passwordError)}
					aria-invalid={passwordError ? 'true' : undefined}
				/>
				<PasswordRuleHint id="setup-password" error={passwordError} />

				<label class="field-label" for="setup-confirm-password">Confirm password</label>
				<input
					id="setup-confirm-password"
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
						Creating admin account…
					{:else}
						Create admin account
					{/if}
				</button>
			</form>
		{/if}
	</div>

	<AuthFooter cloudMode={authStore.cloudMode} />
</div>

<style>
	.setup-page {
		display: flex;
		flex-direction: column;
		align-items: center;
		justify-content: center;
		min-height: 100vh;
		background: var(--bg-primary);
		padding: var(--space-4);
	}

	.setup-page.cloud-mode {
		padding-top: 4rem;
	}

	.setup-card {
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

	.hint {
		color: var(--text-muted);
		font-size: 0.8rem;
		margin-bottom: var(--space-6);
		line-height: 1.5;
	}

	.open-mode-hint {
		text-align: left;
		background: var(--bg-tertiary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		padding: var(--space-3);
		margin-top: calc(var(--space-6) * -1);
		margin-bottom: var(--space-4);
	}

	.open-mode-hint code {
		font-family: var(--font-mono);
		font-size: 0.78rem;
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
</style>
