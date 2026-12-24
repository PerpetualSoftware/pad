import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { flushSync, mount, unmount, tick } from 'svelte';

/**
 * TASK-3868: a key revoked because someone reported it as exposed writes a
 * token_revoked row with via=exposure_report. Both admin surfaces name that
 * cause; an ordinary revoke keeps its old wording.
 */
const adminFetchMock = vi.hoisted(() => vi.fn<(path: string) => Promise<unknown>>());

vi.mock('#lib/stores/admin.svelte.ts', () => ({
	adminFetch: (path: string) => adminFetchMock(path)
}));

const { default: UserActivityTab } = await import('./UserActivityTab.svelte');
const { default: AuditLogPage } = await import(
	'../../../routes/(console)/settings/admin/audit-log/+page.svelte'
);

const LABEL = 'API key revoked after an exposure report';

function row(metadata: Record<string, string>) {
	return {
		id: 'r1',
		action: 'token_revoked',
		actor: 'system',
		source: 'system',
		user_id: 'u1',
		created_at: new Date('2026-12-09T12:00:00Z').toISOString(),
		metadata: JSON.stringify(metadata)
	};
}

const exposure = { token_id: 't1', name: 'ci deploy key', prefix: 'pad_1a2b', via: 'exposure_report' };

const github = { ...exposure, via: 'github_secret_scanning' };
const githubLabel = 'API key revoked after GitHub secret scanning found it';

let host: HTMLElement;
let app: Record<string, unknown> | null = null;

async function settle(): Promise<void> {
	flushSync();
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		await tick();
	}
	flushSync();
}

beforeEach(() => {
	host = document.createElement('div');
	document.body.appendChild(host);
	adminFetchMock.mockReset();
});

afterEach(() => {
	if (app) unmount(app as never);
	app = null;
	host.remove();
});

describe('exposure report label (TASK-3868)', () => {
	it.each([
		[exposure, LABEL],
		[github, githubLabel]
	] as const)('names the cause in the admin user activity tab for %s', async (metadata, label) => {
		adminFetchMock.mockResolvedValue({ events: [row(metadata)], next_offset: null });
		app = mount(UserActivityTab, {
			target: host,
			props: { user: { id: 'u1' } as never, active: true }
		}) as Record<string, unknown>;
		await settle();
		expect(host.querySelector('.activity-action')?.textContent).toBe(label);
	});

	it('keeps the ordinary revoke wording in the activity tab', async () => {
		adminFetchMock.mockResolvedValue({ events: [row({ token_id: 't1' })], next_offset: null });
		app = mount(UserActivityTab, {
			target: host,
			props: { user: { id: 'u1' } as never, active: true }
		}) as Record<string, unknown>;
		await settle();
		expect(host.querySelector('.activity-action')?.textContent).toBe('Revoked an API token');
	});

	it.each([
		[exposure, LABEL],
		[github, githubLabel]
	] as const)('names the cause in the admin audit log details for %s', async (metadata, label) => {
		adminFetchMock.mockResolvedValue([row(metadata)]);
		app = mount(AuditLogPage, { target: host, props: {} }) as Record<string, unknown>;
		await settle();
		const cell = host.querySelectorAll('tbody tr td')[3] as HTMLElement;
		expect(cell.textContent).toContain(label);
		expect(cell.textContent).toContain('ci deploy key');
	});
});
