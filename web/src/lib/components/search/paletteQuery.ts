// paletteQuery — the command palette's filter-token grammar.
//
// The typed query is the palette's only filter state: a filter control
// writes a token into the input, and the summary line renders the parsed
// tokens. This module parses and edits those tokens. Pure functions; the
// caller passes the workspace list in.
//
// Grammar (palette only; the shared `parseSearchQuery` in
// `localSearch.svelte.ts` is not widened, because the collection page uses
// it too and `in:` means nothing there):
//
//   in:<ws>       one workspace, resolved against ctx.workspaces
//                 (case-insensitive): slug exact, then name exact, then a
//                 unique slug-or-name prefix. `in:here` = ctx.currentSlug.
//   is:<type>     one collection, sent as typed (the server resolves slug,
//   coll:<type>   singular and alias per workspace). `coll:` is an alias.
//                 Lower-cased, as the shared parser does for `coll:`.
//   is:archived   include archived rows (reserved; `coll:archived` reaches
//                 a collection named "archived").
//   is:open       only items not in their collection's terminal state, the
//                 server's non_terminal (reserved; `coll:open` reaches a
//                 collection named "open"). ANDs with status:.
//   status:<v>    one status value, kept as typed (trimmed). Stored values
//                 keep their own form (`in-progress`) and the server compares
//                 exactly, so the caller maps it onto a known stored value
//                 with `resolveStatus` before sending it.
//
// Tokens match only as whole whitespace-separated words; prefixes are
// case-insensitive (as `is:archived` and `coll:` are in the shared parser).
// These four prefixes are quote-aware: `in:"voi wallet"`, `in:'voi wallet'`.
// An unclosed quote runs to the end of the input and is `incomplete`; so is
// an empty value. One value per kind: the last token of a kind decides it,
// earlier ones are `replaced`. A token that is not applied (unknown,
// incomplete, replaced) is not searched as text either.

export type PaletteTokenKind = 'workspace' | 'collection' | 'status' | 'archived' | 'open';

export type PaletteTokenState = 'applied' | 'replaced' | 'unknown' | 'incomplete';

export interface PaletteWorkspace {
	slug: string;
	name: string;
}

export interface PaletteQueryContext {
	workspaces: PaletteWorkspace[];
	currentSlug?: string | null;
}

export interface PaletteToken {
	kind: PaletteTokenKind;
	/** The token exactly as typed, prefix and quotes included. */
	raw: string;
	/** Offsets into the input: `raw === input.slice(start, end)`. */
	start: number;
	end: number;
	/**
	 * The value: the typed workspace text (unquoted), the lower-cased
	 * collection, the trimmed status as typed, `archived` or `open`.
	 */
	value: string;
	state: PaletteTokenState;
	/** workspace only: the resolved slug, when it resolved. */
	slug?: string;
	/** workspace only, state `unknown`: why. */
	reason?: 'none' | 'ambiguous';
	/** workspace only, state `unknown`: the matching slugs (empty for `none`). */
	candidates?: string[];
}

export interface PaletteQuery {
	/** Input minus every filter token, whitespace normalised; feed to `parseSearchQuery`. */
	text: string;
	workspace: string | null;
	collection: string | null;
	status: string | null;
	includeArchived: boolean;
	/** `is:open`: only items not in a terminal state (non_terminal). */
	nonTerminal: boolean;
	tokens: PaletteToken[];
}

const PREFIX_RE = /^(in|is|coll|status):/i;

interface Word {
	start: number;
	end: number;
	/** Lower-cased prefix without the colon, or null for a plain word. */
	prefix: string | null;
	value: string;
	/** A quote was opened and never closed. */
	unclosed: boolean;
}

function isSpace(ch: string): boolean {
	return /\s/.test(ch);
}

/**
 * Split the input into whitespace-separated words. A word starting with one
 * of the four prefixes reads its value shell-style: a quoted run may hold
 * whitespace, and an unclosed quote takes the rest of the input.
 */
