import { afterEach, describe, expect, it, vi } from 'vitest';
import { OverBudget, ZipRefused, createInflateBudget, inflateEntry, readZipDirectory, type ZipDirectory } from './zip';
import { buildZip, type FixtureEntry } from './zipFixture.testutil';
import { GridBuilder, MAX_SHEET_COLUMNS, MAX_SHEET_ROWS, SheetUnreadable, type SheetBook } from './grid';
import { MAX_DEPTH, XmlScanner } from './xmlScan';
import { ODS_CONTENT_PART, openOds } from './ods';
import { COL_CAP, ROW_CAP } from '../csv';

// TASK-4076: the ODS reader. Every document is built in-test, in the shape
// LibreOffice Calc writes (office:document-content > office:automatic-styles
// + office:body > office:spreadsheet > table:table > rows > cells > text:p).

// Wrap the real inflate in a spy so a test can see which parts were read.
vi.mock('./zip', async (importOriginal) => {
	const actual = await importOriginal<typeof import('./zip')>();
	return { ...actual, inflateEntry: vi.fn(actual.inflateEntry) };
});

afterEach(() => {
	vi.restoreAllMocks();
});

const NS =
	'xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" ' +
	'xmlns:style="urn:oasis:names:tc:opendocument:xmlns:style:1.0" ' +
	'xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0" ' +
	'xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0" ' +
	'xmlns:draw="urn:oasis:names:tc:opendocument:xmlns:drawing:1.0" ' +
	'xmlns:fo="urn:oasis:names:tc:opendocument:xmlns:xsl-fo-compatible:1.0" ' +
	'xmlns:dc="http://purl.org/dc/elements/1.1/" ' +
	'xmlns:of="urn:oasis:names:tc:opendocument:xmlns:of:1.2" office:version="1.3"';

const STYLES =
	'<office:automatic-styles>' +
	'<style:style style:name="co1" style:family="table-column"><style:table-column-properties fo:break-before="auto" style:column-width="0.889in"/></style:style>' +
	'<style:style style:name="ro1" style:family="table-row"><style:table-row-properties style:row-height="0.178in" fo:break-before="auto" style:use-optimal-row-height="true"/></style:style>' +
	'<style:style style:name="ta1" style:family="table" style:master-page-name="Default"><style:table-properties table:display="true" style:writing-mode="lr-tb"/></style:style>' +
	'<style:style style:name="ta2" style:family="table" style:master-page-name="Default"><style:table-properties table:display="false" style:writing-mode="lr-tb"/></style:style>' +
	'</office:automatic-styles>';

const esc = (s: string) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/"/g, '&quot;');

/** A string cell as LibreOffice writes it. */
const str = (t: string, attrs = '') =>
	`<table:table-cell office:value-type="string" calcext:value-type="string"${attrs}><text:p>${esc(t)}</text:p></table:table-cell>`;
const empty = (repeat?: number) =>
	repeat ? `<table:table-cell table:number-columns-repeated="${repeat}"/>` : '<table:table-cell/>';
const row = (cells: string, attrs = '') => `<table:table-row table:style-name="ro1"${attrs}>${cells}</table:table-row>`;

interface TableSpec {
	name: string;
	style?: string;
	rows: string;
}

const table = (t: TableSpec) =>
	`<table:table table:name="${esc(t.name)}" table:style-name="${t.style ?? 'ta1'}">` +
	'<table:table-column table:style-name="co1" table:number-columns-repeated="3" table:default-cell-style-name="Default"/>' +
	t.rows +
	'</table:table>';

const content = (tables: TableSpec[], styles = STYLES) =>
	`<?xml version="1.0" encoding="UTF-8"?>\n<office:document-content ${NS} xmlns:calcext="urn:org:documentfoundation:names:experimental:calc:xmlns:calcext:1.0">` +
	'<office:scripts/><office:font-face-decls/>' +
	styles +
	'<office:body><office:spreadsheet><table:calculation-settings table:automatic-find-labels="false"/>' +
	tables.map(table).join('') +
	'<table:named-expressions/></office:spreadsheet></office:body></office:document-content>';

function archive(contentXml: string | null, extra: FixtureEntry[] = []): ZipDirectory {
	const entries: FixtureEntry[] = [{ name: 'mimetype', data: 'application/vnd.oasis.opendocument.spreadsheet', method: 0 }];
	if (contentXml !== null) entries.push({ name: ODS_CONTENT_PART, data: contentXml });
	entries.push(
		{ name: 'styles.xml', data: `<office:document-styles ${NS}/>` },
		{ name: 'META-INF/manifest.xml', data: '<manifest:manifest/>' },
		...extra
	);
	return readZipDirectory(buildZip(entries));
}

