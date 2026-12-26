/**
 * The attachment surface's alt text form, as state: whether it is up, the text it
 * expects to replace and the message to show. `AttachmentAltForm.svelte` renders it;
 * the port from the image in the body does the reading and writing.
 *
 * A rune module (it holds `$state` and an `$effect`): create it inside a
 * component's init.
 */
import { untrack } from 'svelte';
import { ALT_TEXT_IMAGE_GONE } from '#lib/attachments/actions.ts';
import type { AltTextPort } from '#lib/attachments/events.ts';
import { cleanAlt } from '#lib/markdown/attachmentLabel.ts';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { toastStore } from '#lib/stores/toast.svelte.ts';

export interface AltTextFormDeps {
	port: () => AltTextPort | undefined;
	/** Whether the body may be edited now: the rule the port itself asks. */
	bodyEditable: () => boolean;
	onsaved: (alt: string) => void;
	/** The form went away, for whatever reason. */
	onclosed: () => void;
}

export interface SurfaceAltTextForm {
	readonly pending: boolean;
	/** The text the form started from, null while it is closed. */
	readonly start: string | null;
	readonly message: string | null;
	/** False when the image is no longer in the text. */
	request(): boolean;
	save(typed: string): void;
	close(): void;
}

interface Session {
	port: AltTextPort;
	start: string;
	/** The live text the person has seen, which a save may replace. */
	expected: string;
	/** The person who opened the form is still the one signed in. */
	isSameIdentity: () => boolean;
}

/** `deps` must read live reactive values on every call. */
export function createAltTextForm(deps: AltTextFormDeps): SurfaceAltTextForm {
	let session = $state.raw<Session | null>(null);
	let message = $state<string | null>(null);

	function close() {
		if (!session) return;
		session = null;
		message = null;
		deps.onclosed();
	}

	$effect(() => {
		if (!deps.bodyEditable()) untrack(close);
	});

	function request(): boolean {
		const port = deps.port();
		if (!port || !deps.bodyEditable()) return true;
		const live = port.read();
		if (live === null) return false;
		message = null;
		session = { port, start: live, expected: live, isSameIdentity: authStore.identityFence() };
		return true;
	}

	function save(typed: string) {
		const own = session;
		if (!own) return;
		if (!own.isSameIdentity() || !deps.bodyEditable()) return close();
		const next = cleanAlt(typed);
		// The text as it stands closes too, though it may be one `cleanAlt` would change.
		if (typed === own.expected || next === own.expected) return close();

		const result = own.port.write(next, own.expected);
		if (result === 'frozen') return close();
		if (result === 'saved') {
			deps.onsaved(next);
			close();
			toastStore.show('Alt text saved', 'success');
			return;
		}
		const live = result === 'changed' ? own.port.read() : null;
		if (live === null) {
			message = ALT_TEXT_IMAGE_GONE;
			return;
		}
		session = { ...own, expected: live };
		message = `The alt text is now ${live ? `“${live}”` : 'empty'}. Save again to replace it.`;
	}

	return {
		get pending() {
			return session !== null;
		},
		get start() {
			return session?.start ?? null;
		},
		get message() {
			return message;
		},
		request,
		save,
		close,
	};
}
