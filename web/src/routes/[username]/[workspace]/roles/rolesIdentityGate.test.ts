// The roles board's identity gate (TASK-3097): its async units and deferred
// callbacks, tabled with the hash of the code each was reviewed on.
// `identityGateSuite` says what the gate refuses and why.
// `rolesIdentityFence.test.ts` beside this keeps the site pins the gate does
// not cover, and `rolesIdentityFence.svelte.test.ts` owns the semantics on a
// mount.
import { identityGateSuite } from '../../../../test/identityGateSuite';

const PAGE_AND_ENTRY = 'pageIdentityHeld() before the write (its inputs came from the loaded board), then identityHeld(epochAtEntry) after each await';

identityGateSuite({
	surface: 'roles',
	source: new URL('./+page.svelte', import.meta.url),
	table: {
		asyncFunctions: {
			submitNewItem: { reviewed: 'e38fcb124766', why: `${PAGE_AND_ENTRY}; the finally clears newItemSaving only under the identity` },
			// TASK-2204: the failure toast sits after the identity
			// check, beside the recovery reload it explains.
			handleLaneDrop: { reviewed: '910c9c8b7ce1', why: `${PAGE_AND_ENTRY}, including before the recovery reload and its toast` },
			handleDndFinalize: {
				// BUG-3259: the lane renumber is planned around
				// view-only cards (planLaneOrder), and its no-room toast and the
				// empty-batch return both sit after the identity check that guards
				// the optimistic commit. A refused batch reloads the board, after
				// an identity check, as the role write's recovery does.
				// TASK-2204: both recovery reloads now toast, after the same checks.
				// TASK-3525: the plan is also handed the dragged card's id (a
				// synchronous planner argument); no await or check moved.
				reviewed: '9ca8777bf22e',
				why: `${PAGE_AND_ENTRY}; the identity check sits BEFORE the role write, because that write carries currentUserId; a lost-identity exit writes no shared interaction state`,
			},
			loadData: {
				// BUG-3701: fetches the workspace captured at
				// entry, and stamps workspaceAtLoad beside identityEpochAtLoad on
				// both arms; no await or check moved.
				// TASK-5299: the failure arm also records whether the error was a
				// refusal, in a plain flag, after both checks; no await or check moved.
				reviewed: '28f3d2b3753d',
				why: 'identityHeld(epochAtEntry) then loadGen on both arms before any commit; re-stamps identityEpochAtLoad and workspaceAtLoad only after the data they vouch for; the finally clears loading on loadGen alone, deliberately (#1378)',
			},
			saveRole: { reviewed: 'bf185fff5dc0', why: `${PAGE_AND_ENTRY}, per branch; the failure toast (TASK-2204) after the check` },
			deleteRole: { reviewed: '320b5e31d662', why: `${PAGE_AND_ENTRY}; the failure toast (TASK-2204) after the check. TASK-3543: entry, board and role captured before the confirm dialog's await, and all re-checked after it` },
		},
		nested: [],
		markup: [],
		continuations: [
			{
				call: /^requestAnimationFrame\($/,
				body: /newItemTitleInput\?\.focus\(\)/,
				in: 'selectCollection',
				why: 'focuses the new-item title input the same click rendered; a DOM focus, no page state',
				reviewed: '1e51a12a4711',
			},
		],
		helpers: {
			captureIdentity: '42da83decb43',
			closeModal: 'e68053ba253f',
			closeNewItem: 'e727373f20df',
			failureToast: 'b38bd5812b7f', // TASK-2204: toasts only while the page shows the write's workspace; called after the identity checks
			identityHeld: '94361e20f138',
			laneKey: 'cc9515dd30a7',
			pageIdentityHeld: '244b13d868f4', // BUG-3701: also requires the board's workspace to be the route's
		},
		identifierCallbacks: [],
	},
	mutants: [
		{
			cls: 1,
			what: "the role write moves ahead of its identity check, so it carries a stale currentUserId",
			old: '\t\t\t\t\tif (!identityHeld(epochAtEntry)) return;\n\t\t\t\t\tawait api.items.update(wsSlug, originalItem.id, update);\n',
			new: '\t\t\t\t\tawait api.items.update(wsSlug, originalItem.id, update);\n\t\t\t\t\tif (!identityHeld(epochAtEntry)) return;\n',
			names: 'handleDndFinalize()',
		},
		{
			cls: 2,
			what: 'the rAF focus callback becomes async',
			old: '\t\trequestAnimationFrame(() => {\n',
			new: '\t\trequestAnimationFrame(async () => {\n',
			names: 'new-item title input',
		},
		{
			cls: 3,
			what: "deleteRole's success arm loses its check while its failure arm keeps one",
			old: '\t\t\tawait api.agentRoles.delete(wsSlug, roleId);\n\t\t\tif (!identityHeld(epochAtEntry)) return;\n',
			new: '\t\t\tawait api.agentRoles.delete(wsSlug, roleId);\n',
			names: 'deleteRole()',
		},
		{
			cls: 4,
			what: 'closeModal, reached from three handlers, starts writing state their fences do not cover',
			old: '\tfunction closeModal() {\n',
			new: '\tfunction closeModal() {\n\t\tcurrentUserId = \'\';\n',
			names: 'helper closeModal()',
		},
		{
			cls: 4,
			what: 'pageIdentityHeld keeps its name and stops comparing',
			old: '\t\treturn authStore.identityEpoch === identityEpochAtLoad && workspaceAtLoad === wsSlug;\n',
			new: '\t\treturn authStore.identityEpoch === authStore.identityEpoch && workspaceAtLoad === wsSlug;\n',
			names: 'helper pageIdentityHeld()',
		},
		{
			cls: 5,
			what: "loadData's generation return is made conditional on something that never holds",
			old: '\t\t\tif (myLoad !== loadGen) return;\n\t\t\tlanes = boardResult.lanes;\n',
			new: '\t\t\tif (myLoad !== loadGen && boardResult === null) return;\n\t\t\tlanes = boardResult.lanes;\n',
			names: 'loadData()',
		},
	],
	control: { old: '<script lang="ts">\n', new: '<script lang="ts">\n\tconst controlUnused = 0;\n' },
});
