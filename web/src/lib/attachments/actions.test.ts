// Attachment action descriptors (PLAN-2392 DR-5 / DR-5a / DR-19, TASK-2422).
//
// The point of the descriptor list is that the panel and the viewer cannot
// drift, so the assertions here are about the CONTRACT each descriptor
// publishes — which element it renders as, whether it exists at all for a
// given MIME, and what its href / download / run actually do — rather than
// about either renderer.
import { describe, it, expect, vi, beforeEach } from 'vitest';

const deleteMock = vi.fn();
const renameMock = vi.fn();
const downloadUrlMock = vi.fn(
	(ws: string, id: string) => `/api/v1/workspaces/${ws}/attachments/${id}`
);

vi.mock('#lib/api/client.ts', () => ({
	api: {
		attachments: {
			delete: (...args: unknown[]) => deleteMock(...args),
			rename: (...args: unknown[]) => renameMock(...args),
			downloadUrl: (ws: string, id: string) => downloadUrlMock(ws, id),
		},
	},
}));

const announceMock = vi.fn();
const announceRenamedMock = vi.fn();
vi.mock('#lib/attachments/events.ts', () => ({
	announceAttachmentDeleted: (...args: unknown[]) => announceMock(...args),
	announceAttachmentRenamed: (...args: unknown[]) => announceRenamedMock(...args),
}));

const offerUndoMock = vi.fn();
vi.mock('#lib/attachments/undo.ts', () => ({
	offerAttachmentUndo: (...args: unknown[]) => offerUndoMock(...args),
}));

// Identity epoch double: `moveIdentity` is what a sign-out / sign-in does.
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
	};
});
vi.mock('#lib/stores/auth.svelte.ts', () => ({ authStore: auth }));

const copyToClipboardMock = vi.fn(async (_text: string) => true);
vi.mock('#lib/utils/clipboard.ts', () => ({
	copyToClipboard: (text: string) => copyToClipboardMock(text),
}));

import type { AttachmentAction, AttachmentActionContext } from './actions';

const { ATTACHMENT_ACTIONS, attachmentActionsFor, attachmentLinkUrl, renameAttachment } = await import('./actions');

type Ctx = AttachmentActionContext;

// The descriptors import the real `canBrowserPreview` (DR-16 keeps every
// "what can this MIME do" question in one module), so these cases assert
// against the shipping predicate rather than a stand-in.

function ctx(overrides: Partial<Ctx> = {}): Ctx {
	return {
		workspaceSlug: 'ws',
		attachment: { id: 'att-1', filename: 'report.pdf', mime_type: 'application/pdf' },
		mutationsEnabled: true,
		origin: 'https://pad.example',
		...overrides,
	};
}

function action(id: string): AttachmentAction {
	const found = ATTACHMENT_ACTIONS.find((a) => a.id === id);
	if (!found) throw new Error(`no descriptor for ${id}`);
	return found;
}

beforeEach(() => {
	deleteMock.mockReset();
	deleteMock.mockResolvedValue(undefined);
	announceMock.mockReset();
	announceRenamedMock.mockReset();
	renameMock.mockReset();
	offerUndoMock.mockReset();
	auth.reset();
	copyToClipboardMock.mockReset();
	copyToClipboardMock.mockResolvedValue(true);
	downloadUrlMock.mockClear();
});

