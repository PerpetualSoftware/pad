// Runs in the jsdom vitest project (filename ends `.svelte.test.ts`).
//
// The billing page keeps the picked interval across temporary failures,
// disables an option on interval_unavailable, and never opens a session
// priced at another interval.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, cleanup, screen, fireEvent } from '@testing-library/svelte';
import { tick } from 'svelte';

const m = vi.hoisted(() => ({
	create: vi.fn(),
	toast: vi.fn(),
	commerce: true,
	plan: 'free',
	BillingCheckoutError: class extends Error {
		status: number;
		readonly code?: string;
		readonly url?: string;
		constructor(msg: string, status: number, code?: string, url?: string) {
			super(msg);
			this.status = status;
			this.code = code;
			this.url = url;
		}
	}
}));

vi.mock('#lib/api/client.ts', () => ({
	api: { billing: { createCheckoutSession: m.create } },
	withRequestDeadline: (fn: (signal: AbortSignal) => unknown) => fn(new AbortController().signal),
	BillingCheckoutError: m.BillingCheckoutError
}));
vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		get user() {
			return { plan: m.plan };
		},
		cloudMode: true,
		billingAvailable: true,
		// TASK-3577: billingAvailable comes with the offer it advertises.
		billingOffer: {
			intervals: [
				{ interval: 'monthly', lookup_key: 'pad_pro_monthly', unit_amount: 800, currency: 'usd' },
				{ interval: 'annual', lookup_key: 'pad_pro_annual', unit_amount: 8000, currency: 'usd' }
			],
			trial_days: 14
		},
		get commerceAllowed() {
			return m.commerce;
		},
		load: async () => {}
	}
}));
vi.mock('#lib/stores/toast.svelte.ts', () => ({ toastStore: { show: m.toast } }));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/state', () => ({ page: { url: new URL('http://localhost/settings/billing'), state: {}, shallow: null } }));

import BillingPage from './+page.svelte';

let href = '';
beforeEach(() => {
	m.create.mockReset();
	m.toast.mockReset();
	m.commerce = true;
	m.plan = 'free';
	href = '';
	vi.stubGlobal(
		'fetch',
		vi.fn(async () => new Response(JSON.stringify({ free: {}, pro: {} }), { status: 200 }))
	);
	Object.defineProperty(window, 'location', {
		configurable: true,
		value: {
			...window.location,
			set href(v: string) {
				href = v;
			},
			get href() {
				return href;
			}
		}
	});
});
afterEach(() => {
	cleanup();
	vi.unstubAllGlobals();
});

async function settle() {
	for (let i = 0; i < 5; i++) {
		await Promise.resolve();
		await tick();
	}
}

function annualRadios() {
	return screen.getAllByRole('radio', { name: /Annual/ }) as HTMLInputElement[];
}

async function pickAnnualAndUpgrade() {
	await fireEvent.click(annualRadios()[0]);
	await settle();
	await fireEvent.click(screen.getAllByRole('button', { name: 'Upgrade to Pro' })[0]);
	await settle();
}

