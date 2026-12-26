import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import type { AltTextPort, AltWriteResult, LightboxImage } from '#lib/attachments/events.ts';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { toastStore } from '#lib/stores/toast.svelte.ts';
import { runTopEscape, _resetEscapeStackForTests } from '#lib/stores/escapeStack.ts';
import { __resetViewerBackdropForTests } from '#lib/a11y/viewerBackdrop.ts';
import Lightbox from './Lightbox.svelte';

// Editing the alt text of the image the viewer was opened from: where it is offered,
// the form, and every way a save can be refused.
const head = vi.hoisted(() => vi.fn());
vi.mock('#lib/components/editor/attachment-metadata.ts', () => ({
	fetchAttachmentMetadata: () => head(),
	revalidateAttachmentMetadata: () => head(),
	invalidateAttachmentMetadata: vi.fn()
}));
const fit = vi.hoisted(() => ({ read: (): { top: number; height: number } | null => null }));
vi.mock('#lib/chat/viewportOwner.svelte.ts', () => ({ useViewportFit: () => ({ get box() { return fit.read(); } }) }));
let keyboardBox = $state.raw<{ top: number; height: number } | null>(null);
fit.read = () => keyboardBox;

const A = 'aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa';
const picture = (id: string, alt: string): LightboxImage =>
	({ id, alt, filename: null, mime_type: 'image/png', size_bytes: 9, width: 10, height: 10 });

let live: string | null;
let forced: AltWriteResult | null;
const write = vi.fn((next: string, expected: string): AltWriteResult => {
	if (forced) return forced;
	if (live === null) return 'gone';
	if (live !== expected) return 'changed';
	live = next;
	return 'saved';
});
const port: AltTextPort = { read: () => live, write };

const props = $state({
	images: [] as LightboxImage[],
	index: 0,
	wsSlug: 'ws',
	onClose: vi.fn<() => void>(),
	invoker: null as HTMLElement | null,
	mutationsEnabled: true,
	bodyEditable: true,
	altText: undefined as AltTextPort | undefined,
	openAltText: false
});
let app: ReturnType<typeof mount> | undefined;
const toast = vi.spyOn(toastStore, 'show');
const realRects = HTMLElement.prototype.getClientRects;

const one = <T extends HTMLElement>(sel: string) => document.querySelector<T>(sel);
const tool = (label: string) => one<HTMLButtonElement>(`.lightbox-tool[aria-label="${label}"]`);
const form = () => one<HTMLFormElement>('.attachment-alt');
const field = () => one<HTMLTextAreaElement>('.attachment-alt textarea')!;
const message = () => one('.attachment-alt [role="alert"]')?.textContent;
const button = (text: string) =>
	Array.from(form()!.querySelectorAll('button')).find((b) => b.textContent?.trim() === text)!;

async function settle() {
	for (let i = 0; i < 8; i++) {
		await Promise.resolve();
		flushSync();
	}
}
async function open() {
	app = mount(Lightbox, { target: document.body.appendChild(document.createElement('div')), props });
	flushSync();
	await settle();
}
async function openForm() {
	await open();
	tool('Alt text')!.focus();
	tool('Alt text')!.click();
	await settle();
}
/** As the image toolbar opens it, with the host's close. */
async function openFromToolbar() {
	const img = document.body.appendChild(document.createElement('img'));
	img.tabIndex = 0;
	Object.assign(props, { openAltText: true, invoker: img });
	props.onClose.mockImplementation(() => {
		unmount(app!);
		app = undefined;
	});
	await open();
	return img;
}
function type(text: string) {
	field().value = text;
	field().dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}
