/**
 * The zip layer under the spreadsheet preview (TASK-4076). XLSX and ODS are
 * zip archives of XML parts; this module reads the archive's central directory
 * and inflates one named entry at a time under a byte budget. It has no
 * dependency: inflate is the platform's `DecompressionStream('deflate-raw')`.
 *
 * WHAT IT REFUSES (each a typed {@link ZipRefused}, never a partial result):
 *  - an archive with no end-of-central-directory record, on more than one disk,
 *    or carrying any ZIP64 marker (locator, or 0xFFFF / 0xFFFFFFFF in a count,
 *    size or offset). A preview never needs a > 4 GiB archive;
 *  - more than {@link MAX_ENTRIES} entries, or a record count that disagrees
 *    with the EOCD's;
 *  - a central directory, local header or entry data range outside the file,
 *    a data range that runs into the central directory, and two entries whose
 *    header-plus-data ranges OVERLAP (the overlapping-entry bomb, where many
 *    records point at one deflate stream);
 *  - the encrypted flag, any method other than 0 (stored) or 8 (deflate), and a
 *    stored entry whose two sizes differ;
 *  - duplicate names, compared ASCII-case-insensitively, because OPC part names
 *    are case-insensitive: no duplicate wins silently;
 *  - the compound-file magic (D0CF11E0), which is what an encrypted .xlsx is,
 *    reported as `encrypted`.
 *
 * THE BUDGET. {@link inflateEntry} charges every decompressed chunk against a
 * shared {@link InflateBudget} (a per-entry cap and the total left for this
 * open) and cancels the reader the moment either is passed. An entry's DECLARED
 * uncompressed size is attacker-written: it only refuses early (declared above
 * a cap) and is never trusted as the bound. The overshoot is the one chunk that
 * crossed the cap, already in memory when it is counted (as in
 * ../boundedBytes.ts); {@link OverBudget} reports it.
 *
 * NOT CHECKED: CRC-32. A corrupt-but-decodable entry yields wrong text, which
 * the XML layer above reads as a parse failure at worst. Entry names are
 * decoded as UTF-8 regardless of the language-encoding flag (bit 11); XLSX and
 * ODS part names are ASCII.
 */
import { SHEET_INFLATE_ENTRY_MAX, SHEET_INFLATE_TOTAL_MAX } from '../display';

/** An archive with more entries than this is refused before its directory is walked. */
export const MAX_ENTRIES = 4096;

export type ZipRefusalReason =
	| 'no-eocd'
	| 'multi-disk'
	| 'zip64'
	| 'too-many-entries'
	| 'count-mismatch'
	| 'cd-out-of-bounds'
	| 'bad-cd-signature'
	| 'local-out-of-bounds'
	| 'bad-local-signature'
	| 'data-out-of-bounds'
	| 'overlap'
	| 'encrypted'
	| 'unsupported-method'
	| 'stored-size-mismatch'
	| 'duplicate-name'
	| 'not-found'
	| 'corrupt'
	| 'inflate-unavailable';

/** The archive (or the named entry) cannot be read; the preview falls back. */
export class ZipRefused extends Error {
	readonly reason: ZipRefusalReason;
	constructor(reason: ZipRefusalReason, detail?: string) {
		super(detail ? `zip refused: ${reason} (${detail})` : `zip refused: ${reason}`);
		this.name = 'ZipRefused';
		this.reason = reason;
	}
}

/** An inflate passed the per-entry cap or the open's total budget. */
export class OverBudget extends Error {
	/** Which cap was passed. */
	readonly scope: 'entry' | 'total';
	/** Bytes of this entry inflated, including the chunk that crossed; 0 when refused early. */
	readonly inflated: number;
	/** Size of the chunk that crossed the cap; 0 when refused early. */
	readonly chunk: number;
	constructor(scope: 'entry' | 'total', inflated: number, chunk: number) {
		super(`inflate over budget (${scope})`);
		this.name = 'OverBudget';
		this.scope = scope;
		this.inflated = inflated;
		this.chunk = chunk;
	}
}

/**
 * One budget per workbook open. `entryMax` bounds each entry; `totalLeft` is
 * what remains across every entry of the open and is decremented as bytes
 * are inflated (to zero once passed, so later reads refuse).
 */
export interface InflateBudget {
	readonly entryMax: number;
	totalLeft: number;
}

