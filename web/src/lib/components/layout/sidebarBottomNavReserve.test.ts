// Source guard: on a phone the open sidebar ends at the top of the bottom nav
// (BUG-5065).
//
// BottomNav is fixed to the viewport bottom at z-index 40, above the mobile
// sidebar (z-index 30). The sidebar's footer is pinned (only the collection
// list scrolls), so if the sidebar runs to the viewport bottom the nav covers
// the footer's user row and no scroll can reveal it. While the nav is shown
// (`body.has-bottom-nav`), the sidebar's height must leave the nav's height and
// the bottom safe area out; without the nav it keeps the full height.
//
// This checks the CSS, not geometry; the measured boxes live with the fix.
import { describe, it, expect } from 'vitest';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

const raw = readFileSync(fileURLToPath(new URL('./Sidebar.svelte', import.meta.url)), 'utf8');
const style = raw.slice(raw.indexOf('<style'));
// Strip comments so prose quoting a rule cannot satisfy the guard.
const css = style.replace(/\/\*[\s\S]*?\*\//g, '');

function ruleBody(selector: RegExp): string | null {
	const m = css.match(new RegExp(`(?:^|[}\\s])${selector.source}\\s*\\{([^}]*)\\}`));
	return m ? m[1] : null;
}

describe('mobile sidebar height and the bottom nav', () => {
	it('subtracts the bottom nav and the bottom safe area while the nav is shown', () => {
		const body = ruleBody(/:global\(body\.has-bottom-nav\) \.sidebar\.mobile/);
		expect(body).not.toBeNull();
		// The 100vh fallback stays paired with the 100dvh value, in that order.
		expect(body).toMatch(
			/height: calc\(100vh - var\(--topbar-height\) - var\(--bottom-nav-height\) - env\(safe-area-inset-bottom, 0px\)\);\s*height: calc\(100dvh - var\(--topbar-height\) - var\(--bottom-nav-height\) - env\(safe-area-inset-bottom, 0px\)\);/,
		);
	});

	it('keeps the full height when no bottom nav is shown', () => {
		const body = ruleBody(/\.sidebar\.mobile/);
		expect(body).not.toBeNull();
		expect(body).toMatch(
			/height: calc\(100vh - var\(--topbar-height\)\);\s*height: calc\(100dvh - var\(--topbar-height\)\);/,
		);
		expect(body).not.toMatch(/bottom-nav-height/);
	});
});
