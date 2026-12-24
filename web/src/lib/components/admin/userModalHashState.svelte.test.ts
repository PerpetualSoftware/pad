import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';

const adminFetchMock = vi.hoisted(() => vi.fn<(path: string) => Promise<any>>());
vi.mock('#lib/stores/admin.svelte.ts', () => ({
	adminFetch: (path: string) => adminFetchMock(path)
}));

const { default: UserModal } = await import('./UserModal.svelte');

// SvelteKit keeps its history index, navigation index and page.state in history.state.
const KIT_STATE = { 'sveltekit:history': 3, 'sveltekit:navigation': 7, marker: 'x' };

let host: HTMLElement;
let app: Record<string, unknown> | null = null;

beforeEach(() => {
	host = document.createElement('div');
	document.body.appendChild(host);
	adminFetchMock.mockReset();
	adminFetchMock.mockImplementation(() => new Promise(() => {}));
	history.replaceState(KIT_STATE, '', '/settings/admin?q=a#keep=1');
});
afterEach(() => {
	if (app) unmount(app as never);
	app = null;
	host.remove();
	history.replaceState(null, '', '/');
});

describe('BUG-4373: the admin user modal tab hash keeps SvelteKit history state', () => {
	it('selecting a tab writes tab= into the hash and leaves history.state as it was', async () => {
		app = mount(UserModal, {
			target: host,
			props: { user: { id: 'u1', email: 'u@x.test', name: 'U' } as never, open: true, onClose: () => {} }
		}) as Record<string, unknown>;
		flushSync();
		await tick();
		const tab = document.getElementById('user-modal-tab-workspaces') as HTMLButtonElement;
		expect(tab).not.toBeNull();
		expect(history.state).toEqual(KIT_STATE);
		tab.click();
		flushSync();
		expect(window.location.pathname).toBe('/settings/admin');
		expect(window.location.search).toBe('?q=a');
		expect(new URLSearchParams(window.location.hash.slice(1)).get('tab')).toBe('workspaces');
		expect(new URLSearchParams(window.location.hash.slice(1)).get('keep')).toBe('1');
		expect(history.state).toEqual(KIT_STATE);
	});
});
