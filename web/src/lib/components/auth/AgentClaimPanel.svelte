<script lang="ts">
 import type { AgentClaimLookup } from '#lib/types/index.ts';
 let { lookup, busy, onclaim, oncancel }: {
  lookup: AgentClaimLookup; busy: boolean; onclaim: (keep: boolean) => void; oncancel: () => void;
 } = $props();
 let keep = $state(true);
 const pauseLine = $derived.by(() => {
  const paused = [];
  if (lookup.paused_conventions > 0) paused.push(`${lookup.paused_conventions} convention${lookup.paused_conventions === 1 ? '' : 's'}`);
  if (lookup.paused_playbooks > 0) paused.push(`${lookup.paused_playbooks} playbook${lookup.paused_playbooks === 1 ? '' : 's'}`);
  const sentences = [];
  if (paused.length) sentences.push(`Paused until you turn them back on: ${paused.join(', ')}.`);
  if (lookup.collections_reset > 0) sentences.push(`Boot settings removed from ${lookup.collections_reset} collection${lookup.collections_reset === 1 ? '' : 's'}.`);
  return sentences.join(' ');
 });
</script>

<section class="claim-panel">
 <h2>Claim a workspace an agent made</h2>
 <dl>
  <dt>Workspace name (chosen by the agent)</dt>
  <dd class="agent-text">{lookup.workspace_name}</dd>
  <dt>Agent name (chosen by the agent)</dt>
  <dd class="agent-text">{lookup.agent_name}</dd>
  <dt>Items</dt><dd>{lookup.item_count} items</dd>
  <dt>Created</dt><dd><time datetime={lookup.created_at}>{new Date(lookup.created_at).toLocaleString()}</time></dd>
  <dt>Unclaimed until</dt><dd><time datetime={lookup.expires_at}>{new Date(lookup.expires_at).toLocaleString()}</time></dd>
 </dl>
 <p>Only claim a workspace if you asked an agent to make it for you.</p>
 {#if lookup.paused_conventions + lookup.paused_playbooks + lookup.collections_reset > 0}
  <p>{pauseLine}</p>
 {/if}
 <label class="keep"><input type="checkbox" bind:checked={keep} disabled={busy} />
  <span>Keep the agent connected to this workspace only. It will act as you inside this workspace, including inviting people and sharing.</span>
 </label>
 <p class="detail">The agent's token will act as you in this workspace and nowhere else. Untick to disconnect it.</p>
 <div class="actions">
  <button type="button" class="secondary" disabled={busy} onclick={oncancel}>Cancel</button>
  <button type="button" disabled={busy} onclick={() => onclaim(keep)}>Claim</button>
 </div>
</section>

<style>
 .claim-panel { text-align: left; margin-top: var(--space-5); }
 h2 { font-size: 1rem; margin-bottom: var(--space-4); }
 dl { padding: var(--space-3); border: 1px solid var(--border); border-radius: var(--radius); background: var(--bg-primary); }
 dt { color: var(--text-muted); font-size: .8rem; }
 dd { margin: var(--space-1) 0 var(--space-3); font-size: .9rem; }
 .agent-text { overflow-wrap: anywhere; font-family: var(--font-mono); }
 p { color: var(--text-secondary); font-size: .9rem; line-height: 1.5; margin: var(--space-4) 0; }
 .keep { display: flex; align-items: flex-start; gap: var(--space-2); font-size: .9rem; }
 input { margin-top: .2rem; }
 .detail { font-size: .8rem; }
 .actions { display: flex; gap: var(--space-3); }
 button { flex: 1; padding: var(--space-3) var(--space-4); border: none; border-radius: var(--radius); background: var(--accent-blue); color: #fff; font: inherit; cursor: pointer; }
 .secondary { background: var(--bg-primary); color: var(--text-primary); border: 1px solid var(--border); }
 button:disabled { opacity: .6; cursor: not-allowed; }
</style>
