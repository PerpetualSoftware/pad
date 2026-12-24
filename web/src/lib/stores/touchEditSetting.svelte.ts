// The signed-in user's touch-device preference (TASK-4988): when on, the item
// body is read-only on a coarse-pointer device until the user taps Edit. Off by
// default, which is today's behaviour (tap the body to edit). A display
// preference, not access control: nothing here gates the API, and the item
// detail reads it to decide whether to lock the body and offer the Edit button.
//
// The value lives on the auth session's user, so it follows the user across
// reloads and devices, and an identity change drops it with the session.
import { api } from '#lib/api/client.ts';
import { authStore } from '#lib/stores/auth.svelte.ts';

export const touchEditSetting = {
	/** True only when the server says this user chose the Edit button. */
	get editButton(): boolean {
		return authStore.user?.touch_edit_button === true;
	},

	/**
	 * Write the caller's own preference. Resolves with the value the server
	 * stored. The session is updated only if the same user is still signed in
	 * when the write settles, so a late answer never lands on the next identity.
	 * A failed write rejects and changes nothing.
	 */
	async set(next: boolean): Promise<boolean> {
		const userId = authStore.userId;
		const isSameIdentity = authStore.identityFence();
		const updated = await api.auth.setTouchEditButton(next);
		const stored = updated.touch_edit_button ?? next;
		if (isSameIdentity()) authStore.setTouchEditButton(userId, stored);
		return stored;
	}
};
