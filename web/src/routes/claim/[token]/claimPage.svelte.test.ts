import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import {cleanup, fireEvent, render, screen, waitFor} from '@testing-library/svelte';
import {page} from '$app/state';
const mock=vi.hoisted(()=>({
 auth:{authenticated:true,user:{username:'u',email:'u@example.test'},load:vi.fn(async()=>{})},
 lookup:vi.fn(),claim:vi.fn(),reload:vi.fn(async()=>{}),goto:vi.fn(async()=>{})
}));
vi.mock('$lib/stores/auth.svelte',()=>({authStore:mock.auth}));
vi.mock('$lib/stores/workspace.svelte',()=>({workspaceStore:{loadAll:mock.reload}}));
vi.mock('$lib/api/client',()=>({api:{activate:{lookupClaim:mock.lookup,claim:mock.claim}}}));
vi.mock('$app/navigation',()=>({goto:mock.goto}));
import ClaimPage from './+page.svelte';
const token='a'.repeat(43);
beforeEach(()=>{
 vi.clearAllMocks();mock.auth.authenticated=true;page.params.token=token;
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
it('shows the uniform 404 message',async()=>{
 mock.lookup.mockRejectedValue({code:'code_not_found'});render(ClaimPage);
 expect(await screen.findByText('That code is not valid or has expired')).toBeTruthy();
});
it('shows the server plan-limit message',async()=>{
 mock.lookup.mockRejectedValue({code:'plan_limit_exceeded',message:'Workspace cap reached. Nothing was claimed.'});render(ClaimPage);
 expect(await screen.findByText('Workspace cap reached. Nothing was claimed.')).toBeTruthy();
});
