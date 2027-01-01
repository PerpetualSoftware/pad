import { authStore } from '#lib/stores/auth.svelte.ts';

/**
 * Unfinished new comments, by item id. In memory only: they outlast the editor
 * they were typed in, not the page.
 */
const drafts = new Map<string, string>();

export function getCommentDraft(itemId: string): string | undefined {
	return drafts.get(itemId);
}

/** A blank draft is no draft. */
export function setCommentDraft(itemId: string, markdown: string): void {
	if (markdown.trim() === '') drafts.delete(itemId);
	else drafts.set(itemId, markdown);
}

export function clearCommentDraft(itemId: string): void {
	drafts.delete(itemId);
}

// A draft belongs to the user who typed it.
authStore.onIdentityChange(() => drafts.clear());
