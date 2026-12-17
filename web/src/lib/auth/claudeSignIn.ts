import type { ReadonlyURLSearchParams } from '$app/state';

// Remember the opt-in for this tab because in-app navigation drops the query string.
export function claudeButtonVisible(
	mode: string | undefined,
	searchParams: ReadonlyURLSearchParams
): boolean {
	const key = 'pad.preview.claude';
	const optedIn = searchParams.get('preview') === 'claude';
	const visible = mode === 'on' || (mode === 'preview' && optedIn);

	try {
		if (typeof sessionStorage === 'undefined') return visible;
		if (optedIn) {
			sessionStorage.setItem(key, '1');
		} else if (mode === 'preview') {
			return sessionStorage.getItem(key) === '1';
		}
	} catch {
		// Use the URL alone when storage is blocked.
	}
	return visible;
}
