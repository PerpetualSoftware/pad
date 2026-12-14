import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import { api } from '$lib/api/client';
import { localIndex } from '$lib/stores/localIndex.svelte';
import { authStore } from '$lib/stores/auth.svelte';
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
