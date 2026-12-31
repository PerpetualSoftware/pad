import { beforeEach, afterEach, describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent, waitFor, cleanup, within } from '@testing-library/svelte';
import { page } from '$app/state';
import { intercepted } from '../../../test/paneClick';
import { swipeStrip } from '../../../test/weekStripGesture';
import { flushSync } from 'svelte';
import type { AgendaEntry, AgendaResponse, AgendaWorkEntry, CommitmentMoveResult, WorkspaceGroup, WorkspaceGroupsResponse } from '#lib/types/index.ts';

const h = vi.hoisted(() => ({ arrive: vi.fn(), toast: vi.fn(), reopen: vi.fn(), agenda: vi.fn(), counts: vi.fn(), groups: vi.fn(), workspaces: vi.fn(), createGroup: vi.fn(), updateGroup: vi.fn(), removeGroup: vi.fn(), view: vi.fn(), resolve: vi.fn(), setForecast: vi.fn(), clearForecast: vi.fn(), preview: vi.fn(), move: vi.fn(), item: vi.fn(), update: vi.fn(), dismiss: vi.fn(), user: { id: 'user-a', timezone: 'America/New_York' } as { id: string; timezone?: string } | null, epoch: 0, signal: null as null | { set(key: string, value: number): unknown }, browserZone: 'Europe/London' as string | null }));
vi.mock('#lib/stores/homeOverview.svelte.ts', () => ({ homeOverview: { arrive: h.arrive } }));
vi.mock('$app/state', () => import('../../../test/mocks/app-state-reactive.svelte'));
vi.mock('$app/navigation', async importOriginal => {
 const afterNavigate = vi.fn();
 return {
  ...await importOriginal<typeof import('$app/navigation')>(),
  afterNavigate,
  goto: async (url: string | URL) => {
   const from = page.url;
   // Kit finishes navigation after the click handler saves the audience preference.
   await Promise.resolve();
   window.history.replaceState({}, '', url);
   page.url = new URL(window.location.href);
   for (const [callback] of afterNavigate.mock.calls) callback({ type: 'goto', from: { url: from }, to: { url: page.url }, shallow: false });
  }
 };
});
vi.mock('#lib/components/items/itemDetailLoader.ts', async () => {
 const stub = (await import('#lib/components/home/__fixtures__/ScopedItemDetailStub.svelte')).default;
 return { loadItemDetailComponent: async () => stub, prefetchItemDetail: () => {} };
});
vi.mock('#lib/api/client.ts', () => ({ api: { getMyAgenda: h.agenda, getMyAgendaCounts: h.counts, workspaceGroups: { list: h.groups, create: h.createGroup, update: h.updateGroup, remove: h.removeGroup }, workspaces: { list: h.workspaces, me: async () => ({ role: 'viewer' }) }, collections: { list: async () => [] }, getCommitment: h.view, setCommitmentForecast: h.setForecast, clearCommitmentForecast: h.clearForecast, resolveCommitment: h.resolve, reopenCommitment: h.reopen, previewCommitmentMove: h.preview, moveCommitment: h.move, dismissEndedCommitment: h.dismiss, items: { get: h.item, update: h.update } } }));
vi.mock('#lib/timezone.ts', () => ({ browserZone: () => h.browserZone }));
vi.mock('#lib/stores/toast.svelte.ts', () => ({ toastStore: { show: h.toast } }));
vi.mock('#lib/stores/auth.svelte.ts', async () => {
 const { SvelteMap } = await import('svelte/reactivity');
 const signal = new SvelteMap<string, number>(); h.signal = signal;
 return { authStore: {
  get user() { signal.get('auth'); return h.user; },
  get identityEpoch() { signal.get('auth'); return h.epoch; },
  identityFence() { const epoch = h.epoch; return () => epoch === h.epoch; },
  onIdentityChange: () => () => {}
 } };
});
import Agenda from './+page.svelte';
import { homeLive } from '#lib/services/homeLive.ts';
import { signalRecovered, __resetConnectivityForTests } from '#lib/services/connectivity.svelte.ts';
import { confirmDialog } from '#lib/stores/confirmDialog.svelte.ts';

const row = (extra: Partial<AgendaEntry> = {}): AgendaEntry => ({ type: 'schedule', at: '2026-11-05T14:00:00Z', day: '2026-11-05', wall: '2026-11-05T09:00:00', floating: true, item_ref: 'EX-30', item_title: 'First item', collection: 'tasks', workspace: 'work', workspace_name: 'First workspace', owner_username: 'alice', state: 'outstanding', roles: { target: null, earliest: null, deadline: null, deadline_behavior: null, occupied_until: null, outcome: '', roles_origin: 'native' }, schedule_id: 'schedule-1', ...extra });
const workspaceGroups: WorkspaceGroup[] = [{ id: 'all', name: 'All', kind: 'all', workspace_ids: [] }, { id: 'mine', name: 'Mine', kind: 'mine', workspace_ids: [] }, { id: 'group-1', name: 'Team', kind: 'named', workspace_ids: ['ws-1'] }];
const workspace = { id: 'ws-1', name: 'First workspace', slug: 'work', owner_username: 'alice' };
const frozenAt = '2026-11-05T17:00:00Z';
const response = (entries: AgendaEntry[] = [row()], extra: Partial<AgendaResponse> = {}): AgendaResponse => ({ from: '', to: '', tz: 'America/New_York', entries, window_complete:true,priority_list:[],priority_list_complete:true,waiting_on:[],waiting_on_complete:true,no_date:[],no_date_complete:true, ...extra });
const deferred = <T,>() => { let resolve!: (value: T) => void; let reject!: (reason: unknown) => void; const promise = new Promise<T>((r, j) => { resolve = r; reject = j; }); return { promise, resolve, reject }; };
const settle = async () => { await new Promise(r => setTimeout(r, 0)); flushSync(); };
async function mount() { render(Agenda); await screen.findAllByText('First item'); }
async function menu(ref = 'EX-30') { await fireEvent.click(screen.getByRole('button', { name: `Actions ${ref}` })); }
async function dialog(kind: 'Move' | 'Snooze') {
 await menu();
 await fireEvent.click(screen.getByRole('menuitem', { name: kind === 'Move' ? 'Move target…' : 'Snooze…' }));
 return screen.getByRole('dialog', { name: kind === 'Move' ? 'Move target' : 'Snooze' });
}
/** A message that went to the toast container, with its type. */
const said = (text: string, type: 'success' | 'error' = 'error') => waitFor(() => expect(h.toast.mock.calls.filter(call => call[0] === text && call[1] === type)).toHaveLength(1));
const staleCopy = 'This occurrence changed. Review the updated entry and try again.';
async function completedOption() { await fireEvent.click(screen.getByRole('button', { name: 'View options' })); return screen.getByRole('menuitemradio', { name: 'Show completed' }); }
async function toggleCompleted() { await fireEvent.click(await completedOption()); }
async function completedShown() { const on = (await completedOption()).getAttribute('aria-checked') === 'true'; await fireEvent.click(screen.getByRole('button', { name: 'View options' })); return on; }
const filter = () => screen.getByRole('button', { name: /^Workspaces: / });
const groupItems = () => screen.getAllByRole('menuitemradio').map(el => el.querySelector('.mi-label')?.textContent?.trim());
const groupItem = (name: string) => screen.getAllByRole('menuitemradio').find(el => el.querySelector('.mi-label')?.textContent?.trim() === name)!;
const sections = () => [...document.querySelectorAll<HTMLElement>('section[data-day]')];
const stripDay = (day = '2026-11-06') => document.querySelector(`button[data-strip-day="${day}"]`) as HTMLButtonElement;
const stripDays = () => [...document.querySelectorAll<HTMLButtonElement>('button[data-strip-day]')];
async function fillTime(d: HTMLElement, value = '2026-11-06T09:30') { await fireEvent.input(within(d).getByLabelText(/New date and time|Remind me again at/), { target: { value } }); }

const preview = (to = '2026-11-06T14:00:00.000Z', extra: Partial<CommitmentMoveResult> = {}): CommitmentMoveResult => ({ revision: 'revision-1', changes: [{ item_id: 'root', role: 'target', from: row().at, to, root: true }], ...extra });
const workRow = (extra: Partial<AgendaWorkEntry> = {}): AgendaWorkEntry => ({ ...row(), type: 'schedule', rank: 'normal', reason: 'outstanding', ...extra });
const card = (ref = 'EX-30') => document.querySelector(`[data-ref="${ref}"][draggable="true"]`) as HTMLElement;
const daySection = (day = '2026-11-06') => document.querySelector(`section[data-day="${day}"]`) as HTMLElement;
async function drag(day = '2026-11-06', ref = 'EX-30') {
 await fireEvent.dragStart(card(ref)); await fireEvent.dragEnter(daySection(day));
}
async function drop(day = '2026-11-06', ref = 'EX-30') { await drag(day, ref); await fireEvent.drop(daySection(day)); }

beforeEach(() => {
 vi.resetAllMocks(); localStorage.clear(); h.user = { id: 'user-a', timezone: 'America/New_York' }; h.epoch = 0; h.browserZone = 'Europe/London'; h.signal?.set('auth', 0);
 vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2026-11-05T12:00:00Z'));
 h.agenda.mockResolvedValue(response());
 h.counts.mockResolvedValue({ from: '', to: '', tz: 'UTC', counts: [] });
 h.groups.mockResolvedValue({ groups: workspaceGroups }); h.workspaces.mockResolvedValue([workspace]);
 h.createGroup.mockResolvedValue({}); h.updateGroup.mockResolvedValue({}); h.removeGroup.mockResolvedValue({});
 h.view.mockResolvedValue({ item_ref: 'EX-30', roles: { target: null, earliest: null, deadline: null, deadline_behavior: null, occupied_until: null, outcome: '', roles_origin: 'native' }, floating: true, next_occurrence: { at: frozenAt, wall: row().wall } });
 h.preview.mockImplementation((_ws, _ref, body) => Promise.resolve(preview(body.to)));
 h.move.mockResolvedValue(preview()); h.item.mockResolvedValue({ title: 'Linked child' });
 h.resolve.mockResolvedValue({ schedule: {}, resolution: { occurrence_at: frozenAt, state: 'done', missed_recorded: 0 } });
});
afterEach(() => { confirmDialog.abandonAll(); cleanup(); vi.restoreAllMocks(); });

describe('agenda item pane', () => {
 function at(search = '') {
  window.history.replaceState({}, '', '/agenda' + search);
  page.url = new URL(window.location.href);
 }
 beforeEach(() => at());
 afterEach(() => at());

 async function open(link: HTMLElement, ref = 'EX-30', itemIn = 'alice/work/tasks') {
  for (const init of [{ metaKey: true }, { ctrlKey: true }, { button: 1 }]) {
   expect(intercepted(link, init)).toBe(false);
  }
  await settle();
  expect(page.url.searchParams.has('item')).toBe(false);
  expect(intercepted(link)).toBe(true);
  expect(await screen.findByTestId('item-detail-stub')).toHaveAttribute('data-ref', ref);
  expect(page.url.searchParams.get('item')).toBe(ref);
  expect(page.url.searchParams.get('item_in')).toBe(itemIn);
 }

 it.each(['week', 'deadline', 'attention', 'Outstanding'])('opens the %s title only on a plain desktop click', async surface => {
  h.agenda.mockResolvedValue(response([
   row({ roles: { ...row().roles!, deadline: '2026-11-06T14:00:00Z' } }),
   row({ item_ref: 'EX-31', item_title: 'Missed', schedule_id: 's2', state: 'missed' })
  ], { priority_list: [workRow({ item_ref: 'EX-32', item_title: 'Rail', owner_username: 'bob', workspace: 'other' })] }));
  await mount();
  if (surface === 'Outstanding') await open(screen.getByRole('link', { name: 'Rail' }), 'EX-32', 'bob/other/tasks');
  else if (surface === 'attention') await open(within(screen.getByRole('region', { name: 'Needs attention' })).getByRole('link', { name: 'Missed' }), 'EX-31');
  else await open(within(daySection(surface === 'week' ? '2026-11-05' : '2026-11-06')).getByRole('link', { name: 'First item' }));
 });

 it.each(['chip', 'day dialog'])('opens a month %s title and leaves no dialog open', async surface => {
  localStorage.setItem('pad-agenda-mode:user-a', 'month');
  await mount();
  if (surface === 'day dialog') await fireEvent.click(document.querySelector('button.date[data-day="2026-11-05"]')!);
  const scope = screen.getByRole(surface === 'chip' ? 'grid' : 'dialog');
  await open(within(scope).getByRole('link', { name: /^First item/ }));
  expect(screen.queryByRole('dialog')).toBeNull();
 });

 it('leaves schedule and Outstanding links alone on phones', async () => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {});
  vi.spyOn(window, 'matchMedia').mockImplementation(query => ({ matches: query === '(max-width: 768px)', media: query, addEventListener: vi.fn(), removeEventListener: vi.fn() }) as unknown as MediaQueryList);
  h.agenda.mockResolvedValue(response([row()], { priority_list: [workRow({ item_title: 'Rail' })] }));
  await mount();
  expect(intercepted(screen.getByRole('link', { name: 'First item' }))).toBe(false);
  await fireEvent.click(screen.getByRole('tab', { name: /^Outstanding/ }));
  expect(intercepted(screen.getByRole('link', { name: 'Rail' }))).toBe(false);
  await settle();
  expect(page.url.searchParams.has('item')).toBe(false);
 });

 it.each(['month', 'week'])('leaves incomplete targets alone in the %s view', async mode => {
  localStorage.setItem('pad-agenda-mode:user-a', mode);
  const missing = [{ owner_username: '', item_title: 'No owner' }, { workspace: '', item_title: 'No workspace', item_ref: 'EX-31', schedule_id: 's2' }];
  h.agenda.mockResolvedValue(response(missing.map(row), { priority_list: missing.map(workRow) }));
  render(Agenda);
  const scope = mode === 'month' ? await screen.findByRole('grid') : await screen.findByRole('region', { name: 'Outstanding' });
  for (const { item_title } of missing) expect(intercepted(within(scope).getByText(item_title))).toBe(false);
  await settle();
  expect(page.url.searchParams.has('item')).toBe(false);
 });

 it('keeps the pane through day cleanup and an audience change, then keeps audience on Escape', async () => {
  at('?day=2026-11-05&item=EX-30&item_in=alice/work/tasks');
  await mount();
  await screen.findByTestId('item-detail-stub');
  await fireEvent.click(within(screen.getByRole('group', { name: 'Audience' })).getByRole('button', { name: /^Agents / }));
  expect(Object.fromEntries(page.url.searchParams)).toEqual({ audience: 'agents', item: 'EX-30', item_in: 'alice/work/tasks' });
  await fireEvent.keyDown(window, { key: 'Escape' });
  expect(page.url.search).toBe('?audience=agents');
  expect(screen.queryByTestId('item-detail-stub')).toBeNull();
 });
});

describe('agenda Day page', () => {
 beforeEach(() => localStorage.setItem('pad-agenda-mode:user-a', 'day'));
 it('Day shows the selected date with its deadline and forecast, not the target day', async () => {
  const target = '2026-11-03T14:00:00Z';
  h.agenda.mockResolvedValue(response([row({ state: 'scheduled', at: target, day: '2026-11-03', wall: '2026-11-03T09:00:00', roles: { ...row().roles!, target, deadline: '2026-11-05T22:00:00Z' } })], {
   forecasts: [{ schedule_id: 's2', item_ref: 'EX-31', item_title: 'Forecast item', collection: 'tasks', day: '2026-11-05', workspace: 'work', workspace_name: 'First workspace', owner_username: 'alice', forecast: { value: '2026-11-05T20:00:00Z', set_by: 'user-a', set_by_kind: 'user', set_by_name: 'Alice', set_at: '2026-11-01T12:00:00Z', source: 'web' } }]
  }));
  await mount();
  expect([...document.querySelectorAll<HTMLElement>('[data-day-heading]')].map(heading => heading.dataset.dayHeading)).toEqual(['2026-11-05']);
  const markers = [...daySection('2026-11-05').querySelectorAll<HTMLElement>('[data-role]')];
  expect(markers.map(marker => [marker.dataset.role, marker.dataset.ref])).toEqual([['deadline', 'EX-30'], ['forecast', 'EX-31']]);
 });
 it('renders two workspaces, routes, time, checkbox and one polite status', async () => {
  h.agenda.mockResolvedValue(response([row(), row({ workspace: 'other', owner_username: 'bob', workspace_name: 'Second workspace', item_ref: 'EX-31', item_title: 'Second item', schedule_id: 'schedule-2', all_day: true })]));
  await mount();
  expect(screen.getByText('First workspace')).toBeTruthy(); expect(screen.getByText('Second workspace')).toBeTruthy();
  expect(screen.getByRole('link', { name: 'First item' }).getAttribute('href')).toBe('/alice/work/tasks/EX-30');
  expect(screen.getByText('09:00')).toBeTruthy(); expect(screen.getByText('All day')).toBeTruthy();
  expect(await completedShown()).toBe(true);
  expect(screen.getAllByRole('status')).toHaveLength(1);
  expect(screen.getByRole('link', { name: 'America/New_York' }).getAttribute('href')).toBe('/settings/account');
  expect(h.agenda.mock.calls[0][2]).toBe('America/New_York');
  expect(screen.getByRole('button', { name: 'Month' })).toHaveAttribute('aria-pressed', 'false');
 });
 it('hides only completed entries locally, persists per user, and another user defaults to checked', async () => {
  h.agenda.mockResolvedValue(response([row(), row({ type: 'completed', item_ref: 'EX-31', item_title: 'Completed item' }), row({ type: 'completed', item_ref: 'EX-32', item_title: 'Other completed' })]));
  const completed = () => screen.queryByRole('button', { name: '2 completed' });
  await mount(); expect(completed()).toBeTruthy(); expect(screen.queryByText('Completed item')).toBeNull();
  await fireEvent.click(completed()!); expect(screen.getByText('Completed item')).toBeTruthy(); expect(screen.getByText('Other completed')).toBeTruthy();
  await toggleCompleted();
  expect(completed()).toBeNull(); expect(screen.queryByText('Completed item')).toBeNull(); expect(screen.getByText('First item')).toBeTruthy();
  expect(localStorage.getItem('pad-agenda-completed:user-a')).toBe('0'); expect(h.agenda).toHaveBeenCalledTimes(1);
  cleanup(); await mount(); expect(completed()).toBeNull();
  cleanup(); h.user = { id: 'user-b', timezone: 'America/New_York' }; await mount(); expect(completed()).toBeTruthy();
 });
 it('refetches timezone changes on the mounted page and isolates a new user preference', async () => {
  await mount(); await toggleCompleted();
  h.user = { id: 'user-a', timezone: 'Asia/Tokyo' }; h.signal?.set('auth', 1);
  await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(2));
  expect(h.agenda.mock.calls[1]).toEqual(['2026-11-04T15:00:00.000Z', '2026-11-05T15:00:00.000Z', 'Asia/Tokyo', { kind: 'group', id: 'all' }, ['completed'], 'omit']);
  h.user = { id: 'user-b', timezone: 'UTC' }; h.epoch++; h.signal?.set('auth', 2);
  await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(3));
  expect(await completedShown()).toBe(true);
  expect(localStorage.getItem('pad-agenda-completed:user-b')).toBeNull();
 });
 it.each(['Europe/London', null])('uses the browser zone, then UTC, when the account has no zone: %s', async browserZone => {
  h.user = { id: 'user-a' }; h.browserZone = browserZone;
  await mount(); expect(h.agenda.mock.calls[0][2]).toBe(browserZone ?? 'UTC');
 });
 it('renders history styling and moved time without creating links with missing route fields', async () => {
  h.agenda.mockResolvedValue(response([
   row({ state: 'done', item_title: 'Finished occurrence' }),
   row({ state: 'moved', item_ref: 'EX-31', schedule_id: 's2', item_title: 'Moved occurrence', at: '2026-11-06T15:30:00Z' }),
   row({ owner_username: '', item_ref: 'EX-32', schedule_id: 's3', item_title: 'No owner' })
  ]));
  render(Agenda); const done = await screen.findByRole('link', { name: 'Finished occurrence' });
  expect(done.closest('li')?.classList.contains('done')).toBe(true); expect(screen.getByRole('img', { name: 'Done' })).toBeTruthy();
  expect(screen.getByText('10:30')).toBeTruthy(); expect(screen.getByText('No owner')).toBeTruthy();
  expect(screen.queryByRole('link', { name: 'No owner' })).toBeNull();
 });
 it('survives throwing storage with an in-memory default', async () => {
  vi.spyOn(localStorage, 'getItem').mockImplementation(() => { throw new Error('blocked'); });
  vi.spyOn(localStorage, 'setItem').mockImplementation(() => { throw new Error('blocked'); });
  await mount(); expect(await completedShown()).toBe(true);
  await toggleCompleted(); expect(await completedShown()).toBe(false);
 });
 it('does not access the preference before the user is known', async () => {
  h.user = null; const get = vi.spyOn(localStorage, 'getItem'); const set = vi.spyOn(localStorage, 'setItem');
  render(Agenda); await settle(); expect(get).not.toHaveBeenCalled(); expect(set).not.toHaveBeenCalled(); expect(h.agenda).not.toHaveBeenCalled();
 });
 it.each([{ truncated: true, next_from: '2026-11-06T01:00:00Z' }, { unavailable: [{ item_ref: 'EX-30', code: 'internal' }] }, { unexpanded: [{ schedule_id: 's', item_ref: 'EX-30', item_title: 'X', collection: 'tasks', reason: 'scan_limit' as const }] }])('never claims an incomplete answer is empty: %j', async extra => {
  h.agenda.mockResolvedValue(response([], extra)); render(Agenda);
  await screen.findByText('next_from' in extra ? 'Showing entries up to Thu 5 November.' : 'Some schedules could not be shown.');
  expect(screen.queryByText(/Nothing scheduled/)).toBeNull();
  expect(screen.queryAllByRole('button', { name: 'Load the rest' })).toHaveLength('next_from' in extra ? 1 : 0);
 });
 it('says when completed items were cut, only while completed work is shown (BUG-4527)', async () => {
  h.agenda.mockResolvedValue(response([row({ type: 'completed' })], { events_truncated: true })); render(Agenda);
  expect(await screen.findByText(/Some completed items in this \w+ aren't shown/)).toBeTruthy();
  expect(screen.queryByText(/Too much to load/)).toBeNull();
  await toggleCompleted();
  expect(screen.queryByText(/Some completed items in this \w+ aren't shown/)).toBeNull();
 });
 it.each([{ truncated: true, window_complete: false }, { events_truncated: true }])('shows no completed number on a cut read, in the week and the month (BUG-5314): %j', async extra => {
  h.agenda.mockResolvedValue(response([row({ type: 'completed', item_title: 'Closed one' })], extra)); render(Agenda);
  const line = await screen.findByRole('button', { name: 'Completed' });
  expect(screen.queryByRole('button', { name: /\d+ completed/ })).toBeNull();
  await fireEvent.click(line); expect(screen.getByText('Closed one')).toBeTruthy();
  await fireEvent.click(screen.getByRole('button', { name: 'Month' })); await settle();
  await fireEvent.click(document.querySelector<HTMLElement>('[data-date="2026-11-05"], [data-day="2026-11-05"]')!);
  const day = await screen.findByRole('dialog');
  expect(within(day).getByRole('button', { name: 'Completed' })).toBeTruthy();
 });
 it('offers to show hidden completed work when it is everything loaded', async () => {
  h.agenda.mockResolvedValue(response([row({ type: 'completed' })])); render(Agenda); await screen.findByRole('button', { name: '1 completed' }); await toggleCompleted();
  expect(screen.getByText('Completed work is hidden.')).toBeTruthy(); expect(screen.queryByText(/Nothing scheduled/)).toBeNull();
  await fireEvent.click(screen.getByRole('button', { name: 'Show it' })); expect(screen.getByRole('button', { name: '1 completed' })).toBeTruthy();
 });
 it('renders loading, error with retry, and the complete empty state', async () => {
  const pending = deferred<AgendaResponse>(); h.agenda.mockReturnValueOnce(pending.promise); render(Agenda); await screen.findByText('Loading agenda…');
  expect(document.querySelector('.main[aria-busy="true"] .skeleton')).toBeTruthy(); expect(sections()).toHaveLength(0);
  pending.resolve(response([])); await screen.findByText('Nothing scheduled for Thursday 5 November'); expect(document.querySelector('[aria-busy="true"]')).toBeNull();
  cleanup(); h.agenda.mockRejectedValueOnce(new Error('offline')); render(Agenda); await screen.findByText('Could not load this day');
  expect(screen.getAllByRole('button', { name: 'Try again' })).toHaveLength(1); expect(sections()).toHaveLength(0);
  h.agenda.mockResolvedValue(response()); await fireEvent.click(screen.getByRole('button', { name: 'Try again' })); await screen.findByText('First item');
 });
 it('ignores late responses from previous days and Today refetches even on today', async () => {
  const old = deferred<AgendaResponse>(); h.agenda.mockReturnValueOnce(old.promise).mockResolvedValue(response([row({ item_title: 'New day' })]));
  render(Agenda); await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(1));
  await fireEvent.click(screen.getByRole('button', { name: 'Next day' })); await screen.findByText('New day');
  expect(h.agenda.mock.calls[0][0]).not.toBe(h.agenda.mock.calls[1][0]); old.resolve(response()); await settle(); expect(screen.queryByText('First item')).toBeNull();
  await fireEvent.click(screen.getByRole('button', { name: 'Today' })); await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(3));
  await fireEvent.click(screen.getByRole('button', { name: 'Today' })); await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(4));
 });
 it.each([null, { id: 'user-b', timezone: 'UTC' }])('drops pending results after sign-out or identity change: %j', async user => {
  const pending = deferred<AgendaResponse>(); h.agenda.mockReturnValueOnce(pending.promise); render(Agenda); await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(1));
  h.epoch++; h.user = user; pending.resolve(response()); await settle(); expect(screen.queryByText('First item')).toBeNull();
 });
 it('offers controls only on outstanding schedules and disables legacy hard-deadline Move', async () => {
  const entries = ['scheduled', 'done', 'skipped', 'moved', 'missed', 'unrecorded'].map((state, i) => row({ state: state as AgendaEntry['state'], item_ref: `EX-${i}`, schedule_id: `s${i}` }));
  h.agenda.mockResolvedValue(response([...entries, ...['date', 'created', 'completed'].map(type => row({ type: type as AgendaEntry['type'] })), row({ roles: { target: null, earliest: null, deadline: '2031-03-10T09:00:00Z', deadline_behavior: null, occupied_until: null, outcome: '', roles_origin: 'native' }, roles_origin: 'legacy_backfill' })]));
  render(Agenda); await screen.findByRole('button', { name: 'Done EX-30' }); expect(screen.getAllByRole('button', { name: /^Done / })).toHaveLength(1);
  await menu(); expect((screen.getByRole('menuitem', { name: 'Legacy hard deadlines cannot be moved.' }) as HTMLButtonElement).disabled).toBe(true);
 });
 it('offers Move for a native hard deadline without a legacy note', async () => {
  h.agenda.mockResolvedValue(response([row({ roles: { target: null, earliest: null, deadline: '2031-03-10T09:00:00Z', deadline_behavior: null, occupied_until: null, outcome: '', roles_origin: 'native' }, roles_origin: 'native' })]));
  await mount(); await menu();
  expect((screen.getByRole('menuitem', { name: 'Move target…' }) as HTMLButtonElement).disabled).toBe(false);
  expect(screen.queryByRole('menuitem', { name: 'Legacy hard deadlines cannot be moved.' })).toBeNull();
 });
});

