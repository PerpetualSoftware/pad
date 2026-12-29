// The workspace settings page's identity gate (TASK-3097): its async units and
// deferred callbacks, tabled with the hash of the code each was reviewed on.
// `identityGateSuite` says what the gate refuses and why.
// `settingsIdentityFence.test.ts` beside this keeps the site pins the gate
// does not cover, and `settingsIdentityFence.svelte.test.ts` owns the
// semantics on a mount.
import { identityGateSuite } from '../../../../test/identityGateSuite';

const ENTRY = 'identityHeld(epochAtEntry) after each await, on both arms';
const TIMER = 'resets the status 2s later, only if identityHeld(epochAtEntry) still holds';

identityGateSuite({
	surface: 'settings',
	source: new URL('./+page.svelte', import.meta.url),
	table: {
		asyncFunctions: {
			refreshCollections: { reviewed: '9d69646b8133', why: 'collectionsGen and the workspace, then identityHeld(epochAtEntry), before the commit on both arms. TASK-5300: the list is written through commitCollections; a failure records collectionsError behind the same checks, and only while no list has been read' },
			retryCollections: { reviewed: '3b9565c79723', why: 'TASK-5300: refreshCollections fences its own commit; the busy flag is cleared only by the latest retry (collectionsRetry, which the page reset effect bumps) and only while identityHeld(epochAtEntry)' },
			loadMembers: { reviewed: 'f57cefe182a3', why: "TASK-5300: the members read load() used to hold, with the same writes on both arms. membersGen (bumped by every read, by the page reset effect and by an invite's reload) and the caller's own fence (current()) are checked after the await, before any write on either arm; load() hands in its loadGen check, retryMembers() its identity and workspace" },
			retryMembers: { reviewed: '8eb5e4a7362c', why: 'TASK-5300: the epoch and workspace captured at entry are the fence loadMembers checks before it writes; the busy flag is cleared only while this read is still the latest (membersGen). With no membership held it also starts setCurrent for the page workspace, which fences its own writes' },
			load: {
				reviewed: '6f727cf53655',
				why: 'loadGen after each await (collectionsGen too for the collections write). It has no identity check, and it re-stamps identityEpochAtLoad BEFORE its awaits, where roles and library re-stamp after the data lands. The advisory list on TASK-3097 carries that. BUG-3260: it no longer writes the name or context (an effect seeds them from the settled store), so it commits strictly less than before. TASK-3413 U9c: the members apps list is written beside members, behind the same loadGen check. TASK-2203: the members failure arm empties the lists and records membersError, behind the same loadGen check; membersError is cleared at entry, before any await. BUG-4343: the members success arm writes invitations through applyInvitations (which may drop the retained join link), behind the same loadGen check; the failure arm still empties the list directly and keeps the link. TASK-5300: the members read moved to loadMembers, which checks the same loadGen condition through current(); the collections read has its own try, whose failure arm records collectionsError behind the loadGen and collectionsGen checks and only while no list has been read',
			},
			saveName: { reviewed: 'd3d21dab8cb8', why: `${ENTRY}; the finally clears the button's own busy flag unfenced, on purpose. TASK-5426: every write also requires the page visit it started in (pageVisit, which the page reset effect bumps); the finally clears the busy flag only for that visit, because the reset already cleared it for the next one. BUG-5568: the shared-store applyUpdate is behind the identity check alone, before the visit check, so a late answer still reaches the workspace list; it never selects a workspace` },
			saveContext: { reviewed: '661d17210bc2', why: `${ENTRY}, including between the update and the first shared-store write; the finally clears its own busy flag. TASK-5426: the shared-store setCurrent also requires the URL to still name the workspace saved (reqWs); the page writes after it, the failure arm and the busy flag require the page visit it started in. BUG-5568: that first write is applyUpdate, behind the identity check alone, so a late answer still reaches the workspace list; it never selects a workspace, and setCurrent follows it with no await between` },
			handleCollectionCreated: { reviewed: 'c180f196f815', why: 'identityHeld(epochAtEntry) after refreshCollections, which fences its own commit. TASK-5426: then the page visit it started in, before the store reload and closing the dialog' },
			handleCollectionUpdated: { reviewed: 'f89373ad4946', why: 'identityHeld(epochAtEntry) after refreshCollections, which fences its own commit. TASK-5426: then the page visit it started in, before the store reload' },
			handleInvite: {
				reviewed: '86c6c9408cd2',
				why: `${ENTRY}, before the clipboard write as well as the page commits; the finally clears its own busy flag. BUG-4335: the clipboard result (including rejection mapped to false) is awaited and fenced before the message changes; the workspace the invite was made for (reqWs) is captured at entry and compared to the live one after the invite, after the reload, after the clipboard and in the catch arm, because the route component is reused across workspaces and the join link is a secret; the clipboard write starts straight after the invite response (the browser's user-gesture window is short) and the members reload, in its own try so a failed reload cannot rewrite the outcome of a created invitation, runs beside it; the busy flag is released before the wait on the write, and every continuation (after the invite, after the reload, after the write, and both catch arms) also requires that this invite has not been retired or superseded (mySeq against inviteSeq, which the page reset effect bumps), so a late response of an invite started under a previous user or workspace writes nothing, even after returning to the same workspace, and a slow prompt holds neither the list nor the form; the members apps list still follows the reload's identity check. TASK-3601: the plan-limit refusal now names its inline scope and the blocked action, a change to the call's arguments only, still after the catch arm's check. BUG-4343: the reload writes invitations through applyInvitations after its identity check, and the clipboard outcome also requires the retained link to still be the one this call assigned (cancelled or reconciled away: no outcome). TASK-5300: after its checks, the successful reload also bumps membersGen and clears membersError and membersLoading, so an older retry writes nothing over it; the invite response does the same to membersGen and membersLoading, after its own checks, so a list read before the invite cannot drop its join link`,
			},
			handleCopyInvitation: { reviewed: 'e4918c130ae5', why: 'BUG-4335: pageIdentityHeld before reading the retained link; an entry epoch, the entry workspace and pageIdentityHeld after the clipboard await, before either toast, including rejected copies' },
			handleRemoveMember: { reviewed: 'b7f48ed7ba7f', why: `${ENTRY}. TASK-2190: the failure toast reads the server's reason through memberChangeFailure, after the check. TASK-3543: epoch and workspace captured before the confirm dialog's await and re-checked after it. TASK-5426: both arms after the request also require the workspace it was made for` },
			// TASK-5131: re-reviewed; only the invitation-canceled toast text changed (spelling).
			handleCancelInvitation: { reviewed: '32b8e4070a11', why: `${ENTRY}. BUG-4335: the whole continuation (list filter, retained-link clear, toast) runs only while the identity holds and the page is still the workspace the cancel was made for, on both arms; only the matching retained link is cleared. TASK-3543: epoch and workspace captured before the confirm dialog's await and re-checked after it` },
			handleChangeRole: { reviewed: 'e277a5608859', why: `${ENTRY}. TASK-2190: the failure arm reverts the select and toasts the server's reason only after the check. TASK-3543: epoch and workspace captured before the confirm dialog's await and re-checked after it; a No reverts the select only while the page is still the one asked about. TASK-5426: both arms after the request also require the workspace it was made for` },
			loadAccessPanel: { reviewed: '723c9f1185da', why: `${ENTRY}; the finally clears the panel's loading flag. BUG-3698: both arms also require accessPanelHeld (the panel generation, member and workspace the read was made for), and the finally clears loading only for the current generation` },
			saveCollectionAccess: { reviewed: 'b1766f2304c6', why: `${ENTRY}, the revert included; the finally clears its own busy flag. BUG-3698: the toast follows the identity check, and the form refresh and the revert also require accessPanelHeld, so they never land in another member's panel` },
			handleDeleteWorkspace: {
				reviewed: 'af9709bf5b0f',
				why: 'identityHeld(epochAtDelete) after the delete on both arms; the Undo callback it hands the global toast compares the epoch at click time against the one captured at delete time; navigation now lands at the root workspace list, with both identity checks unchanged',
			},
			startExport: { reviewed: 'e959d70913a2', why: `TASK-4845: pageIdentityHeld() at entry (the button may be from a page rendered for the previous identity), then the entry epoch, the entry workspace and exportSeq (bumped by the page reset effect, by Cancel and by every new click) after the preflight await on both arms, before the download link is clicked or the message is written; the finally releases the busy flag only for the latest click. The preflight takes this click's AbortController, which a new click, Cancel and the page reset abort; a cancelled preflight's rejection is retired by the same exportSeq check, so it writes no message and clicks no link` },
			undoDeleteWorkspace: { reviewed: '45211f490f46', why: "identityHeld(epochAtDelete), the caller's delete-time epoch, after the restore on both arms" },
		},
		nested: [],
		markup: [
			{ body: /copyToClipboard\(url\)/, why: 'Copy invite link: pageIdentityHeld() before reading the invitation, the workspace captured then, and pageIdentityHeld() plus the same workspace again before the toast', reviewed: '16187474b17b' },
		],
		continuations: [
			{ call: /\.catch\($/, body: /\(\) => false/, in: 'handleInvite', why: 'BUG-4335: maps clipboard rejection to false without committing state; the awaiting caller checks its captured identity', reviewed: 'fcf3ceaa9692' },
			{ call: /\.catch\($/, body: /\(\) => false/, in: 'handleCopyInvitation', why: 'BUG-4335: maps retry rejection to false without committing state; the awaiting caller checks its captured identity and page identity', reviewed: '2af5dcbd8aa9' },
			{ call: /^setTimeout\($/, body: /nameStatus = 'idle'/, in: 'saveName', why: `saveName status timer: ${TIMER}, and only for the page visit it was set in (TASK-5426)`, reviewed: '9593887d3489' },
			{ call: /^setTimeout\($/, body: /contextStatus = 'idle'/, in: 'saveContext', why: `saveContext status timer: ${TIMER}, and only for the page visit it was set in (TASK-5426)`, reviewed: '7203eb5ab66f' },
		],
		helpers: {
			accessPanelHeld: '36ce53c8d29c',
			applyInvitations: '7294589db799',
			captureIdentity: '42da83decb43',
			commitCollections: 'f77bda8cdfcc',
			formatContextEditor: '876cf02f288b',
			identityHeld: '94361e20f138',
			memberChangeFailure: 'a14fb8f9b2c7',
			pageIdentityHeld: '536611ba750d',
			setAccessPanel: '3de492ec3c5f',
			stripContextFromSettings: 'd5d9344d94a3',
		},
		identifierCallbacks: [],
	},
	mutants: [
		{
			cls: 3,
			what: 'the invitation clipboard completion loses its own identity check',
			old: '\t\t\t\tconst ok = await copying;\n\t\t\t\tif (!identityHeld(epochAtEntry) || wsSlug !== reqWs || mySeq !== inviteSeq) return;\n',
			new: '\t\t\t\tconst ok = await copying;\n',
			names: 'handleInvite()',
		},
		{
			cls: 1,
			what: 'a commit between the role update and its check',
			old: '\t\t\tawait api.members.updateRole(reqWs, userId, newRole);\n',
			new: '\t\t\tawait api.members.updateRole(reqWs, userId, newRole);\n\t\t\tmembers = [];\n',
			names: 'handleChangeRole()',
		},
		{
			cls: 2,
			what: 'an async object method at component level',
			old: '\tasync function saveName() {\n',
			new: '\tconst extra = { async run() { await Promise.resolve(); members = []; } };\n\tasync function saveName() {\n',
			names: 'nested async function',
		},
		{
			cls: 3,
			what: "saveContext's check between its two awaits is dropped while the one after the second stays",
			old: '\t\t\tif (!identityHeld(epochAtEntry)) return;\n\t\t\tworkspaceStore.applyUpdate(updated);\n\t\t\t// The list takes',
			new: '\t\t\tworkspaceStore.applyUpdate(updated);\n\t\t\t// The list takes',
			names: 'saveContext()',
		},
		{
			cls: 3,
			what: "the Undo callback loses its click-time check while the handler's own checks stay",
			old: '\t\t\t\t\tif (authStore.identityEpoch !== epochAtDelete) return;\n',
			new: '',
			names: 'handleDeleteWorkspace()',
		},
		{
			cls: 4,
			what: 'identityHeld keeps its name and stops comparing',
			old: '\t\treturn authStore.identityEpoch === captured;\n',
			new: '\t\treturn authStore.identityEpoch === authStore.identityEpoch;\n',
			names: 'helper identityHeld()',
		},
		{
			cls: 5,
			what: "the Copy invite link handler's second check is made conditional on something that never holds",
			old: "if (!pageIdentityHeld() || wsSlug !== reqWs) return; toastStore.show(ok ? 'Link copied'",
			new: "if ((!pageIdentityHeld() || wsSlug !== reqWs) && url === '') return; toastStore.show(ok ? 'Link copied'",
			names: 'in markup',
		},
	],
	control: { old: '<script lang="ts">\n', new: '<script lang="ts">\n\tconst controlUnused = 0;\n' },
});
