/**
 * BUG-3095 — the CHILD POPULATION guard (surface 8 of the BUG-3084 family).
 *
 * ItemDetail's own fences are gated by `itemDetailIdentityFenceAst.test.ts`.
 * That guard stops at ItemDetail's file boundary, which is the whole reason
 * this surface exists: ItemDetail hands callbacks down, and a child that awaits
 * one and then issues its OWN request is invisible from inside the parent.
 *
 * WHAT THIS GUARD ASSERTS, in two independent halves.
 *
 * 1. THE POPULATION IS THE ONE WE REVIEWED. `POPULATION` below is checked
 *    against the components ItemDetail actually imports. This half exists
 *    because the hand-written population table on BUG-3095 was probed at
 *    `ea0d0848` and had silently drifted by the time it was worked: six
 *    children had been added to ItemDetail that the table did not list, and one
 *    row named a component ItemDetail no longer mounts. A table nobody can tell
 *    is stale is worse than no table, because it is read as coverage. A child
 *    added to ItemDetail now fails HERE, naming itself, before anyone has to
 *    notice.
 *
 * 2. EVERY AWAIT-THEN-SEND PATH HOLDS AN IDENTITY FENCE. For each population
 *    file, every async function in which a SEND — a REQUEST or a COMMIT, see
 *    (d) — is reachable after one of that function's OWN awaits must contain a
 *    call to a predicate bound from `authStore.identityFence()`, positioned
 *    between them. "Between" follows the exception edges (BUG-3105 PR B): a
 *    send in a `catch` or `finally`, or after a try/catch, needs the fence on
 *    the path that actually reaches it, because a fence in the try block is
 *    skipped by a throw and taken by a `finally` on its own early return. A
 *    LITERAL assignment inside a `finally` is not a commit: it carries no data
 *    across the await, and it is how a busy flag clears under any identity.
 *    Each rule is pinned by the fixture legs at the bottom of this file.
 *
 * WHY A SECOND, SIMPLER ANALYZER RATHER THAN REUSING THE AID MODULE.
 * `src/test/identityFenceAst.ts` is a 1500-line flow analysis tuned to
 * ItemDetail's specific vocabulary — its generation counters, its capture
 * helpers, its fence booleans. Pointing it at fifteen other components would
 * mean teaching it fifteen more vocabularies, and the last six windows on this
 * family all went the same way: the effort is spent on the GUARD's
 * defects, not the component's. So this one is deliberately small and answers a
 * narrower question, and the rest is declared below rather than discovered in
 * review.
 *
 * WHAT IT CANNOT SEE — the declared gaps, stated up front. These are not
 * suspicions; each is a construct this guard provably does not model:
 *
 *   (a) PROVENANCE. It matches a CALL to a name bound from
 *       `authStore.identityFence()` in the same function. A predicate arriving
 *       as a prop, or returned by a helper module, reads as unfenced. Accepted
 *       as blind: closing it means tracking values across module boundaries,
 *       which is the aid module's job and its size.
 *   (b) BRANCH OUTCOME. It checks that the predicate is CALLED between the
 *       await and the send, not that the branch it guards actually returns. A
 *       fence whose body is empty passes here. The driven legs are what cover
 *       that — `timelineVersionCardIdentityFence.svelte.test.ts` presses the
 *       real component through the real window.
 *   (c) DEPTH. A send reached through a LOCAL helper is modelled to exactly ONE
 *       hop (`loadTimeline()`, `loadChildren()` — see `requestingHelperNames`),
 *       and a fence reached through a local helper likewise (`stale()`). A
 *       second hop in either direction is not modelled. For sends that is
 *       fail-OPEN, which is why it is stated here rather than implied.
 *       A send inside a callback passed to a helper that is not itself awaited
 *       here also reads as having no await before it.
 *   (d) COMMITS BEYOND STATE AND PROPS. Since BUG-3105 PR A a commit is an
 *       assignment to a script-scope `let`/`var` or a call to an `on*` prop
 *       callback. A METHOD CALL on a store or a module helper
 *       (`localIndex.upsert`, `toastStore.show`, `announceAttachmentDeleted`)
 *       is not modelled. BUG-3105 PR B dispositioned such calls by hand ONLY
 *       inside the functions it fenced, plus one more
 *       (`Editor`'s upload callback). BUG-3130 closed the rest by ENUMERATION
 *       rather than by widening the model: every post-await call that is
 *       neither a modelled send nor a fence call, and that no fence precedes,
 *       must be classified in `KNOWN_OUTSIDE_FENCE`. The classification is a
 *       human reading of each row; the leg that enforces the table guarantees
 *       only that a NEW such call cannot land unread, and it inherits every
 *       other gap in this list.
 *   (e) NON-AWAIT SUSPENSION. `ItemAttachmentStrip.confirmDelete` re-checks on
 *       the far side of a NON-BLOCKING in-app confirmation menu — structurally
 *       the right move, on the wrong quantity (`paint.isCurrent()` compares
 *       `{ws, item}`). There is no `await` there at all, so nothing in this
 *       guard's model applies: a logout and different login while that menu is
 *       open passed the check and the DELETE went out as the new user. Not caught
 *       by this guard, and since fixed by an identity fence captured
 *       when the menu opens (`pending.isSameIdentity()`); the guard still cannot
 *       see this shape, and it remains the clearest evidence that this guard is
 *       a floor and not a ceiling.
 *   (f) PROMISE CONTINUATIONS. Only `await` makes a function suspend here (not
 *       `yield`: a generator's resumption is not modelled either, and the 25
 *       files hold none on the BUG-3130 tree). A
 *       callback handed to `.then` / `.catch` / `.finally` runs after a
 *       suspension too, and its sends are NOT seen. The population's ten
 *       continuation sites were enumerated by hand for BUG-3105 PR B (the table
 *       is on its trail): one was a real commit and is fenced
 *       (`ItemTimeline.probeAttachment`); the rest are UI flushes behind
 *       `tick()`, mermaid rendering, a display release that must run under any
 *       identity, and the public capabilities fetch. That hand table went stale
 *       without a sound: TASK-3118 added `DecisionChips`, whose `.then` painted
 *       under the next identity (fixed in BUG-3130). Since BUG-3130 the
 *       continuations are ENUMERATED mechanically and must each appear in
 *       `KNOWN_CONTINUATIONS` — still not MODELLED: the leg proves a new one is
 *       read, not that it is fenced.
 *   (g) OTHER DEFERRALS (BUG-3130). A callback run later by
 *       anything that is not an `await` or a promise continuation — `setTimeout`
 *       / `setInterval`, `requestAnimationFrame`, `queueMicrotask`, an event
 *       listener, a store subscription — or a callback a helper runs after its
 *       OWN suspension, or the body of a `for await` loop, or a handler in the
 *       MARKUP (this guard walks the script only). None is modelled or
 *       enumerated. Measured on the BUG-3130 tree over the 25 files: `for await`
 *       0, `queueMicrotask` 0, `requestAnimationFrame` 3, `setTimeout(` 15,
 *       `setInterval(` 2, `addEventListener(` 10. One of them WAS a live
 *       member: `FieldEditor`'s typed-save debounce timer (and the blur flush
 *       of the same burst) sent a value typed under one identity as the next
 *       identity's edit — fixed in BUG-3130 with a
 *       fence captured at the burst's first keystroke. Left as a gap rather
 *       than a third table
 *       because timers and listeners are mostly UI, and a table of them would
 *       be read as coverage of the effects they schedule, which it would not be.
 *   (h) WHAT A TABLE ROW PINS (BUG-3130). A row in
 *       `KNOWN_OUTSIDE_FENCE` / `KNOWN_CONTINUATIONS` pins a callee (or a chain
 *       root) in a function, and how many times it occurs — not the arguments
 *       or the callback body. `toastStore.show('Copied')` becoming
 *       `toastStore.show(previousIdentityData)` under the same key stays green.
 *       Deliberately: a key that hashed the call text would fail on every copy
 *       edit, which trains a reader to re-paste keys without re-reading them —
 *       the reason `fnName` avoids offsets. Also unmodelled: a MEMBER assignment
 *       through a script-scope `const` (`obj.field = x`); only `let`/`var`
 *       roots are commits (d). The population's script-scope `const`
 *       containers are Sets and Maps, mutated through method calls, which the
 *       outside-fence leg does report.
 *
 * FAIL-CLOSED WITHIN ITS MODEL, which is what makes the gaps above survivable:
 * anything this guard tries to classify and cannot is a FAILURE, never a skip.
 * What it does not model at all is (a)-(h), and there it is silent. A file it cannot parse
 * fails. A send whose enclosing function it cannot resolve fails. It never
 * concludes "safe" from not having understood something — so the way this guard
 * goes wrong is by asking to be taught, which is visible, rather than by going
 * quiet, which is not.
 *
 * KNOWN GAPS ARE ENUMERATED, NOT TOLERATED IN BULK. The paths
 * this unit did not fix are listed in `KNOWN_UNFENCED` by exact
 * `file::function` path. Each listed path is EXPECTED to be unfenced: a path
 * that gets fixed without being removed from the list ALSO fails, so the list
 * cannot rot into a permanent exemption. Anything unfenced and unlisted fails.
 * That is what made this guard mergeable green while BUG-3105 was open; PR B
 * emptied the list, so from here any unfenced path is simply a failure.
 */