describe('resolve identity and dialogs', () => {
 beforeEach(() => localStorage.setItem('pad-agenda-mode:user-a', 'day'));
 it('Done fetches the view at submit and uses the frozen instant, exactly once', async () => {
  await mount(); expect(h.view).not.toHaveBeenCalled(); await fireEvent.click(screen.getByRole('button', { name: 'Done EX-30' }));
  await waitFor(() => expect(h.resolve).toHaveBeenCalledWith('work', 'EX-30', { occurrence_at: frozenAt, state: 'done' }));
  expect(h.resolve).toHaveBeenCalledTimes(1); expect(h.view).toHaveBeenCalledWith('work', 'EX-30');
  await said('Occurrence marked done.', 'success');
  // The toast container is itself a live region, so the page status must not say it again.
  expect(screen.getByRole('status')).toHaveTextContent(''); expect(screen.queryByText('Occurrence marked done.')).toBeNull();
 });
 it('Skip submits once with the view identity', async () => {
  await mount(); await menu(); expect(h.view).not.toHaveBeenCalled(); await fireEvent.click(screen.getByRole('menuitem', { name: 'Skip' }));
  await waitFor(() => expect(h.resolve).toHaveBeenCalledWith('work', 'EX-30', { occurrence_at: frozenAt, state: 'skip' })); await said('Occurrence skipped.', 'success');
 });
 it.each(['different wall', 'ended', 'missing occurrence', '404'])('refuses a %s view as stale', async kind => {
  if (kind === '404') h.view.mockRejectedValue({ code: 'not_found' });
  else h.view.mockResolvedValue({ ended_at: kind === 'ended' ? '2026-11-05T12:00:00Z' : undefined, next_occurrence: kind === 'missing occurrence' ? undefined : { at: frozenAt, wall: kind === 'different wall' ? '2026-11-06T09:00:00' : row().wall } });
  await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Done EX-30' })); await said(staleCopy);
  expect(h.resolve).not.toHaveBeenCalled(); await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(2)); expect(screen.queryByRole('alert')).toBeNull();
 });
 it('focuses the dialog and returns focus to Actions on cancel', async () => {
  await mount(); const trigger = screen.getByRole('button', { name: 'Actions EX-30' }); trigger.focus();
  const d = await dialog('Snooze'); await settle();
  expect(d.contains(document.activeElement)).toBe(true);
  await fireEvent.click(within(d).getByRole('button', { name: 'Cancel' })); await settle();
  expect(document.activeElement).toBe(trigger); expect(h.view).not.toHaveBeenCalled();
 });
 it('Move target accepts an optional reason and uses the preview revision', async () => {
  await mount(); const d = await dialog('Move'); await fillTime(d);
  expect(within(d).getByText(/Will be.*09:30.*GMT-05:00/)).toBeTruthy();
  expect(within(d).getByText('The reminder follows the target.')).toBeTruthy();
  expect(within(d).getByLabelText('Reason (optional)').hasAttribute('required')).toBe(false);
  await fireEvent.click(within(d).getByRole('button', { name: 'Move target' }));
  await waitFor(() => expect(h.move).toHaveBeenCalledWith('work', 'EX-30', { role: 'target', to: '2026-11-06T14:30:00.000Z', revision: 'revision-1' }));
  expect(h.view).toHaveBeenCalledExactlyOnceWith('work', 'EX-30'); expect(h.resolve).not.toHaveBeenCalled();
 });
 it('Move target sends a trimmed optional reason', async () => {
  await mount(); const d = await dialog('Move'); await fillTime(d);
  await fireEvent.input(within(d).getByLabelText('Reason (optional)'), { target: { value: ' Waiting for review ' } });
  await fireEvent.click(within(d).getByRole('button', { name: 'Move target' }));
  await waitFor(() => expect(h.move).toHaveBeenCalledWith('work', 'EX-30', { role: 'target', to: '2026-11-06T14:30:00.000Z', revision: 'revision-1', reason: 'Waiting for review' }));
 });
 it('Snooze sends until with no comment and retains input on failure', async () => {
  h.resolve.mockRejectedValue(new Error('offline')); await mount(); const d = await dialog('Snooze'); expect(h.view).not.toHaveBeenCalled(); await fillTime(d);
  await fireEvent.click(within(d).getByRole('button', { name: 'Snooze' }));
  await waitFor(() => expect(h.resolve).toHaveBeenCalledWith('work', 'EX-30', { occurrence_at: frozenAt, state: 'snooze', until: '2026-11-06T14:30:00.000Z' }));
  await screen.findByText('Could not update this occurrence. Try again.'); expect((within(d).getByLabelText(/Remind me again at/) as HTMLInputElement).value).toBe('2026-11-06T09:30');
 });
 it.each([['', 'Choose a time in the future.'], ['2026-11-04T09:30', 'Choose a time in the future.'], ['2028-01-01T09:30', 'Choose a time within a year.']])('rejects invalid time %s before fetching', async (value, message) => {
  await mount(); const d = await dialog('Snooze'); await fillTime(d, value); await fireEvent.click(within(d).getByRole('button', { name: 'Snooze' }));
  expect(within(d).getByText(message)).toBeTruthy(); expect(h.view).not.toHaveBeenCalled(); expect(h.resolve).not.toHaveBeenCalled();
 });
 it('Saving spans both requests and disables only its row', async () => {
  const view = deferred<unknown>(); const write = deferred<unknown>(); h.view.mockReturnValueOnce(view.promise); h.resolve.mockReturnValueOnce(write.promise);
  h.agenda.mockResolvedValue(response([row(), row({ item_ref: 'EX-31', schedule_id: 's2', item_title: 'Second item' })])); await mount();
  await fireEvent.click(screen.getByRole('button', { name: 'Done EX-30' })); await screen.findByText('Saving…');
  for (const name of ['Done EX-30', 'Actions EX-30']) expect((screen.getByRole('button', { name }) as HTMLButtonElement).disabled).toBe(true);
  expect((screen.getByRole('button', { name: 'Done EX-31' }) as HTMLButtonElement).disabled).toBe(false);
  view.resolve({ next_occurrence: { at: frozenAt, wall: row().wall } }); await waitFor(() => expect(h.resolve).toHaveBeenCalledTimes(1)); expect(screen.getByText('Saving…')).toBeTruthy();
  write.resolve({}); await said('Occurrence marked done.', 'success');
 });
 it.each([['resolve', 'stale', 'This occurrence changed. Review the updated entry and try again.'], ['resolve', 'forbidden', 'You can no longer change this item.'], ['view', 'forbidden', 'You can no longer change this item.'], ['view', 'internal', 'Could not update this occurrence. Try again.']])('handles %s %s without replay', async (source, code, message) => {
  h[source === 'view' ? 'view' : 'resolve'].mockRejectedValue({ code }); await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Done EX-30' })); await said(message);
  if (code !== 'internal') await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(2));
  expect(h.resolve).toHaveBeenCalledTimes(source === 'view' ? 0 : 1);
 });
 it('shows the server sentence when a skip before a hard deadline needs the owner, and keeps the button', async () => {
  const sentence = 'Only the assignee or a workspace owner can skip this occurrence before its hard deadline.';
  h.resolve.mockRejectedValue({ code: 'deadline_owner_required', message: sentence }); await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Done EX-30' })); await said(sentence);
  expect(h.agenda).toHaveBeenCalledTimes(1); expect((screen.getByRole('button', { name: 'Done EX-30' }) as HTMLButtonElement).disabled).toBe(false);
 });
 it('keeps rows on quiet refresh and retries only the read after a successful write', async () => {
  const refresh = deferred<AgendaResponse>(); h.agenda.mockResolvedValueOnce(response()).mockReturnValueOnce(refresh.promise); await mount();
  await fireEvent.click(screen.getByRole('button', { name: 'Done EX-30' })); await screen.findByText('Updating agenda…'); expect(screen.getByText('First item')).toBeTruthy();
  refresh.resolve(response()); await said('Occurrence marked done.', 'success'); await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent(''));
  h.agenda.mockRejectedValueOnce(new Error('offline')); await fireEvent.click(screen.getByRole('button', { name: 'Done EX-30' })); await screen.findByText('Saved. Could not refresh the view.');
  const writes = h.resolve.mock.calls.length; h.agenda.mockResolvedValue(response()); await fireEvent.click(screen.getByRole('button', { name: 'Try again' })); await settle(); expect(h.resolve).toHaveBeenCalledTimes(writes);
 });
 it('ack keeps the row outstanding and refreshes', async () => {
  const acknowledged = row({ fired: true, state: 'acknowledged', acknowledged_at: '2026-11-05T14:05:00Z', acknowledged_by: { user_id: 'user-a', name: 'Alice', actor: 'user' } });
  h.agenda.mockResolvedValueOnce(response([row({ fired: true })])).mockResolvedValue(response([acknowledged]));
  h.resolve.mockResolvedValue({ commitment: {}, resolution: { occurrence_at: frozenAt, state: 'ack', missed_recorded: 0 } });
  await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Acknowledge EX-30' }));
  await waitFor(() => expect(h.resolve).toHaveBeenCalledWith('work', 'EX-30', { occurrence_at: frozenAt, state: 'ack' }));
  expect(h.resolve).toHaveBeenCalledTimes(1); expect(h.view).toHaveBeenCalledWith('work', 'EX-30');
  await said('Acknowledged. The work stays outstanding.', 'success');
  expect(h.toast.mock.calls.map(call => call[0])).not.toContain('Occurrence marked done.');
  expect(h.agenda).toHaveBeenCalledTimes(2);
  await screen.findByText('Acknowledged by Alice · Thu 5, 09:05');
  const item = screen.getByRole('link', { name: 'First item' }).closest('li')!;
  expect(item.classList.contains('closed')).toBe(false); expect(item.classList.contains('done')).toBe(false);
  expect(screen.queryByRole('button', { name: 'Acknowledge EX-30' })).toBeNull();
  expect(screen.getByRole('button', { name: 'Done EX-30' })).toBeEnabled();
  expect(screen.queryByText(/Undo/)).toBeNull();
 });
 it('offers no Acknowledge on an occurrence that has not fired', async () => {
  await mount(); expect(screen.queryByRole('button', { name: 'Acknowledge EX-30' })).toBeNull();
 });
 it('an acknowledged occurrence can still be marked done', async () => {
  h.agenda.mockResolvedValue(response([row({ fired: true, state: 'acknowledged', acknowledged_at: '2026-11-05T14:05:00Z' })]));
  await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Done EX-30' }));
  await waitFor(() => expect(h.resolve).toHaveBeenCalledWith('work', 'EX-30', { occurrence_at: frozenAt, state: 'done' }));
  await said('Occurrence marked done.', 'success');
 });
 it.each([
  ['not_fired', 'This occurrence has not fired yet, so there is nothing to acknowledge.'],
  ['stale', staleCopy]
 ])('an ack refused as %s refreshes and explains, without retrying', async (code, message) => {
  h.agenda.mockResolvedValue(response([row({ fired: true })]));
  h.resolve.mockRejectedValue({ code }); await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Acknowledge EX-30' }));
  await said(message); await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(2));
  expect(h.resolve).toHaveBeenCalledTimes(1);
 });
 it('treats a pinned occurrence sharing the wall time but not the instant as stale', async () => {
  // A DST fall-back hour: the row names an earlier instant at the same wall time
  // as the schedule's current occurrence.
  const earlier = new Date(Date.parse(frozenAt) - 3600_000).toISOString();
  h.agenda.mockResolvedValue(response([row({ fired: true, occurrence_key: `${earlier}|${row().wall}` })]));
  h.view.mockResolvedValue({ next_occurrence: { at: frozenAt, wall: row().wall } });
  await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Acknowledge EX-30' }));
  await said(staleCopy); expect(h.resolve).not.toHaveBeenCalled();
 });
 it('resolves a pinned occurrence whose key names the current instant', async () => {
  h.agenda.mockResolvedValue(response([row({ fired: true, occurrence_key: `${frozenAt}|${row().wall}` })]));
  h.view.mockResolvedValue({ next_occurrence: { at: frozenAt, wall: row().wall } });
  h.resolve.mockResolvedValue({ commitment: {}, resolution: { occurrence_at: frozenAt, state: 'ack', missed_recorded: 0 } });
  await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Acknowledge EX-30' }));
  await waitFor(() => expect(h.resolve).toHaveBeenCalledWith('work', 'EX-30', { occurrence_at: frozenAt, state: 'ack' }));
 });
 it('does not resolve after identity changes during the schedule read', async () => {
  const view = deferred<unknown>(); h.view.mockReturnValueOnce(view.promise); await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Done EX-30' }));
  h.epoch++; view.resolve({ next_occurrence: { at: frozenAt, wall: row().wall } }); await settle(); expect(h.resolve).not.toHaveBeenCalled();
 });
});