export function createInflateBudget(
	entryMax: number = SHEET_INFLATE_ENTRY_MAX,
	totalMax: number = SHEET_INFLATE_TOTAL_MAX
): InflateBudget {
	return { entryMax, totalLeft: totalMax };
}

export interface ZipEntry {
	readonly name: string;
	/** 0 stored, 8 deflate. */
	readonly method: 0 | 8;
	readonly compressedSize: number;
	/** Declared, untrusted: refuses early only. */
	readonly uncompressedSize: number;
	readonly localHeaderOffset: number;
	/** Absolute range of the entry's (compressed) data in the archive. */
	readonly dataStart: number;
	readonly dataEnd: number;
}

export interface ZipDirectory {
	readonly bytes: Uint8Array;
	/** In central directory order. */
	readonly entries: readonly ZipEntry[];
	/** Keyed by ASCII-lower-cased name. */
	readonly byName: ReadonlyMap<string, ZipEntry>;
}

const LOCAL_SIG = 0x04034b50;
const CD_SIG = 0x02014b50;
const EOCD_SIG = 0x06054b50;
const ZIP64_LOCATOR_SIG = 0x07064b50;
const EOCD_LEN = 22;
const CD_LEN = 46;
const LOCAL_LEN = 30;
const ZIP64_LOCATOR_LEN = 20;
const MAX_COMMENT = 0xffff;
const FLAG_ENCRYPTED = 0x1;
const CFB_MAGIC = [0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1];
/** Stored entries are handed to the budget in chunks of this size. */
const STORED_CHUNK = 64 * 1024;

/** ASCII-only lower-casing: OPC part-name comparison, locale-independent. */
function asciiLower(s: string): string {
	return s.replace(/[A-Z]/g, (c) => String.fromCharCode(c.charCodeAt(0) | 0x20));
}

function startsWithCfb(bytes: Uint8Array): boolean {
	if (bytes.length < CFB_MAGIC.length) return false;
	return CFB_MAGIC.every((b, i) => bytes[i] === b);
}

function findEocd(bytes: Uint8Array, view: DataView): number {
	const lowest = Math.max(0, bytes.length - EOCD_LEN - MAX_COMMENT);
	for (let at = bytes.length - EOCD_LEN; at >= lowest; at--) {
		if (view.getUint32(at, true) !== EOCD_SIG) continue;
		const commentLen = view.getUint16(at + 20, true);
		if (at + EOCD_LEN + commentLen <= bytes.length) return at;
	}
	throw new ZipRefused('no-eocd');
}

/**
 * Read and validate the central directory. Throws {@link ZipRefused}; returns
 * a directory only when every rule in the module comment holds.
 */
