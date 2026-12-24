<script lang="ts">
	import { untrack } from 'svelte';
	import { artifactSlugFor } from '#lib/collections/artifactSlug.ts';
	import { collectionStore } from '#lib/stores/collections.svelte.ts';
	import { page } from '$app/state';
	import { beforeNavigate, goto } from '$app/navigation';
	import { api } from '#lib/api/client.ts';
	import { parseFields, parseSchema, itemUrlId, formatItemRef, type Collection, type Item } from '#lib/types/index.ts';
	import { toastStore } from '#lib/stores/toast.svelte.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
	import { titleEditError } from '#lib/items/titleLimit.ts';
	import { contentOutcomeNotice, contentWriteFor, holdsWhatWasSent, isContentNotAppliedUnconfirmed, isEditsNotStoredRefusal, pendingEditsReason, prunedEditsNotice, stillOnBase } from '#lib/items/contentWrite.ts';
	import { pendingEditsDialog } from '#lib/stores/pendingEditsDialog.svelte.ts';
	import { createScrollRestoration } from '#lib/scroll/restore.svelte.ts';
	import { exportAndDownloadArtifact } from '#lib/utils/artifacts.ts';
	import PlaybookFormFields from '#lib/components/playbooks/PlaybookFormFields.svelte';
	import Button from '#lib/components/common/Button.svelte';
	import BuiltinUpdateNotice from '#lib/components/items/BuiltinUpdateNotice.svelte';
	import {
		playbookFieldsPatch,
		storedFormMismatches,
		type PlaybookFormSnapshot
	} from '#lib/playbooks/editorPatch.ts';
	import {
		argumentsFromJSON,
		argumentsToJSON,
		type PlaybookArgument
	} from '#lib/playbooks/arguments.ts';

	// Hardcoded fallbacks mirror the list-page convention — used until the
	// workspace's playbooks-collection schema lands.
	const FALLBACK_TRIGGERS = [
		'on-implement',
		'on-triage',
		'on-release',
		'on-plan',
		'on-review',
		'on-deploy',
		'manual'
	] as const;
	const FALLBACK_SCOPES = ['all', 'backend', 'frontend', 'mobile', 'devops'] as const;
	const FALLBACK_STATUSES = ['active', 'draft', 'deprecated'] as const;

	let wsSlug = $derived(page.params.workspace ?? '');
	let username = $derived(page.params.username ?? '');
	let ref = $derived(page.params.slug ?? '');

	let item = $state<Item | null>(null);
	let playbooksCollection = $state<Collection | null>(null);
	let existingPlaybooks = $state<Item[]>([]);
	let loading = $state(true);
	let saving = $state(false);
	// Save is an item update, refused without edit on this playbook
	// (BUG-3270). Everyone who can open it may still read it here: the
	// arguments and settings show nowhere else.
	let canEdit = $derived(!!item && workspaceStore.canEditItem(item));
	let exporting = $state(false);
	// A built-in update's Accept is in flight (BUG-3852): the form is locked
	// until it settles, so no edit or Save can race the update.
	let accepting = $state(false);
	let locked = $derived(!canEdit || accepting);

	// Scroll position restoration (BUG-1425). Form pages are usually short
	// enough that scroll position isn't critical, but if the body grows the
	// helper keeps offset preserved on back-nav like the rest of the app.
	//
	// The identity guards (item.slug === ref || issue-id === ref) ensure
	// we don't restore against stale content from a previous playbook
	// while loadItem() for the new ref is still in flight — same race
	// as the item detail page (BUG-1425).
	const scrollRestoration = createScrollRestoration({
		ready: () =>
			!loading &&
			item !== null &&
			(item.slug === ref ||
				`${item.collection_prefix}-${item.item_number}` === ref),
		persistKey: () =>
			wsSlug ? `pad-last-scroll-${wsSlug}-${page.url.pathname}` : null,
	});
	export const snapshot = scrollRestoration.snapshot;

	// Form fields — initialized from the loaded item.
	let title = $state('');
	let bodyContent = $state('');
	let args = $state<PlaybookArgument[]>([]);
	let invocationSlug = $state('');
	let trigger = $state('manual');
	let scope = $state('all');
	let status = $state('draft');

	// What the form held when the item loaded: save sends only the keys the
	// user changed from it (BUG-3075, see #lib/playbooks/editorPatch.ts).
	let loadedForm = $state<PlaybookFormSnapshot | null>(null);
	// TASK-2191: what the form held when it was last loaded or saved. The page
	// is dirty when the form differs from it, which is exactly this person's
	// own edits: the body is a plain textarea, not the collaborative editor,
	// and nothing remote rewrites the form while the page is open.
	let baseline = $state<string | null>(null);
	const formKey = $derived(
		JSON.stringify([title, bodyContent, status, trigger, scope, invocationSlug, argumentsToJSON(args)])
	);
	const dirty = $derived(baseline !== null && formKey !== baseline);

	// Every way off the page with unsaved changes asks first: Cancel, the back
	// link, any other link, browser back, and closing or reloading the tab
	// (cancelling a `leave` navigation raises the browser's own prompt).
	beforeNavigate((nav) => {
		// Chat opening over the editor is a shallow navigation: nothing is left.
		if (nav.shallow) return;
		if (!dirty) return;
		if (nav.type === 'leave') {
			nav.cancel();
			return;
		}
		if (!confirm('Discard your unsaved changes to this playbook?')) nav.cancel();
	});

	/** The stored values themselves, for the note on one the form cannot show. */
	let storedRaw = $state<{ status: unknown; trigger: unknown; scope: unknown }>({
		status: undefined,
		trigger: undefined,
		scope: undefined
	});

	$effect(() => {
		if (wsSlug && ref) {
			const ws = wsSlug;
			const r = ref;
			// UNTRACKED, so this effect depends on the route alone. Each loader
			// reads the reactive identity epoch synchronously (its fence is
			// captured before its first await), and tracked, that read would make
			// an identity change re-run all three loads. That is a reload path
			// the layout already owns, and it would drop the form mid-save
			// (BUG-3236).
			untrack(() => {
				loadItem(ws, r);
			});
		}
	});

	// The list and the schema follow the playbooks collection's CURRENT slug
	// (BUG-3481), in their own effect so a slug resolving later never reloads
	// the item or drops an open form.
	const playbooksSlug = $derived(artifactSlugFor(wsSlug, 'playbook'));
	$effect(() => {
		const pb = playbooksSlug;
		if (wsSlug) {
			const ws = wsSlug;
			untrack(() => {
				loadPlaybooks(ws, pb);
				loadCollection(ws, pb);
			});
		}
	});

	async function loadItem(ws: string, slugOrRef: string) {
		loading = true;
		accepting = false;
		// Clear the previously-loaded playbook BEFORE the new fetch so a
		// stale playbook isn't editable under a fresh URL while a 404 is
		// in flight. The catch path then leaves item
		// null and the template renders "Playbook not found."
		item = null;
		// IDENTITY FENCE, on every unit of this page (BUG-3236). The route
		// checks below answer "which playbook"; an account swap does not
		// change the route, so they cannot see a response, or a dialog
		// answer, that settles in the window before the layout's identity
		// reload takes the page away. That is the window starred's fence covers.
		const isSameIdentity = authStore.identityFence();
		try {
			const loaded = await api.items.get(ws, slugOrRef);
			// Stale-response guard: if the user moved away while the
			// request was in flight, drop the result rather than
			// rendering data from another route.
			if (ws !== wsSlug || slugOrRef !== ref || !isSameIdentity()) return;
			// `api.items.get` is cross-collection — `/playbooks/TASK-1`
			// would happily resolve to a task item, and Save would then
			// rewrite the task's fields as a playbook.
			// Gate on the loaded item's collection so the editor refuses
			// to touch non-playbook items.
			// The playbooks collection by its trait, not the literal slug
			// (BUG-3481): make sure this workspace's collections are known
			// first, or a renamed collection's playbook would be refused.
			await collectionStore.ensureCollections(ws).catch(() => {});
			if (ws !== wsSlug || slugOrRef !== ref || !isSameIdentity()) return;
			if (loaded.collection_slug !== artifactSlugFor(ws, 'playbook')) {
				const itemRef =
					loaded.collection_prefix && loaded.item_number
						? `${loaded.collection_prefix}-${loaded.item_number}`
						: slugOrRef;
				toastStore.show(
					`Not a playbook — ${itemRef} lives in ${loaded.collection_slug ?? 'another collection'}`,
					'error'
				);
				item = null;
				return;
			}
			item = loaded;
			title = loaded.title;
			bodyContent = loaded.content ?? '';
			const fields = parseFields(loaded);
			invocationSlug =
				typeof fields.invocation_slug === 'string' ? fields.invocation_slug : '';
			trigger = typeof fields.trigger === 'string' ? fields.trigger : 'manual';
			scope = typeof fields.scope === 'string' ? fields.scope : 'all';
			status = typeof fields.status === 'string' ? fields.status : 'draft';
			args = argumentsFromJSON(fields.arguments);
			loadedForm = { status, trigger, scope, invocationSlug, args: argumentsToJSON(args) };
			storedRaw = { status: fields.status, trigger: fields.trigger, scope: fields.scope };
			baseline = formKey;
		} catch {
			if (ws !== wsSlug || slugOrRef !== ref || !isSameIdentity()) return;
			// Explicit null on the current-request error path so a failed
			// reload doesn't leave the previous item editable.
			item = null;
			toastStore.show('Failed to load playbook', 'error');
		} finally {
			if (ws === wsSlug && slugOrRef === ref && isSameIdentity()) loading = false;
		}
	}

	async function loadPlaybooks(ws: string, pb: string) {
		const isSameIdentity = authStore.identityFence();
		try {
			const list = await api.items.listAllByCollection(ws, pb, {});
			if (ws !== wsSlug || pb !== playbooksSlug || !isSameIdentity()) return;
			existingPlaybooks = list;
		} catch {
			if (ws !== wsSlug || pb !== playbooksSlug || !isSameIdentity()) return;
			existingPlaybooks = [];
		}
	}

	async function loadCollection(ws: string, pb: string) {
		playbooksCollection = null;
		const isSameIdentity = authStore.identityFence();
		try {
			const coll = await api.collections.get(ws, pb);
			if (ws !== wsSlug || pb !== playbooksSlug || !isSameIdentity()) return;
			playbooksCollection = coll;
		} catch {
			if (ws !== wsSlug || pb !== playbooksSlug || !isSameIdentity()) return;
			playbooksCollection = null;
		}
	}

	let schemaTriggers = $derived.by<readonly string[]>(() => {
		if (!playbooksCollection) return [];
		const schema = parseSchema(playbooksCollection);
		const field = schema.fields.find((f) => f.key === 'trigger');
		return field?.options ?? [];
	});

	let schemaScopes = $derived.by<readonly string[]>(() => {
		if (!playbooksCollection) return [];
		const schema = parseSchema(playbooksCollection);
		const field = schema.fields.find((f) => f.key === 'scope');
		return field?.options ?? [];
	});

	let schemaStatuses = $derived.by<readonly string[]>(() => {
		if (!playbooksCollection) return [];
		const schema = parseSchema(playbooksCollection);
		const field = schema.fields.find((f) => f.key === 'status');
		return field?.options ?? [];
	});

	let triggers = $derived<readonly string[]>(
		schemaTriggers.length > 0 ? schemaTriggers : (FALLBACK_TRIGGERS as readonly string[])
	);
	let scopes = $derived<readonly string[]>(
		schemaScopes.length > 0 ? schemaScopes : (FALLBACK_SCOPES as readonly string[])
	);
	let statuses = $derived<readonly string[]>(
		schemaStatuses.length > 0 ? schemaStatuses : (FALLBACK_STATUSES as readonly string[])
	);

	let storedMismatches = $derived(storedFormMismatches(storedRaw, statuses, scopes));

	// TASK-2191: Save stays on the page, so the next edit needs no re-open;
	// Save and close goes back to the list. Either way the form is
	// re-baselined BEFORE any navigation, so leaving right after a successful
	// save never asks about changes that were just stored.
	async function save(close = false) {
		if (!item || locked) return;
		// BUG-3115: refuse a too-long title before sending; the form keeps it.
		// Only a CHANGED title: save() always re-sends it, and a legacy title
		// over the limit is grandfathered by the server as long as it is echoed.
		const limitError = titleEditError(title.trim(), item.title);
		if (limitError) {
			toastStore.show(limitError, 'error');
			return;
		}
		saving = true;
		// Captured before the first await. The dialog below can stay open
		// across an identity change, and its answer must not send
		// `overwrite_pending_edits` under whoever is signed in by then.
		const isSameIdentity = authStore.identityFence();
		try {
			// BUG-3049: name the five keys this editor owns and send nothing
			// else. The previous shape spread `parseFields(item)` and replaced
			// the whole blob — which preserved unknown keys as they stood at
			// LOAD time and therefore reverted any
			// field written by anyone else while the editor was open, including
			// a status toggle from the playbooks list page. A patch preserves
			// unknown keys by not naming them, which is the same protection
			// without the revert.
			// What this save sends, captured before any await: the re-baseline
			// below is THIS, not the form as it stands when the answer lands, so
			// an edit typed while the save is in flight stays unsaved.
			const sentForm = { status, trigger, scope, invocationSlug, args: argumentsToJSON(args) };
			const sentKey = formKey;
			const fieldsPatch = playbookFieldsPatch(sentForm, loadedForm);
			// BUG-3050 U1: the body goes only when it CHANGED, and then with the
			// row's token, so edits an open tab has not stored yet are refused
			// (409 content_pending_flush) rather than replaced.
			const payload = {
				title: title.trim(),
				...contentWriteFor(bodyContent, item),
				...(Object.keys(fieldsPatch).length ? { fields_patch: fieldsPatch } : {})
			};
			// BUG-3230 U2/U3: what the save did beyond saving (another tab's edits
			// discarded, or the body sent to an open tab's live document).
			let saveNote: string | null = null;
			let saved: Item;
			try {
				// BUG-3230 U3: a body applied to an open tab's live document says so.
				saved = await api.items.update(wsSlug, item.id, payload);
				saveNote = contentOutcomeNotice(saved);
			} catch (err) {
				if (!isEditsNotStoredRefusal(err)) throw err;
				if (!isSameIdentity()) return;
				const reason = pendingEditsReason(err);
				const overwrite = await pendingEditsDialog.request(formatItemRef(item) ?? item.title, 'save', reason);
				if (!isSameIdentity()) return;
				if (!overwrite) {
					toastStore.show(
						reason === 'set_aside'
							? "Not saved: the edits an editor upgrade set aside were kept. Your changes are still here."
							: "Not saved: the open tab's edits were kept. Your changes are still here.",
						'info'
					);
					return;
				}
				// TASK-3548: an unconfirmed-edits refusal moved the row's seq, so
				// the overwrite carries the fresh token while the body is still the
				// one this editor loaded.
				// By id: the refused write may have renamed the item (a title change moves the slug).
				const refusedId = item.id;
				const baseBody = item.content ?? '';
				const fresh = isContentNotAppliedUnconfirmed(err) ? await api.items.get(wsSlug, refusedId) : null;
				if (!isSameIdentity()) return;
				// Only while the row holds what this save sent besides the body (a
				// title changed by someone else must not be put back).
				const resendPayload = fresh && stillOnBase(fresh, baseBody) && holdsWhatWasSent(fresh, payload) ? { ...payload, ...contentWriteFor(bodyContent, fresh) } : payload;
				const resent = await api.items.update(wsSlug, refusedId, { ...resendPayload, overwrite_pending_edits: true });
				saveNote = prunedEditsNotice(resent) ?? contentOutcomeNotice(resent);
				saved = resent;
			}
			if (!isSameIdentity()) return;
			if (saveNote) toastStore.show(`Playbook saved. ${saveNote}`, 'info');
			else toastStore.show('Playbook saved', 'success');
			// What was sent is now what is stored: the row's token for the next
			// save, the keys the next patch is computed from, and the baseline.
			item = { ...item, ...saved };
			loadedForm = sentForm;
			storedRaw = { status: sentForm.status, trigger: sentForm.trigger, scope: sentForm.scope };
			baseline = sentKey;
			if (close) goto(`/${username}/${wsSlug}/playbooks`);
		} catch (err) {
			if (!isSameIdentity()) return;
			toastStore.show((err as Error)?.message || 'Failed to save playbook', 'error');
		} finally {
			// Only under the identity, like the collection page's busy flags: a
			// save started by whoever is signed in NOW owns this flag.
			if (isSameIdentity()) saving = false;
		}
	}

	function cancel() {
		goto(`/${username}/${wsSlug}/playbooks`);
	}

	async function handleExport() {
		if (!item || exporting) return;
		exporting = true;
		const isSameIdentity = authStore.identityFence();
		try {
			await exportAndDownloadArtifact(wsSlug, itemUrlId(item));
			if (!isSameIdentity()) return;
			toastStore.show('Playbook exported', 'success');
		} catch (err: unknown) {
			if (!isSameIdentity()) return;
			toastStore.show(
				err instanceof Error ? err.message : 'Failed to export playbook',
				'error'
			);
		} finally {
			if (isSameIdentity()) exporting = false;
		}
	}
