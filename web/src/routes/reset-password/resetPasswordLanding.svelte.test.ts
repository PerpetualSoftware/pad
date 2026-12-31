// BUG-5427: a reset that signs you in lands on / through a full page load, so
// the root layout reads the new session.
import { describe, it, expect, vi, afterEach } from 'vitest';
import { render, cleanup, fireEvent } from '@testing-library/svelte';
import { tick } from 'svelte';

const mocks = vi.hoisted(() => ({
	goto: vi.fn(async () => {}),
	resetPassword: vi.fn(),
}));

vi.mock('$app/state', () => ({ page: { params: { token: 'rst' } } }));
vi.mock('$app/navigation', () => ({ goto: mocks.goto }));
vi.mock('#lib/api/client.ts', () => ({
	api: { auth: { resetPassword: mocks.resetPassword } },
}));
vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		cloudMode: true,
		ensureLoaded: vi.fn(async () => ({ authenticated: false })),
	},
}));

import ResetPasswordPage from './[token]/+page.svelte';

const originalLocation = window.location;

async function settle() {
	for (let i = 0; i < 10; i++) {
		await Promise.resolve();
		await tick();
	}
}

afterEach(() => {
	cleanup();
	Object.defineProperty(window, 'location', { value: originalLocation, configurable: true });
});

describe('password reset landing (BUG-5427)', () => {
	it('a reset that signs you in loads the app from scratch', async () => {
		const replace = vi.fn();
		Object.defineProperty(window, 'location', {
			value: { ...originalLocation, replace },
			configurable: true,
		});
		mocks.resetPassword.mockResolvedValue({ user: {}, token: 't' });

		render(ResetPasswordPage);
		await settle();
		const field = (id: string) => document.getElementById(id) as HTMLInputElement;
		await fireEvent.input(field('reset-password'), { target: { value: 'correct-horse-battery-staple' } });
		await fireEvent.input(field('reset-confirm-password'), { target: { value: 'correct-horse-battery-staple' } });
		const submit = Array.from(document.querySelectorAll('button')).find((b) => b.textContent?.trim() === 'Reset password')!;
		await fireEvent.click(submit);
		await settle();

		expect(replace).toHaveBeenCalledTimes(1);
		expect(replace).toHaveBeenCalledWith('/');
		expect(mocks.goto).not.toHaveBeenCalled();
	});
});
