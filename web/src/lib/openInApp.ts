export const APP_SCHEME = 'com.perpetualsoftware.pad';
export const ANDROID_PACKAGE = 'com.perpetualsoftware.pad';
export const APP_STORE_ID = '6785342186';
export const APP_STORE_URL = 'https://apps.apple.com/app/id6785342186';
export const PLAY_STORE_URL = 'https://play.google.com/store/apps/details?id=com.perpetualsoftware.pad';

export type Platform = 'android' | 'ios-safari' | 'ios-other' | 'other';

export function detectPlatform(ua: string, maxTouchPoints: number): Platform {
	if (ua.includes('Android')) return 'android';
	const ios = /iPhone|iPad|iPod/.test(ua) || (ua.includes('Macintosh') && maxTouchPoints > 1);
	if (!ios) return 'other';
	const safari = ua.includes('Safari/') && ua.includes('Version/')
		&& !/CriOS|FxiOS|EdgiOS|OPiOS|OPT\/|GSA\/|DuckDuckGo/.test(ua);
	return safari ? 'ios-safari' : 'ios-other';
}

export function androidIntentHref(origin: string, pathname: string): string {
	return `intent://open?url=${encodeURIComponent(origin + pathname)}#Intent;scheme=${APP_SCHEME};package=${ANDROID_PACKAGE};S.browser_fallback_url=${encodeURIComponent(PLAY_STORE_URL)};end`;
}

export function schemeHref(origin: string, pathname: string): string {
	return `${APP_SCHEME}://open?url=${encodeURIComponent(origin + pathname)}`;
}

export function appleItunesMetaContent(origin: string, pathname: string): string {
	return `app-id=${APP_STORE_ID}, app-argument=${origin + pathname}`;
}

const DISMISS_KEY = 'pad-open-in-app-dismissed-until';
const DISMISS_DURATION_MS = 30 * 24 * 60 * 60 * 1000;

export function isOpenInAppDismissed(storage: Pick<Storage, 'getItem'>, now: number): boolean {
	try {
		return now < Number(storage.getItem(DISMISS_KEY));
	} catch {
		return false;
	}
}

export function dismissOpenInApp(storage: Pick<Storage, 'setItem'>, now: number): void {
	try {
		storage.setItem(DISMISS_KEY, String(now + DISMISS_DURATION_MS));
	} catch {
		// Dismissal still applies to this page view when persistence is unavailable.
	}
}

type SchemeWindow = Pick<EventTarget, 'addEventListener' | 'removeEventListener'> & {
	location: { href: string };
	setTimeout(callback: () => void, delay: number): number;
	clearTimeout(id: number): void;
};
type SchemeDocument = Pick<EventTarget, 'addEventListener' | 'removeEventListener'> & {
	readonly visibilityState: string;
};

export function openViaSchemeThenStore(
	win: SchemeWindow,
	doc: SchemeDocument,
	scheme: string,
	storeUrl: string,
	delayMs: number,
): () => void {
	let timer: number | undefined;
	let cancelled = false;
	function cancel() {
		cancelled = true;
		if (timer !== undefined) win.clearTimeout(timer);
		doc.removeEventListener('visibilitychange', onVisibilityChange);
		win.removeEventListener('pagehide', cancel);
	}
	function onVisibilityChange() {
		if (doc.visibilityState === 'hidden') cancel();
	}

	// Listen before opening so an immediate app handoff also cancels the fallback.
	doc.addEventListener('visibilitychange', onVisibilityChange);
	win.addEventListener('pagehide', cancel);
	win.location.href = scheme;
	if (!cancelled) {
		timer = win.setTimeout(() => {
			cancel();
			if (doc.visibilityState === 'visible') win.location.href = storeUrl;
		}, delayMs);
	}
	return cancel;
}
