import { expect, it, vi, beforeEach } from 'vitest';
import { render, screen, waitFor, fireEvent } from '@testing-library/svelte';

/** BUG-5582: a failed profile or token list says so, with Retry, and never draws the defaults as facts. */
const state = vi.hoisted(() => ({ me: vi.fn(), list: vi.fn(), setTimezone: vi.fn() }));

vi.mock('#lib/api/client.ts', () => ({
	PadApiError: class extends Error {},
	isPlanLimitError: () => false,
	api: {
		calendarFeeds: { list: vi.fn(async () => []), create: vi.fn(), revoke: vi.fn() },
		workspaces: { list: vi.fn(async () => []) },
		auth: {
			me: state.me,
			totp: { disable: vi.fn(), setup: vi.fn(), verify: vi.fn() },
			tokens: { list: state.list, create: vi.fn(), rotate: vi.fn(), delete: vi.fn() },
			updateProfile: vi.fn(),
			setTimezone: state.setTimezone,
			unlinkProvider: vi.fn(),
			deleteAccount: vi.fn(),
			logout: vi.fn(),
			forgotPassword: vi.fn()
		}
	}
}));
vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		cloudMode: false,
		emailConfigured: true,
		pushAvailable: false,
		user: { id: 'u1', name: 'Pat', email: 'pat@example.com' },
		userId: 'u1',
		identityEpoch: 0,
		identityFence: () => () => true,
		onIdentityChange: () => () => {},
		setTimezone: vi.fn(),
		load: vi.fn(async () => {}),
		ensureLoaded: vi.fn(async () => {})
	}
}));

const { default: AccountSettings } = await import('./+page.svelte');

const PROFILE = { id: 'u1', name: 'Pat', email: 'pat@example.com', username: 'pat', password_set: true, totp_enabled: true, oauth_providers: [], timezone: null };
const TOKEN = { id: 't1', name: 'Laptop agent', prefix: 'pad_abc', scopes: '["*"]', created_at: '2026-01-01T00:00:00Z' };

beforeEach(() => {
	state.me.mockReset().mockResolvedValue(PROFILE);
	state.list.mockReset().mockResolvedValue([TOKEN]);
	state.setTimezone.mockReset().mockResolvedValue({ id: 'u1', timezone: 'Europe/Paris' });
});

it('a failed token list says so and leaves the profile usable; Retry brings the list', async () => {
	state.list.mockRejectedValueOnce(new Error('offline'));
	render(AccountSettings);
	expect(await screen.findByText('Couldn’t load your API tokens.')).toHaveAttribute('role', 'alert');
	expect(screen.queryByText('No API tokens yet.')).toBeNull();
	expect(screen.getByLabelText('Name')).toHaveValue('Pat');
	expect(screen.getByLabelText('Email')).toHaveValue('pat@example.com');
	expect(screen.getByText('Enabled')).toBeInTheDocument();
	await fireEvent.input(screen.getByLabelText('Time zone'), { target: { value: 'Europe/Paris' } });
	await fireEvent.click(screen.getByRole('button', { name: 'Save time zone' }));
	await screen.findByText('Time zone updated.');

	await fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
	expect(await screen.findByText('Laptop agent')).toBeInTheDocument();
	expect(screen.queryByText('Couldn’t load your API tokens.')).toBeNull();
	expect(state.me).toHaveBeenCalledTimes(1);
});

it('a failed profile claims no status and leaves the token list shown; Retry brings the profile', async () => {
	state.me.mockRejectedValueOnce(new Error('offline'));
	render(AccountSettings);
	expect(await screen.findByText('Laptop agent')).toBeInTheDocument();
	// One line each in the Profile and Two-Factor cards.
	expect(screen.getAllByText('Couldn’t load your profile.')).toHaveLength(2);
	expect(screen.queryByText('Disabled')).toBeNull();
	expect(screen.queryByRole('button', { name: 'Enable 2FA' })).toBeNull();
	expect(screen.queryByLabelText('Name')).toBeNull();
	expect(screen.queryByLabelText('Email')).toBeNull();

	await fireEvent.click(screen.getAllByRole('button', { name: 'Retry' })[0]);
	await waitFor(() => expect(screen.getByLabelText('Name')).toHaveValue('Pat'));
	expect(screen.getByText('Enabled')).toBeInTheDocument();
	expect(screen.queryByText('Couldn’t load your profile.')).toBeNull();
	expect(state.list).toHaveBeenCalledTimes(1);
});