function scan(raw: string): Word[] {
	const words: Word[] = [];
	const n = raw.length;
	let i = 0;
	while (i < n) {
		while (i < n && isSpace(raw[i])) i++;
		if (i >= n) break;
		const start = i;
		const m = raw.slice(i).match(PREFIX_RE);
		if (!m) {
			while (i < n && !isSpace(raw[i])) i++;
			words.push({ start, end: i, prefix: null, value: raw.slice(start, i), unclosed: false });
			continue;
		}
		i += m[0].length;
		let value = '';
		let unclosed = false;
		const q = raw[i];
		if (q === '"' || q === "'") {
			// Only a quote right after the prefix opens a quoted value, so an
			// apostrophe inside a bare value (`in:dave's`) stays a character.
			const close = raw.indexOf(q, i + 1);
			if (close === -1) {
				value = raw.slice(i + 1);
				i = n;
				unclosed = true;
			} else {
				value = raw.slice(i + 1, close);
				i = close + 1;
			}
		}
		// Anything glued on after a closing quote, or a bare value, runs to
		// the next whitespace.
		while (i < n && !isSpace(raw[i])) {
			value += raw[i];
			i++;
		}
		words.push({ start, end: i, prefix: m[1].toLowerCase(), value, unclosed });
	}
	return words;
}

/**
 * A status value's comparison key: case folded, and `-`, `_` and whitespace
 * runs read as one separator ("In-Progress", "in_progress", "in progress"
 * share a key). For comparison only; never send it.
 */
export function statusKey(v: string): string {
	return v.trim().toLowerCase().replace(/[-_\s]+/g, '_');
}

/**
 * The status value to send for a typed one: the one known stored value with
 * the same `statusKey`, else the value as typed. When several known values
 * share the key it is sent as typed, so an exact match among them still
 * reaches its own rows.
 */
export function resolveStatus(typed: string, known: Iterable<string>): string {
	const key = statusKey(typed);
	const matches = [...new Set(known)].filter((v) => v && statusKey(v) === key);
	if (matches.length === 1) return matches[0];
	return typed;
}

type Resolution =
	| { ok: true; slug: string }
	| { ok: false; reason: 'none' | 'ambiguous'; candidates: string[] };

function resolveWorkspace(value: string, ctx: PaletteQueryContext): Resolution {
	const v = value.trim().toLowerCase();
	if (v === 'here') {
		return ctx.currentSlug
			? { ok: true, slug: ctx.currentSlug }
			: { ok: false, reason: 'none', candidates: [] };
	}
	const tiers: ((w: PaletteWorkspace) => boolean)[] = [
		(w) => w.slug.toLowerCase() === v,
		(w) => w.name.toLowerCase() === v,
		(w) => w.slug.toLowerCase().startsWith(v) || w.name.toLowerCase().startsWith(v),
	];
	for (const match of tiers) {
		const slugs = [...new Set(ctx.workspaces.filter(match).map((w) => w.slug))];
		if (slugs.length === 1) return { ok: true, slug: slugs[0] };
		if (slugs.length > 1) return { ok: false, reason: 'ambiguous', candidates: slugs };
	}
	return { ok: false, reason: 'none', candidates: [] };
}

function kindOf(prefix: string, value: string): PaletteTokenKind {
	if (prefix === 'in') return 'workspace';
	if (prefix === 'status') return 'status';
	if (prefix === 'is' && value.trim().toLowerCase() === 'archived') return 'archived';
	if (prefix === 'is' && value.trim().toLowerCase() === 'open') return 'open';
	return 'collection';
}

export function parsePaletteQuery(raw: string, ctx: PaletteQueryContext): PaletteQuery {
	const out: PaletteQuery = {
		text: '',
		workspace: null,
		collection: null,
		status: null,
		includeArchived: false,
		nonTerminal: false,
		tokens: [],
	};
	const residual: string[] = [];
	const lastOfKind = new Map<PaletteTokenKind, PaletteToken>();

	for (const w of scan(raw)) {
		if (w.prefix === null) {
			residual.push(w.value);
			continue;
		}
		const kind = kindOf(w.prefix, w.value);
		let value = w.value;
		if (kind === 'collection') value = value.trim().toLowerCase();
		else if (kind === 'status') value = value.trim();
		else if (kind === 'archived') value = 'archived';
		else if (kind === 'open') value = 'open';
		const token: PaletteToken = {
			kind,
			raw: raw.slice(w.start, w.end),
			start: w.start,
			end: w.end,
			value,
			state: 'applied',
		};

		if (w.unclosed || !w.value.trim()) {
			token.state = 'incomplete';
		} else if (kind === 'workspace') {
			const r = resolveWorkspace(w.value, ctx);
			if (r.ok) {
				token.slug = r.slug;
			} else {
				token.state = 'unknown';
				token.reason = r.reason;
				token.candidates = r.candidates;
			}
		}

		const prev = lastOfKind.get(kind);
		if (prev) prev.state = 'replaced';
		lastOfKind.set(kind, token);
		out.tokens.push(token);
	}

	for (const [kind, t] of lastOfKind) {
		if (t.state !== 'applied') continue;
		if (kind === 'workspace') out.workspace = t.slug ?? null;
		else if (kind === 'collection') out.collection = t.value;
		else if (kind === 'status') out.status = t.value;
		else if (kind === 'archived') out.includeArchived = true;
		else if (kind === 'open') out.nonTerminal = true;
	}
	out.text = residual.join(' ');
	return out;
}

