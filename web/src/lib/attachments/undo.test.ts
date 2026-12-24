// Undo for an attachment delete: the toast, the identity fence around the
// restore call, the error mapping, and the restore announce.
import { describe, it, expect, vi, beforeEach } from 'vitest';
import type { ToastAction } from '#lib/stores/toast.svelte.ts';

const restoreMock = vi.fn<(ws: string, id: string) => Promise<unknown>>();

const { FakeApiError } = vi.hoisted(() => ({
	FakeApiError: class extends Error {
		code: string;
		details?: Record<string, unknown>;
		constructor(code: string, message = code, details?: Record<string, unknown>) {
			super(message);
			this.code = code;
			this.details = details;
		}
	},
}));

vi.mock('#lib/api/client.ts', () => ({
	PadApiError: FakeApiError,
	api: {
		attachments: {
			restore: (ws: string, id: string) => restoreMock(ws, id),
		},
	},
}));

const announceMock = vi.fn<(ws: string, id: string, itemId?: string | null) => void>();
vi.mock('#lib/attachments/events.ts', () => ({
	announceAttachmentRestored: (ws: string, id: string, itemId?: string | null) =>
		announceMock(ws, id, itemId),
}));

interface ShownToast {
	message: string;
	type: string | undefined;
	duration: number | undefined;
	action: ToastAction | undefined;
}
const shown: ShownToast[] = [];
vi.mock('#lib/stores/toast.svelte.ts', () => ({
	toastStore: {
		show: (
			message: string,
			type?: string,
			duration?: number,
			_link?: string,
			action?: ToastAction
		) => {
			shown.push({ message, type, duration, action });
			return `t${shown.length}`;
		},
	},
}));

const { offerAttachmentUndo } = await import('./undo');

const FSI = '⁨';
const PDI = '⁩';

function deferred<T>() {
	let resolve!: (value: T) => void;
	let reject!: (err: unknown) => void;
	const promise = new Promise<T>((res, rej) => {
		resolve = res;
		reject = rej;
	});
	return { promise, resolve, reject };
}

async function flush() {
	for (let i = 0; i < 5; i++) await Promise.resolve();
}

let identityOk = true;
const isSameIdentity = () => identityOk;

function offer(over: Partial<Parameters<typeof offerAttachmentUndo>[0]> = {}) {
	offerAttachmentUndo({
		workspaceSlug: 'ws',
		attachmentId: 'att-1',
		filename: 'report.pdf',
		isSameIdentity,
		...over,
	});
	const toast = shown[shown.length - 1];
	expect(toast?.action?.label).toBe('Undo');
	return toast;
}

beforeEach(() => {
	restoreMock.mockReset();
	restoreMock.mockResolvedValue({ id: 'att-1', item_id: 'item-A' });
	announceMock.mockReset();
	shown.length = 0;
	identityOk = true;
});

