import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import Invitations from './+page.svelte';

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

it('keeps the pending invitation and explains why its inviter cannot resend it', async () => {
	const message = 'An owner must send a new invitation.';
	vi.stubGlobal('fetch', vi.fn()
		.mockResolvedValueOnce(Response.json({ invitations: [
			{ id: 'one', email: 'user@example.org', workspace_name: 'Workspace', role: 'editor', created_at: new Date().toISOString() }
		] }))
		.mockResolvedValueOnce(Response.json({ error: { code: 'inviter_cannot_grant', message } }, { status: 409 })));
	render(Invitations);
	await fireEvent.click(await screen.findByRole('button', { name: 'Resend' }));
	await fireEvent.click(screen.getByRole('button', { name: 'Confirm' }));
	expect(await screen.findByText(message)).toBeVisible();
	expect(screen.getByText('user@example.org')).toBeVisible();
});
