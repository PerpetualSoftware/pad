// Runs in the jsdom vitest project (filename ends `.svelte.test.ts`).
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import {
	STORAGE_KEY,
	createKeybindingsStore,
	keybindings,
	effective,
	setBindings,
	reset,
	resetAll,
	conflicts,
	actionForCombo,
	installStorageSync
} from './bindings.svelte';
import type { ActionDef } from './actions';

beforeEach(() => {
	localStorage.clear();
	keybindings.reload();
});

afterEach(() => {
	resetAll();
	vi.restoreAllMocks();
});

describe('keybindings store', () => {
	it('returns defaults when storage is empty', () => {
		expect(effective('open-search')).toEqual(['Mod+k']);
		expect(effective('toggle-chrome')).toEqual(['Mod+\\']);
		expect(effective('quick-add')).toEqual(['c', 'Mod+n']);
		expect(effective('filter-list')).toEqual(['Mod+f']);
		expect(effective('show-shortcuts')).toEqual(['?']);
		expect(conflicts()).toEqual([]);
	});

	it.each([
		['palette-go-to', '42 / TASK-42, Enter'],
		['cancel-editing', 'Escape']
	])('keeps %s out of remapping and dispatch', (id, combo) => {
		expect(setBindings(id, ['Mod+g'])).toEqual({ ok: false, reason: 'refused' });
		expect(actionForCombo(combo)).toBeUndefined();
	});

	it('stores overrides and reads them back', () => {
		const res = setBindings('toggle-chrome', ['Mod+Shift+b']);
		expect(res).toEqual({ ok: true });
		expect(effective('toggle-chrome')).toEqual(['Mod+Shift+b']);
		expect(actionForCombo('Mod+Shift+b')).toBe('toggle-chrome');
		expect(actionForCombo('Mod+\\')).toBeUndefined();

		const stored = JSON.parse(localStorage.getItem(STORAGE_KEY) || '{}');
		expect(stored).toEqual({ v: 1, bindings: { 'toggle-chrome': ['Mod+Shift+b'] } });

		reset('toggle-chrome');
		expect(effective('toggle-chrome')).toEqual(['Mod+\\']);
	});

	it('treats an empty list as unbound', () => {
		expect(setBindings('open-search', [])).toEqual({ ok: true });
		expect(effective('open-search')).toEqual([]);
		expect(actionForCombo('Mod+k')).toBeUndefined();

		keybindings.reload();
		expect(effective('open-search')).toEqual([]);
	});

	it('ignores __proto__, constructor, and unknown ids on read, and preserves unknown ids on write', () => {
		localStorage.setItem(
			STORAGE_KEY,
			'{"v":1,"bindings":{"__proto__":["Mod+j"],"constructor":["Mod+m"],"future-action":["Mod+p"],"open-search":["Mod+j"]}}'
		);
		keybindings.reload();

		expect(effective('open-search')).toEqual(['Mod+j']);
		expect(effective('__proto__')).toEqual([]);
		expect(effective('constructor')).toEqual([]);
		expect(effective('future-action')).toEqual([]);
		expect(actionForCombo('Mod+p')).toBeUndefined();

		expect(setBindings('toggle-chrome', ['Mod+Shift+b'])).toEqual({ ok: true });
		const raw = localStorage.getItem(STORAGE_KEY) ?? '';
		const parsed = JSON.parse(raw);
		expect(parsed.bindings['future-action']).toEqual(['Mod+p']);
		expect(parsed.bindings['toggle-chrome']).toEqual(['Mod+Shift+b']);
		expect(Object.hasOwn(parsed.bindings, '__proto__')).toBe(false);
		expect(Object.hasOwn(parsed.bindings, 'constructor')).toBe(false);
	});

	it('drops refused and unparseable combos on read and refuses them on setBindings', () => {
		localStorage.setItem(
			STORAGE_KEY,
			JSON.stringify({
				v: 1,
				bindings: {
					'open-search': ['Mod+w', 'not-a-combo', 'Mod+j'],
					'toggle-chrome': ['Mod+[']
				}
			})
		);
		keybindings.reload();

		expect(effective('open-search')).toEqual(['Mod+j']);
		expect(effective('toggle-chrome')).not.toContain('Mod+[');

		expect(setBindings('open-search', ['Mod+w'])).toEqual({ ok: false, reason: 'refused' });
		expect(setBindings('open-search', ['j'])).toEqual({ ok: false, reason: 'refused' });
		expect(setBindings('open-search', ['Mod+['])).toEqual({ ok: false, reason: 'refused' });
		expect(setBindings('open-search', ['garbage'])).toEqual({ ok: false, reason: 'invalid' });
		expect(setBindings('does-not-exist', ['Mod+j'])).toEqual({
			ok: false,
			reason: 'unknown-action'
		});
	});

	it('refuses more than 4 bindings per action', () => {
		expect(
			setBindings('open-search', ['Mod+j', 'Mod+p', 'Mod+o', 'Mod+g', 'Mod+h'])
		).toEqual({ ok: false, reason: 'too-many' });
		expect(setBindings('open-search', ['Mod+j', 'Mod+p', 'Mod+o', 'Mod+g'])).toEqual({
			ok: true
		});
		expect(effective('open-search')).toEqual(['Mod+j', 'Mod+p', 'Mod+o', 'Mod+g']);
	});

	it('maps legacyIds to the current action id on read', () => {
		const actions: ActionDef[] = [
			{
				id: 'open-search',
				label: 'Search',
				group: 'Global',
				defaults: ['Mod+k'],
				scope: 'global',
				remappable: true,
				allowInInput: true,
				legacyIds: ['command-palette']
			}
		];
		localStorage.setItem(
			STORAGE_KEY,
			JSON.stringify({ v: 1, bindings: { 'command-palette': ['Mod+p'] } })
		);
		const store = createKeybindingsStore(actions);
		expect(store.effective('open-search')).toEqual(['Mod+p']);
		expect(store.actionForCombo('Mod+p')).toBe('open-search');
	});

	it('reloads overrides on cross-tab storage events', () => {
		const cleanup = installStorageSync();
		try {
			localStorage.setItem(
				STORAGE_KEY,
				JSON.stringify({ v: 1, bindings: { 'open-search': ['Mod+p'] } })
			);
			window.dispatchEvent(new StorageEvent('storage', { key: STORAGE_KEY }));
			expect(effective('open-search')).toEqual(['Mod+p']);
		} finally {
			cleanup();
		}
	});

	it('keeps working in memory when localStorage throws', () => {
		vi.spyOn(localStorage, 'getItem').mockImplementation(() => {
			throw new Error('blocked');
		});
		vi.spyOn(localStorage, 'setItem').mockImplementation(() => {
			throw new Error('blocked');
		});
		vi.spyOn(localStorage, 'removeItem').mockImplementation(() => {
			throw new Error('blocked');
		});

		keybindings.reload();
		expect(effective('open-search')).toEqual(['Mod+k']);
		expect(setBindings('open-search', ['Mod+p'])).toEqual({ ok: true });
		expect(effective('open-search')).toEqual(['Mod+p']);
	});

	it('ignores payloads over 16 KB or with wrong version', () => {
		const huge = JSON.stringify({
			v: 1,
			bindings: { 'open-search': ['Mod+p'], pad: 'x'.repeat(17 * 1024) }
		});
		localStorage.setItem(STORAGE_KEY, huge);
		keybindings.reload();
		expect(effective('open-search')).toEqual(['Mod+k']);

		localStorage.setItem(
			STORAGE_KEY,
			JSON.stringify({ v: 2, bindings: { 'open-search': ['Mod+p'] } })
		);
		keybindings.reload();
		expect(effective('open-search')).toEqual(['Mod+k']);
	});

	it('reports conflicts between remappable actions and lets user bindings win over defaults', () => {
		// Remap toggle-chrome to open-search's default Mod+k
		expect(setBindings('toggle-chrome', ['Mod+k'])).toEqual({ ok: true });
		// User binding wins over open-search's default
		expect(actionForCombo('Mod+k')).toBe('toggle-chrome');
		expect(conflicts()).toEqual([
			{ combo: 'Mod+k', ids: ['open-search', 'toggle-chrome'] }
		]);
	});
});
