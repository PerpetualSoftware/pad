import 'fake-indexeddb/auto';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { page } from '$app/state';
import { api } from '$lib/api/client';
import { sseService } from '$lib/services/sse.svelte';
import type { ItemIndexRow, Workspace, WorkspaceMembership } from '$lib/types';
import { authStore } from './auth.svelte';
import { collectionStore } from './collections.svelte';
import { localIndex } from './localIndex.svelte';
import { hydrate, persistDelta, wipe } from './localIndexPersistence';
import { recentItems, recentItemsKey } from './recentItems.svelte';
import { workspaceStore } from './workspace.svelte';
import { canPersistWorkspace, workspaceClosed } from './workspacePersistence';
import { loadViewMode, storeCalendarConfig, storeSortMode, storeSortReversed, storeViewMode } from '$lib/collections/viewPersistence';
import { saveExpanded } from '$lib/dashboard/caps';

const now = '2026-01-01T00:00:00Z';
const workspace: Workspace = {
	id: 'ws-id', name: 'Customer', slug: 'customer', description: '', settings: '{}',
	sort_order: 0, created_at: now, updated_at: now,
};
const ws = workspace.slug;
const row: ItemIndexRow = {
	id: 'i1', workspace_id: workspace.id, collection_id: 'c1', collection_slug: 'tasks',
	slug: 'task', title: 'Private item', fields: '{"status":"open"}', tags: '[]',
	pinned: false, sort_order: 0, seq: 1, created_at: now, updated_at: now,
	created_by: 'owner', last_modified_by: 'owner', source: 'web',
};
const view = {
	ws, owner_username: 'owner', ws_name: workspace.name, item_id: row.id, ref: 'T-1',
	title: row.title, collection_slug: 'tasks', collection_name: 'Tasks', icon: '',
};
const member: WorkspaceMembership = {
	role: 'owner', collection_access: 'all', visible_collection_ids: [],
	full_access_collection_ids: [], collection_grants: [], item_grants: [],
};
const support: WorkspaceMembership = {
	...member, role: 'viewer', support_view: { expires_at: new Date(Date.now() + 3_600_000).toISOString() },
};

async function signInAs(id: string, role = 'admin') {
	vi.spyOn(api.auth, 'session').mockResolvedValue({
		authenticated: true, setup_required: false, auth_method: 'password', mcp_public_url: '',
		user: { id, email: 'user@example.com', username: id, name: id, role },
		recent_items_sync: true,
	});
	await authStore.load();
	vi.spyOn(api.items, 'listIndex').mockResolvedValue({
		items: [row], total: 1, cursor: '1', includes_unparented_metadata: false, access_epoch: 'e1',
	});
	vi.spyOn(api.collections, 'list').mockResolvedValue([{
		...workspace, id: 'c1', workspace_id: workspace.id, name: 'Private collection', slug: 'tasks',
		prefix: 'T', icon: '', schema: '{}', is_system: false, is_default: true,
	}]);
	return vi.spyOn(api.workspaces, 'me').mockResolvedValue(support);
}

async function loadWorkspace() {
	await localIndex.bootstrap(ws, { userId: authStore.userId });
	await collectionStore.loadCollections(ws);
	expect(localIndex.size(ws)).toBe(1);
	expect(collectionStore.collections[0].name).toBe('Private collection');
}

let source!: FakeSource;
class FakeSource extends EventTarget {
	static CLOSED = 2;
	readyState = 0;
	onerror?: () => void;
	constructor() { super(); source = this; }
	close() { this.readyState = FakeSource.CLOSED; }
}

