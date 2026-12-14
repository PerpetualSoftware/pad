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
const BODY = Array.from({ length: PARAGRAPH_COUNT }, (_, i) => `Paragraph ${i + 1} short line.`).join('\n\n');

async function openSeededDoc(
	page: Page,
	fixture: SuiteFixture,
	request: APIRequestContext,
	title: string,
): Promise<Locator> {
	const { slug } = await seedDoc(fixture, request, title);
	const patched = await request.patch(`/api/v1/workspaces/${fixture.workspaceSlug}/items/${slug}`, {
		headers: {
			Authorization: `Bearer ${fixture.apiToken}`,
			'Content-Type': 'application/json',
		},
		data: { content: BODY, replace: true },
	});
	expect(patched.ok(), await patched.text()).toBe(true);

	await browserLogin(page);
	await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/docs/${slug}`);
	const editor = await expectEditorMounted(page);
	await expect(page.locator(SYNCED_BADGE_SELECTOR)).toBeVisible({ timeout: SYNC_TIMEOUT });
	await expect(editor.locator('p')).toHaveCount(PARAGRAPH_COUNT, { timeout: SYNC_TIMEOUT });
	return editor;
}

async function unlockBody(page: Page, editor: Locator): Promise<void> {
	await page.getByRole('button', { name: 'Edit', exact: true }).tap();
	await expect(editor).toHaveAttribute('contenteditable', 'true');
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
	await editor.locator('p').nth(index).tap({ position: { x: 40, y: 10 } });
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
	await unlockBody(page, editor);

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
	const beforeReset = await page.evaluate(() => {
		const scroller = document.querySelector<HTMLElement>('.main-content');
		if (!scroller) return -1;
		const prev = scroller.scrollTop;
		scroller.scrollTop = 0;
		return prev;
	});
	expect(beforeReset).toBeGreaterThan(0);

	await page.waitForTimeout(250);
	const afterReset = await page.evaluate(() => document.querySelector<HTMLElement>('.main-content')?.scrollTop ?? -1);
	expect(afterReset).toBe(0);
});

test('keeps the caret line above the toolbar with an overlaying keyboard', async ({ page, fixture, request }) => {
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

	const full = page.viewportSize()!;
	const editor = await openSeededDoc(page, fixture, request, 'Caret overlay keyboard');
	await unlockBody(page, editor);

	await tapLowParagraph(page, editor, full.height);
	await page.evaluate((nextHeight) => {
		(window as unknown as { __setVisualViewportHeight: (height: number) => void }).__setVisualViewportHeight(
			nextHeight,
		);
	}, full.height - KEYBOARD_HEIGHT);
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
	await unlockBody(page, editor);

	const lastParagraph = editor.locator('p').last();
	await lastParagraph.scrollIntoViewIfNeeded();
	await lastParagraph.tap({ position: { x: 40, y: 10 } });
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
