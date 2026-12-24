import { api } from '#lib/api/client.ts';

let label = $state('');
let pending = false;

/** The server version shown in the sidebar and the phone account sheet. */
export const serverVersion = {
	/** '' until `load()` has answered. */
	get label() { return label; },
	/** Asks once per page load; a failed request is asked again next time. */
	async load(): Promise<void> {
		if (pending) return;
		pending = true;
		try {
			const health = await api.health();
			if (!health.version) return;
			const version = health.version === 'dev' ? 'dev' : `v${health.version}`;
			label = health.commit ? `${version} (${health.commit.slice(0, 7)})` : version;
		} catch {
			pending = false;
		}
	}
};
