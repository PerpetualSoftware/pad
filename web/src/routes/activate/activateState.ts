export type ActivateFailureState = 'code_not_found' | 'rate_limited' | 'email_not_verified' | 'plan_limit_exceeded' | 'session_required' | 'error';

export function activateFailure(error: unknown): { state: ActivateFailureState; message: string } {
 const code = error && typeof error === 'object' && 'code' in error ? error.code : '';
 const status = error && typeof error === 'object' && 'status' in error ? error.status : 0;
 if (code === 'plan_limit_exceeded') return { state: 'plan_limit_exceeded', message: error && typeof error === 'object' && 'message' in error && typeof error.message === 'string' ? error.message : 'Plan limit reached. Nothing was claimed.' };
 if (code === 'session_required') return { state: 'session_required', message: 'Sign in with a browser session to continue.' };
 if (code === 'code_not_found') return { state: 'code_not_found', message: 'That code is not valid or has expired' };
 if (code === 'rate_limited' || status === 429) return { state: 'rate_limited', message: 'Too many attempts. Please wait a minute and try again.' };
 if (code === 'email_not_verified') return { state: 'email_not_verified', message: 'Verify your email before approving a sign-in.' };
 return { state: 'error', message: error instanceof Error ? error.message : 'Something went wrong. Please try again.' };
}

export function claimFailure(error: unknown): { state: ActivateFailureState; message: string } {
 const code = error && typeof error === 'object' && 'code' in error ? error.code : '';
 if (code === 'code_not_found') {
  return {
   state: 'code_not_found',
   message: 'This claim link is no longer valid: it expired, was used, or was replaced by a newer link. Ask your agent for a fresh one.'
  };
 }
 return activateFailure(error);
}

export function activationLoginURL(code: string): string {
 const redirect = code ? `/activate?code=${encodeURIComponent(code)}` : '/activate';
 return `/login?redirect=${encodeURIComponent(redirect)}`;
}
