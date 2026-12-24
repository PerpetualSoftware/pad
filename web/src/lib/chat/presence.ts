// Agent presence roll-up for the chat roster (TASK-4044).

import type { LiveSession } from '#lib/types/index.ts';

export type AgentPresence =
	| 'online'
	| { state: 'active'; at: string; count: number }
	| 'connected_not_accepting'
	| 'offline'
	| 'unknown';

export function presenceState(presence: AgentPresence) {
	return typeof presence === 'string' ? presence : presence.state;
}

const MAX_AGENT_NAME_RUNES = 64;

// Go's strings.TrimSpace trims unicode.IsSpace, which is exactly the White_Space
// property. JS String.trim() differs in one place: it also trims U+FEFF (BOM),
// which Go keeps. BUG-4092 (TASK-4044).
// One module-level regex, no g or y flag so `.test` carries no lastIndex state (r6fix R-L4).
const WHITE_SPACE = /\p{White_Space}/u;

export function trimSpace(s: string): string {
	// An index scan from both ends: the old `^ws+|ws+$` regex was quadratic on an
	// interior whitespace run, and the composer runs this per keystroke (r6 B2-M1).
	const isWs = (c: string) => WHITE_SPACE.test(c);
	const cps = Array.from(s);
	let lo = 0;
	let hi = cps.length;
	while (lo < hi && isWs(cps[lo])) lo++;
	while (hi > lo && isWs(cps[hi - 1])) hi--;
	return cps.slice(lo, hi).join('');
}

/**
 * The server's stored form of a self-declared agent name
 * (internal/server/agent_name.go::normalizeAgentName): trimmed, control
 * characters removed, at most 64 runes. Session agents and DM `agent_key`s both
 * went through it, so applying it again here only guards a mismatch.
 */
export function normalizeAgentName(raw: string): string {
	if (!raw) return '';
	let out = '';
	let n = 0;
	for (const c of trimSpace(raw)) {
		if (/\p{Cc}/u.test(c)) continue;
		if (n === MAX_AGENT_NAME_RUNES) break;
		out += c;
		n++;
	}
	return trimSpace(out);
}

/**
 * One presence state per agent (DOC-4316 section 7). The roster is the union of
 * the DM agent keys and the distinct session agent names (empty names skipped).
 * Only armed sessions can receive chat notices. Every armed session must
 * report recent activity for the agent to appear active. Legacy busy reports
 * are too long-lived for that label.
 * `'unavailable'` (the sessions endpoint could not answer) maps every agent to
 * `unknown`: "cannot tell" is never rendered as offline.
 */
export function rollupPresence(
	conversationAgentKeys: readonly string[],
	sessions: readonly LiveSession[] | 'unavailable'
): Map<string, AgentPresence> {
	const out = new Map<string, AgentPresence>();
	const keys = conversationAgentKeys.map(normalizeAgentName).filter((k) => k !== '');
	if (sessions === 'unavailable') {
		for (const k of keys) out.set(k, 'unknown');
		return out;
	}
	const byAgent = new Map<string, LiveSession[]>();
	for (const s of sessions) {
		const name = normalizeAgentName(s.agent ?? '');
		if (name === '') continue;
		let list = byAgent.get(name);
		if (!list) byAgent.set(name, (list = []));
		list.push(s);
	}
	for (const k of keys) out.set(k, 'offline');
	for (const [name, list] of byAgent) {
		const armed = list.filter((s) => s.armed);
		if (!armed.length) {
			out.set(name, 'connected_not_accepting');
			continue;
		}
		let latest = '';
		for (const { activity } of armed) {
			if (activity?.state !== 'busy') {
				latest = '';
				break;
			}
			if (!latest || Date.parse(activity.at) > Date.parse(latest)) latest = activity.at;
		}
		out.set(name, latest ? { state: 'active', at: latest, count: armed.length } : 'online');
	}
	return out;
}

/** How many ARMED sessions each named agent has, for the "2 armed sessions" detail. Agents with none are absent. */
export function armedSessionCounts(sessions: readonly LiveSession[]): Map<string, number> {
	const out = new Map<string, number>();
	for (const s of sessions) {
		if (!s.armed) continue;
		const name = normalizeAgentName(s.agent ?? '');
		if (name === '') continue;
		out.set(name, (out.get(name) ?? 0) + 1);
	}
	return out;
}
