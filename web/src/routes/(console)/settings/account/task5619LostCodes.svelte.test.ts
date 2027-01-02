import { expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';

/** TASK-5619: an account with a password whose owner lost their codes turns 2FA off with an emailed one. */
const state = vi.hoisted(() => ({ disabled: [] as unknown[], sendDisableCode: vi.fn(async () => ({ sent: true, expires_at: '' })) }));

vi.mock('#lib/api/client.ts', () => ({
	PadApiError: class extends Error {},
	isPlanLimitError: () => false,
	api: {
		calendarFeeds: { list: vi.fn(async () => []), create: vi.fn(), revoke: vi.fn() },
		workspaces: { list: vi.fn(async () => []) },
		auth: {
			me: vi.fn(async () => ({
				id: 'u1',
				name: 'Pat',
				email: 'pat@example.com',
				username: 'pat',
				password_set: true,
				totp_enabled: true,
				oauth_providers: []
			})),
			totp: {
				disable: vi.fn(async (factor: unknown) => {
					state.disabled.push(factor);
					return { enabled: false };
				}),
				sendDisableCode: state.sendDisableCode,
				setup: vi.fn(),
				verify: vi.fn()
			},
			tokens: { list: vi.fn(async () => []), create: vi.fn(), delete: vi.fn() },
			updateProfile: vi.fn(),
			unlinkProvider: vi.fn(),
			deleteAccount: vi.fn(),
			logout: vi.fn()
		}
	}
}));
vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		get cloudMode() { return true; },
		get emailConfigured() { return true; },
		get user() { return { id: 'u1', name: 'Pat', email: 'pat@example.com' }; },
		get userId() { return 'u1'; },
		get identityEpoch() { return 0; },
		identityFence() { return () => true; },
		onIdentityChange() { return () => {}; },
		load: vi.fn(async () => {}),
		ensureLoaded: vi.fn(async () => {})
	}
}));

const { default: AccountSettings } = await import('./+page.svelte');

it('lost codes: emails a code and turns 2FA off with it and the password', async () => {
	render(AccountSettings);
	await fireEvent.click(await screen.findByRole('button', { name: 'Disable 2FA' }));
	await fireEvent.input(screen.getByPlaceholderText('Current password'), { target: { value: 'hunter22' } });
	await fireEvent.click(screen.getByRole('button', { name: 'I lost my codes' }));

	const code = await screen.findByLabelText('Code from the email');
	expect(state.sendDisableCode).toHaveBeenCalledOnce();
	expect(screen.getByText('We emailed a code to pat@example.com. It works for 10 minutes.')).toBeInTheDocument();
	await waitFor(() => expect(code).toHaveFocus());

	await fireEvent.input(code, { target: { value: ' 654321 ' } });
	await fireEvent.click(screen.getByRole('button', { name: 'Confirm Disable' }));
	await waitFor(() => expect(state.disabled).toEqual([{ password: 'hunter22', email_code: '654321' }]));
});