describe('attachment action descriptors', () => {
	it('exposes the attachment actions, in render order', () => {
		expect(ATTACHMENT_ACTIONS.map((a) => a.id)).toEqual([
			'open',
			'download',
			'copy-link',
			'insert-into-body',
			'alt-text',
			'rename',
			'delete',
		]);
	});

	it('offers insertion only with permission and an eligible attachment', () => {
		const subject = { id: 'file', filename: 'file.pdf', mime_type: 'application/pdf' };
		const bodyInsert = { candidate: () => ({ ok: true as const, subject }), insert: vi.fn() };
		const canInsert = (values: Partial<Ctx>) =>
			attachmentActionsFor(ctx({ attachment: subject, ...values })).some(a => a.id === 'insert-into-body');
		expect(canInsert({})).toBe(false);
		expect(canInsert({ bodyInsert, mutationsEnabled: false })).toBe(false);
		expect(canInsert({ bodyInsert: { ...bodyInsert, candidate: () => ({ ok: false, reason: 'referenced' }) } })).toBe(false);
		expect(canInsert({ bodyInsert })).toBe(true);
	});

	it('inserts at the cursor before notifying the surface and reports a stale candidate', async () => {
		const insert = vi.fn()
			.mockReturnValueOnce('inserted')
			.mockReturnValueOnce('referenced')
			.mockReturnValueOnce('not-member');
		const onInserted = vi.fn();
		const c = ctx({ bodyInsert: { candidate: vi.fn(), insert }, onInserted });
		const button = action('insert-into-body');
		if (button.element !== 'button') throw new Error('Expected a button');
		await button.run(c);
		expect(insert).toHaveBeenCalledWith(c.attachment.id, { kind: 'cursor' });
		expect(onInserted).toHaveBeenCalledWith(c.attachment.id);
		expect(insert).toHaveBeenCalledBefore(onInserted);
		await expect(button.run(c)).rejects.toThrow('Already in the body');
		await expect(button.run(c)).rejects.toThrow("Couldn't insert into the body");
		expect(onInserted).toHaveBeenCalledOnce();
	});

	it('omits Open entirely for a type the browser cannot preview', () => {
		const zip = ctx({
			attachment: { id: 'att-2', filename: 'bundle.zip', mime_type: 'application/zip' },
		});
		expect(attachmentActionsFor(zip).map((a) => a.id)).toEqual([
			'download',
			'copy-link',
			'delete',
		]);
		// Not "present but disabled" — a greyed Open would imply a preview
		// Pad could give and won't.
		expect(action('open').applies(zip)).toBe(false);
	});

	it('does not offer Open for an SVG, even though it is labelled image/*', () => {
		// DR-16: the predicate is an exact allowlist, not an `image/` prefix,
		// and the descriptors reach it directly — a caller cannot hand them a
		// looser one. An SVG can carry active content, so it gets Download only.
		const svg = ctx({
			attachment: { id: 'att-3', filename: 'diagram.svg', mime_type: 'image/svg+xml' },
		});
		expect(attachmentActionsFor(svg).map((a) => a.id)).toEqual([
			'download',
			'copy-link',
			'delete',
		]);
	});

	it('offers Open for a PDF, as a new-tab anchor', () => {
		const pdf = ctx();
		expect(attachmentActionsFor(pdf).map((a) => a.id)).toEqual([
			'open',
			'download',
			'copy-link',
			'delete',
		]);
		const open = action('open');
		expect(open.element).toBe('anchor');
		if (open.element !== 'anchor') throw new Error('unreachable');
		expect(open.href(pdf)).toBe('/api/v1/workspaces/ws/attachments/att-1');
		expect(open.target).toBe('_blank');
		expect(open.rel).toBe('noopener noreferrer');
		// An anchor performs its own navigation; a `run` here would double-fire.
		expect('run' in open).toBe(false);
	});

	it('renders Download as an anchor carrying a real download filename (DR-16)', () => {
		const c = ctx();
		const download = action('download');
		expect(download.element).toBe('anchor');
		if (download.element !== 'anchor') throw new Error('unreachable');
		expect(download.applies(c)).toBe(true);
		expect(download.href(c)).toBe('/api/v1/workspaces/ws/attachments/att-1');
		expect(download.download?.(c)).toBe('report.pdf');
	});

	it('keeps the download attribute even when the row has no filename', () => {
		// Returning undefined here DROPS the attribute, which turns Download
		// back into a navigation — and the server sends an inline disposition
		// for most types, so the file would open instead of saving. Reachable
		// whenever a chip's metadata is still partial. `download=""` forces the
		// save and lets the browser name it.
		const nameless = ctx({
			attachment: { id: 'att-4', filename: '', mime_type: 'application/pdf' },
		});
		const download = action('download');
		if (download.element !== 'anchor') throw new Error('unreachable');
		expect(download.download?.(nameless)).toBe('');
		expect(download.download?.(nameless)).not.toBeUndefined();
	});

	it('copies an absolute same-origin URL and labels itself as workspace-scoped (DR-5a)', async () => {
		const c = ctx();
		const copy = action('copy-link');
		expect(copy.element).toBe('button');
		if (copy.element !== 'button') throw new Error('unreachable');

		const url = attachmentLinkUrl(c);
		expect(url).toBe('https://pad.example/api/v1/workspaces/ws/attachments/att-1');
		// Absolute, so it survives being pasted somewhere else.
		expect(new URL(url).origin).toBe('https://pad.example');

		await copy.run(c);
		expect(copyToClipboardMock).toHaveBeenCalledWith(url);

		// The user-visible text says what the link actually is — not a share link.
		expect(`${copy.label} ${copy.description ?? ''}`.toLowerCase()).toContain('workspace');
	});

	it('falls back to location.origin when the context does not supply one', () => {
		const original = (globalThis as { location?: unknown }).location;
		Object.defineProperty(globalThis, 'location', {
			value: { origin: 'https://runtime.example' },
			configurable: true,
			writable: true,
		});
		try {
			const c = ctx();
			delete (c as { origin?: string }).origin;
			expect(attachmentLinkUrl(c)).toBe(
				'https://runtime.example/api/v1/workspaces/ws/attachments/att-1'
			);
		} finally {
			if (original === undefined) delete (globalThis as { location?: unknown }).location;
			else
				Object.defineProperty(globalThis, 'location', {
					value: original,
					configurable: true,
					writable: true,
				});
		}
	});

	it('surfaces a clipboard failure rather than reporting a copy that did not happen', async () => {
		copyToClipboardMock.mockResolvedValue(false);
		const onCopied = vi.fn();
		const copy = action('copy-link');
		if (copy.element !== 'button') throw new Error('unreachable');
		await expect(copy.run(ctx({ onCopied }))).rejects.toThrow(/clipboard/i);
		expect(onCopied).not.toHaveBeenCalled();
	});

	it('omits Delete when mutations are off, and refuses to run anyway', async () => {
		const readOnly = ctx({ mutationsEnabled: false });
		const del = action('delete');
		if (del.element !== 'button') throw new Error('unreachable');

		// ABSENT, not disabled: the strip hides its delete control outright in
		// the same state, and one object must not offer different affordances
		// for one permission depending on which surface you meet it through.
		expect(del.applies(readOnly)).toBe(false);
		expect(attachmentActionsFor(readOnly).map((a) => a.id)).not.toContain('delete');
		// `enabled` remains the second gate, and `run` re-checks a third time.
		expect(del.enabled(readOnly)).toBe(false);
		expect(del.enabled(ctx())).toBe(true);
		expect(del.danger).toBe(true);

		await del.run(readOnly);
		expect(deleteMock).not.toHaveBeenCalled();
		expect(announceMock).not.toHaveBeenCalled();
	});

	it('deletes exactly like the tile does: api.delete then announceAttachmentDeleted', async () => {
		const onDeleted = vi.fn();
		const del = action('delete');
		if (del.element !== 'button') throw new Error('unreachable');

		await del.run(ctx({ onDeleted }));

		expect(deleteMock).toHaveBeenCalledWith('ws', 'att-1');
		expect(announceMock).toHaveBeenCalledWith('ws', 'att-1');
		expect(onDeleted).toHaveBeenCalledWith('att-1');
		// No state_generation / undo token in this plan (DR-19).
		expect(announceMock.mock.calls[0]).toHaveLength(2);
	});

	it('aborts the delete before any request when the host confirmation says no', async () => {
		const del = action('delete');
		if (del.element !== 'button') throw new Error('unreachable');
		await del.run(ctx({ confirmDelete: () => false }));
		expect(deleteMock).not.toHaveBeenCalled();
		expect(announceMock).not.toHaveBeenCalled();
	});

	it('still deletes when an async confirmation says yes and nothing moved', async () => {
		// The guard rails above only prove the descriptor ABANDONS a delete in
		// the bad cases. Without this, a regression that dropped every
		// async-confirmed delete — which is what the in-app confirm will
		// use — would pass the whole suite.
		const del = action('delete');
		if (del.element !== 'button') throw new Error('unreachable');
		const order: string[] = [];
		deleteMock.mockImplementation(async () => {
			order.push('delete');
		});
		announceMock.mockImplementation(() => {
			order.push('announce');
		});

		await del.run(ctx({ confirmDelete: async () => true }));

		expect(deleteMock).toHaveBeenCalledWith('ws', 'att-1');
		// The broadcast must follow the server's confirmation, never precede
		// it — subscribers latch it as authoritative.
		expect(order).toEqual(['delete', 'announce']);
	});

	it('deletes the attachment the user confirmed, not whatever the context holds later', async () => {
		// An in-app confirmation is a whole UI interaction, so the surface can
		// switch items underneath it — the pane this renders in is built around
		// a no-{#key} A→B switch. The descriptor must act on what was confirmed.
		const live: Ctx = ctx();
		const del = action('delete');
		if (del.element !== 'button') throw new Error('unreachable');

		await del.run({
			...live,
			confirmDelete: async () => {
				live.attachment = { id: 'att-OTHER', filename: 'other.pdf', mime_type: 'application/pdf' };
				return true;
			},
			get attachment() {
				return live.attachment;
			},
		} as Ctx);

		// Identity moved while the confirmation was open, so the delete is
		// abandoned rather than aimed at the newly-shown attachment.
		expect(deleteMock).not.toHaveBeenCalled();
		expect(announceMock).not.toHaveBeenCalled();
	});

	it('abandons the delete if mutation rights are lost while the confirmation is open', async () => {
		const live: Ctx = ctx();
		const del = action('delete');
		if (del.element !== 'button') throw new Error('unreachable');

		await del.run({
			...live,
			confirmDelete: async () => {
				live.mutationsEnabled = false;
				return true;
			},
			get mutationsEnabled() {
				return live.mutationsEnabled;
			},
		} as Ctx);

		expect(deleteMock).not.toHaveBeenCalled();
	});

	it('treats a 404 as authoritative: broadcasts and does not throw', async () => {
		deleteMock.mockRejectedValue(Object.assign(new Error('gone'), { code: 'not_found' }));
		const onDeleted = vi.fn();
		const del = action('delete');
		if (del.element !== 'button') throw new Error('unreachable');

		await expect(del.run(ctx({ onDeleted }))).resolves.toBeUndefined();
		expect(announceMock).toHaveBeenCalledWith('ws', 'att-1');
		expect(onDeleted).toHaveBeenCalledWith('att-1');
	});

	it('propagates a real delete failure without announcing a deletion', async () => {
		deleteMock.mockRejectedValue(Object.assign(new Error('boom'), { code: 'internal' }));
		const del = action('delete');
		if (del.element !== 'button') throw new Error('unreachable');

		await expect(del.run(ctx())).rejects.toThrow('boom');
		expect(announceMock).not.toHaveBeenCalled();
	});

	it('offers Undo for the confirmed delete, after the announce, with the delete\'s identity fence', async () => {
		const order: string[] = [];
		announceMock.mockImplementation(() => order.push('announce'));
		offerUndoMock.mockImplementation(() => order.push('offer'));
		const del = action('delete');
		if (del.element !== 'button') throw new Error('unreachable');

		await del.run(ctx({ confirmDelete: async () => true }));

		expect(order).toEqual(['announce', 'offer']);
		const opts = offerUndoMock.mock.calls[0][0] as {
			workspaceSlug: string;
			attachmentId: string;
			filename: string;
			isSameIdentity: () => boolean;
		};
		expect(opts).toMatchObject({ workspaceSlug: 'ws', attachmentId: 'att-1', filename: 'report.pdf' });
		// The fence handed to the Undo is the one captured for this delete.
		expect(opts.isSameIdentity()).toBe(true);
		auth.moveIdentity();
		expect(opts.isSameIdentity()).toBe(false);
	});

	it('offers no Undo when the delete 404s or fails', async () => {
		const del = action('delete');
		if (del.element !== 'button') throw new Error('unreachable');
		deleteMock.mockRejectedValueOnce(Object.assign(new Error('gone'), { code: 'not_found' }));
		await del.run(ctx());
		deleteMock.mockRejectedValueOnce(Object.assign(new Error('boom'), { code: 'internal' }));
		await expect(del.run(ctx())).rejects.toThrow('boom');
		expect(offerUndoMock).not.toHaveBeenCalled();
	});

	it('sends no DELETE when the user identity changed while the confirmation was open', async () => {
		const del = action('delete');
		if (del.element !== 'button') throw new Error('unreachable');

		await del.run(
			ctx({
				confirmDelete: async () => {
					auth.moveIdentity();
					return true;
				},
			})
		);

		expect(deleteMock).not.toHaveBeenCalled();
		expect(announceMock).not.toHaveBeenCalled();
		expect(offerUndoMock).not.toHaveBeenCalled();
	});

	it('disables the addressable actions when the workspace or id is missing', () => {
		const unaddressable = ctx({
			workspaceSlug: '',
			bodyInsert: { candidate: vi.fn(), insert: vi.fn() },
		});
		for (const descriptor of ATTACHMENT_ACTIONS) {
			expect(descriptor.enabled(unaddressable)).toBe(false);
		}
	});
});

