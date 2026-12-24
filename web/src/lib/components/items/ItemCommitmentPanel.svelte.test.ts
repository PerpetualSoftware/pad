import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { flushSync } from 'svelte';
const h = vi.hoisted(() => ({ get: vi.fn(), gates: vi.fn(), resolve: vi.fn(), create: vi.fn(), update: vi.fn(), dismiss: vi.fn(), subscribe: vi.fn(), auth: { identityEpoch: 0, user: { timezone: 'UTC' } } }));
vi.mock('#lib/api/client.ts', () => ({ api: { getCommitment: h.get, getCommitmentGates: h.gates, resolveCommitment: h.resolve, createCommitment: h.create, updateCommitment: h.update, dismissEndedCommitment: h.dismiss } }));
vi.mock('#lib/stores/auth.svelte.ts', () => ({ authStore: { get identityEpoch() { return h.auth.identityEpoch; }, get user() { return h.auth.user; }, identityFence() { const epoch = h.auth.identityEpoch; return () => epoch === h.auth.identityEpoch; } } }));
vi.mock('#lib/services/sse.svelte.ts', () => ({ sseService: { onItemEvent: h.subscribe } }));
import ItemCommitmentPanel from './ItemCommitmentPanel.svelte';
import { collection, item, view } from '#lib/test/commitmentFixtures.ts';
import type { ItemCommitmentView } from '#lib/types/index.ts';
const props = () => ({ wsSlug: 'work', itemSlug: 'TASK-1', item, collection, onSnapshot: vi.fn(), addDateOpen: false, onAddDateClose: vi.fn() });
beforeEach(() => { vi.resetAllMocks(); h.auth.identityEpoch = 0; h.get.mockResolvedValue(view()); h.gates.mockResolvedValue({ state: 'released', gates: [] }); h.subscribe.mockReturnValue(vi.fn()); vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2031-03-10T12:00:00Z')); });
afterEach(() => { cleanup(); vi.restoreAllMocks(); });
it('renders roles, recurrence, forecast and state and publishes an identity-tagged snapshot', async () => {
 const p = props(); render(ItemCommitmentPanel, p);
 await screen.findByRole('heading', { name: 'When' });
 for (const text of ['Target', 'March 10, 2031', 'every Monday', 'Deadline', 'Still owed', 'Earliest', 'Occupied end', 'Forecast March 12, 2031 · set by Alex', 'Outstanding']) expect(screen.getByText(text)).toBeTruthy();
 expect(screen.getByRole('img', { name: 'Outstanding' })).toBeTruthy();
 expect(p.onSnapshot).toHaveBeenLastCalledWith(expect.objectContaining({ wsSlug: 'work', itemId: item.id, itemSlug: 'TASK-1', authEpoch: 0, view: view() }));
});
it('renders nothing for not_found (404)', async () => {
 h.get.mockRejectedValue({ code: 'not_found' }); const p = props(); const { container } = render(ItemCommitmentPanel, p);
 await waitFor(() => expect(p.onSnapshot).toHaveBeenLastCalledWith(expect.objectContaining({ view: null })));
 expect(container.textContent).toBe('');
});
it('shows unavailable for a server error and retries only the read', async () => {
 h.get.mockRejectedValueOnce({ code: 'internal_error' }); render(ItemCommitmentPanel, props());
 await screen.findByText('Date unavailable'); await fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
 await screen.findByText('every Monday'); expect(h.get).toHaveBeenCalledTimes(2);
});
it.each(['commitment', 'gates'])('publishes a failed snapshot for an initial %s read and clears it on retry', async source => {
 if (source === 'commitment') h.get.mockRejectedValueOnce({ code: 'internal_error' });
 else {
  h.get.mockRejectedValue({ code: 'not_found' });
  h.gates.mockRejectedValueOnce({ code: 'forbidden' });
 }
 const p = props(); render(ItemCommitmentPanel, p);
 await screen.findByText('Date unavailable');
 const target = { wsSlug: 'work', itemId: item.id, itemSlug: 'TASK-1', authEpoch: 0, zone: 'UTC', view: undefined, editable: false };
 expect(p.onSnapshot).toHaveBeenLastCalledWith({ ...target, failed: true });
 const published = p.onSnapshot.mock.calls.length;
 await fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
 await waitFor(() => expect(p.onSnapshot).toHaveBeenLastCalledWith(expect.objectContaining({ view: source === 'commitment' ? view() : null })));
 expect(p.onSnapshot.mock.calls[published][0]).toEqual(target);
 expect(p.onSnapshot.mock.lastCall![0]).not.toHaveProperty('failed');
 expect(screen.queryByText('Date unavailable')).toBeNull();
});
it.each(['commitment', 'gates'])('publishes nothing when a background %s refresh fails with a completed snapshot', async source => {
 if (source === 'gates') h.get.mockRejectedValue({ code: 'not_found' });
 const p = props(); render(ItemCommitmentPanel, p);
 await waitFor(() => expect(p.onSnapshot).toHaveBeenLastCalledWith(expect.objectContaining({ view: source === 'commitment' ? view() : null })));
 const published = p.onSnapshot.mock.calls.length;
 if (source === 'commitment') h.get.mockRejectedValueOnce({ code: 'internal_error' });
 else h.gates.mockRejectedValueOnce({ code: 'internal_error' });
 h.subscribe.mock.calls[0][0]({ type: 'item_updated', item_id: item.id });
 await screen.findByRole('button', { name: 'Retry' });
 expect(p.onSnapshot).toHaveBeenCalledTimes(published);
 expect(p.onSnapshot.mock.calls.some(([s]) => s.failed === true)).toBe(false);
});
it('loads once per item, including after status/title rerenders', async () => {
 const p = props(); const { rerender } = render(ItemCommitmentPanel, p); await screen.findByText('every Monday');
 await rerender({ ...p, item: { ...item, title: 'New title', fields: '{"status":"shipped"}' } });
 await screen.findByText('Outstanding · Item closed'); expect(h.get).toHaveBeenCalledTimes(1);
});
it('discards a late response after switching items', async () => {
 let resolve!: (value: ItemCommitmentView) => void;
 h.get.mockReturnValueOnce(new Promise<ItemCommitmentView>(r => { resolve = r; }));
 const p = props(); const { rerender } = render(ItemCommitmentPanel, p);
 await waitFor(() => expect(h.get).toHaveBeenCalledTimes(1));
 const next = { ...item, id: 'new-item', item_number: 2 };
 h.get.mockResolvedValue(view({ item_id: next.id, rrule: 'FREQ=DAILY' }));
 await rerender({ ...p, item: next, itemSlug: 'TASK-2' }); await screen.findByText('every day');
 resolve(view()); await Promise.resolve(); flushSync();
 expect(screen.queryByText('every Monday')).toBeNull();
 expect(p.onSnapshot).toHaveBeenLastCalledWith(expect.objectContaining({ itemId: next.id, view: expect.objectContaining({ rrule: 'FREQ=DAILY' }) }));
});
it('does not publish after account identity changes or disposal', async () => {
 let resolve!: (value: ItemCommitmentView) => void;
 h.get.mockReturnValueOnce(new Promise<ItemCommitmentView>(r => { resolve = r; }));
 const p = props(); const { unmount } = render(ItemCommitmentPanel, p);
 await waitFor(() => expect(h.get).toHaveBeenCalledTimes(1)); h.auth.identityEpoch++;
 resolve(view()); await Promise.resolve(); flushSync();
 expect(p.onSnapshot.mock.calls.some(([s]) => s.view)).toBe(false);
 await unmount();
});
it('refreshes for matching item_updated events only and coalesces a burst', async () => {
 render(ItemCommitmentPanel, props()); await screen.findByText('every Monday');
 const event = h.subscribe.mock.calls[0][0];
 event({ type: 'item_updated', item_id: 'other' });
 event({ type: 'item_updated', item_id: item.id }); event({ type: 'item_updated', item_id: item.id });
 await waitFor(() => expect(h.get).toHaveBeenCalledTimes(2));
});
it('keeps specific dates expandable and date-only values out of timezone conversion', async () => {
 h.get.mockResolvedValue(view({ rrule: undefined, rdates: ['2031-03-12'], exdates: ['2031-03-13'] }));
 render(ItemCommitmentPanel, props()); await screen.findByText('specific dates');
 expect(screen.getByText('Additional dates').closest('details')).toHaveTextContent('2031-03-12');
 expect(screen.getByText('Excluded dates').closest('details')).toHaveTextContent('2031-03-13');
});
it('keeps the shown view while an item_updated refresh is in flight', async () => {
 const p = props(); render(ItemCommitmentPanel, p); await screen.findByText('every Monday');
 const published = p.onSnapshot.mock.calls.length;
 let resolve!: (value: ItemCommitmentView) => void;
 h.get.mockReturnValueOnce(new Promise<ItemCommitmentView>(r => { resolve = r; }));
 h.subscribe.mock.calls[0][0]({ type: 'item_updated', item_id: item.id });
 await waitFor(() => expect(h.get).toHaveBeenCalledTimes(2));
 flushSync();
 expect(screen.getByText('every Monday')).toBeTruthy();
 expect(p.onSnapshot.mock.calls.slice(published).some(([s]) => s.view === undefined)).toBe(false);
 resolve(view({ rrule: 'FREQ=DAILY' })); await screen.findByText('every day');
});
it('keeps the view but offers Retry when a background refresh fails', async () => {
 render(ItemCommitmentPanel, props()); await screen.findByText('every Monday');
 h.get.mockRejectedValueOnce({ code: 'internal_error' });
 h.subscribe.mock.calls[0][0]({ type: 'item_updated', item_id: item.id });
 await screen.findByText(/Couldn't refresh these dates/);
 expect(screen.getByText('every Monday')).toBeTruthy();
 h.get.mockResolvedValueOnce(view({ rrule: 'FREQ=DAILY' }));
 await fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
 await screen.findByText('every day'); expect(screen.queryByText(/Couldn't refresh/)).toBeNull();
});
it('renders no section for an editor without a commitment (no layout shift) and publishes the editable snapshot', async () => {
 h.get.mockRejectedValue({ code: 'not_found' }); h.gates.mockResolvedValue({ state: 'released', gates: [], editable: true });
 const p = props(); const { container } = render(ItemCommitmentPanel, p);
 await waitFor(() => expect(p.onSnapshot).toHaveBeenLastCalledWith(expect.objectContaining({ view: null, editable: true, gates: { state: 'released', gates: [], editable: true } })));
 flushSync();
 expect(h.gates).toHaveBeenCalledTimes(1); expect(h.gates).toHaveBeenCalledWith('work', 'TASK-1');
 expect(screen.queryByRole('heading', { name: 'When' })).toBeNull();
 expect(screen.queryByRole('button', { name: /Add date/ })).toBeNull();
 expect(screen.queryByText('No date')).toBeNull();
 expect(container.querySelector('section')).toBeNull();
 // Closed dialogs leave only inter-element whitespace, which a grid ignores.
 expect(container.textContent?.trim()).toBe('');
 expect(container.querySelectorAll('button, h3, p:not(.sr-only)')).toHaveLength(0);
});
it('opens the Add date dialog through the addDateOpen prop and closes it through onAddDateClose', async () => {
 h.get.mockRejectedValue({ code: 'not_found' }); h.gates.mockResolvedValue({ state: 'released', gates: [], editable: true });
 const p = props(); const { rerender } = render(ItemCommitmentPanel, p);
 await waitFor(() => expect(p.onSnapshot).toHaveBeenLastCalledWith(expect.objectContaining({ view: null, editable: true })));
 expect(screen.queryByRole('dialog')).toBeNull();
 await rerender({ ...p, addDateOpen: true });
 await screen.findByRole('dialog'); expect(screen.getByLabelText('Target date')).toBeTruthy();
 await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
 expect(p.onAddDateClose).toHaveBeenCalled();
});
it.each([[false], [undefined]])('shows readers nothing without a commitment (editable %s)', async editable => {
 h.get.mockRejectedValue({ code: 'not_found' }); h.gates.mockResolvedValue({ state: 'waiting', gates: [], ...(editable === undefined ? {} : { editable }) });
 const p = props(); const { container } = render(ItemCommitmentPanel, p);
 await waitFor(() => expect(p.onSnapshot).toHaveBeenLastCalledWith(expect.objectContaining({ view: null, editable: false })));
 expect(container.textContent).toBe('');
});
it('shows unavailable, not Add date, when the no-schedule gates read fails', async () => {
 h.get.mockRejectedValue({ code: 'not_found' }); h.gates.mockRejectedValueOnce({ code: 'forbidden' });
 const p = props(); render(ItemCommitmentPanel, p);
 await screen.findByText('Date unavailable');
 expect(p.onSnapshot.mock.calls.some(([s]) => s.view === null)).toBe(false);
 h.gates.mockResolvedValueOnce({ state: 'released', gates: [], editable: true });
 await fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
 await waitFor(() => expect(p.onSnapshot).toHaveBeenLastCalledWith(expect.objectContaining({ view: null, editable: true })));
 flushSync(); expect(screen.queryByText('Date unavailable')).toBeNull();
});
it('adds a date, closes through onAddDateClose, re-reads and announces it once', async () => {
 h.get.mockRejectedValueOnce({ code: 'not_found' }); h.gates.mockResolvedValue({ state: 'released', gates: [], editable: true }); h.create.mockResolvedValue(view());
 h.get.mockResolvedValue(view({ editable: true }));
 const p = props(); const { rerender } = render(ItemCommitmentPanel, p);
 await waitFor(() => expect(p.onSnapshot).toHaveBeenLastCalledWith(expect.objectContaining({ view: null, editable: true })));
 const close = vi.fn(() => { void rerender({ ...p, onAddDateClose: close, addDateOpen: false }); });
 await rerender({ ...p, onAddDateClose: close, addDateOpen: true });
 await fireEvent.input(await screen.findByLabelText('Target date'), { target: { value: '2031-03-10' } });
 await fireEvent.click(screen.getByRole('button', { name: 'Add date' }));
 await screen.findByText('every Monday');
 expect(close).toHaveBeenCalled();
 expect(screen.getAllByText('Date added.')).toHaveLength(1);
 expect(screen.queryByRole('dialog')).toBeNull();
});
it('keeps the live region mounted and visually hidden while the section is empty', async () => {
 h.get.mockRejectedValueOnce({ code: 'not_found' }); h.gates.mockResolvedValue({ state: 'released', gates: [], editable: true });
 const p = props(); const { container } = render(ItemCommitmentPanel, p);
 await waitFor(() => expect(p.onSnapshot).toHaveBeenLastCalledWith(expect.objectContaining({ view: null })));
 flushSync();
 const live = container.querySelector('[aria-live="polite"]');
 expect(live).not.toBeNull(); expect(live!.classList.contains('sr-only')).toBe(true);
 expect(live!.closest('section')).toBeNull();
});
it('shows occurrence actions to an editor and re-reads only the commitment after one', async () => {
 h.get.mockResolvedValue(view({ editable: true })); h.resolve.mockResolvedValue({ commitment: view(), resolution: { occurrence_at: '', state: 'done', missed_recorded: 0 } });
 render(ItemCommitmentPanel, props());
 await fireEvent.click(await screen.findByRole('button', { name: 'Done TASK-1' }));
 await waitFor(() => expect(h.get).toHaveBeenCalledTimes(3));
 expect(h.resolve).toHaveBeenCalledTimes(1); expect(h.gates).not.toHaveBeenCalled();
 await screen.findByText('Occurrence marked done.');
});
it('re-enables the actions once the re-read lands, even when the occurrence is unchanged (a snooze keeps it)', async () => {
 h.get.mockResolvedValue(view({ editable: true })); h.resolve.mockResolvedValue({ commitment: view(), resolution: { occurrence_at: '', state: 'done', missed_recorded: 0 } });
 render(ItemCommitmentPanel, props());
 await fireEvent.click(await screen.findByRole('button', { name: 'Done TASK-1' }));
 await screen.findByText('Occurrence marked done.');
 await waitFor(() => expect((screen.getByRole('button', { name: 'Done TASK-1' }) as HTMLButtonElement).disabled).toBe(false));
});
it('offers an editor no writes while the host is read-only (a peeking master), and no Add date dialog', async () => {
 h.get.mockResolvedValue(view({ editable: true })); render(ItemCommitmentPanel, { ...props(), readOnly: true, addDateOpen: true });
 await screen.findByText('every Monday');
 expect(screen.queryByRole('button', { name: 'Done TASK-1' })).toBeNull(); expect(screen.queryByRole('dialog')).toBeNull();
 expect(document.querySelector('[data-agenda-actions]')).toBeNull();
});
it.each([[{}], [{ editable: false }]])('shows a reader no buttons and no dialogs (%j)', async extra => {
 h.get.mockResolvedValue(view(extra)); render(ItemCommitmentPanel, props());
 await screen.findByText('every Monday');
 expect(screen.queryByRole('button')).toBeNull(); expect(screen.queryByRole('dialog')).toBeNull();
 expect(document.querySelector('[data-agenda-actions]')).toBeNull();
});
it.each([
 ['a closed item', {}, { fields: '{"status":"shipped"}' }],
 ['an ended schedule', { ended_at: '2031-03-09', next_occurrence: undefined }, {}],
 ['a schedule error', { error_code: 'bad_rule' }, {}]
])('shows no occurrence actions for %s', async (_name, extra, itemExtra) => {
 h.get.mockResolvedValue(view({ editable: true, ...extra })); render(ItemCommitmentPanel, { ...props(), item: { ...item, ...itemExtra } });
 await screen.findByRole('heading', { name: 'When' });
 expect(screen.queryByRole('button', { name: 'Done TASK-1' })).toBeNull();
});
const offsets = { target_days: 0, target_secs: 0, earliest_days: null, earliest_secs: null, deadline_days: null, deadline_secs: null, occupied_days: null, occupied_secs: null };
it.each([
 ['an editor with stored offsets', { editable: true, role_offsets: offsets }, {}, {}, true],
 ['no role_offsets', { editable: true }, {}, {}, false],
 ['a reader', { editable: false, role_offsets: offsets }, {}, {}, false],
 ['a read-only host', { editable: true, role_offsets: offsets }, {}, { readOnly: true }, false],
 ['a closed item', { editable: true, role_offsets: offsets }, { fields: '{"status":"shipped"}' }, {}, false],
 ['an ended schedule', { editable: true, ended_at: '2031-03-09', next_occurrence: undefined }, {}, {}, false]
])('offers Edit for %s: %s', async (_name, extra, itemExtra, propExtra, shown) => {
 h.get.mockResolvedValue(view(extra)); render(ItemCommitmentPanel, { ...props(), item: { ...item, ...itemExtra }, ...propExtra });
 await screen.findByRole('heading', { name: 'When' });
 expect(!!screen.queryByRole('button', { name: 'Edit' })).toBe(shown);
});
it.each([true, false])('keeps overflow last after Done and optional Edit (offsets=%s)', async withOffsets => {
 h.get.mockResolvedValue(view({ editable: true, ...(withOffsets ? { role_offsets: offsets } : {}) }));
 const { container } = render(ItemCommitmentPanel, props());
 await screen.findByRole('button', { name: /^Done / });
 const row = container.querySelector<HTMLElement>('.occurrence-actions')!;
 const controls = within(row).getAllByRole('button');
 expect(controls.map(button => button.classList.contains('agenda-row-menu') ? '⋯' : button.textContent?.trim()))
  .toEqual(withOffsets ? ['Done', 'Edit', '⋯'] : ['Done', '⋯']);
 expect(controls.at(-1)).toHaveAttribute('aria-haspopup', 'menu');
});
it('renders Edit as a compact sibling of Done, not a boxed panel button', async () => {
 h.get.mockResolvedValue(view({ editable: true, role_offsets: offsets })); render(ItemCommitmentPanel, props());
 const edit = await screen.findByRole('button', { name: 'Edit' });
 expect(edit.classList.contains('btn')).toBe(true); expect(edit.classList.contains('sm')).toBe(true);
 expect(edit.classList.contains('btn')).toBe(screen.getByRole('button', { name: /^Done / }).classList.contains('btn'));
});
it('saves an edit, closes the dialog, re-reads once and announces it', async () => {
 h.get.mockResolvedValue(view({ editable: true, role_offsets: offsets })); h.update.mockResolvedValue(view());
 render(ItemCommitmentPanel, props());
 await fireEvent.click(await screen.findByRole('button', { name: 'Edit' }));
 await fireEvent.input(await screen.findByLabelText('Target date'), { target: { value: '2031-03-17' } });
 await fireEvent.click(screen.getByRole('button', { name: 'Save' }));
 await screen.findByText('Date updated.');
 expect(h.update).toHaveBeenCalledWith('work', 'TASK-1', { dtstart: '2031-03-17T00:30:00' });
 // The initial read, the pre-write fence, and one refresh.
 expect(h.get).toHaveBeenCalledTimes(3);
 expect(screen.queryByRole('dialog')).toBeNull();
});
it.each([
 ['a recurring native schedule', {}, true],
 ['a one-off schedule', { rrule: undefined }, false],
 ['a legacy row', { roles: { ...view().roles, deadline: null, deadline_behavior: null, roles_origin: 'legacy_backfill' as const } }, false]
])('offers the move scope choice for %s: %s', async (_, extra, shown) => {
 h.get.mockResolvedValue(view({ editable: true, ...extra })); render(ItemCommitmentPanel, props());
 await fireEvent.click(await screen.findByRole('button', { name: 'Actions TASK-1' }));
 await fireEvent.click(screen.getByRole('menuitem', { name: 'Move target…' }));
 const dialog = screen.getByRole('dialog', { name: 'Move target' });
 expect(!!dialog.querySelector('fieldset')).toBe(shown);
 expect(screen.queryAllByRole('radio')).toHaveLength(shown ? 2 : 0);
});
const ended = { editable: true, ended_at: '2031-03-09', next_occurrence: undefined };
const dismissName = 'Dismiss from Outstanding';
it('dismisses an ended schedule on an open item, re-reads it and announces that the item stays open', async () => {
 h.get.mockResolvedValue(view(ended)); h.dismiss.mockResolvedValue({ commitment: view() });
 render(ItemCommitmentPanel, props());
 const button = await screen.findByRole('button', { name: dismissName });
 expect(screen.getByText(/item stays open/i)).toBeTruthy();
 h.get.mockResolvedValue(view({ ...ended, ended_dismissed_at: '2031-03-10T12:00:00Z' }));
 await fireEvent.click(button);
 await screen.findByText('Dismissed. The item stays open.');
 expect(h.dismiss).toHaveBeenCalledTimes(1); expect(h.dismiss).toHaveBeenCalledWith('work', 'TASK-1');
 expect(h.get).toHaveBeenCalledTimes(2);
 await waitFor(() => expect(screen.queryByRole('button', { name: dismissName })).toBeNull());
 expect(screen.queryByRole('alert')).toBeNull();
});
it.each([
 ['already dismissed', { ...ended, ended_dismissed_at: '2031-03-10T12:00:00Z' }, {}, {}],
 ['a closed item', ended, { fields: '{"status":"shipped"}' }, {}],
 ['a reader', { ...ended, editable: false }, {}, {}],
 ['a read-only host', ended, {}, { readOnly: true }],
 ['a live schedule', { editable: true }, {}, {}]
])('offers no Dismiss for %s', async (_name, extra, itemExtra, propExtra) => {
 h.get.mockResolvedValue(view(extra)); render(ItemCommitmentPanel, { ...props(), item: { ...item, ...itemExtra }, ...propExtra });
 await screen.findByRole('heading', { name: 'When' });
 expect(screen.queryByRole('button', { name: dismissName })).toBeNull();
});
it.each([['not_ended'], ['not_found']])('re-reads without an error when the dismiss answers %s', async code => {
 h.get.mockResolvedValue(view(ended)); h.dismiss.mockRejectedValue({ code });
 render(ItemCommitmentPanel, props());
 await fireEvent.click(await screen.findByRole('button', { name: dismissName }));
 await waitFor(() => expect(h.get).toHaveBeenCalledTimes(2));
 expect(screen.queryByRole('alert')).toBeNull();
});
it.each([
 ['forbidden', 'You can no longer change this item.'],
 ['permission_denied', 'You can no longer change this item.'],
 ['internal_error', 'Could not dismiss this. Try again.']
])('shows the dismiss failure for %s', async (code, copy) => {
 h.get.mockResolvedValue(view(ended)); h.dismiss.mockRejectedValue({ code });
 render(ItemCommitmentPanel, props());
 await fireEvent.click(await screen.findByRole('button', { name: dismissName }));
 expect((await screen.findByRole('alert')).textContent).toBe(copy);
 expect(h.get).toHaveBeenCalledTimes(1);
 expect((screen.getByRole('button', { name: dismissName }) as HTMLButtonElement).disabled).toBe(false);
});
it('drops a dismiss failure once a refresh shows the schedule dismissed elsewhere', async () => {
 h.get.mockResolvedValue(view(ended)); h.dismiss.mockRejectedValue({ code: 'internal_error' });
 render(ItemCommitmentPanel, props());
 await fireEvent.click(await screen.findByRole('button', { name: dismissName }));
 await screen.findByRole('alert');
 h.get.mockResolvedValue(view({ ...ended, ended_dismissed_at: '2031-03-10T12:00:00Z' }));
 h.subscribe.mock.calls[0][0]({ type: 'item_updated', item_id: item.id });
 await waitFor(() => expect(screen.queryByRole('button', { name: dismissName })).toBeNull());
 expect(screen.queryByRole('alert')).toBeNull();
});
it('makes one dismiss call for a double click while it is pending', async () => {
 h.get.mockResolvedValue(view(ended));
 let resolve!: (value: { commitment: ItemCommitmentView }) => void;
 h.dismiss.mockReturnValue(new Promise(r => { resolve = r; }));
 render(ItemCommitmentPanel, props());
 const button = await screen.findByRole('button', { name: dismissName });
 await fireEvent.click(button); await fireEvent.click(button);
 expect(h.dismiss).toHaveBeenCalledTimes(1); expect((button as HTMLButtonElement).disabled).toBe(true);
 resolve({ commitment: view() });
 await screen.findByText('Dismissed. The item stays open.');
 expect(h.dismiss).toHaveBeenCalledTimes(1);
});
it('drops a late dismiss failure once the panel has switched items', async () => {
 h.get.mockResolvedValue(view(ended));
 let reject!: (error: unknown) => void;
 h.dismiss.mockReturnValue(new Promise((_, r) => { reject = r; }));
 const p = props(); const { rerender } = render(ItemCommitmentPanel, p);
 await fireEvent.click(await screen.findByRole('button', { name: dismissName }));
 const next = { ...item, id: 'new-item', item_number: 2 };
 h.get.mockResolvedValue(view({ ...ended, item_id: next.id, rrule: 'FREQ=DAILY' }));
 await rerender({ ...p, item: next, itemSlug: 'TASK-2' }); await screen.findByText('every day');
 reject({ code: 'internal_error' }); await Promise.resolve(); await Promise.resolve(); flushSync();
 expect(screen.queryByRole('alert')).toBeNull();
 expect((screen.getByRole('button', { name: dismissName }) as HTMLButtonElement).disabled).toBe(false);
});