import { describe, it, expect } from 'vitest';
import { readFileSync } from 'node:fs';
import { parseComponent, walk, type AstSource, type Node } from '../../../test/identityFenceAst';

const ROOT = new URL('../../../', import.meta.url).pathname; // src/

/**
 * The child components ItemDetail mounts. Half 1 checks this against the real
 * import list, so this array cannot silently drift from the component.
 *
 * `BottomSheet` is deliberately absent: ItemDetail imports it but mounts it
 * nowhere (zero `<BottomSheet` occurrences), so it is a dead import rather than
 * a child. Reported on BUG-3095, not fixed here.
 */
const POPULATION: string[] = [
	'lib/components/editor/Editor.svelte',
	'lib/components/editor/EditorBubbleMenu.svelte',
	'lib/components/editor/EditorLinkPopover.svelte',
	'lib/components/editor/RawMarkdownEditor.svelte',
	'lib/components/fields/FieldEditor.svelte',
	'lib/components/fields/TagInput.svelte',
	'lib/components/timeline/ItemTimeline.svelte',
	// PLAN-2348 U3: presentation only, no requests and no awaits; it hands
	// onRestore through to TimelineVersionCard, which owns the fenced restore.
	'lib/components/timeline/HistoryView.svelte',
	'lib/components/timeline/TimelineVersionCard.svelte',
	'lib/components/ChildItems.svelte',
	'lib/components/BacklinksPanel.svelte',
	'lib/components/RelationBacklinksPanel.svelte',
	'lib/components/items/ItemPicker.svelte',
	'lib/components/items/ItemAttachmentStrip.svelte',
	'lib/components/items/DecisionChips.svelte',
	// TASK-5074: renderless; its read's continuations check the request token
	// and an identityFence() captured before the request.
	'lib/components/items/AcceptanceVerdictFeed.svelte',
	'lib/components/items/BuiltinUpdateNotice.svelte',
	// TASK-2199: no requests; its one await is the clipboard write, and the
	// callbacks it fires after it are fenced on the parent side (class C).
	'lib/components/items/OfflineRecoveryNotice.svelte',
	// TASK-2221: no requests and no awaits; it renders the save/sync props it
	// is given and a polite status region.
	'lib/components/items/SaveSyncStatus.svelte',
	'lib/components/layout/ItemHistory.svelte',
	// SPEC-6 U9d (TASK-3413): installed apps' item actions; its list load and
	// its mint each fence with authStore.identityFence() after the await.
	'lib/components/items/ItemAppActions.svelte',
	// TASK-4600: read-only loads fence identity and item generation after awaits.
	'lib/components/items/ItemCommitmentPanel.svelte',
	'lib/components/items/ItemCommitmentLinks.svelte',
	'lib/components/attachments/AttachmentSurfaceHost.svelte',
	'lib/components/common/QuickActionsMenu.svelte',
	'lib/components/common/Menu.svelte',
	'lib/components/common/MenuItem.svelte',
	'lib/components/common/ContentSkeleton.svelte',
	'lib/components/common/ContentError.svelte',
	// BUG-3050 U3: static notice text, no script beyond an import; no await, no send.
	'lib/components/common/StaleBodyNotice.svelte',
	// BUG-3230 U0: no requests and no awaits; its buttons call the parent.
	'lib/components/items/RefusedRawDraftNotice.svelte',
	// TASK-3607: renders a diff string it is given; no requests, no awaits.
	'lib/components/items/RestoredDraftResult.svelte',
	'lib/components/collections/EditCollectionModal.svelte',
	'lib/components/ShareDialog.svelte',
	'lib/components/items/CopyItemDialog.svelte',
	'lib/components/items/PushToAgentDialog.svelte',
];

/**
 * `TimelineVersionCard` is reached through `HistoryView`
 * rather than mounted by ItemDetail directly, so the import check below must
 * not expect it in ItemDetail's import list. It is in the POPULATION because it
 * is where the known member lives.
 */
const NOT_DIRECTLY_IMPORTED = new Set(['lib/components/timeline/TimelineVersionCard.svelte']);

/**
 * Paths this unit did not fix, each EXPECTED to be unfenced. Format:
 * `<population path>::<function name>`. The follow-up unit's contract is
 * exactly this list; removing an entry without fixing it, or fixing one without
 * removing it, fails.
 */
const KNOWN_UNFENCED: string[] = [
	// EMPTY since BUG-3105 PR B, which cleared the 36 paths PR A listed here. The
	// per-path dispositions — and the four the guard itself was wrong about —
	// are on BUG-3105's trail. Empty means nothing THIS MODEL can see is
	// unfenced; see gaps (b), (d) and (f) for what it cannot. Add to this only
	// with an exact path and a reason.
];

/**
 * Every post-await CALL outside a fence, classified (BUG-3130). Key:
 * `<population path>::<function name>::<callee text>`. Not a modelled send —
 * those must be fenced, above — and not a fence call itself.
 *
 * WHY A TABLE AND NOT A WIDER COMMIT MODEL. The census that produced this found
 * 168 such calls, 136 of them already after a fence. The obvious widening —
 * treat `toastStore.show` / `announce*` / `notify*` as commits — flags nothing
 * that is not already fenced wherever it follows a server request; the rows it
 * WOULD newly flag are the constant-text toasts after a clipboard await below,
 * which would then need a carve-out. A table names each row's reason instead.
 *
 * TWO-WAY, like `KNOWN_UNFENCED`: an unlisted call fails, and so does a listed
 * one that is gone or now fenced, so the table cannot rot into a blanket pass.
 * A callee called more than once in one function carries its count (`×3`),
 * so a new call of an already-classified shape still has to be read.
 */
