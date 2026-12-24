import { cleanup, render, screen, within } from '@testing-library/svelte';
import { afterEach, expect, it, vi } from 'vitest';
import type { AdminUser } from '#lib/stores/admin.svelte.ts';
import UserOverviewTab from './UserOverviewTab.svelte';

const user = { id: 'u', created_at: '2026-01-01T00:00:00Z' } as AdminUser;

function showOverview(detail: Response) {
	vi.stubGlobal('fetch', vi.fn(async (path: string) => {
		switch (path) {
			case '/api/v1/admin/users/u/metrics':
				return Response.json({ days_since_write: 0, writes_7d: 42, collections_touched_30d: 3 });
			case '/api/v1/admin/users/u/activity?limit=20':
				return Response.json({ events: [] });
			case '/api/v1/admin/users/u/detail':
				return detail;
			default:
				throw new Error(`Unexpected request to ${path}`);
		}
	}));
	render(UserOverviewTab, { user, active: true });
	return within(screen.getByRole('region', { name: 'Policy notices' }));
}

afterEach(() => {
	cleanup();
	vi.unstubAllGlobals();
	vi.useRealTimers();
});

it('lists policy notice versions with their closing times, newest first', async () => {
	vi.setSystemTime(new Date('2026-12-15T12:00:00Z'));
	const section = showOverview(Response.json({ legal_notices: [
		{ version: 'v2', seen_at: '2026-12-15T10:00:00Z' },
		{ version: 'v3', seen_at: '2026-12-14T12:00:00Z' },
		{ version: 'v1', seen_at: '2026-12-15T11:55:00Z' }
	] }));
	const rows = await section.findAllByRole('listitem');
	expect(rows).toHaveLength(3);
	expect(rows[0]).toHaveTextContent(/v1\s*5m ago/);
	expect(rows[1]).toHaveTextContent(/v2\s*2h ago/);
	expect(rows[2]).toHaveTextContent(/v3\s*1d ago/);
});

it('shows None when the account has closed no policy notices', async () => {
	const section = showOverview(Response.json({ legal_notices: [] }));
	expect(await section.findByText('None')).toBeVisible();
});

it('keeps metrics visible when the policy notices request fails', async () => {
	const section = showOverview(new Response(null, { status: 503 }));
	expect(await section.findByText('503')).toBeVisible();
	const metrics = screen.getByRole('region', { name: 'Engagement metrics' });
	expect(await within(metrics).findByText('42')).toBeVisible();
});
