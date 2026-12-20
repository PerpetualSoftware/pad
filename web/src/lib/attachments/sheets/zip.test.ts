import { afterEach, describe, expect, it, vi } from 'vitest';
import { deflateRawSync } from 'node:zlib';
import {
	OverBudget,
	ZipRefused,
	createInflateBudget,
	hasEntry,
	inflateEntry,
	readZipDirectory,
	type InflateBudget,
	type ZipDirectory,
	type ZipRefusalReason
} from './zip';
import { SHEET_INFLATE_ENTRY_MAX, SHEET_INFLATE_TOTAL_MAX } from '../display';
import { buildZip, cfbBytes, type FixtureEntry } from './zipFixture.testutil';

// TASK-4076: the zip directory reader and the bounded inflate under the sheet
// preview. Every archive is built in-test (zipFixture.testutil.ts).

const MiB = 1 << 20;

async function readAll(dir: ZipDirectory, name: string, budget: InflateBudget): Promise<string> {
	let out = '';
	for await (const chunk of inflateEntry(dir, name, budget)) out += chunk;
	return out;
}

function refusal(fn: () => unknown): ZipRefusalReason {
	try {
		fn();
	} catch (e) {
		expect(e).toBeInstanceOf(ZipRefused);
		return (e as ZipRefused).reason;
	}
	throw new Error('expected a ZipRefused, nothing was thrown');
}

async function asyncFailure(p: Promise<unknown>): Promise<unknown> {
	try {
		await p;
	} catch (e) {
		return e;
	}
	throw new Error('expected a rejection, the read completed');
}

function dirOf(entries: FixtureEntry[]): ZipDirectory {
	return readZipDirectory(buildZip(entries));
}

const zeros = (n: number) => new Uint8Array(n);

describe('readZipDirectory + inflateEntry: well-formed archives', () => {
	it('round-trips a stored entry and a deflated entry', async () => {
		const dir = dirOf([
			{ name: 'mimetype', data: 'application/vnd.oasis.opendocument.spreadsheet', method: 0 },
			{ name: 'content.xml', data: '<a>héllo ✓</a>' }
		]);
		expect(dir.entries.map((e) => e.name)).toEqual(['mimetype', 'content.xml']);
		const budget = createInflateBudget();
		expect(await readAll(dir, 'mimetype', budget)).toBe('application/vnd.oasis.opendocument.spreadsheet');
		expect(await readAll(dir, 'content.xml', budget)).toBe('<a>héllo ✓</a>');
	});

	it('decodes multi-byte UTF-8 that straddles inflate chunk boundaries', async () => {
		// Large enough to come out of the inflater in many chunks; every code point
		// is 2-4 bytes, so a naive per-chunk decode would mangle some of them.
		const text = 'é✓😀'.repeat(200_000);
		const dir = dirOf([{ name: 'big.xml', data: text }]);
		expect(await readAll(dir, 'big.xml', createInflateBudget())).toBe(text);
	});

	it('round-trips a large stored entry, charged like a deflated one', async () => {
		const plain = 'x'.repeat(3 * MiB);
		const dir = dirOf([{ name: 's.xml', data: plain, method: 0 }]);
		const budget = createInflateBudget();
		expect(await readAll(dir, 's.xml', budget)).toBe(plain);
		expect(budget.totalLeft).toBe(SHEET_INFLATE_TOTAL_MAX - 3 * MiB);
	});

	it('charges the shared budget with the bytes inflated', async () => {
		const dir = dirOf([
			{ name: 'a', data: 'a'.repeat(1000) },
			{ name: 'b', data: 'b'.repeat(500) }
		]);
		const budget = createInflateBudget();
		await readAll(dir, 'a', budget);
		await readAll(dir, 'b', budget);
		expect(budget.totalLeft).toBe(SHEET_INFLATE_TOTAL_MAX - 1500);
		expect(budget.entryMax).toBe(SHEET_INFLATE_ENTRY_MAX);
	});

	it('looks names up ASCII-case-insensitively (OPC part names)', async () => {
		const dir = dirOf([{ name: 'xl/Workbook.xml', data: '<w/>' }]);
		expect(hasEntry(dir, 'XL/workbook.XML')).toBe(true);
		expect(hasEntry(dir, 'xl/other.xml')).toBe(false);
		expect(await readAll(dir, 'xl/workbook.xml', createInflateBudget())).toBe('<w/>');
	});

	it('refuses a name that is not in the archive', async () => {
		const dir = dirOf([{ name: 'a', data: 'a' }]);
		const err = await asyncFailure(readAll(dir, 'b', createInflateBudget()));
		expect(err).toBeInstanceOf(ZipRefused);
		expect((err as ZipRefused).reason).toBe('not-found');
	});

	it('accepts an archive comment after the EOCD', () => {
		const bytes = buildZip([{ name: 'a', data: 'a' }], { comment: new TextEncoder().encode('hi') });
		expect(readZipDirectory(bytes).entries).toHaveLength(1);
	});

	it('accepts exactly 4096 entries', () => {
		const entries: FixtureEntry[] = Array.from({ length: 4096 }, (_, i) => ({ name: `e${i}`, method: 0 }));
		expect(readZipDirectory(buildZip(entries)).entries).toHaveLength(4096);
	});

	it('stops early when the consumer stops, without throwing', async () => {
		const dir = dirOf([{ name: 'a', data: 'z'.repeat(4 * MiB) }]);
		const budget = createInflateBudget();
		for await (const chunk of inflateEntry(dir, 'a', budget)) {
			expect(chunk.length).toBeGreaterThan(0);
			break;
		}
		expect(budget.totalLeft).toBeGreaterThan(SHEET_INFLATE_TOTAL_MAX - 4 * MiB);
	});
});

