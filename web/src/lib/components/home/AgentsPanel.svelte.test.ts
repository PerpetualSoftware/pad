import { afterEach, beforeEach, expect, it, onTestFinished, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte';
import { tick } from 'svelte';
import type { MeAgentsResponse, RoleQueueResponse } from '#lib/types/index.ts';

// DOC-4851 section 4: the Home Agents panel.
const h = vi.hoisted(() => ({
	agents: vi.fn(), roleGet: vi.fn(), park: vi.fn(), unpark: vi.fn(), reorder: vi.fn(), rolesList: vi.fn(), queue: vi.fn(),
	itemGet: vi.fn(), itemUpdate: vi.fn(), toast: vi.fn(),
	mobile: false, epoch: 0, resets: new Set<() => void>(),
	live: [] as Array<() => unknown>
}));
vi.mock('#lib/api/client.ts', () => ({ api: {
	getMyAgents: h.agents,
	getMyAgenda: vi.fn(),
	needs: { list: vi.fn() },
	agentRoles: { get: h.roleGet, park: h.park, unpark: h.unpark, reorder: h.reorder, list: h.rolesList, queue: h.queue },
	items: { get: h.itemGet, update: h.itemUpdate }
} }));
vi.mock('#lib/stores/auth.svelte.ts', () => ({ authStore: {
	userId: 'u', user: { name: 'Mara', timezone: 'UTC' },
	identityFence: () => { const epoch = h.epoch; return () => epoch === h.epoch; },
	onIdentityChange: (reset: () => void) => { h.resets.add(reset); return () => h.resets.delete(reset); }
} }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({ workspaceStore: { workspaces: [{ id: '1', slug: 'pad', name: 'Pad', owner_username: 'mara' }, { id: '2', slug: 'cloud', name: 'Cloud', owner_username: 'kit' }] } }));
vi.mock('#lib/stores/breakpoint.svelte.ts', () => ({ MOBILE_MEDIA_QUERY: '(max-width: 768px)', viewport: { get isMobile() { return h.mobile; } } }));
vi.mock('#lib/stores/toast.svelte.ts', () => ({ toastStore: { show: h.toast } }));
vi.mock('#lib/services/homeLive.ts', () => ({ homeLive: { register: (cb: () => unknown) => { h.live.push(cb); return () => { h.live = h.live.filter(c => c !== cb); }; } } }));

import AgentsPanel from './AgentsPanel.svelte';
import AgentRow from './AgentRow.svelte';
import { agentsOverview } from '#lib/stores/agentsOverview.svelte.ts';

const item = (ref: string, sort: number, can_edit = true) => ({ id: `id-${ref}`, ref, collection: 'bugs', title: `Title ${ref}`, status: 'open', priority: 'high', role_sort_order: sort, blocked: false, ready: true, can_edit });
function lane(over: Partial<RoleQueueResponse> = {}): RoleQueueResponse {
	return {
		workspace: 'pad', owner_username: 'mara', role: { slug: 'impl', name: 'Implementer', icon: '🛠' }, can_reorder: true, can_park: true,
		now: [{ ref: 'TASK-9', collection: 'bugs', title: 'Export check-only mode', status: 'in-progress', since: new Date(Date.now() - 2 * 3600_000).toISOString(), lease: { holder: 'w1', expires_at: '2030-01-01T00:00:00Z' }, live: 'busy' }],
		queue: [item('TASK-1', 1024), item('TASK-2', 2048), item('TASK-3', 3072)],
		park: { mode: 'line', sort_order: 3072, index: 2, first_parked_ref: 'TASK-3', set_by: 'Dave', set_at: '2026-11-26T15:04:00Z', park_seq: 4 },
		queue_total: 3, parked_total: 1, queue_more: false, ...over
	};
}
function answer(lanes: RoleQueueResponse[]): MeAgentsResponse {
	return { agents: [{ slug: 'impl', name: 'Implementer', icon: '🛠', lanes, finished: [], summary: { now_count: lanes.reduce((n, l) => n + l.now.length, 0), queue_total: lanes.reduce((n, l) => n + l.queue_total, 0), parked: 'some' } }], degraded: [] };
}
function deferred<T>() { let resolve!: (v: T) => void; const promise = new Promise<T>(r => { resolve = r; }); return { promise, resolve }; }
async function settle() { for (let i = 0; i < 6; i++) { await Promise.resolve(); await tick(); } }
async function open() {
	render(AgentsPanel, { compact: h.mobile });
	await settle();
	await fireEvent.click(screen.getByRole('button', { name: /Implementer/, expanded: false }));
	await settle();
}

beforeEach(() => {
	h.epoch++; for (const r of [...h.resets]) r();
	vi.clearAllMocks(); h.mobile = false; h.live = [];
	h.agents.mockResolvedValue(answer([lane(), lane({ workspace: 'cloud', can_reorder: false, can_park: false, park: undefined, now: [], parked_total: 0 })]));
	h.roleGet.mockResolvedValue({ park: { mode: 'line', sort_order: 3072, set_at: null, set_by: 'Dave', park_seq: 4 } });
	h.park.mockResolvedValue({ park: {} }); h.unpark.mockResolvedValue({}); h.reorder.mockResolvedValue({});
	h.itemGet.mockImplementation(async (_ws: string, ref: string) => ({ id: `id-${ref}` }));
});
afterEach(() => cleanup());

it('renders no panel when the caller has no agents', async () => {
	h.agents.mockResolvedValue({ agents: [], degraded: [] });
	render(AgentsPanel);
	await settle();
	expect(screen.queryByRole('region', { name: 'Agents' })).not.toBeInTheDocument();
});

it('shows one skeleton strip while loading and an inline Retry on error', async () => {
	let fail!: (e: Error) => void;
	h.agents.mockReturnValueOnce(new Promise((_, reject) => { fail = reject; }));
	render(AgentsPanel);
	await tick();
	expect(screen.getAllByTestId('agents-skeleton')).toHaveLength(1);
	fail(new Error('offline')); await settle();
	await fireEvent.click(within(screen.getByRole('region', { name: 'Agents' })).getByRole('button', { name: 'Retry' }));
	await settle();
	expect(h.agents).toHaveBeenCalledTimes(2);
	expect(screen.getByRole('button', { name: /Implementer/ })).toBeInTheDocument();
});

it('the collapsed strip shows Now, age, live state, queued count and parked lanes', async () => {
	render(AgentsPanel);
	await settle();
	const strip = screen.getByRole('button', { name: /Implementer/, expanded: false });
	expect(strip).toHaveTextContent('Now TASK-9 Export check-only mode Pad');
	expect(strip).toHaveTextContent('2h');
	expect(strip).toHaveTextContent('6 queued');
	expect(strip).toHaveTextContent('parked 1/2');
	expect(within(strip).getByRole('img', { name: 'Live: busy' })).toBeInTheDocument();
});

it('dragging the line sends park before the item below it, with expected_park_seq', async () => {
	// The line's label shows only the time when set_at is today, so pin the
	// clock to the fixture's day; otherwise the label gains the date once that
	// day has passed.
	vi.useFakeTimers({ toFake: ['Date'] });
	vi.setSystemTime(new Date('2026-11-26T16:00:00Z'));
	onTestFinished(() => { vi.useRealTimers(); });
	await open();
	const padLane = screen.getByRole('region', { name: 'Implementer in Pad' });
	const line = within(padLane).getByRole('separator');
	expect(line).toHaveAccessibleName('Stop here. Set by Dave 15:04');
	expect(line).toHaveAttribute('draggable', 'true');
	const target = within(padLane).getByText('Title TASK-2').closest('li')!;
	await fireEvent.dragStart(line);
	await fireEvent.dragOver(target);
	await fireEvent.drop(target);
	await settle();
	expect(h.park).toHaveBeenCalledWith('pad', 'impl', { before: 'TASK-2', expected_park_seq: 4 });
	expect(h.agents).toHaveBeenCalledTimes(2);
});

it('a 409 park_conflict on a line drag refetches', async () => {
	h.park.mockRejectedValueOnce(Object.assign(new Error('conflict'), { code: 'park_conflict' }));
	await open();
	const padLane = screen.getByRole('region', { name: 'Implementer in Pad' });
	const target = within(padLane).getByText('Title TASK-1').closest('li')!;
	await fireEvent.dragStart(within(padLane).getByRole('separator'));
	await fireEvent.drop(target);
	await settle();
	expect(h.toast).toHaveBeenCalledWith(expect.stringContaining('stop line moved'), 'error');
	expect(h.agents).toHaveBeenCalledTimes(2);
});

it('Do next writes the item below the first one, through the role-board reorder', async () => {
	await open();
	await fireEvent.click(screen.getByRole('button', { name: 'Actions for TASK-3' }));
	await fireEvent.click(await screen.findByRole('menuitem', { name: /Do next/ }));
	await settle();
	expect(h.reorder).toHaveBeenCalledWith('pad', [{ item_id: 'id-TASK-3', role_sort_order: 0 }]);
	expect(h.itemGet).not.toHaveBeenCalled();
	expect(h.roleGet).not.toHaveBeenCalled();
});

it('Do next never crosses a top line and says so', async () => {
	h.agents.mockResolvedValue(answer([lane({ park: { mode: 'top', sort_order: null, index: 0, first_parked_ref: 'TASK-1', set_by: 'Dave', set_at: null, park_seq: 2 } })]));
	await open();
	const padLane = screen.getByRole('region', { name: 'Implementer in Pad' });
	const list = within(padLane).getAllByRole('listitem').map(li => li.getAttribute('role') === 'separator' ? 'LINE' : li.textContent);
	expect(list.findIndex(t => t === 'LINE')).toBeLessThan(list.findIndex(t => t?.includes('TASK-1')));
	await fireEvent.click(screen.getByRole('button', { name: 'Actions for TASK-3' }));
	await fireEvent.click(await screen.findByRole('menuitem', { name: /Do next/ }));
	await settle();
	expect(h.reorder).toHaveBeenCalledWith('pad', [{ item_id: 'id-TASK-3', role_sort_order: 0 }]);
	expect(h.park).not.toHaveBeenCalled();
	expect(h.toast).toHaveBeenCalledWith('Queued first; Implementer is parked', 'info');
});

it('hides the line handle and item handles where the server says the caller cannot write', async () => {
	h.agents.mockResolvedValue(answer([lane({ can_park: false, queue: [item('TASK-1', 1024, false), item('TASK-2', 2048), item('TASK-3', 3072)] })]));
	await open();
	const padLane = screen.getByRole('region', { name: 'Implementer in Pad' });
	expect(within(padLane).getByRole('separator')).not.toHaveAttribute('draggable');
	expect(within(padLane).queryByRole('button', { name: /^Unpark/ })).not.toBeInTheDocument();
	expect(within(padLane).getByText('Title TASK-1').closest('li')).not.toHaveAttribute('draggable');
	expect(within(padLane).getByText('Title TASK-2').closest('li')).toHaveAttribute('draggable', 'true');
	expect(screen.queryByRole('button', { name: /Park after current/ })).not.toBeInTheDocument();
});

it('a view-only lane is read-only', async () => {
	await open();
	const cloud = screen.getByRole('region', { name: 'Implementer in Cloud' });
	expect(cloud.querySelector('[draggable="true"]')).toBeNull();
	expect(within(cloud).queryByRole('button', { name: /^Actions for/ })).not.toBeInTheDocument();
	expect(cloud).toHaveTextContent('view only');
});

it('Park after current parks every lane it may and reports the skipped ones', async () => {
	await open();
	await fireEvent.click(screen.getByRole('button', { name: /Park after current/ }));
	await settle();
	expect(h.park).toHaveBeenCalledTimes(1);
	expect(h.park).toHaveBeenCalledWith('pad', 'impl', { at: 'top', expected_park_seq: 4 });
	expect(h.toast).toHaveBeenCalledWith(expect.stringContaining('Skipped (view only): Cloud'), 'success');
});

it('a hint during a drag is deferred to the drop', async () => {
	await open();
	expect(h.agents).toHaveBeenCalledTimes(1);
	const padLane = screen.getByRole('region', { name: 'Implementer in Pad' });
	const row = within(padLane).getByText('Title TASK-2').closest('li')!;
	await fireEvent.dragStart(row);
	for (const cb of h.live) cb();
	await settle();
	expect(h.agents).toHaveBeenCalledTimes(1);
	await fireEvent.dragEnd(row);
	await settle();
	expect(h.agents).toHaveBeenCalledTimes(2);
});

it('a hint with nothing in flight reloads', async () => {
	render(AgentsPanel);
	await settle();
	for (const cb of h.live) cb();
	await settle();
	expect(h.agents).toHaveBeenCalledTimes(2);
});

it('phone: strips only, one agent open at a time, no draggable, and a row menu', async () => {
	h.mobile = true;
	h.agents.mockResolvedValue({ agents: [...answer([lane()]).agents, { ...answer([lane({ role: { slug: 'rev', name: 'Reviewer', icon: '' } })]).agents[0], slug: 'rev', name: 'Reviewer' }], degraded: [] });
	await open();
	expect(document.querySelector('[draggable="true"]')).toBeNull();
	await fireEvent.click(screen.getByRole('button', { name: 'Actions for TASK-2' }));
	const names = (await screen.findAllByRole('menuitem')).map(m => m.textContent?.trim());
	expect(names).toEqual(expect.arrayContaining([expect.stringContaining('Do next'), expect.stringContaining('Move up'), expect.stringContaining('Move down'), expect.stringContaining('Reassign'), expect.stringContaining('Park before this'), expect.stringContaining('Unpark')]));
	await fireEvent.click(screen.getByRole('button', { name: /Reviewer/, expanded: false }));
	await settle();
	expect(screen.getAllByRole('button', { name: /Implementer|Reviewer/, expanded: true })).toHaveLength(1);
});

it('an identity change closes what was open', async () => {
	await open();
	expect(screen.getByRole('region', { name: 'Implementer in Pad' })).toBeInTheDocument();
	h.epoch++; for (const r of [...h.resets]) r();
	await settle();
	expect(screen.queryByRole('region', { name: 'Implementer in Pad' })).not.toBeInTheDocument();
});

it('a truncated lane reads the next item at write time and keeps Move down below it', async () => {
	h.agents.mockResolvedValue(answer([lane({ park: undefined, queue_more: true, queue_total: 4, parked_total: 0 })]));
	h.queue.mockResolvedValue(lane({ park: undefined, queue: [item('TASK-1', 1024), item('TASK-2', 2048), item('TASK-3', 3072), item('TASK-4', 3100)], queue_total: 4 }));
	await open();
	await fireEvent.click(screen.getByRole('button', { name: 'Actions for TASK-2' }));
	await fireEvent.click(await screen.findByRole('menuitem', { name: /Move down/ }));
	await settle();
	expect(h.queue).toHaveBeenCalledWith('pad', 'impl', 4);
	const [[, writes]] = h.reorder.mock.calls as [[string, { item_id: string; role_sort_order: number }[]]];
	const moved = writes.find(w => w.item_id === 'id-TASK-2')!;
	expect(moved.role_sort_order).toBeGreaterThan(3072);
	expect(moved.role_sort_order).toBeLessThan(3100);
});

it('a truncated lane whose prefix changed meanwhile writes nothing and refetches', async () => {
	h.agents.mockResolvedValue(answer([lane({ park: undefined, queue_more: true, queue_total: 4, parked_total: 0 })]));
	h.queue.mockResolvedValue(lane({ park: undefined, queue: [item('TASK-2', 1024), item('TASK-1', 2048), item('TASK-3', 3072), item('TASK-4', 3100)], queue_total: 4 }));
	await open();
	await fireEvent.click(screen.getByRole('button', { name: 'Actions for TASK-2' }));
	await fireEvent.click(await screen.findByRole('menuitem', { name: /Move down/ }));
	await settle();
	expect(h.reorder).not.toHaveBeenCalled();
	expect(h.toast).toHaveBeenCalledWith('The queue changed meanwhile. Showing the latest.', 'info');
	expect(h.agents).toHaveBeenCalledTimes(2);
});

it('at the read limit a truncated lane refuses a move to the last shown slot', async () => {
	const fifty = Array.from({ length: 50 }, (_, i) => item(`TASK-${i + 1}`, (i + 1) * 1024));
	h.agents.mockResolvedValue(answer([lane({ park: undefined, queue: fifty, queue_more: true, queue_total: 60, parked_total: 0 })]));
	await open();
	await fireEvent.click(screen.getByRole('button', { name: 'Actions for TASK-49' }));
	await fireEvent.click(await screen.findByRole('menuitem', { name: /Move down/ }));
	await settle();
	expect(h.queue).not.toHaveBeenCalled();
	expect(h.reorder).not.toHaveBeenCalled();
	expect(h.toast).toHaveBeenCalledWith(expect.stringContaining('Roles board'), 'error');
});

it('at the read limit a truncated lane of tied values refuses a move anywhere, not only to the end', async () => {
	// Tied values make the whole-lane plan write the items after the mover upward,
	// past the unshown items still at 0; with no unshown item to bound it, refuse.
	const fifty = Array.from({ length: 50 }, (_, i) => item(`TASK-${i + 1}`, 0));
	h.agents.mockResolvedValue(answer([lane({ park: undefined, queue: fifty, queue_more: true, queue_total: 60, parked_total: 0 })]));
	await open();
	await fireEvent.click(screen.getByRole('button', { name: 'Actions for TASK-10' }));
	await fireEvent.click(await screen.findByRole('menuitem', { name: /Move up/ }));
	await settle();
	expect(h.queue).not.toHaveBeenCalled();
	expect(h.reorder).not.toHaveBeenCalled();
	expect(h.toast).toHaveBeenCalledWith(expect.stringContaining('Roles board'), 'error');
});

it('with can_park but not can_reorder the line can be dropped after the last item', async () => {
	h.agents.mockResolvedValue(answer([lane({ can_reorder: false })]));
	await open();
	const padLane = screen.getByRole('region', { name: 'Implementer in Pad' });
	const line = within(padLane).getByRole('separator');
	const end = padLane.querySelector('li.end-drop');
	expect(end).not.toBeNull();
	await fireEvent.dragStart(line);
	await fireEvent.dragOver(end!);
	await fireEvent.drop(end!);
	await settle();
	expect(h.park).toHaveBeenCalledWith('pad', 'impl', { after: 'TASK-3', expected_park_seq: 4 });
	expect(h.reorder).not.toHaveBeenCalled();
});

it('a second lane write waits for the reload after the first, then plans against the new values', async () => {
	h.agents.mockResolvedValue(answer([lane({ park: undefined, parked_total: 0 })]));
	await open();
	const reload = deferred<MeAgentsResponse>();
	h.agents.mockReturnValueOnce(reload.promise);
	await fireEvent.click(screen.getByRole('button', { name: 'Actions for TASK-3' }));
	await fireEvent.click(await screen.findByRole('menuitem', { name: /Do next/ }));
	await settle();
	expect(h.reorder).toHaveBeenCalledTimes(1);
	expect(h.agents).toHaveBeenCalledTimes(2);

	// The write landed but its reload has not published: the lane stays locked.
	const padLane = screen.getByRole('region', { name: 'Implementer in Pad' });
	expect(within(padLane).getByText('Title TASK-2').closest('li')).not.toHaveAttribute('draggable');
	await fireEvent.click(screen.getByRole('button', { name: 'Actions for TASK-1' }));
	for (const name of [/Do next/, /Move up/, /Move down/, /Reassign/, /Park before this/]) {
		expect(await screen.findByRole('menuitem', { name })).toBeDisabled();
	}
	await fireEvent.click(screen.getByRole('menuitem', { name: /Move up/ }));
	await settle();
	expect(h.reorder).toHaveBeenCalledTimes(1);
	await fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' });
	await settle();

	const values: Record<string, number> = { 'TASK-3': 0, 'TASK-1': 1024, 'TASK-2': 2048 };
	reload.resolve(answer([lane({ park: undefined, parked_total: 0, queue: [item('TASK-3', 0), item('TASK-1', 1024), item('TASK-2', 2048)] })]));
	await settle();
	if (!screen.queryByRole('menuitem', { name: /Move up/ })) await fireEvent.click(screen.getByRole('button', { name: 'Actions for TASK-1' }));
	const up = await screen.findByRole('menuitem', { name: /Move up/ });
	expect(up).not.toBeDisabled();
	await fireEvent.click(up);
	await settle();
	expect(h.reorder).toHaveBeenCalledTimes(2);
	const writes = h.reorder.mock.calls[1][1] as { item_id: string; role_sort_order: number }[];
	for (const w of writes) values[w.item_id.replace(/^id-/, '')] = w.role_sort_order;
	expect(values['TASK-1']).toBeLessThan(values['TASK-3']);
	expect(values['TASK-3']).toBeLessThan(values['TASK-2']);
});

it('a failed lane write unlocks the lane', async () => {
	h.agents.mockResolvedValue(answer([lane({ park: undefined, parked_total: 0 })]));
	h.reorder.mockRejectedValueOnce(new Error('boom'));
	await open();
	h.agents.mockReturnValueOnce(new Promise(() => {}));
	await fireEvent.click(screen.getByRole('button', { name: 'Actions for TASK-3' }));
	await fireEvent.click(await screen.findByRole('menuitem', { name: /Do next/ }));
	await settle();
	expect(h.toast).toHaveBeenCalledWith("Couldn't save the queue order.", 'error');
	const padLane = screen.getByRole('region', { name: 'Implementer in Pad' });
	expect(within(padLane).getByText('Title TASK-2').closest('li')).toHaveAttribute('draggable', 'true');
});

it('a truncated lane checks the fresh prefix against the server order, not the shown overlay', async () => {
	h.agents.mockResolvedValue(answer([lane({ park: undefined, queue_more: true, queue_total: 4, parked_total: 0 })]));
	h.queue.mockResolvedValue(lane({ park: undefined, queue: [item('TASK-1', 1024), item('TASK-2', 2048), item('TASK-3', 3072), item('TASK-4', 3100)], queue_total: 4 }));
	await open();
	agentsOverview.setOverlay('pad/impl', { refs: ['TASK-2', 'TASK-1', 'TASK-3'], line: null });
	await settle();
	await fireEvent.click(screen.getByRole('button', { name: 'Actions for TASK-1' }));
	await fireEvent.click(await screen.findByRole('menuitem', { name: /Move down/ }));
	await settle();
	expect(h.queue).toHaveBeenCalledWith('pad', 'impl', 4);
	expect(h.toast).not.toHaveBeenCalledWith('The queue changed meanwhile. Showing the latest.', 'info');
	expect(h.reorder).toHaveBeenCalledTimes(1);
});

// Refs in the expanded view link to the item page.
const finishedEntry = (workspace: string, owner_username = 'mara') => ({ workspace, owner_username, ref: 'BUG-7', collection: 'bugs', title: 'Fixed thing', value: 'done', completed_at: new Date(Date.now() - 3600_000).toISOString() });
function withFinished() {
	const a = answer([lane(), lane({ workspace: 'cloud', owner_username: '', can_reorder: false, can_park: false, park: undefined, now: [], parked_total: 0 })]);
	a.agents[0].finished = [finishedEntry('pad'), finishedEntry('cloud', '')];
	return a;
}
/** Records whether the component cancelled a click, then stops jsdom navigating. */
function trapNavigation() {
	const seen: boolean[] = [];
	const trap = (ev: Event) => { seen.push(ev.defaultPrevented); ev.preventDefault(); };
	document.addEventListener('click', trap);
	onTestFinished(() => document.removeEventListener('click', trap));
	return seen;
}
function renderRow() {
	const ontoggle = vi.fn();
	const release = vi.fn();
	const hold = vi.fn(() => release);
	const a = withFinished();
	render(AgentRow, { agent: a.agents[0], zone: 'UTC', expanded: true, ontoggle, hold });
	return { ontoggle, hold };
}

it('each expanded ref links to its item page in its collection', async () => {
	h.agents.mockResolvedValue(withFinished());
	await open();
	const padLane = screen.getByRole('region', { name: 'Implementer in Pad' });
	expect(within(padLane).getByRole('link', { name: 'TASK-9' })).toHaveAttribute('href', '/mara/pad/bugs/TASK-9');
	expect(within(padLane).getByRole('link', { name: 'TASK-1' })).toHaveAttribute('href', '/mara/pad/bugs/TASK-1');
	expect(within(padLane).getByRole('link', { name: 'BUG-7' })).toHaveAttribute('href', '/mara/pad/bugs/BUG-7');
	expect(within(padLane).getByRole('link', { name: 'TASK-1' })).toHaveAttribute('draggable', 'false');
});

it('the collapsed strip keeps the Now ref as plain text inside its button', async () => {
	render(AgentsPanel);
	await settle();
	const strip = screen.getByRole('button', { name: /Implementer/, expanded: false });
	expect(within(strip).queryByRole('link')).not.toBeInTheDocument();
});

it('refs link from the lane owner_username even when the workspace is absent from workspaceStore', async () => {
	const a = answer([lane({ workspace: 'guest-ws', owner_username: 'jun', park: undefined, parked_total: 0 })]);
	a.agents[0].finished = [finishedEntry('guest-ws', 'jun')];
	h.agents.mockResolvedValue(a);
	await open();
	const guest = screen.getByRole('region', { name: 'Implementer in guest-ws' });
	expect(within(guest).getByRole('link', { name: 'TASK-9' })).toHaveAttribute('href', '/jun/guest-ws/bugs/TASK-9');
	expect(within(guest).getByRole('link', { name: 'TASK-1' })).toHaveAttribute('href', '/jun/guest-ws/bugs/TASK-1');
	expect(within(guest).getByRole('link', { name: 'BUG-7' })).toHaveAttribute('href', '/jun/guest-ws/bugs/BUG-7');
});

it('an empty owner_username renders refs as plain text', async () => {
	h.agents.mockResolvedValue(withFinished());
	await open();
	const cloud = screen.getByRole('region', { name: 'Implementer in Cloud' });
	expect(within(cloud).queryByRole('link')).not.toBeInTheDocument();
	expect(within(cloud).getByText('TASK-1').tagName).toBe('SPAN');
	expect(within(cloud).getByText('BUG-7').tagName).toBe('SPAN');
});

it('pressing and clicking a ref does not toggle the row, start a drag or open the menu', async () => {
	trapNavigation();
	const { ontoggle, hold } = renderRow();
	await settle();
	const padLane = screen.getByRole('region', { name: 'Implementer in Pad' });
	for (const name of ['TASK-9', 'TASK-1', 'BUG-7']) {
		const link = within(padLane).getByRole('link', { name });
		await fireEvent.pointerDown(link);
		await fireEvent.mouseDown(link);
		await fireEvent.click(link);
	}
	expect(ontoggle).not.toHaveBeenCalled();
	expect(hold).not.toHaveBeenCalled();
	expect(screen.queryByRole('menu')).not.toBeInTheDocument();
});

it('a modified click on a ref is left to the browser', async () => {
	const seen = trapNavigation();
	renderRow();
	await settle();
	const link = within(screen.getByRole('region', { name: 'Implementer in Pad' })).getByRole('link', { name: 'TASK-2' });
	for (const init of [{ metaKey: true }, { ctrlKey: true }, { shiftKey: true }, { button: 1 }]) {
		link.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, ...init }));
	}
	expect(seen).toEqual([false, false, false, false]);
});

