import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, render } from '@testing-library/svelte';
import { createRawSnippet, tick } from 'svelte';
import { toastStore } from '#lib/stores/toast.svelte.ts';
import ToastContainer from './common/ToastContainer.svelte';
import NotificationPanel from './common/NotificationPanel.svelte';
import DockedSheet from './layout/DockedSheet.svelte';

vi.mock('svelte/motion', () => ({ prefersReducedMotion: { current: true } }));
// Run Svelte's actual fly/fade transitions against a jsdom Web Animations
// stand-in. Even a zero-duration outro can apply a final keyframe.
const durations: number[] = [];
Element.prototype.animate = (_, options) => {
	durations.push(Number(typeof options === 'number' ? options : options?.duration));
	const animation = { cancel() {}, finish() {}, currentTime: 0, onfinish: null as (() => void) | null };
	queueMicrotask(() => animation.onfinish?.());
	return animation as unknown as Animation;
};

afterEach(() => {
	cleanup();
	toastStore.clearAll();
	durations.length = 0;
});

function expectInstantTransitions() {
	expect(durations.length).toBeGreaterThan(0);
	expect(Math.max(...durations)).toBe(0);
}

it('shows and dismisses a toast without motion', async () => {
	const { container } = render(ToastContainer);
	toastStore.show('Saved', 'success');
	await tick();
	expect(container.querySelector('.toast')).toBeInTheDocument();
	toastStore.clearAll();
	await tick();
	expectInstantTransitions();
	expect(container.querySelector('.toast')).toBeNull();
});

it('opens and closes notifications without motion', async () => {
	const { rerender, queryByRole } = render(NotificationPanel, { visible: false, onclose: vi.fn() });
	await rerender({ visible: true });
	expect(queryByRole('dialog')).toHaveFocus();
	await rerender({ visible: false });
	expectInstantTransitions();
	expect(queryByRole('dialog')).toBeNull();
});

it('opens and closes a docked sheet without motion', async () => {
	const children = createRawSnippet(() => ({ render: () => '<p>Menu</p>' }));
	const { rerender, queryByRole } = render(DockedSheet, { open: false, onclose: vi.fn(), children });
	await rerender({ open: true });
	expect(queryByRole('dialog')).toBeInTheDocument();
	await rerender({ open: false });
	expectInstantTransitions();
	expect(queryByRole('dialog')).toBeNull();
});
