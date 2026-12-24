import { isMod } from '#lib/utils/keyboard.ts';

export type ComboPlatform = 'mac' | 'other';

const MAX_COMBO_LENGTH = 64;

const BARE_MODIFIERS = new Set(['Shift', 'Control', 'Alt', 'Meta']);

const NAMED_KEYS = new Set([
	'Escape',
	'Enter',
	'Tab',
	'ArrowUp',
	'ArrowDown',
	'ArrowLeft',
	'ArrowRight',
	'Backspace',
	'Delete',
	'Home',
	'End',
	'PageUp',
	'PageDown',
	'Space',
	'F1',
	'F2',
	'F3',
	'F4',
	'F5',
	'F6',
	'F7',
	'F8',
	'F9',
	'F10',
	'F11',
	'F12'
]);

const NAMED_KEY_LOOKUP = new Map<string, string>([
	['escape', 'Escape'],
	['esc', 'Escape'],
	['enter', 'Enter'],
	['return', 'Enter'],
	['↵', 'Enter'],
	['tab', 'Tab'],
	['⇥', 'Tab'],
	['arrowup', 'ArrowUp'],
	['↑', 'ArrowUp'],
	['arrowdown', 'ArrowDown'],
	['↓', 'ArrowDown'],
	['arrowleft', 'ArrowLeft'],
	['←', 'ArrowLeft'],
	['arrowright', 'ArrowRight'],
	['→', 'ArrowRight'],
	['backspace', 'Backspace'],
	['⌫', 'Backspace'],
	['delete', 'Delete'],
	['del', 'Delete'],
	['⌦', 'Delete'],
	['home', 'Home'],
	['end', 'End'],
	['pageup', 'PageUp'],
	['pagedown', 'PageDown'],
	['space', 'Space'],
	['spacebar', 'Space'],
	['f1', 'F1'],
	['f2', 'F2'],
	['f3', 'F3'],
	['f4', 'F4'],
	['f5', 'F5'],
	['f6', 'F6'],
	['f7', 'F7'],
	['f8', 'F8'],
	['f9', 'F9'],
	['f10', 'F10'],
	['f11', 'F11'],
	['f12', 'F12']
]);

const US_CODE_MAP: Record<string, string> = {
	KeyA: 'a',
	KeyB: 'b',
	KeyC: 'c',
	KeyD: 'd',
	KeyE: 'e',
	KeyF: 'f',
	KeyG: 'g',
	KeyH: 'h',
	KeyI: 'i',
	KeyJ: 'j',
	KeyK: 'k',
	KeyL: 'l',
	KeyM: 'm',
	KeyN: 'n',
	KeyO: 'o',
	KeyP: 'p',
	KeyQ: 'q',
	KeyR: 'r',
	KeyS: 's',
	KeyT: 't',
	KeyU: 'u',
	KeyV: 'v',
	KeyW: 'w',
	KeyX: 'x',
	KeyY: 'y',
	KeyZ: 'z',
	Digit0: '0',
	Digit1: '1',
	Digit2: '2',
	Digit3: '3',
	Digit4: '4',
	Digit5: '5',
	Digit6: '6',
	Digit7: '7',
	Digit8: '8',
	Digit9: '9',
	Backslash: '\\',
	Slash: '/',
	BracketLeft: '[',
	BracketRight: ']',
	Comma: ',',
	Period: '.',
	Semicolon: ';',
	Quote: "'",
	Minus: '-',
	Equal: '=',
	Backquote: '`',
	Space: 'Space'
};

const MODIFIER_ALIASES = new Map<string, 'mod' | 'alt' | 'shift'>([
	['mod', 'mod'],
	['cmd', 'mod'],
	['command', 'mod'],
	['ctrl', 'mod'],
	['control', 'mod'],
	['meta', 'mod'],
	['alt', 'alt'],
	['option', 'alt'],
	['opt', 'alt'],
	['shift', 'shift']
]);

const SYMBOL_MODIFIERS = new Map<string, 'mod' | 'alt' | 'shift'>([
	['⌘', 'mod'],
	['⌥', 'alt'],
	['⇧', 'shift']
]);

const DISPLAY_NAMED: Record<string, string> = {
	Escape: 'Esc',
	ArrowUp: '↑',
	ArrowDown: '↓',
	ArrowLeft: '←',
	ArrowRight: '→'
};

function isPrintableNonSpaceAscii(s: string): boolean {
	if (s.length !== 1) return false;
	const code = s.charCodeAt(0);
	return code >= 0x21 && code <= 0x7e;
}

