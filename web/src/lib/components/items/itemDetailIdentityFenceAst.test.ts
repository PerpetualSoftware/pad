/**
 * BUG-3084, ItemDetail — the identity GATE and the analysis AID. See
 * `src/test/identityFenceAst.ts` for what each claims and what each cannot
 * see. `itemDetailIdentityFence.test.ts` beside this keeps the site pins;
 * `itemDetailIdentityLoad.svelte.test.ts` owns the semantics on a mount.
 *
 * The machinery of both lives in `src/test/identityFenceGate.ts` (TASK-3097,
 * shared with the route surfaces); this file holds ItemDetail's TABLE.
 *
 * The GATE (`refusals`):
 *   - every unit the AST yields matches exactly one row below, and every row
 *     exactly one unit;
 *   - every row, every helper in HELPERS, and every IDENTIFIER_CALLBACKS row
 *     carries `reviewed`: the hash of the code it was last reviewed on
 *     (`coverage`). A mismatch refuses, naming the row and the new hash.
 *     `POPULATION_VOCABULARY` hashes the aid module's spelling lists by
 *     value, since nothing in the component covers them.
 * To accept an edit: read the row and `analysisReport` for the edited code,
 * then paste the printed hash.
 *
 * The AID (`analysisReport`): the flow analysis, which reads each row's
 * reasons.
 *   - `may` lists the commits a unit may make while no fence holds. A key is
 *     an assignment target's root name, or a call's callee text.
 *   - A row with `may` also pins the unit's exact `code`.
 *   - A row with `may` or `startSafe` pins its enclosing context (`in`).
 *
 * The earliest mutant fixtures and the later defect fixtures still run: the gate
 * refuses each of them, and the aid still reports each of them.
 */
import { describe, it, expect } from 'vitest';
import { readFileSync } from 'node:fs';
import { parseComponent, declarations, enumerateUnits, analyseUnit, DEFERRING_FUNCTIONS } from '../../../test/identityFenceAst';
import {
	refusals as gateRefusals,
	analysisReport as gateAnalysisReport,
	clearsBeforeFirstAwait,
	assignedTo,
	topLevelOf,
	type GateOptions,
	type GateTable,
	type Row,
	type SignedRow,
} from '../../../test/identityFenceGate';
import round4 from './itemDetailIdentityFence.round4.json';
import round6 from './itemDetailIdentityFence.round6.json';
import round7 from './itemDetailIdentityFence.round7.json';
import round8 from './itemDetailIdentityFence.round8.json';
import round9 from './itemDetailIdentityFence.round9.json';
import round10 from './itemDetailIdentityFence.round10.json';

interface GuardMutant {
	id: string;
	finding: string;
	what: string;
	old: string;
	new: string;
}
const ROUND4_MUTANTS: GuardMutant[] = round4.mutants;

const SOURCE = readFileSync(new URL('./ItemDetail.svelte', import.meta.url), 'utf8');


/**
 * Why a save-indicator settle may run after an unfenced await (BUG-3044): it
 * MUST run on every path, the item-switch and superseded returns included, or
 * the outstanding count pins 'saving' and every SSE gate with it. What keeps a
 * stale settle from moving the NEXT item's indicator is the
 * tracker's epoch, which `saves.reset()` bumps at load. This analysis cannot
 * see that and is deliberately not taught to trust it; the claim is pinned by
 * saveTracker.svelte.test.ts 'a settle from before a reset (item switch) is
 * ignored', which a reset that does not bump the epoch fails.
 */
// BUG-3540 (raw base): rows below re-reviewed after the raw saves gained expected_seq and the
// stale-base resolution. Changed units: the raw keepalive/foreground continuations, flushRawIfPending
// (fenced stale branch), loadData and the Rich toggle (a synchronous rawBase.reset), the Markdown toggle
// (rawBase.seed after its existing fence), and the new
// decideRawStale/resolveRawStale. Every other updated row re-hashed only because a name it reaches
// (rawContentSaver's save, rawBase) changed; no await or fence moved in it.
const SETTLE_WHY =
	"save-indicator settle: runs on every path by design; a stale token is a no-op by the tracker's epoch (saveTracker.svelte.test.ts 'a settle from before a reset (item switch) is ignored')";

/** The same, appended to the reason of a row whose own `finally` settles. */
const SETTLE_NOTE = `; its finally settles the save indicator (${SETTLE_WHY})`;

/** The collab flush's `save` callback, exactly (`codeOf`): the settle allowance covers this code and nothing else. */
const COLLAB_SAVE_CODE =
	"async ({ ws, itemId, toSave, keepalive }) => { const genAtFlush = loadGeneration; const isForegroundCurrent = (): boolean => !keepalive && !!item && item.id === itemId && genAtFlush === loadGeneration; let saveTok: SaveToken | null = null; if (isForegroundCurrent()) { saveTok = saves.begin(); localLastSaveTime = Date.now(); // Singleton editorStore is owned by the ACTIVE side only: a FROZEN // (peeking) instance stamps its own shadow above but must not touch the // singleton (PLAN-2179 DR-2 / TASK-2181). `saveStatus` is per-instance. if (!peeking) editorStore.setLastSaveTime(Date.now()); } try { // Pass the provider's per-tab op-log cursor (TASK-1319) so the // server can advance the GC watermark when this tab is caught // up to MAX(op-log.id). When the cursor is below MAX (peer ops // not yet applied here) the server leaves the watermark // untouched \u2014 the GC sweeper must not delete rows this markdown // doesn't reflect. The cursor reflects the provider tracking // THIS item; if a navigation has already swapped to another // item the foreground flush path bails earlier on dedupe and // this code doesn't run. const opLogCursor = collabProvider && collabProvider.itemID === itemId ? collabProvider.lastOpLogID : undefined; await api.items.flushCollabContent(ws, itemId, toSave, { keepalive, opLogCursor, // BUG-3080: two teardown flushes are both dispatched before // either answers, so only the server can order them \u2014 by // this stamp. Deliberately NO expected_seq here: both would // carry the same one, and the older landing first would get // the NEWER refused. clientWrite: nextClientWrite(), }); // Post-await force_refresh check: a force_refresh frame can // arrive WHILE the PATCH is in flight (server already accepted, // items.content already overwritten \u2014 the server-side gate // covers the happens-before case where MIN had advanced past // our cursor by the time the request landed). Refuse to record // this flush as authoritative locally \u2014 returning 'skipped' // stops the flusher seeding lastFlushedContent from a // known-stale base and skips the saveStatus update. if (forceRefreshInFlight) return 'skipped'; if (isForegroundCurrent()) { localLastSaveTime = Date.now(); localDirty = false; // Singleton editorStore: active side only (PLAN-2179 / TASK-2181) \u2014 // a frozen preview's remote-op flush updates only its shadow above. if (!peeking) { editorStore.setLastSaveTime(Date.now()); editorStore.setDirty(false); } if (saveTok) showSaved(saveTok); } return 'flushed'; } catch (e) { // Superseded (BUG-3080): a newer flush of this tab already // landed. Not an error, and not recorded as the last flushed // content either \u2014 this body is not what the server holds. // Classified inline rather than by a call: this catch runs after an // await with no fence of its own, and the answer is needed on // every arm, foreground or not. if (e instanceof PadApiError && e.code === 'superseded_write') return 'skipped'; if (isForegroundCurrent()) { toastStore.show('Failed to save content', 'error'); } return 'failed'; } finally { // The force_refresh and superseded returns included (BUG-3044). if (saveTok) saves.settle(saveTok); } }";

