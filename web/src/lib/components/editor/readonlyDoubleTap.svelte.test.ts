// TASK-4990: double-tap on non-link text in a read-only body unlocks it for
// editing at the tapped position. Driven through the real Editor.svelte mount
// and real click events on rendered paragraph / anchor elements, mirroring
// readonlyLinkTap.svelte.test.ts.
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

const CONTENT = 'Plain text with [the task](/alice/ws/tasks/TASK-5) inside.';

let target: HTMLElement;
let instance: Record<string, unknown> | null = null;
let tiptap: TiptapEditor | null = null;

function mountEditor(props: Record<string, unknown>) {
	const base: Record<string, unknown> = {
		content: CONTENT,
		itemId: 'item-4990',
		onEditor: (e: TiptapEditor) => {
			tiptap = e;
		},
	};
	// Each prop is read through a getter, so a reactive `props` object stays live.
	const merged: Record<string, unknown> = {};
	for (const src of [base, props])
		for (const key of Object.keys(src))
			Object.defineProperty(merged, key, { enumerable: true, configurable: true, get: () => src[key] });
	instance = mount(BodyEditor, { target, props: merged }) as Record<string, unknown>;
	flushSync();
}

const paragraph = () => target.querySelector('p')!;
const anchor = (text: string) =>
	Array.from(target.querySelectorAll<HTMLAnchorElement>('a')).find((a) => a.textContent === text)!;

function tap(el: Element, { t, x = 20, y = 30 }: { t: number; x?: number; y?: number }) {
	const e = new MouseEvent('click', { bubbles: true, cancelable: true, button: 0, clientX: x, clientY: y });
	Object.defineProperty(e, 'timeStamp', { value: t });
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
	vi.restoreAllMocks();
});

