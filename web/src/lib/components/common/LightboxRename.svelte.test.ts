import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import { api, PadApiError } from '#lib/api/client.ts';
import {
	announceAttachmentRenamed,
	registerAttachmentDeletionListener,
	registerAttachmentRenamedListener,
	type LightboxImage
} from '#lib/attachments/events.ts';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { toastStore } from '#lib/stores/toast.svelte.ts';
import { runTopEscape, _resetEscapeStackForTests } from '#lib/stores/escapeStack.ts';
import { __resetViewerBackdropForTests } from '#lib/a11y/viewerBackdrop.ts';
import type { Attachment } from '#lib/types/index.ts';
import Lightbox from './Lightbox.svelte';

// Renaming from the viewer: the name it shows, the form, and where an answer
// goes when the viewer has moved on. The metadata HEAD is mocked; the event bus
// is real.
const head = vi.hoisted(() => vi.fn());
vi.mock('#lib/components/editor/attachment-metadata.ts', () => ({
	fetchAttachmentMetadata: (_ws: string, id: string) => head(id),
	revalidateAttachmentMetadata: (_ws: string, id: string) => head(id),
	invalidateAttachmentMetadata: vi.fn()
}));

// What the on-screen keyboard leaves free, null while it is down.
const fit = vi.hoisted(() => ({ read: (): { top: number; height: number } | null => null }));
vi.mock('#lib/chat/viewportOwner.svelte.ts', () => ({ useViewportFit: () => ({ get box() { return fit.read(); } }) }));
let keyboardBox = $state.raw<{ top: number; height: number } | null>(null);
fit.read = () => keyboardBox;

const A = 'aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa';
const B = 'bbbbbbbb-2222-4222-8222-bbbbbbbbbbbb';

function file(id: string, label: string | null): LightboxImage {
	return { id, alt: label ?? '', filename: label, mime_type: 'application/zip', size_bytes: 9, width: null, height: null };
}
const answer = (filename: string | null) => ({
	status: 'ok', mime: 'application/zip', size: 9, derived: [], uploaded_at: null, uploaded_by: null, uploaded_imported: false, filename
});
function deferred<T>() {
	let resolve!: (v: T) => void;
	let reject!: (e: unknown) => void;
	const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej; });
	return { promise, resolve, reject };
}

const props = $state({
	images: [] as LightboxImage[],
	index: 0,
	wsSlug: 'ws',
	onClose: vi.fn<() => void>(),
	mutationsEnabled: true
});
let app: ReturnType<typeof mount> | undefined;
let names: Record<string, string | null>;
const rename = vi.spyOn(api.attachments, 'rename');
const toast = vi.spyOn(toastStore, 'show');
const realRects = HTMLElement.prototype.getClientRects;

const one = <T extends HTMLElement>(sel: string) => document.querySelector<T>(sel);
const caption = () => one('.lightbox-meta-name')?.textContent;
const tool = (label: string) => one<HTMLButtonElement>(`.lightbox-tool[aria-label="${label}"]`);
const form = () => one<HTMLFormElement>('.attachment-rename');
const field = () => one<HTMLInputElement>('.attachment-rename input')!;
const button = (text: string) =>
	Array.from(form()!.querySelectorAll('button')).find((b) => b.textContent?.trim() === text)!;
const error = () => one('.attachment-rename [role="alert"]')?.textContent;

async function settle() {
	for (let i = 0; i < 8; i++) {
		await Promise.resolve();
		flushSync();
	}
}
async function open(images = [file(A, 'old label.zip')]) {
	props.images = images;
	app = mount(Lightbox, { target: document.body.appendChild(document.createElement('div')), props });
	flushSync();
	await settle();
}
async function openForm(images?: LightboxImage[]) {
	await open(images);
	tool('Rename')!.focus();
	tool('Rename')!.click();
	await settle();
}
function type(text: string) {
	field().value = text;
	field().dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}
async function save(text?: string) {
	if (text !== undefined) type(text);
	form()!.requestSubmit();
	await settle();
}
function key(target: HTMLElement, init: KeyboardEventInit & { keyCode?: number }) {
	const event = new KeyboardEvent('keydown', { bubbles: true, cancelable: true, ...init });
	target.dispatchEvent(event);
	flushSync();
	return event;
}

