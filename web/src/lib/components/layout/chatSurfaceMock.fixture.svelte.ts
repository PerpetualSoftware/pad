// A reactive stand-in for chatSurface in bar tests: `cs.open` is isOpen, `cs.kind` the open target's kind,
// `cs.routeMode` the page being /messages*; the spies record calls.
import { vi } from 'vitest';

export const cs = $state({ open: false, kind: 'inbox' as 'inbox' | 'thread', routeMode: false });
export const parked: Array<() => void> = [];
export const chatSurfaceMock = {
	get isOpen() {
		return cs.open;
	},
	get target() {
		if (!cs.open) return null;
		return cs.kind === 'thread' ? { kind: 'thread' as const, n: 1 } : { kind: 'inbox' as const };
	},
	get routeMode() {
		return cs.routeMode;
	},
	open: vi.fn(async (_href: string) => {}),
	close: vi.fn(),
	// Mirrors the real contract: a plain left click opens the surface on href (once `ready` settles); anything else is the link.
	handleLinkClick(e: MouseEvent, href: string, ready?: void | Promise<void>) {
		if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
		e.preventDefault();
		if (ready) void ready.then(() => chatSurfaceMock.open(href));
		else void chatSurfaceMock.open(href);
	},
	// Mirrors the real contract: false (nothing done) when Chat is closed, true once parked.
	closeThen: vi.fn((run: () => void) => {
		if (!cs.open) return false;
		parked.push(run);
		return true;
	})
};
