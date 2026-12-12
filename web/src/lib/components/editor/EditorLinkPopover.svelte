<script lang="ts">
	import type { Editor } from '@tiptap/core';
	import { goto } from '$app/navigation';
	import { viewport } from '$lib/stores/breakpoint.svelte';
	import { toastStore } from '$lib/stores/toast.svelte';
	import type { PaneTarget } from '$lib/types';
	import { planHrefClick } from './editorHrefClick';
	import { removeLink } from './linkRemoval';

	const touchWidth = 304;

	// Stable empty fallback so an unprovided `collectionPrefixes` prop can't
	// mint a fresh Map on every click (and reads as "no context → decline
	// the pane drill" in `isSameWorkspaceItemHref`).
	const EMPTY_COLLECTION_PREFIXES: ReadonlyMap<string, string> = new Map();

	let {
		editor,
		onOpenTarget,
		wsSlug = '',
		collectionPrefixes,
	}: {
		editor: Editor | null;
		// PLAN-2154 Architecture B.3 / TASK-2160: the pane-navigate seam.
		// Content-body/wiki-link anchors in the Tiptap doc are inert
		// `data-href` and every editor-anchor click is globally
		// `preventDefault`ed elsewhere — this popover's `handleHrefClick` is
		// the SINGLE chokepoint where navigation actually happens (open in a
		// new tab and edit/remove bypass it entirely). `ItemDetail` threads
		// its `fireOpenTarget` wrapper down here (same-item guard already
		// applied there), so this component only decides WHETHER a click
		// should drill the pane vs. hard-navigate — never resolves identity
		// itself.
		onOpenTarget?: (target: PaneTarget) => void;
		// The current workspace slug + a map of collection slug → ref prefix —
		// the context `planHrefClick` uses to confirm an internal link points at
		// a WELL-FORMED item in THIS workspace before drilling the pane
		// (rejecting cross-workspace plain paths, non-item routes, and
		// self-inconsistent collection/ref paths).
		wsSlug?: string;
		collectionPrefixes?: ReadonlyMap<string, string>;
	} = $props();

	let visible = $state(false);
	let popX = $state(0);
	let popY = $state(0);
	let href = $state('');
	let editing = $state(false);
	let editValue = $state('');

	let popoverEl = $state<HTMLDivElement>();
	let editInputEl = $state<HTMLInputElement>();

	let truncatedHref = $derived(
		href.length > 40 ? href.slice(0, 37) + '...' : href
	);

	function handleUpdate() {
		if (!editor) return;
		const { from, to } = editor.state.selection;

		// Only show when cursor is collapsed (no text selection) and inside a link
		if (from !== to || !editor.isActive('link')) {
			hide();
			return;
		}

		const attrs = editor.getAttributes('link');
		if (!attrs.href) {
			hide();
			return;
		}

		href = attrs.href;
		positionPopover(from);
		visible = true;
	}

	function handleBlur() {
		setTimeout(() => {
			if (!popoverEl?.contains(document.activeElement) && !popoverEl?.matches(':hover')) {
				hide();
			}
		}, 150);
	}

	function positionPopover(pos: number) {
		if (!editor) return;

		// Find the extent of the link mark around the cursor
		const resolvedPos = editor.state.doc.resolve(pos);
		const linkMark = resolvedPos.marks().find((m) => m.type.name === 'link');
		if (!linkMark) return;

		// Walk backwards to find start of link text
		let start = pos;
		while (start > resolvedPos.start()) {
			const prev = editor.state.doc.resolve(start - 1);
			if (!prev.marks().some((m) => m.type === linkMark.type && m.attrs.href === linkMark.attrs.href)) break;
			start--;
		}

		// Walk forwards to find end of link text
		let end = pos;
		const nodeEnd = resolvedPos.end();
		while (end < nodeEnd) {
			const next = editor.state.doc.resolve(end);
			if (!next.marks().some((m) => m.type === linkMark.type && m.attrs.href === linkMark.attrs.href)) break;
			end++;
		}

		const coordsFrom = editor.view.coordsAtPos(start);
		const coordsTo = editor.view.coordsAtPos(end);
		const centerX = (coordsFrom.left + coordsTo.left) / 2;
		const bottomY = Math.max(coordsFrom.bottom, coordsTo.bottom);

		const popWidth = viewport.isCoarsePointer ? touchWidth : editing ? 320 : 280;
		const padding = 8;

		let x = centerX - popWidth / 2;
		let y = bottomY + 4;

		const vv = window.visualViewport;
		const left = vv ? vv.offsetLeft : 0;
		const top = vv ? vv.offsetTop : 0;
		const right = vv ? vv.offsetLeft + vv.width : window.innerWidth;
		const bottom = vv ? vv.offsetTop + vv.height : window.innerHeight;

		// Clamp to visual viewport (falls back to layout viewport when unavailable)
		x = Math.max(left + padding, Math.min(x, right - popWidth - padding));
		y = Math.max(top + padding, Math.min(y, bottom - 60 - padding));

		popX = x;
		popY = y;
	}

	function reposition() {
		if (!editor) return;
		const { from, to } = editor.state.selection;
		if (from === to && editor.isActive('link')) {
			positionPopover(from);
		} else {
			hide();
		}
	}

	function hide() {
		visible = false;
		editing = false;
		editValue = '';
	}

	function openUrl() {
		if (href) {
			window.open(href, '_blank', 'noopener,noreferrer');
		}
	}

	// Navigate in the current tab. Uses SvelteKit's goto() for internal
	// (path-relative) URLs so the transition is a SPA navigation; external
	// URLs fall back to a full-page load. The handler is attached to a
	// real <a> element so middle-click / cmd-click / "copy link" behave
	// naturally.
	//
	// PLAN-2154 Architecture B.3 / TASK-2160: this is the single `goto`
	// chokepoint for editor content-body links, so it's also the single
	// place that decides whether an internal item link should drill the
	// pane in place instead of navigating away. Modifier/middle-click and
	// external-URL handling are UNCHANGED — `planHrefClick` (factored out
	// for unit testing, `./editorHrefClick`) only replaces the internal
	// `goto(target)` call with the pane drill, and only when a handler is
	// actually wired (a bare `<Editor>` with no `onOpenTarget`, e.g. an
	// unembedded full-page view with no pane host, keeps navigating) AND the
	// href is a current-workspace item link (`isSameWorkspaceItemHref`:
	// right workspace slug + a known collection + a REF-shaped tail). A link
	// a user typed by hand via "Edit link" — an app route, a different
	// workspace's item, a `/-/r/` resolver link — is indistinguishable from
	// a wiki-link at the Tiptap mark level, so it's left to navigate normally
	// rather than misrouted into the current pane's `?item=`.
	function handleHrefClick(e: MouseEvent) {
		const plan = planHrefClick(e, href, {
			hasOnOpenTarget: !!onOpenTarget,
			wsSlug,
			collectionPrefixes: collectionPrefixes ?? EMPTY_COLLECTION_PREFIXES,
		});
		if (plan.kind === 'passthrough') return;
		e.preventDefault();
		e.stopPropagation();
		visible = false;
		editing = false;
		if (plan.kind === 'pane') {
			onOpenTarget?.({ href: plan.href });
		} else if (plan.kind === 'goto') {
			goto(plan.href);
		} else {
			window.location.assign(plan.href);
		}
	}

	function startEdit() {
		editValue = href;
		editing = true;
		// Reposition to accommodate wider input
		if (editor) {
			const { from } = editor.state.selection;
			positionPopover(from);
		}
		// Focus the input after it renders
		requestAnimationFrame(() => {
			editInputEl?.focus();
			editInputEl?.select();
		});
	}

	function confirmEdit() {
		if (!editor || !editValue.trim()) return;
		editor.chain().focus().extendMarkRange('link').setLink({ href: editValue.trim() }).run();
		href = editValue.trim();
		editing = false;
	}

	function cancelEdit() {
		editing = false;
		editValue = '';
		editor?.chain().focus().run();
	}

	function handleRemove() {
		if (!editor) return;
		const removal = removeLink(editor);
		// Keyboard activation leaves focus on this button, which is about to go.
		editor.commands.focus();
		hide();
		if (!removal) return;

		const id = toastStore.show('Link removed', 'success', undefined, undefined, {
			label: 'Undo',
			onAction() {
				const error = removal.undo();
				if (error) toastStore.show(error, 'error');
			},
		});

		// The toast can outlive this popover, including while its timer is paused.
		const stop = $effect.root(() => {
			$effect(() => {
				if (toastStore.toasts.some(toast => toast.id === id)) return;
				removal.dispose();
				stop();
			});
		});
	}

	$effect(() => {
		// Unsubscribe from the editor this run subscribed to, never the live
		// prop at teardown (see EditorBubbleMenu, TASK-3423).
		const ed = editor;
		if (!ed) return;

		const onSelectionUpdate = handleUpdate;
		const onBlur = handleBlur;

		// Only listen for selectionUpdate (user-initiated cursor changes), not
		// transaction — the transaction event fires during initial document load
		// and programmatic edits, causing the popover to appear without user
		// interaction when the cursor lands inside a link.
		ed.on('selectionUpdate', onSelectionUpdate);
		ed.on('blur', onBlur);

		return () => {
			ed.off('selectionUpdate', onSelectionUpdate);
			ed.off('blur', onBlur);
		};
	});

	// BUG-4986: Opening the on-screen keyboard moves the link after the popover
	// was placed, shrinking the visual viewport and scrolling the caret into view.
	// Follow viewport and scroll changes while visible; capture scroll on document
	// because the item body scrolls inside a pane container rather than the window.
	$effect(() => {
		if (!visible) return;

		let rafId: number | null = null;
		const scheduleReposition = () => {
			if (rafId !== null) return;
			rafId = requestAnimationFrame(() => {
				rafId = null;
				reposition();
			});
		};

		const vv = window.visualViewport;
		const scrollOptions: AddEventListenerOptions = { capture: true, passive: true };

		vv?.addEventListener('resize', scheduleReposition);
		vv?.addEventListener('scroll', scheduleReposition);
		window.addEventListener('resize', scheduleReposition);
		document.addEventListener('scroll', scheduleReposition, scrollOptions);

		return () => {
			if (rafId !== null) {
				cancelAnimationFrame(rafId);
				rafId = null;
			}
			vv?.removeEventListener('resize', scheduleReposition);
			vv?.removeEventListener('scroll', scheduleReposition);
			window.removeEventListener('resize', scheduleReposition);
			document.removeEventListener('scroll', scheduleReposition, scrollOptions);
		};
	});
