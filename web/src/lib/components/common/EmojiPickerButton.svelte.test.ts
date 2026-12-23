// TASK-5298: the trigger shows only an emoji, so it carries a spoken name.
import { afterEach, expect, it } from 'vitest';
import { cleanup, render, screen } from '@testing-library/svelte';
import EmojiPickerButton from './EmojiPickerButton.svelte';

afterEach(cleanup);

it('says what the trigger does, and which emoji is set', async () => {
	const view = render(EmojiPickerButton, { props: { value: '' } });
	expect(screen.getByRole('button', { name: 'Choose an emoji' })).toHaveTextContent('⚡');
	await view.rerender({ value: '🚀' });
	expect(screen.getByRole('button', { name: 'Change emoji, now 🚀' })).toHaveTextContent('🚀');
});