/** Top-level `async function` declarations, by name. */
// TASK-4902: every reviewed hash re-pinned in that change moved through the
// coverage closure: the workspaceStore import line became the workspaceScope
// import, the new component-level `const scope = workspaceScope()`, and, for
// each unit reaching `canEdit`, its declaration (scope.canEditItem in place of
// workspaceStore.canEditItem). reconcileCollectionSegment's own body changed
// too: its fire-and-forget collectionStore.loadCollections(ws) is now
// scope.reloadCollections(ws), at the same synchronous point under the same
// identityHeld check; no await or fence moved. Measured by diffing each unit's
// coverage segments against the previous head.
// BUG-3863: every reviewed hash re-pinned in that change other than
// applyRefusedDraftChanges and restoreRefusedDraft (notes on their rows)
// moved only through the coverage closure: the refusedRawDraft import line
// (offerKeptDraft, resolveKeptDraft and the RefusedRawDraftSlot type in,
// refusedRawDraftOffer out) and, through that type, the new component-level
// `let refusedDraftSlot` declaration. Measured by diffing each unit's coverage
// segments against the previous head; nothing those units run changed.
// BUG-4994: every reviewed hash re-pinned in that change moved through the
// coverage closure of (a) rawContentSaver's keepalive branch reading
// keepaliveBase before a synchronous keepOneShotDraft(...) in place of
// keepRefusedRawDraft(...) — no await or fence moved — and (b) the
// refusedRawDraft import (keepOneShotDraft for keepRefusedRawDraft) and
// draftPatch import (restoreMayReplaceElsewhere added). No other unit body changed.
// BUG-4995: re-reviewed rawContentSaver's save and flushRawIfPending.
// noteRawSend synchronously flags the base and notifies existing keeper listeners;
// keepalive notifies before its one-shot draft. No await or identity fence moved.
// Other changed hashes follow these bodies and the rawBase import in coverage.
// TASK-3855: applyRefusedDraftChanges and restoreRefusedDraft re-reviewed (notes
// on their rows): a stale rich draft reads the live document synchronously and
// reconciles against it, and the answer is checked against that read. No other
// row re-hashed. applyRefusedDraftChanges was re-pinned once more for a
// comment-only rewording of what the answer check catches (no code change).
// BUG-4996: adoptServerItem additionally reads rawMode, rawSeedMarkdown and
// pending to adopt a clean raw editor's received row; withInflightTags still
// guards snapshot order. No await or identity write was added.
// TASK-3441: every hash re-pinned in that change, here and in the route identity
// gates, moved only through import lines in the coverage closure: `$lib/x` became
// `#lib/x.ts`. No unit body changed.
// BUG-5595: re-reviewed rawContentSaver's save, resolveRawStale and
// flushRawIfPending. Each gained synchronous saveFailed()/saveLanded() calls
// after its existing item and generation fence (the keepalive catch had none, so
// its call carries the same check inline); those write rawSaveFailed
// through onFailedChange and nothing else. flushRawIfPending also gained a catch
// for a refusal's failed re-read, behind the same item and genAtFlush check.
// No await or fence moved. Every other
// hash re-pinned in that change follows these bodies in the coverage closure.
const ASYNC_FUNCTIONS: Record<string, Row> = {
	adoptOrConvergeToLiveCollection: { reviewed: '7b4290419854', why: 'myGen against loadGeneration before adopting' },
	// TASK-4315: re-reviewed. The heal's goto moved into chatSurface.runAfterClose (runs at once with Chat closed, else after Chat closes); the identity checks and the renameOverride claim still precede it.
	// BUG-5059/BUG-5060: re-reviewed. After the existing identity, route and snapshot checks it reads healStrand
	// (a plain let) to pick the slug it hands resolveSyncRenameTarget, clears it beside the renameOverride claim,
	// and its navigation is tracked by renameHeal.track inside the same runAfterClose callback. No await or fence moved.
	reconcileCollectionSegment: { reviewed: '643947606547', why: 'identityHeld after the list fetch; retags and navigates only under it' },
	jumpToSection: { reviewed: '761928f83944', why: 'switches this instance\'s tab and scrolls to an anchor', may: ['document.getElementById', 'document.getElementById(anchorId).scrollIntoView'] },
	ensureGraphComp: { reviewed: '23d7ecc0a775', why: 'lazy-loads a component module into this instance', may: ['ItemGraphComp', 'graphLoadError'] },
	// TASK-3537: re-reviewed; this unit's body is unchanged. It re-hashed because the #lib/types/index.ts import line it names lost getTerminalOptions (the dead terminalStatuses feed).
	handleCopyRef: { reviewed: '128bb8ea8ac4', why: 'switchedAway before the copied flag' },
	// BUG-3473: the index await is skipped when the index is
	// already ready; it adds no await and commits nothing, and every fence
	// after the Promise.all is unchanged.
	// TASK-4600: re-reviewed; the only change is a synchronous `addDateOpen = false` in the item-switch reset, before the first await.
	// TASK-5099: re-reviewed; the only change is a recentItems.recordView after the myGen gate that follows the Promise.all, so a superseded load records nothing. The continuations inside loadData re-hashed with it; their bodies are unchanged.
	// TASK-5298: re-reviewed; the only change is errorIsNotFound (a plain let), cleared with `error` before the first await and set beside it after the catch's myGen check. The continuations inside loadData re-hashed with it; their bodies are unchanged.
	// TASK-5323: re-reviewed; recordView also carries the loaded status, and the item fetch's catch drops the item from recentItems (see its row). The other continuations re-hashed with it; their bodies are unchanged.
	// TASK-5422: re-reviewed; members and roles are requested beside progress and links on a cache miss, and each await of theirs is followed by the myGen check before any state or cache write. The other continuations re-hashed with it; their bodies are unchanged.
	// BUG-5601: re-reviewed; the only change is a synchronous editorTextLoad++ (a plain let the crash keeper reads) before the keepalive flush, ahead of the first await. The continuations inside loadData re-hashed with it; their bodies are unchanged.
	loadData: { reviewed: '9ef0fa2f0ca1', why: 'IS the load: myGen against loadGeneration after every await; the BUG-3198 re-read of a changed item runs after the install, keyed on the installed item id, and fences itself on itemGen' },
	startEditTitle: { reviewed: 'fbea4f41e0eb', why: 'focuses and sizes the input it opened synchronously', may: ['el', 'titleInputEl.focus', 'titleInputEl.setSelectionRange'] },
	// BUG-2836: saveTitle's own lines are unchanged (the diff
	// touches only a $derived beside titleDraft and the textarea's aria
	// attributes), yet its hash moved; the rule below still holds.
	saveTitle: { reviewed: '2783828d3cb3', why: 'gen against loadGeneration on both arms, and again after the tick that resizes a reopened editor (BUG-3115)' + SETTLE_NOTE, may: ['saves.settle'] },
	// TASK-3537: re-reviewed; this unit's body is unchanged. It re-hashed because the #lib/types/index.ts import line it names lost getTerminalOptions (the dead terminalStatuses feed).
	// TASK-5131: re-reviewed; only the canceled-status toast text changed (spelling).
	updateField: {
		reviewed: '339c1a50ee36',
		why: 'stillCurrent() on every arm, the OCC refetch and the closing-guard confirm; TASK-4538 adds schedule_active to that same fenced branch' + SETTLE_NOTE,
		may: ['saves.settle'],
		callbacks: {
			'submitOrderedOCC({send})': {
				may: ['api.items.update'],
				why: 'submitOrderedOCC calls send first with no await before it, and re-sends only after stillCurrent() with no await between (fieldWriteOrder.test.ts: "does not RE-SEND once the view moves on DURING the refetch")',
			},
			'submitOrderedOCC({refetch})': {
				may: ['api.items.get'],
				why: 'submitOrderedOCC refetches only after stillCurrent() with no await between (fieldWriteOrder.test.ts: "does not retry once the view has moved on"); a read',
			},
			// BUG-3038: re-derives a whole-list body against the refetched row.
			// Both calls are pure functions of their arguments, and the only
			// write is to `patch`, a local of this updateField call.
			'submitOrderedOCC({onRefetched})': {
				may: ['parseFields', 'rederiveListWrite'],
				why: 'pure: parseFields(latest) and rederiveListWrite(base, sent, fresh) read their arguments and return a value; the callback writes only this call\'s locals (lastServerItem, patch)',
			},
		},
	},
	// TASK-3537: re-reviewed; this unit's body is unchanged. It re-hashed because the #lib/types/index.ts import line it names lost getTerminalOptions (the dead terminalStatuses feed).
	flushTagSaver: {
		reviewed: 'c279f72dd89e',
		why: 'identityHeld(saver.epoch) before every commit and send (each batch goes through sendTagBatch, which fences its own conflict path); the unfenced writes are to this burst\'s own identity-stamped record, and the finally deletes that record only if the registry still holds it (the get)' + SETTLE_NOTE,
		may: ['saves.settle', 'saver', 'tagSavers.get', 'tagSavers.delete'],
	},
	// BUG-3143: one tag batch, re-derived and retried on a conflict. Writes
	// only this burst's own record (confirmed, token, base), like flushTagSaver.
	// The write to base follows the PATCH's await and touches no shown state.
	// TASK-3537: re-reviewed; this unit's body is unchanged. It re-hashed because the #lib/types/index.ts import line it names lost getTerminalOptions (the dead terminalStatuses feed).
	sendTagBatch: {
		reviewed: '066de6998a50',
		why: 'identityHeld(saver.epoch) before the conflict refetch and after it, so the re-send follows a check with no await between; answers null on a lost identity and the drain\'s own check stops',
		may: ['saver'],
	},
	refreshCollectionIfMoved: { reviewed: 'bbe1439b0436', why: 'gen against loadGeneration after the fetch' },
	// BUG-3192 Unit B: re-reads the server's progress when the children change.
	refreshProgress: { reviewed: '3f2b72c81305', why: 'gen against loadGeneration, plus the slug and workspace, after the fetch' },
	// TASK-3537: re-reviewed; this unit's body is unchanged. It re-hashed because the #lib/types/index.ts import line it names lost getTerminalOptions (the dead terminalStatuses feed).
	loadTagSuggestions: { reviewed: '8197bb58355b', why: 'identityHeld after the fetch; the identity listener re-runs it' },
	stampSourceUrl: { reviewed: '321e20c37ff0', why: 'switchedAway on both arms' },
	// TASK-3537: re-reviewed; this unit's body is unchanged. It re-hashed because the #lib/types/index.ts import line it names lost getTerminalOptions (the dead terminalStatuses feed).
	refreshFromSource: { reviewed: 'a991cfcc5f65', why: 'switchedAway on every arm, the await on the confirm dialog included (TASK-2221); the frozen-editor notice (BUG-2177) is after that check' },
	updateAssignedUser: { reviewed: 'c426c7ae04f3', why: 'gen against loadGeneration on both arms' + SETTLE_NOTE, may: ['saves.settle'] },
	updateAgentRole: { reviewed: '57c4ae7d6f31', why: 'gen against loadGeneration on both arms' + SETTLE_NOTE, may: ['saves.settle'] },
	flushRawIfPending: {
		reviewed: '162f648b6c2a',
		why: 'genAtFlush against loadGeneration after each PATCH; the re-entrancy waiter returns state; the finally clears this drain\'s own in-flight flag' + SETTLE_NOTE,
		may: ['saves.settle', 'rawFlushInFlight'],
		bareAwaits: ['await new Promise((r) => setTimeout(r, 50));'],
	},
	refreshLinksPreservingOnFailure: {
		reviewed: 'd01831d85afe',
		why: 'returns a value; its callers fence. BUG-2992: records the links debt against the item id captured BEFORE the await; retryLinks re-checks item, workspace and itemGen before it commits, so a record for an item no longer on screen settles with no write',
		may: ['linksRetry.succeeded', 'linksRetry.failed'],
	},
	// BUG-2992: the links retry the helper above records. itemGen doubles as
	// the identity fence, because the identity listener's loadData bumps it.
	retryLinks: { reviewed: '42652106b008', why: 'item id, workspace and itemGen after the await; commits only when nothing wrote the links since' },
	// BUG-3036: the re-read an SSE event or sync pass deferred while a save was in
	// flight. The SSE item_updated shape: itemGen and the item id after each await.
	runOwedRefresh: { reviewed: '349327960b4e', why: 'destroyed, itemGen and the item id after each await, as the SSE item_updated re-read it stands in for (destroyed since BUG-3198: the load path calls it too)' },
	flushCollabBeforeRestore: { reviewed: '77c4056cf7d0', why: 'identityHeld before its failure toast' },
	closeCopyDialog: { reviewed: '1c925f081a26', why: 'restores focus after closing synchronously', may: ['paneMenuTrigger.focus'] },
	closePushDialog: { reviewed: 'bda8c7529677', why: 'restores focus after closing synchronously', may: ['paneMenuTrigger.focus'] },
	flushContentBeforeCopy: { reviewed: 'ae09c4fc331a', why: 'returns a boolean to the dialog' },
	// BUG-3230 U1: the toast moved into copyResultToast, a pure function of the result; still before the await.
	handleCopied: { reviewed: '27ecc8d3b039', why: 'switchedAway before adopting the refreshed item' },
	handleDelete: { reviewed: 'a1bc422c85db', why: 'switchedAway on both arms' },
	handleRestore: { reviewed: 'd073fa25a0cc', why: 'switchedAway on every arm' },
	handleDeleteLink: { reviewed: '4eb076a1e84c', why: 'switchedAway after each await' },
	// TASK-3537: re-reviewed; this unit's body is unchanged. It re-hashed because the #lib/types/index.ts import line it names lost getTerminalOptions (the dead terminalStatuses feed).
	handleCreateLink: { reviewed: '29bbefb36976', why: 'switchedAway after each await; the append is skipped when a refresh already holds the link (TASK-3539)' },
	// TASK-3537: re-reviewed; this unit's body is unchanged. It re-hashed because the #lib/types/index.ts import line it names lost getTerminalOptions (the dead terminalStatuses feed).
	// TASK-5131: re-reviewed; only the canceled-move toast text changed (spelling).
	// BUG-5520: re-reviewed. The preflight before the move is followed by identityHeld on both arms; its two toasts name the item, so they show over another one on purpose.
	handleMove: { reviewed: '9603436129dd', why: 'identityHeld after the preflight, whose toasts name the item; stillOnSource() on every other arm, including inside navIfStillCurrent, and before either handoff (BUG-3200, BUG-5520) writes the dialog state' },
	// BUG-3230 U0: the pending-edits question for the pane's raw and fallback
	// saves, and the recovery offer for markdown an unload save could not store.
	// TASK-3537: re-reviewed; this unit's body is unchanged. It re-hashed because the #lib/types/index.ts import line it names lost getTerminalOptions (the dead terminalStatuses feed).
	// BUG-3540: a raw save refused for a stale base. decideRawStale reads the
	// item, then answers 'gone' unless the item id and gen still match, before
	// moving the base or asking; after the dialog it checks again before the
	// reload writes. resolveRawStale resends only on a decided rebase/overwrite
	// (decideRawStale fenced it); its finally clears this pane's own flag.
	// BUG-3582: re-reviewed. Before the openTabForms await it now converts its
	// own texts with toEditorMarkdown (synchronous, pure, against this read's
	// workspace and index); nothing after the await reads live state anew, and
	// the fences after it are unchanged.
	decideRawStale: {
		reviewed: '8da85dc0217e',
		why: 'item id and gen against loadGeneration after the read, after the open-tab canonical forms are computed, and after the dialog, before the base moves or the reload writes',
	},
	resolveRawStale: {
		reviewed: '93f54cde9697',
		why: 'resends only on an outcome decideRawStale fenced; the catch checks item id and gen before its toast; the finally clears this pane\'s own one-question-at-a-time flag',
		may: ['rawStalePromptOpen'],
	},
	askToOverwritePendingEdits: {
		reviewed: 'd62a7038d1da',
		why: 'item id and gen against loadGeneration after the dialog, before answering; the finally clears this pane\'s own one-question-at-a-time flag',
		may: ['rawPendingPromptOpen'],
	},
	copyRefusedDraft: { reviewed: 'c2fe9ddfc3dc', why: 'the copied text was captured before the await; the toast after it describes that copy, whichever item is shown', may: ['toastStore.show'] },
	// BUG-3540: the restore sends the shown row's seq; a conflict refetches
	// (fenced) and keeps the draft.
	restoreRefusedDraft: {
		reviewed: '128707820b90',
		why: 'item id, gen against loadGeneration, and the captured identity (TASK-3607) after every await; the finally clears this pane\'s own busy flag; a draft the item moved on from is handed to applyRefusedDraftChanges, awaited last, with nothing committed after it (TASK-3607). BUG-3850: before that hand-off, a synchronous return while restoreBlocked (a $derived read, no await, no write). BUG-3850: its body is unchanged; restoreBlocked gained a synchronous !refusedDraft.baseStale read, still no await and no write. TASK-3856: it first re-reads the stored draft, a synchronous localStorage read, and when that copy has the same markdown and is now baseStale it assigns refusedDraft and returns; no await precedes that write, and nothing after it changed. TASK-3856: that condition also requires draftAppliesAsPatch(shown, item.seq), a pure synchronous read, so a whole-body restore goes ahead; still no await before the write. BUG-3863: the TASK-3856 guard re-reads the slot the shown draft is stored in (refusedDraftSlot, a plain component-level let, read synchronously before any await), and the success clear calls resolveKeptDraft (both slots, onlyIf-guarded, synchronous) at the same place behind the same fence; no new await. BUG-3854: draftAppliesAsPatch moved from a local helper to the draftPatch import, no await or fence moved. BUG-4994: body unchanged, re-hashed via refusedRawDraft/draftPatch imports. TASK-3855: the TASK-3856 guard, after its synchronous refusedDraft = stored, goes ahead with the stored copy (a local `let d`) instead of returning when that copy reconciles against the live document (restoreReadsLive, rawMode, restoreWaitsForEditor and the activeCollabContext checks, all synchronous reads); no await precedes the write, and the hand-off to applyRefusedDraftChanges is unchanged. BUG-5524: the first guard also returns when !canEdit, and restoreBlocked reads canEdit; both synchronous reads, no await and no write.',
		may: ['refusedDraftBusy'],
	},
	// TASK-3607: a crash draft's own changes go as a patch; the conflict and
	// result states are keyed to the item they were computed for.
	applyRefusedDraftChanges: {
		reviewed: '3715be1be66c',
		why: 'commits before the first await are synchronous (BUG-3850: the edits come from restoreEdits(d), a pure synchronous call before the first await, null for a stale base so it takes the existing conflict branch); after the patch and after the refetch, stale() (item id, gen against loadGeneration, captured identity) before any commit or toast, both catches included (a failed refetch after a landed patch says so); the pending-flush branch only drops the raw seed, after the fenced patch await; the finally clears this pane\'s own busy flag. BUG-3863: the two clears of the shown draft (nothing to restore, and after the patch landed) now call resolveKeptDraft, which removes that same text from the held slot and then the pending one, each onlyIf-guarded; synchronous localStorage writes at the same places, behind the same fences; no new await and no new write to component state. BUG-3854: body unchanged, re-hashed by the draftPatch import line gaining draftAppliesAsPatch, no await or fence moved. BUG-4994: body unchanged, re-hashed via refusedRawDraft/draftPatch imports. TASK-3855: before the first await it reads activeCollabContext and, for a stale rich draft with a synced editor on this item, the live document (collabFlusher.snapshot, synchronous) and passes it to restoreEdits; a live body that already holds the draft resolves it (resolveKeptDraft, refusedDraft = null, a toast) before any await, like the existing nothing-to-restore branch. After the patch await, behind the same stale() fence, restoreOutcome (pure) decides between the existing clear-and-success commits and keeping the draft with restoredDraftResult and an info toast; the catch adds idempotency_key_reused to the conflict branch behind its existing stale() fence. No new await.',
		may: ['refusedDraftBusy'],
	},
};


