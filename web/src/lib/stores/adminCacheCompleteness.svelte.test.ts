// An admin's saved copy of a workspace must never claim changes it does not
// hold. Admin writes wait for membership, so a write can be refused; a later
// write must not then move the cursor past the rows that were refused.
import 'fake-indexeddb/auto';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/client.ts';
import type { ItemIndexRow, Workspace, WorkspaceMembership } from '#lib/types/index.ts';
import { authStore } from './auth.svelte';
import { localIndex } from './localIndex.svelte';
import { hydrate, persistDelta, persistRemovals, persistReplace, persistRetag, persistUpserts, wipe } from './localIndexPersistence';
import { workspaceStore } from './workspace.svelte';
import { beginMembership, canPersistWorkspace, finishMembership, preventWorkspacePersistence, setPersistenceAdmin } from './workspacePersistence';

const now = '2026-01-01T00:00:00Z';
const workspace = (slug: string): Workspace => ({
	id: `${slug}-id`, name: slug, slug, description: '', settings: '{}',
	sort_order: 0, created_at: now, updated_at: now,
});
const row = (seq: number): ItemIndexRow => ({
	id: `i${seq}`, workspace_id: 'a-id', collection_id: 'c1', collection_slug: 'tasks',
	slug: `t${seq}`, title: `Item ${seq}`, fields: '{"status":"open"}', tags: '[]',
	pinned: false, sort_order: 0, seq, created_at: now, updated_at: now,
	created_by: 'me', last_modified_by: 'me', source: 'web',
});
const member: WorkspaceMembership = {
	role: 'owner', collection_access: 'all', visible_collection_ids: [],
	full_access_collection_ids: [], collection_grants: [], item_grants: [],
};
const support: WorkspaceMembership = {
	...member, role: 'viewer', support_view: { expires_at: new Date(Date.now() + 3_600_000).toISOString() },
};
const offline = () => Object.assign(new Error('network'), { code: 'network_error' });

async function saved(user: string, ws = 'a') {
	const h = await hydrate(user, ws);
	return { ids: h.items.map((i) => i.id).sort(), cursor: h.cursor };
}
const answer = (ws: string, a: 'member' | 'private' | 'unknown') => finishMembership(ws, beginMembership(ws), a);
const delta = (user: string, n: number[], cursor: string) => persistDelta(user, 'a', n.map(row), cursor, true, 'e1');

async function signIn(id: string) {
	vi.spyOn(api.auth, 'session').mockResolvedValue({
		authenticated: true, setup_required: false, auth_method: 'password', mcp_public_url: '',
		user: { id, email: 'user@example.com', username: id, name: id, role: 'admin' },
		recent_items_sync: true,
	});
	await authStore.load();
	return vi.spyOn(api.workspaces, 'me').mockResolvedValue(member);
}

