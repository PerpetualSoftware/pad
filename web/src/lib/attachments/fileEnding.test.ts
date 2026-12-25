import { describe, expect, it } from 'vitest';
import { splitFileEnding, withFileEnding } from './fileEnding';

describe('splitFileEnding', () => {
	it.each([
		['report.pdf', 'report', '.pdf'],
		['archive.tar.gz', 'archive.tar', '.gz'],
		['notes v1.2', 'notes v1', '.2'],
		['README', 'README', ''],
		['notes.', 'notes.', ''],
		['...', '...', ''],
		['.env', '', '.env']
	])('splits %j at the last dot', (name, stem, ending) => {
		expect(splitFileEnding(name)).toEqual({ stem, ending });
	});
});

describe('withFileEnding', () => {
	it.each([
		['adds the ending', 'summary', 'report.pdf', 'summary.pdf'],
		['does not double a typed ending', 'summary.pdf', 'report.pdf', 'summary.pdf'],
		['keeps the fixed ending over a typed one in other case', 'summary.PDF ', 'report.pdf', 'summary.pdf'],
		['keeps another ending as part of the name', 'summary.txt', 'report.pdf', 'summary.txt.pdf'],
		['leaves a file with no ending as typed', 'NOTES', 'README', 'NOTES'],
		['keeps the inner ending of a name that has it twice', 'b.pdf', 'a.pdf.pdf', 'b.pdf.pdf'],
		['drops a space typed before the ending', 'summary ', 'report.pdf', 'summary.pdf'],
		['leaves an untouched name alone, its own space included', 'report ', 'report .pdf', 'report .pdf'],
		['sends an emptied name for the server to refuse', '', 'report.pdf', '.pdf']
	])('%s', (_label, typed, current, expected) => {
		expect(withFileEnding(typed, current)).toBe(expected);
	});
});
