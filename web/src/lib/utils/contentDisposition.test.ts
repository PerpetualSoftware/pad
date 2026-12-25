import { describe, expect, it } from 'vitest';
import { parseContentDispositionFilename as parse } from './contentDisposition';

describe('parseContentDispositionFilename', () => {
	it.each([
		['a quoted name', 'inline; filename="report.pdf"', 'report.pdf'],
		['a quoted name holding a semicolon', 'attachment; filename="a;b.pdf"', 'a;b.pdf'],
		['a quoted name that looks like a parameter', 'attachment; filename="x; filename*=y.pdf"', 'x; filename*=y.pdf'],
		['escaped characters in a quoted name', 'attachment; filename="a\\"b\\\\c.pdf"', 'a"b\\c.pdf'],
		['a bare token', 'attachment; filename=report.pdf ; size=3', 'report.pdf'],
		['no space after the semicolon', 'attachment;filename="report.pdf"', 'report.pdf'],
		['the extended form over the plain one', `attachment; filename="__.pdf"; filename*=UTF-8''%E4%BC%9A%E8%AD%B0.pdf`, '会議.pdf'],
		['the extended form listed first', `attachment; filename*=UTF-8''a%3Bb.pdf; filename="a_b.pdf"`, 'a;b.pdf'],
		['the extended form with no charset', 'attachment; filename*=a%20b.pdf', 'a b.pdf'],
		['the plain form when the extended one is malformed', `attachment; filename="a.pdf"; filename*=UTF-8''%E4%`, 'a.pdf'],
		['an unclosed quote', 'attachment; filename="a.pdf', 'a.pdf']
	])('reads %s', (_label, header, expected) => {
		expect(parse(header)).toBe(expected);
	});

	it.each([null, undefined, '', 'inline', 'attachment; filename=""', 'attachment; name="a.pdf"'])(
		'answers null for %j',
		(header) => {
			expect(parse(header)).toBeNull();
		}
	);
});
