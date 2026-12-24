import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import { createRawSnippet, tick } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { page } from '$app/state';
import { api, type AuthSession } from '#lib/api/client.ts';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { legalNoticeStore } from '#lib/stores/legalNotice.svelte.ts';
import type { LegalNotice } from '#lib/types/index.ts';
import Layout from './+layout.svelte';

const afterNavigate = vi.hoisted(() => vi.fn());
vi.mock('$app/navigation', async (importOriginal) => ({
	...await importOriginal<typeof import('$app/navigation')>(),
	afterNavigate
}));
vi.mock('#lib/services/accessStream.svelte.ts', () => ({ accessStream: { start: vi.fn() } }));

const notice: LegalNotice = {
	version: 'v1',
	documents: ['terms'],
	summary: 'New terms for Pad.',
	effective_date: '2026-12-29',
	privacy_url: 'https://example.com/privacy',
	terms_url: 'https://example.com/terms'
};
const children = createRawSnippet(() => ({ render: () => '<div>Page content</div>' }));

beforeEach(() => {
	afterNavigate.mockClear();
	// Keep unrelated shell services offline.
	vi.stubGlobal('fetch', vi.fn(() => new Promise(() => {})));
	vi.spyOn(api.auth, 'session').mockResolvedValue({
		authenticated: true, user: { id: 'u1', email: 'user@example.com' }
	} as AuthSession);
	vi.spyOn(api.legalNotice, 'get').mockResolvedValue({ notice: null });
	vi.spyOn(api.legalNotice, 'markSeen').mockResolvedValue({ notice: null });
});

afterEach(async () => {
	cleanup();
	legalNoticeStore.stop();
	authStore.clear();
	await legalNoticeStore.load({ immediate: true });
	vi.restoreAllMocks();
	vi.unstubAllGlobals();
});

describe('policy notices in the root layout', () => {
	it.each(['/login', '/s/abc', '/verify-email/tok'])('keeps an existing notice off %s', async (path) => {
		page.url = new URL(path, 'http://localhost');
		await authStore.load();
		vi.mocked(api.legalNotice.get).mockResolvedValue({ notice });
		await legalNoticeStore.load({ immediate: true });
		render(Layout, { props: { children } });
		await screen.findByText('Page content');
		expect(legalNoticeStore.notice).toEqual(notice);
		expect(screen.queryByRole('dialog', { name: /updated our terms/ })).toBeNull();
	});

	it('waits for afterNavigate before displaying a deferred item-page notice', async () => {
		page.url = new URL('http://localhost/alice/ws/tasks/TASK-1');
		page.params = { username: 'alice', workspace: 'ws' };
		const stop = vi.spyOn(legalNoticeStore, 'stop');
		const view = render(Layout, { props: { children } });
		await screen.findByText('Page content');
		expect(api.legalNotice.get).toHaveBeenCalledExactlyOnceWith('u1');

		vi.mocked(api.legalNotice.get).mockResolvedValue({ notice });
		await legalNoticeStore.load({ immediate: false });
		await tick();
		expect(legalNoticeStore.pending).toEqual(notice);
		expect(legalNoticeStore.notice).toBeNull();
		expect(screen.queryByText(notice.summary)).toBeNull();

		// Opening Chat leaves the item page in place.
		for (const [callback] of afterNavigate.mock.calls) callback({ type: 'goto', shallow: true });
		await tick();
		expect(legalNoticeStore.pending).toEqual(notice);
		expect(screen.queryByText(notice.summary)).toBeNull();

		for (const [callback] of afterNavigate.mock.calls) callback({ type: 'link', shallow: false });
		await tick();
		expect(screen.getByRole('dialog', { name: /updated our terms/ })).toHaveTextContent(notice.summary);
		await fireEvent.click(screen.getByRole('button', { name: 'Got it' }));
		expect(api.legalNotice.markSeen).toHaveBeenCalledExactlyOnceWith('v1', 'u1');
		await view.unmount();
		expect(stop).toHaveBeenCalledTimes(1);
	});
});
