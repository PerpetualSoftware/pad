export function safeInvoiceUrl(raw: string | undefined): string | null {
	if (raw === undefined) return null;
	try {
		return new URL(raw).protocol === 'https:' ? raw : null;
	} catch {
		return null;
	}
}