const open = (tables: TableSpec[]) => openOds(archive(content(tables)), createInflateBudget());

async function only(rows: string) {
	const wb = await open([{ name: 'S', rows }]);
	return wb.readSheet(0);
}

async function rejection(p: Promise<unknown>): Promise<unknown> {
	try {
		await p;
	} catch (e) {
		return e;
	}
	throw new Error('expected a rejection');
}

describe('openOds: sheets', () => {
	it('lists every table by name in document order and reads each one', async () => {
		const wb = await open([
			{ name: 'Summary', rows: row(str('Name') + str('Qty')) + row(str('bolt') + '<table:table-cell office:value-type="float" office:value="12"><text:p>12</text:p></table:table-cell>') },
			{ name: '<img src=x onerror=alert(1)>', rows: row(str('two')) },
			{ name: 'Empty', rows: row(empty(1024), ' table:number-rows-repeated="1048576"') }
		]);
		expect(wb.sheets).toEqual([
			{ name: 'Summary', hidden: false },
			{ name: '<img src=x onerror=alert(1)>', hidden: false },
			{ name: 'Empty', hidden: false }
		]);
		expect(wb.omittedVeryHidden).toBe(0);
		expect(wb.omittedNonWorksheet).toBe(0);
		expect((await wb.readSheet(0)).rows).toEqual([
			['Name', 'Qty'],
			['bolt', '12']
		]);
		expect((await wb.readSheet(1)).rows).toEqual([['two']]);
		const blank = await wb.readSheet(2);
		expect(blank.rows).toEqual([]);
		expect(blank.totalRows).toBe(0);
		expect(blank.customFormats).toBe(false);
		expect(blank.hasFormulas).toBe(false);
		expect((await wb.readSheet(0)).hasFormulas).toBe(false);
		await expect(wb.readSheet(3)).rejects.toBeInstanceOf(SheetUnreadable);
		await expect(wb.readSheet(-1)).rejects.toBeInstanceOf(SheetUnreadable);
	});

	it('marks a table whose style sets table:display="false" as hidden', async () => {
		const wb = await open([
			{ name: 'Shown', rows: row(str('a')) },
			{ name: 'Hidden', style: 'ta2', rows: row(str('b')) },
			{ name: 'Unstyled', style: 'nosuch', rows: row(str('c')) }
		]);
		expect(wb.sheets).toEqual([
			{ name: 'Shown', hidden: false },
			{ name: 'Hidden', hidden: true },
			{ name: 'Unstyled', hidden: false }
		]);
		expect((await wb.readSheet(1)).rows).toEqual([['b']]);
	});

	it('inflates content.xml once for every sheet and reads no other part', async () => {
		const spy = vi.mocked(inflateEntry);
		spy.mockClear();
		const wb = await open([
			{ name: 'A', rows: row(str('a')) },
			{ name: 'B', rows: row(str('b')) }
		]);
		await wb.readSheet(1);
		await wb.readSheet(0);
		await wb.readSheet(1);
		expect(spy.mock.calls.map((c) => c[1])).toEqual([ODS_CONTENT_PART]);
	});

	it('does not require a mimetype entry', async () => {
		const dir = readZipDirectory(buildZip([{ name: 'content.xml', data: content([{ name: 'S', rows: row(str('ok')) }]) }]));
		const wb = await openOds(dir, createInflateBudget());
		expect((await wb.readSheet(0)).rows).toEqual([['ok']]);
	});

	it('ignores a table nested inside a cell', async () => {
		const nested =
			'<table:table-cell office:value-type="string"><text:p>outer</text:p>' +
			'<table:table table:name="Inner"><table:table-row><table:table-cell><text:p>INNER</text:p></table:table-cell></table:table-row></table:table>' +
			'</table:table-cell>';
		const wb = await open([{ name: 'S', rows: row(nested + str('next')) }]);
		expect(wb.sheets.map((s) => s.name)).toEqual(['S']);
		const p = await wb.readSheet(0);
		expect(p.rows).toEqual([['outer', 'next']]);
		expect(JSON.stringify(p)).not.toContain('INNER');
	});
});

