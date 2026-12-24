import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';

// A failed Graph load offers a retry, and reloads when the connection returns.
// Neither recreates the renderer.
const renderer = vi.hoisted(() => ({ created: 0 }));

vi.mock('$app/state', async () => ({ page: (await import('../../../../test/mocks/reactivePage.svelte')).page }));
vi.mock('$app/navigation', () => ({ goto: vi.fn(async () => {}) }));
vi.mock('#lib/api/client.ts', () => ({ api: { graph: { get: vi.fn() }, items: { get: vi.fn() } } }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: { current: null, setCurrent: vi.fn(async () => {}) },
}));
// Every builder method chains; the getters the page reads answer with values.
vi.mock('3d-force-graph', () => ({
	default: class {
		constructor() {
			renderer.created++;
			let data: unknown = { nodes: [], links: [] };
			const self: object = new Proxy({}, {
				get: (_, name) => {
					if (name === 'graphData') return (next?: unknown) => (next ? ((data = next), self) : data);
					if (name === 'cameraPosition') return () => ({ x: 0, y: 0, z: 0 });
					if (name === 'controls') return () => ({});
					if (name === 'd3Force') return () => undefined;
					return () => self;
				},
			});
			return self;
		}
	},
}));
vi.mock('three-spritetext', () => ({ default: class {} }));

import { page } from '$app/state';
import { api } from '#lib/api/client.ts';
import type { GraphResponse } from '#lib/types/index.ts';
import { signalRecovered, __resetConnectivityForTests } from '#lib/services/connectivity.svelte.ts';
import GraphPage from './+page.svelte';

const load = vi.mocked(api.graph.get);
const GRAPH = {
	nodes: [{
		id: 'i1', ref: 'TASK-1', title: 'One', collection: 'tasks', status: 'open',
		is_terminal: false, child_count: 0, updated_at: '2026-01-01T00:00:00Z',
	}],
	edges: [],
} as unknown as GraphResponse;

const down = () => new Error('Service unavailable');
const pause = () => new Promise((r) => setTimeout(r, 20));
const failed = () => screen.findByText("Couldn't load the graph");
const content = () => waitFor(() => {
	expect(document.querySelector('.state-card')).toBeNull();
	expect(document.body.textContent).toMatch(/\b1 node\b/);
});

beforeEach(() => {
	load.mockReset().mockResolvedValue(GRAPH);
	renderer.created = 0;
	vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} });
	__resetConnectivityForTests();
	page.params = { username: 'dave', workspace: 'alpha' };
	page.url = new URL('http://localhost/dave/alpha/graph');
});
afterEach(() => {
	cleanup();
	__resetConnectivityForTests();
	vi.unstubAllGlobals();
});

describe('Graph after a failed load', () => {
	it('shows the error, and Try again sends the same request once', async () => {
		load.mockRejectedValueOnce(down());
		render(GraphPage);
		await failed();
		await waitFor(() => expect(renderer.created).toBe(1));
		const card = screen.getByRole('alert');
		expect(card.textContent).toContain('Service unavailable');
		const retry = screen.getByRole('button', { name: 'Try again' });
		// Only the card takes pointer events; the overlay around it does not.
		expect(card.classList.contains('state-card')).toBe(true);
		expect(card.contains(retry)).toBe(true);
		await fireEvent.click(retry);
		await content();
		expect(load.mock.calls).toEqual([['alpha', false], ['alpha', false]]);
		expect(renderer.created).toBe(1);
	});

	it('reloads once when the connection returns', async () => {
		load.mockRejectedValueOnce(down());
		render(GraphPage);
		await failed();
		await waitFor(() => expect(renderer.created).toBe(1));
		signalRecovered();
		await content();
		expect(load.mock.calls).toEqual([['alpha', false], ['alpha', false]]);
		expect(renderer.created).toBe(1);
	});

	it('shows the error again when the retry fails', async () => {
		load.mockRejectedValueOnce(down()).mockRejectedValueOnce(new Error('Still down'));
		render(GraphPage);
		await failed();
		await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
		await screen.findByText('Still down');
		expect(screen.getByRole('button', { name: 'Try again' })).toBeTruthy();
		expect(load).toHaveBeenCalledTimes(2);
	});

	it('leaves a healthy graph alone', async () => {
		render(GraphPage);
		await content();
		signalRecovered();
		await pause();
		expect(load).toHaveBeenCalledTimes(1);
	});

	it('offers no retry after a refusal, and does not ask again', async () => {
		load.mockRejectedValueOnce(Object.assign(new Error('Forbidden'), { code: 'forbidden' }));
		render(GraphPage);
		await screen.findByText("You don't have access to the graph");
		expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull();
		signalRecovered();
		await pause();
		expect(load).toHaveBeenCalledTimes(1);
	});

	it.each(['Try again', 'recovery'])('keeps Show completed on (%s)', async (how) => {
		render(GraphPage);
		await content();
		load.mockRejectedValueOnce(down());
		await fireEvent.click(screen.getByRole('checkbox', { name: 'Show completed' }));
		await failed();
		if (how === 'recovery') signalRecovered();
		else await fireEvent.click(screen.getByRole('button', { name: how }));
		await content();
		expect(load.mock.calls).toEqual([['alpha', false], ['alpha', true], ['alpha', true]]);
	});
});
