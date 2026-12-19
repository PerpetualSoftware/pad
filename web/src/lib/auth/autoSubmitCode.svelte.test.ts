import { afterEach, describe, expect, it, vi } from 'vitest';
import { autoSubmitCode } from './autoSubmitCode';

function setup(enabled?: boolean, initialValue = '') {
	const form = document.createElement('form');
	const input = document.createElement('input');
	input.value = initialValue;
	form.append(input);
	document.body.append(form);
	const requestSubmit = vi.spyOn(form, 'requestSubmit').mockImplementation(() => {});
	const action = autoSubmitCode(input, enabled);

	function enter(value: string) {
		input.value = value;
		input.dispatchEvent(new Event('input', { bubbles: true }));
	}

	return { input, requestSubmit, action, enter };
}

afterEach(() => {
	document.body.replaceChildren();
});

describe('autoSubmitCode', () => {
	it('submits only when the sixth digit is typed', () => {
		const { enter, requestSubmit } = setup();
		for (let length = 1; length <= 5; length++) {
			enter('123456'.slice(0, length));
		}
		expect(requestSubmit).not.toHaveBeenCalled();
		enter('123456');
		expect(requestSubmit).toHaveBeenCalledTimes(1);
	});

	it('submits the same code again after being turned off and on (leaving recovery mode)', () => {
		const { enter, input, action, requestSubmit } = setup();
		enter('123456');
		expect(requestSubmit).toHaveBeenCalledTimes(1);
		action.update(false);
		input.value = '';
		action.update(true);
		enter('123456');
		expect(requestSubmit).toHaveBeenCalledTimes(2);
	});

	it('submits a pasted code in one input event', () => {
		const { enter, requestSubmit } = setup();
		enter('123456');
		expect(requestSubmit).toHaveBeenCalledTimes(1);
	});

	it('leaves recovery codes for manual submission', () => {
		const { enter, requestSubmit } = setup();
		enter('ABCDEFGH234567JK');
		expect(requestSubmit).not.toHaveBeenCalled();
	});

	it('ignores input while the field is disabled', () => {
		const { input, enter, requestSubmit } = setup();
		input.disabled = true;
		enter('123456');
		expect(requestSubmit).not.toHaveBeenCalled();
	});

	it('allows the same code again only after an edit breaks the six-digit match', () => {
		const { enter, requestSubmit } = setup();
		enter('123456');
		enter('123456');
		enter(' 123456 ');
		expect(requestSubmit).toHaveBeenCalledTimes(1);
		enter('12345');
		expect(requestSubmit).toHaveBeenCalledTimes(1);
		enter('123456');
		expect(requestSubmit).toHaveBeenCalledTimes(2);
	});

	it('submits a different complete code on replacement', () => {
		const { enter, requestSubmit } = setup();
		enter('123456');
		enter(' 654321 ');
		expect(requestSubmit).toHaveBeenCalledTimes(2);
	});

	it('only listens for input while enabled', () => {
		const { action, enter, requestSubmit } = setup(false);
		enter('123456');
		action.update(true);
		expect(requestSubmit).not.toHaveBeenCalled();
		enter('123456');
		expect(requestSubmit).toHaveBeenCalledTimes(1);
		action.update(false);
		enter('654321');
		expect(requestSubmit).toHaveBeenCalledTimes(1);
	});

	it('ignores mount, programmatic changes, focus, and blur', () => {
		const { input, requestSubmit } = setup(true, '123456');
		input.value = '654321';
		input.focus();
		input.blur();
		expect(requestSubmit).not.toHaveBeenCalled();
	});

	it('stops listening after destroy', () => {
		const { action, enter, requestSubmit } = setup();
		action.destroy();
		enter('123456');
		expect(requestSubmit).not.toHaveBeenCalled();
	});
});
