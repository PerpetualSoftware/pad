<script lang="ts">
	// TASK-4076: the in-pane spreadsheet preview. Untrusted XLSX/ODS bytes in,
	// text in table cells out.
	//
	// Everything read from the file reaches the DOM as TEXT: sheet names as
	// `<option>` and plain-text content, cells through AttachmentTablePreview's
	// `{text}` cells. No raw-HTML interpolation, no link, no formula: a formula's
	// text is never read (sheets/xlsx.ts, sheets/ods.ts), only the fact that one
	// exists.
	//
	// It never throws. Every failure of the readers ends in one of two lines, each
	// pointing at the toolbar's Download: too large (the inflate budget ran out)
	// or couldn't be read (anything else).
	import { untrack } from 'svelte';
	import AttachmentTablePreview from './AttachmentTablePreview.svelte';
	import { openWorkbook } from '#lib/attachments/sheets/workbook.ts';
	import { OverBudget } from '#lib/attachments/sheets/zip.ts';
	import type { SheetBook, SheetEntry, SheetPreview } from '#lib/attachments/sheets/grid.ts';

	let {
		bytes,
		mime,
		compact = false,
		label = 'Spreadsheet'
	}: { bytes: Uint8Array; mime: string; compact?: boolean; label?: string } = $props();

	/** The picker lists at most this many sheets; the rest are counted in a final disabled option. */
	const PICKER_CAP = 100;

	type Failure = 'too-large' | 'unreadable';

	let book = $state.raw<SheetBook | null>(null);
	let selected = $state(0);
	let preview = $state.raw<SheetPreview | null>(null);
	/** The workbook could not be opened: nothing else shows. */
	let openFailure = $state<Failure | null>(null);
	/** The selected sheet could not be read: the picker stays, so another can be chosen. */
	let sheetFailure = $state<Failure | null>(null);

	// THE FENCE. A plain `let`, never read in a tracked scope: every open and every
	// pick takes a new number, and a read that resolves after a later one began
	// is dropped. A new preview object per sheet is also what resets the table's
	// Show more (its overridable derived re-derives on a new `preview`).
	let generation = 0;

	function failureOf(err: unknown): Failure {
		return err instanceof OverBudget ? 'too-large' : 'unreadable';
	}

	function nameOf(sheet: SheetEntry): string {
		return sheet.hidden ? `${sheet.name} (hidden)` : sheet.name;
	}

	async function showSheet(b: SheetBook, index: number, gen: number): Promise<void> {
		selected = index;
		preview = null;
		sheetFailure = null;
		try {
			const p = await b.readSheet(index);
			if (gen !== generation) return;
			preview = p;
		} catch (err) {
			if (gen !== generation) return;
			sheetFailure = failureOf(err);
		}
	}

	async function open(source: Uint8Array, type: string): Promise<void> {
		const gen = ++generation;
		book = null;
		preview = null;
		selected = 0;
		openFailure = null;
		sheetFailure = null;
		try {
			const b = await openWorkbook(source, type);
			if (gen !== generation) return;
			book = b;
			if (b.sheets.length > 0) await showSheet(b, 0, gen);
		} catch (err) {
			if (gen !== generation) return;
			openFailure = failureOf(err);
		}
	}

	function onPick(e: Event): void {
		const b = book;
		const index = Number((e.currentTarget as HTMLSelectElement).value);
		if (!b || !Number.isInteger(index) || index < 0 || index >= Math.min(b.sheets.length, PICKER_CAP)) return;
		void showSheet(b, index, ++generation);
	}

	// OPEN on mount and whenever the bytes or type change. Tracks only the two
	// props; the open itself runs untracked, so the state it writes cannot re-run
	// this effect. The cleanup retires any read still in flight.
	$effect(() => {
		const source = bytes;
		const type = mime;
		untrack(() => void open(source, type));
		return () => {
			generation++;
		};
	});

	let omitted = $derived(book ? book.omittedVeryHidden + book.omittedNonWorksheet : 0);
</script>

<div class="attachment-sheet-preview" class:compact>
	{#if openFailure === 'too-large'}
		<p class="attachment-sheet-status" role="status">This file is too large to preview. Use Download to open it.</p>
	{:else if openFailure === 'unreadable'}
		<p class="attachment-sheet-status" role="alert">This spreadsheet couldn't be read. Use Download to open it.</p>
	{:else if !book}
		<p class="attachment-sheet-status" role="status">Loading preview…</p>
	{:else}
		<div class="attachment-sheet-head">
			{#if book.sheets.length > 1}
				<select class="attachment-sheet-picker" aria-label="Sheet" value={String(selected)} onchange={onPick}>
					{#each book.sheets.slice(0, PICKER_CAP) as sheet, i (i)}
						<option value={String(i)}>{nameOf(sheet)}</option>
					{/each}
					{#if book.sheets.length > PICKER_CAP}
						<option value="" disabled>and {book.sheets.length - PICKER_CAP} more</option>
					{/if}
				</select>
			{:else if book.sheets.length === 1}
				<p class="attachment-sheet-name">{nameOf(book.sheets[0])}</p>
			{/if}
			{#if omitted > 0}
				<p class="attachment-sheet-note">
					{omitted === 1 ? "1 sheet isn't shown" : `${omitted} sheets aren't shown`} (very hidden or chart sheets).
				</p>
			{/if}
			{#if preview?.customFormats}
				<p class="attachment-sheet-note">Numbers are shown as stored, without the workbook's number formatting.</p>
			{/if}
			{#if preview?.hasFormulas}
				<p class="attachment-sheet-note">
					Formulas show their last saved values.{preview.formulasWithoutValue ? ' Formulas with no saved value are shown empty.' : ''}
				</p>
			{/if}
		</div>
		{#if sheetFailure === 'too-large'}
			<p class="attachment-sheet-status" role="status">This file is too large to preview. Use Download to open it.</p>
		{:else if sheetFailure === 'unreadable'}
			<p class="attachment-sheet-status" role="alert">This spreadsheet couldn't be read. Use Download to open it.</p>
		{:else if preview}
			<div class="attachment-sheet-table">
				<AttachmentTablePreview {preview} {compact} {label} />
			</div>
		{:else if book.sheets.length > 0}
			<p class="attachment-sheet-status" role="status">Loading preview…</p>
		{/if}
	{/if}
</div>

<style>
	.attachment-sheet-preview {
		display: flex;
		flex-direction: column;
		width: 100%;
		height: 100%;
		min-height: 0;
		min-width: 0;
		color: var(--text-primary, #111);
	}
	.attachment-sheet-head {
		flex: none;
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 0.25rem 0.75rem;
		padding: 0.4rem 0.5rem;
		border-bottom: 1px solid var(--border);
	}
	.compact .attachment-sheet-head {
		padding: 0.25rem 0.35rem;
	}
	.attachment-sheet-picker {
		max-width: 100%;
		min-height: 2.25rem;
		font: inherit;
	}
	.attachment-sheet-name {
		font-weight: 600;
		overflow-wrap: anywhere;
	}
	.attachment-sheet-note {
		flex-basis: 100%;
		font-size: 0.8rem;
		color: var(--text-secondary, #555);
	}
	.attachment-sheet-head p {
		margin: 0;
	}
	.attachment-sheet-table {
		flex: 1;
		min-height: 0;
		display: flex;
		flex-direction: column;
	}
	.attachment-sheet-status {
		margin: auto;
		padding: 1rem;
		text-align: center;
		max-width: 40ch;
		line-height: 1.5;
	}
</style>
