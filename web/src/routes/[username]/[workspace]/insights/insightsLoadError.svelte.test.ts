import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';

// A failed Insights load offers a retry, and reloads when the connection
// returns. The retry also brings back the collection list and the saved layout
// when those failed, and leaves them alone when they did not.
vi.mock('$app/state', async () => ({ page: (await import('../../../../test/mocks/reactivePage.svelte')).page }));
vi.mock('#lib/api/client.ts', () => ({
	api: {
		collections: { list: vi.fn() },
		report: { get: vi.fn(), getLayout: vi.fn(), saveLayout: vi.fn() },
	},
}));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: { current: null, currentMembership: null, setCurrent: vi.fn(async () => {}) },
}));

import { page } from '$app/state';
import { api } from '#lib/api/client.ts';
import type { Collection, ReportData, ReportLayout } from '#lib/types/index.ts';
import { signalRecovered, __resetConnectivityForTests } from '#lib/services/connectivity.svelte.ts';
import InsightsPage from './+page.svelte';

const report = vi.mocked(api.report.get);
const layout = vi.mocked(api.report.getLayout);
const list = vi.mocked(api.collections.list);

const REPORT: ReportData = {
	window: 'week',
	offset: 0,
	granularity: 'day',
	range_start: '2026-01-01T00:00:00Z',
	range_end: '2026-01-08T00:00:00Z',
	collections: [],
	buckets: [],
	totals: { created: 0, completed: 0, net_flow: 0 },
	completed_by_collection: [],
	status_distribution: [],
	cycle_time: { sample_size: 0, median_hours: 0, p90_hours: 0, by_collection: [] },
	wip: { open_count: 0, median_age_hours: 0, aging_buckets: [], by_collection: [] },
} as ReportData;
const DEFAULTS: ReportLayout = { hidden_cards: [], default_window: '', default_collections: [] };
const SAVED: ReportLayout = { hidden_cards: ['throughput'], default_window: 'month', default_collections: ['tasks'] };
const TASKS = { id: 'c1', slug: 'tasks', name: 'Tasks', icon: '', is_system: false, settings: '{}' } as unknown as Collection;

const down = () => new Error('Service unavailable');
const button = (name: string) => screen.getByRole('button', { name });
const pressed = (name: string) => button(name).getAttribute('aria-pressed');
const lastRequest = () => report.mock.calls[report.mock.calls.length - 1];
const pause = () => new Promise((r) => setTimeout(r, 20));
const content = () => screen.findByText('Net flow');
/** Mount during an outage. Applying the layout asks for the report again, so
 *  the report keeps failing until the page settles; then the server is back. */
async function mountFailed(err: Error = down()) {
	report.mockRejectedValue(err);
	render(InsightsPage);
	await settled();
	report.mockReset().mockResolvedValue(REPORT);
}
async function settled() {
	await pause();
	await screen.findByRole('alert');
}

beforeEach(() => {
	report.mockReset().mockResolvedValue(REPORT);
	layout.mockReset().mockResolvedValue(DEFAULTS);
	list.mockReset().mockResolvedValue([TASKS]);
	vi.mocked(api.report.saveLayout).mockReset().mockResolvedValue(DEFAULTS);
	__resetConnectivityForTests();
	page.params = { username: 'dave', workspace: 'alpha' };
	page.url = new URL('http://localhost/dave/alpha/insights');
});
afterEach(() => {
	cleanup();
	__resetConnectivityForTests();
});

