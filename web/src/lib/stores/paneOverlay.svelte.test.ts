// Runs in the jsdom vitest project (filename ends `.svelte.test.ts`), which
// compiles the `.svelte.ts` rune module. PaneHost registers its handlers while
// it is open on a phone; the pages read `mobileOverlayActive` to make what it
// covers inert, and the header's Back reads `top` (TASK-2131, TASK-5313).
// The module holds process-wide `$state`, so each test re-imports a fresh copy.
import { describe, it, expect, beforeEach, vi } from 'vitest';

beforeEach(() => {
	vi.resetModules();
});

const pane = () => ({ back: vi.fn(), close: vi.fn() });

// NOTE (BUG-2284): `enter` and its release untrack their read, so a caller in an
// `$effect` cannot depend on what it writes, which would loop
// (`effect_update_depth_exceeded`). That runaway only shows under the real
// browser scheduler, so the phone cases in `pane-controller.spec.ts` guard it.

describe('paneOverlay', () => {
	it('starts with no pane', async () => {
		const { paneOverlay } = await import('./paneOverlay.svelte');
		expect(paneOverlay.mobileOverlayActive).toBe(false);
		expect(paneOverlay.top).toBeUndefined();
	});

	it('hands out the open pane\'s handlers until it is released', async () => {
		const { paneOverlay } = await import('./paneOverlay.svelte');
		const p = pane();
		const release = paneOverlay.enter(p);
		expect(paneOverlay.mobileOverlayActive).toBe(true);
		paneOverlay.top!.back();
		expect(p.back).toHaveBeenCalledOnce();
		expect(p.close).not.toHaveBeenCalled();
		release();
		expect(paneOverlay.mobileOverlayActive).toBe(false);
		expect(paneOverlay.top).toBeUndefined();
	});

	it('keeps the incoming pane when the outgoing one is released after it', async () => {
		// A route change where the incoming PaneHost registers before the outgoing
		// one's effect cleanup runs.
		const { paneOverlay } = await import('./paneOverlay.svelte');
		const outgoing = pane();
		const incoming = pane();
		const releaseOutgoing = paneOverlay.enter(outgoing);
		const releaseIncoming = paneOverlay.enter(incoming);
		releaseOutgoing();
		expect(paneOverlay.mobileOverlayActive).toBe(true);
		paneOverlay.top!.close();
		expect(incoming.close).toHaveBeenCalledOnce();
		expect(outgoing.close).not.toHaveBeenCalled();
		releaseIncoming();
		expect(paneOverlay.mobileOverlayActive).toBe(false);
	});

	it('a second release of the same pane changes nothing', async () => {
		const { paneOverlay } = await import('./paneOverlay.svelte');
		const p = pane();
		const release = paneOverlay.enter(p);
		release();
		paneOverlay.enter(p);
		release();
		expect(paneOverlay.mobileOverlayActive).toBe(true);
	});
});