describe('readZipDirectory: structural refusals', () => {
	it('no EOCD', () => {
		expect(refusal(() => readZipDirectory(buildZip([{ name: 'a', data: 'a' }], { omitEocd: true })))).toBe(
			'no-eocd'
		);
	});

	it('empty input', () => {
		expect(refusal(() => readZipDirectory(new Uint8Array(0)))).toBe('no-eocd');
	});

	it('CFB magic (an encrypted .xlsx) is reported as encrypted', () => {
		expect(refusal(() => readZipDirectory(cfbBytes()))).toBe('encrypted');
	});

	it('the encrypted flag on an entry', () => {
		expect(refusal(() => dirOf([{ name: 'a', data: 'a', flags: 0x1 }]))).toBe('encrypted');
	});

	it.each([12, 99])('compression method %i', (method) => {
		expect(refusal(() => dirOf([{ name: 'a', data: 'a', method, raw: new Uint8Array([1, 2, 3]) }]))).toBe(
			'unsupported-method'
		);
	});

	it('a ZIP64 end-of-central-directory locator', () => {
		expect(refusal(() => readZipDirectory(buildZip([{ name: 'a', data: 'a' }], { zip64Locator: true })))).toBe(
			'zip64'
		);
	});

	it('a ZIP64 marker in an entry size', () => {
		expect(refusal(() => dirOf([{ name: 'a', data: 'a', declaredUncompressed: 0xffffffff }]))).toBe('zip64');
	});

	it('a ZIP64 marker in an entry offset', () => {
		expect(refusal(() => dirOf([{ name: 'a', data: 'a', localHeaderOffset: 0xffffffff }]))).toBe('zip64');
	});

	it('a ZIP64 marker in the EOCD entry count', () => {
		expect(
			refusal(() => readZipDirectory(buildZip([{ name: 'a', data: 'a' }], { eocdCount: 0xffff, eocdDiskCount: 0xffff })))
		).toBe('zip64');
	});

	it('a ZIP64 marker in the EOCD central directory offset', () => {
		expect(refusal(() => readZipDirectory(buildZip([{ name: 'a', data: 'a' }], { eocdCdOffset: 0xffffffff })))).toBe(
			'zip64'
		);
	});

	it('a multi-disk archive', () => {
		expect(refusal(() => readZipDirectory(buildZip([{ name: 'a', data: 'a' }], { diskNumber: 1, cdDisk: 1 })))).toBe(
			'multi-disk'
		);
		expect(refusal(() => dirOf([{ name: 'a', data: 'a', diskStart: 1 }]))).toBe('multi-disk');
	});

	it('more than 4096 entries', () => {
		const entries: FixtureEntry[] = Array.from({ length: 4097 }, (_, i) => ({ name: `e${i}`, method: 0 }));
		expect(refusal(() => readZipDirectory(buildZip(entries)))).toBe('too-many-entries');
	});

	it('EOCD count disagrees with the central directory records', () => {
		const entries: FixtureEntry[] = [
			{ name: 'a', data: 'a' },
			{ name: 'b', data: 'b' }
		];
		expect(refusal(() => readZipDirectory(buildZip(entries, { eocdCount: 3 })))).toBe('count-mismatch');
		expect(refusal(() => readZipDirectory(buildZip(entries, { eocdCount: 1 })))).toBe('count-mismatch');
	});

	it('central directory out of bounds', () => {
		const bytes = buildZip([{ name: 'a', data: 'a' }]);
		expect(refusal(() => readZipDirectory(buildZip([{ name: 'a', data: 'a' }], { eocdCdOffset: bytes.length })))).toBe(
			'cd-out-of-bounds'
		);
		expect(refusal(() => readZipDirectory(buildZip([{ name: 'a', data: 'a' }], { eocdCdSize: 1000 })))).toBe(
			'cd-out-of-bounds'
		);
	});

	it('a bad central directory record signature', () => {
		expect(refusal(() => dirOf([{ name: 'a', data: 'a', cdSignature: 0x12345678 }]))).toBe('bad-cd-signature');
	});

	it('a local header offset outside the file', () => {
		expect(refusal(() => dirOf([{ name: 'a', data: 'a', localHeaderOffset: 0x7fffffff }]))).toBe('local-out-of-bounds');
	});

	it('a local header offset that lands inside the central directory', () => {
		const bytes = buildZip([{ name: 'a', data: 'a' }]);
		// The CD starts right after the only entry's local header and data.
		const cdOffset = 30 + 1 + deflateRawSync(new TextEncoder().encode('a')).byteLength;
		expect(bytes.length).toBeGreaterThan(cdOffset);
		expect(refusal(() => dirOf([{ name: 'a', data: 'a', localHeaderOffset: cdOffset }]))).toBe('local-out-of-bounds');
	});

	it('a bad local header signature', () => {
		expect(refusal(() => dirOf([{ name: 'a', data: 'a', localSignature: 0x0 }]))).toBe('bad-local-signature');
	});

	it('entry data running past the start of the central directory', () => {
		expect(refusal(() => dirOf([{ name: 'a', data: 'a', declaredCompressed: 10_000 }]))).toBe('data-out-of-bounds');
	});

	it('a stored entry whose compressed and uncompressed sizes differ', () => {
		expect(refusal(() => dirOf([{ name: 'a', data: 'abc', method: 0, declaredUncompressed: 2 }]))).toBe(
			'stored-size-mismatch'
		);
	});

	it('two records sharing one local header (the overlapping-entry bomb)', () => {
		const payload = 'x'.repeat(1000);
		expect(
			refusal(() =>
				dirOf([
					{ name: 'a', data: payload },
					{ name: 'b', data: payload, noLocal: true, sharesLocalHeaderOf: 0 }
				])
			)
		).toBe('overlap');
	});

	it('entry data overlapping the next entry', () => {
		expect(
			refusal(() =>
				dirOf([
					{ name: 'a', data: 'aaaa', method: 0, declaredCompressed: 10, declaredUncompressed: 10 },
					{ name: 'b', data: 'bbbb', method: 0 }
				])
			)
		).toBe('overlap');
	});

	it('a duplicate exact name', () => {
		expect(
			refusal(() =>
				dirOf([
					{ name: 'xl/workbook.xml', data: '<a/>' },
					{ name: 'xl/workbook.xml', data: '<b/>' }
				])
			)
		).toBe('duplicate-name');
	});

	it('a duplicate name differing only in ASCII case', () => {
		expect(
			refusal(() =>
				dirOf([
					{ name: 'xl/workbook.xml', data: '<a/>' },
					{ name: 'XL/Workbook.XML', data: '<b/>' }
				])
			)
		).toBe('duplicate-name');
	});
});