describe('Editor onReadonlyDoubleTap (TASK-4990)', () => {
	it('not editable, callback set: two taps 100ms apart at same coords call it once with posAtCoords().pos', () => {
		const onDoubleTap = vi.fn();
		mountEditor({ editable: false, onReadonlyDoubleTap: onDoubleTap });
		expect(tiptap!.isEditable).toBe(false);
		const posSpy = vi.spyOn(tiptap!.view, 'posAtCoords').mockReturnValue({ pos: 5, inside: -1 });

		tap(paragraph(), { t: 1000, x: 40, y: 50 });
		expect(onDoubleTap).not.toHaveBeenCalled();

		tap(paragraph(), { t: 1100, x: 40, y: 50 });
		expect(posSpy).toHaveBeenCalledWith({ left: 40, top: 50 });
		expect(onDoubleTap).toHaveBeenCalledTimes(1);
		expect(onDoubleTap).toHaveBeenCalledWith(5);
	});

	it('passes null when posAtCoords returns null', () => {
		const onDoubleTap = vi.fn();
		mountEditor({ editable: false, onReadonlyDoubleTap: onDoubleTap });
		vi.spyOn(tiptap!.view, 'posAtCoords').mockReturnValue(null);

		tap(paragraph(), { t: 1000, x: 40, y: 50 });
		tap(paragraph(), { t: 1100, x: 40, y: 50 });
		expect(onDoubleTap).toHaveBeenCalledTimes(1);
		expect(onDoubleTap).toHaveBeenCalledWith(null);
	});

	it('passes null when posAtCoords throws', () => {
		const onDoubleTap = vi.fn();
		mountEditor({ editable: false, onReadonlyDoubleTap: onDoubleTap });
		vi.spyOn(tiptap!.view, 'posAtCoords').mockImplementation(() => {
			throw new Error('coords failed');
		});

		tap(paragraph(), { t: 1000, x: 40, y: 50 });
		tap(paragraph(), { t: 1100, x: 40, y: 50 });
		expect(onDoubleTap).toHaveBeenCalledTimes(1);
		expect(onDoubleTap).toHaveBeenCalledWith(null);
	});

	it('two taps 400ms apart do not trigger double-tap', () => {
		const onDoubleTap = vi.fn();
		mountEditor({ editable: false, onReadonlyDoubleTap: onDoubleTap });

		tap(paragraph(), { t: 1000, x: 40, y: 50 });
		tap(paragraph(), { t: 1400, x: 40, y: 50 });
		expect(onDoubleTap).not.toHaveBeenCalled();
	});

	it('two taps 40px apart do not trigger double-tap', () => {
		const onDoubleTap = vi.fn();
		mountEditor({ editable: false, onReadonlyDoubleTap: onDoubleTap });

		tap(paragraph(), { t: 1000, x: 40, y: 50 });
		tap(paragraph(), { t: 1100, x: 80, y: 50 });
		expect(onDoubleTap).not.toHaveBeenCalled();
	});

	it('three quick taps call it once (the completed pair resets)', () => {
		const onDoubleTap = vi.fn();
		mountEditor({ editable: false, onReadonlyDoubleTap: onDoubleTap });
		vi.spyOn(tiptap!.view, 'posAtCoords').mockReturnValue({ pos: 3, inside: -1 });

		tap(paragraph(), { t: 1000, x: 40, y: 50 });
		tap(paragraph(), { t: 1100, x: 40, y: 50 });
		tap(paragraph(), { t: 1200, x: 40, y: 50 });
		expect(onDoubleTap).toHaveBeenCalledTimes(1);
	});

	it('a tap on a link then a tap on text does not trigger double-tap', () => {
		const onDoubleTap = vi.fn();
		const onLinkTap = vi.fn();
		mountEditor({ editable: false, onReadonlyDoubleTap: onDoubleTap, onReadonlyLinkTap: onLinkTap });

		tap(anchor('the task'), { t: 1000, x: 40, y: 50 });
		tap(paragraph(), { t: 1100, x: 40, y: 50 });
		expect(onLinkTap).toHaveBeenCalledTimes(1);
		expect(onDoubleTap).not.toHaveBeenCalled();
	});

	it('two taps on a link do not trigger double-tap, and the link callback fires per tap', () => {
		const onDoubleTap = vi.fn();
		const onLinkTap = vi.fn();
		mountEditor({ editable: false, onReadonlyDoubleTap: onDoubleTap, onReadonlyLinkTap: onLinkTap });

		tap(anchor('the task'), { t: 1000, x: 40, y: 50 });
		tap(anchor('the task'), { t: 1100, x: 40, y: 50 });
		expect(onDoubleTap).not.toHaveBeenCalled();
		expect(onLinkTap).toHaveBeenCalledTimes(2);
	});

	it('editable editor never calls onReadonlyDoubleTap', () => {
		const onDoubleTap = vi.fn();
		mountEditor({ editable: true, onReadonlyDoubleTap: onDoubleTap });
		expect(tiptap!.isEditable).toBe(true);

		tap(paragraph(), { t: 1000, x: 40, y: 50 });
		tap(paragraph(), { t: 1100, x: 40, y: 50 });
		expect(onDoubleTap).not.toHaveBeenCalled();
	});

	it('removing the callback prop via live update stops double-tap', () => {
		const onDoubleTap = vi.fn();
		const props = $state<Record<string, unknown>>({
			editable: false,
			onReadonlyDoubleTap: onDoubleTap,
		});
		mountEditor(props);
		const first = tiptap;

		props.onReadonlyDoubleTap = undefined;
		flushSync();
		expect(tiptap).toBe(first);

		tap(paragraph(), { t: 1000, x: 40, y: 50 });
		tap(paragraph(), { t: 1100, x: 40, y: 50 });
		expect(onDoubleTap).not.toHaveBeenCalled();
	});

	it('empty read-only body: a single tap calls onReadonlyDoubleTap once with pos', () => {
		const onDoubleTap = vi.fn();
		const onHint = vi.fn();
		mountEditor({ content: '', editable: false, onReadonlyDoubleTap: onDoubleTap, onReadonlyTapHint: onHint });
		expect(tiptap!.isEditable).toBe(false);
		expect(tiptap!.isEmpty).toBe(true);
		const posSpy = vi.spyOn(tiptap!.view, 'posAtCoords').mockReturnValue({ pos: 1, inside: -1 });

		tap(paragraph(), { t: 1000, x: 40, y: 50 });
		expect(posSpy).toHaveBeenCalledWith({ left: 40, top: 50 });
		expect(onDoubleTap).toHaveBeenCalledTimes(1);
		expect(onDoubleTap).toHaveBeenCalledWith(1);
		expect(onHint).not.toHaveBeenCalled();
	});

	it('non-empty read-only body: a single tap does not call onReadonlyDoubleTap or onReadonlyTapHint', () => {
		const onDoubleTap = vi.fn();
		const onHint = vi.fn();
		mountEditor({ editable: false, onReadonlyDoubleTap: onDoubleTap, onReadonlyTapHint: onHint });
		expect(tiptap!.isEmpty).toBe(false);

		tap(paragraph(), { t: 1000, x: 40, y: 50 });
		expect(onDoubleTap).not.toHaveBeenCalled();
		expect(onHint).not.toHaveBeenCalled();
	});

	it('non-empty read-only body: three taps 500ms apart at the same point call onReadonlyTapHint once and onReadonlyDoubleTap never', () => {
		const onDoubleTap = vi.fn();
		const onHint = vi.fn();
		mountEditor({ editable: false, onReadonlyDoubleTap: onDoubleTap, onReadonlyTapHint: onHint });

		tap(paragraph(), { t: 1000, x: 40, y: 50 });
		tap(paragraph(), { t: 1500, x: 40, y: 50 });
		expect(onHint).not.toHaveBeenCalled();
		tap(paragraph(), { t: 2000, x: 40, y: 50 });

		expect(onHint).toHaveBeenCalledTimes(1);
		expect(onDoubleTap).not.toHaveBeenCalled();
	});

	it('a link tap between single taps resets the hint count', () => {
		const onDoubleTap = vi.fn();
		const onHint = vi.fn();
		const onLinkTap = vi.fn();
		mountEditor({
			editable: false,
			onReadonlyDoubleTap: onDoubleTap,
			onReadonlyTapHint: onHint,
			onReadonlyLinkTap: onLinkTap,
		});

		tap(paragraph(), { t: 1000, x: 40, y: 50 });
		tap(paragraph(), { t: 1500, x: 40, y: 50 });
		tap(anchor('the task'), { t: 1800, x: 40, y: 50 });
		tap(paragraph(), { t: 2000, x: 40, y: 50 });

		expect(onLinkTap).toHaveBeenCalledTimes(1);
		expect(onHint).not.toHaveBeenCalled();
		expect(onDoubleTap).not.toHaveBeenCalled();
	});

	it('editable editor calls neither onReadonlyDoubleTap nor onReadonlyTapHint (even on empty body or repeated taps)', () => {
		const onDoubleTap = vi.fn();
		const onHint = vi.fn();
		mountEditor({ content: '', editable: true, onReadonlyDoubleTap: onDoubleTap, onReadonlyTapHint: onHint });
		expect(tiptap!.isEditable).toBe(true);

		tap(paragraph(), { t: 1000, x: 40, y: 50 });
		tap(paragraph(), { t: 1500, x: 40, y: 50 });
		tap(paragraph(), { t: 2000, x: 40, y: 50 });
		expect(onDoubleTap).not.toHaveBeenCalled();
		expect(onHint).not.toHaveBeenCalled();
	});

	it('editor becoming editable resets the single-tap hint count', () => {
		const onDoubleTap = vi.fn();
		const onHint = vi.fn();
		const props = $state<Record<string, unknown>>({
			editable: false,
			onReadonlyDoubleTap: onDoubleTap,
			onReadonlyTapHint: onHint,
		});
		mountEditor(props);

		tap(paragraph(), { t: 1000, x: 40, y: 50 });
		tap(paragraph(), { t: 1500, x: 40, y: 50 });

		// Flip editable on and back off without clicking inside the editor.
		props.editable = true;
		flushSync();
		props.editable = false;
		flushSync();

		tap(paragraph(), { t: 2000, x: 40, y: 50 });
		expect(onHint).not.toHaveBeenCalled();
		expect(onDoubleTap).not.toHaveBeenCalled();
	});
});
