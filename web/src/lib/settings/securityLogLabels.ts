import type { SecurityEvent } from '#lib/types/index.ts';

function text(value: unknown): string {
	return typeof value === 'string' ? value.trim() : '';
}

function capitalize(value: string): string {
	return value.charAt(0).toUpperCase() + value.slice(1);
}

function withProvider(value: unknown): string {
	const provider = text(value);
	if (!provider) return '';
	return ' with ' + (provider === 'github' ? 'GitHub' : capitalize(provider));
}

function keyLabel(verb: string, details: SecurityEvent['details']): string {
	const name = text(details.name);
	const prefix = text(details.prefix);
	let reason = '';
	if (verb === 'revoked') {
		if (details.via === 'github_secret_scanning') reason = ' after GitHub secret scanning found it';
		if (details.via === 'exposure_report') reason = ' after an exposure report';
	}
	if (!name && !prefix && !reason) return `An API key was ${verb}`;
	return `API key ${verb}${reason}` + (name ? ` "${name}"` : '') + (prefix ? ` (${prefix}…)` : '');
}

export function securityEventLabel({ action, details }: SecurityEvent): string {
	switch (action) {
		case 'login':
			if (details['2fa'] === 'passkey') return 'Signed in with a passkey';
			return details['2fa'] === 'recovery_code' ? 'Signed in with a recovery code' : 'Signed in';
		case 'oauth_login':
			return (details.new_user === true || details.new_user === 'true' ? 'Signed up' : 'Signed in') + withProvider(details.provider);
		case 'password_changed': return 'Password changed';
		case 'password_reset': return 'Password reset';
		case 'account_claimed': return 'Account claimed' + withProvider(details.provider);
		case 'totp_enabled': return 'Two-factor authentication turned on';
		case 'totp_disabled': return 'Two-factor authentication turned off';
		case 'passkey_added': return 'Passkey added';
		case 'passkey_removed': return 'Passkey removed';
		case 'token_created': return keyLabel('created', details);
		case 'token_rotated': return keyLabel('rotated', details);
		case 'token_updated': return keyLabel('changed', details);
		case 'token_revoked': return keyLabel('revoked', details);
		case 'cli_auth.approved':
		case 'cli_auth.denied': {
			const result = action === 'cli_auth.approved' ? 'approved' : 'denied';
			return `Command line sign-in ${result}` + (details.method === 'device' ? ' (device code)' : '');
		}
		case 'session_ip_changed': return 'Session continued from a new IP address';
		case 'session_ua_changed': return 'Session continued from a new browser or device';
		case 'oauth_connection_revoked': return 'Connected app access revoked';
		case 'password_reset_by_admin':
			return details.method === 'localhost_temp_password' || details.method === 'localhost_reset_link'
				? "Password reset from the server's command line"
				: 'Password reset by an administrator';
		case 'user_disabled': return 'Account disabled';
		case 'user_enabled': return 'Account re-enabled';
		case 'role_changed': {
			const from = text(details.old_role);
			const to = text(details.new_role);
			return 'Account role changed' + (from && to ? ` from ${from} to ${to}` : '');
		}
		default: return capitalize(action.replace(/[_.]+/g, ' ').trim()) || 'Security event';
	}
}

/** "Chrome on macOS", or '' for a user agent it does not recognize. */
export function browserOnPlatform(ua: string): string {
	const browser = /Edg(e|A|iOS)?\//.test(ua) ? 'Edge'
		: /Firefox|FxiOS/.test(ua) ? 'Firefox'
		: /Chrome|CriOS/.test(ua) ? 'Chrome'
		: /Safari/.test(ua) ? 'Safari' : '';
	const platform = ua.includes('Android') ? 'Android' : ua.match(/iPhone|iPad|Windows|Linux|Macintosh/)?.[0];
	if (!browser || !platform) return '';
	return `${browser} on ${platform === 'Macintosh' ? 'macOS' : platform}`;
}

function userAgentSummary(ua: string): string {
	if (/^pad\/|pad-cli/i.test(ua)) return 'Pad CLI';
	return browserOnPlatform(ua) || ua.slice(0, 40);
}

const actors = {
	self: 'You',
	admin: 'An administrator',
	workspace_owner: 'A workspace owner',
	system: 'Pad'
};

export function securityEventFrom({ ip_address, user_agent, actor_kind }: SecurityEvent): string {
	if (!ip_address) return actors[actor_kind];
	return user_agent ? `${ip_address} · ${userAgentSummary(user_agent)}` : ip_address;
}

export function securityEventDetail({ action, details }: SecurityEvent): string | null {
	if (action === 'session_ip_changed') {
		const from = text(details.old_ip);
		const to = text(details.new_ip);
		if (from && to) return `From ${from} to ${to}`;
	}
	if (action === 'cli_auth.approved' || action === 'cli_auth.denied') {
		const ip = text(details.requester_ip);
		if (ip) return `Requested from ${ip}`;
	}
	return null;
}
