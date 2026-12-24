import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import {
	EVIL_NAME,
	FSI,
	PDI,
	expectFsiPdi,
	expectIsolated
} from '#lib/attachments/bidiIsolation.testutil.ts';
import type {
	AttachmentListItem,
	AttachmentListResponse,
	WorkspaceStorageInfo,
} from '#lib/types/index.ts';

// TASK-2418. The Storage tab lives at `/{user}/{ws}/settings` — ONE SvelteKit
// route — so switching workspaces changes `wsSlug` under a MOUNTED component.
// These tests drive that switch and pin the reactive reload: fresh rows, fresh
// usage, no stale scope, and a loading state that can't strand when the switch
// happens mid-flight.

const listDeletedMock = vi.fn();
const listMock =
	vi.fn<(ws: string, filters: Record<string, unknown>) => Promise<AttachmentListResponse>>();
const usageMock = vi.fn<(ws: string) => Promise<WorkspaceStorageInfo>>();
const deleteMock = vi.fn<(ws: string, id: string) => Promise<void>>();
const announceMock = vi.fn<(ws: string, id: string) => void>();
const toastMock = vi.fn<(message: string, kind?: string) => void>();
const toastActions: Array<{ label: string; onAction: () => void }> = [];
const restoreMock = vi.fn<(ws: string, id: string) => Promise<unknown>>();
const deletionListeners = new Set<() => void>();
const restoredListeners = new Set<
	(event: { workspaceSlug: string; attachmentId: string; itemId: string | null }) => void
>();

// Identity epoch double: `moveIdentity` is what a sign-out / sign-in does.
// `onIdentityChange` is required by any module that subscribes at load.
const auth = vi.hoisted(() => {
	let epoch = 0;
	return {
		moveIdentity() {
			epoch += 1;
		},
		reset() {
			epoch = 0;
		},
		identityFence() {
			const captured = epoch;
			return () => epoch === captured;
		},
		onIdentityChange(_fn: (previousUserId: string) => void) {
			return () => {};
		},
	};
});
vi.mock('#lib/stores/auth.svelte.ts', () => ({ authStore: auth }));

class FakeApiError extends Error {
	code: string;
	constructor(code: string) {
		super(code);
		this.code = code;
	}
}

vi.mock('#lib/api/client.ts', () => ({
	PadApiError: FakeApiError,
	api: {
		attachments: {
			listDeleted: (ws: string, filters: Record<string, unknown>) => listDeletedMock(ws, filters),
			list: (ws: string, filters: Record<string, unknown>) => listMock(ws, filters),
			storageUsage: (ws: string) => usageMock(ws),
			downloadUrl: (ws: string, id: string, variant?: string) =>
				`/api/v1/workspaces/${ws}/attachments/${id}${variant ? `?variant=${variant}` : ''}`,
			delete: (ws: string, id: string) => deleteMock(ws, id),
			restore: (ws: string, id: string) => restoreMock(ws, id),
		},
	},
}));

vi.mock('$app/state', () => ({
	page: { params: { username: 'dave', workspace: 'ws-a' }, url: new URL('http://x/') },
}));

vi.mock('#lib/attachments/events.ts', () => ({
	announceAttachmentDeleted: (ws: string, id: string) => announceMock(ws, id),
	// The restore channel fans out to the tab's real subscription.
	announceAttachmentRestored: (ws: string, id: string, itemId?: string | null) => {
		for (const fn of restoredListeners) fn({ workspaceSlug: ws, attachmentId: id, itemId: itemId ?? null });
	},
	registerAttachmentDeletionListener: (fn: () => void) => { deletionListeners.add(fn); return () => deletionListeners.delete(fn); },
	registerAttachmentRestoredListener: (
		fn: (event: { workspaceSlug: string; attachmentId: string; itemId: string | null }) => void
	) => {
		restoredListeners.add(fn);
		return () => restoredListeners.delete(fn);
	},
}));

vi.mock('#lib/components/editor/attachment-metadata.ts', () => ({
	invalidateAttachmentMetadata: vi.fn(),
}));

vi.mock('#lib/stores/toast.svelte.ts', () => ({
	toastStore: {
		show: (
			message: string,
			kind?: string,
			_duration?: number,
			_link?: string,
			action?: { label: string; onAction: () => void }
		) => {
			if (action) toastActions.push(action);
			toastMock(message, kind);
		},
	},
}));

