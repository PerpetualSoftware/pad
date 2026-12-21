import { describe, it, expect } from 'vitest';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

describe('+layout.svelte shortcut wiring census', () => {
	it('contains no raw isMod( call after migrating to the keybinding registry', () => {
		const layoutPath = fileURLToPath(new URL('../../routes/+layout.svelte', import.meta.url));
		const source = readFileSync(layoutPath, 'utf8');
		expect(source).not.toContain('isMod(');
	});
});