const KNOWN_OUTSIDE_FENCE: Record<string, string> = {
	// ── pure predicates / computation: no effect to fence ──
	'lib/components/items/ItemAttachmentStrip.svelte::<nested in $effect>::req.stale ×3': 'pure: view-fence predicate',
	'lib/components/items/ItemAttachmentStrip.svelte::revalidateAfterRestore::req.stale ×2': 'pure: view-fence predicate',
	'lib/components/items/ItemAttachmentStrip.svelte::performDelete::req.stale': 'pure: view-fence predicate',
	'lib/components/common/QuickActionsMenu.svelte::handleSaveNewAction::isConflictOrNotFound': 'pure: error classifier',
	'lib/components/fields/FieldEditor.svelte::createRelationTarget::indexStillOurs': 'pure: reset-generation predicate',
	'lib/components/fields/FieldEditor.svelte::<nested in writeRelationList>::holdOrder.superseded': 'pure: ticket predicate',
	// Editor's mermaid render rows left with the render itself: it moved to
	// editor/mermaidRender.ts (TASK-2248 U2), a module this population does not
	// scan. It only draws a diagram into a node its caller hands it.
	// ── releases that must run under ANY identity (in a finally) ──
	'lib/components/items/ItemAttachmentStrip.svelte::<nested in $effect>::noteLoadEnd': 'release: in-flight counter',
	'lib/components/items/ItemAttachmentStrip.svelte::<nested in $effect>::stopLoadingMarker': 'release: timer clear',
	'lib/components/items/ItemAttachmentStrip.svelte::performDelete::unmarkDeleting': 'release: ref-counted in-flight marker',
	'lib/components/fields/FieldEditor.svelte::<nested in writeRelationList>::tick': 'release: flush before the literal release',
	// ── cleanup of a window the click itself opened (TASK-3413 U9d) ──
	'lib/components/items/ItemAppActions.svelte::open::tab.close': 'cleanup: closes the blank tab this click opened when the mint is refused; must run under any identity, carries no data',
	// ── identity-free UI after a LOCAL await (clipboard; no server request) ──
	'lib/components/ShareDialog.svelte::handleCopyLink::toastStore.show ×2': 'local: constant text after a clipboard write',
	'lib/components/items/PushToAgentDialog.svelte::handleCopyInstead::toastStore.show ×2': 'local: constant text after a clipboard write',
	'lib/components/items/PushToAgentDialog.svelte::handleCopyInstead::handleDismiss': 'local: after a clipboard write, view-fenced on destroyed/presenceGen',
	'lib/components/common/QuickActionsMenu.svelte::copyAndAnnounce::announce': 'local: copied/failed kind after a clipboard write',
	// ── local render of content already on screen ──
	// ── a server fact, true under any identity ──
	'lib/components/items/ItemAttachmentStrip.svelte::performDelete::announceAttachmentDeleted ×2':
		'global: a 204/404 is a fact about (ws, id), deliberately ahead of the view fence',
	// ── fenced by structure the positional rule does not model ──
	'lib/components/fields/FieldEditor.svelte::createRelationTarget::localIndex.upsert':
		'structural: gated on indexStillOurs(), whose reset generation an identity change moves (BUG-3130)',
};

/**
 * Every promise continuation in the population, dispositioned — gap (f)
 * ENUMERATED (BUG-3130). Key: see `continuationKeys`. Two-way, like the tables
 * above.
 *
 * WHY THIS EXISTS. BUG-3105 PR B enumerated these by hand and found ten. A
 * later unit (TASK-3118) added `DecisionChips`, whose `.then` painted a
 * response issued under the previous identity; nothing mechanical could see it,
 * because the hand table had no way to go stale loudly. This one does. It does
 * NOT check the continuation's fence — a predicate captured in the enclosing
 * function is gap (a) — so a row's reason is a reading, and a new continuation
 * fails here until someone does that reading.
 */
const KNOWN_CONTINUATIONS: Record<string, string> = {
	'lib/components/items/DecisionChips.svelte::<callback of $effect>::api.items.decisions.then':
		'fenced: identityFence() captured in the effect, checked with the latest-token (BUG-3130)',
	'lib/components/items/DecisionChips.svelte::<callback of $effect>::api.items.decisions.catch': 'log: console.warn only',
	'lib/components/items/AcceptanceVerdictFeed.svelte::load::api.items.verifications.then':
		'fenced: identityFence() captured in load before the request, checked with the latest-token and disposed (TASK-5074)',
	'lib/components/items/AcceptanceVerdictFeed.svelte::load::api.items.verifications.catch':
		'fenced: clears the rows only under the same token, disposed and identityFence() checks; logs with console.warn (TASK-5074)',
	'lib/components/timeline/ItemTimeline.svelte::probeAttachment::probe.then':
		'fenced: identityFence() captured in probeAttachment (BUG-3105 PR B)',
	'lib/components/timeline/ItemTimeline.svelte::<callback of registerAttachmentRestoredListener>::revalidateAttachmentMetadata.then':
		'fenced: identityFence() captured in the restore listener, checked with the workspace, epoch and per-id restore generation',
	'lib/components/editor/Editor.svelte::<callback of onMount>::api.server.capabilities.then':
		'global: unauthenticated, binary-static capabilities; a fence would disable the next identity\'s toolbar (BUG-3105)',
	'lib/components/editor/Editor.svelte::<callback of onMount>::api.server.capabilities.catch': 'no-op: empty handler',
	'lib/components/ChildItems.svelte::<callback of sseService.onItemEvent>::childrenSoon.run.catch':
		'no-op: empty handler for a canceled run; loadChildren carries its own fence (TASK-5397)',
	'lib/components/fields/FieldEditor.svelte::sendTyped::settled.then':
		'release: clears the typed display for a settled write; must run under any identity',
	'lib/components/timeline/ItemTimeline.svelte::<callback of $effect>::tick.then': 'ui: DOM role pass, cancelled on re-run',
	'lib/components/common/Menu.svelte::<callback of $effect>::tick.then': 'ui: placement and focus',
	'lib/components/common/QuickActionsMenu.svelte::<callback of $effect>::tick.then': 'ui: focus',
	'lib/components/items/CopyItemDialog.svelte::<callback of $effect>::tick.then': 'ui: focus',
	'lib/components/items/CopyItemDialog.svelte::resetForOpen::loadDestCollections.then':
		'fenced: flowGen and identityFence() captured in resetForOpen; selects the BUG-3200 preset only from the list loadDestCollections fenced',
	// TASK-2189: the archive toast's Undo. The toast outlives the modal, so it
	// carries the identity epoch captured at archive time, as the workspace
	// delete's Undo does (BUG-3006), and both continuations re-check it before
	// toasting.
	'lib/components/collections/EditCollectionModal.svelte::onAction::api.collections.restore.then':
		'fenced: authStore.identityEpoch compared with the epoch captured at archive time (TASK-2189)',
	'lib/components/collections/EditCollectionModal.svelte::onAction::api.collections.restore.catch':
		'fenced: authStore.identityEpoch compared with the epoch captured at archive time (TASK-2189)',
	// TASK-2191: the unsaved-edit baseline, read a tick after the form is
	// seeded. It copies the form's own state into a local; no request's data.
	'lib/components/collections/EditCollectionModal.svelte::<callback of $effect>::tick.then':
		'ui: draft baseline (TASK-2191), local state only',
};


function calleeText(src: AstSource, n: Node): string {
	return src.text(n.callee).replace(/\s+/g, '').replace(/\?\./g, '.');
}

/** A DIRECT REQUEST: an `api.*` call or a bare `fetch(`. */
function isDirectRequest(src: AstSource, n: Node): boolean {
	if (n.type !== 'CallExpression') return false;
	const c = calleeText(src, n);
	return c === 'fetch' || c.startsWith('api.') || c.startsWith('apiClient.');
}

