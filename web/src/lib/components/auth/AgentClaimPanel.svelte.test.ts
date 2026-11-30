import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import AgentClaimPanel from './AgentClaimPanel.svelte';

const lookup = {
 kind: 'agent_claim' as const,
 agent_name: '<img src=x onerror=alert(1)>Pad Security', workspace_name: '<b>Pad</b>',
 item_count: 4, created_at: '2026-11-01T00:00:00Z', expires_at: '2026-12-01T00:00:00Z',
 paused_playbooks: 2, paused_conventions: 3, collections_reset: 1
};
afterEach(cleanup);
it('shows agent-chosen names as labelled text, never markup or headings', () => {
 const {container} = render(AgentClaimPanel, {lookup, busy:false, onclaim:vi.fn(), oncancel:vi.fn()});
 expect(screen.getByText(lookup.agent_name).tagName).toBe('DD');
 expect(screen.getByText(lookup.workspace_name).tagName).toBe('DD');
 expect(container.querySelector('img,b')).toBeNull();
 expect(screen.getByText('Workspace name (chosen by the agent)')).toBeTruthy();
 expect(screen.getByText('Agent name (chosen by the agent)')).toBeTruthy();
 for (const heading of screen.getAllByRole('heading')) {
  expect(heading.textContent).not.toContain(lookup.agent_name);
  expect(heading.textContent).not.toContain(lookup.workspace_name);
 }
});
it('keeps access by default and submits the explicit checkbox choice', async () => {
 const onclaim=vi.fn();render(AgentClaimPanel,{lookup,busy:false,onclaim,oncancel:vi.fn()});
 const checkbox=screen.getByRole('checkbox',{name:'Keep the agent connected to this workspace only. It will act as you inside this workspace, including inviting people and sharing.'});
 expect(checkbox).toBeChecked();
 await fireEvent.click(screen.getByRole('button',{name:'Claim'}));expect(onclaim).toHaveBeenLastCalledWith(true);
 await fireEvent.click(checkbox);
 await fireEvent.click(screen.getByRole('button',{name:'Claim'}));expect(onclaim).toHaveBeenLastCalledWith(false);
});
it('reports final-ruling pause and collection reset counts', () => {
 render(AgentClaimPanel,{lookup,busy:false,onclaim:vi.fn(),oncancel:vi.fn()});
 expect(screen.getByText('Paused until you turn them back on: 3 conventions, 2 playbooks. Boot settings removed from 1 collection.')).toBeTruthy();
});
it.each([
 [0, 2, 0, 'Paused until you turn them back on: 2 playbooks.'],
 [1, 0, 0, 'Paused until you turn them back on: 1 convention.'],
 [0, 1, 3, 'Paused until you turn them back on: 1 playbook. Boot settings removed from 3 collections.'],
 [0, 0, 2, 'Boot settings removed from 2 collections.']
])('reports only non-zero counts for %i conventions, %i playbooks, %i collections', (paused_conventions, paused_playbooks, collections_reset, text) => {
 render(AgentClaimPanel,{lookup:{...lookup,paused_conventions,paused_playbooks,collections_reset},busy:false,onclaim:vi.fn(),oncancel:vi.fn()});
 expect(screen.getByText(text, {selector:'p'}).textContent).toBe(text);
 expect(screen.queryByText(/\b0 (conventions?|playbooks?|collections?)\b/)).toBeNull();
});
it('omits the pause line when nothing changes', () => {
 render(AgentClaimPanel,{lookup:{...lookup,paused_playbooks:0,paused_conventions:0,collections_reset:0},busy:false,onclaim:vi.fn(),oncancel:vi.fn()});
 expect(screen.queryByText(/Paused until/)).toBeNull();
});
