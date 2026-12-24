import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import { api } from '#lib/api/client.ts';
import { localIndex } from '#lib/stores/localIndex.svelte.ts';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { RETRY_DELAYS_MS, signalRecovered, __resetConnectivityForTests } from '#lib/services/connectivity.svelte.ts';
import List from './+page.svelte';

vi.mock('$app/state', () => ({ page: { url: new URL('https://example.org/settings/admin/support-access?ended=%3Cold%3E') } }));
const grant = {
	id: 'g', workspace_id: 'w', workspace_slug: 'demo', workspace_name: 'Demo',
	owner_username: 'pat', granted_by_name: 'Jo', note: '<img src=x> **Help**',
	created_at: new Date().toISOString(), expires_at: new Date(Date.now() + 3600000).toISOString()
};
afterEach(() => { cleanup(); vi.restoreAllMocks(); });
it('renders the ended slug as text, refreshes on focus and only links named owners', async () => {
	vi.spyOn(api.admin, 'listSupportAccess').mockResolvedValueOnce({ grants: [] }).mockResolvedValue({
		grants: [grant, { ...grant, id: 'other', owner_username: '', note: '', workspace_name: 'Other' }]
	});
	const { container } = render(List);
	expect(container).toHaveTextContent('Support access to <old> has ended.');
	expect(await screen.findByText('No workspace has support access open.')).toBeVisible();
	await fireEvent(window, new Event('focus'));
	expect(await screen.findByText(grant.note)).toBeVisible();
	expect(container.querySelector('img')).toBeNull();
	expect(container).toHaveTextContent(/pat.*Jo/);
	expect(screen.getAllByRole('link')).toHaveLength(1);
	const link = screen.getByRole('link', { name: /Open/ });
	expect(link).toHaveAttribute('href', '/pat/demo');
	const retry = vi.spyOn(localIndex, 'retrySupportView');
	link.addEventListener('click', e => e.preventDefault());
	await fireEvent.click(link);
	expect(retry).toHaveBeenCalledWith('demo', authStore.userId);
});

describe('when the connection returns', () => {
	const down = () => new Error('Service unavailable');
	beforeEach(() => __resetConnectivityForTests(() => 0));
	afterEach(() => { vi.useRealTimers(); __resetConnectivityForTests(); });
	const settle = () => new Promise(r => setTimeout(r, 20));

	it('reloads a failed list once', async () => {
		const list = vi.spyOn(api.admin, 'listSupportAccess').mockRejectedValueOnce(down()).mockResolvedValue({ grants: [grant] });
		render(List);
		await screen.findByText("Couldn't load support access");
		signalRecovered();
		expect(await screen.findByText(grant.note)).toBeVisible();
		await settle();
		expect(list).toHaveBeenCalledTimes(2);
	});

	it('leaves a healthy list alone', async () => {
		const list = vi.spyOn(api.admin, 'listSupportAccess').mockResolvedValue({ grants: [grant] });
		render(List);
		await screen.findByText(grant.note);
		signalRecovered();
		await settle();
		expect(list).toHaveBeenCalledTimes(1);
	});

	it('does not ask again after a refusal', async () => {
		const list = vi.spyOn(api.admin, 'listSupportAccess')
			.mockRejectedValue(Object.assign(new Error('Forbidden'), { code: 'forbidden' }));
		render(List);
		await screen.findByText("You don't have access to support access");
		signalRecovered();
		await settle();
		expect(list).toHaveBeenCalledTimes(1);
	});

	it('waits for a read in flight, and follows up if it fails', async () => {
		vi.useFakeTimers();
		let fail!: (error: Error) => void;
		const list = vi.spyOn(api.admin, 'listSupportAccess')
			.mockImplementationOnce(() => new Promise((_, reject) => { fail = reject; }))
			.mockResolvedValue({ grants: [grant] });
		render(List);
		signalRecovered();
		await vi.advanceTimersByTimeAsync(RETRY_DELAYS_MS[0] / 2);
		expect(list).toHaveBeenCalledTimes(1);
		fail(down());
		await vi.advanceTimersByTimeAsync(0);
		expect(screen.getByText("Couldn't load support access")).toBeVisible();
		await vi.advanceTimersByTimeAsync(RETRY_DELAYS_MS[0]);
		expect(list).toHaveBeenCalledTimes(2);
		expect(screen.getByText(grant.note)).toBeVisible();
	});
});
