import { api } from '#lib/api/client.ts';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { browserOnPlatform } from '#lib/settings/securityLogLabels.ts';
import type { Passkey, PasskeyList } from '#lib/types/index.ts';

/**
 * Whether this page can show a passkey prompt (TASK-5609). Without the three
 * JSON methods a browser counts as unsupported, and the apps' web views have
 * no passkeys of their own, so both keep to codes.
 */
export function passkeySupported(): boolean {
	return (
		typeof window !== 'undefined' &&
		window.isSecureContext &&
		typeof PublicKeyCredential !== 'undefined' &&
		typeof PublicKeyCredential.parseCreationOptionsFromJSON === 'function' &&
		typeof PublicKeyCredential.parseRequestOptionsFromJSON === 'function' &&
		typeof PublicKeyCredential.prototype.toJSON === 'function' &&
		!authStore.nativeShell
	);
}

/** Whether the account's passkeys work on this page: they belong to one address. */
export function passkeysWorkHere(list: PasskeyList | null): boolean {
	return !!list?.available && list.origin === location.origin && passkeySupported();
}

/** Shows the passkey prompt. Rejects when it is canceled, fails or is aborted. */
export async function getPasskey(
	options: PublicKeyCredentialRequestOptionsJSON,
	signal?: AbortSignal
): Promise<AuthenticationResponseJSON> {
	const publicKey = PublicKeyCredential.parseRequestOptionsFromJSON(options);
	const credential = (await navigator.credentials.get({ publicKey, signal })) as PublicKeyCredential | null;
	if (!credential) throw new Error('no passkey');
	return credential.toJSON() as AuthenticationResponseJSON;
}

/**
 * A passkey answer for an account door behind a session, or null when the
 * server has no passkey to ask for here.
 */
export async function proveWithPasskey(
	purpose: 'step_up' | 'totp_disable',
	signal?: AbortSignal
): Promise<AuthenticationResponseJSON | null> {
	const answer = await api.auth.passkeys.verifyOptions(purpose, signal);
	return answer.available ? getPasskey(answer.options, signal) : null;
}

/** Makes a passkey on this device and saves it to the account. */
export async function addPasskey(signal?: AbortSignal): Promise<Passkey> {
	const { options } = await api.auth.passkeys.options(signal);
	const publicKey = PublicKeyCredential.parseCreationOptionsFromJSON(options);
	const credential = (await navigator.credentials.create({ publicKey, signal })) as PublicKeyCredential | null;
	if (!credential) throw new Error('no passkey');
	// An empty name leaves the choice to the server.
	return api.auth.passkeys.add(credential.toJSON() as RegistrationResponseJSON, browserOnPlatform(navigator.userAgent));
}
