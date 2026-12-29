<script lang="ts">
	import { untrack } from 'svelte';
	import { modKeyLabel } from '#lib/utils/platform.ts';
	import { page } from '$app/state';
	import { titleStore } from '#lib/stores/title.svelte.ts';
	import { api, isPlanLimitError } from '#lib/api/client.ts';
	import { showPlanLimitToast } from '#lib/billing/planLimitToast.ts';
	import type { Collection, Item, ItemConventionMetadata } from '#lib/types/index.ts';
	import { conventionCreatePayload } from '#lib/conventions/createPayload.ts';
	import { parseFields, parseSchema, itemUrlId, formatItemRef } from '#lib/types/index.ts';
	import { toastStore } from '#lib/stores/toast.svelte.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { titleLimitError } from '#lib/items/titleLimit.ts';
	import { contentOutcomeNotice, contentWriteFor, holdsWhatWasSent, isContentNotAppliedUnconfirmed, isEditsNotStoredRefusal, pendingEditsReason, prunedEditsNotice, stillOnBase } from '#lib/items/contentWrite.ts';
	import { pendingEditsDialog } from '#lib/stores/pendingEditsDialog.svelte.ts';
	import { createScrollRestoration } from '#lib/scroll/restore.svelte.ts';
	import { exportAndDownloadArtifact, importArtifactFile } from '#lib/utils/artifacts.ts';
	import { SvelteSet, SvelteMap } from 'svelte/reactivity';
	import Button from '#lib/components/common/Button.svelte';
	import PageHeader from '#lib/components/common/PageHeader.svelte';
	import AgentTermsLegend from '#lib/components/agent/AgentTermsLegend.svelte';
	import { termTitle, enforcementLabel } from '#lib/agent/agentTerms.ts';
	import EmptyState from '#lib/components/common/EmptyState.svelte';
	import StaleBodyDot from '#lib/components/common/StaleBodyDot.svelte';
	import { isBodyStale } from '#lib/items/staleBody.ts';
	import { canCreateIn } from '#lib/collections/canCreateIn.ts';
	import { artifactSlugFor } from '#lib/collections/artifactSlug.ts';
	import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
	import { uniqueStrings } from '#lib/utils/unique.ts';

	const TRIGGERS = ['always','on-task-start','on-task-complete','on-implement','on-commit','on-pr-create','on-plan-start','on-plan-complete','on-plan'] as const;
	type Trigger = typeof TRIGGERS[number];

	const TRIGGER_META: Record<Trigger, { icon: string; label: string }> = {
		'always':            { icon: '\u{1F504}', label: 'Always' },
		'on-task-start':     { icon: '\u25B6\uFE0F',  label: 'On Task Start' },
		'on-task-complete':  { icon: '\u2705',   label: 'On Task Complete' },
		'on-implement':      { icon: '\u{1F528}', label: 'On Implement' },
		'on-commit':         { icon: '\u{1F4BE}', label: 'On Commit' },
		'on-pr-create':      { icon: '\u{1F500}', label: 'On PR Create' },
		'on-plan-start':     { icon: '\u{1F3C1}', label: 'On Plan Start' },
		'on-plan-complete':  { icon: '\u{1F389}', label: 'On Plan Complete' },
		'on-plan':           { icon: '\u{1F4CB}', label: 'On Plan' },
	};

	function triggerMeta(t: string): { icon: string; label: string } {
		return TRIGGER_META[t as Trigger] ?? { icon: '\u{1F514}', label: t };
	}

	const CATEGORIES = ['git', 'quality', 'pm', 'docs', 'build', 'custom'] as const;
	const SURFACES = ['all','backend','frontend','mobile','docs','devops'] as const;
	const ENFORCEMENT_LEVELS = ['must','should','nice-to-have'] as const;

	let workspace = $derived(page.params.workspace ?? '');
	let username = $derived(page.params.username ?? '');
	let conventions = $state<Item[]>([]);
	let conventionsCollection = $state<Collection | null>(null);
	let loading = $state(true);

	// Scroll position restoration (BUG-1425).
	const scrollRestoration = createScrollRestoration({
		// `conventionsCollection` flips null on workspace change. Length
		// gate omitted.
		ready: () => !loading && conventionsCollection !== null,
		persistKey: () =>
			workspace
				? `pad-last-scroll-${workspace}-${page.url.pathname}${page.url.search}`
				: null,
	});
	export const snapshot = scrollRestoration.snapshot;

	let expandedSlug = $state<string | null>(null);
	let collapsedGroups = new SvelteSet<string>();
	let showCreate = $state(false);
	// Create and import render only for an account that may create here
	// (BUG-3264); the server refuses the rest. An artifact may be either kind,
	// so import needs either collection.
	// BUG-3481: addressed by the collections' CURRENT slugs, so a renamed
	// conventions or playbooks collection keeps this page working.
	const conventionsSlug = $derived(artifactSlugFor(workspace, 'convention'));
	const playbooksSlug = $derived(artifactSlugFor(workspace, 'playbook'));
	let canCreateConvention = $derived(canCreateIn(conventionsSlug));
	let canImport = $derived(canCreateIn(conventionsSlug) || canCreateIn(playbooksSlug));
	let creating = $state(false);
	let confirmDelete = $state<string | null>(null);
	let searchQuery = $state('');
	let filterScope = $state<string>('');
	let filterPriority = $state<string>('');

	// Inline editing state
	let editingSlug = $state<string | null>(null);
	let editContent = $state('');
	let saving = $state(false);

	// Artifact export/import state. `importing` gates the import button while a
	// POST is in flight; `exportingSlug` tracks which row's Export is busy.
	let exportingSlug = $state<string | null>(null);
	let importing = $state(false);
	let importInputEl = $state<HTMLInputElement | null>(null);

	// Inline create form state
	let newTitle = $state('');
	let newCategory = $state<typeof CATEGORIES[number]>('custom');
	let newTrigger = $state<string>('always');
	let newSurface = $state<string>('all');
	let newEnforcement = $state<typeof ENFORCEMENT_LEVELS[number]>('should');
	let newCommands = $state('');
	let newContent = $state('');

	$effect(() => {
		const cs = conventionsSlug;
		if (workspace) {
			const ws = workspace;
			untrack(() => {
				loadConventions(ws, cs);
				loadConventionsCollection(ws, cs);
			});
		}
	});

	async function loadConventions(ws: string, cs: string = conventionsSlug) {
		loading = true;
		// Dropped when the route or the resolved slug moved while in flight.
		const current = () => ws === workspace && cs === conventionsSlug;
		try {
			const list = await api.items.listAllByCollection(ws, cs, { include_archived: false });
			if (!current()) return;
			conventions = list;
		} catch {
			if (!current()) return;
			conventions = [];
		} finally {
			if (current()) loading = false;
		}
	}

	async function loadConventionsCollection(ws: string, cs: string) {
		// Clear any previous workspace's schema before the fetch. Until the new
		// response lands, createTriggers/createSurfaces fall back to the
		// hardcoded software defaults — correct for a workspace whose schema
		// we have not yet observed. This prevents the in-flight window from
		// rendering the previous workspace's vocabulary on the new page.
		conventionsCollection = null;
		try {
			const coll = await api.collections.get(ws, cs);
			// Stale-response guard: if the user has since moved to another
			// workspace, or the conventions collection resolved to another slug
			// (BUG-3481), drop the result rather than overwriting newer state.
			if (ws !== workspace || cs !== conventionsSlug) return;
			conventionsCollection = coll;
		} catch {
			if (ws !== workspace || cs !== conventionsSlug) return;
			conventionsCollection = null;
		}
	}

	let schemaTriggers = $derived.by<readonly string[]>(() => {
		if (!conventionsCollection) return [];
		const schema = parseSchema(conventionsCollection);
		const field = schema.fields.find((f) => f.key === 'trigger');
		return field?.options ?? [];
	});

	let schemaSurfaces = $derived.by<readonly string[]>(() => {
		if (!conventionsCollection) return [];
		const schema = parseSchema(conventionsCollection);
		const field = schema.fields.find((f) => f.key === 'scope');
		return field?.options ?? [];
	});

	let createTriggers = $derived<readonly string[]>(
		schemaTriggers.length > 0 ? schemaTriggers : (TRIGGERS as readonly string[])
	);
	let createSurfaces = $derived<readonly string[]>(
		schemaSurfaces.length > 0 ? schemaSurfaces : (SURFACES as readonly string[])
	);

	// When schema-driven options load (or change), snap the create-form selections
	// into the effective list. This prevents the <select> from showing a phantom
	// value that isn't actually in its <option>s.
	$effect(() => {
		if (createTriggers.length > 0 && !createTriggers.includes(newTrigger)) {
			newTrigger = createTriggers[0];
		}
	});
	$effect(() => {
		if (createSurfaces.length > 0 && !createSurfaces.includes(newSurface)) {
			newSurface = createSurfaces[0];
		}
	});

	let hasActiveFilters = $derived(searchQuery !== '' || filterScope !== '' || filterPriority !== '');

	// Expose the union of the effective create-form surfaces plus any scopes
	// discovered on loaded items, so filter dropdowns show scopes from
	// non-software templates (e.g. hiring's sourcing/screening/interviewing/offers).
	let allSurfaces = $derived.by(() => {
		const base = createSurfaces;
		const known = new Set<string>(base);
		const extra = new Set<string>();
		for (const c of conventions) {
			const s = getPrimarySurface(c);
			if (s && !known.has(s)) extra.add(s);
		}
		return [
			...base,
			...Array.from(extra).sort(),
		];
	});

	let filtered = $derived.by(() => {
		let items = conventions;
		if (searchQuery) {
			const q = searchQuery.toLowerCase();
			items = items.filter(i => i.title.toLowerCase().includes(q) || (i.content ?? '').toLowerCase().includes(q));
		}
		if (filterScope) {
			items = items.filter(i => getPrimarySurface(i) === filterScope);
		}
		if (filterPriority) {
			items = items.filter(i => getEnforcement(i) === filterPriority);
		}
		return items;
	});

	let grouped = $derived.by(() => {
		const groups: { trigger: string; items: Item[]; activeCount: number; editableActive: number; editableInactive: number }[] = [];
		const byTrigger = new SvelteMap<string, Item[]>();
		for (const item of filtered) {
			const fields = parseFields(item);
			const t = getConvention(item).trigger || (typeof fields.trigger === 'string' ? fields.trigger : '') || 'always';
			if (!byTrigger.has(t)) byTrigger.set(t, []);
			byTrigger.get(t)!.push(item);
		}
		const knownOrder = createTriggers;
		const extraTriggers = Array.from(byTrigger.keys())
			.filter((t) => !knownOrder.includes(t))
			.sort((a, b) => a.localeCompare(b));
		const orderedTriggers = [...knownOrder, ...extraTriggers];
		for (const trigger of orderedTriggers) {
			const items = byTrigger.get(trigger);
			if (!items || items.length === 0) continue;
			const activeCount = items.filter(i => parseFields(i).status === 'active').length;
			// The bulk buttons write each row, so they count only the rows the
			// caller may edit (BUG-3266); an item grant can make that a subset.
			const editable = items.filter(i => workspaceStore.canEditItem(i));
			const editableActive = editable.filter(i => parseFields(i).status === 'active').length;
			groups.push({ trigger, items, activeCount, editableActive, editableInactive: editable.length - editableActive });
		}
		return groups;
	});

	async function toggleStatus(item: Item) {
		// Not during a bulk run: its failure handling owns the rows' status
		// until it ends (TASK-2204).
		if (!workspace || bulkBusy || !workspaceStore.canEditItem(item)) return;
		const fields = parseFields(item);
		const wasActive = fields.status === 'active';
		const newStatus = wasActive ? 'disabled' : 'active';

		// Optimistic update
		const oldFields = item.fields;
		fields.status = newStatus;
		item.fields = JSON.stringify(fields);
		conventions = [...conventions];

		try {
			// BUG-3049: patch the one key this toggle owns. The optimistic
			// update above still writes the whole local blob (it is local
			// state, reverted on failure); only the WIRE shape changes, so a
			// concurrent edit to another field cannot be reverted by this
			// write.
			await api.items.update(workspace, item.id, { fields_patch: { status: newStatus } });
			toastStore.show(wasActive ? 'Convention disabled' : 'Convention enabled', 'success');
		} catch {
			// Revert
			item.fields = oldFields;
			conventions = [...conventions];
			toastStore.show('Failed to update convention', 'error');
		}
	}

	function toggleGroup(trigger: string) {
		if (collapsedGroups.has(trigger)) collapsedGroups.delete(trigger);
		else collapsedGroups.add(trigger);
	}

	function toggleExpand(slug: string) {
		expandedSlug = expandedSlug === slug ? null : slug;
	}

	async function handleCreate() {
		if (!newTitle.trim() || creating || !workspace) return;
		// BUG-3115: refuse a too-long title before sending; the form keeps it.
		const limitError = titleLimitError(newTitle.trim());
		if (limitError) {
			toastStore.show(limitError, 'error');
			return;
		}
		creating = true;
		try {
			const data = conventionCreatePayload(
				newTitle.trim(),
				newContent.trim(),
				buildConventionMetadata()
			);
			const created = await api.items.create(workspace, conventionsSlug, data);
			// A reload that read after the create may already hold it (TASK-3539).
			if (!conventions.some((c) => c.id === created.id)) conventions = [...conventions, created];
			toastStore.show('Convention created', 'success');
			resetForm();
		} catch (err: unknown) {
			if (isPlanLimitError(err)) {
				showPlanLimitToast(err);
			} else {
				toastStore.show((err as Error)?.message || 'Failed to create convention', 'error');
			}
		} finally {
			creating = false;
		}
	}

	function resetForm() {
		showCreate = false;
		newTitle = '';
		newCategory = 'custom';
		newTrigger = 'always';
		newSurface = 'all';
		newEnforcement = 'should';
		newCommands = '';
		newContent = '';
	}

	async function deleteConvention(item: Item) {
		if (!workspace) return;
		try {
			await api.items.delete(workspace, item.id);
			conventions = conventions.filter(c => c.id !== item.id);
			toastStore.show('Convention deleted', 'success');
			confirmDelete = null;
			expandedSlug = null;
		} catch {
			toastStore.show('Failed to delete convention', 'error');
		}
	}

	// The row the edit STARTED from (BUG-3050 U1): its body and token, not the
	// current list row's, which a live refresh may have replaced while editing.
	let editBase: Pick<Item, 'content' | 'seq' | 'updated_at'> | null = null;

	// TASK-2257 (C69): trigger, surface and enforcement were settable only at
	// creation; changing on-commit to on-pr-create meant delete and recreate.
	// The edit form carries them, and a change is sent as a plain fields_patch
	// of the ORDINARY keys (what agents obey). The server keeps the reserved
	// `convention` copy (what this page reads) in step in the same write.
	let editTrigger = $state('');
	let editSurface = $state('');
	let editEnforcement = $state('');
	let editMetaBase = $state({ trigger: '', surface: '', enforcement: '' });

	function startEditing(item: Item) {
		editingSlug = item.slug;
		editContent = item.content ?? '';
		editBase = { content: item.content, seq: item.seq, updated_at: item.updated_at };
		const meta = getConvention(item);
		editMetaBase = {
			trigger: meta.trigger || 'always',
			surface: getPrimarySurface(item),
			enforcement: getEnforcement(item)
		};
		editTrigger = editMetaBase.trigger;
		editSurface = editMetaBase.surface;
		editEnforcement = editMetaBase.enforcement;
	}

	// The options a select offers: the schema's, plus the stored value when the
	// schema no longer lists it, so opening the editor never changes a value.
	function withCurrent(options: readonly string[], current: string): string[] {
		return options.includes(current) || !current ? [...options] : [current, ...options];
	}

	function metadataPatch(): Record<string, unknown> | null {
		const patch: Record<string, unknown> = {};
		if (editTrigger !== editMetaBase.trigger) patch.trigger = editTrigger;
		if (editSurface !== editMetaBase.surface) {
			patch.scope = editSurface;
			patch.surfaces = [editSurface];
		}
		if (editEnforcement !== editMetaBase.enforcement) {
			patch.enforcement = editEnforcement;
			patch.priority = editEnforcement;
		}
		return Object.keys(patch).length > 0 ? patch : null;
	}

	async function saveEditing(item: Item) {
		// Edit access can end while the form is open; the draft stays on
		// screen to copy, but nothing is sent (BUG-3266).
		if (!workspace || saving || !workspaceStore.canEditItem(item)) return;
		// BUG-3050 U1: the body goes only when it CHANGED, and then with the
		// token of the row the edit started from, so edits an open tab has not
		// stored yet are refused (409 content_pending_flush) rather than replaced.
		const contentWrite = contentWriteFor(editContent, editBase ?? item);
		const metaPatch = metadataPatch();
		if (!('content' in contentWrite) && !metaPatch) {
			editingSlug = null;
			return;
		}
		const write = metaPatch ? { ...contentWrite, fields_patch: metaPatch } : contentWrite;
		// The context this save belongs to, for the re-read after a refusal (TASK-3548).
		const savedWs = workspace;
		const savedEpoch = authStore.identityEpoch;
		saving = true;
		try {
			let updated: Item;
			try {
				updated = await api.items.update(workspace, item.id, write);
			} catch (err) {
				if (!isEditsNotStoredRefusal(err)) throw err;
				const reason = pendingEditsReason(err);
				if (!(await pendingEditsDialog.request(formatItemRef(item) ?? item.title, 'save', reason))) {
					toastStore.show(
						reason === 'set_aside'
							? "Not saved: the edits an editor upgrade set aside were kept. Your text is still here."
							: "Not saved: the open tab's edits were kept. Your text is still here.",
						'info'
					);
					return;
				}
				// TASK-3548: an unconfirmed-edits refusal moved the row's seq, so
				// the overwrite carries the fresh token while the body is still the
				// one this edit started from.
				const base = editBase ?? item;
				// By id: the refused write may have renamed the item (a title change moves the slug).
				const refusedId = item.id;
				const fresh = isContentNotAppliedUnconfirmed(err) ? await api.items.get(workspace, refusedId) : null;
				if (workspace !== savedWs || authStore.identityEpoch !== savedEpoch) return;
				// Only while the row holds what this save sent besides the body.
				const resend =
					fresh && stillOnBase(fresh, base.content ?? '') && holdsWhatWasSent(fresh, { fields_patch: metaPatch ?? undefined })
						? { ...write, ...contentWriteFor(editContent, fresh) }
						: write;
				updated = await api.items.update(workspace, refusedId, { ...resend, overwrite_pending_edits: true });
			}
			const idx = conventions.findIndex(c => c.id === item.id);
			if (idx !== -1) conventions[idx] = updated;
			conventions = [...conventions];
			editingSlug = null;
			// BUG-3230 U2: an overwrite that deleted another tab's edits says so;
			// U3: a body applied to an open tab's live document says so.
			const discarded = prunedEditsNotice(updated) ?? contentOutcomeNotice(updated);
			if (discarded) toastStore.show(`Convention updated. ${discarded}`, 'info');
			else toastStore.show('Convention updated', 'success');
		} catch (err) {
			toastStore.show((err as Error)?.message || 'Failed to update convention', 'error');
		} finally {
			saving = false;
		}
	}

	function cancelEditing() {
		editingSlug = null;
		editContent = '';
	}

	async function handleExport(item: Item) {
		if (!workspace || exportingSlug) return;
		exportingSlug = item.slug;
		try {
			await exportAndDownloadArtifact(workspace, itemUrlId(item));
			toastStore.show('Convention exported', 'success');
		} catch (err: unknown) {
			toastStore.show(
				err instanceof Error ? err.message : 'Failed to export convention',
				'error'
			);
		} finally {
			exportingSlug = null;
		}
	}

	// Open the hidden file-picker. The selected file is handled entirely in
	// `onImportFileChange` (the change-event handler) — we never route the
	// file through a `$state` that an `$effect` reads (CONVE-1688).
	function openImportPicker() {
		importInputEl?.click();
	}

	async function onImportFileChange(e: Event) {
		const input = e.currentTarget as HTMLInputElement;
		const file = input.files?.[0];
		// Reset the input synchronously so picking the same file again still
		// fires a change event next time.
		input.value = '';
		if (!file || !workspace || importing) return;
		// Snapshot the reactive workspace/username BEFORE the first await. If the
		// user switches workspace mid-import, the follow-up get, the deep link,
		// and the list refresh must target the workspace the import went to —
		// not whatever `workspace`/`username` have since become.
		const ws = workspace;
		const user = username;
		importing = true;
		try {
			const result = await importArtifactFile(ws, file);
			// Surface each warning (coerced fields, renamed slug, forced-draft)
			// as its own info toast so none get lost behind the success line.
			for (const warning of result.warnings) {
				toastStore.show(warning, 'info', 6000);
			}
			// The import endpoint returns ref + slug but not the destination
			// collection, and item-detail routes are collection-scoped
			// (/{user}/{ws}/{collection}/{slug}). Resolve the created item to
			// build an accurate deep link; if that lookup fails, still report
			// success without a link rather than 404-ing the user.
			let link: string | undefined;
			try {
				const created = await api.items.get(ws, result.ref);
				if (created.collection_slug) {
					link = `/${user}/${ws}/${created.collection_slug}/${itemUrlId(created)}`;
				}
			} catch {
				link = undefined;
			}
			toastStore.show(`Imported ${result.ref} as a draft`, 'success', 6000, link);
			// Refresh the list so a newly-imported convention shows up.
			loadConventions(ws);
		} catch (err: unknown) {
			toastStore.show(
				err instanceof Error ? err.message : 'Failed to import artifact',
				'error',
				6000
			);
		} finally {
			importing = false;
		}
	}

	// TASK-2204 (audit C70): one write per convention, PACED, because N
	// back-to-back writes is the documented way to trip the API limiter (10/s,
	// shared with the page's own refreshes). Each failure reverts its own row
	// and the toast reports the true count. A workspace switch mid-run stops it:
	// the rows left belong to the page being left.
	const BULK_WRITE_PACE_MS = 250;
	let bulkBusy = $state(false);

	async function bulkToggleGroup(group: { trigger: string; items: Item[] }, enable: boolean) {
		if (!workspace || bulkBusy) return;
		const ws = workspace;
		const owner = username;
		const epoch = authStore.identityEpoch;
		// Owner and slug (two owners may share a slug) and the signed-in identity.
		const sameContext = () => workspace === ws && username === owner && authStore.identityEpoch === epoch;
		const targetStatus = enable ? 'active' : 'disabled';
		const toUpdate = group.items.filter(i => {
			if (!workspaceStore.canEditItem(i)) return false;
			const s = parseFields(i).status;
			return enable ? s !== 'active' : s === 'active';
		});
		if (toUpdate.length === 0) return;
		bulkBusy = true;
		let done = 0;
		let failed = 0;
		let stopped = false;
		try {
			for (const [i, item] of toUpdate.entries()) {
				if (i > 0) await new Promise((r) => setTimeout(r, BULK_WRITE_PACE_MS));
				if (!sameContext()) { stopped = true; break; }
				const oldStatus = parseFields(item).status;
				const fields = parseFields(item);
				fields.status = targetStatus;
				item.fields = JSON.stringify(fields);
				conventions = [...conventions];
				try {
					// BUG-3049: status-only patch, per row. Same reasoning as
					// toggleStatus above — the local blob write is optimistic UI
					// state, the wire write names only the key it owns.
					await api.items.update(ws, item.id, { fields_patch: { status: targetStatus } });
					done++;
				} catch {
					// Only the key this run wrote, and only if it still holds this
					// run's value: a single toggle on the row meanwhile wins.
					// A row a refresh replaced already shows the server's answer;
					// only a row still on screen carries this run's optimistic
					// value.
					const now = parseFields(item);
					if (conventions.includes(item) && now.status === targetStatus) {
						now.status = oldStatus;
						item.fields = JSON.stringify(now);
						conventions = [...conventions];
					}
					failed++;
				}
			}
		} finally {
			bulkBusy = false;
		}
		if (stopped || !sameContext()) return;
		const verb = enable ? 'enabled' : 'disabled';
		if (failed === 0) {
			toastStore.show(`${done} convention${done === 1 ? '' : 's'} ${verb}`, 'success');
		} else {
			toastStore.show(`${done} ${verb}, ${failed} failed. Try again for the rest.`, 'error');
		}
	}

	function clearFilters() {
		searchQuery = '';
		filterScope = '';
		filterPriority = '';
	}

	function isActive(item: Item): boolean {
		return parseFields(item).status === 'active';
	}

	function getScope(item: Item): string {
		return getPrimarySurface(item);
	}

	function getPriority(item: Item): string {
		return getEnforcement(item);
	}

	function getConvention(item: Item): ItemConventionMetadata {
		if (item.convention) return item.convention;
		const fields = parseFields(item);
		return {
			category: typeof fields.category === 'string' ? fields.category : undefined,
			trigger: typeof fields.trigger === 'string' ? fields.trigger : undefined,
			surfaces: typeof fields.scope === 'string' ? [fields.scope] : undefined,
			enforcement: typeof fields.enforcement === 'string' ? fields.enforcement : typeof fields.priority === 'string' ? fields.priority : undefined,
			commands: Array.isArray(fields.commands) ? fields.commands.filter((value): value is string => typeof value === 'string') : undefined
		};
	}

	function getPrimarySurface(item: Item): string {
		return getConvention(item).surfaces?.[0] ?? 'all';
	}

	function getEnforcement(item: Item): string {
		return getConvention(item).enforcement ?? 'should';
	}

	function buildConventionMetadata(): ItemConventionMetadata {
		return {
			category: newCategory === 'custom' ? '' : newCategory,
			trigger: newTrigger,
			surfaces: [newSurface],
			enforcement: newEnforcement,
			commands: newCommands
				.split('\n')
				.map((value) => value.trim())
				.filter(Boolean)
		};
	}

	// The browser tab names this section (TASK-2261, audit C99). Pathname is
	// read so a reuse across workspaces re-sets it (see activity/+page.svelte).
	$effect(() => {
		page.url.pathname;
		titleStore.setPageTitle({ section: 'Conventions', item: null });
	});
