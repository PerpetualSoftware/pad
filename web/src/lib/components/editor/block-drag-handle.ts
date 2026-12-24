/**
 * Block Drag Handle — Notion-style block reordering + context menu for Tiptap.
 *
 * Shows a ⠿ grip handle to the left of the current block.
 * - Tap → opens a context menu (Turn into, Duplicate, Delete)
 * - Drag → reorder the block
 *
 * Works on both desktop (mouse) and mobile (touch) via raw
 * ProseMirror transactions (no browser drag-and-drop API).
 */

import { Extension } from '@tiptap/core';
import type { Editor } from '@tiptap/core';
import { Plugin, PluginKey } from '@tiptap/pm/state';
import type { EditorView } from '@tiptap/pm/view';
// The SHARED arbitration helper, never a raw lease query — the contract
// TASK-2430 set for all seven global owners it taught to stand down. This
// plugin was deferred from that task ("svelte-dnd-action + editor block-drag
// global gestures") and is the last of them; BUG-2453 is that deferral.
import { isBlockedByModal } from '#lib/a11y/viewerBackdrop.ts';
import { escapeLayer } from '#lib/a11y/escapeLayer.ts';
// Side-effect imports to register tiptap command-type augmentations on
// `@tiptap/core`'s `ChainedCommands` interface in this file's compilation
// context. Required since TS 6 stopped propagating module augmentations
// across files that don't import the augmenting modules themselves —
// `setParagraph`, `setHeading`, `toggleBulletList`, `toggleOrderedList`,
// `toggleCodeBlock`, `toggleBlockquote`, `liftListItem` are contributed by
// starter-kit; `toggleTaskList` is contributed by extension-task-list.
import '@tiptap/starter-kit';
import '@tiptap/extension-task-list';
// Side-effect import: brings the `uploadAttachments` command-type
// augmentation (declared on `@tiptap/core`'s Commands interface in
// attachment-upload.ts) into this file's compilation context — same
// reason as the starter-kit imports above (TS 6 no longer propagates
// module augmentations across non-importing files).
import './attachment-upload';
import { TURN_INTO_ITEMS } from './block-types';
import { placePopup } from './caretPopup';
import { fixedTop, visibleArea } from './visibleArea';

const LIST_CONTAINERS = new Set(['bulletList', 'orderedList', 'taskList']);
const LIST_ITEMS = new Set(['listItem', 'taskItem']);

interface BlockInfo {
	pos: number;
	node: any;
	dom: HTMLElement;
	size: number;
}

function currentBlockType(block: BlockInfo): string {
	const name = block.node.type.name;
	if (name === 'heading') return `heading${block.node.attrs.level}`;
	if (name === 'taskItem' || name === 'taskList') return 'taskList';
	if (name === 'listItem') {
		// Check parent
		const parent = block.dom.closest('ul, ol');
		if (parent?.tagName === 'OL') return 'orderedList';
		return 'bulletList';
	}
	return name;
}

function applyBlockType(editor: Editor, block: BlockInfo, targetType: string) {
	// First, place cursor inside the block so Tiptap commands target it
	editor.chain().focus(block.pos + 1).run();

	switch (targetType) {
		case 'paragraph':
			if (LIST_ITEMS.has(block.node.type.name)) {
				editor.chain().liftListItem(block.node.type.name as any).run();
			} else {
				editor.chain().setParagraph().run();
			}
			break;
		case 'heading1':
			editor.chain().setHeading({ level: 1 }).run();
			break;
		case 'heading2':
			editor.chain().setHeading({ level: 2 }).run();
			break;
		case 'heading3':
			editor.chain().setHeading({ level: 3 }).run();
			break;
		case 'bulletList':
			editor.chain().toggleBulletList().run();
			break;
		case 'orderedList':
			editor.chain().toggleOrderedList().run();
			break;
		case 'taskList':
			editor.chain().toggleTaskList().run();
			break;
		case 'codeBlock':
			editor.chain().toggleCodeBlock().run();
			break;
		case 'blockquote':
			editor.chain().toggleBlockquote().run();
			break;
	}
}

// --- Block finding helpers ---

function blockAtPos(view: EditorView, pos: number): BlockInfo | null {
	try {
		const $pos = view.state.doc.resolve(pos);
		let depth = $pos.depth;
		while (depth > 1) {
			const node = $pos.node(depth);
			if (LIST_ITEMS.has(node.type.name)) break;
			depth--;
		}
		if (depth >= 1) {
			const startPos = $pos.before(depth);
			const node = view.state.doc.nodeAt(startPos);
			if (!node) return null;
			const dom = view.nodeDOM(startPos);
			if (!(dom instanceof HTMLElement)) return null;
			return { pos: startPos, node, dom, size: node.nodeSize };
		}
		// depth === 0 means `pos` is at a top-level doc boundary, which is
		// what `posAtCoords` returns when the cursor is over an atom block
		// (e.g. htmlBlock — contenteditable=false leaf). Look at the node
		// directly at or just before `pos`. The node AT `pos` (after the
		// boundary) is preferred because it's where the cursor visually
		// landed; fall back to the node just before for the boundary
		// after the last child.
		const doc = view.state.doc;
		const candidates: Array<{ pos: number; node: ReturnType<typeof doc.nodeAt> }> = [
			{ pos, node: doc.nodeAt(pos) },
		];
		if (pos > 0) {
			// nodeAt(pos - 1) of an atom returns null since atoms have no
			// content positions; instead, find the immediate previous
			// sibling by walking the doc's children until we cross `pos`.
			let offset = 0;
			doc.forEach((child) => {
				if (offset + child.nodeSize === pos) {
					candidates.push({ pos: offset, node: child });
				}
				offset += child.nodeSize;
			});
		}
		for (const { pos: nodePos, node } of candidates) {
			if (!node) continue;
			if (!node.isBlock || !node.isAtom) continue;
			const dom = view.nodeDOM(nodePos);
			if (!(dom instanceof HTMLElement)) continue;
			return { pos: nodePos, node, dom, size: node.nodeSize };
		}
		return null;
	} catch {
		return null;
	}
}

