import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, cleanup, fireEvent, screen } from '@testing-library/svelte';
import { tick } from 'svelte';

const mocks = vi.hoisted(() => ({
	goto: vi.fn(async () => {}),
	currentSlug: '',
	workspaces: [] as { id: string; slug: string; name: string; owner_username: string }[],
	tabs: { list: vi.fn(), open: vi.fn(), close: vi.fn(), reorder: vi.fn(), update: vi.fn() },
	listDeleted: vi.fn(async () => []),
	session: vi.fn(),
	listMyInvitations: vi.fn(),
	acceptMyInvitation: vi.fn(),
}));

vi.mock('$app/navigation', () => ({ goto: mocks.goto }));
vi.mock('#lib/api/client.ts', () => ({
	PadApiError: class extends Error {},
	api: {
		auth: { session: mocks.session },
		workspaces: { tabs: mocks.tabs, listDeleted: mocks.listDeleted, restore: vi.fn() },
		members: { listMyInvitations: mocks.listMyInvitations, acceptMyInvitation: mocks.acceptMyInvitation },
	},
}));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: {
		get workspaces() { return mocks.workspaces; },
		get current() { return mocks.workspaces.find(ws => ws.slug === mocks.currentSlug) ?? null; },
		loadAll: vi.fn(async () => {}),
	},
}));

import WorkspaceSwitcher from './WorkspaceSwitcher.svelte';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { tabsStore } from '#lib/stores/tabs.svelte.ts';
import { uiStore } from '#lib/stores/ui.svelte.ts';
import { pendingInvitations } from '#lib/stores/pendingInvitations.svelte.ts';

// Svelte checks for running animations when removing a row with animate:flip.
Element.prototype.getAnimations ??= () => [];

const invitation = {
	id: 'invite-1', role: 'editor', workspace_slug: 'invited', workspace_name: 'Invited Workspace',
	workspace_owner_username: 'alice', invited_by_name: 'Alice', created_at: '2026-11-14T00:00:00Z',
};

const ws = (slug: string, name: string) => ({ id: slug, slug, name, owner_username: 'u' });
const tab = (slug: string, name: string, ephemeral = false, last_route?: string) => ({
	slug, name, owner_username: 'u', is_guest: false, ephemeral,
	position: 0, created_at: '', updated_at: '', ...(last_route ? { last_route } : {}),
});

// The real tab store rejects responses older than its last committed revision.
let revision = 0;
async function mount(openTabs: ReturnType<typeof tab>[]) {
	mocks.tabs.list.mockResolvedValueOnce({ revision: ++revision, tabs: openTabs });
	await tabsStore.load();
	render(WorkspaceSwitcher, { props: { mobile: true } });
	await fireEvent.click(document.querySelector<HTMLButtonElement>('.switcher .current')!);
	await tick();
}

const rows = () => Array.from(document.querySelectorAll<HTMLButtonElement>('.sheet-body .item[data-ws-slug]'));

beforeEach(() => {
	pendingInvitations.set([], pendingInvitations.reserve());
	mocks.listMyInvitations.mockReset().mockResolvedValue({ invitations: [], email_verified: true });
	mocks.acceptMyInvitation.mockReset().mockResolvedValue({ accepted: true });
	mocks.goto.mockClear();
	mocks.currentSlug = '';
	for (const fn of Object.values(mocks.tabs)) fn.mockReset();
	mocks.workspaces = [ws('alpha', 'Alpha'), ws('beta', 'Beta'), ws('gamma', 'Gamma'), ws('delta', 'Delta')];
	localStorage.clear();
});

afterEach(() => {
	cleanup();
	vi.restoreAllMocks();
});

