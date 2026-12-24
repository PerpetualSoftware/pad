import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import { localIndex } from '#lib/stores/localIndex.svelte.ts';
import { api } from '#lib/api/client.ts';
import { page } from '$app/state';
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
		members: { list: vi.fn(async () => ({ members: [], invitations: [] })) }
	},
	isPlanLimitError: () => false,
	planLimitMessage: () => '',
	PadApiError: class extends Error {}
}));
vi.mock('$app/state', async () => ({ page: (await import('../../../../test/mocks/reactivePage.svelte')).page }));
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

// SvelteKit keeps its history index, navigation index and page.state in history.state.
const KIT_STATE = { 'sveltekit:history': 3, 'sveltekit:navigation': 7, marker: 'x' };

beforeEach(() => {
	resetEpoch();
	writeUserId('u1');
	page.params = { username: 'dave', workspace: 'ws' };
	history.replaceState(KIT_STATE, '', '/dave/ws/settings#general');
});
afterEach(() => {
	cleanup();
	localIndex.leaveSupportView('ws');
	history.replaceState(null, '', '/');
});

describe('BUG-4373: the settings tab hash keeps SvelteKit history state', () => {
	it('switching tabs writes the hash and leaves history.state as it was', async () => {
		render(SettingsPage);
		const members = await screen.findByRole('tab', { name: /Members/ });
		expect(history.state).toEqual(KIT_STATE);
		await fireEvent.click(members);
		expect(window.location.hash).toBe('#members');
		expect(window.location.pathname).toBe('/dave/ws/settings');
		expect(history.state).toEqual(KIT_STATE);
	});
});

it('opens Members and scrolls to support access after owner membership resolves', async () => {
	history.replaceState(KIT_STATE, '', '/dave/ws/settings#support-access');
	const scroll = vi.fn();
	const original = HTMLElement.prototype.scrollIntoView;
	HTMLElement.prototype.scrollIntoView = scroll;
	try {
		render(SettingsPage);
		expect(await screen.findByRole('heading', { name: 'Support access' })).toBeVisible();
		expect(screen.getByRole('tab', { name: /Members/ })).toHaveAttribute('aria-selected', 'true');
		expect(scroll).toHaveBeenCalled();
	} finally {
		HTMLElement.prototype.scrollIntoView = original;
	}
});

it('does not load owner grants or offer a retry for an uncovered support page', async () => {
	vi.mocked(api.workspaces.me).mockResolvedValueOnce({
		role: 'viewer', collection_access: 'all', visible_collection_ids: [], full_access_collection_ids: [],
		collection_grants: [], item_grants: [], support_view: { expires_at: new Date(Date.now() + 60000).toISOString() }
	});
	vi.mocked(api.workspaces.supportAccess.get).mockClear();
	history.replaceState(KIT_STATE, '', '/dave/ws/settings#apps');
	render(SettingsPage);
	expect(await screen.findByText('Support access does not cover this page.')).toBeVisible();
	expect(screen.queryByRole('button', { name: /Try again|Retry/ })).toBeNull();
	expect(api.workspaces.supportAccess.get).not.toHaveBeenCalled();
});
