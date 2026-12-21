import { characterKey } from '$lib/a11y/characterShortcuts.svelte';
import { isBlockedByModal } from '$lib/a11y/viewerBackdrop';
import { isInputFocused } from '$lib/utils/keyboard';
import { detectPlatform } from '$lib/utils/platform';
import { getAction, isAllowedInInput } from './actions';
import { keybindings } from './bindings.svelte';
import {
	comboToken,
	formatCombo,
	hasModOrAlt,
	normalizeEventCandidates,
	type ComboPlatform
} from './combo';

export interface RegisterHandlerOptions {
	/**
	 * Optional availability predicate consulted before preventing default.
	 * Used by page-scope actions (such as filter-list, BUG-986) so the browser's
	 * native shortcut runs when no page currently owns the action.
	 */
	isAvailable?: () => boolean;
}

interface HandlerEntry {
	fn: (e: KeyboardEvent) => void;
	isAvailable?: () => boolean;
}

// Plain Map (not $state): handlers are registered in onMount to avoid $effect
// read/write cycles.
const handlers = new Map<string, HandlerEntry>();

export function registerHandler(
	id: string,
	fn: (e: KeyboardEvent) => void,
	options?: RegisterHandlerOptions
): () => void {
	const entry: HandlerEntry = { fn, isAvailable: options?.isAvailable };
	handlers.set(id, entry);
	return () => {
		if (handlers.get(id) === entry) {
			handlers.delete(id);
		}
	};
}

function isInsideMenu(): boolean {
	if (typeof document === 'undefined') return false;
	const active = document.activeElement;
	if (!active || typeof (active as Element).closest !== 'function') return false;
	return active.closest('[role="menu"]') !== null;
}

/**
 * Single owner of remappable shortcuts. Returns true if an action handled the
 * event (and called preventDefault), false otherwise.
 */
export function handleKeydown(e: KeyboardEvent): boolean {
	// TASK-2430: defer to any frontmost viewer lease or top-layer modal dialog.
	if (isBlockedByModal(null)) return false;
	if (e.defaultPrevented || e.repeat) return false;
	if (e.isComposing || e.keyCode === 229) return false;

	let combo: string | null = null;
	let actionId: string | undefined;
	for (const candidate of normalizeEventCandidates(e)) {
		const matched = keybindings.actionForCombo(candidate);
		if (matched) {
			combo = candidate;
			actionId = matched;
			break;
		}
	}
	if (!combo || !actionId) return false;

	const action = getAction(actionId);
	if (!action || !action.remappable) return false;

	if (!hasModOrAlt(combo)) {
		// Single-character shortcuts go through characterKey(), so the
		// "single-key shortcuts" switch (WCAG 2.1.4, BUG-3465) turns every one
		// of them off.
		const token = comboToken(combo);
		if (token.length === 1 && characterKey(e) === null) return false;
		if (isInputFocused() || isInsideMenu()) return false;
	} else if (!isAllowedInInput(action, combo) && isInputFocused()) {
		return false;
	}

	const entry = handlers.get(actionId);
	if (!entry) return false;
	if (entry.isAvailable && !entry.isAvailable()) {
		// Page-scope action with no active handler (e.g. Mod+F outside a
		// collection page, BUG-986): do not preventDefault.
		return false;
	}

	e.preventDefault();
	entry.fn(e);
	return true;
}

/**
 * Returns the formatted first effective binding for an action, or '' if
 * unbound, for use in tooltips and menus.
 */
export function bindingLabel(
	id: string,
	platform: ComboPlatform = detectPlatform() === 'macos' ? 'mac' : 'other'
): string {
	const list = keybindings.effective(id);
	if (list.length === 0) return '';
	return formatCombo(list[0], platform);
}
