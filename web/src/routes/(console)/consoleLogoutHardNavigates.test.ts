// Node-project test (no DOM): a SOURCE guard that the console logout leaves the
// page by a HARD navigation (BUG-3005).
//
// `goto('/login')` is an SPA navigation. It leaves every client-side singleton,
// component and cache exactly where it was — which is this bug's original
// defect: the next person to sign in on this browser reads the previous user's
// data out of a tab that never went away. Account deletion in
// `(console)/settings/account/+page.svelte` has always used `window.location.href` and
// says why in its own comment; this makes the two sign-out sites agree.
//
// It is a source guard because the alternative is rendering the console layout
// to observe an assignment to `window.location`, which jsdom does not perform.
// WHAT A SOURCE GUARD CANNOT DO: it checks spellings, not behaviour — a logout
// that hard-navigates somewhere useless would still pass.
import { describe, expect, it } from 'vitest';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

function logoutBody(file: string): string {
	return functionBody(file, 'async function handleLogout()', '\n\t}');
}

function functionBody(file: string, signature: string, end: string): string {
	const src = readFileSync(resolve(__dirname, file), 'utf8').replace(/^[ \t]*\/\/.*$/gm, '');
	const start = src.indexOf(signature);
	expect(start, `${file} no longer declares ${signature}`).toBeGreaterThan(-1);
	return src.slice(start, src.indexOf(end, start));
}

describe('console sign-out', () => {
	it('hard-navigates rather than using goto', () => {
		const body = logoutBody('../../lib/components/layout/AccountSheet.svelte');
		expect(body).toContain("window.location.href = '/login'");
		expect(body).not.toContain('goto(');
	});

	it('still clears the auth store first', () => {
		// Order matters: `clear()` is what fires the identity listeners that run
		// the persistent clears, and a navigation started first can cut them off.
		// The clear is inside signOutLogout (TASK-5430), after the logout itself.
		for (const file of ['AccountSheet.svelte', 'TopBar.svelte']) {
			const body = logoutBody(`../../lib/components/layout/${file}`);
			const logout = body.indexOf('await signOutLogout(');
			expect(logout, file).toBeGreaterThan(-1);
			expect(logout, file).toBeLessThan(body.indexOf('window.location.href'));
			expect(body, file).not.toContain('authStore.clear()');
		}
		const helper = functionBody('../../lib/stores/signOutGuard.svelte.ts', 'export async function signOutLogout', '\n}');
		const loggedOut = helper.indexOf('await logout()');
		expect(loggedOut).toBeGreaterThan(-1);
		expect(helper.indexOf('authStore.clear()')).toBeGreaterThan(loggedOut);
	});

	it('account deletion still hard-navigates too — the site this one now matches', () => {
		const src = readFileSync(resolve(__dirname, './settings/account/+page.svelte'), 'utf8');
		expect(src).toContain("window.location.href = '/login'");
	});
});