function isAsciiLetter(s: string): boolean {
	if (s.length !== 1) return false;
	const code = s.charCodeAt(0);
	return (code >= 0x41 && code <= 0x5a) || (code >= 0x61 && code <= 0x7a);
}

function isLowerAsciiLetter(s: string): boolean {
	if (s.length !== 1) return false;
	const code = s.charCodeAt(0);
	return code >= 0x61 && code <= 0x7a;
}

function buildCanonical(mod: boolean, alt: boolean, shift: boolean, token: string): string {
	const parts: string[] = [];
	if (mod) parts.push('Mod');
	if (alt) parts.push('Alt');
	// Shift is recorded only for letters and named keys (Shift+? stays ?).
	if (shift && (isLowerAsciiLetter(token) || NAMED_KEYS.has(token))) {
		parts.push('Shift');
	}
	parts.push(token);
	return parts.join('+');
}

function usCodeToken(code: string | undefined): string | undefined {
	return code && Object.hasOwn(US_CODE_MAP, code) ? US_CODE_MAP[code] : undefined;
}

/**
 * Normalizes a KeyboardEvent into canonical `[Mod+][Alt+][Shift+]<token>` form,
 * or returns null during IME composition, for bare modifier presses, for
 * Windows AltGr text input, or for unrecognized keys.
 */
export function normalizeEvent(e: KeyboardEvent): string | null {
	if (e.isComposing || e.keyCode === 229) return null;
	const rawKey = e.key ?? '';
	if (!rawKey || BARE_MODIFIERS.has(rawKey)) return null;

	// On Windows, AltGr sets both ctrlKey and altKey. When the key produces a
	// non-ASCII character or an ASCII character different from the physical US
	// key, treat it as AltGr text input rather than a Ctrl+Alt shortcut. A
	// differing ASCII letter is a shortcut on a layout that moves letters
	// (AZERTY Ctrl+Alt+A) unless the event reports AltGraph.
	if (e.ctrlKey && e.altKey && !e.metaKey && rawKey.length === 1) {
		const isNonAscii = rawKey.charCodeAt(0) > 0x7f;
		const expected = usCodeToken(e.code);
		const comparable = rawKey === ' ' ? 'Space' : rawKey.toLowerCase();
		const isTypedLetter = isAsciiLetter(rawKey) && !e.getModifierState?.('AltGraph');
		if (isNonAscii || (comparable !== expected && !isTypedLetter)) {
			return null;
		}
	}

	let token: string | null = null;

	// With Alt held, only a letter is named by the character it types.
	if (isAsciiLetter(rawKey) || (!e.altKey && isPrintableNonSpaceAscii(rawKey))) {
		token = isAsciiLetter(rawKey) ? rawKey.toLowerCase() : rawKey;
	} else if (rawKey.length === 1 && rawKey.charCodeAt(0) === 0x20) {
		token = 'Space';
	} else {
		const named = NAMED_KEY_LOOKUP.get(rawKey.toLowerCase());
		if (named) {
			token = named;
		} else if ((e.altKey || isMod(e)) && e.code && Object.hasOwn(US_CODE_MAP, e.code)) {
			// Falls back to the physical US-layout key when Alt is held and e.key is
			// not an ASCII letter (macOS Option+K -> '˚', AZERTY Alt+& -> '1'), or on
			// non-Latin layouts with Mod held. A bare non-Latin character (Cyrillic
			// 'с') is typing, not a shortcut, so it never maps to a bare-key binding
			// by its physical position.
			token = US_CODE_MAP[e.code];
		} else if (isPrintableNonSpaceAscii(rawKey)) {
			token = rawKey;
		}
	}

	if (!token) return null;
	return buildCanonical(isMod(e), e.altKey, e.shiftKey, token);
}

/**
 * Returns candidate canonical combos for a KeyboardEvent in matching order.
 * Normally contains the single result of `normalizeEvent(e)` (or an empty
 * array when null). On macOS, when Cmd+Option composes a printable ASCII
 * non-letter that differs from the physical US key (such as German
 * Cmd+Option+Shift+7 producing `\`), appends the composed `Mod+<key>` combo
 * so layout-composed defaults like `Mod+\` still match.
 */
export function normalizeEventCandidates(e: KeyboardEvent): string[] {
	if (e.isComposing || e.keyCode === 229) return [];

	const primary = normalizeEvent(e);
	const candidates: string[] = primary ? [primary] : [];

	const rawKey = e.key ?? '';
	if (
		e.metaKey &&
		e.altKey &&
		!e.ctrlKey &&
		isPrintableNonSpaceAscii(rawKey) &&
		!isAsciiLetter(rawKey) &&
		rawKey !== usCodeToken(e.code)
	) {
		const composed = buildCanonical(true, false, e.shiftKey, rawKey);
		if (!candidates.includes(composed)) {
			candidates.push(composed);
		}
	}

	return candidates;
}

