import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { api } from '#lib/api/client.ts';
import type { AdminUser } from '#lib/stores/admin.svelte.ts';
import Workspaces from './UserWorkspacesTab.svelte';
import Settings from './UserSettingsForm.svelte';

const user = { id: 'u', plan: 'free', role: 'member' } as AdminUser;
afterEach(() => { cleanup(); vi.restoreAllMocks(); vi.unstubAllGlobals(); });

it('links only workspaces with can_open and a known owner', async () => {
	const row = { owner_username: 'pat', storage_bytes: 0, workspace_slug: 'demo' };
	vi.stubGlobal('fetch', vi.fn(async () => Response.json({ workspaces: [
		{ ...row, workspace_id: 'a', workspace_name: 'Allowed', can_open: true },
		{ ...row, workspace_id: 'b', workspace_name: 'Private', can_open: false },
		{ ...row, workspace_id: 'c', workspace_name: 'Missing', can_open: true, owner_username: '' }
	]})));
	render(Workspaces, { user, active: true });
	expect(await screen.findByRole('link', { name: 'Allowed' })).toBeVisible();
	expect(screen.getAllByRole('link')).toHaveLength(1);
	expect(screen.getByText('Private')).toBeVisible();
	expect(screen.getByText(/You can open a workspace only as a member/)).toBeVisible();
});

it('sends verification on Cloud without marking the account verified', async () => {
	vi.spyOn(authStore, 'cloudMode', 'get').mockReturnValue(true);
	vi.spyOn(api.admin, 'verifyEmail').mockResolvedValue({ ok: true, message: 'Verification email sent' });
	const onUserUpdated = vi.fn();
	render(Settings, { user, onUserUpdated });
	await fireEvent.click(screen.getByRole('button', { name: 'Send verification email' }));
	expect(await screen.findByText('Verification email sent')).toBeVisible();
	expect(onUserUpdated).not.toHaveBeenCalled();
});

it('shows the Cloud email configuration error for verification and password reset', async () => {
	vi.spyOn(authStore, 'cloudMode', 'get').mockReturnValue(true);
	vi.stubGlobal('fetch', vi.fn(async (path: string) => Response.json({ error: {
		code: 'email_not_configured', message: path.endsWith('verify-email') ? 'Cannot send verification.' : 'Cannot send a reset link.'
	} }, { status: 409 })));
	render(Settings, { user });
	await fireEvent.click(screen.getByRole('button', { name: 'Send verification email' }));
	expect(await screen.findByText('Cannot send verification.')).toBeVisible();
	await fireEvent.click(screen.getByRole('button', { name: 'Reset password' }));
	await fireEvent.click(screen.getByRole('button', { name: 'Confirm' }));
	expect(await screen.findByText('Cannot send a reset link.')).toBeVisible();
});
