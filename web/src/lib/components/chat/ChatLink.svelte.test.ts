// TASK-4044 PR 2a-ii: the Chat link and its unread badge.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, cleanup } from '@testing-library/svelte';
import { tick } from 'svelte';

const h = vi.hoisted(() => ({ unread: 0, version: 0, chatOn: true, opened: [] as string[] }));
vi.mock('#lib/stores/chatSurface.svelte.ts', () => ({
	chatSurface: {
		handleLinkClick: (e: MouseEvent, href: string) => {
			if (e.ctrlKey) return;
			e.preventDefault();
			h.opened.push(href);
		}
	}
}));
vi.mock('#lib/stores/chat.svelte.ts', () => ({
	chatStore: {
		get unreadTotal() {
			return h.unread;
		},
		// A decoy: the badge must read unreadTotal and nothing else.
		get version() {
			return h.version;
		}
	}
}));

vi.mock('#lib/stores/chatSetting.svelte.ts', () => ({
	chatSetting: {
		get enabled() {
			return h.chatOn;
		}
	}
}));

import ChatLink from './ChatLink.svelte';

async function mount(unread: number, props: Record<string, unknown> = {}) {
	h.unread = unread;
	h.version = 777;
	render(ChatLink, { props });
	await tick();
	return document.querySelector('a') as HTMLAnchorElement;
}

beforeEach(() => {
	cleanup();
	h.chatOn = true;
});
afterEach(() => cleanup());

describe('ChatLink (TASK-4044)', () => {
	it('renders nothing while the Chat setting is off, whatever is unread (TASK-4315)', async () => {
		h.chatOn = false;
		h.unread = 5;
		render(ChatLink, { props: {} });
		await tick();
		expect(document.querySelector('a')).toBeNull();
		expect(document.querySelector('.unread-badge')).toBeNull();
	});

	it('links to /messages and is labelled Chat', async () => {
		const a = await mount(0);
		expect(a.getAttribute('href')).toBe('/messages');
		expect(a.textContent).toContain('Chat');
	});

	it('hides the badge at 0, with the accessible name "Chat"', async () => {
		const a = await mount(0);
		expect(document.querySelector('.unread-badge')).toBeNull();
		expect(a.getAttribute('aria-label')).toBe('Chat');
	});

	it('shows the count and names it', async () => {
		const a = await mount(5);
		expect(document.querySelector('.unread-badge')?.textContent).toBe('5');
		expect(a.getAttribute('aria-label')).toBe('Chat, 5 unread');
	});

	it('caps the badge at 99+ but names the real count', async () => {
		const a = await mount(150);
		expect(document.querySelector('.unread-badge')?.textContent).toBe('99+');
		expect(a.getAttribute('aria-label')).toBe('Chat, 150 unread');
	});

	it('passes class, role and onclick to the anchor', async () => {
		const onclick = vi.fn();
		const a = await mount(0, { class: 'menu-link', role: 'menuitem', onclick });
		expect(a.classList.contains('menu-link')).toBe(true);
		expect(a.getAttribute('role')).toBe('menuitem');
		a.addEventListener('click', (e) => e.preventDefault());
		a.click();
		expect(onclick).toHaveBeenCalledTimes(1);
	});
});

describe('ChatLink click (TASK-4315 PR 3b)', () => {
	it('runs the caller\'s onclick, then opens through the Chat surface', async () => {
		h.opened = [];
		const onclick = vi.fn();
		const a = await mount(0, { onclick });
		a.click();
		expect(onclick).toHaveBeenCalledTimes(1);
		expect(h.opened).toEqual(['/messages']);
	});

	it('a modified click still runs onclick and leaves the href alone', async () => {
		h.opened = [];
		const onclick = vi.fn();
		const a = await mount(0, { onclick });
		a.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, ctrlKey: true }));
		expect(onclick).toHaveBeenCalledTimes(1);
		expect(h.opened).toEqual([]);
	});
});