describe('openOds: repeats are counted, never expanded', () => {
	it('counts a 1,048,576-row repeated row arithmetically', async () => {
		const setBlock = vi.spyOn(GridBuilder.prototype, 'setBlock');
		const setCell = vi.spyOn(GridBuilder.prototype, 'setCell');
		const p = await only(row(str('x') + empty(1023), ` table:number-rows-repeated="${MAX_SHEET_ROWS}"`));
		expect(p.totalRows).toBe(MAX_SHEET_ROWS);
		expect(p.totalColumns).toBe(1);
		expect(p.rows).toHaveLength(ROW_CAP);
		expect(p.rows.every((r) => r.length === 1 && r[0] === 'x')).toBe(true);
		// Deterministic bound: one placement for the whole repeated row.
		expect(setBlock).toHaveBeenCalledTimes(1);
		expect(setCell).not.toHaveBeenCalled();
	});

	it('advances past a repeated run of empty rows without placing anything', async () => {
		const setBlock = vi.spyOn(GridBuilder.prototype, 'setBlock');
		const p = await only(
			row(str('first')) + row(empty(1024), ' table:number-rows-repeated="1048574"') + row(str('last'))
		);
		expect(p.totalRows).toBe(MAX_SHEET_ROWS);
		expect(p.rows).toHaveLength(ROW_CAP);
		expect(p.rows[0]).toEqual(['first']);
		expect(p.rows.slice(1).every((r) => r[0] === '')).toBe(true);
		expect(JSON.stringify(p)).not.toContain('last');
		expect(setBlock).toHaveBeenCalledTimes(2);
	});

	it('counts a 16,384-column repeated cell arithmetically', async () => {
		const setBlock = vi.spyOn(GridBuilder.prototype, 'setBlock');
		const p = await only(row(str('y', ` table:number-columns-repeated="${MAX_SHEET_COLUMNS}"`)));
		expect(p.totalColumns).toBe(MAX_SHEET_COLUMNS);
		expect(p.totalRows).toBe(1);
		expect(p.rows).toEqual([Array(COL_CAP).fill('y')]);
		expect(setBlock).toHaveBeenCalledTimes(1);
	});

	it('places interior repeats positionally', async () => {
		const p = await only(
			row(str('a') + empty(2) + str('b', ' table:number-columns-repeated="2"')) +
				row(empty(1024), ' table:number-rows-repeated="2"') +
				row(empty() + str('c'), ' table:number-rows-repeated="2"')
		);
		expect(p.rows).toEqual([
			['a', '', '', 'b', 'b'],
			['', '', '', '', ''],
			['', '', '', '', ''],
			['', 'c', '', '', ''],
			['', 'c', '', '', '']
		]);
		expect(p.totalRows).toBe(5);
		expect(p.totalColumns).toBe(5);
	});

	it('refuses content placed past the sheet limits as a parse error, keeping earlier rows', async () => {
		const p = await only(row(str('ok')) + row(str('far'), ` table:number-rows-repeated="${MAX_SHEET_ROWS}"`));
		expect(p.rows).toEqual([['ok']]);
		expect(p.error).toEqual({ row: 1 });
		const q = await only(row(empty(MAX_SHEET_COLUMNS) + str('wide')));
		expect(q.rows).toEqual([]);
		expect(q.error).toEqual({ row: 0 });
	});
});

