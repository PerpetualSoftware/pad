import { Extension } from '@tiptap/core';
import { Plugin, PluginKey } from '@tiptap/pm/state';
import { Decoration, DecorationSet } from '@tiptap/pm/view';
import type { Node as PMNode } from '@tiptap/pm/model';
import type { ItemVerification } from '#lib/types/index.ts';

/**
 * Verdict chips on acceptance criteria (TASK-5074).
 *
 * A widget after the `AC-N:` label of each criterion line under the item's
 * "Acceptance criteria" heading, for criteria that have a verdict row.
 * Decorations only: NO node and NO mark, so the persisted markdown, the collab
 * Y.Doc and the schema are untouched and SCHEMA_VERSION (frozen, see
 * internal/collab/schema_version_guard_test.go) does not move. The chip is
 * contenteditable=false and outside the document, so it is never serialised,
 * selected or synced.
 *
 * The section follows internal/acceptance/acceptance.go: the FIRST top-level
 * heading named "Acceptance criteria" (any level, case-insensitive) up to the
 * next top-level heading of the same or a higher level. A criterion line is a
 * direct list item of a top-level bullet list there whose first paragraph
 * reads `AC-N:`; nested lists, task and ordered lists, and code blocks are not
 * criterion lines, and neither is a placeholder (skeleton text) line.
 *
 * The raw markdown editor mode shows no chips: it is a plain textarea with no
 * decoration layer, and this unit does not add one.
 *
 * Rows are read through `getVerdicts` on every rebuild. New rows are not a
 * document change, so the host dispatches a transaction with
 * `acceptanceVerdictKey` meta to force a rebuild.
 */
export const acceptanceVerdictKey = new PluginKey<DecorationSet>('acceptanceVerdicts');

export interface AcceptanceVerdictsOptions {
	getVerdicts: () => ItemVerification[];
}

const criterionRe = /^(AC-[0-9]+)[ \t]*:[ \t]*(.*)$/s;

const VERDICT_LABEL: Record<string, string> = { pass: 'pass', fail: 'fail', cant_tell: "can't tell" };

const STATE_REASON: Record<string, string> = {
	criterion_changed: 'criterion changed since this verdict',
	superseded: 'superseded',
	criterion_removed: 'criterion removed'
};

// The placeholder rule from acceptance.go isPlaceholder(): skeleton text is
// not a criterion, so it gets no chip.
function isPlaceholder(text: string): boolean {
	const t = text.trim();
	if (t === '' || t === '...' || t === '…') return true;
	return t.startsWith('<') && t.endsWith('>');
}

function formatTime(iso: string): string {
	const d = new Date(iso);
	return Number.isNaN(d.getTime()) ? iso : d.toLocaleString();
}

function chipTitle(row: ItemVerification): string {
	const verdict = VERDICT_LABEL[row.verdict] ?? row.verdict;
	const lines = [`${row.criterion}: ${verdict}`];
	if (row.state !== 'current') lines.push(`Not current: ${STATE_REASON[row.state] ?? row.state}`);
	if (row.created_at) lines.push(`Recorded ${formatTime(row.created_at)}`);
	if (row.code_revision) lines.push(`Code revision ${row.code_revision.slice(0, 12)}`);
	return lines.join('\n');
}

function staleTitle(row: ItemVerification): string {
	const s = row.possibly_stale!;
	const when = s.merged_at ? ` at ${formatTime(s.merged_at)}` : '';
	return `Possibly stale: ${s.via} merged ${s.merged_sha.slice(0, 7)}${when}, after this verdict. The verdict is unchanged.`;
}

function renderChip(row: ItemVerification): HTMLElement {
	const chip = document.createElement('span');
	const verdict = VERDICT_LABEL[row.verdict] ? row.verdict : 'cant_tell';
	chip.className = `ac-verdict ac-verdict--${verdict}`;
	if (row.state !== 'current') chip.classList.add('ac-verdict--muted');
	chip.setAttribute('contenteditable', 'false');
	chip.dataset.criterion = row.criterion;
	chip.dataset.verdict = row.verdict;
	chip.title = chipTitle(row);
	chip.setAttribute('aria-label', chipTitle(row).replace(/\n/g, '. '));
	const label = document.createElement('span');
	label.className = 'ac-verdict-label';
	label.textContent = VERDICT_LABEL[row.verdict] ?? row.verdict;
	chip.appendChild(label);
	if (row.possibly_stale) {
		const hint = document.createElement('span');
		hint.className = 'ac-verdict-stale';
		hint.textContent = '•';
		hint.title = staleTitle(row);
		hint.setAttribute('aria-label', staleTitle(row));
		chip.appendChild(hint);
	}
	return chip;
}

