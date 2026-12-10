/**
 * The XLSX reader for the spreadsheet preview (TASK-4076). It reads cached
 * cell values only, through the bounded zip layer (./zip.ts) and the
 * incremental scanner (./xmlScan.ts):
 *
 *  - `xl/workbook.xml`: sheet names, `state` (hidden / veryHidden), `r:id`,
 *    and `workbookPr date1904`;
 *  - `xl/_rels/workbook.xml.rels`: each sheet's part. A relative Target
 *    resolves against `xl/`, an absolute one against the archive root. A
 *    sheet whose relationship is not a worksheet (a chartsheet, dialog or
 *    macro sheet) is omitted from the list and counted, as very hidden sheets
 *    are. A target that climbs out of the archive, is external or names no
 *    entry is an error for THAT sheet only;
 *  - styles (`cellXfs` numFmtId per style index, nothing else) and shared
 *    strings, both read once per workbook on the first sheet read and kept.
 *    Each shared string is cut to CELL_CAP code points; phonetic `<rPh>` runs
 *    are excluded;
 *  - one worksheet's `sheetData` per read: `<c r t s>` with `<v>`, `<is><t>`
 *    or rich `<r><t>`; every `t` type (s, str, inlineStr, b, e, n, d).
 *
 * NEVER READ: `<f>` (formula text; no handler collects inside it) and
 * `vbaProject.bin` (never looked up). Built-in date ids render as dates
 * (./dates.ts), even when `<numFmts>` redefines them; any other non-General
 * format shows the stored value and sets `customFormats`.
 *
 * FAILURE: a DOCTYPE anywhere, or any parse error in workbook.xml, the rels,
 * styles or shared strings, rejects with {@link SheetUnreadable}. A parse
 * error inside a worksheet keeps the cells placed so far and sets the
 * preview's `error` row. `ZipRefused` and `OverBudget` pass through.
 */
import { hasEntry, inflateEntry, type InflateBudget, type ZipDirectory } from './zip';
import { XmlParseError, XmlScanner, attrLocal, type XmlHandler } from './xmlScan';
import { formatBuiltinDate, isBuiltinDateFormat } from './dates';
import {
	CellText,
	GridBuilder,
	MAX_SHEET_COLUMNS,
	MAX_SHEET_ROWS,
	SheetUnreadable,
	type SheetBook,
	type SheetPreview
} from './grid';

export const XLSX_WORKBOOK_PART = 'xl/workbook.xml';
export const XLSX_WORKBOOK_RELS_PART = 'xl/_rels/workbook.xml.rels';
const DEFAULT_STYLES_PART = 'xl/styles.xml';
const DEFAULT_SHARED_STRINGS_PART = 'xl/sharedStrings.xml';

/** General (0) and Text (49) show the stored value as Excel does. */
const PLAIN_FORMAT_IDS = new Set([0, 49]);

interface Relationship {
	type: string;
	target: string;
	external: boolean;
}

interface SheetRecord {
	name: string;
	state: 'visible' | 'hidden' | 'veryHidden';
	rid: string | undefined;
}

interface Shared {
	strings: string[];
	/** numFmtId by cellXfs index. */
	numFmtIds: number[];
}

/** Feed one part through the scanner. A DOCTYPE becomes SheetUnreadable; other parse errors propagate. */
async function scanPart(dir: ZipDirectory, part: string, budget: InflateBudget, handler: XmlHandler): Promise<void> {
	const scanner = new XmlScanner(handler);
	try {
		for await (const chunk of inflateEntry(dir, part, budget)) scanner.feed(chunk);
		scanner.end();
	} catch (e) {
		if (e instanceof XmlParseError && e.kind === 'doctype') throw new SheetUnreadable('doctype', part);
		throw e;
	}
}

/** As {@link scanPart}, for a part that must parse completely. */
async function scanWholePart(dir: ZipDirectory, part: string, budget: InflateBudget, handler: XmlHandler): Promise<void> {
	try {
		await scanPart(dir, part, budget, handler);
	} catch (e) {
		if (e instanceof XmlParseError) throw new SheetUnreadable('malformed', `${part}: ${e.kind}`);
		throw e;
	}
}

