import { describe, expect, it, vi, afterEach, beforeEach } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';

/**
 * BUG-5294: a workspace with no roles and no items to show answers an empty
 * lane list. The page offers the first role to an owner instead of failing.
 */
vi.mock('$app/state', async () => ({ page: (await import('../../../../test/mocks/reactivePage.svelte')).page }));
vi.mock('#lib/stores/toast.svelte.ts', () => ({
	toastStore: { show: () => 'id', dismiss: () => {}, get toasts() { return []; } },
	quietExternalToasts: () => false,
}));
vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		identityEpoch: 0,
		userId: 'u1',
		user: { id: 'u1', name: 'A', email: 'a@example.com' },
		session: { user: { id: 'u1' } },
		identityFence: () => () => true,
		onIdentityChange: () => () => {},
		clear: () => {},
	},
}));
vi.mock('#lib/api/client.ts', () => ({
	api: {
		agentRoles: { board: vi.fn(async () => ({ lanes: [] })) },
		auth: { session: vi.fn(async () => ({ authenticated: true, user: { id: 'u1' } })) },
	},
	isPlanLimitError: () => false,
	planLimitMessage: () => '',
}));

const membership = vi.hoisted(() => ({ role: 'owner' }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: {
		get isOwner() { return membership.role === 'owner'; },
		get currentRole() { return membership.role; },
		get current() { return { id: 'ws1', slug: 'ws', name: 'WS' }; },
		get currentMembership() { return { role: membership.role, collection_grants: [], item_grants: [] }; },
		canEditCollection: () => true,
		canEditItem: () => true,
		setCurrent: vi.fn(async () => {}),
	},
}));
vi.mock('#lib/stores/collections.svelte.ts', () => ({
	collectionStore: { get collections() { return []; }, loadCollections: vi.fn(async () => {}) },
}));
vi.mock('#lib/stores/ui.svelte.ts', () => ({
	uiStore: {
		registerCollectionSearch: () => {},
		unregisterCollectionSearch: () => {},
		onNavigate: () => () => {},
	},
}));

import { page } from '$app/state';
import { api } from '#lib/api/client.ts';
import { signalRecovered, __resetConnectivityForTests } from '#lib/services/connectivity.svelte.ts';
import RolesPage from './+page.svelte';

function mountAs(role: string) {
	membership.role = role;
	page.params = { username: 'dave', workspace: 'alpha' };
	page.url = new URL('http://localhost/dave/alpha/roles');
	return render(RolesPage);
}

describe('the roles board with no lanes (BUG-5294)', () => {
	afterEach(cleanup);

	it('offers an owner the first role, and the button opens the create dialog', async () => {
		mountAs('owner');
		await waitFor(() => expect(document.body.textContent).toContain('No roles configured'));
		expect(document.body.textContent).not.toContain('Failed to load');
		expect(document.getElementById('roles-dialog-title')).toBeNull();

		await fireEvent.click(screen.getByRole('button', { name: 'Create your first role' }));
		await waitFor(() => expect(document.getElementById('roles-dialog-title')?.textContent).toBe('New Role'));
	});

	it('shows an editor the empty board without the create button', async () => {
		mountAs('editor');
		await waitFor(() => expect(document.body.textContent).toContain('No roles configured'));
		expect(document.body.textContent).not.toContain('Failed to load');
		expect(screen.queryByRole('button', { name: 'Create your first role' })).toBeNull();
	});
});

describe('the roles board after a failed load', () => {
	const board = vi.mocked(api.agentRoles.board);
	beforeEach(() => {
		board.mockClear();
		__resetConnectivityForTests();
	});
	afterEach(cleanup);

	it('reloads once when the connection returns', async () => {
		board.mockRejectedValueOnce(new Error('Service unavailable'));
		mountAs('owner');
		await screen.findByText('Service unavailable');
		signalRecovered();
		await waitFor(() => expect(document.body.textContent).toContain('No roles configured'));
		expect(board).toHaveBeenCalledTimes(2);
	});

	it('leaves a healthy board alone', async () => {
		mountAs('owner');
		await waitFor(() => expect(document.body.textContent).toContain('No roles configured'));
		signalRecovered();
		await new Promise((r) => setTimeout(r, 20));
		expect(board).toHaveBeenCalledTimes(1);
	});

	it('does not ask again after a refusal', async () => {
		board.mockRejectedValueOnce(Object.assign(new Error('Forbidden'), { code: 'forbidden' }));
		mountAs('owner');
		await screen.findByText('Forbidden');
		signalRecovered();
		await new Promise((r) => setTimeout(r, 20));
		expect(board).toHaveBeenCalledTimes(1);
	});
});
