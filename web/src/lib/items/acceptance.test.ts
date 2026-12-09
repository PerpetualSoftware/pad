import { describe, expect, it } from 'vitest';
import { hasAcceptanceHeading } from './acceptance';

// The client-side reading of internal/acceptance/acceptance.go scan(): does the
// body carry an "Acceptance criteria" heading at all. It gates the
// verifications read (an item without the heading makes no request), so it
// must follow the Go rule rather than a looser one.

describe('hasAcceptanceHeading', () => {
	it.each([
		['## Acceptance criteria\n\n- AC-1: works', true],
		['# acceptance CRITERIA', true],
		['###### Acceptance criteria ###', true],
		['   ## Acceptance criteria', true],
		['Acceptance criteria\n===================\n\n- AC-1: x', true],
		['Acceptance criteria\n---\n\n- AC-1: x', true],
		['Intro\n\n## Goals\n\ntext\n\n### Acceptance criteria\n- AC-2: y', true],
	])('finds the heading in %j', (body, want) => {
		expect(hasAcceptanceHeading(body)).toBe(want);
	});

	it.each([
		['', false],
		['Acceptance criteria\n\n- AC-1: x', false],
		['## Acceptance criteria and more', false],
		['    ## Acceptance criteria', false],
		['```\n## Acceptance criteria\n```', false],
		['~~~~\n## Acceptance criteria\n~~~\n~~~~~', false],
		['- Acceptance criteria\n---', false],
		['  Acceptance criteria\n---', false],
		['#Acceptance criteria', false],
	])('finds no heading in %j', (body, want) => {
		expect(hasAcceptanceHeading(body)).toBe(want);
	});

	it('a heading after a closed fence counts', () => {
		expect(hasAcceptanceHeading('```go\nx\n```\n## Acceptance criteria')).toBe(true);
	});

	it('CRLF bodies read the same', () => {
		expect(hasAcceptanceHeading('Intro\r\n\r\n## Acceptance criteria\r\n- AC-1: x')).toBe(true);
	});
});