/**
 * The criterion id and the document position just after the `AC-N:` label
 * in `para`, or null when the paragraph is not a criterion line. Only
 * unmarked text nodes may precede the end of the label, so a text offset is
 * a position offset. A mark there (code, bold, italic, link) puts markdown
 * syntax before or inside `AC-N:` in the stored body, which the server's
 * parser reads as not a criterion, so it gets no chip either.
 */
function labelEnd(para: PMNode, paraPos: number): { id: string; pos: number } | null {
	const m = criterionRe.exec(para.textContent);
	if (!m || isPlaceholder(m[2])) return null;
	const labelLen = m[0].indexOf(':') + 1;
	let seen = 0;
	for (let i = 0; i < para.childCount && seen < labelLen; i++) {
		const child = para.child(i);
		if (!child.isText || child.marks.length > 0) return null;
		seen += child.text?.length ?? 0;
	}
	if (seen < labelLen) return null;
	return { id: m[1], pos: paraPos + 1 + labelLen };
}

function build(doc: PMNode, rows: ItemVerification[]): DecorationSet {
	if (!rows.length) return DecorationSet.empty;
	const byCriterion = new Map<string, ItemVerification[]>();
	for (const r of rows) {
		const list = byCriterion.get(r.criterion);
		if (list) list.push(r);
		else byCriterion.set(r.criterion, [r]);
	}

	const decos: Decoration[] = [];
	let level = 0; // > 0 while inside the section
	let opened = false;
	doc.forEach((block, offset) => {
		if (block.type.name === 'heading') {
			const hl = Number(block.attrs.level) || 1;
			if (level > 0 && hl <= level) {
				level = 0;
				return;
			}
			if (!opened && block.textContent.trim().toLowerCase() === 'acceptance criteria') {
				opened = true;
				level = hl;
			}
			return;
		}
		if (level === 0 || block.type.name !== 'bulletList') return;
		block.forEach((li, liOffset) => {
			if (li.type.name !== 'listItem') return;
			const para = li.firstChild;
			if (!para || para.type.name !== 'paragraph') return;
			// doc pos of block = offset; its content starts at offset + 1; the
			// list item's content starts one further in.
			const paraPos = offset + 1 + liOffset + 1;
			const hit = labelEnd(para, paraPos);
			if (!hit) return;
			for (const row of byCriterion.get(hit.id) ?? []) {
				decos.push(
					Decoration.widget(hit.pos, () => renderChip(row), {
						side: 1,
						marks: [],
						ignoreSelection: true,
						stopEvent: () => true,
						key: `ac-verdict:${row.id}:${row.verdict}:${row.state}:${row.possibly_stale?.merged_sha ?? ''}:${hit.pos}`
					})
				);
			}
		});
	});
	return decos.length ? DecorationSet.create(doc, decos) : DecorationSet.empty;
}

export const AcceptanceVerdicts = Extension.create<AcceptanceVerdictsOptions>({
	name: 'acceptanceVerdicts',

	addOptions() {
		return { getVerdicts: () => [] };
	},

	addProseMirrorPlugins() {
		const getVerdicts = () => this.options.getVerdicts() ?? [];
		return [
			new Plugin<DecorationSet>({
				key: acceptanceVerdictKey,
				state: {
					init: (_, state) => build(state.doc, getVerdicts()),
					apply: (tr, old) =>
						tr.docChanged || tr.getMeta(acceptanceVerdictKey) ? build(tr.doc, getVerdicts()) : old.map(tr.mapping, tr.doc)
				},
				props: {
					decorations: (state) => acceptanceVerdictKey.getState(state)
				}
			})
		];
	}
});
