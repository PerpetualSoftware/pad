// A permanent tabindex would make blank clicks focus main instead of the body.
export function focusMain(main: HTMLElement | null, options?: FocusOptions) {
	if (!main) return;
	main.tabIndex = -1;
	main.focus(options);
	const clear = () => main.removeAttribute('tabindex');
	if (document.activeElement === main) main.addEventListener('blur', clear, { once: true });
	else clear();
}
