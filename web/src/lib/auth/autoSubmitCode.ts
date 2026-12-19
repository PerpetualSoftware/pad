export function isCompleteNumericCode(value: string): boolean {
	return /^\d{6}$/.test(value.trim());
}

export function autoSubmitCode(node: HTMLInputElement, enabled: boolean = true) {
	// A wrong code stays in the field. Don't let repeated input events start a submit loop.
	let lastSubmitted = '';

	function onInput() {
		if (node.disabled) return;
		const code = node.value.trim();
		if (!isCompleteNumericCode(code)) {
			lastSubmitted = '';
			return;
		}
		if (code === lastSubmitted) return;
		lastSubmitted = code;
		node.form?.requestSubmit();
	}

	function update(enabled: boolean) {
		// The page clears the field when it switches modes, without an input event, so start fresh.
		lastSubmitted = '';
		if (enabled) node.addEventListener('input', onInput);
		else node.removeEventListener('input', onInput);
	}

	update(enabled);
	return {
		update,
		destroy() {
			node.removeEventListener('input', onInput);
		},
	};
}
