import { describe, expect, it } from 'vitest';
import { readFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { openWorkbook } from './workbook';
import { readZipDirectory } from './zip';

// A workbook written by an independent writer. The other suites build their
// archives in-test or with web/e2e/fixtures/sheets/generate.mjs, so they agree
// with the reader by construction; openpyxl's bytes do not. The fixture is
// written by generate_openpyxl.py (see ORIGIN.md beside it).

const XLSX = 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet';
const FIXTURE = resolve(dirname(fileURLToPath(import.meta.url)), '../../../../e2e/fixtures/sheets/openpyxl.xlsx');

const bytes = () => new Uint8Array(readFileSync(FIXTURE));

describe('openWorkbook on an openpyxl-written workbook', () => {
	it('is an openpyxl archive: inline strings, no shared-string table, a chart sheet', async () => {
		const dir = readZipDirectory(bytes());
		const names = dir.entries.map((e) => e.name);
		// openpyxl 3.1 writes strings inline (t="inlineStr"), so there is no sharedStrings part.
		expect(names).not.toContain('xl/sharedStrings.xml');
		expect(names).toContain('xl/chartsheets/sheet1.xml');
		expect(names).toContain('xl/charts/chart1.xml');
		expect(new Set(names).size).toBe(names.length);
	});

	it('lists the visible and hidden worksheets and counts the very hidden and chart sheets it omits', async () => {
		const book = await openWorkbook(bytes(), XLSX);
		expect(book.sheets).toEqual([
			{ name: 'Ledger', hidden: false },
			{ name: 'Archive', hidden: true }
		]);
		expect(book.omittedVeryHidden).toBe(1);
		expect(book.omittedNonWorksheet).toBe(1);
	});

	it('reads Ledger: header, a full data row, the known cell, and the merged range', async () => {
		const book = await openWorkbook(bytes(), XLSX);
		const ledger = await book.readSheet(0);
		expect(ledger.error).toBeNull();
		expect(ledger.totalRows).toBe(14);
		expect(ledger.totalColumns).toBe(7);
		expect(ledger.rows[0]).toEqual(['Item', 'Qty', 'Price', 'Total', 'Shipped', 'Note', 'Due']);
		// Total is a formula openpyxl wrote with no cached value: the reader shows an empty cell.
		// Shipped has a custom date format (id 165), which the preview does not apply: the stored serial.
		// Due has the built-in format id 14, which the preview formats as an ISO date.
		expect(ledger.rows[1]).toEqual(['Anvil', '3', '1.25', '', '45352', 'Line 1', '2024-04-01']);
		expect(ledger.rows[10]).toEqual(['Joist', '12', '12.5', '', '45361', 'Line 10', '2024-04-10']);
		expect(ledger.rows.flat()).toContain('Known openpyxl cell');
		expect(ledger.rows[5][5]).toBe('Known openpyxl cell');
		// Rows 12 and 13 are absent from the file: empty rows. Row 14 is the merged range A14:D14,
		// whose top-left cell has the text; the other three cells of the range are empty.
		expect(ledger.rows[11]).toEqual(['', '', '', '', '', '', '']);
		expect(ledger.rows[12]).toEqual(['', '', '', '', '', '', '']);
		expect(ledger.rows[13]).toEqual(['Merged openpyxl note', '', '', '', '', '', '']);
	});

	it('flags the formulas and the custom number format on Ledger, and neither on Archive', async () => {
		const book = await openWorkbook(bytes(), XLSX);
		const ledger = await book.readSheet(0);
		expect(ledger.hasFormulas).toBe(true);
		expect(ledger.customFormats).toBe(true);
		expect(ledger.formulasWithoutValue).toBe(true);
		const archive = await book.readSheet(1);
		expect(archive.hasFormulas).toBe(false);
		expect(archive.formulasWithoutValue).toBe(false);
		expect(archive.customFormats).toBe(false);
	});

	it('reads the hidden sheet', async () => {
		const book = await openWorkbook(bytes(), XLSX);
		const archive = await book.readSheet(1);
		expect(archive.error).toBeNull();
		expect(archive.rows).toEqual([['Hidden openpyxl cell']]);
		expect(archive.totalRows).toBe(1);
		expect(archive.totalColumns).toBe(1);
	});
});
