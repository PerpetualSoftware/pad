/**
 * The label of an embedded image, `![label](pad-attachment:UUID)`, is literal text:
 * no markup, no entities, only backslash escapes. Every reader and writer of it goes
 * through here; `unescapeMarkdownText` in internal/server/render/attachments.go is the
 * Go twin of `unescapeAttachmentAlt`.
 */

/**
 * Escapes only what could end the label or swallow its end, so that common file names
 * are stored as they are. A pipe in a table cell is the table serializer's to escape.
 */
export function escapeAttachmentAlt(s: string): string {
	return s.replace(/[\r\n]+/g, ' ').replace(/[\\[\]<`]/g, '\\$&');
}

/** Drops a backslash before any ASCII punctuation, as CommonMark does. */
export function unescapeAttachmentAlt(s: string): string {
	return s.replace(/\\([!-/:-@[-`{-~])/g, '$1');
}

/**
 * Typed alt text as it is stored. Double brackets become single ones: the save
 * pipeline turns `\[\[x\]\]` back into a wiki link (`unescapeDocLinks`).
 */
export function cleanAlt(s: string): string {
	return s.replace(/\s+/g, ' ').trim().replace(/\[{2,}/g, '[').replace(/\]{2,}/g, ']');
}
