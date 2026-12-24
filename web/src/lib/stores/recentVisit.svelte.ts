// What the bottom bar tells the Recent page (TASK-5323). The page that was open
// has unmounted by the time the Recent page builds its list, so the tap notes
// which items were open there. Kept in memory only, and read once.
import { ITEM_IN_PARAM, parseItemIn } from '#lib/components/home/homePane.ts';
import { PANE_ITEM_PARAM } from '#lib/collections/paneUrlParams.ts';

/** An item as a URL names it: by its number, id or slug, in a workspace. */
export interface OpenItem {
	ws: string;
	key: string;
}

let taps = $state(0);
let open: OpenItem[] = [];

export const recentVisit = {
	/** Goes up with each tap, so a tap on the page itself is seen there. */
	get taps() {
		return taps;
	},

	/** The Recent slot was tapped on the page at `url`. */
	tap(url: { searchParams: Pick<URLSearchParams, 'get'> }, params: Partial<Record<string, string>>): void {
		const ws = params.workspace;
		open = [];
		if (ws && params.slug) open.push({ ws, key: params.slug });
		const beside = url.searchParams.get(PANE_ITEM_PARAM);
		const besideWs = parseItemIn(url.searchParams.get(ITEM_IN_PARAM))?.workspace ?? ws;
		if (beside && besideWs) open.push({ ws: besideWs, key: beside });
		taps++;
	},

	/** The items that were open at the last tap. Empty once taken. */
	take(): OpenItem[] {
		const taken = open;
		open = [];
		return taken;
	}
};
