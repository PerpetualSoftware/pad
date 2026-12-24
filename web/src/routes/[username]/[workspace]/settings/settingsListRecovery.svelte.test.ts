import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { tick } from 'svelte';
import { page } from '$app/state';
import { api } from '#lib/api/client.ts';
import { signalRecovered, __resetConnectivityForTests } from '#lib/services/connectivity.svelte.ts';
import SettingsPage from './+page.svelte';

// The Members and Collections tabs each show their own failed load, and reload
// only that list on Try again or when the connection returns.

const session = vi.hoisted(() => ({
	role: 'owner',
	onEvent: null as null | ((event: { type: string }) => void)
}));

vi.mock('$app/state', async () => ({ page: (await import('../../../../test/mocks/reactivePage.svelte')).page }));
vi.mock('#lib/api/client.ts', () => ({
	api: {
		workspaces: {
			supportAccess: { get: vi.fn(async () => ({ open: null, history: [] })) },
			get: vi.fn(async (slug: string) => ({ id: `id-${slug}`, slug, name: slug.toUpperCase(), context: {} })),
			me: vi.fn(async () => ({ role: session.role, collection_grants: [], item_grants: [] })),
			list: vi.fn(async () => [])
		},
		collections: { list: vi.fn() },
		members: { list: vi.fn(), invite: vi.fn() }
	},
	isPlanLimitError: () => false,
	planLimitMessage: () => '',
	PadApiError: class extends Error {}
}));
vi.mock('#lib/services/sse.svelte.ts', () => ({
	sseService: {
		onItemEvent: (listener: (event: { type: string }) => void) => {
			session.onEvent = listener;
			return () => {};
		}
	}
}));
vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		get userId() { return 'u-me'; },
		get identityEpoch() { return 0; },
		identityFence() { return () => true; },
		onIdentityChange() { return () => {}; },
		get user() { return { id: 'u-me', name: 'Me', email: 'me@example.com' }; }
	}
}));

const MEMBERS_ERROR = "Couldn't load the members list";
const COLLECTIONS_ERROR = "Couldn't load collections";
const down = () => new Error('Service unavailable');
const refused = () => Object.assign(new Error('Forbidden'), { code: 'forbidden' });

const listOf = (name: string) => ({
	members: [{ user_id: `id-${name}`, user_name: name, user_email: `${name}@example.com`, role: 'editor' }],
	invitations: []
}) as unknown as Awaited<ReturnType<typeof api.members.list>>;
const collectionsOf = (name: string) => [{
	id: `id-${name}`, slug: name.toLowerCase(), name, icon: '', schema: '{"fields":[]}', settings: '{}', is_system: false
}] as unknown as Awaited<ReturnType<typeof api.collections.list>>;

const membersList = vi.mocked(api.members.list);
const collectionsList = vi.mocked(api.collections.list);

function deferred<T>() {
	let resolve!: (value: T) => void;
	let reject!: (error: unknown) => void;
	const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej; });
	return { promise, resolve, reject };
}
async function settle() {
	await new Promise((r) => setTimeout(r, 20));
	await tick();
}
function tryAgain() {
	return fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
}

beforeEach(() => {
	vi.clearAllMocks();
	__resetConnectivityForTests(() => 0);
	session.role = 'owner';
	session.onEvent = null;
	membersList.mockReset().mockResolvedValue(listOf('Pat'));
	collectionsList.mockReset().mockResolvedValue(collectionsOf('Tasks'));
	page.params = { username: 'dave', workspace: 'ws' };
	window.location.hash = '#members';
});
afterEach(() => {
	cleanup();
	__resetConnectivityForTests();
	window.location.hash = '';
});

