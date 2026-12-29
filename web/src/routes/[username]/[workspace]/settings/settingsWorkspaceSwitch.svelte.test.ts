import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { flushSync, tick } from 'svelte';
import { page } from '$app/state';
import { api } from '#lib/api/client.ts';
import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
import SettingsPage from './+page.svelte';

// TASK-5426: the route component is reused across workspaces, so a save that answers after the
// user moved on must not write the workspace it was made in over the one on screen.
const BOB = { user_id: 'u2', user_name: 'Bob', user_email: 'bob@x.test', role: 'editor' };
const ws = (slug: string) => ({ id: slug, slug, name: slug, context: { stack: { languages: [slug] } } });

vi.mock('#lib/api/client.ts', () => ({
	api: {
		workspaces: { get: vi.fn(), me: vi.fn(), list: vi.fn(async () => []), update: vi.fn() },
		collections: { list: vi.fn(async () => []) },
		members: { list: vi.fn(), updateRole: vi.fn() }
	},
	isPlanLimitError: () => false,
	planLimitMessage: () => '',
	PadApiError: class extends Error {}
}));
vi.mock('$app/state', async () => ({ page: (await import('../../../../test/mocks/reactivePage.svelte')).page }));
vi.mock('#lib/services/sse.svelte.ts', () => ({ sseService: { onItemEvent: () => () => {} } }));
vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: { identityEpoch: 0, userId: 'u1', identityFence: () => () => true, onIdentityChange: () => () => {} }
}));

beforeEach(() => {
	vi.mocked(api.workspaces.get).mockImplementation((async (slug: string) => ws(slug)) as never);
	vi.mocked(api.workspaces.me).mockResolvedValue({ role: 'owner', collection_grants: [], item_grants: [] } as never);
	vi.mocked(api.members.list).mockResolvedValue({ members: [BOB], invitations: [] } as never);
	page.params = { username: 'dave', workspace: 'a' };
});
afterEach(() => {
	cleanup();
	window.location.hash = '';
});

async function settle() {
	for (let i = 0; i < 10; i++) { await Promise.resolve(); await tick(); }
}
async function moveToB() {
	page.params = { username: 'dave', workspace: 'b' };
	flushSync();
	await waitFor(() => expect(workspaceStore.current?.slug).toBe('b'));
	await settle();
}

it('a context save that answers after the move leaves the new workspace selected and its context shown', async () => {
	let answer!: (v: unknown) => void;
	vi.mocked(api.workspaces.update).mockReturnValueOnce(new Promise((res) => { answer = res; }) as never);
	window.location.hash = '';
	render(SettingsPage);
	await fireEvent.click(await screen.findByRole('button', { name: 'Save Context' }));
	expect(api.workspaces.update).toHaveBeenCalledWith('a', expect.anything());
	await moveToB();
	answer(ws('a'));
	await settle();
	expect(workspaceStore.current?.slug).toBe('b');
	const save = await screen.findByRole('button', { name: 'Save Context' });
	expect((save as HTMLButtonElement).disabled).toBe(false);
	const shown = [...document.querySelectorAll('textarea')].map((t) => t.value).join();
	expect(shown).toContain('"b"');
	expect(shown).not.toContain('"a"');
});

it('a role change that answers after the move does not change the same person in the new workspace', async () => {
	let answer!: (v: unknown) => void;
	vi.mocked(api.members.updateRole).mockReturnValueOnce(new Promise((res) => { answer = res; }) as never);
	window.location.hash = '#members';
	render(SettingsPage);
	await screen.findByText('Bob');
	const role = () => screen.getByRole('combobox', { name: 'Role for Bob' }) as HTMLSelectElement;
	await fireEvent.change(role(), { target: { value: 'viewer' } });
	expect(api.members.updateRole).toHaveBeenCalledWith('a', 'u2', 'viewer');
	await moveToB();
	await screen.findByText('Bob');
	answer({});
	await settle();
	expect(role().value).toBe('editor');
});

// BUG-5568: the store resolves a workspace from its list, so a save has to reach the list too.
const contextBox = () => document.querySelector<HTMLTextAreaElement>('#workspace-context');
const saved = { ...ws('a'), context: { stack: { languages: ['saved'] } } };
async function editContextInA() {
	vi.mocked(api.workspaces.list).mockResolvedValueOnce([ws('a'), ws('b')] as never);
	await workspaceStore.loadAll();
	window.location.hash = '';
	render(SettingsPage);
	await waitFor(() => expect(contextBox()?.value).toContain('"a"'));
	await fireEvent.input(contextBox()!, { target: { value: JSON.stringify(saved.context) } });
	await fireEvent.click(screen.getByRole('button', { name: 'Save Context' }));
	expect(api.workspaces.update).toHaveBeenLastCalledWith('a', { context: saved.context });
}
async function returnToA() {
	page.params = { username: 'dave', workspace: 'a' };
	flushSync();
	await waitFor(() => expect(workspaceStore.current?.slug).toBe('a'));
	await settle();
	await waitFor(() => expect(contextBox()).not.toBeNull());
}

it('a saved context is still shown after going to another workspace and back', async () => {
	vi.mocked(api.workspaces.update).mockResolvedValueOnce(saved as never);
	await editContextInA();
	await settle();
	await moveToB();
	await returnToA();
	expect(contextBox()?.value).toContain('"saved"');
});

it('a context save that answers after the move is shown on return, and does not select its workspace', async () => {
	let answer!: (v: unknown) => void;
	vi.mocked(api.workspaces.update).mockReturnValueOnce(new Promise((res) => { answer = res; }) as never);
	await editContextInA();
	await moveToB();
	answer(saved);
	await settle();
	expect(workspaceStore.current?.slug).toBe('b');
	expect(contextBox()?.value).toContain('"b"');
	await returnToA();
	expect(contextBox()?.value).toContain('"saved"');
});
