import { getAction } from './actions';
import { parseCombo } from './combo';

export type ComboClassification = 'refuse' | 'warn' | 'ok';

const REFUSE_COMBOS = new Set<string>([
	// Nothing binds Mod+[ or Mod+] (BUG-2666): they are Back/Forward in Chrome
	// and Safari on macOS and in Firefox on macOS and Linux, and a page that
	// prevents them takes the browser's history keys away. Chrome does not
	// reserve them, so it delivers them to the page, and the ⌘] that used to sit
	// in the layout canceled Forward to toggle state no component rendered.
	'Mod+[',
	'Mod+]',
	// Browser window, tab, and navigation shortcuts
	'Mod+w',
	'Mod+t',
	'Mod+q',
	'Mod+r',
	'Mod+l',
	'Mod+Shift+t',
	'Mod+Shift+n',
	'Mod+Tab',
	'Alt+F4',
	// System clipboard and undo/redo
	'Mod+c',
	'Mod+v',
	'Mod+x',
	'Mod+a',
	'Mod+z',
	'Mod+Shift+z',
	'Mod+y',
	// Essential bare navigation and editing keys
	'Tab',
	'Enter',
	'Escape',
	'Space',
	'Backspace',
	'ArrowUp',
	'ArrowDown',
	'ArrowLeft',
	'ArrowRight',
	// Collection list/board navigation keys
	'j',
	'k',
	'h',
	'l'
]);

const WARN_COMBOS = new Set<string>([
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
]);

/**
 * Classifies a combo as refused, warned, or ok.
 * Shipped defaults are grandfathered: a combo that is an action's own default
 * is never refused for that action.
 */
export function classifyCombo(
	combo: string,
	actionId?: string,
	actionDefaults?: readonly string[]
): ComboClassification {
	const canonical = parseCombo(combo);
	if (!canonical) return 'refuse';

	const defaults = actionDefaults ?? (actionId ? getAction(actionId)?.defaults : undefined);
	if (defaults && defaults.includes(canonical)) {
		return WARN_COMBOS.has(canonical) ? 'warn' : 'ok';
	}

	if (REFUSE_COMBOS.has(canonical)) return 'refuse';
	if (WARN_COMBOS.has(canonical)) return 'warn';
	return 'ok';
}
