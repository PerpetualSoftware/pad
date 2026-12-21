import { test, expect } from './fixtures';
import type { Page } from '@playwright/test';

/**
 * BUG-2844 — the sidebar footer's Settings entry must not wrap.
 *
 * WHY THIS IS AN E2E TEST AND NOT A COMPONENT TEST. The defect is a layout
 * outcome: five controls in 235px of usable row, and the Settings label
 * breaking onto a second line when it no longer fits. jsdom performs no
 * layout, so a vitest render of Sidebar.svelte reports the same geometry
 * whether the bug is present or not. Only a real engine can answer it.
 *
 * WHAT IT ASSERTS, and why not the row's height. Height would grow for other
 * reasons — a taller control, a changed line-height — so a height assertion
 * would fail for changes that are not this bug and pass for a wrap that
 * happened to keep the height. The discriminating observable is how many LINE
 * BOXES the label occupies: Range.getClientRects() returns one rect per line,
 * so the count IS the question, and a wrap is the only thing that makes it two.
 *
 * BOTH SUPPORTED WIDTHS, because the arithmetic differs and only one was ever
 * broken. Desktop is 260px of sidebar and carries five controls; below the
 * 768px breakpoint it is 280px AND drops the collapse button, so the same row
 * has four controls and 60px more for the label. Measured before the fix: two
 * line boxes on desktop, one on mobile. A desktop-only test would pass on a
 * change that broke the mobile arm, and vice versa.
 */

const DESKTOP = { width: 1280, height: 900 };
// Below the --sidebar-width breakpoint (max-width: 768px).
const MOBILE = { width: 700, height: 900 };

/**
 * Counts the line boxes the Settings label occupies.
 *
 * Distinct `top` values rather than rect count: a single line can yield
 * several rects when the content has multiple text nodes or inline children,
 * and counting those would report a wrap that is not there.
 */
async function settingsLineBoxes(page: Page): Promise<number> {
	return page.evaluate(() => {
		const settings = document.querySelector('.sidebar-footer .footer-row .settings-btn');
		if (!settings) return -1;
		const range = document.createRange();
		range.selectNodeContents(settings);
		const tops = [...range.getClientRects()]
			.filter((r) => r.width > 0 && r.height > 0)
			.map((r) => Math.round(r.top));
		return new Set(tops).size;
	});
}

async function openSidebarIfDrawer(page: Page, width: number) {
	if (width > 768) return;
	// On mobile the sidebar is a drawer and starts closed; its footer is
	// off-screen until opened, and measuring it closed reports a geometry no
	// user ever sees.
	const toggle = page.locator('button[aria-label*="idebar" i]').first();
	if (await toggle.count()) {
		await toggle.click().catch(() => {});
	}
}

for (const [name, viewport] of [
	['desktop', DESKTOP],
	['mobile', MOBILE]
] as const) {
	test(`sidebar footer: the Settings label stays on one line (${name})`, async ({
		page,
		fixture
	}) => {
		await page.setViewportSize(viewport);
		await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}`);
		await openSidebarIfDrawer(page, viewport.width);

		const row = page.locator('.sidebar-footer .footer-row');
		await expect(row).toBeVisible();

		// PREMISE FIRST: the row must actually hold the control this bug is
		// about. Without this the test passes trivially on a build where the
		// GitHub link — the control whose 32px pushed the label over the edge
		// (IDEA-2711) — was removed or never rendered.
		await expect(row.locator('.settings-btn')).toBeVisible();
		await expect(row.locator('.github-btn')).toBeVisible();

		expect(await settingsLineBoxes(page)).toBe(1);
	});
}

/**
 * The row's own layout, pinned because the fix depends on it.
 *
 * `.settings-btn` is the only shrinkable item, which is what makes every pixel
 * recovered from the gaps land in the label. If another control loses its
 * `flex-shrink: 0` the row starts distributing shrink elsewhere and the
 * headroom this fix bought silently drains — a change that would not fail the
 * line-box assertions until it had gone far enough to wrap again.
 */
test('sidebar footer: Settings is the only shrinkable control in the row', async ({
	page,
	fixture
}) => {
	await page.setViewportSize(DESKTOP);
	await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}`);
	// PREMISE FIRST, as the line-box test above does: the row renders before
	// the workspace has loaded, and Settings only joins it once
	// `workspaceStore.current` names the workspace (it is hidden from guests).
	// Measuring at the row's first paint read the other controls alone, all
	// `flex-shrink: 0`, and failed with [] (CI run 37248099139, mobile project).
	await expect(page.locator('.sidebar-footer .footer-row .settings-btn')).toBeVisible();

	const shrinkable = await page.evaluate(() => {
		const row = document.querySelector('.sidebar-footer .footer-row');
		if (!row) return null;
		return [...row.children]
			.filter((c) => getComputedStyle(c).flexShrink !== '0')
			.map((c) => c.className.split(' ')[0]);
	});

	expect(shrinkable).toEqual(['settings-btn']);
});

