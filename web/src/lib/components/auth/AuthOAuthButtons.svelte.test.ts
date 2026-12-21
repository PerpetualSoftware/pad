import { readFileSync } from 'node:fs';
import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, render } from '@testing-library/svelte';
import AuthOAuthButtons from './AuthOAuthButtons.svelte';

afterEach(cleanup);

const props = { cloudMode: true, redirectTarget: '/', onProviderClick: vi.fn() };

it.each(['github', 'google'] as const)('keeps the Last used badge inside the %s link', (lastMethod) => {
	const { container } = render(AuthOAuthButtons, { ...props, lastMethod });
	const button = container.querySelector(`a[href="/auth/${lastMethod}"]`);
	expect(button?.querySelector('.last-used-pill')).toHaveTextContent(/^Last used$/);
});

it('positions the Last used badge outside the centered flex layout', () => {
	// Vitest does not inject scoped component CSS into jsdom.
	const source = readFileSync('src/lib/components/auth/AuthOAuthButtons.svelte', 'utf8');
	const styles = source.match(/<style>([\s\S]*?)<\/style>/)![1];
	const pill = styles.match(/\.last-used-pill\s*\{([^}]+)\}/)![1];
	const button = styles.match(/\.oauth-btn\s*\{([^}]+)\}/)![1];
	expect(pill).toMatch(/position:\s*absolute/);
	expect(pill).not.toMatch(/margin-left:\s*auto/);
	expect(button).toMatch(/position:\s*relative/);
});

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

it('shows a single Last used badge immediately after the Claude link', () => {
	const { container } = render(AuthOAuthButtons, { ...props, showClaude: true, lastMethod: 'claude' });
	const button = container.querySelector('a[href="/auth/claude"]');
	const pills = container.querySelectorAll('.last-used-pill');
	expect(pills).toHaveLength(1);
	expect(pills[0].textContent).toBe('Last used');
	expect(button).not.toContainElement(pills[0]);
	expect(button?.nextElementSibling).toBe(pills[0]);
});

it.each(['github', 'google'] as const)('shows the badge only inside the %s link when Claude is visible', (lastMethod) => {
	const { container } = render(AuthOAuthButtons, { ...props, showClaude: true, lastMethod });
	const pills = container.querySelectorAll('.last-used-pill');
	expect(pills).toHaveLength(1);
	expect(container.querySelector(`a[href="/auth/${lastMethod}"]`)).toContainElement(pills[0]);
});

it('shows no badge when Claude is visible and no method was last used', () => {
	const { container } = render(AuthOAuthButtons, { ...props, showClaude: true, lastMethod: null });
	expect(container.querySelector('.last-used-pill')).toBeNull();
});

it('shows no badge when Claude was last used but is hidden', () => {
	const { container } = render(AuthOAuthButtons, { ...props, showClaude: false, lastMethod: 'claude' });
	expect(container.querySelector('.last-used-pill')).toBeNull();
});

it('positions the Last used badge relative to the Claude wrapper', () => {
	const source = readFileSync('src/lib/components/auth/AuthOAuthButtons.svelte', 'utf8');
	expect(source).toMatch(/\.claude-slot\s*\{[^}]*position:\s*relative/);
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

it.each([true, false])(
	'shows the Terms and Privacy line under the buttons in cloud mode (showClaude=%s)',
	(showClaude) => {
		const { container } = render(AuthOAuthButtons, { ...props, cloudMode: true, showClaude });
		const lines = container.querySelectorAll('p.oauth-consent');
		expect(lines).toHaveLength(1);
		const line = lines[0];
		expect(line.textContent?.replace(/\s+/g, ' ').trim()).toBe(
			'By continuing, you agree to our Terms and Privacy Policy.'
		);
		const terms = line.querySelector('a[href="https://getpad.dev/terms"]');
		const privacy = line.querySelector('a[href="https://getpad.dev/privacy"]');
		expect(terms).not.toBeNull();
		expect(terms).toHaveAttribute('target', '_blank');
		expect(terms).toHaveAttribute('rel', 'noopener noreferrer');
		expect(privacy).not.toBeNull();
		expect(privacy).toHaveAttribute('target', '_blank');
		expect(privacy).toHaveAttribute('rel', 'noopener noreferrer');
	}
);

it.each(['above', 'below'] as const)(
	'places the line after the buttons (divider=%s)',
	(divider) => {
		const { container } = render(AuthOAuthButtons, { ...props, cloudMode: true, divider });
		const buttons = container.querySelector('div.oauth-buttons');
		const consent = container.querySelector('p.oauth-consent');
		expect(buttons).not.toBeNull();
		expect(consent).not.toBeNull();
		expect(buttons?.nextElementSibling).toBe(consent);
		if (divider === 'below') {
			const dividerEl = container.querySelector('.oauth-divider');
			expect(dividerEl).not.toBeNull();
			expect(consent?.nextElementSibling).toBe(dividerEl);
		}
	}
);

it('renders no line off cloud', () => {
	const { container } = render(AuthOAuthButtons, { ...props, cloudMode: false });
	expect(container.querySelector('.oauth-consent')).toBeNull();
	expect(container.children).toHaveLength(0);
	expect(container.textContent).toBe('');
});