describe('offerAttachmentUndo', () => {
	it('shows a success toast naming the file with an Undo action, and sends nothing yet', () => {
		const toast = offer();
		expect(toast.message).toBe(`Deleted ${FSI}report.pdf${PDI}`);
		expect(toast.type).toBe('success');
		// No explicit duration: the store's actionable default (10 s) applies.
		expect(toast.duration).toBeUndefined();
		expect(restoreMock).not.toHaveBeenCalled();
	});

	it('Undo restores the captured attachment, announces it, then confirms', async () => {
		const order: string[] = [];
		restoreMock.mockImplementation(async () => {
			order.push('restore');
			return { id: 'att-1', item_id: 'item-A' };
		});
		announceMock.mockImplementation(() => order.push('announce'));
		const opts = {
			workspaceSlug: 'ws',
			attachmentId: 'att-1',
			filename: 'report.pdf',
			isSameIdentity,
		};
		offerAttachmentUndo(opts);
		// A caller mutating its object after the offer cannot retarget the Undo.
		opts.workspaceSlug = 'other';
		opts.attachmentId = 'att-OTHER';
		shown[0].action!.onAction();
		await flush();

		expect(restoreMock).toHaveBeenCalledWith('ws', 'att-1');
		expect(announceMock).toHaveBeenCalledWith('ws', 'att-1', 'item-A');
		expect(order).toEqual(['restore', 'announce']);
		expect(shown[1]).toMatchObject({ message: `Restored ${FSI}report.pdf${PDI}`, type: 'success' });
	});

	it('announces with a null item for a row with no parent item', async () => {
		restoreMock.mockResolvedValue({ id: 'att-1', item_id: null });
		offer().action!.onAction();
		await flush();
		expect(announceMock).toHaveBeenCalledWith('ws', 'att-1', null);
	});

	it('sends the restore once, however many times Undo is pressed', async () => {
		const toast = offer();
		toast.action!.onAction();
		toast.action!.onAction();
		await flush();
		expect(restoreMock).toHaveBeenCalledTimes(1);
	});

	it('sends nothing when the identity changed between the delete and the Undo', async () => {
		const toast = offer();
		identityOk = false;
		toast.action!.onAction();
		await flush();
		expect(restoreMock).not.toHaveBeenCalled();
		expect(announceMock).not.toHaveBeenCalled();
		expect(shown).toHaveLength(1);
	});

	it('applies nothing when the identity changed while the restore was in flight', async () => {
		const pending = deferred<unknown>();
		restoreMock.mockReturnValue(pending.promise);
		offer().action!.onAction();
		await flush();
		expect(restoreMock).toHaveBeenCalledTimes(1);
		identityOk = false;
		pending.resolve({ id: 'att-1', item_id: 'item-A' });
		await flush();
		expect(announceMock).not.toHaveBeenCalled();
		expect(shown).toHaveLength(1);
	});

	it('shows no error either when the identity changed before a failed restore landed', async () => {
		const pending = deferred<unknown>();
		restoreMock.mockReturnValue(pending.promise);
		offer().action!.onAction();
		await flush();
		identityOk = false;
		pending.reject(new FakeApiError('internal'));
		await flush();
		expect(shown).toHaveLength(1);
	});

	it('410 names the restore window from the server details', async () => {
		restoreMock.mockRejectedValue(
			new FakeApiError('attachment_expired', 'gone', { restore_window_seconds: 2 * 86400 })
		);
		offer().action!.onAction();
		await flush();
		expect(shown[1].type).toBe('error');
		expect(shown[1].message).toBe(
			`Can't restore ${FSI}report.pdf${PDI}: deleted files can only be restored for 2 days.`
		);
		expect(announceMock).not.toHaveBeenCalled();
	});

	it('410 falls back to a plain sentence when the window is 0 or missing', async () => {
		for (const details of [{ restore_window_seconds: 0 }, undefined]) {
			shown.length = 0;
			restoreMock.mockRejectedValue(new FakeApiError('attachment_expired', 'gone', details));
			offer().action!.onAction();
			await flush();
			expect(shown[1]).toMatchObject({
				type: 'error',
				message: `Can't restore ${FSI}report.pdf${PDI}: the time to restore it has passed.`,
			});
		}
	});

	it('403 plan_limit_exceeded shows the server message verbatim', async () => {
		const serverText = 'Storage limit reached (5 GB on the Free plan).';
		restoreMock.mockRejectedValue(
			new FakeApiError('plan_limit_exceeded', serverText, { feature: 'storage' })
		);
		offer().action!.onAction();
		await flush();
		expect(shown[1]).toMatchObject({ type: 'error', message: serverText });
		expect(announceMock).not.toHaveBeenCalled();
	});

	it('any other failure gets the generic error', async () => {
		for (const err of [new FakeApiError('not_found'), new FakeApiError('internal'), new Error('net')]) {
			shown.length = 0;
			restoreMock.mockRejectedValue(err);
			offer().action!.onAction();
			await flush();
			expect(shown[1]).toMatchObject({
				type: 'error',
				message: `Couldn't restore ${FSI}report.pdf${PDI}.`,
			});
		}
		expect(announceMock).not.toHaveBeenCalled();
	});
});
