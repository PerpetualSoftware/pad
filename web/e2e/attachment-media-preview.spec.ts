import { test, expect } from './fixtures';
import type { APIRequestContext, Locator, Page } from '@playwright/test';
import { readFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { browserLogin, seedDoc } from './lib/collab-helpers';
import {
	TILE,
	VIEWER,
	VIEWER_FALLBACK,
	VIEWER_META,
	VIEWER_TOOLBAR,
	itemUrl,
	uploadAttachment,
	viewerClose,
	viewerDownloadAnchor
} from './lib/attachment-viewer';

/**
 * AUDIO AND VIDEO IN THE VIEWER, AND A FILE DROPPED ON THE STRIP (TASK-5336), in a real
 * browser against the built binary. jsdom has no media, CSP, layout or DataTransfer, so
 * playback, the policy, the player's own keys and the drop are only provable here.
 *
 * Runs on both projects at their own viewport: the phone gets the sheet layout. No MP4:
 * the Chromium in CI may lack H.264.
 */

const HERE = dirname(fileURLToPath(import.meta.url));
const STRIP = '.attachment-strip';
const HINT = `${STRIP} > .attachment-drop-hint`;
const PLAYER = `${VIEWER} .lightbox-media :is(video, audio)`;
const WAV = 'audio/wav';
const WEBM = 'video/webm';

/** Two seconds of a quiet 440 Hz tone: 8 kHz, 16-bit, mono PCM. */
function buildWav(seconds = 2, rate = 8000): Buffer {
	const samples = seconds * rate;
	const out = Buffer.alloc(44 + samples * 2);
	out.write('RIFF', 0, 'latin1');
	out.writeUInt32LE(36 + samples * 2, 4);
	out.write('WAVEfmt ', 8, 'latin1');
	out.writeUInt32LE(16, 16);
	out.writeUInt16LE(1, 20); // PCM
	out.writeUInt16LE(1, 22); // mono
	out.writeUInt32LE(rate, 24);
	out.writeUInt32LE(rate * 2, 28);
	out.writeUInt16LE(2, 32);
	out.writeUInt16LE(16, 34);
	out.write('data', 36, 'latin1');
	out.writeUInt32LE(samples * 2, 40);
	for (let i = 0; i < samples; i++) {
		out.writeInt16LE(Math.round(3000 * Math.sin((2 * Math.PI * 440 * i) / rate)), 44 + i * 2);
	}
	return out;
}

/** 320x180, two seconds, VP8, no audio track: ffmpeg's testsrc. */
const CLIP = readFileSync(resolve(HERE, 'fixtures', 'media', 'clip.webm'));
/** The same container header with the rest cut off: accepted by the server, unplayable. */
const BROKEN = CLIP.subarray(0, 64);

type Fixture = Parameters<typeof seedDoc>[0];
type Probe = { el: HTMLMediaElement; csp: string[] };

async function open(page: Page, fixture: Fixture, request: APIRequestContext, name: string, mime: string, bytes: Buffer) {
	await page.addInitScript(() => {
		const probe = window as unknown as { __csp: string[] };
		probe.__csp = [];
		document.addEventListener('securitypolicyviolation', (e) => probe.__csp.push(`${e.violatedDirective} ${e.blockedURI}`));
	});
	await browserLogin(page);
	const doc = await seedDoc(fixture, request, `Media ${name}`);
	const id = await uploadAttachment(fixture, request, doc.id, name, mime, bytes);
	// The server's word for the type, not the fixture's.
	const head = await request.head(`/api/v1/workspaces/${fixture.workspaceSlug}/attachments/${id}`, {
		headers: { Authorization: `Bearer ${fixture.apiToken}` }
	});
	expect(head.headers()['content-type']).toContain(mime);
	await page.goto(itemUrl(fixture, doc.slug));
	await page.locator(TILE).click();
	await expect(page.locator(VIEWER)).toBeVisible();
	return id;
}

const violations = (page: Page) => page.evaluate(() => (window as unknown as { __csp: string[] }).__csp);

/** Play, prove time moves, and keep a handle on the element for after it is gone. */
async function play(page: Page, player: Locator) {
	await expect.poll(() => player.evaluate((el: HTMLMediaElement) => el.readyState)).toBeGreaterThanOrEqual(1);
	expect(await player.evaluate((el: HTMLMediaElement) => el.paused), 'no autoplay').toBe(true);
	await player.evaluate(async (el: HTMLMediaElement) => {
		(window as unknown as Probe).el = el;
		el.loop = true; // so "still playing" cannot end by itself
		await el.play();
	});
	await expect.poll(() => player.evaluate((el: HTMLMediaElement) => el.currentTime)).toBeGreaterThan(0.2);
}

/**
 * Gone and silent: no source, nothing loaded, the clock still. Not `paused`: a phone's
 * player acts on a tap some 300 ms later, so a tap just before closing flips that flag on
 * the emptied element, with nothing to play. The wait is longer than that delay.
 */
async function expectStopped(page: Page) {
	const state = await page.evaluate(async () => {
		const { el } = window as unknown as Probe;
		const before = el.currentTime;
		await new Promise((r) => setTimeout(r, 600));
		return { attached: el.isConnected, src: el.getAttribute('src'), network: el.networkState, moved: el.currentTime !== before };
	});
	expect(state).toEqual({ attached: false, src: null, network: 0, moved: false }); // 0: NETWORK_EMPTY
}

async function expectClearOfChrome(page: Page, target: Locator) {
	const box = (await target.boundingBox())!;
	const view = page.viewportSize()!;
	expect(box.x).toBeGreaterThanOrEqual(0);
	expect(box.y).toBeGreaterThanOrEqual(0);
	expect(box.x + box.width).toBeLessThanOrEqual(view.width);
	expect(box.y + box.height).toBeLessThanOrEqual(view.height);
	for (const chrome of [page.locator(VIEWER_TOOLBAR), page.locator(VIEWER_META), viewerClose(page)]) {
		const c = (await chrome.boundingBox())!;
		const apart = c.x >= box.x + box.width || box.x >= c.x + c.width || c.y >= box.y + box.height || box.y >= c.y + c.height;
		expect(apart, `the player ${JSON.stringify(box)} is clear of ${JSON.stringify(c)}`).toBe(true);
	}
	return box;
}

test.describe('attachment viewer — audio and video (TASK-5336)', () => {
	test('a WAV plays under the real CSP and stops when the viewer closes', async ({ page, fixture, request }) => {
		const id = await open(page, fixture, request, 'tone.wav', WAV, buildWav());
		const audio = page.locator(PLAYER);
		await expect(audio).toHaveAttribute('aria-label', /tone\.wav/);
		await expect(audio).toHaveAttribute('src', new RegExp(`/attachments/${id}$`));
		await expect(page.locator(VIEWER_FALLBACK)).toHaveCount(0);
		await play(page, audio);
		const card = await expectClearOfChrome(page, page.locator(`${VIEWER} .attachment-media-audio`));
		expect(card.width).toBeLessThanOrEqual(480);

		await audio.focus();
		await page.keyboard.press('Escape');
		await expect(page.locator(VIEWER)).toHaveCount(0);
		await expectStopped(page);
		expect(await violations(page)).toEqual([]);
	});

	test('the audio player follows the theme', async ({ page, fixture, request }) => {
		await page.emulateMedia({ colorScheme: 'dark' });
		await open(page, fixture, request, 'tone.wav', WAV, buildWav());
		const audio = page.locator(PLAYER);
		await expect(audio).toHaveCSS('color-scheme', 'dark');
		await page.emulateMedia({ colorScheme: 'light' });
		await expect(audio).toHaveCSS('color-scheme', 'light');
	});

	test('a WebM plays at its own shape, keeps its keys and clicks, and stops on close', async ({ page, fixture, request }) => {
		await open(page, fixture, request, 'clip.webm', WEBM, CLIP);
		const video = page.locator(PLAYER);
		await play(page, video);
		const box = await expectClearOfChrome(page, video);
		expect(box.width).toBeLessThanOrEqual(320.5);
		expect(box.width / box.height).toBeCloseTo(320 / 180, 1);

		// The browser's own seek runs on the arrow: nothing of ours swallows the key.
		await video.evaluate((el: HTMLMediaElement) => {
			el.pause();
			el.currentTime = 0;
		});
		await video.focus();
		await page.keyboard.press('ArrowRight');
		await expect.poll(() => video.evaluate((el: HTMLMediaElement) => el.currentTime)).toBeGreaterThan(0);

		// A press on the picture, and one dragged off it, leave the viewer open.
		await page.mouse.click(box.x + box.width / 2, box.y + box.height / 3);
		await page.mouse.move(box.x + box.width / 2, box.y + box.height / 3);
		await page.mouse.down();
		await page.mouse.move(box.x + box.width / 2, box.y - 12, { steps: 4 });
		await page.mouse.up();
		await expect(page.locator(VIEWER)).toBeVisible();

		await video.evaluate((el: HTMLMediaElement) => el.play());
		// Chromium's player takes two quick clicks on the picture as a double click and goes
		// fullscreen, which would put the video under the last click.
		await page.waitForTimeout(500);
		// A press beside it closes, here right after a tap on the picture.
		await page.mouse.click(box.x + box.width / 2, box.y + box.height / 3);
		expect(await page.evaluate(() => document.fullscreenElement === null), 'not fullscreen').toBe(true);
		await page.mouse.click(box.x + box.width / 2, box.y - 12);
		await expect(page.locator(VIEWER)).toHaveCount(0);
		await expectStopped(page);
		expect(await violations(page)).toEqual([]);
	});

	test('Tab goes through the player and its controls and never leaves the viewer', async ({ page, fixture, request }) => {
		await open(page, fixture, request, 'clip.webm', WEBM, CLIP);
		const video = page.locator(PLAYER);
		await expect.poll(() => video.evaluate((el: HTMLMediaElement) => el.readyState)).toBeGreaterThanOrEqual(1);
		await viewerClose(page).focus();
		await page.keyboard.press('Shift+Tab');
		await expect(video).toBeFocused();
		await viewerClose(page).focus();
		const stops: string[] = [];
		for (let i = 0; i < 24; i++) {
			await page.keyboard.press('Tab');
			stops.push(
				await page.evaluate((viewer) => {
					const active = document.activeElement;
					if (!active || active === document.body) return 'page';
					if (!active.closest(viewer)) return `outside: ${active.outerHTML.slice(0, 80)}`;
					return active instanceof HTMLMediaElement ? 'player' : (active.getAttribute('aria-label') ?? active.tagName);
				}, VIEWER)
			);
		}
		// 'page' would be focus leaving for the browser's own toolbar.
		expect(stops.filter((s) => s === 'page' || s.startsWith('outside'))).toEqual([]);
		// More than one stop on the player is its own buttons, which a wrap would skip.
		expect(stops.filter((s) => s === 'player').length).toBeGreaterThan(1);
		expect(stops.indexOf('Close'), `came back round: ${stops}`).toBeGreaterThan(stops.indexOf('player'));

		// Backward goes through the player's buttons too: two in, one back, still the player.
		await video.focus();
		await page.keyboard.press('Tab');
		await page.keyboard.press('Tab');
		await expect(video).toBeFocused();
		await page.keyboard.press('Shift+Tab');
		await expect(video).toBeFocused();
	});

	test('a file the browser cannot play says so and keeps Download', async ({ page, fixture, request }) => {
		await open(page, fixture, request, 'broken.webm', WEBM, BROKEN);
		await expect(page.locator(VIEWER).getByRole('alert')).toHaveText(
			"This browser can't play this file. You can still download it."
		);
		await expect(page.locator(PLAYER)).toHaveCount(0);
		await expect(viewerDownloadAnchor(page)).toHaveAttribute('href', /\/attachments\//);
	});
});

test('a file dropped on the strip becomes a tile and leaves the body alone', async ({ page, fixture, request }) => {
	await browserLogin(page);
	const doc = await seedDoc(fixture, request, 'Strip drop');
	await uploadAttachment(fixture, request, doc.id, 'first.png');
	const content = async () => {
		const resp = await request.get(`/api/v1/workspaces/${fixture.workspaceSlug}/items/${doc.slug}`, {
			headers: { Authorization: `Bearer ${fixture.apiToken}` }
		});
		expect(resp.ok()).toBe(true);
		return ((await resp.json()) as { content: string }).content;
	};
	const before = await content();
	await page.goto(itemUrl(fixture, doc.slug));
	await expect(page.locator(TILE)).toHaveCount(1);
	const editor = page.locator('.editor-content .ProseMirror').first();
	await expect(editor).toBeVisible();
	const text = await editor.innerHTML();

	const transfer = await page.evaluateHandle((bytes) => {
		const dt = new DataTransfer();
		dt.items.add(new File([new Uint8Array(bytes)], 'dropped.wav', { type: 'audio/wav' }));
		return dt;
	}, [...buildWav(0.1)]);
	const tile = page.locator(TILE).first();
	await tile.dispatchEvent('dragover', { dataTransfer: transfer });
	await expect(page.locator(HINT)).toHaveText('Drop to attach');
	await tile.dispatchEvent('drop', { dataTransfer: transfer });

	await expect(page.locator(`${TILE}[aria-label*="dropped.wav"]`)).toBeVisible();
	await expect(page.locator(TILE)).toHaveCount(2);
	await expect(page.locator(HINT)).toHaveCount(0);
	expect(await editor.innerHTML()).toBe(text);
	expect(await content()).toBe(before);
});
