// @vitest-environment jsdom
import { afterEach, describe, expect, it } from 'vitest';
import { Editor } from '@tiptap/core';
import StarterKit from '@tiptap/starter-kit';
import { Markdown } from 'tiptap-markdown';
import type { ItemVerification } from '#lib/types/index.ts';
import { AcceptanceVerdicts, acceptanceVerdictKey } from './acceptanceVerdicts';

// TASK-5074: verdict chips after each AC label under the "Acceptance criteria"
// heading. Decorations only: the document, its markdown and the schema must be
// exactly what they are without the extension.

const BODY = [
	'## Scope',
	'',
	'- AC-1: under another heading, never a chip',
	'',
	'## Acceptance criteria',
	'',
	'- AC-1: first criterion',
	'- AC-2: second criterion',
	'- AC-3: third criterion',
	'  - AC-4: nested under AC-3, not a criterion line',
	'- AC-5: <placeholder>',
	'- not a criterion',
	'',
	'```',
	'- AC-2: inside a code block',
	'```',
	'',
	'### Sub-heading inside the section',
	'',
	'- AC-6: still in the section',
	'',
	'## Notes',
	'',
	'- AC-2: after the section',
].join('\n');

function row(criterion: string, over: Partial<ItemVerification> = {}): ItemVerification {
	return {
		id: `v-${criterion}`,
		item_id: 'item-1',
		criterion,
		criterion_hash: 'h',
		spec_seq: 3,
		verdict: 'pass',
		run_id: 'run-1',
		created_at: '2026-12-01T10:00:00Z',
		state: 'current',
		...over
	};
}

let editors: Editor[] = [];
afterEach(() => {
	for (const e of editors) e.destroy();
	editors = [];
	document.body.innerHTML = '';
});

function mount(rows: { list: ItemVerification[] } | null, body = BODY): Editor {
	const element = document.createElement('div');
	document.body.appendChild(element);
	const e = new Editor({
		element,
		extensions: [
			StarterKit,
			Markdown.configure({ html: true }),
			...(rows ? [AcceptanceVerdicts.configure({ getVerdicts: () => rows.list })] : [])
		],
		content: body
	});
	editors.push(e);
	return e;
}

const chips = (e: Editor) => Array.from(e.view.dom.querySelectorAll<HTMLElement>('.ac-verdict'));
const chipLine = (c: HTMLElement) => c.closest('li')?.querySelector('p')?.textContent ?? '';
const markdown = (e: Editor) => (e.storage as unknown as { markdown: { getMarkdown(): string } }).markdown.getMarkdown();