it('the row still drags by its handle with links in it', async () => {
	const { hold } = renderRow();
	await settle();
	const padLane = screen.getByRole('region', { name: 'Implementer in Pad' });
	const row = within(padLane).getByText('Title TASK-2').closest('li')!;
	await fireEvent.dragStart(row);
	expect(hold).toHaveBeenCalledTimes(1);
});

// TASK-4902: on desktop home a plain click on a ref opens the item in the pane.
it('a plain click on a ref calls onopenitem with its owner, workspace, collection and ref, and is default-prevented', async () => {
	const onopenitem = vi.fn();
	h.agents.mockResolvedValue(withFinished());
	render(AgentsPanel, { onopenitem });
	await settle();
	await fireEvent.click(screen.getByRole('button', { name: /Implementer/, expanded: false }));
	await settle();
	const seen = trapNavigation();
	const padLane = screen.getByRole('region', { name: 'Implementer in Pad' });
	for (const name of ['TASK-9', 'TASK-1', 'BUG-7']) {
		const link = within(padLane).getByRole('link', { name });
		expect(link).toHaveAttribute('data-pane-key', `mara/pad/${name}`);
		link.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, button: 0 }));
	}
	expect(seen).toEqual([true, true, true]);
	expect(onopenitem.mock.calls.map(([t]) => t)).toEqual([
		{ owner: 'mara', workspace: 'pad', collection: 'bugs', ref: 'TASK-9' },
		{ owner: 'mara', workspace: 'pad', collection: 'bugs', ref: 'TASK-1' },
		{ owner: 'mara', workspace: 'pad', collection: 'bugs', ref: 'BUG-7' },
	]);
	expect(screen.getByRole('button', { name: /Implementer/, expanded: true })).toHaveAttribute('data-agent-toggle', 'impl');
	expect(screen.getByRole('region', { name: 'Agents' })).toHaveAttribute('tabindex', '-1');
});