/**
 * Parses a user-supplied or display-formatted shortcut string into canonical
 * `[Mod+][Alt+][Shift+]<token>` form, or returns null if invalid.
 */
export function parseCombo(s: string): string | null {
	if (typeof s !== 'string' || s.length === 0 || s.length > MAX_COMBO_LENGTH) return null;
	const trimmed = s.trim();
	if (!trimmed) return null;

	let hasMod = false;
	let hasAlt = false;
	let hasShift = false;
	let i = 0;
	const n = trimmed.length;
	let rawToken: string | null = null;

	while (i < n) {
		const symMod = SYMBOL_MODIFIERS.get(trimmed[i]);
		if (symMod) {
			if (i === n - 1) return null; // bare modifier symbol
			if (
				(symMod === 'mod' && hasMod) ||
				(symMod === 'alt' && hasAlt) ||
				(symMod === 'shift' && hasShift)
			) {
				return null;
			}
			if (symMod === 'mod') hasMod = true;
			else if (symMod === 'alt') hasAlt = true;
			else hasShift = true;
			i += 1;
			if (trimmed[i] === '+' && i < n - 1) {
				i += 1;
			}
			continue;
		}

		const plusIdx = trimmed.indexOf('+', i);
		if (plusIdx === -1) {
			rawToken = trimmed.slice(i);
			break;
		}
		if (plusIdx === i) {
			if (i === n - 1) {
				rawToken = '+';
				break;
			}
			return null;
		}

		const part = trimmed.slice(i, plusIdx).toLowerCase();
		const modKind = MODIFIER_ALIASES.get(part);
		if (!modKind) return null;
		if (
			(modKind === 'mod' && hasMod) ||
			(modKind === 'alt' && hasAlt) ||
			(modKind === 'shift' && hasShift)
		) {
			return null;
		}
		if (modKind === 'mod') hasMod = true;
		else if (modKind === 'alt') hasAlt = true;
		else hasShift = true;

		i = plusIdx + 1;
		if (i === n) return null; // trailing '+' with no key
	}

	if (!rawToken) return null;

	// Reject bare modifier names as the key token.
	if (MODIFIER_ALIASES.has(rawToken.toLowerCase())) return null;

	let token: string | null = null;
	const named = NAMED_KEY_LOOKUP.get(rawToken.toLowerCase());
	if (named) {
		token = named;
	} else if (isPrintableNonSpaceAscii(rawToken)) {
		token = isAsciiLetter(rawToken) ? rawToken.toLowerCase() : rawToken;
	}

	if (!token) return null;
	return buildCanonical(hasMod, hasAlt, hasShift, token);
}

/** Splits a canonical combo string into its modifier flags and key token. */
export function splitCanonical(canonical: string): {
	mod: boolean;
	alt: boolean;
	shift: boolean;
	token: string;
} {
	let rest = canonical;
	const mod = rest.startsWith('Mod+');
	if (mod) rest = rest.slice(4);
	const alt = rest.startsWith('Alt+');
	if (alt) rest = rest.slice(4);
	const shift = rest.startsWith('Shift+');
	if (shift) rest = rest.slice(6);
	return { mod, alt, shift, token: rest };
}

/** Returns true if a canonical combo includes Mod or Alt. */
export function hasModOrAlt(canonical: string): boolean {
	return canonical.startsWith('Mod+') || canonical.startsWith('Alt+');
}

/** Returns the key token part of a canonical combo string. */
export function comboToken(canonical: string): string {
	return splitCanonical(canonical).token;
}

/**
 * Formats a combo for display on macOS (`⌘K`, `⌥K`, `⌘⇧B`) or other platforms
 * (`Ctrl+K`, `Alt+K`, `Ctrl+Shift+B`). Round-trips with `parseCombo`.
 */
export function formatCombo(s: string, platform: ComboPlatform): string {
	const canonical = parseCombo(s);
	if (!canonical) return '';

	const { mod, alt, shift, token } = splitCanonical(canonical);
	const displayToken = isLowerAsciiLetter(token)
		? token.toUpperCase()
		: (DISPLAY_NAMED[token] ?? token);

	if (platform === 'mac') {
		return `${mod ? '⌘' : ''}${alt ? '⌥' : ''}${shift ? '⇧' : ''}${displayToken}`;
	}

	const parts: string[] = [];
	if (mod) parts.push('Ctrl');
	if (alt) parts.push('Alt');
	if (shift) parts.push('Shift');
	parts.push(displayToken);
	return parts.join('+');
}
