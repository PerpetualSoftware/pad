import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';

/**
 * TASK-5609: signing in with a passkey instead of a code. With a passkey
 * available the card leads with it, and the code form stays one click away.
 */
const signInOptions = vi.hoisted(() => vi.fn());
const verify2FAPasskey = vi.hoisted(() => vi.fn());
const navigate = vi.hoisted(() => vi.fn(async () => {}));

vi.mock('#lib/api/client.ts', () => ({
	api: {
		auth: {
			session: async () => ({ authenticated: false, cloud_mode: false }),
			login: async () => ({ requires_2fa: true, challenge_token: 'ch' }),
			verify2FA: vi.fn(),
			verify2FAPasskey: (...a: unknown[]) => verify2FAPasskey(...a),
			passkeys: { signInOptions: (...a: unknown[]) => signInOptions(...a) }
		}
	},
	PadApiError: class extends Error {
		code = '';
	}
}));
vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: { load: vi.fn(async () => {}), onIdentityChange: vi.fn(), nativeShell: false }
}));
vi.mock('#lib/stores/toast.svelte.ts', () => ({ toastStore: { show: vi.fn() } }));
vi.mock('#lib/auth/redirect.ts', async (orig) => ({
	...(await orig<typeof import('#lib/auth/redirect.ts')>()),
	navigateToRedirectTarget: navigate
}));

const { default: LoginPage } = await import('./login/+page.svelte');

const getCredential = vi.fn();

function supportPasskeys() {
	class FakePublicKeyCredential {
		static parseCreationOptionsFromJSON = (options: unknown) => options;
		static parseRequestOptionsFromJSON = (options: unknown) => options;
		toJSON() {
			return { id: 'cred' };
		}
	}
	vi.stubGlobal('PublicKeyCredential', FakePublicKeyCredential);
	vi.stubGlobal('isSecureContext', true);
	Object.defineProperty(navigator, 'credentials', { configurable: true, value: { get: getCredential } });
	return FakePublicKeyCredential;
}

async function signInWithPassword() {
	render(LoginPage);
	await fireEvent.input(screen.getByLabelText('Email'), { target: { value: 'dana@example.com' } });
	await fireEvent.input(screen.getByLabelText('Password'), { target: { value: 'pw-123456789' } });
	await fireEvent.click(screen.getByRole('button', { name: 'Sign in' }));
}

beforeEach(() => {
	vi.clearAllMocks();
	localStorage.clear();
	signInOptions.mockResolvedValue({ available: true, options: { challenge: 'c1' } });
	verify2FAPasskey.mockResolvedValue({ token: 't', user: { id: 'u' } });
});

afterEach(() => {
	vi.unstubAllGlobals();
	Reflect.deleteProperty(navigator, 'credentials');
});

describe('signing in with a passkey', () => {
	it('leads with the passkey when one is available, and signs in with it', async () => {
		const Credential = supportPasskeys();
		let approve: (value: unknown) => void = () => {};
		getCredential.mockReturnValueOnce(new Promise((resolve) => { approve = resolve; }));
		await signInWithPassword();

		expect(await screen.findByRole('button', { name: 'Waiting for your passkey…' })).toBeDisabled();
		expect(screen.queryByLabelText('Authentication code')).toBeNull();
		expect(getCredential).toHaveBeenCalledExactlyOnceWith({ publicKey: { challenge: 'c1' }, signal: expect.any(AbortSignal) });

		approve(new Credential());
		await waitFor(() => expect(navigate).toHaveBeenCalledOnce());
		expect(verify2FAPasskey).toHaveBeenCalledExactlyOnceWith('ch', { id: 'cred' }, undefined);
	});

	it('keeps the code form one click away after a canceled prompt', async () => {
		supportPasskeys();
		getCredential.mockRejectedValue(new DOMException('canceled', 'NotAllowedError'));
		await signInWithPassword();

		// The prompt that opened by itself closes without a message.
		const button = await screen.findByRole('button', { name: 'Use your passkey' });
		expect(screen.queryByRole('alert')).toBeNull();

		// One the person opened says so, and asked for new options first.
		await fireEvent.click(button);
		expect(await screen.findByRole('alert')).toHaveTextContent("That didn't work. Try again, or use a code.");
		expect(signInOptions).toHaveBeenCalledTimes(2);

		await fireEvent.click(screen.getByRole('button', { name: 'Use a code instead' }));
		await waitFor(() => expect(screen.getByLabelText('Authentication code')).toHaveFocus());
		expect(screen.getByRole('button', { name: 'Use your passkey' })).toBeInTheDocument();
	});

	it('shows the plain code form in a browser without passkeys', async () => {
		await signInWithPassword();
		await waitFor(() => expect(screen.getByLabelText('Authentication code')).toHaveFocus());
		expect(signInOptions).not.toHaveBeenCalled();
		expect(screen.queryByRole('button', { name: /passkey/ })).toBeNull();
	});
});
