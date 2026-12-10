import { describe, expect, it, vi, beforeEach } from 'vitest';
import * as zip from './zip';
import { buildZip, cfbBytes } from './zipFixture.testutil';
import { SheetUnreadable } from './grid';
import { openWorkbook } from './workbook';

// TASK-4076: the one entry point the preview component calls. Chooses the reader
// by MIME (never by sniffing), gives each open ONE inflate budget, and caches each
// sheet's preview so a revisit inflates nothing.

vi.mock('./zip', async (importOriginal) => {
	const actual = await importOriginal<typeof import('./zip')>();
	return {
		...actual,
		inflateEntry: vi.fn(actual.inflateEntry),
		createInflateBudget: vi.fn(actual.createInflateBudget)
	};
});

const XLSX = 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet';
const ODS = 'application/vnd.oasis.opendocument.spreadsheet';
const NS = 'http://schemas.openxmlformats.org/spreadsheetml/2006/main';
const RNS = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships';

function xlsxBytes(): Uint8Array {
	return buildZip([
		{ name: '[Content_Types].xml', data: '<Types/>' },
		{
			name: 'xl/workbook.xml',
			data:
				`<workbook xmlns="${NS}" xmlns:r="${RNS}"><sheets>` +
				'<sheet name="First" sheetId="1" r:id="rId1"/><sheet name="Second" sheetId="2" state="hidden" r:id="rId2"/>' +
				'<sheet name="Secret" sheetId="3" state="veryHidden" r:id="rId3"/></sheets></workbook>'
		},
		{
			name: 'xl/_rels/workbook.xml.rels',
			data:
				'<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">' +
				[1, 2, 3]
					.map((i) => `<Relationship Id="rId${i}" Type="${RNS}/worksheet" Target="worksheets/sheet${i}.xml"/>`)
					.join('') +
				'</Relationships>'
		},
		{ name: 'xl/worksheets/sheet1.xml', data: `<worksheet xmlns="${NS}"><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>one</t></is></c></row></sheetData></worksheet>` },
		{ name: 'xl/worksheets/sheet2.xml', data: `<worksheet xmlns="${NS}"><sheetData><row r="1"><c r="A1"><f>1+1</f><v>2</v></c></row></sheetData></worksheet>` },
		{ name: 'xl/worksheets/sheet3.xml', data: `<worksheet xmlns="${NS}"><sheetData/></worksheet>` }
	]);
}

function odsBytes(): Uint8Array {
	const ns =
		'xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"';
	const cell = (t: string) => `<table:table-cell office:value-type="string"><text:p>${t}</text:p></table:table-cell>`;
	return buildZip([
		{ name: 'mimetype', data: ODS, method: 0 },
		{
			name: 'content.xml',
			data:
				`<office:document-content ${ns}><office:body><office:spreadsheet>` +
				`<table:table table:name="Alpha"><table:table-row>${cell('a1')}</table:table-row></table:table>` +
				`<table:table table:name="Beta"><table:table-row>${cell('b1')}</table:table-row></table:table>` +
				'</office:spreadsheet></office:body></office:document-content>'
		}
	]);
}

beforeEach(() => {
	vi.mocked(zip.inflateEntry).mockClear();
	vi.mocked(zip.createInflateBudget).mockClear();
});

async function rejection(p: Promise<unknown>): Promise<unknown> {
	try {
		await p;
	} catch (e) {
		return e;
	}
	throw new Error('expected a rejection');
}

describe('openWorkbook', () => {
	it('opens an XLSX by its MIME: lists the sheets, counts the omitted, reads a sheet', async () => {
		const wb = await openWorkbook(xlsxBytes(), XLSX);
		expect(wb.sheets).toEqual([
			{ name: 'First', hidden: false },
			{ name: 'Second', hidden: true }
		]);
		expect(wb.omittedVeryHidden).toBe(1);
		expect(wb.omittedNonWorksheet).toBe(0);
		expect((await wb.readSheet(0)).rows).toEqual([['one']]);
		const second = await wb.readSheet(1);
		expect(second.rows).toEqual([['2']]);
		expect(second.hasFormulas).toBe(true);
	});

	it('opens an ODS by its MIME, parameters and case ignored', async () => {
		const wb = await openWorkbook(odsBytes(), ' Application/VND.oasis.opendocument.spreadsheet ; charset=binary');
		expect(wb.sheets.map((s) => s.name)).toEqual(['Alpha', 'Beta']);
		expect((await wb.readSheet(1)).rows).toEqual([['b1']]);
	});

	it('gives each open exactly one inflate budget, shared by every entry it reads', async () => {
		const wb = await openWorkbook(xlsxBytes(), XLSX);
		await wb.readSheet(0);
		await wb.readSheet(1);
		expect(zip.createInflateBudget).toHaveBeenCalledTimes(1);
		const budgets = new Set(vi.mocked(zip.inflateEntry).mock.calls.map((c) => c[2]));
		expect(budgets.size).toBe(1);
		await openWorkbook(xlsxBytes(), XLSX);
		expect(zip.createInflateBudget).toHaveBeenCalledTimes(2);
	});

	it('caches each sheet: a revisit inflates nothing and returns the same preview', async () => {
		const wb = await openWorkbook(xlsxBytes(), XLSX);
		const first = await wb.readSheet(0);
		await wb.readSheet(1);
		const inflates = vi.mocked(zip.inflateEntry).mock.calls.length;
		expect(await wb.readSheet(0)).toBe(first);
		await wb.readSheet(1);
		expect(vi.mocked(zip.inflateEntry).mock.calls.length).toBe(inflates);
	});

	it('caches a failed read too: the same rejection, no second attempt', async () => {
		const wb = await openWorkbook(xlsxBytes(), XLSX);
		const a = await rejection(wb.readSheet(5));
		const b = await rejection(wb.readSheet(5));
		expect(a).toBeInstanceOf(SheetUnreadable);
		expect(b).toBe(a);
	});

	it.each([
		['the other format', ODS, 'xlsx'],
		['the other format', XLSX, 'ods']
	])('trusts the MIME, not the bytes: %s (%s on %s bytes) does not open', async (_l, mime, bytes) => {
		const e = await rejection(openWorkbook(bytes === 'xlsx' ? xlsxBytes() : odsBytes(), mime));
		expect(e instanceof zip.ZipRefused || e instanceof SheetUnreadable).toBe(true);
	});

	it.each([
		'application/vnd.ms-excel',
		'application/vnd.ms-excel.sheet.macroEnabled.12',
		'application/zip',
		'application/octet-stream',
		'application/pdf',
		'',
		null
	])('refuses %s without reading the archive', async (mime) => {
		const e = await rejection(openWorkbook(xlsxBytes(), mime));
		expect(e).toBeInstanceOf(SheetUnreadable);
		expect((e as SheetUnreadable).reason).toBe('unsupported-type');
		expect(zip.inflateEntry).not.toHaveBeenCalled();
	});

	it('refuses an encrypted (CFB) workbook as a zip refusal', async () => {
		const e = await rejection(openWorkbook(cfbBytes(), XLSX));
		expect(e).toBeInstanceOf(zip.ZipRefused);
		expect((e as zip.ZipRefused).reason).toBe('encrypted');
	});
});
