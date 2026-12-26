import { createHash, randomBytes, randomUUID } from 'node:crypto';
import { existsSync } from 'node:fs';
import { DatabaseSync } from 'node:sqlite';
import { test, expect } from './fixtures';
import { CHAT_USER_PASSWORD, createChatUser } from './lib/chat-users';
import { E2E_DB_PATH } from './lib/data-dir';

/**
 * BUG-5372: an emailed verification link opened while signed out offers sign-in
 * and returns to the same link afterwards, where the token verifies the account.
 *
 * The e2e server sends no email, so the account's token row is written to its
 * SQLite file in the shape CreateEmailVerification stores (a SHA-256 hash of
 * the token). The server answers every verify request itself.
 */
function issueVerificationToken(email: string): string {
	const token = `padver_${randomBytes(32).toString('hex')}`;
	const stamp = (ms: number) => new Date(ms).toISOString().replace(/\.\d+Z$/, 'Z');
	const db = new DatabaseSync(E2E_DB_PATH);
	try {
		db.exec('PRAGMA busy_timeout = 5000');
		const user = db.prepare('SELECT id FROM users WHERE email = ?').get(email) as { id: string };
		db.prepare('UPDATE users SET email_verified_at = NULL WHERE id = ?').run(user.id);
		db.prepare(
			'INSERT INTO email_verification_tokens (id, user_id, token_hash, expires_at, created_at) VALUES (?, ?, ?, ?, ?)'
		).run(
			randomUUID(),
			user.id,
			createHash('sha256').update(token).digest('hex'),
			stamp(Date.now() + 60 * 60 * 1000),
			stamp(Date.now())
		);
	} finally {
		db.close();
	}
	return token;
}

test.describe('BUG-5372: a verification link opened while signed out', () => {
	test.beforeEach(({}, testInfo) => {
		test.skip(testInfo.project.name !== 'desktop-chromium', 'one project is enough for a redirect');
		test.skip(!existsSync(E2E_DB_PATH), 'writes the token row in the server SQLite file');
	});

	test('keeps its token through sign-in and then verifies', async ({ browser, baseURL }) => {
		const user = await createChatUser('verify');
		const token = issueVerificationToken(user.email);
		const path = `/verify-email/${token}`;
		const ctx = await browser.newContext({ baseURL, storageState: { cookies: [], origins: [] } });
		const page = await ctx.newPage();
		const isVerify = (url: string) => new URL(url).pathname === '/api/v1/auth/verify-email';
		// The page's own path and the token it sent, for each verify request.
		const sent: { from: string; token: string }[] = [];
		page.on('request', (r) => {
			if (isVerify(r.url())) sent.push({ from: new URL(page.url()).pathname, token: r.postDataJSON().token });
		});
		try {
			await page.goto(path);
			const signIn = page.getByRole('link', { name: 'Sign in to verify' });
			await expect(signIn).toBeVisible();
			expect(new URL(page.url()).pathname).toBe(path);
			expect(sent).toEqual([{ from: path, token }]);

			await signIn.click();
			await page.locator('#login-email').fill(user.email);
			await page.locator('#login-password').fill(CHAT_USER_PASSWORD);
			const verified = page.waitForResponse((r) => isVerify(r.url()));
			await page.locator('form button[type="submit"]').last().click();

			expect((await verified).status()).toBe(200);
			expect(sent).toEqual([{ from: path, token }, { from: path, token }]);
			// A verified link continues to the home page.
			await expect.poll(() => new URL(page.url()).pathname).toBe('/');
		} finally {
			await ctx.close();
		}
	});
});
