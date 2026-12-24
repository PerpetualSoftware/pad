<script lang="ts">
 import { onMount } from 'svelte';
 import { goto } from '$app/navigation';
 import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
 import AgentClaimPanel from '#lib/components/auth/AgentClaimPanel.svelte';
 import { page } from '$app/state';
 import { api } from '#lib/api/client.ts';
 import { authStore } from '#lib/stores/auth.svelte.ts';
 import VerifyEmailBanner from '#lib/components/VerifyEmailBanner.svelte';
 import type { ActivationLookup } from '#lib/types/index.ts';
 import { requestedLine } from '../auth/cli/[code]/cliAuthContext';
 import { activateFailure, activationLoginURL, type ActivateFailureState } from './activateState';

 let code = $state('');
 let lookedUpCode = $state('');
 let request = $state<ActivationLookup | null>(null);
 let status = $state<'loading' | 'input' | 'pending' | 'approved' | 'denied' | ActivateFailureState>('loading');
 let error = $state('');
 let busy = $state(false);
 const claiming = $derived(status === 'pending' && request?.kind === 'agent_claim');

 onMount(async () => {
  code = page.url.searchParams.get('code') ?? '';
  try { await authStore.load(); status = 'input'; }
  catch (err) { fail(err); }
 });

 function fail(err: unknown) {
  const failure = activateFailure(err);
  status = failure.state;
  error = failure.message;
  request = null;
 }
 function editCode() {
  request = null;
  status = 'input';
  error = '';
 }
 async function lookup() {
  if (busy) return;
  busy = true;
  error = '';
  request = null;
  try {
   const result = await api.activate.lookup(code);
   lookedUpCode = code;
   request = result;
   status = 'pending';
  } catch (err) { fail(err); }
  finally { busy = false; }
 }
 async function claim(keep: boolean) {
  if (busy || request?.kind !== 'agent_claim') return;
  busy = true;
  try {
   const result = await api.activate.claim({code: lookedUpCode, keep_agent_access: keep});
   await workspaceStore.loadAll();
   await goto(result.workspace_path);
  } catch (err) { fail(err); }
  finally { busy = false; }
 }
 async function decide(action: 'approve' | 'deny') {
  if (busy || status !== 'pending' || request?.kind !== 'cli_login') return;
  busy = true;
  error = '';
  try {
   await api.activate[action](lookedUpCode);
   status = action === 'approve' ? 'approved' : 'denied';
   request = null;
  } catch (err) { fail(err); }
  finally { busy = false; }
 }
</script>

<svelte:head><title>{claiming ? 'Claim a workspace · Pad' : 'Activate CLI sign-in · Pad'}</title></svelte:head>

<div class="login-page">
 <div class="login-card">
  <h1 class="logo">Pad</h1>
  <h2>{request?.kind === 'agent_claim' ? 'Claim a workspace' : 'Authorize CLI session'}</h2>
  {#if status === 'loading'}
   <p>Loading...</p>
  {:else if !authStore.authenticated}
   <p>Sign in to approve the code shown in your terminal.</p>
   <a class="primary-link" href={activationLoginURL(code)}>Sign in</a>
  {:else if status === 'approved'}
   <p class="success-message" role="status">You can return to your terminal</p>
  {:else if status === 'denied'}
   <p class="success-message" role="status">Sign-in denied. The terminal that asked will stop waiting.</p>
  {:else}
   <p class="account">{claiming ? 'Claiming as' : 'Signing in as'} {authStore.user?.username} ({authStore.user?.email})</p>
   <form onsubmit={(event) => { event.preventDefault(); void lookup(); }}>
    <label for="device-code">Code from your terminal</label>
    <input id="device-code" bind:value={code} oninput={editCode} disabled={busy} autocomplete="off" autocapitalize="characters" spellcheck="false" placeholder="XXXX-XXXX or XXXX-XXXX-XXXX" />
    <button type="submit" disabled={busy || !code.trim()}>{busy ? 'Please wait...' : 'Look up'}</button>
   </form>
   {#if error}<p class="error" role="alert">{error}</p>{/if}
   {#if status === 'email_not_verified'}<VerifyEmailBanner />{/if}
   {#if status === 'pending' && request?.kind === 'agent_claim'}
    <AgentClaimPanel lookup={request} {busy} onclaim={claim} oncancel={() => goto('/')} />
   {:else if status === 'pending' && request?.kind === 'cli_login'}
    <div class="request-context">
     <p>{requestedLine(request.created_at, request.requester_ip)}</p>
     <p>Created: <time datetime={request.created_at}>{new Date(request.created_at).toLocaleString()}</time></p>
     {#if request.requester_user_agent}
      <p class="agent-text">{request.requester_user_agent}</p>
      <p class="agent-label">reported by the requester</p>
     {/if}
    </div>
    <p class="warning">Only approve a sign-in you started yourself</p>
    <div class="actions">
     <button type="button" class="deny" disabled={busy} onclick={() => decide('deny')}>Deny</button>
     <button type="button" disabled={busy} onclick={() => decide('approve')}>Approve</button>
    </div>
   {/if}
  {/if}
 </div>
</div>

<style>
 .login-page { display: flex; align-items: center; justify-content: center; min-height: 100vh; background: var(--bg-primary); padding: var(--space-4); }
 .login-card { width: 100%; max-width: 400px; background: var(--bg-secondary); border: 1px solid var(--border); border-radius: var(--radius-lg); padding: var(--space-10) var(--space-8); text-align: center; }
 .logo { font-size: 2rem; font-weight: 700; color: var(--text-primary); letter-spacing: -0.02em; margin-bottom: var(--space-2); }
 h2 { font-size: 1rem; margin-bottom: var(--space-6); }
 p { color: var(--text-secondary); font-size: .9rem; line-height: 1.5; margin-bottom: var(--space-4); }
 .account { overflow-wrap: anywhere; }
 form { display: flex; flex-direction: column; gap: var(--space-3); text-align: left; }
 label { font-size: .85rem; }
 input { width: 100%; padding: var(--space-3); background: var(--bg-primary); color: var(--text-primary); border: 1px solid var(--border); border-radius: var(--radius); font-family: var(--font-mono); text-transform: uppercase; }
 button, .primary-link { display: block; width: 100%; padding: var(--space-3) var(--space-4); background: var(--accent-blue); color: #fff; border: none; border-radius: var(--radius); font-size: .95rem; font-weight: 500; font-family: var(--font-ui); cursor: pointer; text-decoration: none; }
 button:disabled { opacity: .6; cursor: not-allowed; }
 .request-context { text-align: left; margin: var(--space-5) 0; padding: var(--space-3); background: var(--bg-primary); border: 1px solid var(--border); border-radius: var(--radius); }
 .request-context p { font-size: .8rem; margin: 0; }
 .agent-text { overflow-wrap: anywhere; font-family: var(--font-mono); }
 .agent-label { font-style: italic; color: var(--text-muted); }
 .warning { color: var(--text-primary); font-weight: 500; text-align: left; }
 .actions { display: flex; gap: var(--space-3); }
 .deny { background: var(--bg-primary); color: var(--text-primary); border: 1px solid var(--border); }
 .error { color: var(--accent-red); margin-top: var(--space-4); text-align: left; }
</style>
