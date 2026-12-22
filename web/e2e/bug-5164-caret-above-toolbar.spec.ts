import type { APIRequestContext, Locator, Page } from '@playwright/test';
import { test, expect, type SuiteFixture } from './fixtures';
import {
	browserLogin,
	expectEditorMounted,
	seedDoc,
	SYNCED_BADGE_SELECTOR,
	SYNC_TIMEOUT,
} from './lib/collab-helpers';

const PARAGRAPH_COUNT = 30;
const KEYBOARD_HEIGHT = 350;
const body = (paragraphs: number) =>
	Array.from({ length: paragraphs }, (_, i) => `Paragraph ${i + 1} short line.`).join('\n\n');

async function openSeededDoc(
	page: Page,
	fixture: SuiteFixture,
	request: APIRequestContext,
	title: string,
	paragraphs = PARAGRAPH_COUNT,
): Promise<Locator> {
	const { slug } = await seedDoc(fixture, request, title);
	const patched = await request.patch(`/api/v1/workspaces/${fixture.workspaceSlug}/items/${slug}`, {
		headers: {
			Authorization: `Bearer ${fixture.apiToken}`,
			'Content-Type': 'application/json',
		},
		data: { content: body(paragraphs), replace: true },
	});
	expect(patched.ok(), await patched.text()).toBe(true);

	await browserLogin(page);
	await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/docs/${slug}`);
	const editor = await expectEditorMounted(page);
	await expect(page.locator(SYNCED_BADGE_SELECTOR)).toBeVisible({ timeout: SYNC_TIMEOUT });
	await expect(editor.locator('p')).toHaveCount(paragraphs, { timeout: SYNC_TIMEOUT });
	await expect(editor).toHaveAttribute('contenteditable', 'true');
	return editor;
}

// tap() can return before the browser has focused the editor. A phone raises its keyboard
// because of that focus, so a test must not raise one first.
async function tapToFocus(editor: Locator, paragraph: Locator): Promise<void> {
	await paragraph.tap({ position: { x: 40, y: 10 } });
	await expect(editor).toBeFocused();
}

async function tapLowParagraph(page: Page, editor: Locator, viewportHeight: number): Promise<void> {
	const index = await editor.locator('p').evaluateAll((nodes, vh) => {
		const idx = nodes.findIndex((node) => {
			const rect = node.getBoundingClientRect();
			return rect.top > vh - 300 && rect.bottom < vh - 60;
		});
		if (idx >= 0) return idx;
		return nodes.findIndex((node) => {
			const rect = node.getBoundingClientRect();
			return rect.bottom > vh - 320 && rect.bottom < vh - 20;
		});
	}, viewportHeight);
	expect(index, 'expected a paragraph positioned low on the full-height screen').toBeGreaterThanOrEqual(0);
	await tapToFocus(editor, editor.locator('p').nth(index));
}

async function caretAndToolbar(page: Page) {
	return page.evaluate(() => {
		const toolbar = document.querySelector<HTMLElement>('.mobile-toolbar');
		const sel = window.getSelection();
		if (!toolbar || !sel || sel.rangeCount === 0) return null;
		const range = sel.getRangeAt(0);
		const rects = range.getClientRects();
		let caretRect: DOMRect | undefined = rects[rects.length - 1];
		if (!caretRect || (caretRect.top === 0 && caretRect.bottom === 0 && caretRect.height === 0)) {
			const node = range.startContainer;
			const el = node.nodeType === Node.ELEMENT_NODE ? (node as Element) : node.parentElement;
			const para = el?.closest('p, li, h1, h2, h3, pre, blockquote') ?? el;
			caretRect = para?.getBoundingClientRect();
		}
		if (!caretRect) return null;
		const toolbarRect = toolbar.getBoundingClientRect();
		return {
			caretTop: caretRect.top,
			caretBottom: caretRect.bottom,
			toolbarTop: toolbarRect.top,
		};
	});
}

async function expectCaretAboveToolbar(page: Page, label: string): Promise<void> {
	await expect
		.poll(
			async () => {
				const m = await caretAndToolbar(page);
				return m !== null && m.caretBottom <= m.toolbarTop;
			},
			{ message: `${label}: caret bottom should sit at or above the formatting toolbar top` },
		)
		.toBe(true);
}

// A keyboard that covers the page: the visual viewport shrinks, the layout does not.
async function stubOverlayingKeyboard(page: Page): Promise<void> {
	await page.addInitScript(() => {
		class VisualViewportStub extends EventTarget {
			width = window.innerWidth;
			height = window.innerHeight;
			offsetTop = 0;
			offsetLeft = 0;
			pageTop = 0;
			pageLeft = 0;
			scale = 1;
		}
		const stub = new VisualViewportStub();
		Object.defineProperty(window, 'visualViewport', {
			configurable: true,
			get: () => stub,
		});
		(window as unknown as { __setVisualViewportHeight?: (height: number) => void }).__setVisualViewportHeight = (
			height: number,
		) => {
			stub.height = height;
			stub.dispatchEvent(new Event('resize'));
		};
	});
}

async function raiseOverlayingKeyboard(page: Page, fullHeight: number): Promise<void> {
	await page.evaluate((nextHeight) => {
		(window as unknown as { __setVisualViewportHeight: (height: number) => void }).__setVisualViewportHeight(
			nextHeight,
		);
	}, fullHeight - KEYBOARD_HEIGHT);
}

test.beforeEach(() => {
	test.skip(test.info().project.name !== 'mobile-chromium', 'phone formatting toolbar only');
});

test('keeps the caret line above the toolbar when the keyboard opens, while typing, and does not pull back on scroll', async ({
	page,
	fixture,
	request,
}) => {
	const full = page.viewportSize()!;
	const editor = await openSeededDoc(page, fixture, request, 'Caret above toolbar');

	// (a) Tap a paragraph low on the full-height screen, then raise the keyboard.
	await tapLowParagraph(page, editor, full.height);
	await page.setViewportSize({ width: full.width, height: full.height - KEYBOARD_HEIGHT });
	await expect(page.locator('.mobile-toolbar')).toBeVisible();
	await expectCaretAboveToolbar(page, 'after raising keyboard');

	// (b) Press Enter and type a line six times; check after each line.
	for (let i = 1; i <= 6; i++) {
		await page.keyboard.press('Enter');
		await page.keyboard.type(`Typed line ${i}`);
		await expectCaretAboveToolbar(page, `after line ${i}`);
	}

	// (d) Scroll the page's scroller to the top by script: it stays at the top.
	// The scroller is found, not named: it is whichever ancestor of the editor has moved.
	const scroller = await editor.evaluateHandle((el) => {
		let node = el.parentElement;
		while (node && node.scrollTop === 0) node = node.parentElement;
		return node;
	});
	expect(await scroller.evaluate((el) => el?.scrollTop ?? 0)).toBeGreaterThan(0);
	await scroller.evaluate((el) => {
		el!.scrollTop = 0;
	});
	await page.waitForTimeout(250);
	expect(await scroller.evaluate((el) => el!.scrollTop)).toBe(0);
});

test('keeps the caret line above the toolbar with an overlaying keyboard', async ({ page, fixture, request }) => {
	await stubOverlayingKeyboard(page);
	const full = page.viewportSize()!;
	const editor = await openSeededDoc(page, fixture, request, 'Caret overlay keyboard');

	await tapLowParagraph(page, editor, full.height);
	await raiseOverlayingKeyboard(page, full.height);
	await expect(page.locator('.mobile-toolbar')).toBeVisible();
	await expectCaretAboveToolbar(page, 'after raising overlaying keyboard');

	for (let i = 1; i <= 6; i++) {
		await page.keyboard.press('Enter');
		await page.keyboard.type(`Overlay line ${i}`);
		await expectCaretAboveToolbar(page, `overlay after line ${i}`);
	}
});

test('keeps the caret line above the toolbar when typing at the end of the last paragraph', async ({
	page,
	fixture,
	request,
}) => {
	const full = page.viewportSize()!;
	const editor = await openSeededDoc(page, fixture, request, 'Caret last paragraph');

	const lastParagraph = editor.locator('p').last();
	await lastParagraph.scrollIntoViewIfNeeded();
	await tapToFocus(editor, lastParagraph);
	await page.keyboard.press('End');

	await page.setViewportSize({ width: full.width, height: full.height - KEYBOARD_HEIGHT });
	await expect(page.locator('.mobile-toolbar')).toBeVisible();
	await expectCaretAboveToolbar(page, 'last paragraph after raising keyboard');

	for (let i = 1; i <= 6; i++) {
		await page.keyboard.press('Enter');
		await page.keyboard.type(`Appended line ${i}`);
		await expectCaretAboveToolbar(page, `last paragraph after line ${i}`);
	}
});

test('keeps the caret line above an overlaying keyboard in a one-paragraph document', async ({
	page,
	fixture,
	request,
}) => {
	await stubOverlayingKeyboard(page);
	const full = page.viewportSize()!;
	const editor = await openSeededDoc(page, fixture, request, 'Caret short doc', 1);

	await tapToFocus(editor, editor.locator('p').last());
	await page.keyboard.press('End');
	await raiseOverlayingKeyboard(page, full.height);
	await expect(page.locator('.mobile-toolbar')).toBeVisible();
	await expectCaretAboveToolbar(page, 'one-paragraph document after raising keyboard');

	for (let i = 1; i <= 3; i++) {
		await page.keyboard.press('Enter');
		await page.keyboard.type(`Short line ${i}`);
		await expectCaretAboveToolbar(page, `one-paragraph document after line ${i}`);
	}
});

// Focus arrives before the editor learns which position was tapped, so the toolbar can
// open while the editor still holds its old selection, here the end of the document.
test('keeps the tapped line above the toolbar when the keyboard opens before the editor has the tapped position', async ({
	page,
	fixture,
	request,
}) => {
	await stubOverlayingKeyboard(page);
	const full = page.viewportSize()!;
	const editor = await openSeededDoc(page, fixture, request, 'Caret keyboard first');

	await editor.evaluate((el, height) => {
		el.addEventListener(
			'focusin',
			() =>
				(window as unknown as { __setVisualViewportHeight: (height: number) => void }).__setVisualViewportHeight(
					height,
				),
			{ once: true },
		);
	}, full.height - KEYBOARD_HEIGHT);
	await tapLowParagraph(page, editor, full.height);
	await expect(page.locator('.mobile-toolbar')).toBeVisible();
	await expectCaretAboveToolbar(page, 'keyboard opened on focus');
});

test('keeps the tapped line above the toolbar when the keyboard was already up', async ({ page, fixture, request }) => {
	await stubOverlayingKeyboard(page);
	const full = page.viewportSize()!;
	const editor = await openSeededDoc(page, fixture, request, 'Caret keyboard already up');

	// As when moving from another field: the toolbar opens on this tap, over the line it hit.
	await raiseOverlayingKeyboard(page, full.height);
	const visibleBottom = full.height - KEYBOARD_HEIGHT;
	const paragraph = editor.locator('p').nth(3);
	await paragraph.evaluate((el, bottom) => {
		let scroller = el.parentElement;
		while (scroller && !(/auto|scroll/.test(getComputedStyle(scroller).overflowY) && scroller.scrollHeight > scroller.clientHeight))
			scroller = scroller.parentElement;
		(scroller ?? document.scrollingElement!).scrollTop += el.getBoundingClientRect().bottom - (bottom - 6);
	}, visibleBottom);
	const box = (await paragraph.boundingBox())!;
	expect(Math.abs(box.y + box.height - (visibleBottom - 6)), 'the tapped line sits where the toolbar opens').toBeLessThan(2);

	await tapToFocus(editor, paragraph);
	await expect(page.locator('.mobile-toolbar')).toBeVisible();
	await expectCaretAboveToolbar(page, 'keyboard already up');
});