</script>

{#if visible}
	<!-- svelte-ignore a11y_no_static_element_interactions -->
	<div
		class="link-popover"
		class:editing
		style:left="{popX}px"
		style:top="{popY}px"
		style:--touch-width="{touchWidth}px"
		bind:this={popoverEl}
		onmousedown={(e) => {
			const tag = (e.target as HTMLElement).tagName;
			if (tag !== 'INPUT') {
				e.preventDefault();
			}
		}}
	>
		<div class="link-arrow"></div>

		{#if !editing}
			<div class="link-display">
				<a
					class="link-href"
					href={href}
					title="Open link in this tab — {href}"
					onclick={handleHrefClick}
					onmousedown={(e) => e.stopPropagation()}
				>{truncatedHref}</a>
				<div class="link-actions">
					<button class="link-btn" onclick={openUrl} title="Open link" aria-label="Open link">
						<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
							<path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6" />
							<polyline points="15 3 21 3 21 9" />
							<line x1="10" y1="14" x2="21" y2="3" />
						</svg>
					</button>
					<button class="link-btn" onclick={startEdit} title="Edit link" aria-label="Edit link">
						<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
							<path d="M11 4H4a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-7" />
							<path d="M18.5 2.5a2.121 2.121 0 0 1 3 3L12 15l-4 1 1-4 9.5-9.5z" />
						</svg>
					</button>
					<button class="link-btn link-btn-danger" onclick={handleRemove} title="Remove link" aria-label="Remove link">
						<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
							<path d="M15 7h3a5 5 0 0 1 0 10h-3" />
							<path d="M9 17H6a5 5 0 0 1 0-10h3" />
							<line x1="2" y1="2" x2="22" y2="22" />
						</svg>
					</button>
				</div>
			</div>
		{:else}
			<div class="link-edit">
				<input aria-label="Link URL"
					type="text"
					class="link-input"
					bind:this={editInputEl}
					bind:value={editValue}
					placeholder="https://..."
					onkeydown={(e) => {
						if (e.key === 'Enter') { e.preventDefault(); confirmEdit(); }
						if (e.key === 'Escape') { e.preventDefault(); cancelEdit(); }
					}}
				/>
				<button class="link-btn-save" onclick={confirmEdit} disabled={!editValue.trim()}>
					Save
				</button>
				<button class="link-btn-cancel" onclick={cancelEdit}>
					Cancel
				</button>
			</div>
		{/if}
	</div>
{/if}

<style>
	.link-popover {
		position: fixed;
		z-index: 40;
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		box-shadow: 0 4px 16px rgba(0, 0, 0, 0.25);
		padding: var(--space-1) var(--space-2);
		animation: link-pop-in 0.12s ease-out;
	}

	.link-popover.editing {
		padding: var(--space-2) var(--space-3);
	}

	@keyframes link-pop-in {
		from {
			opacity: 0;
			transform: scale(0.95) translateY(-4px);
		}
		to {
			opacity: 1;
			transform: scale(1) translateY(0);
		}
	}

	.link-arrow {
		position: absolute;
		top: -5px;
		left: 50%;
		transform: translateX(-50%) rotate(45deg);
		width: 8px;
		height: 8px;
		background: var(--bg-secondary);
		border-left: 1px solid var(--border);
		border-top: 1px solid var(--border);
	}

	.link-display {
		display: flex;
		align-items: center;
		gap: var(--space-2);
	}

	.link-href {
		display: inline-block;
		text-decoration: none;
		cursor: pointer;

		font-size: 0.82em;
		color: var(--text-muted);
		font-family: var(--font-mono);
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
		max-width: 180px;
		padding: var(--space-1);
		border-radius: var(--radius-sm);
	}
	.link-href:hover {
		color: var(--accent-blue);
		text-decoration: underline;
		background: var(--bg-hover);
	}
	.link-href:focus-visible {
		outline: 2px solid var(--accent-blue);
		outline-offset: 1px;
	}

	.link-actions {
		display: flex;
		align-items: center;
		gap: 2px;
		margin-left: var(--space-1);
	}

	.link-btn {
		display: flex;
		align-items: center;
		justify-content: center;
		padding: var(--space-1);
		border-radius: var(--radius-sm);
		color: var(--text-secondary);
		cursor: pointer;
	}

	.link-btn:hover {
		background: var(--bg-hover);
		color: var(--text-primary);
	}

	.link-btn-danger:hover {
		background: rgba(239, 68, 68, 0.1);
		color: var(--accent-red);
	}

	.link-edit {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		min-width: 280px;
	}

	.link-input {
		flex: 1;
		padding: var(--space-1) var(--space-2);
		font-size: 0.85em;
		background: var(--bg-tertiary);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		color: var(--text-primary);
		outline: none;
		font-family: var(--font-mono);
	}

	.link-input:focus {
		border-color: var(--accent-blue);
	}

	.link-btn-save {
		padding: var(--space-1) var(--space-3);
		font-size: 0.82em;
		font-weight: 600;
		background: var(--accent-blue);
		color: #fff;
		border-radius: var(--radius-sm);
		white-space: nowrap;
		cursor: pointer;
	}

	.link-btn-save:hover:not(:disabled) {
		filter: brightness(1.1);
	}

	.link-btn-save:disabled {
		opacity: 0.5;
		cursor: not-allowed;
	}

	.link-btn-cancel {
		padding: var(--space-1) var(--space-2);
		font-size: 0.82em;
		color: var(--text-muted);
		border-radius: var(--radius-sm);
		white-space: nowrap;
		cursor: pointer;
	}

	.link-btn-cancel:hover {
		color: var(--text-primary);
		background: var(--bg-hover);
	}

	@media (pointer: coarse) {
		.link-popover {
			width: min(var(--touch-width), calc(100vw - 16px));
		}
		.link-popover.editing {
			padding-block: var(--space-1);
		}
		.link-href, button {
			min-width: 44px;
			min-height: 44px;
		}
		.link-href {
			flex: 1;
			max-width: 120px;
			padding-block: 0;
			line-height: 44px;
		}
		.link-btn svg {
			width: 20px;
			height: 20px;
		}
		.link-btn-danger {
			position: relative;
			margin-left: var(--space-4);
			color: var(--accent-red);
		}
		.link-btn-danger::before {
			content: '';
			position: absolute;
			left: -9px;
			height: 24px;
			width: 1px;
			background: var(--border-strong);
		}
		.link-edit, .link-input {
			min-width: 0;
		}
		.link-input {
			min-height: 44px;
		}
	}
</style>