describe('mobile WorkspaceSwitcher', () => {
	it('shows invitation actions in the sheet and closes it when accepting into the workspace', async () => {
		pendingInvitations.set([invitation], pendingInvitations.reserve());
		mocks.listMyInvitations.mockResolvedValue({ invitations: [invitation], email_verified: true });
		await mount([]);
		const accept = screen.getByRole('button', { name: 'Accept the invitation to Invited Workspace' });
		expect(screen.getByRole('button', { name: 'Decline the invitation to Invited Workspace' })).toBeInTheDocument();
		expect(mocks.listMyInvitations).toHaveBeenCalledTimes(1);
		mocks.tabs.open.mockResolvedValue({ revision: ++revision, tabs: [tab('invited', 'Invited Workspace', true)] });
		await fireEvent.click(accept);
		await vi.waitFor(() => expect(mocks.goto).toHaveBeenCalledWith('/alice/invited'));
		expect(mocks.acceptMyInvitation).toHaveBeenCalledWith('invite-1');
		expect(screen.queryByRole('dialog', { name: 'Switch workspace' })).not.toBeInTheDocument();
	});

	it('closes the sheet when the viewport leaves mobile, and does not reopen it on the way back', async () => {
		mocks.tabs.list.mockResolvedValueOnce({ revision: ++revision, tabs: [] });
		await tabsStore.load();
		const { rerender } = render(WorkspaceSwitcher, { props: { mobile: true } });
		await fireEvent.click(document.querySelector<HTMLButtonElement>('.switcher .current')!);
		expect(screen.getByRole('dialog', { name: 'Switch workspace' })).toBeInTheDocument();

		await rerender({ mobile: false });
		expect(screen.queryByRole('dialog', { name: 'Switch workspace' })).not.toBeInTheDocument();
		await rerender({ mobile: true });
		expect(screen.queryByRole('dialog', { name: 'Switch workspace' })).not.toBeInTheDocument();
	});

	it('shows no Invitations section when the sheet refresh returns no invitations', async () => {
		await mount([]);
		expect(mocks.listMyInvitations).toHaveBeenCalledTimes(1);
		expect(screen.queryByRole('region', { name: 'Invitations' })).not.toBeInTheDocument();
		expect(screen.queryByText('Invitations')).not.toBeInTheDocument();
	});

	it('shows open tabs in bar order, then a divider and remaining workspaces in membership order without duplicates', async () => {
		await mount([tab('gamma', 'Gamma'), tab('alpha', 'Alpha', true)]);
		expect(rows().map((row) => row.dataset.wsSlug)).toEqual(['gamma', 'alpha', 'beta', 'delta']);
		const divider = document.querySelector('.sheet-body .workspace-divider')!;
		expect(divider.previousElementSibling).toContainElement(rows()[1]);
		expect(divider.nextElementSibling).toBe(rows()[2]);
		expect(getComputedStyle(rows()[1]).fontStyle).toBe('italic');
	});

	it('omits the divider when no tabs are open', async () => {
		await mount([]);
		expect(rows().map((row) => row.dataset.wsSlug)).toEqual(['alpha', 'beta', 'gamma', 'delta']);
		expect(document.querySelector('.sheet-body .workspace-divider')).toBeNull();
	});

	it('offers close and reorder controls only for open workspaces', async () => {
		await mount([tab('alpha', 'Alpha'), tab('beta', 'Beta', true)]);
		for (const name of ['Alpha', 'Beta']) {
			expect(screen.getByRole('button', { name: `Close ${name}` })).toHaveTextContent('×');
			expect(screen.getByRole('button', { name: `Reorder ${name}` })).toBeInTheDocument();
		}
		expect(screen.queryByRole('button', { name: /^(Close|Reorder) (Gamma|Delta)$/ })).toBeNull();
	});

	it('closes a background workspace once and returns it to the other workspaces without navigating', async () => {
		mocks.currentSlug = 'alpha';
		const alpha = tab('alpha', 'Alpha');
		await mount([alpha, tab('gamma', 'Gamma')]);
		const pending = Promise.withResolvers<unknown>();
		mocks.tabs.close.mockReturnValueOnce(pending.promise);
		const close = screen.getByRole('button', { name: 'Close Gamma' });
		await fireEvent.click(close);
		await fireEvent.click(close);
		expect(mocks.tabs.close).toHaveBeenCalledExactlyOnceWith('gamma');
		expect(close).toBeInTheDocument();

		pending.resolve({ revision: ++revision, tabs: [alpha] });
		await vi.waitFor(() => expect(close).not.toBeInTheDocument());
		expect(screen.getByRole('dialog', { name: 'Switch workspace' })).toBeInTheDocument();
		expect(rows().map(row => row.dataset.wsSlug)).toEqual(['alpha', 'beta', 'gamma', 'delta']);
		expect(mocks.goto).not.toHaveBeenCalled();
	});

	it('restores the left neighbor when closing the current workspace', async () => {
		mocks.currentSlug = 'gamma';
		const alpha = tab('alpha', 'Alpha');
		const beta = tab('beta', 'Beta', false, '/u/beta/docs');
		await mount([alpha, beta, tab('gamma', 'Gamma')]);
		mocks.tabs.close.mockResolvedValueOnce({ revision: ++revision, tabs: [alpha, beta] });
		await fireEvent.click(screen.getByRole('button', { name: 'Close Gamma' }));
		expect(mocks.tabs.close).toHaveBeenCalledWith('gamma');
		await vi.waitFor(() => expect(mocks.goto).toHaveBeenCalledExactlyOnceWith('/u/beta/docs'));
		expect(screen.queryByRole('dialog', { name: 'Switch workspace' })).toBeNull();
	});

	it('goes home and highlights Add workspace after closing the last current tab', async () => {
		mocks.currentSlug = 'alpha';
		await mount([tab('alpha', 'Alpha')]);
		mocks.tabs.close.mockResolvedValueOnce({ revision: ++revision, tabs: [] });
		const highlight = vi.spyOn(uiStore, 'highlightAddWorkspace').mockImplementation(() => {});
		await fireEvent.click(screen.getByRole('button', { name: 'Close Alpha' }));
		await vi.waitFor(() => expect(highlight).toHaveBeenCalledOnce());
		expect(mocks.goto).toHaveBeenCalledExactlyOnceWith('/');
		expect(screen.queryByRole('dialog', { name: 'Switch workspace' })).toBeNull();
	});

	it('keeps the current workspace and sheet open when closing fails', async () => {
		mocks.currentSlug = 'alpha';
		await mount([tab('alpha', 'Alpha')]);
		mocks.tabs.close.mockRejectedValueOnce(new Error('offline'));
		const close = screen.getByRole('button', { name: 'Close Alpha' });
		await fireEvent.click(close);
		await tick();
		expect(mocks.tabs.close).toHaveBeenCalledWith('alpha');
		expect(close).toBeInTheDocument();
		expect(mocks.goto).not.toHaveBeenCalled();
	});

	it('skips navigation if the identity changes during a close', async () => {
		mocks.currentSlug = 'alpha';
		await mount([tab('alpha', 'Alpha')]);
		mocks.tabs.close.mockResolvedValueOnce({ revision: ++revision, tabs: [] });
		vi.spyOn(authStore, 'identityFence').mockReturnValue(() => false);
		await fireEvent.click(screen.getByRole('button', { name: 'Close Alpha' }));
		await tick();
		expect(mocks.goto).not.toHaveBeenCalled();
	});

	function dropReversed(id: string) {
		const items = tabsStore.tabs.map(t => ({ ...t, id: t.slug })).reverse();
		const info = { id, trigger: 'droppedIntoZone', source: 'pointer' };
		return fireEvent(screen.getByRole('list', { name: 'Open workspaces' }),
			new CustomEvent('finalize', { detail: { items, info } }));
	}

	it.each(['alpha', 'beta'])('saves the new order when dragging %s and pins only a dragged ephemeral tab', async id => {
		const alpha = tab('alpha', 'Alpha');
		const beta = tab('beta', 'Beta', true);
		await mount([alpha, beta]);
		mocks.tabs.reorder.mockResolvedValueOnce({ revision: ++revision, tabs: [beta, alpha] });
		mocks.tabs.update.mockResolvedValueOnce({ revision: ++revision, tabs: [{ ...beta, ephemeral: false }, alpha] });
		await dropReversed(id);
		await fireEvent.click(rows()[0]);
		expect(mocks.goto).not.toHaveBeenCalled();
		expect(mocks.tabs.reorder).toHaveBeenCalledExactlyOnceWith(['beta', 'alpha']);
		if (id === 'beta') {
			await vi.waitFor(() => expect(mocks.tabs.update).toHaveBeenCalledExactlyOnceWith('beta', { pin: true }));
		} else {
			expect(mocks.tabs.update).not.toHaveBeenCalled();
		}
	});

	it('keeps a drop visible during the write and restores the latest store order on failure', async () => {
		const alpha = tab('alpha', 'Alpha');
		const beta = tab('beta', 'Beta', true);
		await mount([alpha, beta]);
		const pending = Promise.withResolvers<never>();
		mocks.tabs.reorder.mockReturnValueOnce(pending.promise);
		await dropReversed('beta');
		mocks.tabs.list.mockResolvedValueOnce({ revision: ++revision, tabs: [alpha, beta] });
		await tabsStore.load();
		await tick();
		expect(rows()[0].dataset.wsSlug).toBe('beta');
		pending.reject(new Error('offline'));
		await vi.waitFor(() => expect(rows()[0].dataset.wsSlug).toBe('alpha'));
		expect(mocks.tabs.update).not.toHaveBeenCalled();
	});

	it('shows only the next identity\'s open workspaces when the previous identity\'s reorder never settles', async () => {
		mocks.session.mockResolvedValueOnce({ user: { id: 'user-a', role: 'member' } });
		await authStore.load();
		await mount([tab('alpha', 'Alpha'), tab('beta', 'Beta')]);
		mocks.tabs.reorder.mockReturnValueOnce(new Promise(() => {}));
		await dropReversed('beta');
		authStore.clear();
		await tick();
		mocks.tabs.list.mockResolvedValueOnce({ revision: 1, tabs: [tab('gamma', 'Gamma')] });
		await tabsStore.load();
		await tick();
		const open = Array.from(document.querySelectorAll<HTMLButtonElement>('.open-row .item'));
		expect(open.map(row => row.dataset.wsSlug)).toEqual(['gamma']);
	});

	it('reorders from the keyboard handle and resumes store updates after dropping', async () => {
		const alpha = tab('alpha', 'Alpha');
		const beta = tab('beta', 'Beta');
		await mount([alpha, beta]);
		mocks.tabs.reorder.mockResolvedValueOnce({ revision: ++revision, tabs: [beta, alpha] });
		const handle = screen.getByRole('button', { name: 'Reorder Alpha' });
		handle.focus();
		await fireEvent.keyDown(handle, { key: ' ' });
		await fireEvent.keyDown(document.activeElement!, { key: 'ArrowDown' });
		await vi.waitFor(() => expect(mocks.tabs.reorder).toHaveBeenCalledWith(['beta', 'alpha']));
		await fireEvent.keyDown(document.activeElement!, { key: 'Enter' });
		mocks.tabs.list.mockResolvedValueOnce({ revision: ++revision, tabs: [alpha, beta] });
		await tabsStore.load();
		await tick();
		expect(rows()[0].dataset.wsSlug).toBe('alpha');
	});

	it('an already-open tab only navigates: tapping an ephemeral one does not keep it', async () => {
		await mount([tab('alpha', 'Alpha'), tab('beta', 'Beta', true, '/u/beta/docs')]);
		await fireEvent.click(rows()[1]);
		await tick();
		expect(mocks.tabs.open).not.toHaveBeenCalled();
		expect(mocks.goto).toHaveBeenCalledWith('/u/beta/docs');
	});

	it('opens a workspace from the rest as a durable tab before restoring its route', async () => {
		await mount([tab('alpha', 'Alpha')]);
		mocks.tabs.open.mockResolvedValueOnce({ revision: ++revision, tabs: [tab('alpha', 'Alpha'), tab('beta', 'Beta', false, '/u/beta/docs')] });
		await fireEvent.click(rows()[1]);
		await tick();
		expect(mocks.tabs.open).toHaveBeenCalledWith('beta', false);
		expect(mocks.goto).toHaveBeenCalledWith('/u/beta/docs');
	});
});


it('offers Create workspace in the phone switcher and opens the create modal', async () => {
	const create = vi.spyOn(uiStore, 'openCreateWorkspace');
	await mount([]);
	await fireEvent.click(screen.getByRole('button', { name: /Create workspace/i }));
	expect(create).toHaveBeenCalledTimes(1);
	create.mockRestore();
});

it.each([1, 4])('formats the workspace card role and %i workspace count separately', async count => {
	mocks.workspaces = Array.from({ length: count }, (_, i) => ws(String(i), 'Workspace'));
	render(WorkspaceSwitcher, { mobile: true, card: true, current: { ...ws('alpha', 'Alpha'), is_guest: true } as never });
	expect(document.querySelector('.workspace-meta small')).toHaveTextContent(`Guest · ${count} ${count === 1 ? 'workspace' : 'workspaces'}`);
});