async function save(text?: string) {
	if (text !== undefined) type(text);
	button('Save').click();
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
	live = 'a diagram';
	forced = null;
	write.mockClear();
	head.mockReset().mockResolvedValue({
		status: 'ok', mime: 'image/png', size: 9, derived: [], uploaded_at: null, uploaded_by: null, uploaded_imported: false, filename: 'shot.png'
	});
	toast.mockReset().mockReturnValue('');
	Object.assign(props, {
		images: [picture(A, 'a diagram')], onClose: vi.fn(), invoker: null, mutationsEnabled: true, bodyEditable: true, altText: port, openAltText: false
	});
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

describe('the Alt text action', () => {
	it('sits before Rename', async () => {
		await open();
		const labels = Array.from(document.querySelectorAll('.lightbox-tool')).map((t) => t.getAttribute('aria-label'));
		expect(labels.slice(-3)).toEqual(['Alt text', 'Rename', 'Delete']);
	});

	it.each([
		['for a file that is not embedded', { altText: undefined }],
		['while the body may not be edited', { bodyEditable: false }]
	])('is absent %s', async (_name, values) => {
		Object.assign(props, values);
		await open();
		expect(tool('Alt text')).toBeNull();
		expect(tool('Rename')).not.toBeNull();
	});

	it('comes and goes with the right to edit the body', async () => {
		props.bodyEditable = false;
		await open();
		props.bodyEditable = true;
		flushSync();
		expect(tool('Alt text')).not.toBeNull();
		props.bodyEditable = false;
		flushSync();
		expect(tool('Alt text')).toBeNull();
	});

	it('says so when the image is already gone', async () => {
		await open();
		live = null;
		tool('Alt text')!.click();
		await settle();
		expect(form()).toBeNull();
		expect(one('.lightbox-toolbar-error')?.textContent).toBe('This image is no longer in the text.');
	});
});

describe('the alt text form', () => {
	it('starts from the live text, not the text the viewer was opened with', async () => {
		live = 'edited since';
		await openForm();
		expect(tool('Delete')).toBeNull();
		expect(document.activeElement).toBe(field());
		expect(field().value).toBe('edited since');
		expect(field().labels?.[0].textContent).toBe('Alt text');
		expect([field().rows, field().maxLength]).toEqual([3, 1000]);
		expect(form()!.textContent).toContain('Only this image in the text changes. If empty, reading views use the file name.');
	});

	it('saves, shows the new text on the image and keeps the file name as caption', async () => {
		await openForm();
		await save('  a [[new]]\n text ');
		expect(write).toHaveBeenCalledExactlyOnceWith('a [new] text', 'a diagram');
		expect(form()).toBeNull();
		expect(one<HTMLImageElement>('.lightbox-image')!.alt).toBe('a [new] text');
		expect(one('.lightbox-meta-name')?.textContent).toBe('shot.png');
		expect(toast).toHaveBeenCalledExactlyOnceWith('Alt text saved', 'success');
		expect(document.activeElement).toBe(tool('Alt text'));
		expect(props.onClose).not.toHaveBeenCalled();
	});

	it('can be cleared, and opens again from the empty text', async () => {
		await openForm();
		await save('   ');
		expect(write).toHaveBeenCalledExactlyOnceWith('', 'a diagram');
		expect(one<HTMLImageElement>('.lightbox-image')!.alt).toBe('Attachment');
		tool('Alt text')!.click();
		await settle();
		expect(field().value).toBe('');
	});

	it.each([['untouched', undefined], ['only its blanks', ' a  diagram ']])('closes without writing when the text is unchanged (%s)', async (_n, typed) => {
		await openForm();
		await save(typed);
		expect(form()).toBeNull();
		expect(write).not.toHaveBeenCalled();
		expect(toast).not.toHaveBeenCalled();
	});

	it('keeps a text it would not accept today until it is edited', async () => {
		live = `[[x]]  ${'y'.repeat(1200)}`;
		await openForm();
		expect(field().value).toBe(live);
		await save();
		expect(form()).toBeNull();
		expect(write).not.toHaveBeenCalled();
	});

	it('Enter saves, except while an input method is composing', async () => {
		await openForm();
		type('new');
		expect(key(field(), { key: 'Enter', isComposing: true }).defaultPrevented).toBe(true);
		expect(key(field(), { key: 'Enter', keyCode: 229 }).defaultPrevented).toBe(true);
		expect(write).not.toHaveBeenCalled();
		expect(key(field(), { key: 'Enter' }).defaultPrevented).toBe(true);
		await settle();
		expect(write).toHaveBeenCalledExactlyOnceWith('new', 'a diagram');
	});

	it('Enter on Cancel cancels', async () => {
		await openForm();
		type('new');
		expect(key(button('Cancel'), { key: 'Enter' }).defaultPrevented).toBe(false);
		button('Cancel').click();
		await settle();
		expect(form()).toBeNull();
		expect(write).not.toHaveBeenCalled();
		expect(document.activeElement).toBe(tool('Alt text'));
	});

	it('Escape closes only the form, from the field and from outside it', async () => {
		await openForm();
		const windowSaw = vi.fn();
		window.addEventListener('keydown', windowSaw);
		key(field(), { key: 'Escape', isComposing: true });
		expect(form()).not.toBeNull();
		expect(key(field(), { key: 'Escape' }).defaultPrevented).toBe(true);
		window.removeEventListener('keydown', windowSaw);
		expect(windowSaw).not.toHaveBeenCalled();
		expect(form()).toBeNull();
		expect(document.activeElement).toBe(tool('Alt text'));

		tool('Alt text')!.click();
		await settle();
		expect(runTopEscape()).toBe(true);
		flushSync();
		expect(form()).toBeNull();
		expect(props.onClose).not.toHaveBeenCalled();
		expect(runTopEscape()).toBe(true);
		expect(props.onClose).toHaveBeenCalledOnce();
	});

	it('keeps the arrow and zoom keys for the field', async () => {
		await openForm();
		for (const k of ['ArrowRight', 'ArrowLeft', 'Home', '0', '+']) expect(key(field(), { key: k }).defaultPrevented).toBe(false);
		expect(form()).not.toBeNull();
	});

	it('fits the viewer above the on-screen keyboard while it is up', async () => {
		const box = () => { const { top, height, bottom } = one('.lightbox-backdrop')!.style; return [top, height, bottom]; };
		await openForm();
		keyboardBox = { top: 12, height: 420 };
		flushSync();
		expect(box()).toEqual(['12px', '420px', 'auto']);
		button('Cancel').click();
		flushSync();
		expect(box()).toEqual(['', '', '']);
	});
});

describe('a save that is refused', () => {
	it('changed: keeps what was typed, shows the live text, and replaces it on the second Save', async () => {
		await openForm();
		live = 'theirs';
		await save('mine');
		expect(message()).toBe('The alt text is now “theirs”. Save again to replace it.');
		expect(field().value).toBe('mine');
		expect(document.activeElement).toBe(field());
		const described = field().getAttribute('aria-describedby')!.split(' ').map((id) => document.getElementById(id)?.textContent);
		expect(described).toContain(message());
		expect(live).toBe('theirs');
		await save();
		expect(write).toHaveBeenLastCalledWith('mine', 'theirs');
		expect(live).toBe('mine');
		expect(form()).toBeNull();
	});

	it('changed again before the second Save: asks again', async () => {
		await openForm();
		live = 'theirs';
		await save('mine');
		live = '';
		await save();
		expect(live).toBe('');
		expect(message()).toBe('The alt text is now empty. Save again to replace it.');
		expect(field().value).toBe('mine');
		await save();
		expect(live).toBe('mine');
	});

	it('changed to what was typed: nothing left to write', async () => {
		await openForm();
		live = 'theirs';
		await save('mine');
		await save('theirs');
		expect(write).toHaveBeenCalledOnce();
		expect(form()).toBeNull();
	});

	it('changed, then back to the text it started from: that is an edit', async () => {
		await openForm();
		live = 'theirs';
		await save('mine');
		await save('a diagram');
		expect(live).toBe('a diagram');
	});

	it('gone: says so and keeps what was typed', async () => {
		await openForm();
		live = null;
		await save('mine');
		expect(message()).toBe('This image is no longer in the text.');
		expect(field().value).toBe('mine');
		expect(toast).not.toHaveBeenCalled();
	});

	it('gone between the refusal and the read: says gone', async () => {
		await openForm();
		forced = 'changed';
		live = null;
		await save('mine');
		expect(message()).toBe('This image is no longer in the text.');
	});

	it('frozen: closes', async () => {
		await openForm();
		forced = 'frozen';
		await save('mine');
		expect(form()).toBeNull();
		expect(live).toBe('a diagram');
		expect(toast).not.toHaveBeenCalled();
	});

	it('closes as soon as the body may not be edited', async () => {
		await openForm();
		type('mine');
		props.bodyEditable = false;
		flushSync();
		expect(form()).toBeNull();
		expect(write).not.toHaveBeenCalled();
		expect(props.onClose).not.toHaveBeenCalled();
	});

	it('writes nothing once another person has signed in', async () => {
		let same = true;
		const fence = vi.spyOn(authStore, 'identityFence').mockImplementation(() => () => same);
		await openForm();
		same = false;
		await save('mine');
		fence.mockRestore();
		expect(write).not.toHaveBeenCalled();
		expect(form()).toBeNull();
	});
});

describe('opened from the image toolbar', () => {
	it('has the form up with the field focused', async () => {
		await openFromToolbar();
		expect(document.activeElement).toBe(field());
		expect(field().value).toBe('a diagram');
	});

	it.each([
		['Save', async () => save('new')],
		['Cancel', async () => button('Cancel').click()],
		['Escape in the field', async () => void key(field(), { key: 'Escape' })],
		['Escape outside it', async () => void runTopEscape()],
		['a body that may not be edited', async () => void (props.bodyEditable = false)]
	])('%s closes the viewer once and returns focus to the image', async (_name, act) => {
		const img = await openFromToolbar();
		await act();
		await settle();
		expect(props.onClose).toHaveBeenCalledOnce();
		expect(one('.lightbox-backdrop')).toBeNull();
		expect(document.activeElement).toBe(img);
	});

	it('the close button closes it once', async () => {
		await openFromToolbar();
		one('.lightbox-close')!.click();
		await settle();
		expect(props.onClose).toHaveBeenCalledOnce();
	});

	it('shows only the viewer when the body may not be edited', async () => {
		props.bodyEditable = false;
		await openFromToolbar();
		expect(form()).toBeNull();
		expect(props.onClose).not.toHaveBeenCalled();
	});
});
