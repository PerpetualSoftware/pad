import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { tick } from 'svelte';
import { page } from '$app/state';
import { api } from '#lib/api/client.ts';
import { copyToClipboard } from '#lib/utils/clipboard.ts';
import { resetEpoch, writeUserId } from '../../../../test/identityEpochMock.svelte';
import SettingsPage from './+page.svelte';

vi.mock('#lib/api/client.ts', () => ({
	api: {
		workspaces: {
			supportAccess: { get: vi.fn(async () => ({ open: null, history: [] })) },
			get: vi.fn(async () => ({ id: 'ws1', slug: 'ws', name: 'WS', context: {} })),
			me: vi.fn(async () => ({ role: 'owner', collection_grants: [], item_grants: [] })),
			list: vi.fn(async () => [])
		},
		collections: { list: vi.fn(async () => []) },
		members: { list: vi.fn(), invite: vi.fn(), cancelInvitation: vi.fn(async () => ({})) }
	},
	isPlanLimitError: () => false,
	planLimitMessage: () => '',
	PadApiError: class extends Error {}
}));
vi.mock('$app/state', async () => ({ page: (await import('../../../../test/mocks/reactivePage.svelte')).page }));
vi.mock('#lib/utils/clipboard.ts', () => ({ copyToClipboard: vi.fn() }));
vi.mock('#lib/stores/toast.svelte.ts', () => ({
	toastStore: { show: vi.fn(), dismiss: vi.fn(), toasts: [] },
	quietExternalToasts: () => false
}));
vi.mock('#lib/stores/confirmDialog.svelte.ts', () => ({
	confirmDialog: { request: vi.fn(async () => true) }
}));
vi.mock('#lib/services/sse.svelte.ts', () => ({ sseService: { onItemEvent: () => () => {} } }));
vi.mock('#lib/stores/auth.svelte.ts', async () => {
	const { readEpoch, readUserId } = await import('../../../../test/identityEpochMock.svelte');
	return { authStore: {
		get identityEpoch() { return readEpoch(); },
		get userId() { return readUserId(); },
		identityFence() { const epoch = readEpoch(); return () => readEpoch() === epoch; },
		onIdentityChange() { return () => {}; }
	} };
});

const EMAIL = 'a@x.test';
const URL = 'https://pad.test/join/secret-invite';
const CREATED = `Invitation created for ${EMAIL}.`;
const pending = { id: 'inv1', email: EMAIL, role: 'editor', code: '', created_at: '2026-11-05T00:00:00Z' };
const other = { id: 'inv9', email: 'other@x.test', role: 'editor', code: '', created_at: '2026-11-05T00:00:00Z' };

type ListAnswer = { members: never[]; invitations: (typeof pending)[] } | Error;

function deferred<T>() {
	let resolve!: (value: T) => void;
	const promise = new Promise<T>((res) => { resolve = res; });
	return { promise, resolve };
}
function answer(a: ListAnswer) {
	if (a instanceof Error) vi.mocked(api.members.list).mockRejectedValueOnce(a);
	else vi.mocked(api.members.list).mockResolvedValueOnce(a);
}
async function settle() {
	for (let i = 0; i < 10; i++) { await Promise.resolve(); await tick(); }
}

beforeEach(() => {
	vi.clearAllMocks();
	resetEpoch();
	writeUserId('u1');
	page.params = { username: 'dave', workspace: 'ws' };
	window.location.hash = '#members';
	vi.mocked(api.members.list).mockReset().mockResolvedValue({ members: [], invitations: [pending] });
	vi.mocked(api.members.invite).mockResolvedValue({ email: EMAIL, role: 'editor', join_url: URL });
	vi.mocked(copyToClipboard).mockReset().mockResolvedValue(true);
});
afterEach(() => {
	cleanup();
	vi.restoreAllMocks();
	window.location.hash = '';
});

async function mount() {
	render(SettingsPage);
	await screen.findByRole('textbox', { name: 'Email address to invite' });
}
async function invite(email = EMAIL) {
	await fireEvent.input(screen.getByRole('textbox', { name: 'Email address to invite' }), { target: { value: email } });
	await fireEvent.click(screen.getByRole('button', { name: 'Invite', exact: true }));
}
function linkField() {
	return screen.queryByRole('textbox', { name: 'Invitation link' }) as HTMLInputElement | null;
}

// Two members-list loads replace `invitations`: the reload inside handleInvite, and the page's own
// read (reached here through the members error's Try again, which re-runs it without a reset).
type Path = 'invite reload' | 'page load';

// Mount with the link on screen, then run `path` with the given members-list answer.
async function linkThenReload(path: Path, next: ListAnswer) {
	if (path === 'invite reload') {
		await mount();
		answer(next);
		await invite();
		await waitFor(() => expect(api.members.list).toHaveBeenCalledTimes(2));
		await settle();
		return;
	}
	// The page load fails first, so the members tab offers Try again; the invite form is still there.
	// The invite's own reload fails too, or it would clear the error and its Try again.
	answer(new Error('Service unavailable'));
	await mount();
	await screen.findByText("Couldn't load the members list");
	answer(new Error('Service unavailable'));
	await invite();
	await screen.findByText(`${CREATED} Link copied`);
	expect(linkField()?.value).toBe(URL);
	expect(api.members.list).toHaveBeenCalledTimes(2);
	answer(next);
	await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
	await waitFor(() => expect(api.members.list).toHaveBeenCalledTimes(3));
	await settle();
}

describe('BUG-4343: a stale invite success line or join link', () => {
	it('a clipboard write that settles after the invitation was cancelled writes no success line', async () => {
		const copy = deferred<boolean>();
		vi.mocked(copyToClipboard).mockReturnValueOnce(copy.promise);
		await mount();
		await invite();
		await waitFor(() => expect(copyToClipboard).toHaveBeenCalledWith(URL));
		await waitFor(() => expect(api.members.list).toHaveBeenCalledTimes(2));
		await screen.findByText(CREATED);
		expect(linkField()?.value).toBe(URL);
		await fireEvent.click(screen.getByRole('button', { name: 'Cancel', exact: true }));
		await waitFor(() => expect(api.members.cancelInvitation).toHaveBeenCalledWith('ws', pending.id));
		await waitFor(() => expect(linkField()).toBeNull());
		copy.resolve(true);
		await copy.promise;
		await settle();
		expect(screen.queryByText(/Link copied/)).toBeNull();
		expect(document.querySelector('.invite-result')?.textContent?.trim()).toBe(CREATED);
		expect(linkField()).toBeNull();
	});

	it.each<Path>(['invite reload', 'page load'])('%s: a list without the invitation drops the join link', async (path) => {
		await linkThenReload(path, { members: [], invitations: [other] });
		expect(linkField()).toBeNull();
		expect(screen.getByText(other.email)).toBeInTheDocument();
	});

	it.each<Path>(['invite reload', 'page load'])('%s: a list that still has it (other case, padded) keeps the link', async (path) => {
		await linkThenReload(path, { members: [], invitations: [{ ...pending, email: '  A@X.Test ' }] });
		expect(linkField()?.value).toBe(URL);
		if (path === 'invite reload') await screen.findByText(`${CREATED} Link copied`);
	});

	it.each<Path>(['invite reload', 'page load'])('%s: a failed reload keeps the link', async (path) => {
		await linkThenReload(path, new Error('network blip'));
		expect(linkField()?.value).toBe(URL);
		if (path === 'invite reload') await screen.findByText(`${CREATED} Link copied`);
	});
});
