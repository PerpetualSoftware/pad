import { describe, expect, it } from 'vitest';
import { activateFailure, activationLoginURL, claimFailure } from './activateState';

describe('activation state', () => {
 it('keeps a prefilled code in the sign-in return URL', () => {
  expect(activationLoginURL('BCDF-GHJK')).toBe('/login?redirect=%2Factivate%3Fcode%3DBCDF-GHJK');
  expect(activationLoginURL('')).toBe('/login?redirect=%2Factivate');
 });
 it.each(['code_not_found', 'rate_limited', 'email_not_verified'])('handles %s without authorizing', (code) => {
  const result = activateFailure({ code, status: code === 'rate_limited' ? 429 : 403 });
  expect(result.state).toBe(code);
  expect(result.message).toBeTruthy();
 });
 it('gives the exact expired-code message', () => {
  expect(activateFailure({code:'code_not_found',status:404}).message).toBe('That code is not valid or has expired');
 });
 it('keeps other failures recoverable', () => {
  expect(activateFailure(new Error('Offline'))).toEqual({state:'error',message:'Offline'});
 });
});

describe('claim failure', () => {
 it('gives the claim-link invalid message for code_not_found', () => {
  expect(claimFailure({ code: 'code_not_found', status: 404 })).toEqual({
   state: 'code_not_found',
   message: 'This claim link is no longer valid: it expired, was used, or was replaced by a newer link. Ask your agent for a fresh one.'
  });
 });
 it('defers all other failures to activateFailure', () => {
  const cases = [
   { code: 'rate_limited', status: 429 },
   { code: 'plan_limit_exceeded', message: 'Nothing was claimed.' },
   { code: 'session_required', status: 401 },
   { code: 'email_not_verified', status: 403 },
   new Error('Offline')
  ];
  for (const err of cases) {
   expect(claimFailure(err)).toEqual(activateFailure(err));
  }
 });
});

it('keeps the server plan-limit explanation', () => {
 expect(activateFailure({code:'plan_limit_exceeded',message:'Nothing was claimed.'})).toEqual({state:'plan_limit_exceeded',message:'Nothing was claimed.'});
});
it('recognizes a browser session refusal', () => {
 expect(activateFailure({code:'session_required'}).state).toBe('session_required');
});
