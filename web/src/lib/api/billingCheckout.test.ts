import { describe, it, expect, vi, afterEach } from 'vitest';
import { api, BillingCheckoutError } from './client';

// The client sends the chosen interval and preserves the refusal code so
// the page can distinguish interval_unavailable from temporary failures.
afterEach(() => vi.unstubAllGlobals());

function stubFetch(status: number, body: unknown) {
	const fn = vi.fn(async () => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } }));
	vi.stubGlobal('fetch', fn);
	return fn;
}

function sentBody(fn: ReturnType<typeof stubFetch>) {
	const init = (fn.mock.calls[0] as unknown as [string, RequestInit])[1];
	return JSON.parse(String(init.body));
}

describe('api.billing.createCheckoutSession', () => {
	it('sends the chosen interval and returns the echo', async () => {
		const fn = stubFetch(200, { url: 'https://checkout.stripe.com/x', interval: 'annual' });
		await expect(api.billing.createCheckoutSession('annual')).resolves.toEqual({
			url: 'https://checkout.stripe.com/x',
			interval: 'annual'
		});
		expect(sentBody(fn)).toEqual({ interval: 'annual' });
	});

	it('defaults to monthly', async () => {
		const fn = stubFetch(200, { url: 'https://checkout.stripe.com/x', interval: 'monthly' });
		await api.billing.createCheckoutSession();
		expect(sentBody(fn)).toEqual({ interval: 'monthly' });
	});

	it('a 503 for an unavailable interval preserves the status, code, and message', async () => {
		stubFetch(503, { code: 'interval_unavailable', error: 'This billing interval is not available' });
		const err = await api.billing.createCheckoutSession('annual').catch((e) => e);
		expect(err).toBeInstanceOf(BillingCheckoutError);
		expect(err.status).toBe(503);
		expect(err.code).toBe('interval_unavailable');
		expect(err.message).toBe('This billing interval is not available');
	});

	it('a plain-text 503 reports a temporary failure without a code', async () => {
		vi.stubGlobal('fetch', async () => new Response('Service Unavailable', { status: 503 }));
		const err = await api.billing.createCheckoutSession('annual').catch((e) => e);
		expect(err).toBeInstanceOf(BillingCheckoutError);
		expect(err.message).toBe('Billing is temporarily unavailable. Please try again in a few minutes.');
		expect(err.code).toBeUndefined();
	});

	it.each([ 'https://invoice.stripe.com/i/test', undefined ])('a payment_due refusal carries its code and invoice URL (%s)', async (url) => {
		const message = 'Your Pad Pro payment is due. Pay the open invoice to keep Pro.';
		stubFetch(409, { code: 'payment_due', error: message, ...(url ? { url } : {}) });
		const err = await api.billing.createCheckoutSession().catch((e) => e);
		expect(err).toBeInstanceOf(BillingCheckoutError);
		expect(err.status).toBe(409);
		expect(err.message).toBe(message);
		expect(err.code).toBe('payment_due');
		expect(err.url).toBe(url);
	});

	it.each([
		{ code: 42, url: '' },
		{ code: '', url: 42 }
	])('ignores non-string or empty refusal fields: %j', async (fields) => {
		stubFetch(409, { error: 'Checkout refused', ...fields });
		const err = await api.billing.createCheckoutSession().catch((e) => e);
		expect(err).toBeInstanceOf(BillingCheckoutError);
		expect(err.code).toBeUndefined();
		expect(err.url).toBeUndefined();
	});
});