describe('openOds: cell values', () => {
	it('shows office:date-value as written, date-only as YYYY-MM-DD', async () => {
		const p = await only(
			row(
				'<table:table-cell office:value-type="date" office:date-value="2024-03-05"><text:p>05/03/24</text:p></table:table-cell>' +
					'<table:table-cell office:value-type="date" office:date-value="2024-03-05T13:45:00"><text:p>Tuesday</text:p></table:table-cell>' +
					'<table:table-cell office:value-type="time" office:time-value="PT13H45M00S"><text:p>01:45 PM</text:p></table:table-cell>'
			)
		);
		expect(p.rows).toEqual([['2024-03-05', '2024-03-05T13:45:00', '01:45 PM']]);
	});

	it('shows the cached text of a formula cell and never the formula', async () => {
		const p = await only(
			row(
				'<table:table-cell table:formula="of:=SUM([.A1:.A2])+SECRETFORMULA()" office:value-type="float" office:value="3" calcext:value-type="float"><text:p>3</text:p></table:table-cell>'
			)
		);
		expect(p.rows).toEqual([['3']]);
		expect(JSON.stringify(p)).not.toContain('SECRETFORMULA');
		expect(p.hasFormulas).toBe(true);
	});

	it('sets hasFormulas only on the table whose cell carries table:formula', async () => {
		const wb = await open([
			{ name: 'Plain', rows: row(str('a')) },
			{ name: 'Calc', rows: row('<table:table-cell table:formula="of:=1+1" office:value-type="float" office:value="2"><text:p>2</text:p></table:table-cell>') },
			{ name: 'After', rows: row(str('b')) }
		]);
		expect((await wb.readSheet(0)).hasFormulas).toBe(false);
		expect((await wb.readSheet(1)).hasFormulas).toBe(true);
		expect((await wb.readSheet(2)).hasFormulas).toBe(false);
	});

	it('sets formulasWithoutValue for a formula cell with no value and no text, and not for one with a value', async () => {
		const blank = await only(row('<table:table-cell table:formula="of:=SECRETFORMULA()"/>'));
		expect(blank.hasFormulas).toBe(true);
		expect(blank.formulasWithoutValue).toBe(true);
		expect(JSON.stringify(blank)).not.toContain('SECRETFORMULA');
		const valued = await only(
			row('<table:table-cell table:formula="of:=1+1" office:value-type="float" office:value="2"><text:p>2</text:p></table:table-cell>')
		);
		expect(valued.hasFormulas).toBe(true);
		expect(valued.formulasWithoutValue).toBe(false);
		const plain = await only(row('<table:table-cell/>' + str('a')));
		expect(plain.formulasWithoutValue).toBe(false);
	});

	it('does not set formulasWithoutValue for a formula whose saved result is an empty string', async () => {
		const p = await only(
			row(
				'<table:table-cell table:formula="of:=&quot;&quot;" office:value-type="string" office:string-value=""/>' +
					'<table:table-cell table:formula="of:=&quot;&quot;" office:value-type="string"><text:p/></table:table-cell>' +
					str('a')
			)
		);
		expect(p.hasFormulas).toBe(true);
		expect(p.formulasWithoutValue).toBe(false);
	});

	it('sets formulasWithoutValue only on the table that has such a cell', async () => {
		const wb = await open([
			{ name: 'Plain', rows: row(str('a')) },
			{ name: 'Blank', rows: row('<table:table-cell table:formula="of:=1+1"/>') },
			{ name: 'After', rows: row(str('b')) }
		]);
		expect((await wb.readSheet(0)).formulasWithoutValue).toBe(false);
		expect((await wb.readSheet(1)).formulasWithoutValue).toBe(true);
		expect((await wb.readSheet(2)).formulasWithoutValue).toBe(false);
	});

	it('skips annotation (comment) text', async () => {
		const p = await only(
			row(
				'<table:table-cell office:value-type="string"><office:annotation office:display="false"><dc:date>2024-01-01T00:00:00</dc:date>' +
					'<text:p>SECRETNOTE</text:p></office:annotation><text:p>shown</text:p></table:table-cell>'
			)
		);
		expect(p.rows).toEqual([['shown']]);
		expect(JSON.stringify(p)).not.toContain('SECRETNOTE');
	});

	it('expands text:s, text:tab and text:line-break inside a paragraph', async () => {
		const p = await only(
			row(
				'<table:table-cell office:value-type="string"><text:p>a<text:s text:c="3"/>b<text:s/>c<text:tab/>d<text:line-break/>' +
					'<text:span text:style-name="T1">e</text:span></text:p></table:table-cell>'
			)
		);
		expect(p.rows).toEqual([['a   b c\td\ne']]);
	});

	it('joins several paragraphs in one cell with a newline', async () => {
		const p = await only(
			row('<table:table-cell office:value-type="string"><text:p>one</text:p><text:p/><text:p>three</text:p></table:table-cell>')
		);
		expect(p.rows).toEqual([['one\n\nthree']]);
	});

	it('counts covered cells as empty positions and never shows their text', async () => {
		const p = await only(
			row(
				'<table:table-cell table:number-columns-spanned="3" table:number-rows-spanned="1" office:value-type="string"><text:p>M</text:p></table:table-cell>' +
					'<table:covered-table-cell><text:p>HIDDEN</text:p></table:covered-table-cell>' +
					'<table:covered-table-cell table:number-columns-repeated="1"/>' +
					str('C')
			) +
				row('<table:covered-table-cell table:number-columns-repeated="2"/>' + str('D'))
		);
		expect(p.rows).toEqual([
			['M', '', '', 'C'],
			['', '', 'D', '']
		]);
		expect(JSON.stringify(p)).not.toContain('HIDDEN');
	});

	it('falls back to the value attributes when a cell has no paragraph', async () => {
		const p = await only(
			row(
				'<table:table-cell office:value-type="float" office:value="1.5"/>' +
					'<table:table-cell office:value-type="boolean" office:boolean-value="true"/>' +
					'<table:table-cell office:value-type="string" office:string-value="sv"/>'
			)
		);
		expect(p.rows).toEqual([['1.5', 'true', 'sv']]);
	});

	it('reads a LibreOffice-shaped document at realistic nesting depth', async () => {
		// Row groups nest one level per outline level (Calc allows 8), and a
		// cell can carry a comment and a drawing whose text box holds nested
		// lists. This is about as deep as Calc output goes.
		let groups = row(str('deep'));
		for (let i = 0; i < 8; i++) groups = `<table:table-row-group>${groups}</table:table-row-group>`;
		let list = '<text:p>item</text:p>';
		for (let i = 0; i < 6; i++) list = `<text:list><text:list-item>${list}</text:list-item></text:list>`;
		const decorated =
			'<table:table-cell office:value-type="string"><office:annotation><text:p><text:span>note</text:span></text:p></office:annotation>' +
			`<draw:frame><draw:text-box>${list}</draw:text-box></draw:frame><text:p><text:span><text:a>link</text:a></text:span></text:p></table:table-cell>`;
		const rows = '<table:table-header-rows>' + row(str('head')) + '</table:table-header-rows>' + groups + row(decorated);
		const xml = content([{ name: 'S', rows }]);

		let depth = 0;
		let deepest = 0;
		const scanner = new XmlScanner({
			open() {
				deepest = Math.max(deepest, ++depth);
			},
			close() {
				depth--;
			}
		});
		scanner.feed(xml);
		scanner.end();
		// Measured on this fixture: 21 (document-content, body, spreadsheet, table,
		// a cell drawing with six nested lists, then a paragraph). MAX_DEPTH leaves a wide margin.
		expect(deepest).toBe(21);
		expect(deepest * 4).toBeLessThan(MAX_DEPTH);

		const wb = await openOds(archive(xml), createInflateBudget());
		expect((await wb.readSheet(0)).rows).toEqual([['head'], ['deep'], ['link']]);
	});
});

