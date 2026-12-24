// Where the reader was on a page, kept per history entry with SvelteKit's
// `snapshot()`, for pages that lose it when they leave the screen.

import { untrack } from 'svelte';
import { snapshot } from '$app/navigation';
import { navigating } from '$app/state';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { viewport } from '#lib/stores/breakpoint.svelte.ts';
import { isRecord } from './stored.ts';

interface PlaceOptions<T> {
	/** Names the value in session storage. Unique among the mounted components. */
	id: string;
	/** The place now, or null when there is none to keep. */
	capture: () => T | null;
	/** Checks a stored value, which can have an older shape. Null means unusable. */
	read: (stored: unknown) => T | null;
	restore: (place: T) => void;
	/** Drops everything a restore can have set: another user has signed in. */
	forget: () => void;
}

/** The scroller of the pages outside a workspace: the document on a phone. */
export function pageScroller(): HTMLElement | Window {
	return viewport.isMobile ? window : (document.querySelector<HTMLElement>('.main-content') ?? window);
}

/** `snapshot()` for one signed-in user: another user's value is never restored. */
export function userSnapshot<T>(opts: PlaceOptions<T>): void {
	const signedIn = () => authStore.user?.id ?? '';
	let user = untrack(signedIn);
	snapshot<unknown>({
		id: opts.id,
		// What is on the page still belongs to `user` until the effect below has run.
		capture: () => (signedIn() === user ? { user, place: opts.capture() } : null),
		restore: (stored) => {
			if (!isRecord(stored) || stored.user !== signedIn()) return;
			const place = opts.read(stored.place);
			if (place) opts.restore(place);
		}
	});
	$effect(() => {
		const next = signedIn();
		untrack(() => {
			if (next === user) return;
			const had = user;
			user = next;
			if (had) opts.forget();
		});
	});
}

/**
 * The place of a page that unmounts when it is left. It is restored only while
 * the page is arriving, so a Back that stays on the page (closing the side pane
 * on a desktop) changes nothing.
 *
 * SvelteKit restores after the new page's effects have run. A page that waits
 * for `arrived` before it loads and renders loads once, for the restored place,
 * and never shows the defaults first. On a fresh visit `arrived` is set in the
 * page's first effects, before anything is painted. Call this before the effect
 * that loads, and after any effect that sets the same state.
 */
export function createBackPlace<T>(opts: PlaceOptions<T>): { readonly arrived: boolean } {
	let arrived = $state(false);
	userSnapshot({
		...opts,
		restore: (place) => {
			if (!arrived) opts.restore(place);
		}
	});
	$effect(() => {
		// Kit clears `navigating` right after it has restored.
		if (navigating.type !== 'popstate') untrack(() => (arrived = true));
	});
	return {
		get arrived() {
			return arrived;
		}
	};
}
