import { describe, expect, it } from 'vitest';
import { parseGoToTarget, parseSearchQuery } from '#lib/stores/localSearch.svelte.ts';
import {
	parsePaletteQuery,
	removeToken,
	removeTokenAt,
	resolveStatus,
	setToken,
	statusKey,
	statusLabel,
	type PaletteQueryContext,
} from './paletteQuery';

const ctx: PaletteQueryContext = {
	workspaces: [
		{ slug: 'pad', name: 'Pad' },
		{ slug: 'voi-wallet', name: 'Voi Wallet' },
		{ slug: 'voi-rewards', name: 'Voi Rewards' },
		{ slug: 'docs', name: 'Team Handbook' },
	],
	currentSlug: 'docs',
};

describe('parsePaletteQuery: in:', () => {
	it('resolves a workspace by slug', () => {
		const q = parsePaletteQuery('login in:pad', ctx);
		expect(q.workspace).toBe('pad');
		expect(q.text).toBe('login');
		expect(q.tokens).toHaveLength(1);
		expect(q.tokens[0]).toMatchObject({ kind: 'workspace', state: 'applied', value: 'pad', slug: 'pad' });
	});

	it('resolves case-insensitively, by name when no slug matches', () => {
		expect(parsePaletteQuery('in:PAD', ctx).workspace).toBe('pad');
		expect(parsePaletteQuery('in:handbook', ctx).workspace).toBeNull();
		expect(parsePaletteQuery("in:'team handbook'", ctx).workspace).toBe('docs');
	});

	it('resolves a multi-word name in double or single quotes', () => {
		expect(parsePaletteQuery('in:"voi wallet" login', ctx).workspace).toBe('voi-wallet');
		const q = parsePaletteQuery("login in:'Voi Wallet'", ctx);
		expect(q.workspace).toBe('voi-wallet');
		expect(q.text).toBe('login');
	});

	it('resolves a unique slug or name prefix', () => {
		expect(parsePaletteQuery('in:voi-w', ctx).workspace).toBe('voi-wallet');
		expect(parsePaletteQuery('in:team', ctx).workspace).toBe('docs');
	});

	it('marks an ambiguous prefix unknown with both candidates, not applied, not text', () => {
		const q = parsePaletteQuery('login in:voi', ctx);
		expect(q.workspace).toBeNull();
		expect(q.text).toBe('login');
		expect(q.tokens[0]).toMatchObject({ kind: 'workspace', state: 'unknown', reason: 'ambiguous' });
		expect(q.tokens[0].candidates).toEqual(['voi-wallet', 'voi-rewards']);
	});

	it('marks a workspace with no match unknown/none, not applied, not text', () => {
		const q = parsePaletteQuery('in:nope login', ctx);
		expect(q.workspace).toBeNull();
		expect(q.text).toBe('login');
		expect(q.tokens[0]).toMatchObject({ state: 'unknown', reason: 'none', candidates: [] });
	});

	it('in:here resolves to the current workspace, unknown without one', () => {
		expect(parsePaletteQuery('in:here x', ctx).workspace).toBe('docs');
		const q = parsePaletteQuery('in:here x', { workspaces: ctx.workspaces, currentSlug: null });
		expect(q.workspace).toBeNull();
		expect(q.text).toBe('x');
		expect(q.tokens[0]).toMatchObject({ state: 'unknown', reason: 'none' });
	});

	it('an empty value is incomplete', () => {
		const q = parsePaletteQuery('login in:', ctx);
		expect(q.workspace).toBeNull();
		expect(q.text).toBe('login');
		expect(q.tokens[0]).toMatchObject({ kind: 'workspace', state: 'incomplete', value: '' });
	});

	it('an unclosed quote runs to the end and is incomplete', () => {
		const raw = 'login in:"voi wal status:open';
		const q = parsePaletteQuery(raw, ctx);
		expect(q.workspace).toBeNull();
		expect(q.status).toBeNull();
		expect(q.text).toBe('login');
		expect(q.tokens).toHaveLength(1);
		expect(q.tokens[0]).toMatchObject({
			kind: 'workspace',
			state: 'incomplete',
			start: 6,
			end: raw.length,
			raw: 'in:"voi wal status:open',
		});
	});

	it('an apostrophe inside a bare value is a character, not a quote', () => {
		const q = parsePaletteQuery("in:dave's login", {
			workspaces: [{ slug: 'daves', name: "dave's" }],
		});
		expect(q.workspace).toBe('daves');
		expect(q.text).toBe('login');
		expect(q.tokens[0]).toMatchObject({ state: 'applied', raw: "in:dave's" });
	});

	it('reports offsets of a quoted token in the raw string', () => {
		const raw = '  fix  in:"voi wallet"   status:open';
		const q = parsePaletteQuery(raw, ctx);
		const [ws, st] = q.tokens;
		expect(raw.slice(ws.start, ws.end)).toBe('in:"voi wallet"');
		expect(ws.raw).toBe('in:"voi wallet"');
		expect(ws.start).toBe(7);
		expect(raw.slice(st.start, st.end)).toBe('status:open');
		expect(q.text).toBe('fix');
	});
});

