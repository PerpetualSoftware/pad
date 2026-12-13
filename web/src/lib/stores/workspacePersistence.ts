// The index and collection list share one database. Keep this policy free of
// store imports so the database can consult it before even opening a handle.
// Only a fresh /me answer can authorize storage for an admin. The UI may
// still be displaying the previous answer while the new one is in flight.
let admin = '';
let confirmed = '';
let pending: { ws: string; ready: Promise<boolean>; finish: (allowed: boolean) => void } | undefined;
const privateWorkspaces = new Map<string, 'support' | 'closed'>();

export function setPersistenceAdmin(id: string): void {
	if (id === admin) return;
	admin = id;
	confirmed = '';
	pending?.finish(false);
	pending = undefined;
	privateWorkspaces.clear();
}

export function beginMembership(ws: string): void {
	if (!admin) return;
	confirmed = '';
	pending?.finish(false);
	let finish!: (allowed: boolean) => void;
	const ready = new Promise<boolean>((resolve) => { finish = resolve; });
	pending = { ws, ready, finish };
}

export function finishMembership(ws: string, allowed: boolean): void {
	if (!admin || pending?.ws !== ws) return;
	confirmed = allowed ? ws : '';
	if (allowed) privateWorkspaces.delete(ws);
	pending.finish(allowed);
	pending = undefined;
}

export function pendingMembership(ws: string): Promise<boolean> | undefined {
	return pending?.ws === ws ? pending.ready : undefined;
}

export function canPersistWorkspace(ws: string): boolean {
	return !admin || (!!ws && confirmed === ws);
}

const closeListeners = new Set<(ws: string) => void>();

export function onWorkspaceClosed(listener: (ws: string) => void): void {
	closeListeners.add(listener);
}

export function workspaceClosed(ws: string): boolean {
	return privateWorkspaces.get(ws) === 'closed';
}

export function isPrivateWorkspace(ws: string): boolean {
	return privateWorkspaces.has(ws);
}

// Some scroll keys include an item slug, a tag or search text in the URL.
export function canPersistScroll(key: string): boolean {
	return !admin || (!!confirmed && key.startsWith(`pad-last-scroll-${confirmed}-/`));
}

export function preventWorkspacePersistence(ws: string, state: 'support' | 'closed'): void {
	if (!admin) return;
	privateWorkspaces.set(ws, state);
	if (confirmed === ws) confirmed = '';
	if (state === 'closed') {
		for (const listener of closeListeners) listener(ws);
	}
	try {
		for (let i = localStorage.length - 1; i >= 0; i--) {
			const key = localStorage.key(i);
			if (key?.startsWith(`pad-last-scroll-${ws}-/`)) localStorage.removeItem(key);
		}
		localStorage.removeItem(`pad-last-route-${ws}`);
	} catch {
		// Storage is optional.
	}
}
