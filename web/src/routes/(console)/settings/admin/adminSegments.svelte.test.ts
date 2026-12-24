import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, render, screen } from '@testing-library/svelte';
import { createRawSnippet } from 'svelte';

const h = vi.hoisted(() => ({ user: { role: 'admin' }, stats: { cloud_mode: true, users: 2, workspaces: 3, users_by_plan: {} }, loadStats: vi.fn(), url: new URL('https://pad.test/settings/admin/instance') }));
vi.mock('#lib/stores/auth.svelte.ts', () => ({ authStore: h }));
vi.mock('#lib/stores/admin.svelte.ts', () => ({ adminStore: h }));
vi.mock('$app/state', () => ({ page: h }));
import Admin from './+layout.svelte';
const children = createRawSnippet(() => ({ render: () => '<div>Admin content</div>' }));
afterEach(cleanup);
const items = [['Users', ''], ['Analytics', '/analytics'], ['Invitations', '/invitations'], ['Support access', '/support-access'], ['Audit log', '/audit-log'], ['MCP audit', '/mcp-audit'], ['Billing', '/billing'], ['Instance', '/instance']];
it.each(items)('renders admin segments and marks %s', (name, suffix) => {
 h.stats.cloud_mode = true; h.url = new URL('https://pad.test/settings/admin' + suffix);
 render(Admin, { children });
 expect(screen.getAllByRole('link').map(link => link.textContent?.trim())).toEqual(items.map(([label]) => label));
 for (const [label, route] of items) expect(screen.getByRole('link', { name: label })).toHaveAttribute('href', '/settings/admin' + route);
 expect(screen.getByRole('link', { name })).toHaveAttribute('aria-current', 'page');
 expect(document.querySelectorAll('[aria-current="page"]')).toHaveLength(1);
});
it('shows Analytics after Users and hides Billing on self-host', () => {
 h.stats.cloud_mode = false;
 render(Admin, { children });
 expect(screen.getByRole('link', { name: 'Users' }).nextElementSibling).toBe(screen.getByRole('link', { name: 'Analytics' }));
 expect(screen.queryByRole('link', { name: 'Billing' })).toBeNull();
});
