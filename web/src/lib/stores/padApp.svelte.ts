import { NATIVE_SHELL_MARKER } from './auth.svelte';

/**
 * The channel to the Pad phone app, when this page runs inside one that has it.
 *
 * The app adds `window.padApp` to its own server's pages. Two things go over it:
 * whether a header with the account button is on screen, so the app can drop its own bar
 * and leave only the page's (with the theme the user chose here, for the clock above it),
 * and taps on the menu rows that open the app's own sheets. Android's app also hears of a
 * finger on something the page answers a long press on, and keeps its own link menu shut.
 * A browser, or an app from before this, has no `padApp`: nothing is sent and no row shows.
 */
type PageTheme = 'light' | 'dark' | 'system';
type PadAppMessage = `shown ${PageTheme}` | 'hidden' | 'accounts' | 'share' | 'settings' | 'hold';

interface PadAppChannel {
	postMessage(message: PadAppMessage): void;
}

function channel(): PadAppChannel | null {
	if (typeof window === 'undefined') return null;
	const found = (window as unknown as { padApp?: PadAppChannel }).padApp;
	return typeof found?.postMessage === 'function' ? found : null;
}

/** Going from one page's header to the next leaves a moment with neither. */
const HIDDEN_AFTER_MS = 400;

let headers = 0;
let reported = false;
let theme: PageTheme = 'system';
let hiding: ReturnType<typeof setTimeout> | undefined;

function report(shown: boolean) {
	reported = shown;
	channel()?.postMessage(shown ? `shown ${theme}` : 'hidden');
}

// A page brought back whole by Back mounts nothing again, and the app last heard from
// the page it replaces.
function onPageShow(event: PageTransitionEvent) {
	if (event.persisted) report(headers > 0);
}

export const padApp = {
	/** The page is in a Pad app that can show the page's bar alone. */
	get available() {
		return channel() !== null;
	},
	/**
	 * Whether a long press here is the page's to answer. An Android app from before the
	 * channel opens a link menu of its own on it, and the two would sit on each other.
	 */
	get canHold() {
		const agent = typeof navigator === 'undefined' ? '' : (navigator.userAgent ?? '');
		return channel() !== null || !(agent.includes(NATIVE_SHELL_MARKER) && agent.includes('Android'));
	},
	/** A finger is down on something the page answers a long press on. */
	hold() {
		channel()?.postMessage('hold');
	},
	/** Ask the app for one of its own sheets. */
	open(sheet: 'accounts' | 'share' | 'settings') {
		channel()?.postMessage(sheet);
	},
	/** The user's own choice of theme, or 'system' while the page follows the phone. */
	theme(chosen: PageTheme) {
		if (chosen === theme) return;
		theme = chosen;
		if (reported) report(true);
	},
	/** A header with the account button is on screen until the returned function runs. */
	headerShown(): () => void {
		if (!channel()) return () => {};
		if (headers === 0) window.addEventListener('pageshow', onPageShow);
		headers += 1;
		clearTimeout(hiding);
		if (!reported) report(true);
		let done = false;
		return () => {
			if (done) return;
			done = true;
			headers -= 1;
			if (headers > 0) return;
			clearTimeout(hiding);
			hiding = setTimeout(() => {
				if (headers > 0) return;
				window.removeEventListener('pageshow', onPageShow);
				report(false);
			}, HIDDEN_AFTER_MS);
		};
	}
};
