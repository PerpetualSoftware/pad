import { createSubscriber } from 'svelte/reactivity';
import { browser } from '$app/env';

export type Theme = 'dark' | 'light';

const STORAGE_KEY = 'pad-theme';
const LIGHT_QUERY = '(prefers-color-scheme: light)';

// Active only while an effect or template reads the theme.
const subscribe = createSubscriber((update) => {
	const media = window.matchMedia(LIGHT_QUERY);
	const observer = new MutationObserver(update);
	observer.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] });
	media.addEventListener('change', update);
	return () => {
		observer.disconnect();
		media.removeEventListener('change', update);
	};
});

/** The same order of precedence as the color rules in app.css. */
function showing(): Theme {
	if (!browser) return 'dark';
	const chosen = document.documentElement.getAttribute('data-theme');
	if (chosen === 'light' || chosen === 'dark') return chosen;
	return window.matchMedia(LIGHT_QUERY).matches ? 'light' : 'dark';
}

/** The app's light or dark theme: the user's choice, else the live system scheme. */
export const themeStore = {
	get current(): Theme {
		subscribe();
		return showing();
	},

	/** The user's choice alone, or 'system' while the page follows the system. */
	get chosen(): Theme | 'system' {
		subscribe();
		const chosen = browser ? document.documentElement.getAttribute('data-theme') : null;
		return chosen === 'light' || chosen === 'dark' ? chosen : 'system';
	},

	/** Apply the saved choice. Without one the page keeps following the system. */
	applySaved() {
		let saved: string | null = null;
		try {
			saved = localStorage.getItem(STORAGE_KEY);
		} catch {
			// Storage unavailable: no saved choice.
		}
		if (saved === 'light' || saved === 'dark') document.documentElement.setAttribute('data-theme', saved);
	},

	toggle() {
		const next: Theme = showing() === 'dark' ? 'light' : 'dark';
		document.documentElement.setAttribute('data-theme', next);
		try {
			localStorage.setItem(STORAGE_KEY, next);
		} catch {
			// Storage unavailable: the page still switches, the choice is not kept.
		}
	}
};