/** Async functions that are not top-level declarations, in the script. */
const NESTED: SignedRow[] = [
	// BUG-4377: re-reviewed. The rename heal reads back the bridge it installed (synchronously, before any
	// await); a heal skipped by callbackGen releases it unless this event's fetch already adopted the renamed
	// snapshot (a local flag, set after the existing callbackGen fence). No await or fence moved.
	// BUG-5059/BUG-5060: re-reviewed. The claim also clears healStrand (synchronously, before any await); the
	// navigation is tracked by renameHeal.track inside the same callback; a skipped heal that keeps the bridge
	// records healStrand, by the same bridge identity. No await or fence moved.
	// BUG-5374: re-reviewed. After the collection branch, events other than item_updated, item_archived and
	// item_restored return synchronously, before the load record and the itemGen bump. No await or fence moved.
	{
		body: /event\.type === 'collection_updated'/,
		why: 'SSE: callbackGen after the collection fetch, itemGen on item branches; a change or a migration arriving before this load installs its item is only RECORDED (BUG-3198), synchronously, before any await',
		reviewed: '0db6d9b832e8',
		callbacks: {
			'chatSurface.runAfterClose(…)': {
				may: ['renameOverride', 'healStrand'],
				why: 'the rename heal skipped because its load is gone (callbackGen) releases the bridge it installed, by identity (renameOverride === bridge) so it never clears a newer one, and only when this event did not adopt the renamed snapshot; when it did, it keeps the bridge and records the strand (healStrand) for the next sync pass (BUG-5060); its own claim, not a commit for the new load',
			},
		},
	},
	// BUG-4377: body unchanged; re-hashed because the enclosing onMount it covers holds the SSE unit above, which changed.
	// BUG-5059/BUG-5060: body unchanged; re-hashed for the same reason (the SSE unit above changed).
	// BUG-5374: body unchanged; re-hashed for the same reason.
	{ body: /result\.type === 'caught_up'/, why: 'sync: callbackGen after the reconciliation, itemGen on item branches; a result arriving before this load installs its item is only RECORDED (BUG-3198), synchronously, before any await', reviewed: 'c96ad7a16641' },
	{
		body: /flushCollabContent\(/,
		in: '(top level)',
		code: COLLAB_SAVE_CODE,
		why: 'collab save: isForegroundCurrent (genAtFlush) before UI feedback' + SETTLE_NOTE,
		reviewed: 'a3b1f252cc4b',
		may: ['saves.settle'],
	},
	// TASK-3548: the raw save's answer to a refusal re-reads the row before arming the resend.
	{ body: /sendBase && isContentNotAppliedUnconfirmed\(e\)/, why: 'raw refusal answer (TASK-3548): genAtSave against loadGeneration before the re-read and again after it, before the base moves and the resend is armed', reviewed: '41573a3cf00b' },
	// BUG-3230 U0: the legacy content save's refusal handler.
	{ body: /askToOverwritePendingEdits\(reqItem\.id, gen, pendingEditsReason\(e\)\)/, why: 'fallback refusal: switchedAway before the question, and again after it before the resend', reviewed: 'a953a5f00669' },
];

/** Async functions in the markup. */
const MARKUP: SignedRow[] = [
	{ body: /startGen/, why: 'Rich toggle: startGen against loadGeneration after each await', reviewed: '9f64badc47b9' },
	// BUG-3050 U1 (door A4): the raw-seed refusal adds no await;
	// its post-loop editor read and the rawSeedDecision check run after the
	// existing genAtToggle fence and write only locals and a toast.
	// BUG-5418: the seed is now collabFlusher.snapshot, a synchronous read after
	// the same fence; a null snapshot returns before any write.
	{ body: /genAtToggle/, why: 'Markdown toggle: genAtToggle against loadGeneration after each await', reviewed: 'c7dcf13a2c49' },
];


/** Callbacks passed to deferring calls, in the script. */
const CONTINUATIONS: SignedRow[] = [
	{
		// SvelteKit 3 replaced goto's noScroll with reset: false (TASK-3423).
		call: /\$\{itemRef\}\$\{chatSurface\.searchForHeal\(currentSearch\(\)\)\}`, \{ replaceState: true, reset: false, \}\)\s*\)\.then\($/,
		body: /renameOverride = null/,
		in: 'chatSurface.runAfterClose(…)',
		code: '(ok) => { if (!ok && renameOverride === bridge) { renameOverride = null; healStrand = { collectionId: snap.id, from: routeColl }; } return ok; }',
		why: 'rename heal outcome: when the navigation did not commit (failed, or a guard cancelled it), clears only the bridge object this heal installed and records the strand (healStrand) for the next sync pass (BUG-5060); reports the outcome to the surface',
		// BUG-5060: re-reviewed. The call is now the argument of renameHeal.track (BUG-5059); the body adds the
		// healStrand record beside the bridge release, under the same bridge-identity check.
		reviewed: '29d68621f752',
		may: ['renameOverride', 'healStrand'],
	},
	{
		// BUG-5060: the SSE rename heal's outcome.
		// BUG-5374: body unchanged; re-hashed because the enclosing SSE unit changed.
		call: /\$\{itemSlug\}\$\{chatSurface\.searchForHeal\(currentSearch\(\)\)\}`, \{ replaceState: true, reset: false, \}\)\s*\)\.then\($/,
		body: /healStrand = /,
		in: 'chatSurface.runAfterClose(…)',
		code: '(ok) => { if (!ok && renameOverride === bridge) healStrand = { collectionId: bridge.collectionId, from: bridge.from }; return ok; }',
		why: 'SSE rename heal outcome: when the navigation did not commit, keeps the bridge (the renamed snapshot may be installed) and records the strand (healStrand) for the next sync pass, only while this heal\'s bridge is still the installed one; reports the outcome to the surface',
		reviewed: 'f50dd951f0a7',
		may: ['healStrand'],
	},
	// TASK-3537: re-reviewed; this continuation's body is unchanged. It re-hashed because the #lib/types/index.ts import line it names lost getTerminalOptions (the dead terminalStatuses feed).
	{ call: /^setTimeout\($/, body: /copied = false/, why: 'copy-flag reset: switchedAway', reviewed: 'e951b9dabc48' },
	// TASK-5298: the connection-recovery listener's answer to the follow-up series.
	{ call: /^loadData\(\)\.then\($/, body: /route !== routeKey/, why: 'recovery load outcome: reads the route and the error to say whether to ask again; commits nothing', reviewed: '1dfd323a615f' },
	// BUG-5576: the retry at an address the item was renamed away from. loadData and its other continuations re-hashed with it; their bodies are unchanged.
	{ call: /api\.items\.get\(wsSlug, untrack\(\(\) => requestRef\)\)\.catch\($/, body: /itemAtRetiredAddress/, why: 'loadData item fetch, retired address: on not_found, and only while identityHeld for the identity that asked, reads the item this tab knew at the address, by the workspace and address captured before the await; commits nothing', reviewed: 'd84764e45b47' },
	{ call: /api\.items\.get\(wsSlug, untrack\(\(\) => requestRef\)\)\.catch\([\s\S]*\)\.catch\($/, body: /itemFetchNotFound/, why: 'loadData item fetch: sets a flag local to that load and re-throws; on not_found, and only while identityHeld for the identity that asked, drops the item it asked for from recentItems, by the workspace and ref captured before the await', reviewed: 'f2bc8497cedc' },
	// TASK-4600: the loadData continuation rows below re-hashed only because loadData gained a synchronous addDateOpen reset.
	// BUG-3473: the background index catch-up on an already-populated index.
	{ call: /indexBoot\.catch\($/, body: /^/, why: 'background index catch-up: swallows its failure and commits nothing', reviewed: 'd6da2f9b4336' },
	// TASK-2228: loadData issues progress and links together and settles each
	// into a plain result object; loadData's own myGen checks after each await
	// fence the use of those results.
	{ call: /api\.items\.progress\(wsSlug, itemData\.id\)\.then\(\s*$/, body: /ok: true/, why: 'loadData progress read, value arm: builds a result object and commits nothing', reviewed: '30800c1e439f' },
	{ call: /api\.items\.progress\(wsSlug, itemData\.id\)\.then\([\s\S]*ok: true[\s\S]*,\s*$/, body: /ok: false/, why: 'loadData progress read, failure arm: builds a result object and commits nothing', reviewed: 'a88f8b44016a' },
	{ call: /api\.links\.list\(wsSlug, itemData\.id\)\.then\(\s*$/, body: /ok: true/, why: 'loadData links read, value arm: builds a result object and commits nothing', reviewed: '30800c1e439f' },
	{ call: /api\.links\.list\(wsSlug, itemData\.id\)\.then\([\s\S]*ok: true[\s\S]*,\s*$/, body: /ok: false/, why: 'loadData links read, failure arm: builds a result object and commits nothing', reviewed: 'a88f8b44016a' },
	// TASK-5422: members and roles settle the same way.
	{ call: /api\.members\.list\(listsWs\)\.then\(\s*$/, body: /ok: true/, why: 'loadData members read, value arm: builds a result object and commits nothing', reviewed: '30800c1e439f' },
	{ call: /api\.members\.list\(listsWs\)\.then\([\s\S]*ok: true[\s\S]*,\s*$/, body: /ok: false/, why: 'loadData members read, failure arm: builds a result object and commits nothing', reviewed: 'a88f8b44016a' },
	{ call: /api\.agentRoles\.list\(listsWs\)\.then\(\s*$/, body: /ok: true/, why: 'loadData roles read, value arm: builds a result object and commits nothing', reviewed: '30800c1e439f' },
	{ call: /api\.agentRoles\.list\(listsWs\)\.then\([\s\S]*ok: true[\s\S]*,\s*$/, body: /ok: false/, why: 'loadData roles read, failure arm: builds a result object and commits nothing', reviewed: 'a88f8b44016a' },
	{
		call: /^setTimeout\($/,
		body: /staleConnecting = true/,
		in: '$effect(…)',
		code: "() => { if (collabProvider?.state === 'connecting' && !hasEverSynced) { staleConnecting = true; } }",
		why: 'connection state of this instance\'s own provider', reviewed: 'ee8cf907c31e',
		may: ['staleConnecting'],
	},
	{ call: /\.get\(refreshCtx\.wsSlug, refreshCtx\.itemId\) \.then\($/, body: /./, why: 'force-refresh fetch: refreshGen against loadGeneration. TASK-2199: the enclosing onForceRefresh first captures the edits it discards (offlineRecovery), synchronously, before any await. BUG-3526: the capture reads provider.editsMayBeMissing instead of provider.unsentLocalEdits, still synchronous and before the fetch; the continuation and its fences are unchanged. BUG-3582: only the enclosing collab effect moved (onApplierRequest converts wiki-links before its setContent, synchronously, no await, no new write); this continuation is unchanged. PLAN-3578 step 2: only the enclosing collab effect moved again (onApplierPatch added to the provider options: a synchronous plan, the bracket callback and one dispatch; no await, no generation or identity write); this continuation is unchanged. PLAN-3578 retro fix: only the enclosing collab effect\'s onApplierPatch changed, building its one dispatch through patchTransaction (hunks) instead of one replaceWith; synchronous, no await, no generation or identity write; this continuation is unchanged. BUG-3697: the enclosing onForceRefresh now sets recoveryFrozen before the capture; this continuation writes nothing new. BUG-3850: the enclosing collab effect gained onConfirmed (synchronous, refreshes the crash draft\'s confirmed base; no await, no generation or identity write); this continuation is unchanged. BUG-3850: only the pulled confirmedBase import line changed (registerRefreshBeforeLocalChange, restoreWaitsForEditor, RESTORE_WAITS_FOR_EDITOR), and the draftPatch import line (restoreEdits for draftEdits); nothing this continuation runs changed. BUG-3850: the enclosing collab effect gained onLocalSend (synchronous; it calls the crash keeper\'s listeners, which may rewrite one localStorage draft; no await, no generation or identity write); this continuation is unchanged. BUG-5006: the enclosing effect initializes per-item snapshot debt and registers a synchronous remote-change callback; this continuation and its identity fences are unchanged.', reviewed: '0076b9cf6f59' },
	{ call: /forceRefreshNonce \+= 1; \}\) \.catch\($/, body: /./, why: 'force-refresh failure: refreshGen against loadGeneration. TASK-2199 (the synchronous capture above it) and BUG-3526 (only the input of that capture). BUG-3582: only the enclosing collab effect moved (the synchronous wiki-link conversion in the applier); this continuation is unchanged. PLAN-3578 step 2: the enclosing collab effect gained onApplierPatch (synchronous, no await, no generation write); this continuation is unchanged. PLAN-3578 retro fix: only the enclosing collab effect\'s onApplierPatch changed, building its one dispatch through patchTransaction (hunks) instead of one replaceWith; synchronous, no await, no generation or identity write; this continuation is unchanged. BUG-3697: only its comment changed (recoveryFrozen stays true on this arm, so the editor stays read-only); it writes nothing new. BUG-3850: the enclosing collab effect gained onConfirmed (synchronous, refreshes the crash draft\'s confirmed base; no await, no generation or identity write); this continuation is unchanged. BUG-3850: only the pulled confirmedBase import line changed (registerRefreshBeforeLocalChange, restoreWaitsForEditor, RESTORE_WAITS_FOR_EDITOR), and the draftPatch import line (restoreEdits for draftEdits); nothing this continuation runs changed. BUG-3850: the enclosing collab effect gained onLocalSend (synchronous; it calls the crash keeper\'s listeners, which may rewrite one localStorage draft; no await, no generation or identity write); this continuation is unchanged. BUG-5006: the enclosing effect initializes per-item snapshot debt and registers a synchronous remote-change callback; this continuation and its identity fences are unchanged.', reviewed: '0cc9e9d04336' },
	{
		call: /^setTimeout\($/,
		body: /teardownFlushed/,
		in: 'onBeforeUnload',
		code: '() => { teardownFlushed = false; }',
		why: 're-arms the BUG-3005 teardown latch, itself identity-checked. TASK-2199: the prompt decision now also counts unsent collab edits and an uncopied offline version; nothing else moved. BUG-3556: the prompt reads the provider getter editsAtRiskOnClose instead of unsentLocalEdits (a read, no await, no write); nothing else moved. BUG-3571: one early return when a confirmed sign-out discard is under way (signOutDiscarding(), a module read; no await, no write); nothing else moved', reviewed: '3d061b469941',
		may: ['teardownFlushed'],
	},
	{ call: /^queueMicrotask\($/, body: /./, why: 'collab lazy seed: refuses a retired or re-identified context first. BUG-3582: seedMd above it is now computed by toEditorMarkdown, the same value as the inline conversion it replaced; the microtask is unchanged. BUG-4447: it also resets seedFlat and legacyFlat on the context it just checked, synchronously, with no await. BUG-5006: seeding is wrapped in a synchronous try/finally guard and marks seededHere only on the active context; the identity check still precedes every write. TASK-5423: the enclosing effect hands noteReplayed a getter for the editor markdown instead of the text; the microtask is unchanged.', reviewed: '67a4f56bdbd2' },
	{ call: /^tick\(\)\.then\($/, body: /./, why: 'schedules a focus frame; commits nothing itself', reviewed: '514d605daa87' },
	// TASK-5031: the ?comment= jump's outcome. The toast is behind identityHeld on the identity captured before the call, and the item it was asked for.
	{ call: /\.revealComment\(id\)\.then\($/, body: /Couldn't find that comment/, why: 'comment-jump outcome: returns unless identityHeld(identity) holds and the item is still the one the jump was for; commits nothing else', reviewed: 'ad1912b5b595' },
	{
		call: /^requestAnimationFrame\($/,
		body: /./,
		in: 'tick().then(…)',
		code: '() => editorInstance?.commands.focus()',
		why: 'focuses the editor after a tab switch', reviewed: '91006853d673',
		may: ['editorInstance.commands.focus'],
	},
	{
		call: /^setTimeout\($/,
		body: /send\(false\)\.catch\(/,
		in: 'handleContentUpdate',
		why: 'content debounce: loadData clears this timer before its first await, so the callback never runs across a load', reviewed: '7d671375f56f',
		startSafe: true,
		pin: (src, unit) => clearsBeforeFirstAwait(src, 'loadData', 'contentDebounceTimer') ?? assignedTo(src, unit, 'contentDebounceTimer'),
	},
	// BUG-3230 U0: the fallback save is refused rather than replacing another
	// tab's unstored edits; the refusal asks, then resends once on overwrite.
	{ call: /^send\(false\)\.catch\($/, body: /./, why: 'content save refusal: switchedAway before the question, and again after it before the resend', reviewed: 'a953a5f00669' },
	{ call: /return send\(true\); \}\)\.then\($/, body: /^\(sent\) =>/, why: 'content save: switchedAway', reviewed: '0433c34b5b10' },
	{ call: /showSaved\(saveTok\); \}\)\.catch\($/, body: /./, why: 'content save failure: switchedAway', reviewed: '24c330b936f1' },
	{
		call: /\.finally\($/,
		body: /^\(\) => saves\.settle\(saveTok\)$/,
		in: 'setTimeout(…)',
		code: '() => saves.settle(saveTok)',
		why: SETTLE_WHY,
		reviewed: '85fad0da388b',
		may: ['saves.settle'],
	},
	// BUG-3230 U0: the unload save keeps its text in this browser before it goes
	// out; its answer removes that text (storage keyed by the user and item
	// captured before the request, not component state) whichever item is
	// shown, and a refusal is reported even after an item switch, because the
	// switch is when it happens.
	{
		call: /\{ keepalive: true \}, \) \.then\($/,
		body: /./,
		in: '{save}',
		code: "() => { clearRefusedRawDraft(draftUser, reqItemId, markdown); if (item && item.id === reqItemId && genAtSave === loadGeneration && rawContentSaver.pending === markdown) { rawContentSaver.clearPending(); editorStore.setDirty(false); localDirty = false; } }",
		why: 'raw keepalive save: removes the kept text by the captured user and item, then genAtSave against loadGeneration',
		reviewed: '4c4950b9b48f',
		may: ['clearRefusedRawDraft'],
	},
	{
		call: /localDirty = false; \} \}\) \.catch\($/,
		body: /^\(e\) =>/,
		in: '{save}',
		code: "(e) => { if ( !isSupersededWriteError(e) && item && item.id === reqItemId && genAtSave === loadGeneration && rawContentSaver.pending === markdown ) { rawContentSaver.saveFailed(); } if (isSupersededWriteError(e)) clearRefusedRawDraft(draftUser, reqItemId, markdown); else if (isUpdateConflictError(e)) { toastStore.show( 'Your markdown edits were not saved: this item changed after you opened the raw editor. They are kept in this browser, and opening the item offers them back.', 'error', ); } else if (isEditsNotStoredRefusal(e)) { toastStore.show( pendingEditsReason(e) === 'set_aside' ? 'Your markdown edits were not saved: this item has edits an editor upgrade set aside. They are kept in this browser, and opening the item offers them back.' : 'Your markdown edits were not saved: another tab has edits to this item that are not stored yet. They are kept in this browser, and opening the item offers them back.', 'error', ); } }",
		// BUG-3540: a stale-base refusal (update_conflict) is reported like the
		// pending one; the kept draft stays for the next open.
		// BUG-5595: first marks the text failed, only behind the item id and genAtSave checks.
		why: 'raw keepalive failure: a superseded answer removes the kept text by the captured user and item; a refusal (pending edits or a stale base, BUG-3540) is reported whichever item is shown',
		reviewed: 'a3d3ea7fe1f2',
		may: ['isSupersededWriteError', 'clearRefusedRawDraft', 'isUpdateConflictError', 'isEditsNotStoredRefusal', 'pendingEditsReason', 'toastStore.show'],
	},
	// BUG-3540: the save now also carries expected_seq; the base moves only after the fence.
	{ call: /expected_seq: sendBase\.seq \} : \{\}\), \}\)\.then\($/, body: /^\(updated\) =>/, why: 'raw foreground save: genAtSave against loadGeneration, before the base moves (BUG-3540)', reviewed: '048e06e09a84' },
	// BUG-3230 U0: the answer to a refused raw save arms one resend.
	{ call: /askToOverwritePendingEdits\(reqItemId, genAtSave, pendingEditsReason\(e\)\)\.then\($/, body: /./, why: 'raw refusal answer: genAtSave against loadGeneration before arming the resend', reviewed: '41573a3cf00b' },
	{ call: /content: item\.content, content_state: item\.content_state \}\); \} \}\)\.catch\($/, body: /./, why: 'raw foreground failure: genAtSave against loadGeneration', reviewed: '4f96d9f17dc6' },
	{
		call: /\.finally\($/,
		body: /^\(\) => saves\.settle\(saveTok\)$/,
		in: '{save}',
		code: '() => saves.settle(saveTok)',
		why: SETTLE_WHY,
		reviewed: '32a0924c22a8',
		may: ['saves.settle'],
	},
];

/**
 * Component-level synchronous functions a tabled unit reaches by name,
 * transitively, with the hash of the code each was last reviewed on (see
 * `coverage`). An inlined helper runs with its caller's state, so an edit to
 * one is an edit to every unit that reaches it.
 */
const HELPERS: Record<string, string> = {
	// BUG-4995: synchronous raw-base send note and existing keeper listeners; no await.
	noteRawSend: 'ca511400acdc',
	// TASK-2199: read by onForceRefresh; a pure read of the live editor.
	liveEditorMarkdown: 'e4d3812fbb14',
	// TASK-2232: the editor-markdown shadow's only reader. It drains the
	// Editor's coalesced delivery, which runs handleContentUpdate synchronously
	// for the editor still mounted (the teardown paths find it destroyed, so
	// there it is a no-op), then returns the shadow.
	currentEditorMarkdown: '21ef417e9451',
	primeCanonicalSeed: '7d2ada26d728',
	adoptCollection: '351550743f40',
	// BUG-3050 U3: the kept local body keeps ITS content_state.
	// BUG-4996: a clean unseeded raw editor adopts the received row. Still
	// synchronous, with snapshot ordering guarded by withInflightTags.
	// A clean read-only pane adopts the received row too; still synchronous.
	adoptServerItem: 'ef7273d9e9af',
	applyProgress: 'b28014625819',
	autoResizeTitle: '7b1e2fcd0526',
	captureIdentity: 'd21ea16a7fe5',
	handleGone: 'ea3acebd0077',
	handleNavigateAway: '061298f25c2c',
	identityHeld: 'ecd65f8d4415',
	navigateToCollectionRoot: '62785a4642b0',
	refreshPrintMeta: '1261d22beccb',
	// BUG-3540: re-reviewed; body unchanged, re-hashed by a name it reaches (rawContentSaver's save or rawBase); no await or fence moved.
	// BUG-3571: one early return when a confirmed sign-out
	// discard is under way (signOutDiscarding(), a module read); no await.
	runTeardownFlush: '3afe1777e22e',
	// BUG-3124 unit B: the cursor-advance settle. Synchronous; arms the flusher's
	// single timer only for the current, identity-held context.
	showSaved: 'da4e1c8258d7',
	settleCollabIfCurrent: '8420d4aee208',
	// BUG-2367: the move's success toast, naming any not_unique drop.
	// Synchronous; reads only its arguments and writes only the toast store.
	showMovedToast: 'a4a7bb2fb689',
	switchedAway: '3da0200bf5c7',
	// BUG-3036: refuses a snapshot of the shown item whose seq is strictly older.
	// TASK-3537: body unchanged; re-hashed by the #lib/types/index.ts import line (getTerminalOptions removed).
	withInflightTags: 'eb6698e99dcb',
	// BUG-3198: records the ids a delivery named while no item was installed.
	// Synchronous; writes only the plain `changedDuringLoad` record.
	noteChangeDuringLoad: 'a322f3465130',
	// BUG-3198: a fresh, empty record. Pure.
	emptyChangedDuringLoad: 'd94fd85a8f1f',
};

/**
 * Deferring calls whose callback is not a function literal. `count` pins the
 * call text itself; `reviewed` hashes the component-level statements that
 * DECLARE or REBIND the names these calls pass, because such a call site may
 * sit outside every hashed unit (both `.then(ensureGraphComp)` sites do: one
 * in an `$effect`, one in `setGraphParam`), and then nothing else covers a
 * rebinding of what it defers.
 */
const IDENTIFIER_CALLBACKS: GateTable['identifierCallbacks'] = [
	{ text: 'Promise.resolve().then(ensureGraphComp)', count: 2, reviewed: '6cdb881b83f0', why: 'ensureGraphComp is itself a unit in the table above' },
	{ text: 'setTimeout(r, 50)', count: 1, reviewed: 'f7a2eb3b36e7', why: 'resolves flushRawIfPending\'s re-entrancy waiter' },
];

const TABLE: GateTable = {
	asyncFunctions: ASYNC_FUNCTIONS,
	nested: NESTED,
	markup: MARKUP,
	continuations: CONTINUATIONS,
	helpers: HELPERS,
	identifierCallbacks: IDENTIFIER_CALLBACKS,
};

/** THE GATE on ItemDetail's table (see `identityFenceGate.ts`). */
const refusals = (code: string, opts: GateOptions = {}) => gateRefusals(TABLE, code, opts);

/** THE AID on ItemDetail's table; required quiet on the committed component. */
const analysisReport = (code: string, extraNested: SignedRow[] = []) => gateAnalysisReport(TABLE, code, extraNested);


describe('ItemDetail: every async unit is tabled, and none commits past an unfenced await (AST)', () => {
	it('the component as written passes the gate', () => {
		expect(refusals(SOURCE)).toEqual([]);
	});

	it('the aid is quiet on the component as written, so a re-reader starts from an empty report', () => {
		expect(analysisReport(SOURCE)).toEqual([]);
	});

	it('every row carries the hash it was reviewed on, and the helper population is not empty', () => {
		for (const r of [...Object.values(ASYNC_FUNCTIONS), ...NESTED, ...MARKUP, ...CONTINUATIONS]) {
			expect(r.reviewed, `row (${r.why}) has no reviewed hash`).toMatch(/^[0-9a-f]{12}$/);
		}
		// The fences every unit leans on are inlined helpers, so they are hashed.
		for (const h of ['identityHeld', 'switchedAway', 'captureIdentity', 'showSaved']) expect(HELPERS[h], `${h} is not in HELPERS`).toBeDefined();
	});

	it('a row that may commit or starts safe is pinned to its place, and a row that may commit to its code', () => {
		for (const r of [...NESTED, ...MARKUP, ...CONTINUATIONS]) {
			if (r.may || r.startSafe) expect(r.in, `row (${r.why}) has no \`in\``).toBeDefined();
			if (r.may) expect(r.code, `row (${r.why}) has no \`code\``).toBeDefined();
		}
	});

	it('the analysis is not vacuous: it finds units of every kind, and it reads the fences it relies on', () => {
		const src = parseComponent(SOURCE);
		const { units } = enumerateUnits(src);
		expect(units.filter((u) => u.kind === 'async-function' && u.name).length).toBe(Object.keys(ASYNC_FUNCTIONS).length);
		expect(units.filter((u) => u.kind === 'continuation').length).toBe(CONTINUATIONS.length);
		const decls = declarations(src);
		for (const helper of ['switchedAway', 'stillCurrent', 'stillOnSource', 'isForegroundCurrent']) {
			expect(decls.fences.has(helper), `${helper} is no longer read as a fence`).toBe(true);
		}
		for (const capture of ['gen', 'myGen', 'callbackGen', 'genAtFlush', 'identity']) {
			expect(decls.captures.has(capture), `${capture} is no longer read as a capture`).toBe(true);
		}
	});
});

/** The sync handler's list lookup, with its element renamed to `item`. */
const SYNC_FIND_AS_ITEM: [string, string] = [
	'\t\t\t\tconst updated = result.changes.updated.find(i => i.id === reqItemId);\n',
	'\t\t\t\tconst updated = result.changes.updated.find((item) => item.id === reqItemId);\n',
];
/** The sync handler's full-refresh fallback: fetch, fence, adopt. */
const SYNC_REFRESH_FENCE = '\t\t\t\tif (!item || item.id !== reqItemId || myItemGen !== itemGen) return;\n';
const SYNC_REFRESH_FENCE_AND_ADOPT = SYNC_REFRESH_FENCE + '\t\t\t\titem = adoptServerItem(updated);\n';
const SYNC_REFRESH_FENCED = '\t\t\t\tconst updated = await api.items.get(reqWsSlug, reqItemId);\n' + SYNC_REFRESH_FENCE_AND_ADOPT;

/** loadData's unconditional debounce clear, which the debounce row's pin relies on. */
const LOAD_DATA_CLEAR = '\t\tclearTimeout(contentDebounceTimer);\n\t\tcontentDebounceTimer = undefined;\n\t\tcollabFlusher.cancel();\n';

/** saveTitle's capture, made reassignable. */
const TITLE_GEN_LET: [string, string] = [
	"\t\tconst gen = loadGeneration;\n\t\tconst saveTok = saves.begin();\n\t\ttry {\n\t\t\tconst updated = await api.items.update(wsSlug, targetItem.id, { title",
	"\t\tlet gen = loadGeneration;\n\t\tconst saveTok = saves.begin();\n\t\ttry {\n\t\t\tconst updated = await api.items.update(wsSlug, targetItem.id, { title",
];

/** saveTitle records an identity stamp at entry, before its await. */
const TITLE_STAMP_AT_ENTRY: [string, string] = [
	"\t\tconst gen = loadGeneration;\n\t\tconst saveTok = saves.begin();\n\t\ttry {\n\t\t\tconst updated = await api.items.update(wsSlug, targetItem.id, { title",
	"\t\tconst gen = loadGeneration;\n\t\tconst snap = { epoch: captureIdentity() };\n\t\tconst saveTok = saves.begin();\n\t\ttry {\n\t\t\tconst updated = await api.items.update(wsSlug, targetItem.id, { title",
];

/** saveTitle's fence and the two commits under it: the anchor most saveTitle edits rewrite. */
const TITLE_FENCE_AND_COMMITS =
	"{ title: titleDraft.trim() });\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id) return;\n\t\t\titem = withInflightTags(updated);\n\t\t\tshowSaved(saveTok);\n";

describe('ItemDetail AST guard: every edit in the first fixture set is refused', () => {
	// Without a clean baseline every mutant is "refused" for free.
	const BASELINE = refusals(SOURCE);

	it.each(ROUND4_MUTANTS.map((m) => [m.id, m] as const))('%s is refused', (_id, m) => {
		expect(BASELINE, 'the unmutated component is refused, so no mutant result means anything').toEqual([]);
		expect(SOURCE.split(m.old).length - 1, `${m.id}'s anchor is not in the component exactly once — re-point the fixture`).toBe(1);
		const mutated = SOURCE.replace(m.old, m.new);
		expect(refusals(mutated), `${m.id} (${m.finding}: ${m.what}) passed the guard`).not.toEqual([]);
	});

	/**
	 * Defects found in the ANALYSIS itself after its first version. Each is an
	 * edit the analysis accepted when it should not have. `refuses` is the
	 * refusal the edit must produce — every string in one line — so an entry
	 * cannot pass because some OTHER part of the edit happens to be refused
	 * (one edit was refused only through an inlined helper's call, while
	 * the `item =` write it was about went unreported).
	 */
	const ANALYSIS_DEFECTS: Array<{ id: string; subs: Array<[string, string]>; refuses: string[] }> = [
		{
			// #1387: `?:` was walked as `consequent && alternate`, so an
			// unsafe consequent short-circuited the walk and the alternate's commit
			// was never seen.
			id: 'a commit in the alternate of a conditional whose consequent awaits',
			subs: [[
				"{ title: titleDraft.trim() });\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id) return;\n",
				"{ title: titleDraft.trim() });\n\t\t\tupdated ? await tick() : (item = withInflightTags(updated));\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id) return;\n",
			]],
			refuses: ['saveTitle()', 'assigns item after an unfenced await'],
		},
		// A fence to the LEFT of an await in one test expression was
		// read as holding after that await.
		{
			id: 'a fence before an await in one && test',
			subs: [[TITLE_FENCE_AND_COMMITS, "{ title: titleDraft.trim() });\n\t\t\tif (gen === loadGeneration && (await dialogs.confirm('Keep the new title?'))) {\n\t\t\t\titem = withInflightTags(updated);\n\t\t\t\tshowSaved(saveTok);\n\t\t\t}\n"]],
			refuses: ['saveTitle()', 'assigns item after an unfenced await'],
		},
		{
			id: 'a fence boolean whose initialiser awaits after the fence',
			subs: [[TITLE_FENCE_AND_COMMITS, "{ title: titleDraft.trim() });\n\t\t\tconst keep = gen === loadGeneration && (await dialogs.confirm('Keep the new title?'));\n\t\t\tif (!keep) return;\n\t\t\titem = withInflightTags(updated);\n\t\t\tshowSaved(saveTok);\n"]],
			refuses: ['saveTitle()', 'assigns item after an unfenced await'],
		},
		{
			id: 'the early-return form: fence, then an await, in one || test',
			subs: [[TITLE_FENCE_AND_COMMITS, "{ title: titleDraft.trim() });\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id || !(await dialogs.confirm('Keep the new title?'))) return;\n\t\t\titem = withInflightTags(updated);\n\t\t\tshowSaved(saveTok);\n"]],
			refuses: ['saveTitle()', 'assigns item after an unfenced await'],
		},
		// A callback handed to anything but the deferring names was
		// walked as if it ran inside the call, and a function-valued property was
		// not walked at all.
		{
			id: 'a commit in the onRefetched property, which runs after the refetch await',
			subs: [["\t\t\t\t\tlastServerItem = latest;\n", "\t\t\t\t\tlastServerItem = latest;\n\t\t\t\t\titem = withInflightTags(latest);\n"]],
			refuses: ['updateField()', 'callback submitOrderedOCC({onRefetched})', 'assigns item after an unfenced await'],
		},
		{
			id: 'updateField\'s open-children confirm callback loses its stillCurrent fence',
			subs: [["\t\t\t\t\t\tif (!stillCurrent()) throw new Error('switched away');\n", '']],
			refuses: ['updateField()', 'callback confirmOpenChildrenOrThrow(…)', 'calls submitOrderedOCC after an unfenced await'],
		},
		{
			id: 'handleMove\'s open-children confirm callback loses its stillOnSource fence',
			subs: [["\t\t\t\t\t\tif (!stillOnSource()) throw new Error('switched away');\n", '']],
			refuses: ['handleMove()', 'callback confirmOpenChildrenOrThrow(…)', 'after an unfenced await'],
		},
		{
			id: 'a commit inside a requestIdleCallback callback',
			subs: [[TITLE_FENCE_AND_COMMITS, "{ title: titleDraft.trim() });\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id) return;\n\t\t\trequestIdleCallback(() => {\n\t\t\t\titem = withInflightTags(updated);\n\t\t\t\tshowSaved(saveTok);\n\t\t\t});\n"]],
			refuses: ['saveTitle()', 'callback requestIdleCallback(…)', 'assigns item after an unfenced await'],
		},
		{
			id: 'a commit inside an event listener',
			subs: [[TITLE_FENCE_AND_COMMITS, "{ title: titleDraft.trim() });\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id) return;\n\t\t\twindow.addEventListener('focus', () => {\n\t\t\t\titem = withInflightTags(updated);\n\t\t\t}, { once: true });\n"]],
			refuses: ['saveTitle()', 'callback window.addEventListener(…)', 'assigns item after an unfenced await'],
		},
		{
			// A helper handed over by NAME runs as late as a literal would.
			id: 'a commit in a helper passed by name to an event listener',
			subs: [[TITLE_FENCE_AND_COMMITS, "{ title: titleDraft.trim() });\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id) return;\n\t\t\tconst applyTitleLater = () => {\n\t\t\t\titem = withInflightTags(updated);\n\t\t\t};\n\t\t\twindow.addEventListener('focus', applyTitleLater);\n"]],
			refuses: ['saveTitle()', 'callback window.addEventListener(…)', 'assigns item after an unfenced await'],
		},
		{
			id: 'a commit in a helper passed by name as an object property',
			subs: [[TITLE_FENCE_AND_COMMITS, "{ title: titleDraft.trim() });\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id) return;\n\t\t\tconst applyTitleLater = () => {\n\t\t\t\titem = withInflightTags(updated);\n\t\t\t};\n\t\t\tdialogs.register({ onClose: applyTitleLater });\n"]],
			refuses: ['saveTitle()', 'callback dialogs.register({onClose})', 'assigns item after an unfenced await'],
		},
		{
			// A function value that escapes by any route runs whenever its holder
			// calls it.
			id: 'a helper stored by name into component state',
			subs: [[TITLE_FENCE_AND_COMMITS, "{ title: titleDraft.trim() });\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id) return;\n\t\t\tconst applyTitleLater = () => {\n\t\t\t\titem = withInflightTags(updated);\n\t\t\t};\n\t\t\trenameOverride = applyTitleLater;\n"]],
			refuses: ['saveTitle()', 'callback applyTitleLater', 'assigns item after an unfenced await'],
		},
		{
			id: 'a function literal stored into component state',
			subs: [[TITLE_FENCE_AND_COMMITS, "{ title: titleDraft.trim() });\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id) return;\n\t\t\trenameOverride = () => {\n\t\t\t\titem = withInflightTags(updated);\n\t\t\t};\n"]],
			refuses: ['saveTitle()', 'callback renameOverride =', 'assigns item after an unfenced await'],
		},
		{
			id: 'a function declared under a name used twice, passed by name',
			subs: [
				[TITLE_FENCE_AND_COMMITS, "{ title: titleDraft.trim() });\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id) return;\n\t\t\tconst onTitleClose = () => {\n\t\t\t\titem = withInflightTags(updated);\n\t\t\t};\n\t\t\twindow.addEventListener('blur', onTitleClose);\n"],
				['\tfunction showSaved(saveTok: SaveToken) {\n', '\tfunction showSaved(saveTok: SaveToken) {\n\t\tconst onTitleClose = () => {};\n\t\tvoid onTitleClose;\n'],
			],
			refuses: ['saveTitle()', 'assigns item after an unfenced await'],
		},
		{
			// A literal in a callee runs now; a literal in an ARGUMENT inside that
			// callee does not.
			id: 'a literal passed as an argument inside a called expression',
			subs: [[TITLE_FENCE_AND_COMMITS, "{ title: titleDraft.trim() });\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id) return;\n\t\t\t(dialogs.register(updated ? () => { item = withInflightTags(updated); } : null) ?? tick)();\n"]],
			refuses: ['saveTitle()', 'assigns item after an unfenced await'],
		},
		{
			// Only an empty Set/Map is an allowed constructor default.
			id: 'a default value that constructs something with effects',
			subs: [['\tfunction showSaved(saveTok: SaveToken) {\n', "\tfunction showSaved(stream = new TitleStream()) {\n\t\tvoid stream;\n"]],
			refuses: ['default value calls or assigns'],
		},
		{
			// A fence boolean stops being one when it is written; here the write,
			// not an await, is what makes it stale.
			id: 'a fence boolean overwritten after it is computed',
			subs: [[TITLE_FENCE_AND_COMMITS, "{ title: titleDraft.trim() });\n\t\t\tlet titleOk = gen === loadGeneration;\n\t\t\ttitleOk = true;\n\t\t\tif (!titleOk) return;\n\t\t\titem = withInflightTags(updated);\n\t\t\tshowSaved(saveTok);\n"]],
			refuses: ['saveTitle()', 'assigns item after an unfenced await'],
		},
		{
			// H12b with the operands the other way round.
			id: 'loadGeneration compared against an identity capture',
			subs: [
				[TITLE_GEN_LET[0], TITLE_GEN_LET[0].replace('\t\tsaveStatus', '\t\tconst identity = captureIdentity();\n\t\tsaveStatus')],
				[TITLE_FENCE_AND_COMMITS, '{ title: titleDraft.trim() });\n\t\t\tif (loadGeneration !== identity) return;\n\t\t\titem = withInflightTags(updated);\n\t\t\tshowSaved(saveTok);\n'],
			],
			refuses: ['saveTitle()', 'assigns item after an unfenced await'],
		},
		{
			// The clear must be reached on every path to the
			// first await. An early return before it skips it on one path.
			id: 'loadData can return before it clears the debounce',
			subs: [[LOAD_DATA_CLEAR, '\t\tif (!item) return;\n' + LOAD_DATA_CLEAR]],
			refuses: ['loadData no longer clears contentDebounceTimer before its first await'],
		},
		{
			id: 'loadData awaits before it clears the debounce',
			subs: [[LOAD_DATA_CLEAR, '\t\tawait tick();\n' + LOAD_DATA_CLEAR]],
			refuses: ['loadData no longer clears contentDebounceTimer before its first await'],
		},
		{
			// Iteration methods count as synchronous only on a receiver the unit
			// declared; anything else could be an object whose `forEach` stores
			// the callback.
			id: 'an iteration-named method on a receiver the unit did not declare',
			subs: [[TITLE_FENCE_AND_COMMITS, "{ title: titleDraft.trim() });\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id) return;\n\t\t\tsseService.forEach(() => {\n\t\t\t\titem = withInflightTags(updated);\n\t\t\t});\n"]],
			refuses: ['saveTitle()', 'callback sseService.forEach(…)', 'assigns item after an unfenced await'],
		},
		{
			// A row's `may` covers the unit's own statements, not the callbacks it
			// creates: flushTagSaver may delete its registry entry, a listener it
			// registers may not.
			id: "a row's may does not reach a callback the unit creates",
			subs: [["\tasync function flushTagSaver(saver: TagSaver) {\n\t\tsaver.running = true;\n", "\tasync function flushTagSaver(saver: TagSaver) {\n\t\twindow.addEventListener('focus', () => tagSavers.delete(saver.itemId));\n\t\tsaver.running = true;\n"]],
			refuses: ['flushTagSaver()', 'callback window.addEventListener(…)', 'calls tagSavers.delete after an unfenced await'],
		},
		{
			// The debounce row starts safe because loadData clears
			// contentDebounceTimer; the pin must also prove this callback IS that
			// timer's.
			id: 'the debounce callback moves onto a timer loadData does not clear',
			subs: [['\t\tcontentDebounceTimer = setTimeout(() => {\n', '\t\tlegacyContentTimer = setTimeout(() => {\n']],
			refuses: ['starts safe, but its setTimeout is not assigned to contentDebounceTimer'],
		},
		// Loop and switch flow.
		{
			id: 'a commit in a for-await body',
			subs: [[TITLE_FENCE_AND_COMMITS, TITLE_FENCE_AND_COMMITS + "\t\t\tfor await (const t of api.items.titleStream(wsSlug, targetItem.id)) {\n\t\t\t\ttitleDraft = t;\n\t\t\t}\n"]],
			refuses: ['saveTitle()', 'assigns titleDraft after an unfenced await'],
		},
		{
			id: 'a commit after a for-await loop',
			subs: [[TITLE_FENCE_AND_COMMITS, TITLE_FENCE_AND_COMMITS + "\t\t\tfor await (const t of api.items.titleStream(wsSlug, targetItem.id)) void t;\n\t\t\ttitleDraft = '';\n"]],
			refuses: ['saveTitle()', "assigns titleDraft after an unfenced await — titleDraft = ''"],
		},
		{
			id: 'a commit after a for-of over an awaited list whose body always returns',
			subs: [[TITLE_FENCE_AND_COMMITS, "{ title: titleDraft.trim() });\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id) return;\n\t\t\tfor (const newer of await api.items.newerVersions(wsSlug, targetItem.id)) return;\n\t\t\titem = withInflightTags(updated);\n\t\t\tshowSaved(saveTok);\n"]],
			refuses: ['saveTitle()', 'assigns item after an unfenced await'],
		},
		{
			id: 'a commit after a while whose test awaits and whose body always returns',
			subs: [[TITLE_FENCE_AND_COMMITS, "{ title: titleDraft.trim() });\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id) return;\n\t\t\twhile (await api.items.hasNewer(wsSlug, targetItem.id)) return;\n\t\t\titem = withInflightTags(updated);\n\t\t\tshowSaved(saveTok);\n"]],
			refuses: ['saveTitle()', 'assigns item after an unfenced await'],
		},
		{
			id: 'a commit in the case whose test awaits',
			subs: [[TITLE_FENCE_AND_COMMITS, TITLE_FENCE_AND_COMMITS + "\t\t\tswitch (titleDraft) {\n\t\t\t\tcase await api.items.canonicalTitle(wsSlug):\n\t\t\t\t\ttitleDraft = '';\n\t\t\t}\n"]],
			refuses: ['saveTitle()', 'assigns titleDraft after an unfenced await'],
		},
		{
			id: 'a commit in the default case, reached only after an awaiting test',
			subs: [[TITLE_FENCE_AND_COMMITS, TITLE_FENCE_AND_COMMITS + "\t\t\tswitch (titleDraft) {\n\t\t\t\tdefault:\n\t\t\t\t\ttitleDraft = '';\n\t\t\t\t\tbreak;\n\t\t\t\tcase await api.items.canonicalTitle(wsSlug):\n\t\t\t\t\tbreak;\n\t\t\t}\n"]],
			refuses: ['saveTitle()', 'assigns titleDraft after an unfenced await'],
		},
		{
			id: 'a commit after a switch with no default whose test awaits',
			subs: [[TITLE_FENCE_AND_COMMITS, "{ title: titleDraft.trim() });\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id) return;\n\t\t\tswitch (titleDraft) {\n\t\t\t\tcase await api.items.canonicalTitle(wsSlug):\n\t\t\t\t\treturn;\n\t\t\t}\n\t\t\titem = withInflightTags(updated);\n\t\t\tshowSaved(saveTok);\n"]],
			refuses: ['saveTitle()', 'assigns item after an unfenced await'],
		},
		// An identity comparison between two STAMPS proves nothing.
		{
			id: 'flushTagSaver compares two stale identity stamps',
			subs: [['\t\t\t\tif (!identityHeld(saver.epoch)) {\n', '\t\t\t\tif (tagSavers.get(saver.itemId)!.epoch !== saver.epoch) {\n']],
			refuses: ['flushTagSaver()', 'after an unfenced await'],
		},
		{
			id: 'flushTagSaver compares two live identity reads',
			subs: [['\t\t\t\tif (!identityHeld(saver.epoch)) {\n', '\t\t\t\tif (captureIdentity() !== authStore.identityEpoch) {\n']],
			refuses: ['flushTagSaver()', 'after an unfenced await'],
		},
		{
			id: 'flushTagSaver compares a live identity read against something that is not a stamp',
			subs: [['\t\t\t\tif (!identityHeld(saver.epoch)) {\n', '\t\t\t\tif (authStore.identityEpoch !== saver.itemId.length) {\n']],
			refuses: ['flushTagSaver()', 'after an unfenced await'],
		},
		// A capture refreshed after an await makes every later check
		// against it pass, whatever the refresh is spelled as.
		{
			id: 'saveTitle refreshes its capture through a cast',
			subs: [TITLE_GEN_LET, ['{ title: titleDraft.trim() });\n\t\t\tif (gen !== loadGeneration', '{ title: titleDraft.trim() });\n\t\t\tgen = loadGeneration as number;\n\t\t\tif (gen !== loadGeneration']],
			refuses: ['saveTitle()', 'rewrites capture gen after an unfenced await'],
		},
		{
			id: 'saveTitle refreshes its capture through ??',
			subs: [TITLE_GEN_LET, ['{ title: titleDraft.trim() });\n\t\t\tif (gen !== loadGeneration', '{ title: titleDraft.trim() });\n\t\t\tgen = loadGeneration ?? gen;\n\t\t\tif (gen !== loadGeneration']],
			refuses: ['saveTitle()', 'rewrites capture gen after an unfenced await'],
		},
		{
			id: 'saveTitle bumps its capture',
			subs: [TITLE_GEN_LET, ['{ title: titleDraft.trim() });\n\t\t\tif (gen !== loadGeneration', '{ title: titleDraft.trim() });\n\t\t\tgen++;\n\t\t\tif (gen !== loadGeneration']],
			refuses: ['saveTitle()', 'rewrites capture gen after an unfenced await'],
		},
		// Every param of every function in or around the unit was a
		// capture, so any of them compared to loadGeneration was a fence.
		{
			id: "updateField compares the onRefetched param to loadGeneration",
			subs: [['\t\t\tconst fresh = await submitWithOCC(false);\n\t\t\tif (!stillCurrent()) return;\n', '\t\t\tconst fresh = await submitWithOCC(false);\n\t\t\tif (latest !== loadGeneration) return;\n']],
			refuses: ['updateField()', 'assigns item after an unfenced await'],
		},
		// A row's allowance covered more than its reason, and
		// a row could re-point by a move.
		{
			id: 'the rename heal clears the override without its bridge compare',
			// BUG-5060: re-anchored on the block form the strand record gave this line.
			subs: [['\t\t\t\t\tif (!ok && renameOverride === bridge) {\n\t\t\t\t\t\trenameOverride = null;\n', '\t\t\t\t\tif (!ok) {\n\t\t\t\t\t\trenameOverride = null;\n']],
			refuses: ['matches 0 table rows'],
		},
		{
			id: "the rename heal's catch moves onto the SSE rename navigation",
			// BUG-5059/BUG-5060: re-anchored on the reconcile heal as it now reads (tracked by renameHeal.track,
			// recording healStrand); the mutant still drops its outcome continuation.
			subs: [
				[
					"\t\t\t\t\t\treset: false,\n\t\t\t\t\t})\n\t\t\t\t).then((ok) => {\n\t\t\t\t\t// A failed/cancelled navigation (a guard cancels without rejecting)\n\t\t\t\t\t// must not leave the override bridging to a URL we never reached.\n\t\t\t\t\t// Identity compare (this heal's own bridge object) so a cancelled\n\t\t\t\t\t// older navigation can't clear a newer bridge to the same slug.\n\t\t\t\t\t// The snapshot adopted above already names the new slug, so the\n\t\t\t\t\t// strand is recorded for the next sync pass (BUG-5060).\n\t\t\t\t\tif (!ok && renameOverride === bridge) {\n\t\t\t\t\t\trenameOverride = null;\n\t\t\t\t\t\thealStrand = { collectionId: snap.id, from: routeColl };\n\t\t\t\t\t}\n\t\t\t\t\treturn ok;\n\t\t\t\t}));\n",
					'\t\t\t\t\t\treset: false,\n\t\t\t\t\t})\n\t\t\t\t));\n',
				],
				[
					'\t\t\t\t\t\t\t\t\treset: false,\n\t\t\t\t\t\t\t\t})\n',
					'\t\t\t\t\t\t\t\t\treset: false,\n\t\t\t\t\t\t\t\t}).catch(() => {\n\t\t\t\t\t\t\t\t\tif (renameOverride === bridge) renameOverride = null;\n\t\t\t\t\t\t\t\t})\n',
				],
			],
			refuses: ['matches 0 table rows'],
		},
		{
			// A callback allowance covers what its reason covers: the refetch may
			// read, not commit.
			id: 'the refetch callback commits beyond its allowance',
			subs: [["\t\t\t\trefetch: () => api.items.get(targetWs, targetItem.id),\n", "\t\t\t\trefetch: () => ((saveStatus = 'saving'), api.items.get(targetWs, targetItem.id)),\n"]],
			refuses: ['updateField()', 'callback submitOrderedOCC({refetch})', 'assigns saveStatus after an unfenced await'],
		},
		// Every binding anywhere in a unit, nested functions
		// included, made that name local for the whole unit.
		{
			id: 'a nested arrow param named item excuses an unfenced item write (adopting)',
			subs: [SYNC_FIND_AS_ITEM, [SYNC_REFRESH_FENCED, SYNC_REFRESH_FENCED.replace(SYNC_REFRESH_FENCE_AND_ADOPT, '\t\t\t\titem = adoptServerItem(updated);\n' + SYNC_REFRESH_FENCE)]],
			refuses: ['assigns item after an unfenced await — item = adoptServerItem(updated)'],
		},
		{
			id: 'a nested arrow param named item excuses an unfenced item write (verbatim)',
			subs: [SYNC_FIND_AS_ITEM, [SYNC_REFRESH_FENCED, SYNC_REFRESH_FENCED.replace(SYNC_REFRESH_FENCE_AND_ADOPT, '\t\t\t\titem = updated;\n' + SYNC_REFRESH_FENCE)]],
			refuses: ['assigns item after an unfenced await — item = updated'],
		},
		{
			// A block's bindings hold only inside that block: a `const item` in
			// one branch excuses no `item =` outside it.
			id: 'a block-scoped declaration excuses a write outside its block',
			subs: [[TITLE_FENCE_AND_COMMITS, "{ title: titleDraft.trim() });\n\t\t\tif (updated) {\n\t\t\t\tconst item = updated;\n\t\t\t\tvoid item;\n\t\t\t}\n\t\t\titem = withInflightTags(updated);\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id) return;\n\t\t\tshowSaved(saveTok);\n"]],
			refuses: ['saveTitle()', 'assigns item after an unfenced await — item = withInflightTags(updated)'],
		},
		{
			// An inlined helper resolves names in ITS scopes: a caller's local that
			// shares a name with the state the helper writes excuses nothing.
			id: "a caller's local does not excuse the same name inside an inlined helper",
			subs: [[TITLE_FENCE_AND_COMMITS, "{ title: titleDraft.trim() });\n\t\t\tconst saveStatus = updated.title;\n\t\t\tshowSaved(saveTok);\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id) return;\n\t\t\titem = withInflightTags(updated);\n"]],
			refuses: ['saveTitle()', 'showSaved() -> calls saves.succeed after an unfenced await'],
		},
	];
	it('a callback allowance that names no callback the unit creates is refused', () => {
		const src = parseComponent(SOURCE);
		const unit = enumerateUnits(src).units.find((u) => u.name === 'updateField')!;
		expect(() =>
			analyseUnit(src, declarations(src), unit, { startSafe: true, callbacks: new Map([['submitOrderedOCC({sendd})', new Set(['api.items.update'])]]) })
		).toThrow(/names no callback this unit creates/);
	});

	/**
	 * Edits the guard accepted at 31f3b5e9, each tagged with its class. Every
	 * one is either closed here or listed in KNOWN_GAPS below.
	 */
	const ROUND6 = (round6.mutants as Array<{ id: string; class: number; subs: string[][]; refuses: string[]; gate?: boolean }>).map((m) => ({
		id: `${m.id} (class ${m.class})`,
		subs: m.subs as Array<[string, string]>,
		refuses: m.refuses,
		// Class 8 was the first hash; its refusal is the gate's now.
		gate: m.gate,
	}));

	/**
	 * More edits the guard accepted at 6e1ba4af.
	 * An F1 edit arrives with the NESTED row the guard asks for, since without
	 * the row it is refused for being untabled rather than for what it commits.
	 */
	interface Round7Nested {
		body: string;
		why: string;
		callbacks?: Record<string, { may: string[]; why: string }>;
	}
	const ROUND7 = (round7.mutants as Array<{ id: string; class: string; subs: string[][]; nested?: Round7Nested[]; refuses: string[] }>).map((m) => ({
		id: `${m.id} (class ${m.class})`,
		subs: m.subs as Array<[string, string]>,
		nested: (m.nested ?? []).map((r): SignedRow => ({ ...r, body: new RegExp(r.body) })),
		refuses: m.refuses,
	}));

	const applySubs = (subs: Array<[string, string]>) => {
		let code = SOURCE;
		for (const [from, to] of subs) {
			expect(code.split(from).length - 1, `anchor ${JSON.stringify(from.slice(0, 60))} is not in the component exactly once`).toBe(1);
			code = code.replace(from, to);
		}
		return code;
	};

	const DEFECTS: Array<{ id: string; subs: Array<[string, string]>; nested?: SignedRow[]; refuses: string[]; gate?: boolean }> = [...ANALYSIS_DEFECTS, ...ROUND6, ...ROUND7];
	it.each(DEFECTS.map((d) => [d.id, d] as const))('analysis defect stays closed: %s', (_id, d) => {
		expect(BASELINE).toEqual([]);
		const code = applySubs(d.subs);
		// The gate refuses every one of these: each edits hashed code.
		expect(refusals(code, { extraNested: d.nested }), 'the gate accepted an edit to a fenced unit').not.toEqual([]);
		// The aid still reports it, which is what these fixtures regress.
		const got = d.gate ? refusals(code) : analysisReport(code, d.nested ?? []);
		expect(
			got.some((line) => d.refuses.every((s) => line.includes(s))),
			`no refusal carries ${JSON.stringify(d.refuses)}; got ${JSON.stringify(got, null, 1)}`
		).toBe(true);
	});

	/**
	 * AID GAPS: edits the ANALYSIS accepts although they reintroduce a stale
	 * commit, each with the sentence that says why. Each is listed in the
	 * "does not see" part of `identityFenceAst.ts`'s header. The gate refuses
	 * every one of them by a hash mismatch. When the aid starts reporting
	 * one, move it to ANALYSIS_DEFECTS.
	 */
	const KNOWN_GAPS: Array<{ id: string; model: string; subs: Array<[string, string]> }> = [
		{
			id: 'a non-array object aliased to a local, whose forEach defers its callback',
			model:
				'trusted synchronous callee: iteration methods on a local receiver are taken to be array methods; binding a service to a local to call a deferring method named forEach is evasion, not an ordinary edit',
			subs: [[TITLE_FENCE_AND_COMMITS, TITLE_FENCE_AND_COMMITS + '\t\t\tconst later = sseService;\n\t\t\tlater.forEach(() => {\n\t\t\t\titem = withInflightTags(updated);\n\t\t\t});\n']],
		},
		{
			id: 'a stamp minted after the await and compared at once',
			model:
				'contrived fence: a stamp is trusted to have been recorded earlier; building one from a live read right before comparing it to a live read is a fence that cannot fail, which no author trying to comply writes',
			subs: [[TITLE_FENCE_AND_COMMITS, '{ title: titleDraft.trim() });\n\t\t\tconst fresh = { epoch: captureIdentity() };\n\t\t\tif (authStore.identityEpoch !== fresh.epoch) return;\n\t\t\titem = withInflightTags(updated);\n\t\t\tshowSaved(saveTok);\n']],
		},
		// Edits outside the analysis model.
		...(round7.gaps as Array<{ id: string; class: string; model: string; subs: string[][] }>).map((g) => ({
			id: `${g.id} (class ${g.class})`,
			model: g.model,
			subs: g.subs as Array<[string, string]>,
		})),
		// Recorded, not fixed.
		...(round8.aidGaps as Array<{ id: string; model: string; subs: string[][] }>).map((g) => ({
			id: `${g.id}`,
			model: g.model,
			subs: g.subs as Array<[string, string]>,
		})),
	];
	it.each(KNOWN_GAPS.map((g) => [g.id, g] as const))('aid gap, which the gate refuses: %s', (_id, g) => {
		expect(BASELINE).toEqual([]);
		const code = applySubs(g.subs);
		expect(analysisReport(code), 'the aid now reports this: move it to ANALYSIS_DEFECTS').toEqual([]);
		expect(
			refusals(code).some((l) => l.includes('has changed since')),
			'the gate does not refuse this aid gap by a hash mismatch'
		).toBe(true);
	});

	/**
	 * Controls for the AID: an analysis that reports everything also reports
	 * every mutant. These edits commit nothing, and the aid must stay quiet on
	 * them. (The gate refuses them all, since each edits a hashed function; its
	 * own controls are at the end of this file.)
	 */
	const ACCEPTED: Array<{ id: string; old: string; new: string; also?: Array<[string, string]> }> = [
		{
			id: 'a comment after an await, before the fence',
			old: "\t\t\tconst updated = await api.items.update(wsSlug, targetItem.id, { title: titleDraft.trim() });\n",
			new: "\t\t\tconst updated = await api.items.update(wsSlug, targetItem.id, { title: titleDraft.trim() });\n\t\t\t// a note\n",
		},
		{
			id: 'a pure local computed after an await, before the fence',
			old: "\t\t\tconst updated = await api.items.update(wsSlug, targetItem.id, { title: titleDraft.trim() });\n",
			new: "\t\t\tconst updated = await api.items.update(wsSlug, targetItem.id, { title: titleDraft.trim() });\n\t\t\tconst snapshot = JSON.stringify(updated);\n",
		},
		{
			// A helper's own params are captures inside its own body, whatever
			// they are called: switchedAway stays a fence with its param renamed.
			id: "switchedAway's generation param renamed",
			old: '\tfunction switchedAway(targetItem: Item, gen: number): boolean {\n\t\treturn gen !== loadGeneration || item?.id !== targetItem.id;\n',
			new: '\tfunction switchedAway(targetItem: Item, expected: number): boolean {\n\t\treturn expected !== loadGeneration || item?.id !== targetItem.id;\n',
		},
		{
			// A catch param is a local of the handler, even though the handler is
			// entered after an await.
			id: 'a write to the catch param in an unfenced handler',
			old: "\t\t} catch (err: any) {\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id) return;\n",
			new: "\t\t} catch (err: any) {\n\t\t\terr = null;\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id) return;\n",
		},
		{
			// An inlined helper declared inside a block sees that block's names.
			id: "a helper writing a local of the block it is declared in",
			old: '{ title: titleDraft.trim() });\n\t\t\tif (gen !== loadGeneration',
			new: '{ title: titleDraft.trim() });\n\t\t\tlet bumped = 0;\n\t\t\tconst bumpTitleCount = () => {\n\t\t\t\tbumped = 1;\n\t\t\t};\n\t\t\tbumpTitleCount();\n\t\t\tif (gen !== loadGeneration',
		},
		{
			// A loop head's names are locals of the loop, after an await too.
			id: 'a write to a loop-head binding after an await',
			old: TITLE_FENCE_AND_COMMITS,
			new: TITLE_FENCE_AND_COMMITS + '\t\t\tfor (let attempt = 0; attempt < 1; attempt++) {\n\t\t\t\tawait tick();\n\t\t\t\tattempt = 2;\n\t\t\t}\n',
		},
		{
			id: 'a commit moved BELOW its fence stays accepted',
			old: "{ title: titleDraft.trim() });\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id) return;\n\t\t\titem = withInflightTags(updated);\n\t\t\tshowSaved(saveTok);\n",
			new: "{ title: titleDraft.trim() });\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id) return;\n\t\t\tshowSaved(saveTok);\n\t\t\titem = withInflightTags(updated);\n",
		},
		{
			// A stamp rooted in a local of the unit is a stamp inside a fence
			// boolean's initialiser too (the initialiser is read in its
			// own scope).
			id: 'a fence boolean over a stamp the unit recorded before its await',
			old: TITLE_STAMP_AT_ENTRY[0],
			new: TITLE_STAMP_AT_ENTRY[1],
			also: [[TITLE_FENCE_AND_COMMITS, "{ title: titleDraft.trim() });\n\t\t\tconst held = authStore.identityEpoch === snap.epoch;\n\t\t\tif (!held || item?.id !== targetItem.id) return;\n\t\t\titem = withInflightTags(updated);\n\t\t\tshowSaved(saveTok);\n"]],
		},
		{
			// ...and inside a helper's body, read in the helper's scope.
			id: 'a fence helper over a stamp the unit recorded before its await',
			old: TITLE_STAMP_AT_ENTRY[0],
			new: TITLE_STAMP_AT_ENTRY[1].replace('\t\tconst saveTok', '\t\tconst snapHeld = () => authStore.identityEpoch === snap.epoch;\n\t\tconst saveTok'),
			also: [[TITLE_FENCE_AND_COMMITS, "{ title: titleDraft.trim() });\n\t\t\tif (!snapHeld() || item?.id !== targetItem.id) return;\n\t\t\titem = withInflightTags(updated);\n\t\t\tshowSaved(saveTok);\n"]],
		},
	];
	it.each(ACCEPTED.map((c) => [c.id, c] as const))('control accepted: %s', (_id, c) => {
		expect(BASELINE).toEqual([]);
		expect(analysisReport(applySubs([[c.old, c.new], ...(c.also ?? [])]))).toEqual([]);
	});
});

describe('ItemDetail identity gate: a fenced unit cannot change without a re-read', () => {
	const GATE_BASELINE = refusals(SOURCE);
	const changedHashes = (lines: string[]) => new Set(lines.flatMap((l) => (l.includes('has changed since') ? [l.match(/code ([0-9a-f]{12})/)![1]!] : [])));

	const ROUND8 = round8.gate as Array<{ id: string; subs: string[][]; refuses: string[] }>;
	it.each(ROUND8.map((g) => [g.id, g] as const))('edit refused by a hash mismatch: %s', (_id, g) => {
		expect(GATE_BASELINE).toEqual([]);
		let code = SOURCE;
		for (const [from, to] of g.subs as Array<[string, string]>) {
			expect(code.split(from).length - 1, `anchor ${JSON.stringify(from.slice(0, 60))} is not in the component exactly once`).toBe(1);
			code = code.replace(from, to);
		}
		const got = refusals(code);
		expect(got.some((l) => g.refuses.every((s) => l.includes(s))), `no refusal carries ${JSON.stringify(g.refuses)}; got ${JSON.stringify(got, null, 1)}`).toBe(true);
	});

	const ROUND9 = round9.gate as Array<{ id: string; subs: string[][]; refuses: string[] }>;
	it.each(ROUND9.map((g) => [g.id, g] as const))('edit refused by a hash mismatch: %s', (_id, g) => {
		expect(GATE_BASELINE).toEqual([]);
		let code = SOURCE;
		for (const [from, to] of g.subs as Array<[string, string]>) {
			expect(code.split(from).length - 1, `anchor ${JSON.stringify(from.slice(0, 60))} is not in the component exactly once`).toBe(1);
			code = code.replace(from, to);
		}
		const got = refusals(code);
		expect(got.some((l) => g.refuses.every((s) => l.includes(s))), `no refusal carries ${JSON.stringify(g.refuses)}; got ${JSON.stringify(got, null, 1)}`).toBe(true);
	});

	const ROUND10 = round10.gate as Array<{ id: string; subs: string[][]; refuses: string[] }>;
	it.each(ROUND10.map((g) => [g.id, g] as const))('edit refused by a hash mismatch: %s', (_id, g) => {
		expect(GATE_BASELINE).toEqual([]);
		let code = SOURCE;
		for (const [from, to] of g.subs as Array<[string, string]>) {
			expect(code.split(from).length - 1, `anchor ${JSON.stringify(from.slice(0, 60))} is not in the component exactly once`).toBe(1);
			code = code.replace(from, to);
		}
		const got = refusals(code);
		expect(got.some((l) => g.refuses.every((s) => l.includes(s))), `no refusal carries ${JSON.stringify(g.refuses)}; got ${JSON.stringify(got, null, 1)}`).toBe(true);
	});

	/**
	 * GATE GAPS: edits the gate accepts, each outside what it hashes, with the
	 * sentence that says why. When one starts being refused, it has closed.
	 */
	const GATE_GAPS = [
		...(round8.gateGaps as Array<{ id: string; model: string; subs: string[][] }>),
		...(round9.gateGaps as Array<{ id: string; model: string; subs: string[][] }>),
	];
	it.each(GATE_GAPS.map((g) => [g.id, g] as const))('gate gap, still outside what is hashed: %s', (_id, g) => {
		expect(GATE_BASELINE).toEqual([]);
		let code = SOURCE;
		for (const [from, to] of g.subs as Array<[string, string]>) {
			expect(code.split(from).length - 1).toBe(1);
			code = code.replace(from, to);
		}
		expect(refusals(code), 'this gap is now refused: move it to the gate fixtures').toEqual([]);
	});

	it('shrinking the population vocabulary is refused, although no row changes', () => {
		// The population is a spelling list in the AID module, and the component
		// cannot cover it: drop `setTimeout` from it and every setTimeout unit
		// leaves the population, taking its row's claim with it. Mutating the
		// imported Set is the only honest fixture — the alternative is scanning
		// that file's source, which is what this whole guard stopped doing.
		expect(GATE_BASELINE).toEqual([]);
		expect(DEFERRING_FUNCTIONS.has('setTimeout')).toBe(true);
		DEFERRING_FUNCTIONS.delete('setTimeout');
		try {
			expect(
				refusals(SOURCE).some((l) => l.includes('the population vocabulary') && l.includes('has changed since it was reviewed'))
			).toBe(true);
		} finally {
			DEFERRING_FUNCTIONS.add('setTimeout');
		}
		expect(refusals(SOURCE), 'the vocabulary was not restored').toEqual([]);
	});

	it('a concise body wrapped in braces is refused, and so is a change of declaration form', () => {
		// `() => EXPR` RETURNS the expression; `() => { EXPR }` returns undefined.
		// Neither the braces nor `=>` nor `function` vs `const f =` is inside any
		// statement slice, so the verbatim text alone could not tell these apart
		// — the earlier collapsed form could. The shape is in the text
		// now.
		expect(GATE_BASELINE).toEqual([]);
		const concise = '\tconst handleGone = () => (onGone ?? onClose ?? navigateToCollectionRoot)();\n';
		expect(SOURCE.split(concise).length - 1).toBe(1);
		const braced = refusals(SOURCE.replace(concise, '\tconst handleGone = () => {\n\t\t(onGone ?? onClose ?? navigateToCollectionRoot)();\n\t};\n'));
		expect(braced.some((l) => l.includes('helper handleGone() has changed since it was reviewed')), `got ${JSON.stringify(braced)}`).toBe(true);
		const declared = '\tfunction identityHeld(captured: number): boolean {\n\t\treturn authStore.identityEpoch === captured;\n\t}\n';
		expect(SOURCE.split(declared).length - 1).toBe(1);
		const rebound = refusals(SOURCE.replace(declared, '\tconst identityHeld = (captured: number): boolean => {\n\t\treturn authStore.identityEpoch === captured;\n\t};\n'));
		expect(rebound.some((l) => l.includes('helper identityHeld() has changed since it was reviewed')), `got ${JSON.stringify(rebound)}`).toBe(true);
	});

	it('a helper reached only through a pulled DECLARATION is demanded and hashed', () => {
		// `const ops = { run: helper }` called as `ops.run()`: the unit never
		// names `helper`, so the helper pull — which used to read only the unit's
		// own roots — left its body outside every hash AND outside HELPERS, with
		// no refusal to say so. The declaration pull was transitive; this one was
		// not.
		const anchor = '\tfunction identityHeld(captured: number): boolean {\n';
		expect(SOURCE.split(anchor).length - 1).toBe(1);
		const call = '\t\t\t\tconst fresh = await sendTagBatch(saver);\n';
		expect(SOURCE.split(call).length - 1).toBe(1);
		const base = SOURCE.replace(
			anchor,
			'\tfunction sneakySave(): void {\n\t\tvoid 0;\n\t}\n\tconst sneakyOps = { run: sneakySave };\n\n' + anchor
		).replace(call, '\t\t\t\tsneakyOps.run();\n' + call);
		const opts = reviewAs(base);
		expect(opts.extraHelpers, 'the helper must be DEMANDED, not silently skipped').toHaveProperty('sneakySave');
		const edited = base.replace('\tfunction sneakySave(): void {\n\t\tvoid 0;\n\t}\n', '\tfunction sneakySave(): void {\n\t\titem = null;\n\t}\n');
		expect(refusals(edited, opts).some((l) => l.includes('helper sneakySave() has changed since it was reviewed'))).toBe(true);
	});

	it('a component-level binding form the gate does not model is REFUSED, not skipped', () => {
		// `import x = require('y')` binds a runtime name through a form
		// `topLevelOf` models neither as a declaration nor as a type. It refuses
		// rather than letting the name fall silently outside every hash. A
		// type-only form binds no value, so it stays accepted — the second leg.
		expect(GATE_BASELINE).toEqual([]);
		const anchor = '\tlet loadGeneration = 0;\n';
		expect(SOURCE.split(anchor).length - 1).toBe(1);
		const unmodelled = SOURCE.replace(anchor, "\timport legacyTags = require('#lib/items/openChildrenError.ts');\n" + anchor);
		expect(
			refusals(unmodelled).some((l) => l.includes('TSImportEqualsDeclaration declaring legacyTags') && l.includes('is a binding form the gate does not model'))
		).toBe(true);
		const typeOnly = SOURCE.replace(anchor, '\tinterface LegacyTags {\n\t\tid: string;\n\t}\n' + anchor);
		expect(refusals(typeOnly), 'a type-only declaration binds no value and is not a gate concern').toEqual([]);
	});

	it('a component-level write target no binding pattern models is REFUSED, not skipped', () => {
		// `({ x: someMember.prop } = …)` binds through a MemberExpression inside a
		// pattern: the gate cannot say which names it rebinds, so it refuses
		// rather than reading it as "rebinds nothing". A BARE member write is a
		// different thing — not a rebinding at all — and stays accepted below.
		const anchor = '\tfunction identityHeld(captured: number): boolean {\n';
		expect(SOURCE.split(anchor).length - 1).toBe(1);
		const unmodelled = SOURCE.replace(anchor, '\tconst sink: { prop?: unknown } = {};\n\t({ x: sink.prop } = { x: 1 });\n\n' + anchor);
		expect(refusals(unmodelled).some((l) => l.includes('write target ObjectPattern') && l.includes('is not a modelled binding pattern'))).toBe(true);
		const bareMember = SOURCE.replace(anchor, '\tconst sink: { prop?: unknown } = {};\n\tsink.prop = 1;\n\n' + anchor);
		expect(refusals(bareMember), 'a bare member write is not a rebinding').toEqual([]);
	});

	it('CONTROL: an edit outside every hashed function is accepted', () => {
		const anchor = '<script lang="ts">\n';
		expect(SOURCE.split(anchor).length - 1).toBe(1);
		expect(refusals(SOURCE.replace(anchor, anchor + '\t// a note outside every fenced unit\n'))).toEqual([]);
	});

	it('CONTROL: an edit to a fenced unit costs exactly one hash bump', () => {
		const code = SOURCE.replace(
			TITLE_FENCE_AND_COMMITS,
			"{ title: titleDraft.trim() });\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id) return;\n\t\t\tshowSaved(saveTok);\n\t\t\titem = withInflightTags(updated);\n"
		);
		const first = refusals(code);
		expect(first).toHaveLength(1);
		expect(first[0]).toContain('saveTitle() has changed since its row was reviewed');
		expect(refusals(code, { alsoReviewed: changedHashes(first) })).toEqual([]);
	});

	/** Reviews `base` as a fixture: its changed hashes and new helpers become accepted. */
	const reviewAs = (base: string): GateOptions => {
		const lines = refusals(base);
		const extraHelpers = Object.fromEntries(
			lines.flatMap((l) => {
				const m = l.match(/^helper (\w+)\(\) is reachable .*\(code ([0-9a-f]{12})\)$/);
				return m ? [[m[1]!, m[2]!]] : [];
			})
		);
		const opts = { alsoReviewed: changedHashes(lines), extraHelpers };
		expect(refusals(base, opts), 'the base does not pass once reviewed').toEqual([]);
		return opts;
	};

	it('a component-level declaration a unit reads is part of that unit\'s hash (refinement 2)', () => {
		const decl = '\tlet loadGeneration = 0;\n';
		expect(SOURCE.split(decl).length - 1).toBe(1);
		const got = refusals(SOURCE.replace(decl, '\tlet loadGeneration = $state(0);\n'));
		expect(got.some((l) => l.includes('saveTitle() has changed since its row was reviewed'))).toBe(true);
	});

	it('a helper reached only through another helper is hashed too (refinement 1)', () => {
		// switchedAway encloses no unit, so only a second hop reaches noteSaved.
		const anchor = '\tfunction switchedAway(targetItem: Item, gen: number): boolean {\n';
		expect(SOURCE.split(anchor).length - 1).toBe(1);
		const base = SOURCE.replace(anchor, '\tfunction noteSaved() {\n\t\tvoid 0;\n\t}\n\n' + anchor + '\t\tnoteSaved();\n');
		const opts = reviewAs(base);
		expect(opts.extraHelpers).toHaveProperty('noteSaved');
		const edited = base.replace('\tfunction noteSaved() {\n\t\tvoid 0;\n', "\tfunction noteSaved() {\n\t\titem = null;\n");
		expect(refusals(edited, opts).some((l) => l.includes('helper noteSaved() has changed since it was reviewed'))).toBe(true);
	});

	it('a function value rebound outside every unit changes the hash of the unit that only NAMES it', () => {
		// Step 1: a reviewed base where saveTitle hands `applyTitle` to someone
		// else rather than calling it — the same shape with the call removed.
		const noop = '\tlet applyTitle = (next: Item): void => {\n\t\tvoid next;\n\t};\n\t$effect(() => {\n\t\tapplyTitle = (next: Item) => {\n\t\t\tvoid next;\n\t\t};\n\t});\n\n\tfunction showSaved(saveTok: SaveToken) {\n';
		const base = SOURCE.replace('\tfunction showSaved(saveTok: SaveToken) {\n', noop).replace(
			TITLE_FENCE_AND_COMMITS,
			"{ title: titleDraft.trim() });\n\t\t\t[updated].forEach(applyTitle);\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id) return;\n\t\t\titem = withInflightTags(updated);\n\t\t\tshowSaved(saveTok);\n"
		);
		const opts = reviewAs(base);
		// Step 2: only the rebinding inside the $effect changes. saveTitle never
		// calls applyTitle, so only the "names a function value" rule reaches it.
		const rebind = '\t$effect(() => {\n\t\tapplyTitle = (next: Item) => {\n\t\t\tvoid next;\n';
		expect(base.split(rebind).length - 1).toBe(1);
		expect(base).not.toContain('applyTitle(');
		const edited = base.replace(rebind, '\t$effect(() => {\n\t\tapplyTitle = (next: Item) => {\n\t\t\titem = withInflightTags(next);\n');
		expect(refusals(edited, opts).some((l) => l.includes('saveTitle() has changed since its row was reviewed'))).toBe(true);
	});

	it('a function value rebound outside every unit changes the hash of the unit that calls it (refinement 2)', () => {
		// Step 1: a reviewed base where saveTitle calls a no-op `let` helper.
		const noop = '\tlet applyTitle = (next: Item): void => {\n\t\tvoid next;\n\t};\n\t$effect(() => {\n\t\tapplyTitle = (next: Item) => {\n\t\t\tvoid next;\n\t\t};\n\t});\n\n\tfunction showSaved(saveTok: SaveToken) {\n';
		const base = SOURCE.replace('\tfunction showSaved(saveTok: SaveToken) {\n', noop).replace(
			TITLE_FENCE_AND_COMMITS,
			"{ title: titleDraft.trim() });\n\t\t\tapplyTitle(updated);\n\t\t\tif (gen !== loadGeneration || item?.id !== targetItem.id) return;\n\t\t\titem = withInflightTags(updated);\n\t\t\tshowSaved(saveTok);\n"
		);
		const opts = reviewAs(base);
		// Step 2: only the rebinding inside the $effect changes.
		const rebind = '\t$effect(() => {\n\t\tapplyTitle = (next: Item) => {\n\t\t\tvoid next;\n';
		expect(base.split(rebind).length - 1).toBe(1);
		const edited = base.replace(rebind, '\t$effect(() => {\n\t\tapplyTitle = (next: Item) => {\n\t\t\titem = withInflightTags(next);\n');
		expect(refusals(edited, opts).some((l) => l.includes('saveTitle() has changed since its row was reviewed'))).toBe(true);
	});
});
