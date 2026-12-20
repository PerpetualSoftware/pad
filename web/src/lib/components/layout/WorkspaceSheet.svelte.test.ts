// TASK-4315 PR 4: Activity lost its bottom-bar slot, so the Workspace sheet lists it.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, cleanup, fireEvent } from '@testing-library/svelte';
import { tick } from 'svelte';
import type { Collection } from '$lib/types';

const h = vi.hoisted(() => ({
	page: { url: new URL('http://localhost/u/ws/activity'), params: {} as Record<string, string> },
	current: { slug: 'ws', owner_username: 'u', name: 'WS', is_guest: false } as Record<string, unknown> | null,
	canEdit: (_id: string) => true
}));
vi.mock('$app/state', () => ({ page: h.page }));
vi.mock('$app/navigation', () => ({ goto: vi.fn(), afterNavigate: vi.fn() }));
vi.mock('$lib/stores/workspace.svelte', () => ({
	workspaceStore: {
		workspaces: [],
		get current() { return h.current; },
		canEditCollection: (id: string) => h.canEdit(id)
	}
}));
vi.mock('$lib/stores/collections.svelte', async () => await import('./workspaceSheet.fixture.svelte'));
vi.mock('$lib/stores/ui.svelte', () => ({ uiStore: { onNavigate: vi.fn() } }));

import WorkspaceSheet from './WorkspaceSheet.svelte';
import { goto } from '$app/navigation';
import {
	setWorkspaceSheetCollections,
	resetWorkspaceSheetCollections
} from './workspaceSheet.fixture.svelte';

beforeEach(() => {
	setWorkspaceSheetCollections([]);
});

afterEach(() => {
	cleanup();
	h.page.url = new URL('http://localhost/u/ws/activity');
	h.page.params = {};
	h.current = { slug: 'ws', owner_username: 'u', name: 'WS', is_guest: false };
	h.canEdit = () => true;
	setWorkspaceSheetCollections([]);
	vi.mocked(goto).mockClear();
});

describe('WorkspaceSheet navigate tiles', () => {
	it('include Activity, lit on the activity page', async () => {
		const { getByText } = render(WorkspaceSheet, { props: { open: true, onclose: vi.fn() } });
		await tick();
		const tile = getByText('Activity').closest('button')!;
		expect(tile.classList.contains('active')).toBe(true);
	});
});

