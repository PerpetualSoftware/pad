// BUG-5059: the pane's collection-rename heal is a heal navigation, so it is
// registered with the host's rename heal gate (trackRenameHeal) under the slug it
// navigates to; a page write the gate holds then waits for it. An item move (the
// pane closes) is an ordinary guarded navigation and is not registered.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';

vi.mock('$app/navigation', () => ({ goto: vi.fn(async () => {}), afterNavigate: vi.fn() }));
vi.mock('#lib/stores/breakpoint.svelte.ts', () => ({ viewport: { isMobile: false } }));
vi.mock('#lib/stores/auth.svelte.ts', () => ({ authStore: { userId: 'u1' } }));

import { page } from '$app/state';
import { goto } from '$app/navigation';
import { __resetChatSurfaceForTests } from '#lib/stores/chatSurface.svelte.ts';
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

	it("keeps the collection page's filter, sort and view params on the new slug", () => {
		page.url = new URL('http://localhost/alice/ws/tasks?status=open&sort=priority%3Adesc&view=table&q=deep%20link&item=TASK-1');
		const track = vi.fn((_slug: string, nav: Promise<boolean>) => nav);
		controller(track).handlePaneNavigateAway('/alice/ws/jobs?item=TASK-1');
		expect(goto).toHaveBeenCalledTimes(1);
		const target = new URL(vi.mocked(goto).mock.calls[0]![0] as string, 'http://localhost');
		expect(target.pathname).toBe('/alice/ws/jobs');
		expect(target.searchParams.get('status')).toBe('open');
		expect(target.searchParams.get('sort')).toBe('priority:desc');
		expect(target.searchParams.get('view')).toBe('table');
		expect(target.searchParams.get('q')).toBe('deep link');
		expect(target.searchParams.getAll('item')).toEqual(['TASK-1']);
	});

	it("the rename URL's own item wins over the page's", () => {
		page.url = new URL('http://localhost/alice/ws/tasks?status=open&item=old-slug');
		const track = vi.fn((_slug: string, nav: Promise<boolean>) => nav);
		controller(track).handlePaneNavigateAway('/alice/ws/jobs?item=new-slug');
		const target = new URL(vi.mocked(goto).mock.calls[0]![0] as string, 'http://localhost');
		expect(target.searchParams.getAll('item')).toEqual(['new-slug']);
		expect(target.searchParams.get('status')).toBe('open');
	});

	it('an item move (no ?item=) is not a heal and is not registered', () => {
		const track = vi.fn((_slug: string, nav: Promise<boolean>) => nav);
		controller(track).handlePaneNavigateAway('/alice/ws/jobs/TASK-1');
		expect(goto).toHaveBeenCalledTimes(1);
		expect(track).not.toHaveBeenCalled();
	});
});