describe('agenda Week and priority', () => {
 it('offers Day, Week and Month as one group with exactly one selected, switched by arrow keys', async () => {
  h.agenda.mockResolvedValue(response([])); render(Agenda);
  await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(1));
  const range = within(screen.getByRole('group', { name: 'Range' }));
  const pressed = () => range.getAllByRole('button').filter(button => button.getAttribute('aria-pressed') === 'true').map(button => button.textContent?.trim());
  expect(range.getAllByRole('button').map(button => button.textContent?.trim())).toEqual(['Day', 'Week', 'Month']);
  expect(pressed()).toEqual(['Week']);
  await fireEvent.keyDown(range.getByRole('button', { name: 'Week' }), { key: 'ArrowRight' });
  await waitFor(() => expect(pressed()).toEqual(['Month']));
  expect(range.getByRole('button', { name: 'Month' })).toHaveFocus();
  expect(screen.getByRole('button', { name: 'Next month' })).toBeInTheDocument();
 });
 it('an incomplete week never says a day is empty', async () => {
  h.agenda.mockResolvedValue(response([], { window_complete: false, truncated: true }));
  render(Agenda);
  await screen.findByText('Too much to load at once. Choose a smaller range, a workspace, or a workspace group.');
  expect(screen.queryByRole('button', { name: 'Load the rest' })).toBeNull();
  expect(stripDays()).toHaveLength(7); expect(screen.queryByText(/Nothing scheduled/)).toBeNull();
 });
 it('defaults to one seven-local-day DST window, renders seven days and shifts by civil weeks', async () => {
  vi.mocked(Date.now).mockReturnValue(Date.parse('2026-10-30T16:00:00Z'));
  h.agenda.mockResolvedValue(response([])); render(Agenda);
  await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(1));
  expect(h.agenda.mock.calls[0]).toEqual(['2026-10-30T04:00:00.000Z', '2026-11-06T05:00:00.000Z', 'America/New_York', { kind: 'group', id: 'all' }, ['completed'], 'omit']);
  expect(screen.getByRole('button', { name: 'Week' })).toHaveAttribute('aria-pressed', 'true');
  expect(stripDays().map(day => day.dataset.stripDay)).toEqual(['2026-10-30', '2026-10-31', '2026-11-01', '2026-11-02', '2026-11-03', '2026-11-04', '2026-11-05']);
  expect(stripDays().filter(day => day.getAttribute('aria-current') === 'date')).toEqual([stripDay('2026-10-30')]);
  expect(await screen.findAllByText(/^Nothing scheduled/)).toHaveLength(1); expect(sections()).toHaveLength(0);
  expect(screen.getByText('Nothing scheduled for 30 October – 5 November 2026')).toBeTruthy();
  await fireEvent.click(screen.getByRole('button', { name: 'Next week' }));
  await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(2));
  expect(h.agenda.mock.calls[1]).toEqual(['2026-11-06T05:00:00.000Z', '2026-11-13T05:00:00.000Z', 'America/New_York', { kind: 'group', id: 'all' }, ['completed'], 'omit']);
  expect(screen.getByRole('heading', { name: '6–12 November 2026' })).toBeTruthy();
  await fireEvent.click(screen.getByRole('button', { name: 'Previous week' }));
  await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(3));
  expect(h.agenda.mock.calls[2]).toEqual(h.agenda.mock.calls[0]);
 });
 it('honours saved Day mode, persists the mode per user and keeps the selected date when switching', async () => {
  localStorage.setItem('pad-agenda-mode:user-a', 'day'); await mount();
  expect(screen.getByRole('button', { name: 'Day' })).toHaveAttribute('aria-pressed', 'true');
  await fireEvent.click(screen.getByRole('button', { name: 'Next day' }));
  await fireEvent.click(screen.getByRole('button', { name: 'Week' }));
  expect(localStorage.getItem('pad-agenda-mode:user-a')).toBe('week');
  await waitFor(() => expect(h.agenda.mock.lastCall?.[0]).toBe('2026-11-06T05:00:00.000Z'));
  expect(screen.getByRole('heading', { name: '6–12 November 2026' })).toBeTruthy();
  await fireEvent.click(screen.getByRole('button', { name: 'Day' }));
  expect(localStorage.getItem('pad-agenda-mode:user-a')).toBe('day');
  h.user = { id: 'user-b', timezone: 'UTC' }; h.epoch++; h.signal?.set('auth', 1);
  await waitFor(() => expect(screen.getByRole('button', { name: 'Week' })).toHaveAttribute('aria-pressed', 'true'));
  expect(localStorage.getItem('pad-agenda-mode:user-b')).toBeNull();
 });
 it('reviews a crossing target and sends confirmation only after the checkbox is checked', async () => {
  h.preview.mockResolvedValue(preview(undefined, { past_deadline: '2026-11-06T12:00:00Z' }));
  await mount(); await drop();
  const d = await screen.findByRole('dialog', { name: 'Review move' });
  expect(h.move).not.toHaveBeenCalled();
  await fireEvent.click(within(d).getByRole('button', { name: 'Move target' }));
  expect(h.move).not.toHaveBeenCalled();
  await fireEvent.click(within(d).getByLabelText('Move past the deadline'));
  await fireEvent.click(within(d).getByRole('button', { name: 'Move target' }));
  await waitFor(() => expect(h.move).toHaveBeenCalledWith('work', 'EX-30', { role: 'target', to: '2026-11-06T14:00:00.000Z', revision: 'revision-1', confirm_past_deadline: true }));
 });
 it('re-previews the same target and opens review when a deadline crossing is refused', async () => {
  h.preview.mockResolvedValueOnce(preview()).mockResolvedValue(preview(undefined, { revision: 'fresh', past_deadline: '2026-11-06T12:00:00Z' }));
  h.move.mockRejectedValueOnce({ code: 'target_after_deadline', message: 'This moves the target past its hard deadline (2026-11-06T12:00:00Z).' });
  await mount(); await drop();
  const d = await screen.findByRole('dialog', { name: 'Review move' });
  expect(h.preview).toHaveBeenCalledTimes(2);
  expect(h.preview.mock.calls[1]).toEqual(h.preview.mock.calls[0]);
  expect(within(d).getByText(/This moves the target past its hard deadline/)).toBeInTheDocument();
  expect(h.move).toHaveBeenCalledTimes(1);
  await fireEvent.click(within(d).getByLabelText('Move past the deadline'));
  await fireEvent.click(within(d).getByRole('button', { name: 'Move target' }));
  await waitFor(() => expect(h.move).toHaveBeenLastCalledWith('work', 'EX-30', { role: 'target', to: '2026-11-06T14:00:00.000Z', revision: 'fresh', confirm_past_deadline: true }));
 });
 it('cheap drag keeps the wall clock, uses the preview revision once and keeps the week', async () => {
  await mount(); await drop();
  await waitFor(() => expect(h.move).toHaveBeenCalledWith('work', 'EX-30', { role: 'target', to: '2026-11-06T14:00:00.000Z', revision: 'revision-1' }));
  expect(h.preview).toHaveBeenCalledTimes(1); expect(h.move).toHaveBeenCalledTimes(1);
  expect(h.preview).toHaveBeenCalledWith('work', 'EX-30', { role: 'target', to: '2026-11-06T14:00:00.000Z' });
  expect(screen.queryByRole('dialog')).toBeNull(); expect(screen.getByRole('status')).not.toHaveTextContent(/Occurrence moved/);
  await said('Occurrence moved to November 6, 2026, 09:00. Its reminder follows the target.', 'success');
  expect(h.agenda.mock.calls[1]).toEqual(h.agenda.mock.calls[0]);
  expect(screen.getByRole('button', { name: 'Week' })).toHaveAttribute('aria-pressed', 'true');
  expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Actions EX-30' }));
 });
 it('previews a linked child once per day and renders linked ghosts at their proposed day', async () => {
  const child = row({ item_ref: 'CH-2', item_title: 'Child item' });
  h.agenda.mockResolvedValue(response([child]));
  const change = { item_id: 'linked', role: 'deadline' as const, to: '2026-11-07T15:00:00Z' };
  h.preview.mockResolvedValue(preview(undefined, { changes: [...preview().changes, change], violations: [change] }));
  render(Agenda); await screen.findByText('Child item'); await drag('2026-11-06', 'CH-2');
  await waitFor(() => expect(within(daySection('2026-11-07')).getByText('Linked child (linked) · proposed').closest('[aria-hidden="true"]')).toBeTruthy());
  expect(within(daySection('2026-11-07')).getByText('Outside its bound')).toBeTruthy();
  await fireEvent.dragEnter(daySection()); expect(h.preview).toHaveBeenCalledTimes(1);
  await fireEvent.drop(daySection());
  const d = await screen.findByRole('dialog'); await fireEvent.click(within(d).getByRole('checkbox')); await fireEvent.click(within(d).getByRole('button', { name: 'Move target' }));
  await waitFor(() => expect(h.move).toHaveBeenCalledWith('work', 'CH-2', expect.objectContaining({ role: 'target', acknowledge_violations: true })));
 });
 it.each(['different', 'missing'])('rejects a %s preview root and reloads without a write', async kind => {
  h.preview.mockResolvedValue(preview(undefined, { changes: kind === 'missing' ? [] : [{ ...preview().changes[0], from: '2026-11-04T14:00:00Z' }] }));
  await mount(); await drop(); await said(staleCopy);
  expect(h.move).not.toHaveBeenCalled(); await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(2));
 });
 it.each(['preview', 'move'])('handles commitment_changed from %s without retry', async source => {
  h[source].mockRejectedValue({ code: 'commitment_changed' }); await mount(); await drop();
  await said(staleCopy);
  expect(h.move).toHaveBeenCalledTimes(source === 'move' ? 1 : 0); expect(h.preview).toHaveBeenCalledTimes(1);
  await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(2));
 });
 it('reviews every change, requires a deadline reason and lists finished dates and role labels', async () => {
  const linked = { item_id: 'linked', role: 'earliest' as const, to: '2026-11-07T15:00:00Z' };
  h.preview.mockResolvedValue(preview(undefined, { renegotiates_deadline: true, changes: [linked, ...preview().changes], left_in_place: [{ ...linked, role: 'occupied_until' }] }));
  await mount(); await drag(); await screen.findByText('Review needed: this move changes a hard deadline.'); await fireEvent.drop(daySection());
  const d = await screen.findByRole('dialog', { name: 'Review move' });
  expect(d.querySelector('.subject')).toHaveTextContent('First item · First workspace EX-30');
  expect(within(d).getByText('This move changes the hard deadline.')).toBeTruthy();
  await within(d).findAllByText('Linked child');
  const moves = [...d.querySelectorAll('[data-change]')].map(el => el.textContent?.replace(/\s+/g, ' ').trim());
  expect(moves).toEqual(['First item Target Thu 5, 09:00 → Fri 6, 09:00', 'Linked child Linked · Available from → Sat 7, 10:00']);
  expect(within(d).getByText('Not moved (finished)')).toBeTruthy();
  expect([...d.querySelectorAll('[data-left]')].map(el => el.textContent?.replace(/\s+/g, ' ').trim())).toEqual(['Linked child Linked · Until → Sat 7, 10:00']);
  await fireEvent.click(within(d).getByRole('button', { name: 'Move and change deadline' }));
  expect(within(d).getByText('Enter a reason.')).toBeTruthy(); expect(h.move).not.toHaveBeenCalled();
  await fireEvent.input(within(d).getByLabelText('Reason'), { target: { value: ' Agreed later ' } });
  await fireEvent.click(within(d).getByRole('button', { name: 'Move and change deadline' }));
  await waitFor(() => expect(h.move).toHaveBeenCalledWith('work', 'EX-30', { role: 'target', to: '2026-11-06T14:00:00.000Z', revision: 'revision-1', reason: 'Agreed later' }));
 });
 it.each(['Cancel', 'Escape'])('%s closes review with no write', async method => {
  h.preview.mockResolvedValue(preview(undefined, { renegotiates_deadline: true })); await mount(); await drop(); const d = await screen.findByRole('dialog');
  if (method === 'Cancel') await fireEvent.click(within(d).getByRole('button', { name: 'Cancel' }));
  else await fireEvent(d, new Event('cancel', { cancelable: true }));
  expect(screen.queryByRole('dialog')).toBeNull(); expect(h.move).not.toHaveBeenCalled();
 });
 it('requires bounds acceptance and falls back to Linked item for unavailable titles', async () => {
  const change = { item_id: 'linked', role: 'deadline' as const, to: '2026-11-07T15:00:00Z' };
  h.item.mockRejectedValue(new Error('offline')); h.preview.mockResolvedValue(preview(undefined, { changes: [...preview().changes, change], violations: [change] }));
  await mount(); await drop(); const d = await screen.findByRole('dialog');
  expect(await within(d).findByText('Linked item')).toBeTruthy();
  expect(within(d).getByText('Outside bound')).toBeTruthy();
  await fireEvent.click(within(d).getByRole('button', { name: 'Move target' })); expect(h.move).not.toHaveBeenCalled();
  await fireEvent.click(within(d).getByLabelText('Accept dates outside their bounds'));
  await fireEvent.click(within(d).getByRole('button', { name: 'Move target' }));
  await waitFor(() => expect(h.move).toHaveBeenCalledWith('work', 'EX-30', { role: 'target', to: '2026-11-06T14:00:00.000Z', revision: 'revision-1', acknowledge_violations: true }));
 });
 it('pins available and deadline days while dragging and clears drag decorations on Escape', async () => {
  const roles = { ...row().roles!, target: row().at, earliest: '2026-11-06T14:00:00Z', deadline: '2026-11-08T14:00:00Z' };
  h.agenda.mockResolvedValue(response([row({ roles, roles_origin: 'native' })])); await mount(); await drag('2026-11-07');
  expect(within(stripDay()).getByText('Available from', { exact: true })).toBeTruthy();
  expect(within(stripDay('2026-11-08')).getByText('Deadline', { exact: true })).toBeTruthy();
  expect(within(stripDay('2026-11-07')).getByText('Move here')).toBeTruthy(); expect(daySection('2026-11-07').classList.contains('drop')).toBe(true);
  await fireEvent.keyDown(window, { key: 'Escape' });
  expect(screen.queryByText('Available from', { exact: true })).toBeNull(); expect(screen.queryByText('Move here')).toBeNull(); expect(h.move).not.toHaveBeenCalled();
  expect(stripDays().every(day => day.dataset.drop === undefined)).toBe(true);
  await fireEvent.drop(daySection()); await fireEvent.drop(stripDay()); expect(h.move).not.toHaveBeenCalled();
 });
 it('labels target and all date roles, with noninteractive separate-day deadline markers', async () => {
  h.agenda.mockResolvedValue(response([row({ roles: { ...row().roles!, target: row().at, earliest: '2026-11-05T13:00:00Z', deadline: '2026-11-05T16:00:00Z', deadline_behavior: 'stays_owed', occupied_until: '2026-11-05T15:00:00Z' } }), row({ item_ref: 'EX-31', item_title: 'Another item', roles: { ...row().roles!, deadline: '2026-11-08T14:00:00Z', deadline_behavior: 'lapses' } })]));
  await mount(); const first = daySection('2026-11-05').querySelector('li[data-ref="EX-30"]')!;
  expect(first.querySelector('.time')?.textContent).toMatch(/09:00.*from 08:00.*until 10:00/);
  expect(first.querySelector('[data-kind="deadline"]')).toHaveAttribute('title', 'Deadline November 5, 2026, 11:00 · Still owed');
  expect(daySection('2026-11-05').querySelector('li[data-role="deadline"]')).toBeNull();
  const marker = daySection('2026-11-08').querySelector('li[data-role="deadline"]')!;
  expect(marker.textContent).toMatch(/Deadline\s*Another item/);
  expect(within(marker as HTMLElement).queryByRole('button')).toBeNull(); expect(marker.getAttribute('draggable')).not.toBe('true');
  expect(within(daySection('2026-11-08')).queryByText('Nothing scheduled.')).toBeNull();
  expect(within(daySection('2026-11-09')).getByText('Nothing scheduled.')).toBeTruthy();
 });
 it('dropping a card back on its own day is a no-op, not a conflict', async () => {
  await mount(); await drop('2026-11-05');
  await settle();
  expect(h.preview).not.toHaveBeenCalled(); expect(h.move).not.toHaveBeenCalled();
  expect(screen.queryByText(/This occurrence changed/)).toBeNull(); expect(h.agenda).toHaveBeenCalledTimes(1);
 });
 it('date-only roles stay on their own date west of UTC, and an all-day move is not read as stale', async () => {
  const roles = { ...row().roles!, target: '2026-11-05', deadline: '2026-11-08', deadline_behavior: 'lapses' as const };
  h.agenda.mockResolvedValue(response([row({ all_day: true, at: '2026-11-05T05:00:00Z', day: '2026-11-05', wall: '2026-11-05T00:00:00', roles, roles_origin: 'native' })]));
  // The engine resolves a date-only target at midnight in the recipient zone.
  h.preview.mockImplementation((_ws, _ref, body) => Promise.resolve(preview(body.to, { changes: [{ item_id: 'root', role: 'target', from: '2026-11-05T05:00:00Z', to: body.to, root: true }] })));
  await mount();
  expect(daySection('2026-11-08').querySelector('li[data-role="deadline"]')?.textContent).toMatch(/Deadline\s*First item/);
  expect(daySection('2026-11-07').querySelector('li[data-role="deadline"]')).toBeNull();
  expect(daySection('2026-11-05').querySelector('[data-kind="deadline"]')).toHaveAttribute('title', 'Deadline November 8, 2026 · Lapses');
  await drop('2026-11-06');
  await waitFor(() => expect(h.move).toHaveBeenCalledTimes(1));
  expect(h.move.mock.calls[0][2]).toMatchObject({ role: 'target', to: '2026-11-06T05:00:00.000Z', revision: 'revision-1' });
  expect(screen.queryByText(/This occurrence changed/)).toBeNull();
 });
 it('Move target to the current target closes the dialog with no request', async () => {
  h.agenda.mockResolvedValue(response([row({ at: '2026-11-06T14:00:00Z', day: '2026-11-06', wall: '2026-11-06T09:00:00', roles: { ...row().roles!, target: '2026-11-06T14:00:00Z' } })]));
  await mount(); await menu();
  await fireEvent.click(screen.getByRole('menuitem', { name: 'Move target…' }));
  const d = screen.getByRole('dialog', { name: 'Move target' });
  await fillTime(d, '2026-11-06T09:00'); await fireEvent.submit(d.querySelector('form')!); await settle();
  expect(h.preview).not.toHaveBeenCalled(); expect(h.move).not.toHaveBeenCalled();
  expect(screen.queryByRole('dialog', { name: 'Move target' })).toBeNull();
  expect(screen.queryByText(/This occurrence changed/)).toBeNull();
 });
 it('Week says when the Show completed toggle hides every entry', async () => {
  localStorage.setItem('pad-agenda-completed:user-a', '0');
  h.agenda.mockResolvedValue(response([row({ type: 'completed', item_title: 'Completed item' })]));
  render(Agenda);
  expect(await screen.findByText('Completed work is hidden.')).toBeTruthy(); expect(screen.queryByText(/Nothing scheduled/)).toBeNull();
  await fireEvent.click(screen.getByRole('button', { name: 'Show it' }));
  await fireEvent.click(await screen.findByRole('button', { name: '1 completed' })); expect(screen.getByText('Completed item')).toBeTruthy();
 });
 it('deadline markers come only from live occurrences, never history rows', async () => {
  const roles = { ...row().roles!, deadline: '2026-11-08T14:00:00Z', deadline_behavior: 'lapses' as const };
  h.agenda.mockResolvedValue(response([
   row({ item_ref: 'EX-31', item_title: 'Another item', roles }),
   row({ item_ref: 'EX-31', item_title: 'Another item', roles, state: 'moved', at: '2026-11-04T14:00:00Z', day: '2026-11-04', wall: '2026-11-04T09:00:00' }),
   row({ item_ref: 'EX-32', item_title: 'Finished item', roles, state: 'done', at: '2026-11-06T14:00:00Z', day: '2026-11-06', wall: '2026-11-06T09:00:00' })
  ]));
  render(Agenda); await screen.findAllByText('Another item');
  const markers = [...daySection('2026-11-08').querySelectorAll('li[data-role="deadline"]')];
  expect(markers).toHaveLength(1); expect(markers[0].textContent).toContain('Another item');
 });
 it.each([false, true])('Bring to today uses the shared target flow, all-day=%s', async all_day => {
  const at = all_day ? '2026-11-06T05:00:00Z' : '2026-11-06T14:00:00Z';
  h.agenda.mockResolvedValue(response([row({ all_day, at, day: '2026-11-06', wall: all_day ? '2026-11-06T00:00:00' : '2026-11-06T09:00:00' })]));
  h.preview.mockImplementation((_ws, _ref, body) => Promise.resolve(preview(body.to, { changes: [{ item_id: 'root', role: 'target', from: at, to: body.to, root: true }] })));
  await mount(); await menu();
  await fireEvent.click(screen.getByRole('menuitem', { name: 'Bring to today' }));
  await waitFor(() => expect(h.move).toHaveBeenCalledWith('work', 'EX-30', { role: 'target', to: all_day ? '2026-11-05T05:00:00.000Z' : '2026-11-05T14:00:00.000Z', revision: 'revision-1' }));
  expect(h.resolve).not.toHaveBeenCalled();
 });
 it('has only one draggable occurrence with a moved history row and no extra quantitative fields', async () => {
  h.agenda.mockResolvedValue(response([row({ state: 'moved' }), row({ at: '2026-11-06T14:00:00Z', day: '2026-11-06' })])); render(Agenda);
  await waitFor(() => expect(document.querySelectorAll('[draggable="true"]')).toHaveLength(1));
  expect(screen.getByText('Moved')).toBeTruthy();
  expect(screen.queryByText(/size|effort|capacity/i)).toBeNull(); expect(screen.queryByLabelText(/size|effort|capacity/i)).toBeNull();
 });
 it('lists outstanding work in the rail: ranks in order, chips, short dates and group completeness', async () => {
  h.agenda.mockResolvedValue(response([], { priority_list: [workRow({ item_title: 'High B', rank: 'high', reason: 'target_passed' }), workRow({ item_ref: 'EX-31', item_title: 'High A', rank: 'high', reason: 'deadline_still_owed' }), workRow({ item_ref: 'EX-32', item_title: 'Normal row', roles: { ...row().roles!, target: row().at, deadline: '2026-11-06T14:00:00Z' } }), workRow({ item_ref: 'EX-33', item_title: 'Low row', rank: 'low' }), workRow({ item_ref: 'EX-34', item_title: 'Unranked row', rank: undefined })], waiting_on: [workRow({ type: 'item', item_ref: 'W-1', item_title: 'Blocked work', reason: 'blocked_needs_decision' }), workRow({ type: 'item', item_ref: 'W-2', item_title: 'Waiting work', reason: 'waiting' })], no_date_complete: false })); render(Agenda);
  const list = await screen.findByRole('region', { name: 'Outstanding' });
  expect(list.closest('aside')).toBeTruthy();
  expect(within(list).getAllByRole('heading').map(el => el.textContent?.replace(/\s+/g, ' ').trim())).toEqual(['Outstanding', 'High 2', 'Normal 1', 'Low 1', 'Unranked 1']);
  expect(within(list).getAllByRole('tab').map(el => el.textContent?.replace(/\s+/g, ' ').trim())).toEqual(['By priority 5', 'Waiting 2', 'No date 0+']);
  expect(within(list).getAllByRole('link').slice(0, 2).map(el => el.textContent)).toEqual(['High B', 'High A']);
  for (const text of ['Your work, any date', 'Still owed', 'Deadline passed']) expect(within(list).getByText(text)).toBeTruthy();
  const normal = list.querySelector('li[data-work="EX-32"]') as HTMLElement;
  expect(normal.querySelector('.when')?.textContent).toBe('Thu 5 Nov, 09:00'); expect(normal.querySelector('[data-kind="deadline"]')?.textContent).toContain('Fri 6 Nov, 09:00');
  expect(within(list).queryByRole('button', { name: /^Done/ })).toBeNull();
  await fireEvent.click(within(list).getByRole('tab', { name: 'Waiting 2' }));
  expect(within(list).getByText('Needs a decision')).toBeTruthy(); expect(within(list).queryByRole('button', { name: /^(Done|Actions)/ })).toBeNull();
  await fireEvent.click(within(list).getByRole('tab', { name: 'No date 0+' }));
  expect(within(list).getByText('This list is incomplete.')).toBeTruthy(); expect(within(list).queryByText('No undated work.')).toBeNull();
  expect(screen.queryByText(/Showing entries up to|Too much to load|could not be shown/)).toBeNull();
 });
 it('puts the summary first in the rail and the outstanding list under it, in Week', async () => {
  h.counts.mockResolvedValue({ from: '', to: '', tz: 'UTC', counts: [{ day: '2026-11-05', completed: 1, open: 2, burndown: 2 }] });
  h.agenda.mockResolvedValue(response([row()], { priority_list: [workRow()] })); await mount();
  const rail = document.querySelector('aside.rail') as HTMLElement;
  expect(within(rail).getAllByRole('region').map(el => el.getAttribute('aria-labelledby') && document.getElementById(el.getAttribute('aria-labelledby')!)?.textContent)).toEqual(['This week', 'Outstanding']);
  expect(rail.querySelector('[data-stat="outstanding"] b')?.textContent).toBe('1'); expect(rail.querySelector('[data-stat="completed"] b')?.textContent).toBe('1');
 });
 it('Day range keeps the summary in the rail, named for the day, without the outstanding list', async () => {
  localStorage.setItem('pad-agenda-mode:user-a', 'day');
  h.agenda.mockResolvedValue(response([row()], { priority_list: [workRow()] })); await mount();
  expect(within(document.querySelector('aside.rail') as HTMLElement).getByRole('region', { name: 'This day' })).toBeTruthy();
  expect(screen.queryByRole('region', { name: 'Outstanding' })).toBeNull();
 });
 it('the rail is a skeleton while the agenda loads and says so when it did not load', async () => {
  const first = deferred<AgendaResponse>(); h.agenda.mockReturnValueOnce(first.promise); render(Agenda);
  await waitFor(() => expect(document.querySelectorAll('aside.rail .rail-skeleton')).toHaveLength(2));
  expect(screen.queryByRole('region', { name: 'Outstanding' })).toBeNull(); expect(screen.queryByText('Not loaded.')).toBeNull();
  first.resolve(response()); await screen.findByRole('region', { name: 'Outstanding' }); expect(document.querySelector('.rail-skeleton')).toBeNull();
  h.agenda.mockRejectedValue(new Error('offline')); await fireEvent.click(screen.getByRole('button', { name: 'Next week' }));
  await screen.findByText('Could not load this week');
  expect(within(document.querySelector('aside.rail') as HTMLElement).getByText('Not loaded.')).toBeTruthy();
  expect(screen.queryByRole('region', { name: 'Outstanding' })).toBeNull(); expect(screen.queryByRole('region', { name: 'This week' })).toBeNull();
 });
 it('an empty week still lists outstanding work in the rail', async () => {
  h.agenda.mockResolvedValue(response([], { no_date: [workRow({ type: 'item', item_title: 'Undated' })] })); render(Agenda);
  await screen.findByText(/Nothing scheduled for/);
  const list = screen.getByRole('region', { name: 'Outstanding' });
  expect(within(list).getByText('Nothing outstanding.')).toBeTruthy();
  await fireEvent.click(within(list).getByRole('tab', { name: 'No date 1' })); expect(within(list).getByText('Undated')).toBeTruthy();
 });
 it('renders complete empty groups and keeps window incompleteness independent', async () => {
  h.agenda.mockResolvedValue(response([], { window_complete: false })); render(Agenda);
  for (const text of ['Nothing outstanding.', 'Too much to load at once. Choose a smaller range, a workspace, or a workspace group.']) expect(await screen.findByText(text)).toBeTruthy();
  await fireEvent.click(screen.getByRole('tab', { name: 'Waiting 0' })); expect(screen.getByText('Nothing waiting.')).toBeTruthy();
  await fireEvent.click(screen.getByRole('tab', { name: 'No date 0' })); expect(screen.getByText('No undated work.')).toBeTruthy();
 });
 it('never calls an incomplete empty group empty', async () => {
  h.agenda.mockResolvedValue(response([], { priority_list_complete: false, waiting_on_complete: false, no_date_complete: false })); render(Agenda);
  await screen.findByRole('region', { name: 'Outstanding' });
  for (const name of ['By priority 0+', 'Waiting 0+', 'No date 0+']) {
   await fireEvent.click(screen.getByRole('tab', { name }));
   expect(screen.getAllByText('This list is incomplete.')).toHaveLength(1);
   for (const text of ['Nothing outstanding.', 'Nothing waiting.', 'No undated work.']) expect(screen.queryByText(text)).toBeNull();
  }
 });
 it('moves list schedules through their own target and ref, without Done', async () => {
  h.agenda.mockResolvedValue(response([], { priority_list: [workRow({ day: undefined, at: undefined, roles: { ...row().roles!, target: row().at } })] })); render(Agenda);
  const list = await screen.findByRole('region', { name: 'Outstanding' });
  expect(within(list).queryByRole('button', { name: /^Done/ })).toBeNull();
  await fireEvent.click(within(list).getByRole('button', { name: 'Actions for EX-30' }));
  await fireEvent.click(screen.getByRole('menuitem', { name: 'Move target…' }));
  const d = screen.getByRole('dialog', { name: 'Move target' }); await fillTime(d, '2026-11-06T09:00');
  await fireEvent.click(within(d).getByRole('button', { name: 'Move target' }));
  await waitFor(() => expect(h.move).toHaveBeenCalledWith('work', 'EX-30', { role: 'target', to: '2026-11-06T14:00:00.000Z', revision: 'revision-1' }));
 });
 it('Bring to today from the rail menu moves the target through the shared flow', async () => {
  const at = '2026-11-07T14:00:00Z';
  h.agenda.mockResolvedValue(response([], { priority_list: [workRow({ day: undefined, at: undefined, roles: { ...row().roles!, target: at } })] }));
  h.preview.mockImplementation((_ws, _ref, body) => Promise.resolve(preview(body.to, { changes: [{ item_id: 'root', role: 'target', from: at, to: body.to, root: true }] })));
  render(Agenda);
  await fireEvent.click(await screen.findByRole('button', { name: 'Actions for EX-30' }));
  await fireEvent.click(screen.getByRole('menuitem', { name: 'Bring to today' }));
  await waitFor(() => expect(h.move).toHaveBeenCalledWith('work', 'EX-30', { role: 'target', to: '2026-11-05T14:00:00.000Z', revision: 'revision-1' }));
 });
 it('a rail row shows a spinner while its move is in flight, and no menu', async () => {
  const held = deferred<CommitmentMoveResult>(); h.preview.mockReturnValue(held.promise);
  h.agenda.mockResolvedValue(response([], { priority_list: [workRow({ day: undefined, at: undefined, roles: { ...row().roles!, target: '2026-11-07T14:00:00Z' } })] })); render(Agenda);
  await fireEvent.click(await screen.findByRole('button', { name: 'Actions for EX-30' }));
  await fireEvent.click(screen.getByRole('menuitem', { name: 'Bring to today' }));
  await waitFor(() => expect(document.querySelector('li[data-work="EX-30"] .spinner')).toBeTruthy());
  expect(screen.queryByRole('button', { name: 'Actions for EX-30' })).toBeNull();
 });
 it('switches between Schedule and Outstanding in place at mobile widths without fetching', async () => {
  vi.spyOn(window, 'matchMedia').mockImplementation(query => ({ matches: query === '(max-width: 768px)', media: query, addEventListener: vi.fn(), removeEventListener: vi.fn() }) as unknown as MediaQueryList);
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {});
  h.counts.mockResolvedValue({ from: '', to: '', tz: 'UTC', counts: [{ day: '2026-11-05', completed: 1, open: 2, burndown: 2 }] });
  h.agenda.mockResolvedValue(response([row()], { priority_list: [workRow({ item_ref: 'EX-40', item_title: 'Owed item' }), workRow({ item_ref: 'EX-41', item_title: 'Other owed' })] }));
  await mount();
  const tabs = within(screen.getByRole('tablist', { name: 'Show' })).getAllByRole('tab');
  expect(tabs.map(el => el.textContent?.replace(/\s+/g, ' ').trim())).toEqual(['Schedule', 'Outstanding 2']);
  expect(tabs[0]).toHaveAttribute('aria-selected', 'true');
  const panel = () => document.getElementById(tabs[0].getAttribute('aria-controls')!)!;
  expect(panel()).toHaveAttribute('role', 'tabpanel'); expect(panel()).toHaveAttribute('aria-labelledby', tabs[0].id); expect(tabs[1]).toHaveAttribute('aria-controls', panel().id);
  expect(document.querySelector('li[data-ref="EX-30"]')?.classList.contains('compact')).toBe(true);
  // The schedule surface is the schedule alone: the rail belongs to the other tab.
  expect(panel().contains(screen.getByText('First item'))).toBe(true); expect(screen.queryByRole('region', { name: 'Outstanding' })).toBeNull(); expect(screen.queryByRole('region', { name: 'This week' })).toBeNull();
  expect(screen.getByRole('button', { name: 'Range: Week' })).toBeTruthy(); expect(screen.queryByRole('group', { name: 'Range' })).toBeNull();
  await fireEvent.click(tabs[1]);
  expect(tabs[1]).toHaveAttribute('aria-selected', 'true'); expect(panel()).toHaveAttribute('aria-labelledby', tabs[1].id);
  expect(screen.getByRole('region', { name: 'Outstanding' })).toBeVisible(); expect(screen.queryByText('First item')).toBeNull(); expect(stripDays()).toHaveLength(0);
  // Summary first, then the list, both inside the panel.
  expect(within(panel()).getAllByRole('region').map(el => document.getElementById(el.getAttribute('aria-labelledby')!)?.textContent)).toEqual(['This week', 'Outstanding']);
  expect(document.querySelector('.outstanding')?.classList.contains('compact')).toBe(true);
  await fireEvent.click(tabs[0]); await screen.findByText('First item'); expect(h.agenda).toHaveBeenCalledTimes(1);
  await fireEvent.click(screen.getByRole('button', { name: 'Range: Week' })); await fireEvent.click(screen.getByRole('menuitemradio', { name: 'Day' }));
  expect(localStorage.getItem('pad-agenda-mode:user-a')).toBe('day'); expect(screen.getByRole('button', { name: 'Range: Day' })).toBeTruthy();
  expect(screen.queryByRole('tablist', { name: 'Show' })).toBeNull(); expect(document.querySelector('[role="tabpanel"]')).toBeNull();
 });
 it('the phone switch keeps each surface where it was scrolled to', async () => {
  vi.spyOn(window, 'matchMedia').mockImplementation(query => ({ matches: query === '(max-width: 768px)', media: query, addEventListener: vi.fn(), removeEventListener: vi.fn() }) as unknown as MediaQueryList);
  const scrollTo = vi.spyOn(window, 'scrollTo').mockImplementation(() => {});
  const at = (y: number) => Object.defineProperty(window, 'scrollY', { value: y, configurable: true, writable: true });
  try {
   await mount();
   const [schedule, outstanding] = screen.getAllByRole('tab');
   at(420); await fireEvent.click(outstanding);
   await waitFor(() => expect(scrollTo).toHaveBeenLastCalledWith(0, 0));
   at(130); await fireEvent.click(schedule);
   await waitFor(() => expect(scrollTo).toHaveBeenLastCalledWith(0, 420));
   expect(screen.getByText('First item')).toBeTruthy();
   at(55); await fireEvent.click(outstanding);
   await waitFor(() => expect(scrollTo).toHaveBeenLastCalledWith(0, 130));
   expect(scrollTo).toHaveBeenCalledTimes(3);
  } finally { at(0); }
 });
});