/**
 * Script-level function names whose body issues a direct request — so a CALL to
 * one of them is itself a send.
 *
 * WHY THIS EXISTS, and it was a genuine hole rather than a refinement. The
 * commonest post-await send in this codebase is not an `api.*` call; it is a
 * call to the component's own loader: `await api.comments.create(…)` then
 * `await loadTimeline()`, `await api.items.create(…)` then `loadChildren()`.
 * Matching only `api.*` syntactically inside the handler misses every one of
 * them, and the miss is a FALSE NEGATIVE — the guard reports such a path as
 * having no send at all and stays silent.
 *
 * Found by auditing the same population by hand while
 * this guard was already green; `ItemTimeline` alone has six such handlers, none
 * of which this guard saw. Recorded here rather than quietly fixed because the
 * lesson is the guard's, not the codebase's: a green source scanner had not been
 * shown able to go red for the shape that dominates the population.
 *
 * ONE hop, matching `fenceHelperNames`: a helper calling a helper that requests
 * is not modelled and reads as no-send, which is the fail-open direction and is
 * therefore declared as gap (c) in the header rather than left implicit.
 */
function requestingHelperNames(src: AstSource): Set<string> {
	const names = new Set<string>();
	walk(src.script, (n) => {
		let fn: Node | null = null;
		let name = '';
		if (n.type === 'FunctionDeclaration' && n.id?.type === 'Identifier') {
			fn = n;
			name = n.id.name;
		} else if (n.type === 'VariableDeclarator' && isFnNode(n.init) && n.id?.type === 'Identifier') {
			fn = n.init;
			name = n.id.name;
		}
		if (!fn || !name) return;
		let requests = false;
		walk(fn, (m) => {
			if (isDirectRequest(src, m)) requests = true;
		});
		if (requests) names.add(name);
	});
	return names;
}

const isFnNode = (n: Node | undefined | null): n is Node =>
	!!n &&
	(n.type === 'ArrowFunctionExpression' ||
		n.type === 'FunctionExpression' ||
		n.type === 'FunctionDeclaration');

/**
 * A STABLE name for a function, used as the key in `KNOWN_UNFENCED`.
 *
 * The fallback deliberately avoids byte offsets. An offset-keyed entry changes
 * whenever anything ABOVE it in the file is edited, so the gap list would fail
 * on edits that have nothing to do with it — noise that trains a reader to
 * re-paste the key without re-reading the path, which is the one thing a
 * known-gaps list must not teach. Naming an anonymous callback after the call
 * it is an argument to (`onMount`, `$effect`) is stable under unrelated edits
 * and still unique in practice; a genuine collision between two anonymous
 * callbacks of the same callee in one file would merge their entries, which
 * fails closed (both must be fixed to clear one).
 */
function fnName(src: AstSource, n: Node, ancestors: Node[]): string {
	if (n.id?.name) return n.id.name;
	const parent = ancestors[ancestors.length - 1];
	if (parent?.type === 'VariableDeclarator' && parent.id?.type === 'Identifier') return parent.id.name;
	if (parent?.type === 'Property' && parent.key?.type === 'Identifier') return parent.key.name;
	// A call whose CALLEE IS A FUNCTION is an IIFE — `(async () => {…})()` — and
	// its "callee text" is the entire function body. Using that as a label
	// produced a multi-kilobyte key containing the whole source of the function,
	// which is unreadable, and unstable under any edit inside it. A contract key
	// has to be short and has to survive edits to the code it names, so an IIFE
	// is named for the nearest NAMED thing enclosing it instead.
	const calleeLabel = (c: Node): string | null => {
		if (isFnNode(c.callee)) return null;
		const t = calleeText(src, c);
		return t.length <= 40 ? t : null;
	};
	if (parent?.type === 'CallExpression' && parent.callee) {
		const l = calleeLabel(parent);
		if (l) return `<callback of ${l}>`;
	}
	for (let i = ancestors.length - 1; i >= 0; i--) {
		const a = ancestors[i];
		if (a.type === 'CallExpression' && a.callee) {
			const l = calleeLabel(a);
			if (l) return `<nested in ${l}>`;
		}
		if (isFnNode(a) && a.id?.name) return `<nested in ${a.id.name}>`;
		if (a.type === 'VariableDeclarator' && a.id?.type === 'Identifier') {
			return `<nested in ${a.id.name}>`;
		}
	}
	return '<anonymous>';
}

/**
 * Names bound from `authStore.identityFence()` inside this function.
 * Provenance gap (a): only a direct call to that member expression counts.
 */
function fenceNamesIn(src: AstSource, fn: Node): Set<string> {
	const names = new Set<string>();
	walk(fn, (n) => {
		if (n.type !== 'VariableDeclarator' || !n.init) return;
		if (n.init.type !== 'CallExpression') return;
		if (calleeText(src, n.init) !== 'authStore.identityFence') return;
		if (n.id?.type === 'Identifier') names.add(n.id.name);
	});
	return names;
}

/**
 * Names of local helpers whose body CALLS one of `names` — the `stale()` shape.
 *
 * ChildItems does not call its predicate at the send; it folds it into a
 * `const stale = () => destroyed || !isSameIdentity() || …` declared in the
 * same function, and calls `stale()` after each await. Without this hop the
 * guard reports every one of those paths as unfenced, which is how it first
 * behaved — it flagged the six paths this unit had just fixed.
 *
 * ONE hop only, and that bound is deliberate rather than lazy: a helper calling
 * a helper calling the predicate is not modelled and reads as unfenced, which
 * fails closed. Widening it is how a source scanner acquires an unbounded tail.
 */
function fenceHelperNames(src: AstSource, fn: Node, names: Set<string>): Set<string> {
	const helpers = new Set<string>();
	if (names.size === 0) return helpers;
	walk(fn, (n) => {
		if (n.type !== 'VariableDeclarator' || !isFnNode(n.init)) return;
		if (n.id?.type !== 'Identifier') return;
		let calls = false;
		walk(n.init, (m) => {
			if (m.type === 'CallExpression' && names.has(calleeText(src, m))) calls = true;
		});
		if (calls) helpers.add(n.id.name);
	});
	return helpers;
}

/** Offsets at which the predicate — or a one-hop helper around it — is CALLED. */
function fenceCallOffsets(src: AstSource, fn: Node, names: Set<string>): number[] {
	const out: number[] = [];
	if (names.size === 0) return out;
	const helpers = fenceHelperNames(src, fn, names);
	walk(fn, (n) => {
		if (n.type !== 'CallExpression') return;
		const c = calleeText(src, n);
		if (names.has(c) || helpers.has(c)) out.push(n.start);
	});
	return out;
}

/**
 * Enclosing loop whose body contains an `await`, if any.
 *
 * THE BACK-EDGE CASE, encoded deliberately. `for (const x of xs) { await
 * send(x); }` has its send TEXTUALLY BEFORE every await in the function, so a
 * naive "is there an await above this send" reading calls it safe. It is not:
 * every iteration after the first runs after the previous iteration's await.
 * ChildItems' two reorder loops are exactly this shape and were the least
 * guarded paths in the population, so a guard that reads them as fine would
 * have certified the worst rows.
 */
/**
 * True when `a` and `b` sit in DIFFERENT branches of the same `if` or ternary,
 * and therefore never both run.
 *
 * Without this the guard reports a false positive on the common shape
 * `const res = itemId ? await api.listItem(…) : await api.listCollection(…)`:
 * the first branch's await is textually before the second branch's send, so a
 * position-only reading calls the second "after an await". It is not — the two
 * are alternatives.
 *
 * A false positive is fail-closed and would be survivable on its own. It is not
 * survivable HERE: this guard's findings are the follow-up unit's contract, and
 * an entry naming a path that is not a defect sends the next reader to fence
 * something that cannot race. A wrong gap list is worse than a short one.
 *
 * `try`/`catch` is deliberately NOT treated as exclusive: a catch block really
 * does run after the try block's await, which is a genuine await-then-send.
 */
