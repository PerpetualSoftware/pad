<script lang="ts">
	import { confirmSignOut, signOutLogout } from '#lib/stores/signOutGuard.svelte.ts';
	import { themeStore } from '#lib/stores/theme.svelte.ts';
	import { afterNavigate } from '$app/navigation';
	import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { api } from '#lib/api/client.ts';
	import { toastStore } from '#lib/stores/toast.svelte.ts';
	import { serverVersion } from '#lib/stores/serverVersion.svelte.ts';
	import { avatarColor, avatarInitial } from '#lib/utils/avatar.ts';
	import DockedSheet from '#lib/components/layout/DockedSheet.svelte';
	import UserMenuResources from '#lib/components/layout/UserMenuResources.svelte';
	import ConnectWorkspaceModal from '#lib/components/ConnectWorkspaceModal.svelte';
	import NotificationPanel from '#lib/components/common/NotificationPanel.svelte';
	import ChatLink from '#lib/components/chat/ChatLink.svelte';
	import UnreadBadge from '#lib/components/chat/UnreadBadge.svelte';
	import { padApp } from '#lib/stores/padApp.svelte.ts';
	import { tick } from 'svelte';

	let { open, onclose }: { open: boolean; onclose: () => void } = $props();

	let wsSlug = $derived(workspaceStore.currentMembership?.support_view ? undefined : workspaceStore.current?.slug);
	let userName = $derived(authStore.user?.name ?? '');
	let userEmail = $derived(authStore.user?.email ?? '');

	let connectOpen = $state(false);
	let notificationsOpen = $state(false);

	let currentTheme = $derived(themeStore.current);

	// Close on navigation (console links leave the workspace).
	afterNavigate((nav) => {
		if (nav.shallow) return;
		if (nav.type === 'enter') return;
		notificationsOpen = false;
		if (open) onclose();
	});

	$effect(() => {
		if (open) void serverVersion.load();
	});

	// The sheet returns focus to the avatar one tick after it closes. A surface that
	// opens after that (Notifications, Chat) does not lose its own focus to it, and
	// can return focus to the avatar too.
	async function closeSheet() {
		onclose();
		await tick();
		await tick();
	}

	// The app's own sheets, opened once this one is gone.
	async function openInApp(sheet: 'accounts' | 'share' | 'settings') {
		await closeSheet();
		padApp.open(sheet);
	}

	async function openNotifications() {
		await closeSheet();
		notificationsOpen = true;
	}

	async function handleLogout() {
		// BUG-3571: unsaved edits in an open item are asked about first.
		if (!(await confirmSignOut())) return;
		try {
			await signOutLogout(() => api.auth.logout());
			window.location.href = '/login';
		} catch {
			// Still signed in, and the helper has reset the discard: stay put.
			toastStore.show("Couldn't sign you out. Please try again.", 'error');
		}
	}
</script>

