import { workspaceStore } from '$lib/stores/workspace.svelte';

export function storeWorkspaceName(slug: string, owner?: string): string {
	const matches = workspaceStore.workspaces.filter((w) => w.slug === slug);
	const workspace = owner
		? matches.find((w) => w.owner_username === owner) ?? matches.find((w) => !w.owner_username)
		: matches[0];
	return workspace?.name || slug;
}
