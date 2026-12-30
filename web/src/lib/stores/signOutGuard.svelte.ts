// Signing out with unsaved edits asks first (BUG-3571).
//
// An open item registers what it would lose: `atRisk()` is true while it holds
// edits the server may not have (the collab provider's editsAtRiskOnClose, or a
// dirty raw editor), and `discard()` makes it drop them for good. Every
// sign-out control awaits `confirmSignOut()` before logging out.
//
// Confirming is the user choosing to discard: the item drops its text and
// keeps nothing (no kept draft, no unload save, no second prompt), because
// the identity change and the unload that follow the logout would otherwise
// ask again and save or keep the text on a shared machine.
//
// Part 2: any explicit sign-out also purges every draft this browser kept for
// the user (refusedRawDraft), on every item, not only the open ones: kept
// drafts now include text kept when the user was signed out under it, and an
// explicit sign-out leaves nothing of theirs on the device.
import { purgeItemHistory } from './itemHistoryStorage';
import { setSigningOut } from './sessionExpiryKeep.ts';
import { purgeAll, unsealChatRecords } from '#lib/chat/chatRecords.ts';
import { confirmDialog } from './confirmDialog.svelte';
import { authStore } from './auth.svelte';
import { purgeRefusedRawDraftsForUser } from '#lib/items/refusedRawDraft.ts';

export interface SignOutGuardSource {
	atRisk: () => boolean;
	discard: () => void;
}

const sources = new Set<SignOutGuardSource>();

// Set once the user confirms signing out over at-risk edits, until the page
// navigates away. Open items read it to stand down every save, keep and
// prompt while the identity is cleared and during that navigation. A logout
// that fails resets it (signOutFailed), so an aborted sign-out does not leave
// items unable to save.
let discarding = false;

/** Whether a confirmed sign-out discard is under way. */
export function signOutDiscarding(): boolean {
	return discarding;
}

/** The logout after a confirm failed: items save normally again. */
export function signOutFailed(): void {
	unsealChatRecords();
	discarding = false;
	setSigningOut(false);
}

/**
 * A sign-out that stays in this tab is done: the signed-in pages are gone, so
 * the next user's items save, and a 401 means an expired session again. A hard
 * navigation needs no call; it drops both flags with the document.
 */
export function signOutFinished(): void {
	discarding = false;
	setSigningOut(false);
}

/**
 * Run a sign-out's logout. One that rejects resets the discard before the
 * error goes on to the caller, so an aborted sign-out never leaves an open
 * item unable to save or prompt (#2041). Every sign-out
 * control logs out through this; the wiring test holds them to it.
 *
 * One that succeeds clears the identity here, before the caller navigates, so
 * every control drops the user's stored state and a failed one drops none of
 * it (TASK-5430). Only a rejected logout rejects: by the cleanup the session
 * has ended, so a throw there is logged.
 */
export async function signOutLogout<T>(logout: () => Promise<T>): Promise<T> {
	let result: T;
	setSigningOut(true);
	try {
		result = await logout();
	} catch (err) {
		signOutFailed();
		throw err;
	}
	try {
		purgeItemHistory();
		authStore.clear();
	} catch (err) {
		console.error('sign-out cleanup failed', err);
	}
	return result;
}

/** Register an open item; the returned function unregisters it. */
export function registerSignOutGuard(source: SignOutGuardSource): () => void {
	sources.add(source);
	return () => {
		sources.delete(source);
	};
}

/**
 * Whether signing out may go ahead. Asks only when an open item holds edits
 * at risk; Cancel is the dialog's default. On a confirm every at-risk item
 * discards its edits before this answers true, and whenever it answers true
 * the user's kept drafts are purged (part 2).
 */
export async function confirmSignOut(): Promise<boolean> {
	const atRisk = [...sources].filter((s) => s.atRisk());
	if (atRisk.length === 0) {
		purgeRefusedRawDraftsForUser(authStore.userId);
		purgeAll();
		return true;
	}
	const ok = await confirmDialog.request({
		title: 'Sign out and discard unsaved edits?',
		message:
			"An open item has edits that haven't reached the server yet. Signing out discards them, and nothing is kept on this device.",
		confirmLabel: 'Sign out and discard',
		danger: true,
		cancelLabel: 'Stay signed in',
	});
	if (ok) {
		// Discard what is at risk NOW as well as what was when the dialog
		// opened (#2041). The dialog is modal, so a
		// source can only have changed through work already in flight; one
		// that became at risk meanwhile would otherwise have its saves stood
		// down below without being discarded. Suppressed equals discarded.
		const confirmed = new Set([...atRisk, ...[...sources].filter((s) => s.atRisk())]);
		discarding = true;
		for (const s of confirmed) s.discard();
		purgeRefusedRawDraftsForUser(authStore.userId);
		purgeAll();
	}
	return ok;
}
