/**
 * Attachment actions — defined once, rendered by whoever needs them
 * (PLAN-2392 DR-5).
 *
 * "The panel and the viewer share one action list" is a promise with no source
 * of truth unless the list IS the source of truth. So the actions live here as
 * descriptors: a surface renders them, none of them owns the set, and adding an
 * action means adding one descriptor here.
 *
 * TWO CONSUMERS render this list now (phase 3c-i shipped): the options panel
 * draws it as a menu/sheet, and the image viewer's `Lightbox` toolbar draws it
 * as an inline toolbar over the stage — anchor vs button per the `element`
 * discriminant, the delete descriptor's confirm gate wired to each surface's own
 * drill-down. So "rendered twice" is now the literal present, which is the whole
 * point of the descriptor list: one source of truth, two renderers.
 *
 * TWO DESCRIPTOR SHAPES, not one, because the ELEMENT is part of the contract
 * (DR-5):
 *
 *  - `element: 'anchor'` — Download must remain a real `<a download>`: the
 *    server sends `Content-Disposition: inline` for most accepted types
 *    (`handlers_attachments.go:742`), so a plain navigation would *view* the
 *    file rather than save it (DR-16). Open needs anchor semantics too — new
 *    tab, middle-click, "copy link address". An anchor descriptor supplies
 *    `href(ctx)` and optionally `download(ctx)` / `target` / `rel`; the
 *    browser performs the action, so there is deliberately no `run()` to call.
 *    (Renderers that called both would fire the action twice.)
 *  - `element: 'button'` — Copy link and Delete do work in JS, so they carry
 *    `run(ctx)` and no `href`.
 *
 * The union is discriminated on `element`, so a renderer that switches on it
 * gets `href` or `run` narrowed for free and cannot reach for the wrong one.
 *
 * "Can the browser preview this?" is answered by importing `canBrowserPreview`
 * from the display helpers, NOT by taking a predicate from the caller. DR-16
 * puts every "what can this MIME do" question in one module precisely so a
 * single call site cannot be given a looser answer — an injected predicate
 * that admitted `image/svg+xml` would reopen the hole the exact-allowlist
 * decision exists to close. (It was injected while this module and the
 * predicate were built in parallel; collapsed at integration.)
 *
 * Undo: a confirmed delete (not a 404, which is someone else's) offers the
 * shared Undo toast (`offerAttachmentUndo`), as the strip and Settings →
 * Storage do, fenced on the user identity the DELETE was sent under.
 */

import { api } from '#lib/api/client.ts';
import { announceAttachmentDeleted, announceAttachmentRenamed } from '#lib/attachments/events.ts';
import { offerAttachmentUndo } from '#lib/attachments/undo.ts';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { canBrowserPreview } from '#lib/attachments/display.ts';
import { copyToClipboard } from '#lib/utils/clipboard.ts';
import type { BodyInsertPort } from './bodyInsert';
import type { ActionIconId } from '#lib/attachments/icons/index.ts';

export type AttachmentActionId =
	| 'open'
	| 'download'
	| 'copy-link'
	| 'insert-into-body'
	| 'alt-text'
	| 'rename'
	| 'delete';

/**
 * The attachment an action acts on. Deliberately the three fields every
 * surface already has (strip tile, panel, viewer) rather than a full
 * `Attachment` row — the viewer's image shape is not the list row's.
 */
export interface AttachmentActionSubject {
	id: string;
	filename: string;
	/**
	 * NULLABLE (TASK-2474). The panel builds this from a HEAD probe that always
	 * completes before it shows a row, but the viewer's toolbar builds it from
	 * the open-viewer channel, whose `mime_type` is null until an inline image's
	 * probe resolves. Every `applies()` below handles null CONSERVATIVELY: Open
	 * needs a positively-previewable MIME (null → not offered, via
	 * `canBrowserPreview`), while Download / Copy-link / Delete never consult it.
	 */
	mime_type: string | null;
}