describe('week strip, attention band and states', () => {
 const owed = (extra: Partial<AgendaWorkEntry> = {}) => workRow({ item_ref: 'EX-40', item_title: 'Owed item', schedule_id: 'schedule-4', at: '2026-11-03T14:00:00Z', day: '2026-11-03', wall: '2026-11-03T09:00:00', overdue: true, reason: 'target_passed', roles: { ...row().roles!, target: '2026-11-03T14:00:00Z' }, ...extra });
 it('the strip runs seven days from the selected day and jumps to a day heading', async () => {
  await mount();
  expect(stripDays().map(day => day.dataset.stripDay)).toEqual(['2026-11-05', '2026-11-06', '2026-11-07', '2026-11-08', '2026-11-09', '2026-11-10', '2026-11-11']);
  expect(stripDay('2026-11-05')).toHaveAttribute('aria-current', 'date'); expect(stripDay('2026-11-05').querySelectorAll('.pip')).toHaveLength(1);
  expect(sections()).toHaveLength(7);
  await fireEvent.click(stripDay('2026-11-08'));
  await waitFor(() => expect(document.activeElement).toBe(within(daySection('2026-11-08')).getByRole('heading', { name: 'Sunday 8 November' })));
  expect(h.agenda).toHaveBeenCalledTimes(1);
 });
 it('in Day range the strip stays put and selects the day', async () => {
  await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Day' }));
  await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(2));
  expect(stripDay('2026-11-05')).toHaveAttribute('aria-pressed', 'true');
  await fireEvent.click(stripDay('2026-11-07'));
  await waitFor(() => expect(h.agenda.mock.lastCall?.slice(0, 2)).toEqual(['2026-11-07T05:00:00.000Z', '2026-11-08T05:00:00.000Z']));
  expect(stripDays()[0].dataset.stripDay).toBe('2026-11-05'); expect(stripDay('2026-11-07')).toHaveAttribute('aria-pressed', 'true');
  expect(screen.getByRole('heading', { name: 'November 7, 2026' })).toBeTruthy();
 });
 it('a drag turns the strip into drop zones, previews once per day and moves on a strip drop', async () => {
  await mount(); expect(stripDays().every(day => day.dataset.drop === undefined)).toBe(true);
  await fireEvent.dragStart(card());
  expect(stripDays().every(day => day.dataset.drop === 'true')).toBe(true); expect(card().classList.contains('dragging')).toBe(true);
  await fireEvent.dragEnter(stripDay()); await fireEvent.dragEnter(daySection()); await fireEvent.dragEnter(stripDay('2026-11-07')); await fireEvent.dragEnter(stripDay());
  expect(h.preview).toHaveBeenCalledTimes(2);
  expect(h.preview.mock.calls.map(call => call[2].to)).toEqual(['2026-11-06T14:00:00.000Z', '2026-11-07T14:00:00.000Z']);
  expect(within(stripDay()).getByText('Move here')).toBeTruthy();
  await waitFor(() => expect(document.querySelector('.dragbar')?.textContent).toMatch(/Moving “First item” to Fri 6, 09:00\..*Esc/));
  expect(daySection().querySelector('li.ghost')?.textContent).toMatch(/09:00.*First item.*Moves here/);
  await fireEvent.drop(stripDay());
  await waitFor(() => expect(h.move).toHaveBeenCalledWith('work', 'EX-30', { role: 'target', to: '2026-11-06T14:00:00.000Z', revision: 'revision-1' }));
  expect(h.preview).toHaveBeenCalledTimes(2); expect(document.querySelector('.dragbar')).toBeNull();
 });
 it('the drag bar says what follows and what the deadline does', async () => {
  const roles = { ...row().roles!, target: row().at, deadline: '2026-11-09T14:00:00Z' };
  h.agenda.mockResolvedValue(response([row({ roles, roles_origin: 'native' })]));
  h.preview.mockImplementation((_ws, _ref, body) => Promise.resolve(preview(body.to, { changes: [...preview(body.to).changes, { item_id: 'linked', role: 'target', to: '2026-11-08T14:00:00Z' }] })));
  await mount(); await drag();
  await waitFor(() => expect(document.querySelector('.dragbar')?.textContent).toMatch(/1 linked item follows · deadline Mon 9, 09:00 unchanged/));
 });
 it('an occurrence that cannot move does not start a drag', async () => {
  h.agenda.mockResolvedValue(response([row({ roles: { ...row().roles!, deadline: '2026-11-06T14:00:00Z' }, roles_origin: 'legacy_backfill' })]));
  await mount(); const item = document.querySelector('li[data-ref="EX-30"]')!;
  expect(item.getAttribute('draggable')).not.toBe('true');
  const start = new Event('dragstart', { bubbles: true, cancelable: true }); item.dispatchEvent(start); flushSync();
  expect(start.defaultPrevented).toBe(true); expect(stripDays().every(day => day.dataset.drop === undefined)).toBe(true);
 });
 it('lists what needs attention once, above the days, and not again in its day', async () => {
  const late = row({ item_ref: 'EX-41', item_title: 'Late item', schedule_id: 'schedule-5', overdue: true });
  const lapsed = row({ item_ref: 'EX-42', item_title: 'Lapsed item', schedule_id: 'schedule-6', state: 'lapsed', at: '2026-11-05T10:00:00Z', wall: '2026-11-05T05:00:00' });
  h.agenda.mockResolvedValue(response([row(), late, lapsed], { priority_list: [owed(), workRow({ ...late, reason: 'target_passed' }), workRow()] }));
  await mount();
  const band = screen.getByRole('region', { name: 'Needs attention' });
  expect([...band.querySelectorAll('li')].map(li => li.getAttribute('data-ref'))).toEqual(['EX-40', 'EX-41', 'EX-42']);
  expect(within(band).getByText('3')).toBeTruthy(); expect(band.querySelector('[draggable="true"]')).toBeNull();
  expect(band.querySelector('li[data-ref="EX-40"] .time')?.textContent).toMatch(/Tue 3.*09:00/);
  expect([...daySection('2026-11-05').querySelectorAll('li[data-ref]')].map(li => li.getAttribute('data-ref'))).toEqual(['EX-30']);
  expect(within(daySection('2026-11-05')).getByText('3 owed')).toBeTruthy();
  expect(stripDay('2026-11-05').querySelectorAll('.pip')).toHaveLength(3);
  h.view.mockResolvedValue({ next_occurrence: { at: '2026-11-03T14:00:00Z', wall: '2026-11-03T09:00:00' } });
  await fireEvent.click(within(band).getByRole('button', { name: 'Done EX-40' }));
  await waitFor(() => expect(h.resolve).toHaveBeenCalledWith('work', 'EX-40', expect.objectContaining({ state: 'done' })));
 });
 it('says where a day went when its only entry is listed under Needs attention', async () => {
  const lapsed = row({ item_ref: 'EX-42', item_title: 'Lapsed item', schedule_id: 'schedule-6', state: 'lapsed', at: '2026-11-06T10:00:00Z', day: '2026-11-06', wall: '2026-11-06T05:00:00' });
  h.agenda.mockResolvedValue(response([row(), lapsed])); await mount();
  const day = daySection('2026-11-06');
  expect(within(screen.getByRole('region', { name: 'Needs attention' })).getByText('Lapsed item')).toBeTruthy();
  expect(within(day).getByText('1 owed')).toBeTruthy(); expect(day.querySelector('li[data-ref]')).toBeNull();
  expect(within(day).getByText('Listed under Needs attention.')).toBeTruthy(); expect(within(day).queryByText('Nothing scheduled.')).toBeNull();
  expect(within(daySection('2026-11-07')).getByText('Nothing scheduled.')).toBeTruthy();
 });
 it('has no attention band when nothing needs it', async () => {
  await mount(); expect(screen.queryByRole('region', { name: 'Needs attention' })).toBeNull();
 });
 it('Mark done records a lapsed occurrence at its own instant, without reading the next one', async () => {
  const lapsed = row({ item_ref: 'EX-42', item_title: 'Lapsed item', schedule_id: 'schedule-6', state: 'lapsed', at: '2026-11-05T10:00:00Z', wall: '2026-11-05T05:00:00' });
  h.agenda.mockResolvedValue(response([row(), lapsed])); await mount();
  await fireEvent.click(screen.getByRole('button', { name: 'Mark done EX-42' }));
  await waitFor(() => expect(h.resolve).toHaveBeenCalledWith('work', 'EX-42', { occurrence_at: '2026-11-05T10:00:00Z', state: 'done' }));
  // The only commitment read is the Undo eligibility read, after the write: never a preflight for the next occurrence.
  await said('Occurrence marked done.', 'success'); expect(h.agenda).toHaveBeenCalledTimes(2);
  expect(h.view).toHaveBeenCalledExactlyOnceWith('work', 'EX-42');
  expect(h.view.mock.invocationCallOrder[0]).toBeGreaterThan(h.resolve.mock.invocationCallOrder[0]);
  h.resolve.mockRejectedValueOnce({ code: 'stale' }); await fireEvent.click(screen.getByRole('button', { name: 'Mark done EX-42' }));
  await said(staleCopy); await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(3));
 });
 it('shows a skeleton while loading, then one error card with one retry and a way back', async () => {
  const first = deferred<AgendaResponse>(); h.agenda.mockReturnValueOnce(first.promise); render(Agenda);
  await waitFor(() => expect(document.querySelector('.main[aria-busy="true"]')).toBeTruthy());
  expect(document.querySelectorAll('.skeleton')).toHaveLength(3); expect(stripDays()).toHaveLength(7); expect(sections()).toHaveLength(0);
  first.resolve(response()); await screen.findByText('First item'); expect(document.querySelector('.skeleton')).toBeNull();
  h.agenda.mockRejectedValue(new Error('offline')); await fireEvent.click(screen.getByRole('button', { name: 'Next week' }));
  await screen.findByText('Could not load this week');
  expect(screen.getAllByRole('button', { name: 'Try again' })).toHaveLength(1); expect(sections()).toHaveLength(0); expect(screen.queryByText(/Nothing scheduled/)).toBeNull();
  h.agenda.mockResolvedValue(response()); await fireEvent.click(screen.getByRole('button', { name: 'Back to this week' }));
  await screen.findByText('First item'); expect(screen.queryByText('Could not load this week')).toBeNull();
  expect(h.agenda.mock.lastCall?.[0]).toBe('2026-11-05T05:00:00.000Z');
 });
 it('offers no way back when the failed week is this week', async () => {
  h.agenda.mockRejectedValueOnce(new Error('offline')); render(Agenda); await screen.findByText('Could not load this week');
  expect(screen.queryByRole('button', { name: 'Back to this week' })).toBeNull();
  h.agenda.mockResolvedValue(response()); await fireEvent.click(screen.getByRole('button', { name: 'Try again' })); await screen.findByText('First item');
 });
 it('Load the rest asks from next_from and joins the two answers', async () => {
  h.agenda.mockResolvedValueOnce(response([row()], { truncated: true, window_complete: false, next_from: '2026-11-08T17:00:00Z', priority_list: [workRow()] }))
   .mockResolvedValueOnce(response([row(), row({ item_ref: 'EX-31', item_title: 'Later item', schedule_id: 's2', at: '2026-11-09T14:00:00Z', day: '2026-11-09', wall: '2026-11-09T09:00:00' })], { priority_list: [] }));
  await mount(); expect(screen.getByText('Showing entries up to Sun 8 November.')).toBeTruthy();
  expect(within(daySection('2026-11-07')).getByText('Nothing scheduled.')).toBeTruthy(); expect(within(daySection('2026-11-09')).queryByText('Nothing scheduled.')).toBeNull();
  await fireEvent.click(screen.getByRole('button', { name: 'Load the rest' }));
  await screen.findByText('Later item');
  expect(h.agenda.mock.calls[1]).toEqual(['2026-11-08T17:00:00Z', '2026-11-12T05:00:00.000Z', 'America/New_York', { kind: 'group', id: 'all' }, ['completed'], 'omit']);
  expect(screen.getAllByText('First item')).toHaveLength(2); expect(document.querySelectorAll('section[data-day] li[data-ref="EX-30"]')).toHaveLength(1);
  expect(screen.queryByText(/Showing entries up to/)).toBeNull(); expect(screen.queryByRole('button', { name: 'Load the rest' })).toBeNull();
  expect(within(screen.getByRole('region', { name: 'Outstanding' })).getByText('First item')).toBeTruthy();
 });
 it('Load the rest keeps the notice when the rest fails or the identity changed', async () => {
  h.agenda.mockResolvedValueOnce(response([row()], { truncated: true, next_from: '2026-11-08T17:00:00Z' })).mockRejectedValueOnce(new Error('offline'));
  await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Load the rest' }));
  await said('Could not load the rest. Try again.'); expect(screen.getByRole('button', { name: 'Load the rest' })).toBeEnabled(); expect(screen.getByText('First item')).toBeTruthy();
  const rest = deferred<AgendaResponse>(); h.agenda.mockReturnValueOnce(rest.promise); await fireEvent.click(screen.getByRole('button', { name: 'Load the rest' }));
  h.epoch++; rest.resolve(response([row({ item_ref: 'EX-31', item_title: 'Later item', schedule_id: 's2' })])); await settle();
  expect(screen.queryByText('Later item')).toBeNull();
 });
 it('offers no Load the rest when next_from is the end of the window', async () => {
  h.agenda.mockResolvedValue(response([row()], { truncated: true, next_from: '2026-11-12T05:00:00Z', unexpanded: [{ schedule_id: 's9', item_ref: 'EX-90', item_title: 'Dense', collection: 'tasks', reason: 'scan_limit' }] }));
  await mount();
  expect(screen.getByText('Too much to load at once. Choose a smaller range, a workspace, or a workspace group.')).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Load the rest' })).toBeNull(); expect(screen.queryByText(/Showing entries up to/)).toBeNull();
  expect(h.agenda).toHaveBeenCalledTimes(1);
  cleanup(); h.agenda.mockResolvedValue(response([row()], { next_from: '2026-11-12T00:00:00-05:00' }));
  await mount();
  expect(screen.getByText('Some schedules could not be shown.')).toBeTruthy(); expect(screen.queryByRole('button', { name: 'Load the rest' })).toBeNull();
 });
 it('a month read to its end marks no tail and hides nothing', async () => {
  localStorage.setItem('pad-agenda-mode:user-a', 'month');
  h.agenda.mockResolvedValue(response([row(), row({ item_ref: 'EX-31', item_title: 'Late item', schedule_id: 's2', at: '2026-11-30T14:00:00Z', day: '2026-11-30', wall: '2026-11-30T09:00:00' })], { next_from: '2026-12-01T05:00:00Z' }));
  render(Agenda); await screen.findByText('Late item');
  expect(screen.queryByRole('button', { name: 'Load the rest' })).toBeNull(); expect(screen.queryByText(/Showing entries up to/)).toBeNull();
 });
 it('in Day range the strip claims nothing about the days it did not load', async () => {
  await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Day' }));
  await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(2)); await screen.findAllByText('First item');
  expect(stripDay('2026-11-05')).toHaveAccessibleName('Thursday 5 November, Today, 1 entry, 1 owed'); expect(stripDay('2026-11-05').querySelectorAll('.pip')).toHaveLength(1);
  for (const day of stripDays().slice(1)) {
   expect(day).toHaveAccessibleName(/, not loaded$/); expect(day.getAttribute('aria-label')).not.toMatch(/entr/);
   expect(day.querySelectorAll('.pip')).toHaveLength(0); expect(day.querySelector('.n')?.textContent).toBe('');
  }
  expect(stripDay('2026-11-06')).toHaveAccessibleName('Friday 6 November, not loaded');
  h.agenda.mockResolvedValue(response([row({ at: '2026-11-07T14:00:00Z', day: '2026-11-07', wall: '2026-11-07T09:00:00' })]));
  await fireEvent.click(stripDay('2026-11-07'));
  await waitFor(() => expect(stripDay('2026-11-07')).toHaveAccessibleName('Saturday 7 November, 1 entry, 1 owed'));
  expect(stripDay('2026-11-05')).toHaveAccessibleName('Thursday 5 November, Today, not loaded'); expect(stripDay('2026-11-05').querySelectorAll('.pip')).toHaveLength(0);
 });
 it('in Week range the strip counts only the days before next_from', async () => {
  h.agenda.mockResolvedValue(response([row(), row({ item_ref: 'EX-31', item_title: 'Cut day item', schedule_id: 's2', at: '2026-11-08T14:00:00Z', day: '2026-11-08', wall: '2026-11-08T09:00:00' }),
   row({ type: 'date', item_ref: 'EX-32', item_title: 'Dated later', schedule_id: undefined, at: '2026-11-10T05:00:00Z', day: '2026-11-10' })], { truncated: true, next_from: '2026-11-08T17:00:00Z' }));
  await mount();
  expect(stripDay('2026-11-05')).toHaveAccessibleName('Thursday 5 November, Today, 1 entry, 1 owed');
  expect(stripDay('2026-11-07')).toHaveAccessibleName('Saturday 7 November, no entries');
  expect(stripDay('2026-11-08')).toHaveAccessibleName('Sunday 8 November, not fully loaded'); expect(stripDay('2026-11-08').querySelectorAll('.pip')).toHaveLength(1);
  for (const day of ['2026-11-09', '2026-11-10', '2026-11-11']) {
   expect(stripDay(day)).toHaveAccessibleName(/, not loaded$/); expect(stripDay(day).querySelectorAll('.pip')).toHaveLength(0); expect(stripDay(day).querySelector('.n')?.textContent).toBe('');
  }
 });
 it('rows from Load the rest stay after an action on one of them', async () => {
  const later = row({ item_ref: 'EX-31', item_title: 'Later item', schedule_id: 's2', at: '2026-11-09T14:00:00Z', day: '2026-11-09', wall: '2026-11-09T09:00:00' });
  const first = () => response([row()], { truncated: true, window_complete: false, next_from: '2026-11-08T17:00:00Z' });
  h.agenda.mockResolvedValueOnce(first()).mockResolvedValueOnce(response([later]));
  await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Load the rest' })); await screen.findByText('Later item');
  const second = deferred<AgendaResponse>(); h.agenda.mockResolvedValueOnce(first()).mockReturnValueOnce(second.promise);
  h.view.mockResolvedValueOnce({ item_ref: 'EX-31', next_occurrence: { at: later.at, wall: later.wall } });
  await fireEvent.click(screen.getByRole('button', { name: 'Done EX-31' }));
  await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(4));
  // Nothing is published between the two pages, so the second page never flickers out.
  await settle(); expect(screen.getByText('Later item')).toBeTruthy(); expect(screen.queryByText(/Showing entries up to/)).toBeNull();
  second.resolve(response([later])); await said('Occurrence marked done.', 'success');
  expect(h.agenda.mock.calls[3]).toEqual(['2026-11-08T17:00:00Z', '2026-11-12T05:00:00.000Z', 'America/New_York', { kind: 'group', id: 'all' }, ['completed'], 'omit']);
  expect(screen.getByText('Later item')).toBeTruthy(); expect(screen.getAllByText('First item').length).toBeGreaterThan(0);
  expect(screen.queryByText(/Showing entries up to/)).toBeNull(); expect(screen.queryByRole('button', { name: 'Load the rest' })).toBeNull();
  expect(document.querySelectorAll('section[data-day] li[data-ref="EX-30"]')).toHaveLength(1);
 });
 it('a refresh whose later page fails keeps the first page and offers the rest again, with no refresh error', async () => {
  const later = row({ item_ref: 'EX-31', item_title: 'Later item', schedule_id: 's2', at: '2026-11-09T14:00:00Z', day: '2026-11-09', wall: '2026-11-09T09:00:00' });
  const first = () => response([row()], { truncated: true, next_from: '2026-11-08T17:00:00Z' });
  h.agenda.mockResolvedValueOnce(first()).mockResolvedValueOnce(response([later]));
  await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Load the rest' })); await screen.findByText('Later item');
  h.agenda.mockResolvedValueOnce(first()).mockRejectedValueOnce(new Error('offline'));
  await fireEvent.click(screen.getByRole('button', { name: 'Done EX-30' })); await said('Occurrence marked done.', 'success');
  expect(h.agenda).toHaveBeenCalledTimes(4); expect(screen.getByText('First item')).toBeTruthy(); expect(screen.queryByText('Later item')).toBeNull();
  expect(screen.getByRole('button', { name: 'Load the rest' })).toBeEnabled(); expect(screen.queryByText('Saved. Could not refresh the view.')).toBeNull();
 });
 it('a new window forgets that the rest was asked for, and a refresh stops paging at ten pages', async () => {
  const first = () => response([row()], { truncated: true, next_from: '2026-11-08T17:00:00Z' });
  h.agenda.mockResolvedValueOnce(first()).mockResolvedValueOnce(response([]));
  await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Load the rest' })); await waitFor(() => expect(screen.queryByRole('button', { name: 'Load the rest' })).toBeNull());
  h.agenda.mockResolvedValue(response([row({ at: '2026-11-12T14:00:00Z', day: '2026-11-12', wall: '2026-11-12T09:00:00' })], { truncated: true, next_from: '2026-11-13T17:00:00Z' }));
  await fireEvent.click(screen.getByRole('button', { name: 'Next week' })); await screen.findByText('Showing entries up to Fri 13 November.');
  await settle(); expect(h.agenda).toHaveBeenCalledTimes(3);
  // Each answer names the same cursor, so only the bound ends the paging.
  await fireEvent.click(screen.getByRole('button', { name: 'Load the rest' })); await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(4));
  h.view.mockResolvedValueOnce({ item_ref: 'EX-30', next_occurrence: { at: '2026-11-12T14:00:00Z', wall: '2026-11-12T09:00:00' } });
  await fireEvent.click(screen.getByRole('button', { name: 'Done EX-30' })); await said('Occurrence marked done.', 'success');
  expect(h.agenda).toHaveBeenCalledTimes(4 + 1 + 10); expect(screen.getByRole('button', { name: 'Load the rest' })).toBeEnabled();
 });
 it('in Day range the strip pages a whole week when the day steps past it', async () => {
  await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Day' }));
  await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(2));
  for (let step = 1; step <= 8; step++) {
   await fireEvent.click(screen.getByRole('button', { name: 'Next day' }));
   await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(2 + step));
   expect(stripDays()[0].dataset.stripDay).toBe(step < 7 ? '2026-11-05' : '2026-11-12');
  }
  expect(stripDays().map(day => day.dataset.stripDay)).toEqual(['2026-11-12', '2026-11-13', '2026-11-14', '2026-11-15', '2026-11-16', '2026-11-17', '2026-11-18']);
  expect(stripDay('2026-11-13')).toHaveAttribute('aria-pressed', 'true');
  for (let step = 1; step <= 9; step++) await fireEvent.click(screen.getByRole('button', { name: 'Previous day' }));
  await waitFor(() => expect(stripDay('2026-11-04')).toHaveAttribute('aria-pressed', 'true'));
  expect(stripDays()[0].dataset.stripDay).toBe('2026-10-29'); expect(stripDays()[6].dataset.stripDay).toBe('2026-11-04');
 });
 it('a saved Day range holds its strip still from the first step', async () => {
  localStorage.setItem('pad-agenda-mode:user-a', 'day'); await mount();
  await fireEvent.click(screen.getByRole('button', { name: 'Next day' }));
  await waitFor(() => expect(stripDay('2026-11-06')).toHaveAttribute('aria-pressed', 'true'));
  expect(stripDays()[0].dataset.stripDay).toBe('2026-11-05');
 });
 it('an error the dialog showed is not repeated as a toast when the dialog closes', async () => {
  h.resolve.mockRejectedValue(new Error('offline')); await mount(); const d = await dialog('Snooze'); await fillTime(d);
  await fireEvent.click(within(d).getByRole('button', { name: 'Snooze' }));
  await within(d).findByText('Could not update this occurrence. Try again.');
  await fireEvent.click(within(d).getByRole('button', { name: 'Cancel' })); await settle();
  expect(screen.queryByRole('dialog')).toBeNull(); expect(h.toast.mock.calls.filter(call => call[1] === 'error')).toEqual([]);
  // The same failure with no dialog open still reaches the toast container.
  await fireEvent.click(screen.getByRole('button', { name: 'Done EX-30' })); await said('Could not update this occurrence. Try again.');
 });
 it('one clock moves a deadline pill from soon to passed on an open page, and stops with the page', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
  try {
   h.agenda.mockResolvedValue(response([row({ roles: { ...row().roles!, deadline: '2026-11-05T12:30:00Z', deadline_behavior: 'stays_owed' }, roles_origin: 'native' })]));
   await mount(); const pill = () => document.querySelector('li[data-ref="EX-30"] [data-kind="deadline"]');
   expect(pill()).toHaveAttribute('data-tone', 'soon'); expect(vi.getTimerCount()).toBe(1);
   vi.mocked(Date.now).mockReturnValue(Date.parse('2026-11-05T12:31:00Z')); vi.advanceTimersByTime(60_000); flushSync();
   expect(pill()).toHaveAttribute('data-tone', 'passed'); expect(pill()?.textContent).toContain('Deadline passed 1 min ago · still owed');
   expect(h.agenda).toHaveBeenCalledTimes(1);
   cleanup(); expect(vi.getTimerCount()).toBe(0);
  } finally { vi.useRealTimers(); }
 });
 it('names the week on a phone without the year', async () => {
  vi.spyOn(window, 'matchMedia').mockImplementation(query => ({ matches: query === '(max-width: 768px)', media: query, addEventListener: vi.fn(), removeEventListener: vi.fn() }) as unknown as MediaQueryList);
  await mount(); expect(screen.getByRole('heading', { name: '5–11 Nov' })).toBeTruthy();
 });
 it('names the day in short form on a phone and in full on a desktop', async () => {
  localStorage.setItem('pad-agenda-mode:user-a', 'day');
  await mount(); expect(screen.getByRole('heading', { name: 'November 5, 2026' })).toBeTruthy();
  cleanup();
  vi.spyOn(window, 'matchMedia').mockImplementation(query => ({ matches: query === '(max-width: 768px)', media: query, addEventListener: vi.fn(), removeEventListener: vi.fn() }) as unknown as MediaQueryList);
  await mount(); expect(screen.getByRole('heading', { name: 'Thu 5 Nov' })).toBeTruthy(); expect(screen.queryByRole('heading', { name: 'November 5, 2026' })).toBeNull();
 });
});

describe('target move failure and drag fences', () => {
 it.each([
  ['forbidden', 'You can no longer change this item.', true],
  ['permission_denied', 'You can no longer change this item.', true],
  ['link_edit_required', 'You can no longer change this item.', true],
  ['stale', 'This occurrence changed. Review the updated entry and try again.', true],
  ['deadline_approval_required', 'Server explanation', false],
  ['deadline_owner_required', 'Server explanation', false],
  ['schedule_linked', 'Server explanation', false],
  ['internal', 'Could not update this occurrence. Try again.', false]
 ])('handles %s without reissuing the move', async (code, copy, reload) => {
  h.move.mockRejectedValue({ code, message: 'Server explanation' }); await mount(); await drop(); await said(copy);
  expect(h.move).toHaveBeenCalledTimes(1); expect(h.preview).toHaveBeenCalledTimes(1);
  expect(h.agenda).toHaveBeenCalledTimes(reload ? 2 : 1);
 });
 it('keeps saved rows disabled when refresh fails and retries only the read', async () => {
  await mount(); h.agenda.mockRejectedValueOnce(new Error('offline')); await drop();
  await screen.findByText('Saved. Could not refresh the view.');
  expect(screen.getByRole('button', { name: 'Actions EX-30' })).toBeDisabled();
  h.agenda.mockResolvedValue(response()); await fireEvent.click(screen.getByRole('button', { name: 'Try again' })); await settle(); expect(h.move).toHaveBeenCalledTimes(1);
 });
 it('returns focus to the period heading when the moved card leaves the view', async () => {
  await mount(); h.agenda.mockResolvedValue(response([])); await drop();
  await waitFor(() => expect(h.toast.mock.calls.some(call => /^Occurrence moved to/.test(call[0]) && call[1] === 'success')).toBe(true));
  expect(document.activeElement).toBe(screen.getByRole('heading', { name: '5–11 November 2026' }));
 });
 it('compares the root source to roles.target as an instant, with different RFC3339 offsets', async () => {
  h.agenda.mockResolvedValue(response([row({ roles: { ...row().roles!, target: '2026-11-05T15:00:00Z' } })]));
  h.preview.mockResolvedValue(preview(undefined, { changes: [{ ...preview().changes[0], from: '2026-11-05T10:00:00-05:00' }] }));
  await mount(); await drop(); await waitFor(() => expect(h.move).toHaveBeenCalledTimes(1));
 });
 it('does not offer Bring to today on today and does not drag history or legacy hard deadlines', async () => {
  h.agenda.mockResolvedValue(response([row(), row({ item_ref: 'EX-31', item_title: 'Lapsed item', state: 'lapsed' }), row({ item_ref: 'EX-32', item_title: 'Legacy item', roles: { ...row().roles!, deadline: '2026-11-06T14:00:00Z' }, roles_origin: 'legacy_backfill' })]));
  await mount(); await menu(); expect(screen.queryByRole('menuitem', { name: 'Bring to today' })).toBeNull();
  expect(card('EX-31')).toBeNull(); expect(card('EX-32')).toBeNull();
 });
 it('keeps a pending preview from committing after identity changes', async () => {
  const p = deferred<CommitmentMoveResult>(); h.preview.mockReturnValue(p.promise); await mount(); await drop();
  h.epoch++; p.resolve(preview()); await settle(); expect(h.move).not.toHaveBeenCalled();
 });
 it('clears dragend and ignores late ghost previews; a new drag gets a fresh preview', async () => {
  const p = deferred<CommitmentMoveResult>(); h.preview.mockReturnValueOnce(p.promise); await mount(); const source = card(); await drag();
  await fireEvent.dragEnd(source); p.resolve(preview(undefined, { changes: [...preview().changes, { item_id: 'linked', role: 'target', to: '2026-11-07T14:00:00Z' }] }));
  await settle(); expect(screen.queryByText(/proposed/)).toBeNull(); expect(h.move).not.toHaveBeenCalled();
  await drop(); await waitFor(() => expect(h.move).toHaveBeenCalledTimes(1)); expect(h.preview).toHaveBeenCalledTimes(2);
 });
 it('a home_changed hint during a drag waits for the drag to end, not for the next drag to start', async () => {
  const live: Array<() => unknown> = [];
  vi.spyOn(homeLive, 'register').mockImplementation(cb => { live.push(cb); return () => {}; });
  await mount(); const loads = h.agenda.mock.calls.length; const source = card();
  await fireEvent.dragStart(source); for (const cb of live) void cb(); await settle();
  expect(h.agenda.mock.calls.length).toBe(loads);
  await fireEvent.dragStart(source); await settle();
  expect(h.agenda.mock.calls.length).toBe(loads);
  await fireEvent.dragEnd(source); await settle();
  expect(h.agenda.mock.calls.length).toBe(loads + 1);
  await fireEvent.dragStart(source); for (const cb of live) void cb(); await settle();
  await fireEvent.drop(daySection('2026-11-05')); await settle(); expect(h.move).not.toHaveBeenCalled();
  expect(h.agenda.mock.calls.length).toBe(loads + 2);
 });
});

describe('forecast actions', () => {
 const milestone={children:[],counted:0,total:0,waivers:0,result:null};
 it('opens an empty forecast from Day actions and quietly reloads after saving',async()=>{
  localStorage.setItem('pad-agenda-mode:user-a','day');
  h.view.mockResolvedValue({forecast:null,milestone,roles:{target:'2026-11-05'}});
  h.setForecast.mockResolvedValue({});
  await mount();await menu();await fireEvent.click(screen.getByRole('menuitem',{name:'Set forecast…'}));
  const d=await screen.findByRole('dialog',{name:'Forecast'});await waitFor(()=>expect(within(d).getByLabelText('New forecast date')).not.toBeDisabled());
  expect(d.querySelector('.subject')).toHaveTextContent('First item · First workspace EX-30');
  expect((within(d).getByLabelText('New forecast date') as HTMLInputElement).value).toBe('');
  await fireEvent.input(within(d).getByLabelText('New forecast date'),{target:{value:'2026-11-10'}});
  await fireEvent.click(within(d).getByRole('button',{name:'Save forecast'}));
  await waitFor(()=>expect(h.setForecast).toHaveBeenCalledWith('work','EX-30',{value:'2026-11-10'}));
  await waitFor(()=>expect(h.agenda).toHaveBeenCalledTimes(2));
  expect(screen.queryByText('Loading agenda…')).toBeNull();
 });
 it('opens Forecast from the priority list and clears the estimate',async()=>{
  h.agenda.mockResolvedValue(response([row()],{priority_list:[workRow({roles:{...row().roles!,target:row().at},forecast:{value:'2026-11-10',set_by:'u1',set_by_kind:'agent',set_at:'now',source:''}})]}));
  h.view.mockResolvedValue({forecast:{value:'2026-11-10',set_by:'u1',set_by_kind:'agent',set_at:'now',source:'',passed:false},milestone});
  h.clearForecast.mockResolvedValue({});
  render(Agenda);await fireEvent.click(await screen.findByRole('button',{name:'Actions for EX-30'}));await fireEvent.click(screen.getByRole('menuitem',{name:'Forecast…'}));
  const d=await screen.findByRole('dialog',{name:'Forecast'});await within(d).findByRole('button',{name:'Clear forecast'});
  await fireEvent.click(within(d).getByRole('button',{name:'Clear forecast'}));
  await waitFor(()=>expect(h.clearForecast).toHaveBeenCalledWith('work','EX-30'));
  await waitFor(()=>expect(h.agenda).toHaveBeenCalledTimes(2));
 });
});


