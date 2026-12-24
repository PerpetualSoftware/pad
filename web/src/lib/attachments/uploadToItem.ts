import { api } from '#lib/api/client.ts';
import { PLAN_LIMIT_PROMPTED, promptOnPlanLimit } from '#lib/billing/planLimitToast.ts';
import { uploadFailedMessage } from '#lib/components/editor/attachment-upload.ts';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { toastStore } from '#lib/stores/toast.svelte.ts';
import { notifyAttachmentUploaded, toUploadedAttachment } from './events';

/** Attach files to the original item without inserting anything into its body. */
export async function uploadFilesToItem(wsSlug: string, itemId: string, files: File[]) {
	for (const file of files) {
		const isSameIdentity = authStore.identityFence();
		let result;
		try {
			result = await api.attachments.upload(wsSlug, file, itemId);
		} catch (err) {
			// Queued files also belong to the identity that started the batch.
			if (!isSameIdentity()) return;
			let failure;
			try {
				failure = promptOnPlanLimit(err, isSameIdentity);
			} catch (promptError) {
				failure = promptError;
			}
			const message = failure instanceof Error ? failure.message : String(failure ?? 'Upload failed');
			if (message !== PLAN_LIMIT_PROMPTED) {
				toastStore.show(uploadFailedMessage(file.name, message), 'error');
			}
			continue;
		}
		if (!isSameIdentity()) return;
		notifyAttachmentUploaded(itemId, toUploadedAttachment(result));
	}
}
