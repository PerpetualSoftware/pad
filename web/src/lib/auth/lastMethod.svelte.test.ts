import { afterEach, expect, it } from 'vitest';
import { clearLastAuthMethod, getLastAuthMethod, recordAuthMethod } from './lastMethod';

afterEach(clearLastAuthMethod);

it('remembers Claude as the last sign-in method', () => {
	recordAuthMethod('claude');
	expect(getLastAuthMethod()?.method).toBe('claude');
});
