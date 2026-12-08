// TASK-4315 PR 3b: the TopBar's Chat button.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, cleanup } from '@testing-library/svelte';
import { tick } from 'svelte';

const h = vi.hoisted(() => ({
	unread: 0,
	chatOn: true,
	authed: true,
	open: vi.fn(),
	close: vi.fn(),
	isOpen: false,
	routeMode: false,
	target: null as null | { kind: 'inbox' } | { kind: 'thread'; n: number },
	plain: (e: MouseEvent) =>
		!e.defaultPrevented && e.button === 0 && !e.ctrlKey && !e.metaKey && !e.shiftKey && !e.altKey
}));
vi.mock('$lib/stores/chat.svelte', () => ({
	chatStore: {
		get unreadTotal() {
			return h.unread;
		}
	}
}));
vi.mock('$lib/stores/chatSetting.svelte', () => ({
	chatSetting: {
		get enabled() {
			return h.chatOn;
		}
	}
}));
vi.mock('$lib/stores/auth.svelte', () => ({
	authStore: {
		get authenticated() {
			return h.authed;
		}
	}
}));
vi.mock('$lib/stores/chatSurface.svelte', () => ({
	chatSurface: {
		get isOpen() {
			return h.isOpen;
		},
		get target() {
			return h.target;
		},
		get routeMode() {
			return h.routeMode;
		},
		open: h.open,
		close: h.close,
		handleLinkClick: (e: MouseEvent, href: string) => {
			if (!h.plain(e)) return;
			e.preventDefault();
			h.open(href);
		}
	},
	plainLeftClick: h.plain
}));

import ChatButton from './ChatButton.svelte';

async function mount(props: Record<string, unknown> = {}) {
	render(ChatButton, { props });
	await tick();
	return document.querySelector('a') as HTMLAnchorElement | null;
}

beforeEach(() => {
	h.unread = 0;
	h.chatOn = true;
	h.authed = true;
	h.isOpen = false;
	h.routeMode = false;
	h.target = null;
	h.open.mockReset();
	h.close.mockReset();
});

function click(a: HTMLElement, init: MouseEventInit = {}) {
	const e = new MouseEvent('click', { bubbles: true, cancelable: true, ...init });
	a.dispatchEvent(e);
	return e;
}
afterEach(cleanup);

describe('ChatButton', () => {
	it('renders nothing while Chat is off, whatever is unread', async () => {
		h.chatOn = false;
		h.unread = 4;
		expect(await mount()).toBeNull();
	});

	it('renders nothing when signed out', async () => {
		h.authed = false;
		expect(await mount()).toBeNull();
	});

	it('is a link to /messages named Chat, with no badge at 0', async () => {
		const a = (await mount())!;
		expect(a.getAttribute('href')).toBe('/messages');
		expect(a.getAttribute('aria-label')).toBe('Chat');
		expect(document.querySelector('.unread-badge')).toBeNull();
	});

	it('names the unread count and shows the badge', async () => {
		h.unread = 3;
		const a = (await mount())!;
		expect(a.getAttribute('aria-label')).toBe('Chat, 3 unread');
		expect(document.querySelector('.unread-badge')).not.toBeNull();
	});

	it('a plain click opens the surface; a modified click keeps the href', async () => {
		const a = (await mount())!;
		a.click();
		expect(h.open).toHaveBeenCalledWith('/messages');
		h.open.mockReset();
		a.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, ctrlKey: true }));
		expect(h.open).not.toHaveBeenCalled();
	});

	it('marks itself current while Chat is open', async () => {
		h.isOpen = true;
		const a = (await mount())!;
		expect(a.getAttribute('aria-current')).toBe('true');
	});

	it('the compact variant keeps the name and the badge, drops the visible label', async () => {
		h.unread = 2;
		const a = (await mount({ compact: true }))!;
		expect(a.classList.contains('compact')).toBe(true);
		expect(a.getAttribute('aria-label')).toBe('Chat, 2 unread');
		expect(a.querySelector('.chat-label')).toBeNull();
		expect(a.querySelector('.unread-badge')).not.toBeNull();
	});
});

// TASK-5030: the menubar button toggles Chat closed from the conversation list.
describe('ChatButton toggle', () => {
	it('open on the inbox: a plain click closes the surface and opens nothing', async () => {
		h.isOpen = true;
		h.target = { kind: 'inbox' };
		const a = (await mount())!;
		const e = click(a);
		expect(h.close).toHaveBeenCalledTimes(1);
		expect(h.open).not.toHaveBeenCalled();
		expect(e.defaultPrevented).toBe(true);
	});

	it('open on a thread: a plain click goes back to the list, not closed', async () => {
		h.isOpen = true;
		h.target = { kind: 'thread', n: 4 };
		const a = (await mount())!;
		click(a);
		expect(h.open).toHaveBeenCalledWith('/messages');
		expect(h.close).not.toHaveBeenCalled();
	});

	it('closed: a plain click opens the inbox', async () => {
		const a = (await mount())!;
		click(a);
		expect(h.open).toHaveBeenCalledWith('/messages');
		expect(h.close).not.toHaveBeenCalled();
	});

	it.each([
		['ctrl', { ctrlKey: true }],
		['meta', { metaKey: true }],
		['shift', { shiftKey: true }],
		['middle', { button: 1 }]
	] as const)('open on the inbox: a %s click keeps the href, closes nothing', async (_name, init) => {
		h.isOpen = true;
		h.target = { kind: 'inbox' };
		const a = (await mount())!;
		const e = click(a, init);
		expect(h.close).not.toHaveBeenCalled();
		expect(h.open).not.toHaveBeenCalled();
		expect(e.defaultPrevented).toBe(false);
	});

	it('route mode (the page is /messages): the click is the link, never a close', async () => {
		h.routeMode = true;
		h.target = { kind: 'inbox' };
		const a = (await mount())!;
		click(a);
		expect(h.close).not.toHaveBeenCalled();
		expect(h.open).toHaveBeenCalledWith('/messages');
	});
});