describe('billing page interval (TASK-3468)', () => {
	it('monthly is the default, and the picked interval is the one bought', async () => {
		render(BillingPage);
		await settle();
		expect((screen.getAllByRole('radio', { name: /Monthly/ })[0] as HTMLInputElement).checked).toBe(true);

		m.create.mockResolvedValue({ url: 'https://checkout.stripe.com/annual', interval: 'annual' });
		await pickAnnualAndUpgrade();
		expect(m.create).toHaveBeenCalledWith('annual');
		expect(href).toBe('https://checkout.stripe.com/annual');
		// Both pickers on the page show the same choice.
		expect(annualRadios().every((r) => r.checked)).toBe(true);
	});

	it('interval_unavailable shows an inline message and disables the picked interval without redirecting', async () => {
		render(BillingPage);
		await settle();
		m.create.mockRejectedValue(new m.BillingCheckoutError('This billing interval is not available', 503, 'interval_unavailable'));
		await pickAnnualAndUpgrade();

		expect(href).toBe('');
		expect(m.toast).not.toHaveBeenCalled();
		// ONE live region, so a screen reader announces it once.
		const statuses = screen.getAllByRole('status');
		expect(statuses).toHaveLength(1);
		expect(statuses[0].textContent).toContain("Annual billing isn't available right now");
		expect(annualRadios().every((r) => r.disabled)).toBe(true);
		// Selection moves to the interval that can still be bought.
		expect((screen.getAllByRole('radio', { name: /Monthly/ })[0] as HTMLInputElement).checked).toBe(true);
	});

	it('a 503 without a code shows a toast and keeps annual selected for retry', async () => {
		render(BillingPage);
		await settle();
		const message = 'Billing is temporarily unavailable';
		m.create.mockRejectedValue(new m.BillingCheckoutError(message, 503));
		await pickAnnualAndUpgrade();

		expect.soft(m.toast).toHaveBeenCalledWith(message, 'error');
		expect.soft(annualRadios().every((r) => r.checked)).toBe(true);
		for (const radio of screen.getAllByRole('radio')) expect.soft(radio).toBeEnabled();

		await fireEvent.click(screen.getAllByRole('button', { name: 'Upgrade to Pro' })[0]);
		await settle();
		expect(m.create).toHaveBeenNthCalledWith(2, 'annual');
	});

	it('a session not priced at the picked interval is never opened (missing echo, annual pick)', async () => {
		render(BillingPage);
		await settle();
		m.create.mockResolvedValue({ url: 'https://checkout.stripe.com/old-sidecar' });
		await pickAnnualAndUpgrade();

		expect(href).toBe('');
		expect(screen.getAllByRole('status')[0].textContent).toContain("Annual billing isn't available right now");
	});

	it('another failure stays a toast and leaves both options available', async () => {
		render(BillingPage);
		await settle();
		m.create.mockRejectedValue(new m.BillingCheckoutError('Billing is temporarily unavailable', 502));
		await pickAnnualAndUpgrade();
		expect(m.toast).toHaveBeenCalledWith('Billing is temporarily unavailable', 'error');
		expect(annualRadios().every((r) => !r.disabled)).toBe(true);
	});
});

describe('billing page payment due', () => {
	const message = 'Your Pad Pro payment is due. Pay the open invoice to keep Pro.';
	const invoiceUrl = 'https://invoice.stripe.com/i/test';

	it('shows the invoice link and sidecar message without a toast', async () => {
		render(BillingPage);
		await settle();
		m.create.mockRejectedValue(new m.BillingCheckoutError(message, 409, 'payment_due', invoiceUrl));
		await pickAnnualAndUpgrade();

		expect(screen.getByRole('alert').textContent).toContain(message);
		expect(screen.getByRole('link', { name: 'Pay the open invoice' }).getAttribute('href')).toBe(invoiceUrl);
		expect(m.toast).not.toHaveBeenCalled();
	});

	it.each([undefined, 'javascript:alert(1)'])('offers the billing portal for an unusable invoice URL (%s)', async (url) => {
		render(BillingPage);
		await settle();
		m.create.mockRejectedValue(new m.BillingCheckoutError(message, 409, 'payment_due', url));
		await pickAnnualAndUpgrade();

		expect(screen.getByRole('alert').textContent).toContain(message);
		expect(screen.queryByRole('link', { name: 'Pay the open invoice' })).toBeNull();
		const link = screen.getByRole('link', { name: 'Manage Billing' });
		expect(link.getAttribute('href')).toBe('/billing/portal');
		expect(link.hasAttribute('data-sveltekit-reload')).toBe(true);
		expect(m.toast).not.toHaveBeenCalled();
	});

	it('clears the banner while the next checkout request is pending', async () => {
		render(BillingPage);
		await settle();
		m.create.mockRejectedValueOnce(new m.BillingCheckoutError(message, 409, 'payment_due', invoiceUrl));
		await pickAnnualAndUpgrade();
		expect(screen.getByRole('alert').textContent).toContain(message);

		let resolveCheckout!: (session: { url: string; interval: string }) => void;
		m.create.mockImplementationOnce(() => new Promise((resolve) => { resolveCheckout = resolve; }));
		await fireEvent.click(screen.getAllByRole('button', { name: 'Upgrade to Pro' })[0]);
		await settle();
		expect(m.create).toHaveBeenCalledTimes(2);
		expect(screen.queryByRole('alert')).toBeNull();

		resolveCheckout({ url: 'https://checkout.stripe.com/annual', interval: 'annual' });
		await settle();
		expect(href).toBe('https://checkout.stripe.com/annual');
	});

	it('keeps already_subscribed refusals as a toast', async () => {
		render(BillingPage);
		await settle();
		m.create.mockRejectedValue(new m.BillingCheckoutError('Already subscribed', 409, 'already_subscribed'));
		await pickAnnualAndUpgrade();

		expect(m.toast).toHaveBeenCalledWith('Already subscribed', 'error');
		expect(screen.queryByRole('alert')).toBeNull();
	});
});