function branchExclusive(fn: Node, a: Node, b: Node): boolean {
	const contains = (n: Node | null | undefined, x: Node) => !!n && n.start <= x.start && n.end >= x.end;
	let exclusive = false;
	walk(fn, (n) => {
		if (exclusive) return;
		if (n.type === 'ConditionalExpression') {
			if (
				(contains(n.consequent, a) && contains(n.alternate, b)) ||
				(contains(n.alternate, a) && contains(n.consequent, b))
			) {
				exclusive = true;
			}
		} else if (n.type === 'IfStatement') {
			if (
				(contains(n.consequent, a) && contains(n.alternate, b)) ||
				(contains(n.alternate, a) && contains(n.consequent, b))
			) {
				exclusive = true;
			}
		}
	});
	return exclusive;
}

function awaitBearingLoopAncestor(ancestors: Node[]): Node | null {
	const LOOPS = new Set(['ForStatement', 'ForOfStatement', 'ForInStatement', 'WhileStatement', 'DoWhileStatement']);
	for (let i = ancestors.length - 1; i >= 0; i--) {
		const a = ancestors[i];
		if (!LOOPS.has(a.type)) continue;
		let hasAwait = false;
		walk(a.body ?? a, (n) => {
			if (n.type === 'AwaitExpression') hasAwait = true;
		});
		if (hasAwait) return a;
	}
	return null;
}

/**
 * Script-scope bindings a handler can COMMIT to — component state.
 *
 * BUG-3105 step 1. BUG-3095's guard modelled only REQUESTS, and said so as a
 * declared gap. A post-await assignment to component state leaks the same way a
 * request does, one direction reversed: instead of the previous identity's
 * intent going out on the next identity's cookie, the previous identity's DATA
 * lands in the next identity's pane. `ShareDialog` is the proof — six unguarded
 * await-then-commit paths, no fence of any kind anywhere in the file, and it
 * appeared NOWHERE in BUG-3095's emitted list.
 *
 * Only top-level `let`/`var` count. A `const` cannot be reassigned, and a
 * binding declared INSIDE the handler is that handler's own local — writing it
 * after an await commits nothing anyone else can read.
 */
function componentStateNames(src: AstSource): Set<string> {
	const names = new Set<string>();
	for (const stmt of src.script.body ?? []) {
		if (stmt.type !== 'VariableDeclaration' || stmt.kind === 'const') continue;
		for (const d of stmt.declarations ?? []) {
			if (d.id) patternNamesInto(d.id, names);
		}
	}
	return names;
}

/** Every identifier bound by a declaration pattern (destructuring included). */
function patternNamesInto(p: Node, out: Set<string>) {
	if (!p) return;
	switch (p.type) {
		case 'Identifier':
			out.add(p.name);
			return;
		case 'ObjectPattern':
			for (const pr of p.properties ?? []) patternNamesInto(pr.value ?? pr.argument, out);
			return;
		case 'ArrayPattern':
			for (const el of p.elements ?? []) if (el) patternNamesInto(el, out);
			return;
		case 'AssignmentPattern':
			patternNamesInto(p.left, out);
			return;
		case 'RestElement':
			patternNamesInto(p.argument, out);
			return;
	}
}

/**
 * Names destructured out of `$props()` — the PARENT's callbacks.
 *
 * Calling one after an await is a commit too, and the sharpest kind: it hands
 * the previous identity's data upward into a parent that has already moved on.
 * `ItemPicker.invokeCreate` is the member that made this worth modelling — it
 * awaits the parent's `oncreate` and cannot be fenced by the caller either,
 * because it passes neither workspace nor epoch up.
 */
function propCallbackNames(src: AstSource): Set<string> {
	const names = new Set<string>();
	walk(src.script, (n) => {
		if (n.type !== 'VariableDeclarator' || !n.init) return;
		if (n.init.type !== 'CallExpression') return;
		if (calleeText(src, n.init) !== '$props') return;
		const all = new Set<string>();
		patternNamesInto(n.id, all);
		// A callback by convention: `onFoo` / `onfoo`. Narrow deliberately — a
		// plain data prop is not something a handler can commit THROUGH.
		for (const nm of all) if (/^on[A-Za-z]/.test(nm) || /^on[a-z]/.test(nm)) names.add(nm);
	});
	return names;
}

/** The root identifier an assignment target writes through. */
function assignmentRoot(n: Node): string | null {
	let t = n;
	while (t && (t.type === 'MemberExpression' || t.type === 'ChainExpression')) {
		t = t.object ?? t.expression;
	}
	return t && t.type === 'Identifier' ? t.name : null;
}

interface Finding {
	path: string;
	fn: string;
	line: number;
	callee: string;
	reason: string;
}

/** A post-await call outside any fence that is not a modelled send (BUG-3130). */
interface Outside {
	key: string;
	line: number;
}

type Analysis = { findings: Finding[]; fenced: string[]; outside: Outside[] };

function analyseFile(path: string): Analysis {
	let code: string;
	try {
		code = readFileSync(ROOT + path, 'utf8');
	} catch (e) {
		// FAIL CLOSED, and cleanly: a POPULATION entry naming a file that is not
		// there is a finding, not a crash. Raised while mutating this guard — an
		// ENOENT escaping here reads as a broken test rather than as the guard
		// reporting a stale population, which is the same confusion the
		// population check exists to prevent.
		return {
			findings: [{ path, fn: '<file>', line: 0, callee: '<read>', reason: `missing file: ${String(e)}` }],
			fenced: [],
			outside: [],
		};
	}
	return analyseSource(path, code);
}

/**
 * True when `n` sits inside the FINALIZER of a try statement, at any depth
 * within the function under analysis (the caller already excludes nested
 * functions). `ancestors` runs outermost-first, as `walk` supplies it.
 */
function inFinalizer(ancestors: Node[], n: Node): boolean {
	const chain = [...ancestors, n];
	for (let i = 0; i < chain.length - 1; i++) {
		const a = chain[i];
		if (a.type === 'TryStatement' && a.finalizer && a.finalizer === chain[i + 1]) return true;
	}
	return false;
}

/**
 * A plain `=` whose right-hand side is a LITERAL (`false`, `null`, `0`, `''`).
 * Template literals are not `Literal` nodes and do not qualify: `${x}` can carry
 * data. Neither does `undefined`, which is an Identifier and could be shadowed.
 */
function isLiteralAssignment(n: Node): boolean {
	return n.type === 'AssignmentExpression' && n.operator === '=' && n.right?.type === 'Literal';
}

/**
 * The start of the innermost `catch`/`finally` clause holding `n` whose try
 * contains one of the `preceding` awaits in a part that ENTERS that clause —
 * the block for a catch; the block or the handler for a finally. -Infinity when
 * there is none, so it never lowers a bound.
 */
function clauseBound(ancestors: Node[], n: Node, preceding: Node[]): number {
	const chain = [...ancestors, n];
	const within = (outer: Node | null | undefined, x: Node) =>
		!!outer && outer.start <= x.start && outer.end >= x.end;
	let bound = -Infinity;
	for (let i = 0; i < chain.length - 1; i++) {
		const t = chain[i];
		if (t.type !== 'TryStatement') continue;
		const next = chain[i + 1];
		let entering: Node[] = [];
		if (t.handler && next === t.handler) entering = [t.block];
		else if (t.finalizer && next === t.finalizer) entering = [t.block, t.handler];
		else continue;
		if (preceding.some((a) => entering.some((part) => within(part, a)))) {
			bound = Math.max(bound, next.start);
		}
	}
	return bound;
}

/**
 * The end of the latest try statement that precedes `n`, holds one of the
 * `preceding` awaits in its BLOCK, and has a catch with no fence call in it —
 * so the catch path reaches `n` without passing any fence inside the try.
 * -Infinity when there is none. A fence anywhere in the catch counts: the
 * guard checks that a fence is CALLED on the path, not what its branch does
 * (declared gap (b)).
 */
