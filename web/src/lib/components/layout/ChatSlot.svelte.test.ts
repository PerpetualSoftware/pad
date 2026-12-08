// BUG-4386: the phone bar's Chat slot is a toggle, like the bar's other slots. A tap
// with the Chat sheet open closes it; with the sheet closed it opens the inbox.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, cleanup } from '@testing-library/svelte';
import { tick, flushSync } from 'svelte';
import { cs, chatSurfaceMock } from './chatSurfaceMock.fixture.svelte';

vi.mock('$lib/stores/chatSurface.svelte', async () => ({
	chatSurface: (await import('./chatSurfaceMock.fixture.svelte')).chatSurfaceMock
}));
vi.mock('$lib/stores/chatSetting.svelte', () => ({ chatSetting: { enabled: true } }));
vi.mock('$lib/stores/chat.svelte', () => ({ chatStore: { unreadTotal: 0 } }));

import ChatSlot from './ChatSlot.svelte';

const slot = () => document.querySelector<HTMLButtonElement>('[data-chat-slot]')!;

beforeEach(() => {
	cs.open = false;
	cs.kind = 'inbox';
	chatSurfaceMock.open.mockClear();
	chatSurfaceMock.close.mockClear();
});
afterEach(cleanup);

describe('ChatSlot toggle (BUG-4386)', () => {
	it.each(['inbox', 'thread'] as const)('with the sheet open on the %s, a tap closes it and leaves the bar alone', async (kind) => {
		cs.open = true;
		cs.kind = kind;
		const onopen = vi.fn();
		render(ChatSlot, { onopen });
		await tick();
		slot().click();
		expect(chatSurfaceMock.close).toHaveBeenCalledTimes(1);
		expect(chatSurfaceMock.open).not.toHaveBeenCalled();
		expect(onopen).not.toHaveBeenCalled();
	});

	it('with the sheet closed, a tap closes the bar sheets first, then opens the inbox', async () => {
		const order: string[] = [];
		const onopen = vi.fn(() => order.push('onopen'));
		chatSurfaceMock.open.mockImplementationOnce(async () => {
			order.push('open');
		});
		render(ChatSlot, { onopen });
		await tick();
		slot().click();
		expect(order).toEqual(['onopen', 'open']);
		expect(chatSurfaceMock.open).toHaveBeenCalledWith('/messages');
		expect(chatSurfaceMock.close).not.toHaveBeenCalled();
	});

	it('is lit and expanded while the sheet is open', async () => {
		render(ChatSlot);
		await tick();
		expect(slot().getAttribute('aria-expanded')).toBe('false');
		cs.open = true;
		flushSync();
		expect(slot().getAttribute('aria-expanded')).toBe('true');
		expect(slot().classList.contains('active')).toBe(true);
	});
});
