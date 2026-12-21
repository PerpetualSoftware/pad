import { hasModOrAlt } from './combo';

export interface ActionDef {
	id: string;
	label: string;
	group: string;
	defaults: string[];
	/** Defaults that stay bound but are not advertised, because most browsers never deliver them. */
	hiddenDefaults?: string[];
	scope: 'global' | 'page';
	remappable: boolean;
	allowInInput: boolean;
	legacyIds?: string[];
}

export const ACTIONS: readonly ActionDef[] = [
	// Remappable global and page-scoped shell shortcuts
	{
		id: 'open-search',
		label: 'Search / Command palette',
		group: 'Global',
		defaults: ['Mod+k'],
		scope: 'global',
		remappable: true,
		allowInInput: true
	},
	{
		id: 'toggle-chrome',
		label: 'Show or hide the sidebar and workspace bar',
		group: 'Global',
		defaults: ['Mod+\\'],
		scope: 'global',
		remappable: true,
		allowInInput: true
	},
	{
		// Quick-add is `c` (BUG-3465). Mod+N stays bound but reaches a page only
		// in an installed-app window: Chrome and Edge reserve it for a new window
		// (Chromium IsReservedCommandOrKey), Firefox declares accel+N
		// reserved="true", and Safari reportedly does not dispatch it (no Apple
		// statement; evidence on BUG-3465). By the bare-key rule below, `c` never
		// fires in an input while `Mod+n` does.
		id: 'quick-add',
		label: 'New item',
		group: 'Global',
		defaults: ['c', 'Mod+n'],
		hiddenDefaults: ['Mod+n'],
		scope: 'global',
		remappable: true,
		allowInInput: true
	},
	{
		// Only intercept Mod+F if a page has registered a handler (e.g. the
		// collection list page opens its filter search). On other pages —
		// notably item/document views — let it fall through to the browser's
		// native find so users can search the document contents. (BUG-986)
		id: 'filter-list',
		label: 'Filter the list (on a collection page)',
		group: 'Global',
		defaults: ['Mod+f'],
		scope: 'page',
		remappable: true,
		allowInInput: true
	},
	{
		id: 'show-shortcuts',
		label: 'Show keyboard shortcuts',
		group: 'Global',
		defaults: ['?'],
		scope: 'global',
		remappable: true,
		allowInInput: false
	},

	// Fixed shortcuts shown in the help modal
	{
		id: 'nav-down',
		label: 'Move down',
		group: 'Navigation',
		defaults: ['j', 'ArrowDown'],
		scope: 'page',
		remappable: false,
		allowInInput: false
	},
	{
		id: 'nav-up',
		label: 'Move up',
		group: 'Navigation',
		defaults: ['k', 'ArrowUp'],
		scope: 'page',
		remappable: false,
		allowInInput: false
	},
	{
		id: 'nav-columns',
		label: 'Move between board columns',
		group: 'Navigation',
		defaults: ['h', 'l', 'ArrowLeft', 'ArrowRight'],
		scope: 'page',
		remappable: false,
		allowInInput: false
	},
	{
		id: 'nav-open',
		label: 'Open selected item',
		group: 'Navigation',
		defaults: ['Enter'],
		scope: 'page',
		remappable: false,
		allowInInput: false
	},
	{
		id: 'nav-pane',
		label: 'Move into the open item pane',
		group: 'Navigation',
		defaults: ['Tab'],
		scope: 'page',
		remappable: false,
		allowInInput: false
	},
	{
		id: 'close',
		label: 'Go back / Close',
		group: 'Navigation',
		defaults: ['Escape'],
		scope: 'global',
		remappable: false,
		allowInInput: true
	},
	{
		id: 'nav-undo',
		label: 'Undo the last move',
		group: 'Navigation',
		defaults: ['Mod+z'],
		scope: 'page',
		remappable: false,
		allowInInput: false
	},
	{
		id: 'nav-redo',
		label: 'Redo the move',
		group: 'Navigation',
		defaults: ['Mod+Shift+z'],
		scope: 'page',
		remappable: false,
		allowInInput: false
	},
	{
		id: 'palette-go-to',
		label: 'Go to that item by number or ref',
		group: 'Search palette',
		defaults: ['42 / TASK-42, Enter'],
		scope: 'page',
		remappable: false,
		allowInInput: true
	},
	{
		id: 'save-item',
		label: 'Save',
		group: 'Item Detail',
		defaults: ['Mod+Enter'],
		scope: 'page',
		remappable: false,
		allowInInput: true
	},
	{
		id: 'cancel-editing',
		label: 'Cancel editing',
		group: 'Item Detail',
		defaults: ['Escape'],
		scope: 'page',
		remappable: false,
		allowInInput: true
	},
	{
		id: 'editor-link',
		label: 'Link to an item',
		group: 'Editor',
		defaults: ['[['],
		scope: 'page',
		remappable: false,
		allowInInput: true
	},
	{
		id: 'editor-slash',
		label: 'Open slash commands',
		group: 'Editor',
		defaults: ['/'],
		scope: 'page',
		remappable: false,
		allowInInput: true
	}
];

const ACTION_BY_ID = new Map<string, ActionDef>(ACTIONS.map((a) => [a.id, a]));

export function getAction(id: string): ActionDef | undefined {
	return ACTION_BY_ID.get(id);
}

/**
 * Bare-key rule for allowInInput: a binding with no Mod and no Alt is never
 * allowed in an input, whatever the action's `allowInInput` flag says.
 */
export function isAllowedInInput(action: ActionDef, canonicalCombo: string): boolean {
	if (!hasModOrAlt(canonicalCombo)) return false;
	return action.allowInInput;
}
