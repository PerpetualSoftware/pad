import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest';
import { flushSync } from 'svelte';

const route = $state({ pathname: '/u/acme/tasks/task-5' });
vi.mock('$app/state', () => ({
	get page() {
		return { url: { get pathname() { return route.pathname; } } };
	}
}));

let dispose: (() => void) | undefined;

async function load() {
	vi.resetModules();
	const { titleStore } = await import('./title.svelte');
	let read!: () => string;
	dispose = $effect.root(() => {
		read = () => titleStore.title;
	});
	return { store: titleStore, title: () => { flushSync(); return read(); } };
}

beforeEach(() => {
	route.pathname = '/u/acme/tasks/task-5';
});

afterEach(() => {
	dispose?.();
	dispose = undefined;
});

describe('titleStore — unread count prefix', () => {
	it('prefixes item titles when unread count is positive', async () => {
		const { store, title } = await load();
		store.setPageTitle({ workspace: 'Acme', item: 'TASK-5' });
		store.setUnreadCount(2);
		expect(store.unreadCount).toBe(2);
		expect(title()).toBe('(2) TASK-5 · Acme · Pad');
	});

	it('omits prefix when only a section is set', async () => {
		const { store, title } = await load();
		store.setPageTitle({ workspace: 'Acme', section: 'Tasks', item: null });
		store.setUnreadCount(5);
		expect(title()).toBe('Tasks · Acme · Pad');
	});

	it('omits prefix when unread count is 0', async () => {
		const { store, title } = await load();
		store.setPageTitle({ workspace: 'Acme', item: 'TASK-5' });
		store.setUnreadCount(0);
		expect(title()).toBe('TASK-5 · Acme · Pad');
	});

	it('caps displayed prefix at (99+) above 99', async () => {
		const { store, title } = await load();
		store.setPageTitle({ workspace: 'Acme', item: 'TASK-5' });
		store.setUnreadCount(99);
		expect(title()).toBe('(99) TASK-5 · Acme · Pad');
		store.setUnreadCount(100);
		expect(title()).toBe('(99+) TASK-5 · Acme · Pad');
	});

	it('clearPageTitle resets unreadCount to 0', async () => {
		const { store, title } = await load();
		store.setPageTitle({ workspace: 'Acme', item: 'TASK-5' });
		store.setUnreadCount(4);
		expect(store.unreadCount).toBe(4);
		store.clearPageTitle();
		expect(store.unreadCount).toBe(0);
		expect(title()).toBe('Pad');
	});
});