const { default: StorageTab } = await import('./StorageTab.svelte');

function att(overrides: Partial<AttachmentListItem> & { id: string }): AttachmentListItem {
	return {
		workspace_id: 'ws-1',
		uploaded_by: 'u-1',
		storage_key: `key/${overrides.id}`,
		content_hash: `hash-${overrides.id}`,
		mime_type: 'application/pdf',
		size_bytes: 2048,
		filename: `${overrides.id}.pdf`,
		created_at: '2026-08-01T00:00:00Z',
		...overrides,
	};
}

function response(attachments: AttachmentListItem[]): AttachmentListResponse {
	return { attachments, total: attachments.length, limit: 50, offset: 0 };
}

function usage(used: number): WorkspaceStorageInfo {
	return { used_bytes: used, limit_bytes: 1000, override_active: false } as WorkspaceStorageInfo;
}

/** A promise plus its resolver, so a test can control when a fetch lands. */
function deferred<T>() {
	let resolve!: (value: T) => void;
	let reject!: (err: unknown) => void;
	const promise = new Promise<T>((res, rej) => {
		resolve = res;
		reject = rej;
	});
	return { promise, resolve, reject };
}

// Reactive props object so a test can flip `wsSlug` the way the settings route
// does when the user switches workspaces while this tab is open.
const props = $state<{ wsSlug: string; collections: []; initialItemId: string }>({
	wsSlug: 'ws-a',
	collections: [],
	initialItemId: '',
});

