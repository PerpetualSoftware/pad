/**
 * The grid builder shared by the XLSX and ODS readers (TASK-4076). Readers
 * place cells by zero-based (row, column); the builder keeps only what the
 * table can show and counts the rest arithmetically, so a lone cell at
 * A1048576 costs one comparison, not a million rows.
 *
 * SHAPE (app-seat call, positional): the row total is the index of the last
 * non-empty row plus one and the column total likewise for columns. Interior
 * empty rows and columns are kept as blank cells; trailing ones are trimmed.
 * Every retained row is padded to the retained width. An empty string is not
 * a cell: a styled but empty `<c/>` neither extends the totals nor shows.
 *
 * CAPS come from ../csv.ts, the same as the CSV preview: ROW_CAP rows
 * (including the first, which the table uses as its header), COL_CAP columns,
 * CELL_CAP code points per cell (surrogate-safe, with a trailing `…`).
 */
import { CELL_CAP, COL_CAP, ROW_CAP, type DelimitedPreview } from '../csv';

/** Largest sheet either format allows; a reference past it is malformed. */
export const MAX_SHEET_ROWS = 1_048_576;
export const MAX_SHEET_COLUMNS = 16_384;

export interface SheetPreview extends DelimitedPreview {
	/** Some numeric cell has a number format the preview does not apply; it shows the stored value. */
	customFormats: boolean;
	/**
	 * Some cell carries a formula (XLSX `<f>`, ODS `table:formula`). The formula
	 * itself is never read; the cell shows its last saved value, and the preview
	 * says so.
	 */
	hasFormulas: boolean;
	/** Some formula cell has no saved value and shows empty. */
	formulasWithoutValue: boolean;
}

export interface SheetEntry {
	name: string;
	hidden: boolean;
}

/** One opened workbook: the sheets a picker lists and a reader for each. */
export interface SheetBook {
	/** In workbook order, very hidden sheets and non-worksheets omitted. */
	sheets: SheetEntry[];
	/** Sheets the workbook marks very hidden (XLSX `state="veryHidden"`), whatever their type. */
	omittedVeryHidden: number;
	/** Visible or hidden sheets that are not worksheets (XLSX chartsheets, dialog and macro sheets). ODS: always 0. */
	omittedNonWorksheet: number;
	/**
	 * Read the sheet at `index` in {@link sheets}. Resolves a preview, which
	 * may carry `error` when the part is damaged part-way. Rejects with
	 * {@link SheetUnreadable}, ./zip.ts `ZipRefused` or `OverBudget`.
	 */
	readSheet(index: number): Promise<SheetPreview>;
}

export type SheetUnreadableReason =
	| 'doctype'
	| 'malformed'
	| 'no-such-sheet'
	| 'no-relationship'
	| 'bad-target'
	| 'external-target'
	| 'missing-part'
	| 'not-a-worksheet'
	| 'unsupported-type';

/** A workbook part (or one sheet) cannot be read; the preview says so and offers Download. */
export class SheetUnreadable extends Error {
	readonly reason: SheetUnreadableReason;
	constructor(reason: SheetUnreadableReason, detail?: string) {
		super(detail ? `sheet unreadable: ${reason} (${detail})` : `sheet unreadable: ${reason}`);
		this.name = 'SheetUnreadable';
		this.reason = reason;
	}
}

/**
 * The first CELL_CAP code points of `text`, plus `…` when there were more or
 * when `overflow` says the source was already cut. Idempotent:
 * capCell(capCell(x)) === capCell(x).
 */
export function capCell(text: string, overflow = false): string {
	let points = 0;
	for (let i = 0; i < text.length; i++) {
		if (points === CELL_CAP) return text.slice(0, i) + '…';
		const unit = text.charCodeAt(i);
		if (unit >= 0xd800 && unit <= 0xdbff && i + 1 < text.length) {
			const low = text.charCodeAt(i + 1);
			if (low >= 0xdc00 && low <= 0xdfff) i++;
		}
		points++;
	}
	return overflow ? text + '…' : text;
}

/** Enough UTF-16 code units to hold CELL_CAP + 1 code points: past it, capCell always cuts. */
const CELL_TEXT_LIMIT = 2 * (CELL_CAP + 1);

/**
 * Accumulates one cell's text from several runs (rich text, `text:s`) while
 * retaining no more than the display needs.
 */
