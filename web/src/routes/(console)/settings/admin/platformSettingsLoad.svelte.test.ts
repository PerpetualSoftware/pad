import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { flushSync, mount, unmount, tick } from 'svelte';

/**
 * TASK-5431: a failed GET /admin/settings must not render the Email and
 * Integrations forms, because saving their empty values turns features off.
 */
const getSettings = vi.hoisted(() => vi.fn());
const patch = vi.hoisted(() => vi.fn());

vi.mock('#lib/stores/admin.svelte.ts', () => ({
	adminFetch: vi.fn((path: string) =>
		path === '/admin/settings' ? getSettings() : Promise.resolve({ free: {}, pro: {} })
	),
	adminPatch: patch,
	adminPost: vi.fn(),
	getCSRFToken: () => '',
	adminStore: { stats: { cloud_mode: true } }
}));
vi.mock('#lib/api/client.ts', () => ({
	api: {
		admin: {
			getDecisionSettings: vi.fn(() => new Promise(() => {})),
			getMCPSettings: vi.fn(() => new Promise(() => {})),
			getAppsSettings: vi.fn(() => new Promise(() => {})),
			legalNotice: { get: vi.fn(() => new Promise(() => {})) }
		}
	}
}));

const { default: SettingsPage } = await import('./instance/+page.svelte');

let host: HTMLElement;
let app: Record<string, unknown> | null = null;

async function settle() {
	for (let i = 0; i < 10; i++) await Promise.resolve();
	await tick();
	flushSync();
}
async function mountWithFailedRead() {
	getSettings.mockRejectedValueOnce(new Error('503'));
	app = mount(SettingsPage, { target: host, props: {} }) as Record<string, unknown>;
	flushSync();
	await settle();
}
const section = (title: string) =>
	[...host.querySelectorAll('section')].find(
		(s) => s.querySelector('h2')?.textContent === title
	) as HTMLElement;
const button = (root: HTMLElement, label: string) =>
	[...root.querySelectorAll('button')].find((b) => b.textContent?.trim() === label);

beforeEach(() => {
	host = document.createElement('div');
	document.body.appendChild(host);
	getSettings.mockReset();
	patch.mockReset().mockResolvedValue({});
});
afterEach(() => {
	if (app) unmount(app as never);
	app = null;
	host.remove();
});

describe('admin platform settings load', () => {
	it('a failed read shows the error and Retry in place of both forms', async () => {
		await mountWithFailedRead();
		expect(button(host, 'Save Limits'), 'limits still load').toBeTruthy();
		expect(button(host, 'Save Email Settings')).toBeUndefined();
		expect(button(host, 'Save Integrations')).toBeUndefined();
		for (const title of ['Email Configuration', 'Integrations']) {
			expect(section(title).querySelector('[role="alert"]')?.textContent).toBe('Could not load: 503');
			expect(button(section(title), 'Retry')).toBeTruthy();
		}
		expect(patch).not.toHaveBeenCalled();
	});

	it('Retry shows the stored values, and saving email leaves the masked key out', async () => {
		await mountWithFailedRead();
		getSettings.mockResolvedValueOnce({
			email_provider: 'maileroo',
			maileroo_api_key: 'abcd...wxyz',
			email_from: 'pad@example.com',
			email_from_name: 'Pad',
			webmcp_enabled: 'true',
			claude_signin: 'preview'
		});
		button(section('Email Configuration'), 'Retry')!.click();
		await settle();

		const value = (id: string) => (host.querySelector(`#${id}`) as HTMLInputElement).value;
		expect(value('email-provider')).toBe('maileroo');
		expect(value('email-api-key')).toBe('abcd...wxyz');
		expect(value('email-from')).toBe('pad@example.com');
		expect(value('email-from-name')).toBe('Pad');
		expect(value('claude-signin')).toBe('preview');
		const webmcp = section('Integrations').querySelector('input[type="checkbox"]') as HTMLInputElement;
		expect(webmcp.checked).toBe(true);
		expect(button(host, 'Save Integrations')).toBeTruthy();
		expect(host.querySelector('[role="alert"]')).toBeNull();

		button(host, 'Save Email Settings')!.click();
		await settle();
		expect(patch).toHaveBeenCalledExactlyOnceWith('/admin/settings', {
			email_provider: 'maileroo',
			email_from: 'pad@example.com',
			email_from_name: 'Pad'
		});
	});
});
