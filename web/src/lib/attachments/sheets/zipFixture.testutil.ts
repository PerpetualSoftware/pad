/**
 * In-test zip writer for the sheet reader's unit tests (TASK-4076). Builds
 * archives from `node:zlib` deflate output and a hand-rolled central directory,
 * so no binary fixture is committed. Every header field a malformed archive
 * lies about can be overridden per entry or per archive.
 *
 * Test-only: it imports `node:zlib`, which does not exist in the browser.
 */
import { crc32, deflateRawSync } from 'node:zlib';

const LOCAL_SIG = 0x04034b50;
const CD_SIG = 0x02014b50;
const EOCD_SIG = 0x06054b50;
const ZIP64_LOCATOR_SIG = 0x07064b50;

export interface FixtureEntry {
	name: string;
	/** Uncompressed content. A string is UTF-8 encoded. */
	data?: Uint8Array | string;
	/** 0 stored, 8 deflate (default), anything else is written as given. */
	method?: number;
	/** Bytes written as the entry's data, replacing what `method` would produce. */
	raw?: Uint8Array;
	/** General-purpose flags for both headers (bit 0 is "encrypted"). */
	flags?: number;
	/** Overrides of the sizes written into the central directory record. */
	declaredCompressed?: number;
	declaredUncompressed?: number;
	/** Override of the CD record's signature. */
	cdSignature?: number;
	/** Override of the local header's signature. */
	localSignature?: number;
	/** Absolute local header offset written into the CD record. */
	localHeaderOffset?: number;
	/** Point this CD record at the local header of entry N (an overlap). */
	sharesLocalHeaderOf?: number;
	/** CD "disk number start". */
	diskStart?: number;
	/** Omit the local header and data (the CD record still names it). */
	noLocal?: boolean;
}

export interface FixtureOptions {
	/** Bytes written before the first local header. */
	prefix?: Uint8Array;
	/** EOCD total entry count (defaults to the CD record count). */
	eocdCount?: number;
	/** EOCD "entries on this disk" (defaults to `eocdCount`). */
	eocdDiskCount?: number;
	eocdCdOffset?: number;
	eocdCdSize?: number;
	diskNumber?: number;
	cdDisk?: number;
	/** Write a ZIP64 end-of-central-directory locator before the EOCD. */
	zip64Locator?: boolean;
	/** Omit the EOCD record entirely. */
	omitEocd?: boolean;
	/** Archive comment appended after the EOCD. */
	comment?: Uint8Array;
}

function bytesOf(data: Uint8Array | string | undefined): Uint8Array {
	if (data === undefined) return new Uint8Array(0);
	return typeof data === 'string' ? new TextEncoder().encode(data) : data;
}

class Writer {
	private parts: Uint8Array[] = [];
	length = 0;
	push(b: Uint8Array) {
		this.parts.push(b);
		this.length += b.byteLength;
	}
	u16(v: number) {
		const b = new Uint8Array(2);
		new DataView(b.buffer).setUint16(0, v & 0xffff, true);
		this.push(b);
	}
	u32(v: number) {
		const b = new Uint8Array(4);
		new DataView(b.buffer).setUint32(0, v >>> 0, true);
		this.push(b);
	}
	join(): Uint8Array {
		const out = new Uint8Array(this.length);
		let at = 0;
		for (const p of this.parts) {
			out.set(p, at);
			at += p.byteLength;
		}
		return out;
	}
}

export function buildZip(entries: FixtureEntry[], opts: FixtureOptions = {}): Uint8Array {
	const w = new Writer();
	if (opts.prefix) w.push(opts.prefix);
	const enc = new TextEncoder();

	interface Written {
		name: Uint8Array;
		method: number;
		flags: number;
		crc: number;
		compressed: number;
		uncompressed: number;
		offset: number;
	}
	const written: Written[] = [];

	for (const e of entries) {
		const plain = bytesOf(e.data);
		const method = e.method ?? 8;
		const body = e.raw ?? (method === 8 ? new Uint8Array(deflateRawSync(plain)) : plain);
		const name = enc.encode(e.name);
		const flags = e.flags ?? 0;
		const crc = crc32(plain);
		const offset = w.length;
		if (!e.noLocal) {
			w.u32(e.localSignature ?? LOCAL_SIG);
			w.u16(20); // version needed
			w.u16(flags);
			w.u16(method);
			w.u16(0); // mod time
			w.u16(0x21); // mod date
			w.u32(crc);
			w.u32(body.byteLength);
			w.u32(plain.byteLength);
			w.u16(name.byteLength);
			w.u16(0); // extra
			w.push(name);
			w.push(body);
		}
		written.push({
			name,
			method,
			flags,
			crc,
			compressed: body.byteLength,
			uncompressed: plain.byteLength,
			offset
		});
	}

	const cdOffset = w.length;
	entries.forEach((e, i) => {
		const r = written[i];
		const offset =
			e.localHeaderOffset ??
			(e.sharesLocalHeaderOf !== undefined ? written[e.sharesLocalHeaderOf].offset : r.offset);
		w.u32(e.cdSignature ?? CD_SIG);
		w.u16(20); // version made by
		w.u16(20); // version needed
		w.u16(r.flags);
		w.u16(r.method);
		w.u16(0);
		w.u16(0x21);
		w.u32(r.crc);
		w.u32(e.declaredCompressed ?? r.compressed);
		w.u32(e.declaredUncompressed ?? r.uncompressed);
		w.u16(r.name.byteLength);
		w.u16(0); // extra
		w.u16(0); // comment
		w.u16(e.diskStart ?? 0);
		w.u16(0); // internal attrs
		w.u32(0); // external attrs
		w.u32(offset);
		w.push(r.name);
	});
	const cdSize = w.length - cdOffset;

	if (opts.zip64Locator) {
		w.u32(ZIP64_LOCATOR_SIG);
		w.u32(0);
		w.u32(0);
		w.u32(0);
		w.u32(1);
	}
	if (!opts.omitEocd) {
		const count = opts.eocdCount ?? entries.length;
		const comment = opts.comment ?? new Uint8Array(0);
		w.u32(EOCD_SIG);
		w.u16(opts.diskNumber ?? 0);
		w.u16(opts.cdDisk ?? 0);
		w.u16(opts.eocdDiskCount ?? count);
		w.u16(count);
		w.u32(opts.eocdCdSize ?? cdSize);
		w.u32(opts.eocdCdOffset ?? cdOffset);
		w.u16(comment.byteLength);
		w.push(comment);
	}
	return w.join();
}

/** The compound-file magic that an encrypted .xlsx (and a .xls) starts with. */
export const CFB_MAGIC = new Uint8Array([0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1]);

/** A compound-file-shaped blob: the magic followed by filler. */
export function cfbBytes(size = 4096): Uint8Array {
	const out = new Uint8Array(size);
	out.set(CFB_MAGIC, 0);
	return out;
}