/**
 * A rels Target as an archive path, or null when it climbs above the root.
 * Relative targets resolve against `xl/` (the workbook part's folder).
 */
export function resolveXlsxTarget(target: string): string | null {
	const path = target.startsWith('/') ? target.slice(1) : `xl/${target}`;
	const out: string[] = [];
	for (const segment of path.split('/')) {
		if (segment === '' || segment === '.') continue;
		if (segment === '..') {
			if (out.length === 0) return null;
			out.pop();
		} else out.push(segment);
	}
	return out.length > 0 ? out.join('/') : null;
}

function relType(type: string, kind: string): boolean {
	return type.endsWith(`/${kind}`);
}

const CELL_REF_RE = /^([A-Za-z]{1,3})([0-9]{1,7})$/;

/** Zero-based [row, column] of an A1 reference inside the sheet limits, else null. */
function parseCellRef(ref: string): [number, number] | null {
	const m = CELL_REF_RE.exec(ref);
	if (!m) return null;
	let column = 0;
	for (const ch of m[1].toUpperCase()) column = column * 26 + (ch.charCodeAt(0) - 64);
	const row = Number(m[2]);
	if (row < 1 || row > MAX_SHEET_ROWS || column > MAX_SHEET_COLUMNS) return null;
	return [row - 1, column - 1];
}

function malformed(): never {
	throw new XmlParseError('malformed');
}

async function readRelationships(dir: ZipDirectory, budget: InflateBudget): Promise<Map<string, Relationship>> {
	const rels = new Map<string, Relationship>();
	await scanWholePart(dir, XLSX_WORKBOOK_RELS_PART, budget, {
		open(name, attrs) {
			if (name !== 'Relationship') return;
			const id = attrLocal(attrs, 'Id');
			const target = attrLocal(attrs, 'Target');
			if (id === undefined || target === undefined || rels.has(id)) return;
			rels.set(id, {
				type: attrLocal(attrs, 'Type') ?? '',
				target,
				external: (attrLocal(attrs, 'TargetMode') ?? '').toLowerCase() === 'external'
			});
		}
	});
	return rels;
}

/** The part a workbook-level relationship of `kind` names, else the conventional path. */
function partFor(rels: Map<string, Relationship>, kind: string, fallback: string): string {
	for (const rel of rels.values()) {
		if (rel.external || !relType(rel.type, kind)) continue;
		const path = resolveXlsxTarget(rel.target);
		if (path) return path;
	}
	return fallback;
}

async function readStyles(dir: ZipDirectory, part: string, budget: InflateBudget): Promise<number[]> {
	const ids: number[] = [];
	if (!hasEntry(dir, part)) return ids;
	let inCellXfs = false;
	let depth = 0;
	await scanWholePart(dir, part, budget, {
		open(name, attrs) {
			if (inCellXfs) {
				depth++;
				// Direct <xf> children of <cellXfs> only (not cellStyleXfs, not nested).
				if (depth === 1 && name === 'xf') {
					const id = Number(attrLocal(attrs, 'numFmtId') ?? '0');
					ids.push(Number.isInteger(id) && id >= 0 ? id : 0);
				}
			} else if (name === 'cellXfs') {
				inCellXfs = true;
				depth = 0;
			}
		},
		close(name) {
			if (!inCellXfs) return;
			if (depth === 0 && name === 'cellXfs') inCellXfs = false;
			else depth--;
		}
	});
	return ids;
}

async function readSharedStrings(dir: ZipDirectory, part: string, budget: InflateBudget): Promise<string[]> {
	const strings: string[] = [];
	if (!hasEntry(dir, part)) return strings;
	const text = new CellText();
	let inSi = false;
	let phonetic = 0;
	let inT = false;
	await scanWholePart(dir, part, budget, {
		open(name) {
			if (name === 'si') {
				inSi = true;
				text.reset();
			} else if (name === 'rPh') phonetic++;
			else if (name === 't' && inSi && phonetic === 0) inT = true;
		},
		text(t, truncated) {
			if (inT) text.append(t, truncated);
		},
		close(name) {
			if (name === 't') inT = false;
			else if (name === 'rPh') phonetic--;
			else if (name === 'si' && inSi) {
				strings.push(text.value());
				inSi = false;
			}
		}
	});
	return strings;
}

