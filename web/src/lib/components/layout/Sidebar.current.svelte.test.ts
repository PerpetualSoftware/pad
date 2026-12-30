import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, render } from '@testing-library/svelte';
import { tick } from 'svelte';
import { page } from '$app/state';
import Sidebar from './Sidebar.svelte';

vi.mock('$app/state', async () => import('../../../test/mocks/app-state-reactive.svelte'));
vi.mock('#lib/stores/auth.svelte.ts', async (original) => {
	const { authStore } = await original<typeof import('#lib/stores/auth.svelte.ts')>();
	return { authStore: { ...authStore, authenticated: true } };
});
vi.mock('#lib/stores/chatSetting.svelte.ts', () => ({ chatSetting: { enabled: true } }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: { current: { slug: 'ws', owner_username: 'u' }, canEditCollection: () => true },
}));
vi.mock('#lib/stores/collections.svelte.ts', () => {
	const collections = [
		{ id: '1', slug: 'tasks', name: 'Tasks' },
		{ id: '2', slug: 'guides', name: 'Guides', traits: '{"bootstrap_include":["body"]}' },
	];
	return { collectionStore: { collections, collectionsFor: () => collections, collectionsStatusFor: () => 'ready' } };
});
vi.mock('#lib/api/client.ts', () => ({
	api: { health: async () => ({ version: 'dev' }) }, isPlanLimitError: () => false, planLimitMessage: () => '',
}));

afterEach(cleanup);

it('marks only the current sidebar link, including both kinds of collection and Chat', async () => {
	const { container } = render(Sidebar);
	const paths = ['', '/insights', '/graph', '/roles', '/activity', '/starred', '/tags', '/tasks', '/guides', '/library']
		.map(suffix => '/u/ws' + suffix);
	paths.push('/messages');
	await tick();
	const links = [...container.querySelectorAll('.collection-nav a.nav-item, nav[aria-label="You"] a[href="/messages"]')];
	expect(links.map(a => a.getAttribute('href')).sort()).toEqual(paths.sort());
	for (const path of paths) {
		page.url = new URL(path, 'http://localhost');
		await tick();
		for (const link of links) {
			const href = link.getAttribute('href');
			expect(link.getAttribute('aria-current'), `${href} on ${path}`).toBe(href === path ? 'page' : null);
		}
	}
});
