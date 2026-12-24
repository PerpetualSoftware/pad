// Where a portaled menu lands on a phone whose clock covers the top of the page.
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { cleanup, render, screen, waitFor } from '@testing-library/svelte';
import { createRawSnippet } from 'svelte';
import Menu from './Menu.svelte';

const children = createRawSnippet(() => ({ render: () => '<button role="menuitem">One</button>' }));
let trigger: HTMLButtonElement;

function open(at: number, panel: number, fullHeight: boolean) {
	vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockReturnValue(panel);
	trigger.getBoundingClientRect = () => ({ left: 200, right: 244, top: at, bottom: at + 44 }) as DOMRect;
	render(Menu, { open: true, onclose: () => {}, trigger, mode: 'portal', fullHeight, children });
	return screen.getByRole('menu');
}
const top = (menu: HTMLElement, px: number) => waitFor(() => expect(menu.style.top).toBe(`${px}px`));

beforeEach(() => {
	vi.stubGlobal('innerHeight', 700);
	document.documentElement.style.setProperty('--safe-top', '62px');
	trigger = document.body.appendChild(document.createElement('button'));
});
afterEach(() => {
	cleanup();
	trigger.remove();
	document.documentElement.style.removeProperty('--safe-top');
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

it('opens above only where the clock leaves room', async () => {
	await top(open(400, 300, false), 94);
	cleanup();
	await top(open(400, 360, false), 450);
});

it('keeps every row of a full-height menu between the clock and the bottom', async () => {
	await top(open(400, 360, true), 332);
	cleanup();
	await top(open(400, 690, true), 70);
});