describe('parsePaletteQuery: is: / coll: / status:', () => {
	it('is:task and coll:task give the same collection', () => {
		const a = parsePaletteQuery('migrate is:task', ctx);
		const b = parsePaletteQuery('migrate coll:task', ctx);
		expect(a.collection).toBe('task');
		expect(b.collection).toBe('task');
		expect(a.text).toBe('migrate');
		expect(b.text).toBe('migrate');
		expect(a.tokens[0].kind).toBe('collection');
	});

	it('is:archived sets includeArchived, not a collection', () => {
		const q = parsePaletteQuery('is:archived login', ctx);
		expect(q.includeArchived).toBe(true);
		expect(q.collection).toBeNull();
		expect(q.text).toBe('login');
		expect(q.tokens[0]).toMatchObject({ kind: 'archived', state: 'applied' });
	});

	it('coll:archived reaches a collection named archived', () => {
		const q = parsePaletteQuery('coll:archived login', ctx);
		expect(q.includeArchived).toBe(false);
		expect(q.collection).toBe('archived');
	});

	// Stored statuses keep their own form (the Tasks template stores
	// `in-progress`) and the server compares exactly, so the parser keeps the
	// value as typed; `resolveStatus` maps it onto a known stored value.
	it('keeps the status value as typed: trimmed, case and separators kept', () => {
		expect(parsePaletteQuery('status:In-Progress', ctx).status).toBe('In-Progress');
		expect(parsePaletteQuery('status:in-progress', ctx).status).toBe('in-progress');
		expect(parsePaletteQuery('status:"in progress"', ctx).status).toBe('in progress');
		expect(parsePaletteQuery('status:" open "', ctx).status).toBe('open');
		expect(parsePaletteQuery('status:open', ctx).status).toBe('open');
	});

	it('two status tokens: the last wins, the first is replaced', () => {
		const q = parsePaletteQuery('status:open x status:done', ctx);
		expect(q.status).toBe('done');
		expect(q.text).toBe('x');
		expect(q.tokens.map((t) => t.state)).toEqual(['replaced', 'applied']);
	});

	it('an empty is: is incomplete', () => {
		const q = parsePaletteQuery('is: x', ctx);
		expect(q.collection).toBeNull();
		expect(q.tokens[0]).toMatchObject({ kind: 'collection', state: 'incomplete' });
	});

	it('prefixes match case-insensitively, as the shared parser does', () => {
		const q = parsePaletteQuery('IS:Archived COLL:Tasks In:pad', ctx);
		expect(q.includeArchived).toBe(true);
		expect(q.collection).toBe('tasks');
		expect(q.workspace).toBe('pad');
	});
});

