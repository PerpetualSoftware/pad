// Runs in the jsdom vitest project (filename ends `.svelte.test.ts`).
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';

const modalBlocked = vi.hoisted(() => ({ value: false }));
vi.mock('#lib/a11y/viewerBackdrop.ts', () => ({
	isBlockedByModal: () => modalBlocked.value
}));

import { handleKeydown, registerHandler, bindingLabel } from './dispatch';
import { keybindings, resetAll, setBindings } from './bindings.svelte';
import { characterShortcuts } from '#lib/a11y/characterShortcuts.svelte.ts';

function makeEvent(init: KeyboardEventInit): KeyboardEvent {
	return new KeyboardEvent('keydown', {
		bubbles: true,
		cancelable: true,
		...init
	});
}

let cleanups: Array<() => void> = [];

beforeEach(() => {
	modalBlocked.value = false;
	localStorage.clear();
	keybindings.reload();
	characterShortcuts.set(true);
	cleanups = [];
	document.body.innerHTML = '';
});

afterEach(() => {
	for (const fn of cleanups) fn();
	cleanups = [];
	resetAll();
	characterShortcuts.set(true);
	modalBlocked.value = false;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('keybinding dispatch', () => {
	it('bare c does nothing in an input or menu and fires outside', () => {
		const quickAdd = vi.fn();
		cleanups.push(registerHandler('quick-add', quickAdd));

		const input = document.createElement('input');
		document.body.appendChild(input);
		input.focus();
		const inInput = makeEvent({ key: 'c', code: 'KeyC' });
		expect(handleKeydown(inInput)).toBe(false);
		expect(inInput.defaultPrevented).toBe(false);
		expect(quickAdd).not.toHaveBeenCalled();

		const menu = document.createElement('div');
		menu.setAttribute('role', 'menu');
		const item = document.createElement('button');
		item.setAttribute('role', 'menuitem');
		menu.appendChild(item);
		document.body.appendChild(menu);
		item.focus();
		const inMenu = makeEvent({ key: 'c', code: 'KeyC' });
		expect(handleKeydown(inMenu)).toBe(false);
		expect(inMenu.defaultPrevented).toBe(false);
		expect(quickAdd).not.toHaveBeenCalled();

		item.blur();
		const outside = makeEvent({ key: 'c', code: 'KeyC' });
		expect(handleKeydown(outside)).toBe(true);
		expect(outside.defaultPrevented).toBe(true);
		expect(quickAdd).toHaveBeenCalledTimes(1);
	});

	it('Mod+K fires inside an input', () => {
		const search = vi.fn();
		cleanups.push(registerHandler('open-search', search));

		const input = document.createElement('input');
		document.body.appendChild(input);
		input.focus();

		const e = makeEvent({ key: 'k', metaKey: true, code: 'KeyK' });
		expect(handleKeydown(e)).toBe(true);
		expect(e.defaultPrevented).toBe(true);
		expect(search).toHaveBeenCalledTimes(1);
	});

	it('skips when defaultPrevented, repeat, composition, or modal is open', () => {
		const search = vi.fn();
		cleanups.push(registerHandler('open-search', search));

		const prevented = makeEvent({ key: 'k', metaKey: true });
		prevented.preventDefault();
		expect(handleKeydown(prevented)).toBe(false);

		const repeated = makeEvent({ key: 'k', metaKey: true, repeat: true });
		expect(handleKeydown(repeated)).toBe(false);
		expect(repeated.defaultPrevented).toBe(false);

		const composing = makeEvent({ key: 'k', metaKey: true, isComposing: true });
		expect(handleKeydown(composing)).toBe(false);

		modalBlocked.value = true;
		const blocked = makeEvent({ key: 'k', metaKey: true });
		expect(handleKeydown(blocked)).toBe(false);
		expect(blocked.defaultPrevented).toBe(false);

		expect(search).not.toHaveBeenCalled();
	});

	it('filter-list with no handler available does not preventDefault', () => {
		const e1 = makeEvent({ key: 'f', metaKey: true, code: 'KeyF' });
		expect(handleKeydown(e1)).toBe(false);
		expect(e1.defaultPrevented).toBe(false);

		let available = false;
		const filter = vi.fn();
		cleanups.push(registerHandler('filter-list', filter, { isAvailable: () => available }));

		const e2 = makeEvent({ key: 'f', metaKey: true, code: 'KeyF' });
		expect(handleKeydown(e2)).toBe(false);
		expect(e2.defaultPrevented).toBe(false);
		expect(filter).not.toHaveBeenCalled();

		available = true;
		const e3 = makeEvent({ key: 'f', metaKey: true, code: 'KeyF' });
		expect(handleKeydown(e3)).toBe(true);
		expect(e3.defaultPrevented).toBe(true);
		expect(filter).toHaveBeenCalledTimes(1);
	});

	it('unregister stops the handler', () => {
		const search = vi.fn();
		const unregister = registerHandler('open-search', search);
		unregister();

		const e = makeEvent({ key: 'k', metaKey: true });
		expect(handleKeydown(e)).toBe(false);
		expect(e.defaultPrevented).toBe(false);
		expect(search).not.toHaveBeenCalled();
	});

	it('remapping toggle-chrome to Mod+Shift+b makes Mod+\\ inert and the new combo fire', () => {
		const toggleChrome = vi.fn();
		cleanups.push(registerHandler('toggle-chrome', toggleChrome));

		expect(setBindings('toggle-chrome', ['Mod+Shift+b'])).toEqual({ ok: true });

		const oldEvt = makeEvent({ key: '\\', metaKey: true, code: 'Backslash' });
		expect(handleKeydown(oldEvt)).toBe(false);
		expect(oldEvt.defaultPrevented).toBe(false);
		expect(toggleChrome).not.toHaveBeenCalled();

		const newEvt = makeEvent({ key: 'B', metaKey: true, shiftKey: true, code: 'KeyB' });
		expect(handleKeydown(newEvt)).toBe(true);
		expect(newEvt.defaultPrevented).toBe(true);
		expect(toggleChrome).toHaveBeenCalledTimes(1);
	});

	it('with single-key switch off, bare c is inert while Mod+N still fires', () => {
		const quickAdd = vi.fn();
		cleanups.push(registerHandler('quick-add', quickAdd));

		characterShortcuts.set(false);

		const bareC = makeEvent({ key: 'c', code: 'KeyC' });
		expect(handleKeydown(bareC)).toBe(false);
		expect(bareC.defaultPrevented).toBe(false);
		expect(quickAdd).not.toHaveBeenCalled();

		const modN = makeEvent({ key: 'n', metaKey: true, code: 'KeyN' });
		expect(handleKeydown(modN)).toBe(true);
		expect(modN.defaultPrevented).toBe(true);
		expect(quickAdd).toHaveBeenCalledTimes(1);
	});

	it('bindingLabel returns the formatted first advertised binding or empty string when unbound', () => {
		expect(bindingLabel('quick-add')).toBe('C');
		expect(bindingLabel('open-search', 'mac')).toBe('⌘K');
		expect(bindingLabel('open-search', 'other')).toBe('Ctrl+K');
		expect(setBindings('open-search', [])).toEqual({ ok: true });
		expect(bindingLabel('open-search', 'mac')).toBe('');
	});

	it('toggles chrome on German Mac Cmd+Option+Shift+7 via the default Mod+\\ binding', () => {
		const toggleChrome = vi.fn();
		cleanups.push(registerHandler('toggle-chrome', toggleChrome));

		const evt = makeEvent({
			key: '\\',
			code: 'Digit7',
			metaKey: true,
			altKey: true,
			shiftKey: true
		});
		expect(handleKeydown(evt)).toBe(true);
		expect(evt.defaultPrevented).toBe(true);
		expect(toggleChrome).toHaveBeenCalledTimes(1);
	});

	it('ignores Windows Polish AltGr+E in a focused input even when Mod+Alt+e is bound', () => {
		const toggleChrome = vi.fn();
		cleanups.push(registerHandler('toggle-chrome', toggleChrome));
		expect(setBindings('toggle-chrome', ['Mod+Alt+e'])).toEqual({ ok: true });

		const input = document.createElement('input');
		document.body.appendChild(input);
		input.focus();

		const evt = makeEvent({
			key: 'ę',
			code: 'KeyE',
			ctrlKey: true,
			altKey: true
		});
		expect(handleKeydown(evt)).toBe(false);
		expect(evt.defaultPrevented).toBe(false);
		expect(toggleChrome).not.toHaveBeenCalled();
	});

	it('matches an Alt letter by the typed character, not its US position (AZERTY Alt+A)', () => {
		const typed = vi.fn();
		const positional = vi.fn();
		cleanups.push(registerHandler('toggle-chrome', typed));
		cleanups.push(registerHandler('open-search', positional));
		expect(setBindings('toggle-chrome', ['Alt+a'])).toEqual({ ok: true });
		expect(setBindings('open-search', ['Alt+q'])).toEqual({ ok: true });

		const evt = makeEvent({ key: 'a', code: 'KeyQ', altKey: true });
		expect(handleKeydown(evt)).toBe(true);
		expect(evt.defaultPrevented).toBe(true);
		expect(typed).toHaveBeenCalledTimes(1);
		expect(positional).not.toHaveBeenCalled();
	});
});
