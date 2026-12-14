// The index and collection list share one database. Keep this policy free of
// store imports so the database can consult it before even opening a handle.
// Only a /me answer can authorize storage for an admin. The UI may still be
// displaying the previous answer while a new one is in flight.
// Both are kept per workspace: rows of a workspace that was just left may
// still be on their way to disk.
let admin = '';
const confirmed = new Set<string>();
interface PendingMembership {
	token: number;
	ready: Promise<boolean>;
	resolve: (allowed: boolean) => void;
	/** What an older question answered while a newer one was still open. */
	earlier?: { token: number; answer: MembershipAnswer };
}
const pending = new Map<string, PendingMembership>();
let lastToken = 0;
const privateWorkspaces = new Map<string, 'support' | 'closed'>();

export function setPersistenceAdmin(id: string): void {
	if (id === admin) return;
	admin = id;
	confirmed.clear();
	for (const p of pending.values()) p.resolve(false);
	pending.clear();
	privateWorkspaces.clear();
}

/**
 * Ask about `ws`. Every token must reach `finishMembership`, or writers of
 * this workspace wait forever. Asking again before an answer keeps the same
 * writers waiting, and only the newest token can release them. An older
 * answer counts if the newest question errors.
 */
export function beginMembership(ws: string): number {
	const token = ++lastToken;
	if (!admin) return token;
	for (const started of askListeners.get(ws) ?? []) started();
	askListeners.delete(ws);
	const asked = pending.get(ws);
	if (asked) {
		asked.token = token;
		return token;
	}
	let resolve!: (allowed: boolean) => void;
	const ready = new Promise<boolean>((done) => { resolve = done; });
	pending.set(ws, { token, ready, resolve });
	return token;
}

/**
 * `unknown` is a request that errored without an answer. It keeps the last
 * answer, which can only be `member`: a support view or a refusal removes it.
 */
export type MembershipAnswer = 'member' | 'private' | 'unknown';

export function finishMembership(ws: string, token: number, answer: MembershipAnswer): void {
	const asked = pending.get(ws);
	if (!admin || !asked) return;
	if (asked.token !== token) {
		// The newest question that was answered counts, not the last to arrive.
		if (answer !== 'unknown' && token > (asked.earlier?.token ?? 0)) asked.earlier = { token, answer };
		return;
	}
	pending.delete(ws);
	if (answer === 'unknown') answer = asked.earlier?.answer ?? 'unknown';
	if (answer === 'member') {
		confirmed.add(ws);
		privateWorkspaces.delete(ws);
	} else if (answer === 'private') {
		confirmed.delete(ws);
	}
	asked.resolve(confirmed.has(ws));
}

/** Access to `ws` ended, so an answer still in flight no longer counts. */
export function refuseMembership(ws: string): void {
	confirmed.delete(ws);
	pending.get(ws)?.resolve(false);
	pending.delete(ws);
}

const askListeners = new Map<string, Set<() => void>>();
const ASK_WAIT_MS = 1_000;

/**
 * Settles once membership of `ws` has been asked about, or shortly after if
 * nobody asks. A page reads the saved index from its own effect, which runs
 * before the layout's effect selects the workspace and asks. Without the wait
 * that read is refused, and every page load fetches the whole index again.
 */
export function membershipAsked(ws: string): Promise<void> {
	if (!admin || confirmed.has(ws) || pending.has(ws) || privateWorkspaces.has(ws)) return Promise.resolve();
	return new Promise((resolve) => {
		const listeners = askListeners.get(ws) ?? new Set();
		askListeners.set(ws, listeners);
		const started = () => {
			clearTimeout(timer);
			listeners.delete(started);
			resolve();
		};
		const timer = setTimeout(started, ASK_WAIT_MS);
		listeners.add(started);
	});
}

export function pendingMembership(ws: string): Promise<boolean> | undefined {
	return pending.get(ws)?.ready;
}

export function canPersistWorkspace(ws: string): boolean {
	return !admin || (confirmed.has(ws) && !pending.has(ws));
}

const closeListeners = new Set<(ws: string) => void>();

export function onWorkspaceClosed(listener: (ws: string) => void): void {
	closeListeners.add(listener);
}

// The event stream names a support view. The workspace store then asks for
// membership again.
const supportViewListeners = new Set<(ws: string) => void>();

export function onSupportViewSignal(listener: (ws: string) => void): void {
	supportViewListeners.add(listener);
}

export function notifySupportViewSignal(ws: string): void {
	for (const listener of supportViewListeners) listener(ws);
}

export function workspaceClosed(ws: string): boolean {
	return privateWorkspaces.get(ws) === 'closed';
}

export function isPrivateWorkspace(ws: string): boolean {
	return privateWorkspaces.has(ws);
}

// Some scroll keys include an item slug, a tag or search text in the URL.
export function canPersistScroll(key: string): boolean {
	return !admin || [...confirmed].some((ws) => canPersistWorkspace(ws) && key.startsWith(`pad-last-scroll-${ws}-/`));
}

// Page preferences name the workspace, and some name its collections and
// fields. Every writer of one of these keys asks canPersistWorkspace first.
// Keep this list in step with them: it removes what an earlier visit stored.
function workspaceStorageKey(key: string, ws: string): boolean {
	return [`pad-last-scroll-${ws}-/`, `pad-view:${ws}:`, `pad-sort:${ws}:`, `pad-sort-reversed:${ws}:`,
		`pad-calendar:${ws}:`, `pad-default-view:${ws}:`, `pad:dashboard-expanded:${ws}:`].some((prefix) => key.startsWith(prefix))
		|| [`pad-last-route-${ws}`, `pad-tag-view-${ws}`, `pad-tag-completed-${ws}`,
			`pad-onboarding-dismissed-${ws}`, `pad-connect-banner-dismissed-${ws}`].includes(key);
}

export function preventWorkspacePersistence(ws: string, state: 'support' | 'closed'): void {
	if (!admin) return;
	privateWorkspaces.set(ws, state);
	// Outranks every question asked so far, except the newest one's own answer.
	const asked = pending.get(ws);
	if (asked) asked.earlier = { token: asked.token, answer: 'private' };
	confirmed.delete(ws);
	if (state === 'closed') {
		for (const listener of closeListeners) listener(ws);
	}
	try {
		for (let i = localStorage.length - 1; i >= 0; i--) {
			const key = localStorage.key(i);
			if (key && workspaceStorageKey(key, ws)) localStorage.removeItem(key);
		}
	} catch {
		// Storage is optional.
	}
}
