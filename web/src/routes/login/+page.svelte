<script lang="ts">
	import { onDestroy, onMount, tick } from 'svelte';
	import { page } from '$app/state';
	import { api, PadApiError, type ClaudeSignInMode, type PendingLinkResult, type PendingLinkState, type VerifiedSignIn } from '#lib/api/client.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { toastStore } from '#lib/stores/toast.svelte.ts';
	import SetupRequiredNotice from '#lib/components/auth/SetupRequiredNotice.svelte';
	import AuthHeader from '#lib/components/auth/AuthHeader.svelte';
	import AuthFooter from '#lib/components/auth/AuthFooter.svelte';
	import { autoSubmitCode } from '#lib/auth/autoSubmitCode.ts';
	import { claudeButtonVisible } from '#lib/auth/claudeSignIn.ts';
	import ClaudeButton from '#lib/components/auth/ClaudeButton.svelte';
	import AuthOAuthButtons from '#lib/components/auth/AuthOAuthButtons.svelte';
	import AuthIntentBanner from '#lib/components/auth/AuthIntentBanner.svelte';
	import PasskeyOffer from '#lib/components/auth/PasskeyOffer.svelte';
	import { getPasskey, passkeySupported } from '#lib/auth/passkey.ts';
	import {
		recordAuthMethod,
		getLastAuthMethod,
		type AuthMethod
	} from '#lib/auth/lastMethod.ts';
	import { navigateToRedirectTarget, redirectQueryFragment, validateRedirect } from '#lib/auth/redirect.ts';
	import { readChallengeFragment } from '#lib/auth/challengeFragment.ts';
	import { autofocus } from '#lib/a11y/autofocus.ts';

	let email = $state('');
	let password = $state('');
	let error = $state('');
	let setupRequired = $state(false);
	// The server says this browser's account is disabled (BUG-3349).
	let accountDisabled = $state(false);
	let setupMethod = $state<'local_cli' | 'docker_exec' | 'cloud' | 'logs_token' | 'open' | undefined>(undefined);
	let loading = $state(false);

	let cloudMode = $state(false);
	let claudeMode = $state<ClaudeSignInMode>();
	let step = $state<'credentials' | '2fa' | 'passkey-offer'>('credentials');
	let challengeToken = $state('');
	let totpCode = $state('');
	let recovery = $state(false);
	let codeField = $state<HTMLInputElement>();
	// True when the code step was opened by an OAuth challenge, so the
	// password method is not recorded as the last-used one.
	let challengeFromOAuth = false;

	// The second factor by passkey (TASK-5609). The code form is the ground
	// state: it shows until the server says a passkey is available, and stays
	// one click away after that.
	const PASSKEY_FIRST_MS = 3000;
	// Under the five minutes the server keeps a prompt's options.
	const PREPARED_MS = 4 * 60 * 1000;
	let secondFactor = $state<'code' | 'passkey'>('code');
	let passkeyAvailable = $state(false);
	let passkeyWaiting = $state(false);
	let passkeyButton = $state<HTMLButtonElement>();
	let passkeyGroup = $state<HTMLDivElement>();
	// Set once somebody touches the code form, which a late answer must not take away.
	let codeFormUsed = false;
	// The options that came with "a passkey is available", good for one prompt.
	let preparedOptions: { options: PublicKeyCredentialRequestOptionsJSON; at: number } | null = null;
	// The open try; replaced or cleared to make the old one stale.
	let passkeyTry: AbortController | null = null;
	// A code and a passkey sent side by side must not both finish the sign-in.
	let finishing = false;
	let signedIn = $state.raw<VerifiedSignIn | null>(null);
	onDestroy(stopPasskey);

	// Banner for ?error= redirects coming back from pad-cloud's OAuth
	// handlers. Distinct from `error` above (which is driven by form
	// submissions) so a stray form-error assignment doesn't clobber the
	// OAuth banner and vice versa.
	let oauthBanner = $state<
		| { kind: 'not_linked'; provider: string | null }
		| { kind: 'generic'; message: string; tone: 'error' | 'info' }
		| null
	>(null);

	// A provider sign-in that matched this account without that provider
	// linked (TASK-4745). The server holds it behind an HttpOnly cookie; the
	// page only learns what to offer. linkPending is the user's consent, sent
	// with the sign-in, on by default.
	let pendingLink = $state<Extract<PendingLinkState, { pending: true }> | null>(null);
	let linkPending = $state(true);

	// Last-used auth method (TASK-923) — reads from localStorage on mount,
	// drives a soft "you used X last time" banner and a visual lift on the
	// matching CTA. Never blocks any flow; first-time visitors see no banner.
	let lastMethod = $state<AuthMethod | null>(null);
	const showClaude = $derived(claudeButtonVisible(claudeMode, page.url.searchParams));

	// Validation + query-string helpers live in #lib/auth/redirect.ts so /register
	// can share them. `redirectTarget` is the validated target (or '/'
	// default); `oauthRedirectAmpQuery` composes the same encoding behind a
	// '&' separator so it can append onto banner URLs that already carry
	// `?force=1`.
	const redirectTarget = $derived(validateRedirect(page.url.searchParams.get('redirect')));
	const oauthRedirectQuery = $derived(redirectQueryFragment(redirectTarget, '?'));
	const oauthRedirectAmpQuery = $derived(redirectQueryFragment(redirectTarget, '&'));

	// Map pad-cloud's /login?error=... redirect codes to a friendly banner
	// plus optional CTAs. Kept near onMount so the full list of codes the
	// frontend handles is easy to audit against pad-cloud/oauth.go.
	function readOAuthErrorFromQuery() {
		if (typeof window === 'undefined') return;
		const url = new URL(window.location.href);
		const code = url.searchParams.get('error');
		const provider = url.searchParams.get('provider'); // optional hint from pad-cloud
		if (!code) return;

		switch (code) {
			case 'oauth_provider_not_linked':
				oauthBanner = {
					kind: 'not_linked',
					provider: provider === 'github' || provider === 'google' || provider === 'claude' ? provider : null
				};
				break;
			case 'oauth_failed':
				oauthBanner = {
					kind: 'generic',
					tone: 'error',
					message: "We couldn't finish the sign-in. Please try again."
				};
				break;
			case 'unverified_email':
				oauthBanner = {
					kind: 'generic',
					tone: 'error',
					message: "Your sign-in provider hasn't verified this email address, so it can't sign you in to Pad yet. Sign in another way, then link it from Account settings."
				};
				break;
			case 'no_email':
				oauthBanner = {
					kind: 'generic',
					tone: 'error',
					message:
						"Your OAuth provider didn't return a verified email. Verify your email with the provider, then try again."
				};
				break;
			case 'too_many_attempts':
				oauthBanner = {
					kind: 'generic',
					tone: 'error',
					message: 'Too many sign-in attempts. Wait a few minutes, then try again.'
				};
				break;
			case 'two_factor_required':
				oauthBanner = {
					kind: 'generic',
					tone: 'error',
					message: "This account has two-factor authentication on, and the code step couldn't open. Please sign in again."
				};
				break;
			case 'account_disabled':
				oauthBanner = {
					kind: 'generic',
					tone: 'error',
					message: 'Your account is disabled. Contact an administrator to restore access.'
				};
				break;
			default:
				// Unknown code — never break the page, just surface a safe fallback.
				oauthBanner = {
					kind: 'generic',
					tone: 'error',
					message: 'Sign-in failed. Please try again.'
				};
				break;
		}

		// Strip ?error= (and ?provider=) from the URL so a refresh or back-
		// button doesn't re-show the banner.
		url.searchParams.delete('error');
		url.searchParams.delete('provider');
		history.replaceState(history.state, '', url.pathname + (url.search || '') + url.hash);
	}

	// The provider has stood in for the password, so a challenge in the
	// fragment opens straight on the code step (BUG-3322).
	function readChallengeFromFragment() {
		if (typeof window === 'undefined') return;
		const found = readChallengeFragment(window.location.href);
		if (!found) return;
		challengeFromOAuth = true;
		openSecondFactor(found.challenge);
		history.replaceState(history.state, '', found.cleaned);
	}

	// ?notice= is an informational landing, distinct from ?error=.
	function readNoticeFromQuery() {
		if (typeof window === 'undefined') return;
		const url = new URL(window.location.href);
		const notice = url.searchParams.get('notice');
		if (!notice) return;
		if (notice === 'password_reset') {
			oauthBanner = {
				kind: 'generic',
				tone: 'info',
				message: 'Your password is updated. Sign in with it and your 2FA code.'
			};
		}
		url.searchParams.delete('notice');
		history.replaceState(history.state, '', url.pathname + (url.search || '') + url.hash);
	}

	function dismissOAuthBanner() {
		oauthBanner = null;
	}

	function providerLabel(provider: string | null | undefined): string {
		if (provider === 'github') return 'GitHub';
		if (provider === 'google') return 'Google';
		if (provider === 'apple') return 'Apple';
		if (provider === 'claude') return 'Claude';
		return 'your sign-in provider';
	}

	// The providers the page can send the user through to finish the link.
	const pendingLinkProviders = $derived([
		...new Set((pendingLink?.providers ?? []).filter(
			(p) => p === 'github' || p === 'google' || (p === 'claude' && showClaude)
		))
	]);

	// Consent rides with the sign-in only when a link is on offer; absent, the
	// server links nothing.
	function linkConsent(): boolean | undefined {
		return pendingLink ? linkPending : undefined;
	}

	// After authStore.load(): a changed identity clears every toast, so one
	// shown before it would vanish.
	function announcePendingLink(result: PendingLinkResult | undefined) {
		if (!result) return;
		if (result.linked) {
			toastStore.show(`${providerLabel(result.provider)} is now linked. Next time, you can sign in with it.`, 'success');
		} else if (result.code !== 'pending_link_not_requested') {
			toastStore.show(
				`${providerLabel(pendingLink?.provider)} couldn't be linked. You can link it from account settings.`,
				'error'
			);
		}
	}

	async function loadPendingLink() {
		try {
			const state = await api.auth.pendingLink();
			if (!state.pending) return;
			pendingLink = state;
			if (!email) email = state.email;
		} catch {
			// No offer; the sign-in works as before.
		}
	}

	onMount(async () => {
		readOAuthErrorFromQuery();
		readNoticeFromQuery();
		readChallengeFromFragment();
		// Read the last-used method before the session check so the banner
		// can render on the same paint as the form (no flash on slow
		// networks). Suppress the banner if pad-cloud just bounced us back
		// with an error tied to that exact provider — surfacing both at
		// once muddles the message.
		const last = getLastAuthMethod();
		if (last) {
			const errorTiedToLastProvider =
				oauthBanner?.kind === 'not_linked' && oauthBanner.provider === last.method;
			if (!errorTiedToLastProvider) {
				lastMethod = last.method;
			}
		}
		try {
			const session = await api.auth.session();
			cloudMode = session.cloud_mode ?? false;
			claudeMode = session.claude_signin;
			accountDisabled = session.account_disabled === true;
			if (session.setup_required) {
				setupRequired = true;
				setupMethod = session.setup_method;
				return;
			}
			if (session.authenticated) {
				await navigateToRedirectTarget(redirectTarget);
				return;
			}
			if (cloudMode) await loadPendingLink();
		} catch {}
	});

	async function handleSubmit() {
		error = '';
		if (!email) {
			error = 'Please enter your email.';
			return;
		}
		if (!password) {
			error = 'Please enter your password.';
			return;
		}

		loading = true;
		try {
			const response = await api.auth.login(email, password, linkConsent());

			if (response.requires_2fa && response.challenge_token) {
				openSecondFactor(response.challenge_token);
				return;
			}

			recordAuthMethod('password');
			await authStore.load();
			announcePendingLink(response.pending_link);
			await navigateToRedirectTarget(redirectTarget);
		} catch (err: unknown) {
			// A disabled account's sign-in is refused; say so with the
			// notice, not as a wrong password (BUG-3349).
			if (err instanceof PadApiError && err.code === 'account_disabled') {
				accountDisabled = true;
				error = '';
			} else if (err instanceof Error) {
				error = err.message || 'Invalid email or password.';
			} else {
				error = 'Invalid email or password.';
			}
		} finally {
			loading = false;
		}
	}

	async function handleVerify2FA() {
		// A complete code submits on its own, so a second submit can arrive while the first is in flight.
		if (loading) return;
		error = '';
		const code = totpCode.trim();

		if (!code) {
			error = recovery ? 'Please enter a recovery code.' : 'Please enter your authentication code.';
			return;
		}

		loading = true;
		try {
			const isTotp = /^\d{6}$/.test(code);

			const response = isTotp
				? await api.auth.verify2FA(challengeToken, code, undefined, linkConsent())
				: await api.auth.verify2FA(challengeToken, undefined, code, linkConsent());

			stopPasskey();
			await finishSecondFactor(response);
		} catch (err: unknown) {
			if (err instanceof PadApiError && err.code === 'account_disabled') {
				accountDisabled = true;
				error = '';
			} else if (err instanceof Error) {
				error = err.message || 'Invalid code. Please try again.';
			} else {
				error = 'Invalid code. Please try again.';
			}
		} finally {
			loading = false;
		}
	}

	function openSecondFactor(challenge: string) {
		challengeToken = challenge;
		step = '2fa';
		secondFactor = 'code';
		recovery = false;
		passkeyAvailable = false;
		preparedOptions = null;
		codeFormUsed = false;
		error = '';
		void askForPasskey(challenge);
	}

	async function askForPasskey(challenge: string) {
		if (!passkeySupported()) return;
		// After a provider sign-in there was no click on this page, and a
		// browser may block a prompt without one.
		const openPrompt = !challengeFromOAuth;
		const askedAt = Date.now();
		let answer;
		try {
			answer = await api.auth.passkeys.signInOptions(challenge);
		} catch {
			return;
		}
		if (challenge !== challengeToken || step !== '2fa' || !answer.available) return;
		passkeyAvailable = true;
		preparedOptions = { options: answer.options, at: Date.now() };
		if (codeFormUsed || loading || Date.now() - askedAt > PASSKEY_FIRST_MS) return;
		secondFactor = 'passkey';
		if (openPrompt && !pendingLink) void usePasskey(true);
		else void focusPasskey();
	}

	function noteCodeFormUse(form: HTMLFormElement) {
		// A key still held down from the password form is not use of this one.
		const note = (event: Event) => {
			if (!(event instanceof KeyboardEvent && event.repeat)) codeFormUsed = true;
		};
		for (const type of ['input', 'pointerdown', 'keydown']) form.addEventListener(type, note);
	}

	// A disabled button cannot hold focus, so its group does while the prompt is open.
	async function focusPasskey() {
		await tick();
		(passkeyWaiting ? passkeyGroup : passkeyButton)?.focus();
	}

	function stopPasskey() {
		passkeyTry?.abort();
		passkeyTry = null;
		passkeyWaiting = false;
	}

	function useCode() {
		stopPasskey();
		error = '';
		secondFactor = 'code';
		codeFormUsed = true;
	}

	// A prompt uses its options up, so every further try asks for new ones.
	async function takePasskeyOptions(signal: AbortSignal) {
		const prepared = preparedOptions;
		preparedOptions = null;
		if (prepared && Date.now() - prepared.at < PREPARED_MS) return prepared.options;
		const answer = await api.auth.passkeys.signInOptions(challengeToken, signal);
		return answer.available ? answer.options : null;
	}

	async function usePasskey(opensItself = false) {
		if (passkeyWaiting || loading) return;
		const thisTry = new AbortController();
		const isStale = () => passkeyTry !== thisTry;
		const challenge = challengeToken;
		// Read before the prompt: an offer to link that loads under it was not seen.
		const consent = linkConsent();
		passkeyTry = thisTry;
		passkeyWaiting = true;
		secondFactor = 'passkey';
		error = '';
		void focusPasskey();
		let answered = false;
		try {
			const options = await takePasskeyOptions(thisTry.signal);
			if (isStale()) return;
			if (!options) {
				passkeyAvailable = false;
				useCode();
				return;
			}
			const passkey = await getPasskey(options, thisTry.signal);
			if (isStale()) return;
			answered = true;
			const response = await api.auth.verify2FAPasskey(challenge, passkey, consent);
			// Even if the code form was opened meanwhile: the browser is signed in now.
			await finishSecondFactor(response);
		} catch (err: unknown) {
			if (isStale()) return;
			if (err instanceof PadApiError && err.code === 'account_disabled') {
				accountDisabled = true;
			} else if (err instanceof PadApiError && err.code === 'credentials_changed') {
				// No further try can pass, so say what the server says.
				error = err.message;
			} else if (!opensItself || answered) {
				error = "That didn't work. Try again, or use a code.";
			}
		} finally {
			if (!isStale()) {
				passkeyTry = null;
				passkeyWaiting = false;
				if (step === '2fa' && secondFactor === 'passkey') void focusPasskey();
			}
		}
	}

	// Every two-factor sign-in ends here. The offer comes before the redirect:
	// the person is signed in, and what waited for that waits for the answer.
	async function finishSecondFactor(response: VerifiedSignIn) {
		if (finishing) return;
		finishing = true;
		try {
			if (!challengeFromOAuth) recordAuthMethod('password');
			if (response.passkey_offer && passkeySupported()) {
				signedIn = response;
				step = 'passkey-offer';
				return;
			}
			await completeSignIn(response, false);
		} catch (err) {
			finishing = false;
			throw err;
		}
	}

	async function completeSignIn(response: VerifiedSignIn, passkeyAdded: boolean) {
		await authStore.load();
		announcePendingLink(response.pending_link);
		if (passkeyAdded) toastStore.show('Passkey added.', 'success');
		await navigateToRedirectTarget(redirectTarget);
	}

	// Recovery codes contain letters, so they need a keyboard the code field's keypad may not offer.
	async function toggleRecovery() {
		recovery = !recovery;
		totpCode = '';
		error = '';
		// Focus opens the keyboard, so the field must ask for the new one first.
		await tick();
		codeField?.focus();
	}

	function handleBack() {
		stopPasskey();
		secondFactor = 'code';
		step = 'credentials';
		challengeToken = '';
		challengeFromOAuth = false;
		totpCode = '';
		recovery = false;
		error = '';
	}

	// OAuth completion happens entirely outside the SPA — the user leaves
	// pad, signs in with the provider, pad-cloud creates the session, and
	// the browser is redirected back to the redirect target. There is no
	// JS callback we can hang the localStorage write on, so we record the
	// chosen method *speculatively* on click. If the user bails at the
	// provider's consent screen the value still reflects "what the user
	// tried last", which is the right answer for the next-visit banner.
	function handleOAuthClick(provider: AuthMethod) {
		recordAuthMethod(provider);
	}
