import { afterEach, beforeEach, expect, it, vi } from 'vitest';

const h = vi.hoisted(() => ({
 needs: vi.fn(), agenda: vi.fn(), completed: vi.fn(), reset: () => {},
 userId: 'user-a', zone: 'UTC', epoch: 0
}));
vi.mock('#lib/api/client.ts', () => ({ api: { needs: { list: h.needs }, getMyAgenda: h.agenda, getMyCompleted: h.completed } }));
vi.mock('./auth.svelte', () => ({ authStore: {
 get userId() { return h.userId; }, get user() { return { timezone: h.zone }; },
 identityFence: () => { const epoch = h.epoch; return () => epoch === h.epoch; },
 onIdentityChange: (reset: () => void) => { h.reset = reset; return () => {}; }
} }));
import { homeOverview } from './homeOverview.svelte';

function deferred() {
 let resolve!: (value: { entries: []; priority_list: [] }) => void;
 const promise = new Promise<{ entries: []; priority_list: [] }>(r => { resolve = r; });
 return { promise, resolve: () => resolve({ entries: [], priority_list: [] }) };
}
function expectReads(count: number) {
 expect(h.needs).toHaveBeenCalledTimes(count);
 expect(h.agenda).toHaveBeenCalledTimes(count);
}
beforeEach(() => {
 h.reset(); vi.resetAllMocks(); h.userId = 'user-a'; h.zone = 'UTC'; h.epoch = 0;
 vi.useFakeTimers({ toFake: ['Date'] }); vi.setSystemTime(new Date('2026-11-13T14:00:00Z'));
 h.needs.mockResolvedValue({ rows: [], total: 0, hidden: 0, workspaces: [] });
 h.agenda.mockResolvedValue({ entries: [], priority_list: [] });
 h.completed.mockResolvedValue(counted(0));
});
const counted = (total: number) => ({ complete: true, total, entries: [] });
/** Lets the count's own promise chain run: load() does not wait for it. */
const settle = () => new Promise(resolve => setTimeout(resolve, 0));
afterEach(() => vi.useRealTimers());

it('returns the same pending promise on arrival and refetches after it settles', async () => {
 const read = deferred(); h.agenda.mockReturnValueOnce(read.promise);
 const pending = homeOverview.load('/');
 expect(homeOverview.arrive('/')).toBe(pending);
 await Promise.resolve(); expectReads(1);
 read.resolve(); await pending;
 await homeOverview.arrive('/'); expectReads(2);
});
it('force-refetches during a pending load, whose settlement cannot clear the latest marker', async () => {
 const first = deferred(); const next = deferred();
 h.agenda.mockReturnValueOnce(first.promise).mockReturnValueOnce(next.promise);
 const pending = homeOverview.load('/');
 const forced = homeOverview.load('/', true);
 expect(forced).not.toBe(pending);
 await Promise.resolve(); expectReads(2);
 first.resolve(); await pending;
 expect(homeOverview.arrive('/')).toBe(forced);
 next.resolve(); await forced;
 await homeOverview.arrive('/'); expectReads(3);
});
it.each(['path', 'user', 'zone', 'today'])('refetches when the %s key changes during a pending load', async key => {
 const read = deferred(); h.agenda.mockReturnValueOnce(read.promise);
 const pending = homeOverview.load('/');
 if (key === 'user') h.userId = 'user-b';
 if (key === 'zone') h.zone = 'Europe/Berlin';
 if (key === 'today') vi.setSystemTime(new Date('2026-11-14T14:00:00Z'));
 const arrival = homeOverview.arrive(key === 'path' ? '/needs' : '/');
 expect(arrival).not.toBe(pending);
 await arrival; expectReads(2);
 read.resolve(); await pending;
});
it('clears the in-flight marker on identity reset even for the same key', async () => {
 const read = deferred(); h.agenda.mockReturnValueOnce(read.promise);
 const pending = homeOverview.load('/');
 h.epoch++; h.reset();
 const arrival = homeOverview.arrive('/');
 expect(arrival).not.toBe(pending);
 await arrival; expectReads(2);
 read.resolve(); await pending;
});
it('refetches on arrival after a failed read has settled', async () => {
 h.agenda.mockRejectedValueOnce(new Error('offline'));
 await homeOverview.load('/');
 expect(homeOverview.error).not.toBe('');
 await homeOverview.arrive('/'); expectReads(2);
 expect(homeOverview.error).toBe('');
});
it('an older forced load that resolves last does not overwrite the newer one', async () => {
 const older = deferred(); const newer = deferred();
 h.agenda.mockReturnValueOnce(older.promise).mockReturnValueOnce(newer.promise);
 h.needs.mockResolvedValueOnce({ rows: [], total: 1, hidden: 0, workspaces: [] })
  .mockResolvedValueOnce({ rows: [], total: 2, hidden: 0, workspaces: [] });
 const first = homeOverview.load('/', true);
 const second = homeOverview.load('/', true);
 await Promise.resolve(); expectReads(2);
 newer.resolve(); await second;
 expect(homeOverview.needs?.total).toBe(2);
 expect(homeOverview.loading).toBe(false);
 older.resolve(); await first;
 expect(homeOverview.needs?.total).toBe(2);
 expect(homeOverview.loading).toBe(false);
});
it('an older forced load that resolves first leaves loading set until the newer one lands', async () => {
 const older = deferred(); const newer = deferred();
 h.agenda.mockReturnValueOnce(older.promise).mockReturnValueOnce(newer.promise);
 h.needs.mockResolvedValueOnce({ rows: [], total: 1, hidden: 0, workspaces: [] })
  .mockResolvedValueOnce({ rows: [], total: 2, hidden: 0, workspaces: [] });
 const first = homeOverview.load('/', true);
 const second = homeOverview.load('/', true);
 older.resolve(); await first;
 expect(homeOverview.loading).toBe(true);
 newer.resolve(); await second;
 expect(homeOverview.needs?.total).toBe(2);
 expect(homeOverview.loading).toBe(false);
});