it('shows the current workspace and Switch above Navigate, opening the existing switcher', async () => {
 const { getByRole, getByText } = render(WorkspaceSheet, { open: true, onclose: vi.fn() }); await tick();
 const name = getByText('WS');
 expect(name.compareDocumentPosition(getByText('Navigate')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
 getByRole('button', { name: 'Switch', exact: true }).click(); await tick();
 expect(getByRole('dialog', { name: 'Switch workspace' })).toBeTruthy();
});

it('Switch owns Escape without closing the workspace sheet beneath it', async () => {
 const onclose = vi.fn();
 const { getByRole, queryByRole } = render(WorkspaceSheet, { open: true, onclose });
 await tick();
 getByRole('button', { name: 'Switch', exact: true }).click(); await tick();
 window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
 await tick();
 expect(onclose).not.toHaveBeenCalled();
 expect(queryByRole('dialog', { name: 'Switch workspace' })).toBeNull();
 expect(getByRole('dialog', { name: 'Workspace' })).toBeTruthy();
});

// BUG-4802: owner_username can be ''. Open at its own route, the sheet links under
// that route; anywhere else it shows no tiles rather than app-root links.
describe('WorkspaceSheet with no owner name', () => {
	const orphan = { slug: 'ws', owner_username: '', owner_id: 'u-other', name: 'WS', is_guest: false };
	const tasks = {
		id: 'c1',
		workspace_id: 'ws-1',
		slug: 'tasks',
		name: 'Tasks',
		icon: 'T',
		description: '',
		prefix: 'TASK',
		schema: '{"fields":[]}',
		settings: '{}',
		sort_order: 0,
		is_default: true,
		is_system: false,
		created_at: '',
		updated_at: ''
	} as Collection;

	it('links under the route the workspace is open at', async () => {
		h.current = orphan;
		setWorkspaceSheetCollections([tasks]);
		h.page.url = new URL('http://localhost/x/ws/activity');
		h.page.params = { username: 'x', workspace: 'ws' };
		const { getByText } = render(WorkspaceSheet, { open: true, onclose: vi.fn() });
		await tick();
		getByText('Activity').closest('button')!.click();
		expect(goto).toHaveBeenLastCalledWith('/x/ws/activity');
		getByText('Tasks').closest('button')!.click();
		expect(goto).toHaveBeenLastCalledWith('/x/ws/tasks');
	});

	it('shows no navigation or collections when no prefix can be built', async () => {
		h.current = orphan;
		setWorkspaceSheetCollections([tasks]);
		h.page.url = new URL('http://localhost/');
		const { queryByText } = render(WorkspaceSheet, { open: true, onclose: vi.fn() });
		await tick();
		expect(queryByText('Navigate')).toBeNull();
		expect(queryByText('Activity')).toBeNull();
		expect(queryByText('Tasks')).toBeNull();
	});
});

describe('WorkspaceSheet collection counts and quick capture', () => {
	beforeEach(() => {
		resetWorkspaceSheetCollections();
	});

	it('shows active_item_count for regular collections with items, omits empty ones, and shows item_count for agent collections', async () => {
		const { getByText } = render(WorkspaceSheet, { open: true, onclose: vi.fn(), oncapture: vi.fn() });
		await tick();

		const tasksBtn = getByText('Tasks').closest('button')!;
		expect(tasksBtn.querySelector('.coll-count')?.textContent?.trim()).toBe('3');

		const ideasBtn = getByText('Ideas').closest('button')!;
		expect(ideasBtn.querySelector('.coll-count')).toBeNull();

		const docsBtn = getByText('Docs').closest('button')!;
		expect(docsBtn.querySelector('.coll-count')?.textContent?.trim()).toBe('2');

		const conventionsBtn = getByText('Conventions').closest('button')!;
		expect(conventionsBtn.querySelector('.coll-count')?.textContent?.trim()).toBe('4');
	});

	it('renders quick-add buttons for editable regular collections and not for agent collections', async () => {
		const { getByRole, queryByRole } = render(WorkspaceSheet, {
			open: true,
			onclose: vi.fn(),
			oncapture: vi.fn()
		});
		await tick();

		expect(getByRole('button', { name: 'New Task' })).toBeTruthy();
		expect(getByRole('button', { name: 'New Idea' })).toBeTruthy();
		expect(getByRole('button', { name: 'New Doc' })).toBeTruthy();
		expect(queryByRole('button', { name: 'New Convention' })).toBeNull();
	});

	it('clicking New Idea calls oncapture with the current workspace slug and ideas and does not navigate', async () => {
		const oncapture = vi.fn();
		const { getByRole } = render(WorkspaceSheet, { open: true, onclose: vi.fn(), oncapture });
		await tick();

		await fireEvent.click(getByRole('button', { name: 'New Idea' }));
		expect(oncapture).toHaveBeenCalledTimes(1);
		expect(oncapture).toHaveBeenCalledWith('ws', 'ideas');
		expect(goto).not.toHaveBeenCalled();
	});

	it('omits quick-add buttons when workspaceStore.current is null', async () => {
		h.current = null;
		const { queryByRole } = render(WorkspaceSheet, {
			open: true,
			onclose: vi.fn(),
			oncapture: vi.fn()
		});
		await tick();

		expect(queryByRole('button', { name: /^New / })).toBeNull();
	});

	it('omits the quick-add button when canEditCollection is false for a collection', async () => {
		h.canEdit = (id: string) => id !== 'c-docs';
		const { getByRole, queryByRole } = render(WorkspaceSheet, {
			open: true,
			onclose: vi.fn(),
			oncapture: vi.fn()
		});
		await tick();

		expect(queryByRole('button', { name: 'New Doc' })).toBeNull();
		expect(getByRole('button', { name: 'New Task' })).toBeTruthy();
		expect(getByRole('button', { name: 'New Idea' })).toBeTruthy();
	});

	it('omits all quick-add buttons when no oncapture prop is passed', async () => {
		const { queryByRole } = render(WorkspaceSheet, { open: true, onclose: vi.fn() });
		await tick();

		expect(queryByRole('button', { name: /^New / })).toBeNull();
	});

	it('never nests a button inside another button', async () => {
		render(WorkspaceSheet, { open: true, onclose: vi.fn(), oncapture: vi.fn() });
		await tick();

		expect(document.querySelectorAll('button button')).toHaveLength(0);
	});
});
