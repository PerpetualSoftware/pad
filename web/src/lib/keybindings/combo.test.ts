import { describe, it, expect } from 'vitest';
import { normalizeEvent, normalizeEventCandidates, parseCombo, formatCombo } from './combo';
import { ACTIONS } from './actions';
import { classifyCombo } from './reserved';

function keyEvent(init: Partial<KeyboardEvent>): KeyboardEvent {
	return {
		key: '',
		code: '',
		metaKey: false,
		ctrlKey: false,
		altKey: false,
		shiftKey: false,
		isComposing: false,
		keyCode: 0,
		repeat: false,
		defaultPrevented: false,
		...init
	} as KeyboardEvent;
}

describe('normalizeEvent', () => {
	it('produces Mod from metaKey and from ctrlKey', () => {
		expect(normalizeEvent(keyEvent({ key: 'k', metaKey: true }))).toBe('Mod+k');
		expect(normalizeEvent(keyEvent({ key: 'k', ctrlKey: true }))).toBe('Mod+k');
		expect(normalizeEvent(keyEvent({ key: '\\', metaKey: true }))).toBe('Mod+\\');
		expect(normalizeEvent(keyEvent({ key: '\\', ctrlKey: true }))).toBe('Mod+\\');
	});

	it('maps Option+K on macOS (non-ASCII symbol with altKey) via e.code to Alt+k', () => {
		expect(normalizeEvent(keyEvent({ key: '˚', altKey: true, code: 'KeyK' }))).toBe('Alt+k');
	});

	it('maps Mod + Russian layout key via e.code to Mod+k', () => {
		expect(normalizeEvent(keyEvent({ key: 'л', metaKey: true, code: 'KeyK' }))).toBe('Mod+k');
		expect(normalizeEvent(keyEvent({ key: 'л', ctrlKey: true, code: 'KeyK' }))).toBe('Mod+k');
	});

	it('does not map a bare non-Latin character to a key by its physical position', () => {
		// Typing Cyrillic 'с' (the physical C key) must not reach the bare `c`
		// quick-add binding, as it never did before the keybinding layer.
		expect(normalizeEvent(keyEvent({ key: 'с', code: 'KeyC' }))).toBeNull();
		expect(normalizeEvent(keyEvent({ key: 'С', shiftKey: true, code: 'KeyC' }))).toBeNull();
	});

	it('keeps ? with shiftKey as ? rather than Shift+/', () => {
		expect(normalizeEvent(keyEvent({ key: '?', shiftKey: true, code: 'Slash' }))).toBe('?');
	});

	it('records Shift on named keys and letters', () => {
		expect(normalizeEvent(keyEvent({ key: 'ArrowUp', shiftKey: true, code: 'ArrowUp' }))).toBe(
			'Shift+ArrowUp'
		);
		expect(
			normalizeEvent(keyEvent({ key: 'B', metaKey: true, shiftKey: true, code: 'KeyB' }))
		).toBe('Mod+Shift+b');
	});

	it('returns null during composition (isComposing or keyCode 229)', () => {
		expect(normalizeEvent(keyEvent({ key: 'k', isComposing: true }))).toBeNull();
		expect(normalizeEvent(keyEvent({ key: 'Process', keyCode: 229 }))).toBeNull();
		expect(normalizeEvent(keyEvent({ key: 'k', metaKey: true, keyCode: 229 }))).toBeNull();
	});

	it('returns null for bare modifier keypresses', () => {
		expect(normalizeEvent(keyEvent({ key: 'Shift', shiftKey: true }))).toBeNull();
		expect(normalizeEvent(keyEvent({ key: 'Control', ctrlKey: true }))).toBeNull();
		expect(normalizeEvent(keyEvent({ key: 'Alt', altKey: true }))).toBeNull();
		expect(normalizeEvent(keyEvent({ key: 'Meta', metaKey: true }))).toBeNull();
	});

	it('maps Space and US-layout punctuation codes', () => {
		expect(normalizeEvent(keyEvent({ key: ' ', code: 'Space' }))).toBe('Space');
		expect(normalizeEvent(keyEvent({ key: 'Enter', metaKey: true }))).toBe('Mod+Enter');
		expect(normalizeEvent(keyEvent({ key: '«', altKey: true, code: 'Backslash' }))).toBe('Alt+\\');
	});

	it('returns null for Windows AltGr non-ASCII input (Polish AltGr+E)', () => {
		expect(
			normalizeEvent(keyEvent({ key: 'ę', code: 'KeyE', ctrlKey: true, altKey: true }))
		).toBeNull();
	});

	it('returns null for Windows AltGr composed ASCII symbols (German AltGr+ß)', () => {
		expect(
			normalizeEvent(keyEvent({ key: '\\', code: 'Minus', ctrlKey: true, altKey: true }))
		).toBeNull();
	});

	it('preserves Windows US Ctrl+Alt+E as Mod+Alt+e', () => {
		expect(
			normalizeEvent(keyEvent({ key: 'e', code: 'KeyE', ctrlKey: true, altKey: true }))
		).toBe('Mod+Alt+e');
	});

	it.each([
		{ key: 'a', code: 'KeyQ', shiftKey: false, want: 'Alt+a' },
		{ key: 'A', code: 'KeyQ', shiftKey: true, want: 'Alt+Shift+a' },
		{ key: 'm', code: 'Semicolon', shiftKey: false, want: 'Alt+m' }
	])('names an Alt letter by the character the layout types (AZERTY $want)', ({ want, ...init }) => {
		expect(normalizeEvent(keyEvent({ ...init, altKey: true }))).toBe(want);
	});

	it('keeps the physical key for an Alt digit-row symbol (AZERTY Alt+&)', () => {
		expect(normalizeEvent(keyEvent({ key: '&', code: 'Digit1', altKey: true }))).toBe('Alt+1');
	});

	it('accepts AZERTY Ctrl+Alt+A as a shortcut', () => {
		expect(
			normalizeEvent(keyEvent({ key: 'a', code: 'KeyQ', ctrlKey: true, altKey: true }))
		).toBe('Mod+Alt+a');
	});

	it('returns null for a relocated letter typed with AltGr', () => {
		expect(
			normalizeEvent(
				keyEvent({
					key: 'a',
					code: 'KeyQ',
					ctrlKey: true,
					altKey: true,
					getModifierState: (k: string) => k === 'AltGraph'
				})
			)
		).toBeNull();
	});
});

