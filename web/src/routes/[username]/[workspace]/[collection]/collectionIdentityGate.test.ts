// The collection page's identity gate (TASK-3097): its async units and
// deferred callbacks, tabled with the hash of the code each was reviewed on.
// `identityGateSuite` says what the gate refuses and why.
// `collectionIdentityFence.test.ts` beside this keeps the scanner's rule on new
// handlers and the site pins the gate does not cover, and
// `collectionIdentityFence.svelte.test.ts` owns the semantics on a mount.
import { identityGateSuite } from '../../../../test/identityGateSuite';

const ENTRY = 'identityHeld(epochAtEntry) after each await, before any commit';
const FOCUS = 'focuses an input the same interaction rendered, one frame later; no identity check, a DOM focus only';

identityGateSuite({
	surface: '[collection]',
	source: new URL('./+page.svelte', import.meta.url),
	// TASK-5429: the rows that reach `items` are re-hashed. Its archived flag now comes from a derived
	// boolean, archivedRowsInView, with the same value; no await, write or fence moved.
	table: {
		asyncFunctions: {
			// BUG-4377: re-reviewed. The claim and the goto moved into healRoute (a helper below); the route,
			// identity, collection-id and navigating.to checks still precede the retag, the sidebar refresh and that call.
			// BUG-5060: re-reviewed. After the same route, identity and collection-id checks it passes
			// resolveSyncRenameTarget the slug a heal recorded in healStrand (a plain let) when that heal left
			// the route there; no await or fence moved.
			reconcileRouteCollectionSlug: {
				reviewed: '305f843b2362',
				why: 'the route (ws, slug), then identityHeld(epochAtEntry), then the collection id and navigating.to, before the retag, the sidebar refresh and the heal (healRoute)',
			},
			deltaSync: { reviewed: '7d1d1cc1f857', why: 'identityHeld(epochAtEntry) after the reconcile; the page commits nothing itself' },
			refreshProgress: { reviewed: 'e2e0eb16b9f2', why: `${ENTRY}, on both arms` },
			// BUG-3994: the new synchronous sort-reversal preference read sits beside
			// loadSortMode, after the existing loadSeq + identityHeld checks; no await
			// or fence moved. The views and members catch rows change only through
			// this enclosing context: they still return fallbacks and commit nothing.
			loadCollection: {
				reviewed: 'e785592b1abe',
				why: 'loadSeq then identityHeld(epochAtEntry) after every await, with collection writes also gated on collectionGen; re-stamps identityEpochAtLoad at entry; the finally clears metaLoading on loadSeq alone, deliberately',
			},
			commitFieldWrite: {
				reviewed: 'b3acec1091f6',
				why: `${ENTRY}; extracted field-write core from handleStatusChange: the closing-guard confirm (open_children or schedule_active, TASK-4538) gets identityHeld as its re-check, the forced re-send checks again, and expected_seq update_conflict rethrows without toasting so callers handle conflicts`,
			},
			handleStatusChange: {
				reviewed: 'cb760bb175e5',
				why: `${ENTRY}; delegates the field write to commitFieldWrite, fails the MoveHistory record on lost identity or throw, records the move and attaches an Undo toast action guarded by identityHeld(epochAtEntry) at click time`,
			},
			commitSortWrites: {
				reviewed: '5b173f940310',
				why: 'extracted sort-order write core from handleReorder: optimistic upserts before any await, identityHeld(epochAtEntry) after the request, before each settle, before a refusal restores original rows, and after bounded read-backs; restores unconfirmed cards to lastConfirmed and marks scope stale',
			},
			handleReorder: {
				reviewed: '6e5f4893b415',
				why: `${ENTRY}; plans lane order, delegates persistence and read-back to commitSortWrites, fails the MoveHistory record if identity moved, and records landed sort_order changes under moveHistory`,
			},
			// Re-reviewed: a step whose touched card left the index stops before
			// commitSortWrites (a toast and a history drop, no await, after the
			// identity check that follows commitFieldWrite); no fence moved.
			runMoveStep: {
				reviewed: '5a28fa4ddfdf',
				why: `${ENTRY}; verifies identityHeld(r.epoch) at entry and identityHeld(epochAtEntry) after commitFieldWrite and commitSortWrites before any toast or history swap; Undo/Redo toast action re-checks identityHeld(epochAtEntry) at click time`,
			},
			// BUG-4377: re-reviewed. The retarget's claim and goto are now one healRoute call, still inside the
			// same collGen, route and identityHeld(epochAtEntry) checks; no await or fence moved.
			// Re-reviewed: the options come from reorderedOptions (pure, synchronous), and the collGen bump moved below
			// the early returns with no await in between; every fence after the request is unchanged.
			handleGroupReorder: {
				reviewed: '5c48807a80b8',
				why: 'collGen, the route, then identityHeld(epochAtEntry) before the collection write; the conflict path checks identity BEFORE its re-read request (BUG-3238) and after it, before the reseed and navigation; both toasts fenced. TASK-3539: the schema it writes back is parseStoredSchema (the stored form), not the render-normalised one; no await or check moved',
			},
			// Re-reviewed: the workspace, collection and username are captured before the await; after the same
			// identity check it navigates only if the route still matches, else toasts. No await or fence moved.
			createNewItem: { reviewed: 'cf675336d31c', why: `${ENTRY}, the navigation into the new item included; the finally clears creatingNew only under the identity` },
			// BUG-5059: body unchanged; re-hashed because the createPaneController declaration it reaches gained the trackRenameHeal dep (a synchronous call into renameHeal.track); no await or fence moved.
			// BUG-5061: body unchanged; re-hashed because that declaration gained the healSearch dep (a pure read) and its trackRenameHeal callback now also calls holdSearchSyncForHeal (synchronous); no await or fence moved.
			// Re-reviewed: the workspace and collection are captured before the await and used for the epoch, the POST
			// and the upsert; the pane opens only on the same route, and a failure after a move toasts (still fenced)
			// and answers null instead of rethrowing. No await or fence moved.
			// Re-hashed: the createPaneController declaration it reaches records the pane heal's target in a plain let; no await or fence moved.
			quickCreateInColumn: { reviewed: '4116564f8f82', why: `${ENTRY}; answers null on a lost identity; the rethrow (null after a route move) is unfenced, deliberately. TASK-3601: the plan-limit refusal names its inline scope and blocked action (the call's arguments only), still under the catch arm's identityHeld. TASK-3423: the hash moved only because createPaneController, reached through openItemPane, lost its getPaneScrollTop dep (kit 3's snapshot() restores pane scroll now); no await, write or fence moved` },
			leaveSaveAll: {
				reviewed: '504ca34d9061',
				why: 'saveAllDrafts re-checks identityHeld after each create and answers identity_moved; runPendingNav is gated on its own identityHeld(epochAtEntry) return as well, so a no-draft Save all cannot run a pending navigation the NEW user set up (BUG-3238)',
			},
			// Re-reviewed: the same capture; after the same identity check it clears the title on the same route, else
			// drops the stored toolbar draft it submitted. No await or fence moved.
			quickCreate: { reviewed: 'f9c66e2d6d20', why: `${ENTRY}; the finally clears creatingNew only under the identity. TASK-3601: the plan-limit refusal names its inline scope and blocked action (the call's arguments only), still after the catch arm's identityHeld` },
			runBulkOn: { reviewed: '335fc5022cfb', why: `${ENTRY}, per chunk and after the delta sync; the Undo action re-checks at click time` },
			saveCurrentView: { reviewed: '661a1a581b7e', why: `${ENTRY}; the finally clears savingView only under the identity; the append is skipped when a reload already holds the view (TASK-3539)` },
			deleteView: { reviewed: 'a1d5ad2b3833', why: ENTRY },
		},
		nested: [
			// BUG-4377: re-reviewed. The rename arm's claim and goto are now one healRoute call; it runs after
			// pageIdentityHeld() and before any await, as the inline goto did.
			{ body: /event\.type === 'collection_updated'/, why: "SSE item events: pageIdentityHeld() at entry; the refresh arm checks collGen, the slug, then identityHeld(epochAtEntry) before its write", reviewed: 'c04e4963c0df' },
			{ body: /result\.workspace !== wsSlug/, why: 'sync results: pageIdentityHeld() at entry, identityHeld(epochAtEntry) after the progress refresh', reviewed: 'efc58e38f556' },
			{ body: /BODY_SEARCH_PAGE/, why: 'search timer, as an async function: identityHeld(epochAtSchedule) at fire time and after EVERY page of the search, with the query, route and archived-flag snapshots (TASK-2864) and the timer it fired under (a newer run of the effect supersedes it), on the success AND catch arms; one commit after the walk (BUG-3710); the cap flag commits beside the rank map under the same fence', reviewed: '1c21aad3bcc9' },
			{ body: /REORDER_READBACK_DELAYS_MS/, why: 'reorder read-back per card (BUG-3699/3700, landed or refused, moved into commitSortWrites): identityHeld(epochAtEntry) after every wait and after the read, before the upsert, which the scope epoch and the seq guard also fence; a failed read commits nothing and retries on the bounded schedule; a refused card always reads back, a landed one stops once a stamped row at or past its seq is held, and a read older than its write is retried; a read for a card a later reorder holds optimistically is not applied, over a stamped row the seq guard decides', reviewed: '7a4436c929c8' },
		],
		markup: [],
		continuations: [
			// BUG-4377: moved into healRoute, the one heal for the SSE, reorder and sync paths; same body.
			// BUG-5060: re-reviewed. When it releases renameNav it also records healStrand (the strand captured at
			// the claim), synchronously, under the same renameNav === target check.
			// BUG-5061: body unchanged; re-hashed because healRoute, which it covers, now hands a pending search
			// sync to the heal gate through holdSearchSyncForHeal (the same inline code, factored out).
			{ call: /replaceState: replace \}\)\)\.then\($/, body: /renameNav = null/, in: 'chatSurface.runAfterClose(…)', why: 'rename navigation outcome: when it did not commit (failed, or a guard cancelled it) clears renameNav only if it still holds this target; reports the outcome to the surface', reviewed: 'dce9ded3732f' },
			{ call: /plansProgress\(ws\)\.catch\($/, body: /./, why: 'refreshProgress fetch: a failure reads as none; commits nothing', reviewed: '5206cbede364' },
			{ call: /api\.views\.list\(ws, coll\)\.catch\($/, body: /./, why: 'loadCollection views fetch: a failure reads as none; commits nothing', reviewed: '9a62a28819a6' },
			{ call: /handleStatusChange\(item, value, 'priority'\)\.catch\($/, body: /./, why: 'card priority write (TASK-2214): the rejection was already toasted inside handleStatusChange, which fences its own commits; the catch commits nothing', reviewed: '8405d65b80af' },
			{ call: /api\.members\.list\(ws\)\.catch\($/, body: /./, why: 'loadCollection members fetch: a failure reads as none; commits nothing', reviewed: '8343521a5283' },
			{ call: /^setTimeout\($/, body: /BODY_SEARCH_PAGE/, why: 'search timer, as the deferred callback: the same unit as the nested row above', reviewed: '1c21aad3bcc9' },
			{ call: /^setTimeout\($/, body: /identityHeld\(epochAtSchedule\)\) return; bypassNavGuard/, why: 'leave-guard popstate reset: identityHeld(epochAtSchedule) before clearing bypassNavGuard. TASK-4315: the enclosing guard now returns first on a shallow navigation; the reset and its fence did not move', reviewed: 'd112d92b84d9' },
			{
				call: /^goto\(url\)\.finally\($/,
				body: /./,
				why: 'leave-guard goto reset: identityHeld(epochAtSchedule) before clearing bypassNavGuard, like its popstate sibling (BUG-3238)',
				reviewed: 'd112d92b84d9',
			},
			{ call: /^requestAnimationFrame\($/, body: /quickCreateInput/, in: 'openQuickCreate', why: FOCUS, reviewed: '972b02cb1dc6' },
			{ call: /^requestAnimationFrame\($/, body: /searchInputEl/, in: 'uiStore.registerCollectionSearch(…)', why: FOCUS, reviewed: '525c696950d3' },
			{ call: /^Promise\.all\(retries\)\.then\($/, body: /metaFromCache \|\| indexError/, why: 'connection-recovery outcome (BUG-3554): reads the route and the error flags and commits nothing; a follow-up calls the listener again, which reads the current user and captures the current identity', reviewed: 'bdda0c25540e' },
			// TASK-2232: the search box's debounced URL sync.
			{ call: /^setTimeout\($/, body: /searchUrlSyncTimer = undefined/, in: 'scheduleSearchUrlSync', why: 'search URL sync: identityHeld(epochAtSchedule), then the workspace and collection it was scheduled for, before updateUrlFilters', reviewed: 'cee57a658c90' },
			// BUG-5059: body unchanged; re-hashed because the createPaneController declaration it reaches gained the trackRenameHeal dep (a synchronous call into renameHeal.track); no await or fence moved.
			// BUG-5061: body unchanged; re-hashed because that declaration gained the healSearch dep (a pure read) and its trackRenameHeal callback now also calls holdSearchSyncForHeal (synchronous); no await or fence moved.
			// Re-hashed: the createPaneController declaration it reaches records the pane heal's target in a plain let; no await or fence moved.
			{ call: /^setTimeout\($/, body: /\bfollow\(\)/, in: 'schedulePaneFollow', why: 'pane follow: identityHeld(epochAtSchedule) after clearing its own timer handle, then the ref and depth, before opening the pane; a follow that opens nothing (or that the controller would drop, paneNavInFlight) clears pendingFollow behind the fence; one that navigates arms a settle timer on the same handle (so cancelPaneFollow clears it), itself fenced by identityHeld, that drops a target still pending after PANE_FOLLOW_SETTLE_MS (BUG-3204)', reviewed: '24e6f246d3c9' },
			// BUG-5059: body unchanged; re-hashed because the createPaneController declaration it reaches gained the trackRenameHeal dep (a synchronous call into renameHeal.track); no await or fence moved.
			// BUG-5061: body unchanged; re-hashed because that declaration gained the healSearch dep (a pure read) and its trackRenameHeal callback now also calls holdSearchSyncForHeal (synchronous); no await or fence moved.
			// Re-hashed: the createPaneController declaration it reaches records the pane heal's target in a plain let; no await or fence moved.
			{ call: /^setTimeout\($/, body: /pendingFollow === issued/, in: 'setTimeout(…)', why: 'pane follow settle check (BUG-3204): identityHeld(epochAtSchedule) first, then clears pendingFollow only if it is still the target this follow issued', reviewed: '670fa14429f7' },
			{ call: /^requestAnimationFrame\($/, body: /./, in: 'scrollFocusedIntoView', why: 'scrolls the focused row into view; writes no state', reviewed: '0cb35a902c5e' },
			{ call: /^requestAnimationFrame\($/, body: /saveViewInput/, in: 'openSaveView', why: FOCUS, reviewed: '05df866d1a2e' },
		],
		helpers: {
			buildViewConfig: '90342cdbc28b',
			cancelPaneFollow: '95ae6c0fb20b',
			captureIdentity: '42da83decb43',
			captureReturnFocus: 'f97edb43de71',
			clearActiveView: 'e083431f7f1a',
			defaultViewKey: '538c4231d0be',
			// TASK-4315: pure key for a deferred write; reads page.url, writes nothing.
			filtersWriteKey: '17c408771030',
			fieldLabelFor: '833e9f92905f',
			formatLabel: 'a65fe92ea9fc',
			// TASK-4315: pure read (query string a heal carries); reads page.url and local state, writes nothing.
			healSearch: 'aca5f58a85b7',
			// BUG-4377: the one rename heal. Synchronous: claims renameNav, then hands the navigation to
			// chatSurface.runAfterClose; its outcome continuation is the continuation row above. Callers fence
			// before calling it; it adds no await of its own.
			// BUG-5060: re-reviewed. It also clears healStrand at the claim and captures the strand it would
			// record (the collection id and the route slug), synchronously; the record is written by its outcome continuation.
			// BUG-5061: re-reviewed. Its inline pending-search hand-off is now the holdSearchSyncForHeal call; same behaviour.
			healRoute: '949e67721c7b',
			// BUG-5061: synchronous. Clears a pending debounced search sync and hands it to holdWriteForHeal, which
			// fences the held write itself. Called by healRoute and the pane controller's trackRenameHeal.
			holdSearchSyncForHeal: 'b0a10981745e',
			// BUG-4378: holds a filter/search write behind an in-flight heal. The held write re-checks
			// identityHeld(epochAtHold), the workspace and the collection before it runs updateUrlFilters.
			holdWriteForHeal: '4b0b693bdb4f',
			identityHeld: '94361e20f138',
			// TASK-3423 rebase: re-reviewed; only kit 3 API swaps reach it (page.url.href, goto reset:false), no await or fence moved.
			// BUG-5059: body unchanged; re-hashed because the createPaneController declaration it reaches gained the trackRenameHeal dep (a synchronous call into renameHeal.track); no await or fence moved.
			// BUG-5061: body unchanged; re-hashed because that declaration gained the healSearch dep (a pure read) and its trackRenameHeal callback now also calls holdSearchSyncForHeal (synchronous); no await or fence moved.
			// Re-hashed: the createPaneController declaration it reaches records the pane heal's target in a plain let; no await or fence moved.
			installPaneTestHook: 'c695edadf083',
			// TASK-4240: re-reviewed; the calendar_date/calendar_end branch now calls the synchronous applyCalendarUrlParam (empty value ignored). No await, fence or state write moved.
			loadUrlFilters: 'aa39dfdd9069',
			// TASK-4315: the query updateUrlFilters writes, factored out; pure read of local state and page.url.
			liveFilterQuery: '8c16e5428f5b',
			pageIdentityHeld: '536611ba750d',
			runPendingNav: 'dfb7329e4a5e',
			// TASK-4240: body unchanged; re-hashed by the paneUrlParams import line it names (applyCalendarUrlParam added). No await or fence moved.
			// TASK-4315: re-reviewed. It now holds itself behind chatSurface.deferPageWrite while Chat is open (the entry
			// carries its own authStore.identityFence(), checked when it runs), and its query comes from liveFilterQuery().
			// No await, commit or fence of this page moved.
			// BUG-4378: re-reviewed. After the Chat hold it now also holds behind an in-flight rename heal
			// (holdWriteForHeal, which fences the held write itself). No await, commit or fence moved.
			// BUG-5059: body unchanged; re-hashed because the createPaneController declaration it reaches gained the trackRenameHeal dep (a synchronous call into renameHeal.track); no await or fence moved.
			// BUG-5061: body unchanged; re-hashed because that declaration gained the healSearch dep (a pure read) and its trackRenameHeal callback now also calls holdSearchSyncForHeal (synchronous); no await or fence moved.
			// Re-hashed: the createPaneController declaration it reaches records the pane heal's target in a plain let; no await or fence moved.
			updateUrlFilters: 'db1c20295cb8',
			// Re-reviewed: it now skips the write unless canPersistWorkspace (a pure, synchronous read) allows it. No await, commit or fence moved.
			writeDefaultViewId: 'b084f044b027',
		},
		// TASK-3423: the restore-skip release used to be handed to
		// queueMicrotask; it is now called from beforeNavigate, so no
		// identifier is passed to a scheduler here.
		identifierCallbacks: [],
	},
	mutants: [
		{
			cls: 1,
			what: 'a commit between the view create and its check',
			old: '\t\t\tif (!identityHeld(epochAtEntry)) return;\n\t\t\t// A reload that read after the create may already hold it (TASK-3539).\n\t\t\tif (!savedViews.some((v) => v.id === view.id)) savedViews = [...savedViews, view];\n',
			new: '\t\t\tsaveViewOpen = false;\n\t\t\tif (!identityHeld(epochAtEntry)) return;\n\t\t\t// A reload that read after the create may already hold it (TASK-3539).\n\t\t\tif (!savedViews.some((v) => v.id === view.id)) savedViews = [...savedViews, view];\n',
			names: 'saveCurrentView()',
		},
		{
			cls: 2,
			what: 'an async object method at component level',
			old: '\tasync function leaveSaveAll() {\n',
			new: '\tconst extra = { async run() { await Promise.resolve(); savingDrafts = false; } };\n\tasync function leaveSaveAll() {\n',
			names: 'nested async function',
		},
		{
			cls: 3,
			what: "createNewItem's navigation loses its check while its failure arm keeps one",
			old: '\t\t\tif (!identityHeld(epochAtEntry)) return;\n\t\t\tif (ws === wsSlug && coll === collSlug) {\n',
			new: '\t\t\tif (ws === wsSlug && coll === collSlug) {\n',
			names: 'createNewItem()',
		},
		{
			cls: 3,
			what: 'the popstate reset loses its check while nothing else changes',
			old: '\t\t\t\t\tif (!identityHeld(epochAtSchedule)) return;\n\t\t\t\t\tbypassNavGuard = false;\n\t\t\t\t}, 0);\n',
			new: '\t\t\t\t\tbypassNavGuard = false;\n\t\t\t\t}, 0);\n',
			names: 'leave-guard popstate reset',
		},
		{
			cls: 3,
			what: 'the goto reset loses its check while nothing else changes',
			old: '\t\t\t\t\tif (!identityHeld(epochAtSchedule)) return;\n\t\t\t\t\tbypassNavGuard = false;\n\t\t\t\t});\n',
			new: '\t\t\t\t\tbypassNavGuard = false;\n\t\t\t\t});\n',
			names: 'leave-guard goto reset',
		},
		{
			cls: 4,
			what: 'pageIdentityHeld keeps its name and stops comparing',
			old: '\t\treturn authStore.identityEpoch === identityEpochAtLoad;\n',
			new: '\t\treturn authStore.identityEpoch === authStore.identityEpoch;\n',
			names: 'helper pageIdentityHeld()',
		},
		{
			cls: 4,
			what: 'runPendingNav, reached from leaveSaveAll, starts writing state its caller does not fence',
			old: '\t\tconst act = pendingNav;\n',
			new: '\t\tconst act = pendingNav;\n\t\tsavingDrafts = false;\n',
			names: 'helper runPendingNav()',
		},
		{
			cls: 5,
			what: "the rename heal's identity return is made conditional on something that never holds",
			old: '\t\t\tif (!identityHeld(epochAtEntry)) return;\n\t\t\tif (collection?.id !== baseId) return;\n',
			new: "\t\t\tif (!identityHeld(epochAtEntry) && baseId === '') return;\n\t\t\tif (collection?.id !== baseId) return;\n",
			names: 'reconcileRouteCollectionSlug()',
		},
	],
	control: { old: '<script lang="ts">\n', new: '<script lang="ts">\n\tconst controlUnused = 0;\n' },
});