describe('workspace groups and daily counts', () => {
 const choose = async (name: string) => { await fireEvent.click(filter()); await fireEvent.click(groupItem(name)); };
 const manage = async () => { await fireEvent.click(filter()); await fireEvent.click(screen.getByRole('menuitem', { name: 'Manage groups…' })); return screen.getByRole('dialog', { name: 'Workspace groups' }); };
 const listed = async () => { await fireEvent.click(filter()); const names = groupItems(); await fireEvent.click(filter()); return names; };
 it('lists groups in server order, selects and remembers a group', async () => {
  h.groups.mockResolvedValue({ groups: [...workspaceGroups, { id: 'group-2', name: 'Another', kind: 'named', workspace_ids: ['ws-1'] }] });
  await mount();
  expect(filter()).toHaveTextContent('All workspaces');
  expect(await listed()).toEqual(['All workspaces', 'My workspaces', 'Team', 'Another']);
  await choose('Team');
  await waitFor(() => expect(h.agenda.mock.calls.at(-1)?.[3]).toEqual({ kind: 'group', id: 'group-1' }));
  expect(filter()).toHaveTextContent('Team'); expect(screen.queryByRole('menu')).toBeNull();
  await fireEvent.click(filter()); expect(groupItem('Team')).toHaveAttribute('aria-checked', 'true'); expect(groupItem('All workspaces')).toHaveAttribute('aria-checked', 'false');
  expect(localStorage.getItem('pad-agenda-group:user-a')).toBe('group-1');
 });
 it.each(['group-1', 'deleted'])('restores a saved group or falls back to all: %s', async saved => {
  localStorage.setItem('pad-agenda-group:user-a', saved); await mount();
  expect(filter()).toHaveTextContent(saved === 'deleted' ? 'All workspaces' : 'Team');
  expect(h.agenda.mock.calls[0][3]).toEqual({ kind: 'group', id: saved === 'deleted' ? 'all' : saved });
  if (saved === 'deleted') {
   await choose('My workspaces'); expect(localStorage.getItem('pad-agenda-group:user-a')).toBe('mine');
  }
 });
 it('recovers from a saved named group deleted elsewhere without a load error', async () => {
  localStorage.setItem('pad-agenda-group:user-a', 'group-1');
  h.agenda.mockRejectedValueOnce({ code: 'not_found' }).mockResolvedValue(response());
  h.groups.mockResolvedValueOnce({ groups: workspaceGroups }).mockResolvedValue({ groups: workspaceGroups.slice(0, 2) });
  await mount();
  expect(h.agenda.mock.calls.map(call => call[3])).toEqual([{ kind: 'group', id: 'group-1' }, { kind: 'group', id: 'all' }]);
  expect(h.groups).toHaveBeenCalledTimes(2); expect(filter()).toHaveTextContent('All workspaces');
  expect(screen.queryByText(/Could not load/)).toBeNull();
 });
 it('loads the original agenda without a group when the groups list fails', async () => {
  h.groups.mockRejectedValue(new Error('Unavailable')); await mount();
  expect(screen.queryByRole('button', { name: /^Workspaces: / })).toBeNull();
  expect(h.agenda.mock.calls[0].slice(3)).toEqual([undefined, ['completed'], 'omit']); expect(screen.queryByRole('alert')).toBeNull(); expect(h.toast).not.toHaveBeenCalled();
 });
 it.each([{ ids: [] }, { ids: ['gone'] }])('renders an empty named group with no accessible workspaces: %j', async ({ ids }) => {
  h.groups.mockResolvedValue({ groups: [...workspaceGroups.slice(0, 2), { ...workspaceGroups[2], workspace_ids: ids }] });
  h.counts.mockResolvedValue({ from: '', to: '', tz: 'UTC', counts: [{ day: '2026-11-05', completed: 1, open: 2, burndown: 2 }] });
  h.agenda.mockResolvedValue(response([], {  }));
  render(Agenda); await screen.findByRole('button', { name: /^Workspaces: / }); await choose('Team');
  await screen.findByText('No workspaces in this group.');
  expect(screen.queryByText(/Could not load/)).toBeNull(); expect(document.querySelector('.layout')).toBeNull(); expect(stripDays()).toHaveLength(0);
  expect(screen.queryByRole('table', { name: 'Daily counts' })).toBeNull(); expect(document.querySelector('[data-stat]')).toBeNull();
  await fireEvent.click(screen.getByRole('button', { name: 'Add workspaces' }));
  const d = screen.getByRole('dialog', { name: 'Workspace groups' });
  expect(within(d).getByRole('textbox', { name: 'Name' })).toHaveValue('Team'); expect(within(d).getByRole('button', { name: 'Save group' })).toBeTruthy();
 });
 it('renders normal surfaces for a populated group with no entries', async () => {
  h.agenda.mockResolvedValue(response([])); render(Agenda);
  await screen.findByRole('button', { name: /^Workspaces: / }); await choose('Team');
  await waitFor(() => expect(h.agenda.mock.calls.at(-1)?.[3]).toEqual({ kind: 'group', id: 'group-1' }));
  expect(screen.queryByText('No workspaces in this group.')).toBeNull(); expect(document.querySelector('.layout')).toBeTruthy();
  expect(await screen.findByText('Nothing scheduled for 5–11 November 2026')).toBeTruthy(); expect(screen.getByText('No commitments or dated items in “Team” this week.')).toBeTruthy();
  await fireEvent.click(screen.getByRole('button', { name: 'Show all workspaces' })); await waitFor(() => expect(h.agenda.mock.calls.at(-1)?.[3]).toEqual({ kind: 'group', id: 'all' }));
  expect(screen.queryByRole('button', { name: 'Show all workspaces' })).toBeNull(); expect(screen.getByText('No commitments or dated items this week.')).toBeTruthy();
 });
 it('skips the empty-group check when workspaces fail to load', async () => {
  h.workspaces.mockRejectedValue(new Error('Unavailable')); await mount(); await choose('Team');
  expect(screen.queryByText('No workspaces in this group.')).toBeNull(); expect(document.querySelector('.layout')).toBeTruthy();
 });
 it('creates a trimmed group with a workspace and refreshes the picker', async () => {
  await mount(); const d = await manage();
  expect(within(d).queryByText('All')).toBeNull(); expect(within(d).queryByText('Mine')).toBeNull();
  await fireEvent.click(within(d).getByRole('button', { name: 'New group' }));
  await fireEvent.input(within(d).getByRole('textbox', { name: 'Name' }), { target: { value: '  New team  ' } });
  await fireEvent.click(within(d).getByRole('checkbox', { name: 'First workspace' }));
  h.groups.mockResolvedValue({ groups: [...workspaceGroups, { id: 'new', name: 'New team', kind: 'named', workspace_ids: ['ws-1'] }] });
  await fireEvent.click(within(d).getByRole('button', { name: 'Create group' }));
  await waitFor(() => expect(h.createGroup).toHaveBeenCalledWith({ name: 'New team', workspace_ids: ['ws-1'] }));
  await waitFor(() => expect(h.groups).toHaveBeenCalledTimes(2)); await settle();
  await fireEvent.click(within(d).getByRole('button', { name: 'Done' })); expect(await listed()).toContain('New team');
 });
 it('renames and edits workspaces, disambiguating duplicate workspace names', async () => {
  h.workspaces.mockResolvedValue([workspace, { ...workspace, id: 'ws-2', owner_username: 'bob' }]);
  await mount(); const d = await manage(); await fireEvent.click(within(d).getByRole('button', { name: 'Edit Team' }));
  await fireEvent.input(within(d).getByRole('textbox', { name: 'Name' }), { target: { value: ' Renamed ' } });
  await fireEvent.click(within(d).getByRole('checkbox', { name: 'alice/First workspace' }));
  await fireEvent.click(within(d).getByRole('checkbox', { name: 'bob/First workspace' }));
  await fireEvent.click(within(d).getByRole('button', { name: 'Save group' }));
  await waitFor(() => expect(h.updateGroup).toHaveBeenCalledWith('group-1', { name: 'Renamed', workspace_ids: ['ws-2'] }));
  expect(h.groups).toHaveBeenCalledTimes(2);
 });
 it('renames by name only when the workspace list failed, leaving membership untouched', async () => {
  h.workspaces.mockRejectedValue(new Error('Unavailable'));
  await mount(); const d = await manage(); await fireEvent.click(within(d).getByRole('button', { name: 'Edit Team' }));
  await fireEvent.input(within(d).getByRole('textbox', { name: 'Name' }), { target: { value: 'Renamed' } });
  await fireEvent.click(within(d).getByRole('button', { name: 'Save group' }));
  await waitFor(() => expect(h.updateGroup).toHaveBeenCalledWith('group-1', { name: 'Renamed' }));
 });
 it('requires confirmation to delete the selected group and reloads all', async () => {
  localStorage.setItem('pad-agenda-group:user-a', 'group-1'); await mount(); const d = await manage();
  await fireEvent.click(within(d).getByRole('button', { name: 'Delete Team' })); expect(h.removeGroup).not.toHaveBeenCalled();
  expect(confirmDialog.active).toMatchObject({ title: 'Delete Team?', confirmLabel: 'Delete group', danger: true });
  h.groups.mockResolvedValue({ groups: workspaceGroups.slice(0, 2) });
  confirmDialog.confirm();
  await waitFor(() => expect(h.removeGroup).toHaveBeenCalledWith('group-1'));
  await waitFor(() => expect(h.agenda.mock.calls.at(-1)?.[3]).toEqual({ kind: 'group', id: 'all' }));
  expect(filter()).toHaveTextContent('All workspaces'); expect(h.groups).toHaveBeenCalledTimes(2);
 });
 it.each([{ message: 'Name is already used.' }, {}])('shows save failures inside the open dialog: %j', async error => {
  h.createGroup.mockRejectedValue(error); await mount(); const d = await manage(); await fireEvent.click(within(d).getByRole('button', { name: 'New group' }));
  await fireEvent.input(within(d).getByRole('textbox', { name: 'Name' }), { target: { value: 'Team' } });
  await fireEvent.click(within(d).getByRole('button', { name: 'Create group' }));
  await within(d).findByText('message' in error ? error.message : 'Could not save the group. Try again.');
  expect(screen.getByRole('dialog', { name: 'Workspace groups' })).toBe(d);
 });
 it('rejects a whitespace-only group name', async () => {
  await mount(); const d = await manage(); await fireEvent.click(within(d).getByRole('button', { name: 'New group' }));
  await fireEvent.input(within(d).getByRole('textbox', { name: 'Name' }), { target: { value: '   ' } });
  await fireEvent.click(within(d).getByRole('button', { name: 'Create group' })); expect(h.createGroup).not.toHaveBeenCalled();
 });
 it('discards group and workspace results after the identity changes', async () => {
  const old = deferred<WorkspaceGroupsResponse>(); const oldWorkspaces = deferred<typeof workspace[]>();
  h.groups.mockReturnValueOnce(old.promise); h.workspaces.mockReturnValueOnce(oldWorkspaces.promise);
  render(Agenda); await waitFor(() => expect(h.groups).toHaveBeenCalledTimes(1));
  h.user = { id: 'user-b', timezone: 'UTC' }; h.epoch++; h.signal?.set('auth', 1);
  await screen.findByText('First item');
  old.resolve({ groups: [...workspaceGroups, { id: 'private', name: 'Private group', kind: 'named', workspace_ids: [] }] }); oldWorkspaces.resolve([]);
  await settle(); expect(await listed()).toEqual(['All workspaces', 'My workspaces', 'Team']);
  expect(localStorage.getItem('pad-agenda-group:user-b')).toBeNull();
 });
 it('loads the agenda without waiting for the workspace list', async () => {
  h.workspaces.mockReturnValue(new Promise(() => {}));
  await mount(); expect(filter()).toBeTruthy();
 });
 it('refetches workspaces with the groups, so members added elsewhere do not read as an empty group', async () => {
  await mount(); await choose('Team');
  h.workspaces.mockResolvedValue([workspace, { ...workspace, id: 'ws-new', name: 'Added elsewhere' }]);
  h.groups.mockResolvedValue({ groups: [...workspaceGroups.slice(0, 2), { ...workspaceGroups[2], workspace_ids: ['ws-new'] }] });
  const d = await manage(); await fireEvent.click(within(d).getByRole('button', { name: 'Edit Team' }));
  await fireEvent.click(within(d).getByRole('button', { name: 'Save group' }));
  await waitFor(() => expect(h.workspaces).toHaveBeenCalledTimes(2)); await settle();
  expect(screen.queryByText('No workspaces in this group.')).toBeNull();
 });
 it('discards a pending group write after identity changes', async () => {
  const write = deferred<object>(); h.createGroup.mockReturnValueOnce(write.promise);
  await mount(); const d = await manage(); await fireEvent.click(within(d).getByRole('button', { name: 'New group' }));
  await fireEvent.input(within(d).getByRole('textbox', { name: 'Name' }), { target: { value: 'Private' } });
  await fireEvent.click(within(d).getByRole('button', { name: 'Create group' }));
  h.user = { id: 'user-b', timezone: 'UTC' }; h.epoch++; h.signal?.set('auth', 1);
  await waitFor(() => expect(h.groups).toHaveBeenCalledTimes(2));
  write.resolve({}); await settle(); expect(h.groups).toHaveBeenCalledTimes(2);
  expect(screen.queryByRole('dialog', { name: 'Workspace groups' })).toBeNull();
 });
 it('shows the counts-unavailable sentence for a truncated window, with the list numbers kept', async () => {
  h.counts.mockResolvedValue({ from: '', to: '', tz: 'UTC', counts_truncated: true });
  h.agenda.mockResolvedValue(response([], { priority_list: [workRow()] })); render(Agenda);
  await screen.findByText('Counts unavailable for this window: too much activity to count.');
  expect(screen.queryByRole('table', { name: 'Daily counts' })).toBeNull();
  expect(document.querySelector('[data-stat="outstanding"] b')?.textContent).toBe('1'); expect(document.querySelector('[data-stat="completed"]')).toBeNull();
 });
 it.each([['week', 'This week'], ['day', 'This day'], ['month', 'This month']])('summarises the counts in %s mode', async (mode, title) => {
  localStorage.setItem('pad-agenda-mode:user-a', mode);
  h.counts.mockResolvedValue({ from: '', to: '', tz: 'UTC', counts: [{ day: '2026-11-05', completed: 1, open: 2, burndown: 2 }, { day: '2026-11-06', completed: 4, open: 2, burndown: 2 }] });
  h.agenda.mockResolvedValue(response([], {  })); render(Agenda);
  const summary = await screen.findByRole('region', { name: title });
  // Tomorrow has no bar and adds nothing to the completed figure.
  expect(summary.querySelectorAll('svg rect[data-day]')).toHaveLength(1); expect(summary.querySelector('[data-stat="completed"] b')?.textContent).toBe('1');
  expect(within(summary).getByRole('table', { name: 'Daily counts' }).querySelectorAll('tbody tr')).toHaveLength(2);
  expect(screen.queryByRole('img', { name: 'Daily counts' })).toBeNull();
 });
 it('does not reload the agenda when a group other than the selected one is renamed', async () => {
  await mount(); const calls = h.agenda.mock.calls.length;
  h.groups.mockResolvedValue({ groups: [...workspaceGroups.slice(0, 2), { ...workspaceGroups[2], name: 'Renamed' }] });
  const d = await manage(); await fireEvent.click(within(d).getByRole('button', { name: 'Edit Team' }));
  await fireEvent.input(within(d).getByRole('textbox', { name: 'Name' }), { target: { value: 'Renamed' } });
  await fireEvent.click(within(d).getByRole('button', { name: 'Save group' }));
  await waitFor(() => expect(h.groups).toHaveBeenCalledTimes(2)); await settle();
  expect(h.agenda.mock.calls.length).toBe(calls); expect(screen.getByText('First item')).toBeTruthy();
  await fireEvent.click(within(d).getByRole('button', { name: 'Done' })); expect(await listed()).toContain('Renamed');
 });
 it('reloads the agenda when the selected group changes its workspaces', async () => {
  await mount(); await choose('Team');
  await waitFor(() => expect(h.agenda.mock.calls.at(-1)?.[3]).toEqual({ kind: 'group', id: 'group-1' })); const calls = h.agenda.mock.calls.length;
  h.workspaces.mockResolvedValue([workspace, { ...workspace, id: 'ws-2', name: 'Second' }]);
  h.groups.mockResolvedValue({ groups: [...workspaceGroups.slice(0, 2), { ...workspaceGroups[2], workspace_ids: ['ws-1', 'ws-2'] }] });
  const d = await manage(); await fireEvent.click(within(d).getByRole('button', { name: 'Edit Team' }));
  await fireEvent.click(within(d).getByRole('button', { name: 'Save group' }));
  await waitFor(() => expect(h.agenda.mock.calls.length).toBe(calls + 1));
 });
});


describe('agenda Month page', () => {
 beforeEach(() => localStorage.setItem('pad-agenda-mode:user-a', 'month'));
 const dateButton = (day: string) => document.querySelector(`button.date[data-day="${day}"]`) as HTMLButtonElement;
 const cellOf = (day: string) => dateButton(day).closest<HTMLElement>('[role="gridcell"]')!;
 const phone = () => vi.spyOn(window, 'matchMedia').mockImplementation(query => ({ matches: query === '(max-width: 768px)', media: query, addEventListener: vi.fn(), removeEventListener: vi.fn() }) as unknown as MediaQueryList);
 // Server order: three outstanding, one outstanding whose target passed (named by the priority list), one lapsed.
 const crowded = () => response([
  // The first is all-day: all-day entries lead a day, but never ahead of what needs attention.
  ...[0, 1, 2].map(i => row({ item_ref: `EX-${30 + i}`, schedule_id: `s${i}`, item_title: `Plain ${i}`, all_day: i === 0 })),
  row({ item_ref: 'EX-40', schedule_id: 's-late', item_title: 'Late target' }),
  row({ item_ref: 'EX-41', schedule_id: 's-lapsed', item_title: 'Lapsed one', state: 'lapsed', at: '2026-11-05T15:00:00Z', occurrence_key: 'k1' })
 ], { priority_list: [workRow({ item_ref: 'EX-40', schedule_id: 's-late', item_title: 'Late target', reason: 'target_passed' })] });
 it('puts attention entries ahead of the three-entry cut, in red, with the day count and what is owed', async () => {
  h.agenda.mockResolvedValue(crowded()); render(Agenda); await screen.findByRole('grid');
  const cell = cellOf('2026-11-05'); const lines = within(cell).getAllByRole('link');
  expect(lines.map(line => line.querySelector('.t')?.textContent)).toEqual(['Late target', 'Lapsed one', 'Plain 0']);
  expect(lines.map(line => line.classList.contains('attention'))).toEqual([true, true, false]);
  expect(lines[1]).toHaveAttribute('title', 'Lapsed one · 10:00 · Lapsed · First workspace');
  expect(within(cell).getByRole('button', { name: '+2 more' })).toBeTruthy();
  expect(cell.querySelector('.count')).toHaveTextContent('5 · 5 owed');
  expect(within(cell).queryByText('Today')).toBeNull(); expect(dateButton('2026-11-05').getAttribute('aria-label')).toMatch(/, Today, 5 entries, 2 need attention$/);
  expect(within(cell).getByText('2 need attention')).toBeTruthy();
  expect(cellOf('2026-11-06').querySelector('.count')).toBeNull();
 });
 it('lists attention entries first in day detail, under a title and summary for the day', async () => {
  h.agenda.mockResolvedValue(crowded()); render(Agenda); await screen.findByRole('grid'); await fireEvent.click(dateButton('2026-11-05'));
  const detail = screen.getByRole('dialog', { name: 'Thursday, 5 November 2026, Today' });
  expect(detail.querySelector('.subject')).toHaveTextContent('5 entries · 5 owed');
  expect([...detail.querySelectorAll('[data-ref]')].map(el => el.getAttribute('data-ref'))).toEqual(['EX-40', 'EX-41', 'EX-30', 'EX-31', 'EX-32']);
  expect(detail.textContent).not.toContain('Time zone');
 });
 it('on a phone lists every entry of a day as a row with its actions, attention first, and folds empty days', async () => {
  phone(); h.agenda.mockResolvedValue(crowded()); render(Agenda);
  const list = await screen.findByRole('list', { name: 'November 2026' });
  expect([...list.children].map(item => item.querySelector('button.day-header')?.getAttribute('data-day') ?? item.textContent?.trim())).toEqual(['Sun 1 – Wed 4 · nothing scheduled', '2026-11-05', 'Fri 6 – Mon 30 · nothing scheduled']);
  expect([...list.querySelectorAll('[data-ref]')].map(el => el.getAttribute('data-ref'))).toEqual(['EX-40', 'EX-41', 'EX-30', 'EX-31', 'EX-32']);
  expect(within(list).queryByRole('button', { name: /more$/ })).toBeNull();
  expect(within(list).getAllByRole('button', { name: /^Done EX-/ })).toHaveLength(4); expect(within(list).getByRole('button', { name: 'Mark done EX-41' })).toBeTruthy();
  await fireEvent.click(within(list).getByRole('button', { name: 'Done EX-30' }));
  await waitFor(() => expect(h.resolve).toHaveBeenCalledWith('work', 'EX-30', { occurrence_at: frozenAt, state: 'done' }));
  expect(screen.queryByRole('dialog')).toBeNull();
 });
 it('selects Month with aria-pressed and requests the local month through the DST fold', async () => {
  localStorage.setItem('pad-agenda-mode:user-a', 'week'); await mount();
  expect(screen.getByRole('button', { name: 'Month' })).toHaveAttribute('aria-pressed', 'false');
  await fireEvent.click(screen.getByRole('button', { name: 'Month' }));
  await waitFor(() => expect(h.agenda).toHaveBeenLastCalledWith('2026-11-01T04:00:00.000Z', '2026-12-01T05:00:00.000Z', 'America/New_York', { kind: 'group', id: 'all' }, ['completed'], 'omit'));
  expect(screen.getByRole('button', { name: 'Month' })).toHaveAttribute('aria-pressed', 'true');
  expect(localStorage.getItem('pad-agenda-mode:user-a')).toBe('month');
 });
 it('restores saved Month and renders workspace previews with their own routes and three-entry limit', async () => {
  h.agenda.mockResolvedValue(response(Array.from({ length: 4 }, (_, i) => row({ item_ref: `EX-${30+i}`, schedule_id: `s${i}`, item_title: `Month item ${i}` }))));
  render(Agenda); const grid = await screen.findByRole('grid', { name: 'November 2026' });
  expect(screen.getByRole('button', { name: 'Month' })).toHaveAttribute('aria-pressed', 'true');
  expect(h.agenda).toHaveBeenLastCalledWith('2026-11-01T04:00:00.000Z', '2026-12-01T05:00:00.000Z', 'America/New_York', { kind: 'group', id: 'all' }, ['completed'], 'omit');
  const cell = cellOf('2026-11-05');
  expect(within(grid).getByRole('link', { name: /Month item 0/ })).toHaveAttribute('href', '/alice/work/tasks/EX-30');
  expect(cell.querySelector('.count')).toHaveTextContent('4 · 4 owed');
  expect(within(cell).getAllByRole('link')).toHaveLength(3);
  expect(screen.queryByText('Month item 3')).toBeNull();
  expect(document.querySelector('[draggable="true"]')).toBeNull();
  expect(screen.getAllByRole('status')).toHaveLength(1);
  await fireEvent.click(within(cell).getByRole('button', { name: '+1 more' }));
  expect(within(screen.getByRole('dialog')).getAllByRole('button', { name: /^Done / })).toHaveLength(4);
 });
 it('opens a day and resolves Done in place with the existing commitment identity and announcement', async () => {
  await mount(); await fireEvent.click(dateButton('2026-11-05'));
  const detail = screen.getByRole('dialog');
  h.agenda.mockResolvedValue(response([row({ state: 'done' })]));
  await fireEvent.click(within(detail).getByRole('button', { name: 'Done EX-30' }));
  await waitFor(() => expect(h.resolve).toHaveBeenCalledWith('work', 'EX-30', { occurrence_at: frozenAt, state: 'done' }));
  await said('Occurrence marked done.', 'success');
  expect(screen.getByRole('dialog')).toBe(detail);
  expect(within(detail).queryByRole('button', { name: 'Done EX-30' })).toBeNull();
  expect(within(detail).getByRole('img', { name: 'Done' })).toBeTruthy();
 });
 it('shows a failed Done inside day detail, not behind it', async () => {
  await mount(); await fireEvent.click(dateButton('2026-11-05'));
  const detail = screen.getByRole('dialog');
  h.resolve.mockRejectedValueOnce(new Error('boom'));
  await fireEvent.click(within(detail).getByRole('button', { name: 'Done EX-30' }));
  expect(await within(detail).findByRole('alert')).toHaveTextContent('Could not update this occurrence. Try again.');
  expect(screen.getAllByRole('alert')).toHaveLength(1);
 });
 it('names the day once in day detail', async () => {
  await mount(); await fireEvent.click(dateButton('2026-11-05'));
  expect(within(screen.getByRole('dialog')).getAllByRole('heading', { level: 2 })).toHaveLength(1);
 });
 it.each(['Snooze…', 'Move target…', 'Set forecast…'])('closes day detail before opening %s', async name => {
  await mount(); await fireEvent.click(dateButton('2026-11-05'));
  const detail = screen.getByRole('dialog');
  await fireEvent.click(within(detail).getByRole('button', { name: 'Actions EX-30' }));
  await fireEvent.click(screen.getByRole('menuitem', { name }));
  await waitFor(() => expect(screen.getAllByRole('dialog')).toHaveLength(1));
  expect(screen.getByRole('dialog')).not.toBe(detail);
 });
 it('keeps Skip pending and saved state in day detail until the quiet refresh lands', async () => {
  await mount(); await fireEvent.click(dateButton('2026-11-05'));
  const detail = screen.getByRole('dialog'); const refresh = deferred<AgendaResponse>();
  h.agenda.mockReturnValueOnce(refresh.promise);
  await fireEvent.click(within(detail).getByRole('button', { name: 'Actions EX-30' }));
  await fireEvent.click(screen.getByRole('menuitem', { name: 'Skip' }));
  await waitFor(() => expect(h.resolve).toHaveBeenCalledWith('work', 'EX-30', { occurrence_at: frozenAt, state: 'skip' }));
  await screen.findByText('Updating agenda…');
  expect(within(detail).getByRole('button', { name: 'Done EX-30' })).toBeDisabled();
  refresh.resolve(response([row({ state: 'skipped' })]));
  await said('Occurrence skipped.', 'success'); expect(screen.getByRole('dialog')).toBe(detail);
  expect(within(detail).getByText('Skipped')).toBeTruthy();
 });
 it('refocuses a keyboard month destination after data lands and cancels focus after a failed load', async () => {
  await mount(); const next = deferred<AgendaResponse>(); h.agenda.mockReturnValueOnce(next.promise);
  const last = dateButton('2026-11-30'); last.focus(); await fireEvent.keyDown(last, { key: 'PageDown' });
  await screen.findByText('Loading agenda…'); next.resolve(response([]));
  await waitFor(() => expect(document.activeElement).toBe(dateButton('2026-12-30')));
  h.agenda.mockRejectedValueOnce(new Error('offline'));
  await fireEvent.keyDown(document.activeElement!, { key: 'PageDown' }); await screen.findByText('Could not load this month');
  const outside = document.createElement('input'); document.body.appendChild(outside); outside.focus();
  h.agenda.mockResolvedValue(response([])); await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
  await screen.findByRole('grid', { name: 'January 2027' }); await settle(); expect(document.activeElement).toBe(outside); outside.remove();
 });
 it('keeps the focused date when switching between desktop and phone', async () => {
  let change: ((event: MediaQueryListEvent) => void) | undefined;
  vi.spyOn(window, 'matchMedia').mockImplementation(query => ({ matches: false, media: query,
   addEventListener: (_name: string, callback: (event: MediaQueryListEvent) => void) => { if (query === '(max-width: 768px)') change = callback; },
   removeEventListener: vi.fn() }) as unknown as MediaQueryList);
  await mount(); dateButton('2026-11-05').focus();
  change!({ matches: true } as MediaQueryListEvent);
  await waitFor(() => expect(document.activeElement).toBe(document.querySelector('button.day-header[data-day="2026-11-05"]')));
  expect(screen.queryByRole('grid')).toBeNull();
  change!({ matches: false } as MediaQueryListEvent);
  await waitFor(() => expect(document.activeElement).toBe(dateButton('2026-11-05')));
  expect(h.agenda).toHaveBeenCalledTimes(1);
 });
 it('moves one month at a time and clamps March 31 to February 28 while keeping the selected day across modes', async () => {
  vi.mocked(Date.now).mockReturnValue(Date.parse('2026-03-31T12:00:00Z'));
  h.agenda.mockResolvedValue(response([row({ day: '2026-03-31' })]));
  await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Previous month' }));
  await waitFor(() => expect(h.agenda).toHaveBeenLastCalledWith('2026-02-01T05:00:00.000Z', '2026-03-01T05:00:00.000Z', 'America/New_York', { kind: 'group', id: 'all' }, ['completed'], 'omit'));
  expect(dateButton('2026-02-28')).toHaveAttribute('tabindex', '0');
  await fireEvent.click(screen.getByRole('button', { name: 'Day' }));
  await waitFor(() => expect(h.agenda).toHaveBeenLastCalledWith('2026-02-28T05:00:00.000Z', '2026-03-01T05:00:00.000Z', 'America/New_York', { kind: 'group', id: 'all' }, ['completed'], 'omit'));
  await fireEvent.click(screen.getByRole('button', { name: 'Month' }));
  await fireEvent.click(screen.getByRole('button', { name: 'Next month' }));
  await waitFor(() => expect(h.agenda).toHaveBeenLastCalledWith('2026-03-01T05:00:00.000Z', '2026-04-01T04:00:00.000Z', 'America/New_York', { kind: 'group', id: 'all' }, ['completed'], 'omit'));
  expect(dateButton('2026-03-28')).toHaveAttribute('tabindex', '0');
  await fireEvent.click(screen.getByRole('button', { name: 'Today' }));
  expect(dateButton('2026-03-31')).toHaveAttribute('tabindex', '0');
 });
 it('marks an incomplete tail and hides previews after next_from without claiming an empty month', async () => {
  h.agenda.mockResolvedValue(response([row({ day: '2026-11-16', item_title: 'Unexamined tail' })], { truncated: true, next_from: '2026-11-15T17:00:00Z' }));
  render(Agenda); await screen.findByText('Showing entries up to Sun 15 November.');
  expect(within(cellOf('2026-11-14')).queryByText('Not fully loaded')).toBeNull();
  for (const day of ['2026-11-15', '2026-11-16', '2026-11-30']) {
   expect(within(cellOf(day)).getByText('Not fully loaded')).toBeTruthy();
   expect(dateButton(day).getAttribute('aria-label')).toMatch(/, Incomplete$/);
  }
  expect(screen.queryByText('Unexamined tail')).toBeNull(); expect(screen.queryByText('No entries this month.')).toBeNull();
  await fireEvent.click(dateButton('2026-11-16')); expect(within(screen.getByRole('dialog')).getByText('Not fully loaded')).toBeTruthy();
  expect(within(screen.getByRole('dialog')).queryByText('No entries on this day.')).toBeNull();
 });
 it('shows the complete empty month and complete empty day detail', async () => {
  h.agenda.mockResolvedValue(response([])); render(Agenda); await screen.findByText('No entries this month.');
  await fireEvent.click(dateButton('2026-11-05'));
  expect(within(screen.getByRole('dialog')).getByText('No entries on this day.')).toBeTruthy();
 });
 it('offers to reveal hidden completed entries in Month', async () => {
  h.agenda.mockResolvedValue(response([row({ type: 'completed' }), row({ type: 'completed', item_ref: 'EX-31' })]));
  render(Agenda); await screen.findByRole('grid'); await toggleCompleted();
  expect(screen.getByText('Completed work is hidden.')).toBeTruthy();
  expect(screen.queryByText('No entries this month.')).toBeNull();
  // Shown again, they are still not lines in the cell: the day detail folds them into its last line.
  await fireEvent.click(screen.getByRole('button', { name: 'Show it' })); expect(screen.queryByText('First item')).toBeNull();
  await fireEvent.click(dateButton('2026-11-05'));
  await fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: '2 completed' }));
  expect(within(screen.getByRole('dialog')).getAllByText('First item')).toHaveLength(2);
 });
 it('shows the summary below the grid, named for the month, and no outstanding list', async () => {
  h.counts.mockResolvedValue({ from: '', to: '', tz: 'UTC', counts: [{ day: '2026-11-05', completed: 1, open: 2, burndown: 2 }] });
  h.agenda.mockResolvedValue(response([row()], { priority_list: [workRow()] })); await mount();
  const summary = screen.getByRole('region', { name: 'This month' });
  expect(screen.getByRole('grid').compareDocumentPosition(summary) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  expect(summary.closest('aside')).toBeNull(); expect(summary.querySelector('[data-stat="outstanding"] b')?.textContent).toBe('1');
  expect(screen.queryByRole('region', { name: 'Outstanding' })).toBeNull();
 });
 // Completed entries of one day, as the agenda returns them with the option on.
 const made = (count: number, day = '2026-11-05') => Array.from({ length: count }, (_, i) => row({ type: 'completed', item_ref: `EV-${i}`, item_title: `Made ${i}`, schedule_id: undefined, state: undefined, day, at: `${day}T15:00:00Z` }));
 const three = () => [0, 1, 2].map(i => row({ item_ref: `EX-${30 + i}`, schedule_id: `s${i}`, item_title: `Plain ${i}` }));
 it('counts and lists commitments only in a cell, and folds completed entries into a disclosure in day detail', async () => {
  h.agenda.mockResolvedValue(response([...three(), ...made(20)])); render(Agenda); await screen.findByRole('grid');
  const cell = cellOf('2026-11-05');
  expect(cell.querySelector('.count')).toHaveTextContent(/^3 · 3 owed$/);
  expect(within(cell).getAllByRole('link').map(line => line.querySelector('.t')?.textContent)).toEqual(['Plain 0', 'Plain 1', 'Plain 2']);
  expect(within(cell).queryByRole('button', { name: /more$/ })).toBeNull();
  expect(dateButton('2026-11-05').getAttribute('aria-label')).toMatch(/, Today, 3 entries$/);
  await fireEvent.click(dateButton('2026-11-05'));
  const detail = screen.getByRole('dialog', { name: 'Thursday, 5 November 2026, Today' });
  expect(detail.querySelector('.subject')).toHaveTextContent(/^3 entries · 3 owed$/);
  expect([...detail.querySelectorAll('[data-ref]')].map(el => el.getAttribute('data-ref'))).toEqual(['EX-30', 'EX-31', 'EX-32']);
  const toggle = within(detail).getByRole('button', { name: '20 completed' });
  expect(toggle).toHaveAttribute('aria-expanded', 'false');
  await fireEvent.click(toggle);
  expect(toggle).toHaveAttribute('aria-expanded', 'true');
  expect(detail.querySelectorAll('[data-ref^="EV-"]')).toHaveLength(20);
  expect(detail.querySelector('.subject')).toHaveTextContent(/^3 entries · 3 owed$/);
 });
 it('leaves a day with only completed entries empty in the grid, with them in its day detail', async () => {
  h.agenda.mockResolvedValue(response([row(), ...made(2, '2026-11-09')])); render(Agenda); await screen.findByRole('grid');
  const cell = cellOf('2026-11-09');
  expect(cell.querySelector('.count')).toBeNull(); expect(within(cell).queryAllByRole('link')).toHaveLength(0);
  expect(dateButton('2026-11-09').getAttribute('aria-label')).toMatch(/2026, 0 entries$/);
  await fireEvent.click(dateButton('2026-11-09'));
  const detail = screen.getByRole('dialog', { name: 'Monday, 9 November 2026' });
  expect(detail.querySelector('.subject')).toBeNull(); expect(within(detail).queryByText('No entries on this day.')).toBeNull();
  expect(within(detail).getByRole('button', { name: '2 completed' })).toHaveAttribute('aria-expanded', 'false');
 });
 it('on a phone keeps the header of a day with only completed entries while they are shown, and folds it once they are hidden', async () => {
  phone(); h.agenda.mockResolvedValue(response([...three(), ...made(20), ...made(2, '2026-11-09')])); render(Agenda);
  const list = await screen.findByRole('list', { name: 'November 2026' });
  const headers = () => [...list.querySelectorAll('button.day-header')].map(button => button.getAttribute('data-day'));
  expect(headers()).toEqual(['2026-11-05', '2026-11-09']);
  const quiet = list.querySelector('button.day-header[data-day="2026-11-09"]')!.closest('li')!;
  expect(quiet.querySelectorAll('[data-ref]')).toHaveLength(0);
  const toggle = within(quiet).getByRole('button', { name: '2 completed' });
  expect(toggle).toHaveAttribute('aria-expanded', 'false');
  await fireEvent.click(toggle); expect(quiet.querySelectorAll('[data-ref^="EV-"]')).toHaveLength(2);
  const today = list.querySelector('button.day-header[data-day="2026-11-05"]')!.closest('li')!;
  expect([...today.querySelectorAll('[data-ref]')].map(el => el.getAttribute('data-ref'))).toEqual(['EX-30', 'EX-31', 'EX-32']);
  expect(within(today).getByRole('button', { name: '20 completed' })).toHaveAttribute('aria-expanded', 'false');
  await toggleCompleted();
  await waitFor(() => expect(headers()).toEqual(['2026-11-05']));
  expect(within(list).queryByRole('button', { name: /completed/ })).toBeNull();
 });
 it('heads a phone day as the week does: the day without its year, a Today badge and what is owed', async () => {
  phone(); h.agenda.mockResolvedValue(response([row(), row({ item_ref: 'EX-31', schedule_id: 's2', state: 'done' }), row({ item_ref: 'EX-50', schedule_id: 's3', day: '2026-11-09', at: '2026-11-09T14:00:00Z' })])); render(Agenda);
  const list = await screen.findByRole('list', { name: 'November 2026' });
  const today = list.querySelector('button.day-header[data-day="2026-11-05"]')!;
  expect(today.textContent?.replace(/\s+/g, ' ').trim()).toBe('Thursday 5 November Today 1 owed · 1 done');
  expect(today.querySelector('.badge')).toHaveTextContent('Today');
  expect(list.querySelector('button.day-header[data-day="2026-11-09"]')!.textContent?.replace(/\s+/g, ' ').trim()).toBe('Monday 9 November 1 owed');
  expect(list.textContent).not.toMatch(/\d entr/);
 });
 it('says "1 entry" for a day with one entry, in the cell label and the day detail', async () => {
  await mount();
  expect(dateButton('2026-11-05').getAttribute('aria-label')).toMatch(/, Today, 1 entry$/);
  await fireEvent.click(dateButton('2026-11-05'));
  expect(screen.getByRole('dialog').querySelector('.subject')).toHaveTextContent(/^1 entry · 1 owed$/);
 });
 it('uses the phone day list and its summaries instead of the desktop grid', async () => {
  phone();
  h.agenda.mockResolvedValue(response([row()], { unavailable: [{ item_ref: 'EX-99', code: 'internal' }] }));
  await mount(); expect(screen.queryByRole('grid')).toBeNull();
  const list = screen.getByRole('list', { name: 'November 2026' }); expect(list.children).toHaveLength(30);
  const header = within(list).getByRole('button', { name: /^Thursday 5 November\s*Today.*Not fully loaded/ });
  await fireEvent.click(header); expect(within(screen.getByRole('dialog')).getByRole('button', { name: 'Done EX-30' })).toBeTruthy();
 });
});

