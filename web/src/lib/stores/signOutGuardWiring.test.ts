import { describe, it, expect } from 'vitest';
import { readFileSync } from 'node:fs';
import { execSync } from 'node:child_process';

// BUG-3571 wiring: every sign-out control asks first, and the open item stands
// down its teardown save and unload prompt during a confirmed discard. The
// population is found by search, not listed by hand, so a sixth sign-out
// control without the ask fails here.
describe('BUG-3571: sign-out wiring', () => {
	const sites = execSync("grep -rl --include=*.svelte 'api.auth.logout()' src", { encoding: 'utf8' })
		.trim()
		.split('\n')
		.filter(Boolean);

	it('finds the sign-out controls (vantage point)', () => {
		expect(sites.length).toBeGreaterThanOrEqual(5);
	});

	for (const file of sites) {
		it(`${file} asks confirmSignOut() before api.auth.logout()`, () => {
			const src = readFileSync(file, 'utf8');
			const ask = src.indexOf('await confirmSignOut()');
			const logout = src.indexOf('api.auth.logout()');
			expect(ask, 'asks first').toBeGreaterThan(-1);
			expect(ask).toBeLessThan(logout);
		});

		// #2041: a logout that rejects resets the discard
		// only if it runs through signOutLogout. Every call, not just the first.
		it(`${file} logs out only through signOutLogout()`, () => {
			const src = readFileSync(file, 'utf8');
			const all = src.split('api.auth.logout()').length - 1;
			const wrapped = src.split('signOutLogout(() => api.auth.logout())').length - 1;
			expect(all, 'PREMISE: a logout call').toBeGreaterThan(0);
			expect(wrapped).toBe(all);
		});
	}

	it('ItemDetail registers the guard and stands down its teardown and unload prompt', () => {
		const src = readFileSync('src/lib/components/items/ItemDetail.svelte', 'utf8');
		expect(src).toContain('registerSignOutGuard({');
		const teardown = src.slice(src.indexOf('function runTeardownFlush(): void {'));
		expect(teardown.slice(0, 400)).toContain('if (signOutDiscarding()) return;');
		const unload = src.slice(src.indexOf('const onBeforeUnload = (event: BeforeUnloadEvent) => {'));
		expect(unload.slice(0, 1600)).toContain('if (signOutDiscarding()) return;');
	});

	// BUG-3571 part 2: the keep is wired where the text stops being savable.
	it('ItemDetail keeps the previous user\'s text FIRST in its identity listener', () => {
		const src = readFileSync('src/lib/components/items/ItemDetail.svelte', 'utf8');
		const listener = src.slice(src.indexOf('authStore.onIdentityChange((previousUserId) => {'));
		const keep = listener.indexOf('if (previousUserId) keepAtRiskText(previousUserId);');
		expect(keep, 'keeps on an identity change').toBeGreaterThan(-1);
		expect(keep).toBeLessThan(listener.indexOf('activeCollabContext.retired = true'));
		expect(keep).toBeLessThan(listener.indexOf('loadData()'));
	});

	it('ItemDetail registers a session-expiry keeper for the signed-in user', () => {
		const src = readFileSync('src/lib/components/items/ItemDetail.svelte', 'utf8');
		expect(src).toContain('registerSessionExpiryKeeper(() => keepAtRiskText(authStore.userId))');
		const fn = src.slice(src.indexOf('function keepAtRiskText(userId: string, richAtRisk = (p: CollabProvider): boolean => p.editsAtRiskOnClose): void {'));
		const body = fn.slice(0, fn.indexOf('\n\t}\n'));
		expect(body).toContain('signOutDiscarding()');
		expect(body).toContain('collabFlusher.snapshot(ctx)');
	});

	it('the root layout sweeps expired kept drafts at boot', () => {
		const src = readFileSync('src/routes/+layout.svelte', 'utf8');
		expect(src).toMatch(/onMount\(async \(\) => \{\s*(\/\/[^\n]*\n\s*)*sweepExpiredRefusedRawDrafts\(\);/);
	});
});
