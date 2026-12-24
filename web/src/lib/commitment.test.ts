import { describe, expect, it } from 'vitest';
import { buildCommitmentCreate, buildCommitmentEdit, COMMITMENT_RECURRENCES, commitmentAgendaEntry, commitmentDisplayState, describeDependent, describeGate, describeLinkOffset, describeRecurrence, editStateFromView, offsetWall, wallOffset, type CommitmentEditState } from './commitment';
import { collection, gate, item, link, otherId, view } from './test/commitmentFixtures';
import type { ItemCommitmentView } from '#lib/types/index.ts';

const now = new Date('2031-03-10T12:00:00Z');
describe('recurrence', () => {
 it.each([
  ['FREQ=DAILY', 'every day', '1 day after completion'],
  ['FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR', 'every weekday', 'every weekday after completion'],
  ['FREQ=WEEKLY', 'every Monday', '1 week after completion'],
  ['FREQ=WEEKLY;INTERVAL=2', 'every other Monday', '2 weeks after completion'],
  ['FREQ=MONTHLY', 'every month', '1 month after completion'],
  ['FREQ=MONTHLY;BYMONTHDAY=-1', 'last day of every month', 'last day of every month after completion'],
  ['FREQ=MONTHLY;INTERVAL=3', 'every 3 months', '3 months after completion'],
  ['FREQ=YEARLY', 'every year', '1 year after completion']
 ])('%s preserves its cadence and completion anchor', (rrule, calendar, completion) => {
  expect(describeRecurrence(view({ rrule }))).toBe(calendar);
  expect(describeRecurrence(view({ rrule, anchor: 'completion' }))).toBe(completion);
 });
 it('uses the seed wall date, even when its instant is on Sunday', () => {
  expect(describeRecurrence(view())).toBe('every Monday');
  expect(describeRecurrence(view({ dtstart: '2031-03-10T00:30:00+14:00' }))).toBe('every Monday');
 });
 it('distinguishes once and specific dates and preserves unknown constraints', () => {
  expect(describeRecurrence(view({ rrule: undefined }))).toBe('once');
  expect(describeRecurrence(view({ rrule: undefined, rdates: ['2031-03-12'] }))).toBe('specific dates');
  const rrule = 'FREQ=WEEKLY;BYDAY=MO;COUNT=4';
  expect(describeRecurrence(view({ rrule }))).toBe(rrule);
 });
});
describe('display state', () => {
 it.each([
  [{ error_code: 'bad_rule' }, 'Date unavailable'],
  [{ next_occurrence: undefined }, 'Date unavailable'],
  [{ ended_at: '2031-03-09', last_resolution: { state: 'done', can_reopen: false } }, 'Done · schedule ended'],
  [{ ended_at: '2031-03-09' }, 'Ended'],
  [{ ended_at: '2031-03-09', last_resolution: { state: 'skip', can_reopen: false } }, 'Ended'],
  [{ snoozed_until: '2031-03-11T00:00:00Z', missed_count: 2 }, 'Snoozed'],
  [{ missed_count: 2 }, 'Outstanding'],
  [{ stale: true }, 'Outstanding'],
  [{ next_occurrence: { at: '', wall: '', state: 'acknowledged' as const } }, 'Outstanding · acknowledged'],
  [{}, 'Outstanding'],
  [{ snoozed_until: now.toISOString() }, 'Outstanding']
 ])('chooses primary for %j', (extra, primary) => {
  expect(commitmentDisplayState(view(extra), now).primary).toBe(primary);
 });
 it('keeps missed, acknowledged, stale and last-resolution annotations while snoozed', () => {
  const next_occurrence = { at: '', wall: '', state: 'acknowledged' as const, acknowledged_at: '2031-03-09T12:00:00Z', acknowledged_by: { user_id: 'user', name: 'Alex', actor: 'user' as const } };
  const state = commitmentDisplayState(view({ next_occurrence, snoozed_until: '2031-03-11', missed_count: 3, missed_truncated: true, stale: true, last_resolution: { state: 'done', can_reopen: false } }), now);
  expect(state.annotations).toEqual(expect.arrayContaining(['Outstanding · acknowledged', 'Missed: at least 3 later occurrences', 'Behind schedule', 'Last occurrence done']));
  expect(state.acknowledgedAt).toBe(next_occurrence.acknowledged_at);
  expect(state.acknowledgedBy).toEqual(next_occurrence.acknowledged_by);
 });
 it('does not invent counts or lapse history; labels closed items independently', () => {
  expect(commitmentDisplayState(view({ stale: true }), now).annotations).toEqual(['Behind schedule']);
  expect(commitmentDisplayState(view({ ended_at: '2031-03-09', last_resolution: { state: 'skip', can_reopen: false } }), now).annotations).toEqual(['Last occurrence skipped']);
  expect(commitmentDisplayState(view({ last_resolution: { state: 'skip', can_reopen: false } }), now).annotations).toContain('Last occurrence skipped');
  expect(commitmentDisplayState(view({ ended_at: '2031-03-09', last_resolution: { can_reopen: false } }), now).primary).toBe('Ended');
  expect(commitmentDisplayState({ ...view(), itemClosed: true }, now).primary).toBe('Outstanding · Item closed');
  expect(commitmentDisplayState(view({ roles: { ...view().roles, deadline: '2000-01-01', deadline_behavior: 'lapses' } }), now).primary).toBe('Outstanding');
 });
});
describe('directed links', () => {
 it.each([
  [{ mode: 'elapsed' as const, elapsed_secs: 90061 }, '1 day 1 hour 1 minute 1 second after', ' (elapsed time)'],
  [{ mode: 'elapsed' as const, elapsed_secs: -3600 }, '1 hour before', ' (elapsed time)'],
  [{ mode: 'elapsed' as const }, 'at the same instant as', ''],
  [{ mode: 'civil' as const, days: 2, clock_secs: 34215, zone: 'Europe/London' }, '2 calendar days after', ', at 09:30:15 Europe/London'],
  [{ mode: 'civil' as const, days: -1, clock_secs: 32400, zone: 'Europe/London' }, '1 calendar day before', ', at 09:00 Europe/London'],
  [{ mode: 'civil' as const, zone: 'UTC' }, 'on the same date as', ', at 00:00 UTC'],
  [{ mode: 'civil' as const, days: 1, all_day: true, zone: 'UTC' }, '1 calendar day after', ', all day (UTC)']
 ])('keeps both directions for %j', (offset, phrase, suffix) => {
  const l = link({ offset });
  expect(describeLinkOffset(l, item.id, 'TASK-2 · Prep')).toBe(`This item's deadline is ${phrase} the target of TASK-2 · Prep${suffix}`);
  expect(describeLinkOffset(l, otherId, 'TASK-1 · Work')).toBe(`The deadline of TASK-1 · Work is ${phrase} this item's target${suffix}`);
 });
 it('names earliest and occupied end', () => {
  expect(describeLinkOffset(link({ child_role: 'earliest', parent_role: 'occupied_until', offset: { mode: 'elapsed' } }), item.id, 'Prep')).toBe("This item's earliest is at the same instant as the occupied end of Prep");
 });
});
describe('incoming gates', () => {
 it.each([['released', 'Released'], ['waiting', 'Waiting'], ['blocked_needs_decision', 'Blocked — decision needed']] as const)('%s aggregate', (state, text) => {
  expect(describeGate({ state, gates: [] })).toBe(text);
 });
 it.each([['pending', 'Waiting for Prep'], ['succeeded', 'Released by Prep'], ['cancelled', 'Prep cancelled — decision needed'], ['lapsed', 'Prep lapsed — decision needed'], ['skipped', 'Prep skipped — decision needed']] as const)('%s blocker', (outcome, text) => {
  expect(describeGate(gate({ outcome }), 'Prep')).toBe(text);
 });
 it('opened_at is evidence of release', () => expect(describeGate(gate({ opened_at: '2031-03-09' }), 'Prep')).toBe('Released by Prep'));
});
describe('dependents', () => {
 it.each([['pending', 'Releases Ship when done'], ['succeeded', 'Released Ship'], ['cancelled', 'Holding Ship: this cancelled, decision needed'], ['lapsed', 'Holding Ship: this lapsed, decision needed'], ['skipped', 'Holding Ship: this skipped, decision needed']] as const)('%s dependent', (outcome, text) => {
  expect(describeDependent(gate({ outcome }), 'Ship')).toBe(text);
 });
 it('opened_at is evidence of release', () => expect(describeDependent(gate({ outcome: 'lapsed', opened_at: '2031-03-09' }), 'Ship')).toBe('Released Ship'));
});
describe('agenda entry adapter', () => {
 const ctx = { wsSlug: 'work', item, collection, zone: 'UTC' };
 it('maps the authoritative fields and omits what has no source', () => {
  const v = view({ occurrence_key: '2031-03-09T10:30:00Z|x', snoozed_until: '2031-03-11T00:00:00Z', missed_count: 1, stale: false,
   next_occurrence: { at: '2031-03-09T10:30:00Z', wall: '2031-03-10T00:30:00', state: 'acknowledged', acknowledged_at: '2031-03-09T11:00:00Z', acknowledged_by: { user_id: 'u', name: 'Alex', actor: 'user' } } });
  expect(commitmentAgendaEntry(v, ctx)).toEqual({
   type: 'schedule', at: '2031-03-09T10:00:00.000Z', day: '2031-03-10', wall: '2031-03-10T00:30:00', state: 'acknowledged',
   item_ref: 'TASK-1', item_title: 'Work', collection: 'tasks', workspace: 'work', all_day: true, floating: false,
   schedule_id: 'schedule', audience: 'both', roles: v.roles, roles_origin: 'native', occurrence_key: '2031-03-09T10:30:00Z|x',
   snoozed_until: '2031-03-11T00:00:00Z', missed_count: 1, stale: false,
   acknowledged_at: '2031-03-09T11:00:00Z', acknowledged_by: { user_id: 'u', name: 'Alex', actor: 'user' },
   forecast: { value: '2031-03-12', set_by: 'user', set_by_name: 'Alex', set_by_kind: 'user', set_at: '2031-03-01T09:00:00Z', source: 'Estimate' }
  });
 });
 it('preserves omission and never claims the reminder fired', () => {
  const entry = commitmentAgendaEntry(view({ forecast: null }), ctx)!;
  for (const key of ['fired', 'overdue', 'owner_username', 'workspace_name', 'snoozed_until', 'missed_count', 'stale', 'forecast', 'acknowledged_at', 'acknowledged_by', 'occurrence_key', 'agent_role_name', 'field', 'date', 'resolved_at', 'actor', 'comment_id']) expect(entry).not.toHaveProperty(key);
 });
 it('uses an instant target, or the next occurrence when there is no target', () => {
  expect(commitmentAgendaEntry(view({ roles: { ...view().roles, target: '2031-03-10T09:00:00Z' } }), ctx)).toMatchObject({ at: '2031-03-10T09:00:00Z', all_day: false, day: '2031-03-10' });
  expect(commitmentAgendaEntry(view({ roles: { ...view().roles, target: null } }), ctx)).toMatchObject({ at: '2031-03-09T10:30:00Z', all_day: false, day: '2031-03-09' });
 });
 it.each([[{ next_occurrence: undefined }], [{ ended_at: '2031-03-09' }], [{ error_code: 'bad_rule' }]])('returns null for %j', extra => {
  expect(commitmentAgendaEntry(view(extra), ctx)).toBeNull();
 });
});
describe('create body', () => {
 const keys = (body: object) => Object.keys(body).sort();
 it('sends a date-only once commitment with no rrule and no legacy members', () => {
  const body = buildCommitmentCreate({ date: '2031-03-10', time: '', rule: 'once' });
  expect(body).toEqual({ dtstart: '2031-03-10', roles: { target_days: 0, target_secs: 0 } });
  for (const key of ['kind', 'dtend', 'every', 'tz', 'floating', 'rrule']) expect(body).not.toHaveProperty(key);
 });
 it('sends a timed wall, never a UTC conversion', () => {
  expect(buildCommitmentCreate({ date: '2031-03-10', time: '09:30', rule: 'once' })).toEqual({ dtstart: '2031-03-10T09:30', roles: { target_days: 0, target_secs: 0 } });
 });
 it.each(COMMITMENT_RECURRENCES.filter(([value]) => value !== 'once'))('%s sends its canonical rule', (value, rrule) => {
  const body = buildCommitmentCreate({ date: '2031-03-10', rule: value });
  expect(body).toMatchObject({ rrule });
  expect(describeRecurrence({ rrule, rdates: [], dtstart: '2031-03-10', anchor: 'calendar' })).not.toBe(rrule);
 });
 it('counts deadline days on the calendar, so a DST change adds no seconds', () => {
  expect(buildCommitmentCreate({ date: '2031-03-08', time: '09:00', rule: 'once', deadline: { date: '2031-03-09', time: '09:00', behavior: 'lapses' } }))
   .toEqual({ dtstart: '2031-03-08T09:00', roles: { target_days: 0, target_secs: 0, deadline_days: 1, deadline_secs: 0, deadline_behavior: 'lapses' } });
  expect(buildCommitmentCreate({ date: '2031-03-08', rule: 'once', deadline: { date: '2031-04-08', behavior: 'stays_owed' } }))
   .toMatchObject({ roles: { deadline_days: 31, deadline_secs: 0, deadline_behavior: 'stays_owed' } });
 });
 it('keeps a signed clock difference for a timed deadline', () => {
  expect(buildCommitmentCreate({ date: '2031-03-10', time: '17:00', rule: 'once', deadline: { date: '2031-03-11', time: '09:00', behavior: 'lapses' } }))
   .toMatchObject({ roles: { deadline_days: 1, deadline_secs: -28800 } });
 });
 it('refuses a missing date, a deadline before the target and a timed deadline without a time', () => {
  expect(buildCommitmentCreate({ date: '', rule: 'once' })).toEqual({ field: 'date', message: 'Choose a target date.' });
  expect(buildCommitmentCreate({ date: '2031-03-10', rule: 'once', deadline: { date: '2031-03-09', behavior: 'lapses' } })).toEqual({ field: 'deadline', message: 'The deadline cannot be before the target.' });
  expect(buildCommitmentCreate({ date: '2031-03-10', time: '10:00', rule: 'once', deadline: { date: '2031-03-10', time: '09:59', behavior: 'lapses' } })).toEqual({ field: 'deadline', message: 'The deadline cannot be before the target.' });
  expect(buildCommitmentCreate({ date: '2031-03-10', time: '10:00', rule: 'once', deadline: { date: '2031-03-11', time: '', behavior: 'lapses' } })).toEqual({ field: 'deadline', message: 'Choose a deadline time.' });
  expect(keys(buildCommitmentCreate({ date: '2031-03-10', rule: 'once', deadline: { date: '2031-03-10', behavior: 'lapses' } }))).toEqual(['dtstart', 'roles']);
 });
});
describe('edit (TASK-4610)', () => {
 const offsets = (extra: Partial<NonNullable<ItemCommitmentView['role_offsets']>> = {}) => ({ target_days: 0, target_secs: 0, earliest_days: null, earliest_secs: null, deadline_days: null, deadline_secs: null, occupied_days: null, occupied_secs: null, ...extra });
 const noRoles = { target: '2031-03-10T13:00:00Z', earliest: null, deadline: null, deadline_behavior: null, occupied_until: null, outcome: '', roles_origin: 'native' } as const;
 const ev = (extra: Partial<ItemCommitmentView> = {}, o: Parameters<typeof offsets>[0] = {}) => view({ dtstart: '2031-03-10T09:00:00', tz: 'America/New_York', rrule: 'FREQ=WEEKLY', roles: { ...noRoles }, next_occurrence: { at: '2031-03-10T13:00:00Z', wall: '2031-03-10T09:00:00', state: 'outstanding' }, role_offsets: offsets(o), ...extra });
 const withDeadline = (origin: 'native' | 'legacy_backfill' = 'native', days = 1, secs = -28800) => ev({ roles: { ...noRoles, deadline: '2031-03-11T05:00:00Z', deadline_behavior: 'stays_owed', roles_origin: origin } }, { deadline_days: days, deadline_secs: secs });
 const ctx = { zone: 'America/New_York', now: new Date('2031-03-01T12:00:00Z') };
 const st = (v: ItemCommitmentView) => editStateFromView(v) as CommitmentEditState;
 const plan = (v: ItemCommitmentView, change: (f: CommitmentEditState['initial']) => void) => { const s = st(v); const f = structuredClone(s.initial); change(f); return buildCommitmentEdit(s, f, ctx); };

 it('offers no Edit without role_offsets or once ended', () => {
  expect(editStateFromView(view())).toBeNull();
  expect(editStateFromView(ev({ ended_at: '2031-03-09' }))).toBeNull();
 });
 it('starts from the stored values, not the effective ones', () => {
  expect(st(withDeadline()).initial).toEqual({ date: '2031-03-10', time: '09:00', rule: 'weekly', deadline: { days: 1, secs: -28800, behavior: 'stays_owed' } });
 });
 it.each([
  ['a native deadline', withDeadline(), 'Fixed while a hard deadline exists; renegotiate or remove the deadline first.'],
  ['a link', ev({ links: [link({ child_role: 'target' })] }), 'Fixed while this date is linked to another item.'],
  ['a custom rule', ev({ rrule: 'FREQ=WEEKLY;COUNT=4' }), 'Repeats by a custom rule (FREQ=WEEKLY;COUNT=4); use pad remind edit to change it.'],
  ['additional dates', ev({ rdates: ['2031-03-12'] }), 'Repeats by a custom rule (FREQ=WEEKLY, additional dates); use pad remind edit to change it.'],
  ['excluded dates', ev({ exdates: ['2031-03-17'] }), 'Repeats by a custom rule (FREQ=WEEKLY, excluded dates); use pad remind edit to change it.'],
  ['a target offset', ev({}, { target_secs: 3600 }), 'Fixed because the target is offset from the start; use pad remind edit to change it.']
 ])('locks start and Repeats for %s', (_name, v, reason) => {
  expect(st(v).timingLock).toBe(reason);
  expect(plan(v, f => { f.date = '2031-03-17'; })).toEqual({ field: 'date', message: reason });
 });
 it('leaves a plain legacy deadline row unlocked', () => {
  expect(st(withDeadline('legacy_backfill', 0, 0)).timingLock).toBe('');
 });
 it('locks a linked deadline and a timed deadline on an all-day date', () => {
  expect(st(withDeadline('legacy_backfill', 0, 0)).deadlineLock).toBe('');
  const linked = ev({ ...withDeadline(), links: [link({ child_role: 'deadline' })] });
  expect(st(linked).deadlineLock).toBe('Fixed while the deadline is linked to another item.');
  const allDay = ev({ dtstart: '2031-03-10', roles: { ...noRoles, target: '2031-03-10', deadline: '2031-03-11T05:00:00Z', deadline_behavior: 'lapses', roles_origin: 'legacy_backfill' } }, { deadline_days: 0, deadline_secs: 3600 });
  expect(st(allDay).deadlineLock).toBe('This all-day date has a timed deadline; use pad remind edit to change it.');
 });
 it('locks adding or removing the time while other roles hang off the start', () => {
  expect(plan(ev({}, { earliest_days: 0, earliest_secs: -1800 }), f => { f.time = ''; })).toEqual({ field: 'time', message: 'The time can be added or removed only while the date has no other roles.' });
  expect(plan(ev(), f => { f.time = ''; })).toEqual({ kind: 'patch', body: { dtstart: '2031-03-10' } });
 });
 it('warns that a timing edit re-plans when this occurrence was moved or snoozed', () => {
  expect(st(ev()).replanDrops).toBe(false);
  expect(st(ev({ snoozed_until: '2031-03-10T12:00:00Z' })).replanDrops).toBe(true);
  expect(st(ev({ next_override_at: '2031-03-11T13:00:00Z' })).replanDrops).toBe(true);
  expect(st(ev({ roles: { ...noRoles, target: '2031-03-11T13:00:00Z' } })).replanDrops).toBe(true);
 });
 it('makes no request for an untouched form', () => {
  expect(plan(ev(), () => {})).toEqual({ kind: 'none' });
  expect(plan(withDeadline(), () => {})).toEqual({ kind: 'none' });
 });
 it('sends only dtstart for a date edit and keeps stored seconds unless the time is edited', () => {
  expect(plan(ev(), f => { f.date = '2031-03-17'; })).toEqual({ kind: 'patch', body: { dtstart: '2031-03-17T09:00:00' } });
  const secs = ev({ dtstart: '2031-03-10T09:00:30' });
  expect(plan(secs, f => { f.date = '2031-03-17'; })).toEqual({ kind: 'patch', body: { dtstart: '2031-03-17T09:00:30' } });
  expect(plan(secs, f => { f.time = '10:15'; })).toEqual({ kind: 'patch', body: { dtstart: '2031-03-10T10:15' } });
 });
 it('sends rrule null for once and the canonical rule for a shorthand', () => {
  expect(plan(ev(), f => { f.rule = 'once'; })).toEqual({ kind: 'patch', body: { rrule: null } });
  expect(plan(ev(), f => { f.rule = 'monthly-last'; })).toEqual({ kind: 'patch', body: { rrule: 'FREQ=MONTHLY;BYMONTHDAY=-1' } });
 });
 it('puts a first deadline in the PATCH', () => {
  expect(plan(ev(), f => { f.deadline = { days: 1, secs: 0, behavior: 'lapses' }; })).toEqual({ kind: 'patch', body: { roles: { deadline_days: 1, deadline_secs: 0, deadline_behavior: 'lapses' } } });
 });
 it('sends a native deadline change to renegotiate only', () => {
  expect(plan(withDeadline(), f => { f.deadline = { days: 2, secs: 0, behavior: 'stays_owed' }; })).toEqual({ kind: 'renegotiate', body: { scope: 'series', deadline_offset: { deadline_days: 2, deadline_secs: 0 } } });
  expect(plan(withDeadline(), f => { f.deadline!.behavior = 'lapses'; })).toEqual({ kind: 'renegotiate', body: { scope: 'series', deadline_behavior: 'lapses' } });
  expect(plan(withDeadline(), f => { f.deadline = null; })).toEqual({ kind: 'renegotiate', body: { scope: 'series', remove_deadline: true } });
 });
 it('puts a legacy deadline change and removal in the PATCH (converting the row)', () => {
  const legacy = withDeadline('legacy_backfill', 0, 0);
  expect(plan(legacy, f => { f.deadline = { days: 1, secs: 0, behavior: 'stays_owed' }; })).toEqual({ kind: 'patch', body: { roles: { deadline_days: 1, deadline_secs: 0, deadline_behavior: 'stays_owed' } } });
  expect(plan(legacy, f => { f.deadline = null; })).toEqual({ kind: 'patch', body: { roles: { deadline_days: null, deadline_secs: null, deadline_behavior: null } } });
 });
 it('converts walls to civil offsets across the New York DST change and back', () => {
  expect(wallOffset('2031-03-08', '09:00', '2031-03-10', '09:00')).toEqual({ days: 2, secs: 0 });
  expect(offsetWall('2031-03-08', '09:00', 2, 0)).toEqual({ date: '2031-03-10', time: '09:00' });
  expect(offsetWall('2031-03-10', '09:00', 1, -28800)).toEqual({ date: '2031-03-11', time: '01:00' });
  expect(offsetWall('2031-03-10', '', 3, 0)).toEqual({ date: '2031-03-13', time: '' });
 });
 it('refuses a deadline before the target and a one-off date that has passed', () => {
  expect(plan(ev(), f => { f.deadline = { days: 0, secs: -60, behavior: 'lapses' }; })).toEqual({ field: 'deadline', message: 'The deadline cannot be before the target.' });
  expect(plan(ev(), f => { f.rule = 'once'; f.date = '2031-02-28'; })).toEqual({ field: 'date', message: 'Choose a date that has not passed.' });
  expect(plan(ev({ dtstart: '2031-03-10', rrule: undefined }), f => { f.date = '2031-03-01'; })).toEqual({ kind: 'patch', body: { dtstart: '2031-03-01' } });
  expect(plan(ev({ dtstart: '2031-03-10', rrule: undefined }), f => { f.date = '2031-02-28'; })).toEqual({ field: 'date', message: 'Choose a date that has not passed.' });
 });
});
