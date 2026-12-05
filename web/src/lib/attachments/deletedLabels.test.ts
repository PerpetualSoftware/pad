import { describe, it, expect } from 'vitest';
import { when, blockedReasonText } from './deletedLabels';

describe('deleted attachment labels', () => {
 const now = new Date(2026, 11, 5, 10);
 it.each([
  [new Date(2026, 11, 5, 15), { hour: 'numeric', minute: '2-digit' }],
  [new Date(2026, 11, 9, 15), { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' }],
  [new Date(2027, 0, 9, 15), { year: 'numeric', month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' }],
 ] as [Date, Intl.DateTimeFormatOptions][])('formats %s in the browser locale and zone', (date, options) => {
  expect(when(date.toISOString(), now)).toBe(new Intl.DateTimeFormat(undefined, options).format(date));
 });
 it('omits invalid timestamps', () => expect(when('invalid', now)).toBe(''));
 it.each([
  ['needs_edit_permission', 'You need edit access to this item to restore it'],
  ['needs_editor_role', 'Only workspace editors can restore unattached files'],
  [undefined, "You can't restore this file"],
  ['unknown', "You can't restore this file"],
 ])('explains %s', (reason, expected) => expect(blockedReasonText(reason)).toBe(expected));
});