describe('Settings, Members: a failed list reloads on its own', () => {
	async function mountFailed() {
		membersList.mockRejectedValueOnce(down());
		render(SettingsPage);
		await screen.findByText(MEMBERS_ERROR);
		await screen.findByRole('textbox', { name: 'Email address to invite' });
	}
	const inviteField = () => screen.getByRole('textbox', { name: 'Email address to invite' }) as HTMLInputElement;

	it('shows the error when both the collections and the members reads fail', async () => {
		collectionsList.mockRejectedValueOnce(down());
		await mountFailed();
		expect(screen.queryByText('No members yet.')).toBeNull();
	});

	it('shows the members when only the collections read fails', async () => {
		collectionsList.mockRejectedValueOnce(down());
		render(SettingsPage);
		expect(await screen.findByText('Pat')).toBeInTheDocument();
		expect(screen.queryByText(MEMBERS_ERROR)).toBeNull();
	});

	it.each([['Try again', tryAgain], ['a recovery', () => signalRecovered()]])('%s asks for the members list alone', async (_how, reload) => {
		await mountFailed();
		const others = [api.workspaces.get, api.workspaces.me, api.workspaces.list, api.collections.list];
		const before = others.map((f) => vi.mocked(f).mock.calls.length);
		const answer = deferred<Awaited<ReturnType<typeof api.members.list>>>();
		membersList.mockReturnValueOnce(answer.promise);
		await reload();
		await tick();
		expect(membersList).toHaveBeenCalledTimes(2);
		expect(screen.getByText('Loading members…')).toBeInTheDocument();
		expect(screen.queryByText('Loading settings...')).toBeNull();
		expect(screen.queryByText('No members yet.')).toBeNull();
		answer.resolve(listOf('Pat'));
		expect(await screen.findByText('Pat')).toBeInTheDocument();
		expect(screen.queryByText(MEMBERS_ERROR)).toBeNull();
		expect(screen.queryByText('Loading members…')).toBeNull();
		await settle();
		expect(membersList).toHaveBeenCalledTimes(2);
		expect(others.map((f) => vi.mocked(f).mock.calls.length)).toEqual(before);
	});

	it('shows the error again when the retry fails', async () => {
		await mountFailed();
		membersList.mockRejectedValueOnce(new Error('Still down'));
		await tryAgain();
		expect(await screen.findByText('Still down')).toBeInTheDocument();
		expect(screen.getByText(MEMBERS_ERROR)).toBeInTheDocument();
		expect(screen.getByRole('button', { name: 'Try again' })).toBeInTheDocument();
	});

	it('leaves a healthy page alone', async () => {
		render(SettingsPage);
		await screen.findByText('Pat');
		signalRecovered();
		await settle();
		expect(membersList).toHaveBeenCalledTimes(1);
		expect(collectionsList).toHaveBeenCalledTimes(1);
	});

	it('does not ask again after a refusal', async () => {
		membersList.mockRejectedValueOnce(refused());
		render(SettingsPage);
		await screen.findByText("You don't have access to the members list");
		expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull();
		signalRecovered();
		await settle();
		expect(membersList).toHaveBeenCalledTimes(1);
	});

	it('keeps text typed in the invite form', async () => {
		await mountFailed();
		const field = inviteField();
		await fireEvent.input(field, { target: { value: 'half@typed' } });
		signalRecovered();
		await screen.findByText('Pat');
		expect(inviteField()).toBe(field);
		expect(field.value).toBe('half@typed');
	});

	it('keeps an edited workspace name and the open tab', async () => {
		window.location.hash = '#general';
		membersList.mockRejectedValueOnce(down());
		render(SettingsPage);
		const name = await screen.findByLabelText('Name') as HTMLInputElement;
		await waitFor(() => expect(name.value).toBe('WS'));
		await fireEvent.input(name, { target: { value: 'Half edited' } });
		signalRecovered();
		await settle();
		expect(membersList).toHaveBeenCalledTimes(2);
		expect(screen.getByLabelText('Name')).toBe(name);
		expect(name.value).toBe('Half edited');
	});

	it('an invite sent over the error clears it once its own reload lands', async () => {
		await mountFailed();
		vi.mocked(api.members.invite).mockResolvedValueOnce({ added: true, name: 'Pat', email: 'pat@example.com', role: 'editor' } as never);
		await fireEvent.input(inviteField(), { target: { value: 'pat@example.com' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Invite', exact: true }));
		expect(await screen.findByText('Pat')).toBeInTheDocument();
		expect(screen.queryByText(MEMBERS_ERROR)).toBeNull();
	});

	it.each(['a list', 'a failure'])('an older retry that answers with %s does not overwrite the list an invite read', async (kind) => {
		await mountFailed();
		const older = deferred<Awaited<ReturnType<typeof api.members.list>>>();
		membersList.mockReturnValueOnce(older.promise);
		await tryAgain();
		vi.mocked(api.members.invite).mockResolvedValueOnce({ added: true, name: 'Pat', email: 'pat@example.com', role: 'editor' } as never);
		await fireEvent.input(inviteField(), { target: { value: 'pat@example.com' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Invite', exact: true }));
		expect(await screen.findByText('Pat')).toBeInTheDocument();
		if (kind === 'a list') older.resolve(listOf('Old'));
		else older.reject(down());
		await settle();
		expect(screen.getByText('Pat')).toBeInTheDocument();
		expect(screen.queryByText('Old')).toBeNull();
		expect(screen.queryByText(MEMBERS_ERROR)).toBeNull();
	});

	it('an older retry does not drop the join link of an invite sent meanwhile', async () => {
		await mountFailed();
		const older = deferred<Awaited<ReturnType<typeof api.members.list>>>();
		const reload = deferred<Awaited<ReturnType<typeof api.members.list>>>();
		membersList.mockReturnValueOnce(older.promise).mockReturnValueOnce(reload.promise);
		await tryAgain();
		vi.mocked(api.members.invite).mockResolvedValueOnce({ added: false, email: 'new@example.com', role: 'editor', join_url: 'https://example.com/join/x' } as never);
		await fireEvent.input(inviteField(), { target: { value: 'new@example.com' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Invite', exact: true }));
		await screen.findByLabelText('Invitation link');
		older.resolve(listOf('Old'));
		await settle();
		expect(screen.getByLabelText('Invitation link')).toBeInTheDocument();
		expect(screen.queryByText('Old')).toBeNull();
		expect(screen.getByText(MEMBERS_ERROR)).toBeInTheDocument();
		reload.resolve({ ...listOf('Pat'), invitations: [{ id: 'i', email: 'new@example.com', role: 'editor', code: '' }] } as never);
		expect(await screen.findByText('Pat')).toBeInTheDocument();
		expect(screen.getByLabelText('Invitation link')).toBeInTheDocument();
	});

	it('a reload brings back the owner controls when the role read failed too', async () => {
		page.params = { username: 'dave', workspace: 'ws-role' };
		vi.mocked(api.workspaces.me).mockRejectedValueOnce(down());
		membersList.mockRejectedValueOnce(down());
		render(SettingsPage);
		await screen.findByText(MEMBERS_ERROR);
		expect(screen.queryByRole('textbox', { name: 'Email address to invite' })).toBeNull();
		signalRecovered();
		expect(await screen.findByText('Pat')).toBeInTheDocument();
		expect(await screen.findByRole('button', { name: 'Manage access' })).toBeInTheDocument();
		expect(inviteField()).toBeInTheDocument();
	});

	it('a retry answered after moving to another workspace changes nothing there', async () => {
		await mountFailed();
		const older = deferred<Awaited<ReturnType<typeof api.members.list>>>();
		membersList.mockReturnValueOnce(older.promise);
		await tryAgain();
		membersList.mockResolvedValueOnce(listOf('Bea'));
		page.params = { username: 'dave', workspace: 'ws2' };
		expect(await screen.findByText('Bea')).toBeInTheDocument();
		older.resolve(listOf('Old'));
		await settle();
		expect(screen.getByText('Bea')).toBeInTheDocument();
		expect(screen.queryByText('Old')).toBeNull();
	});
});

describe('Settings, Collections: a failed list is not an empty one', () => {
	beforeEach(() => {
		session.role = 'editor';
		window.location.hash = '#collections';
	});
	async function mountFailed() {
		collectionsList.mockRejectedValueOnce(down());
		render(SettingsPage);
		await screen.findByText(COLLECTIONS_ERROR);
	}

	it('shows the error, not the empty line', async () => {
		await mountFailed();
		expect(screen.queryByText('No collections yet.')).toBeNull();
	});

	it.each([['Try again', tryAgain], ['a recovery', () => signalRecovered()]])('%s asks for the collections alone and shows them', async (_how, reload) => {
		await mountFailed();
		const answer = deferred<Awaited<ReturnType<typeof api.collections.list>>>();
		collectionsList.mockReturnValueOnce(answer.promise);
		await reload();
		await tick();
		expect(screen.getByText('Loading collections…')).toBeInTheDocument();
		expect(screen.queryByText('Loading settings...')).toBeNull();
		answer.resolve(collectionsOf('Tasks'));
		expect(await screen.findByText('Tasks')).toBeInTheDocument();
		expect(screen.queryByText(COLLECTIONS_ERROR)).toBeNull();
		expect(collectionsList).toHaveBeenCalledTimes(2);
		expect(membersList).toHaveBeenCalledTimes(1);
	});

	it('shows the error again when the retry fails', async () => {
		await mountFailed();
		collectionsList.mockRejectedValueOnce(new Error('Still down'));
		await tryAgain();
		expect(await screen.findByText('Still down')).toBeInTheDocument();
		expect(screen.queryByText('No collections yet.')).toBeNull();
	});

	it('does not ask again after a refusal', async () => {
		collectionsList.mockRejectedValueOnce(refused());
		render(SettingsPage);
		await screen.findByText("You don't have access to collections");
		expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull();
		signalRecovered();
		await settle();
		expect(collectionsList).toHaveBeenCalledTimes(1);
	});

	it('a background refresh that answers first ends the loading line', async () => {
		await mountFailed();
		collectionsList.mockReturnValueOnce(new Promise(() => {}));
		await tryAgain();
		session.onEvent!({ type: 'collection_updated' });
		expect(await screen.findByText('Tasks')).toBeInTheDocument();
		expect(screen.queryByText('Loading collections…')).toBeNull();
	});

	it('a failed background refresh keeps the loaded list', async () => {
		render(SettingsPage);
		await screen.findByText('Tasks');
		collectionsList.mockRejectedValueOnce(down());
		session.onEvent!({ type: 'collection_updated' });
		await settle();
		expect(collectionsList).toHaveBeenCalledTimes(2);
		expect(screen.getByText('Tasks')).toBeInTheDocument();
		expect(screen.queryByText(COLLECTIONS_ERROR)).toBeNull();
	});
});
