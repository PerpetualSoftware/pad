// Runs in the jsdom vitest project (filename ends `.svelte.test.ts`) — the
// same setup Modal.svelte.test.ts relies on polyfills showModal/close.
// Covers the migration off the hand-rolled backdrop div onto the shared
// <Modal> primitive: the native dialog drives visibility, aria-labelledby
// points at the visible heading, and the close button asks the parent to
// flip `visible` (single source of truth) rather than closing itself.
import { describe, it, expect, vi, afterEach } from 'vitest';
import { render, cleanup, within } from '@testing-library/svelte';
import { tick, flushSync } from 'svelte';
import { characterShortcuts } from '#lib/a11y/characterShortcuts.svelte.ts';
import { ACTIONS } from '#lib/keybindings/actions.ts';
import { reset, resetAll, setBindings } from '#lib/keybindings/bindings.svelte.ts';
import { modKeyLabel } from '#lib/utils/platform.ts';
import KeyboardShortcuts from './KeyboardShortcuts.svelte';

function getDialog(): HTMLDialogElement {
	const el = document.querySelector('dialog.modal');
	if (!el) throw new Error('dialog.modal not found');
	return el as HTMLDialogElement;
}

afterEach(() => {
	cleanup();
	characterShortcuts.set(true);
	resetAll();
	localStorage.clear();
	document.body.innerHTML = '';
});

describe('KeyboardShortcuts.svelte', () => {
	it('renders through the shared Modal primitive when visible', async () => {
		render(KeyboardShortcuts, { props: { visible: true, onclose: vi.fn() } });
		await tick();
		flushSync();

		const dialog = getDialog();
		expect(dialog.open).toBe(true);
		// The heading provides the accessible name via aria-labelledby.
		expect(dialog.getAttribute('aria-labelledby')).toBe('keyboard-shortcuts-title');
		expect(document.getElementById('keyboard-shortcuts-title')?.textContent).toBe(
			'Keyboard Shortcuts'
		);
		const help = within(dialog);
		expect(help.getAllByRole('heading', { level: 3 }).map((h) => h.textContent)).toEqual([
			'Global', 'Navigation', 'Search palette', 'Item Detail', 'Editor'
		]);
		for (const action of ACTIONS) {
			expect(help.getByText(action.label)).toBeVisible();
		}
		expect(help.getByText('[[')).toBeVisible();
		expect(help.getByText('/')).toBeVisible();
	});

	it('shows only C for New item by default and dims the row when single-key shortcuts are off', async () => {
		render(KeyboardShortcuts, { props: { visible: true, onclose: vi.fn() } });
		await tick();
		const row = within(getDialog()).getByText('New item').closest<HTMLElement>('.shortcut-row')!;
		expect(within(row).getByText('C')).toBeVisible();
		expect(row).not.toHaveTextContent(/Ctrl\+N|⌘N/);

		characterShortcuts.set(false);
		await tick();
		expect(row).toHaveClass('off');
		expect(row).toHaveTextContent('(single-key shortcuts are off)');
	});

	it('shows an explicitly bound Mod+N for New item until reset', async () => {
		setBindings('quick-add', ['c', 'Mod+n']);
		render(KeyboardShortcuts, { props: { visible: true, onclose: vi.fn() } });
		await tick();
		const row = within(getDialog()).getByText('New item').closest<HTMLElement>('.shortcut-row')!;
		expect(within(row).getByText(modKeyLabel('N'))).toBeVisible();

		reset('quick-add');
		await tick();
		expect(within(row).queryByText(modKeyLabel('N'))).toBeNull();
	});

	it('keeps palette and detail shortcuts available when single-key shortcuts are off', async () => {
		characterShortcuts.set(false);
		render(KeyboardShortcuts, { props: { visible: true, onclose: vi.fn() } });
		await tick();
		const help = within(getDialog());
		for (const [name, label, keys] of [
			['Search palette', 'Go to that item by number or ref', '42 / TASK-42, Enter'],
			['Item Detail', 'Cancel editing', 'Esc']
		]) {
			const group = within(help.getByRole('heading', { name }).parentElement!);
			const row = group.getByText(label).closest<HTMLElement>('.shortcut-row')!;
			expect(row).not.toHaveClass('off');
			expect(within(row).getByText(keys)).not.toHaveClass('disabled');
		}
	});

	it('shows changes to effective bindings while open, including unbound actions', async () => {
		render(KeyboardShortcuts, { props: { visible: true, onclose: vi.fn() } });
		await tick();
		const help = within(getDialog());
		setBindings('open-search', ['Mod+g']);
		await tick();
		expect(help.getByText(modKeyLabel('G'))).toBeVisible();
		expect(help.queryByText(modKeyLabel('K'))).toBeNull();
		setBindings('open-search', []);
		await tick();
		expect(help.getByText('Unbound')).toBeVisible();
	});

	it('links to account settings and asks the parent to close on navigation', async () => {
		const onclose = vi.fn();
		render(KeyboardShortcuts, { props: { visible: true, onclose } });
		await tick();
		const link = within(getDialog()).getByRole('link', { name: 'Customize shortcuts' });
		expect(link).toHaveAttribute('href', '/settings/account');
		link.addEventListener('click', (event) => event.preventDefault());
		link.click();
		expect(onclose).toHaveBeenCalledOnce();
	});

	it('stays closed (content torn down) while visible=false', async () => {
		render(KeyboardShortcuts, { props: { visible: false, onclose: vi.fn() } });
		await tick();
		flushSync();

		expect(getDialog().open).toBe(false);
		expect(document.getElementById('keyboard-shortcuts-title')).toBeNull();
	});

	it('close button asks the parent to close instead of closing itself', async () => {
		const onclose = vi.fn();
		render(KeyboardShortcuts, { props: { visible: true, onclose } });
		await tick();
		flushSync();

		const btn = document.querySelector<HTMLButtonElement>('dialog.modal button[aria-label="Close"]');
		expect(btn).not.toBeNull();
		btn?.click();
		expect(onclose).toHaveBeenCalledOnce();
		// `visible` is the single source of truth — until the parent flips it,
		// the dialog itself has not closed.
		expect(getDialog().open).toBe(true);
	});
});
