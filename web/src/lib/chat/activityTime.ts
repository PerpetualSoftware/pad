import { readable } from 'svelte/store';
import { relativeTime } from '#lib/utils/markdown.ts';

// Share one timer across visible activity labels and stop it with the last subscriber.
export const activityClock = readable(Date.now(), (set) => {
	const tick = () => set(Date.now());
	tick();
	const timer = setInterval(tick, 10_000);
	return () => clearInterval(timer);
});

export function activityAgo(at: string, now: number): string {
	const seconds = Math.max(0, Math.floor((now - Date.parse(at)) / 1000));
	return seconds < 60 ? `${seconds}s ago` : relativeTime(at, now);
}
