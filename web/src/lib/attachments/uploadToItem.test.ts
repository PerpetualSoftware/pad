import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/client.ts';
import { PLAN_LIMIT_PROMPTED, promptOnPlanLimit } from '#lib/billing/planLimitToast.ts';
import { uploadFailedMessage } from '#lib/components/editor/attachment-upload.ts';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { toastStore } from '#lib/stores/toast.svelte.ts';
import type { AttachmentUploadResult } from '#lib/types/index.ts';
import { registerAttachmentUploadListener, toUploadedAttachment } from './events';
import { uploadFilesToItem } from './uploadToItem';

vi.mock('#lib/api/client.ts', () => ({ api: { attachments: { upload: vi.fn() } } }));
vi.mock('#lib/stores/auth.svelte.ts', () => ({ authStore: { identityFence: vi.fn() } }));
vi.mock('#lib/stores/toast.svelte.ts', () => ({ toastStore: { show: vi.fn() } }));
vi.mock('#lib/billing/planLimitPrompt.svelte.ts', () => ({ planLimitPrompt: {} }));
vi.mock('#lib/billing/planLimitToast.ts', async (importOriginal) => ({
	...await importOriginal<typeof import('#lib/billing/planLimitToast.ts')>(),
	promptOnPlanLimit: vi.fn((err: unknown) => err),
}));

const file = new File(['hello'], 'notes.txt');
const result: AttachmentUploadResult = {
	id: 'attachment', filename: file.name, size: file.size, mime: 'text/plain',
	url: '/notes.txt', category: 'text', render_mode: 'chip',
};
const upload = vi.mocked(api.attachments.upload);
const notify = vi.fn();
let unsubscribe: () => void;
let identity: number;

beforeEach(() => {
	vi.clearAllMocks();
	upload.mockReset();
	identity = 1;
	vi.mocked(authStore.identityFence).mockImplementation(() => {
		const start = identity;
		return () => identity === start;
	});
	unsubscribe = registerAttachmentUploadListener(notify);
});

afterEach(() => unsubscribe());

describe('uploadFilesToItem', () => {
	it('announces the upload for the item selected at the start', async () => {
		let currentItem = 'first';
		const request = Promise.withResolvers<AttachmentUploadResult>();
		upload.mockReturnValueOnce(request.promise);
		const pending = uploadFilesToItem('ws', currentItem, [file]);
		expect(upload).toHaveBeenCalledWith('ws', file, 'first');
		currentItem = 'second';
		request.resolve(result);
		await pending;
		expect(notify).toHaveBeenCalledExactlyOnceWith('first', toUploadedAttachment(result));
	});

	it('discards a late success and leaves queued files alone after an identity change', async () => {
		upload.mockResolvedValueOnce(result);
		const pending = uploadFilesToItem('ws', 'item', [file, new File([], 'other.txt')]);
		identity++;
		await pending;
		expect(upload).toHaveBeenCalledTimes(1);
		expect(notify).not.toHaveBeenCalled();
		expect(toastStore.show).not.toHaveBeenCalled();
	});

	it('discards a late failure before prompting or toasting', async () => {
		upload.mockRejectedValueOnce(new Error('Storage full'));
		const pending = uploadFilesToItem('ws', 'item', [file]);
		expect(upload).toHaveBeenCalledOnce();
		identity++;
		await pending;
		expect(promptOnPlanLimit).not.toHaveBeenCalled();
		expect(toastStore.show).not.toHaveBeenCalled();
		expect(notify).not.toHaveBeenCalled();
	});

	it('shows the editor upload error for an ordinary failure', async () => {
		const error = new Error('Offline');
		upload.mockRejectedValueOnce(error);
		await uploadFilesToItem('ws', 'item', [file]);
		expect(promptOnPlanLimit).toHaveBeenCalledWith(error, expect.any(Function));
		expect(toastStore.show).toHaveBeenCalledExactlyOnceWith(uploadFailedMessage(file.name, error.message), 'error');
		expect(notify).not.toHaveBeenCalled();
	});

	it.each(['returned', 'thrown'])('skips the toast for a %s plan limit prompt', async (mode) => {
		upload.mockRejectedValueOnce(new Error('Storage full'));
		vi.mocked(promptOnPlanLimit).mockImplementationOnce(() => {
			const prompted = new Error(PLAN_LIMIT_PROMPTED);
			if (mode === 'thrown') throw prompted;
			return prompted;
		});
		await uploadFilesToItem('ws', 'item', [file]);
		expect(promptOnPlanLimit).toHaveBeenCalledOnce();
		expect(toastStore.show).not.toHaveBeenCalled();
		expect(notify).not.toHaveBeenCalled();
	});

	it('uploads and announces the second file after the first fails', async () => {
		const first = new File([], 'first.txt');
		upload.mockRejectedValueOnce(new Error('Empty')).mockResolvedValueOnce(result);
		await uploadFilesToItem('ws', 'item', [first, file]);
		expect(upload).toHaveBeenNthCalledWith(1, 'ws', first, 'item');
		expect(upload).toHaveBeenNthCalledWith(2, 'ws', file, 'item');
		expect(notify).toHaveBeenCalledExactlyOnceWith('item', toUploadedAttachment(result));
	});
});