// TASK-3603: the page says what Pro covers and who pays, in the limits the
// server enforces (numbers from /api/v1/plan-limits, never hard-coded).
describe('billing copy (TASK-3603)', () => {
	const freeLimits = { workspaces: 3, items_per_workspace: 1000, members_per_workspace: 3, api_tokens: 10, storage_bytes: 524288000, webhooks: 0, automated_backups: 0 };
	beforeEach(() => {
		vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ free: freeLimits, pro: {} }), { status: 200 })));
	});

	it('the price says per what, and the pitch says who Pro covers', async () => {
		render(BillingPage);
		await settle();
		expect(screen.getAllByText('$8 per account / month').length).toBeGreaterThan(0);
		expect(document.body.textContent).toContain('Pro covers the workspaces you own. People you invite to them don\'t need a plan of their own.');
		expect(document.body.textContent).toContain('Run every project in one place, with your team and your agents');
	});

	it('the Free line names the limits the server serves', async () => {
		render(BillingPage);
		await settle();
		expect(document.body.textContent).toContain('Up to 3 workspaces with 3 members each.');
		expect(document.body.textContent).toContain('Upgrade when a project outgrows it.');
	});

	it('the plan line keeps a space between its sentences (free)', async () => {
		render(BillingPage);
		await settle();
		const text = document.querySelector('.plan-desc')!.textContent!.replace(/\s+/g, ' ').trim();
		expect(text).toBe('Up to 3 workspaces with 3 members each. Upgrade when a project outgrows it.');
	});

	it('the plan line keeps a space between its sentences (pro)', async () => {
		m.plan = 'pro';
		render(BillingPage);
		await settle();
		const text = document.querySelector('.plan-desc')!.textContent!.replace(/\s+/g, ' ').trim();
		expect(text).toBe("No caps on your workspaces, items or members. People you invite don't need a plan.");
	});

	it('no commerce in the app: the limits stay, the upgrade nudge and pitch go', async () => {
		m.commerce = false;
		render(BillingPage);
		await settle();
		const text = document.body.textContent ?? '';
		expect(text).toContain('Up to 3 workspaces with 3 members each.');
		expect(text).not.toContain('Upgrade when');
		expect(text).not.toContain('Pro covers');
		expect(text).not.toContain('Run every project');
	});

	it("the compare table: Pro storage reads '1 GB included', Free's comes from the limits API, no backups row (Dave)", async () => {
		render(BillingPage);
		await settle();
		const text = document.body.textContent ?? '';
		expect(text).toContain('1 GB included');
		expect(text).toContain('500 MB');
		expect(text).not.toContain('Automated backups');
		expect(text).not.toContain('10 GB');
	});

	it('Pro in the app: the plan, and nothing about plans for others', async () => {
		m.commerce = false;
		m.plan = 'pro';
		render(BillingPage);
		await settle();
		const text = document.body.textContent ?? '';
		expect(text).toContain('No caps on your workspaces, items or members.');
		expect(text).not.toContain("don't need a plan");
	});
});
