import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import { tick } from 'svelte';
import AgendaCompleted from './AgendaCompleted.svelte';
import type { AgendaEntry } from '#lib/types/index.ts';

afterEach(cleanup);
const done = (n: number): AgendaEntry => ({
	type: 'completed', at: '2031-03-10T09:00:00Z', day: '2031-03-10', item_ref: `TASK-${n}`, item_title: `Closed ${n}`,
	collection: 'tasks', workspace: 'w', workspace_name: 'Harbor', owner_username: 'alex',
});
const base = { zone: 'UTC', onaction: vi.fn() };
const settle = async () => { await new Promise(resolve => setTimeout(resolve, 0)); await tick(); };
const refs = () => [...document.querySelectorAll('.agenda-row')].map(row => row.getAttribute('data-ref'));
const line = (name: string | RegExp) => screen.queryByRole('button', { name });

describe('AgendaCompleted with its rows (the agenda page)', () => {
	it('counts the rows it is given, and shows no number when some may be missing', async () => {
		const view = render(AgendaCompleted, { ...base, completed: [done(1), done(2)] });
		await fireEvent.click(line('2 completed')!);
		expect(refs()).toEqual(['TASK-1', 'TASK-2']);
		await view.rerender({ ...base, completed: [done(1), done(2)], partial: true });
		expect(line('Completed')).toHaveAttribute('aria-expanded', 'true');
		expect(line(/\d/)).toBeNull(); expect(refs()).toEqual(['TASK-1', 'TASK-2']);
		await view.rerender({ ...base, completed: [], partial: true });
		expect(line(/completed/i)).toBeNull();
	});
});

describe('AgendaCompleted with a total (Home)', () => {
	it.each([null, 0])('draws nothing for %s', total => {
		const load = vi.fn();
		render(AgendaCompleted, { ...base, total, load });
		expect(document.querySelector('.completed')).toBeNull(); expect(load).not.toHaveBeenCalled();
	});
	it('reads the rows on every opening, with a loading line until they come', async () => {
		let answer!: (rows: AgendaEntry[]) => void;
		const load = vi.fn(() => new Promise<AgendaEntry[]>(resolve => { answer = resolve; }));
		render(AgendaCompleted, { ...base, total: 2, load });
		expect(load).not.toHaveBeenCalled();
		await fireEvent.click(line('2 completed')!);
		expect(load).toHaveBeenCalledTimes(1); expect(screen.getByRole('status')).toHaveTextContent('Loading…');
		answer([done(2), done(1)]); await settle();
		expect(refs()).toEqual(['TASK-2', 'TASK-1']); expect(screen.queryByRole('status')).toBeNull(); expect(screen.queryByText(/Showing the latest/)).toBeNull();
		await fireEvent.click(line('2 completed')!); await fireEvent.click(line('2 completed')!);
		expect(load).toHaveBeenCalledTimes(2);
	});
	it('says when the rows could not load, and tries again', async () => {
		const load = vi.fn<() => Promise<AgendaEntry[]>>().mockRejectedValueOnce(new Error('offline')).mockResolvedValue([done(1)]);
		render(AgendaCompleted, { ...base, total: 1, load });
		await fireEvent.click(line('1 completed')!); await settle();
		expect(screen.getByRole('alert')).toHaveTextContent('Could not load these. Try again.');
		expect(line('1 completed')).not.toBeNull();
		await fireEvent.click(screen.getByRole('button', { name: 'Retry' })); await settle();
		expect(screen.queryByRole('alert')).toBeNull(); expect(refs()).toEqual(['TASK-1']);
	});
	it('says the list is the latest when the total is larger', async () => {
		const rows = Array.from({ length: 500 }, (_, i) => done(i));
		render(AgendaCompleted, { ...base, total: 612, load: async () => rows });
		await fireEvent.click(line('612 completed')!); await settle();
		expect(screen.getByText('Showing the latest 500.')).toBeTruthy();
	});
	it('reads again when the total changes while it is open, and not while it is closed', async () => {
		const load = vi.fn(async () => [done(1)]);
		const view = render(AgendaCompleted, { ...base, total: 1, load });
		await view.rerender({ ...base, total: 2, load }); await settle();
		expect(load).not.toHaveBeenCalled();
		await fireEvent.click(line('2 completed')!); await settle(); expect(load).toHaveBeenCalledTimes(1);
		await view.rerender({ ...base, total: 2, load }); await settle(); expect(load).toHaveBeenCalledTimes(1);
		load.mockResolvedValue([done(3), done(2), done(1)]);
		await view.rerender({ ...base, total: 3, load }); await settle();
		expect(load).toHaveBeenCalledTimes(2); expect(refs()).toEqual(['TASK-3', 'TASK-2', 'TASK-1']);
	});
	it('shows only the newest read when two overlap', async () => {
		const answers: ((rows: AgendaEntry[]) => void)[] = [];
		const load = vi.fn(() => new Promise<AgendaEntry[]>(resolve => { answers.push(resolve); }));
		const view = render(AgendaCompleted, { ...base, total: 1, load });
		await fireEvent.click(line('1 completed')!);
		await view.rerender({ ...base, total: 2, load });
		answers[1]([done(2), done(1)]); await settle(); answers[0]([done(1)]); await settle();
		expect(refs()).toEqual(['TASK-2', 'TASK-1']);
	});
	it('drops the rows with the total, so the next person never sees them', async () => {
		let answer!: (rows: AgendaEntry[]) => void;
		const load = vi.fn<() => Promise<AgendaEntry[]>>().mockResolvedValueOnce([done(1)]).mockImplementation(() => new Promise(resolve => { answer = resolve; }));
		const view = render(AgendaCompleted, { ...base, total: 1, load });
		await fireEvent.click(line('1 completed')!); await settle(); expect(refs()).toEqual(['TASK-1']);
		await view.rerender({ ...base, total: null, load }); await view.rerender({ ...base, total: 1, load });
		expect(load).toHaveBeenCalledTimes(2); expect(refs()).toEqual([]);
		answer([done(7)]); await settle(); expect(refs()).toEqual(['TASK-7']);
	});
	it('draws nothing in the Agents view and keeps its rows for Mine', async () => {
		const load = vi.fn(async () => [done(1)]);
		const view = render(AgendaCompleted, { ...base, total: 1, load });
		await fireEvent.click(line('1 completed')!); await settle();
		await view.rerender({ ...base, total: 1, load, audience: 'agents' }); expect(line(/completed/)).toBeNull(); expect(refs()).toEqual([]);
		await view.rerender({ ...base, total: 1, load, audience: 'all' }); expect(refs()).toEqual(['TASK-1']); expect(load).toHaveBeenCalledTimes(1);
	});
});
