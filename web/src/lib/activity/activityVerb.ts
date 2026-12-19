export function activityVerb(action: string): string {
	switch (action) {
		case 'created':
			return 'Created';
		case 'updated':
			return 'Updated';
		case 'archived':
			return 'Archived';
		case 'restored':
			return 'Restored';
		case 'moved':
			return 'Moved';
		case 'reordered':
			return 'Reordered';
		case 'field_changed':
			return 'Changed';
		default:
			return action;
	}
}
