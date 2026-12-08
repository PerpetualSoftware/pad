import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import { page } from '$app/state';
import { resetEpoch, writeUserId } from '../../../../test/identityEpochMock.svelte';
import SettingsPage from './+page.svelte';

vi.mock('$lib/api/client', () => ({
	api: {
		workspaces: {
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
vi.mock('$lib/services/sse.svelte', () => ({ sseService: { onItemEvent: () => () => {} } }));
vi.mock('$lib/stores/auth.svelte', async () => {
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
