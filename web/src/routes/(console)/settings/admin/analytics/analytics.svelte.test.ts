import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte';
import type { AdminAnalytics } from '#lib/types/index.ts';
import Analytics from './+page.svelte';

const getAnalytics = vi.hoisted(() => vi.fn<(days: 7 | 30 | 90) => Promise<AdminAnalytics>>());
vi.mock('#lib/api/client.ts', () => ({ api: { admin: { getAnalytics } } }));

afterEach(() => {
	cleanup();
	getAnalytics.mockReset();
});

function fixture(empty = false, recordingSince: string | null = empty ? null : '2026-06-02'): AdminAnalytics {
	const value = (n: number) => empty ? 0 : n;
	const series = (...counts: number[]) => Array.from({ length: 30 }, (_, i) => ({
		date: `2026-06-${String(i + 1).padStart(2, '0')}`,
		count: value(counts[i] ?? 0)
	}));
	const workspace = {
		workspace_id: 'private-id', name: 'Private workspace name', slug: 'project-tools',
		owner_username: 'team-owner', events: 89, items_created: 34
	};
	return {
		window_days: 30,
		generated_at: '2026-06-30T12:34:00Z',
		signups: {
			human: series(2, 9), agent: series(5, 7), claimed: series(1, 2), expired: series(4),
			refusals: {
				totals: {
					disabled: value(6), rate_limited: value(7), network_cap: value(8),
					hourly_cap: value(9), terms_not_accepted: value(10)
				},
				series: []
			},
			unclaimed_live: { total: value(15), expires_within_1d: value(2), within_7d: value(5), later: value(8) },
			history_since: empty ? null : '2026-05-01',
			recording_since: recordingSince
		},
		active: {
			dau: value(13), wau: value(21), mau: value(36), new_active: value(10),
			returning_active: value(26), dau_series: series(0, 13)
		},
		usage: {
			workspaces_created: series(3), items_created: series(42),
			by_surface: { web: value(20), app: value(10), cli: value(5), agent: value(15) },
			mcp_calls: value(73), top_workspaces: empty ? [] : [workspace]
		},
		plans: { by_plan: { pro: value(37), unclaimed: value(15) } }
	};
}

it('renders the analytics panels, totals, and labeled daily bars', async () => {
	getAnalytics.mockResolvedValue(fixture());
	render(Analytics);
	await screen.findByRole('heading', { name: 'Signups' });
	for (const name of [
		'Analytics', 'Refusals', 'Live unclaimed trials', 'Active users', 'Usage',
		'Writes by surface', 'Top workspaces', 'Plans'
	]) {
		expect(screen.getByRole('heading', { name })).toBeInTheDocument();
	}
	for (const [label, count] of Object.entries({
		'Human signups': 11, 'Agent signups': 12, Claimed: 3, Expired: 4,
		DAU: 13, WAU: 21, MAU: 36, New: 10, Returning: 26, 'MCP calls': 73,
		'Signup switched off': 6, 'Rate limited': 7, 'Network daily cap': 8,
		'Hourly cap': 9, 'Terms not accepted': 10, Total: 15
	})) {
		expect(screen.getByText(label, { selector: 'dt' }).nextElementSibling?.textContent).toBe(String(count));
	}
	expect(screen.getByText('Unclaimed trial').closest('tr')).toHaveTextContent('15');
	expect(screen.getByText('Refusal counts start on 2026-06-02.')).toBeInTheDocument();
	expect(screen.getByRole('img', { name: 'Daily active users, 2026-06-01, Not recorded' })).toBeInTheDocument();
	expect(screen.getByRole('img', { name: 'Human signups, 2026-06-01, 2' })).toBeInTheDocument();
	expect(screen.getByRole('img', { name: 'Items created, 2026-06-01, 42' })).toBeInTheDocument();
});

it('loads 30 days by default and refetches when 7 days is selected', async () => {
	getAnalytics.mockResolvedValue(fixture());
	render(Analytics);
	await screen.findByRole('heading', { name: 'Signups' });
	expect(getAnalytics).toHaveBeenCalledWith(30);
	await fireEvent.click(screen.getByRole('button', { name: '7 days' }));
	expect(getAnalytics).toHaveBeenLastCalledWith(7);
});

it('shows only the workspace slug, owner username, events, and items created', async () => {
	getAnalytics.mockResolvedValue(fixture());
	const { container } = render(Analytics);
	const table = await screen.findByRole('table', { name: 'Top workspaces' });
	expect(within(table).getAllByRole('cell').map(cell => cell.textContent)).toEqual([
		'project-tools', 'team-owner', '89', '34'
	]);
	expect(container.innerHTML).not.toContain('Private workspace name');
	expect(container.innerHTML).not.toContain('private-id');
});

it('renders zero counts and missing history on an empty instance', async () => {
	getAnalytics.mockResolvedValue(fixture(true));
	render(Analytics);
	await screen.findByRole('heading', { name: 'Plans' });
	expect(screen.queryByRole('alert')).toBeNull();
	for (const label of ['Human signups', 'DAU', 'MCP calls']) {
		expect(screen.getByText(label, { selector: 'dt' }).nextElementSibling?.textContent).toBe('0');
	}
	expect(screen.getByText('Refusal counts have not been recorded yet.')).toBeInTheDocument();
	expect(screen.getByRole('img', { name: 'Daily active users, 2026-06-30, Not recorded' })).toBeInTheDocument();
});

it('treats zero days after recording began as recorded, with no refusal note', async () => {
	getAnalytics.mockResolvedValue(fixture(true, '2026-05-01'));
	render(Analytics);
	await screen.findByRole('heading', { name: 'Plans' });
	expect(screen.getByRole('img', { name: 'Daily active users, 2026-06-01, 0' })).toBeInTheDocument();
	expect(screen.queryByText(/Refusal counts/)).toBeNull();
});

it('shows loading and retries a failed request', async () => {
	getAnalytics.mockRejectedValueOnce(new Error('Unavailable')).mockResolvedValue(fixture());
	render(Analytics);
	expect(screen.getByRole('status')).toBeInTheDocument();
	expect(await screen.findByRole('alert')).toHaveTextContent('Unavailable');
	await fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
	expect(await screen.findByRole('heading', { name: 'Signups' })).toBeInTheDocument();
	expect(screen.queryByRole('alert')).toBeNull();
});
