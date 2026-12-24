// The root layout pins a theme only when the user has chosen one.
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { cleanup, render } from '@testing-library/svelte';
import { createRawSnippet, tick } from 'svelte';

vi.mock('#lib/api/client.ts', () => {
	const never = () => new Promise(() => {});
	return {
		api: new Proxy({}, { get: () => new Proxy({}, { get: () => never }) }),
		setAccessRevokedHandler: () => {},
		setIdentityProvider: () => {},
		setReturnPathProvider: () => {},
		setRateLimitHandler: () => {},
		setDatabaseBusyHandler: () => {},
		setNetworkUnreachableHandler: () => {},
		isPlanLimitError: () => false,
		planLimitMessage: () => ''
	};
});

import Layout from './+layout.svelte';
import { stubSystemScheme } from '#lib/stores/themeMedia.fixture.ts';

const root = document.documentElement;
const children = createRawSnippet(() => ({ render: () => `<div>child</div>` }));

beforeEach(() => {
	root.removeAttribute('data-theme');
	stubSystemScheme('light');
});
afterEach(() => {
	cleanup();
	root.removeAttribute('data-theme');
	vi.unstubAllGlobals();
});

it('sets no theme attribute on a light device without a saved choice', async () => {
	render(Layout, { props: { children } });
	await tick();
	expect(root.hasAttribute('data-theme')).toBe(false);
});

it('restores a saved choice', async () => {
	localStorage.setItem('pad-theme', 'dark');
	render(Layout, { props: { children } });
	await tick();
	expect(root.getAttribute('data-theme')).toBe('dark');
});
