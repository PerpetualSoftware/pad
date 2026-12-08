// @vitest-environment jsdom
import { describe, expect, it } from 'vitest';
import { findSelfMentions, findSelfMentionsInMarkdown, highlightSelfMentionsHtml, selfMentionSegments } from './selfMention';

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

// TASK-5067: the same rules over a whole markdown document, skipping fenced
// and inline code the way internal/links ExtractMentions does.
const mdHits = (md: string, user = 'alice') => findSelfMentionsInMarkdown(md, user).map(([s, e]) => md.slice(s, e));

describe('findSelfMentionsInMarkdown', () => {
	it('finds mentions in prose, with whole-document offsets', () => {
		const md = 'intro line\n\nhi @alice and\nagain @Alice.';
		const got = findSelfMentionsInMarkdown(md, 'alice');
		expect(got).toEqual([
			[md.indexOf('@alice'), md.indexOf('@alice') + 6],
			[md.indexOf('@Alice'), md.indexOf('@Alice') + 6]
		]);
		expect(mdHits(md)).toEqual(['@alice', '@Alice']);
	});

	it('skips an inline code span, and an exact-length run closes it', () => {
		expect(mdHits('`@alice` and @alice')).toEqual(['@alice']);
		expect(mdHits('`` a ` @alice `` @alice')).toEqual(['@alice']);
		expect(findSelfMentionsInMarkdown('`@alice` and @alice', 'alice')).toEqual([[13, 19]]);
	});

	it('an unclosed backtick is literal text', () => {
		expect(mdHits('a ` @alice')).toEqual(['@alice']);
	});

	it('an inline span does not cross a blank line', () => {
		expect(mdHits('`a\n\n@alice`')).toEqual(['@alice']);
		expect(mdHits('`a\n@alice`')).toEqual([]);
	});

	it('skips a backtick fence', () => {
		expect(mdHits('```\n@alice\n```\n@alice')).toEqual(['@alice']);
		expect(mdHits('```js\nx @alice\n```')).toEqual([]);
	});

	it('skips a tilde fence', () => {
		expect(mdHits('~~~\n@alice\n~~~\n@alice')).toEqual(['@alice']);
	});

	it('an unclosed fence runs to the end of the document', () => {
		expect(mdHits('@alice\n```\n@alice\n\nstill @alice')).toEqual(['@alice']);
	});

	it('a closer needs the same character, at least the run length and nothing after it', () => {
		expect(mdHits('````\n```\n@alice\n````\n@alice')).toEqual(['@alice']);
		expect(mdHits('~~~\n```\n@alice\n~~~\n@alice')).toEqual(['@alice']);
		expect(mdHits('```\n```js\n@alice\n```\n@alice')).toEqual(['@alice']);
	});

	it('a backtick fence with a backtick in its info string is not a fence', () => {
		expect(mdHits('``` a`b\n@alice')).toEqual(['@alice']);
	});

	it('four spaces of indent is not a fence opener; up to three is', () => {
		expect(mdHits('    ```\n@alice')).toEqual(['@alice']);
		expect(mdHits('   ```\n@alice\n   ```\n@alice')).toEqual(['@alice']);
	});

	it('an empty or short username never matches', () => {
		expect(mdHits('@al', 'al')).toEqual([]);
		expect(mdHits('@alice', '')).toEqual([]);
	});

	// Parity with the Go table in internal/links/mentions_test.go
	// (TestParseMentions): the set of names a body mentions, asked one
	// username at a time.
	const long = 'a'.repeat(40);
	const a39 = 'a'.repeat(39);
	const goCases: Array<[string, string, string[]]> = [
		['empty', '', []],
		['plain', 'hi @alice', ['alice']],
		['start of body', '@alice hi', ['alice']],
		['case folded and deduped', '@Alice @alice @ALICE', ['alice']],
		['sorted', '@zed and @bob', ['bob', 'zed']],
		['trailing punctuation', 'ping @alice, @bob. @carol!', ['alice', 'bob', 'carol']],
		['trailing hyphen trimmed', '@alice- ok', ['alice']],
		['hyphenated', '@a-b-c', ['a-b-c']],
		['double hyphen rejected', '@a--b', []],
		['too short', '@ab', []],
		['too long', '@' + long, []],
		['max length', '@' + a39, [a39]],
		['email skipped', 'mail bob@example.com now', []],
		['email with plus', 'a.b+c@example.com', []],
		['after paren', '(@alice)', ['alice']],
		['fenced', '```\n@alice\n```\n@bob', ['bob']],
		['inline code', '`@alice` and @bob', ['bob']],
		['leading hyphen run', '@-alice', []],
		['after slash is a separator', 'see /@alice and x/@bob', ['alice', 'bob']],
		['after backslash', 'C:\\@alice', []],
		['underscore follower', '@alice_bot', []],
		['dot letter follower', '@alice.dev and @bob.2', []],
		['dot then space', 'ping @alice. ok', ['alice']],
		['non-ascii follower', '@alice\u00e9', []],
		['curly apostrophe', '@alice\u2019s', ['alice']],
		['nbsp follower', '@alice\u00a0ok', ['alice']],
		['ellipsis follower', '@alice\u2026', ['alice']],
		['em dash follower', '@alice\u2014', ['alice']],
		['emoji follower', '@alice\u{1F389}', ['alice']],
		['fullwidth comma follower', '@alice\uff0c', ['alice']],
		['italics both sides', '_ping @alice_', ['alice']],
		['underscore then word rejected', '@alice_bob', []],
		['dot capital rejected (documented limit)', '@alice.Thanks', []],
		['slash separates adjacent mentions', 'cc @alice/@bob', ['alice', 'bob']],
		['https url rejected', 'https://x.social/@alice', []],
		['www url rejected', 'www.x.social/@alice', []],
		['italics prefix', '_@alice_', ['alice']],
		['underscore prefix mid-word rejected', 'foo_@alice', []],
		['url in an earlier run does not taint a later slash', 'https://x.social/a and b/@alice', ['alice']],
		['url run with path then slash rejected', 'https://x.social/a/@alice', []],
		['url then space then mention', 'see https://x.social/a @alice', ['alice']],
		['www in an earlier run does not taint', 'www.x.social z/@alice', ['alice']],
		['scheme earlier in the same run', 'go:x://h/p/@alice', []],
		['mentions between and after code spans', '`a` @alice `@bob` @carol\n```\n@dave\n```\n@erin', ['alice', 'carol', 'erin']],
		['mention at a code span edge', '`x`@alice', ['alice']],
		['cursor skips several spans at once', '`a` `b` `c` @alice', ['alice']],
		['hyphen prefix rejected (documented limit)', '-@alice', []],
		['period at end', 'thanks @alice.', ['alice']],
		['apostrophe', "@alice's turn", ['alice']],
		['parens', '(@alice)', ['alice']],
		['comma', '@alice, hi', ['alice']],
		['colon', '@alice: hi', ['alice']]
	];
	const candidates = ['alice', 'bob', 'carol', 'dave', 'erin', 'zed', 'a-b-c', 'a--b', 'ab', long, a39, 'example', 'alice_bot', 'alice-bob', 'alice-', 'jos'];
	it.each(goCases)('Go parity: %s', (_name, body, want) => {
		const got = candidates.filter((u) => findSelfMentionsInMarkdown(body, u).length > 0).sort();
		expect(got).toEqual([...want].sort());
	});

	it('stays linear after many code spans', () => {
		const md = '`a` '.repeat(40000) + '@aaa '.repeat(40000) + '@alice';
		const t0 = performance.now();
		expect(mdHits(md)).toEqual(['@alice']);
		expect(performance.now() - t0).toBeLessThan(1000);
	});
});

describe('selfMentionSegments', () => {
	it('splits text around the ranges', () => {
		expect(selfMentionSegments('hi @alice, ok', [[3, 9]])).toEqual([
			{ text: 'hi ', self: false },
			{ text: '@alice', self: true },
			{ text: ', ok', self: false }
		]);
	});

	it('a range at either edge leaves no empty segment', () => {
		expect(selfMentionSegments('@alice', [[0, 6]])).toEqual([{ text: '@alice', self: true }]);
	});

	it('no ranges is the whole text as one plain segment', () => {
		expect(selfMentionSegments('plain', [])).toEqual([{ text: 'plain', self: false }]);
	});
});
