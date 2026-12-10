#!/usr/bin/env node
// Writes the spreadsheet fixtures used by web/e2e/attachment-sheet-preview.spec.ts.
// See ORIGIN.md beside this file. Deterministic: every run writes the same bytes
// (fixed entry order, fixed DOS timestamps, node:zlib deflate at level 9).
//
//   node web/e2e/fixtures/sheets/generate.mjs
import { crc32, deflateRawSync } from 'node:zlib';
import { writeFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const HERE = dirname(fileURLToPath(import.meta.url));

/** A minimal zip writer: deflate (or stored) entries, one central directory, no extras. */
function zip(entries) {
	const locals = [];
	const central = [];
	let offset = 0;
	for (const { name, data, stored } of entries) {
		const raw = Buffer.from(data, 'utf8');
		const body = stored ? raw : deflateRawSync(raw, { level: 9 });
		const nameBytes = Buffer.from(name, 'utf8');
		const crc = crc32(raw);
		const method = stored ? 0 : 8;
		const local = Buffer.alloc(30);
		local.writeUInt32LE(0x04034b50, 0);
		local.writeUInt16LE(20, 4);
		local.writeUInt16LE(0, 6);
		local.writeUInt16LE(method, 8);
		local.writeUInt16LE(0, 10); // time 00:00
		local.writeUInt16LE(0x21, 12); // date 1980-01-01
		local.writeUInt32LE(crc, 14);
		local.writeUInt32LE(body.length, 18);
		local.writeUInt32LE(raw.length, 22);
		local.writeUInt16LE(nameBytes.length, 26);
		local.writeUInt16LE(0, 28);
		const cd = Buffer.alloc(46);
		cd.writeUInt32LE(0x02014b50, 0);
		cd.writeUInt16LE(20, 4);
		cd.writeUInt16LE(20, 6);
		cd.writeUInt16LE(0, 8);
		cd.writeUInt16LE(method, 10);
		cd.writeUInt16LE(0, 12);
		cd.writeUInt16LE(0x21, 14);
		cd.writeUInt32LE(crc, 16);
		cd.writeUInt32LE(body.length, 20);
		cd.writeUInt32LE(raw.length, 24);
		cd.writeUInt16LE(nameBytes.length, 28);
		cd.writeUInt32LE(offset, 42);
		locals.push(local, nameBytes, body);
		central.push(cd, nameBytes);
		offset += local.length + nameBytes.length + body.length;
	}
	const cdBytes = Buffer.concat(central);
	const eocd = Buffer.alloc(22);
	eocd.writeUInt32LE(0x06054b50, 0);
	eocd.writeUInt16LE(entries.length, 8);
	eocd.writeUInt16LE(entries.length, 10);
	eocd.writeUInt32LE(cdBytes.length, 12);
	eocd.writeUInt32LE(offset, 16);
	return Buffer.concat([...locals, cdBytes, eocd]);
}

const esc = (s) => String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
const col = (i) => String.fromCharCode(65 + i);

// ── XLSX ──────────────────────────────────────────────────────────────────────
const NS = 'http://schemas.openxmlformats.org/spreadsheetml/2006/main';
const RNS = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships';
const PKG = 'http://schemas.openxmlformats.org/package/2006/relationships';
const CT = 'http://schemas.openxmlformats.org/package/2006/content-types';
const XML = '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>\n';

const inline = (ref, t) => `<c r="${ref}" t="inlineStr"><is><t>${esc(t)}</t></is></c>`;
const num = (ref, v, s) => `<c r="${ref}"${s ? ` s="${s}"` : ''}><v>${v}</v></c>`;

function worksheet(rows) {
	return `${XML}<worksheet xmlns="${NS}" xmlns:r="${RNS}"><sheetData>${rows
		.map((cells, r) => `<row r="${r + 1}">${cells.join('')}</row>`)
		.join('')}</sheetData></worksheet>`;
}

/**
 * Summary: 81 rows by 6 columns (wider than a phone and taller than the
 * viewer), a formula column (cached values only), a custom number format
 * (id 164) and a built-in date format (id 14). Details: hidden. Internal: very
 * hidden, so the preview omits it and says so.
 */
function buildXlsx() {
	const summary = [['Item', 'Qty', 'Unit price', 'Total', 'Updated', 'Note'].map((h, i) => inline(`${col(i)}1`, h))];
	for (let i = 1; i <= 80; i++) {
		const r = i + 1;
		const qty = (i * 7) % 23 + 1;
		const price = ((i * 37) % 900) / 10 + 1.5;
		summary.push([
			inline(`A${r}`, `Widget ${String(i).padStart(3, '0')}`),
			num(`B${r}`, qty),
			num(`C${r}`, price, 1),
			`<c r="D${r}" s="1"><f>B${r}*C${r}</f><v>${Math.round(qty * price * 100) / 100}</v></c>`,
			num(`E${r}`, 45000 + i, 2),
			inline(`F${r}`, i === 1 ? 'Known cell: alpha-bravo' : `row ${i} note`)
		]);
	}
	const details = [
		[inline('A1', 'Region'), inline('B1', 'Owner')],
		[inline('A2', 'North'), inline('B2', 'Second sheet known cell')],
		[inline('A3', 'South'), inline('B3', 'Kim')]
	];
	const internal = [[inline('A1', 'never shown')]];
	const sheets = [
		{ name: 'Summary', state: '', rows: summary },
		{ name: 'Details', state: ' state="hidden"', rows: details },
		{ name: 'Internal', state: ' state="veryHidden"', rows: internal }
	];
	return zip([
		{
			name: '[Content_Types].xml',
			data:
				`${XML}<Types xmlns="${CT}"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
				'<Default Extension="xml" ContentType="application/xml"/>' +
				'<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>' +
				sheets
					.map(
						(_, i) =>
							`<Override PartName="/xl/worksheets/sheet${i + 1}.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`
					)
					.join('') +
				'<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/></Types>'
		},
		{
			name: '_rels/.rels',
			data: `${XML}<Relationships xmlns="${PKG}"><Relationship Id="rId1" Type="${RNS}/officeDocument" Target="xl/workbook.xml"/></Relationships>`
		},
		{
			name: 'xl/workbook.xml',
			data:
				`${XML}<workbook xmlns="${NS}" xmlns:r="${RNS}"><workbookPr/><sheets>` +
				sheets.map((s, i) => `<sheet name="${esc(s.name)}" sheetId="${i + 1}"${s.state} r:id="rId${i + 1}"/>`).join('') +
				'</sheets></workbook>'
		},
		{
			name: 'xl/_rels/workbook.xml.rels',
			data:
				`${XML}<Relationships xmlns="${PKG}">` +
				sheets.map((_, i) => `<Relationship Id="rId${i + 1}" Type="${RNS}/worksheet" Target="worksheets/sheet${i + 1}.xml"/>`).join('') +
				`<Relationship Id="rIdS" Type="${RNS}/styles" Target="styles.xml"/></Relationships>`
		},
		{
			name: 'xl/styles.xml',
			data:
				`${XML}<styleSheet xmlns="${NS}"><numFmts count="1"><numFmt numFmtId="164" formatCode="&quot;$&quot;#,##0.00"/></numFmts>` +
				'<cellXfs count="3"><xf numFmtId="0"/><xf numFmtId="164" applyNumberFormat="1"/><xf numFmtId="14" applyNumberFormat="1"/></cellXfs></styleSheet>'
		},
		...sheets.map((s, i) => ({ name: `xl/worksheets/sheet${i + 1}.xml`, data: worksheet(s.rows) }))
	]);
}