/**
 * Open an XLSX archive: read the workbook and its relationships, list the
 * sheets. Rejects with SheetUnreadable, ZipRefused (`not-found` when there is
 * no workbook part) or OverBudget.
 */
export async function openXlsx(dir: ZipDirectory, budget: InflateBudget): Promise<SheetBook> {
	const records: SheetRecord[] = [];
	let date1904 = false;
	let inSheets = false;
	await scanWholePart(dir, XLSX_WORKBOOK_PART, budget, {
		open(name, attrs) {
			if (name === 'workbookPr') {
				const v = (attrLocal(attrs, 'date1904') ?? '').toLowerCase();
				date1904 = v === '1' || v === 'true';
			} else if (name === 'sheets') inSheets = true;
			else if (name === 'sheet' && inSheets) {
				const state = attrLocal(attrs, 'state');
				records.push({
					name: attrLocal(attrs, 'name') ?? '',
					state: state === 'hidden' || state === 'veryHidden' ? state : 'visible',
					rid: attrLocal(attrs, 'id')
				});
			}
		},
		close(name) {
			if (name === 'sheets') inSheets = false;
		}
	});
	const rels = await readRelationships(dir, budget);

	// Very hidden first (counted as such whatever their type), then anything
	// whose relationship names a part other than a worksheet: chartsheets,
	// dialog sheets and macro sheets have no cells to show. A sheet with no
	// usable relationship stays listed and reports its error when read.
	const shown = records.filter((r) => r.state !== 'veryHidden');
	const listed = shown.filter((r) => {
		const rel = r.rid === undefined ? undefined : rels.get(r.rid);
		return !rel || relType(rel.type, 'worksheet');
	});
	let shared: Promise<Shared> | null = null;
	const loadShared = () =>
		(shared ??= (async () => {
			const numFmtIds = await readStyles(dir, partFor(rels, 'styles', DEFAULT_STYLES_PART), budget);
			const strings = await readSharedStrings(
				dir,
				partFor(rels, 'sharedStrings', DEFAULT_SHARED_STRINGS_PART),
				budget
			);
			return { strings, numFmtIds };
		})());

	return {
		sheets: listed.map((r) => ({ name: r.name, hidden: r.state === 'hidden' })),
		omittedVeryHidden: records.length - shown.length,
		omittedNonWorksheet: shown.length - listed.length,
		async readSheet(index: number): Promise<SheetPreview> {
			const record = Number.isInteger(index) ? listed[index] : undefined;
			if (!record) throw new SheetUnreadable('no-such-sheet', String(index));
			const rel = record.rid === undefined ? undefined : rels.get(record.rid);
			if (!rel) throw new SheetUnreadable('no-relationship', record.name);
			if (rel.external) throw new SheetUnreadable('external-target', record.name);
			// Unreachable while non-worksheets are filtered from `listed`; kept as the read-side guard.
			if (!relType(rel.type, 'worksheet')) throw new SheetUnreadable('not-a-worksheet', record.name);
			const part = resolveXlsxTarget(rel.target);
			if (!part) throw new SheetUnreadable('bad-target', record.name);
			if (!hasEntry(dir, part)) throw new SheetUnreadable('missing-part', record.name);
			return readWorksheet(dir, part, budget, await loadShared(), date1904);
		}
	};
}