export interface AttachmentActionContext {
	workspaceSlug: string;
	attachment: AttachmentActionSubject;
	/**
	 * Whether the caller may mutate — a read-only share view, a viewer role,
	 * or a pane whose mutation gate is closed. Delete is disabled without it.
	 */
	mutationsEnabled: boolean;
	bodyInsert?: BodyInsertPort;
	onInserted?: (id: string) => void;
	/**
	 * Whether `attachment.filename` is the stored name rather than a label the
	 * surface was opened with. Rename waits for it: the form starts from the name
	 * and fixes its ending.
	 */
	nameKnown?: boolean;
	/**
	 * Opens the surface's alt text form; false when the image is no longer in the text.
	 * Present only for an image embedded in a body that may be edited.
	 */
	beginAltText?: () => boolean;
	/** Opens the surface's rename form. A surface without one offers no Rename. */
	beginRename?: () => void;
	/**
	 * Origin for the absolute copy-link URL. Defaults to `location.origin`;
	 * present so the URL builder is testable outside a DOM.
	 */
	origin?: string;
	/**
	 * Confirmation gate for Delete. The surface owns the modality, so a
	 * descriptor never invents one — but when supplied, returning false aborts
	 * before any request is sent. Every surface now resolves this through the
	 * shared `AttachmentDeleteConfirm` drill-down (DR-18); the native
	 * `window.confirm` the strip used to raise is gone.
	 */
	confirmDelete?: (attachment: AttachmentActionSubject) => boolean | Promise<boolean>;
	/** Called after the server confirms the row is gone (204 or 404). */
	onDeleted?: (attachmentId: string) => void;
	/** Called with the copied URL after a successful clipboard write. */
	onCopied?: (url: string) => void;
	/** Clipboard override — the LAN/HTTP-safe `copyToClipboard` by default. */
	copyText?: (text: string) => Promise<boolean>;
}

interface BaseAttachmentAction {
	id: AttachmentActionId;
	/** Row/button label. Visible text, so it carries the honest semantics. */
	label: string;
	/**
	 * Leading icon — an ACTION-icon id from the shared registry (TASK-2472),
	 * rendered via `AttachmentIcon` through `MenuItem`'s `iconSnippet`. Typed to
	 * the union so a renderer cannot pass a glyph string or an unknown id.
	 */
	icon: ActionIconId;
	/** Longer explanation for a tooltip / sublabel. */
	description?: string;
	/**
	 * Whether the action EXISTS for this attachment. Open is omitted entirely
	 * for types a browser cannot preview — never shown disabled, because a
	 * greyed "Open" implies a preview Pad could give and won't (DR-5).
	 */
	applies(ctx: AttachmentActionContext): boolean;
	/** Whether the action is currently actionable. */
	enabled(ctx: AttachmentActionContext): boolean;
}

export interface AnchorAttachmentAction extends BaseAttachmentAction {
	element: 'anchor';
	href(ctx: AttachmentActionContext): string;
	/** `download` attribute value — the filename, or undefined for none. */
	download?(ctx: AttachmentActionContext): string | undefined;
	target?: string;
	rel?: string;
}

export interface ButtonAttachmentAction extends BaseAttachmentAction {
	element: 'button';
	/** Destructive styling (red row). */
	danger?: boolean;
	run(ctx: AttachmentActionContext): Promise<void>;
}

export type AttachmentAction = AnchorAttachmentAction | ButtonAttachmentAction;

/**
 * The absolute, same-origin URL for an attachment (DR-5a).
 *
 * `api.attachments.downloadUrl` returns a RELATIVE `/api/v1/...` path
 * (`api/client.ts:2128`), so copying it verbatim yields something that does
 * not work anywhere it gets pasted. It is still not a share link: the endpoint
 * requires the recipient's own authenticated workspace access, and a recipient
 * without it gets the normal auth redirect.
 */
export function attachmentLinkUrl(ctx: AttachmentActionContext): string {
	const path = api.attachments.downloadUrl(ctx.workspaceSlug, ctx.attachment.id);
	const origin = ctx.origin ?? (typeof location !== 'undefined' ? location.origin : '');
	return `${origin}${path}`;
}

/** Both anchors need a workspace and an id before they can point anywhere. */
function addressable(ctx: AttachmentActionContext): boolean {
	return Boolean(ctx.workspaceSlug && ctx.attachment?.id);
}

function errorCode(err: unknown): string | null {
	if (err && typeof err === 'object' && 'code' in err) {
		const code = (err as { code?: unknown }).code;
		return typeof code === 'string' ? code : null;
	}
	return null;
}

export const ALT_TEXT_IMAGE_GONE = 'This image is no longer in the text.';