describe('normalizeEventCandidates', () => {
	it('includes composed symbol candidate for German Mac Cmd+Option+Shift+7 (\\)', () => {
		const candidates = normalizeEventCandidates(
			keyEvent({
				key: '\\',
				code: 'Digit7',
				metaKey: true,
				altKey: true,
				shiftKey: true
			})
		);
		expect(candidates).toEqual(['Mod+Alt+7', 'Mod+\\']);
		expect(candidates).toContain('Mod+\\');
	});

	it('returns only Mod+Alt+k for US Cmd+Option+K', () => {
		expect(
			normalizeEventCandidates(
				keyEvent({
					key: '˚',
					code: 'KeyK',
					metaKey: true,
					altKey: true
				})
			)
		).toEqual(['Mod+Alt+k']);
	});

	it('does not add a Mod+7 or Mod+¶ candidate for US Cmd+Option+7', () => {
		const candidates = normalizeEventCandidates(
			keyEvent({
				key: '¶',
				code: 'Digit7',
				metaKey: true,
				altKey: true
			})
		);
		expect(candidates).toEqual(['Mod+Alt+7']);
		expect(candidates).not.toContain('Mod+7');
		expect(candidates).not.toContain('Mod+¶');
	});

	it('returns an empty array for Windows AltGr text input', () => {
		expect(
			normalizeEventCandidates(keyEvent({ key: 'ę', code: 'KeyE', ctrlKey: true, altKey: true }))
		).toEqual([]);
	});
});