function postTryBound(fn: Node, n: Node, preceding: Node[], fenceOffsets: number[]): number {
	let bound = -Infinity;
	walk(fn, (t) => {
		if (t.type !== 'TryStatement' || !t.handler || t.end > n.start) return;
		if (!preceding.some((a) => t.block.start <= a.start && t.block.end >= a.end)) return;
		const catchFenced = fenceOffsets.some((o) => o > t.handler.start && o < t.handler.end);
		if (!catchFenced) bound = Math.max(bound, t.end);
	});
	return bound;
}

/** The await expressions whose nearest enclosing function is `fn` itself. */
function ownAwaits(fn: Node): Node[] {
	const out: Node[] = [];
	walk(fn, (n, ancestors) => {
		if (n.type !== 'AwaitExpression') return;
		for (const a of ancestors) if (a !== fn && isFnNode(a)) return;
		out.push(n);
	});
	return out;
}

function analyseSource(path: string, code: string): Analysis {
	let src: AstSource;
	try {
		src = parseComponent(code);
	} catch (e) {
		// FAIL CLOSED: a file we cannot parse is a failure, never a skip.
		return {
			findings: [{ path, fn: '<file>', line: 0, callee: '<parse>', reason: `unparseable: ${String(e)}` }],
			fenced: [],
			outside: [],
		};
	}

	const findings: Finding[] = [];
	const fenced: string[] = [];
	const outside: Outside[] = [];
	const helperSends = requestingHelperNames(src);
	const stateNames = componentStateNames(src);
	const propCallbacks = propCallbackNames(src);

	/** What a send or commit is CALLED, for the finding text. */
	const describe = (n: Node): string => {
		if (n.type === 'AssignmentExpression' || n.type === 'UpdateExpression') {
			const root = assignmentRoot(n.type === 'UpdateExpression' ? n.argument : n.left);
			return `${root} = …`;
		}
		return calleeText(src, n);
	};

	const isRequestNode = (n: Node) =>
		isDirectRequest(src, n) ||
		(n.type === 'CallExpression' && helperSends.has(calleeText(src, n)));

	const isCommitNode = (n: Node) => {
		if (n.type === 'AssignmentExpression') {
			const root = assignmentRoot(n.left);
			return !!root && stateNames.has(root);
		}
		if (n.type === 'UpdateExpression') {
			const root = assignmentRoot(n.argument);
			return !!root && stateNames.has(root);
		}
		if (n.type === 'CallExpression') return propCallbacks.has(calleeText(src, n));
		return false;
	};

	const isSend = (n: Node) => isRequestNode(n) || isCommitNode(n);

	walk(src.script, (fn, fnAncestors) => {
		if (!isFnNode(fn)) return;
		// Only functions that can suspend are in scope — and only THIS
		// function's own awaits make it suspend. An await inside a nested
		// function is that function's suspension, not this one's (BUG-3105:
		// Editor's onMount callback was listed because an `upload: async` arrow
		// defined inside it awaited, and every statement after that arrow's
		// DEFINITION read as "after an await").
		const awaitNodes = ownAwaits(fn);
		if (awaitNodes.length === 0) return;

		const name = fnName(src, fn, fnAncestors);
		const names = fenceNamesIn(src, fn);
		const fenceOffsets = fenceCallOffsets(src, fn, names);

		// `awaitNodes` holds NODES, not offsets, because a send
		// is usually ITSELF awaited (`const x = await api.foo()`), and that
		// wrapping AwaitExpression starts before the call it contains. Counting
		// it as "an await preceding this send" leaves no room for any fence and
		// reports every awaited request as unfenced — which is exactly how this
		// guard first behaved, flagging the six paths this unit had just fixed.
		// A send's own await is not something it can be fenced against.
		walk(fn, (n, ancestors) => {
			// A call that is neither a modelled send nor a fence call is not
			// required to be fenced, but one reached outside a fence must be
			// CLASSIFIED (BUG-3130). It takes the same positional rule below, so
			// "outside a fence" means exactly what it means for a send.
			const otherCall =
				!isSend(n) && n.type === 'CallExpression' && !fenceOffsets.includes(n.start);
			if (!isSend(n) && !otherCall) return;
			// A nested function's sends belong to that function, not this one.
			for (const a of ancestors) {
				if (a !== fn && isFnNode(a)) return;
			}
			// A LITERAL assignment inside a `finally` is not a commit (BUG-3105): a
			// commit carries data across the await, and a literal carries none. This is what lets a busy flag clear
			// UNCONDITIONALLY — `finally { creating = false }` must run under any
			// identity, or a failed request leaves the component disabled. Narrow
			// by construction: a non-literal assignment in a finally still fires,
			// and so does a literal assignment anywhere else. Both are pinned by
			// the fixture test at the bottom of this file.
			if (isLiteralAssignment(n) && inFinalizer(ancestors, n)) return;

			const loop = awaitBearingLoopAncestor([...ancestors, n]);
			// An await counts as PRECEDING this send only if it does not contain
			// it — a send's own `await` is not a suspension point it could have
			// been fenced after.
			const preceding = awaitNodes.filter(
				(a) => a.start < n.start && a.end < n.end && !branchExclusive(fn, a, n)
			);
			const afterAwait = preceding.length > 0 || loop !== null;
			if (!afterAwait) return;

			// The fence must be called between the await and the send. In the loop
			// case there is no "before" in the textual sense — the back edge is the
			// await — so the requirement is a fence call inside the loop body,
			// textually above the send.
			let lowerBound = loop ? loop.start : Math.max(...preceding.map((a) => a.start));
			// A CATCH or FINALLY is not "after" the fence calls in its try block
			// in the sense position implies (BUG-3105; see the non-literal
			// control below). A catch is entered from the await THROWING, so a
			// fence textually after that await never ran; a finally is entered on
			// every exit, INCLUDING the fence's own early return — which is the
			// exact path on which the identity has changed. So when an await
			// preceding the send lies inside that try, the fence must be called
			// inside the clause itself. When every preceding await is BEFORE the
			// try, a fence between that await and the try still counts: returning
			// there never enters it. (A fence before an await protects nothing
			// after it under any rule, so that case is not this rule's concern.)
			lowerBound = Math.max(lowerBound, clauseBound(ancestors, n, preceding));
			// The same exception edge, one statement further out: a send AFTER a
			// try/catch is reached from the catch too, bypassing any fence in the
			// try block (found writing EditCollectionModal.loadPreviewContext,
			// whose placeholder commit falls through from an empty catch).
			lowerBound = Math.max(lowerBound, postTryBound(fn, n, preceding, fenceOffsets));
			const ok = fenceOffsets.some((o) => o > lowerBound && o < n.start);

			const label = `${path}::${name}`;
			if (otherCall) {
				if (!ok) outside.push({ key: `${label}::${calleeText(src, n)}`, line: src.line(n.start) });
				return;
			}
			if (ok) {
				fenced.push(label);
			} else {
				findings.push({
					path,
					fn: name,
					line: src.line(n.start),
					callee: describe(n),
					reason:
						names.size === 0
							? 'no authStore.identityFence() bound in this function'
							: 'fence bound but not called between the await and the send',
				});
			}
		});
	});

	return { findings, fenced, outside };
}

const CONTINUATION_METHODS = new Set(['then', 'catch', 'finally']);

/**
 * Every function handed to `.then` / `.catch` / `.finally` in a file, keyed
 * `<path>::<enclosing function>::<chain root>.<method>` — gap (f)'s population,
 * enumerated rather than modelled (BUG-3130). The chain root is the call the
 * continuation hangs off (`api.items.decisions`, `tick`, `renderQueue`), found
 * by walking back through earlier `.then`/`.catch` links, so the key survives
 * edits inside the callbacks. Two continuations with the same key in one
 * function are COUNTED into it (`withCounts`), not merged.
 */
