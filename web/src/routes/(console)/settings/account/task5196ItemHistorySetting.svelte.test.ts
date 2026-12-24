import { expect, it, vi, afterEach } from 'vitest';
import { cleanup, render, screen, waitFor, fireEvent } from '@testing-library/svelte';
import { authStore } from '#lib/stores/auth.svelte.ts';
import AccountSettings from './+page.svelte';

const { session, setItemHistory } = vi.hoisted(() => ({ session: vi.fn(), setItemHistory: vi.fn() }));
vi.mock('#lib/api/client.ts', () => ({
	PadApiError: class extends Error {},
	isPlanLimitError: () => false,
	api: {
		calendarFeeds: { list: vi.fn(async () => []), create: vi.fn(), revoke: vi.fn() },
		workspaces: { list: vi.fn(async () => []) },
		notificationSettings: { get: vi.fn(async () => ({})), put: vi.fn() },
		auth: { session, setItemHistory,
			me: vi.fn(async () => ({ id: 'u1', name: 'Pat', email: 'pat@example.com', username: 'pat', password_set: true, totp_enabled: false, oauth_providers: [], timezone: null })),
			totp: { disable: vi.fn(), setup: vi.fn(), verify: vi.fn() },
			tokens: { list: vi.fn(async () => []), create: vi.fn(), rotate: vi.fn(), delete: vi.fn() },
			updateProfile: vi.fn(), setTimezone: vi.fn(), unlinkProvider: vi.fn(), deleteAccount: vi.fn(), logout: vi.fn(), forgotPassword: vi.fn()
		}
	}
}));

const label = 'Show item history and recent items';
async function mount(available = true) {
	session.mockResolvedValue({ item_history_available: available, user: { id: 'u1', item_history: true } });
	await authStore.load();
	render(AccountSettings);
	await screen.findByText('Touch devices');
}
afterEach(() => {
	cleanup();
	authStore.clear();
});

it('shows the Navigation preference and explains separate palette recording', async () => {
	await mount();
	expect(screen.getByRole('heading', { name: 'Navigation' })).toBeInTheDocument();
	expect(screen.getByText("Back and forward through items you viewed, and recent items on each workspace tab. When this is off, the search palette still records recently viewed items; you can clear them there.")).toBeInTheDocument();
	const box = screen.getByRole('checkbox', { name: label });
	await waitFor(() => expect(box).toBeEnabled());
	expect(box).toBeChecked();
	setItemHistory.mockResolvedValueOnce({ item_history: false });
	await fireEvent.click(box);
	expect(setItemHistory).toHaveBeenCalledWith(false);
	await waitFor(() => expect(box).not.toBeChecked());
});

it('restores the checkbox and reports a failed save', async () => {
	await mount();
	const box = screen.getByRole('checkbox', { name: label });
	await waitFor(() => expect(box).toBeEnabled());
	setItemHistory.mockRejectedValueOnce(new Error('Offline'));
	await fireEvent.click(box);
	expect(await screen.findByRole('alert')).toHaveTextContent('Offline');
	expect(box).toBeChecked();
});

it('hides Navigation when unavailable', async () => {
	await mount(false);
	expect(screen.queryByText('Navigation')).toBeNull();
	expect(screen.queryByLabelText(label)).toBeNull();
});
