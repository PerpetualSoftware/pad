/**
 * The ODS reader for the spreadsheet preview (TASK-4076). It reads one part,
 * `content.xml`, once, through the bounded zip layer (./zip.ts) and the
 * incremental scanner (./xmlScan.ts), and builds every sheet's preview in that
 * single pass. `mimetype`, `styles.xml`, `meta.xml` and the manifest are never
 * read: a missing `mimetype` does not refuse the file.
 *
 *  - Sheets are the `table:table` elements of `office:spreadsheet`, in
 *    document order, by `table:name`. A table nested inside a cell (or any
 *    other non-row content) is not a sheet and its text is not cell text.
 *  - A sheet is hidden when its `table:style-name` names an automatic
 *    `style:style` of family `table` whose `style:table-properties` carries
 *    `table:display="false"`. ODS has no very hidden sheets and no
 *    chartsheets: both omitted counts are 0.
 *  - Rows (`table:table-row`, also inside row groups and header rows) and
 *    cells honour `table:number-rows-repeated` and
 *    `table:number-columns-repeated` ARITHMETICALLY: a repeated value is one
 *    {@link GridBuilder.setBlock} call and a repeated empty run only moves
 *    the cursor, so the 1,048,576-row and 16,384-column runs Calc writes for
 *    formatted blank space cost O(1).
 *  - A cell's text is its `text:p` / `text:h` children joined with a newline,
 *    with `text:s` (`text:c` spaces), `text:tab` and `text:line-break`
 *    expanded and spans and links read through. Calc writes the formatted
 *    display value there, so number formats need no handling here.
 *    A date cell shows its `office:date-value` exactly as written (ISO
 *    8601; date-only values are already YYYY-MM-DD). A cell with no
 *    paragraph falls back to its `office:value`, `office:boolean-value` or
 *    `office:string-value`.
 *  - NEVER READ: `table:formula` (no code looks it up), `office:annotation`
 *    and `text:note` (comment and note text is not cell text), drawing frames.
 *    `table:covered-table-cell` (the cells under a merge) is an empty
 *    position whatever it contains.
 *
 * FAILURE: a DOCTYPE refuses the document (`doctype`). A parse error before
 * the first sheet starts refuses it as `malformed`. A parse error after that
 * keeps every sheet listed so far and marks the last one with an error row
 * after its complete rows; content after the error is unknown. Content
 * placed past the sheet limits is a parse error. `ZipRefused` (`not-found`
 * when there is no content.xml) and `OverBudget` pass through.
 */
import { inflateEntry, type InflateBudget, type ZipDirectory } from './zip';
import { XmlParseError, XmlScanner, attrLocal, type XmlAttrs, type XmlHandler } from './xmlScan';
import {
	CellText,
	GridBuilder,
	MAX_SHEET_COLUMNS,
	MAX_SHEET_ROWS,
	SheetUnreadable,
	type SheetBook,
	type SheetPreview
} from './grid';
import { CELL_CAP, COL_CAP } from '../csv';

export const ODS_CONTENT_PART = 'content.xml';

/** Elements that hold rows directly or through each other. */
const ROW_CONTAINERS = new Set(['table-row-group', 'table-header-rows', 'table-rows']);
/** Inside a paragraph: text under these is not cell text. */
const SKIPPED_IN_PARAGRAPH = new Set(['annotation', 'note', 'frame']);

/**
 * What an open element means to the reader. Text is collected only when the
 * innermost element is a `para` or an `inline` under one.
 */
type Role = 'spreadsheet' | 'table' | 'container' | 'row' | 'cell' | 'para' | 'inline' | 'style' | 'other';

interface TableRecord {
	name: string;
	styleName: string;
	grid: GridBuilder;
}

interface Run {
	column: number;
	count: number;
	text: string;
}

function malformed(): never {
	throw new XmlParseError('malformed');
}

/** A repeat count: absent is 1; anything but 1..9999999 is malformed. */
function repeatOf(attrs: XmlAttrs, local: string): number {
	const v = attrLocal(attrs, local);
	if (v === undefined) return 1;
	if (!/^[0-9]{1,7}$/.test(v)) malformed();
	const n = Number(v);
	if (n < 1) malformed();
	return n;
}

/**
 * Open an ODS archive: inflate content.xml once, list its sheets and build
 * every sheet's preview. Rejects with SheetUnreadable, ZipRefused or
 * OverBudget; `readSheet` rejects only for an index that is not listed.
 */