export const ATTACHMENT_ACTIONS: readonly AttachmentAction[] = [
	{
		id: 'open',
		label: 'Open in new tab',
		icon: 'action-open',
		description: 'Hands the file to the browser to preview.',
		element: 'anchor',
		// Only for what a browser previews natively. Never a Pad-rendered
		// preview, and never offered for a .zip or an office document —
		// those get Download only.
		applies: (ctx) => canBrowserPreview(ctx.attachment.mime_type),
		enabled: addressable,
		href: (ctx) => api.attachments.downloadUrl(ctx.workspaceSlug, ctx.attachment.id),
		target: '_blank',
		rel: 'noopener noreferrer',
	} satisfies AnchorAttachmentAction,
	{
		id: 'download',
		label: 'Download',
		icon: 'action-download',
		element: 'anchor',
		applies: () => true,
		enabled: addressable,
		href: (ctx) => api.attachments.downloadUrl(ctx.workspaceSlug, ctx.attachment.id),
		// A REAL download attribute, not decoration: without it the inline
		// disposition the server sends for most types would open the file
		// instead of saving it (DR-16).
		//
		// ALWAYS present, empty string included. A nameless row returned
		// undefined here, which drops the attribute entirely and turns Download
		// back into a navigation — the exact regression this action exists to
		// prevent, reachable whenever a chip's metadata is partial. `download=""`
		// still forces the save; the browser just picks the name.
		download: (ctx) => ctx.attachment.filename || '',
	} satisfies AnchorAttachmentAction,
	{
		id: 'copy-link',
		// Honest by name (DR-5a): this is a link for people who already have
		// access to this workspace, not a public share link. Pad has no
		// attachment share token.
		label: 'Copy workspace link',
		icon: 'action-copy-link',
		description: 'Opens only for people with access to this workspace.',
		element: 'button',
		applies: () => true,
		enabled: addressable,
		async run(ctx) {
			const url = attachmentLinkUrl(ctx);
			const copy = ctx.copyText ?? copyToClipboard;
			const ok = await copy(url);
			if (!ok) throw new Error('Could not copy the link to the clipboard');
			ctx.onCopied?.(url);
		},
	} satisfies ButtonAttachmentAction,
	{
		id: 'insert-into-body',
		label: 'Insert into body',
		icon: 'action-insert',
		element: 'button',
		applies: (ctx) => ctx.mutationsEnabled && ctx.bodyInsert?.candidate(ctx.attachment.id).ok === true,
		enabled: (ctx) => ctx.mutationsEnabled && !!ctx.bodyInsert && addressable(ctx),
		async run(ctx) {
			const id = ctx.attachment.id;
			const result = ctx.bodyInsert?.insert(id, { kind: 'cursor' });
			if (result === 'referenced') throw new Error('Already in the body');
			if (result !== 'inserted') throw new Error("Couldn't insert into the body");
			ctx.onInserted?.(id);
		},
	} satisfies ButtonAttachmentAction,
	{
		id: 'alt-text',
		label: 'Alt text',
		icon: 'action-alt-text',
		description: 'Describe this image for people who cannot see it.',
		element: 'button',
		applies: (ctx) => !!ctx.beginAltText,
		enabled: (ctx) => !!ctx.beginAltText,
		async run(ctx) {
			if (ctx.beginAltText?.() === false) throw new Error(ALT_TEXT_IMAGE_GONE);
		},
	} satisfies ButtonAttachmentAction,
	{
		id: 'rename',
		label: 'Rename',
		icon: 'action-rename',
		element: 'button',
		// Absent without permission, for the reason Delete is.
		applies: (ctx) => ctx.mutationsEnabled && !!ctx.beginRename,
		enabled: (ctx) => ctx.mutationsEnabled && !!ctx.nameKnown && addressable(ctx),
		// The form stays up while the request runs and after a failure, so the
		// request is the form's to send (`renameAttachment`), not this one's.
		async run(ctx) {
			if (this.enabled(ctx)) ctx.beginRename?.();
		},
	} satisfies ButtonAttachmentAction,
	{
		id: 'delete',
		label: 'Delete',
		icon: 'action-delete',
		element: 'button',
		danger: true,
		// ABSENT, not disabled, where the caller cannot mutate — a peeked pane,
		// a read-only viewer. The strip hides its delete control outright in
		// exactly the same state, and two views of one object showing different
		// affordances for one permission is the divergence this plan kept
		// tripping over. `enabled` stays as the second gate: a renderer that
		// ignores `applies` still cannot activate it, and `run` re-checks again.
		applies: (ctx) => ctx.mutationsEnabled,
		enabled: (ctx) => ctx.mutationsEnabled && addressable(ctx),
		async run(ctx) {
			// Belt and braces: a renderer that draws a disabled row can still
			// be asked to run it by a stray keyboard activation.
			if (!ctx.mutationsEnabled || !addressable(ctx)) return;

			// Snapshot identity BEFORE the confirmation, not after. `ctx` may be
			// a live object owned by a surface that survives an item switch (the
			// no-{#key} pane is built around exactly that), and `confirmDelete`
			// is allowed to be async — an in-app confirmation is a whole UI
			// interaction, so the user has all the time in the world to switch
			// items or lose their mutation rights while it is up. Reading
			// `ctx.attachment.id` after the await could name a DIFFERENT
			// attachment than the one the user was shown.
			const ws = ctx.workspaceSlug;
			const id = ctx.attachment.id;
			const subject = { ...ctx.attachment };
			// The USER too: a sign-out and a different sign-in while the
			// confirmation is up moves neither the workspace nor the id, and the
			// DELETE would go out on the new user's cookie for a deletion the
			// previous user asked for.
			const isSameIdentity = authStore.identityFence();

			if (ctx.confirmDelete && !(await ctx.confirmDelete(subject))) return;
			if (!isSameIdentity()) return;

			// Re-check the gate on the way out of the confirmation: permission
			// can be revoked while it is open (a pane being peeked closes the
			// mutation gate), and identity must still agree with what was
			// confirmed.
			if (!ctx.mutationsEnabled) return;
			if (ctx.workspaceSlug !== ws || ctx.attachment.id !== id) return;
			try {
				await api.attachments.delete(ws, id);
			} catch (err) {
				// A 404 is just as authoritative as a 204 about the row being
				// gone (another tab, another user), so it gets the same
				// reconciliation rather than being surfaced as a failure —
				// exactly what the strip's tile delete does today.
				if (errorCode(err) === 'not_found') {
					announceAttachmentDeleted(ws, id);
					ctx.onDeleted?.(id);
					return;
				}
				throw err;
			}
			// Tell the live views and drop the cached HEAD metadata. An <img>
			// that already painted never re-requests, so without this the body
			// keeps showing an image the server no longer has.
			announceAttachmentDeleted(ws, id);
			ctx.onDeleted?.(id);
			if (isSameIdentity()) {
				offerAttachmentUndo({
					workspaceSlug: ws,
					attachmentId: id,
					filename: subject.filename,
					isSameIdentity,
				});
			}
		},
	} satisfies ButtonAttachmentAction,
];