describe('created entries stay off the agenda; Show completed is its own toggle (TASK-4512)', () => {
 const phone = () => vi.spyOn(window, 'matchMedia').mockImplementation(query => ({ matches: query === '(max-width: 768px)', media: query, addEventListener: vi.fn(), removeEventListener: vi.fn() }) as unknown as MediaQueryList);
 const event = (type: 'created' | 'completed', ref: string, title: string, day = '2026-11-05') => row({ type, item_ref: ref, item_title: title, schedule_id: undefined, state: undefined, roles: undefined, day, at: `${day}T15:00:00Z` });
 // One commitment, two completed and two created on its day, and a day whose only entry is a created one.
 const mixed = () => response([row(), event('completed', 'EV-1', 'Closed one'), event('completed', 'EV-2', 'Closed two'), event('created', 'EV-3', 'Made one'), event('created', 'EV-4', 'Made two'), event('created', 'EV-5', 'Made alone', '2026-11-07')]);
 const noCreated = () => { for (const title of ['Made one', 'Made two', 'Made alone']) expect(screen.queryByText(title)).toBeNull(); expect(document.body.textContent).not.toMatch(/created/i); };

 it.each(['week', 'day'])('%s: never draws a created entry, in the rows, the disclosure, the strip or its counts', async mode => {
  localStorage.setItem('pad-agenda-mode:user-a', mode); h.agenda.mockResolvedValue(mixed()); await mount();
  const toggle = screen.getByRole('button', { name: '2 completed' });
  expect(toggle).toHaveAttribute('aria-expanded', 'false'); // The chevron follows the words: "2 completed ›".
  expect(toggle.textContent?.trim()).toBe('2 completed'); expect(toggle.lastElementChild?.tagName.toLowerCase()).toBe('svg');
  await fireEvent.click(toggle); expect(toggle).toHaveAttribute('aria-expanded', 'true');
  expect(screen.getByText('Closed one')).toBeTruthy(); expect(screen.getByText('Closed two')).toBeTruthy(); noCreated();
  expect(stripDay('2026-11-05')).toHaveAccessibleName(/Thursday 5 November, Today, 1 entry, 1 owed/);
  // Day range loads one day; in Week the day whose only entry is a created one reads as empty.
  if (mode === 'week') {
   expect(stripDay('2026-11-07')).toHaveAccessibleName(/Saturday 7 November, no entries/); expect(stripDay('2026-11-07').querySelectorAll('.pip')).toHaveLength(0);
   expect(within(daySection('2026-11-07')).getByText('Nothing scheduled.')).toBeTruthy();
  }
 });
 it('month: never draws a created entry in a cell, the day dialog or the empty days', async () => {
  localStorage.setItem('pad-agenda-mode:user-a', 'month'); h.agenda.mockResolvedValue(mixed()); render(Agenda); await screen.findByRole('grid');
  noCreated();
  await fireEvent.click(document.querySelector('button.date[data-day="2026-11-05"]') as HTMLButtonElement);
  const detail = screen.getByRole('dialog');
  const toggle = within(detail).getByRole('button', { name: '2 completed' }); await fireEvent.click(toggle);
  expect([...detail.querySelectorAll('[data-ref]')].map(el => el.getAttribute('data-ref'))).toEqual(['EX-30', 'EV-1', 'EV-2']); noCreated();
  await fireEvent.click(within(detail).getByRole('button', { name: 'Close' }));
  await fireEvent.click(document.querySelector('button.date[data-day="2026-11-07"]') as HTMLButtonElement);
  expect(within(screen.getByRole('dialog')).getByText('No entries on this day.')).toBeTruthy();
 });
 it('phone month list: no created entry, and a day with only created ones folds as empty', async () => {
  localStorage.setItem('pad-agenda-mode:user-a', 'month'); phone(); h.agenda.mockResolvedValue(mixed()); render(Agenda);
  const list = await screen.findByRole('list', { name: 'November 2026' });
  expect([...list.querySelectorAll('button.day-header')].map(button => button.getAttribute('data-day'))).toEqual(['2026-11-05']);
  await fireEvent.click(within(list).getByRole('button', { name: '2 completed' }));
  expect([...list.querySelectorAll('[data-ref]')].map(el => el.getAttribute('data-ref'))).toEqual(['EX-30', 'EV-1', 'EV-2']); noCreated();
 });
 it('Show completed defaults on, toggles off and persists under its own key, and ignores the old combined key', async () => {
  localStorage.setItem('pad-agenda-show-events:user-a', '0');
  h.agenda.mockResolvedValue(mixed()); await mount();
  expect((await completedOption()).getAttribute('aria-checked')).toBe('true');
  expect(screen.queryByRole('menuitemradio', { name: 'Show created and completed' })).toBeNull();
  await fireEvent.click(screen.getByRole('button', { name: 'View options' }));
  expect(screen.getByRole('button', { name: '2 completed' })).toBeTruthy();
  await toggleCompleted();
  expect(screen.queryByRole('button', { name: /completed/ })).toBeNull(); expect(screen.getByText('First item')).toBeTruthy();
  expect(localStorage.getItem('pad-agenda-completed:user-a')).toBe('0'); expect(localStorage.getItem('pad-agenda-show-events:user-a')).toBe('0');
  cleanup(); await mount(); expect(screen.queryByRole('button', { name: /completed/ })).toBeNull();
  await toggleCompleted(); expect(localStorage.getItem('pad-agenda-completed:user-a')).toBe('1');
  expect(screen.getByRole('button', { name: '2 completed' })).toBeTruthy();
 });
 it.each([true, false])('a dated item done on its day stays inline as Done, Show completed %s', async shown => {
  if (!shown) localStorage.setItem('pad-agenda-completed:user-a', '0');
  h.agenda.mockResolvedValue(response([row({ state: 'done', item_title: 'Finished occurrence' }), event('completed', 'EX-30', 'Finished occurrence')]));
  render(Agenda); const link = await screen.findByRole('link', { name: 'Finished occurrence' });
  const inline = link.closest('li.agenda-row')!;
  expect(inline.classList.contains('done')).toBe(true); expect(within(inline as HTMLElement).getByRole('img', { name: 'Done' })).toBeTruthy();
  expect(inline.closest('li:not(.agenda-row)')).toBeNull();
  expect(screen.queryAllByRole('button', { name: '1 completed' })).toHaveLength(shown ? 1 : 0);
 });
 it('a window of created entries only reads as empty, with no hidden notice', async () => {
  h.agenda.mockResolvedValue(response([event('created', 'EV-3', 'Made one')])); render(Agenda);
  expect(await screen.findByText('Nothing scheduled for 5–11 November 2026')).toBeTruthy();
  expect(screen.queryByText(/hidden/)).toBeNull(); expect(screen.queryByRole('button', { name: /^Show/ })).toBeNull(); noCreated();
 });
 it('a window of completed entries only, with Show completed off, says so and offers to show it', async () => {
  localStorage.setItem('pad-agenda-completed:user-a', '0');
  h.agenda.mockResolvedValue(response([event('completed', 'EV-1', 'Closed one'), event('created', 'EV-3', 'Made one')])); render(Agenda);
  expect(await screen.findByText('Completed work is hidden.')).toBeTruthy(); expect(screen.queryByText(/Nothing scheduled/)).toBeNull();
  await fireEvent.click(screen.getByRole('button', { name: 'Show it' }));
  expect(screen.queryByText('Completed work is hidden.')).toBeNull();
  await fireEvent.click(await screen.findByRole('button', { name: '1 completed' })); expect(screen.getByText('Closed one')).toBeTruthy(); noCreated();
 });
});

describe('the last occurrence of an open item (TASK-4537)', () => {
 beforeEach(() => localStorage.setItem('pad-agenda-mode:user-a', 'day'));
 const stillOpen = (extra: Record<string, unknown> = {}) => ({ code: 'item_still_open', message: 'This is the last occurrence.', details: { state: 'done', occurrence_at: frozenAt, done_field: 'status', item_status: 'open', close_options: ['done'], ack_available: false, ...extra } });
 const ask = async (extra: Record<string, unknown> = {}) => {
  h.resolve.mockRejectedValueOnce(stillOpen(extra)).mockResolvedValue({ resolution: { item_still_open: true } }); h.update.mockResolvedValue({});
  await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Done EX-30' }));
  return screen.findByRole('dialog', { name: 'Last occurrence: the item is still open' });
 };
 it('Close item too ends the schedule first, then closes the item', async () => {
  const d = await ask();
  await fireEvent.click(within(d).getByRole('button', { name: 'Close item' }));
  await waitFor(() => expect(h.update).toHaveBeenCalledWith('work', 'EX-30', { fields_patch: { status: 'done' } }));
  expect(h.resolve).toHaveBeenNthCalledWith(2, 'work', 'EX-30', { occurrence_at: frozenAt, state: 'done', end_schedule: true });
  expect(h.resolve.mock.invocationCallOrder[1]).toBeLessThan(h.update.mock.invocationCallOrder[0]);
  await said('Occurrence marked done; the schedule has ended and the item is closed.', 'success');
  await waitFor(() => expect(screen.queryByRole('dialog', { name: /Last occurrence/ })).toBeNull());
 });
 it('reports an open item when the close choice is cleared during resolve', async () => {
  const d = await ask();
  const pendingResolve = deferred<unknown>();
  h.resolve.mockReturnValueOnce(pendingResolve.promise);
  await fireEvent.click(within(d).getByRole('button', { name: 'Close item' }));
  await waitFor(() => expect(h.resolve).toHaveBeenCalledTimes(2));
  // Reloading user context clears the dialog while the resolve is in flight.
  h.user = null; h.signal?.set('auth', 1);
  await waitFor(() => expect(screen.queryByRole('dialog', { name: /Last occurrence/ })).toBeNull());
  h.user = { id: 'user-a', timezone: 'America/New_York' }; h.signal?.set('auth', 2);
  await screen.findAllByText('First item');
  pendingResolve.resolve({ resolution: { item_still_open: true } });
  await said('Occurrence marked done; the schedule has ended. The item stays open in Outstanding.', 'success');
  expect(h.update).not.toHaveBeenCalled();
  expect(h.toast.mock.calls.some(call => String(call[0]).includes('item is closed'))).toBe(false);
 });
 it('does not close the item when the retry did not end the schedule', async () => {
  const d = await ask();
  // A concurrent edit gave the schedule another occurrence: end_schedule had no effect.
  h.resolve.mockResolvedValueOnce({ resolution: { occurrence_at: frozenAt, state: 'done', missed_recorded: 0 } });
  await fireEvent.click(within(d).getByRole('button', { name: 'Close item' }));
  await said('Occurrence marked done. The schedule continues, so the item was not closed.', 'success');
  expect(h.update).not.toHaveBeenCalled();
 });
 it('an ending without item_still_open says the schedule ended, not that it continues', async () => {
  const d = await ask();
  // The item was closed concurrently: the retry ends the schedule with the item not open.
  h.resolve.mockResolvedValueOnce({ commitment: { ended_at: frozenAt }, resolution: { occurrence_at: frozenAt, state: 'done', missed_recorded: 0 } });
  await fireEvent.click(within(d).getByRole('button', { name: 'Close item' }));
  await said('Occurrence marked done; the schedule has ended.', 'success');
  expect(h.update).not.toHaveBeenCalled();
 });
 it('End schedule keeps the item open', async () => {
  const d = await ask();
  await fireEvent.click(within(d).getByLabelText(/End schedule, keep item open/));
  await fireEvent.click(within(d).getByRole('button', { name: 'End schedule' }));
  await waitFor(() => expect(h.resolve).toHaveBeenCalledTimes(2));
  expect(h.resolve).toHaveBeenLastCalledWith('work', 'EX-30', { occurrence_at: frozenAt, state: 'done', end_schedule: true });
  expect(h.update).not.toHaveBeenCalled();
  await said('Occurrence marked done; the schedule has ended. The item stays open in Outstanding.', 'success');
 });
 it('End schedule and dismiss ends the schedule and dismisses it in one write', async () => {
  const d = await ask();
  h.resolve.mockResolvedValueOnce({ resolution: { occurrence_at: frozenAt, state: 'done', missed_recorded: 0, item_still_open: true, ended_dismissed: true } });
  await fireEvent.click(within(d).getByLabelText(/End schedule and dismiss/));
  await fireEvent.click(within(d).getByRole('button', { name: 'End and dismiss' }));
  await waitFor(() => expect(h.resolve).toHaveBeenCalledTimes(2));
  expect(h.resolve).toHaveBeenLastCalledWith('work', 'EX-30', { occurrence_at: frozenAt, state: 'done', dismiss_ended: true });
  expect(h.update).not.toHaveBeenCalled(); expect(h.dismiss).not.toHaveBeenCalled();
  await said('Occurrence marked done; the schedule has ended and was dismissed. The item stays open.', 'success');
  await waitFor(() => expect(screen.queryByRole('dialog', { name: /Last occurrence/ })).toBeNull());
 });
 it('Skip on a live Outstanding row asks how to end it, and can end and dismiss', async () => {
  localStorage.setItem('pad-agenda-mode:user-a', 'week');
  h.agenda.mockResolvedValue(response([row()], { priority_list: [workRow({ roles: { ...row().roles!, target: row().at } })] }));
  h.resolve.mockRejectedValueOnce(stillOpen({ state: 'skip', close_options: [] }))
   .mockResolvedValueOnce({ resolution: { occurrence_at: frozenAt, state: 'skip', missed_recorded: 0, item_still_open: true, ended_dismissed: true } });
  await mount();
  const item = document.querySelector<HTMLElement>('li[data-work="EX-30"]')!;
  await fireEvent.click(within(item).getByRole('button', { name: 'Actions for EX-30' }));
  await fireEvent.click(screen.getByRole('menuitem', { name: 'Skip' }));
  const d = await screen.findByRole('dialog', { name: 'Last occurrence: the item is still open' });
  expect(h.resolve).toHaveBeenNthCalledWith(1, 'work', 'EX-30', { occurrence_at: frozenAt, state: 'skip' });
  await fireEvent.click(within(d).getByLabelText(/End schedule and dismiss/));
  await fireEvent.click(within(d).getByRole('button', { name: 'End and dismiss' }));
  await waitFor(() => expect(h.resolve).toHaveBeenCalledTimes(2));
  expect(h.resolve).toHaveBeenLastCalledWith('work', 'EX-30', { occurrence_at: frozenAt, state: 'skip', dismiss_ended: true });
  await said('Occurrence skipped; the schedule has ended and was dismissed. The item stays open.', 'success');
 });
 it('Acknowledge instead acknowledges and writes no ending', async () => {
  const d = await ask({ ack_available: true });
  await fireEvent.click(within(d).getByLabelText(/Acknowledge instead/));
  await fireEvent.click(within(d).getByRole('button', { name: 'Acknowledge' }));
  await waitFor(() => expect(h.resolve).toHaveBeenCalledTimes(2));
  expect(h.resolve).toHaveBeenLastCalledWith('work', 'EX-30', { occurrence_at: frozenAt, state: 'ack' });
  expect(h.update).not.toHaveBeenCalled();
 });
 it('Cancel writes nothing', async () => {
  const d = await ask();
  await fireEvent.click(within(d).getByRole('button', { name: 'Cancel' }));
  await waitFor(() => expect(screen.queryByRole('dialog', { name: /Last occurrence/ })).toBeNull());
  await settle();
  expect(h.resolve).toHaveBeenCalledTimes(1); expect(h.update).not.toHaveBeenCalled();
 });
 it('a close refused after the schedule ended says so and refreshes', async () => {
  const d = await ask(); h.update.mockRejectedValue({ code: 'open_children', message: 'EX-30 has open children' });
  await fireEvent.click(within(d).getByRole('button', { name: 'Close item' }));
  await said('The schedule has ended, but closing the item failed: EX-30 has open children. It stays open in Outstanding.');
  expect(h.agenda.mock.calls.length).toBeGreaterThanOrEqual(2);
  expect(h.toast.mock.calls.some(call => String(call[0]).includes('item is closed'))).toBe(false);
 });
 it('Dismiss on a schedule_ended Outstanding row', async () => {
  localStorage.setItem('pad-agenda-mode:user-a', 'week');
  const ended = workRow({ type: 'item', reason: 'schedule_ended', ended_at: '2026-11-04T15:00:00Z', roles: undefined, at: undefined, day: undefined, state: undefined });
  h.agenda.mockResolvedValueOnce(response([row()], { priority_list: [ended] })).mockResolvedValue(response([row()]));
  h.dismiss.mockResolvedValue({ commitment: {} });
  await mount();
  const item = document.querySelector<HTMLElement>('li[data-work="EX-30"]')!;
  expect(item).toHaveTextContent('Schedule ended');
  await fireEvent.click(within(item).getByRole('button', { name: 'Actions for EX-30' }));
  await fireEvent.click(screen.getByRole('menuitem', { name: 'Dismiss' }));
  await waitFor(() => expect(h.dismiss).toHaveBeenCalledWith('work', 'EX-30'));
  await said('Dismissed. EX-30 stays open.', 'success');
 });
});

