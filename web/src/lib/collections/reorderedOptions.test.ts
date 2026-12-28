import { expect, it } from 'vitest';
import { reorderedOptions } from './reorderedOptions';

it('keeps the new order of the declared options and drops every other group', () => {
	expect(reorderedOptions(['open', 'done'], ['done', 'stray', 'open', ''])).toEqual(['done', 'open']);
});
