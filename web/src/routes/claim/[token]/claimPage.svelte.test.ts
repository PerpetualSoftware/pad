import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import {cleanup, fireEvent, render, screen, waitFor} from '@testing-library/svelte';
import {page} from '$app/state';
const mock=vi.hoisted(()=>({
 auth:{authenticated:true,cloudMode:true,emailVerified:true,user:{username:'u',email:'u@example.test'},load:vi.fn(async()=>{})},
 lookup:vi.fn(),claim:vi.fn(),resend:vi.fn(async()=>{}),reload:vi.fn(async()=>{}),goto:vi.fn(async()=>{})
}));
vi.mock('#lib/stores/auth.svelte.ts',()=>({authStore:mock.auth}));
vi.mock('#lib/stores/workspace.svelte.ts',()=>({workspaceStore:{loadAll:mock.reload}}));
vi.mock('#lib/api/client.ts',async(importOriginal)=>{
 const actual=await importOriginal<typeof import('#lib/api/client.ts')>();
 return {...actual,api:{...actual.api,auth:{...actual.api.auth,resendVerification:mock.resend},activate:{lookupClaim:mock.lookup,claim:mock.claim}}};
});
vi.mock('$app/navigation',()=>({goto:mock.goto}));
import {PadApiError} from '#lib/api/client.ts';
import ClaimPage from './+page.svelte';
const token='a'.repeat(43);
beforeEach(()=>{
 mock.auth.load.mockReset().mockResolvedValue(undefined);
 mock.lookup.mockReset();
 mock.claim.mockReset();
 mock.resend.mockReset().mockResolvedValue(undefined);
 mock.reload.mockReset().mockResolvedValue(undefined);
 mock.goto.mockReset().mockResolvedValue(undefined);
 mock.auth.authenticated=true;
 mock.auth.cloudMode=true;
 mock.auth.emailVerified=true;
 mock.auth.user={username:'u',email:'u@example.test'};
 page.params.token=token;
 mock.lookup.mockResolvedValue({kind:'agent_claim',agent_name:'Agent',workspace_name:'Workspace',item_count:1,created_at:'2026-11-01',expires_at:'2026-12-01',paused_conventions:0,paused_playbooks:0,collections_reset:0});
 mock.claim.mockResolvedValue({workspace_path:'/u/ws'});
});
afterEach(cleanup);
it('signed out: keeps the claim redirect and makes no lookup',async()=>{
 mock.auth.authenticated=false;render(ClaimPage);
 await screen.findByText('Sign in or create an account to claim this workspace.');
 expect(mock.lookup).not.toHaveBeenCalled();
 expect(screen.getByRole('link',{name:'Sign in'})).toHaveAttribute('href',`/login?redirect=%2Fclaim%2F${token}`);
 expect(screen.getByRole('link',{name:'Create an account'})).toHaveAttribute('href',`/register?redirect=%2Fclaim%2F${token}`);
});
it('looks up once and reloads workspaces before navigating after claim',async()=>{
 render(ClaimPage);await screen.findByRole('button',{name:'Claim'});
 expect(mock.lookup).toHaveBeenCalledExactlyOnceWith(token);
 await fireEvent.click(screen.getByRole('button',{name:'Claim'}));
 await waitFor(()=>expect(mock.goto).toHaveBeenCalledWith('/u/ws'));
 expect(mock.claim).toHaveBeenCalledWith({claim_token:token,keep_agent_access:true});
 expect(mock.reload).toHaveBeenCalledOnce();
 expect(mock.reload.mock.invocationCallOrder[0]).toBeLessThan(mock.goto.mock.invocationCallOrder[0]);
});
it('shows the claim-link invalid message on code_not_found',async()=>{
 mock.lookup.mockRejectedValue(new PadApiError({code:'code_not_found',message:'That code is not valid or has expired'}));render(ClaimPage);
 expect(await screen.findByText('This claim link is no longer valid: it expired, was used, or was replaced by a newer link. Ask your agent for a fresh one.')).toBeTruthy();
 expect(mock.lookup).toHaveBeenCalledTimes(1);
});
it('shows the server plan-limit message',async()=>{
 mock.lookup.mockRejectedValue({code:'plan_limit_exceeded',message:'Workspace cap reached. Nothing was claimed.'});render(ClaimPage);
 expect(await screen.findByText('Workspace cap reached. Nothing was claimed.')).toBeTruthy();
});
it('unverified cloud user sees the notice, verify banner, and claim panel',async()=>{
 mock.auth.cloudMode=true;mock.auth.emailVerified=false;
 render(ClaimPage);
 expect(await screen.findByRole('button',{name:'Claim'})).toBeTruthy();
 expect(screen.getByText('You can claim now. Until you verify u@example.test, this workspace is read-only for you and your agent: no edits, invites, sharing or new tokens. Verify to keep it: if this address is later claimed from its inbox or a Google/GitHub sign-in before you verify, the workspace is moved to trash.')).toBeTruthy();
 expect(screen.getByText('Verify your email to create and share. Check your inbox for the confirmation link.')).toBeTruthy();
});
it('verified cloud user does not see the unverified notice or verify banner',async()=>{
 mock.auth.cloudMode=true;mock.auth.emailVerified=true;
 render(ClaimPage);
 expect(await screen.findByRole('button',{name:'Claim'})).toBeTruthy();
 expect(screen.queryByText(/You can claim now\./)).toBeNull();
 expect(screen.queryByText(/Verify your email to create and share\./)).toBeNull();
});
it('retries lookupClaim once on csrf_error and succeeds',async()=>{
 mock.lookup
  .mockRejectedValueOnce(new PadApiError({code:'csrf_error',message:'Missing CSRF token'}))
  .mockResolvedValueOnce({kind:'agent_claim',agent_name:'Agent',workspace_name:'Workspace',item_count:1,created_at:'2026-11-01',expires_at:'2026-12-01',paused_conventions:0,paused_playbooks:0,collections_reset:0});
 render(ClaimPage);
 expect(await screen.findByRole('button',{name:'Claim'})).toBeTruthy();
 expect(mock.lookup).toHaveBeenCalledTimes(2);
 expect(screen.queryByRole('alert')).toBeNull();
});
it('retries claim once on csrf_error and succeeds',async()=>{
 mock.claim
  .mockRejectedValueOnce(new PadApiError({code:'csrf_error',message:'Missing CSRF token'}))
  .mockResolvedValueOnce({workspace_path:'/u/ws'});
 render(ClaimPage);
 await fireEvent.click(await screen.findByRole('button',{name:'Claim'}));
 await waitFor(()=>expect(mock.goto).toHaveBeenCalledWith('/u/ws'));
 expect(mock.claim).toHaveBeenCalledTimes(2);
});
it('shows a second consecutive csrf_error on lookupClaim without retrying further',async()=>{
 mock.lookup
  .mockRejectedValueOnce(new PadApiError({code:'csrf_error',message:'Missing CSRF token'}))
  .mockRejectedValueOnce(new PadApiError({code:'csrf_error',message:'Missing CSRF token'}));
 render(ClaimPage);
 expect(await screen.findByRole('alert')).toHaveTextContent('Missing CSRF token');
 expect(mock.lookup).toHaveBeenCalledTimes(2);
});
it('shows a second consecutive csrf_error on claim without retrying further',async()=>{
 mock.claim
  .mockRejectedValueOnce(new PadApiError({code:'csrf_error',message:'Missing CSRF token'}))
  .mockRejectedValueOnce(new PadApiError({code:'csrf_error',message:'Missing CSRF token'}));
 render(ClaimPage);
 await fireEvent.click(await screen.findByRole('button',{name:'Claim'}));
 expect(await screen.findByRole('alert')).toHaveTextContent('Missing CSRF token');
 expect(mock.claim).toHaveBeenCalledTimes(2);
 expect(mock.goto).not.toHaveBeenCalled();
});
