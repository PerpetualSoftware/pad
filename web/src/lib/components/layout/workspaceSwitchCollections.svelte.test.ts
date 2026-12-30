// TASK-5434: the collection store keeps the last workspace's list until the
// next one loads. Navigation and capture must not show it under the new
// workspace. Both stores are real here; only the API is a double.
import { beforeEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import type { Collection, Workspace } from '#lib/types/index.ts';

// jsdom has no Web Animations API, which DockedSheet's transitions use.
Element.prototype.animate ??= function () {
	const animation = { onfinish: null as null | (() => void), cancel() {}, finished: Promise.resolve() };
	queueMicrotask(() => animation.onfinish?.());
	return animation as unknown as Animation;
};

vi.mock('#lib/api/client.ts', () => ({
	api: {
		health: vi.fn(async () => ({ version: 'dev', commit: 'abcdef0' })),
		workspaces: { me: vi.fn(async () => ({ role: 'owner', collection_access: 'all' })) },
		collections: { list: vi.fn() },
		items: { create: vi.fn(async () => ({ id: 'i1', slug: 's1', title: 't', collection_prefix: 'TASK', item_number: 1 })) },
	},
	isPlanLimitError: () => false,
	planLimitMessage: () => '',
}));
vi.mock('$app/navigation', () => ({ goto: vi.fn(), afterNavigate: vi.fn(), beforeNavigate: vi.fn() }));

import { page } from '$app/state';
import { api } from '#lib/api/client.ts';
import { collectionStore } from '#lib/stores/collections.svelte.ts';
import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
import QuickCaptureSheet from './QuickCaptureSheet.svelte';
import Sidebar from './Sidebar.svelte';
import WorkspaceSheet from './WorkspaceSheet.svelte';

const workspace = (slug: string) =>
	({ id: `id-${slug}`, slug, name: `Workspace ${slug}`, owner_username: 'u', is_guest: false }) as Workspace;

// Both workspaces have a `tasks` collection; its name and template differ.
const tasksOf = (slug: string) =>
	({
		id: `${slug}-tasks`, workspace_id: `id-${slug}`, slug: 'tasks', name: `Tasks of ${slug}`, icon: 'T', prefix: 'TASK',
		schema: '{"fields":[]}', settings: JSON.stringify({ content_template: `template ${slug}` }), sort_order: 0,
	}) as Collection;

/** The next list request, held until the test answers it. */
function holdList() {
	let resolve!: (rows: Collection[]) => void;
	let reject!: (err: Error) => void;
	vi.mocked(api.collections.list).mockImplementationOnce(
		() => new Promise((res, rej) => { resolve = res; reject = rej; })
	);
	return { land: (rows: Collection[]) => resolve(rows), fail: () => reject(new Error('unreachable')) };
}

async function settle() {
	await new Promise((r) => setTimeout(r, 0));
}

/** Start B's load the way the workspace layout does. */
async function switchToB() {
	const request = holdList();
	void collectionStore.loadCollections('b').catch(() => {});
	await workspaceStore.setCurrent(workspace('b'));
	await settle();
	return request;
}

beforeEach(async () => {
	cleanup();
	vi.mocked(api.items.create).mockClear();
	page.params = { username: 'u', workspace: 'b' };
	page.url = new URL('http://localhost/u/b');
	collectionStore.clear();
	vi.mocked(api.collections.list).mockReset().mockResolvedValueOnce([tasksOf('a')]);
	await workspaceStore.setCurrent(workspace('a'));
	await collectionStore.loadCollections('a');
});

/** Loading, then failed, then B's rows after Retry; never A's. */
async function expectOnlyB(request: ReturnType<typeof holdList>, shown: () => unknown) {
	expect(screen.queryByText('Tasks of a')).toBeNull();
	expect(screen.getByRole('status').textContent).toBe('Loading collections…');

	request.fail();
	await settle();
	expect(screen.queryByText('Tasks of a')).toBeNull();
	expect(screen.getByRole('alert').textContent).toBe("Couldn't load collections.");

	const retried = holdList();
	await fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
	await settle();
	expect(screen.getByRole('status').textContent).toBe('Loading collections…');
	retried.land([tasksOf('b')]);
	await settle();
	expect(shown()).toBeTruthy();
	expect(screen.queryByRole('status')).toBeNull();
	expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull();
}

it("QuickCaptureSheet offers only its workspace's collections and creates with their template", async () => {
	const request = await switchToB();
	render(QuickCaptureSheet, { open: true, onclose: vi.fn(), wsSlug: 'b', wsPrefix: '/u/b' });
	await settle();
	expect(screen.queryByRole('combobox', { name: 'Collection' })).toBeNull();
	await expectOnlyB(request, () => screen.queryByRole('option', { name: 'T Tasks of b' }));

	await fireEvent.input(screen.getByRole('textbox', { name: 'New item title' }), { target: { value: 'jot' } });
	await fireEvent.click(screen.getByRole('button', { name: 'Add' }));
	await settle();
	expect(api.items.create).toHaveBeenCalledWith('b', 'tasks', expect.objectContaining({ title: 'jot', content: 'template b' }));
});

it("Sidebar lists only its workspace's collections", async () => {
	render(Sidebar);
	await settle();
	expect(screen.getByText('Tasks of a')).toBeTruthy();
	const request = await switchToB();
	await expectOnlyB(request, () => screen.queryByText('Tasks of b'));
});

it("WorkspaceSheet lists only its workspace's collections", async () => {
	render(WorkspaceSheet, { open: true, onclose: vi.fn() });
	await settle();
	expect(screen.getByText('Tasks of a')).toBeTruthy();
	const request = await switchToB();
	await expectOnlyB(request, () => screen.queryByText('Tasks of b'));
});
