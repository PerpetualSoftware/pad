// Extract replaces the text it was opened on, and only that text (BUG-5368).
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { mount, unmount, flushSync } from 'svelte';
import { Editor, type Extensions } from '@tiptap/core';
import StarterKit from '@tiptap/starter-kit';
import { Markdown } from 'tiptap-markdown';
import { SafeLink, SAFE_LINK_OPTIONS } from './extensions/safeLink';
import { page } from '$app/state';
import type { Item } from '#lib/types/index.ts';
import { markdownToWikiLinks, unescapeDocLinks } from '#lib/utils/markdown.ts';

page.params = { username: 'u', workspace: 'ws' };

const create = vi.hoisted(() => vi.fn());
vi.mock('#lib/api/client.ts', () => ({
	api: { items: { create } },
	isPlanLimitError: () => false,
	planLimitMessage: () => '',
}));
vi.mock('#lib/stores/toast.svelte.ts', () => ({ toastStore: { show: vi.fn() } }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: { canEditCollection: () => true },
}));
vi.mock('#lib/stores/localIndex.svelte.ts', () => ({
	localIndex: { scopeEpochFor: () => 0, upsert: vi.fn(), getAll: () => [] },
}));

const EditorBubbleMenu = (await import('./EditorBubbleMenu.svelte')).default;

let target: HTMLDivElement;
let editor: Editor;
let app: Record<string, unknown> | null = null;
let release: (item: Item) => void;
const onItemCreated = vi.fn();

const task = (item_number: number) =>
	({ title: 'Alpha', slug: `alpha-${item_number}`, item_number, collection_prefix: 'TASK', collection_slug: 'tasks' }) as Item;

function button(name: string): HTMLButtonElement {
	return Array.from(target.querySelectorAll('button')).find((b) =>
		b.textContent?.trim().startsWith(name)
	) as HTMLButtonElement;
}

/** Select "Alpha", open the Extract form and submit it; the request stays in flight. */
function startExtractingAlpha() {
	editor.commands.setTextSelection({ from: 1, to: 6 });
	flushSync();
	button('Extract').click();
	flushSync();
	button('Create').click();
	flushSync();
	expect(create).toHaveBeenCalledTimes(1);
}

async function finishCreate() {
	release(task(2));
	await vi.waitFor(() => expect(onItemCreated).toHaveBeenCalledTimes(1));
	flushSync();
}

function mountMenu(content: string, extensions: Extensions) {
	const editorHost = document.body.appendChild(document.createElement('div'));
	editor = new Editor({
		element: editorHost,
		content,
		extensions,
	});
	// jsdom has no layout; only the menu's position depends on this.
	vi.spyOn(editor.view, 'coordsAtPos').mockReturnValue({
		top: 10,
		bottom: 20,
		left: 10,
		right: 20,
	});
	target = document.body.appendChild(document.createElement('div'));
	app = mount(EditorBubbleMenu, {
		target,
		props: {
			editor,
			wsSlug: 'ws',
			collections: [
				{ id: 'c-tasks', slug: 'tasks', name: 'Tasks', icon: '✓', settings: '{}', schema: '{"fields":[]}' },
			] as never,
			onItemCreated,
		},
	}) as Record<string, unknown>;
	flushSync();
}

function unmountMenu() {
	if (app) unmount(app as never);
	app = null;
	editor.destroy();
}

beforeEach(() => {
	document.body.innerHTML = '';
	onItemCreated.mockReset();
	create.mockReset();
	create.mockReturnValue(new Promise((resolve) => (release = resolve)));
	mountMenu('<p>Alpha Bravo</p>', [StarterKit]);
});

afterEach(() => {
	unmountMenu();
	vi.restoreAllMocks();
});

describe('Extract while the create request is in flight', () => {
	it('links the extracted text, not text selected meanwhile', async () => {
		startExtractingAlpha();
		editor.commands.setTextSelection({ from: 7, to: 12 });
		flushSync();

		await finishCreate();

		expect(editor.getJSON().content?.[0].content).toMatchObject([
			{ text: 'Alpha', marks: [{ type: 'link', attrs: { href: '/u/ws/tasks/TASK-2' } }] },
			{ text: ' Bravo' },
		]);
	});

	it('leaves the document alone when it was edited meanwhile', async () => {
		startExtractingAlpha();
		editor.commands.insertContentAt(1, 'New ');
		flushSync();

		await finishCreate();

		expect(editor.getText()).toBe('New Alpha Bravo');
	});
});

it('keeps the selected text as the body when the title was changed to a longer one', () => {
	editor.commands.setTextSelection({ from: 1, to: 6 });
	flushSync();
	button('Extract').click();
	flushSync();
	const input = target.querySelector('input') as HTMLInputElement;
	input.value = 'Network recovery plan';
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
	button('Create').click();
	flushSync();

	expect(create).toHaveBeenCalledTimes(1);
	expect(create.mock.calls[0][2]).toMatchObject({
		title: 'Network recovery plan',
		content: 'Alpha',
	});
});

it('keeps a linked phrase as the body when the suggested title is accepted (BUG-5521)', () => {
	unmountMenu();
	mountMenu('[Alpha](https://example.com/a) Bravo', [
		StarterKit.configure({ link: false }),
		SafeLink.configure(SAFE_LINK_OPTIONS),
		Markdown,
	]);
	startExtractingAlpha();

	expect(create.mock.calls[0][2]).toMatchObject({
		title: 'Alpha',
		content: '[Alpha](https://example.com/a)',
	});
});

it('links to the new item when an older one has the same title (BUG-5625)', async () => {
	unmountMenu();
	mountMenu('Alpha Bravo', [
		StarterKit.configure({ link: false }),
		SafeLink.configure(SAFE_LINK_OPTIONS),
		Markdown,
	]);
	startExtractingAlpha();
	await finishCreate();

	const { markdown } = editor.storage as unknown as { markdown: { getMarkdown(): string } };
	const saved = markdownToWikiLinks(unescapeDocLinks(markdown.getMarkdown()), [task(1), task(2)]);
	expect(saved).toBe('[[TASK-2]] Bravo');
});
