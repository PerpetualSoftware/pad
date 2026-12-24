import { beforeEach, describe, expect, it, vi } from 'vitest';
const mocks = vi.hoisted(() => ({ restore: vi.fn(), announce: vi.fn(), toast: vi.fn() }));
vi.mock('#lib/api/client.ts', async (original) => {
	const actual = await original<typeof import('#lib/api/client.ts')>();
	return { ...actual, api: { attachments: { restore: mocks.restore } } };
});
vi.mock('#lib/attachments/events.ts', () => ({ announceAttachmentRestored: mocks.announce }));
vi.mock('#lib/stores/toast.svelte.ts', () => ({ toastStore: { show: mocks.toast } }));
import { PadApiError } from '#lib/api/client.ts';
import { restoreAttachmentInPlace } from './undo';

describe('restoreAttachmentInPlace', () => {
	let same = true;
	const opts = { workspaceSlug: 'ws', attachmentId: 'a', filename: 'file.pdf', isSameIdentity: () => same };
	beforeEach(() => { vi.clearAllMocks(); same = true; });
	it('fences before sending', async () => {
		same = false;
		expect(await restoreAttachmentInPlace(opts)).toBe('fenced');
		expect(mocks.restore).not.toHaveBeenCalled();
	});
	it('fences after identity changes during restore', async () => {
		mocks.restore.mockImplementationOnce(async () => { same = false; return { item_id: 'item' }; });
		expect(await restoreAttachmentInPlace(opts)).toBe('fenced');
		expect(mocks.announce).not.toHaveBeenCalled();
		expect(mocks.toast).not.toHaveBeenCalled();
	});
	it('returns failed and explains an expired restore (410)', async () => {
		mocks.restore.mockRejectedValueOnce(new PadApiError({ code: 'attachment_expired', message: 'expired' }));
		expect(await restoreAttachmentInPlace(opts)).toBe('failed');
		expect(mocks.toast).toHaveBeenCalledWith(expect.stringContaining('the time to restore it has passed'), 'error');
	});
	it('returns restored and announces the parent item', async () => {
		mocks.restore.mockResolvedValueOnce({ item_id: 'item' });
		expect(await restoreAttachmentInPlace(opts)).toBe('restored');
		expect(mocks.announce).toHaveBeenCalledWith('ws', 'a', 'item');
		expect(mocks.toast).toHaveBeenCalledWith(expect.stringContaining('Restored'), 'success');
	});
});
