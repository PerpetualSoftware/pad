import { beforeEach, afterEach, describe, it, expect, vi } from 'vitest';
import { render, cleanup } from '@testing-library/svelte';
import { tick } from 'svelte';

vi.mock('$app/state', async () => await import('./youNavPage.fixture.svelte'));
vi.mock('#lib/api/client.ts', () => ({
	api: {
		needs: { list: vi.fn(async () => ({ rows: [], total: 2, hidden: 0, workspaces: [] })) },
		getMyAgenda: vi.fn(async () => ({ entries: [], priority_list: [] })),
		getMyCompleted: vi.fn(async () => ({ complete: true, total: 0, entries: [] }))
	}
}));
const h = vi.hoisted(() => ({ resets: [] as (() => void)[], chatOn: false }));
vi.mock('#lib/stores/chatSetting.svelte.ts', () => ({ chatSetting: { get enabled() { return h.chatOn; } } }));
// The real pure decision, over the fixture surface (TASK-5030).
vi.mock('#lib/stores/chatSurface.svelte.ts', async (importOriginal) => ({
	...(await importOriginal<typeof import('#lib/stores/chatSurface.svelte.ts')>()),
	chatSurface: (await import('./chatSurfaceMock.fixture.svelte')).chatSurfaceMock
}));
vi.mock('#lib/stores/auth.svelte.ts', () => ({ authStore: {
 authenticated: true, userId: 'user-a', user: { timezone: 'UTC' },
 identityFence: () => () => true, onIdentityChange: (reset: () => void) => { h.resets.push(reset); return () => {}; }
} }));

import YouNav from './YouNav.svelte';
import { page } from '$app/state';
import { api } from '#lib/api/client.ts';
import { cs, chatSurfaceMock } from './chatSurfaceMock.fixture.svelte';

async function go(path: string) { page.url = new URL('http://localhost' + path); for (let i = 0; i < 5; i++) await tick(); }

// TASK-4545: counts refresh on each arrival at a You page, and not while the
// user moves around inside a workspace.
it('refetches on returning to Home from a workspace, not on workspace navigation', async () => {
	render(YouNav);
	await go('/');
	const calls = () => vi.mocked(api.getMyAgenda).mock.calls.length;
	const start = calls();
	expect(start).toBeGreaterThan(0);
	await go('/u/ws/tasks');
	await go('/u/ws/ideas');
	expect(calls()).toBe(start);
	await go('/');
	expect(calls()).toBe(start + 1);
	expect(vi.mocked(api.needs.list).mock.calls.length).toBe(start + 1);
});


beforeEach(() => {
 h.resets.forEach(reset => reset()); vi.clearAllMocks(); page.url = new URL('http://localhost/');
 h.chatOn = false; cs.open = false; cs.kind = 'inbox'; cs.routeMode = false;
});
afterEach(cleanup);
it('leaves agenda arrival to the page, then refreshes once on each needs arrival', async () => {
 page.url = new URL('http://localhost/agenda');
 render(YouNav); await go('/agenda');
 expect(api.getMyAgenda).not.toHaveBeenCalled();
 expect(api.needs.list).not.toHaveBeenCalled();
 await go('/needs');
 expect(api.getMyAgenda).toHaveBeenCalledTimes(1);
 expect(api.needs.list).toHaveBeenCalledTimes(1);
 await go('/agenda');
 expect(api.getMyAgenda).toHaveBeenCalledTimes(1);
 expect(api.needs.list).toHaveBeenCalledTimes(1);
 await go('/needs');
 expect(api.getMyAgenda).toHaveBeenCalledTimes(2);
 expect(api.needs.list).toHaveBeenCalledTimes(2);
});

it('shows how many are due today, and no number when the read was cut (BUG-5314)', async () => {
 const { homeOverview } = await import('#lib/stores/homeOverview.svelte.ts');
 const answer = { entries: [{ type: 'date', day: homeOverview.today }], priority_list: [] };
 const agenda = () => document.querySelector('nav.you-nav a[href="/agenda"]')!.textContent;
 vi.mocked(api.getMyAgenda).mockResolvedValueOnce(answer as never);
 render(YouNav); await go('/');
 await vi.waitFor(() => expect(agenda()).toContain('1 today'));
 vi.mocked(api.getMyAgenda).mockResolvedValueOnce({ ...answer, truncated: true } as never);
 await go('/needs');
 await vi.waitFor(() => expect(agenda()).not.toContain('today'));
});

// TASK-5030: the You-group Chat link is the desktop Chat entry, and it toggles
// Chat closed from the conversation list; everywhere else it is the Chat link.
describe('the You-group Chat link', () => {
 const chatLink = () => document.querySelector<HTMLAnchorElement>('nav.you-nav a[href="/messages"]')!;
 function click(init: MouseEventInit = {}) {
  const e = new MouseEvent('click', { bubbles: true, cancelable: true, ...init });
  chatLink().dispatchEvent(e);
  return e;
 }
 async function mount() { h.chatOn = true; render(YouNav); await go('/'); expect(chatLink()).not.toBeNull(); }

 it('open on the inbox: a plain click closes Chat and navigates nowhere', async () => {
  cs.open = true; cs.kind = 'inbox';
  await mount();
  const e = click();
  expect(chatSurfaceMock.close).toHaveBeenCalledTimes(1);
  expect(chatSurfaceMock.open).not.toHaveBeenCalled();
  expect(e.defaultPrevented).toBe(true);
 });

 it('open on a thread: a plain click goes back to the list, not closed', async () => {
  cs.open = true; cs.kind = 'thread';
  await mount();
  const e = click();
  expect(chatSurfaceMock.open).toHaveBeenCalledWith('/messages');
  expect(chatSurfaceMock.close).not.toHaveBeenCalled();
  expect(e.defaultPrevented).toBe(true);
 });

 it('closed: a plain click opens the inbox', async () => {
  await mount();
  const e = click();
  expect(chatSurfaceMock.open).toHaveBeenCalledWith('/messages');
  expect(chatSurfaceMock.close).not.toHaveBeenCalled();
  expect(e.defaultPrevented).toBe(true);
 });

 it.each([
  ['ctrl', { ctrlKey: true }],
  ['meta', { metaKey: true }],
  ['shift', { shiftKey: true }],
  ['middle', { button: 1 }]
 ] as const)('open on the inbox: a %s click keeps the href and closes nothing', async (_name, init) => {
  cs.open = true; cs.kind = 'inbox';
  await mount();
  const e = click(init);
  expect(chatSurfaceMock.close).not.toHaveBeenCalled();
  expect(chatSurfaceMock.open).not.toHaveBeenCalled();
  expect(e.defaultPrevented).toBe(false);
 });

 it('route mode (the page is /messages): the click is the link, never a close', async () => {
  cs.open = true; cs.kind = 'inbox'; cs.routeMode = true;
  await mount();
  click();
  expect(chatSurfaceMock.close).not.toHaveBeenCalled();
  expect(chatSurfaceMock.open).toHaveBeenCalledWith('/messages');
 });
});
