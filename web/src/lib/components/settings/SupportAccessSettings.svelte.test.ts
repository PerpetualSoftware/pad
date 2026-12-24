import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import { api, PadApiError } from '#lib/api/client.ts';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { confirmDialog } from '#lib/stores/confirmDialog.svelte.ts';
import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
import type { SupportAccessGrant } from '#lib/types/index.ts';
import { signalRecovered, __resetConnectivityForTests } from '#lib/services/connectivity.svelte.ts';
import Settings from './SupportAccessSettings.svelte';

const props = { slug: 'demo', name: 'Demo workspace' };
const access = api.workspaces.supportAccess;
const grant: SupportAccessGrant = {
	id: 'grant', note: '<b>Help</b>', granted_by_name: 'Jo', created_at: new Date().toISOString(),
	expires_at: new Date(Date.now() + 3600000).toISOString(), ended_at: null, end_reason: null,
	ended_by_name: '', uses: [], use_count: 0
};
const give = () => screen.findByRole('button', { name: 'Give support access' });
beforeEach(() => {
	__resetConnectivityForTests();
	vi.spyOn(authStore, 'cloudMode', 'get').mockReturnValue(true);
	vi.spyOn(access, 'get').mockResolvedValue({ open: null, history: [] });
	vi.spyOn(workspaceStore, 'refreshCurrentMembership').mockResolvedValue();
	vi.spyOn(confirmDialog, 'request').mockResolvedValue(true);
});
afterEach(() => { cleanup(); vi.restoreAllMocks(); });

it('explains scope and confirms the selected length and workspace before granting', async () => {
	const create = vi.spyOn(access, 'create').mockResolvedValue(grant);
	vi.mocked(confirmDialog.request).mockResolvedValueOnce(false);
	render(Settings, props);
	await give();
	const scope = screen.getByText(/Nobody at Pad/);
	expect(scope).toHaveTextContent(
		'Nobody at Pad can open this workspace in Pad unless they are a member, it is shared with them, or you give access here.'
	);
	expect(scope).toHaveTextContent(/view-only.*restricted collections/);
	expect(screen.getByRole('button', { name: '24 hours' })).toHaveAttribute('aria-pressed', 'true');
	expect(screen.getByText(/Nobody has been given access/)).toBeVisible();
	await fireEvent.click(screen.getByRole('button', { name: '3 days' }));
	const note = screen.getByRole('textbox', { name: /What do you need help with/ });
	await fireEvent.input(note, { target: { value: 'x'.repeat(500) } });
	expect(screen.getByText(/500\s*\/\s*500/)).toBeVisible();
	await fireEvent.click(await give());
	expect(create).not.toHaveBeenCalled();
	const { message } = vi.mocked(confirmDialog.request).mock.calls[0][0];
	for (const text of [props.name, '3 days', 'view-only', 'restricted collections', 'Pad support']) {
		expect(message).toContain(text);
	}
	await fireEvent.click(await give());
	expect(create).toHaveBeenCalledWith('demo', { duration: '3d', note: 'x'.repeat(500) });
	expect(await screen.findByText(/Pad support can view/)).toBeVisible();
});