<DockedSheet {open} {onclose} label="Account">
	<div class="account">
		{#if authStore.user}
			<div class="profile">
				<span class="profile-avatar" style:background={avatarColor(userName || userEmail)}>
					{avatarInitial(userName || userEmail)}
				</span>
				<span class="profile-meta">
					<span class="profile-name">{userName}</span>
					<span class="profile-email">{userEmail}</span>
					<!-- The app's own bar used to say which server this is. -->
					{#if padApp.available}<span class="profile-email">{window.location.host}</span>{/if}
				</span>
			</div>

			<div class="rows">
				<!-- The phone's way into Chat; renders nothing while Chat is off. -->
				<ChatLink class="row" onclick={closeSheet}>
					{#snippet lead()}<span class="row-icon" aria-hidden="true">💬</span>{/snippet}
					{#snippet trail()}<span class="row-chev" aria-hidden="true">›</span>{/snippet}
				</ChatLink>

				<!-- What the phone app's own bar led to, when the page's bar is the only one. -->
				{#if padApp.available}
					<button class="row" type="button" onclick={() => openInApp('accounts')}>
						<span class="row-icon" aria-hidden="true">👥</span>
						<span class="row-label">Switch account or server</span><span class="row-chev" aria-hidden="true">›</span>
					</button>
					<button class="row" type="button" onclick={() => openInApp('share')}>
						<span class="row-icon" aria-hidden="true">🔗</span>
						<span class="row-label">Share this page</span><span class="row-chev" aria-hidden="true">›</span>
					</button>
					<button class="row" type="button" onclick={() => openInApp('settings')}>
						<span class="row-icon" aria-hidden="true">📱</span>
						<span class="row-label">App settings</span><span class="row-chev" aria-hidden="true">›</span>
					</button>
				{/if}

				<!-- Theme toggle -->
				<button class="row" type="button" onclick={themeStore.toggle}>
					<span class="row-icon" aria-hidden="true">{currentTheme === 'dark' ? '🌙' : '☀️'}</span>
					<span class="row-label">Dark mode</span>
					<span class="toggle" class:on={currentTheme === 'dark'} aria-hidden="true">
						<span class="knob"></span>
					</span>
				</button>

				<button
					class="row"
					type="button"
					aria-label={toastStore.unreadCount > 0 ? `Notifications, ${toastStore.unreadCount} unread` : 'Notifications'}
					onclick={openNotifications}
				>
					<span class="row-icon" aria-hidden="true">🔔</span>
					<span class="row-label">Notifications</span>
					<UnreadBadge count={toastStore.unreadCount} />
				</button>

				<a class="row" href="/settings" onclick={onclose}>
					<span class="row-icon" aria-hidden="true">⚙️</span>
					<span class="row-label">Settings</span><span class="row-chev" aria-hidden="true">›</span>
				</a>
				<div class="settings-shortcuts">
					<a href="/settings/account" onclick={onclose}>Account</a>
					{#if authStore.oauthAvailable}
						<a href="/settings/connected-apps" onclick={onclose}>Connected apps</a>
					{/if}
					<!-- Hidden in the mobile apps: no purchase path there (PLAN-3291 DR-3). -->
					{#if authStore.commerceAllowed}
						<a href="/settings/billing" onclick={onclose}>Billing</a>
					{/if}
					<a href="/settings/deleted-workspaces" onclick={onclose}>Deleted workspaces</a>
					{#if authStore.user?.role === 'admin'}
						<a href="/settings/admin" onclick={onclose}>Admin</a>
					{/if}
				</div>
				{#if wsSlug}
					<button
						class="row"
						type="button"
						onclick={() => {
							onclose();
							connectOpen = true;
						}}
					>
						<span class="row-icon" aria-hidden="true">🔌</span>
						<span class="row-label">Connect a project…</span>
					</button>
				{/if}
			</div>

			<!-- Resources (external links) -->
			<div class="resources user-dropdown">
				<UserMenuResources cloudMode={authStore.cloudMode} {onclose} />
			</div>

			<button class="row signout" type="button" onclick={handleLogout}>
				<span class="row-icon" aria-hidden="true">↩︎</span>
				<span class="row-label">Sign out</span>
			</button>
		{/if}
		{#if serverVersion.label}
			<p class="version">{serverVersion.label}</p>
		{/if}
	</div>
</DockedSheet>

<NotificationPanel visible={notificationsOpen} onclose={() => (notificationsOpen = false)} />

{#if wsSlug}
	<ConnectWorkspaceModal
		bind:open={connectOpen}
		serverUrl={typeof window !== 'undefined' ? window.location.origin : ''}
		workspaceSlug={wsSlug}
		workspaceName={workspaceStore.current?.name ?? ''}
		mcpPublicUrl={authStore.mcpPublicUrl}
		mcpAuth={authStore.mcpAuth}
	/>
{/if}

<style>
	.settings-shortcuts { display: flex; flex-wrap: wrap; gap: var(--space-2); padding: 0 var(--space-3) var(--space-3) 44px; }
	.settings-shortcuts a { border: 1px solid var(--border); border-radius: 99px; padding: var(--space-1) var(--space-3); font-size: .85em; color: var(--text-secondary); text-decoration: none; }
	.account {
		display: flex;
		flex-direction: column;
		padding: 0 var(--space-4) var(--space-2);
	}

	.profile {
		display: flex;
		align-items: center;
		gap: var(--space-3);
		padding: var(--space-2) var(--space-1) var(--space-4);
	}
	.profile-avatar {
		flex-shrink: 0;
		width: 44px;
		height: 44px;
		border-radius: 50%;
		display: flex;
		align-items: center;
		justify-content: center;
		color: #fff;
		font-weight: 700;
		font-size: 1.2em;
	}
	.profile-meta {
		display: flex;
		flex-direction: column;
		gap: 2px;
		min-width: 0;
	}
	.profile-name {
		font-weight: 600;
		color: var(--text-primary);
		font-size: 1.05em;
	}
	.profile-email {
		font-size: 0.82em;
		color: var(--text-muted);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.rows {
		display: flex;
		flex-direction: column;
		gap: 2px;
	}
	.row,
	.rows :global(.row) {
		display: flex;
		align-items: center;
		gap: var(--space-3);
		width: 100%;
		padding: var(--space-3);
		background: none;
		border: none;
		border-radius: var(--radius-sm);
		cursor: pointer;
		text-align: left;
		text-decoration: none;
		color: var(--text-secondary);
		font-size: 0.98em;
		font-family: var(--font-ui);
	}
	.row:hover,
	.rows :global(.row:hover) {
		background: var(--bg-hover);
		color: var(--text-primary);
	}
	.row-icon {
		font-size: 1.05em;
		width: 1.5em;
		text-align: center;
		flex-shrink: 0;
	}
	.row-label {
		flex: 1;
		min-width: 0;
	}
	.row-chev {
		color: var(--text-muted);
		font-size: 1.1em;
	}
	.signout {
		margin-top: var(--space-2);
		color: var(--accent-orange);
	}
	.signout:hover {
		color: var(--accent-orange);
		background: color-mix(in srgb, var(--accent-orange) 12%, transparent);
	}

	.version {
		margin: var(--space-2) 0 0;
		text-align: center;
		font-size: 0.75em;
		color: var(--text-muted);
		user-select: text;
	}

	/* Theme toggle pill */
	.toggle {
		flex-shrink: 0;
		width: 38px;
		height: 22px;
		border-radius: 999px;
		background: var(--border);
		position: relative;
		transition: background 0.15s ease;
	}
	.toggle.on {
		background: var(--accent-blue);
	}
	.knob {
		position: absolute;
		top: 2px;
		left: 2px;
		width: 18px;
		height: 18px;
		border-radius: 50%;
		background: #fff;
		transition: transform 0.15s ease;
	}
	.toggle.on .knob {
		transform: translateX(16px);
	}

	/* Resources — reuse UserMenuResources content, restyle to match the sheet. */
	.resources {
		margin-top: var(--space-2);
	}
	.resources :global(.dropdown-divider) {
		height: 1px;
		background: var(--border);
		margin: var(--space-2) 0;
	}
	.resources :global(.resources-label) {
		padding: var(--space-1) var(--space-3);
		font-size: 0.7em;
		font-weight: 700;
		text-transform: uppercase;
		letter-spacing: 0.05em;
		color: var(--text-muted);
	}
	.resources :global(.dropdown-item) {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-3);
		padding: var(--space-3);
		border-radius: var(--radius-sm);
		font-size: 0.95em;
		color: var(--text-secondary);
		text-decoration: none;
	}
	.resources :global(.dropdown-item):hover {
		background: var(--bg-hover);
		color: var(--text-primary);
	}
</style>
