import { describe, expect, it } from 'vitest';
import type { SecurityEvent } from '#lib/types/index.ts';
import { securityEventDetail, securityEventFrom, securityEventLabel } from './securityLogLabels';

function event(action: string, details: SecurityEvent['details'] = {}): SecurityEvent {
	return { id: 'e1', created_at: '2026-12-01T14:30:00Z', actor_kind: 'self', action, details };
}

describe('securityEventLabel', () => {
	it.each([
		['login', 'Signed in'],
		['oauth_login', 'Signed in'],
		['password_changed', 'Password changed'],
		['password_reset', 'Password reset'],
		['account_claimed', 'Account claimed'],
		['totp_enabled', 'Two-factor authentication turned on'],
		['totp_disabled', 'Two-factor authentication turned off'],
		['token_created', 'An API key was created'],
		['token_rotated', 'An API key was rotated'],
		['token_updated', 'An API key was changed'],
		['token_revoked', 'An API key was revoked'],
		['cli_auth.approved', 'Command line sign-in approved'],
		['cli_auth.denied', 'Command line sign-in denied'],
		['session_ip_changed', 'Session continued from a new IP address'],
		['session_ua_changed', 'Session continued from a new browser or device'],
		['oauth_connection_revoked', 'Connected app access revoked'],
		['password_reset_by_admin', 'Password reset by an administrator'],
		['user_disabled', 'Account disabled'],
		['user_enabled', 'Account re-enabled'],
		['role_changed', 'Account role changed'],
		['new_action.recorded', 'New action recorded']
	])('labels %s without details', (action, expected) => {
		expect(securityEventLabel(event(action))).toBe(expected);
	});

	it('distinguishes recovery codes and formats provider names for sign-ins, sign-ups and claims', () => {
		expect(securityEventLabel(event('login', { '2fa': 'recovery_code' }))).toBe('Signed in with a recovery code');
		expect(securityEventLabel(event('oauth_login', { provider: 'github' }))).toBe('Signed in with GitHub');
		expect(securityEventLabel(event('oauth_login', { provider: 'google', new_user: 'true' }))).toBe('Signed up with Google');
		expect(securityEventLabel(event('oauth_login', { provider: 'google', new_user: 'false' }))).toBe('Signed in with Google');
		expect(securityEventLabel(event('account_claimed', { provider: 'exampleID' }))).toBe('Account claimed with ExampleID');
	});

	it.each(['localhost_temp_password', 'localhost_reset_link'])('identifies a %s reset', (method) => {
		expect(securityEventLabel(event('password_reset_by_admin', { method }))).toBe("Password reset from the server's command line");
	});

	it('explains why an exposed key was revoked', () => {
		expect(securityEventLabel(event('token_revoked', { via: 'github_secret_scanning' })))
			.toBe('API key revoked after GitHub secret scanning found it');
		expect(securityEventLabel(event('token_revoked', { via: 'exposure_report' })))
			.toBe('API key revoked after an exposure report');
	});

	it('appends available key identifiers to the action', () => {
		expect(securityEventLabel(event('token_created', { name: 'Build' }))).toBe('API key created "Build"');
		expect(securityEventLabel(event('token_rotated', { prefix: 'pad_ab12' }))).toBe('API key rotated (pad_ab12…)');
		expect(securityEventLabel(event('token_revoked', { name: 'Build', prefix: 'pad_ab12' })))
			.toBe('API key revoked "Build" (pad_ab12…)');
	});

	it('includes role changes and device code context', () => {
		expect(securityEventLabel(event('role_changed', { old_role: 'member', new_role: 'admin' })))
			.toBe('Account role changed from member to admin');
		expect(securityEventLabel(event('cli_auth.denied', { method: 'device' }))).toBe('Command line sign-in denied (device code)');
	});
});

describe('securityEventFrom', () => {
	const login = { ...event('login'), ip_address: '203.0.113.9' };
	it('shows the IP alone without a user agent', () => {
		expect(securityEventFrom(login)).toBe(login.ip_address);
	});

	it.each([
		['Mozilla/5.0 (X11; Linux x86_64) Gecko/20100101 Firefox/137.0', 'Firefox on Linux'],
		['Mozilla/5.0 (iPhone; CPU iPhone OS 18 like Mac OS X) Version/18 Mobile Safari/604.1', 'Safari on iPhone'],
		['Mozilla/5.0 (Windows NT 10.0) Chrome/134.0 Safari/537.36', 'Chrome on Windows'],
		['pad/1.0', 'Pad CLI'],
		['custom pad-cli agent', 'Pad CLI'],
		['0123456789012345678901234567890123456789extra', '0123456789012345678901234567890123456789']
	])('summarizes %s alongside the IP', (user_agent, expected) => {
		expect(securityEventFrom({ ...login, user_agent })).toBe(`203.0.113.9 · ${expected}`);
	});

	it.each([
		['self', 'You'], ['admin', 'An administrator'], ['workspace_owner', 'A workspace owner'], ['system', 'Pad']
	] as const)('shows only the actor for %s without an IP', (actor_kind, expected) => {
		const row = event('password_reset_by_admin', { ip_address: '198.51.100.1' });
		expect(securityEventFrom({ ...row, actor_kind, user_agent: 'pad/1.0' })).toBe(expected);
	});
});

describe('securityEventDetail', () => {
	it('shows complete IP changes and CLI request addresses only on the matching actions', () => {
		expect(securityEventDetail(event('session_ip_changed', { old_ip: '198.51.100.1', new_ip: '203.0.113.9' })))
			.toBe('From 198.51.100.1 to 203.0.113.9');
		expect(securityEventDetail(event('session_ip_changed', { new_ip: '203.0.113.9' }))).toBeNull();
		const details = { requester_ip: '203.0.113.4' };
		expect(securityEventDetail(event('cli_auth.approved', details))).toBe('Requested from 203.0.113.4');
		expect(securityEventDetail(event('cli_auth.denied', details))).toBe('Requested from 203.0.113.4');
		expect(securityEventDetail(event('login', details))).toBeNull();
	});
});
