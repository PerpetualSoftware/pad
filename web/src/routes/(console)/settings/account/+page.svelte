<script lang="ts">
	import { confirmSignOut, signOutLogout } from '#lib/stores/signOutGuard.svelte.ts';
	import { page } from '$app/state';
	import { claudeButtonVisible } from '#lib/auth/claudeSignIn.ts';
	import ClaudeButton from '#lib/components/auth/ClaudeButton.svelte';
	import StepUpPrompt from '#lib/components/auth/StepUpPrompt.svelte';
	import EditTokenAccessDialog from '#lib/components/auth/EditTokenAccessDialog.svelte';
	import PasswordRuleHint from '#lib/components/auth/PasswordRuleHint.svelte';
	import { isPasswordRuleError, localPasswordProblem, passwordDescribedBy } from '#lib/auth/passwordRule.ts';
	import { onMount, tick } from 'svelte';
	import { api, isPlanLimitError, PadApiError } from '#lib/api/client.ts';
	import { showPlanLimitToast } from '#lib/billing/planLimitToast.ts';
	import { chatSetting } from '#lib/stores/chatSetting.svelte.ts';
	import { itemHistorySetting } from '#lib/stores/itemHistorySetting.svelte.ts';
	import { touchEditSetting } from '#lib/stores/touchEditSetting.svelte.ts';
	import { browserZone, noteExplicitTimezoneWrite, zoneOptions } from '#lib/timezone.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { toastStore } from '#lib/stores/toast.svelte.ts';
	import { copyToClipboard } from '#lib/utils/clipboard.ts';
	import { downloadTextFile } from '#lib/utils/artifacts.ts';
	import Button from '#lib/components/common/Button.svelte';
	import Modal from '#lib/components/common/Modal.svelte';
	import NotificationSettings from '#lib/components/settings/NotificationSettings.svelte';
	import CalendarFeedsSettings from '#lib/components/settings/CalendarFeedsSettings.svelte';
	import PasskeyList from '#lib/components/settings/PasskeyList.svelte';
	import { passkeysWorkHere, proveWithPasskey } from '#lib/auth/passkey.ts';
	import SecurityLogSettings from '#lib/components/settings/SecurityLogSettings.svelte';
	import ChatEnterSendsToggle from '#lib/components/settings/ChatEnterSendsToggle.svelte';
	import CharacterShortcutsToggle from '#lib/components/common/CharacterShortcutsToggle.svelte';
	import KeybindingsEditor from '#lib/components/settings/KeybindingsEditor.svelte';
	import type { User, APIToken, APITokenWithSecret, TOTPDisableProof, TOTPSetupResponse, StepUpStatus, PasskeyList as Passkeys } from '#lib/types/index.ts';
	import { describeTokenScopes } from '#lib/settings/tokenScopes.ts';

	// Profile
	let profile = $state<User | null>(null);
	let profileName = $state('');
	let profileUsername = $state('');
	let profileSaving = $state(false);
	let profileMsg = $state('');
	let profileError = $state('');

	let timezone = $state('');
	let timezoneSaving = $state(false);
	let timezoneError = $state('');
	let timezoneMsg = $state('');
	const browserTimezone = browserZone();
	const timezones = zoneOptions();
	async function saveTimezone() {
		const userId = authStore.userId;
		const isSameIdentity = authStore.identityFence();
		timezoneSaving = true;
		timezoneError = '';
		timezoneMsg = '';
		try {
			const updated = await api.auth.setTimezone(timezone.trim());
			// Counted only once it has succeeded: a failed write changed nothing a late default could clobber (TASK-4101 PR2a).
			noteExplicitTimezoneWrite();
			if (!isSameIdentity()) return;
			if (updated.timezone !== undefined) {
				authStore.setTimezone(userId, updated.timezone);
				timezone = updated.timezone ?? '';
			}
			// Merge: the PATCH answer lacks totp_enabled, oauth_providers and password_set (TASK-4101 PR2a).
			profile = profile ? { ...profile, ...updated } : updated;
			timezoneMsg = 'Time zone updated.';
		} catch (err) {
			if (isSameIdentity()) timezoneError = err instanceof Error ? err.message : 'Failed to set time zone';
		} finally {
			if (isSameIdentity()) timezoneSaving = false;
		}
	}

	// Day start (TASK-4699): the caller's own "HH:MM"; unset reads as 09:00.
	const DEFAULT_DAY_START = '09:00';
	let dayStart = $state('');
	let dayStartSaving = $state(false);
	let dayStartError = $state('');
	let dayStartMsg = $state('');
	async function saveDayStart() {
		const userId = authStore.userId;
		const isSameIdentity = authStore.identityFence();
		dayStartSaving = true;
		dayStartError = '';
		dayStartMsg = '';
		try {
			const updated = await api.auth.setDayStart(dayStart);
			if (!isSameIdentity()) return;
			if (updated.day_start !== undefined) {
				authStore.setDayStart(userId, updated.day_start);
				dayStart = updated.day_start ?? DEFAULT_DAY_START;
			}
			// Merge, as the time zone Save does: the PATCH answer is not the whole profile.
			profile = profile ? { ...profile, ...updated } : updated;
			dayStartMsg = 'Day start updated.';
		} catch (err) {
			if (isSameIdentity()) dayStartError = err instanceof Error ? err.message : 'Failed to set day start';
		} finally {
			if (isSameIdentity()) dayStartSaving = false;
		}
	}

	// Chat (TASK-4315): a per-user display preference, stored on the server.
	let chatSaving = $state(false);
	let chatError = $state('');
	async function toggleChat(box: HTMLInputElement) {
		const next = box.checked;
		const isSameIdentity = authStore.identityFence();
		chatSaving = true;
		chatError = '';
		try {
			await chatSetting.set(next);
			// The box follows the stored value, whatever the server answered.
			box.checked = chatSetting.enabled;
		} catch (err) {
			// The box flipped before the write; the stored value did not.
			box.checked = chatSetting.enabled;
			if (isSameIdentity()) chatError = err instanceof Error ? err.message : 'Failed to update the Chat setting';
		} finally {
			if (isSameIdentity()) chatSaving = false;
		}
	}

	let historySaving = $state(false);
	let historyError = $state('');
	async function toggleHistory(box: HTMLInputElement) {
		const sameIdentity = authStore.identityFence();
		historySaving = true;
		historyError = '';
		try {
			await itemHistorySetting.set(box.checked);
		} catch (err) {
			if (sameIdentity()) historyError = err instanceof Error ? err.message : 'Failed to update Navigation';
		} finally {
			box.checked = itemHistorySetting.enabled;
			if (sameIdentity()) historySaving = false;
		}
	}

	// Touch devices (TASK-4988): a per-user display preference, stored on the
	// server. Tap to edit (default) or an Edit button on phones and tablets.
	let touchSaving = $state(false);
	let touchError = $state('');
	let touchTapRadio = $state<HTMLInputElement>();
	let touchButtonRadio = $state<HTMLInputElement>();
	async function chooseTouchEdit(next: boolean) {
		const isSameIdentity = authStore.identityFence();
		touchSaving = true;
		touchError = '';
		try {
			await touchEditSetting.set(next);
		} catch (err) {
			if (isSameIdentity()) touchError = err instanceof Error ? err.message : 'Failed to update the touch setting';
		} finally {
			// The radios follow the stored value, whatever the server answered or
			// refused: the clicked one flipped before the write, the stored value did not.
			if (touchTapRadio) touchTapRadio.checked = !touchEditSetting.editButton;
			if (touchButtonRadio) touchButtonRadio.checked = touchEditSetting.editButton;
			if (isSameIdentity()) touchSaving = false;
		}
	}

	// Password
	let currentPassword = $state('');
	// A refusal for the new password itself, shown on its field (TASK-2260).
	let newPasswordError = $state('');
	let newPassword = $state('');
	let confirmPassword = $state('');
	let passwordSaving = $state(false);
	let passwordMsg = $state('');
	let passwordError = $state('');

	// OAuth providers
	let providerMsg = $state('');
	let providerError = $state('');

	// 2FA
	let totpStep = $state<'idle' | 'setup' | 'verify' | 'recovery'>('idle');
	let totpStepUp = $state<StepUpStatus | null>(null);
	let totpStepUpBusy = $state(false);
	let totpStepUpCanVerify = $state(false);
	let pendingTOTPVerify = $state<{ code: string; secret: string } | null>(null);
	let totpSetup = $state<TOTPSetupResponse | null>(null);
	let totpCode = $state('');
	let totpSaving = $state(false);
	let totpMsg = $state('');
	let totpError = $state('');
	let recoveryCodes = $state<string[]>([]);
	let disablePassword = $state('');
	// The second field of an account with a password: a code from the
	// authenticator, one from an email, or none on a server that sends no email.
	let disableCode = $state('');
	let disableCodeFrom = $state<'authenticator' | 'email' | 'none'>('authenticator');
	let disableCodeSending = $state(false);
	let disablePasswordInput = $state<HTMLInputElement>();
	let disableCodeInput = $state<HTMLInputElement>();
	let showDisableConfirm = $state(false);
	// The account's passkeys, as the list in the 2FA card last read them (TASK-5609).
	let passkeys = $state<Passkeys | null>(null);
	let passkeyWaiting = $state(false);
	let disableWithPasskeyButton = $state<HTMLButtonElement>();
	// The open passkey prompt; cleared to make it stale.
	let passkeyTry: AbortController | null = null;
	const canDisableWithPasskey = $derived(
		passkeysWorkHere(passkeys) && !!passkeys?.passkeys.some((p) => p.usable)
	);

	// Linked providers always offer Unlink, including native-only Apple and disabled Claude.
	const linkProviders = $derived([
		{ id: 'github', name: 'GitHub', webLinkable: true },
		{ id: 'google', name: 'Google', webLinkable: true },
		{ id: 'apple', name: 'Apple', webLinkable: false },
		{ id: 'claude', name: 'Claude', webLinkable: claudeButtonVisible(authStore.session?.claude_signin, page.url.searchParams) }
	]);

	function providerName(provider: string): string {
		return linkProviders.find((p) => p.id === provider)?.name ?? 'the provider';
	}

	async function unlinkProvider(provider: string) {
		const isSameIdentity = authStore.identityFence();
		providerMsg = '';
		providerError = '';
		try {
			await api.auth.unlinkProvider(provider);
			if (!isSameIdentity()) return;
			// The answer settles the list. A second read could fail and make a finished change look failed (BUG-5583).
			if (profile) profile = { ...profile, oauth_providers: profile.oauth_providers?.filter((p) => p !== provider) };
			providerMsg = `${providerName(provider)} unlinked.`;
		} catch (err) {
			if (isSameIdentity()) providerError = err instanceof Error ? err.message : 'Failed to unlink provider';
		}
	}

	// Tokens
	let tokens = $state<APIToken[]>([]);
	let tokenToEdit = $state<APIToken | null>(null);
	let newTokenName = $state('');
	// TASK-3866: the access a new key gets. Read and write sends ["*"], the
	// store's own default, so a key made here is identical to one made with
	// no scopes. There is no Admin choice: the server grants pad:admin
	// exactly what write gets.
	let newTokenAccess = $state<'write' | 'read'>('write');
	const TOKEN_ACCESS_SCOPES = { write: '["*"]', read: '["read"]' } as const;
	let createdToken = $state<APITokenWithSecret | null>(null);
	let tokenCreating = $state(false);
	// TASK-2193: deleting a token used to fire on the first click and swallow
	// failures. It now asks first, naming the token, and says when it fails.
	let tokenToDelete = $state<APIToken | null>(null);
	let tokenDeleting = $state(false);
	let tokenDeleteError = $state('');
	let tokenCopied = $state(false);
	// TASK-3505: rotating keeps a token's name, scopes and workspace and gives
	// it a new secret; the old one stops working at once. The new key is shown
	// once, in the same reveal a new token uses.
	let tokenToRotate = $state<APIToken | null>(null);
	let tokenRotating = $state(false);
	// A key create or rotate the server refused for want of a step-up
	// (TASK-4693): the prompt shows, then the refused request, captured when
	// it was refused, is retried once.
	type TokenRetry = { kind: 'create'; name: string; scopes: string } | { kind: 'rotate'; tokenId: string };
	let tokenStepUp = $state<{ status: StepUpStatus; retry: 'create' | 'rotate'; request: TokenRetry } | null>(null);
	let tokenStepUpBusy = $state(false);
	let tokenStepUpCanVerify = $state(false);
	let tokenRotateError = $state('');
	let rotatedFrom = $state<string | null>(null);
	let tokenError = $state('');

	// Danger Zone — export my data (TASK-1961)
	let exportSaving = $state(false);
	let exportMsg = $state('');
	let exportError = $state('');
	// Where the running/last export started (BUG-4361): its result renders in the
	// delete confirm while that confirm is open, otherwise in the Your data card.
	let exportOrigin = $state<'card' | 'nudge'>('card');

	// Danger Zone — delete my account (TASK-1962). Own $state trio, distinct from
	// the export trio above (per-action state, mirroring the file's convention).
	let showDeleteConfirm = $state(false);
	// One home for the export result: the confirm while it is open for a nudge export, else the card.
	const exportResultInNudge = $derived(exportOrigin === 'nudge' && showDeleteConfirm);
	let deletePassword = $state('');
	let deleteConfirmText = $state('');
	let deleteTotpCode = $state('');
	let deleteSaving = $state(false);
	let deleteError = $state('');
	// The server asks for a recent sign-in before a confirm-only delete
	// (BUG-3336, reauth_required); the block then offers to sign in again.
	let deleteNeedsReauth = $state(false);

	// Which identity check the confirm block demands. Email/password accounts
	// (and every self-host account) re-enter their password; cloud OAuth-only
	// accounts have no password, so they type a confirmation string instead.
	// `?? true` makes the password branch the SAFE FALLBACK while `password_set`
	// is still loading — an unknown password state must never downgrade to the
	// weaker typed-confirm path.
	const usePasswordBranch = $derived(!authStore.cloudMode || (profile?.password_set ?? true));

	// Focus the first confirm input the moment the block reveals (a11y). Same
	// requestAnimationFrame action the quick-capture sheet uses.
	function autofocus(node: HTMLElement) {
		requestAnimationFrame(() => node.focus());
	}

	let loading = $state(true);

	// Map pad-cloud's /settings/account?error= / ?linked= redirect codes to
	// the Linked Accounts section's provider banner. Kept near onMount so
	// the full list of codes the UI handles is easy to audit against
	// pad-cloud/oauth.go.
	function readOAuthQueryStatus() {
		if (typeof window === 'undefined') return;
		const url = new URL(window.location.href);
		const linked = url.searchParams.get('linked');
		const errCode = url.searchParams.get('error');
		const provider = url.searchParams.get('provider'); // optional hint

		if (linked) {
			providerMsg = `${providerName(linked)} linked.`;
		} else if (errCode) {
			const name = providerName(provider ?? '');
			switch (errCode) {
				case 'not_logged_in':
					providerError = 'Your session expired while linking. Sign in and try again.';
					break;
				case 'email_mismatch':
					providerError = `The ${name} account uses a different email than your Pad account. Sign into ${name} as your Pad email, then retry.`;
					if (provider === 'claude') {
						providerError += ' Your Claude account may use a hidden Apple email address.';
					}
					break;
				case 'unverified_email':
					providerError = `${name} hasn't verified this email address, so it can't be linked right now. Sign in again, then link it within 10 minutes.`;
					break;
				case 'reauth_required':
					providerError = 'For your security, sign in again, then link this provider within 10 minutes.';
					break;
				case 'link_failed':
					providerError = `Couldn't link ${name}. Try again in a moment.`;
					break;
				default:
					// Unknown code — never break the page.
					providerError = 'Linking failed. Try again.';
					break;
			}
		} else {
			return;
		}

		// Strip ?linked / ?error / ?provider so a refresh / back-button
		// doesn't re-show the banner.
		url.searchParams.delete('linked');
		url.searchParams.delete('error');
		url.searchParams.delete('provider');
		history.replaceState(history.state, '', url.pathname + (url.search || '') + url.hash);
	}

	// The identity epoch the form's profile was loaded under. Saves are enabled only while it is the
	// current one, so no save is built from another identity's load, or from none (TASK-4101 PR2a).
	let loadedEpoch = $state<number | null>(null);
	const profileReady = $derived(loadedEpoch === authStore.identityEpoch);

	// The profile and the token list load independently (BUG-5582): a failure of one says so in its own
	// sections and leaves the other usable. `profileReady` and `tokensLoaded` mean the current identity's read succeeded.
	let profileLoading = $state(false);
	let profileFailed = $state(false);
	let tokensLoading = $state(false);
	let tokensFailed = $state(false);
	let tokensLoaded = $state(false);

	// In both reads, an answer that settles after an identity change belongs to the previous user and is
	// dropped untouched: the identity listener has started the reads for the current one.
	async function loadProfile() {
		if (profileLoading) return;
		const epoch = authStore.identityEpoch;
		const isSameIdentity = authStore.identityFence();
		profileLoading = true;
		try {
			const me = await api.auth.me();
			if (!isSameIdentity()) return;
			profile = me;
			profileName = me.name;
			profileUsername = me.username;
			timezone = me.timezone ?? '';
			dayStart = me.day_start ?? DEFAULT_DAY_START;
			loadedEpoch = epoch;
			profileFailed = false;
		} catch {
			if (isSameIdentity()) profileFailed = true;
		} finally {
			if (isSameIdentity()) profileLoading = false;
		}
	}

	async function loadTokens() {
		if (tokensLoading) return;
		const isSameIdentity = authStore.identityFence();
		tokensLoading = true;
		try {
			const list = await api.auth.tokens.list();
			if (!isSameIdentity()) return;
			tokens = list;
			tokensLoaded = true;
			tokensFailed = false;
		} catch {
			if (isSameIdentity()) tokensFailed = true;
		} finally {
			if (isSameIdentity()) tokensLoading = false;
		}
	}

	async function loadAccount() {
		const isSameIdentity = authStore.identityFence();
		await Promise.all([loadProfile(), loadTokens()]);
		if (isSameIdentity()) loading = false;
	}

	// Everything the previous identity typed, was shown, or had in flight (TASK-4129). The fenced settles
	// do not clear their busy flags once the identity has changed, so this is what returns the buttons to idle.
	function resetIdentityState(previousUserId: string) {
		profileSaving = false;
		profileMsg = '';
		profileError = '';
		currentPassword = '';
		newPassword = '';
		confirmPassword = '';
		newPasswordError = '';
		passwordSaving = false;
		passwordMsg = '';
		passwordError = '';
		setPasswordSending = false;
		setPasswordMsg = '';
		setPasswordError = '';
		// Not on the first sign-in: the OAuth redirect banner was set at mount, before any identity was known.
		if (previousUserId) {
			providerMsg = '';
			providerError = '';
		}
		totpStep = 'idle';
		totpSetup = null;
		totpStepUp = null;
		pendingTOTPVerify = null;
		totpStepUpBusy = false;
		totpCode = '';
		totpSaving = false;
		totpMsg = '';
		totpError = '';
		recoveryCodes = [];
		clearDisable();
		stopPasskey();
		passkeys = null;
		showDisableConfirm = false;
		newTokenName = '';
		newTokenAccess = 'write';
		createdToken = null;
		rotatedFrom = null;
		tokenCopied = false;
		tokenCreating = false;
		tokenError = '';
		tokenToDelete = null;
		tokenDeleting = false;
		tokenDeleteError = '';
		tokenToRotate = null;
		tokenToEdit = null;
		tokenRotating = false;
		tokenRotateError = '';
		tokenStepUp = null;
		tokenStepUpBusy = false;
		exportSaving = false;
		exportMsg = '';
		exportError = '';
		exportOrigin = 'card';
		showDeleteConfirm = false;
		deletePassword = '';
		deleteConfirmText = '';
		deleteTotpCode = '';
		deleteSaving = false;
		deleteError = '';
		deleteNeedsReauth = false;
	}

	let mobile = $state(false);
	onMount(() => {
		const query = window.matchMedia('(max-width: 768px)');
		mobile = query.matches;
		const update = (event: MediaQueryListEvent) => { mobile = event.matches; };
		query.addEventListener('change', update);
		readOAuthQueryStatus();
		// The listener runs after the epoch bump, so this reload is for the identity signed in now.
		const stopListening = authStore.onIdentityChange((previousUserId) => {
			resetIdentityState(previousUserId);
			profile = null;
			profileName = '';
			profileUsername = '';
			timezone = '';
			tokens = [];
			// Reads in flight belonged to the previous identity; their fenced finally will not clear these.
			profileLoading = false;
			profileFailed = false;
			tokensLoading = false;
			tokensFailed = false;
			tokensLoaded = false;
			// A zone Save in flight belonged to the previous identity; its fenced finally will not clear these.
			timezoneSaving = false;
			timezoneError = '';
			timezoneMsg = '';
			// So did a day start Save in flight.
			dayStart = '';
			dayStartSaving = false;
			dayStartError = '';
			dayStartMsg = '';
			// A Chat write in flight belonged to the previous identity too.
			chatSaving = false;
			chatError = '';
			// And so did a touch-device write.
			touchSaving = false;
			touchError = '';
			historySaving = false;
			historyError = '';
			// Signed out: nothing to load, and its 401s would race the caller's own navigation (#2342 E2E).
			if (authStore.userId) void loadAccount();
		});
		void loadAccount();
		return () => {
			query.removeEventListener('change', update);
			stopListening();
			stopPasskey();
		};
	});

	async function saveProfile() {
		const isSameIdentity = authStore.identityFence();
		profileError = '';
		profileMsg = '';
		profileSaving = true;
		try {
			const updated = await api.auth.updateProfile({
				name: profileName.trim(),
				username: profileUsername.trim()
			});
			if (!isSameIdentity()) return;
			// Merge, as in saveTimezone (TASK-4101 PR2a).
			profile = profile ? { ...profile, ...updated } : updated;
			profileMsg = 'Profile updated.';
			await authStore.load();
		} catch (err) {
			if (isSameIdentity()) profileError = err instanceof Error ? err.message : 'Failed to update profile';
		} finally {
			if (isSameIdentity()) profileSaving = false;
		}
	}

	// TASK-2190: an account that signed up with Google, GitHub or Apple has no
	// password. The change form below would demand a current one it cannot
	// give, so such an account is offered the reset email instead, which SETS
	// a password (completing it marks the account as having one). Only an
	// explicit false counts: while the profile loads the form shows, as before.
	const hasNoPassword = $derived(profile?.password_set === false);
	const noEmailRecovery = $derived(!authStore.cloudMode && !authStore.emailConfigured);
	let setPasswordSending = $state(false);
	let setPasswordMsg = $state('');
	let setPasswordError = $state('');

	async function sendSetPasswordEmail() {
		if (!profile?.email || setPasswordSending) return;
		const isSameIdentity = authStore.identityFence();
		// Read before the await: an identity change nulls the profile.
		const email = profile.email;
		setPasswordSending = true;
		setPasswordMsg = '';
		setPasswordError = '';
		try {
			await api.auth.forgotPassword(email);
			if (!isSameIdentity()) return;
			setPasswordMsg = `We sent a link to ${email}. Open it to choose a password. Setting it signs you out everywhere, so sign in again afterwards.`;
		} catch (err) {
			if (isSameIdentity()) setPasswordError = err instanceof Error ? err.message : 'Failed to send the email';
		} finally {
			if (isSameIdentity()) setPasswordSending = false;
		}
	}

	async function changePassword() {
		passwordError = '';
		newPasswordError = '';
		passwordMsg = '';
		if (!currentPassword || !newPassword) {
			passwordError = 'Please fill in all password fields.';
			return;
		}
		if (newPassword !== confirmPassword) {
			passwordError = 'New passwords do not match.';
			return;
		}
		newPasswordError = localPasswordProblem(newPassword) ?? '';
		if (newPasswordError) return;

		const isSameIdentity = authStore.identityFence();
		passwordSaving = true;
		try {
			await api.auth.updateProfile({
				current_password: currentPassword,
				new_password: newPassword
			});
			if (!isSameIdentity()) return;
			passwordMsg = 'Password changed successfully.';
			currentPassword = '';
			newPassword = '';
			confirmPassword = '';
		} catch (err) {
			if (!isSameIdentity()) return;
			// A refusal for the NEW password shows on its field (TASK-2260).
			if (err instanceof Error && isPasswordRuleError(err.message)) newPasswordError = err.message;
			else passwordError = err instanceof Error ? err.message : 'Failed to change password';
		} finally {
			if (isSameIdentity()) passwordSaving = false;
		}
	}

	async function startTOTPSetup() {
		const isSameIdentity = authStore.identityFence();
		totpError = ''; totpMsg = ''; totpSaving = true;
		let status: StepUpStatus;
		try {
			status = await api.auth.stepUp.status();
		} catch (err) {
			if (isSameIdentity()) totpError = err instanceof Error ? err.message : 'Could not load verification.';
			return;
		} finally {
			if (isSameIdentity()) totpSaving = false;
		}
		if (!isSameIdentity()) return;
		if (!(status.active_until && Date.parse(status.active_until) > Date.now()) && status.factor !== 'unavailable') {
			totpStepUp = status;
			return;
		}
		// Setup owns its busy state; its later QR rendering must not clear a
		// verification that started while the canvas was being prepared.
		await performTOTPSetup();
	}

	function totpIdentityVerified() {
		const pending = pendingTOTPVerify;
		totpStepUp = null; pendingTOTPVerify = null; totpStepUpBusy = false;
		if (pending) {
			// The prompt replaced the setup view and its canvas. If the retry
			// fails, the setup view returns, so draw the QR code into the new canvas.
			void submitTOTP(pending.code, pending.secret, false).then(async () => {
				if (totpStep !== 'setup' || totpStepUp) return;
				await tick();
				await renderQRCode();
			});
		} else void performTOTPSetup();
	}

	async function performTOTPSetup() {
		const isSameIdentity = authStore.identityFence();
		totpError = '';
		totpMsg = '';
		totpSaving = true;
		let url: string;
		try {
			const setup = await api.auth.totp.setup();
			if (!isSameIdentity()) return;
			totpSetup = setup;
			// Read here: the page's copy is cleared by an identity change during the QR phase.
			url = setup.url;
			totpStep = 'setup';
		} catch (err) {
			if (!isSameIdentity()) return;
			// The page's clock may read a grant as live after the server's has
			// ended: when the server asks for verification, show the prompt.
			if (err instanceof PadApiError && err.code === 'step_up_required') {
				try {
					const status = await api.auth.stepUp.status();
					if (!isSameIdentity()) return;
					if (status.factor !== 'unavailable') {
						totpStepUp = status;
						return;
					}
				} catch {
					// Fall through to the setup error below.
				}
			}
			totpError = err instanceof Error ? err.message : 'Failed to start 2FA setup';
			totpStep = 'idle';
			return;
		} finally {
			if (isSameIdentity()) totpSaving = false;
		}

		// Render QR code separately — failure here should not abort setup
		// since the user can still enter the secret manually
		try {
			const QRCode = (await import('qrcode')).default;
			await new Promise(r => setTimeout(r, 50));
			if (!isSameIdentity()) return;
			const el = document.getElementById('qr-canvas') as HTMLCanvasElement;
			if (el) {
				await QRCode.toCanvas(el, url, { width: 200, margin: 2 });
			}
		} catch {
			// QR rendering failed — manual entry still available
		}
	}

	async function renderQRCode() {
		if (!totpSetup) return;
		try {
			const QRCode = (await import('qrcode')).default;
			const el = document.getElementById('qr-canvas') as HTMLCanvasElement;
			if (el) {
				await QRCode.toCanvas(el, totpSetup.url, { width: 200, margin: 2 });
			}
		} catch {}
	}

	async function verifyTOTP() {
		totpError = '';
		const code = totpCode.trim();
		if (!code || !totpSetup) {
			totpError = 'Please enter the 6-digit code from your authenticator app.';
			return;
		}

		await submitTOTP(code, totpSetup.secret, true);
	}

	async function submitTOTP(code: string, secret: string, allowPrompt: boolean) {
		const isSameIdentity = authStore.identityFence();
		totpSaving = true;
		try {
			const result = await api.auth.totp.verify(code, secret);
			if (!isSameIdentity()) return;
			recoveryCodes = result.recovery_codes;
			totpStep = 'recovery';
			totpCode = '';
			// No second read: see unlinkProvider (BUG-5583).
			if (profile) profile = { ...profile, totp_enabled: true };
		} catch (err) {
			if (!isSameIdentity()) return;
			if (allowPrompt && err instanceof PadApiError && err.code === 'step_up_required') {
				try {
					const status = await api.auth.stepUp.status();
					if (!isSameIdentity()) return;
					if (status.factor === 'unavailable') {
						await submitTOTP(code, secret, false);
					} else {
						pendingTOTPVerify = { code, secret };
						totpStepUp = status;
					}
				} catch (statusError) {
					if (isSameIdentity()) totpError = statusError instanceof Error ? statusError.message : 'Could not load verification.';
				}
			} else {
				totpError = err instanceof Error ? err.message : 'Invalid code. Please try again.';
			}
		} finally {
			if (isSameIdentity()) totpSaving = false;
		}
	}

	async function disableTOTP() {
		totpError = '';
		if (!hasNoPassword && !disablePassword.trim()) {
			totpError = 'Please enter your password to disable 2FA.';
			return;
		}
		// TASK-2190: an account with no password types its code in the one field it has.
		const code = (hasNoPassword ? disablePassword : disableCode).trim();
		if (!code && disableCodeFrom !== 'none') {
			totpError =
				disableCodeFrom === 'email'
					? 'Enter the code from the email to disable 2FA.'
					: 'Enter a code from your authenticator app, or a recovery code, to disable 2FA.';
			return;
		}
		stopPasskey();
		await submitDisable({
			...(hasNoPassword ? {} : { password: disablePassword }),
			...(disableCodeFrom === 'none'
				? { lost_codes: true }
				: disableCodeFrom === 'email'
					? { email_code: code }
					: /^\d{6}$/.test(code)
						? { code }
						: { recovery_code: code })
		});
	}

	function clearDisable() {
		disablePassword = '';
		disableCode = '';
		disableCodeFrom = 'authenticator';
		disableCodeSending = false;
	}

	// Changes the second field and puts the focus in it, or in the password
	// field when there is none.
	async function askDisableCode(from: typeof disableCodeFrom) {
		disableCode = '';
		disableCodeFrom = from;
		await tick();
		(disableCodeInput ?? disablePasswordInput)?.focus();
	}

	function useAuthenticator() {
		totpError = '';
		void askDisableCode('authenticator');
	}

	async function sendDisableCode() {
		const isSameIdentity = authStore.identityFence();
		stopPasskey();
		totpError = '';
		if (!authStore.emailConfigured) {
			await askDisableCode('none');
			return;
		}
		let from = disableCodeFrom;
		disableCodeSending = true;
		try {
			await api.auth.totp.sendDisableCode();
			from = 'email';
		} catch (err) {
			if (!isSameIdentity()) return;
			if (err instanceof PadApiError && err.code === 'email_not_configured') from = 'none';
			else totpError = err instanceof Error ? err.message : 'Could not send the code. Please try again.';
		} finally {
			if (isSameIdentity()) disableCodeSending = false;
		}
		if (isSameIdentity()) await askDisableCode(from);
	}

	function stopPasskey() {
		passkeyTry?.abort();
		passkeyTry = null;
		passkeyWaiting = false;
	}

	function cancelDisable() {
		stopPasskey();
		showDisableConfirm = false;
		clearDisable();
		totpError = '';
	}

	// In place of the code. An account with a password gives that as well.
	async function disableWithPasskey() {
		const password = hasNoPassword ? undefined : disablePassword;
		if (password !== undefined && !password.trim()) {
			totpError = 'Enter your password first.';
			disablePasswordInput?.focus();
			return;
		}
		const thisTry = new AbortController();
		passkeyTry = thisTry;
		passkeyWaiting = true;
		totpError = '';
		const failed = "That didn't work. Try again, or use a code.";
		try {
			const passkey = await proveWithPasskey('totp_disable', thisTry.signal);
			if (passkeyTry !== thisTry) return;
			// With a password, the server's answer says which of the two was wrong.
			if (passkey) await submitDisable({ password, passkey }, password === undefined ? failed : undefined);
			else totpError = failed;
		} catch {
			if (passkeyTry === thisTry) totpError = failed;
		}
		if (passkeyTry !== thisTry) return;
		stopPasskey();
		await tick();
		disableWithPasskeyButton?.focus();
	}

	async function submitDisable(proof: TOTPDisableProof, failed?: string) {
		const isSameIdentity = authStore.identityFence();
		totpSaving = true;
		try {
			await api.auth.totp.disable(proof);
			if (!isSameIdentity()) return;
			passkeys = null;
			totpMsg = 'Two-factor authentication has been disabled.';
			showDisableConfirm = false;
			clearDisable();
			totpStep = 'idle';
			totpSetup = null;
			recoveryCodes = [];
			// No second read: see unlinkProvider (BUG-5583).
			if (profile) profile = { ...profile, totp_enabled: false };
		} catch (err) {
			if (isSameIdentity()) totpError = failed ?? (err instanceof Error ? err.message : 'Failed to disable 2FA');
		} finally {
			if (isSameIdentity()) totpSaving = false;
		}
	}

	function finishSetup() {
		totpStep = 'idle';
		totpSetup = null;
		totpStepUp = null;
		pendingTOTPVerify = null;
		totpStepUpBusy = false;
		recoveryCodes = [];
		totpMsg = 'Two-factor authentication is now enabled.';
	}

	function cancelSetup() {
		totpStep = 'idle';
		totpSetup = null;
		totpStepUp = null;
		pendingTOTPVerify = null;
		totpStepUpBusy = false;
		totpCode = '';
		totpError = '';
		recoveryCodes = [];
	}

	async function copyRecoveryCodes() {
		const text = recoveryCodes.join('\n');
		const ok = await copyToClipboard(text);
		if (ok) {
			totpMsg = 'Recovery codes copied to clipboard.';
		} else {
			totpError = 'Failed to copy — please select and copy the codes manually.';
		}
	}

	function downloadRecoveryCodes() {
		const text = recoveryCodes.join('\n');
		const blob = new Blob([text], { type: 'text/plain' });
		const url = URL.createObjectURL(blob);
		const a = document.createElement('a');
		a.href = url;
		a.download = 'pad-recovery-codes.txt';
		a.click();
		URL.revokeObjectURL(url);
	}

	// Opens the step-up prompt when the server asks for one; false otherwise.
	async function promptTokenStepUp(err: unknown, request: TokenRetry, isSameIdentity: () => boolean): Promise<boolean> {
		if (!(err instanceof PadApiError && err.code === 'step_up_required')) return false;
		const retry = request.kind;
		try {
			const status = await api.auth.stepUp.status();
			if (isSameIdentity()) tokenStepUp = { status, retry, request };
		} catch (statusError) {
			const message = statusError instanceof Error ? statusError.message : 'Could not load verification.';
			if (!isSameIdentity()) return true;
			if (retry === 'create') tokenError = message;
			else tokenRotateError = message;
		}
		return true;
	}

	function tokenIdentityVerified() {
		const request = tokenStepUp?.request;
		tokenStepUp = null; tokenStepUpBusy = false;
		if (request?.kind === 'create') void createToken(request);
		else if (request?.kind === 'rotate') void rotateToken(request);
	}

	function cancelTokenStepUp() {
		if (tokenStepUpBusy) return;
		tokenStepUp = null;
	}

	// A retry after a step-up passes the captured request; it is sent as is
	// and never prompts again.
	async function createToken(retry?: Extract<TokenRetry, { kind: 'create' }>) {
		tokenError = '';
		createdToken = null;
		if (!retry && !newTokenName.trim()) {
			tokenError = 'Please enter a token name.';
			return;
		}
		const request = retry ?? { kind: 'create' as const, name: newTokenName.trim(), scopes: TOKEN_ACCESS_SCOPES[newTokenAccess] };

		const isSameIdentity = authStore.identityFence();
		tokenCreating = true;
		try {
			const token = await api.auth.tokens.create(request.name, request.scopes);
			if (!isSameIdentity()) return;
			createdToken = token;
			rotatedFrom = null;
			tokenCopied = false;
			tokens = [...tokens, token];
			newTokenName = '';
			newTokenAccess = 'write';
		} catch (err) {
			if (!isSameIdentity()) return;
			if (isPlanLimitError(err)) {
				showPlanLimitToast(err);
			} else if (!(!retry && (await promptTokenStepUp(err, request, isSameIdentity)))) {
				tokenError = err instanceof Error ? err.message : 'Failed to create token';
			}
		} finally {
			if (isSameIdentity()) tokenCreating = false;
		}
	}

	function askDeleteToken(token: APIToken) {
		tokenDeleteError = '';
		tokenToDelete = token;
	}

	function closeDeleteToken() {
		if (tokenDeleting) return;
		tokenToDelete = null;
		tokenDeleteError = '';
	}

	async function deleteToken() {
		const target = tokenToDelete;
		if (!target || tokenDeleting) return;
		tokenDeleting = true;
		tokenDeleteError = '';
		// IDENTITY fence (BUG-3105): an answer that lands after a
		// sign-in change must not edit the next identity's token list.
		const isSameIdentity = authStore.identityFence();
		try {
			await api.auth.tokens.delete(target.id);
			if (!isSameIdentity()) return;
			tokens = tokens.filter((t) => t.id !== target.id);
			tokenToDelete = null;
		} catch (err) {
			if (!isSameIdentity()) return;
			tokenDeleteError = err instanceof Error ? err.message : 'Failed to delete the token.';
		} finally {
			if (isSameIdentity()) tokenDeleting = false;
		}
	}

	function askRotateToken(token: APIToken) {
		tokenRotateError = '';
		tokenToRotate = token;
	}

	function closeRotateToken() {
		if (tokenRotating || tokenStepUpBusy) return;
		if (tokenStepUp?.retry === 'rotate') tokenStepUp = null;
		tokenToRotate = null;
		tokenRotateError = '';
	}

	// A retry after a step-up passes the captured request: the same token id.
	async function rotateToken(retry?: Extract<TokenRetry, { kind: 'rotate' }>) {
		const target = tokenToRotate;
		if (!target || tokenRotating) return;
		if (retry && target.id !== retry.tokenId) return;
		const request = retry ?? { kind: 'rotate' as const, tokenId: target.id };
		tokenRotating = true;
		tokenRotateError = '';
		// IDENTITY fence (BUG-3105), as for delete.
		const isSameIdentity = authStore.identityFence();
		try {
			const rotated = await api.auth.tokens.rotate(request.tokenId);
			if (!isSameIdentity()) return;
			// The list keeps metadata only; the secret lives in the one-time reveal.
			const { token: _secret, ...meta } = rotated;
			tokens = tokens.map((t) => (t.id === target.id ? { ...t, ...meta } : t));
			createdToken = rotated;
			rotatedFrom = target.name;
			tokenCopied = false;
			tokenToRotate = null;
		} catch (err) {
			if (!isSameIdentity()) return;
			if (!(!retry && (await promptTokenStepUp(err, request, isSameIdentity)))) {
				tokenRotateError = err instanceof Error ? err.message : 'Failed to rotate the token.';
			}
		} finally {
			if (isSameIdentity()) tokenRotating = false;
		}
	}

	async function copyCreatedToken() {
		if (!createdToken) return;
		tokenCopied = await copyToClipboard(createdToken.token);
		if (!tokenCopied) toastStore.show('Could not copy. Select the token and copy it by hand.', 'error');
	}

	// Export the current user's account data as a single JSON download
	// (TASK-1961). The stream runs under the server's 60s deadline, so keep
	// exportSaving true for the whole request to hold the button disabled +
	// in-flight. Surfaces the restricted-owner 403 (PadApiError.message) and
	// network/timeout failures inline.
	async function exportData(origin: 'card' | 'nudge') {
		exportError = '';
		exportMsg = '';
		exportOrigin = origin;
		const isSameIdentity = authStore.identityFence();
		exportSaving = true;
		try {
			const { filename, text } = await api.auth.exportAccountData();
			// The download is the identity-bound effect, so the fence sits before it.
			if (!isSameIdentity()) return;
			downloadTextFile(filename, text, 'application/json');
			exportMsg = 'Your data export is ready.';
		} catch (err) {
			if (isSameIdentity()) exportError = err instanceof Error ? err.message : 'Failed to export your data. Please try again.';
		} finally {
			if (isSameIdentity()) exportSaving = false;
		}
	}

	// Reveal the delete confirm block. Clears the action's own stale error so a
	// prior failed attempt doesn't linger over a fresh reveal.
	function revealDeleteConfirm() {
		showDeleteConfirm = true;
		deleteError = '';
	}

	// Cancel out of the confirm block (also the Escape-key target). Wipes every
	// secret the user may have typed so nothing lingers in memory / the DOM.
	function cancelDelete() {
		showDeleteConfirm = false;
		deletePassword = '';
		deleteConfirmText = '';
		deleteTotpCode = '';
		deleteError = '';
	}

	// Shared keydown for the confirm inputs: Escape cancels, Enter submits.
	function deleteKeydown(e: KeyboardEvent) {
		if (e.key === 'Escape') {
			cancelDelete();
		} else if (e.key === 'Enter') {
			deleteAccount();
		}
	}

	// Permanently delete the account (TASK-1962). Builds the request from the
	// account's auth method: password for email/password + self-host users, a
	// typed confirmation for cloud OAuth-only users, plus a TOTP code whenever
	// 2FA is on (the server re-verifies it — TASK-1958). On success the server
	// has already cleared the session + CSRF cookies, so we HARD-reset to /login
	// (authStore.clear() then window.location) and make NO further API calls —
	// a goto() to an authed route would 401 against a now-deleted account.
	async function deleteAccount() {
		deleteError = '';

		const opts: { password?: string; confirm?: boolean; totp_code?: string } = {};
		if (usePasswordBranch) {
			if (!deletePassword) {
				deleteError = 'Please enter your password to delete your account.';
				return;
			}
			opts.password = deletePassword;
		} else {
			const typed = deleteConfirmText.trim();
			const matchesEmail = profile?.email ? typed === profile.email : false;
			const matchesWord = typed.toUpperCase() === 'DELETE';
			if (!matchesEmail && !matchesWord) {
				deleteError = `Type your email (${profile?.email ?? ''}) or the word DELETE to confirm.`;
				return;
			}
			opts.confirm = true;
		}

		if (profile?.totp_enabled) {
			const code = deleteTotpCode.trim();
			if (!code) {
				deleteError = 'Enter your 6-digit 2FA code to delete your account.';
				return;
			}
			opts.totp_code = code;
		}

		const isSameIdentity = authStore.identityFence();
		deleteSaving = true;
		try {
			await api.auth.deleteAccount(opts);
			// Unfenced on purpose (TASK-4129): the account is gone server-side, and the worst a late
			// clear() and redirect can do is sign a newer identity out of the UI, which fails safe.
			// Success: hard reset, no further API calls.
			authStore.clear();
			window.location.href = '/login';
		} catch (err) {
			if (!isSameIdentity()) return;
			deleteNeedsReauth = err instanceof PadApiError && err.code === 'reauth_required';
			// Render the server message VERBATIM. billing_cancel_failed /
			// partial_delete carry account-state truth ("your account was NOT
			// deleted", "your billing was cancelled but…") that must NOT be
			// swallowed behind a generic retry line.
			deleteError = err instanceof Error ? err.message : 'Failed to delete your account. Please try again.';
			deleteSaving = false;
		}
	}

	// /login sends a signed-in visitor straight on, so a fresh sign-in starts
	// with a sign-out. It lands back here to finish the delete.
	async function signInAgainToDelete() {
		try {
			await signInAgain('/settings/account');
		} catch (err) {
			deleteError = err instanceof Error ? err.message : '';
		}
	}

	async function signInAgain(target: string) {
		// BUG-3571: unsaved edits in an open item are asked about first.
		if (!(await confirmSignOut())) return;
		try {
			await signOutLogout(() => api.auth.logout());
		} catch {
			throw new Error("Couldn't sign you out. Please try again.");
		}
		window.location.href = '/login?redirect=' + encodeURIComponent(target);
	}

	function formatDate(dateStr: string): string {
		return new Date(dateStr).toLocaleDateString('en-US', {
			month: 'short', day: 'numeric', year: 'numeric'
		});
	}

	let sections = $state<{ id: string; label: string }[]>([]);

	// Read the rendered cards so conditional sections and their order stay in sync.
	function indexCards(node: HTMLElement) {
		const update = () => {
			sections = Array.from(node.querySelectorAll<HTMLElement>(':scope > section.card[id]')).map(card => ({
				id: card.id,
				label: card.querySelector('h2')?.textContent?.trim() ?? card.id
			}));
		};
		update();
		const observer = new MutationObserver(update);
		observer.observe(node, { childList: true });
		return { destroy: () => observer.disconnect() };
	}