</script>

<div class="conventions-page">
	{#if loading}
		<div class="loading">Loading conventions...</div>
	{:else}
		<PageHeader title="Conventions" description="Rules that guide agent behavior in this project">
			{#snippet actions()}
				<a href="/{username}/{workspace}/library" class="btn btn-secondary">Browse Library</a>
				{#if canImport}
				<Button
					variant="secondary"
					disabled={importing}
					onclick={openImportPicker}
					title="Import a convention or playbook from a .pad.md artifact"
				>
					{importing ? 'Importing…' : 'Import artifact'}
				</Button>
				{/if}
				{#if canCreateConvention}
				<Button variant="primary" onclick={() => (showCreate = !showCreate)}>
					{showCreate ? 'Cancel' : '+ New Convention'}
				</Button>
				{/if}
				<input
					bind:this={importInputEl}
					type="file"
					accept=".md,text/markdown"
					class="visually-hidden-input"
					aria-label="Import a convention file"
					onchange={onImportFileChange}
				/>
			{/snippet}
		</PageHeader>
		<AgentTermsLegend scopeWord="Surface" />

		{#if showCreate && canCreateConvention}
			<form class="create-form" onsubmit={(e) => { e.preventDefault(); handleCreate(); }}>
				<input aria-label="Convention title" type="text" bind:value={newTitle} placeholder="Convention title..." class="input-title" required />
				<div class="form-row">
					<label class="form-field">
						<span>Category</span>
						<select bind:value={newCategory}>
							{#each CATEGORIES as category (category)}
								<option value={category}>{category}</option>
							{/each}
						</select>
					</label>
					<label class="form-field">
						<span>Trigger</span>
						<select bind:value={newTrigger}>
							{#each createTriggers as t (t)}
								{@const meta = triggerMeta(t)}
								<option value={t}>{meta.icon} {meta.label}</option>
							{/each}
						</select>
					</label>
					<label class="form-field">
						<span>Surface</span>
						<select bind:value={newSurface}>
							{#each createSurfaces as s (s)}
								<option value={s}>{s}</option>
							{/each}
						</select>
					</label>
					<label class="form-field">
						<span>Enforcement</span>
						<select bind:value={newEnforcement}>
							{#each ENFORCEMENT_LEVELS as p (p)}
								<option value={p}>{p}</option>
							{/each}
						</select>
					</label>
				</div>
				<textarea aria-label="Command references, one per line" bind:value={newCommands} placeholder="Optional command references, one per line..." rows="2"></textarea>
				<textarea aria-label="Instruction for the agent" bind:value={newContent} placeholder="Instruction the agent should follow..." rows="3"></textarea>
				<div class="form-actions">
					<Button variant="secondary" onclick={resetForm}>Cancel</Button>
					<Button variant="primary" type="submit" disabled={creating || !newTitle.trim()}>
						{creating ? 'Creating...' : 'Create'}
					</Button>
				</div>
			</form>
		{/if}

		{#if conventions.length > 0}
			<div class="filter-bar">
				<input aria-label="Search conventions"
					type="text"
					class="search-input"
					placeholder="Search conventions..."
					bind:value={searchQuery}
				/>
				<select aria-label="Filter by scope" class="filter-select" bind:value={filterScope}>
					<option value="">All scopes</option>
					{#each allSurfaces as s (s)}<option value={s}>{s}</option>{/each}
				</select>
				<select aria-label="Filter by priority" class="filter-select" bind:value={filterPriority}>
					<option value="">All priorities</option>
					{#each ENFORCEMENT_LEVELS as p (p)}<option value={p}>{p}</option>{/each}
				</select>
				{#if hasActiveFilters}
					<Button variant="secondary" size="sm" onclick={clearFilters}>Clear</Button>
				{/if}
			</div>
		{/if}

		{#if conventions.length === 0 && !showCreate}
			<EmptyState
				icon="📏"
				title="No conventions yet"
				message="Add rules from the library or create your own."
			/>
		{:else if grouped.length === 0 && hasActiveFilters}
			<EmptyState message="No conventions match your filters.">
				{#snippet actions()}
					<Button variant="secondary" onclick={clearFilters}>Clear filters</Button>
				{/snippet}
			</EmptyState>
		{:else}
			<div class="groups">
				{#each grouped as group (group.trigger)}
					{@const meta = triggerMeta(group.trigger)}
					{@const collapsed = collapsedGroups.has(group.trigger)}
					<section class="trigger-group">
						<div class="group-header-row">
							<button class="group-header" onclick={() => toggleGroup(group.trigger)}>
								<span class="group-chevron" class:collapsed>{collapsed ? '\u25B6' : '\u25BC'}</span>
								<span class="group-icon">{meta.icon}</span>
								<span class="group-label">{meta.label}</span>
								<span class="group-count">{group.activeCount}/{group.items.length} active</span>
							</button>
							{#if !collapsed}
								<div class="group-bulk">
									{#if group.editableInactive > 0}
										<button class="btn btn-tiny" title="Enable all in this group" disabled={bulkBusy} onclick={() => bulkToggleGroup(group, true)}>Enable all</button>
									{/if}
									{#if group.editableActive > 0}
										<button class="btn btn-tiny btn-muted" title="Disable all in this group" disabled={bulkBusy} onclick={() => bulkToggleGroup(group, false)}>Disable all</button>
									{/if}
								</div>
							{/if}
						</div>

						{#if !collapsed}
							<div class="group-items">
								{#each group.items as item (item.id)}
									{@const active = isActive(item)}
									{@const expanded = expandedSlug === item.slug}
									{@const convention = getConvention(item)}
									<div class="convention-row" class:disabled={!active}>
										<div
										class="row-main"
										role="button"
										tabindex="0"
										onclick={() => toggleExpand(item.slug)}
										onkeydown={(e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); toggleExpand(item.slug); } }}
									>
											{#if workspaceStore.canEditItem(item)}
												<button
													class="toggle-switch"
													type="button"
													class:on={active}
													disabled={bulkBusy}
													onclick={(e) => { e.stopPropagation(); toggleStatus(item); }}
													onkeydown={(e) => { if (e.key === 'Enter' || e.key === ' ') e.stopPropagation(); }}
													aria-label={active ? 'Disable convention' : 'Enable convention'}
												>
													<span class="toggle-knob"></span>
												</button>
											{:else}
												<!-- The same switch, read-only, for an account that may not
												     edit this convention (BUG-3266): it still says whether the
												     rule is on. -->
												<span class="toggle-switch readonly" class:on={active} role="img" aria-label={active ? 'Active' : 'Inactive'}>
													<span class="toggle-knob"></span>
												</span>
											{/if}
											<span class="row-title">{item.title}</span>
											{#if isBodyStale(item)}<StaleBodyDot />{/if}
											{#if convention.category}
												<span class="badge category-badge">{convention.category}</span>
											{/if}
											<span class="badge scope-badge" title={termTitle('surface', getScope(item))}><span class="sr-only">{'Surface: '}</span>{getScope(item)}</span>
											<!-- TASK-2257 (C72): the dot alone was invisible on touch and
											     silent to a screen reader; the value is now text beside it. -->
											<span class="enforcement" title={termTitle('enforcement', getPriority(item))}>
												<span class="priority-dot priority-{getPriority(item)}" aria-hidden="true"></span>
												<span class="enforcement-label"><span class="sr-only">{'Enforcement: '}</span>{enforcementLabel(getPriority(item))}</span>
											</span>
											<span class="row-chevron">{expanded ? '\u25B4' : '\u25BE'}</span>
										</div>

										{#if expanded}
											<div class="row-expanded">
												{#if editingSlug === item.slug}
													<div class="edit-meta">
														<label class="form-field">
															<span>Trigger</span>
															<select bind:value={editTrigger}>
																{#each withCurrent(createTriggers, editMetaBase.trigger) as t (t)}
																	{@const meta = triggerMeta(t)}
																	<option value={t}>{meta.icon} {meta.label}</option>
																{/each}
															</select>
														</label>
														<label class="form-field">
															<span>Surface</span>
															<select bind:value={editSurface}>
																{#each withCurrent(createSurfaces, editMetaBase.surface) as sv (sv)}
																	<option value={sv}>{sv}</option>
																{/each}
															</select>
														</label>
														<label class="form-field">
															<span>Enforcement</span>
															<select bind:value={editEnforcement}>
																{#each withCurrent(ENFORCEMENT_LEVELS, editMetaBase.enforcement) as lv (lv)}
																	<option value={lv}>{lv}</option>
																{/each}
															</select>
														</label>
													</div>
													<textarea
														class="edit-textarea"
														bind:value={editContent}
														rows="4"
														onkeydown={(e) => { if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') { e.preventDefault(); saveEditing(item); } if (e.key === 'Escape') cancelEditing(); }}
													></textarea>
													<div class="expanded-actions">
														<Button variant="primary" size="sm" disabled={saving || !workspaceStore.canEditItem(item)} title={workspaceStore.canEditItem(item) ? undefined : 'You can no longer edit this convention'} onclick={() => saveEditing(item)}>{saving ? 'Saving...' : 'Save'}</Button>
														<Button variant="secondary" size="sm" onclick={cancelEditing}>Cancel</Button>
														<span class="edit-hint">{modKeyLabel('Enter')} to save · Esc to cancel</span>
													</div>
												{:else}
													{#if item.content}
														<p class="convention-content">{item.content}</p>
													{:else}
														<p class="convention-content muted">No instruction content.</p>
													{/if}
													<div class="metadata-grid">
														{#if convention.trigger}
															<div class="metadata-row">
																<span class="metadata-label">Trigger</span>
																<span>{convention.trigger}</span>
															</div>
														{/if}
														{#if convention.enforcement}
															<div class="metadata-row">
																<span class="metadata-label">Enforcement</span>
																<span>{convention.enforcement}</span>
															</div>
														{/if}
														{#if convention.surfaces?.length}
															<div class="metadata-row">
																<span class="metadata-label">Surfaces</span>
																<span>{convention.surfaces.join(', ')}</span>
															</div>
														{/if}
													</div>
													{#if convention.commands?.length}
														<div class="command-list">
															<div class="metadata-label">Command References</div>
															{#each uniqueStrings(convention.commands) as command (command)}
																<code>{command}</code>
															{/each}
														</div>
													{/if}
													<div class="expanded-actions">
														{#if workspaceStore.canEditItem(item)}
															<Button variant="secondary" size="sm" onclick={() => startEditing(item)}>Edit</Button>
														{/if}
														<!-- TASK-2257 (C69): the item's own page (history, comments,
														     wiki-links) was unreachable from here. -->
														<a class="btn btn-secondary open-item" href="/{username}/{workspace}/{conventionsSlug}/{itemUrlId(item)}">Open item</a>
														<Button
															variant="secondary"
															size="sm"
															disabled={exportingSlug === item.slug}
															onclick={() => handleExport(item)}
															title="Download as a .pad.md artifact"
														>
															{exportingSlug === item.slug ? 'Exporting…' : 'Export'}
														</Button>
														{#if !workspaceStore.canEditItem(item)}
															<!-- Delete is an item write, refused without edit (BUG-3266). -->
														{:else if confirmDelete === item.slug}
															<span class="confirm-text">Delete this convention?</span>
															<Button variant="danger-solid" size="sm" onclick={() => deleteConvention(item)}>Confirm</Button>
															<Button variant="secondary" size="sm" onclick={() => (confirmDelete = null)}>Cancel</Button>
														{:else}
															<Button variant="danger" size="sm" onclick={() => (confirmDelete = item.slug)}>Delete</Button>
														{/if}
													</div>
												{/if}
											</div>
										{/if}
									</div>
								{/each}
							</div>
						{/if}
					</section>
				{/each}
			</div>
		{/if}
	{/if}
</div>

<style>
	.conventions-page { max-width: var(--content-max-width); margin: 0 auto; padding: var(--space-8) var(--space-6); }
	.loading { text-align: center; padding-top: 20vh; color: var(--text-muted); }

	.visually-hidden-input { position: absolute; width: 1px; height: 1px; padding: 0; margin: -1px; overflow: hidden; clip: rect(0 0 0 0); white-space: nowrap; border: 0; }

	/* Buttons — .btn/.btn-secondary retained only for the Browse Library <a>
	   (the shared Button primitive renders <button> elements only). */
	.btn { padding: var(--space-1) var(--space-4); border-radius: var(--radius); font-size: 0.85em; font-weight: 600; cursor: pointer; border: none; white-space: nowrap; text-decoration: none; display: inline-flex; align-items: center; }
	.btn-secondary { background: var(--bg-tertiary); color: var(--text-primary); border: 1px solid var(--border); }
	.btn-secondary:hover { background: var(--bg-hover); text-decoration: none; }
	.open-item { padding: 2px var(--space-3); font-size: 0.8em; font-weight: 500; }

	/* Create form */
	.create-form { background: var(--bg-secondary); border: 1px solid var(--border); border-radius: var(--radius-lg); padding: var(--space-4); margin-bottom: var(--space-6); display: flex; flex-direction: column; gap: var(--space-3); }
	.input-title { font-size: 1em; padding: var(--space-2) var(--space-3); }
	.form-row { display: flex; gap: var(--space-3); flex-wrap: wrap; }
	.form-field { display: flex; flex-direction: column; gap: var(--space-1); flex: 1; min-width: 120px; }
	.form-field span { font-size: 0.8em; color: var(--text-secondary); font-weight: 600; }
	.form-actions { display: flex; gap: var(--space-2); justify-content: flex-end; }

	/* Search/filter bar */
	.filter-bar { display: flex; gap: var(--space-2); align-items: center; margin-bottom: var(--space-4); flex-wrap: wrap; }
	.search-input { flex: 1; min-width: 160px; padding: var(--space-1) var(--space-3); background: var(--bg-secondary); border: 1px solid var(--border); border-radius: var(--radius); font-size: 0.85em; color: var(--text-primary); }
	.search-input::placeholder { color: var(--text-muted); }
	.search-input:focus { border-color: var(--accent-blue); }
	.filter-select { padding: var(--space-1) var(--space-3); background: var(--bg-secondary); border: 1px solid var(--border); border-radius: var(--radius); font-size: 0.82em; color: var(--text-primary); cursor: pointer; }
	.filter-select:focus { border-color: var(--accent-blue); }

	/* Trigger groups */
	.groups { display: flex; flex-direction: column; gap: var(--space-4); }
	.trigger-group { border: 1px solid var(--border); border-radius: var(--radius-lg); overflow: hidden; }
	.group-header-row { display: flex; align-items: center; background: var(--bg-secondary); }
	.group-header { flex: 1; display: flex; align-items: center; gap: var(--space-2); padding: var(--space-3) var(--space-4); cursor: pointer; font-weight: 600; font-size: 0.95em; }
	.group-header:hover { background: var(--bg-hover); }
	.group-chevron { font-size: 0.7em; width: 14px; color: var(--text-muted); }
	.group-icon { font-size: 1.1em; }
	.group-label { flex: 1; text-align: left; }
	.group-count { font-size: 0.8em; font-weight: 400; color: var(--text-muted); }
	.group-bulk { display: flex; gap: var(--space-1); padding-right: var(--space-3); }
	.btn-tiny { padding: 2px var(--space-2); font-size: 0.72em; font-weight: 600; border-radius: var(--radius-sm); background: var(--bg-tertiary); color: var(--text-secondary); border: 1px solid var(--border); cursor: pointer; white-space: nowrap; }
	.btn-tiny:hover { background: var(--bg-hover); color: var(--text-primary); }
	.btn-muted { color: var(--text-muted); }

	/* Convention rows */
	.group-items { border-top: 1px solid var(--border); }
	.convention-row { border-bottom: 1px solid var(--border-subtle); }
	.convention-row:last-child { border-bottom: none; }
	.convention-row.disabled { opacity: 0.6; }
	.row-main { display: flex; align-items: center; gap: var(--space-3); padding: var(--space-2) var(--space-4); cursor: pointer; }
	.row-main:hover { background: var(--bg-hover); }
	.row-title { flex: 1; font-size: 0.9em; font-weight: 500; }
	.row-chevron { font-size: 0.8em; color: var(--text-muted); }

	/* Toggle switch */
	.toggle-switch { position: relative; width: 36px; height: 20px; border-radius: 10px; background: var(--bg-tertiary); border: 1px solid var(--border); cursor: pointer; flex-shrink: 0; transition: background 0.2s; }
	.toggle-switch.readonly { cursor: default; opacity: 0.7; }
	.toggle-switch.on { background: var(--accent-green); border-color: var(--accent-green); }
	.toggle-knob { position: absolute; top: 2px; left: 2px; width: 14px; height: 14px; border-radius: 50%; background: #fff; transition: transform 0.2s; }
	.toggle-switch.on .toggle-knob { transform: translateX(16px); }

	/* Badges */
	.scope-badge { font-size: 0.7em; padding: 1px 8px; border-radius: 10px; background: color-mix(in srgb, var(--accent-purple) 20%, transparent); color: var(--accent-purple); font-weight: 600; white-space: nowrap; }
	.category-badge { font-size: 0.7em; padding: 1px 8px; border-radius: 10px; background: var(--bg-tertiary); color: var(--text-secondary); font-weight: 600; white-space: nowrap; }

	/* Priority dots */
	.priority-dot { width: 8px; height: 8px; border-radius: 50%; flex-shrink: 0; }
	.enforcement { display: inline-flex; align-items: center; gap: 4px; flex-shrink: 0; }
	.enforcement-label { font-size: 0.75rem; color: var(--text-muted); }
	.priority-must { background: var(--accent-orange); }
	.priority-should { background: var(--accent-amber); }
	.priority-nice-to-have { background: var(--accent-gray); }

	/* Expanded content */
	.row-expanded { padding: var(--space-3) var(--space-4) var(--space-3) calc(var(--space-4) + 36px + var(--space-3)); background: var(--bg-secondary); border-top: 1px solid var(--border-subtle); }
	.convention-content { font-size: 0.85em; line-height: 1.6; color: var(--text-secondary); margin-bottom: var(--space-3); white-space: pre-wrap; }
	.convention-content.muted { font-style: italic; color: var(--text-muted); }
	.metadata-grid { display: grid; gap: var(--space-2); margin-bottom: var(--space-3); }
	.metadata-row { display: flex; gap: var(--space-2); align-items: baseline; flex-wrap: wrap; font-size: 0.85em; color: var(--text-secondary); }
	.metadata-label { font-size: 0.75em; font-weight: 700; color: var(--text-muted); text-transform: uppercase; letter-spacing: 0.05em; }
	.command-list { display: flex; flex-direction: column; gap: var(--space-2); margin-bottom: var(--space-3); }
	.command-list code { display: inline-block; width: fit-content; max-width: 100%; padding: var(--space-1) var(--space-2); background: var(--bg-tertiary); border: 1px solid var(--border); border-radius: var(--radius); font-size: 0.8em; overflow-wrap: anywhere; }
	.expanded-actions { display: flex; gap: var(--space-2); align-items: center; }
	.edit-meta { display: flex; flex-wrap: wrap; gap: var(--space-2); margin-bottom: var(--space-2); }
	.edit-textarea { width: 100%; padding: var(--space-2) var(--space-3); background: var(--bg-tertiary); border: 1px solid var(--border); border-radius: var(--radius); color: var(--text-primary); font-size: 0.85em; font-family: inherit; line-height: 1.6; resize: vertical; margin-bottom: var(--space-3); box-sizing: border-box; }
	.edit-textarea:focus { border-color: var(--accent-blue); }
	.edit-hint { font-size: 0.75em; color: var(--text-muted); margin-left: auto; }
	.confirm-text { font-size: 0.8em; color: var(--accent-red); }

	@media (max-width: 640px) {
		.scope-badge { display: none; }
		.form-row { flex-direction: column; }
	}
</style>