describe('inflateEntry: corrupt data and browser support', () => {
	afterEach(() => {
		vi.unstubAllGlobals();
	});

	it('refuses a deflate stream that does not decode', async () => {
		const dir = dirOf([{ name: 'a', raw: new Uint8Array([0xff, 0xff, 0xff, 0xff, 0xff]), data: 'abc' }]);
		const err = await asyncFailure(readAll(dir, 'a', createInflateBudget()));
		expect(err).toBeInstanceOf(ZipRefused);
		expect((err as ZipRefused).reason).toBe('corrupt');
	});

	it('refuses as inflate-unavailable when DecompressionStream is missing', async () => {
		const dir = dirOf([{ name: 'a', data: 'abc' }]);
		vi.stubGlobal('DecompressionStream', undefined);
		const err = await asyncFailure(readAll(dir, 'a', createInflateBudget()));
		expect(err).toBeInstanceOf(ZipRefused);
		expect((err as ZipRefused).reason).toBe('inflate-unavailable');
	});
});

describe('inflateEntry: decompression bombs', () => {
	// 20 MiB of zeros deflates to about 20 KiB.
	const bomb = zeros(20 * MiB);

	it('ratio bomb with an honest declared size is refused before inflating', async () => {
		const dir = dirOf([{ name: 'bomb', data: bomb }]);
		expect(dir.entries[0].compressedSize).toBeLessThan(64 * 1024);
		const err = await asyncFailure(readAll(dir, 'bomb', createInflateBudget()));
		expect(err).toBeInstanceOf(OverBudget);
		expect((err as OverBudget).scope).toBe('entry');
		expect((err as OverBudget).inflated).toBe(0);
	});

	it('ratio bomb whose CD declares 100 bytes still aborts at the entry cap', async () => {
		const dir = dirOf([{ name: 'bomb', data: bomb, declaredUncompressed: 100 }]);
		const budget = createInflateBudget();
		const err = await asyncFailure(readAll(dir, 'bomb', budget));
		expect(err).toBeInstanceOf(OverBudget);
		const ob = err as OverBudget;
		expect(ob.scope).toBe('entry');
		// Read past the cap by at most the one chunk that crossed it.
		expect(ob.inflated).toBeGreaterThan(SHEET_INFLATE_ENTRY_MAX);
		expect(ob.inflated - ob.chunk).toBeLessThanOrEqual(SHEET_INFLATE_ENTRY_MAX);
		expect(ob.chunk).toBeLessThanOrEqual(MiB);
		expect(ob.inflated).toBeLessThan(20 * MiB);
	});

	it('a stored entry over the entry cap is refused', async () => {
		// A stored entry cannot lie about its size (the two sizes must match, see
		// stored-size-mismatch), so its declared size refuses it early.
		const dir = dirOf([{ name: 's', data: zeros(SHEET_INFLATE_ENTRY_MAX + MiB), method: 0 }]);
		const err = await asyncFailure(readAll(dir, 's', createInflateBudget()));
		expect(err).toBeInstanceOf(OverBudget);
		expect((err as OverBudget).scope).toBe('entry');
	});

	// Each entry under the entry cap, two under the total, three over it.
	const part = 4 * MiB;
	it('three honest 4 MiB entries: the third is refused by the 10 MiB total', async () => {
		expect(part).toBeLessThanOrEqual(SHEET_INFLATE_ENTRY_MAX);
		expect(2 * part).toBeLessThan(SHEET_INFLATE_TOTAL_MAX);
		expect(3 * part).toBeGreaterThan(SHEET_INFLATE_TOTAL_MAX);
		const four = zeros(part);
		const dir = dirOf([
			{ name: 'a', data: four },
			{ name: 'b', data: four },
			{ name: 'c', data: four }
		]);
		const budget = createInflateBudget();
		await readAll(dir, 'a', budget);
		await readAll(dir, 'b', budget);
		expect(budget.totalLeft).toBe(SHEET_INFLATE_TOTAL_MAX - 2 * part);
		const err = await asyncFailure(readAll(dir, 'c', budget));
		expect(err).toBeInstanceOf(OverBudget);
		expect((err as OverBudget).scope).toBe('total');
	});

	it('three 4 MiB entries declaring 100 bytes each: the stream trips the total', async () => {
		const four = zeros(part);
		const dir = dirOf([
			{ name: 'a', data: four, declaredUncompressed: 100 },
			{ name: 'b', data: four, declaredUncompressed: 100 },
			{ name: 'c', data: four, declaredUncompressed: 100 }
		]);
		const budget = createInflateBudget();
		await readAll(dir, 'a', budget);
		await readAll(dir, 'b', budget);
		const err = await asyncFailure(readAll(dir, 'c', budget));
		expect(err).toBeInstanceOf(OverBudget);
		const ob = err as OverBudget;
		expect(ob.scope).toBe('total');
		expect(ob.inflated).toBeGreaterThan(SHEET_INFLATE_TOTAL_MAX - 2 * part);
		expect(ob.inflated - ob.chunk).toBeLessThanOrEqual(SHEET_INFLATE_TOTAL_MAX - 2 * part);
		expect(budget.totalLeft).toBe(0);
	});

	it('a spent budget refuses every later read', async () => {
		const dir = dirOf([
			{ name: 'bomb', data: bomb, declaredUncompressed: 100 },
			{ name: 'small', data: 'ok' }
		]);
		const budget = createInflateBudget(SHEET_INFLATE_ENTRY_MAX, 1 * MiB);
		const first = await asyncFailure(readAll(dir, 'bomb', budget));
		expect((first as OverBudget).scope).toBe('total');
		const second = await asyncFailure(readAll(dir, 'small', budget));
		expect(second).toBeInstanceOf(OverBudget);
		expect((second as OverBudget).scope).toBe('total');
	});
});

