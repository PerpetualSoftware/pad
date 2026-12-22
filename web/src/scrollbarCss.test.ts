// The app-wide scrollbar styling in app.css, read from the source.
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { expect, it } from 'vitest';

const css = readFileSync(resolve(__dirname, 'app.css'), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '');

it('styles scrollbars for mouse devices only', () => {
	const mouse = css.match(/@media \(hover: hover\) and \(pointer: fine\) \{([\s\S]*?)\n\}/)?.[1] ?? '';
	expect(mouse.match(/::-webkit-scrollbar/g)).toHaveLength(3);
	expect(css.match(/::-webkit-scrollbar/g)).toHaveLength(3);
});
