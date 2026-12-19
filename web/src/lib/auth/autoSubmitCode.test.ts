import { describe, expect, it } from 'vitest';
import { isCompleteNumericCode } from './autoSubmitCode';

describe('isCompleteNumericCode', () => {
	it.each([
		['123456', true],
		[' 123456 ', true],
		['12345', false],
		['1234567', false],
		['12345a', false],
		['ABCDEFGH234567JK', false],
		['', false],
		['123 456', false],
	])('checks %j', (value, expected) => {
		expect(isCompleteNumericCode(value)).toBe(expected);
	});
});
