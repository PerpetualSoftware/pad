import { describe, expect, it } from 'vitest';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

// TASK-5031 wiring, source-level: mounting ItemDetail or the item route pulls
// in collab, SSE and the pane host. commentTarget.test.ts and
// timelineRevealComment.svelte.test.ts cover the behaviour; this pins that
// the page and ItemDetail use them.

const read = (rel: string) => readFileSync(fileURLToPath(new URL(rel, import.meta.url)), 'utf8');
const detail = read('../components/items/ItemDetail.svelte');
const route = read('../../routes/[username]/[workspace]/[collection]/[slug]/+page.svelte');

/** The body of the $effect that calls revealComment. */
function jumpEffect(): string {
	const at = detail.indexOf('.revealComment(');
	expect(at).toBeGreaterThan(0);
	const start = detail.lastIndexOf('$effect(() => {', at);
	return detail.slice(start, at);
}

describe('ItemDetail ?comment= jump', () => {
	it('derives the target from the URL through commentTargetFromUrl, and not when embedded', () => {
		expect(detail).toContain("import { commentTargetFromUrl } from '#lib/items/commentTarget.ts'");
		expect(detail).toMatch(/const commentTarget = \$derived\(embedded \? null : commentTargetFromUrl\(page\.url\)\)/);
	});

	it('jumps once per item and comment, switching to Details without reading activeTab', () => {
		const body = jumpEffect();
		expect(body).toContain('commentTarget');
		expect(body).toContain('lastCommentJump');
		expect(body).toMatch(/untrack\(\(\) => \{\s*activeTab = 'details';/);
		// Written, never read: a read would self-invalidate the effect.
		expect(body.replace(/activeTab = 'details'/g, '')).not.toMatch(/activeTab/);
		expect(detail).toMatch(/let lastCommentJump = '';/);
	});

	it('forgets the last jump when the target clears, so revisiting the same ?comment= URL jumps again', () => {
		expect(jumpEffect()).toMatch(/if \(!id\) \{\s*lastCommentJump = '';\s*return;\s*\}/);
	});

	it('toasts when the comment is missing', () => {
		expect(detail).toContain("Couldn't find that comment. It may have been deleted.");
	});
});

describe('item route with a ?comment= target', () => {
	it('persistKey is null while a target is present', () => {
		expect(route).toMatch(/persistKey: \(\) =>\s*wsSlug && !commentTargetFromUrl\(page\.url\) \?/);
	});

	it('skips the next snapshot restore after navigating to a target, released on the next navigation', () => {
		expect(route).toMatch(/if \(!commentTargetFromUrl\(nav\.to\.url\)\) return;[\s\S]{0,120}scrollRestoration\.skipNextRestore\(\)/);
		expect(route).toMatch(/beforeNavigate\(\(nav\) => \{[\s\S]{0,80}releaseCommentRestoreSkip\?\.\(\)/);
	});
});