function blockAtCoords(view: EditorView, x: number, y: number): BlockInfo | null {
	const posInfo = view.posAtCoords({ left: x, top: y });
	if (!posInfo) return null;
	return blockAtPos(view, posInfo.pos);
}

function dropPosAtY(view: EditorView, y: number, dragPos: number): number | null {
	const doc = view.state.doc;
	let best: { pos: number; dist: number } | null = null;

	function consider(pos: number, yCoord: number) {
		const dist = Math.abs(y - yCoord);
		if (!best || dist < best.dist) {
			best = { pos, dist };
		}
	}

	doc.forEach((node, offset) => {
		if (LIST_CONTAINERS.has(node.type.name)) {
			node.forEach((child, childOffset) => {
				const childPos = offset + 1 + childOffset;
				if (childPos === dragPos) return;
				const dom = view.nodeDOM(childPos);
				if (!(dom instanceof HTMLElement)) return;
				const rect = dom.getBoundingClientRect();
				consider(childPos, rect.top);
				consider(childPos + child.nodeSize, rect.bottom);
			});
			const dom = view.nodeDOM(offset);
			if (dom instanceof HTMLElement) {
				const rect = dom.getBoundingClientRect();
				consider(offset, rect.top - 4);
				consider(offset + node.nodeSize, rect.bottom + 4);
			}
		} else {
			if (offset === dragPos) return;
			const dom = view.nodeDOM(offset);
			if (!(dom instanceof HTMLElement)) return;
			const rect = dom.getBoundingClientRect();
			consider(offset, rect.top);
			consider(offset + node.nodeSize, rect.bottom);
		}
	});

	return (best as { pos: number; dist: number } | null)?.pos ?? null;
}

function executeMove(view: EditorView, fromPos: number, fromNode: any, targetPos: number) {
	// Reactive-freeze backstop (PLAN-2179 DR-1): a peeking / read-only editor
	// must never dispatch a block move. `view.editable` is flipped synchronously
	// by Editor.svelte's editable $effect — ProseMirror recomputes it in
	// updateStateInner BEFORE plugin views update — so a freeze landing mid-drag
	// can't persist through this authoritative dispatch guard.
	if (!view.editable) return;
	const { state } = view;
	const { tr, schema } = state;

	const $target = state.doc.resolve(targetPos);
	const targetParent = $target.parent;

	let nodeToInsert = fromNode;
	if (LIST_ITEMS.has(fromNode.type.name) && targetParent.type.name === 'doc') {
		const listTypeName = fromNode.type.name === 'taskItem' ? 'taskList' : 'bulletList';
		const listType = schema.nodes[listTypeName];
		if (listType) {
			nodeToInsert = listType.create(null, [fromNode.copy(fromNode.content)]);
		}
	}

	tr.delete(fromPos, fromPos + fromNode.nodeSize);

	const checkPos = Math.min(tr.mapping.map(fromPos, -1), tr.doc.content.size);
	try {
		if (checkPos >= 0 && checkPos <= tr.doc.content.size) {
			const $check = tr.doc.resolve(checkPos);
			for (let d = $check.depth; d > 0; d--) {
				const ancestor = $check.node(d);
				if (LIST_CONTAINERS.has(ancestor.type.name) && ancestor.childCount === 0) {
					const start = $check.before(d);
					tr.delete(start, start + ancestor.nodeSize);
					break;
				}
			}
		}
	} catch {}

	let target = tr.mapping.map(targetPos);
	target = Math.max(0, Math.min(target, tr.doc.content.size));

	tr.insert(target, nodeToInsert);
	view.dispatch(tr);
}

// --- Extension ---

