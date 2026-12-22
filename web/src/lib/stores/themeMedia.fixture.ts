import { vi } from 'vitest';

/** A `matchMedia` whose color scheme the test changes, with the change event. */
export function stubSystemScheme(initial: 'light' | 'dark') {
	let scheme = initial;
	const listeners = new Set<() => void>();
	vi.stubGlobal('matchMedia', (query: string) => ({
		media: query,
		get matches() {
			return query === `(prefers-color-scheme: ${scheme})`;
		},
		addEventListener: (_: string, fn: () => void) => listeners.add(fn),
		removeEventListener: (_: string, fn: () => void) => listeners.delete(fn)
	}));
	return {
		set(next: 'light' | 'dark') {
			scheme = next;
			for (const fn of [...listeners]) fn();
		}
	};
}
