// TASK-4044 2b-i: the presence dot. Shape and label carry the state, not colour.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render } from '@testing-library/svelte';
import PresenceDot from './PresenceDot.svelte';
import source from './PresenceDot.svelte?raw';
import type { AgentPresence } from '#lib/chat/presence.ts';

const active = { state: 'active', at: '2026-01-01T00:00:00Z', count: 1 } as const;
beforeEach(() => {
	vi.useFakeTimers();
	vi.setSystemTime(new Date('2026-01-01T00:00:40Z'));
});
afterEach(() => {
	cleanup();
	expect(vi.getTimerCount()).toBe(0);
	vi.useRealTimers();
});

const STATES: Array<[AgentPresence, string]> = [
	['online', 'Live · armed'],
	[active, 'Active 40s ago · armed'],
	['connected_not_accepting', 'Connected · not accepting'],
	['offline', 'Offline'],
	['unknown', 'Status unknown']
];

describe('PresenceDot', () => {
	it.each(STATES)('%s is labeled %s', (state, label) => {
		const { getByLabelText } = render(PresenceDot, { props: { state } });
		expect(getByLabelText(label)).toBeTruthy();
	});

	it('the five labels are distinct', () => {
		expect(new Set(STATES.map(([, l]) => l)).size).toBe(5);
	});

	it('unknown is a dashed ring and offline is not', () => {
		const shape = (state: AgentPresence) =>
			render(PresenceDot, { props: { state } }).container.querySelector('.presence-dot')!.getAttribute('data-shape');
		expect(shape('unknown')).toBe('dashed');
		expect(shape('offline')).toBe('solid');
		expect(shape(active)).toBe('ring');
		expect(shape('online')).toBe('solid');
		expect(shape('connected_not_accepting')).toBe('square');
	});

	it.each([
		[1, 'Active 40s ago · armed'],
		[2, '2 sessions active · latest 40s ago']
	] as const)('shows the latest report for %i active sessions', (count, label) => {
		const { container, getByLabelText } = render(PresenceDot, {
			props: { state: { ...active, count }, showLabel: true }
		});
		expect(container.querySelector('.presence-label')?.textContent).toBe(label);
		expect(getByLabelText(label).getAttribute('title')).toBe(
			'Last prompt or tool call this session reported to Pad. It does not mean the agent has read or is acting on your message.'
		);
		expect(container.textContent).not.toMatch(/typing|working on|reading|thinking|streaming|May be working/i);
	});

	it('allows the latest activity time to wrap on narrow rows', () => {
		// jsdom does not lay out text, so check the scoped rule directly.
		const label = source.match(/\.presence-label\s*\{([^}]*)\}/)?.[1];
		expect(label).toMatch(/white-space:\s*normal/);
		expect(label).not.toMatch(/nowrap|ellipsis|overflow:\s*hidden/);
	});

	it('refreshes elapsed seconds every ten seconds and switches to minutes and hours', async () => {
		const { getByLabelText } = render(PresenceDot, { props: { state: active } });
		await vi.advanceTimersByTimeAsync(10_000);
		expect(getByLabelText('Active 50s ago · armed')).toBeTruthy();
		await vi.advanceTimersByTimeAsync(10_000);
		expect(getByLabelText('Active 1m ago · armed')).toBeTruthy();
		vi.setSystemTime(new Date('2026-01-01T01:00:00Z'));
		await vi.advanceTimersByTimeAsync(10_000);
		expect(getByLabelText('Active 1h ago · armed')).toBeTruthy();
	});

	// Section 7: shape AND text. With showLabel the words sit beside the dot, so
	// the dot is decoration and the text is the name a screen reader reads.
	it('showLabel writes the state beside the dot and hides the dot from assistive tech', () => {
		const { container } = render(PresenceDot, { props: { state: 'unknown', showLabel: true } });
		expect(container.querySelector('.presence-label')?.textContent).toBe('Status unknown');
		const dot = container.querySelector('.presence-dot')!;
		expect(dot.getAttribute('aria-hidden')).toBe('true');
		expect(dot.getAttribute('role')).toBeNull();
	});

	it('detail (several armed sessions) goes in the tooltip and is not announced as the state', () => {
		const { container } = render(PresenceDot, {
			props: { state: 'online', showLabel: true, detail: '2 armed sessions' }
		});
		expect(container.querySelector('.presence-wrap')?.getAttribute('title')).toBe('Live · armed. 2 armed sessions');
		expect(container.querySelector('.presence-label')?.textContent).toBe('Live · armed');
	});
});