describe('an admin\'s saved copy', () => {
	let user = '';
	afterEach(async () => {
		vi.restoreAllMocks();
		localIndex.resetAll();
		authStore.clear();
		setPersistenceAdmin('');
		for (const ws of ['a', 'b']) await wipe(user, ws);
	});

	it('is written for a workspace left while its rows were loading', async () => {
		setPersistenceAdmin((user = 'switch'));
		answer('a', 'member');
		answer('b', 'member');
		await delta(user, [1, 2, 3], '3');
		answer('a', 'member');
		await delta(user, [4], '4');
		expect(await saved(user)).toEqual({ ids: ['i1', 'i2', 'i3', 'i4'], cursor: '4' });
	});

	it('keeps every row across a membership refresh that errors', async () => {
		setPersistenceAdmin((user = 'blip'));
		answer('a', 'member');
		await delta(user, [1, 2], '2');
		answer('a', 'unknown');
		await delta(user, [3], '3');
		answer('a', 'member');
		await delta(user, [4], '4');
		expect(await saved(user)).toEqual({ ids: ['i1', 'i2', 'i3', 'i4'], cursor: '4' });
	});

	it('takes no later change after a refused write, until a full snapshot replaces it', async () => {
		setPersistenceAdmin((user = 'first'));
		answer('a', 'unknown'); // the first answer errored, so nothing is confirmed
		await delta(user, [1, 2, 3], '3');
		answer('a', 'member');
		await delta(user, [4], '4');
		expect(await saved(user)).toEqual({ ids: [], cursor: '0' });
		expect(await persistReplace(user, 'a', [1, 2, 3, 4].map(row), '4', true, 'e1')).toBe(true);
		await delta(user, [5], '5');
		expect(await saved(user)).toEqual({ ids: ['i1', 'i2', 'i3', 'i4', 'i5'], cursor: '5' });
	});

	// Applies to everyone: storage can fail for a member too.
	it.each(['replacement', 'delta'])('takes no later change after a %s that storage refused', async (kind) => {
		user = `quota-${kind}`;
		await delta(user, [1, 2], '2');
		const failing = vi.spyOn(IDBDatabase.prototype, 'transaction')
			.mockImplementationOnce(() => { throw new DOMException('full', 'QuotaExceededError'); });
		if (kind === 'delta') await delta(user, [3], '3');
		else expect(await persistReplace(user, 'a', [1, 2, 3].map(row), '3', true, 'e1')).toBe(false);
		failing.mockRestore();
		await delta(user, [4], '4');
		expect(await saved(user)).toEqual({ ids: ['i1', 'i2'], cursor: '2' });
		expect(await persistReplace(user, 'a', [1, 2, 3, 4].map(row), '4', true, 'e1')).toBe(true);
		expect((await saved(user)).cursor).toBe('4');
	});

	it.each(['replacement', 'delta'])('drops a change already queued behind a %s that then fails', async (kind) => {
		user = `queued-${kind}`;
		await delta(user, [1, 2], '2');
		// Fails at the end, when the next write has long passed the first check.
		const put = IDBObjectStore.prototype.put;
		const failing = vi.spyOn(IDBObjectStore.prototype, 'put').mockImplementation(function (this: IDBObjectStore, value, key) {
			const request = put.call(this, value, key);
			if (value.key === 'sync' && value.cursor === '3') this.transaction.abort();
			return request;
		});
		await Promise.all([
			kind === 'delta' ? delta(user, [3], '3') : persistReplace(user, 'a', [1, 2, 3].map(row), '3', true, 'e1'),
			delta(user, [4], '4'),
		]);
		failing.mockRestore();
		expect(await saved(user)).toEqual({ ids: ['i1', 'i2'], cursor: '2' });
	});

	it.each(['upsert', 'removal', 'rename'])('takes no later change after a failed %s', async (kind) => {
		user = `small-${kind}`;
		await delta(user, [1, 2], '2');
		const failing = vi.spyOn(IDBDatabase.prototype, 'transaction')
			.mockImplementationOnce(() => { throw new DOMException('full', 'QuotaExceededError'); });
		if (kind === 'upsert') await persistUpserts(user, 'a', [row(3)], 'e1');
		else if (kind === 'removal') await persistRemovals(user, 'a', ['i1']);
		else await persistRetag(user, 'a', 'c1', ['i1'], 'renamed');
		failing.mockRestore();
		await delta(user, [4], '4');
		expect(await saved(user)).toEqual({ ids: ['i1', 'i2'], cursor: '2' });
	});

	it.each(['upsert', 'removal', 'rename'])('takes no later change when the copy could not be opened for a %s', async (kind) => {
		user = `closed-${kind}`;
		const failing = vi.spyOn(indexedDB, 'open').mockImplementationOnce(() => { throw new Error('no storage'); });
		if (kind === 'upsert') await persistUpserts(user, 'a', [row(3)], 'e1');
		else if (kind === 'removal') await persistRemovals(user, 'a', ['i1']);
		else await persistRetag(user, 'a', 'c1', ['i1'], 'renamed');
		expect(failing).toHaveBeenCalledTimes(1);
		failing.mockRestore();
		await delta(user, [4], '4');
		expect(await saved(user)).toEqual({ ids: [], cursor: '0' });
	});

	it('still takes no later change after a replacement that was out of date', async () => {
		user = 'outofdate';
		await delta(user, [1, 2, 5], '5');
		const failing = vi.spyOn(IDBDatabase.prototype, 'transaction')
			.mockImplementationOnce(() => { throw new DOMException('full', 'QuotaExceededError'); });
		await persistRemovals(user, 'a', ['i1']);
		failing.mockRestore();
		expect(await persistReplace(user, 'a', [1, 2, 3].map(row), '3', true, 'e1')).toBe(false);
		await delta(user, [6], '6');
		expect((await saved(user)).cursor).toBe('5');
	});

	it('drops a change issued before a wipe, and saves a fresh copy after it', async () => {
		setPersistenceAdmin((user = 'wiped'));
		const asking = beginMembership('a');
		const before = [delta(user, [1], '1'), delta(user, [2], '2')];
		const wiping = wipe(user, 'a');
		finishMembership('a', asking, 'member');
		await Promise.all([...before, wiping]);
		expect(await saved(user)).toEqual({ ids: [], cursor: '0' });
		await delta(user, [1, 2, 3], '3');
		expect(await saved(user)).toEqual({ ids: ['i1', 'i2', 'i3'], cursor: '3' });
	});

	it('writes no partial copy after another tab deleted it', async () => {
		user = 'othertab';
		await delta(user, [1, 2], '2');
		const name = (await indexedDB.databases()).map((d) => d.name!).find((n) => n.includes(user))!;
		await new Promise((done) => { indexedDB.deleteDatabase(name).onsuccess = done; });
		await delta(user, [3], '3');
		expect(await saved(user)).toEqual({ ids: [], cursor: '0' });
	});

	it('uses an earlier answer when the newest question errors', async () => {
		setPersistenceAdmin((user = 'overlap'));
		const first = beginMembership('a');
		const second = beginMembership('a');
		finishMembership('a', first, 'member');
		expect(canPersistWorkspace('a')).toBe(false); // still asking
		finishMembership('a', second, 'unknown');
		expect(canPersistWorkspace('a')).toBe(true);
		const third = beginMembership('a');
		const fourth = beginMembership('a');
		finishMembership('a', third, 'private');
		finishMembership('a', fourth, 'unknown');
		expect(canPersistWorkspace('a')).toBe(false);
	});

	it('never lets an out-of-date answer that arrives last allow saving', async () => {
		setPersistenceAdmin((user = 'stale'));
		const [first, second, third] = [beginMembership('a'), beginMembership('a'), beginMembership('a')];
		finishMembership('a', second, 'private');
		finishMembership('a', first, 'member');
		finishMembership('a', third, 'unknown');
		expect(canPersistWorkspace('a')).toBe(false);

		const [fourth, fifth] = [beginMembership('a'), beginMembership('a')];
		finishMembership('a', fourth, 'member');
		preventWorkspacePersistence('a', 'support');
		finishMembership('a', fifth, 'unknown');
		expect(canPersistWorkspace('a')).toBe(false);

		const [sixth, seventh] = [beginMembership('a'), beginMembership('a')];
		preventWorkspacePersistence('a', 'support');
		finishMembership('a', sixth, 'member');
		finishMembership('a', seventh, 'unknown');
		expect(canPersistWorkspace('a')).toBe(false);
	});

	it('does not wait forever when the session check errors during a membership request', async () => {
		const me = await signIn((user = 'sessionblip'));
		let resolve!: (m: WorkspaceMembership) => void;
		me.mockReturnValueOnce(new Promise((done) => { resolve = done; }));
		const selecting = workspaceStore.setCurrent(workspace('a'));
		vi.mocked(api.auth.session).mockRejectedValueOnce(offline());
		await authStore.load(true).catch(() => undefined);
		resolve(member);
		await selecting;
		expect(await Promise.race([hydrate(user, 'a'), new Promise((done) => setTimeout(() => done('stuck'), 3_000))]))
			.not.toBe('stuck');
	});

	it('never keeps an earlier confirmation for a support view', async () => {
		setPersistenceAdmin((user = 'support'));
		answer('a', 'member');
		expect(canPersistWorkspace('a')).toBe(true);
		answer('a', 'private');
		answer('a', 'unknown');
		expect(canPersistWorkspace('a')).toBe(false);
	});

	it('waits for the newest question when the same workspace is asked again', async () => {
		setPersistenceAdmin((user = 'again'));
		const first = beginMembership('a');
		const writing = delta(user, [1], '1');
		const second = beginMembership('a');
		finishMembership('a', first, 'private');
		finishMembership('a', second, 'member');
		await writing;
		expect(await saved(user)).toEqual({ ids: ['i1'], cursor: '1' });
	});

	it('holds the full list after a reload when the workspace was left during its first load', async () => {
		await signIn((user = 'reload'));
		let resolve!: (r: Awaited<ReturnType<typeof api.items.listIndex>>) => void;
		const list = vi.spyOn(api.items, 'listIndex').mockReturnValueOnce(new Promise((done) => { resolve = done; }));
		await workspaceStore.setCurrent(workspace('a'));
		const loading = localIndex.bootstrap('a', { userId: user });
		await vi.waitFor(() => expect(list).toHaveBeenCalled());
		await workspaceStore.setCurrent(workspace('b'));
		resolve({ items: [1, 2, 3].map(row), total: 3, cursor: '3', includes_unparented_metadata: true, access_epoch: 'e1' });
		await loading;
		await workspaceStore.setCurrent(workspace('a'));
		localIndex.applyDelta('a', [{ ...row(4), deleted: false } as never], '4', true);
		await vi.waitFor(async () => expect((await saved(user)).cursor).toBe('4'));
		expect((await saved(user)).ids).toEqual(['i1', 'i2', 'i3', 'i4']);
	});

	it('still saves a workspace whose membership answers after another is selected', async () => {
		const me = await signIn((user = 'late'));
		let resolve!: (m: WorkspaceMembership) => void;
		me.mockReturnValueOnce(new Promise((done) => { resolve = done; }));
		const first = workspaceStore.setCurrent(workspace('a'));
		const writing = delta(user, [1], '1');
		await workspaceStore.setCurrent(workspace('b'));
		resolve(member);
		await Promise.all([first, writing]);
		expect((await saved(user)).ids).toEqual(['i1']);
	});

	it('saves nothing when a late answer for a workspace already left is a support view', async () => {
		const me = await signIn((user = 'latesupport'));
		let resolve!: (m: WorkspaceMembership) => void;
		me.mockReturnValueOnce(new Promise((done) => { resolve = done; }));
		const first = workspaceStore.setCurrent(workspace('a'));
		const writing = delta(user, [1], '1');
		await workspaceStore.setCurrent(workspace('b'));
		resolve(support);
		await Promise.all([first, writing]);
		expect(canPersistWorkspace('a')).toBe(false);
		expect(canPersistWorkspace('b')).toBe(true);
	});

	it('keeps saving through a refresh that errors, and stops at a refusal', async () => {
		const me = await signIn((user = 'refresh'));
		await workspaceStore.setCurrent(workspace('a'));
		me.mockRejectedValueOnce(offline());
		await workspaceStore.refreshCurrentMembership();
		expect(canPersistWorkspace('a')).toBe(true);
		me.mockRejectedValueOnce(offline());
		await workspaceStore.setCurrent(workspace('a'));
		expect(canPersistWorkspace('a')).toBe(true);
		me.mockRejectedValueOnce(Object.assign(new Error('gone'), { code: 'not_found' }));
		await workspaceStore.setCurrent(workspace('a'));
		expect(canPersistWorkspace('a')).toBe(false);
	});

	it('loads the saved copy when the page reads it just before membership is asked', async () => {
		user = 'warm';
		await delta(user, [1, 2], '2');
		await signIn(user);
		const list = vi.spyOn(api.items, 'listIndex');
		vi.spyOn(api.items, 'changes').mockResolvedValue({
			changes: [], cursor: '2', includes_unparented_metadata: true, access_epoch: 'e1',
		} as never);
		// A page's effects run before its layout's, which selects the workspace.
		const loading = localIndex.bootstrap('a', { userId: user });
		await new Promise((done) => setTimeout(done, 5));
		await Promise.all([workspaceStore.setCurrent(workspace('a')), loading]);
		expect(localIndex.size('a')).toBe(2);
		expect(list).not.toHaveBeenCalled();
	});

	it('reads nothing saved when that question is answered with a support view', async () => {
		user = 'warmsupport';
		await delta(user, [1, 2], '2');
		const me = await signIn(user);
		me.mockResolvedValue(support);
		const reading = hydrate(user, 'a');
		await workspaceStore.setCurrent(workspace('a'));
		expect((await reading).items).toEqual([]);
		localIndex.leaveSupportView('a');
	});

	it('does not wait long for a question nobody asks', async () => {
		setPersistenceAdmin((user = 'unasked'));
		const started = performance.now();
		expect((await hydrate(user, 'a')).durableRead).toBe(false);
		expect(performance.now() - started).toBeLessThan(2_000);
	});

	it('replaces an older copy it could not read before the first load', async () => {
		user = 'ghost';
		await delta(user, [1, 2], '2'); // saved earlier; item 2 is gone since
		await signIn(user);
		vi.spyOn(api.items, 'listIndex').mockImplementation(async () => {
			await workspaceStore.setCurrent(workspace('a')); // the page loads before the layout asks
			return { items: [row(1), row(3)], total: 2, cursor: '3', includes_unparented_metadata: true, access_epoch: 'e1' };
		});
		await localIndex.bootstrap('a', { userId: user });
		await vi.waitFor(async () => expect((await saved(user)).cursor).toBe('3'));
		expect((await saved(user)).ids).toEqual(['i1', 'i3']);
	});
});
