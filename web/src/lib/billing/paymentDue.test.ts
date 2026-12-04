import { describe, it, expect } from 'vitest';
import { safeInvoiceUrl } from './paymentDue';

describe('safeInvoiceUrl', () => {
	it('returns an HTTPS URL unchanged', () => {
		const url = 'https://invoice.stripe.com/i/test';
		expect(safeInvoiceUrl(url)).toBe(url);
	});

	it.each([undefined, '', 'not a url', 'http://invoice.stripe.com/i/x', 'javascript:alert(1)'])(
		'rejects %s',
		(raw) => {
			expect(safeInvoiceUrl(raw)).toBeNull();
		}
	);
});
