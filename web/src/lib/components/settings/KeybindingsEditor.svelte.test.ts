import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte';
import { ACTIONS, getAction } from '#lib/keybindings/actions.ts';
import { effective, resetAll, setBindings, STORAGE_KEY } from '#lib/keybindings/bindings.svelte.ts';
import { formatCombo } from '#lib/keybindings/combo.ts';
import { handleKeydown } from '#lib/keybindings/dispatch.ts';
import { detectPlatform } from '#lib/utils/platform.ts';
import KeybindingsEditor from './KeybindingsEditor.svelte';

const platform = detectPlatform() === 'macos' ? 'mac' : 'other';
const prompt = 'Press a shortcut, or Esc to cancel';

function row(id: string) {
	return within(screen.getByRole('group', { name: getAction(id)!.label }));
}

async function startCapture(id = 'open-search') {
	await fireEvent.click(row(id).getByRole('button', { name: 'Add' }));
	expect(row(id).getByRole('status')).toHaveTextContent(prompt);
}

function press(key: string, init: KeyboardEventInit = {}) {
	return fireEvent.keyDown(document.activeElement!, { key, ...init });
}

afterEach(() => {
	cleanup();
	resetAll();
	localStorage.clear();
});

describe('KeybindingsEditor', () => {
	it('shows only remappable actions with their default chips and no resets', () => {
		render(KeybindingsEditor);
		for (const action of ACTIONS) {
			if (!action.remappable) {
				expect(screen.queryByText(action.label)).toBeNull();
				continue;
			}
			const group = row(action.id);
			expect(group.getByText(action.label)).toBeVisible();
			for (const combo of action.defaults) {
				const label = formatCombo(combo, platform);
				expect(group.getByText(label)).toBeVisible();
				expect(group.getByRole('button', { name: `Remove ${label} from ${action.label}` })).toBeVisible();
			}
		}
		expect(screen.queryByRole('button', { name: /^Reset/ })).toBeNull();
	});

	it('persists an empty array when removing the last chip and resets to defaults', async () => {
		render(KeybindingsEditor);
		const search = row('open-search');
		await fireEvent.click(search.getByRole('button', { name: /^Remove/ }));
		expect(search.getByText('Unbound')).toBeVisible();
		expect(search.getByRole('button', { name: 'Add' })).toHaveFocus();
		expect(JSON.parse(localStorage.getItem(STORAGE_KEY)!).bindings['open-search']).toEqual([]);
		await fireEvent.click(search.getByRole('button', { name: 'Reset' }));
		expect(effective('open-search')).toEqual(['Mod+k']);
		expect(search.queryByText('Unbound')).toBeNull();
		expect(screen.queryByText('Reset all')).toBeNull();
	});

	it('ignores modifiers and composition, then adds a shortcut and warns when applicable', async () => {
		render(KeybindingsEditor);
		await startCapture();
		await press('Control', { ctrlKey: true });
		await press('a', { isComposing: true });
		await press('s', { ctrlKey: true });
		expect(effective('open-search')).toEqual(['Mod+k', 'Mod+s']);
		expect(row('open-search').getByText(formatCombo('Mod+s', platform))).toBeVisible();
		expect(screen.getByText('This may override a browser or editor shortcut.')).toBeVisible();
		expect(screen.queryByText(prompt)).toBeNull();
	});

	it.each(['w', 'Enter'])('refuses Mod+%s without saving or leaving capture', async (key) => {
		render(KeybindingsEditor);
		await startCapture();
		await press(key, { metaKey: true });
		expect(screen.getByText('That shortcut is reserved by the browser or the app.')).toBeVisible();
		expect(localStorage.getItem(STORAGE_KEY)).toBeNull();
		await press('g');
		expect(effective('open-search')).toEqual(['Mod+k', 'g']);
	});

	it('moves a shortcut only on Replace, keeping the other bindings', async () => {
		render(KeybindingsEditor);
		await startCapture();
		await press('c');
		expect(screen.getByText('Already used by New item.')).toBeVisible();
		expect(effective('quick-add')).toEqual(['c', 'Mod+n']);
		await fireEvent.click(screen.getByRole('button', { name: 'Replace' }));
		expect(effective('quick-add')).toEqual(['Mod+n']);
		expect(effective('open-search')).toEqual(['Mod+k', 'c']);
		expect(screen.queryByText('Conflict')).toBeNull();
	});

	it('leaves the original shortcut intact when the destination is full', async () => {
		setBindings('open-search', ['a', 'b', 'd', 'e']);
		render(KeybindingsEditor);
		await startCapture();
		await press('c');
		await fireEvent.click(screen.getByRole('button', { name: 'Replace' }));
		expect(screen.getByText('Up to 4 shortcuts per action.')).toBeVisible();
		expect(effective('quick-add')).toEqual(['c', 'Mod+n']);
		expect(effective('open-search')).toEqual(['a', 'b', 'd', 'e']);
	});

	it.each([false, true])('allows Tab navigation during capture (shiftKey=%s)', async (shiftKey) => {
		render(KeybindingsEditor);
		await startCapture();
		const event = new KeyboardEvent('keydown', {
			key: 'Tab', shiftKey, bubbles: true, cancelable: true
		});
		await fireEvent(document.activeElement!, event);
		expect(event.defaultPrevented).toBe(false);
		expect(screen.queryByText('That shortcut is reserved by the browser or the app.')).toBeNull();
		expect(effective('open-search')).toEqual(['Mod+k']);
	});

	it.each([['Enter', 'Enter'], ['Space', ' ']])('lets %s activate Cancel during capture', async (_, key) => {
		render(KeybindingsEditor);
		await startCapture();
		const cancel = screen.getByRole('button', { name: 'Cancel' });
		expect(cancel).toHaveFocus();
		const event = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true });
		await fireEvent(cancel, event);
		expect(event.defaultPrevented).toBe(false);
		expect(screen.queryByText('That shortcut is reserved by the browser or the app.')).toBeNull();

		// jsdom doesn't synthesize a button click from keyboard activation.
		await fireEvent.click(cancel);
		expect(screen.queryByText(prompt)).toBeNull();
		expect(row('open-search').getByRole('button', { name: 'Add' })).toHaveFocus();
	});

	it('cancels capture on Escape', async () => {
		render(KeybindingsEditor);
		await startCapture();
		await press('Escape');
		expect(screen.queryByText(prompt)).toBeNull();
		expect(localStorage.getItem(STORAGE_KEY)).toBeNull();
		expect(row('open-search').getByRole('button', { name: 'Add' })).toHaveFocus();
	});

	it('lets keyboard users cancel a pending replacement from the Replace button', async () => {
		render(KeybindingsEditor);
		await startCapture();
		await press('c');
		screen.getByRole('button', { name: 'Replace' }).focus();
		await press('Escape');
		expect(screen.queryByText('Already used by New item.')).toBeNull();
		expect(row('open-search').getByRole('button', { name: 'Add' })).toHaveFocus();
		expect(localStorage.getItem(STORAGE_KEY)).toBeNull();
	});

	it('prevents the captured keydown from reaching the global dispatcher', async () => {
		render(KeybindingsEditor);
		await startCapture('toggle-chrome');
		const dispatch = vi.fn(handleKeydown);
		window.addEventListener('keydown', dispatch);
		try {
			const event = new KeyboardEvent('keydown', {
				key: 'k', ctrlKey: true, bubbles: true, cancelable: true
			});
			await fireEvent(document.activeElement!, event);
			expect(event.defaultPrevented).toBe(true);
			expect(dispatch).not.toHaveBeenCalled();
			await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
			expect(localStorage.getItem(STORAGE_KEY)).toBeNull();
		} finally {
			window.removeEventListener('keydown', dispatch);
		}
	});

	it('marks both sides of an existing conflict and clears them on Reset all', async () => {
		setBindings('toggle-chrome', ['Mod+k']);
		render(KeybindingsEditor);
		expect(row('toggle-chrome').getByText('Conflict')).toBeVisible();
		expect(row('open-search').getByText('Conflict')).toBeVisible();
		await fireEvent.click(screen.getByRole('button', { name: 'Reset all' }));
		expect(screen.queryByText('Conflict')).toBeNull();
		expect(localStorage.getItem(STORAGE_KEY)).toBeNull();
	});
});
