<script lang="ts">
	import { api } from '#lib/api/client.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { toastStore } from '#lib/stores/toast.svelte.ts';
	import { copyToClipboard } from '#lib/utils/clipboard.ts';
	import Modal from '#lib/components/common/Modal.svelte';
	import type { CollectionGrant, ItemGrant, ShareLink } from '#lib/types/index.ts';

	interface Props {
		wsSlug: string;
		type: 'collection' | 'item';
		targetSlug: string;
		targetName: string;
		open: boolean;
	}

	let { wsSlug, type, targetSlug, targetName, open = $bindable() }: Props = $props();

	let grants = $state<(CollectionGrant | ItemGrant)[]>([]);
	let loadingGrants = $state(false);
	let loadError = $state('');

	let email = $state('');
	let permission = $state('view');
	let sharing = $state(false);
	let shareError = $state('');

	let revokingId = $state<string | null>(null);

	// Share links state
	let shareLinks = $state<ShareLink[]>([]);
	let loadingLinks = $state(false);
	let linksError = $state('');
	let creatingLink = $state(false);
	let newlyCreatedLinkId = $state<string | null>(null);
	let deletingLinkId = $state<string | null>(null);

	// TASK-2193: revoking a grant or a share link used to be one click on a
	// small ×, with no way back (a link's token is shown once, so a revoked
	// link cannot be recreated identically). The × now asks first, in the
	// row, naming what goes. In the row rather than a second modal, since
	// this dialog is one.
	let confirmRevoke = $state<{ kind: 'grant' | 'link'; id: string } | null>(null);

	// Track previous open state to detect open transitions. This is a PLAIN
	// variable (not $state) on purpose: it's only read/written inside the
	// effect below for edge-detection. Making it $state turned the effect
	// into a self-invalidating loop (it writes a state it reads), which in a
	// production build silently wedges Svelte's effect scheduler on close.
	let prevOpen = false;

	// Which open of the dialog a request belongs to. PLAIN for the same reason
	// as prevOpen. The dialog stays mounted between opens and can reopen for
	// another target, so state that belongs to an open must not be written by
	// a response from an earlier one (BUG-4893): a loaded list, the form,
	// inline errors and busy flags. Each handler captures `gen` before its
	// await and gates those on `gen === openGen`. What the server did is not
	// open-scoped: a revoke or delete still filters by id, a share or a created
	// link (with its one-time token) is listed while the dialog shows the
	// target it was made for (currentTargetKey), and toasts (global) still
	// report the outcome.
	let openGen = 0;

	// What a request was made for. Slugs repeat across workspaces (every
	// workspace can have a `tasks` collection), so the workspace is part of it.
	function currentTargetKey(): string {
		return `${wsSlug}\u0000${type}\u0000${targetSlug}`;
	}

	$effect.pre(() => {
		if (open && !prevOpen) {
			openGen += 1;
			// Reset form state on open
			email = '';
			permission = 'view';
			shareError = '';
			newlyCreatedLinkId = null;
			confirmRevoke = null;
			// A request still in flight from an earlier open must not leave this
			// open's buttons reading "Sharing..." or "Creating..." until it ends.
			sharing = false;
			creatingLink = false;
			revokingId = null;
			deletingLinkId = null;
			loadGrants();
			loadShareLinks();
		}
		prevOpen = open;
	});

	async function loadGrants() {
		// IDENTITY fence (BUG-3105). This file had NO fence of any kind before —
		// not an epoch, not a generation counter, not even a captured slug; every
		// handler read the live props at request time and committed whatever came
		// back. Grants are an access-control list, so painting one identity's list
		// into the next identity's dialog is the sharpest version of this bug.
		const isSameIdentity = authStore.identityFence();
		const gen = openGen;
		loadingGrants = true;
		loadError = '';
		try {
			// Into a LOCAL first, then fence, then commit. `grants = await …`
			// writes at the await itself, so a check after that statement is
			// already too late — the state it guards has landed.
			const loaded =
				type === 'collection'
					? await api.grants.listCollectionGrants(wsSlug, targetSlug)
					: await api.grants.listItemGrants(wsSlug, targetSlug);
			if (!isSameIdentity() || gen !== openGen) return;
			grants = loaded ?? [];
		} catch (e: any) {
			if (!isSameIdentity() || gen !== openGen) return;
			loadError = e.message ?? 'Failed to load grants';
			grants = [];
		} finally {
			if (gen === openGen) loadingGrants = false;
		}
	}

	// A list response never carries the one-time token (the server only stores
	// its hash), so preserve any locally created token-bearing links when the
	// list response lands or fails. loadShareLinks clears the list when it
	// starts, list responses from an earlier open are dropped (openGen), and a
	// create lists its link only while the dialog shows the target it was
	// minted for, so every token-bearing link here belongs to this target.
	function mergeLoadedShareLinks(current: ShareLink[], loaded: ShareLink[]): ShareLink[] {
		const tokenById = new Map<string, ShareLink>();
		for (const link of current) {
			if (link.token) {
				tokenById.set(link.id, link);
			}
		}
		if (tokenById.size === 0) return loaded;

		const loadedIds = new Set(loaded.map((link) => link.id));
		const localOnly = current.filter((link) => Boolean(link.token) && !loadedIds.has(link.id));
		const mergedLoaded = loaded.map((link) => tokenById.get(link.id) ?? link);
		return [...localOnly, ...mergedLoaded];
	}

	async function loadShareLinks() {
		// IDENTITY fence (BUG-3105). A share link carries a bearer token; the
		// dialog renders a freshly minted one under "copy it now, it is only
		// shown once". Rendering that to whoever happens to be signed in when the
		// response lands is the worst commit in this file.
		const isSameIdentity = authStore.identityFence();
		const gen = openGen;
		shareLinks = [];
		loadingLinks = true;
		linksError = '';
		try {
			const loaded =
				type === 'collection'
					? await api.shareLinks.listCollectionShareLinks(wsSlug, targetSlug)
					: await api.shareLinks.listItemShareLinks(wsSlug, targetSlug);
			if (!isSameIdentity() || gen !== openGen) return;
			shareLinks = mergeLoadedShareLinks(shareLinks, loaded ?? []);
		} catch (e: any) {
			if (!isSameIdentity() || gen !== openGen) return;
			linksError = e.message ?? 'Failed to load share links';
			shareLinks = mergeLoadedShareLinks(shareLinks, []);
		} finally {
			if (gen === openGen) loadingLinks = false;
		}
	}

	async function handleCreateShareLink() {
		if (creatingLink) return;
		// IDENTITY fence (BUG-3105). The POST is issued before any await here, so
		// it cannot be mis-issued; what this guards is the COMMIT — a bearer
		// token minted for THIS identity, rendered once, must not land in the
		// next identity's dialog.
		const isSameIdentity = authStore.identityFence();
		const gen = openGen;
		const createdFor = currentTargetKey();
		creatingLink = true;
		try {
			const newLink: ShareLink =
				type === 'collection'
					? await api.shareLinks.createCollectionShareLink(wsSlug, targetSlug)
					: await api.shareLinks.createItemShareLink(wsSlug, targetSlug);
			if (!isSameIdentity()) return;
			// The link exists either way. Its one-time token may be shown only
			// for the target it was minted for: after a reopen on another target
			// it is listed there (token hidden, revocable) the next time that
			// target opens, and the toast says it was created.
			if (currentTargetKey() === createdFor) {
				const rest = shareLinks.filter((l) => l.id !== newLink.id);
				shareLinks = [newLink, ...rest];
				newlyCreatedLinkId = newLink.id;
			}
			toastStore.show('Share link created', 'success');
		} catch (e: any) {
			// No link exists, and toasts are global: report it across a reopen.
			if (!isSameIdentity()) return;
			toastStore.show(e.message ?? 'Failed to create share link', 'error');
		} finally {
			if (gen === openGen) creatingLink = false;
		}
	}

	async function handleDeleteShareLink(linkId: string) {
		if (deletingLinkId) return;
		// IDENTITY fence (BUG-3105).
		const isSameIdentity = authStore.identityFence();
		const gen = openGen;
		deletingLinkId = linkId;
		try {
			await api.shareLinks.deleteShareLink(wsSlug, linkId);
			if (!isSameIdentity()) return;
			shareLinks = shareLinks.filter((l) => l.id !== linkId);
			if (newlyCreatedLinkId === linkId) {
				newlyCreatedLinkId = null;
			}
			toastStore.show('Share link revoked', 'success');
		} catch (e: any) {
			if (!isSameIdentity()) return;
			toastStore.show(e.message ?? 'Failed to revoke share link', 'error');
		} finally {
			// The commit above filters by id, harmless across opens; only the
			// busy flag must not clear a delete started in a later open.
			if (gen === openGen) deletingLinkId = null;
		}
	}

	function getShareLinkUrl(link: ShareLink): string {
		if (link.url) return link.url;
		if (link.token) {
			const origin = typeof window !== 'undefined' ? window.location.origin : '';
			return `${origin}/s/${link.token}`;
		}
		return '';
	}

	async function handleCopyLink(text: string) {
		const success = await copyToClipboard(text);
		if (success) {
			toastStore.show('Link copied to clipboard', 'success');
		} else {
			toastStore.show('Failed to copy link', 'error');
		}
	}

	async function handleShare() {
		const trimmed = email.trim();
		if (!trimmed || sharing) return;
		// IDENTITY fence (BUG-3105). Four commits follow the await — the grant
		// list, the email input, the permission select and a toast. Clearing the
		// input under a DIFFERENT user is the visible half; appending a grant to
		// a list that identity may not be allowed to see is the other.
		const isSameIdentity = authStore.identityFence();
		const gen = openGen;
		const sharedFor = currentTargetKey();
		sharing = true;
		shareError = '';
		try {
			const newGrant: CollectionGrant | ItemGrant =
				type === 'collection'
					? await api.grants.createCollectionGrant(wsSlug, targetSlug, trimmed, permission)
					: await api.grants.createItemGrant(wsSlug, targetSlug, trimmed, permission);
			if (!isSameIdentity()) return;
			// The grant exists on the server whichever open is showing now. A
			// reopen on the SAME target lists it; one on another target must
			// not. The reopen's own list load may already hold it, so append
			// by id only once.
			if (
				currentTargetKey() === sharedFor &&
				!grants.some((g) => g.id === newGrant.id)
			) {
				grants = [...grants, newGrant];
			}
			// The form belongs to the open that filled it.
			if (gen === openGen) {
				email = '';
				permission = 'view';
			}
			toastStore.show(`Shared with ${trimmed}`, 'success');
		} catch (e: any) {
			if (!isSameIdentity()) return;
			const message = e.message ?? 'Failed to share';
			// Inline under the form for this open; a toast once the dialog
			// has reopened, so the failure is still reported.
			if (gen === openGen) shareError = message;
			else toastStore.show(message, 'error');
		} finally {
			if (gen === openGen) sharing = false;
		}
	}

	async function handleRevoke(grantId: string) {
		if (revokingId) return;
		// IDENTITY fence (BUG-3105).
		const isSameIdentity = authStore.identityFence();
		const gen = openGen;
		revokingId = grantId;
		try {
			if (type === 'collection') {
				await api.grants.deleteCollectionGrant(wsSlug, targetSlug, grantId);
			} else {
				await api.grants.deleteItemGrant(wsSlug, targetSlug, grantId);
			}
			if (!isSameIdentity()) return;
			// Across a reopen too: grant ids are unique, so this removes
			// nothing on another target, and on the same target the grant is
			// gone from the server. The toasts are global, so a reopen must
			// not swallow them, least of all a failed revoke.
			grants = grants.filter((g) => g.id !== grantId);
			toastStore.show('Direct share removed', 'success');
		} catch (e: any) {
			if (!isSameIdentity()) return;
			toastStore.show(e.message ?? 'Failed to remove the direct share', 'error');
		} finally {
			// Only the busy flag belongs to the open that set it.
			if (gen === openGen) revokingId = null;
		}
	}

	function handleShareKeydown(e: KeyboardEvent) {
		if (e.key === 'Enter' && email.trim()) {
			e.preventDefault();
			handleShare();
		}
	}

	function formatPermission(perm: string): string {
		return perm === 'edit' ? 'Can edit' : 'Can view';
	}

	function grantDisplayName(grant: CollectionGrant | ItemGrant): string {
		if (grant.user_name) return grant.user_name;
		if (grant.user_email) return grant.user_email;
		return grant.user_id;
	}

	function grantDisplayEmail(grant: CollectionGrant | ItemGrant): string | null {
		if (grant.user_name && grant.user_email) return grant.user_email;
		return null;
	}

	function formatDate(dateStr: string): string {
		return new Date(dateStr).toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' });
	}
