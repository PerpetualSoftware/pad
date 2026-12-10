import { describe, expect, it, vi } from 'vitest';
import { OverBudget, ZipRefused, createInflateBudget, inflateEntry, readZipDirectory, type ZipDirectory } from './zip';
import { buildZip, type FixtureEntry } from './zipFixture.testutil';
import { GridBuilder, SheetUnreadable, type SheetPreview } from './grid';
import { openXlsx } from './xlsx';
import { CELL_CAP, COL_CAP, ROW_CAP } from '../csv';

// TASK-4076: the XLSX reader. Every workbook is built in-test.

// Wrap the real inflate in a spy so a test can see which parts were read.
vi.mock('./zip', async (importOriginal) => {
	const actual = await importOriginal<typeof import('./zip')>();
	return { ...actual, inflateEntry: vi.fn(actual.inflateEntry) };
});

const NS = 'http://schemas.openxmlformats.org/spreadsheetml/2006/main';
const RNS = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships';
const WS_TYPE = `${RNS}/worksheet`;

interface SheetSpec {
	name: string;
	state?: string;
	/** Worksheet part XML; omit to write no part. */
	xml?: string;
	/** Rels Target; defaults to `worksheets/sheetN.xml`. */
	target?: string;
	targetMode?: string;
	type?: string;
	/** Omit the r:id attribute. */
	noRid?: boolean;
}

interface BookSpec {
	sheets: SheetSpec[];
	/** sharedStrings.xml body; omit to write no part. */
	sst?: string;
	styles?: string;
	date1904?: boolean;
	/** Replaces the generated workbook.xml. */
	workbook?: string;
	extra?: FixtureEntry[];
}

const esc = (s: string) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/"/g, '&quot;');

function book(spec: BookSpec): ZipDirectory {
	const sheetEls = spec.sheets
		.map(
			(s, i) =>
				`<sheet name="${esc(s.name)}" sheetId="${i + 1}"${s.state ? ` state="${s.state}"` : ''}${
					s.noRid ? '' : ` r:id="rId${i + 1}"`
				}/>`
		)
		.join('');
	const workbook =
		spec.workbook ??
		`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>\n<workbook xmlns="${NS}" xmlns:r="${RNS}">` +
			`<workbookPr${spec.date1904 ? ' date1904="1"' : ''}/><bookViews/><sheets>${sheetEls}</sheets>` +
			`<definedNames/><calcPr calcId="191029"/></workbook>`;
	const rels =
		`<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		spec.sheets
			.map(
				(s, i) =>
					`<Relationship Id="rId${i + 1}" Type="${s.type ?? WS_TYPE}" Target="${esc(
						s.target ?? `worksheets/sheet${i + 1}.xml`
					)}"${s.targetMode ? ` TargetMode="${s.targetMode}"` : ''}/>`
			)
			.join('') +
		`<Relationship Id="rIdS" Type="${RNS}/styles" Target="styles.xml"/></Relationships>`;
	const entries: FixtureEntry[] = [
		{ name: '[Content_Types].xml', data: '<Types/>' },
		{ name: 'xl/workbook.xml', data: workbook },
		{ name: 'xl/_rels/workbook.xml.rels', data: rels }
	];
	spec.sheets.forEach((s, i) => {
		if (s.xml !== undefined) entries.push({ name: `xl/worksheets/sheet${i + 1}.xml`, data: s.xml });
	});
	if (spec.sst !== undefined) entries.push({ name: 'xl/sharedStrings.xml', data: spec.sst });
	if (spec.styles !== undefined) entries.push({ name: 'xl/styles.xml', data: spec.styles });
	entries.push(...(spec.extra ?? []));
	return readZipDirectory(buildZip(entries));
}

const sheetXml = (rows: string) =>
	`<?xml version="1.0" encoding="UTF-8"?><worksheet xmlns="${NS}" xmlns:r="${RNS}"><dimension ref="A1"/>` +
	`<sheetViews><sheetView workbookViewId="0"/></sheetViews><sheetData>${rows}</sheetData>` +
	`<pageMargins left="0.7"/></worksheet>`;

