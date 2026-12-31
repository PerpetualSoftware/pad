import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import type { AgendaEntry } from '#lib/types/index.ts';

const h = vi.hoisted(() => ({ agenda: vi.fn(), view: vi.fn(), resolve: vi.fn(), update: vi.fn() }));
vi.mock('#lib/api/client.ts', () => ({ api: {
	needs: { list: vi.fn(async () => ({ rows: [], total: 0, hidden: 0, workspaces: [] })), snooze: vi.fn() },
	getMyAgenda: h.agenda,
	getMyCompleted: vi.fn(async () => ({ entries: [], total: 0, complete: true })),
	getMyAgents: vi.fn(async () => ({ agents: [], degraded: [] })),
	getCommitment: h.view,
	resolveCommitment: h.resolve,
	items: { update: h.update },
	members: { listMyInvitations: vi.fn(async () => ({ invitations: [], email_verified: true })) },
	uiDismissals: { list: vi.fn(async () => ({ dismissed: [] })), dismiss: vi.fn() },
	tutorials: { list: vi.fn() }
} }));
vi.mock('$app/state', () => import('../../../test/mocks/app-state-reactive.svelte'));
vi.mock('$app/navigation', () => ({ goto: vi.fn(), afterNavigate: vi.fn() }));
vi.mock('#lib/stores/breakpoint.svelte.ts', () => ({ MOBILE_MEDIA_QUERY: '(max-width: 768px)', viewport: { isMobile: false } }));
vi.mock('#lib/stores/auth.svelte.ts', () => ({ authStore: { authenticated: true, cloudMode: false, userId: 'u-me', user: { name: 'Mara', username: 'mara', timezone: 'UTC' }, identityFence: () => () => true, onIdentityChange: () => () => {} } }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({ workspaceStore: { current: null, workspaces: [], ensureAll: vi.fn(async () => {}), loadAll: vi.fn(async () => {}) } }));
vi.mock('#lib/services/homeLive.ts', () => ({ homeLive: { register: () => () => {} } }));

import DesktopHome from './DesktopHome.svelte';

afterEach(cleanup);

it('Done on the last occurrence of an open item asks how to end it, then closes the item', async () => {
	const day = new Date().toISOString().slice(0, 10);
	const occurrence_at = `${day}T09:00:00Z`;
	const entry: AgendaEntry = {
		type: 'schedule', at: occurrence_at, day, wall: `${day}T09:00:00`, floating: true, state: 'outstanding', schedule_id: 's1',
		item_ref: 'TASK-1', item_title: 'Send the report', collection: 'tasks', workspace: 'work', workspace_name: 'Work', owner_username: 'mara'
	};
	h.agenda.mockResolvedValue({ entries: [entry], priority_list: [], window_complete: true });
	h.view.mockResolvedValue({ next_occurrence: { at: occurrence_at, wall: entry.wall } });
	h.resolve
		.mockRejectedValueOnce({ code: 'item_still_open', details: { state: 'done', occurrence_at, done_field: 'status', item_status: 'open', close_options: ['done'], ack_available: false } })
		.mockResolvedValue({ resolution: { occurrence_at, state: 'done', missed_recorded: 0, item_still_open: true } });
	h.update.mockResolvedValue({});
	render(DesktopHome);

	await fireEvent.click(await screen.findByRole('button', { name: 'Done TASK-1' }));
	await screen.findByRole('dialog', { name: 'Last occurrence: the item is still open' });
	await fireEvent.click(screen.getByRole('button', { name: 'Close item' }));

	await waitFor(() => expect(h.update).toHaveBeenCalledWith('work', 'TASK-1', { fields_patch: { status: 'done' } }));
	expect(h.resolve).toHaveBeenCalledTimes(2);
	expect(h.resolve).toHaveBeenLastCalledWith('work', 'TASK-1', { occurrence_at, state: 'done', end_schedule: true });
});
