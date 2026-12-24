<script lang="ts">
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import type { Item, Collection, FieldDef } from '#lib/types/index.ts';
	import { isRelationType } from '#lib/items/relationFieldTypes.ts';
	import { parseFields, parseSchema, parseTags, formatItemRef, itemUrlId } from '#lib/types/index.ts';
	import { starredStore } from '#lib/stores/starred.svelte.ts';
	import { padApp } from '#lib/stores/padApp.svelte.ts';
	import { toastStore } from '#lib/stores/toast.svelte.ts';
	import { longPress } from '#lib/chat/longPress.ts';
	import { viewport } from '#lib/stores/breakpoint.svelte.ts';
	import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
	import { copyToClipboard } from '#lib/utils/clipboard.ts';
	import { relativeTime } from '#lib/utils/markdown.ts';
	import { statusColor, priorityColor, formatFieldLabel as formatLabel } from '#lib/utils/fieldColors.ts';
	import Chip from '#lib/components/common/Chip.svelte';
	import ItemActionsMenu from './ItemActionsMenu.svelte';
	import StatusPicker from './StatusPicker.svelte';
	import { cardPriorityWriter } from '#lib/collections/cardPriority.ts';
	import type { ReorderDirection } from '#lib/collections/reorder.ts';
	import { shouldOpenInPane } from './itemCardClick';

	interface Props {
		item: Item;
		collection: Collection;
		compact?: boolean;
		focused?: boolean;
		showCollection?: boolean;
		statusOptions?: string[];
		onStatusClick?: (item: Item, newStatus: string) => void;
		progress?: { total: number; done: number; label?: string } | null;
		progressLabel?: string;
		/**
		 * Opt-in per-item reorder menu (IDEA-1898). The host (ListView /
		 * BoardView / TableView) passes a bound handler + the disabled
		 * directions for this item's position in its group. When omitted —
		 * the default — no menu renders, so read-only / aggregation views
		 * (share pages, starred, tags, dashboard) get nothing. ItemCard
		 * stays dumb: it forwards these, it has no ordering context.
		 */
		onReorderItem?: (item: Item, dir: ReorderDirection) => void;
		reorderDisabledDirs?: Set<ReorderDirection | 'left' | 'right'>;
		/**
		 * Board-only adjacent-column move (TASK-1908). Pass-through to the
		 * menu's `onMove`; only BoardView wires it, so left/right never
		 * appear on List/Table/Child cards. The vertical `onReorderItem`
		 * type is deliberately left untouched (DR-6).
		 */
		onMoveItem?: (item: Item, dir: 'left' | 'right') => void;
		/** Render the Move left / Move right menu entries (BoardView only). */
		horizontal?: boolean;
		/**
		 * Opt-in split-pane open (PLAN-2105 / TASK-2111). When set, a plain
		 * left-click on the card opens the item in the collection page's
		 * detail pane instead of navigating; modifier/middle clicks still
		 * fall through to the `href` so cmd/middle-click opens the full page
		 * in a new tab (the "popout" state) and right-click-copy / SSR still
		 * target the full page. Omitted everywhere except the collection page,
		 * so all other surfaces (starred / tags / roles) keep full-page
		 * anchor navigation.
		 */
		onItemOpen?: (item: Item) => void;
	}

	let { item, collection, compact = false, focused = false, showCollection = false, statusOptions, onStatusClick, progress = null, progressLabel = 'tasks', onReorderItem, reorderDisabledDirs, onMoveItem, horizontal = false, onItemOpen }: Props = $props();

	let wsSlug = $derived(page.params.workspace ?? '');
	let username = $derived(page.params.username ?? '');
	function chippable(f: FieldDef | undefined): FieldDef | undefined {
		return f && !isRelationType(f.type) ? f : undefined;
	}

	let fields = $derived(parseFields(item));
	let schema = $derived(parseSchema(collection));

	// `chippable` asks the SCHEMA as well as the value (BUG-3016). The value test below — "is it a
	// string" — is the right
	// question for a `multi_relation` (an array falls out) and the WRONG one for a
	// scalar `relation`, whose value IS a string: a `status` retyped to one
	// rendered its stored item id as a title-cased status pill, and the chip is
	// CLICKABLE, so cycling it wrote a status word into a relation field. Same
	// pair of defects the table's relation arm closes, reached through the card.
	//
	// Withheld rather than resolved: this chip is a categorical summary, and the
	// item's own properties panel already renders the reference properly.
	let statusField = $derived(
		chippable(schema.fields.find((f) => f.key === 'status')),
	);
	let priorityField = $derived(
		chippable(schema.fields.find((f) => f.key === 'priority')),
	);
	let itemUrl = $derived(`/${username}/${wsSlug}/${collection.slug}/${itemUrlId(item)}`);
	let itemRef = $derived(formatItemRef(item));
	let tags = $derived(parseTags(item));

	// Absolute created timestamp for the age element's tooltip (IDEA-2286); the
	// visible label is the abbreviated relativeTime() the item-detail header uses.
	let createdAtTitle = $derived(
		item.created_at ? `Created ${new Date(item.created_at).toLocaleString()}` : ''
	);

	function tagUrl(tag: string): string {
		return `/${username}/${wsSlug}/tags/${encodeURIComponent(tag)}`;
	}

	// Navigate to the tag page programmatically (like the star/PR/status
	// controls), and stop the click before it reaches the card's handlers.
	function openTag(e: MouseEvent, tag: string) {
		e.preventDefault();
		e.stopPropagation();
		goto(tagUrl(tag));
	}
	let starred = $derived(starredStore.isStarred(item.id));

	/**
	 * GATED PER ITEM, not per collection (BUG-3068).
	 *
	 * Nothing gated the chip on permission at all before this: a read-only
	 * viewer was offered a clickable chip whose write the server refused. That
	 * was PRE-EXISTING — measured against 9e121bde on an ordinary status-grouped
	 * list — and it is fixed here because BUG-3068 un-withheld the chip on
	 * relation- and refusal-grouped views, which were immune only by accident.
	 *
	 * The first attempt gated it in the two views on their `canEdit` prop, which
	 * is `canEditCollection` — and that is the WRONG QUESTION for this write.
	 * Item grants deliberately do not promote to collection-level write, so a
	 * guest holding `ItemGrant.edit` on one visible item has `canEdit === false`
	 * and would have lost a chip the server would have honoured. `canEditItem`'s
	 * own doc names `status` among the affordances it governs; this is that
	 * helper's case. The store exposes it anywhere, so this is the natural place
	 * rather than the only possible one — it is where the chip and the item both
	 * are, and the views hold a collection-level flag instead.
	 *
	 * A component with no membership loaded answers false, which is the safe
	 * direction: the affordance is withheld, never the information. The status
	 * is still rendered as a static chip below.
	 */
	const supportView = $derived(!!workspaceStore.currentMembership?.support_view);
	let statusWritable = $derived(workspaceStore.canEditItem(item));

	// Whether the chip is offered as a status PICKER (BUG-3157; it was a
	// one-tap cycle before). The status is shown as a static chip otherwise.
	let statusSettable = $derived(
		statusWritable && !!onStatusClick && !!statusOptions && statusOptions.length > 1 && !!fields.status
	);

	// TASK-2214: the priority chip is a picker too, when the host page provides
	// the write (only the collection page does) and the field is a select with
	// a choice to make. Same writability gate as status.
	const writePriority = cardPriorityWriter();
	let priorityOptions = $derived(
		priorityField?.type === 'select' && Array.isArray(priorityField.options) ? priorityField.options : []
	);
	let prioritySettable = $derived(
		statusWritable && !!writePriority && priorityOptions.length > 1 && typeof fields.priority === 'string' && !!fields.priority
	);

	let pullRequest = $derived(item.code_context?.pull_request);

	function prStateColor(state: string): string {
		switch (state?.toUpperCase()) {
			case 'OPEN': return 'var(--accent-green)';
			case 'MERGED': return 'var(--accent-purple, #8b5cf6)';
			case 'CLOSED': return 'var(--accent-red)';
			case 'DRAFT': return 'var(--text-muted)';
			default: return 'var(--text-muted)';
		}
	}

	function openPullRequest(e: MouseEvent) {
		e.preventDefault();
		e.stopPropagation();
		if (pullRequest?.url) {
			window.open(pullRequest.url, '_blank', 'noopener,noreferrer');
		}
	}

	function toggleStar(e: MouseEvent) {
		e.preventDefault();
		e.stopPropagation();
		starredStore.toggle(wsSlug, item.id);
	}

	// Copy the item's issue ID (e.g. IDEA-1904) without opening the card.
	// Swallow the click so it does not also open the item (IDEA-1904).
	let copied = $state(false);
	async function copyRef(e: MouseEvent) {
		e.preventDefault();
		e.stopPropagation();
		await writeRef();
	}
	async function writeRef() {
		if (!itemRef) return;
		const ok = await copyToClipboard(itemRef);
		if (ok) {
			copied = true;
			setTimeout(() => { copied = false; }, 1500);
		}
	}

	// A finger held on a phone's card opens the menu its ⋯ opens.
	let menu = $state<ItemActionsMenu>();
	function openHeld() {
		if (!menu) return;
		// Android's app gives its own tick for a long press.
		if (!padApp.available || !/Android/.test(navigator.userAgent)) navigator.vibrate?.(10);
		menu.show();
	}

	function holdable(node: HTMLElement) {
		return longPress(node, openHeld, {
			// Anywhere on the card: the chips' touch areas reach over the title.
			through: '*',
			ignore: () => !viewport.isMobile || !menu || !padApp.canHold,
			onDown: padApp.hold,
		});
	}

	const fullUrl = () => new URL(itemUrl, location.origin).href;
	async function copyLink() {
		const ok = await copyToClipboard(fullUrl());
		toastStore.show(ok ? 'Link copied' : "Couldn't copy the link", ok ? 'success' : 'error');
	}
	function shareLink() {
		// Closing the share sheet rejects; there is nothing to say about it.
		navigator.share({ title: item.title, url: fullUrl() }).catch(() => {});
	}

	// Split-pane row-click interception (PLAN-2105 / TASK-2111), on the title
	// link that covers the card. Only a plain left-click opens the pane;
	// modifier/middle clicks fall through to the native <a href> (cmd/middle-click = full-page popout in a new tab,
	// right-click-copy / SSR target the full page). Sub-controls (star / PR /
	// status / tags / reorder) already stopPropagation, so their clicks never
	// reach this handler; `defaultPrevented` is a defensive backstop. The
	// bail-out predicate is factored into `shouldOpenInPane` (TASK-2116) so
	// it's unit-testable without mounting this component.
	function handleCardClick(e: MouseEvent) {
		if (!shouldOpenInPane(e, !!onItemOpen)) return;
		e.preventDefault();
		onItemOpen?.(item);
	}