export async function openOds(dir: ZipDirectory, budget: InflateBudget): Promise<SheetBook> {
	const hiddenStyles = new Set<string>();
	const tables: TableRecord[] = [];
	const roles: Role[] = [];

	let styleName: string | null = null;
	let grid: GridBuilder | null = null;
	let row = 0;
	let rowsRepeated = 1;
	let column = 0;
	/** The current row's values starting inside COL_CAP, in column order. */
	let runs: Run[] = [];
	/** The current row's rightmost value starting past COL_CAP: counted, not kept. */
	let farRun: Run | null = null;

	const text = new CellText();
	let cell: {
		covered: boolean;
		columns: number;
		paragraphs: number;
		dateValue: string | undefined;
		fallback: string | undefined;
		hasFormula: boolean;
		stringResult: boolean;
	} | null = null;

	function roleFor(name: string, attrs: XmlAttrs, parent: Role | undefined): Role {
		switch (parent) {
			case 'spreadsheet':
				if (name === 'table') {
					grid = new GridBuilder();
					row = 0;
					tables.push({ name: attrLocal(attrs, 'name') ?? '', styleName: attrLocal(attrs, 'style-name') ?? '', grid });
					return 'table';
				}
				return 'other';
			case 'table':
			case 'container':
				if (ROW_CONTAINERS.has(name)) return 'container';
				if (name === 'table-row') {
					rowsRepeated = repeatOf(attrs, 'number-rows-repeated');
					column = 0;
					runs = [];
					farRun = null;
					return 'row';
				}
				return 'other';
			case 'row':
				if (name === 'table-cell' || name === 'covered-table-cell') {
					const valueType = attrLocal(attrs, 'value-type');
					// Seen, never read: the flag is all the preview learns from a formula.
					const hasFormula = attrLocal(attrs, 'formula') !== undefined;
					if (hasFormula) grid!.hasFormulas = true;
					cell = {
						covered: name === 'covered-table-cell',
						hasFormula,
						stringResult: valueType === 'string',
						columns: repeatOf(attrs, 'number-columns-repeated'),
						paragraphs: 0,
						dateValue: valueType === 'date' ? attrLocal(attrs, 'date-value') : undefined,
						fallback:
							attrLocal(attrs, 'value') ?? attrLocal(attrs, 'boolean-value') ?? attrLocal(attrs, 'string-value')
					};
					text.reset();
					return 'cell';
				}
				return 'other';
			case 'cell':
				if ((name === 'p' || name === 'h') && cell && !cell.covered) {
					if (cell.paragraphs++ > 0) text.append('\n');
					return 'para';
				}
				return 'other';
			case 'para':
			case 'inline':
				if (SKIPPED_IN_PARAGRAPH.has(name)) return 'other';
				if (name === 's') {
					const c = attrLocal(attrs, 'c');
					const n = c !== undefined && /^[0-9]{1,7}$/.test(c) ? Number(c) : 1;
					text.append(' '.repeat(Math.min(n, CELL_CAP + 1)));
				} else if (name === 'tab') text.append('\t');
				else if (name === 'line-break') text.append('\n');
				return 'inline';
			case 'style':
				if (name === 'table-properties' && styleName !== null && attrLocal(attrs, 'display') === 'false') {
					hiddenStyles.add(styleName);
				}
				return 'other';
		}
		if (name === 'spreadsheet' && grid === null && !roles.includes('spreadsheet')) return 'spreadsheet';
		if (name === 'style' && attrLocal(attrs, 'family') === 'table') {
			styleName = attrLocal(attrs, 'name') ?? null;
			return 'style';
		}
		return 'other';
	}

	function finishCell(c: NonNullable<typeof cell>): void {
		let value = '';
		if (!c.covered) {
			if (c.dateValue) value = c.dateValue;
			else if (c.paragraphs > 0) value = text.value();
			if (value === '' && c.fallback !== undefined) value = c.fallback;
		}
		// An empty string-typed result is a saved value (a formula that returned "").
		if (c.hasFormula && !c.covered && !c.stringResult && value === '') grid!.formulasWithoutValue = true;
		if (value !== '') {
			if (row + rowsRepeated > MAX_SHEET_ROWS || column + c.columns > MAX_SHEET_COLUMNS) malformed();
			const run = { column, count: c.columns, text: value };
			if (column < COL_CAP) runs.push(run);
			else farRun = run;
		}
		column += c.columns;
	}

	function finishRow(): void {
		for (const r of runs) grid!.setBlock(row, rowsRepeated, r.column, r.count, r.text);
		if (farRun) grid!.setBlock(row, rowsRepeated, farRun.column, farRun.count, farRun.text);
		runs = [];
		farRun = null;
		row += rowsRepeated;
	}

	const handler: XmlHandler = {
		open(name, attrs) {
			roles.push(roleFor(name, attrs, roles[roles.length - 1]));
		},
		text(t, truncated) {
			const top = roles[roles.length - 1];
			if (top === 'para' || top === 'inline') text.append(t, truncated);
		},
		close() {
			switch (roles.pop()) {
				case 'cell':
					finishCell(cell!);
					cell = null;
					break;
				case 'row':
					finishRow();
					break;
				case 'table':
					grid = null;
					break;
				case 'style':
					styleName = null;
					break;
			}
		}
	};

	const scanner = new XmlScanner(handler);
	try {
		for await (const chunk of inflateEntry(dir, ODS_CONTENT_PART, budget)) scanner.feed(chunk);
		scanner.end();
	} catch (e) {
		if (!(e instanceof XmlParseError)) throw e;
		if (e.kind === 'doctype') throw new SheetUnreadable('doctype', ODS_CONTENT_PART);
		if (tables.length === 0) throw new SheetUnreadable('malformed', `${ODS_CONTENT_PART}: ${e.kind}`);
		tables[tables.length - 1].grid.fail();
	}

	return {
		sheets: tables.map((t) => ({ name: t.name, hidden: hiddenStyles.has(t.styleName) })),
		omittedVeryHidden: 0,
		omittedNonWorksheet: 0,
		async readSheet(index: number): Promise<SheetPreview> {
			const t = Number.isInteger(index) ? tables[index] : undefined;
			if (!t) throw new SheetUnreadable('no-such-sheet', String(index));
			return t.grid.build();
		}
	};
}