describe('alt text', () => {
	it('is offered only where the surface has the form, before Rename, and reports an image that is gone', async () => {
		expect(attachmentActionsFor(ctx({})).some((a) => a.id === 'alt-text')).toBe(false);
		const beginAltText = vi.fn().mockReturnValueOnce(true).mockReturnValueOnce(false);
		const c = ctx({ beginAltText, beginRename: vi.fn() });
		const ids = attachmentActionsFor(c).map((a) => a.id);
		expect(ids.indexOf('alt-text')).toBe(ids.indexOf('rename') - 1);
		const alt = action('alt-text');
		if (alt.element !== 'button') throw new Error('unreachable');
		await alt.run(c);
		await expect(alt.run(c)).rejects.toThrow('This image is no longer in the text.');
	});
});

describe('rename', () => {
	it('is offered only with permission and a surface that has the form, and waits for the real name', async () => {
		const beginRename = vi.fn();
		const offered = (values: Partial<Ctx>) => attachmentActionsFor(ctx(values)).some((a) => a.id === 'rename');
		expect(offered({ nameKnown: true })).toBe(false);
		expect(offered({ beginRename, nameKnown: true, mutationsEnabled: false })).toBe(false);
		expect(offered({ beginRename })).toBe(true);

		const rename = action('rename');
		if (rename.element !== 'button') throw new Error('unreachable');
		expect(rename.enabled(ctx({ beginRename }))).toBe(false);
		await rename.run(ctx({ beginRename }));
		expect(beginRename).not.toHaveBeenCalled();
		expect(rename.enabled(ctx({ beginRename, nameKnown: true }))).toBe(true);
		await rename.run(ctx({ beginRename, nameKnown: true }));
		expect(beginRename).toHaveBeenCalledOnce();
	});

	it("announces and returns the server's name, not the one sent", async () => {
		renameMock.mockResolvedValue({ id: 'att-1', filename: '_nul.pdf' });
		expect(await renameAttachment('ws', 'att-1', 'nul.pdf')).toEqual({ status: 'renamed', filename: '_nul.pdf' });
		expect(renameMock).toHaveBeenCalledWith('ws', 'att-1', 'nul.pdf');
		expect(announceRenamedMock).toHaveBeenCalledExactlyOnceWith({
			workspaceSlug: 'ws',
			attachmentId: 'att-1',
			filename: '_nul.pdf'
		});
	});

	it('treats a 404 as a deletion', async () => {
		renameMock.mockRejectedValue(Object.assign(new Error('Attachment not found'), { code: 'not_found' }));
		expect(await renameAttachment('ws', 'att-1', 'a.pdf')).toEqual({ status: 'gone' });
		expect(announceMock).toHaveBeenCalledExactlyOnceWith('ws', 'att-1');
		expect(announceRenamedMock).not.toHaveBeenCalled();
	});

	it.each([
		['invalid_filename', 'Keep the file ending (.pdf).', 'Keep the file ending (.pdf).'],
		['forbidden', 'Insufficient permissions', "You don't have permission to rename this file."],
		['internal_error', 'boom', "Couldn't rename the file. Try again."],
		[undefined, 'Failed to fetch', "Couldn't rename the file. Try again."]
	])('words a %s failure', async (code, message, shown) => {
		renameMock.mockRejectedValue(Object.assign(new Error(message), { code }));
		expect(await renameAttachment('ws', 'att-1', 'a.pdf')).toEqual({ status: 'failed', message: shown });
		expect(announceMock).not.toHaveBeenCalled();
		expect(announceRenamedMock).not.toHaveBeenCalled();
	});
});