// TASK-4076 benchmark: DecompressionStream reads settle as microtasks, so a
// consumer that only awaits them never lets the event loop run, and a 16 MiB
// entry inflated and scanned as ONE task (about 1 s on desktop Chromium). The
// inflate must hand the event loop a turn once a slice of work has run.
describe('inflateEntry: yields to the event loop', () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it('lets a queued task run between chunks once the slice is spent', async () => {
		// Each clock read advances past the slice, so every chunk is a slice.
		let t = 0;
		vi.spyOn(performance, 'now').mockImplementation(() => (t += 100));
		const dir = dirOf([{ name: 'a', data: 'q'.repeat(2 * MiB), method: 0 }]);
		let ranAt = -1;
		let chunks = 0;
		setTimeout(() => (ranAt = chunks), 0);
		// Wait on real wall time (performance.now is mocked above) so the timer is
		// already due when the first MessageChannel yield returns to the event loop.
		const queuedAt = Date.now();
		while (Date.now() - queuedAt < 5) {
			// busy-wait until the timer is due
		}
		for await (const chunk of inflateEntry(dir, 'a', createInflateBudget())) if (chunk.length > 0) chunks++;
		expect(chunks).toBeGreaterThan(4);
		expect(ranAt, 'the queued task ran before the entry finished').toBeGreaterThanOrEqual(0);
		expect(ranAt).toBeLessThan(chunks);
	});

	it('does not yield while the slice lasts', async () => {
		vi.spyOn(performance, 'now').mockReturnValue(0);
		const dir = dirOf([{ name: 'a', data: 'q'.repeat(2 * MiB), method: 0 }]);
		let ranAt = -1;
		let chunks = 0;
		setTimeout(() => (ranAt = chunks), 0);
		for await (const chunk of inflateEntry(dir, 'a', createInflateBudget())) if (chunk.length > 0) chunks++;
		expect(ranAt).toBe(-1);
	});
});

