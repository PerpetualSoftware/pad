import { beforeEach, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';

const state = vi.hoisted(() => ({ factor: 'password', active: null as string | null, lapse: false, reauth: false, setupStepUp: false, retryFails: false }));
vi.mock('#lib/api/client.ts', () => {
	class PadApiError extends Error {
		code: string;
		constructor(error: { code: string; message: string }) { super(error.message); this.code = error.code; }
	}
	return { PadApiError, isPlanLimitError: () => false, api: {
		calendarFeeds: { list: vi.fn(async () => []) }, workspaces: { list: vi.fn(async () => []) },
		auth: {
			me: vi.fn(async () => ({ id: 'u1', name: 'Pat', email: 'pat@example.com', username: 'pat', password_set: true, totp_enabled: false })),
			tokens: { list: vi.fn(async () => []) },
			stepUp: {
				status: vi.fn(async () => ({ factor: state.factor, active_until: state.active })),
				sendEmailCode: vi.fn(async () => ({ sent: true })),
				verify: vi.fn(async () => ({ active_until: new Date(Date.now() + 600000).toISOString() }))
			},
			totp: {
				setup: vi.fn(async () => {
					if (state.reauth) throw new PadApiError({code: 'reauth_required', message: 'Sign in again, then turn on two-factor authentication within 10 minutes'});
					if (state.setupStepUp) { state.setupStepUp = false; throw new PadApiError({code: 'step_up_required', message: 'Verify your identity before turning on two-factor authentication'}); }
					return { secret: 'pending-secret', url: 'otpauth://test' };
				}),
				verify: vi.fn(async () => {
					if (state.lapse) { state.lapse = false; throw new PadApiError({code: 'step_up_required', message: 'Verify your identity'}); }
					if (state.retryFails) throw new PadApiError({code: 'invalid_code', message: 'Invalid TOTP code. Please try again.'});
					return { enabled: true, recovery_codes: ['recovery'] };
				})
			}
		}
	} };
});
vi.mock('#lib/stores/auth.svelte.ts', () => ({ authStore: {
	cloudMode: false, emailConfigured: true, user: { id: 'u1', name: 'Pat', email: 'pat@example.com' }, userId: 'u1', identityEpoch: 0,
	identityFence() { return () => true; }, onIdentityChange() { return () => {}; }, load: vi.fn(), ensureLoaded: vi.fn()
} }));
vi.mock('qrcode', () => ({ default: { toCanvas: vi.fn() } }));
const { default: QRCode } = await import('qrcode');
const { api } = await import('#lib/api/client.ts');
const { default: AccountSettings } = await import('./+page.svelte');
beforeEach(() => { vi.clearAllMocks(); Object.assign(state, { factor: 'password', active: null, lapse: false, reauth: false, setupStepUp: false, retryFails: false }); });
async function start() {
	render(AccountSettings);
	await fireEvent.click(await screen.findByRole('button', { name: 'Enable 2FA' }));
}
async function confirmPassword() {
	await screen.findByRole('heading', {name: 'Verify it’s you'});
	// The card's button row hosts the prompt's submit button (formId), beside Cancel.
	const card = document.getElementById('two-factor-authentication')!;
	await fireEvent.input(within(card).getByLabelText('Password'), {target:{value:'password'}});
	const verify = within(card).getByRole('button', {name:'Verify'});
	await waitFor(() => expect(verify).toBeEnabled());
	await fireEvent.click(verify);
}
it.each(['password', 'email'])('checks status and prompts for %s before creating a secret', async (factor) => {
	state.factor = factor;
	await start();
	await waitFor(() => expect(api.auth.stepUp.status).toHaveBeenCalledOnce());
	expect(api.auth.totp.setup).not.toHaveBeenCalled();
	expect(await screen.findByRole('heading', {name: 'Verify it’s you'})).toBeInTheDocument();
	if (factor === 'password') {
		await confirmPassword();
	} else {
		await fireEvent.click(screen.getByRole('button', {name:'Send code'}));
		await waitFor(() => expect(api.auth.stepUp.sendEmailCode).toHaveBeenCalledOnce());
		await fireEvent.input(screen.getByLabelText('Email code'), {target:{value:'123456'}});
		expect(api.auth.stepUp.verify).toHaveBeenCalledExactlyOnceWith({ code: '123456' });
	}
	await waitFor(() => expect(api.auth.totp.setup).toHaveBeenCalledOnce());
});
it('uses a live grant without prompting', async () => {
	state.active = new Date(Date.now()+600000).toISOString();
	await start();
	await waitFor(() => expect(api.auth.totp.setup).toHaveBeenCalledOnce());
	expect(api.auth.stepUp.status).toHaveBeenCalledOnce();
	expect(screen.queryByRole('heading', {name:'Verify it’s you'})).toBeNull();
});
it('shows the server reauthentication message for an unavailable factor', async () => {
	state.factor = 'unavailable'; state.reauth = true;
	await start();
	expect(await screen.findByText('Sign in again, then turn on two-factor authentication within 10 minutes')).toBeInTheDocument();
	expect(api.auth.stepUp.status).toHaveBeenCalledOnce();
});
it('renews an expired grant and retries the same code and secret', async () => {
	state.active = new Date(Date.now()+600000).toISOString(); state.lapse = true;
	await start();
	await fireEvent.input(await screen.findByLabelText('Verification code'), {target:{value:'654321'}});
	state.active = null;
	await fireEvent.click(screen.getByRole('button', {name:'Verify & Enable'}));
	await confirmPassword();
	await waitFor(() => expect(api.auth.totp.verify).toHaveBeenCalledTimes(2));
	expect(api.auth.totp.verify).toHaveBeenNthCalledWith(1, '654321', 'pending-secret');
	expect(api.auth.totp.verify).toHaveBeenNthCalledWith(2, '654321', 'pending-secret');
	expect(api.auth.totp.setup).toHaveBeenCalledOnce();
});
it('prompts when setup is refused although this clock reads the grant as live', async () => {
	state.active = new Date(Date.now()+600000).toISOString(); state.setupStepUp = true;
	await start();
	await waitFor(() => expect(api.auth.totp.setup).toHaveBeenCalledOnce());
	await confirmPassword();
	await waitFor(() => expect(api.auth.totp.setup).toHaveBeenCalledTimes(2));
	expect(await screen.findByLabelText('Verification code')).toBeInTheDocument();
	expect(screen.queryByText('Verify your identity before turning on two-factor authentication')).toBeNull();
});
it('draws the QR code again when the retry after renewal fails', async () => {
	state.active = new Date(Date.now()+600000).toISOString(); state.lapse = true;
	await start();
	await fireEvent.input(await screen.findByLabelText('Verification code'), {target:{value:'654321'}});
	const draws = vi.mocked(QRCode.toCanvas);
	await waitFor(() => expect(draws).toHaveBeenCalled());
	// Settle the first draw (setup waits 50ms before it), then count from here.
	await new Promise((r) => setTimeout(r, 100));
	const before = draws.mock.calls.length;
	state.active = null; state.retryFails = true;
	await fireEvent.click(screen.getByRole('button', {name:'Verify & Enable'}));
	await confirmPassword();
	expect(await screen.findByText('Invalid TOTP code. Please try again.')).toBeInTheDocument();
	await waitFor(() => expect(draws.mock.calls.length).toBeGreaterThan(before));
	const canvas = document.getElementById('qr-canvas');
	expect(canvas).not.toBeNull();
	expect(draws.mock.calls.at(-1)![0]).toBe(canvas);
});
