import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { mount, unmount, flushSync } from 'svelte';
import { Editor } from '@tiptap/core';
import StarterKit from '@tiptap/starter-kit';
import { page } from '$app/state';

page.params = { username: 'u', workspace: 'ws' };

vi.mock('#lib/api/client.ts', () => ({
	api: { items: { create: vi.fn() } },
	isPlanLimitError: () => false,
	planLimitMessage: () => '',
}));
vi.mock('#lib/stores/toast.svelte.ts', () => ({ toastStore: { show: vi.fn() } }));
const editable = vi.hoisted(() => ({ ids: new Set<string>(['c-tasks']) }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: { canEditCollection: (id: string) => editable.ids.has(id) },
}));
vi.mock('#lib/stores/localIndex.svelte.ts', () => ({
	localIndex: { scopeEpochFor: () => 0, upsert: vi.fn() },
}));

const EditorBubbleMenu = (await import('./EditorBubbleMenu.svelte')).default;

const DOC = '<p>First paragraph here.</p>';

let target: HTMLDivElement;
let editorHost: HTMLDivElement;
let editor: Editor;
let app: Record<string, unknown> | null = null;

function mountMenu() {
	target = document.body.appendChild(document.createElement('div'));
	app = mount(EditorBubbleMenu, {
		target,
		props: {
			editor,
			wsSlug: 'ws',
			collections: [
				{ id: 'c-tasks', slug: 'tasks', name: 'Tasks', icon: '✓', settings: '{}', schema: '{"fields":[]}' },
			] as never,
		},
	}) as Record<string, unknown>;
	flushSync();
}

beforeEach(() => {
	document.body.innerHTML = '';
	editorHost = document.body.appendChild(document.createElement('div'));
	editor = new Editor({ element: editorHost, content: DOC, extensions: [StarterKit] });
	vi.spyOn(editor.view, 'coordsAtPos').mockReturnValue({
		top: 186,
		bottom: 206,
		left: 100,
		right: 160,
	});
});

afterEach(() => {
	if (app) unmount(app as never);
	app = null;
	editor.destroy();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe('EditorBubbleMenu fixed top positioning', () => {
	it('adds the iOS fixed-origin scroll offset to style.top', () => {
		vi.stubGlobal('innerHeight', 452);
		vi.stubGlobal('scrollY', 308);
		vi.stubGlobal('visualViewport', {
			height: 364,
			offsetTop: 308,
			pageTop: 308,
		});

		mountMenu();
		editor.commands.setTextSelection({ from: 1, to: 10 });
		flushSync();

		const menu = target.querySelector<HTMLElement>('.bubble-menu');
		expect(menu).not.toBeNull();
		// Client y = 186 - 40 - 8 = 138; CSS top = 138 + 308 = 446.
		expect(menu!.style.top).toBe('446px');
	});

	it('leaves style.top in client coordinates when viewport offsets are zero', () => {
		vi.stubGlobal('innerHeight', 452);
		vi.stubGlobal('scrollY', 0);
		vi.stubGlobal('visualViewport', {
			height: 364,
			offsetTop: 0,
			pageTop: 0,
		});

		mountMenu();
		editor.commands.setTextSelection({ from: 1, to: 10 });
		flushSync();

		const menu = target.querySelector<HTMLElement>('.bubble-menu');
		expect(menu).not.toBeNull();
		expect(menu!.style.top).toBe('138px');
	});
});
