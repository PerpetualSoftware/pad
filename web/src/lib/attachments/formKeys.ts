/**
 * The keys a form in the attachment viewer takes for itself: Escape cancels it, and
 * Enter and Escape are left to an input method that is composing. Safari ends the
 * composition before this event and marks it only by keyCode 229, and would submit
 * the form on it. True when the key is dealt with.
 */
export function takeFormKey(e: KeyboardEvent, oncancel: () => void): boolean {
	if (e.isComposing || e.keyCode === 229) {
		if (e.key === 'Enter') e.preventDefault();
		if (e.key === 'Escape') e.stopPropagation();
		return true;
	}
	if (e.key !== 'Escape') return false;
	e.preventDefault();
	e.stopPropagation();
	oncancel();
	return true;
}
