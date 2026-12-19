// Observe the app's decision before stopping jsdom from following the link.
export function intercepted(link: Element, init: MouseEventInit = {}) {
	let prevented = false;
	document.addEventListener('click', event => {
		prevented = event.defaultPrevented;
		event.preventDefault();
	}, { once: true });
	link.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, ...init }));
	return prevented;
}
