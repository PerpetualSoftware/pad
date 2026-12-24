import { Extension } from '@tiptap/core';
import { Plugin } from '@tiptap/pm/state';
import {
	PAD_ATTACHMENT_DRAG_MIME,
	decodeAttachmentDrag,
	type BodyInsertPort
} from '#lib/attachments/bodyInsert.ts';
import type { AttachmentHostAddressReader } from '#lib/attachments/hostAddress.ts';
import { toastStore } from '#lib/stores/toast.svelte.ts';
import { isFileDrag } from '#lib/utils/commentAttachments.ts';

interface AttachmentInsertDropOptions {
	address: AttachmentHostAddressReader;
	port: () => BodyInsertPort | null;
}

function attachmentTransfer(event: DragEvent): DataTransfer | null {
	const data = event.dataTransfer;
	return data?.types.includes(PAD_ATTACHMENT_DRAG_MIME) && !isFileDrag(event) ? data : null;
}

export const AttachmentInsertDrop = Extension.create<AttachmentInsertDropOptions>({
	name: 'attachmentInsertDrop',

	addProseMirrorPlugins() {
		const { address, port } = this.options;
		return [new Plugin({
			props: {
				handleDOMEvents: {
					dragover(view, event) {
						const data = attachmentTransfer(event);
						if (!data || !view.editable) return false;
						event.preventDefault();
						data.dropEffect = 'copy';
						return true;
					},
					drop(view, event) {
						const data = attachmentTransfer(event);
						if (!data) return false;
						event.preventDefault();
						if (!view.editable) return true;

						const payload = decodeAttachmentDrag(data.getData(PAD_ATTACHMENT_DRAG_MIME));
						if (!payload) return true;
						const host = address();
						if (payload.workspaceSlug !== host.workspaceSlug ||
							payload.itemId !== host.itemId || payload.hostToken !== host.hostToken) return true;

						const hit = view.posAtCoords({ left: event.clientX, top: event.clientY });
						if (!hit) return true;
						// The receiving strip supplies the current filename and MIME type.
						const result = port()?.insert(payload.attachmentId, { kind: 'at', pos: hit.pos });
						if (result === 'inserted') view.focus();
						else if (result === 'referenced') toastStore.show('Already in the body', 'info');
						else if (result === 'not-member') toastStore.show('That attachment is no longer on this item', 'info');
						return true;
					}
				}
			}
		})];
	}
});