</script>

<svelte:head>
	<title>Settings - Pad</title>
</svelte:head>

{#snippet notLoaded(message: string, failed: boolean, busy: boolean, retry: () => void, blocked = false)}
	{#if failed}
		<p class="error" role="alert">{message}</p>
		<div class="btn-row">
			<Button onclick={retry} disabled={busy || blocked}>{busy ? 'Retrying…' : 'Retry'}</Button>
		</div>
	{:else}
		<p class="empty-text">Loading...</p>
	{/if}
{/snippet}

{#snippet passkeysGoToo()}
	{#if passkeys?.passkeys.length}
		<p class="section-desc">This also removes your passkeys.</p>
	{/if}
{/snippet}

{#snippet profileNotLoaded()}
	{@render notLoaded('Couldn’t load your profile.', profileFailed, profileLoading, loadProfile)}
{/snippet}

<div class="account-layout">
<div class="settings-page" use:indexCards>
	{#if loading}
		<div class="loading">Loading...</div>
	{:else}
		<!-- Profile -->
		<section class="card" id="profile">
			<h2 class="card-title">Profile</h2>
			<div class="card-body">
				{#if !profileReady}
					{@render profileNotLoaded()}
				{:else}
					<div class="field">
						<label for="profile-name">Name</label>
						<input id="profile-name" type="text" bind:value={profileName} disabled={profileSaving} />
					</div>
					<div class="field">
						<label for="profile-username">Username</label>
						<input id="profile-username" type="text" bind:value={profileUsername} disabled={profileSaving} />
					</div>
					<div class="field">
						<label for="profile-email">Email</label>
						<input id="profile-email" type="email" value={profile?.email ?? ''} disabled readonly />
					</div>
					<div class="field">
						<label for="timezone">Time zone</label>
						<div class="timezone-row">
							<input id="timezone" list="timezones" bind:value={timezone} disabled={timezoneSaving} />
							<Button onclick={saveTimezone} disabled={!profileReady || timezoneSaving || !timezone.trim()}>Save time zone</Button>
						</div>
						<datalist id="timezones">{#each timezones as tz}<option value={tz}></option>{/each}</datalist>
						{#if profile?.timezone === null}<p class="plan-desc">Not set, times use UTC</p>{/if}
						{#if browserTimezone}
							<div class="timezone-helper">
								<Button variant="ghost" size="sm" onclick={() => timezone = browserTimezone} disabled={timezoneSaving}>Use browser zone ({browserTimezone})</Button>
							</div>
						{/if}
						{#if timezoneError}<p class="error" role="alert">{timezoneError}</p>{/if}
						{#if timezoneMsg}<p class="success" role="status">{timezoneMsg}</p>{/if}
					</div>
					<div class="field">
						<label for="day-start">Day starts at</label>
						<div class="timezone-row">
							<input id="day-start" type="time" bind:value={dayStart} disabled={dayStartSaving} />
							<Button onclick={saveDayStart} disabled={!profileReady || dayStartSaving || !dayStart}>Save day start</Button>
						</div>
						{#if profile && profile.day_start == null}<p class="plan-desc">Not set, defaults to {DEFAULT_DAY_START}</p>{/if}
						{#if dayStartError}<p class="error" role="alert">{dayStartError}</p>{/if}
						{#if dayStartMsg}<p class="success" role="status">{dayStartMsg}</p>{/if}
					</div>
					{#if profileError}
						<p class="error">{profileError}</p>
					{/if}
					{#if profileMsg}
						<p class="success">{profileMsg}</p>
					{/if}
					<div class="btn-row">
						<Button variant="primary" onclick={saveProfile} disabled={!profileReady || profileSaving}>
							{profileSaving ? 'Saving...' : 'Save Changes'}
						</Button>
					</div>
				{/if}
			</div>
		</section>

		<section class="card" id="chat">
			<h2 class="card-title">Chat</h2>
			<div class="card-body">
				<label class="chat-toggle" for="chat-enabled">
					<input
						id="chat-enabled"
						type="checkbox"
						checked={chatSetting.enabled}
						disabled={!profileReady || chatSaving}
						onchange={(e) => toggleChat(e.currentTarget)}
					/>
					<span>Show Chat</span>
				</label>
				<p class="plan-desc">Display preference only; messages are kept either way.</p>
				<ChatEnterSendsToggle />
				{#if chatSaving}<p role="status">Saving...</p>{/if}
				{#if chatError}<p class="error" role="alert">{chatError}</p>{/if}
			</div>
		</section>

		<section class="card" id="touch">
			<h2 class="card-title">Touch devices</h2>
			<div class="card-body">
				<div class="touch-choice" role="radiogroup" aria-label="Editing on touch devices">
					<label class="chat-toggle" for="touch-edit-tap">
						<input
							id="touch-edit-tap"
							type="radio"
							name="touch-edit"
							bind:this={touchTapRadio}
							checked={!touchEditSetting.editButton}
							disabled={!profileReady || touchSaving}
							onchange={() => chooseTouchEdit(false)}
						/>
						<span>Tap to edit (default)</span>
					</label>
					<label class="chat-toggle" for="touch-edit-button">
						<input
							id="touch-edit-button"
							type="radio"
							name="touch-edit"
							bind:this={touchButtonRadio}
							checked={touchEditSetting.editButton}
							disabled={!profileReady || touchSaving}
							onchange={() => chooseTouchEdit(true)}
						/>
						<span>Edit button</span>
					</label>
				</div>
				<p class="plan-desc">Applies on phones and tablets; follows your account.</p>
				{#if touchSaving}<p role="status">Saving...</p>{/if}
				{#if touchError}<p class="error" role="alert">{touchError}</p>{/if}
			</div>
		</section>

		{#if itemHistorySetting.available}
			<section class="card" id="navigation">
				<h2 class="card-title">Navigation</h2>
				<div class="card-body">
					<label class="chat-toggle" for="item-history">
						<input
							id="item-history"
							type="checkbox"
							checked={itemHistorySetting.enabled}
							disabled={!profileReady || historySaving}
							aria-describedby="item-history-help"
							onchange={(e) => toggleHistory(e.currentTarget)}
						/>
						<span>Show item history and recent items</span>
					</label>
					<p id="item-history-help" class="plan-desc">Back and forward through items you viewed, and recent items on each workspace tab. When this is off, the search palette still records recently viewed items; you can clear them there.</p>
					{#if historySaving}<p role="status">Saving...</p>{/if}
					{#if historyError}<p class="error" role="alert">{historyError}</p>{/if}
				</div>
			</section>
		{/if}

		<!-- Keyboard (BUG-3465): the single-key switch lives here too, because
		     the shortcuts modal is opened by `?`, which the switch turns off. -->
		<section class="card" id="keyboard">
			<h2 class="card-title">Keyboard</h2>
			<div class="card-body">
				<CharacterShortcutsToggle />
				<KeybindingsEditor />
			</div>
		</section>

		{#if authStore.pushAvailable}
			<section class="card" id="notifications">
				<h2 class="card-title">Notifications</h2>
				<div class="card-body">
					<NotificationSettings />
				</div>
			</section>
		{/if}

		<section class="card" id="calendar-feeds">
			<h2 class="card-title">Calendar feeds</h2>
			<div class="card-body">
				<!-- Signed in only: clear() bumps the epoch, and a remount on the dead session
				     would take the 401 redirect over the delete flow's own navigation. -->
				{#if authStore.authenticated}
					{#key authStore.identityEpoch}
						<CalendarFeedsSettings {mobile} />
					{/key}
				{/if}
			</div>
		</section>

		<!-- Password -->
		<section class="card" id="password">
			<h2 class="card-title">Password</h2>
			<div class="card-body">
				{#if hasNoPassword}
					<!-- TASK-2190: no current password to give, so no change form. -->
					{#if noEmailRecovery}
						<p class="section-desc">
							This account signs in with a connected provider and has no password. This Pad
							instance cannot send email, so ask whoever runs the server to set one from the host:
						</p>
						<pre class="recovery-cmd">pad auth reset-password {profile?.email ?? 'you@example.com'}</pre>
					{:else}
						<p class="section-desc">
							This account signs in with a connected provider and has no password. Set one to
							have a second way in: we email you a link to choose it.
						</p>
						{#if setPasswordError}
							<p class="error">{setPasswordError}</p>
						{/if}
						{#if setPasswordMsg}
							<p class="success">{setPasswordMsg}</p>
						{/if}
						<div class="btn-row">
							<Button variant="primary" onclick={sendSetPasswordEmail} disabled={setPasswordSending || !profile?.email}>
								{setPasswordSending ? 'Sending...' : 'Email me a link to set a password'}
							</Button>
						</div>
					{/if}
				{:else}
					<div class="field">
						<label for="current-pw">Current password</label>
						<input id="current-pw" type="password" bind:value={currentPassword} disabled={passwordSaving} autocomplete="current-password" />
					</div>
					<div class="field">
						<label for="new-pw">New password</label>
						<input
							id="new-pw"
							type="password"
							bind:value={newPassword}
							disabled={passwordSaving}
							autocomplete="new-password"
							aria-describedby={passwordDescribedBy('new-pw', newPasswordError)}
							aria-invalid={newPasswordError ? 'true' : undefined}
						/>
						<PasswordRuleHint id="new-pw" error={newPasswordError} />
					</div>
					<div class="field">
						<label for="confirm-pw">Confirm new password</label>
						<input id="confirm-pw" type="password" bind:value={confirmPassword} disabled={passwordSaving} autocomplete="new-password" />
					</div>
					{#if passwordError}
						<p class="error">{passwordError}</p>
					{/if}
					{#if passwordMsg}
						<p class="success">{passwordMsg}</p>
					{/if}
					<div class="btn-row">
						<Button variant="primary" onclick={changePassword} disabled={passwordSaving}>
							{passwordSaving ? 'Changing...' : 'Change Password'}
						</Button>
					</div>
				{/if}
			</div>
		</section>

		<!-- Two-Factor Authentication -->
		<section class="card" id="two-factor-authentication">
			<h2 class="card-title">Two-Factor Authentication</h2>
			<div class="card-body">
				{#if totpStepUp}
					<StepUpPrompt factor={totpStepUp.factor} unavailableReason={totpStepUp.unavailable_reason} passkey={totpStepUp.passkey} onverified={totpIdentityVerified} formId="totp-step-up" bind:busy={totpStepUpBusy} bind:canVerify={totpStepUpCanVerify} description="Verify your identity before turning on two-factor authentication. Verification lasts 10 minutes in this session." />
					<div class="btn-row">
						{#if totpStepUp.factor !== 'unavailable'}
							<Button variant="primary" type="submit" form="totp-step-up" disabled={!totpStepUpCanVerify}>{totpStepUpBusy ? 'Verifying…' : 'Verify'}</Button>
						{/if}
						<Button variant="secondary" onclick={cancelSetup} disabled={totpStepUpBusy}>Cancel</Button>
					</div>
				{:else if totpStep === 'idle'}
					{#if !profileReady}
						{@render profileNotLoaded()}
					{:else}
						<div class="totp-status-row">
							<div class="totp-status-info">
								<span class="totp-label">Status</span>
								{#if profile?.totp_enabled}
									<span class="totp-badge enabled">Enabled</span>
								{:else}
									<span class="totp-badge">Disabled</span>
								{/if}
							</div>
							{#if profile?.totp_enabled}
								{#if showDisableConfirm}
									<div class="disable-confirm">
										{#if hasNoPassword}
											<p class="section-desc">This account has no password. Enter a code from your authenticator app, or one of your recovery codes, to disable 2FA.</p>
											{@render passkeysGoToo()}
											<div class="field">
												<input
													type="text"
													placeholder="123456 or a recovery code"
													bind:value={disablePassword}
													disabled={totpSaving}
													autocomplete="one-time-code"
													aria-label="Authenticator code or recovery code"
												/>
											</div>
										{:else}
											<p class="section-desc">{disableCodeFrom === 'none' ? 'Enter your password to disable 2FA.' : 'Enter your password and a code to disable 2FA.'}</p>
											{@render passkeysGoToo()}
											<div class="field">
												<input aria-label="Current password"
													type="password"
													placeholder="Current password"
													bind:this={disablePasswordInput}
													bind:value={disablePassword}
													disabled={totpSaving}
													autocomplete="current-password"
												/>
											</div>
											{#if disableCodeFrom === 'none'}
												<p class="section-desc below-field">This server sends no email, so your password is enough.</p>
											{:else}
												{#if disableCodeFrom === 'email'}
													<p class="section-desc below-field" id="disable-code-sent">We emailed a code to {profile?.email}. It works for 10 minutes.</p>
												{/if}
												<div class="field">
													<input
														type="text"
														placeholder={disableCodeFrom === 'email' ? 'Code from the email' : '123456 or a recovery code'}
														bind:this={disableCodeInput}
														bind:value={disableCode}
														disabled={totpSaving}
														autocomplete="one-time-code"
														aria-label={disableCodeFrom === 'email' ? 'Code from the email' : 'Authenticator code or recovery code'}
														aria-describedby={disableCodeFrom === 'email' ? 'disable-code-sent' : undefined}
													/>
												</div>
											{/if}
											<div class="btn-row wrap">
												{#if disableCodeFrom !== 'none'}
													<Button variant="ghost" onclick={sendDisableCode} disabled={totpSaving || disableCodeSending}>
														{disableCodeSending ? 'Sending…' : disableCodeFrom === 'email' ? 'Send a new code' : 'I lost my codes'}
													</Button>
												{/if}
												{#if disableCodeFrom !== 'authenticator'}
													<Button variant="ghost" onclick={useAuthenticator} disabled={totpSaving || disableCodeSending}>
														Use my authenticator instead
													</Button>
												{/if}
											</div>
										{/if}
										{#if totpError}
											<p class="error" role="alert">{totpError}</p>
										{/if}
										<div class="btn-row wrap">
											<Button variant="danger" onclick={disableTOTP} disabled={totpSaving || disableCodeSending}>
												{totpSaving ? 'Disabling...' : 'Confirm Disable'}
											</Button>
											{#if canDisableWithPasskey}
												<Button variant="secondary" bind:element={disableWithPasskeyButton} onclick={disableWithPasskey} disabled={totpSaving || disableCodeSending || passkeyWaiting}>
													{passkeyWaiting ? 'Waiting for your passkey…' : 'Use your passkey'}
												</Button>
											{/if}
											<Button variant="secondary" onclick={cancelDisable} disabled={totpSaving || disableCodeSending}>
												Cancel
											</Button>
										</div>
									</div>
								{:else}
									<div class="btn-row">
										<Button variant="danger" onclick={() => { showDisableConfirm = true; totpError = ''; totpMsg = ''; }}>
											Disable 2FA
										</Button>
									</div>
								{/if}
							{:else}
								<div class="btn-row">
									<Button variant="primary" onclick={startTOTPSetup} disabled={totpSaving}>
										{totpSaving ? 'Setting up...' : 'Enable 2FA'}
									</Button>
								</div>
							{/if}
						</div>
					{/if}
					{#if totpMsg}
						<p class="success">{totpMsg}</p>
					{/if}
					{#if totpError && !showDisableConfirm}
						<p class="error">{totpError}</p>
					{/if}
					{#if profileReady && profile?.totp_enabled && authStore.authenticated}
						{#key authStore.identityEpoch}
							<PasskeyList bind:list={passkeys} onsigninagain={() => signInAgain('/settings/account#two-factor-authentication')} />
						{/key}
					{/if}

				{:else if totpStep === 'setup'}
					<p class="section-desc">Scan this QR code with your authenticator app (Google Authenticator, Authy, 1Password, etc.)</p>
					<div class="qr-container">
						<canvas id="qr-canvas"></canvas>
					</div>
					{#if totpSetup}
						<div class="manual-entry">
							<p class="section-desc">Or enter this code manually:</p>
							<code class="secret-code">{totpSetup.secret}</code>
						</div>
					{/if}
					<div class="field">
						<label for="totp-verify">Verification code</label>
						<input
							id="totp-verify"
							type="text"
							placeholder="Enter 6-digit code"
							bind:value={totpCode}
							disabled={totpSaving}
							autocomplete="one-time-code"
							inputmode="numeric"
							maxlength="6"
							onkeydown={(e) => { if (e.key === 'Enter') verifyTOTP(); }}
						/>
					</div>
					{#if totpError}
						<p class="error">{totpError}</p>
					{/if}
					<div class="btn-row">
						<Button variant="primary" onclick={verifyTOTP} disabled={totpSaving || !totpCode.trim()}>
							{totpSaving ? 'Verifying...' : 'Verify & Enable'}
						</Button>
						<Button variant="secondary" onclick={cancelSetup} disabled={totpSaving}>Cancel</Button>
					</div>

				{:else if totpStep === 'recovery'}
					<div class="recovery-section">
						<p class="section-desc"><strong>Save your recovery codes.</strong> Each code can only be used once. Store them in a safe place — you will not see them again.</p>
						<div class="recovery-codes">
							{#each recoveryCodes as code, i (i)}
								<code class="recovery-code">{code}</code>
							{/each}
						</div>
						<div class="btn-row">
							<Button variant="secondary" onclick={copyRecoveryCodes}>Copy</Button>
							<Button variant="secondary" onclick={downloadRecoveryCodes}>Download</Button>
						</div>
						{#if totpMsg}
							<p class="success">{totpMsg}</p>
						{/if}
						<div class="btn-row">
							<Button variant="primary" onclick={finishSetup}>Done</Button>
						</div>
					</div>
				{/if}
			</div>
		</section>

		<!-- Linked Accounts (cloud mode only) -->
		{#if authStore.cloudMode}
			<section class="card" id="linked-accounts">
				<h2 class="card-title">Linked Accounts</h2>
				<div class="card-body">
					<p class="section-desc">Link OAuth providers for single sign-on. You can sign in with any linked provider.</p>
					{#if !profileReady}
						{@render profileNotLoaded()}
					{:else}
						{#each linkProviders as p (p.id)}
							{@const linked = profile?.oauth_providers?.includes(p.id) ?? false}
							<!-- Apple (and any non-web-linkable provider) only appears
							     once linked — there's no web flow to link it, so an
							     unlinked row with no action would just be noise. -->
							{#if p.webLinkable || linked}
								<div class="provider-row">
									<div class="provider-info">
										<span class="provider-name">{p.name}</span>
										{#if linked}
											<span class="provider-badge linked">Linked</span>
										{:else}
											<span class="provider-badge">Not linked</span>
										{/if}
									</div>
									{#if linked}
										<Button variant="danger" size="sm" onclick={() => unlinkProvider(p.id)}>Unlink</Button>
									{:else if p.id === 'claude'}
										<ClaudeButton href="/auth/claude/link" label="Link your Claude account" />
									{:else}
										<a href="/auth/{p.id}/link" data-sveltekit-reload class="primary-btn small">Link {p.name}</a>
									{/if}
								</div>
							{/if}
						{/each}
					{/if}
					{#if providerMsg}<p class="success" role="status" aria-live="polite">{providerMsg}</p>{/if}
					{#if providerError}<p class="error" role="alert" aria-live="assertive">{providerError}</p>{/if}
				</div>
			</section>
		{/if}

		<!-- Plan (cloud mode only) — TASK-800 -->
		{#if authStore.cloudMode}
			<section class="card" id="plan">
				<h2 class="card-title">Plan</h2>
				<div class="card-body">
					<div class="plan-row">
						<div class="plan-info">
							<span class="plan-name">
								{authStore.user?.plan === 'pro' ? 'Pro' : 'Free'}
							</span>
							<span class="plan-badge" class:pro={authStore.user?.plan === 'pro'} class:free={authStore.user?.plan !== 'pro'}>
								{authStore.user?.plan === 'pro' ? 'Active' : 'Current'}
							</span>
						</div>
						<p class="plan-desc">
							{#if authStore.user?.plan === 'pro'}
								You have full access to all Pad features.
							{:else}
								The free plan includes basic workspace management with limited features.
							{/if}
						</p>
					</div>
					<!-- In the mobile apps the card keeps the plan name and description
					     only: no upgrade, plans or billing link (PLAN-3291 DR-3). -->
					{#if authStore.commerceAllowed}
						{#if authStore.user?.plan !== 'pro'}
							<a href="/settings/billing" class="primary-btn">
								{authStore.billingAvailable ? 'Upgrade to Pro' : 'View Plans'}
							</a>
						{:else}
							<a href="/settings/billing" class="secondary-btn">Manage Billing</a>
						{/if}
					{/if}
				</div>
			</section>
		{/if}

		<!-- API Tokens -->
		<!-- #api-tokens is the connect modal's link target (PLAN-2310 DR-8). -->
		<section class="card" id="api-tokens">
			<h2 class="card-title">API Tokens</h2>
			<div class="card-body">
				{#if createdToken}
					<div class="token-created">
						<p class="token-warning">Copy this token now. It will not be shown again.</p>
						{#if rotatedFrom}
							<p class="token-rotated-note">The new key for “{rotatedFrom}”. The old key no longer works.</p>
						{/if}
						<div class="token-value-row">
							<code class="token-value">{createdToken.token}</code>
							<Button variant="secondary" size="sm" onclick={copyCreatedToken}>
								{tokenCopied ? 'Copied' : 'Copy'}
							</Button>
						</div>
					</div>
				{/if}

				{#if tokenStepUp?.retry === 'create'}
					<StepUpPrompt factor={tokenStepUp.status.factor} unavailableReason={tokenStepUp.status.unavailable_reason} passkey={tokenStepUp.status.passkey} onverified={tokenIdentityVerified} formId="token-create-step-up" bind:busy={tokenStepUpBusy} bind:canVerify={tokenStepUpCanVerify} description="Verify your identity to create this key. Verification lasts 10 minutes in this session." />
					<div class="modal-actions">
						<Button variant="secondary" onclick={cancelTokenStepUp} disabled={tokenStepUpBusy}>Cancel</Button>
						{#if tokenStepUp.status.factor !== 'unavailable'}
							<Button variant="primary" type="submit" form="token-create-step-up" disabled={!tokenStepUpCanVerify}>{tokenStepUpBusy ? 'Verifying…' : 'Verify'}</Button>
						{/if}
					</div>
				{/if}
				<div class="token-create-row">
					<input aria-label="Token name"
						type="text"
						placeholder="Token name"
						bind:value={newTokenName}
						disabled={tokenCreating || tokenStepUp?.retry === 'create'}
					/>
					<Button variant="primary" onclick={() => createToken()} disabled={tokenCreating || tokensLoading || !!tokenStepUp || !newTokenName.trim()}>
						{tokenCreating ? 'Creating...' : 'Create'}
					</Button>
				</div>
				<fieldset class="token-access" disabled={tokenCreating || tokenStepUp?.retry === 'create'}>
					<legend>Access</legend>
					<label class="token-access-option">
						<input type="radio" name="token-access" value="write" bind:group={newTokenAccess} />
						<span>
							<span class="token-access-label">Read and write</span>
							<span class="token-access-hint">Everything your role in each workspace allows.</span>
						</span>
					</label>
					<label class="token-access-option">
						<input type="radio" name="token-access" value="read" bind:group={newTokenAccess} />
						<span>
							<span class="token-access-label">Read only</span>
							<span class="token-access-hint">Can view items and run playbooks. Any change is refused.</span>
						</span>
					</label>
				</fieldset>

				{#if tokenError}
					<p class="error">{tokenError}</p>
				{/if}

				{#if !tokensLoaded}
					<!-- No Retry while a key is being made: the list answer could miss the new key. -->
					{@render notLoaded('Couldn’t load your API tokens.', tokensFailed, tokensLoading, loadTokens, tokenCreating || tokenStepUp?.retry === 'create')}
				{:else if tokens.length > 0}
					<div class="token-list">
						{#each tokens as token (token.id)}
							{@const access = describeTokenScopes(token.scopes)}
							<div class="token-row">
								<div class="token-info">
									<span class="token-name">{token.name}</span>
									<span class="token-access-badge" class:none={access.level === 'none'} title={`Stored scopes: ${token.scopes || '(empty)'}`} data-testid="token-access">
										{access.label}{#if access.legacy}<span class="token-access-note"> (older key, unrestricted)</span>{/if}{#if access.level === 'none'}<span class="token-access-note"> (its access can't be read, so every request is refused; delete it and make a new one)</span>{:else if access.unknown.length > 0}<span class="token-access-note"> (ignores: {access.unknown.map((u) => u || '(empty)').join(', ')})</span>{/if}
									</span>
									<span class="token-meta">
										{token.prefix}... &middot; Created {formatDate(token.created_at)}
										{#if token.expires_at}
											&middot; Expires {formatDate(token.expires_at)}
										{/if}
									</span>
								</div>
								<div class="token-row-actions">
									<Button variant="secondary" size="sm" onclick={() => { tokenToEdit = token; }}>Edit access</Button>
									<Button variant="secondary" size="sm" onclick={() => askRotateToken(token)}>Rotate</Button>
									<Button variant="danger" size="sm" onclick={() => askDeleteToken(token)}>Delete</Button>
								</div>
							</div>
						{/each}
					</div>
				{:else}
					<p class="empty-text">No API tokens yet.</p>
				{/if}
			</div>
		</section>

		<section class="card" id="security-log">
			<h2 class="card-title">Security log</h2>
			<div class="card-body">
				{#if authStore.authenticated}
					{#key authStore.identityEpoch}
						<SecurityLogSettings />
					{/key}
				{/if}
			</div>
		</section>

		<section class="card" id="your-data">
			<h2 class="card-title">Your data</h2>
			<div class="card-body">
				<div class="data-row">
					<div class="data-info">
						<span class="data-heading">Export my data</span>
						<p class="data-desc">
							Download a JSON copy of your account data. Your data stays in Pad.
						</p>
					</div>
					<Button variant="secondary" onclick={() => exportData('card')} disabled={exportSaving}>
						{exportSaving ? 'Exporting...' : 'Export my data'}
					</Button>
				</div>
				{#if exportMsg && !exportResultInNudge}
					<p class="success" role="status" aria-live="polite">{exportMsg}</p>
				{/if}
				{#if exportError && !exportResultInNudge}
					<p class="error" role="alert" aria-live="assertive">{exportError}</p>
				{/if}
			</div>
		</section>

		<section class="card danger-card" id="danger-zone">
			<h2 class="card-title danger-title">Danger Zone</h2>
			<div class="card-body">
				<!-- Delete my account (TASK-1962) -->
				<div class="danger-row">
					<div class="danger-info">
						<span class="danger-heading">Delete my account</span>
						<p class="danger-desc">
							Permanently delete your account and everything you own. This cannot be undone.
						</p>
					</div>
					{#if !showDeleteConfirm}
						<Button variant="danger" onclick={revealDeleteConfirm}>Delete my account</Button>
					{/if}
				</div>

				{#if showDeleteConfirm}
					<div class="disable-confirm">
						<ul id="delete-warnings" class="delete-warnings">
							<li>This is <strong>permanent and irreversible</strong>.</li>
							<li>
								It cancels any active paid subscription immediately, with no refund unless the
								law or our Data Processing Agreement requires one.
							</li>
							<li>
								Any workspaces you own that are shared with others are
								<strong>deleted</strong>, and every member loses access. There is no
								ownership transfer.
							</li>
						</ul>
						<p class="section-desc">
							Want a copy first? Use the
							<button type="button" class="inline-export-link" onclick={() => exportData('nudge')} disabled={exportSaving || deleteSaving}>
								{exportSaving ? 'exporting your data…' : 'Export my data'}
							</button>
							button above before you delete.
						</p>
						{#if exportMsg && exportResultInNudge}
							<p class="success" role="status" aria-live="polite">{exportMsg}</p>
						{/if}
						{#if exportError && exportResultInNudge}
							<p class="error" role="alert" aria-live="assertive">{exportError}</p>
						{/if}

						{#if usePasswordBranch}
							<div class="field">
								<label for="delete-password">Enter your password to confirm</label>
								<input
									id="delete-password"
									type="password"
									bind:value={deletePassword}
									disabled={deleteSaving}
									autocomplete="current-password"
									aria-describedby="delete-warnings"
									onkeydown={deleteKeydown}
									use:autofocus
								/>
							</div>
						{:else}
							<div class="field">
								<label for="delete-confirm">
									Type your email ({profile?.email ?? ''}) or the word <strong>DELETE</strong> to confirm
								</label>
								<input
									id="delete-confirm"
									type="text"
									placeholder="DELETE"
									bind:value={deleteConfirmText}
									disabled={deleteSaving}
									autocomplete="off"
									aria-describedby="delete-warnings"
									onkeydown={deleteKeydown}
									use:autofocus
								/>
							</div>
						{/if}

						{#if profile?.totp_enabled}
							<div class="field">
								<label for="delete-totp">2FA code</label>
								<input
									id="delete-totp"
									type="text"
									placeholder="6-digit code"
									bind:value={deleteTotpCode}
									disabled={deleteSaving}
									autocomplete="one-time-code"
									inputmode="numeric"
									maxlength="6"
									aria-describedby="delete-warnings"
									onkeydown={deleteKeydown}
								/>
							</div>
						{/if}

						{#if deleteError}
							<p class="error" role="alert" aria-live="assertive">{deleteError}</p>
						{/if}
						{#if deleteNeedsReauth}
							<div class="btn-row">
								<Button variant="secondary" onclick={signInAgainToDelete}>Sign in again</Button>
							</div>
						{/if}

						<div class="btn-row">
							<Button variant="danger" onclick={deleteAccount} disabled={deleteSaving}>
								{deleteSaving ? 'Deleting...' : 'Permanently delete my account'}
							</Button>
							<Button variant="secondary" onclick={cancelDelete} disabled={deleteSaving}>Cancel</Button>
						</div>
					</div>
				{/if}
			</div>
		</section>
	{/if}
</div>

<nav class="on-this-page" aria-label="On this page">
	<h2>On this page</h2>
	{#each sections as section (section.id)}
		<a href={'#' + section.id} class:danger={section.id === 'danger-zone'}>{section.label}</a>
	{/each}
</nav>
</div>

<EditTokenAccessDialog {mobile} token={tokenToEdit} onclose={() => { tokenToEdit = null; }} onupdated={(updated) => { tokens = tokens.map((t) => t.id === updated.id ? updated : t); }} />

<Modal
	open={!!tokenToDelete}
	onclose={closeDeleteToken}
	labelledby="delete-token-title"
	maxWidth="420px"
	placement="center"
	--modal-bg="var(--bg-primary)"
	--modal-radius="var(--radius)"
	--modal-shadow="0 20px 60px rgba(0, 0, 0, 0.3)"
>
	{#if tokenToDelete}
		<div class="delete-token-modal">
			<h3 id="delete-token-title" class="modal-title">Delete the token “{tokenToDelete.name}”?</h3>
			<p class="modal-body">
				Anything using it (an agent, a script, an MCP connection) loses access immediately. This can&rsquo;t be undone.
			</p>
			{#if tokenDeleteError}
				<p class="modal-error" role="alert">{tokenDeleteError}</p>
			{/if}
			<div class="modal-actions">
				<Button variant="secondary" onclick={closeDeleteToken} disabled={tokenDeleting}>Cancel</Button>
				<Button variant="danger" onclick={deleteToken} disabled={tokenDeleting}>
					{tokenDeleting ? 'Deleting…' : 'Delete token'}
				</Button>
			</div>
		</div>
	{/if}
</Modal>

<Modal
	open={!!tokenToRotate}
	onclose={closeRotateToken}
	labelledby="rotate-token-title"
	maxWidth="420px"
	placement="center"
	--modal-bg="var(--bg-primary)"
	--modal-radius="var(--radius)"
	--modal-shadow="0 20px 60px rgba(0, 0, 0, 0.3)"
>
	{#if tokenToRotate && tokenStepUp?.retry === 'rotate'}
		<div class="delete-token-modal">
			<h3 id="rotate-token-title" class="modal-title">Rotate the token “{tokenToRotate.name}”?</h3>
			<StepUpPrompt factor={tokenStepUp.status.factor} unavailableReason={tokenStepUp.status.unavailable_reason} passkey={tokenStepUp.status.passkey} onverified={tokenIdentityVerified} formId="token-rotate-step-up" bind:busy={tokenStepUpBusy} bind:canVerify={tokenStepUpCanVerify} description="Verify your identity to rotate this key. Verification lasts 10 minutes in this session." />
			<div class="modal-actions">
				<Button variant="secondary" onclick={closeRotateToken} disabled={tokenStepUpBusy}>Cancel</Button>
				{#if tokenStepUp.status.factor !== 'unavailable'}
					<Button variant="primary" type="submit" form="token-rotate-step-up" disabled={!tokenStepUpCanVerify}>{tokenStepUpBusy ? 'Verifying…' : 'Verify'}</Button>
				{/if}
			</div>
		</div>
	{:else if tokenToRotate}
		<div class="delete-token-modal">
			<h3 id="rotate-token-title" class="modal-title">Rotate the token “{tokenToRotate.name}”?</h3>
			<p class="modal-body">
				It keeps its name, scopes and workspace and gets a new key. The current key stops working immediately, so update every agent, script or MCP connection that uses it.
			</p>
			<p class="modal-body">Access stays {describeTokenScopes(tokenToRotate.scopes).label}.</p>
			{#if tokenRotateError}
				<p class="modal-error" role="alert">{tokenRotateError}</p>
			{/if}
			<div class="modal-actions">
				<Button variant="secondary" onclick={closeRotateToken} disabled={tokenRotating}>Cancel</Button>
				<Button variant="primary" onclick={() => rotateToken()} disabled={tokenRotating}>
					{tokenRotating ? 'Rotating…' : 'Rotate token'}
				</Button>
			</div>
		</div>
	{/if}
</Modal>

<style>
	.account-layout { display: grid; grid-template-columns: minmax(0, 1fr) 190px; gap: var(--space-8); align-items: start; }
	.on-this-page { position: sticky; top: var(--space-6); display: flex; flex-direction: column; gap: var(--space-3); border-left: 1px solid var(--border); padding-left: var(--space-3); }
	.on-this-page h2 { color: var(--text-muted); font-size: 0.65rem; text-transform: uppercase; letter-spacing: 0.04em; }
	.on-this-page a { color: var(--text-secondary); font-size: 0.8rem; text-decoration: none; }
	.on-this-page a:hover { color: var(--accent-primary); }
	.on-this-page a.danger { color: var(--accent-red); }
	.card { scroll-margin-top: var(--space-6); }
	@media (max-width: 768px) { .account-layout { display: block; } .on-this-page { display: none; } }

	.settings-page {
		display: flex;
		flex-direction: column;
		gap: var(--space-6);
		min-width: 0;
	}



	.loading {
		color: var(--text-muted);
		padding: var(--space-10) 0;
		text-align: center;
	}

	.card {
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-radius: var(--radius-lg);
		overflow: hidden;
	}

	.card-title {
		font-size: 0.95rem;
		font-weight: 600;
		color: var(--text-primary);
		padding: var(--space-4) var(--space-5);
		border-bottom: 1px solid var(--border);
	}

	.card-body {
		padding: var(--space-5);
		display: flex;
		flex-direction: column;
		gap: var(--space-4);
	}

	.field {
		display: flex;
		flex-direction: column;
		gap: var(--space-1);
	}

	label {
		font-size: 0.8rem;
		font-weight: 500;
		color: var(--text-muted);
	}

	input {
		padding: var(--space-2) var(--space-3);
		background: var(--bg-tertiary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		color: var(--text-primary);
		font-size: 0.9rem;
		font-family: var(--font-ui);
		outline: none;
		transition: border-color 0.15s;
	}

	input:focus {
		border-color: var(--accent-blue);
	}

	input:disabled {
		opacity: 0.6;
	}

	input[readonly] {
		color: var(--text-muted);
		cursor: not-allowed;
	}

	.recovery-cmd {
		margin: 0 0 var(--space-3);
		padding: var(--space-2) var(--space-3);
		background: var(--bg-secondary);
		border-radius: var(--radius-sm);
		font-size: 0.85em;
		overflow-x: auto;
	}

	.error {
		color: var(--accent-red);
		font-size: 0.85rem;
	}

	.success {
		color: var(--accent-green);
		font-size: 0.85rem;
	}

	/* Plan section (TASK-800) */
	.plan-row {
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
	}

	.plan-info {
		display: flex;
		align-items: center;
		gap: var(--space-3);
	}

	.plan-name {
		font-size: 1rem;
		font-weight: 700;
		color: var(--text-primary);
	}

	.plan-badge {
		padding: 2px var(--space-2);
		border-radius: var(--radius-sm);
		font-size: 0.75rem;
		font-weight: 500;
	}

	.plan-badge.pro {
		background: color-mix(in srgb, var(--accent-green) 15%, transparent);
		color: var(--accent-green);
	}

	.plan-badge.free {
		background: color-mix(in srgb, var(--accent-gray, #6b7280) 15%, transparent);
		color: var(--text-secondary);
	}

	.plan-desc {
		color: var(--text-secondary);
		font-size: 0.85rem;
		line-height: 1.4;
	}

	.chat-toggle {
		display: flex;
		align-items: center;
		gap: 0.5rem;
	}

	.touch-choice {
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
	}

	.primary-btn {
		align-self: flex-start;
		padding: var(--space-2) var(--space-4);
		background: var(--accent-blue);
		color: #fff;
		border: none;
		border-radius: var(--radius);
		font-size: 0.85rem;
		font-weight: 500;
		font-family: var(--font-ui);
		cursor: pointer;
		transition: opacity 0.15s;
	}

	.primary-btn:hover:not(:disabled) {
		opacity: 0.9;
	}

	.primary-btn:disabled {
		opacity: 0.6;
		cursor: not-allowed;
	}

	.token-created {
		padding: var(--space-3) var(--space-4);
		background: color-mix(in srgb, var(--accent-green) 10%, var(--bg-tertiary));
		border: 1px solid color-mix(in srgb, var(--accent-green) 30%, transparent);
		border-radius: var(--radius);
	}

	.token-warning {
		font-size: 0.8rem;
		font-weight: 500;
		color: var(--accent-green);
		margin-bottom: var(--space-2);
	}

	.token-row-actions {
		display: flex;
		gap: var(--space-2);
		flex-shrink: 0;
	}
	.token-rotated-note {
		margin: 0 0 var(--space-2);
		font-size: 0.8rem;
		color: var(--text-secondary);
	}
	.token-value-row {
		display: flex;
		align-items: flex-start;
		gap: var(--space-2);
	}
	.token-value {
		display: block;
		flex: 1;
		min-width: 0;
		font-family: var(--font-mono);
		font-size: 0.8rem;
		color: var(--text-primary);
		word-break: break-all;
		/* One click selects the whole token (TASK-2193). */
		user-select: all;
	}

	/* Token delete confirm (TASK-2193), the connected-apps revoke modal's look. */
	.delete-token-modal {
		padding: var(--space-5);
		display: flex;
		flex-direction: column;
		gap: var(--space-3);
	}
	.modal-title {
		margin: 0;
		font-size: 1rem;
		font-weight: 600;
		color: var(--text-primary);
		overflow-wrap: anywhere;
	}
	.modal-body {
		margin: 0;
		font-size: 0.9rem;
		color: var(--text-secondary);
	}
	.modal-error {
		margin: 0;
		font-size: 0.85rem;
		color: var(--accent-red);
		padding: var(--space-2) var(--space-3);
		background: rgba(239, 68, 68, 0.08);
		border: 1px solid rgba(239, 68, 68, 0.3);
		border-radius: var(--radius);
	}
	.modal-actions {
		display: flex;
		justify-content: flex-end;
		gap: var(--space-2);
		margin-top: var(--space-2);
	}

	/* Time zone input and its Save share a row (input grows, Save keeps its
	   natural width and stretches to the input height); on a narrow screen
	   Save wraps under the input at its natural width. */
	.timezone-row {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-2);
	}

	.timezone-row input {
		flex: 1 1 12rem;
		min-width: 0;
	}

	/* Keeps the ghost helper action at its natural width, start-aligned,
	   instead of stretching across the column-flex .field. The negative
	   margin matches the sm Button's horizontal padding, so its label lines
	   up with the field's left edge and the hover fill sits in the gutter. */
	.timezone-helper {
		display: flex;
		margin-left: -10px;
	}

	.token-create-row {
		display: flex;
		gap: var(--space-2);
	}

	.token-create-row input {
		flex: 1;
	}

	.token-list {
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
	}

	.token-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-3);
		padding: var(--space-3) var(--space-4);
		background: var(--bg-tertiary);
		border-radius: var(--radius);
	}

	.token-info {
		display: flex;
		flex-direction: column;
		gap: 2px;
		flex: 1 1 auto;
		min-width: 0;
	}

	.token-name {
		font-weight: 500;
		font-size: 0.85rem;
		color: var(--text-primary);
		overflow-wrap: anywhere;
	}

	/* Below 640px the three row buttons leave the info column too narrow,
	   so they move to their own line under it and may wrap. */
	@media (max-width: 640px) {
		.token-row {
			flex-direction: column;
			align-items: stretch;
		}
		.token-row-actions {
			flex-wrap: wrap;
			justify-content: flex-start;
		}
	}

	.token-meta {
		font-size: 0.75rem;
		color: var(--text-muted);
	}

	.token-access {
		display: flex;
		flex-direction: column;
		gap: var(--space-1);
		margin: var(--space-2) 0 0;
		padding: 0;
		border: 0;
	}

	.token-access legend {
		font-size: 0.8rem;
		font-weight: 500;
		color: var(--text-secondary);
		margin-bottom: var(--space-1);
	}

	.token-access-option {
		display: flex;
		align-items: flex-start;
		gap: var(--space-2);
		font-size: 0.85rem;
		cursor: pointer;
	}

	.token-access-option input {
		margin-top: 3px;
	}

	.token-access-label {
		display: block;
		color: var(--text-primary);
	}

	.token-access-hint {
		display: block;
		font-size: 0.75rem;
		color: var(--text-muted);
	}

	.token-access-badge {
		font-size: 0.75rem;
		color: var(--text-secondary);
	}

	.token-access-badge.none {
		color: var(--accent-red);
	}

	.token-access-note {
		color: var(--text-muted);
		overflow-wrap: anywhere;
	}

	.token-access-badge.none .token-access-note {
		color: inherit;
	}

	.empty-text {
		color: var(--text-muted);
		font-size: 0.85rem;
	}

	.provider-row {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-3);
		align-items: center;
		justify-content: space-between;
		padding: var(--space-3) var(--space-4);
		background: var(--bg-tertiary);
		border-radius: var(--radius);
	}

	.provider-info {
		display: flex;
		align-items: center;
		gap: var(--space-3);
	}

	.provider-name {
		font-weight: 500;
		font-size: 0.9rem;
		color: var(--text-primary);
	}

	.provider-badge {
		padding: 2px var(--space-2);
		border-radius: var(--radius-sm);
		font-size: 0.75rem;
		font-weight: 500;
		background: color-mix(in srgb, var(--accent-gray, #888) 15%, transparent);
		color: var(--text-muted);
	}

	.provider-badge.linked {
		background: color-mix(in srgb, var(--accent-green) 15%, transparent);
		color: var(--accent-green);
	}

	.section-desc {
		font-size: 0.8rem;
		color: var(--text-muted);
		margin-top: calc(-1 * var(--space-2));
	}

	.section-desc.below-field {
		margin-top: 0;
	}

	.primary-btn.small {
		padding: var(--space-1) var(--space-3);
		font-size: 0.8rem;
		text-decoration: none;
	}

	.totp-status-row {
		display: flex;
		flex-direction: column;
		gap: var(--space-4);
	}

	.totp-status-info {
		display: flex;
		align-items: center;
		gap: var(--space-3);
	}

	.totp-label {
		font-size: 0.85rem;
		color: var(--text-muted);
	}

	.totp-badge {
		padding: 2px var(--space-2);
		border-radius: var(--radius-sm);
		font-size: 0.75rem;
		font-weight: 500;
		background: color-mix(in srgb, var(--accent-gray, #888) 15%, transparent);
		color: var(--text-muted);
	}

	.totp-badge.enabled {
		background: color-mix(in srgb, var(--accent-green) 15%, transparent);
		color: var(--accent-green);
	}

	.qr-container {
		display: flex;
		justify-content: center;
		padding: var(--space-4) 0;
	}

	.qr-container canvas {
		border-radius: var(--radius);
	}

	.manual-entry {
		text-align: center;
	}

	.secret-code {
		display: inline-block;
		font-family: var(--font-mono);
		font-size: 0.85rem;
		color: var(--text-primary);
		background: var(--bg-tertiary);
		padding: var(--space-2) var(--space-3);
		border-radius: var(--radius);
		letter-spacing: 0.05em;
		word-break: break-all;
		user-select: all;
	}

	.recovery-section {
		display: flex;
		flex-direction: column;
		gap: var(--space-4);
	}

	.recovery-codes {
		display: grid;
		grid-template-columns: 1fr 1fr;
		gap: var(--space-2);
	}

	.recovery-code {
		font-family: var(--font-mono);
		font-size: 0.85rem;
		color: var(--text-primary);
		background: var(--bg-tertiary);
		padding: var(--space-2) var(--space-3);
		border-radius: var(--radius-sm);
		text-align: center;
	}

	.btn-row {
		display: flex;
		gap: var(--space-2);
	}

	.btn-row.wrap {
		flex-wrap: wrap;
	}

	.secondary-btn {
		padding: var(--space-2) var(--space-4);
		background: var(--bg-tertiary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		color: var(--text-primary);
		font-size: 0.85rem;
		font-weight: 500;
		font-family: var(--font-ui);
		cursor: pointer;
		transition: background 0.15s;
	}

	.secondary-btn:hover:not(:disabled) {
		background: var(--bg-hover);
	}

	.disable-confirm {
		display: flex;
		flex-direction: column;
		gap: var(--space-3);
	}

	/* Danger Zone (TASK-1961) — red header/border per the danger palette */
	.danger-card {
		border-color: color-mix(in srgb, var(--accent-red) 40%, var(--border));
	}

	.danger-title {
		color: var(--accent-red);
		border-bottom-color: color-mix(in srgb, var(--accent-red) 40%, var(--border));
	}

	.data-row,
	.danger-row {
		display: flex;
		align-items: flex-start;
		justify-content: space-between;
		gap: var(--space-4);
		flex-wrap: wrap;
	}

	.data-info,
	.danger-info {
		display: flex;
		flex-direction: column;
		gap: var(--space-1);
	}

	.data-heading,
	.danger-heading {
		font-size: 0.9rem;
		font-weight: 600;
		color: var(--text-primary);
	}

	.data-desc,
	.danger-desc {
		font-size: 0.85rem;
		color: var(--text-muted);
	}

	.delete-warnings {
		margin: 0;
		padding-left: var(--space-5);
		display: flex;
		flex-direction: column;
		gap: var(--space-1);
		font-size: 0.85rem;
		color: var(--text-secondary);
		line-height: 1.4;
	}

	.delete-warnings strong {
		color: var(--accent-red);
	}

	/* Inline "Export my data" link inside the delete confirm nudge (TASK-1962) */
	.inline-export-link {
		background: none;
		border: none;
		padding: 0;
		font: inherit;
		color: var(--accent-blue);
		cursor: pointer;
		text-decoration: underline;
	}

	.inline-export-link:disabled {
		opacity: 0.6;
		cursor: not-allowed;
	}
</style>
