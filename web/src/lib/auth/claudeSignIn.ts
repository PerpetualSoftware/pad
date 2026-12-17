import type { ReadonlyURLSearchParams } from '$app/state';

export function claudeButtonVisible(
	mode: string | undefined,
	searchParams: ReadonlyURLSearchParams
): boolean {
	return mode === 'on' || (mode === 'preview' && searchParams.get('preview') === 'claude');
}
