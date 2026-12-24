import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/svelte';
import type { SecurityEvent, SecurityLogPage } from '#lib/types/index.ts';

const securityLog = vi.hoisted(() => vi.fn<() => Promise<SecurityLogPage>>());
vi.mock('#lib/api/client.ts', () => ({ api: { me: { securityLog } } }));
const { default: SecurityLogSettings } = await import('./SecurityLogSettings.svelte');

const login: SecurityEvent = {
	id: 'e2', action: 'login', created_at: '2026-12-01T14:30:00.123Z',
	actor_kind: 'self', details: {}, ip_address: '203.0.113.9'
};
const lastPage = { next_before: null, next_before_id: null };

beforeEach(() => { securityLog.mockReset(); });

describe('SecurityLogSettings', () => {
	it('renders a page, follows both cursor fields and drops overlapping IDs', async () => {
		const next = Promise.withResolvers<SecurityLogPage>();
		securityLog.mockResolvedValueOnce({
			events: [login], next_before: login.created_at, next_before_id: login.id
		}).mockReturnValueOnce(next.promise);
		render(SecurityLogSettings);
		expect(await screen.findByText('Signed in')).toBeInTheDocument();
		expect(screen.getByText('203.0.113.9')).toBeInTheDocument();
		expect(screen.getByTitle(login.created_at)).toHaveAttribute('datetime', login.created_at);

		const more = screen.getByRole('button', { name: 'Load more' });
		await fireEvent.click(more);
		expect(more).toBeDisabled();
		expect(securityLog).toHaveBeenLastCalledWith({ before: login.created_at, before_id: login.id });
		next.resolve({
			...lastPage,
			events: [login, {
				...login, id: 'e1', created_at: '2026-12-01T14:29:00Z',
				action: 'cli_auth.approved', details: { requester_ip: '203.0.113.4' }
			}]
		});
		expect(await screen.findByText('Requested from 203.0.113.4')).toBeInTheDocument();
		expect(screen.getAllByText('Signed in')).toHaveLength(1);
		expect(screen.queryByRole('button', { name: 'Load more' })).not.toBeInTheDocument();
	});

	it('shows the actor without exposing an IP from details', async () => {
		securityLog.mockResolvedValueOnce({
			...lastPage,
			events: [{
				id: 'e3', action: 'password_reset_by_admin', actor_kind: 'admin',
				created_at: login.created_at, details: { ip_address: '198.51.100.1' }
			}]
		});
		render(SecurityLogSettings);
		expect(await screen.findByText('An administrator')).toBeInTheDocument();
		expect(document.body).not.toHaveTextContent('198.51.100.1');
	});

	it('retries a failed load', async () => {
		securityLog.mockRejectedValueOnce(new Error('Offline')).mockResolvedValueOnce({ ...lastPage, events: [login] });
		render(SecurityLogSettings);
		expect(await screen.findByRole('alert')).toBeInTheDocument();
		await fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
		expect(await screen.findByText('Signed in')).toBeInTheDocument();
		expect(screen.queryByRole('alert')).not.toBeInTheDocument();
	});

	it('shows the retention window when the log is empty', async () => {
		securityLog.mockResolvedValueOnce({ ...lastPage, events: [] });
		render(SecurityLogSettings);
		expect(await screen.findByText('No security events in the last 90 days.')).toBeInTheDocument();
	});
});
