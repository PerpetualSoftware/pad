import { describe, expect, it, vi, afterEach, beforeEach } from 'vitest';
import { cleanup, render, screen } from '@testing-library/svelte';

// TASK-2203 (audit C46): a failed load rendered as "No conventions available."
// with no retry. The library always ships entries, so empty meant "did not
// load", and the page said the opposite.

vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		get identityEpoch() { return 0; },
		get userId() { return 'u1'; },
		get user() { return { id: 'u1', name: 'A', email: 'a@example.com' }; },
		identityFence() { return () => true; },
		onIdentityChange() { return () => {}; },
		clear() {}
	}
}));

const answers = vi.hoisted(() => ({ next: [] as Array<'fail' | 'forbidden' | 'empty'> }));
vi.mock('#lib/api/client.ts', () => ({
	api: {
		library: {
			get: vi.fn(async () => {
				const a = answers.next.shift() ?? 'empty';
				if (a === 'fail') throw new Error('Service unavailable');
				if (a === 'forbidden') throw Object.assign(new Error('Forbidden'), { code: 'forbidden' });
				return { categories: [] };
			}),
			getPlaybooks: vi.fn(async () => ({ categories: [] }))
		},
		items: { listAllByCollection: vi.fn(async () => []) },
		builtins: { list: vi.fn(async () => []) },
		collections: { list: vi.fn(async () => []) }
	}
}));
vi.mock('#lib/collections/canCreateIn.ts', () => ({ canCreateIn: () => true }));
vi.mock('#lib/scroll/restore.svelte.ts', () => ({
	createScrollRestoration: () => ({ snapshot: { capture: () => null, restore: () => {} } })
}));

import { page } from '$app/state';
import { api } from '#lib/api/client.ts';
import { signalRecovered, __resetConnectivityForTests } from '#lib/services/connectivity.svelte.ts';
import LibraryPage from './+page.svelte';

beforeEach(() => {
	answers.next = [];
	vi.mocked(api.library.get).mockClear();
	__resetConnectivityForTests();
	page.params = { username: 'dave', workspace: 'ws' };
});
afterEach(() => cleanup());

describe('Library: a failed load is not an empty library (TASK-2203)', () => {
	it('conventions: the error and a retry; the retry that finds nothing shows the empty line', async () => {
		answers.next = ['fail', 'empty'];
		page.url = new URL('http://localhost/dave/ws/library');
		render(LibraryPage);
		await screen.findByText("Couldn't load the convention library");
		expect(screen.queryByText('No conventions available.')).toBeNull();
		screen.getByRole('button', { name: 'Try again' }).click();
		await screen.findByText('No conventions available.');
		expect(screen.queryByText("Couldn't load the convention library")).toBeNull();
	});

	it('playbooks: the same, on its own tab', async () => {
		answers.next = ['fail'];
		page.url = new URL('http://localhost/dave/ws/library?tab=playbooks');
		render(LibraryPage);
		await screen.findByText("Couldn't load the playbook library");
		expect(screen.queryByText('No playbooks available.')).toBeNull();
	});

	it('a refusal says so and offers no retry', async () => {
		answers.next = ['forbidden'];
		page.url = new URL('http://localhost/dave/ws/library');
		render(LibraryPage);
		await screen.findByText("You don't have access to the convention library");
		expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull();
	});
});

describe('Library: a failed page reloads when the connection returns', () => {
	const get = vi.mocked(api.library.get);

	it.each([
		['conventions', '', "Couldn't load the convention library", 'No conventions available.'],
		['playbooks', '?tab=playbooks', "Couldn't load the playbook library", 'No playbooks available.'],
	])('%s: asks once more and shows the list', async (_tab, search, failure, empty) => {
		answers.next = ['fail', 'empty'];
		page.url = new URL('http://localhost/dave/ws/library' + search);
		render(LibraryPage);
		await screen.findByText(failure);
		signalRecovered();
		await screen.findByText(empty);
		expect(get).toHaveBeenCalledTimes(2);
	});

	it('leaves a healthy page alone', async () => {
		page.url = new URL('http://localhost/dave/ws/library');
		render(LibraryPage);
		await screen.findByText('No conventions available.');
		signalRecovered();
		await new Promise((r) => setTimeout(r, 20));
		expect(get).toHaveBeenCalledTimes(1);
	});

	it('does not ask again after a refusal', async () => {
		answers.next = ['forbidden'];
		page.url = new URL('http://localhost/dave/ws/library');
		render(LibraryPage);
		await screen.findByText("You don't have access to the convention library");
		signalRecovered();
		await new Promise((r) => setTimeout(r, 20));
		expect(get).toHaveBeenCalledTimes(1);
	});
});
