import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, render } from '@testing-library/svelte';
import { tick } from 'svelte';
import { resetAll, setBindings } from '#lib/keybindings/bindings.svelte.ts';
import { modKeyLabel } from '#lib/utils/platform.ts';
import Sidebar from './Sidebar.svelte';

vi.mock('#lib/api/client.ts', () => ({
	api: { health: async () => ({ version: 'dev' }), collections: { list: async () => [] } },
	isPlanLimitError: () => false,
	planLimitMessage: () => ''
}));

afterEach(() => {
	cleanup();
	resetAll();
	localStorage.clear();
});

it('updates the sidebar hints on remap and removes them when unbound', async () => {
	const { getByRole } = render(Sidebar);
	const hide = getByRole('button', { name: 'Hide sidebar' });
	const search = getByRole('button', { name: /Search/ });

	setBindings('toggle-chrome', ['Mod+g']);
	setBindings('open-search', ['Mod+p']);
	await tick();
	expect(hide.title).toBe(`Hide sidebar (${modKeyLabel('G')} hides both bars)`);
	expect(search.querySelector('kbd')).toHaveTextContent(modKeyLabel('P'));

	setBindings('toggle-chrome', []);
	setBindings('open-search', []);
	await tick();
	expect(hide.title).toBe('Hide sidebar');
	expect(search.querySelector('kbd')).toBeNull();
});
