// `$app/navigation` for specs that leave a page and come Back to it: the
// `snapshot()` registrations are kept, so a spec can capture and restore them.
import { onMount } from 'svelte';
import { navigating } from './app-state-reactive.svelte.ts';

// Written out: app-navigation.ts IS `$app/navigation` here, so it is mocked with this file.
export async function goto(_url: string | URL, _opts?: unknown): Promise<void> {}
export function replaceState(_url: string | URL, _state: unknown): void {}
export function beforeNavigate(_fn: unknown): void {}
export function afterNavigate(_fn: unknown): void {}

type Registration = { id?: string; capture: () => unknown; restore: (value: never) => void };
const mounted = new Set<Registration>();
let arrivingWith: Record<string, unknown> | null = null;

export function snapshot(options: Registration): void {
	onMount(() => {
		// The router is idle: a layout rendered the page late.
		if (arrivingWith && navigating.type === null) restoreInto(options, arrivingWith);
		mounted.add(options);
		return () => mounted.delete(options);
	});
}

function restoreInto(options: Registration, values: Record<string, unknown>) {
	if (options.id! in values) options.restore(values[options.id!] as never);
}

export const history = {
	/** What session storage would hold for the entry being left. */
	leave: (): Record<string, unknown> =>
		JSON.parse(JSON.stringify(Object.fromEntries([...mounted].map((r) => [r.id, r.capture()])))),
	/** Call before mounting: the values are there when the page mounts late. */
	arriveIdle: (values: Record<string, unknown> | null) => {
		arrivingWith = values;
	},
	/** Call before mounting, then `popped` once the page's effects have run. */
	pop: () => {
		navigating.type = 'popstate';
	},
	popped: (values: Record<string, unknown>) => {
		for (const r of mounted) restoreInto(r, values);
		navigating.type = null;
	}
};