function continuationKeys(path: string, code: string): string[] {
	let src: AstSource;
	try {
		src = parseComponent(code);
	} catch (e) {
		return [`${path}::<parse>::${String(e)}`];
	}
	const counts = new Map<string, number>();
	// `p.then` and `p['then']` are the same continuation; the computed spelling
	// was a way round the original check (BUG-3130).
	const memberName = (m: Node): string | undefined =>
		m.computed ? (m.property?.type === 'Literal' ? String(m.property.value) : undefined) : m.property?.name;
	walk(src.script, (n, ancestors) => {
		if (n.type !== 'CallExpression' || n.callee?.type !== 'MemberExpression') return;
		const method = memberName(n.callee);
		if (!method || !CONTINUATION_METHODS.has(method)) return;
		// ANY argument, not only an inline function: `settled.then(release,
		// release)` hands over a callback by NAME and runs it after the same
		// suspension (BUG-3130).
		if ((n.arguments ?? []).length === 0) return;
		let o: Node = n.callee.object;
		for (;;) {
			if (o?.type === 'CallExpression') o = o.callee;
			else if (o?.type === 'MemberExpression' && CONTINUATION_METHODS.has(memberName(o) ?? '')) o = o.object;
			else break;
		}
		const root = src.text(o).replace(/\s+/g, '').replace(/\?\./g, '.').slice(0, 60);
		let enclosing = '<module>';
		for (let i = ancestors.length - 1; i >= 0; i--) {
			if (isFnNode(ancestors[i])) {
				enclosing = fnName(src, ancestors[i], ancestors.slice(0, i));
				break;
			}
		}
		const key = `${path}::${enclosing}::${root}.${method}`;
		counts.set(key, (counts.get(key) ?? 0) + 1);
	});
	return withCounts(counts);
}

/**
 * Keys with their OCCURRENCE COUNT folded in (`… ×2`) when above one — so a
 * second call of an already-classified shape in the same function changes the
 * key and fails, instead of hiding behind the row the first one earned
 * (BUG-3130). The count is stable under edits elsewhere in the file, which a
 * line number or an ordinal is not.
 */
function withCounts(counts: Map<string, number>): string[] {
	return [...counts.entries()].map(([k, n]) => (n > 1 ? `${k} ×${n}` : k));
}

describe('BUG-3095 — child population identity fence', () => {
	it('the reviewed population is the population ItemDetail actually mounts', () => {
		const detail = readFileSync(ROOT + 'lib/components/items/ItemDetail.svelte', 'utf8');
		const imported = new Set<string>();
		for (const m of detail.matchAll(/import\s+(\w+)\s+from\s+'(#lib\/[^']+\.svelte)'/g)) {
			const [, local, spec] = m;
			// Mounted, not merely imported — a dead import is not a child.
			if (!new RegExp(`<${local}\\b`).test(detail)) continue;
			imported.add(spec.replace('#lib/', 'lib/'));
		}
		// Relative imports (`./ItemPicker.svelte`) resolve against the items dir.
		for (const m of detail.matchAll(/import\s+(\w+)\s+from\s+'(\.\/[^']+\.svelte)'/g)) {
			const [, local, spec] = m;
			if (!new RegExp(`<${local}\\b`).test(detail)) continue;
			imported.add('lib/components/items/' + spec.replace('./', ''));
		}

		const reviewed = new Set(POPULATION.filter((p) => !NOT_DIRECTLY_IMPORTED.has(p)));
		const missing = [...imported].filter((p) => !reviewed.has(p)).sort();
		const stale = [...reviewed].filter((p) => !imported.has(p)).sort();

		expect(
			{ missing, stale },
			'ItemDetail mounts a child this guard has never reviewed, or POPULATION names one it no longer mounts. ' +
				'Add it to POPULATION (and review its await-then-request paths) or remove it.'
		).toEqual({ missing: [], stale: [] });
	});

	it('every await-then-send path in the population holds an identity fence', () => {
		const findings: Finding[] = [];
		for (const path of POPULATION) findings.push(...analyseFile(path).findings);
		const unlisted = findings
			.map((f) => ({ ...f, label: `${f.path}::${f.fn}` }))
			.filter((f) => !KNOWN_UNFENCED.includes(f.label));

		// ONE ROW PER PATH, not per offending statement (BUG-3105).
		// The commit model made the difference load-bearing: a single handler can
		// commit a dozen times, so `BacklinksPanel.loadFirstPage` alone emitted
		// eight rows and the real shape of the list — how many HANDLERS need
		// fencing — was buried. The fix is per handler, so the unit of the
		// contract is the handler; the first offending line is enough to find it
		// and the count says how much is behind it.
		const byPath = new Map<string, typeof unlisted>();
		for (const f of unlisted) {
			const list = byPath.get(f.label) ?? [];
			list.push(f);
			byPath.set(f.label, list);
		}
		const rows = [...byPath.entries()]
			.map(([label, fs]) => {
				const first = fs.reduce((a, b) => (a.line <= b.line ? a : b));
				const more = fs.length - 1;
				return `${label} @${first.line} → ${first.callee}${more > 0 ? ` (+${more} more)` : ''} (${first.reason})`;
			})
			.sort();

		expect(
			rows,
			'An await-then-send path with no identity fence — a REQUEST or a COMMIT ' +
				'reachable after an await. Fence the handler with authStore.identityFence(), ' +
				'or — if it belongs to the follow-up unit — add its exact file::function ' +
				'path to KNOWN_UNFENCED.'
		).toEqual([]);
	});

	it('every KNOWN_UNFENCED entry is still unfenced, so the list cannot rot into an exemption', () => {
		const findings: Finding[] = [];
		for (const path of new Set(KNOWN_UNFENCED.map((k) => k.split('::')[0]))) {
			findings.push(...analyseFile(path).findings);
		}
		const stillUnfenced = new Set(findings.map((f) => `${f.path}::${f.fn}`));
		const fixed = KNOWN_UNFENCED.filter((k) => !stillUnfenced.has(k)).sort();
		expect(
			fixed,
			'These paths are listed as known-unfenced but are now fenced (or gone). ' +
				'Remove them from KNOWN_UNFENCED — a stale entry is a permanent hole.'
		).toEqual([]);
	});
});

