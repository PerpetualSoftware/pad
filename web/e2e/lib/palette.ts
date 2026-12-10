import type { Locator, Page } from '@playwright/test';

/**
 * The command palette's search input, addressed by role and accessible name
 * rather than by its placeholder, so a copy change to the placeholder does
 * not retarget every spec that opens the palette. The palette is the
 * `role=dialog` named "Search"; its input is the `combobox` named "Search".
 * Scoping to the dialog keeps the TopBar's "Search" button out of the match.
 */
export function paletteInput(page: Page): Locator {
	return page
		.getByRole('dialog', { name: 'Search', exact: true })
		.getByRole('combobox', { name: 'Search', exact: true });
}