</script>

{#snippet linkChoice(provider: string, disabled: boolean)}
	<label class="link-pending">
		<input type="checkbox" name="link_pending" bind:checked={linkPending} {disabled} />
		Link {providerLabel(provider)} to this account
	</label>
{/snippet}

<AuthHeader {cloudMode} />

<div class="login-page" class:cloud-mode={cloudMode}>
	<div class="login-card">
		{#if !cloudMode}
			<h1 class="logo">Pad</h1>
		{/if}

		{#if accountDisabled}
			<div class="oauth-banner error-tone" role="alert" aria-live="polite">
				<p class="oauth-banner-msg">Your account has been disabled. Contact an administrator.</p>
			</div>
		{/if}

		<!-- A pending link says it better, with the account's own options. -->
		{#if oauthBanner && step !== 'passkey-offer' && !(oauthBanner.kind === 'not_linked' && pendingLink)}
			<div
				class="oauth-banner"
				class:error-tone={oauthBanner.kind === 'not_linked' || (oauthBanner.kind === 'generic' && oauthBanner.tone === 'error')}
				role="alert"
				aria-live="polite"
			>
				<button type="button" class="oauth-banner-close" onclick={dismissOAuthBanner} aria-label="Dismiss">&times;</button>
				{#if oauthBanner.kind === 'not_linked'}
					<p class="oauth-banner-msg">
						An account with this email already exists. Sign in below, then link {oauthBanner.provider ? providerLabel(oauthBanner.provider) : 'the provider'} from account settings.
					</p>
					<div class="oauth-banner-actions">
						{#if oauthBanner.provider === 'github' || oauthBanner.provider === null}
							<a
								href="/auth/github?force=1{oauthRedirectAmpQuery}"
								data-sveltekit-reload
								class="oauth-banner-btn"
							>
								Use a different GitHub account
							</a>
						{/if}
						{#if oauthBanner.provider === 'google' || oauthBanner.provider === null}
							<a
								href="/auth/google?force=1{oauthRedirectAmpQuery}"
								data-sveltekit-reload
								class="oauth-banner-btn"
							>
								Use a different Google account
							</a>
						{/if}
					</div>
				{:else}
					<p class="oauth-banner-msg">{oauthBanner.message}</p>
				{/if}
			</div>
		{/if}

		{#if pendingLink && !setupRequired && step !== 'passkey-offer'}
			<div class="oauth-banner" role="status" aria-live="polite" data-testid="pending-link-banner">
				<p class="oauth-banner-msg">
					You already have a Pad account with this email. Sign in to link {providerLabel(pendingLink.provider)}.
				</p>
				{#if !pendingLink.password}
					<p class="oauth-banner-msg">
						This account has no password yet. Use <a href="/forgot-password">Forgot password</a> to set one{pendingLinkProviders.length > 0 ? ', or sign in with a provider below' : ''}.
					</p>
				{/if}
				{#if pendingLinkProviders.length > 0 && step !== '2fa'}
					<div class="oauth-banner-actions">
						{#each pendingLinkProviders as p (p)}
							{#if p === 'claude'}
								<ClaudeButton href="/auth/claude?pending_link=1{oauthRedirectAmpQuery}" onclick={() => handleOAuthClick('claude')} />
							{:else}
								<a href="/auth/{p}?pending_link=1{oauthRedirectAmpQuery}" data-sveltekit-reload class="oauth-banner-btn">
									Sign in with {providerLabel(p)}
								</a>
							{/if}
						{/each}
					</div>
				{/if}
			</div>
		{/if}

		{#if !setupRequired && step === 'credentials' && lastMethod && !oauthBanner && !pendingLink}
			<div class="last-used-banner" role="status" aria-live="polite">
				<span class="last-used-emoji" aria-hidden="true">👋</span>
				<span class="last-used-text">
					{#if lastMethod === 'password'}
						Last time, you signed in with your <strong>password</strong>.
					{:else}
						Last time, you used <strong>{providerLabel(lastMethod)}</strong> to sign in.
					{/if}
				</span>
			</div>
		{/if}

		{#if setupRequired}
			<SetupRequiredNotice
				{setupMethod}
				nextStep="Once setup is complete, return here to sign in."
			/>
		{:else if step === 'passkey-offer' && signedIn}
			{@const response = signedIn}
			<PasskeyOffer onfinished={(added) => completeSignIn(response, added)} />
		{:else if step === '2fa' && secondFactor === 'passkey'}
			<p class="subtitle" id="login-2fa-title">Two-factor authentication</p>

			<div class="form" role="group" aria-labelledby="login-2fa-title" tabindex="-1" bind:this={passkeyGroup}>
				{#if pendingLink}
					{@render linkChoice(pendingLink.provider, passkeyWaiting)}
				{/if}

				{#if error}
					<p class="error" role="alert">{error}</p>
				{/if}

				<button type="button" bind:this={passkeyButton} onclick={() => usePasskey()} disabled={passkeyWaiting}>
					{passkeyWaiting ? 'Waiting for your passkey…' : 'Use your passkey'}
				</button>

				<div class="other-ways">
					<button class="back-button" onclick={useCode} type="button">Use a code instead</button>
					<button class="back-button" onclick={handleBack} type="button">Back to sign in</button>
				</div>
			</div>
		{:else if step === '2fa'}
			<p class="subtitle">Two-factor authentication</p>

			<form
				class="form"
				method="post"
				novalidate
				onsubmit={(e) => { e.preventDefault(); handleVerify2FA(); }}
				use:noteCodeFormUse
			>
				<p class="hint" id="login-totp-hint">{recovery ? 'Enter one of the recovery codes you saved when you turned on two-factor authentication.' : 'Enter the 6-digit code from your authenticator app.'}</p>

				<label class="field-label" for="login-totp">{recovery ? 'Recovery code' : 'Authentication code'}</label>
				<input
					id="login-totp"
					name="totp"
					type="text"
					placeholder={recovery ? undefined : '123456'}
					bind:this={codeField}
					bind:value={totpCode}
					use:autoSubmitCode={!pendingLink && !recovery}
					disabled={loading}
					autocomplete="one-time-code"
					inputmode={recovery ? 'text' : 'numeric'}
					autocapitalize="characters"
					autocorrect="off"
					spellcheck={false}
					aria-describedby="login-totp-hint"
					use:autofocus
				/>

				{#if pendingLink}
					{@render linkChoice(pendingLink.provider, loading)}
				{/if}

				{#if error}
					<p class="error" role="alert">{error}</p>
				{/if}

				<button type="submit" disabled={loading}>
					{#if loading}
						Verifying...
					{:else}
						Verify
					{/if}
				</button>

				<div class="other-ways">
					<button class="back-button" onclick={toggleRecovery} disabled={loading} type="button">
						{recovery ? 'Use an authenticator code' : 'Use a recovery code'}
					</button>
					{#if passkeyAvailable}
						<button class="back-button" onclick={() => usePasskey()} disabled={loading} type="button">Use your passkey</button>
					{/if}
					<button class="back-button" onclick={handleBack} disabled={loading} type="button">
						Back to sign in
					</button>
				</div>
			</form>
		{:else}
			<p class="subtitle">Sign in to continue</p>

			<AuthIntentBanner {redirectTarget} mode="signin" />

			<form class="form" method="post" novalidate onsubmit={(e) => { e.preventDefault(); handleSubmit(); }}>
				<label class="field-label" for="login-email">Email</label>
				<input
					id="login-email"
					name="email"
					type="email"
					placeholder="you@example.com"
					bind:value={email}
					disabled={loading}
					autocomplete="username"
					use:autofocus
				/>

				<label class="field-label" for="login-password">Password</label>
				<input
					id="login-password"
					name="password"
					type="password"
					bind:value={password}
					disabled={loading}
					autocomplete="current-password"
				/>

				{#if pendingLink}
					{@render linkChoice(pendingLink.provider, loading)}
				{/if}

				{#if error}
					<p class="error" role="alert">{error}</p>
				{/if}

				<button type="submit" disabled={loading}>
					{#if loading}
						Signing in...
					{:else}
						Sign in
					{/if}
				</button>
			</form>

			<AuthOAuthButtons
				{showClaude}
				{cloudMode}
				{redirectTarget}
				{lastMethod}
				onProviderClick={handleOAuthClick}
			/>

			<p class="register-link">
				<a href="/forgot-password">Forgot password?</a>
			</p>
			{#if cloudMode}
				<p class="register-link">
					Don't have an account? <a href="/register{oauthRedirectQuery}">Sign up</a>
				</p>
			{:else}
				<p class="register-link">
					Need an account? Ask your admin for an invitation link.
				</p>
			{/if}
		{/if}
	</div>

	<AuthFooter {cloudMode} />
</div>

<style>
	.login-page {
		display: flex;
		flex-direction: column;
		align-items: center;
		justify-content: center;
		min-height: 100vh;
		background: var(--bg-primary);
		padding: var(--space-4);
	}

	/* On Cloud the AuthHeader is fixed at the top; reserve room so the auth
	   card does not slide under it. 4rem matches the header's effective
	   height (text-lg wordmark + py-4 padding ≈ 56–64px depending on line
	   metrics; we round up to the brand-spec value of pt-16 = 4rem). */
	.login-page.cloud-mode {
		padding-top: 4rem;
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
		margin-bottom: var(--space-8);
	}

	.form {
		display: flex;
		flex-direction: column;
		gap: var(--space-4);
	}

	.form:focus {
		outline: none;
	}

	.hint {
		color: var(--text-muted);
		font-size: 0.85rem;
		text-align: left;
		line-height: 1.4;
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

	.link-pending {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		font-size: 0.88rem;
		color: var(--text-secondary);
		text-align: left;
		cursor: pointer;
	}

	.link-pending input {
		width: auto;
		padding: 0;
		margin: 0;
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

	.back-button {
		background: transparent;
		color: var(--text-muted);
		font-size: 0.85rem;
		font-weight: 400;
		padding: var(--space-2) var(--space-4);
	}

	.other-ways {
		display: flex;
		flex-direction: column;
	}

	.back-button:hover:not(:disabled) {
		color: var(--text-primary);
		opacity: 1;
	}

	.register-link {
		margin-top: var(--space-6);
		color: var(--text-muted);
		font-size: 0.85rem;
	}

	.register-link a {
		color: var(--accent-blue);
		text-decoration: none;
	}

	.register-link a:hover {
		text-decoration: underline;
	}

	/* OAuth provider button styles (.oauth-divider, .oauth-buttons, .oauth-btn,
	   .oauth-github, .oauth-google, .oauth-btn.last-used, .last-used-pill)
	   live in #lib/components/auth/AuthOAuthButtons.svelte. The styles below
	   are the OAuth-error banner and the welcome "last used" banner, both
	   page-local. */

	.oauth-banner {
		position: relative;
		margin-bottom: var(--space-5);
		padding: var(--space-3) var(--space-8) var(--space-3) var(--space-4);
		border-radius: var(--radius);
		background: color-mix(in srgb, var(--accent-blue) 10%, transparent);
		border: 1px solid color-mix(in srgb, var(--accent-blue) 35%, transparent);
		color: var(--text-primary);
		text-align: left;
	}

	.oauth-banner.error-tone {
		background: color-mix(in srgb, var(--accent-yellow, #eab308) 12%, transparent);
		border-color: color-mix(in srgb, var(--accent-yellow, #eab308) 35%, transparent);
	}

	.oauth-banner-msg {
		margin: 0;
		font-size: 0.88rem;
		line-height: 1.45;
	}

	.oauth-banner-close {
		position: absolute;
		top: var(--space-2);
		right: var(--space-2);
		width: 24px;
		height: 24px;
		padding: 0;
		background: transparent;
		border: none;
		color: var(--text-muted);
		font-size: 1.1rem;
		line-height: 1;
		cursor: pointer;
		border-radius: var(--radius-sm);
	}

	.oauth-banner-close:hover {
		color: var(--text-primary);
		background: color-mix(in srgb, var(--text-primary) 8%, transparent);
	}

	.oauth-banner-actions {
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
		margin-top: var(--space-3);
	}

	.oauth-banner-btn {
		display: inline-block;
		padding: var(--space-2) var(--space-3);
		background: var(--bg-tertiary);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		color: var(--text-primary);
		font-size: 0.82rem;
		text-decoration: none;
		text-align: center;
		transition: background 0.15s, border-color 0.15s;
	}

	.oauth-banner-btn:hover {
		background: var(--bg-hover);
		border-color: var(--text-muted);
		text-decoration: none;
	}

	/*
	 * Last-used auth method banner + CTA emphasis (TASK-923).
	 * Soft hint above the form for returning users; matching OAuth button
	 * gets a subtle border lift + "Last used" pill so the recommended
	 * action reads at a glance without overwhelming first-time visitors
	 * who still see all methods equally.
	 */
	.last-used-banner {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		margin-bottom: var(--space-5);
		padding: var(--space-3) var(--space-4);
		border-radius: var(--radius);
		background: color-mix(in srgb, var(--accent-blue) 8%, transparent);
		border: 1px solid color-mix(in srgb, var(--accent-blue) 25%, transparent);
		color: var(--text-primary);
		font-size: 0.85rem;
		line-height: 1.4;
		text-align: left;
	}

	.last-used-emoji {
		font-size: 1rem;
		flex-shrink: 0;
	}

	.last-used-text {
		flex: 1;
		min-width: 0;
	}
</style>