beforeEach(() => {
	keyboardBox = null;
	names = { [A]: 'report.zip', [B]: 'second.zip' };
	head.mockReset().mockImplementation(async (id: string) => answer(names[id]));
	rename.mockReset().mockImplementation(async (_ws, id, filename) => ({ id, filename }) as Attachment);
	toast.mockReset().mockReturnValue('');
	Object.assign(props, { index: 0, mutationsEnabled: true, onClose: vi.fn() });
	HTMLElement.prototype.getClientRects = () => [{}] as unknown as DOMRectList;
});
afterEach(() => {
	if (app) unmount(app);
	app = undefined;
	document.body.innerHTML = '';
	HTMLElement.prototype.getClientRects = realRects;
	_resetEscapeStackForTests();
	__resetViewerBackdropForTests();
});

describe('the name the viewer shows', () => {
	it.each([['an old label', 'old label.zip'], ['no label', null]])('is the stored one when opened with %s', async (_l, label) => {
		await open([file(A, label)]);
		expect(caption()).toBe('report.zip');
		expect(one('[role="dialog"]')?.getAttribute('aria-label')).toContain('report.zip');
		expect(one<HTMLAnchorElement>('.lightbox-tool[download]')?.getAttribute('download')).toBe('report.zip');
	});

	it('falls back to the label when the server sends no name, and Rename stays disabled', async () => {
		names[A] = null;
		await open();
		expect(caption()).toBe('old label.zip');
		expect(tool('Rename')!.disabled).toBe(true);
	});

	it('follows a rename, and a read that began before it does not bring the old name back', async () => {
		const slow = deferred<ReturnType<typeof answer>>();
		head.mockReturnValueOnce(slow.promise);
		await open();
		announceAttachmentRenamed({ workspaceSlug: 'ws', attachmentId: A, filename: 'new.zip' });
		await settle();
		expect(caption()).toBe('new.zip');
		slow.resolve(answer('report.zip'));
		await settle();
		expect(caption()).toBe('new.zip');
	});

	it('keeps a rename of another file in the set for when it is shown', async () => {
		await open([file(A, 'a.zip'), file(B, 'b.zip')]);
		head.mockReturnValue(new Promise(() => {}));
		announceAttachmentRenamed({ workspaceSlug: 'ws', attachmentId: B, filename: 'renamed.zip' });
		announceAttachmentRenamed({ workspaceSlug: 'other', attachmentId: A, filename: 'elsewhere.zip' });
		flushSync();
		expect(caption()).toBe('report.zip');
		one('.lightbox-nav.next')!.click();
		flushSync();
		expect(caption()).toBe('renamed.zip');
	});
});

describe('the Rename action', () => {
	it('sits before Delete, disabled until the name is known', async () => {
		const slow = deferred<ReturnType<typeof answer>>();
		head.mockReturnValueOnce(slow.promise);
		await open();
		const labels = Array.from(document.querySelectorAll('.lightbox-tool')).map((t) => t.getAttribute('aria-label'));
		expect(labels.slice(-2)).toEqual(['Rename', 'Delete']);
		expect(tool('Rename')!.disabled).toBe(true);
		slow.resolve(answer('report.zip'));
		await settle();
		expect(tool('Rename')!.disabled).toBe(false);
	});

	it('is absent without permission', async () => {
		props.mutationsEnabled = false;
		await open();
		expect(tool('Rename')).toBeNull();
		expect(tool('Download')).not.toBeNull();
	});
});

