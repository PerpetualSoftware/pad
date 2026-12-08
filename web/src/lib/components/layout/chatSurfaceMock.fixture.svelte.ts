// A reactive stand-in for chatSurface in bar tests: `cs.open` is isOpen, `cs.kind` the open target's kind; the spies record calls.
import { vi } from 'vitest';

export const cs = $state({ open: false, kind: 'inbox' as 'inbox' | 'thread' });
export const parked: Array<() => void> = [];
export const chatSurfaceMock = {
	get isOpen() {
		return cs.open;
	},
	get target() {
		if (!cs.open) return null;
		return cs.kind === 'thread' ? { kind: 'thread' as const, n: 1 } : { kind: 'inbox' as const };
	},
	open: vi.fn(async (_href: string) => {}),
	close: vi.fn(),
	// Mirrors the real contract: false (nothing done) when Chat is closed, true once parked.
	closeThen: vi.fn((run: () => void) => {
		if (!cs.open) return false;
		parked.push(run);
		return true;
	})
};