it('counts today on its own and asks the week read for no events', async () => {
 h.zone = 'America/Los_Angeles'; h.completed.mockResolvedValue(counted(612));
 expect(homeOverview.completedToday).toBeNull();
 await homeOverview.load('/'); await settle();
 expect(homeOverview.completedToday).toBe(612);
 expect(h.completed.mock.calls).toEqual([['2026-11-13T08:00:00.000Z', '2026-11-14T08:00:00.000Z', 'America/Los_Angeles']]);
 expect(h.agenda.mock.calls[0].slice(3)).toEqual([undefined, [], 'omit']);
});
it('sends a real zero through as zero', async () => {
 await homeOverview.load('/'); await settle();
 expect(homeOverview.completedToday).toBe(0);
});
it.each([
 ['fails', () => Promise.reject(new Error('offline'))],
 ['is cut', () => Promise.resolve({ complete: false, entries: [] })],
])('has no number and no page error when the count %s', async (_, answer) => {
 h.completed.mockResolvedValueOnce(counted(4)); await homeOverview.load('/'); await settle();
 expect(homeOverview.completedToday).toBe(4);
 h.completed.mockImplementationOnce(answer);
 await homeOverview.load('/', true); await settle();
 expect(homeOverview.completedToday).toBeNull();
 expect(homeOverview.error).toBe(''); expect(homeOverview.agenda).not.toBeNull(); expect(homeOverview.needs).not.toBeNull();
});
it('does not hold the overview up for a slow count', async () => {
 h.completed.mockReturnValueOnce(new Promise(() => {}));
 await homeOverview.load('/');
 expect(homeOverview.loading).toBe(false); expect(homeOverview.agenda).not.toBeNull(); expect(homeOverview.completedToday).toBeNull();
});
it('keeps the old number through a forced reload, and only the latest answer replaces it', async () => {
 h.completed.mockResolvedValueOnce(counted(3)); await homeOverview.load('/'); await settle();
 let first!: (value: unknown) => void; let second!: (value: unknown) => void;
 h.completed.mockReturnValueOnce(new Promise(r => { first = r; })).mockReturnValueOnce(new Promise(r => { second = r; }));
 await homeOverview.load('/', true); await homeOverview.load('/', true);
 expect(homeOverview.completedToday).toBe(3);
 second(counted(5)); await settle(); expect(homeOverview.completedToday).toBe(5);
 first(counted(4)); await settle(); expect(homeOverview.completedToday).toBe(5);
});
it('clears the count on an identity change, and drops the previous person’s answer', async () => {
 h.completed.mockResolvedValueOnce(counted(3)); await homeOverview.load('/'); await settle();
 let late!: (value: unknown) => void;
 h.completed.mockReturnValueOnce(new Promise(r => { late = r; }));
 await homeOverview.load('/', true);
 h.epoch++; h.reset();
 expect(homeOverview.completedToday).toBeNull();
 late(counted(9)); await settle();
 expect(homeOverview.completedToday).toBeNull();
});
it('never shows yesterday’s number as today’s', async () => {
 h.completed.mockResolvedValueOnce(counted(3)); await homeOverview.load('/'); await settle();
 vi.setSystemTime(new Date('2026-11-14T00:30:00Z'));
 h.completed.mockReturnValueOnce(new Promise(() => {}));
 await homeOverview.load('/');
 expect(homeOverview.completedToday).toBeNull();
});
it('reads the rows of the day it counted, and rejects a cut answer', async () => {
 await homeOverview.load('/'); await settle();
 vi.setSystemTime(new Date('2026-11-14T00:30:00Z'));
 const rows = [{ item_ref: 'TASK-1' }];
 h.completed.mockResolvedValueOnce({ complete: true, total: 1, entries: rows });
 expect(await homeOverview.loadCompletedToday()).toEqual(rows);
 expect(h.completed).toHaveBeenLastCalledWith('2026-11-13T00:00:00.000Z', '2026-11-14T00:00:00.000Z', 'UTC', 500);
 h.completed.mockResolvedValueOnce({ complete: false, entries: [] });
 await expect(homeOverview.loadCompletedToday()).rejects.toThrow();
});