async function readWorksheet(
	dir: ZipDirectory,
	part: string,
	budget: InflateBudget,
	shared: Shared,
	date1904: boolean
): Promise<SheetPreview> {
	const grid = new GridBuilder();
	const value = new CellText();
	const inlineText = new CellText();
	let inSheetData = false;
	let row = -1;
	let column = -1;
	/** hasValue: a `<v>` or `<is>` element appeared in the cell, even an empty one. */
	let cell: { row: number; column: number; type: string; style: number; hasFormula: boolean; hasValue: boolean } | null = null;
	/** Inside <f>: nothing there is ever collected. */
	let formula = 0;
	let phonetic = 0;
	let inIs = false;
	let collect: 'v' | 't' | null = null;

	function finishCell(c: NonNullable<typeof cell>): void {
		const v = value.value();
		let text: string;
		switch (c.type) {
			case 's':
				text = /^[0-9]{1,10}$/.test(v) ? (shared.strings[Number(v)] ?? '') : '';
				break;
			case 'inlineStr':
				text = inlineText.isEmpty ? v : inlineText.value();
				break;
			case 'b':
				text = v === '1' ? 'TRUE' : v === '0' ? 'FALSE' : v;
				break;
			case 'str':
			case 'e':
			case 'd':
				text = v;
				break;
			default: {
				// 'n' or absent: the stored number, or a built-in date.
				text = v;
				if (v === '') break;
				const id = shared.numFmtIds[c.style] ?? 0;
				if (isBuiltinDateFormat(id)) text = formatBuiltinDate(Number(v), id, date1904) ?? v;
				else if (!PLAIN_FORMAT_IDS.has(id)) grid.customFormats = true;
			}
		}
		// A present but empty string-typed result is a saved value (a formula that
		// returned ""); an absent value, or an empty one of any other type, is not.
		const savedEmptyString = c.hasValue && (c.type === 'str' || c.type === 'inlineStr');
		if (c.hasFormula && text === '' && !savedEmptyString) grid.formulasWithoutValue = true;
		grid.setCell(c.row, c.column, text);
	}

	const handler: XmlHandler = {
		open(name, attrs) {
			if (!inSheetData) {
				if (name === 'sheetData') inSheetData = true;
				return;
			}
			if (formula > 0 || name === 'f') {
				// Seen, never read: the flag is all the preview learns from a formula.
				if (name === 'f' && cell) {
					grid.hasFormulas = true;
					cell.hasFormula = true;
				}
				formula++;
				return;
			}
			if (name === 'row') {
				const r = attrLocal(attrs, 'r');
				row = r === undefined ? row + 1 : /^[0-9]{1,7}$/.test(r) ? Number(r) - 1 : -1;
				if (row < 0 || row >= MAX_SHEET_ROWS) malformed();
				column = -1;
			} else if (name === 'c') {
				const r = attrLocal(attrs, 'r');
				if (r === undefined) {
					column++;
					if (row < 0) row = 0;
				} else {
					const at = parseCellRef(r) ?? malformed();
					[row, column] = at;
				}
				if (column >= MAX_SHEET_COLUMNS) malformed();
				const s = Number(attrLocal(attrs, 's') ?? '0');
				cell = { row, column, type: attrLocal(attrs, 't') ?? 'n', style: Number.isInteger(s) && s >= 0 ? s : 0, hasFormula: false, hasValue: false };
				value.reset();
				inlineText.reset();
			} else if (!cell) {
				return;
			} else if (name === 'v' && !inIs) {
				collect = 'v';
				cell.hasValue = true;
			} else if (name === 'is') {
				inIs = true;
				cell.hasValue = true;
			} else if (name === 'rPh') {
				phonetic++;
			} else if (name === 't' && inIs && phonetic === 0) {
				collect = 't';
			}
		},
		text(t, truncated) {
			if (formula > 0) return;
			if (collect === 'v') value.append(t, truncated);
			else if (collect === 't') inlineText.append(t, truncated);
		},
		close(name) {
			if (!inSheetData) return;
			if (formula > 0) {
				formula--;
				return;
			}
			if (name === 'v' || name === 't') collect = null;
			else if (name === 'is') inIs = false;
			else if (name === 'rPh') phonetic--;
			else if (name === 'c' && cell) {
				finishCell(cell);
				cell = null;
				collect = null;
				inIs = false;
				phonetic = 0;
			} else if (name === 'sheetData') inSheetData = false;
		}
	};

	try {
		await scanPart(dir, part, budget, handler);
	} catch (e) {
		if (!(e instanceof XmlParseError)) throw e;
		grid.fail();
	}
	return grid.build();
}
