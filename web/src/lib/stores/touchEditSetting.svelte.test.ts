import { describe, expect, it, vi, beforeEach } from 'vitest';

/** TASK-4988: the touch-edit setting store reads the session user and writes through the API behind an identity fence. */
const state = vi.hoisted(() => ({
	user: null as null | { id: string; touch_edit_button?: boolean },
	epoch: 0,
	setCalls: [] as Array<[string, boolean]>,
	put: undefined as undefined | ((v: boolean) => Promise<{ touch_edit_button?: boolean }>)
}));

vi.mock('#lib/api/client.ts', () => ({
	api: { auth: { setTouchEditButton: (v: boolean) => state.put!(v) } }
}));
vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		get user() { return state.user; },
		get userId() { return state.user?.id ?? ''; },
		identityFence() { const captured = state.epoch; return () => state.epoch === captured; },
		setTouchEditButton(id: string, v: boolean) {
			state.setCalls.push([id, v]);
			if (state.user && state.user.id === id) state.user.touch_edit_button = v;
		}
	}
}));

const { touchEditSetting } = await import('./touchEditSetting.svelte');

function deferred<T>() {
	let resolve!: (v: T) => void;
	let reject!: (e: unknown) => void;
	const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej; });
	return { promise, resolve, reject };
}

beforeEach(() => {
	state.user = { id: 'u1' };
	state.epoch = 0;
	state.setCalls = [];
	state.put = async (v) => ({ touch_edit_button: v });
});

describe('touchEditSetting', () => {
	it('is off for a signed-out caller, an absent field and an explicit false', () => {
		state.user = null;
		expect(touchEditSetting.editButton).toBe(false);
		state.user = { id: 'u1' };
		expect(touchEditSetting.editButton).toBe(false);
		state.user = { id: 'u1', touch_edit_button: false };
		expect(touchEditSetting.editButton).toBe(false);
	});

	it('is on only when the session user says true', () => {
		state.user = { id: 'u1', touch_edit_button: true };
		expect(touchEditSetting.editButton).toBe(true);
	});

	it('set() writes the server value into the session for the same user', async () => {
		expect(await touchEditSetting.set(true)).toBe(true);
		expect(state.setCalls).toEqual([['u1', true]]);
		expect(touchEditSetting.editButton).toBe(true);
	});

	it('set() stores what the server answered, not what was asked', async () => {
		state.put = async () => ({ touch_edit_button: false });
		expect(await touchEditSetting.set(true)).toBe(false);
		expect(touchEditSetting.editButton).toBe(false);
	});

	it('a failed write rejects and leaves the session alone', async () => {
		state.put = async () => { throw new Error('boom'); };
		await expect(touchEditSetting.set(true)).rejects.toThrow('boom');
		expect(state.setCalls).toEqual([]);
		expect(touchEditSetting.editButton).toBe(false);
	});

	it('an answer that settles after an identity change is not written to the new session', async () => {
		const d = deferred<{ touch_edit_button?: boolean }>();
		state.put = () => d.promise;
		const pending = touchEditSetting.set(true);
		state.epoch++;
		state.user = { id: 'u2' };
		d.resolve({ touch_edit_button: true });
		await pending;
		expect(state.setCalls).toEqual([]);
		expect(touchEditSetting.editButton).toBe(false);
	});
});