export function readZipDirectory(bytes: Uint8Array): ZipDirectory {
	if (startsWithCfb(bytes)) throw new ZipRefused('encrypted', 'compound file');
	if (bytes.length < EOCD_LEN) throw new ZipRefused('no-eocd');
	const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);

	const eocd = findEocd(bytes, view);
	if (eocd >= ZIP64_LOCATOR_LEN && view.getUint32(eocd - ZIP64_LOCATOR_LEN, true) === ZIP64_LOCATOR_SIG) {
		throw new ZipRefused('zip64', 'locator');
	}
	const diskNumber = view.getUint16(eocd + 4, true);
	const cdDisk = view.getUint16(eocd + 6, true);
	const diskCount = view.getUint16(eocd + 8, true);
	const count = view.getUint16(eocd + 10, true);
	const cdSize = view.getUint32(eocd + 12, true);
	const cdOffset = view.getUint32(eocd + 16, true);
	if (
		diskNumber === 0xffff ||
		cdDisk === 0xffff ||
		diskCount === 0xffff ||
		count === 0xffff ||
		cdSize === 0xffffffff ||
		cdOffset === 0xffffffff
	) {
		throw new ZipRefused('zip64', 'eocd');
	}
	if (diskNumber !== 0 || cdDisk !== 0 || diskCount !== count) throw new ZipRefused('multi-disk');
	if (count > MAX_ENTRIES) throw new ZipRefused('too-many-entries');
	if (cdOffset + cdSize > eocd) throw new ZipRefused('cd-out-of-bounds');

	const cdEnd = cdOffset + cdSize;
	const decoder = new TextDecoder('utf-8');
	const entries: ZipEntry[] = [];
	const byName = new Map<string, ZipEntry>();
	let at = cdOffset;
	while (at < cdEnd) {
		if (entries.length >= count) throw new ZipRefused('count-mismatch');
		if (at + CD_LEN > cdEnd) throw new ZipRefused('cd-out-of-bounds');
		if (view.getUint32(at, true) !== CD_SIG) throw new ZipRefused('bad-cd-signature');
		const flags = view.getUint16(at + 8, true);
		const method = view.getUint16(at + 10, true);
		const compressedSize = view.getUint32(at + 20, true);
		const uncompressedSize = view.getUint32(at + 24, true);
		const nameLen = view.getUint16(at + 28, true);
		const extraLen = view.getUint16(at + 30, true);
		const commentLen = view.getUint16(at + 32, true);
		const diskStart = view.getUint16(at + 34, true);
		const localHeaderOffset = view.getUint32(at + 42, true);
		const recordEnd = at + CD_LEN + nameLen + extraLen + commentLen;
		if (recordEnd > cdEnd) throw new ZipRefused('cd-out-of-bounds');
		const name = decoder.decode(bytes.subarray(at + CD_LEN, at + CD_LEN + nameLen));

		if (
			compressedSize === 0xffffffff ||
			uncompressedSize === 0xffffffff ||
			localHeaderOffset === 0xffffffff ||
			diskStart === 0xffff
		) {
			throw new ZipRefused('zip64', name);
		}
		if (diskStart !== 0) throw new ZipRefused('multi-disk', name);
		if (flags & FLAG_ENCRYPTED) throw new ZipRefused('encrypted', name);
		if (method !== 0 && method !== 8) throw new ZipRefused('unsupported-method', name);
		if (method === 0 && compressedSize !== uncompressedSize) {
			throw new ZipRefused('stored-size-mismatch', name);
		}

		// The local header: inside the file, before the central directory.
		if (localHeaderOffset + LOCAL_LEN > cdOffset) throw new ZipRefused('local-out-of-bounds', name);
		if (view.getUint32(localHeaderOffset, true) !== LOCAL_SIG) {
			throw new ZipRefused('bad-local-signature', name);
		}
		if (view.getUint16(localHeaderOffset + 6, true) & FLAG_ENCRYPTED) {
			throw new ZipRefused('encrypted', name);
		}
		const localNameLen = view.getUint16(localHeaderOffset + 26, true);
		const localExtraLen = view.getUint16(localHeaderOffset + 28, true);
		const dataStart = localHeaderOffset + LOCAL_LEN + localNameLen + localExtraLen;
		const dataEnd = dataStart + compressedSize;
		if (dataEnd > cdOffset) throw new ZipRefused('data-out-of-bounds', name);

		const key = asciiLower(name);
		if (byName.has(key)) throw new ZipRefused('duplicate-name', name);
		const entry: ZipEntry = {
			name,
			method: method as 0 | 8,
			compressedSize,
			uncompressedSize,
			localHeaderOffset,
			dataStart,
			dataEnd
		};
		entries.push(entry);
		byName.set(key, entry);
		at = recordEnd;
	}
	if (entries.length !== count) throw new ZipRefused('count-mismatch');

	// No two entries may share bytes: sort by header offset and require each
	// header-plus-data range to end at or before the next one starts.
	const ordered = [...entries].sort((a, b) => a.localHeaderOffset - b.localHeaderOffset);
	for (let i = 1; i < ordered.length; i++) {
		if (ordered[i].localHeaderOffset < ordered[i - 1].dataEnd) {
			throw new ZipRefused('overlap', ordered[i].name);
		}
	}

	return { bytes, entries, byName };
}

export function hasEntry(dir: ZipDirectory, name: string): boolean {
	return dir.byName.has(asciiLower(name));
}

function inflateSupported(): boolean {
	if (typeof DecompressionStream !== 'function') return false;
	try {
		new DecompressionStream('deflate-raw');
		return true;
	} catch {
		return false;
	}
}

/**
 * Longest stretch of inflate-and-scan work before {@link inflateEntry} gives the
 * event loop a turn (the consumer's scan of each chunk runs inside the slice,
 * between two `next()` calls).
 */
export const YIELD_SLICE_MS = 8;

/**
 * One macrotask turn, so input, rendering and other tasks can run.
 * `scheduler.yield` where the browser has it, else a MessageChannel message,
 * which (unlike a nested `setTimeout(0)`) is not clamped to 4 ms.
 */
