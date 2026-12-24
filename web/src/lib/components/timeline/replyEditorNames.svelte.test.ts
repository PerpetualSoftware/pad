import { afterEach, expect, it } from 'vitest';
import { cleanup, render } from '@testing-library/svelte';
import { tick } from 'svelte';
import type { Comment } from '#lib/types/index.ts';
import TimelineCommentCard from './TimelineCommentCard.svelte';

afterEach(cleanup);

it('distinguishes editors for replies by the same author', async () => {
	const comment: Comment = {
		id: 'parent', item_id: 'item', workspace_id: 'ws', author: 'Sam', body: 'Question',
		created_by: 'user', source: 'web', created_at: '2026-10-06T12:00:00Z', updated_at: '2026-10-06T12:00:00Z',
	};
	const replies = ['First', 'Second'].map(body => ({ ...comment, id: body, body, author: 'Alex', user_id: 'alex' }));
	const noop = () => {};
	const { container, getByRole } = render(TimelineCommentCard, {
		comment: { ...comment, replies }, wsSlug: 'ws', items: [], currentUserId: 'alex',
		onDelete: noop, onReply: noop, onEdit: noop, onReaction: noop, onRemoveReaction: noop,
	});
	const names = new Set<string | null>();
	for (const reply of replies) {
		container.querySelector<HTMLButtonElement>(`[data-comment-id="${reply.id}"] .edit-btn`)!.click();
		await tick();
		const editor = getByRole('textbox');
		expect(editor).toHaveAccessibleName(/Edit reply.*Alex/);
		names.add(editor.getAttribute('aria-label'));
	}
	expect(names.size).toBe(2);
});
