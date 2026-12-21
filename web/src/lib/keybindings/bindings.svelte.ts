import { browser } from '$app/env';
import { ACTIONS, getAction, type ActionDef } from './actions';
import { parseCombo } from './combo';
import { classifyCombo } from './reserved';

export const STORAGE_KEY = 'pad-keybindings';
const STORAGE_VERSION = 1;
const MAX_PAYLOAD_BYTES = 16 * 1024;
const MAX_BINDINGS_PER_ACTION = 4;

const FORBIDDEN_KEYS = new Set(['__proto__', 'constructor', 'prototype']);

export type SetBindingsResult =
	| { ok: true }
	| { ok: false; reason: 'refused' | 'invalid' | 'too-many' | 'unknown-action' };

export interface BindingConflict {
	combo: string;
	ids: string[];
}

export interface KeybindingsStore {
	hasOverride(id: string): boolean;
	effective(id: string): string[];
	setBindings(id: string, combos: string[]): SetBindingsResult;
	reset(id: string): void;
	resetAll(): void;
	conflicts(): BindingConflict[];
	actionForCombo(combo: string): string | undefined;
	reload(): void;
	installStorageSync(): () => void;
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
	return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function arraysEqual(a: readonly string[], b: readonly string[]): boolean {
	if (a.length !== b.length) return false;
	for (let i = 0; i < a.length; i += 1) {
		if (a[i] !== b[i]) return false;
	}
	return true;
}

function byteLength(s: string): number {
	if (typeof TextEncoder !== 'undefined') {
		return new TextEncoder().encode(s).byteLength;
	}
	return s.length;
}

export function createKeybindingsStore(actions: readonly ActionDef[] = ACTIONS): KeybindingsStore {
	const actionById = new Map<string, ActionDef>();
	const remappableById = new Map<string, ActionDef>();
	const legacyToCurrent = new Map<string, string>();

	for (const action of actions) {
		actionById.set(action.id, action);
		if (action.remappable) {
			remappableById.set(action.id, action);
		}
		if (action.legacyIds) {
			for (const legacyId of action.legacyIds) {
				legacyToCurrent.set(legacyId, action.id);
			}
		}
	}

	let overrides = $state<Record<string, string[]>>({});
	let unknownBindings = new Map<string, unknown>();

	function readFromStorage(): {
		nextOverrides: Record<string, string[]>;
		nextUnknown: Map<string, unknown>;
	} {
		const nextOverrides: Record<string, string[]> = {};
		const nextUnknown = new Map<string, unknown>();

		if (!browser) return { nextOverrides, nextUnknown };

		let raw: string | null = null;
		try {
			raw = localStorage.getItem(STORAGE_KEY);
		} catch {
			return { nextOverrides, nextUnknown };
		}

		if (!raw || raw.length > MAX_PAYLOAD_BYTES || byteLength(raw) > MAX_PAYLOAD_BYTES) {
			return { nextOverrides, nextUnknown };
		}

		let parsed: unknown;
		try {
			parsed = JSON.parse(raw);
		} catch {
			return { nextOverrides, nextUnknown };
		}

		if (!isPlainObject(parsed) || parsed.v !== STORAGE_VERSION || !isPlainObject(parsed.bindings)) {
			return { nextOverrides, nextUnknown };
		}

		const rawBindings = parsed.bindings;

		function ingestRemappable(action: ActionDef, value: unknown): void {
			if (!Array.isArray(value)) return;
			if (value.length === 0) {
				nextOverrides[action.id] = [];
				return;
			}
			const valid: string[] = [];
			const seen = new Set<string>();
			for (const entry of value) {
				if (typeof entry !== 'string') continue;
				const canonical = parseCombo(entry);
				if (!canonical) continue;
				if (classifyCombo(canonical, action.id, action.defaults) === 'refuse') continue;
				if (seen.has(canonical)) continue;
				seen.add(canonical);
				valid.push(canonical);
				if (valid.length >= MAX_BINDINGS_PER_ACTION) break;
			}
			// If a non-empty entry had every combo dropped as refused or unparseable,
			// fall back to defaults rather than silently unbinding the action.
			if (valid.length > 0) {
				nextOverrides[action.id] = valid;
			}
		}

		// First preserve unknown ids and ingest legacy ids (current ids applied second so they win).
		for (const key of Object.keys(rawBindings)) {
			if (!Object.hasOwn(rawBindings, key) || FORBIDDEN_KEYS.has(key)) continue;
			if (actionById.has(key)) continue;

			const mappedId = legacyToCurrent.get(key);
			if (mappedId) {
				const action = remappableById.get(mappedId);
				if (action && !Object.hasOwn(rawBindings, mappedId)) {
					ingestRemappable(action, rawBindings[key]);
				}
				continue;
			}

			// Unknown id from a newer client: keep it so writing back preserves it.
			nextUnknown.set(key, rawBindings[key]);
		}

		for (const action of remappableById.values()) {
			if (!Object.hasOwn(rawBindings, action.id)) continue;
			ingestRemappable(action, rawBindings[action.id]);
		}

		return { nextOverrides, nextUnknown };
	}

	function writeToStorage(): void {
		if (!browser) return;

		const bindings: Record<string, unknown> = Object.create(null);
		let count = 0;

		for (const [key, value] of unknownBindings) {
			if (FORBIDDEN_KEYS.has(key)) continue;
			bindings[key] = value;
			count += 1;
		}
		for (const action of remappableById.values()) {
			if (!Object.hasOwn(overrides, action.id)) continue;
			bindings[action.id] = [...overrides[action.id]];
			count += 1;
		}

		try {
			if (count === 0) {
				localStorage.removeItem(STORAGE_KEY);
			} else {
				localStorage.setItem(STORAGE_KEY, JSON.stringify({ v: STORAGE_VERSION, bindings }));
			}
		} catch {
			// Blocked storage: keep working in memory.
		}
	}

	function reload(): void {
		const { nextOverrides, nextUnknown } = readFromStorage();
		overrides = nextOverrides;
		unknownBindings = nextUnknown;
	}

	reload();

	function effective(id: string): string[] {
		if (FORBIDDEN_KEYS.has(id)) return [];
		if (remappableById.has(id) && Object.hasOwn(overrides, id)) {
			return [...overrides[id]];
		}
		const action = actionById.get(id);
		return action ? [...action.defaults] : [];
	}

	function setBindings(id: string, combos: string[]): SetBindingsResult {
		if (FORBIDDEN_KEYS.has(id)) return { ok: false, reason: 'unknown-action' };
		const action = actionById.get(id);
		if (!action) return { ok: false, reason: 'unknown-action' };
		if (!action.remappable) return { ok: false, reason: 'refused' };
		if (combos.length > MAX_BINDINGS_PER_ACTION) {
			return { ok: false, reason: 'too-many' };
		}

		const normalized: string[] = [];
		const seen = new Set<string>();
		for (const raw of combos) {
			const canonical = parseCombo(raw);
			if (!canonical) return { ok: false, reason: 'invalid' };
			if (classifyCombo(canonical, action.id, action.defaults) === 'refuse') {
				return { ok: false, reason: 'refused' };
			}
			if (!seen.has(canonical)) {
				seen.add(canonical);
				normalized.push(canonical);
			}
		}

		const next: Record<string, string[]> = { ...overrides };
		// An explicit override makes hidden defaults visible even when the lists match.
		if (!action.hiddenDefaults?.length && arraysEqual(normalized, action.defaults)) {
			delete next[id];
		} else {
			next[id] = normalized;
		}
		overrides = next;
		writeToStorage();
		return { ok: true };
	}

	function reset(id: string): void {
		if (!Object.hasOwn(overrides, id)) return;
		const next: Record<string, string[]> = { ...overrides };
		delete next[id];
		overrides = next;
		writeToStorage();
	}

	function resetAll(): void {
		overrides = {};
		writeToStorage();
	}

	function actionForCombo(combo: string): string | undefined {
		const canonical = parseCombo(combo);
		if (!canonical) return undefined;

		// User overrides take precedence over another action's default.
		for (const action of remappableById.values()) {
			if (!Object.hasOwn(overrides, action.id)) continue;
			if (overrides[action.id].includes(canonical)) return action.id;
		}
		for (const action of remappableById.values()) {
			if (Object.hasOwn(overrides, action.id)) continue;
			if (action.defaults.includes(canonical)) return action.id;
		}
		return undefined;
	}

	function conflicts(): BindingConflict[] {
		const byCombo = new Map<string, string[]>();
		for (const action of actions) {
			const list = effective(action.id);
			for (const combo of list) {
				let ids = byCombo.get(combo);
				if (!ids) {
					ids = [];
					byCombo.set(combo, ids);
				}
				if (!ids.includes(action.id)) {
					ids.push(action.id);
				}
			}
		}

		const result: BindingConflict[] = [];
		for (const [combo, ids] of byCombo) {
			if (ids.length > 1 && ids.some((id) => remappableById.has(id))) {
				result.push({ combo, ids });
			}
		}
		return result;
	}

	function installStorageSync(): () => void {
		if (!browser || typeof window === 'undefined') return () => {};
		const onStorage = (e: StorageEvent) => {
			if (e.key === null || e.key === STORAGE_KEY) {
				reload();
			}
		};
		window.addEventListener('storage', onStorage);
		return () => window.removeEventListener('storage', onStorage);
	}

	return {
		hasOverride: (id) => Object.hasOwn(overrides, id),
		effective,
		setBindings,
		reset,
		resetAll,
		conflicts,
		actionForCombo,
		reload,
		installStorageSync
	};
}

export const keybindings = createKeybindingsStore(ACTIONS);

export function effective(id: string): string[] {
	return keybindings.effective(id);
}

export function advertised(id: string): string[] {
	const combos = effective(id);
	const hidden = getAction(id)?.hiddenDefaults;
	if (!hidden || keybindings.hasOverride(id)) return combos;
	return combos.filter((combo) => !hidden.includes(combo));
}

export function setBindings(id: string, combos: string[]): SetBindingsResult {
	return keybindings.setBindings(id, combos);
}

export function reset(id: string): void {
	keybindings.reset(id);
}

export function resetAll(): void {
	keybindings.resetAll();
}

export function conflicts(): BindingConflict[] {
	return keybindings.conflicts();
}

export function actionForCombo(combo: string): string | undefined {
	return keybindings.actionForCombo(combo);
}

export function installStorageSync(): () => void {
	return keybindings.installStorageSync();
}
