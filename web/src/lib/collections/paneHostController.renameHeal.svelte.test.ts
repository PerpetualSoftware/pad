// BUG-5059: the pane's collection-rename heal is a heal navigation, so it is
// registered with the host's rename heal gate (trackRenameHeal) under the slug it
// navigates to; a page write the gate holds then waits for it. An item move (the
// pane closes) is an ordinary guarded navigation and is not registered.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';

vi.mock('$app/navigation', () => ({ goto: vi.fn(async () => {}), afterNavigate: vi.fn() }));
vi.mock('$lib/stores/breakpoint.svelte', () => ({ viewport: { isMobile: false } }));
vi.mock('$lib/stores/auth.svelte', () => ({ authStore: { userId: 'u1' } }));

import { page } from '$app/state';
import { goto } from '$app/navigation';
import { __resetChatSurfaceForTests } from '$lib/stores/chatSurface.svelte';
import { createPaneController } from './paneHostController';

function controller(trackRenameHeal: (slug: string, nav: Promise<boolean>) => Promise<boolean>) {
	return createPaneController({
		getOpenItemRef: () => 'TASK-1',
		cancelFollow: vi.fn(),
		focusPaneRegion: vi.fn(),
		captureReturnFocus: vi.fn(),
		setBypassNavGuard: vi.fn(),
		trackRenameHeal,
	});
}

beforeEach(() => {
	page.url = new URL('http://localhost/alice/ws/tasks?item=TASK-1');
	page.state = {};
	(page as { shallow: unknown }).shallow = null;
	__resetChatSurfaceForTests();
	vi.mocked(goto).mockClear();
});
afterEach(() => {
	__resetChatSurfaceForTests();
	vi.restoreAllMocks();
});

describe('pane collection-rename heal and the rename heal gate', () => {
	it('registers the rename navigation under the decoded new slug', async () => {
		const track = vi.fn((_slug: string, nav: Promise<boolean>) => nav);
		controller(track).handlePaneNavigateAway('/alice/ws/new%20jobs?item=TASK-1');
		expect(goto).toHaveBeenCalledTimes(1);
		expect(track).toHaveBeenCalledTimes(1);
		expect(track.mock.calls[0]![0]).toBe('new jobs');
		await expect(track.mock.calls[0]![1]).resolves.toBe(false);
	});

	it('an item move (no ?item=) is not a heal and is not registered', () => {
		const track = vi.fn((_slug: string, nav: Promise<boolean>) => nav);
		controller(track).handlePaneNavigateAway('/alice/ws/jobs/TASK-1');
		expect(goto).toHaveBeenCalledTimes(1);
		expect(track).not.toHaveBeenCalled();
	});
});