/**
 * BUG-5064 — a collection row cut by the nav's scroll edge stays legible.
 *
 * Reported as the "+ New Doc" button overlapping the last row. Nothing
 * overlaps: the collection nav overflows, and the sticky C116 fade on its
 * bottom edge ended in fully opaque --bg-secondary, so it painted over the
 * label of the row the scroll edge cuts, and that row read as covered by the
 * button below.
 *
 * WHAT IT ASSERTS, and why not pixels or hit-testing. elementFromPoint never
 * returns a pseudo-element, so it cannot see the fade at all. Sampling
 * screenshot pixels over the label depends on font rasterisation, the emoji
 * font and the theme, and would need a per-theme threshold. The fade is the
 * only layer between the label and the eye, so its own computed paint is the
 * question: the peak alpha it reaches (the alpha of its gradient stops times
 * the element's opacity) must stay below opaque, so the label shows through,
 * and above zero, so the bottom edge still says there is more below (C116).
 *
 * PREMISES FIRST: the nav must overflow, sit at scrollTop 0, and have a row
 * that the bottom edge actually cuts. A dedicated workspace with extra
 * collections guarantees the overflow without touching the shared one.
 */

/** Peak alpha of the nav's ::after fade: max stop alpha x opacity. */
async function navFadePeakAlpha(page: Page): Promise<number> {
	return page.evaluate(() => {
		const nav = document.querySelector('.collection-nav');
		if (!nav) return -1;
		const cs = getComputedStyle(nav, '::after');
		const img = cs.backgroundImage;
		// Each colour stop computes to rgb(), rgba() or color(<space> r g b / a).
		const alphas: number[] = [];
		for (const m of img.matchAll(/rgba?\(([^)]*)\)|color\(([^)]*)\)/g)) {
			if (m[1] !== undefined) {
				const parts = m[1].split(/[,/\s]+/).filter(Boolean);
				alphas.push(parts.length >= 4 ? parseFloat(parts[3]) : 1);
			} else {
				const slash = m[2].split('/');
				alphas.push(slash.length > 1 ? parseFloat(slash[1]) : 1);
			}
		}
		if (alphas.length === 0) return -1;
		return Math.max(...alphas) * parseFloat(cs.opacity);
	});
}

for (const [name, viewport] of [
	['desktop 1280x800', { width: 1280, height: 800 }],
	['phone 390x844', { width: 390, height: 844 }]
] as const) {
	test(`sidebar nav: a row cut by the scroll edge is not covered by an opaque fade (${name})`, async ({
		page,
		fixture,
		request
	}, testInfo) => {
		// Each project runs its own viewport, so the two arms are not
		// duplicated across desktop-chromium and mobile-chromium.
		test.skip(
			(viewport.width > 768) !== (testInfo.project.name === 'desktop-chromium'),
			'viewport belongs to the other project'
		);
		const headers = { Authorization: `Bearer ${fixture.apiToken}`, 'Content-Type': 'application/json' };
		const slug = `bug5064-${viewport.width}-${Date.now().toString(36)}`;
		const ws = await request.post('/api/v1/workspaces', { headers, data: { name: slug, slug } });
		expect(ws.ok(), await ws.text()).toBeTruthy();
		const wsSlug = (await ws.json()).slug;
		for (let i = 1; i <= 8; i++) {
			const c = await request.post(`/api/v1/workspaces/${wsSlug}/collections`, {
				headers,
				data: { name: `Extra ${i}`, icon: '📁' }
			});
			expect(c.ok(), await c.text()).toBeTruthy();
		}

		await page.setViewportSize(viewport);
		await page.goto(`/${fixture.adminUsername}/${wsSlug}`);
		const nav = page.locator('.collection-nav');
		await expect(nav.locator('.nav-item', { hasText: 'Extra 8' })).toHaveCount(1);
		if (viewport.width <= 768) {
			// The phone drawer has no toggle in the chrome; it opens on a left
			// edge swipe. CDP injects a real touch sequence.
			const cdp = await page.context().newCDPSession(page);
			await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: 5, y: 600 }] });
			for (const x of [20, 40, 70, 100]) {
				await cdp.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [{ x, y: 600 }] });
			}
			await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
			await expect(page.locator('aside.sidebar')).not.toHaveClass(/collapsed/);
		}
		await expect(nav).toBeVisible();
		// The drawer slides in; measure once it has settled.
		await expect
			.poll(async () => (await nav.boundingBox())?.x ?? -1, { timeout: 3000 })
			.toBeGreaterThanOrEqual(0);

		// Whether a row is cut depends on the row height, which follows the text
		// size. Move the edge to the middle of the row nearest it.
		const nudge = await nav.evaluate((n) => {
			const edge = n.getBoundingClientRect().bottom;
			const mids = [...n.querySelectorAll('.nav-item')].map((r) => {
				const b = r.getBoundingClientRect();
				return (b.top + b.bottom) / 2 - edge;
			});
			return Math.round(mids.reduce((a, b) => (Math.abs(b) < Math.abs(a) ? b : a)));
		});
		await page.setViewportSize({ width: viewport.width, height: viewport.height + nudge });

		const premise = await page.evaluate(() => {
			const n = document.querySelector('.collection-nav') as HTMLElement;
			const nb = n.getBoundingClientRect();
			const cut = [...n.querySelectorAll('.nav-item')].find((r) => {
				const b = r.getBoundingClientRect();
				return b.top < nb.bottom && b.bottom > nb.bottom;
			});
			return {
				overflowing: n.scrollHeight > n.clientHeight + 1,
				scrollTop: n.scrollTop,
				cutRow: !!cut
			};
		});
		expect(premise).toEqual({ overflowing: true, scrollTop: 0, cutRow: true });

		const peak = await navFadePeakAlpha(page);
		// Still a fade: the edge signals more content (C116).
		expect(peak).toBeGreaterThan(0);
		// Not opaque: the cut row's label shows through it.
		expect(peak).toBeLessThanOrEqual(0.8);
	});
}
