import { describe, it, expect, vi, afterEach } from 'vitest';
import { render, cleanup } from '@testing-library/svelte';
import { flushSync } from 'svelte';

vi.mock('#lib/api/client.ts', () => ({ api: { search: vi.fn(), items: { create: vi.fn() } } }));
vi.mock('#lib/stores/localIndex.svelte.ts', () => ({
	localIndex: {
		bootstrapStateFor: vi.fn(() => 'ready'),
		findByIdOrSlug: vi.fn(),
		getByCollection: vi.fn(() => []),
		cursorFor: vi.fn(),
		upsert: vi.fn(),
		scopeEpochFor: vi.fn(),
		pendingResyncFor: vi.fn(),
		resetGenerationFor: vi.fn(),
	},
}));
vi.mock('#lib/stores/localSearch.svelte.ts', () => ({
	localSearch: { search: vi.fn(() => []), epoch: vi.fn(() => 0) },
}));
vi.mock('#lib/stores/collections.svelte.ts', () => ({
	collectionStore: { collections: [], collectionsAreFreshFor: vi.fn(() => true) },
}));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: { canEditCollection: vi.fn(() => true) },
}));
vi.mock('#lib/stores/toast.svelte.ts', () => ({ toastStore: { show: vi.fn() } }));

import FieldEditor from './FieldEditor.svelte';

// Opening the list scrolls the selected option into view.
if (!Element.prototype.scrollIntoView) Element.prototype.scrollIntoView = () => {};
afterEach(cleanup);

describe('FieldEditor accessible names (BUG-4336)', () => {
	it.each([
		['date', '.date-trigger', '2026-11-05'],
		['number', '.number-input', 3],
		['url', 'input', 'https://example.com'],
		['text', 'input', 'Draft'],
	] as const)('%s uses the supplied label and preserves unlabeled callers', (type, selector, value) => {
		const field = { key: 'property', label: 'Property', type, options: ['open', 'closed'] };
		const { container, unmount } = render(FieldEditor, { field, value, onchange: vi.fn(), ariaLabel: 'Item property' });
		flushSync();
		expect(container.querySelector(selector)).toHaveAccessibleName('Item property');
		unmount();
		const fallback = render(FieldEditor, { field, value, onchange: vi.fn() });
		flushSync();
		expect(fallback.container.querySelector(selector)).not.toHaveAttribute('aria-label');
	});

	it('names the select with its field and formatted current value', async () => {
		const field = { key: 'property', label: 'Property', type: 'select' as const, options: ['open', 'in_progress'] };
		const { getByRole, rerender } = render(FieldEditor, { field, value: 'open', onchange: vi.fn(), ariaLabel: 'Item property' });
		const trigger = getByRole('combobox');
		expect(trigger).toHaveAccessibleName(/Item property.*Open/);
		await rerender({ ariaLabel: undefined, value: 'in_progress' });
		expect(trigger).toHaveAccessibleName(/Property.*In Progress/);
	});

	it.each(['select', 'multi_select'] as const)('uses the field key for unlabeled %s options', type => {
		const field = { key: 'stage', label: '', type, options: ['open'] };
		const { getByRole } = render(FieldEditor, { field, value: type === 'select' ? 'open' : ['open'], onchange: vi.fn() });
		const trigger = getByRole(type === 'select' ? 'combobox' : 'button');
		expect(trigger).toHaveAccessibleName(/stage.*Open/);
		trigger.click();
		flushSync();
		expect(getByRole('listbox')).toHaveAccessibleName('stage options');
	});

	it('uses the field key for both steppers when the label is empty', () => {
		const { getByRole } = render(FieldEditor, {
			field: { key: 'effort', label: '', type: 'number' }, value: 3, onchange: vi.fn(),
		});
		for (const action of ['Decrease', 'Increase']) {
			expect(getByRole('button', { name: `${action} effort` })).toBeInTheDocument();
		}
	});

	it.each(['Item effort', undefined])('names both number steppers with label %s', (ariaLabel) => {
		const { getByRole } = render(FieldEditor, {
			field: { key: 'effort', label: 'Effort', type: 'number' }, value: 3, onchange: vi.fn(), ariaLabel,
		});
		flushSync();
		for (const action of ['Decrease', 'Increase']) {
			expect(getByRole('button', { name: `${action} ${ariaLabel ?? 'Effort'}` })).toBeInTheDocument();
		}
	});
});