describe('the rename form', () => {
	it('takes the place of the toolbar with the name selected and the ending beside it', async () => {
		await openForm();
		expect(tool('Delete')).toBeNull();
		expect(document.activeElement).toBe(field());
		expect(field().labels?.[0].textContent).toBe('File name');
		expect(field().value).toBe('report');
		expect([field().selectionStart, field().selectionEnd]).toEqual([0, 6]);
		expect(one('.attachment-rename-ending')?.textContent).toBe('.zip');
		expect(form()!.textContent).toContain('Links already in text keep the old name.');
	});

	it('shows no fixed part for a file with no ending', async () => {
		names[A] = 'README';
		await openForm();
		expect(field().value).toBe('README');
		expect(one('.attachment-rename-ending')).toBeNull();
		await save('NOTES');
		expect(rename).toHaveBeenCalledWith('ws', A, 'NOTES');
	});

	it("shows the server's name, not the typed one, and returns focus to Rename", async () => {
		rename.mockResolvedValue({ id: A, filename: '_nul.zip' } as Attachment);
		const heard = vi.fn();
		const off = registerAttachmentRenamedListener(heard);
		await openForm();
		await save('nul.zip');
		off();
		expect(rename).toHaveBeenCalledExactlyOnceWith('ws', A, 'nul.zip');
		expect(heard).toHaveBeenCalledWith({ workspaceSlug: 'ws', attachmentId: A, filename: '_nul.zip' });
		expect(form()).toBeNull();
		expect(caption()).toBe('_nul.zip');
		expect(one<HTMLAnchorElement>('.lightbox-tool[download]')?.getAttribute('download')).toBe('_nul.zip');
		expect(toast).toHaveBeenCalledExactlyOnceWith('File renamed', 'success');
		expect(document.activeElement).toBe(tool('Rename'));
	});

	it('closes without a request when the name is unchanged', async () => {
		await openForm();
		await save();
		expect(form()).toBeNull();
		expect(rename).not.toHaveBeenCalled();
		expect(toast).not.toHaveBeenCalled();
	});

	it('Cancel closes it and returns focus to Rename', async () => {
		await openForm();
		button('Cancel').click();
		await settle();
		expect(form()).toBeNull();
		expect(document.activeElement).toBe(tool('Rename'));
		expect(props.onClose).not.toHaveBeenCalled();
	});

	it('Escape closes only the form, from the field and from outside it', async () => {
		await openForm();
		const windowSaw = vi.fn();
		window.addEventListener('keydown', windowSaw);
		const event = key(field(), { key: 'Escape' });
		window.removeEventListener('keydown', windowSaw);
		expect(event.defaultPrevented).toBe(true);
		expect(windowSaw).not.toHaveBeenCalled();
		expect(form()).toBeNull();
		expect(document.activeElement).toBe(tool('Rename'));

		tool('Rename')!.click();
		await settle();
		expect(runTopEscape()).toBe(true);
		flushSync();
		expect(form()).toBeNull();
		expect(props.onClose).not.toHaveBeenCalled();
		expect(runTopEscape()).toBe(true);
		expect(props.onClose).toHaveBeenCalledOnce();
	});

	it('leaves Enter and Escape to an input method that is composing', async () => {
		await openForm();
		// The page's Escape handlers listen on the window and would close the form.
		const onWindow = vi.fn();
		window.addEventListener('keydown', onWindow);
		key(field(), { key: 'Escape', isComposing: true });
		window.removeEventListener('keydown', onWindow);
		expect(onWindow).not.toHaveBeenCalled();
		expect(form()).not.toBeNull();
		expect(key(field(), { key: 'Enter', isComposing: true }).defaultPrevented).toBe(true);
		expect(key(field(), { key: 'Enter', keyCode: 229 }).defaultPrevented).toBe(true);
		expect(key(field(), { key: 'Enter' }).defaultPrevented).toBe(false);
	});

	it('keeps the arrow keys for the field instead of paging', async () => {
		await openForm([file(A, 'a.zip'), file(B, 'b.zip')]);
		for (const k of ['ArrowRight', 'ArrowLeft', 'Home', '0']) expect(key(field(), { key: k }).defaultPrevented).toBe(false);
		expect(form()).not.toBeNull();
		expect(one('.lightbox-counter')?.textContent).toBe('1 / 2');
	});

	it('ignores a second Save while one is running', async () => {
		const running = deferred<Attachment>();
		rename.mockReturnValue(running.promise);
		await openForm();
		await save('new');
		await save();
		expect(rename).toHaveBeenCalledOnce();
		expect(field().readOnly).toBe(true);
		expect(button('Saving…').getAttribute('aria-disabled')).toBe('true');
		running.resolve({ id: A, filename: 'new.zip' } as Attachment);
		await settle();
		expect(form()).toBeNull();
	});

	it.each([
		['invalid_filename', "A file name can't contain / or \\.", "A file name can't contain / or \\."],
		['forbidden', 'Insufficient permissions', "You don't have permission to rename this file."],
		['internal_error', 'boom', "Couldn't rename the file. Try again."]
	])('shows a %s failure in the form and keeps the typed text', async (code, message, shown) => {
		rename.mockRejectedValue(new PadApiError({ code, message }));
		await openForm();
		await save('a/b');
		expect(error()).toBe(shown);
		expect(field().value).toBe('a/b');
		expect(field().getAttribute('aria-invalid')).toBe('true');
		const described = field().getAttribute('aria-describedby')!.split(' ').map((id) => document.getElementById(id)?.textContent);
		expect(described).toContain(shown);
		expect(document.activeElement).toBe(field());
		expect(toast).not.toHaveBeenCalled();
		await save('fine');
		expect(rename).toHaveBeenCalledTimes(2);
	});

	it('treats a 404 as a deletion', async () => {
		rename.mockRejectedValue(new PadApiError({ code: 'not_found', message: 'Attachment not found' }));
		const deleted = vi.fn();
		const off = registerAttachmentDeletionListener(deleted);
		await openForm();
		await save('new');
		off();
		expect(deleted).toHaveBeenCalledWith(A);
		expect(props.onClose).toHaveBeenCalledOnce();
	});

	it('fits the viewer above the on-screen keyboard while it is up, and only then', async () => {
		const box = () => { const { top, height, bottom } = one('.lightbox-backdrop')!.style; return [top, height, bottom]; };
		await openForm();
		expect(box()).toEqual(['', '', '']);
		keyboardBox = { top: 12, height: 420 };
		flushSync();
		expect(box()).toEqual(['12px', '420px', 'auto']);
		button('Cancel').click();
		flushSync();
		expect(box()).toEqual(['', '', '']);
	});

	it('closes when permission goes', async () => {
		await openForm();
		props.mutationsEnabled = false;
		flushSync();
		expect(form()).toBeNull();
		expect(tool('Rename')).toBeNull();
	});

	it('sends nothing once another person has signed in', async () => {
		let same = true;
		const fence = vi.spyOn(authStore, 'identityFence').mockImplementation(() => () => same);
		await openForm();
		same = false;
		await save('new');
		fence.mockRestore();
		expect(rename).not.toHaveBeenCalled();
		expect(form()).toBeNull();
	});

	it('closes when the viewer moves on, and the late answer lands on the right file', async () => {
		const running = deferred<Attachment>();
		rename.mockReturnValue(running.promise);
		await openForm([file(A, 'a.zip'), file(B, 'b.zip')]);
		await save('new');
		one('.lightbox-nav.next')!.click();
		await settle();
		expect(form()).toBeNull();
		tool('Rename')!.click();
		await settle();
		type('typing');

		running.resolve({ id: A, filename: 'new.zip' } as Attachment);
		await settle();
		expect(toast).toHaveBeenCalledWith('File renamed', 'success');
		expect(caption()).toBe('second.zip');
		expect(field().value).toBe('typing');
		button('Cancel').click();
		one('.lightbox-nav.prev')!.click();
		await settle();
		expect(caption()).toBe('new.zip');
	});

	it('reports a failure in a toast when its form is gone, and blocks a second rename meanwhile', async () => {
		const running = deferred<Attachment>();
		rename.mockReturnValue(running.promise);
		await openForm();
		await save('new');
		key(field(), { key: 'Escape' });
		await settle();
		expect(tool('Rename')!.disabled).toBe(true);
		expect(document.querySelector('.attachment-viewer')!.contains(document.activeElement)).toBe(true);
		running.reject(new PadApiError({ code: 'internal_error', message: 'boom' }));
		await settle();
		expect(toast).toHaveBeenCalledExactlyOnceWith("Couldn't rename the file. Try again.", 'error');
		expect(tool('Rename')!.disabled).toBe(false);
	});
});
