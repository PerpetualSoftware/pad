/**
 * Undo for an attachment delete, and the one restore path every surface uses.
 *
 * `restoreAttachmentInPlace` is that path: the toast's Undo calls it, and so
 * do the Recently deleted lists (Settings → Storage, the item strip), which
 * use its result to drop or refetch their row. Everything below about the
 * identity fence and the announce applies to every caller.
 *
 * Every delete point (the item strip, the attachment panel / viewer, Settings →
 * Storage) calls `offerAttachmentUndo` after the server confirmed the delete,
 * and only then: a 404 on delete means the row was already gone, so there is
 * nothing of ours to undo. The toast carries an Undo action for the store's
 * actionable duration (10 s).
 *
 * The workspace and id are CAPTURED at the offer. The restore targets the row
 * that was deleted, wherever the user has navigated since, so a workspace or
 * item switch does not disable Undo. The USER is a different matter: the
 * restore is sent with whoever's cookie is current, so the identity fence the
 * delete ran under is checked before the call (send nothing) and after it
 * (apply nothing: no announce, no toast).
 *
 * On success the row is announced through `announceAttachmentRestored`; the
 * mounted surfaces re-ask the server and repaint only on an `ok`.
 */

import { api, PadApiError } from '#lib/api/client.ts';
import { announceAttachmentRestored } from '#lib/attachments/events.ts';
import { displayFilenameIsolated } from '#lib/attachments/display.ts';
import { toastStore } from '#lib/stores/toast.svelte.ts';

export interface AttachmentUndoOptions {
	/** Workspace the DELETE targeted. */
	workspaceSlug: string;
	attachmentId: string;
	/** For the toast text only. */
	filename: string | null | undefined;
	/** The identity fence the delete was sent under (`authStore.identityFence()`). */
	isSameIdentity: () => boolean;
}

/** Show the "Deleted <name>" toast with an Undo action. */
export function offerAttachmentUndo(opts: AttachmentUndoOptions): void {
	const target: AttachmentUndoOptions = {
		workspaceSlug: opts.workspaceSlug,
		attachmentId: opts.attachmentId,
		filename: opts.filename,
		isSameIdentity: opts.isSameIdentity,
	};
	if (!target.workspaceSlug || !target.attachmentId) return;
	let used = false;
	toastStore.show(
		`Deleted ${displayFilenameIsolated(target.filename)}`,
		'success',
		undefined,
		undefined,
		{
			label: 'Undo',
			onAction: () => {
				if (used) return;
				used = true;
				void restoreAttachmentInPlace(target);
			},
		}
	);
}

export async function restoreAttachmentInPlace(
	target: AttachmentUndoOptions
): Promise<'restored' | 'failed' | 'fenced'> {
	const { workspaceSlug, attachmentId, isSameIdentity } = target;
	const name = displayFilenameIsolated(target.filename);
	if (!isSameIdentity()) return 'fenced';
	let itemId: string | null = null;
	try {
		const row = await api.attachments.restore(workspaceSlug, attachmentId);
		itemId = row?.item_id ?? null;
	} catch (err) {
		if (!isSameIdentity()) return 'fenced';
		toastStore.show(restoreErrorMessage(err, name), 'error');
		return 'failed';
	}
	if (!isSameIdentity()) return 'fenced';
	announceAttachmentRestored(workspaceSlug, attachmentId, itemId);
	toastStore.show(`Restored ${name}`, 'success');
	return 'restored';
}

function restoreErrorMessage(err: unknown, name: string): string {
	const code = err instanceof PadApiError ? err.code : null;
	if (code === 'attachment_expired') {
		const seconds = (err as PadApiError).details?.restore_window_seconds;
		if (typeof seconds === 'number' && Number.isFinite(seconds) && seconds > 0) {
			return `Can't restore ${name}: deleted files can only be restored for ${formatWindow(seconds)}.`;
		}
		return `Can't restore ${name}: the time to restore it has passed.`;
	}
	// The server's sentence already names the limit; rebuilding it here would
	// fork the wording (TASK-788).
	if (code === 'plan_limit_exceeded' && (err as PadApiError).message) {
		return (err as PadApiError).message;
	}
	return `Couldn't restore ${name}.`;
}

function plural(n: number, unit: string): string {
	return `${n} ${unit}${n === 1 ? '' : 's'}`;
}

/** Whole units, rounded down: never promise more time than the server allows. */
function formatWindow(seconds: number): string {
	if (seconds >= 86400) return plural(Math.floor(seconds / 86400), 'day');
	if (seconds >= 3600) return plural(Math.floor(seconds / 3600), 'hour');
	if (seconds >= 60) return plural(Math.floor(seconds / 60), 'minute');
	return plural(Math.floor(seconds), 'second');
}
