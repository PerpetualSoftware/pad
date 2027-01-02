import { expect, request as pwRequest, test, type Page } from '@playwright/test';
import { spawn, type ChildProcess } from 'node:child_process';
import { createHmac } from 'node:crypto';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { cleanupDirs, freePort, stopPad, waitFor } from './lib/real-install';

/**
 * TASK-5609: a passkey in place of the authenticator code, against a real
 * server and Chromium's virtual authenticator.
 *
 * Passkeys need https or http://localhost. The shared e2e server is addressed
 * as 127.0.0.1, where they are off, so this spec runs its own on localhost.
 */
const BINARY =
	process.env.PAD_BINARY ?? resolve(dirname(fileURLToPath(import.meta.url)), '..', '..', 'pad');
const ACCOUNT = { email: 'passkey@example.com', name: 'Dana Passkey', password: 'correct-horse-battery-staple-5609' };

/** The authenticator app's code for the 30-second step `ahead` of now. */
function totpCode(secret: string, ahead = 0): string {
	let bits = '';
	for (const char of secret.replace(/=+$/, '')) {
		bits += 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(char).toString(2).padStart(5, '0');
	}
	const key = Buffer.from((bits.match(/.{8}/g) ?? []).map((byte) => parseInt(byte, 2)));
	const counter = Buffer.alloc(8);
	counter.writeBigUInt64BE(BigInt(Math.floor(Date.now() / 30_000) + ahead));
	const mac = createHmac('sha1', key).update(counter).digest();
	const value = mac.readUInt32BE(mac[mac.length - 1] & 0xf) & 0x7fffffff;
	return String(value % 1_000_000).padStart(6, '0');
}

async function submitPassword(page: Page) {
	await page.goto('/login');
	await page.getByLabel('Email', { exact: true }).fill(ACCOUNT.email);
	await page.getByLabel('Password', { exact: true }).fill(ACCOUNT.password);
	await page.getByRole('button', { name: 'Sign in', exact: true }).click();
}

test.describe('TASK-5609: passkey sign-in', () => {
	let child: ChildProcess | undefined;
	let dataDir = '';
	let origin = '';
	let secret = '';

	test.beforeAll(async ({}, info) => {
		if (info.project.name !== 'desktop-chromium') return;
		const port = await freePort();
		origin = `http://localhost:${port}`;
		dataDir = mkdtempSync(join(tmpdir(), 'pad-e2e-passkey-'));
		child = spawn(BINARY, ['server', 'start'], {
			stdio: ['ignore', 'inherit', 'inherit'],
			env: {
				...process.env,
				HOME: dataDir,
				PAD_HOST: '127.0.0.1',
				PAD_PORT: String(port),
				PAD_DATA_DIR: dataDir,
				PAD_URL: origin,
				PAD_DISABLE_RATE_LIMITS: '1',
				PAD_LOG_LEVEL: 'warn'
			}
		});
		let failure = '';
		child.on('error', (err) => (failure = `pad did not start: ${err.message}`));
		child.on('exit', (code, signal) => (failure ||= `pad exited early (code ${code}, signal ${signal})`));

		// Node may resolve localhost to ::1, and the server listens on 127.0.0.1.
		const api = await pwRequest.newContext({ baseURL: `http://127.0.0.1:${port}` });
		try {
			await waitFor('pad on localhost', async () => {
				if (failure) throw new Error(failure);
				return (await api.get('/api/v1/health').catch(() => null))?.ok();
			});
			// Turn on two-factor authentication, which a passkey stands beside.
			const post = async (path: string, data?: unknown, headers?: Record<string, string>) => {
				const resp = await api.post(`/api/v1/auth/${path}`, { data, headers });
				expect(resp.ok(), `${path}: ${await resp.text()}`).toBeTruthy();
				return resp.json();
			};
			await post('bootstrap', ACCOUNT);
			await post('login', { email: ACCOUNT.email, password: ACCOUNT.password });
			const csrf = (await api.storageState()).cookies.find((c) => c.name === 'pad_csrf')?.value ?? '';
			const headers = { 'X-CSRF-Token': csrf };
			await post('step-up/verify', { password: ACCOUNT.password }, headers);
			({ secret } = await post('2fa/setup', {}, headers));
			await post('2fa/verify', { secret, code: totpCode(secret) }, headers);
		} finally {
			await api.dispose();
		}
		// A sign-in in the same second as the enrollment counts as older than it.
		await new Promise((done) => setTimeout(done, 1100));
	});

	test.afterAll(async () => {
		await stopPad(child);
		if (dataDir) cleanupDirs(dataDir);
	});

	test('a code sign-in offers a passkey, and the next sign-in uses it', async ({ browser }, info) => {
		test.skip(info.project.name !== 'desktop-chromium', 'one server per run: the desktop project drives it');
		const context = await browser.newContext({ baseURL: origin });
		try {
			const page = await context.newPage();
			const cdp = await context.newCDPSession(page);
			await cdp.send('WebAuthn.enable');
			await cdp.send('WebAuthn.addVirtualAuthenticator', {
				options: {
					protocol: 'ctap2',
					transport: 'internal',
					hasResidentKey: true,
					hasUserVerification: true,
					isUserVerified: true,
					automaticPresenceSimulation: true
				}
			});

			// The enrollment used up the current code, so this sends the next one.
			await submitPassword(page);
			await page.getByLabel('Authentication code').fill(totpCode(secret, 1));
			await expect(page.getByText('Use a passkey next time?')).toBeVisible();
			await page.getByRole('button', { name: 'Add a passkey' }).click();
			await expect(page.getByText('Passkey added.')).toBeVisible();
			await expect(page).not.toHaveURL(/\/login/);

			const signedOut = await page.evaluate(async () => {
				const csrf = document.cookie.match(/(?:^|;\s*)pad_csrf=([^;]+)/)?.[1] ?? '';
				return (await fetch('/api/v1/auth/logout', { method: 'POST', headers: { 'X-CSRF-Token': csrf } })).ok;
			});
			expect(signedOut).toBe(true);

			// The prompt opens by itself and the authenticator answers it.
			const verified = page.waitForRequest((r) => r.url().endsWith('/auth/2fa/login-verify'));
			await submitPassword(page);
			const body = (await verified).postDataJSON() as Record<string, unknown>;
			expect(body.passkey).toBeTruthy();
			expect(body.code).toBeUndefined();
			await expect(page).not.toHaveURL(/\/login/);
			await expect(page.getByText('Use a passkey next time?')).toHaveCount(0);
		} finally {
			await context.close();
		}
	});
});
