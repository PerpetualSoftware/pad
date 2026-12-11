import { describe, it, expect } from 'vitest';
import { PORTAL_ERROR_FALLBACK, PORTAL_ERROR_MESSAGES, portalErrorMessage } from './portalError';

// BUG-3898: the codes pad-cloud's portal sends back, pinned in its stripe.go.
describe('portalErrorMessage', () => {
	it('knows exactly the six codes pad-cloud sends', () => {
		expect(Object.keys(PORTAL_ERROR_MESSAGES).sort()).toEqual(
			['no_billing_account', 'not_configured', 'origin', 'stripe_error', 'unauthenticated', 'unavailable'].sort()
		);
		for (const [code, msg] of Object.entries(PORTAL_ERROR_MESSAGES)) {
			expect(portalErrorMessage(code)).toBe(msg);
			expect(msg).not.toBe(PORTAL_ERROR_FALLBACK);
		}
	});

	it('says a failed session check is temporary, not that the session ended', () => {
		expect(portalErrorMessage('unavailable')).toBe(
			'We could not check your session just now. Please try again in a moment.'
		);
	});

	it('gives any other code the generic message, never its own text', () => {
		for (const code of ['', 'bogus', 'toString', '__proto__', '<script>alert(1)</script>']) {
			expect(portalErrorMessage(code)).toBe(PORTAL_ERROR_FALLBACK);
		}
	});
});
