import { describe, it, expect, afterEach, beforeEach, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import source from './AttachmentSheetPreview.svelte?raw';
import AttachmentSheetPreview from './AttachmentSheetPreview.svelte';
import { OverBudget, ZipRefused } from '#lib/attachments/sheets/zip.ts';
import { SheetUnreadable, type SheetBook, type SheetEntry, type SheetPreview } from '#lib/attachments/sheets/grid.ts';
import { XmlParseError } from '#lib/attachments/sheets/xmlScan.ts';

// TASK-4076: the spreadsheet preview component. The readers have their own
// suites (sheets/*.test.ts) on real archives; here the workbook is a stand-in at
// the module boundary so each case controls exactly what the component is handed.
const wb = vi.hoisted(() => ({
	open: null as null | ((bytes: Uint8Array, mime: string) => Promise<unknown>),
	calls: [] as { bytes: Uint8Array; mime: string }[]
}));
vi.mock('#lib/attachments/sheets/workbook.ts', () => ({
	openWorkbook: (bytes: Uint8Array, mime: string) => {
		wb.calls.push({ bytes, mime });
		return wb.open!(bytes, mime);
	}
}));

const XLSX = 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet';

function sheetPreview(over: Partial<SheetPreview> = {}): SheetPreview {
	const rows = over.rows ?? [['h'], ['v']];
	return { rows, totalRows: rows.length, totalColumns: rows[0]?.length ?? 0, error: null, customFormats: false, hasFormulas: false, formulasWithoutValue: false, ...over };
}

function book(sheets: SheetEntry[], previews: (SheetPreview | Error | Promise<SheetPreview>)[], over: Partial<SheetBook> = {}) {
	const reads: number[] = [];
	const b: SheetBook = {
		sheets,
		omittedVeryHidden: 0,
		omittedNonWorksheet: 0,
		async readSheet(i: number) {
			reads.push(i);
			const p = previews[i];
			if (p instanceof Error) throw p;
			return p;
		},
		...over
	};
	return { book: b, reads };
}

let component: ReturnType<typeof mount> | undefined;
beforeEach(() => {
	wb.calls = [];
	wb.open = null;
});
afterEach(async () => {
	if (component) await unmount(component);
	component = undefined;
	document.body.replaceChildren();
});

async function settle() {
	for (let i = 0; i < 8; i++) {
		await Promise.resolve();
		await new Promise((r) => setTimeout(r, 0));
		flushSync();
	}
}

async function show(b: SheetBook | Error, props: Record<string, unknown> = {}) {
	wb.open = async () => {
		if (b instanceof Error) throw b;
		return b;
	};
	component = mount(AttachmentSheetPreview, {
		target: document.body,
		props: { bytes: new Uint8Array([1, 2, 3]), mime: XLSX, label: 'book.xlsx', ...props }
	});
	flushSync();
	await settle();
}

const picker = () => document.querySelector<HTMLSelectElement>('select.attachment-sheet-picker');
const text = () => document.body.textContent ?? '';
async function pick(index: number) {
	const s = picker()!;
	s.value = String(index);
	s.dispatchEvent(new Event('change', { bubbles: true }));
	flushSync();
	await settle();
}

describe('AttachmentSheetPreview', () => {
	it('opens the bytes it is given with its MIME and shows the first sheet as a table', async () => {
		const { book: b, reads } = book([{ name: 'Only', hidden: false }], [sheetPreview({ rows: [['Name', 'Qty'], ['bolt', '12']] })]);
		await show(b);
		expect(wb.calls).toHaveLength(1);
		expect(wb.calls[0].mime).toBe(XLSX);
		expect(reads).toEqual([0]);
		expect([...document.querySelectorAll('th')].map((c) => c.textContent)).toEqual(['Name', 'Qty']);
		expect([...document.querySelectorAll('td')].map((c) => c.textContent)).toEqual(['bolt', '12']);
	});

	it('one sheet: its name as plain text, no picker', async () => {
		await show(book([{ name: 'Only', hidden: false }], [sheetPreview()]).book);
		expect(picker()).toBeNull();
		expect(document.querySelector('.attachment-sheet-name')?.textContent).toBe('Only');
	});

	it('renders hostile sheet names and cells as text: no element is built from them', async () => {
		const hostile = '<img src=x onerror=alert(1)>';
		await show(
			book(
				[
					{ name: hostile, hidden: false },
					{ name: '<b>bold</b>', hidden: true }
				],
				[sheetPreview({ rows: [['<script>alert(2)</script>'], ['=HYPERLINK("http://x","y")']] }), sheetPreview()]
			).book
		);
		const options = [...picker()!.querySelectorAll('option')].map((o) => o.textContent);
		expect(options).toEqual([hostile, '<b>bold</b> (hidden)']);
		expect(document.querySelector('th')?.textContent).toBe('<script>alert(2)</script>');
		expect(document.querySelector('td')?.textContent).toBe('=HYPERLINK("http://x","y")');
		expect(document.querySelector('img, b, script, a')).toBeNull();
	});

	it('also renders a lone hostile sheet name as text', async () => {
		await show(book([{ name: '<img src=x onerror=alert(1)>', hidden: true }], [sheetPreview()]).book);
		expect(document.querySelector('.attachment-sheet-name')?.textContent).toBe('<img src=x onerror=alert(1)> (hidden)');
		expect(document.querySelector('img')).toBeNull();
	});

	it('never interpolates markup: no {@html} in the component', () => {
		expect(source).not.toMatch(/\{@html/);
	});

	it('lists sheets in a native select, hidden ones marked, and switching shows that sheet', async () => {
		const { book: b, reads } = book(
			[
				{ name: 'First', hidden: false },
				{ name: 'Second', hidden: true }
			],
			[sheetPreview({ rows: [['one']] }), sheetPreview({ rows: [['two']] })]
		);
		await show(b);
		expect(picker()!.getAttribute('aria-label')).toBe('Sheet');
		expect(picker()!.value).toBe('0');
		await pick(1);
		expect(reads).toEqual([0, 1]);
		expect(document.querySelector('th')?.textContent).toBe('two');
		expect(picker()!.value).toBe('1');
	});

	it('caps the picker at 100 sheets with a final disabled "and N more" option', async () => {
		const sheets = Array.from({ length: 130 }, (_, i) => ({ name: `S${i}`, hidden: false }));
		await show(book(sheets, [sheetPreview()]).book);
		const options = [...picker()!.querySelectorAll('option')];
		expect(options).toHaveLength(101);
		expect(options[99].textContent).toBe('S99');
		expect(options[100].textContent).toBe('and 30 more');
		expect(options[100].disabled).toBe(true);
	});

	it('switching sheets resets Show more', async () => {
		const wide = (tag: string) => sheetPreview({ rows: Array.from({ length: 300 }, () => Array(50).fill(tag)) });
		await show(
			book(
				[
					{ name: 'A', hidden: false },
					{ name: 'B', hidden: false }
				],
				[wide('a'), wide('b')]
			).book
		);
		expect(document.querySelectorAll('tr')).toHaveLength(100);
		[...document.querySelectorAll('button')].find((x) => x.textContent?.trim() === 'Show more rows')!.click();
		flushSync();
		expect(document.querySelectorAll('tr')).toHaveLength(200);
		await pick(1);
		expect(document.querySelector('th')?.textContent).toBe('b');
		expect(document.querySelectorAll('tr')).toHaveLength(100);
	});

	it('a slow sheet read that loses the race to a later pick never paints', async () => {
		let release!: (p: SheetPreview) => void;
		const slow = new Promise<SheetPreview>((r) => (release = r));
		await show(
			book(
				[
					{ name: 'A', hidden: false },
					{ name: 'Slow', hidden: false },
					{ name: 'C', hidden: false }
				],
				[sheetPreview({ rows: [['a']] }), slow, sheetPreview({ rows: [['c']] })]
			).book
		);
		await pick(1);
		await pick(2);
		expect(document.querySelector('th')?.textContent).toBe('c');
		release(sheetPreview({ rows: [['stale']] }));
		await settle();
		expect(document.querySelector('th')?.textContent).toBe('c');
		expect(picker()!.value).toBe('2');
	});

	describe('disclosures: each only when it applies', () => {
		const NUMBERS = "Numbers are shown as stored, without the workbook's number formatting.";
		const FORMULAS = 'Formulas show their last saved values.';

		it('none for a plain sheet', async () => {
			await show(book([{ name: 'S', hidden: false }], [sheetPreview()]).book);
			expect(text()).not.toContain(NUMBERS);
			expect(text()).not.toContain(FORMULAS);
			expect(text()).not.toContain("aren't shown");
			expect(text()).not.toContain("isn't shown");
		});

		it('custom number formats', async () => {
			await show(book([{ name: 'S', hidden: false }], [sheetPreview({ customFormats: true })]).book);
			expect(text()).toContain(NUMBERS);
			expect(text()).not.toContain(FORMULAS);
		});

		it('formulas, for the sheet that has them only', async () => {
			await show(
				book(
					[
						{ name: 'Calc', hidden: false },
						{ name: 'Plain', hidden: false }
					],
					[sheetPreview({ hasFormulas: true }), sheetPreview()]
				).book
			);
			expect(text()).toContain(FORMULAS);
			await pick(1);
			expect(text()).not.toContain(FORMULAS);
		});

		it('formulas with no saved value: the longer note, only while the sheet has one', async () => {
			const NO_VALUE = 'Formulas show their last saved values. Formulas with no saved value are shown empty.';
			await show(
				book(
					[
						{ name: 'Blank', hidden: false },
						{ name: 'Cached', hidden: false }
					],
					[sheetPreview({ hasFormulas: true, formulasWithoutValue: true }), sheetPreview({ hasFormulas: true })]
				).book
			);
			expect(text()).toContain(NO_VALUE);
			await pick(1);
			expect(text()).toContain(FORMULAS);
			expect(text()).not.toContain('no saved value');
		});

		it('omitted sheets: one line combining both counts', async () => {
			await show(book([{ name: 'S', hidden: false }], [sheetPreview()], { omittedVeryHidden: 1, omittedNonWorksheet: 1 }).book);
			expect(text()).toContain("2 sheets aren't shown (very hidden or chart sheets).");
		});

		it('omitted sheets: singular for one', async () => {
			await show(book([{ name: 'S', hidden: false }], [sheetPreview()], { omittedVeryHidden: 0, omittedNonWorksheet: 1 }).book);
			expect(text()).toContain("1 sheet isn't shown (very hidden or chart sheets).");
		});
	});

	describe('failures: never throws, always says what to do', () => {
		const UNREADABLE = "This spreadsheet couldn't be read. Use Download to open it.";

		it.each([
			['ZipRefused', new ZipRefused('encrypted')],
			['SheetUnreadable', new SheetUnreadable('doctype')],
			['XmlParseError', new XmlParseError('malformed')],
			['an unexpected error', new TypeError('boom')]
		])('%s at open reads the unreadable copy', async (_l, err) => {
			await show(err);
			expect(text()).toContain(UNREADABLE);
			expect(document.querySelector('table')).toBeNull();
			expect(picker()).toBeNull();
		});

		it('OverBudget at open uses the too-large copy', async () => {
			await show(new OverBudget('total', 10, 10));
			expect(text()).toContain('This file is too large to preview. Use Download to open it.');
			expect(text()).not.toContain(UNREADABLE);
		});

		it('a sheet that cannot be read keeps the picker, so another can be chosen', async () => {
			await show(
				book(
					[
						{ name: 'Broken', hidden: false },
						{ name: 'Fine', hidden: false }
					],
					[new SheetUnreadable('missing-part'), sheetPreview({ rows: [['ok']] })]
				).book
			);
			expect(text()).toContain(UNREADABLE);
			expect(picker()).not.toBeNull();
			await pick(1);
			expect(text()).not.toContain(UNREADABLE);
			expect(document.querySelector('th')?.textContent).toBe('ok');
		});

		it('a sheet read over budget says too large', async () => {
			await show(book([{ name: 'Big', hidden: false }], [new OverBudget('entry', 1, 1)]).book);
			expect(text()).toContain('This file is too large to preview. Use Download to open it.');
		});

		it('a damaged sheet keeps its rows and the table says where it stopped', async () => {
			await show(book([{ name: 'S', hidden: false }], [sheetPreview({ rows: [['a'], ['b']], error: { row: 2 } })]).book);
			expect(text()).toContain('Could not parse past row 2.');
			expect(document.querySelector('td')?.textContent).toBe('b');
		});
	});
});
