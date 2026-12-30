import { describe, it, expect, vi, beforeEach } from 'vitest';

const clearIdentity = vi.hoisted(() => vi.fn());
vi.mock('./auth.svelte', () => ({
	authStore: { onIdentityChange: () => () => {}, userId: 'u1', clear: clearIdentity },
}));

const { confirmDialog } = await import('./confirmDialog.svelte');
const { registerSignOutGuard, confirmSignOut, signOutDiscarding, signOutFailed, signOutLogout } = await import('./signOutGuard.svelte');
const { isSigningOut } = await import('./sessionExpiryKeep.ts');
const { keepRefusedRawDraft, readRefusedRawDraft } = await import('#lib/items/refusedRawDraft.ts');

// BUG-3571: signing out asks first while an open item holds at-risk edits;
// a confirm discards them and keeps nothing; Cancel (the default) keeps all.
describe('BUG-3571: confirmSignOut', () => {
	beforeEach(() => {
		signOutFailed();
		confirmDialog.abandonAll();
	});

	it('nothing at risk: no question, and signing out goes ahead', async () => {
		const discard = vi.fn();
		const off = registerSignOutGuard({ atRisk: () => false, discard });
		await expect(confirmSignOut()).resolves.toBe(true);
		expect(confirmDialog.active).toBeNull();
		expect(discard).not.toHaveBeenCalled();
		expect(signOutDiscarding()).toBe(false);
		off();
	});

	it('at risk, Cancel: stays signed in and discards nothing', async () => {
		const discard = vi.fn();
		const off = registerSignOutGuard({ atRisk: () => true, discard });
		const answer = confirmSignOut();
		expect(confirmDialog.active?.confirmLabel).toBe('Sign out and discard');
		confirmDialog.cancel();
		await expect(answer).resolves.toBe(false);
		expect(discard).not.toHaveBeenCalled();
		expect(signOutDiscarding()).toBe(false);
		off();
	});

	it('at risk, confirm: every at-risk item discards, and items stand down', async () => {
		const risky = vi.fn();
		const clean = vi.fn();
		const offA = registerSignOutGuard({ atRisk: () => true, discard: risky });
		const offB = registerSignOutGuard({ atRisk: () => false, discard: clean });
		const answer = confirmSignOut();
		confirmDialog.confirm();
		await expect(answer).resolves.toBe(true);
		expect(risky).toHaveBeenCalledOnce();
		expect(clean).not.toHaveBeenCalled();
		expect(signOutDiscarding()).toBe(true);
		offA();
		offB();
	});

	it('a failed logout resets the discard, so items save again', async () => {
		const off = registerSignOutGuard({ atRisk: () => true, discard: () => {} });
		const answer = confirmSignOut();
		confirmDialog.confirm();
		await answer;
		signOutFailed();
		expect(signOutDiscarding()).toBe(false);
		off();
	});

	// #2041, (a): a logout that rejects must not leave
	// items stood down. Every control logs out through signOutLogout.
	it('a rejected logout through signOutLogout resets the discard and rethrows', async () => {
		const off = registerSignOutGuard({ atRisk: () => true, discard: () => {} });
		const answer = confirmSignOut();
		confirmDialog.confirm();
		await answer;
		expect(signOutDiscarding(), 'PREMISE: the confirm stood items down').toBe(true);
		await expect(signOutLogout(() => Promise.reject(new Error('offline')))).rejects.toThrow('offline');
		// The open item's teardown flush and unload prompt read this: false
		// means a later edit flushes and prompts as usual.
		expect(signOutDiscarding()).toBe(false);
		off();
	});

	it('a logout that succeeds keeps the discard for the navigation away', async () => {
		const off = registerSignOutGuard({ atRisk: () => true, discard: () => {} });
		const answer = confirmSignOut();
		confirmDialog.confirm();
		await answer;
		await expect(signOutLogout(async () => 'ok')).resolves.toBe('ok');
		expect(signOutDiscarding()).toBe(true);
		off();
	});

	// TASK-5430: the identity goes with the session, and only with it.
	it('signOutLogout clears the identity once logout succeeds, and not when it rejects', async () => {
		clearIdentity.mockClear();
		await expect(signOutLogout(() => Promise.reject(new Error('offline')))).rejects.toThrow('offline');
		expect(clearIdentity).not.toHaveBeenCalled();
		expect(isSigningOut(), 'an expired session redirects again').toBe(false);

		await signOutLogout(async () => {
			expect(clearIdentity, 'not before the logout answers').not.toHaveBeenCalled();
		});
		expect(clearIdentity).toHaveBeenCalledOnce();
		expect(isSigningOut()).toBe(true);
	});

	// #2041, (b): suppressed must equal discarded.
	it('a source that becomes at risk while the dialog is open is discarded too', async () => {
		let lateRisk = false;
		const early = vi.fn();
		const late = vi.fn();
		const offA = registerSignOutGuard({ atRisk: () => true, discard: early });
		const offB = registerSignOutGuard({ atRisk: () => lateRisk, discard: late });
		const answer = confirmSignOut();
		lateRisk = true; // in-flight work changed its state under the modal
		confirmDialog.confirm();
		await expect(answer).resolves.toBe(true);
		expect(early).toHaveBeenCalledOnce();
		expect(late, 'stood down by the discard flag, so it must be discarded').toHaveBeenCalledOnce();
		expect(signOutDiscarding()).toBe(true);
		offA();
		offB();
	});

	it('a source at risk when the dialog opened is discarded even if it settled meanwhile', async () => {
		let risk = true;
		const discard = vi.fn();
		const off = registerSignOutGuard({ atRisk: () => risk, discard });
		const answer = confirmSignOut();
		risk = false;
		confirmDialog.confirm();
		await answer;
		expect(discard).toHaveBeenCalledOnce();
		off();
	});

	it('an unregistered item is no longer asked about', async () => {
		const off = registerSignOutGuard({ atRisk: () => true, discard: () => {} });
		off();
		await expect(confirmSignOut()).resolves.toBe(true);
		expect(confirmDialog.active).toBeNull();
	});
});

