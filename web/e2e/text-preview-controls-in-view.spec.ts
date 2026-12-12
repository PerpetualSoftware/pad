import type { Locator } from '@playwright/test';
import { test, expect } from './fixtures';
import { browserLogin, seedDoc } from './lib/collab-helpers';
import {
	DESKTOP, TILE, VIEWER, VIEWER_META, VIEWER_SHEET, VIEWER_TOOLBAR,
	itemUrl, uploadAttachment, viewerClose
} from './lib/attachment-viewer';

const lines = Array.from({ length: 400 }, (_, i) => i === 200 ? 'x'.repeat(600) : i);
const json = JSON.stringify(lines, null, 2);

async function box(locator: Locator) {
	const rect = await locator.boundingBox();
	if (!rect) throw new Error(`Missing box for ${locator}`);
	return rect;
}

test('Wrap stays in view at the bottom right of a wide text preview', async ({
	page, fixture, request, isMobile
}) => {
	if (!isMobile) await page.setViewportSize(DESKTOP);
	await browserLogin(page);
	const doc = await seedDoc(fixture, request, 'Wide text preview');
	await uploadAttachment(fixture, request, doc.id, 'wide.json', 'application/json', Buffer.from(json));
	await page.goto(itemUrl(fixture, doc.slug));
	await page.locator(TILE).click();

	const viewer = page.locator(VIEWER);
	const card = viewer.locator('.lightbox-text-scroll');
	const row = viewer.locator('.lightbox-text-controls');
	const wrap = row.getByRole('button', { name: 'Wrap' });
	await expect(wrap).toHaveAttribute('aria-pressed', 'false');
	const before = await box(wrap);

	if (isMobile) {
		await expect(page.locator(VIEWER_SHEET)).toBeVisible();
	} else {
		await card.focus();
		await page.keyboard.press('ArrowRight');
		await expect.poll(() => card.evaluate(el => el.scrollLeft)).toBeGreaterThan(0);
	}

	const end = await card.evaluate(el => {
		el.scrollTo(el.scrollWidth, el.scrollHeight);
		return { left: el.scrollLeft, top: el.scrollTop };
	});
	expect(end.left).toBeGreaterThan(0);
	expect(end.top).toBeGreaterThan(0);
	await expect(wrap).toBeInViewport({ ratio: 1 });
	expect(await box(wrap)).toEqual(before);
	expect(await wrap.evaluate(button => {
		const { x, y, width, height } = button.getBoundingClientRect();
		return document.elementFromPoint(x + width / 2, y + height / 2) === button;
	})).toBe(true);

	const controls = await box(row);
	const body = await box(card);
	expect(controls.x).toBe(body.x);
	expect(controls.width).toBe(body.width);
	expect(controls.y + controls.height).toBe(body.y);
	const caption = await box(page.locator(VIEWER_META));
	const toolbar = await box(page.locator(VIEWER_TOOLBAR));
	const close = await box(viewerClose(page));
	if (isMobile) {
		expect(close.y + close.height).toBeLessThanOrEqual(body.y);
	} else {
		expect(controls.y).toBeGreaterThanOrEqual(Math.max(toolbar.y + toolbar.height, close.y + close.height));
		expect(body.y + body.height).toBeLessThanOrEqual(caption.y);
		await page.mouse.click(controls.x + controls.width / 2, controls.y + controls.height / 2);
		await expect(viewer).toBeVisible();
	}

	await wrap.click();
	await expect(wrap).toHaveAttribute('aria-pressed', 'true');
	expect(await card.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);

	if (isMobile) {
		const visible = await box(card);
		const dockTop = Math.min(caption.y, toolbar.y);
		expect(visible.y + visible.height).toBeCloseTo(dockTop, 0);
		const last = await card.evaluate(el => {
			el.scrollTop = el.scrollHeight;
			const range = document.createRange();
			range.selectNodeContents(el.querySelector('pre')!);
			const { top, bottom } = Array.from(range.getClientRects()).at(-1)!;
			return { top, bottom };
		});
		expect(last.top).toBeGreaterThanOrEqual(visible.y);
		expect(last.bottom).toBeLessThanOrEqual(visible.y + visible.height);
		expect(last.bottom).toBeLessThanOrEqual(dockTop);
	} else {
		await page.mouse.click(body.x / 2, body.y + body.height / 2);
		await expect(viewer).toHaveCount(0);
	}
});
