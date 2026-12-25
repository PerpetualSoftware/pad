/**
 * The attachment surface's rename form, as state: whether it is up, for which
 * file, the request in flight and the error to show. `AttachmentRenameForm.svelte`
 * renders it; `renameAttachment` sends the request and words its failures.
 *
 * The form belongs to ONE file. It closes when permission goes; the caller closes
 * it when the surface moves to another file. A request already sent is not
 * recalled by either, so its outcome goes to the form while that form is still
 * up, and to a toast otherwise.
 *
 * A rune module (it holds `$state` and an `$effect`): create it inside a
 * component's init.
 */
import { untrack } from 'svelte';
import { renameAttachment } from '#lib/attachments/actions.ts';
import { withFileEnding } from '#lib/attachments/fileEnding.ts';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { toastStore } from '#lib/stores/toast.svelte.ts';

export interface RenameFormDeps {
	mutationsEnabled: () => boolean;
	workspaceSlug: () => string;
	/** The file on screen, '' for none. */
	attachmentId: () => string;
	/** Its stored name; null while that is not known. */
	filename: () => string | null;
}

export interface SurfaceRenameForm {
	readonly pending: boolean;
	/** The name the form started from, null while it is closed. */
	readonly filename: string | null;
	/** A rename of the file on screen is running, whether or not its form is up. */
	readonly savingShown: boolean;
	readonly error: string | null;
	request(): void;
	/** Send `typed`, the field's text without the fixed ending. */
	save(typed: string): Promise<void>;
	close(): void;
}

interface Session {
	workspaceSlug: string;
	attachmentId: string;
	filename: string;
	/** The person who opened the form is still the one signed in. */
	isSameIdentity: () => boolean;
}

/** `deps` must read live reactive values on every call. */
export function createRenameForm(deps: RenameFormDeps): SurfaceRenameForm {
	let session = $state.raw<Session | null>(null);
	let error = $state<string | null>(null);
	let saving = $state.raw<ReadonlySet<string>>(new Set());

	function close() {
		session = null;
		error = null;
	}

	$effect(() => {
		if (!deps.mutationsEnabled()) untrack(close);
	});

	function request() {
		const attachmentId = deps.attachmentId();
		const filename = deps.filename();
		if (!deps.mutationsEnabled() || !attachmentId || !filename || saving.has(attachmentId)) return;
		error = null;
		session = {
			workspaceSlug: deps.workspaceSlug(),
			attachmentId,
			filename,
			isSameIdentity: authStore.identityFence(),
		};
	}

	async function save(typed: string) {
		const own = session;
		if (!own || saving.has(own.attachmentId)) return;
		if (!own.isSameIdentity() || !deps.mutationsEnabled()) return close();
		const filename = withFileEnding(typed, own.filename);
		// The server trims what it is sent.
		if (filename.trim() === own.filename.trim()) return close();

		error = null;
		saving = new Set([...saving, own.attachmentId]);
		const result = await renameAttachment(own.workspaceSlug, own.attachmentId, filename);
		saving = new Set([...saving].filter((id) => id !== own.attachmentId));

		const stillUp = session === own;
		if (!own.isSameIdentity()) {
			if (stillUp) close();
			return;
		}
		if (result.status === 'failed') {
			if (stillUp) error = result.message;
			else toastStore.show(result.message, 'error');
			return;
		}
		if (stillUp) close();
		if (result.status === 'renamed') toastStore.show('File renamed', 'success');
	}

	return {
		get pending() {
			return session !== null;
		},
		get filename() {
			return session?.filename ?? null;
		},
		get savingShown() {
			return saving.has(deps.attachmentId());
		},
		get error() {
			return error;
		},
		request,
		save,
		close,
	};
}