describe('openOds: refusals and damage', () => {
	it('refuses content.xml with a DOCTYPE', async () => {
		const xml =
			'<?xml version="1.0"?><!DOCTYPE lolz [<!ENTITY lol "lol"><!ENTITY lol1 "&lol;&lol;&lol;&lol;">]>' +
			content([{ name: 'S', rows: row('<table:table-cell><text:p>&lol1;</text:p></table:table-cell>') }]).replace(/^<\?xml[^>]*>\n/, '');
		const err = await rejection(openOds(archive(xml), createInflateBudget()));
		expect(err).toBeInstanceOf(SheetUnreadable);
		expect((err as SheetUnreadable).reason).toBe('doctype');
	});

	it('refuses an archive with no content.xml', async () => {
		const err = await rejection(openOds(archive(null), createInflateBudget()));
		expect(err).toBeInstanceOf(ZipRefused);
		expect((err as ZipRefused).reason).toBe('not-found');
	});

	it('keeps the complete rows of a truncated content.xml with an error row', async () => {
		const full = content([
			{ name: 'Done', rows: row(str('d1')) },
			{ name: 'Cut', rows: Array.from({ length: 5 }, (_, i) => row(str(`r${i + 1}`))).join('') }
		]);
		const cut = full.slice(0, full.indexOf('r4') - 10);
		let wb: SheetBook | undefined;
		await expect((async () => (wb = await openOds(archive(cut), createInflateBudget())))()).resolves.toBeDefined();
		expect(wb!.sheets.map((s) => s.name)).toEqual(['Done', 'Cut']);
		const done = await wb!.readSheet(0);
		expect(done.rows).toEqual([['d1']]);
		expect(done.error).toBeNull();
		const p = await wb!.readSheet(1);
		expect(p.rows).toEqual([['r1'], ['r2'], ['r3']]);
		expect(p.error).toEqual({ row: 3 });
	});

	it('refuses content.xml that breaks before any table as unreadable', async () => {
		const full = content([{ name: 'S', rows: row(str('a')) }]);
		const err = await rejection(openOds(archive(full.slice(0, full.indexOf('<office:body>') + 5)), createInflateBudget()));
		expect(err).toBeInstanceOf(SheetUnreadable);
		expect((err as SheetUnreadable).reason).toBe('malformed');
	});

	it('passes an inflate over budget through', async () => {
		const rows = Array.from({ length: 3000 }, () => row(str('pad'.repeat(20)))).join('');
		const err = await rejection(openOds(archive(content([{ name: 'S', rows }])), createInflateBudget(64 * 1024, 1 << 20)));
		expect(err).toBeInstanceOf(OverBudget);
	});
});
