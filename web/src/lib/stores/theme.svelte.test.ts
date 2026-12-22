import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync } from 'svelte';
import { themeStore } from './theme.svelte';
import { stubSystemScheme } from './themeMedia.fixture';

const root = document.documentElement;

beforeEach(() => root.removeAttribute('data-theme'));
afterEach(() => {
	root.removeAttribute('data-theme');
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe('themeStore', () => {
	it('is the system scheme without a choice, dark unless the system prefers light', () => {
		const system = stubSystemScheme('dark');
		expect(themeStore.current).toBe('dark');
		system.set('light');
		expect(themeStore.current).toBe('light');
	});

	it('is the chosen theme over the system scheme, and ignores an unknown attribute value', () => {
		stubSystemScheme('light');
		root.setAttribute('data-theme', 'dark');
		expect(themeStore.current).toBe('dark');
		root.setAttribute('data-theme', 'sepia');
		expect(themeStore.current).toBe('light');
	});

	it.each([[null], ['auto']])('applySaved sets no attribute for the saved value %s', (saved) => {
		stubSystemScheme('light');
		if (saved) localStorage.setItem('pad-theme', saved);
		themeStore.applySaved();
		expect(root.hasAttribute('data-theme')).toBe(false);
	});

	it('applySaved restores a valid choice', () => {
		stubSystemScheme('light');
		localStorage.setItem('pad-theme', 'dark');
		themeStore.applySaved();
		expect(root.getAttribute('data-theme')).toBe('dark');
	});

	it('toggle flips what is showing now and saves it', () => {
		const system = stubSystemScheme('dark');
		system.set('light');
		themeStore.toggle();
		expect(root.getAttribute('data-theme')).toBe('dark');
		expect(localStorage.getItem('pad-theme')).toBe('dark');
		themeStore.toggle();
		expect(root.getAttribute('data-theme')).toBe('light');
	});

	it('works with storage unavailable', () => {
		stubSystemScheme('dark');
		vi.stubGlobal('localStorage', {
			getItem: () => { throw new Error('blocked'); },
			setItem: () => { throw new Error('blocked'); }
		});
		expect(() => themeStore.applySaved()).not.toThrow();
		expect(() => themeStore.toggle()).not.toThrow();
		expect(root.getAttribute('data-theme')).toBe('light');
	});

	it('tells readers about a system change and about a toggle', async () => {
		const system = stubSystemScheme('dark');
		const seen: string[] = [];
		const stop = $effect.root(() => {
			$effect(() => {
				seen.push(themeStore.current);
			});
		});
		flushSync();
		system.set('light');
		flushSync();
		themeStore.toggle();
		await Promise.resolve();
		flushSync();
		stop();
		expect(seen).toEqual(['dark', 'light', 'dark']);
	});
});