describe('parsePaletteQuery: text', () => {
	it('keeps non-token colon words as text', () => {
		const q = parsePaletteQuery('email:foo login', ctx);
		expect(q.text).toBe('email:foo login');
		expect(q.tokens).toEqual([]);
		expect(parsePaletteQuery('login: x', ctx).text).toBe('login: x');
		expect(parsePaletteQuery('xin:pad', ctx).text).toBe('xin:pad');
	});

	it('260 in:pad leaves 260 as residual, still a go-to target', () => {
		const q = parsePaletteQuery('260 in:pad', ctx);
		expect(q.text).toBe('260');
		expect(q.workspace).toBe('pad');
		expect(parseGoToTarget(q.text)).toEqual({ num: 260, ref: null });
	});

	it('leaves other prefixes for parseSearchQuery', () => {
		const q = parsePaletteQuery('body:foo   in:pad #5', ctx);
		expect(q.text).toBe('body:foo #5');
		const s = parseSearchQuery(q.text);
		expect(s.body).toBe(true);
		expect(s.itemNumber).toBe(5);
		expect(s.collection).toBeUndefined();
	});

	it('an empty query parses to nothing', () => {
		const q = parsePaletteQuery('   ', ctx);
		expect(q).toMatchObject({ text: '', workspace: null, collection: null, status: null, includeArchived: false, tokens: [] });
	});
});

describe('removeToken / removeTokenAt', () => {
	it('removes every token of a kind', () => {
		expect(removeToken('login in:pad status:open', 'status')).toBe('login in:pad');
		expect(removeToken('status:open login status:done in:pad', 'status')).toBe('login in:pad');
	});

	it('collection removal leaves is:archived alone', () => {
		expect(removeToken('is:archived is:task x', 'collection')).toBe('is:archived x');
		expect(removeToken('is:archived is:task x', 'archived')).toBe('is:task x');
	});

	it('removes a quoted token whole', () => {
		expect(removeToken('a in:"voi wallet" b', 'workspace')).toBe('a b');
	});

	it('removes one token by its offsets', () => {
		const raw = 'status:open login status:done';
		const q = parsePaletteQuery(raw, ctx);
		const first = q.tokens[0];
		expect(removeTokenAt(raw, first.start, first.end)).toBe('login status:done');
	});
});

describe('setToken', () => {
	it('appends when none exists', () => {
		expect(setToken('login', 'workspace', 'pad')).toBe('login in:pad');
		expect(setToken('', 'status', 'open')).toBe('status:open');
	});

	it('replaces an existing in: rather than appending a second', () => {
		const out = setToken('login in:pad x', 'workspace', 'docs');
		expect(out).toBe('login in:docs x');
		expect(parsePaletteQuery(out, ctx).tokens).toHaveLength(1);
	});

	it('collapses repeats into one token', () => {
		expect(setToken('status:open a status:done', 'status', 'closed')).toBe('a status:closed');
	});

	it('quotes a multi-word value', () => {
		const out = setToken('login', 'workspace', 'Voi Wallet');
		expect(out).toBe('login in:"Voi Wallet"');
		expect(parsePaletteQuery(out, ctx).workspace).toBe('voi-wallet');
	});

	it('writes a collection as is:, and archived as coll:', () => {
		expect(setToken('x coll:bug', 'collection', 'task')).toBe('x is:task');
		const out = setToken('x', 'collection', 'archived');
		expect(out).toBe('x coll:archived');
		expect(parsePaletteQuery(out, ctx).collection).toBe('archived');
	});

	it('sets and clears archived', () => {
		expect(setToken('x', 'archived', true)).toBe('x is:archived');
		expect(setToken('x is:archived', 'archived', null)).toBe('x');
	});

	it('null removes', () => {
		expect(setToken('login in:pad status:open', 'workspace', null)).toBe('login status:open');
	});
});

describe('statusKey', () => {
	it('folds case and treats -, _ and whitespace as one separator', () => {
		expect(statusKey('In-Progress')).toBe(statusKey('in_progress'));
		expect(statusKey('in progress')).toBe(statusKey('IN-PROGRESS'));
		expect(statusKey('in - progress')).toBe(statusKey('in_progress'));
		expect(statusKey('  open ')).toBe(statusKey('Open'));
		expect(statusKey('in-progress')).not.toBe(statusKey('inprogress'));
		expect(statusKey('open')).not.toBe(statusKey('opened'));
	});
});

