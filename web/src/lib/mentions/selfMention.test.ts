// @vitest-environment jsdom
import { describe, expect, it } from 'vitest';
import { findSelfMentions, highlightSelfMentionsHtml } from './selfMention';

// TASK-5031: a port of internal/links/mentions.go, matched on the viewer's username.
const hits = (text: string, user = 'alice') => findSelfMentions(text, user).map(([s, e]) => text.slice(s, e));

describe('findSelfMentions', () => {
	it.each([
		['hi @alice', ['@alice']],
		['hi @ALICE now', ['@ALICE']],
		['thanks @alice-', ['@alice']],
		['_@alice_', ['@alice']],
		['cc @alice_', ['@alice']],
		['ping @alice.', ['@alice']],
		['a/@alice', ['@alice']],
		['@alice and @alice', ['@alice', '@alice']],
		['(@alice)', ['@alice']]
	])('matches %j', (text, want) => {
		expect(hits(text)).toEqual(want);
	});

	it.each([
		'mail bob@alice.com',
		'@alice-bob',
		'@alice_bob',
		'@alice.smith',
		'@aliceé',
		'https://x.io/@alice',
		'www.x.io/@alice',
		'\\@alice',
		'x_@alice',
		'@bob',
		'@alicex'
	])('does not match %j', (text) => {
		expect(hits(text)).toEqual([]);
	});

	it('the username matches case-insensitively', () => {
		expect(hits('hi @alice', 'ALICE')).toEqual(['@alice']);
	});

	it('an empty or under-3-character username never matches', () => {
		expect(hits('@al hi', 'al')).toEqual([]);
		expect(hits('@ hi', '')).toEqual([]);
	});

	it('stays linear on a long run of slash-separated mentions', () => {
		const text = 'https://x.io' + '/@a'.repeat(50000) + ' /@alice';
		const t0 = performance.now();
		expect(hits(text)).toEqual(['@alice']);
		expect(performance.now() - t0).toBeLessThan(1000);
	});
});

describe('highlightSelfMentionsHtml', () => {
	it('wraps the mention in a mark.mention-self', () => {
		const out = highlightSelfMentionsHtml('<p>hi @alice, look</p>', 'alice');
		expect(out).toBe('<p>hi <mark class="mention-self">@alice</mark>, look</p>');
	});

	it('skips code, pre, links and existing marks', () => {
		const html = '<p><code>@alice</code></p><pre><code>@alice</code></pre><p><a href="/u/alice">@alice</a> <mark>@alice</mark> <strong>@alice</strong></p>';
		const out = highlightSelfMentionsHtml(html, 'alice');
		const tpl = document.createElement('template');
		tpl.innerHTML = out;
		const marks = tpl.content.querySelectorAll('mark.mention-self');
		expect(marks).toHaveLength(1);
		expect(marks[0].parentElement?.tagName).toBe('STRONG');
	});

	it('keeps entities escaped', () => {
		const out = highlightSelfMentionsHtml('<p>&lt;script&gt;x&lt;/script&gt; @alice &amp;</p>', 'alice');
		expect(out).toBe('<p>&lt;script&gt;x&lt;/script&gt; <mark class="mention-self">@alice</mark> &amp;</p>');
	});

	it('returns the input string unchanged when nothing matches', () => {
		const html = '<p>hi   @bob <b>x</b><br></p>';
		expect(highlightSelfMentionsHtml(html, 'alice')).toBe(html);
		expect(highlightSelfMentionsHtml(html, '')).toBe(html);
	});
});