describe('Insights after a failed load', () => {
	it('shows the error, and Try again sends the same request once', async () => {
		report.mockRejectedValue(down());
		render(InsightsPage);
		await settled();
		expect(screen.getByRole('alert').textContent).toContain("Couldn't load insights");
		expect(screen.getByRole('alert').textContent).toContain('Service unavailable');
		const asked = lastRequest();
		report.mockReset().mockResolvedValue(REPORT);
		await fireEvent.click(button('Try again'));
		await content();
		await pause();
		expect(screen.queryByRole('alert')).toBeNull();
		expect(report.mock.calls).toEqual([asked]);
	});

	it('reloads once when the connection returns', async () => {
		await mountFailed();
		signalRecovered();
		await content();
		await pause();
		expect(report).toHaveBeenCalledTimes(1);
	});

	it('shows the error again when the retry fails', async () => {
		await mountFailed();
		report.mockRejectedValue(new Error('Still down'));
		await fireEvent.click(button('Try again'));
		await screen.findByText('Still down');
		expect(button('Try again')).toBeTruthy();
		expect(report).toHaveBeenCalledTimes(1);
	});

	it('leaves a healthy page alone', async () => {
		render(InsightsPage);
		await content();
		await pause();
		const before = report.mock.calls.length;
		signalRecovered();
		await pause();
		expect(report).toHaveBeenCalledTimes(before);
		expect(layout).toHaveBeenCalledTimes(1);
		expect(list).toHaveBeenCalledTimes(1);
	});

	it('offers no retry after a refusal, and does not ask again', async () => {
		await mountFailed(Object.assign(new Error('Forbidden'), { code: 'forbidden' }));
		expect(screen.getByText("You don't have access to insights")).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull();
		signalRecovered();
		await pause();
		expect(report).not.toHaveBeenCalled();
	});

	it('keeps the window, the period and the collections', async () => {
		render(InsightsPage);
		await content();
		await pause();
		await fireEvent.click(button('Month'));
		await fireEvent.click(button('Tasks'));
		await content();
		report.mockRejectedValueOnce(down());
		await fireEvent.click(button('Previous period'));
		await settled();
		const before = report.mock.calls.length;
		await fireEvent.click(button('Try again'));
		await content();
		expect(report).toHaveBeenCalledTimes(before + 1);
		expect(lastRequest()).toEqual(['alpha', expect.objectContaining({ window: 'month', offset: 1, collections: ['tasks'] })]);
	});
});

describe('Insights: what else the retry brings back', () => {
	it('a failed collection list comes back with its chips', async () => {
		list.mockRejectedValueOnce(down());
		await mountFailed();
		expect(screen.queryByRole('button', { name: 'Tasks' })).toBeNull();
		await fireEvent.click(button('Try again'));
		await content();
		expect(await screen.findByRole('button', { name: 'Tasks' })).toBeTruthy();
		expect(list).toHaveBeenCalledTimes(2);
		expect(layout).toHaveBeenCalledTimes(1);
	});

	it('a failed layout is applied', async () => {
		layout.mockRejectedValueOnce(down()).mockResolvedValue(SAVED);
		await mountFailed();
		signalRecovered();
		await waitFor(() => expect(pressed('Month')).toBe('true'));
		await content();
		expect(lastRequest()[1]).toMatchObject({ window: 'month', collections: ['tasks'] });
		expect(screen.queryByRole('heading', { name: 'Throughput' })).toBeNull();
		expect(layout).toHaveBeenCalledTimes(2);
		expect(list).toHaveBeenCalledTimes(1);
		expect(api.report.saveLayout).not.toHaveBeenCalled();
	});

	it('a setting changed after a failed layout read is kept', async () => {
		layout.mockRejectedValueOnce(down()).mockResolvedValue(SAVED);
		await mountFailed();
		report.mockRejectedValue(down());
		await fireEvent.click(button('Day'));
		await settled();
		report.mockResolvedValue(REPORT);
		await fireEvent.click(button('Try again'));
		await content();
		expect(pressed('Day')).toBe('true');
		expect(layout).toHaveBeenCalledTimes(1);
	});

	it('a setting changed while the retry is reading the layout is kept', async () => {
		let answer!: (l: ReportLayout) => void;
		layout.mockRejectedValueOnce(down()).mockReturnValueOnce(new Promise((r) => (answer = r)));
		await mountFailed();
		await fireEvent.click(button('Try again'));
		await content();
		await fireEvent.click(button('Day'));
		answer(SAVED);
		await pause();
		expect(pressed('Day')).toBe('true');
		expect(lastRequest()[1]).toMatchObject({ window: 'day' });
	});

	it('a healthy layout is not read again', async () => {
		await mountFailed();
		await fireEvent.click(button('Try again'));
		await content();
		expect(layout).toHaveBeenCalledTimes(1);
		expect(list).toHaveBeenCalledTimes(1);
	});

	it('a failed layout in one workspace is not retried in the next', async () => {
		let answer!: (l: ReportLayout) => void;
		layout.mockRejectedValueOnce(down()).mockReturnValueOnce(new Promise((r) => (answer = r)));
		await mountFailed();
		report.mockRejectedValue(down());
		page.params = { username: 'dave', workspace: 'beta' };
		await waitFor(() => expect(layout).toHaveBeenCalledTimes(2));
		await settled();
		report.mockResolvedValue(REPORT);
		// Beta's first layout read is still in flight.
		await fireEvent.click(button('Try again'));
		await content();
		answer(SAVED);
		await waitFor(() => expect(pressed('Month')).toBe('true'));
		expect(layout.mock.calls.map((c) => c[0])).toEqual(['alpha', 'beta']);
	});
});
