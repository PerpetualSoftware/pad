// TASK-4988: a read-only body (the viewer branch, and the collab editor held
// read-only by the touch-device Edit button) opens a link on ONE tap. The
// editor's own click listener already cancels the browser's navigation for
// every link (an anchor renders `data-href`, never `href`); this adds a seam,
// `onReadonlyLinkTap`, called only when the view is not editable, and never
// when it is, so editing a link still goes through the link popover.
//
// Driven through the REAL Editor.svelte mount and a real click on the rendered
// anchor, so the assertion rests on the listener a user's tap reaches.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { mount, unmount, flushSync } from 'svelte';
import type { Editor as TiptapEditor } from '@tiptap/core';

vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		userId: 'user-1',
		user: { id: 'user-1', role: 'member' },
		identityEpoch: 0,
		identityFence: () => () => true,
		onIdentityChange: () => () => {},
	},
}));
vi.mock('#lib/api/client.ts', () => ({
	api: {
		server: { capabilities: () => new Promise(() => {}) },
		attachments: { downloadUrl: () => '', transform: vi.fn(), upload: vi.fn() },
		items: { list: vi.fn(async () => []) },
	},
}));

const { default: BodyEditor } = await import('./Editor.svelte');
const { page } = await import('$app/state');

const CONTENT = 'See [the task](/alice/ws/tasks/TASK-5) and [the site](https://example.com/a) here.';

let target: HTMLElement;
let instance: Record<string, unknown> | null = null;
let tiptap: TiptapEditor | null = null;

function mountEditor(props: Record<string, unknown>) {
	const base: Record<string, unknown> = {
		content: CONTENT,
		itemId: 'item-4988',
		onEditor: (e: TiptapEditor) => {
			tiptap = e;
		},
	};
	// Each prop is read through a getter, so a reactive `props` object stays live.
	const merged: Record<string, unknown> = {};
	for (const src of [base, props])
		for (const key of Object.keys(src)) Object.defineProperty(merged, key, { enumerable: true, get: () => src[key] });
	instance = mount(BodyEditor, { target, props: merged }) as Record<string, unknown>;
	flushSync();
}

const anchor = (text: string) =>
	Array.from(target.querySelectorAll<HTMLAnchorElement>('a')).find((a) => a.textContent === text)!;

function click(el: Element, init: MouseEventInit = {}) {
	const e = new MouseEvent('click', { bubbles: true, cancelable: true, button: 0, ...init });
	el.dispatchEvent(e);
	return e;
}

beforeEach(() => {
	(page as { params: Record<string, string> }).params = { workspace: 'ws' };
	target = document.body.appendChild(document.createElement('div'));
	tiptap = null;
});
afterEach(() => {
	if (instance) unmount(instance);
	instance = null;
	target.remove();
});

describe('Editor onReadonlyLinkTap (TASK-4988)', () => {
	it('CONTROL: the rendered anchor carries data-href and no href', () => {
		mountEditor({ editable: false, onReadonlyLinkTap: vi.fn() });
		expect(anchor('the task').getAttribute('data-href')).toBe('/alice/ws/tasks/TASK-5');
		expect(anchor('the task').hasAttribute('href')).toBe(false);
	});

	it('editable=false: a click on a link calls it with the event and the href', () => {
		const tapped = vi.fn();
		mountEditor({ editable: false, onReadonlyLinkTap: tapped });
		expect(tiptap!.isEditable).toBe(false);

		const e = click(anchor('the task'));
		expect(tapped).toHaveBeenCalledTimes(1);
		expect(tapped.mock.calls[0][0]).toBe(e);
		expect(tapped.mock.calls[0][1]).toBe('/alice/ws/tasks/TASK-5');
		// The editor still cancels whatever the browser would have done.
		expect(e.defaultPrevented).toBe(true);

		click(anchor('the site'));
		expect(tapped).toHaveBeenCalledTimes(2);
		expect(tapped.mock.calls[1][1]).toBe('https://example.com/a');
	});

	it('editable=false: a click that is not on a link does not call it', () => {
		const tapped = vi.fn();
		mountEditor({ editable: false, onReadonlyLinkTap: tapped });
		click(target.querySelector('p')!);
		expect(tapped).not.toHaveBeenCalled();
	});

	it('editable=false: a click on text inside a link still resolves to the link', () => {
		const tapped = vi.fn();
		mountEditor({ editable: false, onReadonlyLinkTap: tapped });
		const inner = document.createElement('span');
		inner.textContent = 'x';
		anchor('the task').appendChild(inner);
		click(inner);
		expect(tapped).toHaveBeenCalledTimes(1);
		expect(tapped.mock.calls[0][1]).toBe('/alice/ws/tasks/TASK-5');
	});

	it('editable=true: the callback is NOT called, and the click is still cancelled', () => {
		const tapped = vi.fn();
		mountEditor({ editable: true, onReadonlyLinkTap: tapped });
		expect(tiptap!.isEditable).toBe(true);

		const e = click(anchor('the task'));
		expect(tapped).not.toHaveBeenCalled();
		expect(e.defaultPrevented).toBe(true);
	});

	it('no callback, read-only: a click on a link does nothing but get cancelled', () => {
		mountEditor({ editable: false });
		expect(click(anchor('the task')).defaultPrevented).toBe(true);
	});

	it('the callback follows a live editable flip without a remount', () => {
		const tapped = vi.fn();
		const props = $state<Record<string, unknown>>({ editable: true, onReadonlyLinkTap: tapped });
		mountEditor(props);
		const first = tiptap;
		click(anchor('the task'));
		expect(tapped).not.toHaveBeenCalled();

		props.editable = false;
		flushSync();
		expect(tiptap).toBe(first);
		click(anchor('the task'));
		expect(tapped).toHaveBeenCalledTimes(1);

		props.editable = true;
		flushSync();
		click(anchor('the task'));
		expect(tapped).toHaveBeenCalledTimes(1);
	});
});