it('a modified click on a ref is left to the browser even with onopenitem', async () => {
	const seen = trapNavigation();
	const onopenitem = vi.fn();
	const a = withFinished();
	render(AgentRow, { agent: a.agents[0], zone: 'UTC', expanded: true, ontoggle: vi.fn(), hold: vi.fn(() => vi.fn()), onopenitem });
	await settle();
	const link = within(screen.getByRole('region', { name: 'Implementer in Pad' })).getByRole('link', { name: 'TASK-2' });
	for (const init of [{ metaKey: true }, { ctrlKey: true }, { shiftKey: true }, { altKey: true }, { button: 1 }]) {
		link.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, ...init }));
	}
	expect(seen).toEqual([false, false, false, false, false]);
	expect(onopenitem).not.toHaveBeenCalled();
});

it('no interception when compact or without onopenitem', async () => {
	const seen = trapNavigation();
	const onopenitem = vi.fn();
	const a = withFinished();
	render(AgentRow, { agent: a.agents[0], zone: 'UTC', compact: true, expanded: true, ontoggle: vi.fn(), hold: vi.fn(() => vi.fn()), onopenitem });
	await settle();
	within(screen.getByRole('region', { name: 'Implementer in Pad' })).getByRole('link', { name: 'TASK-1' })
		.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, button: 0 }));
	cleanup();
	renderRow();
	await settle();
	within(screen.getByRole('region', { name: 'Implementer in Pad' })).getByRole('link', { name: 'TASK-1' })
		.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, button: 0 }));
	expect(seen).toEqual([false, false]);
	expect(onopenitem).not.toHaveBeenCalled();
});