describe('BUG-3130 — post-await calls outside a fence, and promise continuations, are classified', () => {
	it('the outside-fence calls in the population are exactly KNOWN_OUTSIDE_FENCE', () => {
		const counts = new Map<string, number>();
		const firstLine = new Map<string, number>();
		for (const path of POPULATION) {
			for (const o of analyseFile(path).outside) {
				counts.set(o.key, (counts.get(o.key) ?? 0) + 1);
				if (!firstLine.has(o.key)) firstLine.set(o.key, o.line);
			}
		}
		const seen = new Set(withCounts(counts));
		const unlisted = [...seen]
			.filter((k) => !(k in KNOWN_OUTSIDE_FENCE))
			.map((k) => `${k} @${firstLine.get(k.replace(/ ×\d+$/, ''))}`)
			.sort();
		const stale = Object.keys(KNOWN_OUTSIDE_FENCE).filter((k) => !seen.has(k)).sort();
		expect(
			{ unlisted, stale },
			'A call reached after an await with no identity fence before it. Either fence the ' +
				'function, or read the call and classify it in KNOWN_OUTSIDE_FENCE with its reason. ' +
				'A STALE row is one that is now fenced or gone: remove it.'
		).toEqual({ unlisted: [], stale: [] });
	});

	it('the promise continuations in the population are exactly KNOWN_CONTINUATIONS', () => {
		const seen = new Set<string>();
		for (const path of POPULATION) {
			for (const k of continuationKeys(path, readFileSync(ROOT + path, 'utf8'))) seen.add(k);
		}
		const unlisted = [...seen].filter((k) => !(k in KNOWN_CONTINUATIONS)).sort();
		const stale = Object.keys(KNOWN_CONTINUATIONS).filter((k) => !seen.has(k)).sort();
		expect(
			{ unlisted, stale },
			'A promise continuation runs after a suspension this guard does not model (gap (f)). ' +
				'Read it: fence what it commits, then classify it in KNOWN_CONTINUATIONS. ' +
				'A STALE row names a continuation that is gone: remove it.'
		).toEqual({ unlisted: [], stale: [] });
	});

	it('a continuation is enumerated whether its callback is inline, NAMED, or chained', () => {
		const code = `<script lang="ts">
	import { api } from '#lib/api/client.ts';
	function go() {
		const done = () => {};
		api.items.get('ws', 'a').then((r) => r).catch(() => {});
		api.items.get('ws', 'b').finally(done);
	}
</script>`;
		expect(continuationKeys('f.svelte', code).sort()).toEqual([
			'f.svelte::go::api.items.get.catch',
			'f.svelte::go::api.items.get.finally',
			'f.svelte::go::api.items.get.then',
		]);
	});

	it("a COMPUTED ['then'] is the same continuation", () => {
		const code = `<script lang="ts">
	import { api } from '#lib/api/client.ts';
	function go() {
		api.items.get('ws', 'a')['then']((r) => r);
	}
</script>`;
		expect(continuationKeys('f.svelte', code)).toEqual(['f.svelte::go::api.items.get.then']);
	});

	it('a SECOND continuation of the same shape changes the key, so it cannot hide behind the first', () => {
		const code = `<script lang="ts">
	import { api } from '#lib/api/client.ts';
	function go() {
		api.items.get('ws', 'a').then((r) => r);
		api.items.get('ws', 'b').then((r) => r);
	}
</script>`;
		expect(continuationKeys('f.svelte', code)).toEqual(['f.svelte::go::api.items.get.then ×2']);
	});

	it('CONTROL: a .then with no callback, and a method merely NAMED then elsewhere, are not', () => {
		const code = `<script lang="ts">
	function go(p: Promise<void>, o: { thenable: () => void }) {
		void p.then();
		o.thenable();
	}
</script>`;
		expect(continuationKeys('f.svelte', code)).toEqual([]);
	});

	// One handler, variants differing only in the statement under test.
	const fixture = (body: string) => `<script lang="ts">
	import { api } from '#lib/api/client.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { toastStore } from '#lib/stores/toast.svelte.ts';
	async function go() {
		const isSameIdentity = authStore.identityFence();
		const r = await api.items.get('ws', 'slug');
		${body}
	}
</script>`;
	const keys = (code: string) => analyseSource('fixture.svelte', code).outside.map((o) => o.key);

	it('a store call after an await with no fence before it is reported', () => {
		expect(keys(fixture('toastStore.show(r.title);'))).toEqual(['fixture.svelte::go::toastStore.show']);
	});

	it('CONTROL: the same call after the fence is not', () => {
		expect(keys(fixture('if (!isSameIdentity()) return;\n\t\ttoastStore.show(r.title);'))).toEqual([]);
	});

	it('CONTROL: the fence call itself is not reported', () => {
		// Without this every fenced function would list its own predicate.
		expect(keys(fixture('if (!isSameIdentity()) return;'))).toEqual([]);
	});

	it('CONTROL: a modelled send is not reported here — it is a finding, not a row', () => {
		const res = analyseSource('fixture.svelte', fixture("await api.items.get('ws', 'other');"));
		expect(res.outside).toEqual([]);
		expect(res.findings.map((f) => f.callee)).toEqual(['api.items.get']);
	});

	it('CONTROL: a call in a function with no await is not reported', () => {
		const code = fixture('').replace("const r = await api.items.get('ws', 'slug');", 'toastStore.show("x");');
		expect(keys(code)).toEqual([]);
	});
});

describe('BUG-3105 — the literal-in-finally refinement, with its controls', () => {
	// One handler shape, three variants that differ ONLY in the statement under
	// test, so each leg discriminates exactly one property of the refinement.
	const fixture = (body: string) => `<script lang="ts">
	import { api } from '#lib/api/client.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	let busy = $state(false);
	let data = $state<unknown>(null);
	async function go() {
		const isSameIdentity = authStore.identityFence();
		busy = true;
		try {
			const r = await api.items.get('ws', 'slug');
			if (!isSameIdentity()) return;
			data = r;
		} finally {
			${body}
		}
	}
</script>`;
	const rows = (code: string) =>
		analyseSource('fixture.svelte', code).findings.map((f) => `${f.fn}:${f.callee}`);

	it('a LITERAL assignment inside a finally is not a commit', () => {
		expect(rows(fixture('busy = false;'))).toEqual([]);
	});

	it('CONTROL: a NON-literal assignment inside a finally still fires', () => {
		// Without this leg the refinement is indistinguishable from "ignore
		// finally blocks", which would be a real hole: `data` carries the
		// response across the await.
		expect(rows(fixture('data = String(busy);'))).toEqual(['go:data = …']);
	});

	it('CONTROL: a literal assignment OUTSIDE a finally still fires', () => {
		const code = fixture('busy = false;').replace(
			'data = r;',
			'data = r;\n\t\t\tawait api.items.get(\'ws\', \'other\');\n\t\t\tbusy = false;'
		);
		expect(rows(code)).toEqual(['go:busy = …']);
	});

	it('CONTROL: a commit in a CATCH is not protected by a fence in the try', () => {
		// The catch is entered from the await throwing, so the fence call that
		// sits textually between them never ran.
		const code = fixture('busy = false;').replace(
			'\t\t} finally {',
			'\t\t} catch (e) {\n\t\t\tdata = e;\n\t\t} finally {'
		);
		expect(rows(code)).toEqual(['go:data = …']);
	});

	it('CONTROL: a commit AFTER a try/catch is not protected by a fence in the try', () => {
		const code = fixture('busy = false;').replace(
			'\t\t} finally {\n\t\t\tbusy = false;\n\t\t}',
			'\t\t} catch {\n\t\t\t// swallowed\n\t\t}\n\t\tdata = null;'
		);
		expect(rows(code)).toEqual(['go:data = …']);
	});

	it('a fence in the catch covers the fall-through after the try', () => {
		const code = fixture('busy = false;').replace(
			'\t\t} finally {\n\t\t\tbusy = false;\n\t\t}',
			'\t\t} catch {\n\t\t\tif (!isSameIdentity()) return;\n\t\t}\n\t\tdata = null;'
		);
		expect(rows(code)).toEqual([]);
	});

	it('an await inside a NESTED function does not make the outer one suspend', () => {
		const code = `<script lang="ts">
	import { api } from '#lib/api/client.ts';
	let data = $state<unknown>(null);
	function setup() {
		const later = async () => {
			await api.items.get('ws', 'slug');
		};
		data = later;
	}
</script>`;
		expect(rows(code)).toEqual([]);
	});

	it('a fence called BEFORE the try protects its finally — returning there never enters it', () => {
		// Guards the clause rule against over-reach: it binds only when the
		// preceding await is INSIDE the try.
		const code = `<script lang="ts">
	import { api } from '#lib/api/client.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	let data = $state<unknown>(null);
	async function go() {
		const isSameIdentity = authStore.identityFence();
		const r = await api.items.get('ws', 'slug');
		if (!isSameIdentity()) return;
		try {
			data = r;
		} finally {
			data = String(r);
		}
	}
</script>`;
		expect(rows(code)).toEqual([]);
	});
});

/** Exported for the guard's own tests. */
export { analyseFile, analyseSource, continuationKeys, POPULATION, KNOWN_UNFENCED, KNOWN_OUTSIDE_FENCE, KNOWN_CONTINUATIONS };