const sst = (items: string[]) => `<sst xmlns="${NS}" count="${items.length}">${items.join('')}</sst>`;
const si = (t: string) => `<si><t>${esc(t)}</t></si>`;
const inline = (ref: string, t: string) => `<c r="${ref}" t="inlineStr"><is><t>${esc(t)}</t></is></c>`;

async function firstSheet(spec: BookSpec): Promise<SheetPreview> {
	const wb = await openXlsx(book(spec), createInflateBudget());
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

describe('openXlsx: cell values', () => {
	it('reads shared, inline and rich strings, excluding phonetic runs', async () => {
		const p = await firstSheet({
			sst: sst([
				si('Name'),
				'<si><r><rPr><b/></rPr><t>Bo</t></r><r><t xml:space="preserve">ld text</t></r>' +
					'<rPh sb="0" eb="1"><t>PHONETICSST</t></rPh><phoneticPr fontId="1"/></si>'
			]),
			sheets: [
				{
					name: 'S',
					xml: sheetXml(
						'<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c>' +
							inline('C1', 'inline') +
							'<c r="D1" t="inlineStr"><is><r><t>ab</t></r><r><t>c</t></r><rPh><t>PHONETICINLINE</t></rPh></is></c></row>'
					)
				}
			]
		});
		expect(p.rows).toEqual([['Name', 'Bold text', 'inline', 'abc']]);
		expect(JSON.stringify(p)).not.toContain('PHONETIC');
		expect(p.error).toBeNull();
		expect(p.customFormats).toBe(false);
		expect(p.hasFormulas).toBe(false);
	});

	it('reads numbers, booleans, errors, formula strings and ISO dates as stored', async () => {
		const p = await firstSheet({
			sheets: [
				{
					name: 'S',
					xml: sheetXml(
						'<row r="1"><c r="A1"><v>3.14</v></c><c r="B1" t="b"><v>1</v></c><c r="C1" t="b"><v>0</v></c>' +
							'<c r="D1" t="e"><v>#DIV/0!</v></c><c r="E1" t="str"><f>A1&amp;"x"</f><v>joined</v></c>' +
							'<c r="F1" t="d"><v>2024-01-15T00:00:00</v></c><c r="G1" t="n"><v>-1.5E-3</v></c></row>'
					)
				}
			]
		});
		expect(p.rows).toEqual([['3.14', 'TRUE', 'FALSE', '#DIV/0!', 'joined', '2024-01-15T00:00:00', '-1.5E-3']]);
	});

	it('shows a formula cell as its cached value and never reads the formula text', async () => {
		const p = await firstSheet({
			sheets: [
				{
					name: 'S',
					xml: sheetXml(
						'<row r="1"><c r="A1"><f>SUM(SECRETFORMULA1)</f><v>42</v></c>' +
							'<c r="B1"><f t="shared" ref="B1:B2" si="0">SECRETFORMULA2*2</f><v>7</v></c>' +
							'<c r="C1" t="str"><f>SECRETFORMULA3</f></c><c r="D1"><v>1</v></c></row>'
					)
				}
			]
		});
		expect(p.rows).toEqual([['42', '7', '', '1']]);
		expect(JSON.stringify(p)).not.toContain('SECRETFORMULA');
		// Seen, so the preview can say values are the last saved ones; still never read.
		expect(p.hasFormulas).toBe(true);
	});

	it('sets hasFormulas only for the sheet that has a formula cell', async () => {
		const wb = await openXlsx(
			book({
				sheets: [
					{ name: 'Plain', xml: sheetXml('<row r="1"><c r="A1"><v>1</v></c></row>') },
					{ name: 'Calc', xml: sheetXml('<row r="1"><c r="A1"><f>1+1</f><v>2</v></c></row>') }
				]
			}),
			createInflateBudget()
		);
		expect((await wb.readSheet(0)).hasFormulas).toBe(false);
		expect((await wb.readSheet(1)).hasFormulas).toBe(true);
	});

	it('sets formulasWithoutValue for a formula cell with an empty or absent value', async () => {
		const empty = await firstSheet({
			sheets: [{ name: 'S', xml: sheetXml('<row r="1"><c r="A1"><f>SECRETFORMULA1</f><v/></c><c r="B1"><v>1</v></c></row>') }]
		});
		expect(empty.hasFormulas).toBe(true);
		expect(empty.formulasWithoutValue).toBe(true);
		expect(JSON.stringify(empty)).not.toContain('SECRETFORMULA');
		const absent = await firstSheet({
			sheets: [{ name: 'S', xml: sheetXml('<row r="1"><c r="A1"><f>SECRETFORMULA2</f></c></row>') }]
		});
		expect(absent.formulasWithoutValue).toBe(true);
		const emptyPair = await firstSheet({
			sheets: [{ name: 'S', xml: sheetXml('<row r="1"><c r="A1"><f>1+1</f><v></v></c></row>') }]
		});
		expect(emptyPair.formulasWithoutValue).toBe(true);
	});

	it('does not set formulasWithoutValue for a formula whose saved result is an empty string', async () => {
		const p = await firstSheet({
			sheets: [{ name: 'S', xml: sheetXml('<row r="1"><c r="A1" t="str"><f>""</f><v></v></c><c r="B1" t="str"><f>""</f><v/></c></row>') }]
		});
		expect(p.hasFormulas).toBe(true);
		expect(p.formulasWithoutValue).toBe(false);
	});

	it('sets formulasWithoutValue for a string-typed formula with no value element', async () => {
		const p = await firstSheet({
			sheets: [{ name: 'S', xml: sheetXml('<row r="1"><c r="A1" t="str"><f>""</f></c><c r="B1"><v>1</v></c></row>') }]
		});
		expect(p.formulasWithoutValue).toBe(true);
	});

	it('does not set formulasWithoutValue for a formula with a cached value, or a non-formula empty cell', async () => {
		const cached = await firstSheet({
			sheets: [{ name: 'S', xml: sheetXml('<row r="1"><c r="A1"><f>1+1</f><v>2</v></c><c r="B1" t="str"><f>1</f><v>x</v></c></row>') }]
		});
		expect(cached.hasFormulas).toBe(true);
		expect(cached.formulasWithoutValue).toBe(false);
		const plainEmpty = await firstSheet({
			sheets: [{ name: 'S', xml: sheetXml('<row r="1"><c r="A1"><v/></c><c r="B1"/><c r="C1"><v>1</v></c></row>') }]
		});
		expect(plainEmpty.hasFormulas).toBe(false);
		expect(plainEmpty.formulasWithoutValue).toBe(false);
	});

	it('does not carry a formula flag from one cell to the next', async () => {
		const p = await firstSheet({
			sheets: [{ name: 'S', xml: sheetXml('<row r="1"><c r="A1"><f>1+1</f><v>2</v></c><c r="B1"><v/></c></row>') }]
		});
		expect(p.formulasWithoutValue).toBe(false);
	});

	it('sets formulasWithoutValue only for the sheet that has such a cell', async () => {
		const wb = await openXlsx(
			book({
				sheets: [
					{ name: 'Plain', xml: sheetXml('<row r="1"><c r="A1"><v>1</v></c></row>') },
					{ name: 'Blank', xml: sheetXml('<row r="1"><c r="A1"><f>1+1</f><v/></c></row>') },
					{ name: 'Cached', xml: sheetXml('<row r="1"><c r="A1"><f>1+1</f><v>2</v></c></row>') }
				]
			}),
			createInflateBudget()
		);
		expect((await wb.readSheet(0)).formulasWithoutValue).toBe(false);
		expect((await wb.readSheet(1)).formulasWithoutValue).toBe(true);
		expect((await wb.readSheet(2)).formulasWithoutValue).toBe(false);
	});

	it('places sparse references positionally and trims trailing empty rows and columns', async () => {
		const p = await firstSheet({
			sheets: [
				{
					name: 'S',
					xml: sheetXml(
						'<row r="1">' +
							inline('A1', 'a') +
							inline('C1', 'c') +
							'</row><row r="3">' +
							inline('A3', 'x') +
							'</row><row r="10"><c r="Z10" s="0"/><c r="Y10" t="inlineStr"><is><t></t></is></c></row>'
					)
				}
			]
		});
		expect(p.rows).toEqual([
			['a', '', 'c'],
			['', '', ''],
			['x', '', '']
		]);
		expect(p.totalRows).toBe(3);
		expect(p.totalColumns).toBe(3);
	});

	it('places cells with no r attribute after the previous cell and row', async () => {
		const p = await firstSheet({
			sheets: [
				{
					name: 'S',
					xml: sheetXml('<row><c><v>1</v></c><c><v>2</v></c></row><row><c r="B2"><v>3</v></c><c><v>4</v></c></row>')
				}
			]
		});
		expect(p.rows).toEqual([
			['1', '2', ''],
			['', '3', '4']
		]);
	});
});

describe('openXlsx: dates and number formats', () => {
	// cellXfs index -> numFmtId: 0 General, 1 -> 14, 2 -> 22, 3 -> 46, 4 -> 164 (custom), 5 -> 49 (text).
	const styles = (numFmts = '') =>
		`<styleSheet xmlns="${NS}">${numFmts}<fonts count="1"><font/></fonts>` +
		`<cellStyleXfs count="1"><xf numFmtId="164"/></cellStyleXfs>` +
		`<cellXfs count="6"><xf numFmtId="0"/><xf numFmtId="14" applyNumberFormat="1"/><xf numFmtId="22"/>` +
		`<xf numFmtId="46"/><xf numFmtId="164"/><xf numFmtId="49"/></cellXfs></styleSheet>`;
	const numCells = (cells: [string, number, string][]) =>
		sheetXml(`<row r="1">${cells.map(([ref, s, v]) => `<c r="${ref}" s="${s}"><v>${v}</v></c>`).join('')}</row>`);

	it('renders built-in date ids 14, 22 and 46, and the 1900 serial 60', async () => {
		const p = await firstSheet({
			styles: styles(),
			sheets: [
				{
					name: 'S',
					xml: numCells([
						['A1', 1, '45306'],
						['B1', 2, '45306.5'],
						['C1', 3, '1.5'],
						['D1', 1, '60'],
						['E1', 0, '45306'],
						['F1', 5, '45306'],
						['G1', 1, '-5']
					])
				}
			]
		});
		expect(p.rows).toEqual([['2024-01-15', '2024-01-15 12:00', '36:00:00', '1900-02-29', '45306', '45306', '-5']]);
		expect(p.customFormats).toBe(false);
	});

	it('uses the 1904 date system when the workbook declares it', async () => {
		const p = await firstSheet({ date1904: true, styles: styles(), sheets: [{ name: 'S', xml: numCells([['A1', 1, '43844']]) }] });
		expect(p.rows).toEqual([['2024-01-15']]);
	});

	it('shows a custom format id raw and sets customFormats', async () => {
		const p = await firstSheet({
			styles: styles('<numFmts count="1"><numFmt numFmtId="164" formatCode="yyyy&quot;x&quot;"/></numFmts>'),
			sheets: [{ name: 'S', xml: numCells([['A1', 4, '45306']]) }]
		});
		expect(p.rows).toEqual([['45306']]);
		expect(p.customFormats).toBe(true);
	});

	it('still renders a built-in date id as a date when numFmts redefines it', async () => {
		const p = await firstSheet({
			styles: styles('<numFmts count="1"><numFmt numFmtId="14" formatCode="dd/mm/yyyy;@"/></numFmts>'),
			sheets: [{ name: 'S', xml: numCells([['A1', 1, '45306']]) }]
		});
		expect(p.rows).toEqual([['2024-01-15']]);
		expect(p.customFormats).toBe(false);
	});

	it('treats a missing styles part or an out-of-range style index as General', async () => {
		const p = await firstSheet({ sheets: [{ name: 'S', xml: numCells([['A1', 1, '45306']]) }] });
		expect(p.rows).toEqual([['45306']]);
		const q = await firstSheet({ styles: styles(), sheets: [{ name: 'S', xml: numCells([['A1', 99, '45306']]) }] });
		expect(q.rows).toEqual([['45306']]);
		expect(q.customFormats).toBe(false);
	});
});

describe('openXlsx: sheets', () => {
	it('lists hidden sheets marked, omits very hidden ones and counts them', async () => {
		const wb = await openXlsx(
			book({
				sheets: [
					{ name: 'One', xml: sheetXml(`<row r="1">${inline('A1', 'one')}</row>`) },
					{ name: 'Two', state: 'hidden', xml: sheetXml(`<row r="1">${inline('A1', 'two')}</row>`) },
					{ name: 'Secret', state: 'veryHidden', xml: sheetXml(`<row r="1">${inline('A1', 'secret')}</row>`) },
					{ name: '<img src=x onerror=alert(1)>', xml: sheetXml(`<row r="1">${inline('A1', 'four')}</row>`) }
				]
			}),
			createInflateBudget()
		);
		expect(wb.sheets).toEqual([
			{ name: 'One', hidden: false },
			{ name: 'Two', hidden: true },
			{ name: '<img src=x onerror=alert(1)>', hidden: false }
		]);
		expect(wb.omittedVeryHidden).toBe(1);
		expect(wb.omittedNonWorksheet).toBe(0);
		expect((await wb.readSheet(1)).rows).toEqual([['two']]);
		expect((await wb.readSheet(2)).rows).toEqual([['four']]);
		await expect(wb.readSheet(3)).rejects.toBeInstanceOf(SheetUnreadable);
	});

	it('resolves an absolute rels target', async () => {
		const p = await firstSheet({
			sheets: [{ name: 'S', target: '/xl/worksheets/sheet1.xml', xml: sheetXml(`<row r="1">${inline('A1', 'abs')}</row>`) }]
		});
		expect(p.rows).toEqual([['abs']]);
	});

	it('reports a rels target outside the archive as an error for that sheet only', async () => {
		const wb = await openXlsx(
			book({
				sheets: [
					{ name: 'Up', target: '../../../etc/passwd' },
					{ name: 'Missing', target: 'worksheets/nope.xml' },
					{ name: 'External', target: 'https://example.invalid/s.xml', targetMode: 'External' },
					{ name: 'NoRid', noRid: true },
					{ name: 'Good', xml: sheetXml(`<row r="1">${inline('A1', 'ok')}</row>`) }
				]
			}),
			createInflateBudget()
		);
		expect(wb.sheets.map((s) => s.name)).toEqual(['Up', 'Missing', 'External', 'NoRid', 'Good']);
		for (let i = 0; i < 4; i++) {
			const err = await rejection(wb.readSheet(i));
			expect(err, wb.sheets[i].name).toBeInstanceOf(SheetUnreadable);
		}
		expect((await wb.readSheet(4)).rows).toEqual([['ok']]);
	});

	it('omits chartsheets, dialog sheets and macro sheets and counts them', async () => {
		const MS = 'http://schemas.microsoft.com/office/2006/relationships';
		const wb = await openXlsx(
			book({
				sheets: [
					{ name: 'Data', xml: sheetXml(`<row r="1">${inline('A1', 'data')}</row>`) },
					{ name: 'Chart1', type: `${RNS}/chartsheet`, target: 'chartsheets/sheet1.xml', xml: '<chartsheet/>' },
					{ name: 'Dialog1', type: `${RNS}/dialogsheet`, xml: sheetXml('') },
					{ name: 'Macro1', type: `${MS}/xlMacrosheet`, xml: sheetXml('') },
					{ name: 'Intl1', type: `${MS}/xlIntlMacrosheet`, xml: sheetXml('') },
					{ name: 'Later', state: 'hidden', xml: sheetXml(`<row r="1">${inline('A1', 'later')}</row>`) },
					{ name: 'Gone', state: 'veryHidden', xml: sheetXml('') },
					{ name: 'GoneChart', state: 'veryHidden', type: `${RNS}/chartsheet`, xml: '<chartsheet/>' }
				]
			}),
			createInflateBudget()
		);
		expect(wb.sheets).toEqual([
			{ name: 'Data', hidden: false },
			{ name: 'Later', hidden: true }
		]);
		expect(wb.omittedNonWorksheet).toBe(4);
		// A very hidden sheet is counted as very hidden, whatever its type.
		expect(wb.omittedVeryHidden).toBe(2);
		expect((await wb.readSheet(0)).rows).toEqual([['data']]);
		expect((await wb.readSheet(1)).rows).toEqual([['later']]);
		await expect(wb.readSheet(2)).rejects.toBeInstanceOf(SheetUnreadable);
	});

	it('never inflates vbaProject.bin', async () => {
		const spy = vi.mocked(inflateEntry);
		spy.mockClear();
		const wb = await openXlsx(
			book({
				sst: sst([si('s')]),
				styles: `<styleSheet xmlns="${NS}"><cellXfs count="1"><xf numFmtId="0"/></cellXfs></styleSheet>`,
				sheets: [{ name: 'S', xml: sheetXml('<row r="1"><c r="A1" t="s"><v>0</v></c></row>') }],
				extra: [
					{ name: 'xl/vbaProject.bin', raw: new Uint8Array([0xff, 0xff, 0xff, 0xff]), declaredUncompressed: 4 },
					{ name: 'xl/_rels/vbaProject.bin.rels', data: '<Relationships/>' }
				]
			}),
			createInflateBudget()
		);
		expect((await wb.readSheet(0)).rows).toEqual([['s']]);
		const names = spy.mock.calls.map((c) => c[1].toLowerCase());
		expect(names.length).toBeGreaterThan(0);
		expect(names.some((n) => n.includes('vba'))).toBe(false);
	});
});

describe('openXlsx: caps', () => {
	it(`retains ${COL_CAP} of 60 columns and reports the total`, async () => {
		const cells = Array.from({ length: 60 }, (_, i) => `<c r="${colName(i)}1"><v>${i}</v></c>`).join('');
		const p = await firstSheet({ sheets: [{ name: 'S', xml: sheetXml(`<row r="1">${cells}</row>`) }] });
		expect(p.rows[0]).toHaveLength(COL_CAP);
		expect(p.rows[0][COL_CAP - 1]).toBe(String(COL_CAP - 1));
		expect(p.totalColumns).toBe(60);
	});

	it(`retains ${ROW_CAP} of 1,200 rows and reports the exact total`, async () => {
		const rows = Array.from({ length: 1200 }, (_, i) => `<row r="${i + 1}"><c r="A${i + 1}"><v>${i + 1}</v></c></row>`).join('');
		const p = await firstSheet({ sheets: [{ name: 'S', xml: sheetXml(rows) }] });
		expect(p.rows).toHaveLength(ROW_CAP);
		expect(p.rows[ROW_CAP - 1]).toEqual([String(ROW_CAP)]);
		expect(p.totalRows).toBe(1200);
	});

	it(`truncates a cell to ${CELL_CAP} code points without splitting a surrogate pair`, async () => {
		const long = 'a'.repeat(CELL_CAP - 1) + '😀' + 'tail';
		const exact = 'a'.repeat(CELL_CAP - 1) + '😀';
		const p = await firstSheet({
			sst: sst([si(long)]),
			sheets: [
				{ name: 'S', xml: sheetXml(`<row r="1"><c r="A1" t="s"><v>0</v></c>${inline('B1', long)}${inline('C1', exact)}</row>`) }
			]
		});
		const want = 'a'.repeat(CELL_CAP - 1) + '😀…';
		expect(p.rows[0]).toEqual([want, want, exact]);
	});

	it('counts a lone A1048576 and XFD1 arithmetically instead of materialising them', async () => {
		const setCell = vi.spyOn(GridBuilder.prototype, 'setCell');
		const setBlock = vi.spyOn(GridBuilder.prototype, 'setBlock');
		const p = await firstSheet({
			sheets: [
				{
					name: 'S',
					xml: sheetXml(`<row r="1">${inline('XFD1', 'far')}</row><row r="1048576">${inline('A1048576', 'last')}</row>`)
				}
			]
		});
		expect(p.totalRows).toBe(1048576);
		expect(p.totalColumns).toBe(16384);
		expect(p.rows).toHaveLength(ROW_CAP);
		expect(p.rows.every((r) => r.length === COL_CAP && r.every((c) => c === ''))).toBe(true);
		expect(JSON.stringify(p)).not.toContain('last');
		// Deterministic bound, no wall clock: one placement per cell element.
		expect(setCell).toHaveBeenCalledTimes(2);
		expect(setBlock).not.toHaveBeenCalled();
		setCell.mockRestore();
		setBlock.mockRestore();
	});

	it('refuses a reference past the sheet limits as a parse error, keeping earlier rows', async () => {
		const p = await firstSheet({
			sheets: [{ name: 'S', xml: sheetXml(`<row r="1">${inline('A1', 'ok')}</row><row r="2">${inline('XFE2', 'x')}</row>`) }]
		});
		expect(p.rows).toEqual([['ok']]);
		expect(p.error).toEqual({ row: 1 });
	});
});

describe('openXlsx: never throws on damaged parts it can read around', () => {
	it('returns the complete rows of a truncated sheet with an error row', async () => {
		const full = sheetXml(
			Array.from({ length: 5 }, (_, i) => `<row r="${i + 1}">${inline(`A${i + 1}`, `r${i + 1}`)}</row>`).join('')
		);
		const cut = full.slice(0, full.indexOf('<row r="4">') + 20);
		const p = await firstSheet({ sheets: [{ name: 'S', xml: cut }] });
		expect(p.rows).toEqual([['r1'], ['r2'], ['r3']]);
		expect(p.error).toEqual({ row: 3 });
	});

	it('shows shared-string cells empty when sharedStrings.xml is missing', async () => {
		const p = await firstSheet({
			sheets: [{ name: 'S', xml: sheetXml('<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1"><v>2</v></c></row>') }]
		});
		expect(p.rows).toEqual([['', '2']]);
		expect(p.error).toBeNull();
	});

	it('shows a bad shared-string index as an empty cell', async () => {
		const p = await firstSheet({
			sst: sst([si('zero')]),
			sheets: [
				{
					name: 'S',
					xml: sheetXml(
						'<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>99</v></c><c r="C1" t="s"><v>-1</v></c>' +
							'<c r="D1" t="s"><v>abc</v></c><c r="E1" t="s"><v>1.5</v></c><c r="F1" t="s"><v>constructor</v></c><c r="G1"><v>x</v></c></row>'
					)
				}
			]
		});
		expect(p.rows).toEqual([['zero', '', '', '', '', '', 'x']]);
	});
});

describe('openXlsx: refusals', () => {
	const laughs =
		'<?xml version="1.0"?><!DOCTYPE lolz [<!ENTITY lol "lol"><!ENTITY lol1 "&lol;&lol;&lol;&lol;">]><worksheet><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>&lol1;</t></is></c></row></sheetData></worksheet>';

	it('refuses a sheet with a DOCTYPE', async () => {
		const wb = await openXlsx(book({ sheets: [{ name: 'S', xml: laughs }] }), createInflateBudget());
		const err = await rejection(wb.readSheet(0));
		expect(err).toBeInstanceOf(SheetUnreadable);
		expect((err as SheetUnreadable).reason).toBe('doctype');
	});

	it('refuses a workbook.xml or sharedStrings.xml with a DOCTYPE', async () => {
		const wbErr = await rejection(
			openXlsx(book({ workbook: '<!DOCTYPE w []><workbook/>', sheets: [] }), createInflateBudget())
		);
		expect(wbErr).toBeInstanceOf(SheetUnreadable);
		const wb = await openXlsx(
			book({ sst: '<!DOCTYPE s []><sst/>', sheets: [{ name: 'S', xml: sheetXml('<row r="1"><c r="A1" t="s"><v>0</v></c></row>') }] }),
			createInflateBudget()
		);
		expect(await rejection(wb.readSheet(0))).toBeInstanceOf(SheetUnreadable);
	});

	it('refuses an archive with no workbook part', async () => {
		const dir = readZipDirectory(buildZip([{ name: 'content.xml', data: '<a/>' }]));
		const err = await rejection(openXlsx(dir, createInflateBudget()));
		expect(err).toBeInstanceOf(ZipRefused);
		expect((err as ZipRefused).reason).toBe('not-found');
	});

	it('passes an inflate over budget through', async () => {
		const rows = Array.from({ length: 2000 }, (_, i) => `<row r="${i + 1}">${inline(`A${i + 1}`, 'pad'.repeat(20))}</row>`).join('');
		const wb = await openXlsx(book({ sheets: [{ name: 'S', xml: sheetXml(rows) }] }), createInflateBudget(64 * 1024, 1 << 20));
		expect(await rejection(wb.readSheet(0))).toBeInstanceOf(OverBudget);
	});
});

function colName(i: number): string {
	let s = '';
	for (let n = i + 1; n > 0; n = Math.floor((n - 1) / 26)) s = String.fromCharCode(65 + ((n - 1) % 26)) + s;
	return s;
}