/**
 * The actions that exist for this attachment, in render order. Actions that
 * don't apply are absent, not disabled; actions that apply but aren't
 * currently actionable come back with `enabled(ctx) === false` so the renderer
 * can grey them.
 */
export function attachmentActionsFor(ctx: AttachmentActionContext): AttachmentAction[] {
	return ATTACHMENT_ACTIONS.filter((action) => action.applies(ctx));
}

export type AttachmentRenameResult =
	| { status: 'renamed'; filename: string }
	/** The row no longer exists; the deletion has been announced. */
	| { status: 'gone' }
	/** `message` is for the person. */
	| { status: 'failed'; message: string };

/**
 * Rename an attachment and tell the live views. The name announced and returned
 * is the server's, never the one sent.
 */
export async function renameAttachment(
	workspaceSlug: string,
	attachmentId: string,
	filename: string
): Promise<AttachmentRenameResult> {
	let stored: string;
	try {
		stored = (await api.attachments.rename(workspaceSlug, attachmentId, filename)).filename;
	} catch (err) {
		switch (errorCode(err)) {
			case 'not_found':
				// As authoritative as it is for Delete.
				announceAttachmentDeleted(workspaceSlug, attachmentId);
				return { status: 'gone' };
			case 'invalid_filename':
				return { status: 'failed', message: (err as Error).message };
			case 'forbidden':
				return { status: 'failed', message: "You don't have permission to rename this file." };
			default:
				return { status: 'failed', message: "Couldn't rename the file. Try again." };
		}
	}
	announceAttachmentRenamed({ workspaceSlug, attachmentId, filename: stored });
	return { status: 'renamed', filename: stored };
}