export class CellText {
	private s = '';
	private over = false;

	append(text: string, truncated = false): void {
		if (truncated) this.over = true;
		if (!text) return;
		const room = CELL_TEXT_LIMIT - this.s.length;
		if (room <= 0) {
			this.over = true;
			return;
		}
		if (text.length > room) {
			this.over = true;
			this.s += text.slice(0, room);
		} else this.s += text;
	}

	get isEmpty(): boolean {
		return this.s.length === 0 && !this.over;
	}

	/** The capped text. */
	value(): string {
		return capCell(this.s, this.over);
	}

	reset(): void {
		this.s = '';
		this.over = false;
	}
}

/** A rectangle of one repeated value, clipped to the retained window. */
interface Block {
	row: number;
	rows: number;
	column: number;
	columns: number;
	text: string;
}

/**
 * Two ways to place cells; a reader uses one of them:
 *  - {@link setCell} (XLSX): one cell, stored in a sparse row array.
 *  - {@link setBlock} (ODS): one value repeated over a rectangle
 *    (`number-rows-repeated` x `number-columns-repeated`), counted
 *    arithmetically. Only the part inside ROW_CAP x COL_CAP is kept, as one
 *    clipped record, and expanded only by {@link build}. Retained memory is
 *    therefore one record per placing call, never rows x columns, which
 *    matters for ODS: every sheet of the document is built in one pass and
 *    kept until read.
 * A repeated run of EMPTY rows or cells needs no call at all: the reader
 * advances its own cursor, and the totals only move when a later value lands.
 */
export class GridBuilder {
	/** Retained rows only (index < ROW_CAP), each holding columns < COL_CAP. */
	private readonly rows: (string[] | undefined)[] = [];
	/** Retained {@link setBlock} placements, in call order, applied after `rows`. */
	private readonly blocks: Block[] = [];
	private lastRow = -1;
	private lastColumn = -1;
	private error: { row: number } | null = null;
	customFormats = false;
	hasFormulas = false;
	formulasWithoutValue = false;

	/** Place a cell. Empty text is not a cell. Rows and columns are zero-based. */
	setCell(row: number, column: number, text: string): void {
		if (text === '') return;
		if (row > this.lastRow) this.lastRow = row;
		if (column > this.lastColumn) this.lastColumn = column;
		if (row < ROW_CAP && column < COL_CAP) (this.rows[row] ??= [])[column] = capCell(text);
	}

	/**
	 * Place `text` in every cell of `rowCount` rows from `row` and
	 * `columnCount` columns from `column` (zero-based), in O(1) work and
	 * memory whatever the counts. Empty text, or a count below one, places
	 * nothing.
	 */
	setBlock(row: number, rowCount: number, column: number, columnCount: number, text: string): void {
		if (text === '' || rowCount < 1 || columnCount < 1) return;
		const endRow = row + rowCount - 1;
		const endColumn = column + columnCount - 1;
		if (endRow > this.lastRow) this.lastRow = endRow;
		if (endColumn > this.lastColumn) this.lastColumn = endColumn;
		if (row < ROW_CAP && column < COL_CAP) {
			this.blocks.push({
				row,
				rows: Math.min(rowCount, ROW_CAP - row),
				column,
				columns: Math.min(columnCount, COL_CAP - column),
				text: capCell(text)
			});
		}
	}

	/** The part could not be read past this point: keep what was placed and say where it stopped. */
	fail(): void {
		this.error = { row: this.lastRow + 1 };
	}

	build(): SheetPreview {
		const totalRows = this.lastRow + 1;
		const totalColumns = this.lastColumn + 1;
		const width = Math.min(totalColumns, COL_CAP);
		const rows: string[][] = [];
		for (let r = 0; r < Math.min(totalRows, ROW_CAP); r++) {
			const source = this.rows[r];
			rows.push(Array.from({ length: width }, (_, c) => source?.[c] ?? ''));
		}
		for (const b of this.blocks) {
			const rowEnd = Math.min(b.row + b.rows, rows.length);
			const columnEnd = Math.min(b.column + b.columns, width);
			for (let r = b.row; r < rowEnd; r++) rows[r].fill(b.text, b.column, columnEnd);
		}
		return { rows, totalRows, totalColumns, error: this.error, customFormats: this.customFormats, hasFormulas: this.hasFormulas, formulasWithoutValue: this.formulasWithoutValue };
	}
}
