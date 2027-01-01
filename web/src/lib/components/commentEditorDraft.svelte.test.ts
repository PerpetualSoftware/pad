// An unfinished comment outlives its editor (BUG-5593): kept in memory per
// `draftKey`, dropped once posted, and never shown to the next signed-in user.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { mount, unmount, flushSync } from 'svelte';

const h = vi.hoisted(() => ({ userId: 'user-1' }));
vi.mock('#lib/api/client.ts', () => ({
	api: {
		auth: { session: async () => ({ authenticated: true, user: { id: h.userId } }) },
		attachments: { downloadUrl: () => '', upload: vi.fn() },
	},
}));

const { authStore } = await import('#lib/stores/auth.svelte.ts');
const CommentEditor = (await import('./CommentEditor.svelte')).default;

type Handle = { appendMarkdown: (markdown: string) => boolean };

const mounted = new Set<Handle>();

function open(draftKey: string, onSubmit: () => void | Promise<void> = () => {}) {
	const target = document.body.appendChild(document.createElement('div'));
	const handle = mount(CommentEditor, {
		target,
		props: { wsSlug: 'ws', itemId: draftKey, draftKey, onSubmit },
	}) as unknown as Handle;
	mounted.add(handle);
	flushSync();
	return {
		target,
		type(text: string) {
			expect(handle.appendMarkdown(text)).toBe(true);
			flushSync();
		},
		text: () => target.querySelector('.ProseMirror')!.textContent,
		close() {
			mounted.delete(handle);
			unmount(handle as never);
		},
	};
}

async function signIn(userId: string) {
	h.userId = userId;
	await authStore.load();
}

beforeEach(() => signIn('user-1'));

afterEach(() => {
	for (const handle of mounted) unmount(handle as never);
	mounted.clear();
	document.body.innerHTML = '';
});

describe('CommentEditor draftKey', () => {
	it('brings unfinished text back for its key and not for another', () => {
		const first = open('kept-A');
		first.type('Half a thought');
		first.close();

		expect(open('kept-B').text()).toBe('');

		const again = open('kept-A');
		expect(again.text()).toBe('Half a thought');
		expect(again.target.textContent).toContain('Draft restored');
	});

	it('starts empty after the comment was posted', async () => {
		const onSubmit = vi.fn(async () => {});
		const first = open('posted', onSubmit);
		first.type('A finished thought');
		first.target.querySelector<HTMLButtonElement>('.ce-submit')!.click();
		await vi.waitFor(() => expect(first.text()).toBe(''));
		expect(onSubmit).toHaveBeenCalledWith('A finished thought');
		first.close();

		expect(open('posted').text()).toBe('');
	});

	it('starts empty for the next signed-in user', async () => {
		const closedBefore = open('closed-before');
		closedBefore.type('Private to user 1');
		closedBefore.close();
		const closedAfter = open('closed-after');
		closedAfter.type('Also private');

		await signIn('user-2');
		// The old editor is still up and still changes: none of it may be kept.
		closedAfter.type('and more');
		closedAfter.close();

		expect(open('closed-before').text()).toBe('');
		expect(open('closed-after').text()).toBe('');
	});
});