it('retries a failed load and reloads on a concurrent grant', async () => {
	vi.mocked(access.get).mockRejectedValueOnce(new Error('offline'));
	vi.spyOn(authStore, 'cloudMode', 'get').mockReturnValue(false);
	vi.spyOn(access, 'create').mockRejectedValue(new PadApiError({ code: 'support_access_open', message: 'Open' }));
	render(Settings, props);
	await fireEvent.click(await screen.findByRole('button', { name: 'Try again' }));
	expect(await screen.findByText(/This server's administrators can't open/)).toHaveTextContent(
		"This server's administrators can't open this workspace in Pad unless they are members, it is shared with them, or you give access here."
	);
	vi.mocked(access.get).mockResolvedValue({ open: grant, history: [] });
	await fireEvent.click(await give());
	expect(await screen.findByText(/This server's administrators can view/)).toBeVisible();
});

it('keeps the open grant and Stop now on failure, then stops without confirmation', async () => {
	vi.mocked(access.get).mockResolvedValueOnce({ open: grant, history: [] });
	vi.spyOn(access, 'stop').mockRejectedValueOnce(new Error('offline')).mockResolvedValue();
	render(Settings, props);
	const stop = await screen.findByRole('button', { name: 'Stop now' });
	expect(screen.getByText(grant.note)).toBeVisible();
	await fireEvent.click(stop);
	expect(await screen.findByRole('alert')).toHaveTextContent(/couldn.t stop/i);
	expect(stop).toBeEnabled();
	await fireEvent.click(stop);
	expect(await give()).toBeVisible();
	expect(confirmDialog.request).not.toHaveBeenCalled();
	expect(workspaceStore.refreshCurrentMembership).toHaveBeenCalled();
});

it('shows hourly activity, deleted names and truncated history inside a disclosure', async () => {
	const past: SupportAccessGrant = { ...grant, ended_at: grant.created_at, end_reason: 'revoked',
		ended_by_name: 'Kim', use_count: 210, uses: Array.from({ length: 200 }, (_, i) => ({
			admin_name: '', kind: (['item','item','list','search','attachment'] as const)[i] ?? 'list',
			item_ref: i === 0 ? 'TASK-12' : '', at: grant.created_at
		})) };
	vi.mocked(access.get).mockResolvedValue({ open: null, history: [past] });
	const { container } = render(Settings, props);
	await give();
	const details = container.querySelector('details')!;
	expect(details.open).toBe(false);
	expect(details.querySelector('summary')).toHaveTextContent(/Jo.*stopped by Kim/i);
	await fireEvent.click(details.querySelector('summary')!);
	expect(await screen.findByText('Showing the newest 200 of 210')).toBeVisible();
	for (const action of ['opened TASK-12','opened an item','viewed lists','searched','opened an attachment']) {
		expect(details).toHaveTextContent('a deleted account ' + action);
	}
	expect(details).toHaveTextContent(/around \d/);
});

it('drops a confirmation answered after a change of identity', async () => {
	let epoch = 1;
	vi.spyOn(authStore, 'identityFence').mockImplementation(() => {
		const issued = epoch;
		return () => issued === epoch;
	});
	vi.mocked(confirmDialog.request).mockImplementation(async () => { epoch++; return true; });
	const create = vi.spyOn(access, 'create').mockResolvedValue(grant);
	render(Settings, props);
	await fireEvent.click(await give());
	expect(confirmDialog.request).toHaveBeenCalled();
	expect(create).not.toHaveBeenCalled();
});

it('reloads a failed panel once when the connection returns', async () => {
	vi.mocked(access.get).mockRejectedValueOnce(new Error('offline'));
	render(Settings, props);
	await screen.findByRole('button', { name: 'Try again' });
	const before = vi.mocked(access.get).mock.calls.length;
	signalRecovered();
	expect(await give()).toBeVisible();
	expect(access.get).toHaveBeenCalledTimes(before + 1);
});

it('leaves a loaded panel alone when the connection returns', async () => {
	render(Settings, props);
	await give();
	const before = vi.mocked(access.get).mock.calls.length;
	signalRecovered();
	await new Promise((r) => setTimeout(r, 20));
	expect(access.get).toHaveBeenCalledTimes(before);
});

it('does not ask again after a refusal', async () => {
	vi.mocked(access.get).mockRejectedValue(new PadApiError({ code: 'forbidden', message: 'Forbidden' }));
	render(Settings, props);
	await screen.findByText("You don't have access to support access");
	const before = vi.mocked(access.get).mock.calls.length;
	signalRecovered();
	await new Promise((r) => setTimeout(r, 20));
	expect(access.get).toHaveBeenCalledTimes(before);
});
