import { page } from '$app/state';
import { it, expect, vi, afterEach } from 'vitest';
import { render, cleanup, screen } from '@testing-library/svelte';
import { createRawSnippet } from 'svelte';
vi.mock('#lib/stores/auth.svelte.ts', () => ({ authStore: { load: async () => ({ authenticated: true }), onIdentityChange: () => () => {} } }));
vi.mock('#lib/stores/breakpoint.svelte.ts', () => ({ viewport: { isMobile: false } }));
import Layout from './+layout.svelte';
afterEach(cleanup);
it('renders its content without a second nav or main on desktop', async () => {
	render(Layout, { children: createRawSnippet(() => ({ render: () => '<p>Account content</p>' })) });
	expect(await screen.findByText('Account content')).toBeTruthy();
	expect(document.querySelector('.console-nav')).toBeNull();
	expect(document.querySelector('main')).toBeNull();
});

it.each(['/', '/needs', '/agenda'])('splits %s only for a complete pane URL', async path => {
	const children = createRawSnippet(() => ({ render: () => '<p>Content</p>' }));
	for (const [query, split] of [['item=X&item_in=a/b/c', true], ['item=X&item_in=a/b', false], ['item_in=a/b/c', false]] as const) {
		page.url = new URL(`${path}?${query}`, 'http://localhost/');
		const view = render(Layout, { children });
		const main = (await screen.findByText('Content')).closest('.console-main')!;
		expect(main.classList.contains('split')).toBe(split);
		await view.unmount();
	}
});
