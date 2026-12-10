/**
 * The spreadsheet preview's one entry point (TASK-4076): bytes and a MIME in,
 * a {@link SheetBook} out.
 *
 * THE MIME CHOOSES THE READER, never the bytes: `display.ts`
 * `sheetPreviewFormat` answers XLSX or ODS for exactly the two claimed types and
 * null for everything else, which is refused before the archive is touched.
 * XLSX bytes under the ODS type (or the reverse) do not open: each reader
 * requires its own parts.
 *
 * ONE INFLATE BUDGET PER OPEN, shared by every entry the open and its sheet
 * reads inflate, so the total cap bounds the whole preview of one file, not
 * each part of it.
 *
 * EACH SHEET IS READ AT MOST ONCE. The first `readSheet(i)` keeps its promise,
 * resolved or rejected, and every later call returns it: switching back to a
 * sheet inflates nothing and charges nothing. A rejection is kept too, since a
 * retry would only spend the same budget to reach the same answer.
 */
import { sheetPreviewFormat } from '../display';
import { createInflateBudget, readZipDirectory } from './zip';
import { SheetUnreadable, type SheetBook, type SheetPreview } from './grid';
import { openXlsx } from './xlsx';
import { openOds } from './ods';

/**
 * Open a workbook for preview. Rejects with SheetUnreadable (`unsupported-type`
 * for a MIME the preview does not claim, or a reader's own reason), ./zip.ts
 * `ZipRefused` or `OverBudget`, or ./xmlScan.ts `XmlParseError`.
 */
export async function openWorkbook(bytes: Uint8Array, mime: string | null | undefined): Promise<SheetBook> {
	const format = sheetPreviewFormat(mime);
	if (!format) throw new SheetUnreadable('unsupported-type', String(mime));
	const dir = readZipDirectory(bytes);
	const budget = createInflateBudget();
	const book = format === 'ods' ? await openOds(dir, budget) : await openXlsx(dir, budget);
	const cache = new Map<number, Promise<SheetPreview>>();
	return {
		sheets: book.sheets,
		omittedVeryHidden: book.omittedVeryHidden,
		omittedNonWorksheet: book.omittedNonWorksheet,
		readSheet(index: number): Promise<SheetPreview> {
			let read = cache.get(index);
			if (!read) {
				read = book.readSheet(index);
				cache.set(index, read);
			}
			return read;
		}
	};
}
