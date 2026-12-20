import { describe, it, expect, beforeEach } from 'vitest';
import { undoKeyTargetAllowed } from './moveUndo';

function mount(html: string): HTMLElement {
	document.body.innerHTML = `<div id="root">${html}</div>`;
	return document.getElementById('root') as HTMLElement;
}

beforeEach(() => {
	document.body.innerHTML = '';
});

describe('undoKeyTargetAllowed', () => {
	it('returns false for text inputs, textareas, and contenteditable elements', () => {
		const root = mount(`
			<input type="text" id="text-in" />
			<textarea id="ta"></textarea>
			<div contenteditable="true" id="ce"><p id="ce-child">hello</p></div>
		`);

		expect(undoKeyTargetAllowed(root.querySelector('#text-in'))).toBe(false);
		expect(undoKeyTargetAllowed(root.querySelector('#ta'))).toBe(false);
		expect(undoKeyTargetAllowed(root.querySelector('#ce'))).toBe(false);
		expect(undoKeyTargetAllowed(root.querySelector('#ce-child'))).toBe(false);
	});

	it('returns false for controls inside item pane, dialogs, menus, pane divider, and chat host', () => {
		const root = mount(`
			<aside class="item-pane"><button id="pane-btn">Edit</button></aside>
			<div role="dialog"><button id="role-dialog-btn">Close</button></div>
			<dialog open><button id="native-dialog-btn">OK</button></dialog>
			<div role="menu"><button id="menu-btn">Archive</button></div>
			<div class="pane-divider" tabindex="0" id="divider"></div>
			<div data-chat-host><button id="chat-btn">Send</button></div>
		`);

		expect(undoKeyTargetAllowed(root.querySelector('#pane-btn'))).toBe(false);
		expect(undoKeyTargetAllowed(root.querySelector('#role-dialog-btn'))).toBe(false);
		expect(undoKeyTargetAllowed(root.querySelector('#native-dialog-btn'))).toBe(false);
		expect(undoKeyTargetAllowed(root.querySelector('#menu-btn'))).toBe(false);
		expect(undoKeyTargetAllowed(root.querySelector('#divider'))).toBe(false);
		expect(undoKeyTargetAllowed(root.querySelector('#chat-btn'))).toBe(false);
	});

	it('returns true for document.body, null, and a card link', () => {
		const root = mount(`
			<div class="board">
				<a href="/u/ws/tasks/TASK-1" class="card-link" id="card-link">Task 1</a>
			</div>
		`);

		expect(undoKeyTargetAllowed(document.body)).toBe(true);
		expect(undoKeyTargetAllowed(null)).toBe(true);
		expect(undoKeyTargetAllowed(root.querySelector('#card-link'))).toBe(true);
	});
});
