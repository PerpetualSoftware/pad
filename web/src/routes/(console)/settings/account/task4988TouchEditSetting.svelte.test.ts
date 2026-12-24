import { expect, it, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, waitFor, fireEvent } from '@testing-library/svelte';

/** TASK-4988: the Touch devices card on /settings/account is a labelled per-user radio pair that writes through the store. */
const state = vi.hoisted(() => ({
	editButton: false, epoch: 0, signalCount: 0, userId: 'u1',
	epochSignal: null as null | { set(key: string, value: number): unknown },
	set: vi.fn(),
	listeners: new Set<() => void>()
}));
function changeIdentity() { state.epoch++; state.epochSignal?.set('epoch', ++state.signalCount); for (const fn of [...state.listeners]) fn(); }
function deferred<T>() {
	let resolve!: (v: T) => void;
	let reject!: (e: unknown) => void;
	const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej; });
	return { promise, resolve, reject };
}

vi.mock('#lib/api/client.ts', () => ({
	PadApiError: class extends Error {},
	isPlanLimitError: () => false,
	api: {
		calendarFeeds: { list: vi.fn(async () => []), create: vi.fn(), revoke: vi.fn() },
		workspaces: { list: vi.fn(async () => []) },
		notificationSettings: { get: vi.fn(async () => ({})), put: vi.fn() },
		auth: {
			me: vi.fn(async () => ({ id: 'u1', name: 'Pat', email: 'pat@example.com', username: 'pat', password_set: true, totp_enabled: false, oauth_providers: [], timezone: null })),
			totp: { disable: vi.fn(), setup: vi.fn(), verify: vi.fn() },
			tokens: { list: vi.fn(async () => []), create: vi.fn(), rotate: vi.fn(), delete: vi.fn() },
			updateProfile: vi.fn(), setTimezone: vi.fn(), unlinkProvider: vi.fn(), deleteAccount: vi.fn(), logout: vi.fn(), forgotPassword: vi.fn()
		}
	}
}));
vi.mock('#lib/stores/touchEditSetting.svelte.ts', async () => {
	const { SvelteMap } = await import('svelte/reactivity');
	const signal = new SvelteMap<string, number>();
	return {
		touchEditSetting: {
			get editButton() { signal.get('v'); return state.editButton; },
			set: async (next: boolean) => { const v = await state.set(next); state.editButton = v; signal.set('v', (signal.get('v') ?? 0) + 1); return v; }
		}
	};
});
vi.mock('#lib/stores/auth.svelte.ts', async () => {
	const { SvelteMap } = await import('svelte/reactivity');
	const signal = new SvelteMap<string, number>();
	state.epochSignal = signal;
	return {
		authStore: {
			get cloudMode() { return false; },
			get emailConfigured() { return true; },
			get pushAvailable() { return false; },
			get user() { return { id: 'u1', name: 'Pat', email: 'pat@example.com' }; },
			get userId() { return state.userId; },
			get identityEpoch() { signal.get('epoch'); return state.epoch; },
			identityFence() { const captured = state.epoch; return () => state.epoch === captured; },
			onIdentityChange(fn: () => void) { state.listeners.add(fn); return () => state.listeners.delete(fn); },
			setTimezone: vi.fn(),
			load: vi.fn(async () => {}),
			ensureLoaded: vi.fn(async () => {})
		}
	};
});

const { inputMode } = await import('#lib/chat/inputMode.svelte.ts');
const { default: AccountSettings } = await import('./+page.svelte');

const DEFAULT = 'Tap to edit (default)';
const BUTTON = 'Edit button';

beforeEach(() => {
	localStorage.clear();
	inputMode.reset();
	state.editButton = false; state.epoch = 0; state.userId = 'u1'; state.listeners.clear();
	state.set.mockReset();
});
afterEach(() => vi.restoreAllMocks());

it('shows a labelled radio pair, Tap to edit by default, with the note, after the Chat card', async () => {
	const { container } = render(AccountSettings);
	const tap = await screen.findByLabelText(DEFAULT);
	const button = screen.getByLabelText(BUTTON);
	expect(tap).toBeChecked();
	expect(button).not.toBeChecked();
	expect(tap).toHaveAttribute('type', 'radio');
	expect(button).toHaveAttribute('type', 'radio');
	expect(tap).toHaveAttribute('name', button.getAttribute('name'));
	expect(screen.getByRole('radiogroup', { name: /touch devices/i })).toContainElement(tap);
	expect(container.querySelector('section#touch')).not.toBeNull();
	expect(container.querySelector('section#touch')).toContainElement(tap);
	expect(screen.getByText('Applies on phones and tablets; follows your account.')).toBeInTheDocument();
	// The card follows Chat.
	const titles = [...container.querySelectorAll('h2.card-title')].map((h) => h.textContent);
	expect(titles.indexOf('Touch devices')).toBe(titles.indexOf('Chat') + 1);
});

it('choosing Edit button writes true and shows the stored value', async () => {
	state.set.mockResolvedValue(true);
	render(AccountSettings);
	const button = await screen.findByLabelText(BUTTON);
	await waitFor(() => expect(button).toBeEnabled());
	await fireEvent.click(button);
	await waitFor(() => expect(state.set).toHaveBeenCalledWith(true));
	await waitFor(() => expect(button).toBeChecked());
	expect(screen.getByLabelText(DEFAULT)).not.toBeChecked();
});

it('choosing Tap to edit again writes false', async () => {
	state.editButton = true;
	state.set.mockResolvedValue(false);
	render(AccountSettings);
	const tap = await screen.findByLabelText(DEFAULT);
	expect(screen.getByLabelText(BUTTON)).toBeChecked();
	await waitFor(() => expect(tap).toBeEnabled());
	await fireEvent.click(tap);
	await waitFor(() => expect(state.set).toHaveBeenCalledWith(false));
	await waitFor(() => expect(tap).toBeChecked());
});

it('is disabled while saving, and a failure shows an error and leaves the default', async () => {
	const d = deferred<boolean>();
	state.set.mockReturnValue(d.promise);
	render(AccountSettings);
	const button = await screen.findByLabelText(BUTTON);
	const tap = screen.getByLabelText(DEFAULT);
	await waitFor(() => expect(button).toBeEnabled());
	await fireEvent.click(button);
	await waitFor(() => expect(button).toBeDisabled());
	expect(tap).toBeDisabled();
	expect(screen.getByText('Saving...')).toBeInTheDocument();
	d.reject(new Error('server said no'));
	expect(await screen.findByRole('alert')).toHaveTextContent('server said no');
	await waitFor(() => expect(button).toBeEnabled());
	expect(button).not.toBeChecked();
	expect(tap).toBeChecked();
});

it('an identity change clears the saving and error state of the previous identity', async () => {
	const d = deferred<boolean>();
	state.set.mockReturnValue(d.promise);
	render(AccountSettings);
	const button = await screen.findByLabelText(BUTTON);
	await waitFor(() => expect(button).toBeEnabled());
	await fireEvent.click(button);
	await waitFor(() => expect(screen.getByText('Saving...')).toBeInTheDocument());
	changeIdentity();
	await waitFor(() => expect(screen.queryByText('Saving...')).toBeNull());
	d.reject(new Error('late failure'));
	await new Promise((r) => setTimeout(r, 0));
	expect(screen.queryByRole('alert')).toBeNull();
});