export const BlockDragHandle = Extension.create({
	name: 'blockDragHandle',

	addProseMirrorPlugins() {
		const pluginKey = new PluginKey('blockDragHandle');
		const tiptapEditor = this.editor;

		return [
			new Plugin({
				key: pluginKey,
				view(editorView) {
					// The "Attach file" menu entry is only meaningful when the
					// AttachmentUpload extension (which contributes the
					// uploadAttachments command + the paste/drop pipeline) is
					// registered on this editor. Comment editors and other
					// lightweight mounts may omit it — gate the entry on presence.
					const canAttach = tiptapEditor.extensionManager.extensions.some(
						(e) => e.name === 'attachmentUpload',
					);
					// --- DOM: handle ---
					const handle = document.createElement('div');
					handle.className = 'block-drag-handle';
					handle.textContent = '⠿';
					handle.style.display = 'none';

					// --- DOM: drop line ---
					const dropLine = document.createElement('div');
					dropLine.className = 'block-drop-line';
					dropLine.style.display = 'none';

					// --- DOM: context menu ---
					const menu = document.createElement('div');
					menu.className = 'block-context-menu';
					menu.style.display = 'none';

					const menuBackdrop = document.createElement('div');
					menuBackdrop.className = 'block-menu-backdrop';
					menuBackdrop.style.display = 'none';

					// Build menu content
					const turnIntoLabel = document.createElement('div');
					turnIntoLabel.className = 'block-menu-label';
					turnIntoLabel.textContent = 'Turn into';
					menu.appendChild(turnIntoLabel);

					const menuItems: { el: HTMLElement; type: string }[] = [];
					for (const item of TURN_INTO_ITEMS) {
						const btn = document.createElement('button');
						btn.className = 'block-menu-item';
						btn.innerHTML = `<span class="block-menu-icon">${item.icon}</span><span>${item.label}</span>`;
						btn.dataset.type = item.id;
						menu.appendChild(btn);
						menuItems.push({ el: btn, type: item.id });
					}

					const divider = document.createElement('div');
					divider.className = 'block-menu-divider';
					menu.appendChild(divider);

					// "Attach file" — an INSERT action (not a turn-into
					// conversion), so it lives below the divider alongside
					// Duplicate/Delete and stays visible for atom blocks (where
					// the turn-into section is hidden). This is the touch-
					// reachable path to attachments: the slash menu doesn't
					// surface on mobile, but this context menu does (TASK-2067).
					let attachBtn: HTMLButtonElement | null = null;
					if (canAttach) {
						attachBtn = document.createElement('button');
						attachBtn.className = 'block-menu-item';
						attachBtn.innerHTML = '<span class="block-menu-icon">📎</span><span>Attach file</span>';
						menu.appendChild(attachBtn);
					}

					const duplicateBtn = document.createElement('button');
					duplicateBtn.className = 'block-menu-item';
					duplicateBtn.innerHTML = '<span class="block-menu-icon">⧉</span><span>Duplicate</span>';
					menu.appendChild(duplicateBtn);

					const deleteBtn = document.createElement('button');
					deleteBtn.className = 'block-menu-item block-menu-item-danger';
					deleteBtn.innerHTML = '<span class="block-menu-icon">✕</span><span>Delete</span>';
					menu.appendChild(deleteBtn);

					const wrapper = editorView.dom.parentElement!;
					wrapper.appendChild(handle);
					wrapper.appendChild(dropLine);
					document.body.appendChild(menu);
					document.body.appendChild(menuBackdrop);

					// Hidden file <input> backing the "Attach file" menu entry.
					// A real input is the only way to open a native file picker
					// on touch. Appended to <body> (not a Svelte template) since
					// this whole menu is imperative DOM; hidden via inline styles
					// because component-scoped CSS wouldn't reach it here.
					const attachInput = document.createElement('input');
					attachInput.type = 'file';
					attachInput.multiple = true;
					attachInput.setAttribute('aria-hidden', 'true');
					attachInput.tabIndex = -1;
					attachInput.style.cssText =
						'position:absolute;width:1px;height:1px;padding:0;margin:-1px;overflow:hidden;clip:rect(0,0,0,0);border:0;';
					if (canAttach) document.body.appendChild(attachInput);

					// Atom / code-block blocks have no inline home for an
					// attachment node, so we defer creating a host paragraph until
					// files are actually chosen (cancelling the picker then leaves
					// the doc untouched). This holds the doc position to create it
					// after; null for the common path, where we instead set the
					// editor selection at click time and let ProseMirror map it
					// forward across any intervening edits (collab peers, in-flight
					// uploads) — no raw position to go stale.
					let attachPendingParagraphAfter: number | null = null;

					// --- State ---
					let activeBlock: BlockInfo | null = null;
					let dragging = false;
					let pendingDrag = false;
					let pendingTouchY = 0;
					let currentDropPos: number | null = null;
					let scrollRAF: number | null = null;
					let hoverMode = false;
					let userHasInteracted = false;
					let ghost: HTMLElement | null = null;
					let menuOpen = false;
					let menuEscape: ReturnType<typeof escapeLayer> | undefined;

					function getScrollContainer(): HTMLElement {
						// Auto-scroll targets the INNERMOST actually-scrollable ancestor,
						// resolved by computed `overflow-y` rather than a hard-coded
						// `.main-content` class. The editor now lives inside different
						// scroll owners depending on surface — the docked detail pane's
						// `.item-pane`, the full-page item host's `.item-page` overflow
						// column (PLAN-2154 Architecture E / TASK-2174), or the layout's
						// `.main-content` — and a class walk is unreliable here because the
						// full-page host's scroll column shares the `.item-page` class with
						// <ItemDetail>'s NON-scrolling inner content wrapper. Walking to the
						// first `auto`/`scroll`/`overlay` ancestor finds the right column on
						// every surface (and fixes the pane editor, which previously scrolled
						// the `.main-content` it doesn't live in).
						let el: HTMLElement | null = wrapper.parentElement;
						while (el && el !== document.documentElement) {
							const oy = getComputedStyle(el).overflowY;
							if (oy === 'auto' || oy === 'scroll' || oy === 'overlay') return el;
							el = el.parentElement;
						}
						return document.documentElement;
					}

					// --- Handle positioning ---
					function positionHandle(blockDOM: HTMLElement) {
						const wrapperRect = wrapper.getBoundingClientRect();
						const blockRect = blockDOM.getBoundingClientRect();
						const handleH = handle.offsetHeight || 32;

						// Determine the vertical center of the first line of content.
						// For flex/grid containers (e.g. task list <li> with checkbox + text),
						// the block itself may be taller than one text line, so we measure
						// the first child element to align with the actual content row.
						let anchorTop = blockRect.top;
						let anchorH: number;

						const display = getComputedStyle(blockDOM).display;
						const isFlexOrGrid = display === 'flex' || display === 'inline-flex'
							|| display === 'grid' || display === 'inline-grid';
						const firstChild = isFlexOrGrid
							? blockDOM.firstElementChild as HTMLElement | null
							: null;

						if (firstChild) {
							const childRect = firstChild.getBoundingClientRect();
							anchorTop = childRect.top;
							anchorH = childRect.height;
						} else {
							const lineH = parseFloat(getComputedStyle(blockDOM).lineHeight);
							anchorH = Math.min(blockRect.height, isNaN(lineH) ? 24 : lineH);
						}

						handle.style.display = 'flex';
						handle.style.top = `${anchorTop - wrapperRect.top + (anchorH - handleH) / 2}px`;
						handle.style.left = '-12px';
					}

					function hideHandle() {
						handle.style.display = 'none';
					}

					// --- Context menu ---
					let menuRAF: number | null = null;

					function placeMenu() {
						// Measure the visible rows without a previous placement's height limit.
						menu.style.maxHeight = '';
						menu.style.top = '';
						menu.style.bottom = '';
						const height = menu.offsetHeight || 80;
						const handleRect = handle.getBoundingClientRect();
						const area = visibleArea();
						const areaTop = Math.max(0, area?.top ?? 0);
						let areaBottom = window.innerHeight;
						if (area) areaBottom = Math.min(areaBottom, area.bottom);
						const nav = document.querySelector('nav.bottom-nav');
						if (nav && getComputedStyle(nav).display !== 'none') {
							areaBottom = Math.min(areaBottom, nav.getBoundingClientRect().top);
						}

						const p = placePopup(
							{ left: handleRect.left - 8, top: handleRect.top, bottom: handleRect.bottom },
							{ width: menu.offsetWidth, height },
							{ width: window.innerWidth, height: areaBottom - areaTop, top: areaTop },
							window.innerHeight,
						);
						menu.style.left = `${p.left}px`;
						if (p.top !== undefined) menu.style.top = `${fixedTop(p.top)}px`;
						else if (p.bottom !== undefined) menu.style.bottom = `${p.bottom}px`;
						if (p.maxHeight < height) menu.style.maxHeight = `${p.maxHeight}px`;
					}

					// Blurring the editor can move the handle as the keyboard closes.
					function scheduleMenuPlacement() {
						if (menuRAF !== null) return;
						menuRAF = requestAnimationFrame(() => {
							menuRAF = null;
							if (menuOpen) placeMenu();
						});
					}

					function showMenu() {
						// Reactive-freeze bail (PLAN-2179 DR-1): no context menu on a
						// frozen editor. The handle should already be hidden, but a
						// freeze can race a queued handle-click/tap.
						if (!activeBlock || !editorView.editable) return;
						menuOpen = true;
						editorView.dom.blur();
						// Closing leaves the editor blurred: focus would raise a phone's keyboard.
						menuEscape ??= escapeLayer(menu, { close: hideMenu });

						// "Turn into" doesn't apply to atom blocks (e.g. htmlBlock)
						// — applyBlockType focuses block.pos + 1 which is outside a
						// leaf atom, so the action would silently target the
						// adjacent block. Hide the entire turn-into section for
						// atoms; Duplicate / Delete still work.
						const isAtom = activeBlock.node.isAtom;
						turnIntoLabel.style.display = isAtom ? 'none' : '';
						divider.style.display = isAtom ? 'none' : '';
						for (const mi of menuItems) {
							mi.el.style.display = isAtom ? 'none' : '';
						}

						// Highlight current block type (no-op visually for atoms
						// since all turn-into entries are hidden)
						const curType = currentBlockType(activeBlock);
						for (const mi of menuItems) {
							mi.el.classList.toggle('active', mi.type === curType);
						}

						// Reveal the menu BEFORE measuring — offsetHeight is 0
						// while display:none. Measuring after the visibility
						// toggle gives us the real height for the current set
						// of visible rows (different for atom vs. non-atom).
						menu.style.display = 'block';
						menuBackdrop.style.display = 'block';

						placeMenu();
						window.visualViewport?.addEventListener('resize', scheduleMenuPlacement);
						window.visualViewport?.addEventListener('scroll', scheduleMenuPlacement);
						window.addEventListener('resize', scheduleMenuPlacement);
					}

					function hideMenu() {
						menuOpen = false;
						menuEscape?.destroy();
						menuEscape = undefined;
						window.visualViewport?.removeEventListener('resize', scheduleMenuPlacement);
						window.visualViewport?.removeEventListener('scroll', scheduleMenuPlacement);
						window.removeEventListener('resize', scheduleMenuPlacement);
						if (menuRAF !== null) {
							cancelAnimationFrame(menuRAF);
							menuRAF = null;
						}
						menu.style.display = 'none';
						menuBackdrop.style.display = 'none';
					}

					// Menu item clicks
					menu.addEventListener('click', (e) => {
						const btn = (e.target as HTMLElement).closest('.block-menu-item') as HTMLElement;
						// Reactive-freeze bail (PLAN-2179 DR-1): turn-into is a mutation.
						if (!btn || !activeBlock || !editorView.editable) return;
						e.stopPropagation();

						const type = btn.dataset.type;
						if (type) {
							applyBlockType(tiptapEditor, activeBlock, type);
						}

						hideMenu();
						activeBlock = null;
						hideHandle();
					});

					duplicateBtn.addEventListener('click', (e) => {
						e.stopPropagation();
						// Reactive-freeze bail (PLAN-2179 DR-1): duplicate is a mutation.
						if (!activeBlock || !editorView.editable) return;
						const { tr } = editorView.state;
						const insertPos = activeBlock.pos + activeBlock.node.nodeSize;
						tr.insert(insertPos, activeBlock.node.copy(activeBlock.node.content));
						editorView.dispatch(tr);
						hideMenu();
						activeBlock = null;
						hideHandle();
					});

					deleteBtn.addEventListener('click', (e) => {
						e.stopPropagation();
						// Reactive-freeze bail (PLAN-2179 DR-1): delete is a mutation.
						if (!activeBlock || !editorView.editable) return;
						const { tr } = editorView.state;
						tr.delete(activeBlock.pos, activeBlock.pos + activeBlock.node.nodeSize);

						// Clean up empty list
						const checkPos = Math.min(activeBlock.pos, tr.doc.content.size);
						try {
							const $check = tr.doc.resolve(checkPos);
							for (let d = $check.depth; d > 0; d--) {
								const ancestor = $check.node(d);
								if (LIST_CONTAINERS.has(ancestor.type.name) && ancestor.childCount === 0) {
									const start = $check.before(d);
									tr.delete(start, start + ancestor.nodeSize);
									break;
								}
							}
						} catch {}

						editorView.dispatch(tr);
						hideMenu();
						activeBlock = null;
						hideHandle();
					});

					// Attach file: attachmentImage/attachmentChip are inline atoms,
					// so they need a valid inline position inside a textblock.
					if (attachBtn) {
						attachBtn.addEventListener('click', (e) => {
							e.stopPropagation();
							// Reactive-freeze bail (PLAN-2179 DR-1): don't even open the
							// picker on a frozen editor (the deferred change handler is
							// guarded too, for a freeze that lands while it's open).
							if (!activeBlock || !editorView.editable) return;
							const block = activeBlock;

							// Find the last non-code textblock within the active block.
							// blockAtPos returns the CONTAINER for list items and
							// blockquotes (not their inner paragraph), so we can't just
							// use block.pos + nodeSize - 1 — that's a block boundary, not
							// an inline spot. Descending finds the real inline home:
							// paragraph/heading match themselves; list items and
							// blockquotes match their inner paragraph. Code blocks are
							// excluded (their content is plain text — no inline atoms).
							const doc = tiptapEditor.state.doc;
							const blockEnd = block.pos + block.node.nodeSize;
							let inlinePos: number | null = null;
							doc.nodesBetween(block.pos, blockEnd, (node, pos) => {
								if (node.isTextblock && !node.type.spec.code) {
									inlinePos = pos + node.nodeSize - 1;
								}
							});

							if (inlinePos !== null) {
								// Set the selection NOW so ProseMirror maps it forward
								// across any edits while the picker is open. No doc
								// mutation → cancelling the picker changes nothing.
								tiptapEditor.commands.setTextSelection(inlinePos);
								attachPendingParagraphAfter = null;
							} else {
								// Atom (htmlBlock, hr) / code block: no inline home. Defer
								// creating a host paragraph until files are chosen.
								attachPendingParagraphAfter = blockEnd;
							}

							hideMenu();
							activeBlock = null;
							hideHandle();
							attachInput.click();
						});
					}

					attachInput.addEventListener('change', () => {
						const files = attachInput.files ? Array.from(attachInput.files) : [];
						// Reset so re-picking the same file fires 'change' again.
						attachInput.value = '';
						const pendingAfter = attachPendingParagraphAfter;
						attachPendingParagraphAfter = null;
						// Reactive-freeze bail (PLAN-2179 DR-1): if a freeze landed while
						// the OS picker was open, drop the upload — pending state is
						// already cleared above, so the doc stays untouched.
						if (!editorView.editable) return;
						if (!files.length) return;
						if (pendingAfter !== null) {
							// Atom / code-block path: create the host paragraph now,
							// clamped to the current doc size (it may have shrunk under
							// concurrent edits), and put the cursor inside it.
							const after = Math.min(pendingAfter, tiptapEditor.state.doc.content.size);
							tiptapEditor
								.chain()
								.insertContentAt(after, { type: 'paragraph' })
								.focus(after + 1)
								.run();
						}
						// Common path: the selection was set (and mapped forward) at
						// click time. uploadAttachments inserts there via the same
						// paste/drop pipeline.
						tiptapEditor.commands.uploadAttachments(files);
					});

					menuBackdrop.addEventListener('click', () => hideMenu());
					menuBackdrop.addEventListener('touchend', (e) => {
						e.preventDefault();
						hideMenu();
					});

					// --- Drop line ---
					function showDropLine(pos: number) {
						const wrapperRect = wrapper.getBoundingClientRect();
						const dom = editorView.nodeDOM(pos);
						if (dom instanceof HTMLElement) {
							const rect = dom.getBoundingClientRect();
							dropLine.style.display = 'block';
							dropLine.style.top = `${rect.top - wrapperRect.top - 1}px`;
							return;
						}
						const doc = editorView.state.doc;
						if (pos >= doc.content.size) {
							const last = wrapper.querySelector('.ProseMirror')?.lastElementChild as HTMLElement;
							if (last) {
								const rect = last.getBoundingClientRect();
								dropLine.style.display = 'block';
								dropLine.style.top = `${rect.bottom - wrapperRect.top}px`;
								return;
							}
						}
						dropLine.style.display = 'none';
					}

					function hideDropLine() {
						dropLine.style.display = 'none';
					}

					// --- Ghost clone ---
					function createGhost(blockDOM: HTMLElement) {
						ghost = blockDOM.cloneNode(true) as HTMLElement;
						const editorWidth = editorView.dom.offsetWidth;
						ghost.style.cssText = `
							position: fixed;
							width: ${Math.max(editorWidth, 200)}px;
							pointer-events: none;
							z-index: 1000;
							opacity: 0.85;
							background: var(--bg-secondary);
							box-shadow: 0 8px 24px rgba(0,0,0,0.25);
							border-radius: 6px;
							padding: 4px 12px;
							border: 2px solid var(--accent-blue);
							transform: scale(1.01);
							transition: none;
							max-height: 80px;
							overflow: hidden;
						`;
						document.body.appendChild(ghost);
					}

					function moveGhost(clientY: number) {
						if (!ghost) return;
						ghost.style.top = `${clientY - 20}px`;
						ghost.style.left = `${wrapper.getBoundingClientRect().left + 24}px`;
					}

					function removeGhost() {
						if (ghost) { ghost.remove(); ghost = null; }
					}

					// --- Auto-scroll ---
					let lastDragY = 0;

					function updateAutoScroll(clientY: number) {
						lastDragY = clientY;
						const sc = getScrollContainer();
						const rect = sc.getBoundingClientRect();
						const edge = 60;
						const maxSpeed = 12;
						let speed = 0;
						if (clientY < rect.top + edge) {
							speed = -maxSpeed * Math.max(0, 1 - (clientY - rect.top) / edge);
						} else if (clientY > rect.bottom - edge) {
							speed = maxSpeed * Math.max(0, 1 - (rect.bottom - clientY) / edge);
						}
						if (scrollRAF) cancelAnimationFrame(scrollRAF);
						if (Math.abs(speed) > 0.5) {
							const tick = () => {
								sc.scrollBy(0, speed);
								if (dragging && activeBlock) {
									currentDropPos = dropPosAtY(editorView, lastDragY, activeBlock.pos);
									if (currentDropPos !== null) showDropLine(currentDropPos);
								}
								scrollRAF = requestAnimationFrame(tick);
							};
							scrollRAF = requestAnimationFrame(tick);
						}
					}

					function stopAutoScroll() {
						if (scrollRAF) { cancelAnimationFrame(scrollRAF); scrollRAF = null; }
					}

					// --- Drag lifecycle ---
					function startDrag() {
						// Reactive-freeze bail (PLAN-2179 DR-1): never begin a reorder
						// on a frozen editor (e.g. a freeze between handle-mousedown and
						// the drag-threshold move).
						if (!activeBlock || !editorView.editable) return;
						hideMenu();
						dragging = true;
						activeBlock.dom.style.opacity = '0.2';
						handle.classList.add('active');
						editorView.dom.style.pointerEvents = 'none';
						editorView.dom.blur();
						createGhost(activeBlock.dom);
					}

					function moveDrag(clientY: number) {
						if (!dragging || !activeBlock) return;
						currentDropPos = dropPosAtY(editorView, clientY, activeBlock.pos);
						if (currentDropPos !== null) {
							showDropLine(currentDropPos);
						} else {
							hideDropLine();
						}
						moveGhost(clientY);
						updateAutoScroll(clientY);
					}

					function endDrag() {
						if (!dragging || !activeBlock) return;
						stopAutoScroll();
						editorView.dom.style.pointerEvents = '';

						// Reactive-freeze bail (PLAN-2179 DR-1): if a freeze landed
						// mid-drag, skip the move dispatch but still run the cleanup
						// below so the ghost/opacity/drop-line don't dangle. executeMove
						// also self-guards on `view.editable` as a final backstop.
						if (editorView.editable && currentDropPos !== null && currentDropPos !== activeBlock.pos) {
							try {
								executeMove(editorView, activeBlock.pos, activeBlock.node, currentDropPos);
							} catch (e) {
								console.warn('Block move failed:', e);
							}
						}

						if (activeBlock.dom) activeBlock.dom.style.opacity = '';
						handle.classList.remove('active');
						dragging = false;
						currentDropPos = null;
						activeBlock = null;
						hideDropLine();
						hideHandle();
						removeGhost();
					}

					function cancelDrag() {
						stopAutoScroll();
						editorView.dom.style.pointerEvents = '';
						if (activeBlock?.dom) activeBlock.dom.style.opacity = '';
						handle.classList.remove('active');
						dragging = false;
						pendingDrag = false;
						currentDropPos = null;
						hideDropLine();
						removeGhost();
					}

					// --- Mouse events ---
					function onMouseMove(e: MouseEvent) {
						// Reactive-freeze choke (PLAN-2179 DR-1): a frozen editor shows
						// no handle, so no hover/click/drag interaction can start. This
						// (plus update() below) is what lets `editable={!peeking}` shed
						// the handle WITHOUT remounting the editor.
						if (!editorView.editable) { hideHandle(); return; }
						if (dragging || menuOpen) return;
						hoverMode = true;
						userHasInteracted = true;
						const editorRect = editorView.dom.getBoundingClientRect();
						const block = blockAtCoords(editorView, editorRect.left + 50, e.clientY);
						if (block) {
							activeBlock = block;
							positionHandle(block.dom);
						} else {
							activeBlock = null;
							hideHandle();
						}
					}

					function onMouseUp() {
						if (dragging) endDrag();
					}

					function onMouseLeave() {
						if (!dragging && !menuOpen) {
							hoverMode = false;
							activeBlock = null;
							hideHandle();
						}
					}

					// Desktop: click = menu, mousedown+move = drag
					let mouseDownOnHandle = false;
					let mouseStartY = 0;

					/**
					 * Should this plugin's WINDOW-level listeners stand down? (BUG-2453)
					 *
					 * The owner is the editor surface asking to act — `editorView.dom` —
					 * never `event.target`, which during a straddling gesture is
					 * whatever the pointer happens to be over. A viewer portaled to
					 * `<body>` does not contain the editor, so the helper answers true
					 * and these handlers decline.
					 *
					 * Returns FALSE on an empty lease stack, so with no viewer open
					 * every path below behaves exactly as it did before — which is the
					 * property the empty-stack legs of the test pin.
					 */
					function dragBlocked(): boolean {
						return isBlockedByModal(editorView.dom);
					}

					/**
					 * Tear a block gesture down mid-flight (BUG-2453).
					 *
					 * ABORT RATHER THAN EARLY-RETURN, the same choice `ItemGraph`'s
					 * `abortPan` makes for its captured pan. An early return alone
					 * leaves `dragging` latched, the block at 20% opacity, the ghost
					 * under the user's cursor and `pointerEvents: none` on the editor
					 * — a half-drag frozen onto a surface that is now behind a viewer,
					 * with nothing left to deliver the event that would have ended it.
					 *
					 * `cancelDrag` is the existing teardown and is what makes this a
					 * small change: it restores every visual and, unlike `endDrag`,
					 * never calls `executeMove`. Aborting therefore cannot commit the
					 * reorder — which is the actual defect here, since the drop landed
					 * in a document the user could not see.
					 *
					 * `mouseDownOnHandle` is cleared HERE because it is the one piece
					 * of gesture state `cancelDrag` does not own — it describes a
					 * mouse press that has not become a drag yet, and leaving it set
					 * would let the first mouseup after the viewer closes open a menu
					 * for a pointer-down the user has long forgotten. (`pendingDrag`,
					 * its touch counterpart, IS cleared by `cancelDrag`, so it is not
					 * repeated here.)
					 *
					 * `activeBlock` is nulled to match `endDrag`, which does the same
					 * as its last act. This is CONSISTENCY, not a defect being closed:
					 * no path was found that acts on a stale `activeBlock` after an
					 * abort, because every consumer either re-derives it (`update`,
					 * the wrapper `mousemove`) or is reached only through a flag this
					 * function has just cleared. Left populated it would still be a
					 * teardown that ends in a different state depending on which door
					 * it came through, which is how the next such path becomes a bug.
					 */
					function abortDrag() {
						mouseDownOnHandle = false;
						cancelDrag();
						activeBlock = null;
						// Matches `endDrag`'s own last act. The handle is invisible
						// behind the viewer either way; hiding it means the editor is
						// not left mid-hover when the viewer closes.
						hideHandle();
					}

					handle.addEventListener('mousedown', (e) => {
						e.preventDefault();
						e.stopPropagation();
						mouseDownOnHandle = true;
						mouseStartY = e.clientY;
					});

					function onMouseMoveGlobal(e: MouseEvent) {
						// STRADDLE GATE (BUG-2453) — the press may have landed before
						// the viewer opened. Guarded ABOVE the threshold check, so a
						// press that has not yet become a drag cannot become one while
						// something is in front of the editor.
						if (dragBlocked()) {
							if (dragging || mouseDownOnHandle) abortDrag();
							return;
						}
						if (mouseDownOnHandle && !dragging) {
							if (Math.abs(e.clientY - mouseStartY) > 5) {
								mouseDownOnHandle = false;
								startDrag();
							}
						}
						if (dragging) {
							moveDrag(e.clientY);
						}
					}

					function onMouseUpGlobal(e: MouseEvent) {
						// STRADDLE GATE (BUG-2453), above the click branch and not
						// inside the `dragging` one. This handler has TWO jobs: it ends
						// a drag, and on a press that never moved it opens the block
						// menu. A guard placed inside the drag arm would still let a
						// mouseup released over a frontmost viewer pop a menu open on
						// the inert editor beneath it.
						if (dragBlocked()) {
							if (dragging || mouseDownOnHandle) abortDrag();
							return;
						}
						if (mouseDownOnHandle && !dragging) {
							// It was a click — open menu
							mouseDownOnHandle = false;
							if (menuOpen) {
								hideMenu();
							} else {
								showMenu();
							}
							return;
						}
						mouseDownOnHandle = false;
						if (dragging) endDrag();
					}

					// --- Touch events ---
					handle.addEventListener('touchstart', (e) => {
						e.preventDefault();
						e.stopPropagation();
						pendingDrag = true;
						pendingTouchY = e.touches[0].clientY;
					}, { passive: false });

					function onTouchMove(e: TouchEvent) {
						// STRADDLE GATE (BUG-2453). Above the `preventDefault()` below:
						// while a viewer is in front the touch belongs to it — swallowing
						// the move here would break scrolling inside the thing the user
						// is actually looking at.
						if (dragBlocked()) {
							if (dragging || pendingDrag) abortDrag();
							return;
						}
						const touchY = e.touches[0].clientY;
						if (pendingDrag && !dragging) {
							if (Math.abs(touchY - pendingTouchY) > 8) {
								startDrag();
								pendingDrag = false;
							} else {
								return;
							}
						}
						if (!dragging) return;
						e.preventDefault();
						moveDrag(touchY);
					}

					function onTouchEnd(e: TouchEvent) {
						// STRADDLE GATE (BUG-2453) — the tap-opens-menu branch below is
						// this handler's version of the mouseup one, and needs the same
						// gate for the same reason.
						if (dragBlocked()) {
							if (dragging || pendingDrag) abortDrag();
							return;
						}
						if (pendingDrag) {
							// Tap on handle → open menu
							pendingDrag = false;
							if (menuOpen) {
								hideMenu();
							} else {
								showMenu();
							}
							return;
						}
						if (!dragging) return;
						e.preventDefault();
						endDrag();
					}

					function onEditorInteraction() {
						userHasInteracted = true;
					}

					// --- Attach listeners ---
					wrapper.addEventListener('mousemove', onMouseMove);
					wrapper.addEventListener('mouseleave', onMouseLeave);
					wrapper.addEventListener('click', onEditorInteraction);
					wrapper.addEventListener('touchend', onEditorInteraction, { passive: true });
					window.addEventListener('mousemove', onMouseMoveGlobal);
					window.addEventListener('mouseup', onMouseUpGlobal);
					window.addEventListener('touchmove', onTouchMove, { passive: false });
					window.addEventListener('touchend', onTouchEnd, { passive: false });

					return {
						update(view) {
							// Reactive-freeze choke (PLAN-2179 DR-1): setEditable(false)
							// runs an updateState, and ProseMirror recomputes view.editable
							// BEFORE this plugin update fires — so a freeze hides the handle
							// synchronously here, no editor remount required.
							if (!editorView.editable) { hideHandle(); return; }
							if (dragging || menuOpen) return;
							if (hoverMode) return;
							if (!userHasInteracted) return;

							const { selection } = view.state;
							if (selection.empty) {
								const block = blockAtPos(view, selection.from);
								if (block) {
									activeBlock = block;
									positionHandle(block.dom);
								} else {
									activeBlock = null;
									hideHandle();
								}
							}
						},
						destroy() {
							stopAutoScroll();
							removeGhost();
							hideMenu();
							handle.remove();
							dropLine.remove();
							menu.remove();
							menuBackdrop.remove();
							attachInput.remove();
							wrapper.removeEventListener('mousemove', onMouseMove);
							wrapper.removeEventListener('mouseleave', onMouseLeave);
							wrapper.removeEventListener('click', onEditorInteraction);
							window.removeEventListener('mousemove', onMouseMoveGlobal);
							window.removeEventListener('mouseup', onMouseUpGlobal);
							window.removeEventListener('touchmove', onTouchMove);
							window.removeEventListener('touchend', onTouchEnd);
						},
					};
				},
			}),
		];
	},
});
