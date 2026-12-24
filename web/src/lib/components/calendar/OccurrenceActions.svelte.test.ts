import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, render, screen } from '@testing-library/svelte';
import { createRawSnippet } from 'svelte';
import OccurrenceActions from './OccurrenceActions.svelte';
import type { AgendaEntry } from '#lib/types/index.ts';

const entry: AgendaEntry = {
	type: 'schedule', state: 'outstanding', at: '2031-03-10T09:00:00Z', day: '2031-03-10',
	item_ref: 'TASK-1', item_title: 'Work', collection: 'tasks', workspace: 'work',
	workspace_name: 'Work', owner_username: 'alex', schedule_id: 's1', roles_origin: 'native'
};
const extra = createRawSnippet(() => ({ render: () => '<button>Edit</button>' }));
const labels = () => screen.getAllByRole('button').map(button =>
	button.classList.contains('agenda-row-menu') ? '⋯' : button.textContent?.trim());
afterEach(cleanup);

it.each([true, false])('keeps the optional extra between Done and overflow (extra=%s)', withExtra => {
	render(OccurrenceActions, { entry, zone: 'UTC', onaction: vi.fn(), ...(withExtra ? { extra } : {}) });
	expect(labels()).toEqual(withExtra ? ['Done', 'Edit', '⋯'] : ['Done', '⋯']);
});

it.each([
	['lapsed', ['Mark done', 'Edit']],
	['scheduled', ['Edit']]
] as const)('renders extra when the %s occurrence has no menu', (state, expected) => {
	render(OccurrenceActions, { entry: { ...entry, state }, zone: 'UTC', onaction: vi.fn(), extra });
	expect(labels()).toEqual(expected);
});
