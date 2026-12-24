// Runs in the jsdom vitest project (filename ends `.svelte.test.ts`).
//
// TASK-3590: the mobile quick-capture sheet keeps the user's place. "Add"
// creates the item, stays open with an empty title for the next capture and
// confirms with a toast that links to the item. "Add and open" closes and
// navigates as the sheet always did.
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, cleanup, fireEvent, screen } from '@testing-library/svelte';
import { tick } from 'svelte';

const created = vi.hoisted(() => ({ n: 0 }));

vi.mock('#lib/api/client.ts', () => ({
	api: {
		workspaces: { me: vi.fn(async () => ({ role: 'owner' })) },
	collections: { list: vi.fn(async () => [{id: 'tasks', slug:'tasks', name:'Tasks', fields: '[]', settings:'{}'}]) },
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
	workspaceStore: { canEditCollection: () => true, workspaces: [{id:'ws',slug:'ws',name:'First',owner_username:'u'},{id:'other',slug:'other',name:'Last',owner_username:'v'},{id:'orphan',slug:'orphan',name:'Orphan',owner_username:'',owner_id:'u-other'}], current: null },
}));
vi.mock('#lib/stores/collections.svelte.ts', async () => await import('./sidebarQuickAdd.fixture.svelte'));

import QuickCaptureSheet from './QuickCaptureSheet.svelte';
import { goto } from '$app/navigation';
import { api } from '#lib/api/client.ts';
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
	vi.mocked(goto).mockClear();
	vi.mocked(api.items.create).mockClear();
	for (const t of [...toastStore.toasts]) toastStore.dismiss(t.id);
});


import { lastWorkspace } from '#lib/stores/lastWorkspace.svelte.ts';
it('captures into the last workspace and lets a You page change it', async () => {
	lastWorkspace.note('v', 'other');
	render(QuickCaptureSheet, { open: true, onclose: vi.fn(), wsSlug: undefined, wsPrefix: '' }); await settle();
	const select = screen.getByRole('combobox', { name: 'Workspace' });
	expect(select).toHaveValue('other');
	await fireEvent.input(title(), { target: { value: 'Last workspace task' } });
	await fireEvent.click(screen.getByRole('button', { name: 'Add' })); await settle();
	expect(vi.mocked(api.items.create).mock.calls[0][0]).toBe('other');
	await fireEvent.change(select, { target: { value: 'ws' } }); await settle();
	await fireEvent.input(title(), { target: { value: 'First workspace task' } });
	await fireEvent.click(screen.getByRole('button', { name: 'Add' })); await settle();
	expect(vi.mocked(api.items.create).mock.calls[1][0]).toBe('ws');
});

it('shows no empty-state message while the workspace collections load (TASK-4545 review)', async () => {
	let release: (v: unknown) => void = () => {};
	vi.mocked(api.collections.list).mockImplementationOnce(() => new Promise(r => { release = r; }) as never);
	render(QuickCaptureSheet, { props: { open: true, onclose: () => {}, wsSlug: undefined, wsPrefix: '' } });
	for (let i = 0; i < 5; i++) await tick();
	expect(screen.getByRole('status').textContent).toContain('Loading collections');
	expect(document.querySelector('.capture-empty')).toBeNull();
	release([]);
});

// BUG-4802: a workspace with no owner name gets no link to the new item (the
// old prefix was `//orphan`, a link to another host).
it('captures into a workspace with no owner name without building a link', async () => {
	render(QuickCaptureSheet, { open: true, onclose: vi.fn(), wsSlug: undefined, wsPrefix: '' }); await settle();
	await fireEvent.change(screen.getByRole('combobox', { name: 'Workspace' }), { target: { value: 'orphan' } }); await settle();
	await fireEvent.input(title(), { target: { value: 'Orphan task' } });
	await fireEvent.click(screen.getByRole('button', { name: 'Add' })); await settle();
	expect(vi.mocked(api.items.create).mock.calls[0][0]).toBe('orphan');
	const toast = toastStore.toasts.at(-1);
	expect(toast?.message).toBe('Added TASK-1');
	expect(toast?.link).toBeFalsy();
	expect(toast?.action).toBeFalsy();
	await fireEvent.input(title(), { target: { value: 'Orphan task two' } });
	await fireEvent.keyDown(title(), { key: 'Enter', metaKey: true }); await settle();
	expect(api.items.create).toHaveBeenCalledTimes(2);
	expect(goto).not.toHaveBeenCalled();
});
