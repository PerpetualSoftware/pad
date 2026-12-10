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
}

export interface SheetEntry {
	name: string;
	hidden: boolean;
}

/** One opened workbook: the sheets a picker lists and a reader for each. */
export interface SheetBook {
	/** In workbook order, very hidden sheets omitted. */
	sheets: SheetEntry[];
	omittedVeryHidden: number;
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
	| 'not-a-worksheet';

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

export class GridBuilder {
	/** Retained rows only (index < ROW_CAP), each holding columns < COL_CAP. */
	private readonly rows: (string[] | undefined)[] = [];
	private lastRow = -1;
	private lastColumn = -1;
	private error: { row: number } | null = null;
	customFormats = false;

	/** Place a cell. Empty text is not a cell. Rows and columns are zero-based. */
	setCell(row: number, column: number, text: string): void {
		if (text === '') return;
		if (row > this.lastRow) this.lastRow = row;
		if (column > this.lastColumn) this.lastColumn = column;
		if (row < ROW_CAP && column < COL_CAP) (this.rows[row] ??= [])[column] = capCell(text);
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
		return { rows, totalRows, totalColumns, error: this.error, customFormats: this.customFormats };
	}
}
