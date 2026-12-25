import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render } from '@testing-library/svelte';
import { tick } from 'svelte';
import { navigating } from '../../test/mocks/app-state-reactive.svelte.ts';
import { history } from '../../test/mocks/app-navigation-history.svelte.ts';

/** TASK-5322: which lanes a board that Back renders again is asked to open. */
const user = vi.hoisted(() => ({ id: 'user-a' }));
vi.mock('$app/state', () => import('../../test/mocks/app-state-reactive.svelte.ts'));
vi.mock('$app/navigation', () => import('../../test/mocks/app-navigation-history.svelte.ts'));
vi.mock('#lib/stores/auth.svelte.ts', () => ({ authStore: { get user() { return { id: user.id }; } } }));
const { default: Harness } = await import('./__fixtures__/BoardPlaceHarness.svelte');

const windows = { expanded: ['lane:done'], grown: { 'lane:open': 51 } };
const none = { expanded: [], grown: {} };

beforeEach(() => {
	user.id = 'user-a';
	navigating.type = null;
	history.arriveIdle(null);
});
afterEach(cleanup);

function leave() {
	render(Harness, { group: 'status', windows, board: document.createElement('div') });
	const values = history.leave();
	cleanup();
	return values;
}
async function back(values: Record<string, unknown>, group = 'status') {
	history.pop();
	// The board is not rendered yet.
	const { component } = render(Harness, { group, windows: none, board: null });
	history.popped(values);
	await tick();
	return component.wanted();
}

describe('Back to a board', () => {
	it('asks for the lanes it was left with', async () => {
		expect(await back(leave())).toMatchObject(windows);
		expect(history.leave()['board-place'], 'left again before the board is there').toMatchObject({ place: windows });
	});

	it('asks for none when the board is grouped by another field', async () => {
		expect(await back(leave(), 'priority')).toBeNull();
	});

	it('asks for none for another user, or for a value it cannot read', async () => {
		const values = leave();
		user.id = 'user-b';
		expect(await back(values)).toBeNull();
		cleanup();
		expect(await back({ 'board-place': { user: 'user-b', place: 900 } })).toBeNull();
	});

	it('asks for none for a place stored before lanes were kept', async () => {
		expect(await back({ 'board-place': { user: 'user-a', place: { group: 'status', left: 10, lanes: { 'lane:open': 900 } } } })).toMatchObject(none);
	});
});
