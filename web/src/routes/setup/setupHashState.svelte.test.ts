import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render } from '@testing-library/svelte';

vi.mock('#lib/api/client.ts', () => ({
	PadApiError: class extends Error { code = ''; },
	api: { auth: { bootstrap: vi.fn(async () => ({})) } }
}));
vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		cloudMode: false,
		user: null,
		ensureLoaded: async () => ({ authenticated: false, setup_required: true, setup_method: 'token' }),
		load: async () => {}
	}
}));
vi.mock('$app/navigation', () => ({ goto: vi.fn(async () => {}) }));

import SetupPage from './+page.svelte';

// SvelteKit keeps its history index, navigation index and page.state in history.state.
const KIT_STATE = { 'sveltekit:history': 3, 'sveltekit:navigation': 7, marker: 'x' };

afterEach(() => {
	cleanup();
	history.replaceState(null, '', '/');
});

describe('BUG-4373: the setup token scrub keeps SvelteKit history state', () => {
	it.each([
		['/setup#token=s3cret', '/setup', ''],
		['/setup?next=%2Fdave%2Fws#token=s3cret', '/setup', '?next=%2Fdave%2Fws']
	])('%s scrubs the fragment and leaves history.state as it was', (start, pathname, search) => {
		history.replaceState(KIT_STATE, '', start);
		render(SetupPage);
		expect(window.location.hash).toBe('');
		expect(window.location.pathname).toBe(pathname);
		expect(window.location.search).toBe(search);
		expect(history.state).toEqual(KIT_STATE);
	});
});