// ── ODS ───────────────────────────────────────────────────────────────────────
const ODS_NS =
	'xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:style="urn:oasis:names:tc:opendocument:xmlns:style:1.0" ' +
	'xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0" ' +
	'xmlns:of="urn:oasis:names:tc:opendocument:xmlns:of:1.2" office:version="1.3"';

const s = (t) => `<table:table-cell office:value-type="string"><text:p>${esc(t)}</text:p></table:table-cell>`;
const f = (v) => `<table:table-cell office:value-type="float" office:value="${v}"><text:p>${v}</text:p></table:table-cell>`;

/** Inventory: header, rows, one formula column. Notes: a second sheet with a known cell. */
function buildOds() {
	const inventory = [`<table:table-row>${['Part', 'Stock', 'Reorder', 'Short'].map(s).join('')}</table:table-row>`];
	for (let i = 1; i <= 30; i++) {
		const stock = (i * 13) % 40;
		const reorder = 10 + (i % 5);
		inventory.push(
			`<table:table-row>${s(i === 1 ? 'Known ODS cell' : `Part ${i}`)}${f(stock)}${f(reorder)}` +
				`<table:table-cell table:formula="of:=[.C${i + 1}]-[.B${i + 1}]" office:value-type="float" office:value="${reorder - stock}"><text:p>${reorder - stock}</text:p></table:table-cell></table:table-row>`
		);
	}
	const notes = [`<table:table-row>${s('Topic')}${s('Detail')}</table:table-row>`, `<table:table-row>${s('Owner')}${s('ODS second sheet cell')}</table:table-row>`];
	const content =
		`${XML}<office:document-content ${ODS_NS}><office:body><office:spreadsheet>` +
		`<table:table table:name="Inventory">${inventory.join('')}</table:table>` +
		`<table:table table:name="Notes">${notes.join('')}</table:table>` +
		'</office:spreadsheet></office:body></office:document-content>';
	return zip([
		{ name: 'mimetype', data: 'application/vnd.oasis.opendocument.spreadsheet', stored: true },
		{ name: 'content.xml', data: content },
		{ name: 'styles.xml', data: `${XML}<office:document-styles ${ODS_NS}/>` },
		{
			name: 'META-INF/manifest.xml',
			data:
				`${XML}<manifest:manifest xmlns:manifest="urn:oasis:names:tc:opendocument:xmlns:manifest:1.0" manifest:version="1.3">` +
				'<manifest:file-entry manifest:full-path="/" manifest:media-type="application/vnd.oasis.opendocument.spreadsheet"/>' +
				'<manifest:file-entry manifest:full-path="content.xml" manifest:media-type="text/xml"/>' +
				'<manifest:file-entry manifest:full-path="styles.xml" manifest:media-type="text/xml"/></manifest:manifest>'
		}
	]);
}

// ── XLS ───────────────────────────────────────────────────────────────────────
/** Not a workbook: only the 8-byte CFB signature a legacy .xls starts with, then zeros. Enough for the server to store it as application/vnd.ms-excel. */
function buildXls() {
	const out = Buffer.alloc(4096);
	Buffer.from([0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1]).copy(out);
	return out;
}

const files = { 'two-sheets.xlsx': buildXlsx(), 'two-sheets.ods': buildOds(), 'legacy.xls': buildXls() };
for (const [name, bytes] of Object.entries(files)) writeFileSync(resolve(HERE, name), bytes);