describe('parseCombo & formatCombo', () => {
	it('accepts modifiers in any order, case, and alias', () => {
		expect(parseCombo('cmd+k')).toBe('Mod+k');
		expect(parseCombo('Ctrl+K')).toBe('Mod+k');
		expect(parseCombo('META+k')).toBe('Mod+k');
		expect(parseCombo('shift+option+cmd+B')).toBe('Mod+Alt+Shift+b');
		expect(parseCombo('Option+K')).toBe('Alt+k');
		expect(parseCombo('shift+arrowup')).toBe('Shift+ArrowUp');
	});

	it('formats combos for mac and other platforms', () => {
		expect(formatCombo('Mod+k', 'mac')).toBe('⌘K');
		expect(formatCombo('Mod+k', 'other')).toBe('Ctrl+K');
		expect(formatCombo('Alt+k', 'mac')).toBe('⌥K');
		expect(formatCombo('Alt+k', 'other')).toBe('Alt+K');
		expect(formatCombo('Mod+Shift+b', 'mac')).toBe('⌘⇧B');
		expect(formatCombo('Mod+Shift+b', 'other')).toBe('Ctrl+Shift+B');
		expect(formatCombo('Mod+\\', 'mac')).toBe('⌘\\');
		expect(formatCombo('Mod+\\', 'other')).toBe('Ctrl+\\');
	});

	it('round-trips parseCombo and formatCombo for every shipped single-keystroke default', () => {
		const singleKeyDefaults = ACTIONS.flatMap((a) => a.defaults).filter(
			(d) => d !== '[[' && d !== '42 / TASK-42, Enter'
		);
		expect(singleKeyDefaults.length).toBeGreaterThan(0);
		for (const combo of singleKeyDefaults) {
			const canonical = parseCombo(combo);
			expect(canonical, `default ${combo} should parse`).toBe(combo);
			for (const platform of ['mac', 'other'] as const) {
				const formatted = formatCombo(combo, platform);
				expect(formatted, `formatted ${combo} on ${platform}`).not.toBe('');
				expect(parseCombo(formatted), `round-trip ${combo} -> ${formatted} (${platform})`).toBe(
					combo
				);
			}
		}
	});

	it('rejects over-long input and garbage', () => {
		expect(parseCombo('a'.repeat(65))).toBeNull();
		expect(parseCombo('Mod+' + 'a'.repeat(61))).toBeNull();
		expect(parseCombo('')).toBeNull();
		expect(parseCombo('   ')).toBeNull();
		expect(parseCombo('garbage')).toBeNull();
		expect(parseCombo('Mod+')).toBeNull();
		expect(parseCombo('+k')).toBeNull();
		expect(parseCombo('Mod+Mod+k')).toBeNull();
		expect(parseCombo('Foo+k')).toBeNull();
		expect(parseCombo('Mod')).toBeNull();
		expect(parseCombo('Shift')).toBeNull();
		expect(parseCombo('[[')).toBeNull();
		expect(parseCombo('42 / TASK-42, Enter')).toBeNull();
	});
});

describe('classifyCombo (reserved shortcuts)', () => {
	it('refuses browser-reserved and core navigation combos', () => {
		for (const combo of [
			'Mod+[',
			'Mod+]',
			'Mod+w',
			'Mod+t',
			'Mod+q',
			'Mod+r',
			'Mod+l',
			'Mod+Shift+t',
			'Mod+Shift+n',
			'Mod+Tab',
			'Alt+F4',
			'Mod+c',
			'Mod+v',
			'Mod+x',
			'Mod+a',
			'Mod+z',
			'Mod+Shift+z',
			'Mod+y',
			'Tab',
			'Enter',
			'Escape',
			'Space',
			'Backspace',
			'ArrowUp',
			'ArrowDown',
			'ArrowLeft',
			'ArrowRight',
			'j',
			'k',
			'h',
			'l'
		]) {
			expect(classifyCombo(combo), combo).toBe('refuse');
		}
	});

	it('warns on soft-reserved combos', () => {
		for (const combo of [
			'Mod+f',
			'Mod+s',
			'Mod+b',
			'Mod+i',
			'Mod+u',
			'Mod+e',
			'Mod+Enter',
			'F5',
			'F11',
			'F12'
		]) {
			expect(classifyCombo(combo), combo).toBe('warn');
		}
	});

	it('allows ordinary combos and grandfathers an action default for that action', () => {
		expect(classifyCombo('Mod+k')).toBe('ok');
		expect(classifyCombo('Mod+Shift+b')).toBe('ok');
		expect(classifyCombo('j', 'nav-down')).not.toBe('refuse');
		expect(classifyCombo('j', 'open-search')).toBe('refuse');
	});
});
