import { describe, it, expect, vi, afterEach } from 'vitest';
import { createOneShotFlag } from './oneShotFlag.svelte';

afterEach(() => {
	vi.useRealTimers();
});

describe('createOneShotFlag', () => {
	it('starts off, turns on at trigger and off again after the timeout', () => {
		vi.useFakeTimers();
		const flag = createOneShotFlag(700);
		expect(flag.active).toBe(false);
		expect(flag.trigger()).toBe(true);
		expect(flag.active).toBe(true);
		vi.advanceTimersByTime(699);
		expect(flag.active).toBe(true);
		vi.advanceTimersByTime(1);
		expect(flag.active).toBe(false);
	});

	it('a trigger while on changes nothing and does not extend the timeout', () => {
		vi.useFakeTimers();
		const flag = createOneShotFlag(700);
		flag.trigger();
		vi.advanceTimersByTime(400);
		expect(flag.trigger()).toBe(false);
		vi.advanceTimersByTime(300);
		expect(flag.active).toBe(false);
	});

	it('clear turns it off at once and cancels the timer, so a new trigger gets its full time', () => {
		vi.useFakeTimers();
		const flag = createOneShotFlag(700);
		flag.trigger();
		vi.advanceTimersByTime(500);
		flag.clear();
		expect(flag.active).toBe(false);
		expect(flag.trigger()).toBe(true);
		vi.advanceTimersByTime(500);
		expect(flag.active).toBe(true);
		vi.advanceTimersByTime(200);
		expect(flag.active).toBe(false);
	});

	it('clear when off is harmless', () => {
		const flag = createOneShotFlag(700);
		expect(() => flag.clear()).not.toThrow();
		expect(flag.active).toBe(false);
	});
});
