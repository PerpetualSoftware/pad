import adapter from '@sveltejs/adapter-static';
import { sveltekit } from '@sveltejs/kit/vite';
import { defineConfig, type Plugin } from 'vite';
import { execFileSync } from 'node:child_process';
import { readdirSync, readFileSync, writeFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import {
	PDFJS_CMAP_DIR, PDFJS_FALLBACK_DIR, PDFJS_FALLBACK_FILES, PDFJS_STANDARD_FONT_DIR
} from './src/lib/attachments/pdfjsAssets.ts';
import { BUILD_SOURCE_FILE, buildSourceStamp } from './src/lib/build/buildSourceStamp';
import { dynamicCompileOptions } from './svelteCompileOptions.ts';

const WEB_DIR = fileURLToPath(new URL('.', import.meta.url));

// Stamp the bundle with where it was built from (TASK-3233); see
// buildSourceStamp.ts. Build only: the dev server never needs it.
function buildSource(): Plugin {
	return {
		name: 'pad-build-source',
		apply: 'build',
		buildStart() {
			const stamp = buildSourceStamp((args) =>
				execFileSync('git', args, { cwd: WEB_DIR, encoding: 'utf8', stdio: ['ignore', 'pipe', 'ignore'] })
			);
			writeFileSync(new URL(`./static/${BUILD_SOURCE_FILE}`, import.meta.url), JSON.stringify(stamp) + '\n');
		}
	};
}

// pdf.js assembles these URLs at runtime. Build and dev share a fixed list of
// public paths for the two JS decoder fallbacks and both complete data directories,
// including licenses. Request text is only ever a lookup key.
function pdfjsAssets(): Plugin {
	const files = new Map<string, URL>();
	function include(dir: string, path: string, names?: readonly string[]) {
		const root = new URL(`./node_modules/pdfjs-dist/${dir}/`, import.meta.url);
		for (const name of names ?? readdirSync(root)) files.set(path + name, new URL(name, root));
	}
	include('wasm', PDFJS_FALLBACK_DIR, PDFJS_FALLBACK_FILES);
	include('cmaps', PDFJS_CMAP_DIR);
	include('standard_fonts', PDFJS_STANDARD_FONT_DIR);

	return {
		name: 'pad-pdfjs-assets',
		generateBundle() {
			for (const [path, file] of files) {
				this.emitFile({ type: 'asset', fileName: path.slice(1), source: readFileSync(file) });
			}
		},
		configureServer(server) {
			server.middlewares.use((req, res, next) => {
				const file = files.get((req.url ?? '').split('?')[0]);
				if (!file) return next();
				res.setHeader('Content-Type', file.pathname.endsWith('.js') ? 'text/javascript' : 'application/octet-stream');
				res.end(readFileSync(file));
			});
		}
	};
}

export default defineConfig({
	plugins: [
		buildSource(),
		pdfjsAssets(),
		// The SvelteKit and Svelte config, here rather than in svelte.config.js
		// (TASK-3423; SvelteKit 3 refuses that file). Kit's own keys (adapter)
		// stay with kit; the rest, dynamicCompileOptions, is forwarded to
		// vite-plugin-svelte.
		sveltekit({
			adapter: adapter({
				pages: 'build',
				assets: 'build',
				fallback: 'index.html'
			}),
			// SvelteKit 3 removed the built-in `$lib`; this keeps it (TASK-3423).
			alias: { $lib: 'src/lib' },
			dynamicCompileOptions
		})
	],
	server: {
		proxy: {
			'/api': {
				target: 'http://127.0.0.1:7777',
				changeOrigin: true
			}
		}
	}
});