</script>

<Modal open={open} onclose={() => (open = false)} labelledby="share-dialog-title" maxWidth="480px">
	<div class="modal-header">
		<h2 id="share-dialog-title">Share {targetName}</h2>
		<button class="close-btn" type="button" aria-label="Close" onclick={() => (open = false)}>&#10005;</button>
	</div>

	<div class="modal-body">
				<!-- Add people section -->
				<div class="add-section">
					<span class="section-label">Add people</span>
					<!-- TASK-2255 (C60): a grant is not a membership. -->
					<p class="grant-note">
						Shares only this {type}: they can open it without joining the workspace. To give someone the whole workspace, invite them from Workspace settings.
					</p>
					<div class="add-row">
						<input aria-label="Email address"
							class="email-input"
							type="email"
							placeholder="Email address"
							bind:value={email}
							onkeydown={handleShareKeydown}
							disabled={sharing}
						/>
						<select aria-label="Permission" class="permission-select" bind:value={permission} disabled={sharing}>
							<option value="view">Can view</option>
							<option value="edit">Can edit</option>
						</select>
						<button
							class="share-btn"
							type="button"
							onclick={handleShare}
							disabled={!email.trim() || sharing}
						>
							{sharing ? 'Sharing...' : 'Share'}
						</button>
					</div>
					{#if shareError}
						<div class="error-msg">{shareError}</div>
					{/if}
				</div>

				<!-- Current grants -->
				<div class="grants-section">
					<span class="section-label">Direct shares</span>

					{#if loadingGrants}
						<div class="grants-loading">Loading...</div>
					{:else if loadError}
						<div class="error-msg">{loadError}</div>
					{:else if grants.length === 0}
						<div class="grants-empty">No direct shares yet.</div>
					{:else}
						<div class="grants-list">
							{#each grants as grant (grant.id)}
								{@const confirming = confirmRevoke?.kind === 'grant' && confirmRevoke.id === grant.id}
								<div class="grant-row" class:confirming>
									<div class="grant-user">
										<span class="grant-name">{grantDisplayName(grant)}</span>
										{#if grantDisplayEmail(grant)}
											<span class="grant-email">{grantDisplayEmail(grant)}</span>
										{/if}
									</div>
									<div class="grant-actions">
										<span class="permission-badge">{formatPermission(grant.permission)}</span>
										{#if !confirming}
											<button
												class="revoke-btn"
												type="button"
												title="Remove direct share"
												aria-label="Remove direct share with {grantDisplayName(grant)}"
												onclick={() => (confirmRevoke = { kind: 'grant', id: grant.id })}
												disabled={revokingId === grant.id}
											>
												{revokingId === grant.id ? '...' : '\u00D7'}
											</button>
										{/if}
									</div>
									{#if confirming}
										<!-- Permission falls back from item grant to collection grant to
										     membership, so removing this share need not end the access. -->
										<div class="revoke-confirm grant-confirm" role="group" aria-label="Confirm removing the direct share">
											<span class="revoke-confirm-text">
												Remove this direct share with {grantDisplayName(grant)}?
												{type === 'item'
													? 'Access through the collection or workspace may still apply, including editing.'
													: 'Access through the workspace or a share on a single item may still apply, including editing.'}
											</span>
											<span class="grant-confirm-buttons">
												<button
													class="revoke-confirm-yes"
													type="button"
													onclick={() => {
														confirmRevoke = null;
														void handleRevoke(grant.id);
													}}>Remove share</button
												>
												<button class="revoke-confirm-no" type="button" onclick={() => (confirmRevoke = null)}>Cancel</button>
											</span>
										</div>
									{/if}
								</div>
							{/each}
						</div>
					{/if}
				</div>

				<!-- Share links section -->
				<div class="share-links-section">
					<div class="share-links-header">
						<span class="section-label">Share links</span>
						<button
							class="create-link-btn"
							type="button"
							aria-describedby="share-dialog-link-note"
							onclick={handleCreateShareLink}
							disabled={creatingLink}
						>
							{creatingLink ? 'Creating...' : '+ Create public link'}
						</button>
					</div>
					<p class="grant-note" id="share-dialog-link-note">
						{type === 'collection'
							? "Anyone with a public link can read every item in this collection without signing in, except archived items. Filters don't limit what's shared."
							: 'Anyone with a public link can read this item without signing in.'}
					</p>

					<!-- BUG-4892: a link created while the list loads carries its one-time
					     token, so neither the loading text nor a load error may hide it. -->
					{#if linksError}
						<div class="error-msg">{linksError}</div>
					{/if}
					{#if shareLinks.length === 0}
						{#if loadingLinks}
							<div class="grants-loading">Loading...</div>
						{:else if !linksError}
							<div class="grants-empty">No share links yet.</div>
						{/if}
					{:else}
						<div class="share-links-list" class:after-error={Boolean(linksError)}>
							{#each shareLinks as link (link.id)}
								{@const linkUrl = getShareLinkUrl(link)}
								<div class="share-link-row" class:newly-created={link.id === newlyCreatedLinkId}>
									{#if link.id === newlyCreatedLinkId && linkUrl}
										<div class="new-link-highlight">
											<span class="new-link-label">Link created -- copy it now, the token is only shown once:</span>
											<div class="new-link-url-row">
												<input
													class="new-link-url"
													type="text"
													readonly
													value={linkUrl}
													onclick={(e) => (e.target as HTMLInputElement).select()}
												/>
												<button
													class="copy-btn"
													type="button"
													onclick={() => handleCopyLink(linkUrl)}
													title="Copy link"
												>
													Copy
												</button>
											</div>
										</div>
									{:else}
										<div class="link-info">
											<div class="link-url-display">
												{#if linkUrl}
													<span class="link-url-text">{linkUrl}</span>
													<button
														class="copy-btn-small"
														type="button"
														onclick={() => handleCopyLink(linkUrl)}
														title="Copy link"
													>
														<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
															<rect x="9" y="9" width="13" height="13" rx="2" ry="2"/>
															<path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/>
														</svg>
													</button>
												{:else}
													<span class="link-url-text link-url-hidden">Link token hidden</span>
												{/if}
											</div>
											<div class="link-meta">
												<span>{link.view_count} view{link.view_count !== 1 ? 's' : ''}</span>
												<span class="link-meta-sep">&middot;</span>
												<span>Created {formatDate(link.created_at)}</span>
												{#if link.require_auth}
													<span class="link-meta-sep">&middot;</span>
													<span class="link-auth-badge">Auth required</span>
												{/if}
											</div>
										</div>
									{/if}
									{#if confirmRevoke?.kind === 'link' && confirmRevoke.id === link.id}
										<span class="revoke-confirm" role="group" aria-label="Confirm revoking the share link">
											<span class="revoke-confirm-text">Revoke this link? Anyone using it loses access, and it can&rsquo;t be recreated.</span>
											<button
												class="revoke-confirm-yes"
												type="button"
												onclick={() => {
													confirmRevoke = null;
													void handleDeleteShareLink(link.id);
												}}>Revoke</button
											>
											<button class="revoke-confirm-no" type="button" onclick={() => (confirmRevoke = null)}>Cancel</button>
										</span>
									{:else}
										<button
											class="revoke-btn"
											type="button"
											title="Revoke share link"
											aria-label="Revoke share link"
											onclick={() => (confirmRevoke = { kind: 'link', id: link.id })}
											disabled={deletingLinkId === link.id}
										>
											{deletingLinkId === link.id ? '...' : '\u00D7'}
										</button>
									{/if}
								</div>
							{/each}
						</div>
					{/if}
				</div>
	</div>
</Modal>

<style>
	.modal-header {
		display: flex;
		align-items: center;
		justify-content: space-between;
		padding: var(--space-4) var(--space-5);
		border-bottom: 1px solid var(--border);
		flex-shrink: 0;
	}

	.modal-header h2 {
		margin: 0;
		font-size: 1.1em;
		font-weight: 600;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.close-btn {
		background: none;
		border: none;
		color: var(--text-muted);
		font-size: 1em;
		cursor: pointer;
		padding: var(--space-1);
		border-radius: var(--radius-sm);
		line-height: 1;
		flex-shrink: 0;
	}

	.close-btn:hover {
		color: var(--text-primary);
		background: var(--bg-hover);
	}

	.modal-body {
		padding: var(--space-5);
		display: flex;
		flex-direction: column;
		gap: var(--space-5);
		overflow-y: auto;
	}

	.grant-note {
		font-size: 0.8em;
		color: var(--text-secondary);
		margin: 2px 0 var(--space-2);
	}

	.section-label {
		display: block;
		font-size: 0.75em;
		font-weight: 600;
		text-transform: uppercase;
		letter-spacing: 0.05em;
		color: var(--text-muted);
		margin-bottom: var(--space-2);
	}

	/* Add people */
	.add-row {
		display: flex;
		gap: var(--space-2);
		align-items: center;
	}

	.email-input {
		flex: 1;
		padding: var(--space-2) var(--space-3);
		background: var(--bg-tertiary);
		border: 1px solid transparent;
		border-radius: var(--radius);
		font-size: 0.9em;
		color: var(--text-primary);
		min-width: 0;
	}

	.email-input:hover {
		border-color: var(--border);
	}

	.email-input:focus {
		border-color: var(--accent-blue);
	}

	.email-input::placeholder {
		color: var(--text-muted);
	}

	.permission-select {
		padding: var(--space-2) var(--space-3);
		background: var(--bg-tertiary);
		border: 1px solid transparent;
		border-radius: var(--radius);
		font-size: 0.85em;
		color: var(--text-primary);
		cursor: pointer;
		flex-shrink: 0;
	}

	.permission-select:hover {
		border-color: var(--border);
	}

	.permission-select:focus {
		border-color: var(--accent-blue);
	}

	.share-btn {
		padding: var(--space-2) var(--space-4);
		background: var(--accent-blue);
		border: none;
		border-radius: var(--radius);
		color: #fff;
		font-size: 0.85em;
		font-weight: 500;
		cursor: pointer;
		white-space: nowrap;
		flex-shrink: 0;
	}

	.share-btn:hover:not(:disabled) {
		filter: brightness(1.1);
	}

	.share-btn:disabled {
		opacity: 0.5;
		cursor: not-allowed;
	}

	.error-msg {
		margin-top: var(--space-2);
		padding: var(--space-2) var(--space-3);
		background: color-mix(in srgb, var(--accent-red) 12%, transparent);
		color: var(--accent-red);
		border-radius: var(--radius);
		font-size: 0.82em;
	}

	/* Grants list */
	.grants-loading,
	.grants-empty {
		font-size: 0.85em;
		color: var(--text-muted);
		padding: var(--space-3) 0;
	}

	.grants-list {
		display: flex;
		flex-direction: column;
		gap: var(--space-1);
	}

	.grant-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-3);
		padding: var(--space-2) var(--space-3);
		background: var(--bg-tertiary);
		border-radius: var(--radius);
	}

	.grant-user {
		display: flex;
		flex-direction: column;
		gap: 1px;
		min-width: 0;
	}

	.grant-name {
		font-size: 0.9em;
		font-weight: 500;
		color: var(--text-primary);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.grant-email {
		font-size: 0.78em;
		color: var(--text-muted);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.grant-actions {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		flex-shrink: 0;
	}

	.permission-badge {
		font-size: 0.75em;
		font-weight: 500;
		color: var(--text-secondary);
		background: var(--bg-secondary);
		padding: 2px 8px;
		border-radius: 999px;
		white-space: nowrap;
	}

	/* TASK-2193: the in-row revoke confirm. */
	.revoke-confirm {
		display: inline-flex;
		align-items: center;
		flex-wrap: wrap;
		justify-content: flex-end;
		gap: var(--space-2);
		font-size: 0.8rem;
	}
	.revoke-confirm-text {
		color: var(--text-secondary);
	}
	/* A grant's confirm takes its own line under the name and badge. The name
	   gets a zero basis so a long one truncates instead of wrapping the badge. */
	.grant-row.confirming {
		flex-wrap: wrap;
	}
	.grant-row.confirming .grant-user {
		flex: 1 1 0;
	}
	.grant-confirm {
		display: flex;
		flex: 1 1 100%;
		min-width: 0;
	}
	.grant-confirm .revoke-confirm-text {
		flex: 1 1 14rem;
		min-width: 0;
		text-align: left;
		overflow-wrap: anywhere;
	}
	.grant-confirm-buttons {
		display: flex;
		flex-wrap: wrap;
		justify-content: flex-end;
		gap: var(--space-2);
	}
	.revoke-confirm-yes,
	.revoke-confirm-no {
		padding: 2px var(--space-2);
		border-radius: var(--radius);
		border: 1px solid var(--border);
		background: var(--bg-secondary);
		color: var(--text-primary);
		font-size: 0.8rem;
		cursor: pointer;
	}
	.revoke-confirm-yes {
		border-color: var(--accent-red);
		color: var(--accent-red);
	}
	.revoke-btn {
		display: flex;
		align-items: center;
		justify-content: center;
		width: 24px;
		height: 24px;
		background: none;
		border: 1px solid transparent;
		border-radius: var(--radius-sm);
		color: var(--text-muted);
		cursor: pointer;
		font-size: 1.1em;
		line-height: 1;
		padding: 0;
	}

	.revoke-btn:hover:not(:disabled) {
		color: var(--accent-red);
		background: color-mix(in srgb, var(--accent-red) 10%, transparent);
		border-color: color-mix(in srgb, var(--accent-red) 20%, transparent);
	}

	.revoke-btn:disabled {
		opacity: 0.5;
		cursor: not-allowed;
	}

	/* Share links section */
	.share-links-section {
		border-top: 1px solid var(--border);
		padding-top: var(--space-4);
	}

	.share-links-header {
		display: flex;
		align-items: center;
		justify-content: space-between;
		margin-bottom: var(--space-2);
	}

	.share-links-header .section-label {
		margin-bottom: 0;
	}

	.create-link-btn {
		padding: var(--space-1) var(--space-3);
		background: none;
		border: 1px solid var(--border);
		border-radius: var(--radius);
		color: var(--text-secondary);
		font-size: 0.8em;
		font-weight: 500;
		cursor: pointer;
		white-space: nowrap;
	}

	.create-link-btn:hover:not(:disabled) {
		border-color: var(--accent-blue);
		color: var(--accent-blue);
	}

	.create-link-btn:disabled {
		opacity: 0.5;
		cursor: not-allowed;
	}

	.share-links-list {
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
	}

	.share-links-list.after-error {
		margin-top: var(--space-2);
	}

	.share-link-row {
		display: flex;
		align-items: flex-start;
		justify-content: space-between;
		gap: var(--space-2);
		padding: var(--space-3);
		background: var(--bg-tertiary);
		border-radius: var(--radius);
		border: 1px solid transparent;
	}

	.share-link-row.newly-created {
		border-color: var(--accent-blue);
		background: color-mix(in srgb, var(--accent-blue) 6%, var(--bg-tertiary));
	}

	/* Newly created link highlight */
	.new-link-highlight {
		flex: 1;
		min-width: 0;
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
	}

	.new-link-label {
		font-size: 0.78em;
		font-weight: 600;
		color: var(--accent-blue);
	}

	.new-link-url-row {
		display: flex;
		gap: var(--space-2);
		align-items: center;
	}

	.new-link-url {
		flex: 1;
		padding: var(--space-2) var(--space-3);
		background: var(--bg-primary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		font-size: 0.82em;
		font-family: var(--font-mono);
		color: var(--text-primary);
		min-width: 0;
	}

	.new-link-url:focus {
		border-color: var(--accent-blue);
	}

	.copy-btn {
		padding: var(--space-2) var(--space-3);
		background: var(--accent-blue);
		border: none;
		border-radius: var(--radius);
		color: #fff;
		font-size: 0.82em;
		font-weight: 500;
		cursor: pointer;
		white-space: nowrap;
		flex-shrink: 0;
	}

	.copy-btn:hover {
		filter: brightness(1.1);
	}

	/* Existing link info */
	.link-info {
		flex: 1;
		min-width: 0;
		display: flex;
		flex-direction: column;
		gap: 3px;
	}

	.link-url-display {
		display: flex;
		align-items: center;
		gap: var(--space-1);
	}

	.link-url-text {
		font-size: 0.82em;
		font-family: var(--font-mono);
		color: var(--text-primary);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
		min-width: 0;
	}

	.link-url-hidden {
		color: var(--text-muted);
		font-family: var(--font-ui);
		font-style: italic;
	}

	.copy-btn-small {
		display: flex;
		align-items: center;
		justify-content: center;
		background: none;
		border: none;
		color: var(--text-muted);
		cursor: pointer;
		padding: 2px;
		border-radius: var(--radius-sm);
		flex-shrink: 0;
	}

	.copy-btn-small:hover {
		color: var(--accent-blue);
		background: var(--bg-hover);
	}

	.link-meta {
		display: flex;
		align-items: center;
		gap: var(--space-1);
		font-size: 0.75em;
		color: var(--text-muted);
		flex-wrap: wrap;
	}

	.link-meta-sep {
		color: var(--border);
	}

	.link-auth-badge {
		color: var(--accent-amber);
	}

	@media (max-width: 480px) {
		.add-row {
			flex-wrap: wrap;
		}

		.email-input {
			flex: 1 1 100%;
		}

		.new-link-url-row {
			flex-wrap: wrap;
		}

		.new-link-url {
			flex: 1 1 100%;
		}
	}
</style>