/**
 * Cut `[start, end)` spans out of `raw`, optionally putting `insert` where
 * the span starting at `insertAt` was. Whitespace around each cut collapses
 * to one space and the result is trimmed; whitespace inside the kept
 * segments (a quoted value, say) is left as typed.
 */
function cutSpans(
	raw: string,
	spans: { start: number; end: number }[],
	insert?: { at: number; text: string },
): string {
	const sorted = [...spans].sort((a, b) => a.start - b.start);
	const segments: string[] = [];
	let pos = 0;
	for (const s of sorted) {
		segments.push(raw.slice(pos, s.start));
		if (insert && insert.at === s.start) segments.push(insert.text);
		pos = s.end;
	}
	segments.push(raw.slice(pos));
	return segments
		.map((s) => s.trim())
		.filter(Boolean)
		.join(' ');
}

function tokensOfKind(raw: string, kind: PaletteTokenKind): PaletteToken[] {
	// Resolution does not change token boundaries or kinds, so no
	// workspace list is needed here.
	return parsePaletteQuery(raw, { workspaces: [] }).tokens.filter((t) => t.kind === kind);
}

/** Remove every token of `kind` from `raw`. */
export function removeToken(raw: string, kind: PaletteTokenKind): string {
	return cutSpans(raw, tokensOfKind(raw, kind));
}

/** Remove the one token at `[start, end)` (offsets from a `PaletteToken`). */
export function removeTokenAt(raw: string, start: number, end: number): string {
	return cutSpans(raw, [{ start, end }]);
}

function quote(value: string): string {
	if (!/[\s"']/.test(value)) return value;
	return value.includes('"') ? `'${value}'` : `"${value}"`;
}

function formatToken(kind: PaletteTokenKind, value: string): string {
	switch (kind) {
		case 'workspace':
			return `in:${quote(value)}`;
		case 'status':
			return `status:${quote(value)}`;
		case 'archived':
			return 'is:archived';
		case 'open':
			return 'is:open';
		case 'collection': {
			// `is:archived` and `is:open` are reserved; a collection with
			// either name needs coll:.
			const reserved = ['archived', 'open'].includes(value.trim().toLowerCase());
			return reserved ? `coll:${quote(value)}` : `is:${quote(value)}`;
		}
	}
}

/**
 * Set the one token of `kind`: every existing token of that kind goes and
 * one new token takes the place of the last of them, or is appended when
 * there was none. `null` (or an empty string) only removes. For
 * `archived` and `open`, any non-null value writes that kind's own token
 * (`is:archived`, `is:open`).
 */
export function setToken(raw: string, kind: PaletteTokenKind, value: string | true | null): string {
	const existing = tokensOfKind(raw, kind);
	if (value === null || value === '') return cutSpans(raw, existing);
	const text = formatToken(kind, value === true ? kind : value);
	if (existing.length === 0) {
		const base = raw.trim();
		return base ? `${base} ${text}` : text;
	}
	const last = existing[existing.length - 1];
	return cutSpans(raw, existing, { at: last.start, text });
}

/**
 * A status value as a label: `_` and `-` become spaces and only the first
 * word is capitalised ("in-progress", "In-Progress" -> "In progress").
 */
export function statusLabel(v: string): string {
	const s = v.replace(/[_-]+/g, ' ').trim().toLowerCase();
	return s.charAt(0).toUpperCase() + s.slice(1);
}