describe('StorageTab workspace switching', () => {
	let target: HTMLElement;
	let instance: ReturnType<typeof mount> | undefined;

	beforeEach(() => {
		listDeletedMock.mockReset();
		listDeletedMock.mockResolvedValue({ available: false });
		listMock.mockReset();
		listMock.mockResolvedValue(response([]));
		usageMock.mockReset();
		usageMock.mockResolvedValue(usage(1));
		deleteMock.mockReset();
		deleteMock.mockResolvedValue(undefined);
		announceMock.mockReset();
		toastMock.mockReset();
		toastActions.length = 0;
		restoreMock.mockReset();
		auth.reset();
		props.wsSlug = 'ws-a';
		props.initialItemId = '';
		target = document.body.appendChild(document.createElement('div'));
	});

	afterEach(() => {
		if (instance) unmount(instance);
		instance = undefined;
		target.remove();
	});

	function mountTab() {
		instance = mount(StorageTab, { target, props });
		flushSync();
	}

	async function settle() {
		for (let i = 0; i < 6; i++) await Promise.resolve();
		flushSync();
	}

	function rows(): HTMLElement[] {
		return Array.from(target.querySelectorAll<HTMLElement>('.att-row'));
	}

	function text(): string {
		return target.textContent ?? '';
	}

	/**
	 * The delete confirmation is an in-app drill-down as of TASK-2425
	 * (PLAN-2392 DR-18) — the same one the item strip and the options panel
	 * show — rather than a browser-native `confirm()`. It is portaled to
	 * <body> like every other Menu, so it is queried document-wide.
	 */
	function confirmPanel(): HTMLElement | null {
		return document.querySelector<HTMLElement>('[role="menu"]');
	}

	/** Click a row's Delete, then the destructive row of the confirmation. */
	function deleteAndConfirm(index = 0) {
		Array.from(target.querySelectorAll<HTMLButtonElement>('.btn-remove'))[index].click();
		flushSync();
		const confirmRow = Array.from(
			document.querySelectorAll<HTMLElement>('[role="menu"] [role="menuitem"]')
		).find((el) => el.querySelector('.mi-label')?.textContent?.trim() === 'Delete file');
		confirmRow!.click();
		flushSync();
	}

	it('loads exactly once on mount', async () => {
		mountTab();
		await settle();

		expect(listMock).toHaveBeenCalledTimes(1);
		expect(listMock).toHaveBeenCalledWith('ws-a', expect.anything());
		expect(usageMock).toHaveBeenCalledTimes(1);
		expect(usageMock).toHaveBeenCalledWith('ws-a');
	});

	it('reloads the list and the usage figure when the workspace changes', async () => {
		listMock.mockResolvedValueOnce(response([att({ id: 'a1', filename: 'from-a.pdf' })]));
		usageMock.mockResolvedValueOnce(usage(111));
		mountTab();
		await settle();
		expect(rows()).toHaveLength(1);
		expect(text()).toContain('from-a.pdf');
		expect(text()).toContain('111 B');

		listMock.mockResolvedValueOnce(response([att({ id: 'b1', filename: 'from-b.pdf' })]));
		usageMock.mockResolvedValueOnce(usage(222));
		props.wsSlug = 'ws-b';
		flushSync();
		await settle();

		expect(listMock).toHaveBeenCalledTimes(2);
		expect(listMock).toHaveBeenLastCalledWith('ws-b', expect.anything());
		expect(usageMock).toHaveBeenLastCalledWith('ws-b');
		expect(rows()).toHaveLength(1);
		expect(text()).toContain('from-b.pdf');
		expect(text()).not.toContain('from-a.pdf');
		expect(text()).toContain('222 B');
	});

	it('drops the old workspace item scope when the workspace changes', async () => {
		props.initialItemId = 'item-in-a';
		mountTab();
		await settle();
		expect(listMock).toHaveBeenLastCalledWith(
			'ws-a',
			expect.objectContaining({ item_id: 'item-in-a' })
		);
		expect(target.querySelector('.item-scope')).not.toBeNull();

		// A workspace switch without a deep link: the scope named an item in the
		// workspace the user just left, so it must not narrow the new list.
		props.wsSlug = 'ws-b';
		props.initialItemId = '';
		flushSync();
		await settle();

		expect(listMock).toHaveBeenCalledTimes(2);
		expect(listMock).toHaveBeenLastCalledWith('ws-b', expect.not.objectContaining({ item_id: 'item-in-a' }));
		expect(target.querySelector('.item-scope')).toBeNull();
	});

	it('does not strand the loading state when the switch happens mid-flight', async () => {
		const slowA = deferred<AttachmentListResponse>();
		listMock.mockReturnValueOnce(slowA.promise);
		mountTab();
		await settle();
		expect(text()).toContain('Loading');

		listMock.mockResolvedValueOnce(response([att({ id: 'b1', filename: 'from-b.pdf' })]));
		props.wsSlug = 'ws-b';
		flushSync();
		await settle();

		// B landed; the tab is showing B even though A is still outstanding.
		expect(text()).toContain('from-b.pdf');
		expect(text()).not.toContain('Loading attachments');

		// A's superseded response resolves late and must change nothing — in
		// particular it must not re-raise the loading gate or paint its rows.
		slowA.resolve(response([att({ id: 'a1', filename: 'from-a.pdf' })]));
		await settle();
		expect(text()).toContain('from-b.pdf');
		expect(text()).not.toContain('from-a.pdf');
		expect(text()).not.toContain('Loading attachments');
	});

	it('ignores the first load of an A→B→A round trip, where the workspace matches again', async () => {
		// The workspace fence can't see this one: by the time A's FIRST response
		// lands, `wsSlug` is back at 'ws-a'. Only the generation distinguishes it
		// from the load that is actually current.
		const staleA = deferred<AttachmentListResponse>();
		const staleUsageA = deferred<WorkspaceStorageInfo>();
		listMock.mockReturnValueOnce(staleA.promise);
		usageMock.mockReturnValueOnce(staleUsageA.promise);
		mountTab();
		await settle();

		props.wsSlug = 'ws-b';
		flushSync();
		await settle();

		const freshA = deferred<AttachmentListResponse>();
		listMock.mockReturnValueOnce(freshA.promise);
		usageMock.mockResolvedValueOnce(usage(333));
		props.wsSlug = 'ws-a';
		flushSync();
		await settle();

		// The first A load resolves late. It must not lower the whole-tab gate
		// (the current A load is still pending) nor paint its rows or usage.
		staleA.resolve(response([att({ id: 'stale', filename: 'stale-a.pdf' })]));
		staleUsageA.resolve(usage(999));
		await settle();
		expect(text()).toContain('Loading storage…');
		expect(text()).not.toContain('stale-a.pdf');
		expect(text()).not.toContain('999 B');

		// The current one does.
		freshA.resolve(response([att({ id: 'fresh', filename: 'fresh-a.pdf' })]));
		await settle();
		expect(text()).not.toContain('Loading storage…');
		expect(text()).toContain('fresh-a.pdf');
		expect(text()).not.toContain('stale-a.pdf');
	});

	it('fences a delete on the workspace it was issued for', async () => {
		// The delete used the LIVE `wsSlug` after its own await, so an A→B switch
		// mid-request let A's success handling announce the deletion and reload
		// against B — a success toast for a row the user is no longer looking at,
		// and a refetch of B's list on A's completion.
		//
		// The broadcast is deliberately NOT fenced: it is a global side effect
		// keyed by (workspace, id), and a switch says nothing about whether the
		// row is gone.
		listMock.mockResolvedValueOnce(response([att({ id: 'a1', filename: 'from-a.pdf' })]));
		mountTab();
		await settle();
		expect(rows()).toHaveLength(1);

		const slowDelete = deferred<void>();
		deleteMock.mockReturnValueOnce(slowDelete.promise);
		deleteAndConfirm();
		expect(deleteMock).toHaveBeenCalledWith('ws-a', 'a1');

		listMock.mockResolvedValueOnce(response([att({ id: 'b1', filename: 'from-b.pdf' })]));
		props.wsSlug = 'ws-b';
		flushSync();
		await settle();
		expect(text()).toContain('from-b.pdf');
		toastMock.mockClear();
		const listCalls = listMock.mock.calls.length;

		slowDelete.resolve();
		await settle();

		// Announced against the workspace the DELETE targeted...
		expect(announceMock).toHaveBeenCalledWith('ws-a', 'a1');
		// ...but no toast over B, and no reload of B on A's completion.
		expect(toastMock).not.toHaveBeenCalled();
		expect(listMock.mock.calls.length).toBe(listCalls);
		expect(text()).toContain('from-b.pdf');
	});

	it('still suppresses a delete continuation after an A→B→A round trip', async () => {
		// The identity is back to ws-a by the time the delete resolves, so an
		// identity compare alone lets it through. Only a view GENERATION can tell
		// "never left" from "left and came back" — which is why the mutation
		// fence is not the paint token.
		listMock.mockResolvedValueOnce(response([att({ id: 'a1', filename: 'from-a.pdf' })]));
		mountTab();
		await settle();

		const slowDelete = deferred<void>();
		deleteMock.mockReturnValueOnce(slowDelete.promise);
		deleteAndConfirm();
		expect(deleteMock).toHaveBeenCalledWith('ws-a', 'a1');

		props.wsSlug = 'ws-b';
		flushSync();
		await settle();
		props.wsSlug = 'ws-a';
		flushSync();
		await settle();

		toastMock.mockClear();
		const listCalls = listMock.mock.calls.length;
		slowDelete.resolve();
		await settle();

		expect(announceMock).toHaveBeenCalledWith('ws-a', 'a1');
		// No toast: it belongs to the view that was on screen when the delete
		// started, and the user has been elsewhere since.
		expect(toastMock).not.toHaveBeenCalled();
		// But the tab IS showing ws-a again, and the list it repainted on the way
		// back can have raced the DELETE — so the corrective refetch still runs,
		// against ws-a.
		expect(listMock.mock.calls.length).toBe(listCalls + 1);
		expect(listMock).toHaveBeenLastCalledWith('ws-a', expect.anything());
	});

	it('does not toast or refetch for a delete that resolves after unmount', async () => {
		listMock.mockResolvedValueOnce(response([att({ id: 'a1', filename: 'from-a.pdf' })]));
		mountTab();
		await settle();

		const slowDelete = deferred<void>();
		deleteMock.mockReturnValueOnce(slowDelete.promise);
		deleteAndConfirm();

		unmount(instance!);
		instance = undefined;
		toastMock.mockClear();
		const listCalls = listMock.mock.calls.length;

		slowDelete.resolve();
		await settle();

		// The broadcast still fires — other surfaces need the proof — but
		// nothing writes into a dead instance.
		expect(announceMock).toHaveBeenCalledWith('ws-a', 'a1');
		expect(toastMock).not.toHaveBeenCalled();
		expect(listMock.mock.calls.length).toBe(listCalls);
	});

	it('does not toast for a list or usage request that fails after unmount', async () => {
		// The loaders are plain async functions, not effects, so nothing retires
		// their tokens on destroy unless onDestroy does it — and an error toast
		// for a tab that is gone is a global side effect the user still sees.
		const slowList = deferred<AttachmentListResponse>();
		const slowUsage = deferred<WorkspaceStorageInfo>();
		listMock.mockReturnValueOnce(slowList.promise);
		usageMock.mockReturnValueOnce(slowUsage.promise);
		mountTab();
		await settle();

		unmount(instance!);
		instance = undefined;
		toastMock.mockReset();

		slowList.reject(new Error('list blew up'));
		slowUsage.reject(new Error('usage blew up'));
		await settle();

		expect(toastMock).not.toHaveBeenCalled();
	});

	it('refuses a delete click that lands after the workspace already switched', async () => {
		// Props update synchronously and the reload effect flushes later, so a
		// click can land on the previous workspace's still-painted row while
		// `wsSlug` already reads the next one. No fence after the await can
		// unsend that request, so the entry fence has to refuse it.
		listMock.mockResolvedValueOnce(response([att({ id: 'a1', filename: 'from-a.pdf' })]));
		mountTab();
		await settle();

		props.wsSlug = 'ws-b';
		// No flushSync between the switch and the click: that IS the window.
		target.querySelector<HTMLButtonElement>('.btn-remove')?.click();
		flushSync();
		await settle();

		expect(deleteMock).not.toHaveBeenCalled();
		// Not even prompted — the row the user aimed at belongs to a workspace
		// this tab is no longer showing.
		expect(confirmPanel()).toBeNull();
	});

	it('sends one DELETE even if the row is confirmed twice while the first is in flight', async () => {
		// `confirm()` blocked the thread, so a second confirmation could not be
		// raised while a request was in flight. An in-app one can — and unlike
		// the item strip, this list does not remove the row optimistically, so
		// the same row stays clickable throughout. Two DELETEs for one row means
		// the second 404s and the user sees a success AND an "already deleted"
		// for a single action.
		listMock.mockResolvedValueOnce(response([att({ id: 'a1', filename: 'doc.pdf' })]));
		mountTab();
		await settle();

		const slowDelete = deferred<void>();
		deleteMock.mockReturnValueOnce(slowDelete.promise);
		deleteAndConfirm();
		expect(deleteMock).toHaveBeenCalledTimes(1);

		deleteAndConfirm();
		expect(deleteMock).toHaveBeenCalledTimes(1);

		// Fail it: the row stays in the list, which is exactly the case where a
		// guard that is never released would strand it as undeletable forever.
		listMock.mockResolvedValueOnce(response([att({ id: 'a1', filename: 'doc.pdf' })]));
		slowDelete.reject(new Error('network'));
		await settle();
		expect(rows()).toHaveLength(1);

		deleteMock.mockResolvedValueOnce(undefined);
		listMock.mockResolvedValueOnce(response([]));
		deleteAndConfirm();
		expect(deleteMock).toHaveBeenCalledTimes(2);
	});

	it('treats a 404 as authoritative, exactly like a success', async () => {
		// The 404 arm claims parity with the success arm — same broadcast, same
		// refresh — and nothing tested it: the shared descriptor's 404 test
		// covers a different implementation.
		listMock.mockResolvedValueOnce(response([att({ id: 'a1', filename: 'gone.pdf' })]));
		mountTab();
		await settle();

		deleteMock.mockRejectedValueOnce(new FakeApiError('not_found'));
		listMock.mockResolvedValueOnce(response([]));
		deleteAndConfirm();
		await settle();

		// Broadcast like a success, so other surfaces reconcile...
		expect(announceMock).toHaveBeenCalledWith('ws-a', 'a1');
		// ...told as information, not as a failure...
		expect(toastMock).toHaveBeenCalledWith(expect.stringContaining('already deleted'), 'info');
		expect(toastMock).not.toHaveBeenCalledWith(expect.anything(), 'error');
		// ...and the stale row is gone from the list.
		expect(rows()).toHaveLength(0);
	});

	it('offers Undo after a confirmed delete, and the restore reloads the list', async () => {
		listMock.mockResolvedValueOnce(response([att({ id: 'a1', filename: 'kept.pdf' })]));
		mountTab();
		await settle();
		listMock.mockResolvedValueOnce(response([]));
		deleteAndConfirm();
		await settle();
		expect(rows()).toHaveLength(0);
		expect(toastMock).toHaveBeenCalledWith('Deleted ' + FSI + 'kept.pdf' + PDI, 'success');
		expect(toastActions.map((a) => a.label)).toEqual(['Undo']);

		restoreMock.mockResolvedValueOnce({ id: 'a1', item_id: null });
		listMock.mockResolvedValueOnce(response([att({ id: 'a1', filename: 'kept.pdf' })]));
		toastActions[0].onAction();
		await settle();
		await settle();

		expect(restoreMock).toHaveBeenCalledWith('ws-a', 'a1');
		expect(rows()).toHaveLength(1);
		expect(text()).toContain('kept.pdf');
	});

	it('offers no Undo for a delete that 404s', async () => {
		listMock.mockResolvedValueOnce(response([att({ id: 'a1' })]));
		mountTab();
		await settle();
		deleteMock.mockRejectedValueOnce(new FakeApiError('not_found'));
		deleteAndConfirm();
		await settle();
		expect(toastActions).toHaveLength(0);
	});

	it('does not reload for a restore in another workspace', async () => {
		listMock.mockResolvedValueOnce(response([att({ id: 'a1' })]));
		mountTab();
		await settle();
		const calls = listMock.mock.calls.length;
		for (const fn of restoredListeners) fn({ workspaceSlug: 'ws-b', attachmentId: 'x', itemId: null });
		await settle();
		expect(listMock.mock.calls.length).toBe(calls);
	});

	it('sends no DELETE when the user identity changed while the confirmation was open', async () => {
		listMock.mockResolvedValueOnce(response([att({ id: 'a1' })]));
		mountTab();
		await settle();
		Array.from(target.querySelectorAll<HTMLButtonElement>('.btn-remove'))[0].click();
		flushSync();
		auth.moveIdentity();
		Array.from(document.querySelectorAll<HTMLElement>('[role="menu"] [role="menuitem"]'))
			.find((el) => el.querySelector('.mi-label')?.textContent?.trim() === 'Delete file')!
			.click();
		flushSync();
		await settle();
		expect(deleteMock).not.toHaveBeenCalled();
	});

	it('ignores a superseded usage response and its error toast', async () => {
		const slowA = deferred<WorkspaceStorageInfo>();
		usageMock.mockReturnValueOnce(slowA.promise);
		mountTab();
		await settle();

		usageMock.mockResolvedValueOnce(usage(222));
		props.wsSlug = 'ws-b';
		flushSync();
		await settle();
		expect(text()).toContain('222 B');

		slowA.reject(new Error('workspace a is gone'));
		await settle();
		expect(text()).toContain('222 B');
		expect(toastMock).not.toHaveBeenCalled();
	});

	// TASK-4195: a right-to-left override in a file name must not reorder the row.
	it('isolates the file name in the row, its attributes and its toasts', async () => {
		listMock.mockResolvedValueOnce(
			response([
				att({ id: 'a1', filename: EVIL_NAME }),
				att({ id: 'a2', filename: EVIL_NAME, mime_type: 'image/png' }),
			])
		);
		mountTab();
		await settle();

		expectIsolated(target.querySelector('.att-filename')!, EVIL_NAME);
		expectFsiPdi(target.querySelector('.att-filename')!.getAttribute('title'), EVIL_NAME);
		expectFsiPdi(target.querySelector('img')!.getAttribute('alt'), EVIL_NAME);
		const remove = target.querySelector<HTMLElement>('.btn-remove')!;
		expectFsiPdi(remove.getAttribute('aria-label'), EVIL_NAME);

		deleteAndConfirm();
		await settle();
		expect(toastMock).toHaveBeenCalledWith('Deleted ' + FSI + EVIL_NAME + PDI, 'success');
	});

	it('isolates the name in the already-deleted toast and the confirmation', async () => {
		listMock.mockResolvedValueOnce(response([att({ id: 'a1', filename: EVIL_NAME })]));
		mountTab();
		await settle();
		deleteMock.mockRejectedValueOnce(new FakeApiError('not_found'));
		listMock.mockResolvedValueOnce(response([]));
		Array.from(target.querySelectorAll<HTMLButtonElement>('.btn-remove'))[0].click();
		flushSync();
		expectFsiPdi(confirmPanel()?.getAttribute('aria-label'), EVIL_NAME);
		// Accurate about Undo and retention, not about GC internals.
		expect(document.querySelector('.attachment-delete-prompt')?.textContent).toContain(
			'You can undo this right after. Deleted files are kept for a while, then removed.'
		);
		Array.from(document.querySelectorAll<HTMLElement>('[role="menu"] [role="menuitem"]'))
			.find((el) => el.querySelector('.mi-label')?.textContent?.trim() === 'Delete file')!
			.click();
		flushSync();
		await settle();
		expect(toastMock).toHaveBeenCalledWith(FSI + EVIL_NAME + PDI + ' was already deleted', 'info');
	});
	function deletedPage(canRestore = true) {
		return { available: true, ...response([{ ...att({ id: 'deleted', filename: 'removed.pdf' }), deleted_at: '2026-12-01T00:00:00Z', restore_until: '2026-12-31T15:00:00Z', purge_at: '2026-12-31T15:15:00Z', can_restore: canRestore, restore_blocked_reason: canRestore ? undefined : 'needs_edit_permission' }]), restore_window_seconds: 3600 };
	}
	function button(label: string) {
		return Array.from(target.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.trim() === label)!;
	}
	async function openDeleted() {
		mountTab(); await settle(); button('Recently deleted').click(); flushSync(); await settle();
	}
	it('hides the recently deleted toggle when unavailable', async () => {
		mountTab(); await settle();
		expect(listDeletedMock).toHaveBeenCalledWith('ws-a', { limit: 1 });
		expect(button('Recently deleted')).toBeUndefined();
	});
	it('switches to deleted rows, showing deadlines without fetching bytes', async () => {
		listDeletedMock.mockResolvedValue(deletedPage());
		await openDeleted();
		expect(listDeletedMock).toHaveBeenLastCalledWith('ws-a', expect.objectContaining({ sort: 'deleted_at_desc', offset: 0 }));
		expect(text()).toContain('Restore until'); expect(text()).toContain('Permanently deleted');
		expect(target.querySelector('img')).toBeNull(); expect(button('Delete')).toBeUndefined();
	});
	it('disables restore with an accessible blocked reason', async () => {
		listDeletedMock.mockResolvedValue(deletedPage(false)); await openDeleted();
		const restore = button('Restore');
		expect(restore.disabled).toBe(true);
		expect(restore.title).toBe('You need edit access to this item to restore it');
		expect(document.getElementById(restore.getAttribute('aria-describedby')!)?.textContent).toBe(restore.title);
	});
	it('restores in place, removes the row and reloads usage and the list', async () => {
		listDeletedMock.mockResolvedValue(deletedPage()); await openDeleted();
		const calls = listDeletedMock.mock.calls.length; const usageCalls = usageMock.mock.calls.length;
		listDeletedMock.mockResolvedValue({ available: true, ...response([]), restore_window_seconds: 3600 });
		restoreMock.mockResolvedValue({ item_id: null });
		button('Restore').click(); await settle(); await settle();
		expect(restoreMock).toHaveBeenCalledWith('ws-a', 'deleted');
		expect(text()).not.toContain('removed.pdf');
		expect(listDeletedMock.mock.calls.length).toBeGreaterThan(calls);
		expect(usageMock.mock.calls.length).toBeGreaterThan(usageCalls);
	});
	it('uses distinct unfiltered and filtered deleted empty states', async () => {
		listDeletedMock.mockResolvedValue({ available: true, ...response([]), restore_window_seconds: 3600 });
		await openDeleted(); expect(text()).toContain('No recently deleted files.');
		const select = target.querySelector<HTMLSelectElement>('select')!;
		select.value = 'image'; select.dispatchEvent(new Event('change', { bubbles: true })); await settle();
		expect(text()).toContain('No deleted files match the current filters.');
	});
	it('keeps the toggle on probe errors and offers Retry for list errors', async () => {
		listDeletedMock.mockRejectedValue(new Error('offline')); await openDeleted();
		expect(text()).toContain("Couldn't load attachments."); expect(button('Retry')).toBeDefined();
	});
	it('refetches the deleted view on delete events', async () => {
		listDeletedMock.mockResolvedValue(deletedPage()); await openDeleted();
		const calls = listDeletedMock.mock.calls.length;
		for (const listener of deletionListeners) listener(); await settle();
		expect(listDeletedMock.mock.calls.length).toBe(calls + 1);
	});
	it('drops deleted results after switching back to Files', async () => {
		listDeletedMock.mockResolvedValueOnce(deletedPage()); mountTab(); await settle();
		const slow = deferred<ReturnType<typeof deletedPage>>(); listDeletedMock.mockReturnValueOnce(slow.promise);
		button('Recently deleted').click(); flushSync();
		button('Files').click(); flushSync(); await settle();
		slow.resolve(deletedPage()); await settle(); expect(text()).not.toContain('removed.pdf');
	});

	it('does not hold Files behind a slow availability probe', async () => {
		const slow = deferred<ReturnType<typeof deletedPage>>();
		listDeletedMock.mockReturnValueOnce(slow.promise);
		listMock.mockResolvedValue(response([att({ id: 'live', filename: 'live.pdf' })]));
		mountTab();
		await settle();
		expect(text()).toContain('live.pdf');
		slow.resolve(deletedPage());
		await settle();
		expect(button('Recently deleted')).toBeDefined();
	});

	it('drops a deleted response superseded by a filter change', async () => {
		listDeletedMock.mockResolvedValue(deletedPage());
		await openDeleted();
		const slow = deferred<ReturnType<typeof deletedPage>>();
		listDeletedMock.mockReturnValueOnce(slow.promise);
		const select = target.querySelector<HTMLSelectElement>('select')!;
		select.value = 'image';
		select.dispatchEvent(new Event('change', { bubbles: true }));
		listDeletedMock.mockResolvedValue({ available: true, ...response([]), restore_window_seconds: 3600 });
		select.value = 'audio';
		select.dispatchEvent(new Event('change', { bubbles: true }));
		await settle();
		slow.resolve(deletedPage());
		await settle();
		expect(text()).toContain('No deleted files match the current filters.');
		expect(text()).not.toContain('removed.pdf');
	});

	it('disables an in-flight restore and refetches after failure', async () => {
		listDeletedMock.mockResolvedValue(deletedPage());
		await openDeleted();
		const slow = deferred<unknown>();
		restoreMock.mockReturnValueOnce(slow.promise);
		button('Restore').click();
		flushSync();
		expect(button('Restoring…').disabled).toBe(true);
		const calls = listDeletedMock.mock.calls.length;
		listDeletedMock.mockResolvedValue({ available: true, ...response([]), restore_window_seconds: 3600 });
		slow.reject(new FakeApiError('attachment_expired'));
		await settle();
		expect(listDeletedMock.mock.calls.length).toBe(calls + 1);
		expect(text()).toContain('No recently deleted files.');
	});

	it('still reports a Files delete that fails after switching to Recently deleted', async () => {
		// The view switch does not change the workspace, so a delete in flight
		// keeps its error toast: without it the user could think it succeeded.
		listDeletedMock.mockResolvedValue(deletedPage());
		listMock.mockResolvedValueOnce(response([att({ id: 'a1', filename: 'doomed.pdf' })]));
		mountTab();
		await settle();
		const slowDelete = deferred<void>();
		deleteMock.mockReturnValueOnce(slowDelete.promise);
		deleteAndConfirm();
		button('Recently deleted').click();
		flushSync();
		await settle();
		toastMock.mockClear();
		slowDelete.reject(new Error('server error'));
		await settle();
		expect(toastMock).toHaveBeenCalledWith('server error', 'error');
	});

	it('still offers Undo for a Files delete that succeeds after switching views', async () => {
		listDeletedMock.mockResolvedValue(deletedPage());
		listMock.mockResolvedValueOnce(response([att({ id: 'a1', filename: 'kept.pdf' })]));
		mountTab();
		await settle();
		const slowDelete = deferred<void>();
		deleteMock.mockReturnValueOnce(slowDelete.promise);
		deleteAndConfirm();
		button('Recently deleted').click();
		flushSync();
		await settle();
		slowDelete.resolve();
		await settle();
		expect(toastActions.map((a) => a.label)).toEqual(['Undo']);
	});

	it('leaves Files untouched when a restore started in Recently deleted lands after the switch', async () => {
		listDeletedMock.mockResolvedValue(deletedPage());
		listMock.mockResolvedValue(response([att({ id: 'live', filename: 'live.pdf' })]));
		await openDeleted();
		const slow = deferred<unknown>();
		restoreMock.mockReturnValueOnce(slow.promise);
		button('Restore').click();
		flushSync();
		button('Files').click();
		flushSync();
		await settle();
		expect(text()).toContain('live.pdf');
		const filesCalls = listMock.mock.calls.length;
		slow.resolve({ item_id: null });
		await settle();
		await settle();
		// The restore's local edits (drop the row, decrement, page back) belonged
		// to the deleted view; Files keeps its rows and count.
		expect(text()).toContain('live.pdf');
		expect(text()).toContain('Showing 1');
		// Its broadcast still refreshes the list on screen, once.
		expect(listMock.mock.calls.length).toBe(filesCalls + 1);
	});

});