function yieldToEventLoop(): Promise<void> {
	const scheduler = (globalThis as { scheduler?: { yield?: () => Promise<void> } }).scheduler;
	if (typeof scheduler?.yield === 'function') return scheduler.yield();
	return new Promise((resolve) => {
		const channel = new MessageChannel();
		channel.port1.onmessage = () => {
			channel.port1.close();
			resolve();
		};
		channel.port2.postMessage(null);
	});
}

/** Stored data, handed out in fixed-size views so it is charged per chunk too. */
async function* storedChunks(data: Uint8Array): AsyncGenerator<Uint8Array> {
	for (let at = 0; at < data.length; at += STORED_CHUNK) {
		yield data.subarray(at, Math.min(at + STORED_CHUNK, data.length));
	}
}

/**
 * Inflate one entry (looked up ASCII-case-insensitively) and yield its text
 * as UTF-8-decoded string chunks, charging `budget` per decompressed chunk.
 *
 * This shape (an async generator of strings) is what the incremental XML
 * scanner consumes: `for await (const s of inflateEntry(...)) scanner.feed(s)`.
 * Decoding streams, so a code point split across chunks decodes whole; invalid
 * UTF-8 becomes U+FFFD rather than an error. A consumer that stops early
 * (`break`) cancels the inflate.
 *
 * Throws {@link ZipRefused} (`not-found`, `corrupt`, `inflate-unavailable`) or
 * {@link OverBudget}. Every failure surfaces on the first or a later
 * `next()`, never synchronously.
 */
export async function* inflateEntry(
	dir: ZipDirectory,
	name: string,
	budget: InflateBudget
): AsyncGenerator<string, void, undefined> {
	const entry = dir.byName.get(asciiLower(name));
	if (!entry) throw new ZipRefused('not-found', name);
	// Early refusal only: the declared size is never the bound.
	if (entry.uncompressedSize > budget.entryMax) throw new OverBudget('entry', 0, 0);
	if (entry.uncompressedSize > budget.totalLeft) throw new OverBudget('total', 0, 0);

	const data = dir.bytes.subarray(entry.dataStart, entry.dataEnd);
	let reader: ReadableStreamDefaultReader<Uint8Array> | null = null;
	let source: AsyncIterator<Uint8Array>;
	if (entry.method === 0) {
		source = storedChunks(data);
	} else {
		if (!inflateSupported()) throw new ZipRefused('inflate-unavailable');
		// Copy the slice so the stream never holds a view over the caller's buffer.
		const stream = new Blob([data.slice()]).stream().pipeThrough(new DecompressionStream('deflate-raw'));
		const r = stream.getReader();
		reader = r;
		source = {
			async next() {
				try {
					const { done, value } = await r.read();
					return done ? { done: true, value: undefined } : { done: false, value };
				} catch (e) {
					throw new ZipRefused('corrupt', e instanceof Error ? e.message : String(e));
				}
			}
		};
	}

	const decoder = new TextDecoder('utf-8');
	let inflated = 0;
	let finished = false;
	let sliceStart = performance.now();
	try {
		for (;;) {
			// Give the event loop a turn once a slice of work has run. The stream's
			// reads settle as microtasks, which never yield on their own, so without
			// this a whole entry inflates and scans in one task.
			if (performance.now() - sliceStart >= YIELD_SLICE_MS) {
				await yieldToEventLoop();
				sliceStart = performance.now();
			}
			const { done, value } = await source.next();
			if (done) break;
			const chunk = value.byteLength;
			inflated += chunk;
			const entryOver = inflated > budget.entryMax;
			const totalOver = chunk > budget.totalLeft;
			budget.totalLeft = Math.max(0, budget.totalLeft - chunk);
			if (entryOver) throw new OverBudget('entry', inflated, chunk);
			if (totalOver) throw new OverBudget('total', inflated, chunk);
			const text = decoder.decode(value, { stream: true });
			if (text) yield text;
		}
		finished = true;
		const tail = decoder.decode();
		if (tail) yield tail;
	} finally {
		// Breach, decode failure or an early `break` by the consumer: stop the
		// inflate now rather than letting it run to the end of the entry.
		if (!finished && reader) {
			try {
				await reader.cancel();
			} catch {
				// Best effort: an errored stream rejects the cancel.
			}
		}
	}
}
