/** Format a deadline in the browser's locale and time zone. */
export function when(iso: string, now: Date = new Date()): string {
	const date = new Date(iso);
	if (!Number.isFinite(date.getTime())) return '';
	const today = date.getFullYear() === now.getFullYear()
		&& date.getMonth() === now.getMonth() && date.getDate() === now.getDate();
	return new Intl.DateTimeFormat(undefined, {
		hour: 'numeric',
		minute: '2-digit',
		...(today ? {} : { month: 'short', day: 'numeric' } as const),
		...(date.getFullYear() === now.getFullYear() ? {} : { year: 'numeric' } as const),
	}).format(date);
}

export function blockedReasonText(reason?: string): string {
	switch (reason) {
		case 'needs_edit_permission':
			return 'You need edit access to this item to restore it';
		case 'needs_editor_role':
			return 'Only workspace editors can restore unattached files';
		default:
			return "You can't restore this file";
	}
}