describe('agenda audience views', () => {
 beforeEach(() => { window.history.replaceState({}, '', '/agenda'); });
 afterEach(() => { window.history.replaceState({}, '', '/agenda'); });
 const choose = async (name: string) => fireEvent.click(within(screen.getByRole('group', { name: 'Audience' })).getByRole('button', { name: new RegExp(`^${name} `) }));
 const mixed = () => response([
  row({ item_title: 'Personal reminder', state: 'scheduled' }),
  row({ item_ref: 'EX-31', schedule_id: 'agent', audience: 'agent', item_title: 'Agent reminder', agent_role_name: 'Atlas', agent_role_slug: 'atlas' }),
  row({ item_ref: 'EX-32', schedule_id: 'missed-agent', audience: 'agent', state: 'missed', item_title: 'Missed agent' }),
  row({ item_ref: 'EX-33', schedule_id: 'missed-human', state: 'missed', item_title: 'Missed human' })
 ], { priority_list: [workRow({ item_title: 'Rail item' })], counts: [{ day: '2026-11-05', completed: 7, open: 4, burndown: 4 }] });
 it('persists Agents per user and restores it after a reload without the URL parameter', async () => {
  h.agenda.mockResolvedValue(mixed()); const view = render(Agenda);
  await screen.findByText('Personal reminder'); await choose('Agents');
  expect(localStorage.getItem('pad-agenda-audience:user-a')).toBe('agents');
  view.unmount(); window.history.replaceState({}, '', '/agenda'); render(Agenda);
  await screen.findByText('Agent reminder');
  expect(screen.queryByText('Personal reminder')).toBeNull();
  expect(within(screen.getByRole('group', { name: 'Audience' })).getByRole('button', { name: /^Agents / })).toHaveAttribute('aria-pressed', 'true');
 });
 it.each([['mine', 'Personal reminder', 'Agent reminder'], ['bogus', 'Agent reminder', 'Personal reminder']])('resolves URL audience %s against stored Agents without writing storage', async (value, shown, hidden) => {
  localStorage.setItem('pad-agenda-audience:user-a', 'agents');
  window.history.replaceState({}, '', `/agenda?audience=${value}`);
  const set = vi.spyOn(localStorage, 'setItem');
  h.agenda.mockResolvedValue(mixed()); render(Agenda);
  await screen.findByText(shown); expect(screen.queryByText(hidden)).toBeNull();
  expect(localStorage.getItem('pad-agenda-audience:user-a')).toBe('agents');
  expect(set).not.toHaveBeenCalled();
 });
 it('defaults to Mine when the stored audience is garbage', async () => {
  localStorage.setItem('pad-agenda-audience:user-a', 'bogus');
  h.agenda.mockResolvedValue(mixed()); render(Agenda);
  await screen.findByText('Personal reminder'); expect(screen.queryByText('Agent reminder')).toBeNull();
  expect(within(screen.getByRole('group', { name: 'Audience' })).getByRole('button', { name: /^Mine / })).toHaveAttribute('aria-pressed', 'true');
 });
 it('stores Mine when chosen after stored Agents', async () => {
  localStorage.setItem('pad-agenda-audience:user-a', 'agents');
  h.agenda.mockResolvedValue(mixed()); render(Agenda);
  await screen.findByText('Agent reminder'); await choose('Mine');
  expect(localStorage.getItem('pad-agenda-audience:user-a')).toBe('mine');
  expect(screen.getByText('Personal reminder')).toBeTruthy(); expect(screen.queryByText('Agent reminder')).toBeNull();
  expect(window.location.search).toBe('');
 });
 it('does not inherit another user\'s stored audience on the mounted page', async () => {
  localStorage.setItem('pad-agenda-audience:user-a', 'agents');
  h.agenda.mockResolvedValue(mixed()); render(Agenda); await screen.findByText('Agent reminder');
  h.user = { id: 'user-b', timezone: 'UTC' }; h.epoch++; h.signal?.set('auth', 1);
  await screen.findByText('Personal reminder'); expect(screen.queryByText('Agent reminder')).toBeNull();
  expect(within(screen.getByRole('group', { name: 'Audience' })).getByRole('button', { name: /^Mine / })).toHaveAttribute('aria-pressed', 'true');
  expect(localStorage.getItem('pad-agenda-audience:user-b')).toBeNull();
  expect(localStorage.getItem('pad-agenda-audience:user-a')).toBe('agents');
 });
 it('restores the stored audience when the user becomes known after mount', async () => {
  localStorage.setItem('pad-agenda-audience:user-a', 'agents'); h.user = null;
  h.agenda.mockResolvedValue(mixed()); render(Agenda); await settle();
  h.user = { id: 'user-a', timezone: 'America/New_York' }; h.epoch++; h.signal?.set('auth', 1);
  await screen.findByText('Agent reminder'); expect(screen.queryByText('Personal reminder')).toBeNull();
 });
 it('keeps the default and click choice usable when storage throws', async () => {
  vi.spyOn(localStorage, 'getItem').mockImplementation(() => { throw new Error('blocked'); });
  vi.spyOn(localStorage, 'setItem').mockImplementation(() => { throw new Error('blocked'); });
  h.agenda.mockResolvedValue(mixed()); render(Agenda); await screen.findByText('Personal reminder');
  await choose('Agents'); expect(screen.getByText('Agent reminder')).toBeTruthy(); expect(screen.queryByText('Personal reminder')).toBeNull();
  expect(new URL(window.location.href).searchParams.get('audience')).toBe('agents');
 });
 it('shows stored Agents selected in the phone header audience control', async () => {
  vi.spyOn(window, 'matchMedia').mockImplementation(query => ({ matches: query === '(max-width: 768px)', media: query, addEventListener: vi.fn(), removeEventListener: vi.fn() }) as unknown as MediaQueryList);
  localStorage.setItem('pad-agenda-audience:user-a', 'agents');
  h.agenda.mockResolvedValue(mixed()); render(Agenda); await screen.findByText('Agent reminder');
  const audience = screen.getByRole('group', { name: 'Audience' });
  expect(document.querySelector('.header-actions')?.contains(audience)).toBe(true);
  expect(within(audience).getByRole('button', { name: /^Agents / })).toHaveAttribute('aria-pressed', 'true');
  expect(screen.queryByText('Personal reminder')).toBeNull();
 });
 it('filters the day and strip locally while attention, summary and Outstanding stay unchanged', async () => {
  h.agenda.mockResolvedValue(mixed()); render(Agenda);
  await screen.findByText('Personal reminder');
  expect(screen.queryByText('Agent reminder')).toBeNull();
  const attention = screen.getByRole('region', { name: 'Needs attention' });
  expect(within(attention).getByText('Missed agent')).toBeTruthy();
  expect(within(attention).getByText('Agents')).toBeTruthy();
  const rail = document.querySelector('.rail')!;
  const railBefore = rail.textContent;
  const stripBefore = stripDay('2026-11-05').getAttribute('aria-label');
  await choose('Agents');
  expect(screen.queryByText('Personal reminder')).toBeNull();
  expect(screen.getByText('Agent reminder')).toBeTruthy();
  expect(screen.getByText('Atlas')).toBeTruthy();
  expect(within(attention).getByText('You')).toBeTruthy();
  expect(rail.textContent).toBe(railBefore);
  expect(stripDay('2026-11-05').getAttribute('aria-label')).not.toBe(stripBefore);
  expect(h.agenda).toHaveBeenCalledTimes(1);
  expect(new URL(window.location.href).searchParams.get('audience')).toBe('agents');
  await choose('All');
  expect(screen.getByText('Personal reminder')).toBeTruthy();
  expect(screen.getByText('Agent reminder')).toBeTruthy();
  await choose('Mine');
  expect(new URL(window.location.href).searchParams.has('audience')).toBe(false);
 });
 it('reads the URL choice and preserves unrelated query parameters', async () => {
  window.history.replaceState({}, '', '/agenda?audience=agents&group=team');
  h.agenda.mockResolvedValue(mixed()); render(Agenda);
  await screen.findByText('Agent reminder');
  expect(screen.queryByText('Personal reminder')).toBeNull();
  await choose('Mine');
  expect(window.location.search).toBe('?group=team');
 });
 it('keeps month attention markers when the corresponding audience rows are hidden', async () => {
  localStorage.setItem('pad-agenda-mode:user-a', 'month');
  h.agenda.mockResolvedValue(response([row({ item_title: 'Hidden miss', audience: 'agent', state: 'missed' })]));
  render(Agenda);
  await screen.findByRole('grid');
  expect(screen.queryByText('Hidden miss')).toBeNull();
  expect(screen.getByText('1 needs attention')).toBeTruthy();
  await choose('Agents');
  expect(screen.getByText('Hidden miss')).toBeTruthy();
  expect(screen.getByText('1 needs attention')).toBeTruthy();
 });
 it('puts audience in the phone header and workspace groups in view options', async () => {
  vi.spyOn(window, 'matchMedia').mockImplementation(query => ({ matches: query === '(max-width: 768px)', media: query, addEventListener: vi.fn(), removeEventListener: vi.fn() }) as unknown as MediaQueryList);
  render(Agenda); await screen.findByText('First item');
  expect(screen.queryByRole('button', { name: /^Workspaces:/ })).toBeNull();
  expect(document.querySelector('.header-actions')?.contains(screen.getByRole('group', { name: 'Audience' }))).toBe(true);
  await fireEvent.click(screen.getByRole('button', { name: 'View options' }));
  await fireEvent.click(groupItem('Team'));
  await waitFor(() => expect(h.agenda.mock.calls.at(-1)?.[3]).toEqual({ kind: 'group', id: 'group-1' }));
 });
});


describe('Undo the last schedule resolution (TASK-4539)', () => {
 const key = '2026-11-05T09:00:00';
 const eligible = (extra = {}) => ({ resolution_id: 'resolution-1', occurrence_key: key, state: 'done', can_reopen: true, ...extra });
 const successAction = () => h.toast.mock.calls.find(call => call[1] === 'success')?.[4];
 beforeEach(() => {
  localStorage.setItem('pad-agenda-mode:user-a', 'day');
  h.agenda.mockResolvedValue(response([row({ occurrence_key: key })]));
  h.view.mockResolvedValue({ occurrence_key: key, next_occurrence: { at: frozenAt, wall: row().wall }, last_resolution: eligible() });
  h.reopen.mockResolvedValue({});
 });
 async function done() {
  await mount();
  // Count eligibility reads separately from the existing preflight read.
  h.resolve.mockImplementation(() => { h.view.mockClear(); return Promise.resolve({}); });
  await fireEvent.click(screen.getByRole('button', { name: 'Done EX-30' }));
  await said('Occurrence marked done.', 'success');
 }
 it('reads eligibility exactly once after Done and captures the id in the fifth toast argument', async () => {
  await done();
  expect(h.view).toHaveBeenCalledExactlyOnceWith('work', 'EX-30');
  expect(h.toast).toHaveBeenCalledWith('Occurrence marked done.', 'success', undefined, undefined, { label: 'Undo', onAction: expect.any(Function) });
  await successAction().onAction();
  expect(h.reopen).toHaveBeenCalledExactlyOnceWith('work', 'EX-30', { resolution_id: 'resolution-1' });
  await said('Undone. The occurrence is open again.', 'success');
 });
 it.each(['done', 'move'] as const)('refreshes after %s while eligibility is still pending, then toasts with Undo', async state => {
  const eligibility = deferred<unknown>();
  if (state === 'move') {
   localStorage.setItem('pad-agenda-mode:user-a', 'week');
   h.view.mockReturnValue(eligibility.promise);
  } else {
   h.resolve.mockImplementation(() => { h.view.mockClear(); h.view.mockReturnValue(eligibility.promise); return Promise.resolve({}); });
  }
  await mount();
  if (state === 'move') await drop();
  else await fireEvent.click(screen.getByRole('button', { name: 'Done EX-30' }));
  await waitFor(() => expect(state === 'move' ? h.move : h.resolve).toHaveBeenCalledTimes(1));
  await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(2));
  expect(h.view).toHaveBeenCalledExactlyOnceWith('work', 'EX-30');
  expect(h.toast).not.toHaveBeenCalled();
  eligibility.resolve({ last_resolution: eligible({ state }) });
  await said(state === 'move' ? 'Occurrence moved to November 6, 2026, 09:00. Its reminder follows the target.' : 'Occurrence marked done.', 'success');
  expect(successAction()).toEqual({ label: 'Undo', onAction: expect.any(Function) });
  expect(h.view).toHaveBeenCalledTimes(1);
  expect(h.agenda).toHaveBeenCalledTimes(2);
 });
 it.each(['ineligible', 'different key', 'absent', 'missing id', 'GET rejects'])('keeps the success toast without Undo: %s', async kind => {
  h.resolve.mockImplementation(() => {
   h.view.mockClear();
   if (kind === 'GET rejects') h.view.mockRejectedValue(new Error('offline'));
   else h.view.mockResolvedValue({ last_resolution: kind === 'absent' ? undefined : eligible(kind === 'ineligible' ? { can_reopen: false } : kind === 'different key' ? { occurrence_key: 'other' } : { resolution_id: undefined }) });
   return Promise.resolve({});
  });
  await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Done EX-30' }));
  await said('Occurrence marked done.', 'success');
  expect(h.view).toHaveBeenCalledTimes(1); expect(successAction()).toBeUndefined();
  expect(h.toast.mock.calls.filter(call => call[1] === 'error')).toHaveLength(0);
 });
 it.each(['done', 'skip', 'snooze'] as const)('does not offer toast Undo after %s when the same occurrence has a newer move', async state => {
  await mount();
  h.resolve.mockImplementation(() => { h.view.mockClear(); h.view.mockResolvedValue({ last_resolution: eligible({ state: 'move' }) }); return Promise.resolve({}); });
  if (state === 'done') await fireEvent.click(screen.getByRole('button', { name: 'Done EX-30' }));
  else if (state === 'skip') { await menu(); await fireEvent.click(screen.getByRole('menuitem', { name: 'Skip' })); }
  else { const d = await dialog('Snooze'); await fillTime(d); await fireEvent.click(within(d).getByRole('button', { name: 'Snooze' })); }
  await waitFor(() => expect(h.toast.mock.calls.some(call => call[1] === 'success')).toBe(true));
  expect(h.view).toHaveBeenCalledExactlyOnceWith('work', 'EX-30');
  expect(successAction()).toBeUndefined();
 });
 it('does not offer toast Undo after an applied move when the same occurrence has a newer snooze', async () => {
  localStorage.setItem('pad-agenda-mode:user-a', 'week');
  h.view.mockResolvedValue({ last_resolution: eligible({ state: 'snooze' }) });
  await mount(); await drop();
  await waitFor(() => expect(h.toast.mock.calls.some(call => call[1] === 'success')).toBe(true));
  expect(h.view).toHaveBeenCalledExactlyOnceWith('work', 'EX-30');
  expect(successAction()).toBeUndefined();
 });
 it('does no eligibility read and offers no Undo for ack', async () => {
  h.agenda.mockResolvedValue(response([row({ occurrence_key: key, state: 'outstanding', fired: true })]));
  h.resolve.mockImplementation(() => { h.view.mockClear(); return Promise.resolve({}); });
  await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Acknowledge EX-30' }));
  await said('Acknowledged. The work stays outstanding.', 'success');
  expect(h.view).not.toHaveBeenCalled(); expect(successAction()).toBeUndefined();
 });
 it('reads eligibility once after a late done on a lapsed row, with no preflight, and its Undo makes the row lapsed again (TASK-4579)', async () => {
  h.agenda.mockResolvedValue(response([row({ occurrence_key: key, state: 'lapsed' })]));
  let preflight = -1;
  h.resolve.mockImplementation(() => { preflight = h.view.mock.calls.length; h.view.mockClear(); h.view.mockResolvedValue({ last_resolution: eligible({ state: 'history_done' }) }); return Promise.resolve({}); });
  await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Mark done EX-30' }));
  await said('Occurrence marked done.', 'success');
  expect(preflight).toBe(0);
  expect(h.view).toHaveBeenCalledExactlyOnceWith('work', 'EX-30');
  expect(successAction()).toEqual({ label: 'Undo', onAction: expect.any(Function) });
  await successAction().onAction();
  expect(h.reopen).toHaveBeenCalledExactlyOnceWith('work', 'EX-30', { resolution_id: 'resolution-1' });
  await said('Undone. The occurrence is lapsed again.', 'success');
 });
 it('offers no Undo after a late done when the checkpoint is a plain done', async () => {
  h.agenda.mockResolvedValue(response([row({ occurrence_key: key, state: 'lapsed' })]));
  h.resolve.mockImplementation(() => { h.view.mockClear(); h.view.mockResolvedValue({ last_resolution: eligible() }); return Promise.resolve({}); });
  await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Mark done EX-30' }));
  await said('Occurrence marked done.', 'success');
  expect(h.view).toHaveBeenCalledTimes(1); expect(successAction()).toBeUndefined();
 });
 it.each([false, true])('close-item-too failure=%s controls Undo eligibility', async fails => {
  h.resolve.mockRejectedValueOnce({ code: 'item_still_open', details: { state: 'done', done_field: 'status', close_options: ['done'] } })
   .mockImplementation(() => { h.view.mockClear(); return Promise.resolve({ resolution: { item_still_open: true } }); });
  if (fails) h.update.mockRejectedValue(new Error('Cannot close'));
  else h.update.mockResolvedValue({});
  await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Done EX-30' }));
  const d = await screen.findByRole('dialog', { name: 'Last occurrence: the item is still open' });
  await fireEvent.click(within(d).getByRole('button', { name: 'Close item' }));
  await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(2)); await settle();
  expect(h.view).toHaveBeenCalledTimes(fails ? 1 : 0);
  if (fails) { expect(successAction()?.label).toBe('Undo'); expect(h.toast.mock.calls.some(call => call[1] === 'error' && call[0].includes('Cannot close'))).toBe(true); }
  else expect(successAction()).toBeUndefined();
 });
 it('double clicks post once, and a conflict shows the server message and refreshes once without retry', async () => {
  await done(); const action = successAction(); expect(action).toBeDefined();
  const pending = deferred<unknown>(); h.reopen.mockReturnValue(pending.promise);
  action.onAction(); action.onAction();
  expect(h.reopen).toHaveBeenCalledTimes(1);
  pending.resolve(Promise.reject({ status: 409, code: 'reopen_conflict', message: 'A newer edit prevents undo.' }));
  await said('A newer edit prevents undo.'); await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(3));
  action.onAction(); await settle(); expect(h.reopen).toHaveBeenCalledTimes(1); expect(h.view).toHaveBeenCalledTimes(1);
 });
 it('suppresses a captured Undo after identity changes', async () => {
  await done(); const action = successAction(); expect(action).toBeDefined(); h.epoch++;
  await action.onAction(); expect(h.reopen).not.toHaveBeenCalled(); expect(h.agenda).toHaveBeenCalledTimes(2);
 });
 it('ignores an eligibility result after identity changes', async () => {
  const pending = deferred<unknown>();
  h.resolve.mockImplementation(() => { h.view.mockReturnValue(pending.promise); return Promise.resolve({}); });
  await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Done EX-30' }));
  await waitFor(() => expect(h.view).toHaveBeenCalledTimes(2)); h.epoch++;
  pending.resolve({ last_resolution: eligible() }); await settle(); expect(h.toast).not.toHaveBeenCalled();
 });
 it('a successful reopen with a failed refresh offers read-only recovery', async () => {
  await done(); const action = successAction(); expect(action).toBeDefined(); h.agenda.mockRejectedValueOnce(new Error('offline'));
  await action.onAction(); await screen.findByText('Saved. Could not refresh the view.');
  await fireEvent.click(screen.getByRole('button', { name: 'Try again' })); await settle(); expect(h.reopen).toHaveBeenCalledTimes(1);
 });
 it('an applied target move reads eligibility once and offers the same Undo callback', async () => {
  localStorage.setItem('pad-agenda-mode:user-a', 'week');
  h.view.mockResolvedValue({ last_resolution: eligible({ state: 'move' }) });
  await mount(); await drop();
  await waitFor(() => expect(successAction()?.label).toBe('Undo')); expect(h.view).toHaveBeenCalledTimes(1);
  await successAction().onAction(); expect(h.reopen).toHaveBeenCalledExactlyOnceWith('work', 'EX-30', { resolution_id: 'resolution-1' });
  await said('Undone. The occurrence is back where it was.', 'success');
 });
 it.each(['skip', 'snooze'] as const)('offers Undo after %s and restores the appropriate state', async state => {
  await mount();
  h.resolve.mockImplementation(() => { h.view.mockClear(); h.view.mockResolvedValue({ last_resolution: eligible({ state }) }); return Promise.resolve({}); });
  if (state === 'skip') { await menu(); await fireEvent.click(screen.getByRole('menuitem', { name: 'Skip' })); }
  else { const d = await dialog('Snooze'); await fillTime(d); await fireEvent.click(within(d).getByRole('button', { name: 'Snooze' })); }
  await waitFor(() => expect(successAction()?.label).toBe('Undo')); expect(h.view).toHaveBeenCalledTimes(1);
  await successAction().onAction();
  await said(state === 'snooze' ? 'Undone. The occurrence is back where it was.' : 'Undone. The occurrence is open again.', 'success');
 });
 it.each([['done', 'done', 'Done'], ['skipped', 'skip', 'Skip'], ['moved', 'move', 'Move'], ['outstanding', 'snooze', 'Snooze'], ['outstanding', 'move', 'Move']] as const)('offers the correct menu Undo for %s/%s', async (state, operation, label) => {
  h.agenda.mockResolvedValue(response([row({ state, occurrence_key: key })]));
  h.view.mockResolvedValue({ last_resolution: eligible({ state: operation }) });
  await mount(); await menu(); expect(await screen.findByRole('menuitem', { name: `Undo ${label}` })).toBeTruthy();
  expect(h.view).toHaveBeenCalledTimes(1);
  await fireEvent.click(screen.getByRole('menuitem', { name: `Undo ${label}` }));
  await said(operation === 'snooze' || operation === 'move' ? 'Undone. The occurrence is back where it was.' : 'Undone. The occurrence is open again.', 'success');
 });
 it.each(['eligible', 'ineligible', 'different key', 'GET rejects'])('history menu reads once on open: %s', async kind => {
  h.agenda.mockResolvedValue(response([row({ state: 'done', occurrence_key: key })]));
  const pending = deferred<unknown>();
  h.view.mockReturnValue(pending.promise);
  await mount(); expect(h.view).not.toHaveBeenCalled();
  expect(screen.queryByRole('button', { name: 'Done EX-30' })).toBeNull();
  await menu();
  expect(h.view).toHaveBeenCalledExactlyOnceWith('work', 'EX-30');
  expect(screen.getByRole('menuitem', { name: 'Checking…' })).toBeDisabled();
  expect(screen.getAllByRole('menuitem')).toHaveLength(1);
  if (kind === 'GET rejects') pending.resolve(Promise.reject(new Error('offline')));
  else pending.resolve({ last_resolution: eligible(kind === 'ineligible' ? { can_reopen: false } : kind === 'different key' ? { occurrence_key: 'other' } : {}) });
  if (kind === 'eligible') {
   await waitFor(() => expect(screen.getByRole('menuitem', { name: 'Undo Done' })).toHaveFocus());
   await fireEvent.click(await screen.findByRole('menuitem', { name: 'Undo Done' }));
   await waitFor(() => expect(h.reopen).toHaveBeenCalledExactlyOnceWith('work', 'EX-30', { resolution_id: 'resolution-1' }));
   await said('Undone. The occurrence is open again.', 'success');
   await menu();
   // The server can still return the same checkpoint, but it has been consumed locally.
   expect(await screen.findByRole('menuitem', { name: 'Nothing to undo' })).toBeDisabled();
   expect(h.view).toHaveBeenCalledTimes(2);
  } else {
   expect(await screen.findByRole('menuitem', { name: 'Nothing to undo' })).toBeDisabled();
   expect(h.view).toHaveBeenCalledTimes(1);
  }
  expect(screen.queryByRole('menuitem', { name: 'Checking…' })).toBeNull();
  expect(screen.getAllByRole('menuitem')).toHaveLength(1);
 });
 it('closes a history menu with Escape when the read reports nothing to undo', async () => {
  h.agenda.mockResolvedValue(response([row({ state: 'done', occurrence_key: key })]));
  h.view.mockResolvedValue({});
  await mount();
  const trigger = screen.getByRole('button', { name: 'Actions EX-30' });
  trigger.focus();
  await menu();
  expect(await screen.findByRole('menuitem', { name: 'Nothing to undo' })).toBeDisabled();
  await fireEvent.keyDown(document.activeElement!, { key: 'Escape' });
  expect(screen.queryByRole('menu', { name: 'Actions EX-30' })).toBeNull();
  expect(trigger).toHaveAttribute('aria-expanded', 'false');
  expect(trigger).toHaveFocus();
 });
 it('keeps resolvable menu items without placeholders while checking Undo', async () => {
  const pending = deferred<unknown>();
  h.view.mockReturnValue(pending.promise);
  await mount(); await menu();
  expect(screen.getByRole('menuitem', { name: 'Skip' })).toBeEnabled();
  expect(screen.queryByRole('menuitem', { name: 'Checking…' })).toBeNull();
  expect(screen.queryByRole('menuitem', { name: 'Nothing to undo' })).toBeNull();
  pending.resolve({ last_resolution: eligible() });
  expect(await screen.findByRole('menuitem', { name: 'Undo Done' })).toBeEnabled();
 });
});

