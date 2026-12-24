// Runs in the jsdom vitest project (filename ends `.svelte.test.ts`).
//
// TASK-3590: the mobile quick-capture sheet keeps the user's place. "Add"
// creates the item, stays open with an empty title for the next capture and
// confirms with a toast that links to the item. "Add and open" closes and
// navigates as the sheet always did.
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, cleanup, fireEvent, screen } from '@testing-library/svelte';
import { tick } from 'svelte';

// jsdom has no Web Animations API, which DockedSheet's fly/fade outros use.
if (!('animate' in Element.prototype)) {
	(Element.prototype as unknown as { animate: unknown }).animate = function () {
		const animation = {
			onfinish: null as null | (() => void),
			cancel() {},
			finish() {},
			currentTime: 0,
			addEventListener() {},
			finished: Promise.resolve(),
		};
		queueMicrotask(() => animation.onfinish?.());
		return animation;
	};
}

const created = vi.hoisted(() => ({ n: 0 }));

const workspaceCollections = vi.hoisted(() => ({
	a: [
		{
			id: 'c-a-tasks',
			workspace_id: 'ws-a',
			slug: 'tasks',
			name: 'Tasks',
			icon: '✅',
			description: '',
			prefix: 'TASK',
			schema: '{"fields":[]}',
			settings: '{}',
			sort_order: 0,
			is_default: true,
			is_system: false,
			created_at: '2026-01-01T00:00:00Z',
			updated_at: '2026-01-01T00:00:00Z',
		},
		{
			id: 'c-a-ideas',
			workspace_id: 'ws-a',
			slug: 'ideas',
			name: 'Ideas',
			icon: '💡',
			description: '',
			prefix: 'IDEA',
			schema: '{"fields":[]}',
			settings: '{}',
			sort_order: 1,
			is_default: false,
			is_system: false,
			created_at: '2026-01-01T00:00:00Z',
			updated_at: '2026-01-01T00:00:00Z',
		},
	],
	b: [
		{
			id: 'c-b-tasks',
			workspace_id: 'ws-b',
			slug: 'tasks',
			name: 'Tasks',
			icon: '✅',
			description: '',
			prefix: 'TASK',
			schema: '{"fields":[]}',
			settings: '{}',
			sort_order: 0,
			is_default: true,
			is_system: false,
			created_at: '2026-01-01T00:00:00Z',
			updated_at: '2026-01-01T00:00:00Z',
		},
	],
}));

vi.mock('#lib/api/client.ts', () => ({
	api: {
		workspaces: {
			me: vi.fn(async (_slug: string) => ({ role: 'owner' })),
		},
		collections: {
			list: vi.fn(async (slug: string) => workspaceCollections[slug as keyof typeof workspaceCollections] ?? []),
		},
		items: {
			create: vi.fn(async (_ws: string, _coll: string, body: { title: string }) => {
				created.n++;
				return { id: `i${created.n}`, slug: `s${created.n}`, title: body.title, collection_prefix: 'TASK', item_number: created.n };
			}),
		},
	},
	isPlanLimitError: () => false,
}));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: {
		canEditCollection: () => true,
		workspaces: [
			{ id: 'ws-a', slug: 'a', name: 'Workspace A', owner_username: 'u' },
			{ id: 'ws-b', slug: 'b', name: 'Workspace B', owner_username: 'u' },
		],
	},
}));
vi.mock('#lib/stores/collections.svelte.ts', async () => await import('./workspaceSheet.fixture.svelte'));

import QuickCaptureSheet from './QuickCaptureSheet.svelte';
import { goto } from '$app/navigation';
import { api } from '#lib/api/client.ts';
import { lastWorkspace } from '#lib/stores/lastWorkspace.svelte.ts';
import { toastStore } from '#lib/stores/toast.svelte.ts';

function title(): HTMLTextAreaElement {
	return screen.getByRole('textbox', { name: 'New item title' }) as HTMLTextAreaElement;
}

async function settle() {
	for (let i = 0; i < 4; i++) await tick();
}

function mount() {
	const onclose = vi.fn();
	render(QuickCaptureSheet, { open: true, onclose, wsSlug: 'ws', wsPrefix: '/u/ws' });
	return onclose;
}

beforeEach(() => {
	cleanup();
	created.n = 0;
	lastWorkspace.clear();
	vi.mocked(goto).mockClear();
	vi.mocked(api.items.create).mockClear();
	vi.mocked(api.collections.list).mockClear();
	vi.mocked(api.workspaces.me).mockClear();
	for (const t of [...toastStore.toasts]) toastStore.dismiss(t.id);
});