</script>

<div class="edit-page">
	{#if loading}
		<div class="loading">Loading playbook…</div>
	{:else if !item}
		<div class="loading">Playbook not found.</div>
	{:else}
		<header class="edit-header">
			<div class="header-left">
				<a class="back-link" href="/{username}/{wsSlug}/playbooks">&larr; Back to playbooks</a>
				<input aria-label="Playbook title"
					class="title-input"
					type="text"
					value={title}
					placeholder="Playbook title"
					readonly={locked}
					oninput={(e) => (title = (e.currentTarget as HTMLInputElement).value)}
				/>
				<!-- Built-in update nudge (BUG-3852): the Library's "Update available"
				     card opens a playbook here, so the review and Accept must live
				     here too, not only in the item pane. The body is a plain textarea,
				     so the only edits the server cannot see are this form's own:
				     Accept refuses while it is dirty or saving. Keyed by item, so a
				     route change remounts it and a late accept for the previous
				     playbook reloads nothing. Null-safe props: an accept's reload
				     clears `item` while the notice's request is still settling, and
				     it reads itemId after that. -->
				{#key item.id}{@const shownId = item.id}
				<BuiltinUpdateNotice
					{wsSlug}
					itemId={item?.id ?? ''}
					itemRef={item?.id ?? ''}
					seq={item?.seq ?? 0}
					currentContent={item?.content ?? ''}
					currentFields={item?.fields ?? ''}
					{canEdit}
					hasUnsavedEdits={() => dirty || saving}
					onBusyChange={(b) => {
						if (item?.id === shownId) accepting = b;
					}}
					onAccepted={() => {
						if (item?.id !== shownId) return;
						// The form is locked while the request runs, so this is
						// only a backstop: never reload over an edit.
						if (dirty) {
							toastStore.show("Updated to Pad's library version. Your unsaved changes are still in the form: reload to see the update.", 'info');
							return;
						}
						void loadItem(wsSlug, ref);
					}}
				/>
				{/key}
			</div>
			<div class="header-actions">
				{#if canEdit}
					<Button variant="secondary" onclick={cancel}>Cancel</Button>
				{:else}
					<span class="view-only">View only</span>
				{/if}
				<Button
					variant="secondary"
					disabled={exporting}
					onclick={handleExport}
					title="Download this playbook as a .pad.md artifact"
				>
					{exporting ? 'Exporting…' : 'Export'}
				</Button>
				{#if canEdit}
					<Button
						variant="secondary"
						disabled={saving || accepting || !title.trim()}
						onclick={() => save(true)}
					>
						Save and close
					</Button>
					<Button
						variant="primary"
						disabled={saving || accepting || !title.trim()}
						onclick={() => save()}
					>
						{saving ? 'Saving…' : 'Save'}
					</Button>
				{/if}
			</div>
		</header>

		<div class="edit-grid">
			<aside class="edit-sidebar">
				{#each storedMismatches as m (m.label)}
					<p class="stored-mismatch">
						{m.label} is stored as <code>{m.raw}</code>, which this form can't show. It is kept unless you change {m.label.toLowerCase()} here.
					</p>
				{/each}
				<!-- A disabled fieldset disables every control the form renders,
				     including the argument builder's add and remove buttons. -->
				<fieldset class="form-fieldset" disabled={locked}>
				<PlaybookFormFields
					{wsSlug}
					selfItemId={item.id}
					{invocationSlug}
					{trigger}
					{scope}
					{status}
					{args}
					{bodyContent}
					{triggers}
					{scopes}
					{statuses}
					{existingPlaybooks}
					onSlugChange={(s) => (invocationSlug = s)}
					onTriggerChange={(t) => (trigger = t)}
					onScopeChange={(s) => (scope = s)}
					onStatusChange={(s) => (status = s)}
					onArgumentsChange={(a) => (args = a)}
					onBodyContentChange={(b) => (bodyContent = b)}
				/>
				</fieldset>
			</aside>

			<section class="edit-main">
				<label class="body-label" for="pbe-body">Body</label>
				<textarea
					id="pbe-body"
					class="body-textarea"
					value={bodyContent}
					readonly={locked}
					oninput={(e) => (bodyContent = (e.currentTarget as HTMLTextAreaElement).value)}
					placeholder="Describe what this playbook does, its arguments, steps, defaults, and stop conditions."
				></textarea>
			</section>
		</div>
	{/if}
</div>

<style>
	/* A stored value the form cannot show (BUG-3075). */
	.stored-mismatch {
		margin: 0 0 var(--space-2);
		padding: var(--space-2);
		font-size: 0.85em;
		color: var(--text-secondary);
		border: 1px dashed var(--border);
		border-radius: var(--radius-sm, 4px);
	}
	.form-fieldset {
		border: none;
		margin: 0;
		padding: 0;
		min-width: 0;
	}
	.view-only {
		font-size: 0.85em;
		color: var(--text-muted);
	}
	.edit-page {
		max-width: var(--content-max-width);
		margin: 0 auto;
		padding: var(--space-6);
	}
	.loading {
		text-align: center;
		padding-top: 20vh;
		color: var(--text-muted);
	}
	.edit-header {
		display: flex;
		align-items: flex-start;
		justify-content: space-between;
		gap: var(--space-4);
		margin-bottom: var(--space-6);
	}
	.header-left {
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
		flex: 1;
		min-width: 0;
	}
	.back-link {
		font-size: 0.85em;
		color: var(--text-secondary);
		text-decoration: none;
	}
	.back-link:hover {
		color: var(--accent-blue);
	}
	.title-input {
		--touch-field-font-size: 1.4em;
		font-size: var(--touch-field-font-size);
		font-weight: 700;
		padding: var(--space-2) var(--space-3);
		background: transparent;
		border: 1px solid transparent;
		border-radius: var(--radius);
		color: var(--text-primary);
		width: 100%;
	}
	.title-input:hover {
		border-color: var(--border);
	}
	.title-input:focus {
		border-color: var(--accent-blue);
		background: var(--bg-secondary);
	}
	.header-actions {
		display: flex;
		gap: var(--space-2);
		flex-shrink: 0;
	}
	.edit-grid {
		display: grid;
		grid-template-columns: minmax(0, 1fr) minmax(0, 1.2fr);
		gap: var(--space-6);
		align-items: start;
	}
	.edit-sidebar {
		min-width: 0;
	}
	.edit-main {
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
		min-width: 0;
		position: sticky;
		top: var(--space-4);
	}
	.body-label {
		font-size: 0.78em;
		font-weight: 700;
		text-transform: uppercase;
		letter-spacing: 0.05em;
		color: var(--text-secondary);
	}
	.body-textarea {
		padding: var(--space-3);
		background: var(--bg-tertiary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		color: var(--text-primary);
		font-family: var(--font-mono);
		font-size: 0.88em;
		line-height: 1.6;
		min-height: 600px;
		max-height: 80vh;
		resize: vertical;
		width: 100%;
	}
	.body-textarea:focus {
		border-color: var(--accent-blue);
	}
	@media (max-width: 1024px) {
		.edit-grid {
			grid-template-columns: 1fr;
		}
		.edit-main {
			position: static;
		}
	}
	@media (max-width: 768px) {
		.edit-header {
			flex-direction: column;
		}
		.header-actions {
			align-self: stretch;
		}
		/* Equal-width header buttons on mobile — the shared Button primitive's
		   root carries the .btn class, so :global reaches into it. */
		.header-actions :global(.btn) {
			flex: 1;
		}
	}
</style>
