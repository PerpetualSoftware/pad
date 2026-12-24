import { expect, it } from 'vitest';
import { recentVisit } from './recentVisit.svelte.ts';

const tap = (path: string, params: Record<string, string> = {}) => {
	recentVisit.tap(new URL(`http://localhost${path}`), params);
	return recentVisit.take();
};

it.each([
	['an item page', '/dave/work/tasks/TASK-1', { workspace: 'work', slug: 'TASK-1' }, [{ ws: 'work', key: 'TASK-1' }]],
	['a board with an item open', '/dave/work/tasks?item=TASK-1', { workspace: 'work' }, [{ ws: 'work', key: 'TASK-1' }]],
	['an item page with another item open', '/dave/work/tasks/TASK-1?item=BUG-2', { workspace: 'work', slug: 'TASK-1' }, [{ ws: 'work', key: 'TASK-1' }, { ws: 'work', key: 'BUG-2' }]],
	['an item open on Home', '/?item=TASK-1&item_in=dave/work/tasks', {}, [{ ws: 'work', key: 'TASK-1' }]],
	['a board', '/dave/work/tasks', { workspace: 'work' }, []],
	['a page outside a workspace', '/?item=TASK-1', {}, []]
])('names what is open on %s', (_where, path, params, open) => {
	expect(tap(path, params as Record<string, string>)).toEqual(open);
});

it('is taken once, and counts every tap', () => {
	const before = recentVisit.taps;
	recentVisit.tap(new URL('http://localhost/dave/work/tasks/TASK-1'), { workspace: 'work', slug: 'TASK-1' });
	expect(recentVisit.taps).toBe(before + 1);
	expect(recentVisit.take()).toHaveLength(1);
	expect(recentVisit.take()).toEqual([]);
});
