import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, render } from '@testing-library/svelte';
import AuthOAuthButtons from './AuthOAuthButtons.svelte';

afterEach(cleanup);

const props = { cloudMode: true, redirectTarget: '/', onProviderClick: vi.fn() };

it('hides the Claude sign-in link when disabled', () => {
	const { container } = render(AuthOAuthButtons, { ...props, showClaude: false });
	expect(container.querySelector('a[href^="/auth/claude"]')).toBeNull();
});

it('keeps the Claude button label and logo unchanged even when last used', () => {
	const { container } = render(AuthOAuthButtons, { ...props, showClaude: true, lastMethod: 'claude' });
	const button = container.querySelector('a[href="/auth/claude"]');
	expect(button?.textContent?.trim()).toBe('Continue with Claude');
	expect(button?.querySelector('svg')).toHaveAttribute('aria-hidden', 'true');
	expect(button).not.toHaveClass('last-used');
});

it('forwards the same redirect to Claude as to Google', () => {
	const { container } = render(AuthOAuthButtons, { ...props, showClaude: true, redirectTarget: '/join/abc' });
	expect(container.querySelector('a[href^="/auth/claude"]')).toHaveAttribute('href', '/auth/claude?redirect=%2Fjoin%2Fabc');
});

it('follows changes to the Pad theme', async () => {
	const root = document.documentElement;
	const saved = root.getAttribute('data-theme');
	try {
		root.setAttribute('data-theme', 'light');
		const { container } = render(AuthOAuthButtons, { ...props, showClaude: true });
		const button = container.querySelector('a[href="/auth/claude"]');
		expect(button).not.toHaveClass('claude-button-dark');
		root.setAttribute('data-theme', 'dark');
		await vi.waitFor(() => expect(button).toHaveClass('claude-button-dark'));
	} finally {
		if (saved === null) root.removeAttribute('data-theme');
		else root.setAttribute('data-theme', saved);
	}
});