describe('resolveStatus', () => {
	it('a unique match by statusKey gives the stored value', () => {
		expect(resolveStatus('In-Progress', ['open', 'in-progress', 'done'])).toBe('in-progress');
		expect(resolveStatus('in progress', ['open', 'in-progress'])).toBe('in-progress');
		expect(resolveStatus('in-progress', ['in-progress', 'in-progress'])).toBe('in-progress');
	});

	it('no known values, no match, or an ambiguous match: the value as typed', () => {
		expect(resolveStatus('open', [])).toBe('open');
		expect(resolveStatus('Blocked', ['open', 'done'])).toBe('Blocked');
		expect(resolveStatus('In-Progress', ['in-progress', 'in_progress'])).toBe('In-Progress');
	});

	it('an ambiguous match that includes the typed value exactly keeps it', () => {
		expect(resolveStatus('in_progress', ['in-progress', 'in_progress'])).toBe('in_progress');
	});
});

describe('statusLabel', () => {
	it('turns _ and - into spaces and capitalises only the first word', () => {
		expect(statusLabel('In-Progress')).toBe('In progress');
		expect(statusLabel('in_progress')).toBe('In progress');
		expect(statusLabel('in-progress')).toBe('In progress');
		expect(statusLabel('open')).toBe('Open');
		expect(statusLabel('Open')).toBe('Open');
		expect(statusLabel('WONT_FIX')).toBe('Wont fix');
		expect(statusLabel('')).toBe('');
	});
});

describe('is:open (TASK-5111)', () => {
	it('parses to kind open, sets nonTerminal and leaves the text', () => {
		const q = parsePaletteQuery('is:open login', ctx);
		expect(q.nonTerminal).toBe(true);
		expect(q.collection).toBeNull();
		expect(q.includeArchived).toBe(false);
		expect(q.text).toBe('login');
		expect(q.tokens[0]).toMatchObject({ kind: 'open', value: 'open', state: 'applied' });
	});

	it('is case-insensitive', () => {
		const q = parsePaletteQuery('IS:Open login', ctx);
		expect(q.nonTerminal).toBe(true);
		expect(q.tokens[0].kind).toBe('open');
	});

	it('is:opened stays a collection', () => {
		const q = parsePaletteQuery('is:opened login', ctx);
		expect(q.nonTerminal).toBe(false);
		expect(q.collection).toBe('opened');
	});

	it('coll:open reaches a collection named open', () => {
		const q = parsePaletteQuery('coll:open login', ctx);
		expect(q.nonTerminal).toBe(false);
		expect(q.collection).toBe('open');
	});

	it('combines with is:archived and status:', () => {
		const q = parsePaletteQuery('is:open is:archived status:todo x', ctx);
		expect(q.nonTerminal).toBe(true);
		expect(q.includeArchived).toBe(true);
		expect(q.status).toBe('todo');
		expect(q.text).toBe('x');
	});

	it('a repeated is:open replaces the first', () => {
		const q = parsePaletteQuery('is:open x is:open', ctx);
		expect(q.nonTerminal).toBe(true);
		expect(q.tokens.map((t) => t.state)).toEqual(['replaced', 'applied']);
	});

	it('setToken appends, replaces and removes is:open', () => {
		expect(setToken('x', 'open', true)).toBe('x is:open');
		expect(setToken('is:open x IS:OPEN', 'open', true)).toBe('x is:open');
		expect(setToken('x is:open', 'open', null)).toBe('x');
	});

	it('setToken(true) writes each kind its own word', () => {
		expect(setToken('x', 'archived', true)).toBe('x is:archived');
		expect(setToken('x is:archived', 'open', true)).toBe('x is:archived is:open');
		expect(setToken('x is:open', 'archived', true)).toBe('x is:open is:archived');
	});

	it('removeToken removes is:open only', () => {
		expect(removeToken('is:open is:archived is:task x', 'open')).toBe('is:archived is:task x');
		expect(removeToken('is:open is:archived is:task x', 'collection')).toBe('is:open is:archived x');
	});

	it('a collection named open is written as coll:', () => {
		const out = setToken('x', 'collection', 'open');
		expect(out).toBe('x coll:open');
		const q = parsePaletteQuery(out, ctx);
		expect(q.collection).toBe('open');
		expect(q.nonTerminal).toBe(false);
	});
});
