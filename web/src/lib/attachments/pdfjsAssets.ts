/**
 * pdf.js constructs asset URLs at runtime. The Vite plugin copies only the two
 * JavaScript decoder fallbacks from wasm/ plus all of cmaps/ and standard_fonts/
 * (including licenses) from the pinned pdfjs-dist package to fixed paths.
 *
 * With useWasm disabled, JPX and JBIG2 use the fallback scripts. No wasm,
 * qcms (ICC color management) or quickjs (PDF scripting) ships.
 * Prefix these paths with the page origin so worker imports and fetches
 * resolve independently of the worker's hashed asset URL.
 */
export const PDFJS_FALLBACK_DIR = '/_app/pdfjs/';
/** Packed Adobe character maps for predefined encodings. */
export const PDFJS_CMAP_DIR = '/_app/pdfjs/cmaps/';
/** Font programs for unembedded standard PDF fonts. */
export const PDFJS_STANDARD_FONT_DIR = '/_app/pdfjs/standard_fonts/';

export const PDFJS_FALLBACK_FILES: readonly string[] = [
	'openjpeg_nowasm_fallback.js',
	'jbig2_nowasm_fallback.js'
];
