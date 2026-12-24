import {afterEach,beforeEach,expect,it,vi} from 'vitest';
import {cleanup,fireEvent,render,screen,waitFor} from '@testing-library/svelte';
const mock=vi.hoisted(()=>({lookup:vi.fn(),claim:vi.fn(),goto:vi.fn(async()=>{}),reload:vi.fn(async()=>{})}));
vi.mock('#lib/stores/auth.svelte.ts',()=>({authStore:{authenticated:true,user:{username:'u',email:'u@example.test'},load:async()=>{}}}));
vi.mock('#lib/stores/workspace.svelte.ts',()=>({workspaceStore:{loadAll:mock.reload}}));
vi.mock('#lib/api/client.ts',()=>({api:{activate:{lookup:mock.lookup,claim:mock.claim}}}));
vi.mock('$app/navigation',()=>({goto:mock.goto}));
import ActivatePage from './+page.svelte';
beforeEach(()=>{
 vi.clearAllMocks();mock.lookup.mockResolvedValue({kind:'agent_claim',agent_name:'Agent',workspace_name:'Workspace',item_count:1,created_at:'2026-11-01',expires_at:'2026-12-01',paused_conventions:0,paused_playbooks:0,collections_reset:0});mock.claim.mockResolvedValue({workspace_path:'/u/ws'});
});
afterEach(cleanup);
it('shows sign-in wording before lookup',async()=>{
 render(ActivatePage);
 expect(await screen.findByText('Signing in as u (u@example.test)',{selector:'.account'})).toBeTruthy();
 await waitFor(()=>expect(document.title).toBe('Activate CLI sign-in · Pad'));
});
it('shows claim account wording and title after an agent claim lookup',async()=>{
 render(ActivatePage);
 const input=await screen.findByLabelText('Code from your terminal');
 await fireEvent.input(input,{target:{value:'BCDF-GHJK-LMNP'}});
 await fireEvent.click(screen.getByRole('button',{name:'Look up'}));
 expect(await screen.findByText('Claiming as u (u@example.test)',{selector:'.account'})).toBeTruthy();
 expect(screen.queryByText(/Signing in as/)).toBeNull();
 await waitFor(()=>expect(document.title).toBe('Claim a workspace · Pad'));
});
it('keeps sign-in account wording and title after a CLI login lookup',async()=>{
 mock.lookup.mockResolvedValueOnce({kind:'cli_login',created_at:'2026-11-01T00:00:00Z',expires_at:'2026-11-01T00:20:00Z',requester_ip:'',requester_user_agent:''});
 render(ActivatePage);
 const input=await screen.findByLabelText('Code from your terminal');
 await fireEvent.input(input,{target:{value:'BCDF-GHJK'}});
 await fireEvent.click(screen.getByRole('button',{name:'Look up'}));
 await screen.findByRole('button',{name:'Approve'});
 expect(screen.getByText('Signing in as u (u@example.test)',{selector:'.account'})).toBeTruthy();
 await waitFor(()=>expect(document.title).toBe('Activate CLI sign-in · Pad'));
});
it('renders the claim panel and submits the looked-up code, without an Approve button',async()=>{
 render(ActivatePage);
 const input=await screen.findByLabelText('Code from your terminal');
 await fireEvent.input(input,{target:{value:'BCDF-GHJK-LMNP'}});
 await fireEvent.click(screen.getByRole('button',{name:'Look up'}));
 await screen.findByRole('button',{name:'Claim'});
 expect(screen.queryByRole('button',{name:'Approve'})).toBeNull();
 expect(screen.getByRole('heading',{name:'Claim a workspace an agent made'})).toBeTruthy();
 await fireEvent.click(screen.getByRole('button',{name:'Claim'}));
 await waitFor(()=>expect(mock.claim).toHaveBeenCalledWith({code:'BCDF-GHJK-LMNP',keep_agent_access:true}));
 await waitFor(()=>expect(mock.goto).toHaveBeenCalledWith('/u/ws'));
});
