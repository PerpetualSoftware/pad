<script lang="ts">
 import { onMount } from 'svelte';
 import { page } from '$app/state';
 import { goto } from '$app/navigation';
 import { api, PadApiError } from '#lib/api/client.ts';
 import { authStore } from '#lib/stores/auth.svelte.ts';
 import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
 import AgentClaimPanel from '#lib/components/auth/AgentClaimPanel.svelte';
 import VerifyEmailBanner from '#lib/components/VerifyEmailBanner.svelte';
 import type { AgentClaimLookup } from '#lib/types/index.ts';
 import { claimFailure } from '../../activate/activateState';

 let loading = $state(true);
 let busy = $state(false);
 let lookup = $state<AgentClaimLookup | null>(null);
 let error = $state('');
 const token = $derived(page.params.token ?? '');
 const redirect = $derived(encodeURIComponent(`/claim/${token}`));
 const unverifiedCloud = $derived(authStore.cloudMode && !authStore.emailVerified);
 function fail(err: unknown) {
  const result = claimFailure(err);
  error = result.message; lookup = null;
 }
 async function withCsrfRetry<T>(fn: () => Promise<T>): Promise<T> {
  try {
   return await fn();
  } catch (err) {
   if (err instanceof PadApiError && err.code === 'csrf_error') {
    return await fn();
   }
   throw err;
  }
 }
 onMount(async () => {
  try {
   await authStore.load();
   if (authStore.authenticated) lookup = await withCsrfRetry(() => api.activate.lookupClaim(token));
  } catch (err) { fail(err); }
  finally { loading = false; }
 });
 async function claim(keep: boolean) {
  if (busy) return;
  busy = true;
  try {
   const result = await withCsrfRetry(() => api.activate.claim({claim_token: token, keep_agent_access: keep}));
   await workspaceStore.loadAll();
   await goto(result.workspace_path);
  } catch (err) { fail(err); }
  finally { busy = false; }
 }
</script>

<svelte:head><title>Claim a workspace · Pad</title></svelte:head>
<div class="login-page">
 <div class="login-card">
  <h1 class="logo">Pad</h1>
  {#if loading}<p>Loading...</p>
  {:else if !authStore.authenticated}
   <h2>Claim a workspace</h2>
   <p>Sign in or create an account to claim this workspace.</p>
   <a href={`/login?redirect=${redirect}`}>Sign in</a>
   <a href={`/register?redirect=${redirect}`}>Create an account</a>
  {:else}
   <p class="account">Claiming as {authStore.user?.username} ({authStore.user?.email})</p>
   <VerifyEmailBanner />
   {#if lookup && unverifiedCloud}
    <p class="unverified-notice" role="status">
     You can claim now. Until you verify {authStore.user?.email}, this workspace is read-only for you and your agent: no edits, invites, sharing or new tokens. Verify to keep it: if this address is later claimed from its inbox or a Google/GitHub sign-in before you verify, the workspace is moved to trash.
    </p>
   {/if}
   {#if lookup}<AgentClaimPanel {lookup} {busy} onclaim={claim} oncancel={() => goto('/')} />{/if}
  {/if}
  {#if error}<p class="error" role="alert">{error}</p>{/if}
 </div>
</div>
<style>
 .login-page { display: flex; align-items: center; justify-content: center; min-height: 100vh; background: var(--bg-primary); padding: var(--space-4); }
 .login-card { width: 100%; max-width: 440px; background: var(--bg-secondary); border: 1px solid var(--border); border-radius: var(--radius-lg); padding: var(--space-10) var(--space-8); text-align: center; }
 .logo { font-size: 2rem; font-weight: 700; color: var(--text-primary); letter-spacing: -.02em; margin-bottom: var(--space-2); }
 h2 { font-size: 1rem; margin-bottom: var(--space-6); }
 p { color: var(--text-secondary); font-size: .9rem; line-height: 1.5; margin-bottom: var(--space-4); }
 .account { overflow-wrap: anywhere; }
 .unverified-notice { text-align: left; padding: var(--space-3); margin: var(--space-4) 0; background: var(--bg-primary); border: 1px solid var(--border); border-radius: var(--radius); font-size: .85rem; }
 a { display: block; padding: var(--space-3); color: var(--accent-blue); }
 .error { color: var(--accent-red); text-align: left; }
</style>
