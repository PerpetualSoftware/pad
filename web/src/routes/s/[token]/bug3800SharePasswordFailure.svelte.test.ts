// BUG-3800: a failure after a password is submitted is shown as a password
// error only when the server refused the password (403 `forbidden`,
// handlers_share_links.go). A gone link, a rate limit, a network failure or the
// share walk's page bound shows the page's load-failure state instead, and a
// 200 `require_auth` or an unknown share type is handled as the first load
// handles it.
import { describe, it, expect, vi, afterEach } from 'vitest';
import { cleanup, fireEvent, render } from '@testing-library/svelte';

const share = vi.hoisted(() => ({
	calls: [] as unknown[][],
	// What the password retry does: return a payload or throw.
	onPassword: (async () => ({})) as () => Promise<unknown>
}));

vi.mock('#lib/api/client.ts', () => {
	// Like the real class: `code` comes from the constructor's ApiError.
	class PadApiError extends Error {
		code: string;
		constructor(err: { code: string; message: string }) {
			super(err.message);
			this.code = err.code;
		}
	}
	return {
		PadApiError,
		withRequestDeadline: vi.fn(),
		api: {
			share: {
				get: vi.fn(async (...args: unknown[]) => {
					share.calls.push(args);
					if (args[1] === undefined) return { require_password: true };
					return share.onPassword();
				})
			}
		}
	};
});

import { page } from '$app/state';
import { PadApiError } from '#lib/api/client.ts';
import SharePage from './+page.svelte';

async function settle() {
	for (let i = 0; i < 20; i++) await Promise.resolve();
}

afterEach(() => {
	cleanup();
	share.calls = [];
	share.onPassword = async () => ({});
});

function apiError(code: string, message: string): Error {
	return new (PadApiError as unknown as new (e: { code: string; message: string }) => Error)({ code, message });
}

async function submit(onPassword: () => Promise<unknown>) {
	share.onPassword = onPassword;
	page.params = { token: 'tok' };
	const { container } = render(SharePage);
	await settle();
	const input = container.querySelector('form.password-form input') as HTMLInputElement;
	expect(input, 'the password form did not render').not.toBeNull();
	await fireEvent.input(input, { target: { value: 'pw' } });
	await fireEvent.submit(container.querySelector('form.password-form')!);
	await settle();
	return container;
}

const form = (c: HTMLElement) => c.querySelector('form.password-form');
const pwError = (c: HTMLElement) => c.querySelector('.password-error');
const title = (c: HTMLElement) => c.querySelector('h1')?.textContent?.trim();
const retry = (c: HTMLElement) => c.querySelector('button.share-retry') as HTMLButtonElement | null;

describe('share page: only a refused password is a password error (BUG-3800)', () => {
	it('a forbidden refusal stays on the form with the server message', async () => {
		const c = await submit(async () => {
			throw apiError('forbidden', 'Incorrect password');
		});
		expect(form(c)).not.toBeNull();
		expect(pwError(c)?.textContent).toBe('Incorrect password');
	});

	it('a gone link shows the link-gone state, not a password error', async () => {
		const c = await submit(async () => {
			throw apiError('not_found', 'Not found');
		});
		expect(form(c)).toBeNull();
		expect(pwError(c)).toBeNull();
		expect(title(c)).toBe("This link isn't available");
	});

	it('a rate limit shows the retryable rate-limit failure', async () => {
		const c = await submit(async () => {
			throw apiError('rate_limited', 'Too many requests');
		});
		expect(form(c)).toBeNull();
		expect(pwError(c)).toBeNull();
		expect(title(c)).toBe('Too many requests');
		expect(retry(c)).not.toBeNull();
	});

	it('a network failure shows the retryable unreachable failure', async () => {
		const c = await submit(async () => {
			throw new TypeError('Failed to fetch');
		});
		expect(form(c)).toBeNull();
		expect(pwError(c)).toBeNull();
		expect(title(c)).toBe("Couldn't reach Pad");
		expect(retry(c)).not.toBeNull();
	});

	it('the share walk bound shows the failure state, not a password error', async () => {
		const c = await submit(async () => {
			throw new Error('shared collection did not finish within 50 pages');
		});
		expect(form(c)).toBeNull();
		expect(pwError(c)).toBeNull();
		expect(c.querySelector('.share-error')).not.toBeNull();
	});

	it('a 200 require_auth answer shows the sign-in state', async () => {
		const c = await submit(async () => ({ require_auth: true }));
		expect(form(c)).toBeNull();
		expect(title(c)).toBe('Sign in to view');
	});

	it('an unknown share type shows the not-supported failure', async () => {
		const c = await submit(async () => ({ type: 'mystery' }));
		expect(form(c)).toBeNull();
		expect(c.querySelector('.share-error')?.textContent).toContain(
			'This kind of shared content is not supported here.'
		);
	});

	it('Try again after a retryable failure reloads the share and shows the form again', async () => {
		const c = await submit(async () => {
			throw new TypeError('Failed to fetch');
		});
		const btn = retry(c);
		expect(btn, 'no Try again button').not.toBeNull();
		await fireEvent.click(btn!);
		await settle();
		expect(share.calls).toEqual([['tok'], ['tok', 'pw'], ['tok']]);
		expect(form(c)).not.toBeNull();
		expect(pwError(c)).toBeNull();
	});
});