describe('QuickCaptureSheet keeps your place (TASK-3590)', () => {
	it('Add creates, stays open with an empty title and confirms with a linked toast', async () => {
		const onclose = mount();
		await tick();
		await fireEvent.input(title(), { target: { value: 'jot this down' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Add' }));
		await settle();

		expect(api.items.create).toHaveBeenCalledTimes(1);
		expect(goto, 'Add navigated away').not.toHaveBeenCalled();
		expect(onclose, 'Add closed the sheet').not.toHaveBeenCalled();
		expect(title().value).toBe('');
		const toast = toastStore.toasts.at(-1);
		expect(toast?.message).toBe('Added TASK-1');
		expect(toast?.link).toBe('/u/ws/tasks/TASK-1?new=1');
		expect(toast?.action?.label).toBe('Open');
	});

	it('two Adds in a row create two items without navigating', async () => {
		mount();
		await tick();
		for (const t of ['first', 'second']) {
			await fireEvent.input(title(), { target: { value: t } });
			await fireEvent.keyDown(title(), { key: 'Enter' });
			await settle();
		}
		expect(vi.mocked(api.items.create).mock.calls.map((c) => (c[2] as { title: string }).title)).toEqual(['first', 'second']);
		expect(goto).not.toHaveBeenCalled();
	});

	it('the dismiss button reads Close, not Cancel, and closes without creating (BUG-4004)', async () => {
		const onclose = mount();
		await tick();
		expect(screen.queryByRole('button', { name: 'Cancel' }), 'the dismiss button still reads Cancel').toBeNull();
		await fireEvent.input(title(), { target: { value: 'never mind' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Close' }));
		await settle();
		expect(onclose).toHaveBeenCalled();
		expect(api.items.create).not.toHaveBeenCalled();
	});

	it('Add and open closes the sheet and navigates to the new item', async () => {
		const onclose = mount();
		await tick();
		await fireEvent.input(title(), { target: { value: 'open me' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Add and open' }));
		await settle();
		expect(onclose).toHaveBeenCalled();
		expect(goto).toHaveBeenCalledWith('/u/ws/tasks/TASK-1?new=1');
	});

	it('text typed while the create was in flight is kept, not cleared', async () => {
		let resolve!: (v: unknown) => void;
		vi.mocked(api.items.create).mockImplementationOnce(() => new Promise((r) => (resolve = r)));
		mount();
		await tick();
		await fireEvent.input(title(), { target: { value: 'first' } });
		await fireEvent.keyDown(title(), { key: 'Enter' });
		await fireEvent.input(title(), { target: { value: 'next thought' } });
		resolve({ id: 'i1', slug: 's1', title: 'first', collection_prefix: 'TASK', item_number: 1 });
		await settle();
		expect(title().value).toBe('next thought');
	});

	// TASK-3599 (retro of #2067): the same text typed again while the create
	// was in flight is the next capture, not this one.
	it('identical text retyped while the create was in flight is kept', async () => {
		let resolve!: (v: unknown) => void;
		vi.mocked(api.items.create).mockImplementationOnce(() => new Promise((r) => (resolve = r)));
		mount();
		await tick();
		await fireEvent.input(title(), { target: { value: 'call Dana' } });
		await fireEvent.keyDown(title(), { key: 'Enter' });
		await fireEvent.input(title(), { target: { value: '' } });
		await fireEvent.input(title(), { target: { value: 'call Dana' } });
		resolve({ id: 'i1', slug: 's1', title: 'call Dana', collection_prefix: 'TASK', item_number: 1 });
		await settle();
		expect(title().value).toBe('call Dana');
	});

	// TASK-3599: the item is created in the workspace the submit was sent for,
	// so its link points there even if the user switched while it was in flight.
	it("the toast links into the workspace the item was created in, not the one switched to", async () => {
		let resolve!: (v: unknown) => void;
		vi.mocked(api.items.create).mockImplementationOnce(() => new Promise((r) => (resolve = r)));
		const onclose = vi.fn();
		const view = render(QuickCaptureSheet, { open: true, onclose, wsSlug: 'ws', wsPrefix: '/u/ws' });
		await tick();
		await fireEvent.input(title(), { target: { value: 'jot' } });
		await fireEvent.keyDown(title(), { key: 'Enter' });
		await view.rerender({ open: true, onclose, wsSlug: 'other', wsPrefix: '/v/other' });
		resolve({ id: 'i1', slug: 's1', title: 'jot', collection_prefix: 'TASK', item_number: 1 });
		await settle();
		expect(vi.mocked(api.items.create).mock.calls[0][0]).toBe('ws');
		expect(toastStore.toasts.at(-1)?.link).toBe('/u/ws/tasks/TASK-1?new=1');
	});
});

describe('QuickCaptureSheet preselect', () => {
	function collectionSelect(): HTMLSelectElement {
		return screen.getByRole('combobox', { name: 'Collection' }) as HTMLSelectElement;
	}

	function workspaceSelect(): HTMLSelectElement {
		return screen.getByRole('combobox', { name: 'Workspace' }) as HTMLSelectElement;
	}

	it('selects preselect.collection when opening in the matching workspace', async () => {
		render(QuickCaptureSheet, {
			open: true,
			onclose: vi.fn(),
			wsSlug: 'ws',
			wsPrefix: '/u/ws',
			preselect: { workspace: 'ws', collection: 'ideas' },
		});
		await settle();
		expect(collectionSelect().value).toBe('ideas');
	});

	it('keeps the last pick when closed and reopened with preselect null', async () => {
		const onclose = vi.fn();
		const view = render(QuickCaptureSheet, {
			open: true,
			onclose,
			wsSlug: 'ws',
			wsPrefix: '/u/ws',
			preselect: { workspace: 'ws', collection: 'ideas' },
		});
		await settle();
		expect(collectionSelect().value).toBe('ideas');

		await view.rerender({
			open: false,
			onclose,
			wsSlug: 'ws',
			wsPrefix: '/u/ws',
			preselect: { workspace: 'ws', collection: 'ideas' },
		});
		await settle();

		await view.rerender({
			open: true,
			onclose,
			wsSlug: 'ws',
			wsPrefix: '/u/ws',
			preselect: null,
		});
		await settle();
		expect(collectionSelect().value).toBe('ideas');
	});

	it('keeps a pick made without a preselect across close and reopen', async () => {
		const onclose = vi.fn();
		const props = { onclose, wsSlug: 'ws', wsPrefix: '/u/ws', preselect: null };
		const view = render(QuickCaptureSheet, { ...props, open: true });
		await settle();
		expect(collectionSelect().value).toBe('tasks');
		await fireEvent.change(collectionSelect(), { target: { value: 'docs' } });
		await settle();

		await view.rerender({ ...props, open: false });
		await settle();
		await view.rerender({ ...props, open: true });
		await settle();
		expect(collectionSelect().value).toBe('docs');
	});

	it('preserves user select changes while the sheet remains open', async () => {
		render(QuickCaptureSheet, {
			open: true,
			onclose: vi.fn(),
			wsSlug: 'ws',
			wsPrefix: '/u/ws',
			preselect: { workspace: 'ws', collection: 'docs' },
		});
		await settle();
		expect(collectionSelect().value).toBe('docs');

		await fireEvent.change(collectionSelect(), { target: { value: 'tasks' } });
		await settle();
		expect(collectionSelect().value).toBe('tasks');
	});

	it('falls back to tasks when preselect.collection is not in the collections list', async () => {
		render(QuickCaptureSheet, {
			open: true,
			onclose: vi.fn(),
			wsSlug: 'ws',
			wsPrefix: '/u/ws',
			preselect: { workspace: 'ws', collection: 'unknown-slug' },
		});
		await settle();
		expect(collectionSelect().value).toBe('tasks');
	});

	it('ignores preselect when wsSlug is set and differs from preselect.workspace', async () => {
		render(QuickCaptureSheet, {
			open: true,
			onclose: vi.fn(),
			wsSlug: 'a',
			wsPrefix: '/u/a',
			preselect: { workspace: 'b', collection: 'ideas' },
		});
		await settle();
		expect(collectionSelect().value).toBe('tasks');
	});

	it('targets preselect.workspace and loads its collections off a workspace route even after picking another workspace', async () => {
		const onclose = vi.fn();
		const view = render(QuickCaptureSheet, {
			open: true,
			onclose,
			wsSlug: undefined,
			wsPrefix: '',
			preselect: null,
		});
		await settle();

		await fireEvent.change(workspaceSelect(), { target: { value: 'b' } });
		await settle();
		expect(workspaceSelect().value).toBe('b');

		await view.rerender({
			open: false,
			onclose,
			wsSlug: undefined,
			wsPrefix: '',
			preselect: null,
		});
		await settle();
		vi.mocked(api.collections.list).mockClear();
		vi.mocked(api.workspaces.me).mockClear();

		await view.rerender({
			open: true,
			onclose,
			wsSlug: undefined,
			wsPrefix: '',
			preselect: { workspace: 'a', collection: 'ideas' },
		});
		await settle();

		expect(workspaceSelect().value).toBe('a');
		expect(api.collections.list).toHaveBeenCalledWith('a');
		expect(api.collections.list).not.toHaveBeenCalledWith('b');
		expect(collectionSelect().value).toBe('ideas');

		await fireEvent.input(title(), { target: { value: 'New idea in A' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Add' }));
		await settle();

		expect(api.items.create).toHaveBeenCalledTimes(1);
		expect(vi.mocked(api.items.create).mock.calls[0][0]).toBe('a');
		expect(vi.mocked(api.items.create).mock.calls[0][1]).toBe('ideas');
	});
});
