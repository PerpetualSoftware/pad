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
 expect(screen.getByText('Paused until you turn them back on: 3 conventions, 2 playbooks. Boot settings removed from 1 collections.')).toBeTruthy();
});
it('omits the pause line when nothing changes', () => {
 render(AgentClaimPanel,{lookup:{...lookup,paused_playbooks:0,paused_conventions:0,collections_reset:0},busy:false,onclaim:vi.fn(),oncancel:vi.fn()});
 expect(screen.queryByText(/Paused until/)).toBeNull();
});
