/**
 * The comment a Needs You mention link points at (TASK-5031): the `comment`
 * search param of an item page URL, or null. Only an id-shaped value is
 * returned, so nothing downstream ever sees arbitrary text from the URL.
 */
const COMMENT_ID = /^[A-Za-z0-9-]{1,64}$/;

/** Takes a URL or SvelteKit's read-only `page.url`; only `searchParams.get` is read. */
export function commentTargetFromUrl(url: { searchParams: { get(name: string): string | null } }): string | null {
	const id = url.searchParams.get('comment');
	return id !== null && COMMENT_ID.test(id) ? id : null;
}
