import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import AttachmentMediaPreview from './AttachmentMediaPreview.svelte';

// jsdom plays nothing: pause/load are spies. Playback is the browser suite's
// (e2e/attachment-media-preview.spec.ts).
const initial = {
	kind: 'video' as 'audio' | 'video',
	wsSlug: 'ws',
	attachmentId: 'a1',
	mime: 'video/webm' as string | null,
	label: 'clip.webm',
	revalidateToken: 0,
	onfail: undefined as ((player: HTMLMediaElement) => void) | undefined
};
const props = $state({ ...initial });

let target: HTMLElement;
let component: ReturnType<typeof mount> | undefined;
let pause: ReturnType<typeof vi.spyOn>;
let load: ReturnType<typeof vi.spyOn>;

const player = () => target.querySelector<HTMLMediaElement>('video, audio');
const alert = () => target.querySelector('[role="alert"]')?.textContent?.trim();
function set(next: Partial<typeof initial>) {
	Object.assign(props, next);
	flushSync();
}
function fail(el: HTMLMediaElement) {
	el.dispatchEvent(new Event('error'));
	flushSync();
}

beforeEach(() => {
	pause = vi.spyOn(HTMLMediaElement.prototype, 'pause').mockImplementation(() => {});
	load = vi.spyOn(HTMLMediaElement.prototype, 'load').mockImplementation(() => {});
	Object.assign(props, initial);
	target = document.body.appendChild(document.createElement('div'));
	component = mount(AttachmentMediaPreview, { target, props });
	flushSync();
});
afterEach(() => {
	if (component) unmount(component);
	component = undefined;
	target.remove();
	pause.mockRestore();
	load.mockRestore();
});

describe('AttachmentMediaPreview', () => {
	it('draws a video with controls on the canonical URL, inline and without autoplay', () => {
		const el = player()!;
		expect(el.tagName).toBe('VIDEO');
		expect(el.getAttribute('src')).toBe('/api/v1/workspaces/ws/attachments/a1');
		expect(el.controls).toBe(true);
		expect(el.hasAttribute('playsinline')).toBe(true);
		expect(el.getAttribute('preload')).toBe('metadata');
		expect(el.hasAttribute('autoplay')).toBe(false);
		expect(el.getAttribute('aria-label')).toBe('clip.webm');
	});

	it('draws audio with controls, the file icon and the same rules', () => {
		set({ kind: 'audio', mime: 'audio/mpeg', label: 'song.mp3' });
		const el = player()!;
		expect(el.tagName).toBe('AUDIO');
		expect(el.getAttribute('src')).toBe('/api/v1/workspaces/ws/attachments/a1');
		expect(el.controls).toBe(true);
		expect(el.getAttribute('preload')).toBe('metadata');
		expect(el.hasAttribute('autoplay')).toBe(false);
		expect(el.getAttribute('aria-label')).toBe('song.mp3');
		expect(target.querySelector('svg')).not.toBeNull();
	});

	it('says so when the browser cannot play the file, after telling its host', () => {
		const el = player()!;
		let attached = false;
		const onfail = vi.fn(() => (attached = el.isConnected));
		set({ onfail });
		fail(el);
		expect(onfail).toHaveBeenCalledExactlyOnceWith(el);
		expect(attached).toBe(true);
		expect(alert()).toBe("This browser can't play this file. You can still download it.");
		expect(player()).toBeNull();
	});

	it.each([
		['another attachment', { attachmentId: 'a2' }],
		['a restored parent', { revalidateToken: 1 }],
		['a new type', { mime: 'video/mp4' }]
	])('forgets the failure for %s', (_name, next) => {
		fail(player()!);
		expect(alert()).toBeDefined();
		set(next);
		expect(alert()).toBeUndefined();
		expect(player()).not.toBeNull();
	});

	it('leaves a healthy player alone when only the token changes', () => {
		const el = player();
		set({ revalidateToken: 1 });
		expect(player()).toBe(el);
		expect(pause).not.toHaveBeenCalled();
	});

	it.each([
		['another attachment', { attachmentId: 'a2' }],
		['a new kind', { kind: 'audio' as const, mime: 'audio/webm' }],
		['a new type', { mime: 'video/mp4' }]
	])('stops the old player and mounts a fresh one for %s', (_name, next) => {
		const old = player()!;
		set(next);
		expect(pause.mock.contexts).toEqual([old]);
		expect(load.mock.contexts).toEqual([old]);
		expect(old.hasAttribute('src')).toBe(false);
		expect(player()).not.toBe(old);
	});

	it('ignores an error the old player raises while or after it is torn down', () => {
		const old = player()!;
		load.mockImplementation(function (this: HTMLMediaElement) {
			this.dispatchEvent(new Event('error'));
		});
		set({ attachmentId: 'a2' });
		fail(old);
		expect(alert()).toBeUndefined();
		expect(player()).not.toBeNull();
	});

	it('stops the player on unmount, dropping the src before load()', async () => {
		const old = player()!;
		let srcAtLoad: string | null = 'unset';
		load.mockImplementation(function (this: HTMLMediaElement) {
			srcAtLoad = this.getAttribute('src');
		});
		await unmount(component!);
		component = undefined;
		expect(pause.mock.contexts).toEqual([old]);
		expect(srcAtLoad).toBeNull();
	});
});