describe('AcceptanceVerdicts', () => {
	it('decorates exactly the AC lines in the section that have a row, after the label', () => {
		const e = mount({
			list: [
				row('AC-1', { verdict: 'pass' }),
				row('AC-2', { verdict: 'fail' }),
				row('AC-4', { verdict: 'pass' }),
				row('AC-5', { verdict: 'pass', state: 'criterion_removed' }),
				row('AC-6', { verdict: 'cant_tell' }),
				row('AC-9', { verdict: 'pass', state: 'criterion_removed' })
			]
		});
		const found = chips(e);
		expect(found.map((c) => c.dataset.criterion)).toEqual(['AC-1', 'AC-2', 'AC-6']);
		expect(found.map((c) => c.dataset.verdict)).toEqual(['pass', 'fail', 'cant_tell']);
		expect(found.map((c) => c.textContent)).toEqual(['pass', 'fail', "can't tell"]);
		expect(found.map(chipLine)).toEqual([
			'AC-1:pass first criterion',
			'AC-2:fail second criterion',
			'AC-6:can\'t tell still in the section'
		]);
		expect(found.every((c) => c.classList.contains(`ac-verdict--${c.dataset.verdict}`))).toBe(true);
		expect(found.every((c) => c.getAttribute('contenteditable') === 'false')).toBe(true);
		expect(found.some((c) => c.closest('pre, code'))).toBe(false);
	});

	it('a criterion with no row shows nothing; no rows shows nothing', () => {
		expect(chips(mount({ list: [] }))).toHaveLength(0);
		const e = mount({ list: [row('AC-3')] });
		expect(chips(e).map((c) => c.dataset.criterion)).toEqual(['AC-3']);
	});

	it('a non-current row is muted and its title gives the state as the reason', () => {
		const e = mount({
			list: [
				row('AC-1'),
				row('AC-2', { state: 'criterion_changed' }),
				row('AC-3', { state: 'superseded' }),
				row('AC-6', { state: 'criterion_removed' })
			]
		});
		const [c1, c2, c3, c6] = chips(e);
		expect(c1.classList.contains('ac-verdict--muted')).toBe(false);
		for (const c of [c2, c3, c6]) expect(c.classList.contains('ac-verdict--muted')).toBe(true);
		expect(c2.title).toContain('criterion changed since this verdict');
		expect(c3.title).toContain('superseded');
		expect(c6.title).toContain('criterion removed');
		expect(c1.title).not.toMatch(/changed|superseded|removed/);
	});

	it('the title carries the code revision (12 chars) and no evidence text', () => {
		const e = mount({ list: [row('AC-1', { code_revision: 'abcdef0123456789abcdef', evidence: 'SECRET EVIDENCE' })] });
		const [c] = chips(e);
		expect(c.title).toContain('abcdef012345');
		expect(c.title).not.toContain('abcdef0123456');
		expect(c.title).not.toContain('SECRET EVIDENCE');
		expect(c.textContent).not.toContain('SECRET EVIDENCE');
	});

	it('possibly_stale adds a hint only; the verdict shown is unchanged', () => {
		const e = mount({
			list: [
				row('AC-1', { verdict: 'pass', possibly_stale: { via: 'TASK-9', merged_sha: '0123456789abcdef0123' } }),
				row('AC-2', { verdict: 'fail' })
			]
		});
		const [c1, c2] = chips(e);
		const hint = c1.querySelector<HTMLElement>('.ac-verdict-stale');
		expect(hint).not.toBeNull();
		expect(hint!.title).toContain('TASK-9');
		expect(hint!.title).toContain('0123456');
		expect(c1.dataset.verdict).toBe('pass');
		expect(c1.classList.contains('ac-verdict--pass')).toBe(true);
		expect(c1.classList.contains('ac-verdict--muted')).toBe(false);
		expect(c1.querySelector('.ac-verdict-label')!.textContent).toBe('pass');
		expect(c2.querySelector('.ac-verdict-stale')).toBeNull();
	});

	it('duplicate AC ids each get the chip', () => {
		const e = mount({ list: [row('AC-1')] }, '## Acceptance criteria\n\n- AC-1: one\n- AC-1: again');
		expect(chips(e)).toHaveLength(2);
	});

	it('a label carrying inline formatting is not a criterion line, as the server reads the raw markdown', () => {
		const e = mount(
			{ list: [row('AC-1'), row('AC-2'), row('AC-3'), row('AC-4')] },
			'## Acceptance criteria\n\n- `AC-1:` code\n- **AC-2:** bold\n- *AC-3*: italic id\n- AC-4: plain, **bold after the label**'
		);
		expect(chips(e).map((c) => c.dataset.criterion)).toEqual(['AC-4']);
	});

	it('only the first Acceptance criteria heading opens a section', () => {
		const e = mount(
			{ list: [row('AC-1'), row('AC-2')] },
			'# Acceptance criteria\n\n- AC-1: a\n\n# Acceptance criteria\n\n- AC-2: b'
		);
		expect(chips(e).map((c) => c.dataset.criterion)).toEqual(['AC-1']);
	});

	it('the meta dispatch rebuilds the chips from the new rows', () => {
		const rows = { list: [] as ItemVerification[] };
		const e = mount(rows);
		expect(chips(e)).toHaveLength(0);
		rows.list = [row('AC-2', { verdict: 'fail' })];
		e.view.dispatch(e.state.tr.setMeta(acceptanceVerdictKey, true));
		expect(chips(e).map((c) => c.dataset.criterion)).toEqual(['AC-2']);
	});

	it('serialises to the same markdown and JSON as without the plugin, with the same schema', () => {
		const a = mount({
			list: [
				row('AC-1'),
				row('AC-2', { state: 'superseded' }),
				row('AC-6', { possibly_stale: { via: 'TASK-1', merged_sha: 'ffffffffff' } })
			]
		});
		const b = mount(null);
		expect(chips(a).length).toBeGreaterThan(0);
		expect(markdown(a)).toBe(markdown(b));
		expect(a.getJSON()).toEqual(b.getJSON());
		expect(a.getText()).toBe(b.getText());
		expect(Object.keys(a.schema.nodes).sort()).toEqual(Object.keys(b.schema.nodes).sort());
		expect(Object.keys(a.schema.marks).sort()).toEqual(Object.keys(b.schema.marks).sort());
	});
});
