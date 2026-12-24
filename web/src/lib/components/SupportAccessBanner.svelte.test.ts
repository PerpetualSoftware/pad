import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import { api } from '#lib/api/client.ts';
import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
import type { WorkspaceMembership } from '#lib/types/index.ts';
import Banner from './SupportAccessBanner.svelte';

const props = { slug: 'demo', username: 'owner' };
const windowFor = (ms: number) => ({ expires_at: new Date(Date.now() + ms).toISOString() });
afterEach(() => { cleanup(); vi.restoreAllMocks(); vi.useRealTimers(); });

it('shows owners a settings link and removes the banner only after a successful stop', async () => {
	const membership = { role: 'owner', support_access: windowFor(60000) } as WorkspaceMembership;
	vi.spyOn(workspaceStore, 'refreshCurrentMembership').mockResolvedValue();
	const stop = vi.spyOn(api.workspaces.supportAccess, 'stop').mockRejectedValueOnce(new Error()).mockResolvedValue();
	render(Banner, { ...props, membership });
	expect(screen.getByRole('link')).toHaveAttribute('href', '/owner/demo/settings#support-access');
	const button = screen.getByRole('button', { name: 'Stop now' });
	await fireEvent.click(button);
	expect(screen.getByRole('status')).toHaveTextContent(/couldn.t stop/i);
	await fireEvent.click(button);
	expect(stop).toHaveBeenCalledWith('demo');
	expect(screen.queryByRole('status')).toBeNull();
});

it('hides owner controls from other roles and updates the read-only countdown through expiry', async () => {
	vi.useFakeTimers();
	const expiry = windowFor(90000);
	const { rerender } = render(Banner, { ...props, membership: { role: 'viewer', support_access: expiry } as WorkspaceMembership });
	expect(screen.queryByRole('status')).toBeNull();
	await rerender({ ...props, membership: { role: 'viewer', support_view: expiry } as WorkspaceMembership });
	expect(screen.getByRole('status')).toHaveTextContent(/Support view, read only.*Each visit is recorded/);
	expect(screen.queryByRole('button')).toBeNull();
	await vi.advanceTimersByTimeAsync(60000);
	expect(screen.getByRole('status')).toHaveTextContent('less than a minute');
	await vi.advanceTimersByTimeAsync(30000);
	expect(screen.queryByRole('status')).toBeNull();
});

it('removes the owner notice at expiry between minute ticks', async () => {
	vi.useFakeTimers();
	render(Banner, { ...props, membership: { role: 'owner', support_access: windowFor(1250) } as WorkspaceMembership });
	expect(screen.getByRole('status')).toHaveTextContent('can view this workspace until');
	await vi.advanceTimersByTimeAsync(1250);
	expect(screen.queryByRole('status')).toBeNull();
});
