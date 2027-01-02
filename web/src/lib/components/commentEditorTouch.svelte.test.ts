import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render } from '@testing-library/svelte';
import { tick } from 'svelte';
import type { Comment } from '#lib/types/index.ts';

const h = vi.hoisted(() => ({ coarse: false, upload: (): Promise<unknown> => new Promise(() => {}) }));
vi.mock('#lib/stores/breakpoint.svelte.ts', async (orig) => {
	const real = await orig<typeof import('#lib/stores/breakpoint.svelte.ts')>();
	return {
		...real,
		viewport: new Proxy(real.viewport, { get: (t, k) => (k === 'isCoarsePointer' ? h.coarse : Reflect.get(t, k)) })
	};
});
vi.mock('#lib/api/client.ts', () => ({
	api: {
		timeline: { list: async () => ({ entries: [], has_more: false }) },
		attachments: { downloadUrl: () => '', upload: () => h.upload() }
	}
}));

vi.mock('#lib/stores/workspace.svelte.ts', () => ({ workspaceStore: { canEditItem: () => true } }));
vi.mock('$app/state', () => ({ page: { params: { workspace: 'ws' }, url: new URL('http://localhost/u/ws'), state: {} } }));

import CommentEditor from './CommentEditor.svelte';
import ItemTimeline from './timeline/ItemTimeline.svelte';
import TimelineCommentCard from './timeline/TimelineCommentCard.svelte';

const noop = () => {};
beforeEach(() => (h.coarse = false));
afterEach(cleanup);

describe('CommentEditor hints', () => {
	it.each([[undefined], [noop]])('shows none on a touch device', (onCancel) => {
		h.coarse = true;
		const { container } = render(CommentEditor, { wsSlug: 'ws', onSubmit: noop, onCancel });
		expect(container.querySelector('.ce-hint')).toBeNull();
		expect(container.textContent).not.toMatch(/Ctrl|Esc|paste|drop/);
	});

	function pasteFile(container: HTMLElement) {
		const paste = new Event('paste', { bubbles: true, cancelable: true });
		const file = new File(['x'], 'x.png', { type: 'image/png' });
		Object.assign(paste, { clipboardData: { files: [file], items: [{ kind: 'file', type: file.type, getAsFile: () => file }], types: ['Files'], getData: () => '' } });
		container.querySelector('.ProseMirror')!.dispatchEvent(paste);
	}

	it('still counts uploads on a touch device', async () => {
		h.coarse = true;
		const { container } = render(CommentEditor, { wsSlug: 'ws', onSubmit: noop });
		pasteFile(container);
		await vi.waitFor(() => expect(container.querySelector('.ce-hint')?.textContent).toContain('Uploading 1 file…'));
	});

	it('says an uploaded file stays on the item if the comment is canceled', async () => {
		vi.spyOn(h, 'upload').mockResolvedValueOnce({ id: 'a1', filename: 'x.png', mime: 'image/png', category: 'image', size: 1 });
		const { container } = render(CommentEditor, { wsSlug: 'ws', itemId: 'item', onSubmit: noop, onCancel: noop });
		pasteFile(container);
		await vi.waitFor(() =>
			expect(container.querySelector('.ce-hint')?.textContent).toBe('Saved to Attachments. Stays there if you cancel.')
		);
	});

	it('keeps the desktop text', () => {
		const text = (onCancel?: () => void) =>
			render(CommentEditor, { wsSlug: 'ws', onSubmit: noop, onCancel }).container.querySelector('.ce-hint')?.textContent?.trim();
		expect(text()).toBe('Ctrl+Enter to submit · paste or drop an image');
		cleanup();
		expect(text(noop)).toBe('Ctrl+Enter to submit · Esc to cancel');
	});
});

describe('the new comment placeholder', () => {
	it.each([
		[true, 'Write a comment…'],
		[false, 'Write a comment… (paste or drop an image to attach)']
	])('coarse pointer %s: %s', async (coarse, expected) => {
		h.coarse = coarse;
		const { container } = render(ItemTimeline, {
			wsSlug: 'ws', itemSlug: 'TASK-1', itemId: 'item', collectionId: 'col', currentContent: ''
		});
		await vi.waitFor(() =>
			expect(container.querySelector('.compose [data-placeholder]')?.getAttribute('data-placeholder')).toBe(expected)
		);
	});
});

describe('the reply box placeholder', () => {
	it.each([
		[true, 'Write a reply…'],
		[false, 'Write a reply… (paste or drop an image to attach)']
	])('coarse pointer %s: %s', async (coarse, expected) => {
		h.coarse = coarse;
		const comment = {
			id: 'c', item_id: 'item', workspace_id: 'ws', author: 'Sam', body: 'Question', created_by: 'user',
			source: 'web', created_at: '2026-10-06T12:00:00Z', updated_at: '2026-10-06T12:00:00Z'
		} as Comment;
		const { container, getByRole } = render(TimelineCommentCard, {
			comment, wsSlug: 'ws', items: [], onDelete: noop, onReply: noop, onEdit: noop, onReaction: noop, onRemoveReaction: noop
		});
		getByRole('button', { name: /reply/i }).click();
		await tick();
		await vi.waitFor(() =>
			expect(container.querySelector('[data-placeholder]')?.getAttribute('data-placeholder')).toBe(expected)
		);
	});
});

describe('CommentEditor above the keyboard', () => {
	// An overlaying keyboard: the visual viewport shrinks, innerHeight does not.
	class Viewport extends EventTarget {
		width = 390;
		height = 800;
		pageTop = 0;
		pageLeft = 0;
		offsetTop = 0;
	}
	let vv: Viewport;
	beforeEach(() => {
		vv = new Viewport();
		vi.stubGlobal('visualViewport', vv);
		vi.stubGlobal('innerHeight', 800);
	});
	afterEach(() => vi.unstubAllGlobals());

	function setViewport(height: number) {
		vv.height = height;
		vv.dispatchEvent(new Event('resize'));
	}

	it.each([
		[true, true],
		[false, false]
	])('coarse pointer %s: fitted while the keyboard is up: %s', (coarse, fitted) => {
		h.coarse = coarse;
		const { container, unmount } = render(CommentEditor, { wsSlug: 'ws', onSubmit: noop });
		const root = container.querySelector<HTMLElement>('.comment-editor')!;
		container.querySelector<HTMLElement>('.ProseMirror')!.focus();
		const room = () => root.style.getPropertyValue('--ce-room') !== '';
		expect(room()).toBe(false);
		setViewport(450);
		expect(room()).toBe(fitted);
		container.querySelector<HTMLElement>('.ProseMirror')!.blur();
		expect(room()).toBe(fitted);
		setViewport(800);
		expect(room()).toBe(false);
		unmount();
	});
});