</script>

<!--
	A DIV, with the title link stretched over it (TASK-2237, audit C29). The card
	used to be the <a> itself, nesting real buttons (star, copy-ref, PR badge,
	status and priority pickers, tags, the reorder menu): invalid markup whose
	link name was the whole card's text, and whose controls assistive tech
	flattened or could not reach. The title link's ::after now covers the card,
	so a click anywhere that is not a control still opens the item (plain click
	into the pane, modifier and middle clicks to the full page, as before), and
	every control is a SIBLING raised above that overlay.
-->
<div class="item-card" data-item-key={itemUrlId(item)} data-item-slug={item.slug} class:compact class:focused class:has-pr={!!pullRequest}
	use:holdable
>
	{#if pullRequest}
		<button
			type="button"
			class="pr-badge"
			style:background={prStateColor(pullRequest.state)}
			onclick={openPullRequest}
			title="#{pullRequest.number} {pullRequest.title} ({(pullRequest.state ?? '').toLowerCase()})"
		>
			#{pullRequest.number}
		</button>
	{/if}
	<div class="card-top-row">
		{#if showCollection && item.collection_name}
			<span class="collection-badge">
				{#if item.collection_icon}{item.collection_icon} {/if}{item.collection_name}
			</span>
		{/if}
		{#if itemRef}
			<span class="item-ref-wrap">
				<span class="item-ref">{itemRef}</span>
				{#if !viewport.isMobile}
				<button
					type="button"
					class="copy-ref-btn"
					class:copied
					onclick={copyRef}
					title="Copy item ID"
					aria-label={copied ? `Copied ${itemRef}` : `Copy item ID ${itemRef}`}
				>
					{#if copied}
						<svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="20 6 9 17 4 12"></polyline></svg>
					{:else}
						<svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="9" y="9" width="13" height="13" rx="2" ry="2"></rect><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"></path></svg>
					{/if}
				</button>
				{/if}
				<!-- Announce copy success to assistive tech; the icon/color swap
				     alone is invisible to screen readers (IDEA-1904 a11y review). -->
				<span class="sr-only" aria-live="polite">{copied ? `Copied ${itemRef}` : ''}</span>
			</span>
		{/if}
		{#if viewport.isMobile}
			<!--
				Phone width (TASK-2244): star, copy-ref and the
				⋮ could not each reach 44x44 without overlapping, so ONE 44x44 ⋯
				carries all three. The starred state stays visible as a passive ★,
				not a control, so it is not a sub-44 target.
			-->
			{#if starred}
				<span class="starred-mark" aria-label="Starred" role="img">★</span>
			{/if}
			<ItemActionsMenu
				bind:this={menu}
				{item}
				{horizontal}
				disabledDirs={reorderDisabledDirs}
				label={item.title}
				onReorder={onReorderItem ? (dir) => onReorderItem?.(item, dir) : undefined}
				onMove={onReorderItem && onMoveItem ? (dir) => onMoveItem?.(item, dir) : undefined}
				card={supportView && !itemRef ? undefined : {
					starred,
					onToggleStar: supportView ? undefined : () => starredStore.toggle(wsSlug, item.id),
					onCopyRef: itemRef ? () => void writeRef() : undefined,
					onCopyLink: () => void copyLink(),
					onShareLink: typeof navigator.share === 'function' ? shareLink : undefined,
				}}
			/>
		{:else}
			{#if !supportView}
				<!-- A toggle (TASK-2240, audit C111): one name, the state in aria-pressed,
				     and the title so a list of cards does not read "Star, Star, Star". -->
				<button
					type="button"
					class="star-btn"
					class:starred
					onclick={toggleStar}
					title={starred ? 'Unstar' : 'Star'}
					aria-label={`Star ${item.title}`}
					aria-pressed={starred}
				>
					<span aria-hidden="true">{starred ? '★' : '☆'}</span>
				</button>
			{/if}
		{#if onReorderItem}
			<ItemActionsMenu
				{item}
				{horizontal}
				disabledDirs={reorderDisabledDirs}
				label={item.title}
				onReorder={(dir) => onReorderItem?.(item, dir)}
				onMove={onMoveItem ? (dir) => onMoveItem?.(item, dir) : undefined}
			/>
		{/if}
		{/if}
	</div>

	<div class="card-title">
		<a href={itemUrl} class="card-link" onclick={handleCardClick}>{item.title}</a>
	</div>

	<div class="card-meta">
		<!--
			STRING-SHAPED, not merely truthy (BUG-3041). These chips render a value
			straight out of the item's `fields` blob, and a field's declared type is
			not a promise about what is stored: retyping `status` to a list or
			number type in the schema editor leaves the old values in place, and a
			non-empty array is truthy. `statusColor`/`formatLabel` no longer throw on
			one, but an empty chip describes nothing — so the card shows no chip at
			all, exactly as it does for an absent value. Asking about the VALUE's
			shape rather than the FIELD's type is deliberate: a type allow-list goes
			stale the next time a type is added, and this question does not.
		-->
		{#if statusField && typeof fields.status === 'string' && fields.status}
			{#if statusSettable && statusOptions && onStatusClick}
				<!-- BUG-3157: a picker, never a one-tap cycle — see StatusPicker.
				     The wrapper carries the card-only touch extender (TASK-2244); the
				     table's picker is the same component and keeps its own size. -->
				<span class="status-hit">
					<StatusPicker
						value={fields.status}
						options={statusOptions}
						onselect={(next) => onStatusClick(item, next)}
					/>
				</span>
			{:else}
				<Chip size="sm" color={statusColor(fields.status)}>
					{formatLabel(fields.status)}
				</Chip>
			{/if}
		{/if}
		{#if priorityField && typeof fields.priority === 'string' && fields.priority}
			{#if prioritySettable && writePriority}
				<span class="status-hit">
					<StatusPicker
						kind="priority"
						value={fields.priority}
						options={priorityOptions}
						onselect={(next) => writePriority(item, next)}
					/>
				</span>
			{:else}
				<Chip size="sm" color={priorityColor(fields.priority)}>
					{formatLabel(fields.priority)}
				</Chip>
			{/if}
		{/if}
		{#if item.parent_title}
			{@const parentLabel = item.parent_ref ? `${item.parent_ref}: ${item.parent_title}` : item.parent_title}
			<span class="meta-parent" title={parentLabel}>{parentLabel}</span>
		{/if}
		{#if item.agent_role_name}
			<span class="meta-sep">&middot;</span>
			<span class="meta-role">
				{#if item.agent_role_icon}{item.agent_role_icon} {/if}{item.agent_role_name}
			</span>
		{/if}
		<span class="meta-spacer"></span>
		{#if item.assigned_user_name}
			<span class="meta-assignee">{item.assigned_user_name}</span>
		{/if}
		{#if item.created_at}
			<span class="meta-age" title={createdAtTitle}>{relativeTime(item.created_at)}</span>
		{/if}
	</div>

	{#if tags.length > 0}
		<div class="card-tags">
			{#each tags as tag, i (i)}
				<button type="button" class="card-tag" onclick={(e) => openTag(e, tag)} title="View items tagged “{tag}”">
					<span class="card-tag-text">{tag}</span>
				</button>
			{/each}
		</div>
	{/if}

	{#if progress && progress.total > 0}
		<div class="card-progress">
			<div class="card-progress-bar">
				<div class="card-progress-fill" style:width="{Math.round((progress.done / progress.total) * 100)}%"></div>
			</div>
			<span class="card-progress-text">{progress.done}/{progress.total} {progress.label ?? progressLabel}</span>
		</div>
	{/if}
</div>

<style>
	.item-card {
		position: relative;
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
		background: var(--card-bg, var(--bg-primary));
		border: 1px solid var(--card-border, var(--border));
		border-radius: var(--radius-lg);
		box-shadow: var(--shadow-card, none);
		padding: var(--space-4) var(--space-5);
		text-decoration: none;
		color: inherit;
		transition: background 0.1s;
		/* When the card is a flex/grid item (board columns, list rows),
		   allow it to shrink below its intrinsic content width so a long
		   unbreakable title can wrap inside instead of pushing the card
		   past its container. Pairs with overflow-wrap on .card-title.
		   We deliberately do NOT set overflow: hidden here because the
		   .pr-badge protrudes (right: -6px) and would get clipped. */
		min-width: 0;
	}

	.pr-badge {
		position: absolute;
		top: 8px;
		right: -6px;
		z-index: 1;
		border: 1px solid var(--bg-primary);
		border-radius: 10px;
		padding: 1px 7px;
		font-family: var(--font-mono);
		font-size: 0.7em;
		font-weight: 600;
		line-height: 1.4;
		color: #fff;
		cursor: pointer;
		white-space: nowrap;
		box-shadow: 0 1px 3px rgba(0, 0, 0, 0.25);
		transition: transform 0.1s, filter 0.1s;
	}

	.pr-badge:hover {
		filter: brightness(1.1);
		transform: scale(1.05);
	}

	.pr-badge:active {
		transform: scale(0.95);
	}

	.item-card:hover {
		border-color: var(--border-strong, var(--border));
		text-decoration: none;
	}

	/* The stretched link (TASK-2237). Its ::after covers the whole card, so the
	   card stays one big target; the card is the positioning context. */
	.card-link {
		color: inherit;
		text-decoration: none;
	}
	.card-link::after {
		content: '';
		position: absolute;
		inset: 0;
		border-radius: inherit;
	}
	/* A held finger opens the card's menu, not the phone's link preview or a text selection. */
	@media (max-width: 768px) and (pointer: coarse) {
		.item-card {
			-webkit-touch-callout: none;
			-webkit-user-select: none;
			user-select: none;
		}
	}
	.card-link:focus-visible {
		outline: none;
	}
	/* The focus ring goes on the card, which is what the link stands for. */
	.item-card:has(.card-link:focus-visible) {
		outline: 2px solid var(--accent-blue);
		outline-offset: 2px;
	}
	/* Every control sits ABOVE the overlay: a positioned element later in the
	   DOM (the overlay is in the title, after the top row) would otherwise
	   paint over and swallow the earlier ones. Popovers are portaled to <body>,
	   so they are not affected. The PR badge is already absolutely positioned
	   with its own z-index, and must keep its position. */
	.item-card :global(button:not(.pr-badge)),
	.item-card :global(a:not(.card-link)) {
		position: relative;
		z-index: 1;
	}

	/* Selected-in-pane ring (the mock's violet glow). E2E asserts the
	   .focused CLASS, not these styles — keep the class name stable. */
	.item-card.focused {
		border-color: color-mix(in srgb, var(--accent-primary, var(--accent-blue)) 60%, transparent);
		box-shadow:
			0 0 0 1px color-mix(in srgb, var(--accent-primary, var(--accent-blue)) 45%, transparent),
			0 4px 18px color-mix(in srgb, var(--accent-primary, var(--accent-blue)) 22%, transparent);
		text-decoration: none;
	}

	.item-card.compact {
		padding: var(--space-3) var(--space-4);
	}

	.card-top-row {
		display: flex;
		align-items: center;
		gap: var(--space-2);
	}

	/* The star + reorder kebab form the right cluster (mock anatomy: ref
	   left, star/kebab right). ONE auto margin — on the star — pushes the
	   cluster right; the kebab follows it. Two competing auto margins
	   would split the free space (see .meta-spacer note below). */
	.card-top-row .star-btn {
		margin-left: auto;
	}

	/* Phone width (TASK-2244): the star button is not rendered, so the ONE auto
	   margin moves to the ⋯. Media query rather than a class because the markup
	   branch is `viewport.isMobile`, which is this same query (breakpoint.svelte). */
	@media (max-width: 768px) {
		.card-top-row :global(.item-actions-menu) {
			margin-left: auto;
		}
	}

	/* Status and priority chip touch extender (TASK-2244, BUG-5324). At phone
	   width an invisible ::after makes each chip's touch area at least 44 wide,
	   and reach 7px above the chip and 8px below it, so the chip does not change
	   size. The title is 8px above, and a tap on it opens the card. Hit testing
	   rounds to whole pixels, which adds 0.5 to 1.5px to the area, so the top
	   offset is 6.5px: 7px takes the last part of a pixel of some titles. The
	   tag row leaves room for the area below. The wrapper is display: contents,
	   so the meta row's layout is untouched. */
	.status-hit {
		display: contents;
	}
	@media (max-width: 768px) {
		.status-hit :global(button) {
			position: relative;
		}
		.status-hit :global(button)::after {
			content: '';
			position: absolute;
			left: 50%;
			top: -6.5px;
			bottom: -8px;
			width: max(100%, 44px);
			transform: translateX(-50%);
		}
	}

	/* The passive starred mark beside the ref (TASK-2244). Not a control. */
	.starred-mark {
		color: var(--accent-amber);
		font-size: 0.95em;
		flex-shrink: 0;
		line-height: 1;
	}

	/* Reserve horizontal room on the right of the top row for the
	   absolutely-positioned PR badge. Without this, on cards with
	   showCollection=true (dashboard active items, role board) or long
	   item refs, the badge can overlap the collection chip / item ref
	   and intercept clicks. The reservation only applies when a PR
	   badge is actually present so non-PR cards keep their full width.

	   Width budget: pill is ~0.7em monospace, up to 6 chars (e.g.
	   "#12345") + 14px padding + 1px border × 2 ≈ 50px, plus the
	   badge protrudes 6px to the right (right: -6px) so the inner
	   gap from the card's right edge is ~50 − 6 = 44px. Round up to
	   52px for breathing room. */
	.item-card.has-pr .card-top-row {
		padding-right: 52px;
	}

	.collection-badge {
		background: var(--bg-tertiary);
		padding: 1px 7px;
		border-radius: 10px;
		font-size: 0.7em;
		color: var(--text-muted);
		white-space: nowrap;
	}

	.item-ref-wrap {
		display: inline-flex;
		align-items: center;
		gap: 2px;
	}

	.item-ref {
		font-family: var(--font-mono);
		font-size: 0.75em;
		color: var(--text-muted);
		font-weight: 400;
		white-space: nowrap;
	}

	/* Copy-ID affordance sits just right of the item ref. Hidden until the
	   card is hovered/focused to keep dense boards clean; the check state
	   stays visible through its 1.5s window regardless of hover. */
	.copy-ref-btn {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 22px;
		height: 22px;
		padding: 0;
		background: none;
		border: none;
		border-radius: var(--radius-sm);
		color: var(--text-muted);
		cursor: pointer;
		opacity: 0;
		transition: opacity 0.15s, color 0.15s, background 0.15s;
		flex-shrink: 0;
	}

	.item-card:hover .copy-ref-btn,
	.copy-ref-btn:focus-visible,
	.copy-ref-btn.copied {
		opacity: 1;
	}

	/* Touch devices have no hover and don't reliably match :focus-visible on
	   tap, so a purely hover-revealed control would be invisible there. Keep
	   it at a low resting opacity like the sibling star button (IDEA-1904). */
	@media (hover: none) {
		.copy-ref-btn {
			opacity: 0.65;
		}
	}

	.copy-ref-btn:hover {
		color: var(--text-primary);
		background: var(--bg-tertiary);
	}

	.copy-ref-btn.copied {
		color: var(--accent-green, #22c55e);
	}

	.sr-only {
		position: absolute;
		width: 1px;
		height: 1px;
		padding: 0;
		margin: -1px;
		overflow: hidden;
		clip: rect(0, 0, 0, 0);
		white-space: nowrap;
		border: 0;
	}

	.card-title {
		font-size: 0.95em;
		color: var(--text-primary);
		line-height: 1.45;
		font-weight: 600;
		/* Long titles without spaces (URLs, identifiers like
		   `WorkspaceTemplateRegistryConfiguration`, code snippets pasted
		   into a title) used to push the card past its container. Allow
		   breaks at any character when there's no other option. */
		overflow-wrap: anywhere;
		min-width: 0;
	}

	.compact .card-title {
		font-size: 0.92em;
	}

	.card-meta {
		display: flex;
		align-items: center;
		gap: 5px;
		flex-wrap: wrap;
		/* Allow flex children with intrinsic content wider than the card
		   (e.g. a long parent title from an `implements` link to an idea)
		   to shrink instead of pushing the card past its column. */
		min-width: 0;
	}

	/* Status + priority render as Chip primitives now (tinted pills per
	   the refresh mock); the status chip is a picker trigger (BUG-3157). */

	.meta-sep {
		font-size: 0.7em;
		color: var(--text-muted);
	}

	.meta-parent {
		font-size: 0.7em;
		font-weight: 500;
		color: var(--accent-purple, var(--text-secondary));
		/* Long parent titles (e.g. a task that implements an idea whose
		   title is a paragraph) used to push the card outside its
		   container on Board view (BUG-630). Cap the chip to the card
		   width and truncate with an ellipsis; the full label is still
		   accessible via the tooltip on hover. */
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
		max-width: 100%;
		min-width: 0;
	}

	.meta-role {
		font-size: 0.7em;
		font-weight: 500;
		color: var(--accent-teal, var(--accent-blue));
		white-space: nowrap;
	}

	.meta-assignee {
		font-size: 0.7em;
		font-weight: 500;
		color: var(--accent-blue);
		white-space: nowrap;
	}

	/* Spacer pushes the assignee + age cluster to the right edge so the age sits
	   opposite the status (IDEA-2286). A dedicated spacer — rather than
	   margin-left:auto on both assignee and age — keeps the layout deterministic:
	   two competing auto margins would split the free space and strand the
	   assignee mid-row. */
	.meta-spacer {
		flex: 1 1 0;
		min-width: 0;
	}

	.meta-age {
		font-size: 0.7em;
		font-weight: 500;
		color: var(--text-muted);
		white-space: nowrap;
	}

	.card-tags {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-1, 0.25rem);
	}

	/* Tag pills use the Chip tint treatment (purple family per the mock). */
	.card-tag {
		display: inline-flex;
		align-items: center;
		padding: 0.1em 0.55em;
		font-size: 0.68em;
		line-height: 1.5;
		background: color-mix(in srgb, var(--accent-purple) var(--chip-alpha, 16%), transparent);
		border: none;
		border-radius: 6px;
		color: color-mix(in srgb, var(--accent-purple) var(--chip-text-mix, 100%), #000);
		font-weight: 500;
		cursor: pointer;
		max-width: 12rem;
	}

	/* The ellipsis clips the TEXT, not the button: a clipping button would clip
	   its own phone-width touch extender (TASK-3311). */
	.card-tag-text {
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.card-tag:hover {
		filter: brightness(1.15);
	}

	/* Phone width (TASK-3311): each tag is a 44x44 touch target. It grows
	   visibly to 44 wide and 30 tall (not bigger pills), and an
	   invisible extender adds the last 14px, 7 above and 7 below. That stays
	   inside the 16px gap between wrapped rows. The gap above the first row is
	   16px too (the card's gap plus the margin), because the chips' touch areas
	   reach 8px into it from above. So no neighboring control loses area to a
	   tag. The spare pixel matters: hit testing rounds to whole pixels, so areas
	   that only touch can overlap. */
	@media (max-width: 768px) {
		.card-tags {
			row-gap: 16px;
			margin-top: calc(16px - var(--space-2));
		}
		.card-tag {
			position: relative;
			justify-content: center;
			min-width: 44px;
			min-height: 30px;
		}
		.card-tag::after {
			content: '';
			position: absolute;
			left: 0;
			right: 0;
			top: 50%;
			height: 44px;
			transform: translateY(-50%);
		}
	}

	.card-progress {
		display: flex;
		align-items: center;
		gap: var(--space-2);
	}
	.card-progress-bar {
		flex: 1;
		height: 4px;
		background: var(--bg-tertiary);
		border-radius: 2px;
		overflow: hidden;
	}
	.card-progress-fill {
		height: 100%;
		background: var(--accent-green);
		border-radius: 2px;
		transition: width 0.3s ease;
	}
	.card-progress-text {
		font-size: 0.7em;
		color: var(--text-muted);
		white-space: nowrap;
		flex-shrink: 0;
	}

	.star-btn {
		border: none;
		background: none;
		cursor: pointer;
		padding: 0;
		font-size: 0.95em;
		line-height: 1;
		color: var(--text-muted);
		opacity: 0.65;
		transition: opacity 0.15s, color 0.15s;
		flex-shrink: 0;
	}

	.item-card:hover .star-btn,
	.star-btn.starred {
		opacity: 1;
	}

	.star-btn:hover {
		color: var(--accent-amber);
	}

	.star-btn.starred {
		color: var(--accent-amber);
	}
</style>
