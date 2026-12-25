/** One header parameter: `; name="quoted"` or `; name=token`. */
const PARAM = /(?:^|;)\s*([^\s=;"]+)\s*=\s*(?:"((?:[^"\\]|\\.)*)"|([^;]*))/g;

/**
 * Pull the filename out of a Content-Disposition header value. Handles both
 * the RFC 5987 extended `filename*=charset'lang'value` form (preferred when
 * present) and the plain quoted/unquoted `filename="..."` form. Returns null
 * when no filename is present so the caller can fall back to its own default.
 *
 * Parameters are read one after another, so a `;` or a `filename*=` INSIDE a
 * quoted name is part of that name.
 */
export function parseContentDispositionFilename(disposition: string | null | undefined): string | null {
	let plain: string | null = null;
	let extended: string | null = null;
	for (const [, name, quoted, token] of (disposition ?? '').matchAll(PARAM)) {
		// A quote that never closes is read as a token, less the quote.
		const value = quoted?.replace(/\\(.)/g, '$1') ?? token.trim().replace(/^"|"$/g, '');
		const key = name.toLowerCase();
		if (key === 'filename') plain ??= value;
		else if (key === 'filename*') extended ??= decodeExtended(value);
	}
	return extended || plain || null;
}

/**
 * `<charset>'<lang>'<percent-encoded-value>`, e.g. `UTF-8'en'r%C3%A9sum%C3%A9.md`:
 * the value is what follows the second `'` (it cannot hold a bare one), or all of
 * it when that prefix is missing. Null when the percent-encoding is malformed.
 */
function decodeExtended(raw: string): string | null {
	const second = raw.indexOf("'", raw.indexOf("'") + 1);
	try {
		return decodeURIComponent(raw.slice(second + 1));
	} catch {
		return null;
	}
}