describe('support view browser storage', () => {
	afterEach(async () => {
		sseService.disconnect();
		delete page.params.workspace;
		vi.restoreAllMocks();
		vi.unstubAllGlobals();
		await wipe(authStore.userId, ws);
		authStore.clear();
	});

	it('keeps the index, collections and views in memory and out of the upload queue', async () => {
		await signInAs('admin');
		const open = vi.spyOn(indexedDB, 'open');
		const record = vi.spyOn(api.recentItems, 'record').mockResolvedValue({ items: [] });
		vi.spyOn(api.recentItems, 'list').mockResolvedValue({ items: [] });
		await workspaceStore.setCurrent(workspace);
		await loadWorkspace();
		recentItems.recordView(view);
		expect(recentItems.viewedAt(row.id)).not.toBeNull();
		await recentItems.refresh();
		expect.soft(record).not.toHaveBeenCalled();
		expect.soft(open).not.toHaveBeenCalled();
		expect(localStorage.getItem(recentItemsKey('admin'))).toBeNull();
	});

	it.each([support, member])('holds admin writes until a fresh $role answer', async (answer) => {
		const me = await signInAs('late');
		// A prior answer may still be displayed during the new request.
		me.mockResolvedValueOnce(member);
		await workspaceStore.setCurrent(workspace);
		let resolve!: (m: WorkspaceMembership) => void;
		me.mockReturnValueOnce(new Promise((done) => { resolve = done; }));
		const open = vi.spyOn(indexedDB, 'open');
		const selection = workspaceStore.setCurrent(workspace);
		const loading = loadWorkspace();
		recentItems.recordView(view);
		expect.soft(open).not.toHaveBeenCalled();
		expect.soft(localStorage.getItem(recentItemsKey('late'))).toBeNull();
		resolve(answer);
		await Promise.all([selection, loading]);
		if (answer.support_view) {
			expect(open).not.toHaveBeenCalled();
			expect(localStorage.getItem(recentItemsKey('late'))).toBeNull();
		} else {
			await expectStored('late');
		}
	});

	it('wipes only this account and workspace on support entry and on refusal before bootstrap', async () => {
		const user = 'legacy';
		for (const slug of [ws, 'gone', 'keep']) {
			await persistDelta(user, slug, [row], '1', false, 'e1');
		}
		localStorage.setItem(recentItemsKey(user), JSON.stringify({
			items: [ws, 'gone', 'keep'].map((ws) => ({ ...view, ws, item_id: ws, viewed_at: 1 })),
			writes: { [ws]: 1, gone: 1, keep: 1 },
		}));
		localStorage.setItem('pad-last-scroll-customer-/owner/customer/tasks/private-item', '80');
		localStorage.setItem('pad-last-scroll-keep-/owner/keep/tasks/ordinary', '50');
		await signInAs(user);
		await workspaceStore.setCurrent(workspace);
		localIndex.markUnreachable('gone', user);
		await vi.waitFor(async () => {
			const names = (await indexedDB.databases()).map((d) => d.name);
			expect(names.filter((name) => name?.startsWith('pad-local-index-legacy-')))
				.toEqual(['pad-local-index-legacy-keep']);
		});
		const saved = JSON.parse(localStorage.getItem(recentItemsKey(user))!);
		expect(saved.items).toMatchObject([{ ws: 'keep' }]);
		expect(saved.writes).toEqual({ keep: 1 });
		expect(localStorage.getItem('pad-last-scroll-customer-/owner/customer/tasks/private-item')).toBeNull();
		expect(localStorage.getItem('pad-last-scroll-keep-/owner/keep/tasks/ordinary')).toBe('50');
		await wipe(user, 'keep');
	});

	it.each(['connected', 'reconnecting'])('forgets support data when leaving a %s workspace', async (state) => {
		await signInAs('leaving');
		vi.stubGlobal('EventSource', FakeSource);
		await workspaceStore.setCurrent(workspace);
		sseService.connect(ws);
		await loadWorkspace();
		recentItems.recordView(view);
		// The layout starts loading the next workspace before switching streams.
		const next = collectionStore.loadCollections('next');
		if (state === 'reconnecting') {
			source.onerror?.();
			sseService.connect('next');
		} else {
			sseService.disconnect();
		}
		await next;
		expect(collectionStore.collectionsAreFreshFor('next')).toBe(true);
		expect(localIndex.size(ws)).toBe(0);
		expect(recentItems.viewedAt(row.id)).toBeNull();
		expect(localIndex.isUnreachable(ws, 'leaving')).toBe(false);
	});

	it('reopens only the selected workspace after a new grant and stops asking after another refusal', async () => {
		await signInAs('returning');
		localIndex.markUnreachable(ws, 'returning');
		localIndex.markUnreachable('other', 'returning');
		localIndex.retrySupportView(ws, 'returning');
		await workspaceStore.setCurrent(workspace);
		await loadWorkspace();
		expect(localIndex.isUnreachable('other', 'returning')).toBe(true);
		expect(localIndex.accessRevokedFor(ws)).toBe(false);
		localIndex.markUnreachable(ws, 'returning');
		for (let i = 0; i < 3; i++) await localIndex.bootstrap(ws, { userId: 'returning' });
		expect(api.items.listIndex).toHaveBeenCalledTimes(1);
	});

	it('loads collections again when an admin returns to a support workspace by its address', async () => {
		const me = await signInAs('back');
		vi.stubGlobal('EventSource', FakeSource);
		vi.spyOn(api.workspaces, 'get').mockResolvedValue(workspace);
		await workspaceStore.setCurrent(ws);
		sseService.connect(ws);
		await loadWorkspace();
		sseService.disconnect();
		expect(collectionStore.collectionsAreFreshFor(ws)).toBe(false);
		// The layout asks for both at once. Membership answers last.
		let resolve!: (m: WorkspaceMembership) => void;
		me.mockReturnValueOnce(new Promise((done) => { resolve = done; }));
		const selection = workspaceStore.setCurrent(ws);
		const loading = collectionStore.loadCollections(ws);
		await new Promise((done) => setTimeout(done, 20));
		resolve(support);
		await Promise.all([selection, loading]);
		expect(collectionStore.collectionsAreFreshFor(ws)).toBe(true);
		expect(canPersistWorkspace(ws)).toBe(false);
	});

	it('keeps a refused workspace closed when it is selected again', async () => {
		await signInAs('refused');
		localIndex.markUnreachable(ws, 'refused');
		await workspaceStore.setCurrent(workspace);
		expect(workspaceClosed(ws)).toBe(true);
	});

	function rememberPreferences(slug: string) {
		storeViewMode(slug, 'secret', 'board');
		storeSortMode(slug, 'secret', 'title');
		storeSortReversed(slug, 'secret', true);
		storeCalendarConfig(slug, 'secret', { date_field: 'private_date' });
		saveExpanded(slug, 'plans', true);
	}
	const keysNaming = (slug: string) => Object.keys(localStorage).filter((k) => k.includes(slug));

	it('stores no page preferences from a support view and drops earlier ones', async () => {
		await signInAs('prefs');
		// Left by a version that stored them, next to another workspace's.
		for (const key of [`pad-view:${ws}:secret`, `pad-default-view:${ws}:secret`, `pad-tag-view-${ws}`,
			`pad-tag-completed-${ws}`, `pad:dashboard-expanded:${ws}:plans`, 'pad-view:keep:tasks']) {
			localStorage.setItem(key, 'board');
		}
		localStorage.setItem('pad-view-secret', 'board');
		await workspaceStore.setCurrent(workspace);
		expect(keysNaming(ws)).toEqual([]);
		expect(localStorage.getItem('pad-view:keep:tasks')).toBe('board');
		rememberPreferences(ws);
		// Reading falls back to the older key without copying it under this workspace.
		expect(loadViewMode(ws, 'secret', 'list')).toBe('board');
		expect(keysNaming(ws)).toEqual([]);
	});

	it('still stores page preferences for an admin who is a member', async () => {
		const me = await signInAs('member-prefs');
		me.mockResolvedValue(member);
		await workspaceStore.setCurrent(workspace);
		rememberPreferences(ws);
		expect(keysNaming(ws)).toHaveLength(5);
		for (const key of keysNaming(ws)) localStorage.removeItem(key);
	});

	it('discards a support view at expiry even while disconnected', async () => {
		const me = await signInAs('expired');
		me.mockResolvedValueOnce({ ...support, support_view: { expires_at: new Date(Date.now() - 1000).toISOString() } });
		await workspaceStore.setCurrent(workspace);
		await vi.waitFor(() => expect(localIndex.isUnreachable(ws, 'expired')).toBe(true));
	});

	it('does not resurrect a purged title from an earlier history request', async () => {
		await signInAs('sync');
		let resolve!: (response: Awaited<ReturnType<typeof api.recentItems.list>>) => void;
		const list = vi.spyOn(api.recentItems, 'list').mockReturnValue(new Promise((done) => { resolve = done; }));
		const syncing = recentItems.refresh();
		await vi.waitFor(() => expect(list).toHaveBeenCalled());
		await workspaceStore.setCurrent(workspace);
		resolve({ items: [{ ...view, workspace: { slug: ws, name: workspace.name, owner_username: 'owner' }, age_ms: 1 }] });
		await syncing;
		expect(localStorage.getItem(recentItemsKey('sync')) ?? '').not.toContain(row.title);
	});

	it('ignores a late item and collection response after access ends', async () => {
		await signInAs('race');
		await workspaceStore.setCurrent(workspace);
		await loadWorkspace();
		const data = collectionStore.collections;
		let resolve!: (value: typeof data) => void;
		const list = vi.mocked(api.collections.list).mockReturnValueOnce(new Promise((done) => { resolve = done; }));
		const loading = collectionStore.loadCollections(ws);
		await vi.waitFor(() => expect(list).toHaveBeenCalledTimes(2));
		localIndex.markUnreachable(ws, 'race');
		resolve(data);
		await loading;
		recentItems.recordView(view);
		expect(collectionStore.collections).toEqual([]);
		expect(recentItems.viewedAt(row.id)).toBeNull();
	});

	it('drops the broader support view when a share keeps the stream open', async () => {
		vi.stubGlobal('EventSource', FakeSource);
		vi.spyOn(Math, 'random').mockReturnValue(0);
		const me = await signInAs('shared');
		await workspaceStore.setCurrent(workspace);
		await loadWorkspace();
		sseService.connect(ws);
		me.mockResolvedValue({ ...member, role: 'guest' });
		source.dispatchEvent(new Event('sync_required'));
		await vi.waitFor(() => expect(localIndex.isUnreachable(ws, 'shared')).toBe(true));
		expect(localIndex.size(ws)).toBe(0);
	});

	it.each(['unauthorized', 'refused'])('drops the support view when the stream is %s', async (reason) => {
		vi.stubGlobal('EventSource', FakeSource);
		vi.stubGlobal('fetch', vi.fn(async () => Response.json({
			error: { code: 'not_found', message: 'Workspace not found', details: { scope: 'workspace' } },
		}, { status: 404 })));
		await signInAs('stop');
		const replace = vi.fn();
		// A mounted detail page has its own item body outside the index.
		page.params.workspace = ws;
		vi.stubGlobal('window', { location: { replace } });
		await workspaceStore.setCurrent(workspace);
		await loadWorkspace();
		recentItems.recordView(view);
		sseService.connect(ws);
		if (reason === 'unauthorized') source.dispatchEvent(new Event(reason));
		else {
			source.close();
			source.onerror?.();
		}
		await vi.waitFor(() => expect(sseService.status).toBe('unauthorized'));
		expect(localIndex.isUnreachable(ws, 'stop')).toBe(true);
		expect(replace).toHaveBeenCalledWith('/settings/admin/support-access?ended=customer');
		expect(localIndex.accessRevokedFor(ws)).toBe(true);
		expect(localIndex.size(ws)).toBe(0);
		expect(collectionStore.collections).toEqual([]);
		expect(recentItems.viewedAt(row.id)).toBeNull();
	});

	it.each([
		['the session ended', { scope: 'session' }, true],
		['an older server gives no scope', {}, true],
		['access to the workspace ended', { scope: 'workspace' }, false],
	])('keeps a member admin\'s saved copy and view settings only when %s', async (_, data, kept) => {
		vi.stubGlobal('EventSource', FakeSource);
		const me = await signInAs('ended');
		me.mockResolvedValue(member);
		await workspaceStore.setCurrent(workspace);
		await loadWorkspace();
		storeViewMode(ws, 'tasks', 'board');
		await vi.waitFor(async () => expect((await hydrate('ended', ws)).items).toHaveLength(1));
		sseService.connect(ws);
		source.dispatchEvent(new MessageEvent('unauthorized', { data: JSON.stringify(data) }));
		expect(sseService.status).toBe('unauthorized');
		expect(localIndex.isUnreachable(ws, 'ended')).toBe(!kept);
		expect(keysNaming(ws)).toHaveLength(kept ? 1 : 0);
		expect(localIndex.size(ws)).toBe(kept ? 1 : 0);
	});

	it.each([[401, true], [403, false]])('reads a refused stream with %i as scope, kept: %s', async (code, kept) => {
		vi.stubGlobal('EventSource', FakeSource);
		vi.stubGlobal('fetch', vi.fn(async () => new Response('{}', { status: code })));
		const me = await signInAs('probe');
		me.mockResolvedValue(member);
		await workspaceStore.setCurrent(workspace);
		await loadWorkspace();
		sseService.connect(ws);
		source.close();
		source.onerror?.();
		await vi.waitFor(() => expect(sseService.status).toBe('unauthorized'));
		expect(localIndex.isUnreachable(ws, 'probe')).toBe(!kept);
	});

	it('ends a support view when the session ends', async () => {
		vi.stubGlobal('EventSource', FakeSource);
		await signInAs('supportend');
		await workspaceStore.setCurrent(workspace);
		await loadWorkspace();
		sseService.connect(ws);
		source.dispatchEvent(new MessageEvent('unauthorized', { data: '{"scope":"session"}' }));
		expect(localIndex.isUnreachable(ws, 'supportend')).toBe(true);
	});

	it.each(['open', 'connected'])('asks about support access on stream %s and retries an error', async (signal) => {
		vi.stubGlobal('EventSource', FakeSource);
		const me = await signInAs('recheck');
		await workspaceStore.setCurrent(workspace);
		await loadWorkspace();
		sseService.connect(ws);
		vi.useFakeTimers();
		try {
			me.mockClear();
			me.mockRejectedValueOnce(new Error('network')).mockRejectedValueOnce(new Error('network'))
				.mockResolvedValue({ ...member, role: 'guest' });
			if (signal === 'open') (source as FakeSource & { onopen?: () => void }).onopen?.();
			else source.dispatchEvent(new Event('connected'));
			await vi.advanceTimersByTimeAsync(0);
			expect(me.mock.calls.length).toBeGreaterThan(0);
			expect(localIndex.isUnreachable(ws, 'recheck')).toBe(false);
			await vi.advanceTimersByTimeAsync(30_000);
			expect(localIndex.isUnreachable(ws, 'recheck')).toBe(true);
			const asked = me.mock.calls.length;
			await vi.advanceTimersByTimeAsync(300_000);
			expect(me.mock.calls.length).toBe(asked);
		} finally {
			vi.useRealTimers();
		}
	});

	it('ignores an older check that answers after a newer one', async () => {
		vi.stubGlobal('EventSource', FakeSource);
		const me = await signInAs('overlapcheck');
		await workspaceStore.setCurrent(workspace);
		await loadWorkspace();
		let older!: (m: WorkspaceMembership) => void;
		me.mockReturnValueOnce(new Promise((done) => { older = done; }));
		const first = localIndex.recheckSupportView(ws);
		me.mockResolvedValueOnce(support);
		await localIndex.recheckSupportView(ws);
		older({ ...member, role: 'guest' });
		await first;
		expect(localIndex.isUnreachable(ws, 'overlapcheck')).toBe(false);
		localIndex.leaveSupportView(ws);
	});

	it('stops asking once the support view is left', async () => {
		vi.stubGlobal('EventSource', FakeSource);
		const me = await signInAs('leftretry');
		await workspaceStore.setCurrent(workspace);
		await loadWorkspace();
		sseService.connect(ws);
		vi.useFakeTimers();
		try {
			me.mockRejectedValue(new Error('network'));
			await localIndex.recheckSupportView(ws);
			sseService.disconnect();
			me.mockClear();
			await vi.advanceTimersByTimeAsync(300_000);
			expect(me).not.toHaveBeenCalled();
		} finally {
			vi.useRealTimers();
		}
	});

	async function expectStored(user: string) {
		await vi.waitFor(async () => expect((await hydrate(user, ws)).items).toMatchObject([row]));
		expect(localStorage.getItem(recentItemsKey(user))).toContain(row.title);
	}

	it('writes immediately for a normal member without asking for membership', async () => {
		const me = await signInAs('regular', 'member');
		await loadWorkspace();
		recentItems.recordView(view);
		await expectStored('regular');
		expect(me).not.toHaveBeenCalled();
	});
});