// BUG-3571 part 2: an explicit sign-out purges every draft this browser kept
// for the signed-in user, on every item; a cancelled one purges nothing.
describe('BUG-3571 part 2: sign-out purges the kept drafts', () => {
	beforeEach(() => {
		signOutFailed();
		confirmDialog.abandonAll();
		localStorage.clear();
		keepRefusedRawDraft('u1', 'i1', 'mine');
		keepRefusedRawDraft('u1', 'i2', 'mine too');
		keepRefusedRawDraft('u2', 'i1', 'theirs');
	});

	it('nothing at risk: purged without a question', async () => {
		await expect(confirmSignOut()).resolves.toBe(true);
		expect(readRefusedRawDraft('u1', 'i1')).toBeNull();
		expect(readRefusedRawDraft('u1', 'i2')).toBeNull();
		expect(readRefusedRawDraft('u2', 'i1')?.markdown).toBe('theirs');
	});

	it('at risk, confirm: purged', async () => {
		const off = registerSignOutGuard({ atRisk: () => true, discard: () => {} });
		const answer = confirmSignOut();
		confirmDialog.confirm();
		await answer;
		expect(readRefusedRawDraft('u1', 'i1')).toBeNull();
		expect(readRefusedRawDraft('u2', 'i1')?.markdown).toBe('theirs');
		off();
	});

	it('at risk, Cancel: nothing purged', async () => {
		const off = registerSignOutGuard({ atRisk: () => true, discard: () => {} });
		const answer = confirmSignOut();
		confirmDialog.cancel();
		await answer;
		expect(readRefusedRawDraft('u1', 'i1')?.markdown).toBe('mine');
		off();
	});
});

// TASK-4315: all chat records, including closed threads, are purged and sealed.
describe('chat records on sign-out', () => {
	beforeEach(() => { signOutFailed(); sessionStorage.clear(); confirmDialog.abandonAll(); });
	it.each([false, true])('purges and seals on the atRisk=%s path; failure permits writes again', async (atRisk) => {
		const records = await import('#lib/chat/chatRecords.ts');
		records.setDraft('u1', 1, 'open');
		records.setDraft('u1', 99, 'closed');
		records.savePending('u1', 99, 'op', 'pending');
		expect(sessionStorage.length).toBe(3);
		const off = registerSignOutGuard({ atRisk: () => atRisk, discard: () => {} });
		try {
			const answer = confirmSignOut();
			if (atRisk) confirmDialog.confirm();
			expect(await answer).toBe(true);
			expect(sessionStorage.length).toBe(0);
			records.setDraft('u1', 1, 'teardown');
			expect(records.getDraft('u1', 1)).toBeNull();
			signOutFailed();
			expect(records.setDraft('u1', 1, 'continue')).toBe(true);
		} finally { off(); }
	});
});

it('removes all tab history keys on successful logout before a full page redirect', async () => {
	sessionStorage.setItem('pad-item-history:u1', 'one');
	sessionStorage.setItem('pad-item-history:u2', 'two');
	sessionStorage.setItem('other', 'keep');
	await signOutLogout(async () => 'ok');
	expect(sessionStorage.getItem('pad-item-history:u1')).toBeNull();
	expect(sessionStorage.getItem('pad-item-history:u2')).toBeNull();
	expect(sessionStorage.getItem('other')).toBe('keep');
});