describe('agenda single workspace', () => {
 const id = 'aabbccdd-0000-4000-8000-000000000001';
 const secondID = 'aabbccdd-0000-4000-8000-000000000002';
 const selected = { kind: 'workspace', id };
 const all = { kind: 'group', id: 'all' };
 const key = 'pad-agenda-group:user-a';
 const unavailable = 'That workspace is no longer available. Showing all workspaces.';
 const chosen = { ...workspace, id, name: 'Roadmap', slug: 'roadmap' };
 const other = { ...chosen, id: secondID, owner_username: 'bob' };
 const chooseWorkspace = async (name = 'Roadmap') => {
  await fireEvent.click(filter()); await fireEvent.click(screen.getByRole('menuitem', { name: /Choose a workspace/ }));
  await fireEvent.click(screen.getByRole('menuitemradio', { name: new RegExp(name) }));
 };
 beforeEach(() => { h.workspaces.mockResolvedValue([chosen]); });
 it('selects and persists a UUID, restores it without waiting for either list, and uses metadata only for labels', async () => {
  await mount(); await chooseWorkspace(); await waitFor(() => expect(h.agenda.mock.calls.at(-1)?.[3]).toEqual(selected));
  expect(localStorage.getItem(key)).toBe(`workspace:${id}`); cleanup(); h.agenda.mockClear();
  const list = deferred<typeof chosen[]>(); h.workspaces.mockReturnValueOnce(list.promise); h.groups.mockReturnValueOnce(new Promise(() => {}));
  render(Agenda); await screen.findByText('First item'); expect(h.agenda.mock.calls[0][3]).toEqual(selected); expect(filter()).toHaveTextContent('Selected workspace');
  list.resolve([chosen]); await waitFor(() => expect(filter()).toHaveTextContent('Roadmap')); expect(h.agenda).toHaveBeenCalledTimes(1);
 });
 it.each(['workspace:bad', 'workspace:', `workspace:${id.replaceAll('-', '')}`])('falls back for malformed storage %s', async value => {
  localStorage.setItem(key, value); await mount(); expect(h.agenda.mock.calls[0][3]).toEqual(all); expect(localStorage.getItem(key)).toBe('all');
 });
 it('canonicalizes remembered uppercase UUIDs and falls back on successful list omission', async () => {
  localStorage.setItem(key, `workspace:${id.toUpperCase()}`);
  const list = deferred<typeof chosen[]>(); h.workspaces.mockReturnValueOnce(list.promise); await mount();
  expect(h.agenda.mock.calls[0][3]).toEqual(selected); list.resolve([]);
  await waitFor(() => expect(h.agenda.mock.calls.at(-1)?.[3]).toEqual(all)); expect(localStorage.getItem(key)).toBe('all');
  expect(screen.getByRole('status')).toHaveTextContent(unavailable);
 });
 it('keeps remembered scope on failed workspace and group lists and retries them independently', async () => {
  localStorage.setItem(key, `workspace:${id}`); h.workspaces.mockRejectedValueOnce(new Error('offline')); h.groups.mockRejectedValueOnce(new Error('offline'));
  await mount(); expect(h.agenda.mock.calls[0][3]).toEqual(selected); expect(localStorage.getItem(key)).toBe(`workspace:${id}`);
  await fireEvent.click(filter()); expect(screen.getByText('Groups unavailable')).toBeTruthy();
  await fireEvent.click(screen.getByRole('menuitem', { name: 'Retry groups' })); await waitFor(() => expect(h.groups).toHaveBeenCalledTimes(2));
  expect(h.agenda.mock.calls.every(call => call[3]?.kind === 'workspace')).toBe(true);
  await fireEvent.click(screen.getByRole('menuitem', { name: /Choose a workspace/ })); expect(screen.getByText('Could not load workspaces.')).toBeTruthy();
  await fireEvent.click(screen.getByRole('menuitem', { name: 'Retry' })); expect(await screen.findByRole('menuitemradio', { name: /Roadmap/ })).toHaveAttribute('aria-checked', 'true');
 });
 it('keeps My workspaces and the chooser usable when groups are unavailable', async () => {
  localStorage.setItem(key, `workspace:${id}`); h.groups.mockRejectedValueOnce(new Error('offline'));
  await mount(); await fireEvent.click(filter()); await fireEvent.click(groupItem('My workspaces'));
  await waitFor(() => expect(h.agenda.mock.calls.at(-1)?.[3]).toEqual({ kind: 'group', id: 'mine' }));
  expect(filter()).toHaveTextContent('My workspaces');
  await fireEvent.click(filter()); await fireEvent.click(groupItem('All workspaces'));
  await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(3));
  await chooseWorkspace(); await waitFor(() => expect(h.agenda.mock.calls.at(-1)?.[3]).toEqual(selected));
 });
 it('keeps an in-memory selection when storage throws', async () => {
  await mount(); vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('disabled'); });
  await chooseWorkspace(); await waitFor(() => expect(h.agenda.mock.calls.at(-1)?.[3]).toEqual(selected)); expect(filter()).toHaveTextContent('Roadmap');
 });
 it.each(['day', 'week', 'month'])('keeps workspace and audience in %s and on refresh', async mode => {
  localStorage.setItem(key, `workspace:${id}`); localStorage.setItem('pad-agenda-mode:user-a', mode); localStorage.setItem('pad-agenda-audience:user-a', 'agents');
  render(Agenda); await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(1));
  await fireEvent.click(screen.getByRole('button', { name: 'Today' })); await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(2));
  expect(h.agenda.mock.calls.every(call => JSON.stringify(call[3]) === JSON.stringify(selected) && JSON.stringify(call[4]) === '["completed"]')).toBe(true);
  expect(localStorage.getItem('pad-agenda-audience:user-a')).toBe('agents');
 });
 it('keeps the selector on Load the rest, quiet refresh and automatic continuation', async () => {
  localStorage.setItem(key, `workspace:${id}`);
  const first = response([row()], { truncated: true, window_complete: false, next_from: '2026-11-08T17:00:00Z' });
  h.agenda.mockResolvedValueOnce(first).mockResolvedValueOnce(response()).mockResolvedValueOnce(first).mockResolvedValue(response());
  await mount(); await fireEvent.click(screen.getByRole('button', { name: 'Load the rest' })); await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(2));
  await fireEvent.click(screen.getByRole('button', { name: 'Done EX-30' })); await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(4));
  expect(h.agenda.mock.calls.map(call => call[3])).toEqual([selected, selected, selected, selected]);
  expect(h.agenda.mock.calls[3][0]).toBe('2026-11-08T17:00:00Z');
 });
 it.each(['initial', 'quiet', 'rest', 'automatic'])('clears revoked rows and falls back once on %s 404', async path => {
  localStorage.setItem(key, `workspace:${id}`);
  const first = response([row()], { truncated: true, window_complete: false, next_from: '2026-11-08T17:00:00Z' });
  const allRead = deferred<AgendaResponse>();
  if (path === 'initial') h.agenda.mockRejectedValueOnce({ code: 'not_found' }).mockReturnValueOnce(allRead.promise);
  else h.agenda.mockResolvedValueOnce(first);
  if (path === 'initial') render(Agenda);
  else {
   await mount();
   if (path === 'automatic') { h.agenda.mockResolvedValueOnce(response()); await fireEvent.click(screen.getByRole('button', { name: 'Load the rest' })); await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(2)); h.agenda.mockResolvedValueOnce(first); }
   h.agenda.mockRejectedValueOnce({ code: 'not_found' }).mockReturnValueOnce(allRead.promise);
   await fireEvent.click(screen.getByRole('button', { name: path === 'rest' ? 'Load the rest' : 'Done EX-30' }));
  }
  await waitFor(() => expect(h.agenda.mock.calls.at(-1)?.[3]).toEqual(all));
  expect(screen.queryByText('First item')).toBeNull(); expect(localStorage.getItem(key)).toBe('all');
  allRead.resolve(response([])); await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent(unavailable));
  expect(h.agenda.mock.calls.filter(call => call[3]?.id === 'all')).toHaveLength(1);
 });
 it.each(['day', 'week', 'month'])('keeps an empty readable workspace and its counts in %s', async mode => {
  localStorage.setItem(key, `workspace:${id}`); localStorage.setItem('pad-agenda-mode:user-a', mode);
  h.counts.mockResolvedValue({ from: '', to: '', tz: 'UTC', counts: [{ day: '2026-11-05', completed: 0, open: 3, burndown: 2 }] });
  h.agenda.mockResolvedValue(response([], { no_date: [workRow({ item_title: 'Undated work' })] }));
  render(Agenda); await waitFor(() => expect(filter()).toHaveTextContent('Roadmap')); await settle();
  expect(localStorage.getItem(key)).toBe(`workspace:${id}`); expect(screen.queryByText('No workspaces in this group.')).toBeNull();
  expect(screen.getByRole('button', { name: 'Show all workspaces' })).toBeTruthy(); expect(screen.getByText(/No commitments or dated items in “Roadmap”/)).toBeTruthy();
  expect(screen.getByRole('table', { name: 'Daily counts' })).toBeTruthy();
 });
 it.each(['shots', undefined])('distinguishes same-name workspaces with the same owner %s after selecting each', async owner => {
  const listed = [{ ...chosen, owner_username: owner }, { ...chosen, id: secondID, slug: 'roadmap-2', owner_username: owner }];
  h.workspaces.mockResolvedValue(listed);
  await mount();
  const labels: string[] = [];
  for (const workspace of listed) {
   await fireEvent.click(filter()); await fireEvent.click(screen.getByRole('menuitem', { name: /Choose a workspace/ }));
   const row = screen.getAllByRole('menuitemradio').find(row => row.querySelector('.workspace-identity')?.textContent === `${owner ? `@${owner}/` : ''}${workspace.slug}`)!;
   await fireEvent.click(row);
   await waitFor(() => expect(h.agenda.mock.calls.at(-1)?.[3]).toEqual({ kind: 'workspace', id: workspace.id }));
   labels.push(filter().getAttribute('aria-label')!);
  }
  expect(labels[0]).not.toBe(labels[1]);
  expect(labels).toEqual(listed.map(workspace => `Workspaces: Roadmap · ${owner ? `@${owner}/` : ''}${workspace.slug}`));
  expect(labels.join(' ')).not.toContain('undefined');
 });
 it('qualifies duplicate slugs and names across the full list, including missing owners', async () => {
  h.workspaces.mockResolvedValue([chosen, other, { ...chosen, id: 'aabbccdd-0000-4000-8000-000000000003', owner_username: undefined }]);
  await mount(); await chooseWorkspace('Roadmap · @bob'); await waitFor(() => expect(filter()).toHaveTextContent('Roadmap · @bob'));
  expect(h.agenda.mock.calls.at(-1)?.[3]).toEqual({ kind: 'workspace', id: secondID });
  await fireEvent.click(filter()); await fireEvent.click(screen.getByRole('menuitem', { name: /Choose a workspace/ }));
  expect(screen.getAllByRole('menuitemradio')).toHaveLength(3); expect(screen.getByRole('menu')).not.toHaveTextContent('undefined');
 });
 it.each(['success', 'not_found'])('ignores an old workspace %s after choosing another scope', async result => {
  let finish!: (value: AgendaResponse) => void; let fail!: (error: unknown) => void;
  const old = new Promise<AgendaResponse>((resolve, reject) => { finish = resolve; fail = reject; });
  await mount(); h.agenda.mockReturnValueOnce(old); await chooseWorkspace(); await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(2));
  await fireEvent.click(filter()); await fireEvent.click(groupItem('My workspaces')); await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(3));
  if (result === 'success') finish(response([row({ item_title: 'Old private item' })])); else fail({ code: 'not_found' });
  await settle(); expect(localStorage.getItem(key)).toBe('mine'); expect(h.agenda).toHaveBeenCalledTimes(3); expect(screen.queryByText('Old private item')).toBeNull();
 });
 it('keeps workspace selection through group management and a generic read failure', async () => {
  localStorage.setItem(key, `workspace:${id}`); await mount();
  await fireEvent.click(filter()); await fireEvent.click(screen.getByRole('menuitem', { name: 'Manage groups…' }));
  const d = screen.getByRole('dialog', { name: 'Workspace groups' });
  await fireEvent.click(within(d).getByRole('button', { name: 'Edit Team' }));
  await fireEvent.click(within(d).getByRole('button', { name: 'Save group' })); await waitFor(() => expect(h.groups).toHaveBeenCalledTimes(2));
  expect(localStorage.getItem(key)).toBe(`workspace:${id}`); expect(h.agenda.mock.calls.every(call => call[3]?.kind === 'workspace')).toBe(true);
  await fireEvent.click(within(d).getByRole('button', { name: 'Done' }));
  h.agenda.mockRejectedValueOnce(new Error('offline')); await fireEvent.click(screen.getByRole('button', { name: 'Today' }));
  await screen.findByText('Could not load this week'); expect(localStorage.getItem(key)).toBe(`workspace:${id}`); expect(filter()).toHaveTextContent('Roadmap');
 });
 it('keeps loaded rows when the active workspace or All is selected again', async () => {
  localStorage.setItem(key, `workspace:${id}`); await mount();
  await chooseWorkspace(); await settle();
  expect(screen.getByText('First item')).toBeTruthy(); expect(h.agenda).toHaveBeenCalledTimes(1);
  await fireEvent.click(filter()); await fireEvent.click(groupItem('All workspaces')); await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(2));
  await fireEvent.click(filter()); await fireEvent.click(groupItem('All workspaces')); await settle();
  expect(screen.getByText('First item')).toBeTruthy(); expect(h.agenda).toHaveBeenCalledTimes(2);
 });
 it('falls back to All once and keeps the groups that arrive after a workspace refusal', async () => {
  localStorage.setItem(key, `workspace:${id}`);
  const groups = deferred<{ groups: typeof workspaceGroups }>(); h.groups.mockReturnValueOnce(groups.promise);
  h.agenda.mockRejectedValueOnce({ code: 'not_found' }).mockResolvedValue(response([]));
  render(Agenda); await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent(unavailable));
  expect(h.agenda).toHaveBeenCalledTimes(2);
  groups.resolve({ groups: workspaceGroups.map(group => group.kind === 'all' ? { ...group, workspace_ids: [id] } : group) }); await settle();
  // One more read, because All's members are now known (the same rule as any group); the refusal itself is not retried.
  expect(h.agenda).toHaveBeenCalledTimes(3); expect(localStorage.getItem(key)).toBe('all');
  // Every read after the refusal is All: no selector (before groups load) or group=all.
  for (const [, , , selection] of h.agenda.mock.calls.slice(1)) expect(selection === undefined || (selection.kind === 'group' && selection.id === 'all')).toBe(true);
  // The groups list that arrived after the fallback is kept: named groups stay selectable.
  await fireEvent.click(filter());
  expect(screen.queryByText('Groups unavailable')).toBeNull();
  expect(screen.getByRole('menuitemradio', { name: /Team/ })).toBeTruthy();
  expect(screen.getByRole('menuitem', { name: 'Manage groups…' })).toBeTruthy();
 });
 it('ignores old lists and refusals after an account switch', async () => {
  localStorage.setItem(key, `workspace:${id}`);
  let fail!: (error: unknown) => void; h.agenda.mockReturnValueOnce(new Promise((_resolve, reject) => { fail = reject; }));
  const list = deferred<typeof chosen[]>(); h.workspaces.mockReturnValueOnce(list.promise);
  render(Agenda); await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(1));
  h.user = { id: 'user-b', timezone: 'UTC' }; h.epoch++; h.signal?.set('auth', 1); await screen.findByText('First item');
  fail({ code: 'not_found' }); list.resolve([other]); await settle();
  expect(localStorage.getItem('pad-agenda-group:user-b')).toBeNull(); expect(filter()).toHaveTextContent('All workspaces'); expect(h.agenda).toHaveBeenCalledTimes(2);
 });
});


describe('independent agenda counts (TASK-4587)', () => {
 it('starts both reads and renders the list while counts are pending', async () => {
  const list = deferred<AgendaResponse>(); const counts = deferred<AgendaResponse>();
  h.agenda.mockReturnValueOnce(list.promise); h.counts.mockReturnValueOnce(counts.promise);
  render(Agenda);
  await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(1));
  expect(h.counts).toHaveBeenCalledTimes(1);
  expect(h.agenda.mock.calls[0].slice(4)).toEqual([['completed'], 'omit']);
  expect(h.counts.mock.calls[0]).toEqual(h.agenda.mock.calls[0].slice(0, 4));
  list.resolve(response());
  expect(await screen.findByText('First item')).toBeTruthy();
  expect(screen.getByText('Loading counts').closest('[aria-busy]')).toHaveAttribute('aria-busy', 'true');
  counts.resolve(response([], { counts: [{ day: '2026-11-05', completed: 3, open: 4, burndown: 4 }] }));
  expect(await screen.findByRole('table', { name: 'Daily counts' })).toBeTruthy();
 });
 it('keeps the list visible when counts fail', async () => {
  h.counts.mockRejectedValueOnce(new Error('counts failed'));
  await mount();
  expect(await screen.findByText('Counts unavailable')).toHaveAttribute('role', 'status');
  expect(screen.getByText('First item')).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull();
 });
 it('ignores counts from an older window', async () => {
  const old = deferred<AgendaResponse>(); h.counts.mockReturnValueOnce(old.promise);
  await mount();
  await fireEvent.click(screen.getByRole('button', { name: 'Month' }));
  await waitFor(() => expect(h.counts).toHaveBeenCalledTimes(2));
  old.resolve(response([], { counts: [{ day: '2026-11-05', completed: 99, open: 99, burndown: 99 }] }));
  await settle();
  expect(screen.queryByRole('table', { name: 'Daily counts' })).toBeNull();
 });
 it('keeps shown counts during a quiet refresh', async () => {
  h.counts.mockResolvedValueOnce(response([], { counts: [{ day: '2026-11-05', completed: 3, open: 4, burndown: 4 }] }));
  await mount();
  expect(await screen.findByRole('table', { name: 'Daily counts' })).toBeTruthy();
  const next = deferred<AgendaResponse>(); h.counts.mockReturnValueOnce(next.promise);
  await fireEvent.click(screen.getByRole('button', { name: 'Done EX-30' }));
  await waitFor(() => expect(h.counts).toHaveBeenCalledTimes(2));
  expect(screen.getByRole('table', { name: 'Daily counts' })).toBeTruthy();
  expect(screen.queryByText('Loading counts')).toBeNull();
  next.resolve(response([], { counts_truncated: true }));
  expect(await screen.findByText('Counts unavailable for this window: too much activity to count.')).toBeTruthy();
 });
});


describe('week strip swipe navigation', () => {
 it.each(['week', 'day'])('%s swipes move the strip and selected period seven days through the existing loader', async mode => {
  localStorage.setItem('pad-agenda-mode:user-a', mode);
  await mount();
  if (mode === 'day') {
   await fireEvent.click(screen.getByRole('button', { name: 'Next day' }));
   await waitFor(() => expect(stripDay('2026-11-06')).toHaveAttribute('aria-pressed', 'true'));
  }
  const calls = h.agenda.mock.calls.length;
  await swipeStrip(screen.getByRole('group', { name: 'Days' }));
  expect(stripDays().map(b => b.dataset.stripDay)).toEqual(['2026-11-12', '2026-11-13', '2026-11-14', '2026-11-15', '2026-11-16', '2026-11-17', '2026-11-18']);
  if (mode === 'day') expect(stripDay('2026-11-13')).toHaveAttribute('aria-pressed', 'true');
  await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(calls + 1));
  expect(h.agenda.mock.calls.at(-1)?.slice(0, 2)).toEqual(mode === 'day'
   ? ['2026-11-13T05:00:00.000Z', '2026-11-14T05:00:00.000Z']
   : ['2026-11-12T05:00:00.000Z', '2026-11-19T05:00:00.000Z']);
  await swipeStrip(screen.getByRole('group', { name: 'Days' }), 80);
  expect(stripDays()[0].dataset.stripDay).toBe('2026-11-05');
  if (mode === 'day') expect(stripDay('2026-11-06')).toHaveAttribute('aria-pressed', 'true');
 });
});


describe('overview arrival after the first current list read (TASK-4593)', () => {
 it('waits for the list, not counts, and never repeats after a quiet reload', async () => {
  const list = deferred<AgendaResponse>();
  const counts = deferred<{ from: string; to: string; tz: string; counts: [] }>();
  h.agenda.mockReturnValueOnce(list.promise);
  h.counts.mockReturnValueOnce(counts.promise);
  render(Agenda);
  expect(h.arrive).not.toHaveBeenCalled();
  await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(1));
  await settle();
  expect(h.counts).toHaveBeenCalledTimes(1);
  expect(h.arrive).not.toHaveBeenCalled();
  list.resolve(response());
  await screen.findByText('First item');
  expect(h.arrive).toHaveBeenCalledExactlyOnceWith('/agenda');
  await fireEvent.click(screen.getByRole('button', { name: 'Done EX-30' }));
  await said('Occurrence marked done.', 'success');
  expect(h.agenda).toHaveBeenCalledTimes(2);
  expect(h.arrive).toHaveBeenCalledTimes(1);
  counts.resolve({ from: '', to: '', tz: 'UTC', counts: [] });
  await settle();
  expect(h.arrive).toHaveBeenCalledTimes(1);
 });
 it('refreshes the overview after the first list rejects', async () => {
  const list = deferred<AgendaResponse>(); h.agenda.mockReturnValueOnce(list.promise);
  render(Agenda);
  await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(1));
  expect(h.arrive).not.toHaveBeenCalled();
  list.reject(new Error('offline'));
  await waitFor(() => expect(h.arrive).toHaveBeenCalledExactlyOnceWith('/agenda'));
 });
 it('skips a superseded read and waits for the next current read', async () => {
  const first = deferred<AgendaResponse>(); const next = deferred<AgendaResponse>();
  h.agenda.mockReturnValueOnce(first.promise).mockReturnValueOnce(next.promise);
  render(Agenda);
  await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(1));
  h.user = { id: 'user-a', timezone: 'UTC' }; h.signal?.set('auth', 1);
  await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(2));
  first.resolve(response()); await settle();
  expect(h.arrive).not.toHaveBeenCalled();
  next.resolve(response());
  await waitFor(() => expect(h.arrive).toHaveBeenCalledExactlyOnceWith('/agenda'));
 });
 it('refreshes the overview again after the identity changes on the page', async () => {
  render(Agenda);
  await waitFor(() => expect(h.arrive).toHaveBeenCalledExactlyOnceWith('/agenda'));
  h.epoch++; h.user = { id: 'user-b', timezone: 'UTC' }; h.signal?.set('auth', 2);
  await waitFor(() => expect(h.agenda).toHaveBeenCalledTimes(2));
  await waitFor(() => expect(h.arrive).toHaveBeenCalledTimes(2));
  expect(h.arrive).toHaveBeenLastCalledWith('/agenda');
 });
 it('does not arrive without a user', async () => {
  h.user = null; render(Agenda); await settle();
  expect(h.agenda).not.toHaveBeenCalled(); expect(h.arrive).not.toHaveBeenCalled();
 });
});

describe('agenda ?day= link (BUG-4569)', () => {
 beforeEach(() => { window.history.replaceState({}, '', '/agenda'); });
 afterEach(() => { window.history.replaceState({}, '', '/agenda'); });
 const open = async (search: string) => { window.history.replaceState({}, '', `/agenda${search}`); render(Agenda); await waitFor(() => expect(h.agenda).toHaveBeenCalled()); await settle(); };
 it('opens Week range on the linked day', async () => {
  await open('?day=2026-11-20');
  expect(screen.getByRole('heading', { name: '20–26 November 2026' })).toBeTruthy();
  expect(h.agenda.mock.calls.every(call => call[0] === '2026-11-20T05:00:00.000Z')).toBe(true);
 });
 it('opens a stored Day range on the linked day, anchoring its strip there', async () => {
  localStorage.setItem('pad-agenda-mode:user-a', 'day');
  await open('?day=2026-11-20');
  expect(screen.getByRole('button', { name: 'Day' })).toHaveAttribute('aria-pressed', 'true');
  expect(screen.getByRole('heading', { name: 'November 20, 2026' })).toBeTruthy();
  expect(h.agenda.mock.lastCall?.slice(0, 2)).toEqual(['2026-11-20T05:00:00.000Z', '2026-11-21T05:00:00.000Z']);
  expect(stripDays()[0].dataset.stripDay).toBe('2026-11-20'); expect(stripDay('2026-11-20')).toHaveAttribute('aria-pressed', 'true');
 });
 it('opens a stored Month range with the linked day selected', async () => {
  localStorage.setItem('pad-agenda-mode:user-a', 'month');
  await open('?day=2026-11-20');
  expect(screen.getByRole('button', { name: 'Month' })).toHaveAttribute('aria-pressed', 'true');
  const selected = [...document.querySelectorAll('[role="gridcell"][aria-selected="true"]')];
  expect(selected).toHaveLength(1);
  expect(selected[0].querySelector('button[data-day]')?.getAttribute('data-day')).toBe('2026-11-20');
 });
 it('opens a stored Month range on the linked day in another month', async () => {
  localStorage.setItem('pad-agenda-mode:user-a', 'month');
  await open('?day=2026-12-03');
  expect(screen.getByRole('heading', { name: 'December 2026' })).toBeTruthy();
 });
 it.each(['2026-02-30', 'nope', '2026-1-5', '2026-11-20x', ''])('ignores an invalid day %j and opens on today', async value => {
  await open(`?day=${value}`);
  expect(screen.getByRole('heading', { name: '5–11 November 2026' })).toBeTruthy();
  expect(h.agenda.mock.calls.every(call => call[0] === '2026-11-05T05:00:00.000Z')).toBe(true);
 });
 it('drops the day from the URL without a new history entry, keeping audience', async () => {
  const before = window.history.length;
  await open('?day=2026-11-20&audience=agents');
  await waitFor(() => expect(window.location.search).toBe('?audience=agents'));
  expect(window.history.length).toBe(before);
  expect(within(screen.getByRole('group', { name: 'Audience' })).getByRole('button', { name: /^Agents / })).toHaveAttribute('aria-pressed', 'true');
  expect(screen.getByRole('heading', { name: '20–26 November 2026' })).toBeTruthy();
 });
});

describe('move scope: this and future occurrences (TASK-4494)', () => {
 const native = () => row({ roles_origin: 'native' });
 const weekly = (extra = {}) => ({ item_ref: 'EX-30', rrule: 'FREQ=WEEKLY', roles: { ...row().roles!, roles_origin: 'native' }, floating: true, next_occurrence: { at: frozenAt, wall: row().wall }, ...extra });
 const successCall = () => h.toast.mock.calls.find(call => call[1] === 'success');
 beforeEach(() => {
  localStorage.setItem('pad-agenda-mode:user-a', 'day');
  h.agenda.mockResolvedValue(response([native()]));
  h.view.mockResolvedValue(weekly());
 });
 async function openMove() { await mount(); const d = await dialog('Move'); await within(d).findByRole('group', { name: 'Apply to' }); return d; }
 async function submitSeries(d: HTMLElement) {
  await fireEvent.click(within(d).getByRole('radio', { name: 'This and future occurrences' })); await fillTime(d);
  await fireEvent.click(within(d).getByRole('button', { name: 'Move target' }));
 }
 it('reads the schedule once on open and sends scope series on preview and move with the series revision, with no Undo', async () => {
  h.preview.mockImplementation((_ws, _ref, body) => Promise.resolve(preview(body.to, { revision: body.scope === 'series' ? 'series-revision' : 'revision-1' })));
  const d = await openMove();
  expect(h.view).toHaveBeenCalledExactlyOnceWith('work', 'EX-30');
  await submitSeries(d);
  await waitFor(() => expect(h.move).toHaveBeenCalledTimes(1));
  expect(h.preview).toHaveBeenCalledExactlyOnceWith('work', 'EX-30', { role: 'target', to: '2026-11-06T14:30:00.000Z', scope: 'series' });
  expect(h.move).toHaveBeenCalledWith('work', 'EX-30', { role: 'target', to: '2026-11-06T14:30:00.000Z', revision: 'series-revision', scope: 'series' });
  await said("This and future occurrences moved to November 6, 2026, 09:30. Their reminders follow the target.", 'success');
  expect(successCall()?.[4]).toBeUndefined(); expect(h.view).toHaveBeenCalledTimes(1);
 });
 it('sends no scope member for This occurrence on a recurring schedule', async () => {
  const d = await openMove(); await fillTime(d);
  await fireEvent.click(within(d).getByRole('button', { name: 'Move target' }));
  await waitFor(() => expect(h.move).toHaveBeenCalledTimes(1));
  expect(h.preview.mock.calls[0][2]).toEqual({ role: 'target', to: '2026-11-06T14:30:00.000Z' });
  expect(h.move.mock.calls[0][2]).toEqual({ role: 'target', to: '2026-11-06T14:30:00.000Z', revision: 'revision-1' });
  await said('Occurrence moved to November 6, 2026, 09:30. Its reminder follows the target.', 'success');
 });
 it('commits a reviewed series move with the same scope', async () => {
  h.preview.mockImplementation((_ws, _ref, body) => Promise.resolve(preview(body.to, { revision: 'series-revision', renegotiates_deadline: true })));
  const d = await openMove(); await submitSeries(d);
  const review = await screen.findByRole('dialog', { name: 'Review move' });
  await fireEvent.input(within(review).getByLabelText('Reason'), { target: { value: 'Agreed' } });
  await fireEvent.click(within(review).getByRole('button', { name: 'Move and change deadline' }));
  await waitFor(() => expect(h.move).toHaveBeenCalledTimes(1));
  expect(h.move.mock.calls[0][2]).toEqual({ role: 'target', to: '2026-11-06T14:30:00.000Z', revision: 'series-revision', reason: 'Agreed', scope: 'series' });
 });
 it('says the series cannot move past the hard deadline on a to/range refusal', async () => {
  h.preview.mockRejectedValue({ code: 'validation_error', message: 'a series move cannot put the target after the hard deadline', details: { field: 'to', code: 'range' } });
  const d = await openMove(); await submitSeries(d);
  expect(await within(d).findByRole('alert')).toHaveTextContent('A series move cannot put the target after the hard deadline.');
  expect(h.move).not.toHaveBeenCalled();
 });
 it('falls back to its own copy when the range refusal has no message', async () => {
  h.preview.mockRejectedValue({ code: 'validation_error', details: { field: 'to', code: 'range' } });
  const d = await openMove(); await submitSeries(d);
  expect(await within(d).findByRole('alert')).toHaveTextContent('This and future occurrences cannot move past the hard deadline.');
 });
 it.each([
  ['a one-off schedule', () => h.view.mockResolvedValue(weekly({ rrule: undefined }))],
  ['an empty rrule', () => h.view.mockResolvedValue(weekly({ rrule: '' }))],
  ['a failed read', () => h.view.mockRejectedValue(new Error('offline'))]
 ])('offers no choice for %s', async (_, setup) => {
  setup(); await mount(); const d = await dialog('Move'); await settle();
  expect(within(d).queryByRole('radio')).toBeNull(); expect(within(d).getByText('The reminder follows the target.')).toBeInTheDocument();
 });
 it('offers no choice and reads nothing on open for a legacy row', async () => {
  h.agenda.mockResolvedValue(response([row({ roles_origin: 'legacy_backfill' })]));
  await mount(); const d = await dialog('Move'); await settle();
  expect(within(d).queryByRole('radio')).toBeNull(); expect(h.view).not.toHaveBeenCalled();
 });
 it('ignores a recurrence read that lands after the dialog closed and reopened', async () => {
  const first = deferred<unknown>(); h.view.mockReturnValueOnce(first.promise).mockResolvedValueOnce(weekly({ rrule: undefined }));
  await mount(); let d = await dialog('Move');
  await fireEvent.click(within(d).getByRole('button', { name: 'Cancel' })); await settle();
  d = await dialog('Move'); await settle(); first.resolve(weekly()); await settle();
  expect(within(d).queryByRole('radio')).toBeNull();
 });
 it('drag and drop always moves only the occurrence, with no scope member', async () => {
  localStorage.setItem('pad-agenda-mode:user-a', 'week');
  await mount(); await drop();
  await waitFor(() => expect(h.move).toHaveBeenCalledTimes(1));
  expect(h.preview.mock.calls.every(call => !('scope' in call[2]))).toBe(true); expect('scope' in h.move.mock.calls[0][2]).toBe(false);
 });
});

describe('agenda: a failed load and the recovery signal', () => {
 beforeEach(() => __resetConnectivityForTests());
 it.each(['day', 'week', 'month'])('loads the failed %s once more and shows the entries', async mode => {
  localStorage.setItem('pad-agenda-mode:user-a', mode);
  h.agenda.mockRejectedValue(new Error('offline')); render(Agenda); await screen.findByText(`Could not load this ${mode}`); await settle();
  const before = h.agenda.mock.calls.length; const asked = h.agenda.mock.lastCall;
  h.agenda.mockResolvedValue(response()); signalRecovered();
  await screen.findAllByText('First item'); await settle();
  expect(h.agenda).toHaveBeenCalledTimes(before + 1); expect(h.agenda.mock.lastCall).toEqual(asked);
 });
 it('leaves a loaded agenda alone', async () => {
  await mount(); await settle(); const before = h.agenda.mock.calls.length;
  signalRecovered(); await settle();
  expect(h.agenda).toHaveBeenCalledTimes(before);
 });
 it('does not ask again after a refusal', async () => {
  h.agenda.mockRejectedValue(Object.assign(new Error('Forbidden'), { code: 'forbidden' }));
  render(Agenda); await screen.findByText(/^Could not load this/); await settle(); const before = h.agenda.mock.calls.length;
  signalRecovered(); await settle();
  expect(h.agenda).toHaveBeenCalledTimes(before);
 });
});
