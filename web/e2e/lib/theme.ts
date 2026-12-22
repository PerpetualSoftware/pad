import type { Page } from '@playwright/test';

/** The palette the page shows, whether it comes from data-theme or the system scheme. */
export function shownTheme(page: Page): Promise<string> {
	return page.evaluate(() => {
		const bg = getComputedStyle(document.documentElement).getPropertyValue('--bg-primary').trim();
		return ({ '#f5f5f9': 'light', '#0b0b10': 'dark' } as Record<string, string>)[bg] ?? bg;
	});
}
