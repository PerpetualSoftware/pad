// A board scrolls inside its own boxes: `.board-view` sideways and each lane's
// `.column-cards` up and down. Their offsets, and which lanes show more cards
// than their cap, are kept per history entry, for a board that leaves the screen
// and is rendered again by Back.

import { untrack } from 'svelte';
import { page } from '$app/state';
import { userSnapshot } from '#lib/scroll/backPlace.svelte.ts';
import { laneOf } from './laneElements.ts';
import { isRecord, readKeys, readOffset } from '#lib/scroll/stored.ts';

/** The lanes that show more cards than their cap, by lane key. */
export interface LaneWindows {
	/** Opened with "Show all". */
	expanded: string[];
	/** How many cards a lane shows since a drop or a move made it longer. */
	grown: Record<string, number>;
}

export interface BoardPlace extends LaneWindows {
	/** The field the lanes stand for. The offsets mean nothing under another one. */
	group: string;
	left: number;
	/** Each scrolled lane's offset, by its lane key. */
	lanes: Record<string, number>;
}

/** The board's lanes, each with its key. */
const lanesOf = (board: HTMLElement) =>
	[...board.querySelectorAll<HTMLElement>('.column-cards')].map((lane) => ({ lane, key: laneOf(lane) ?? '' }));

export function captureBoardPlace(board: HTMLElement, group: string, windows: LaneWindows = { expanded: [], grown: {} }): BoardPlace {
	const lanes: Record<string, number> = {};
	for (const { lane, key } of lanesOf(board)) if (key && lane.scrollTop > 0) lanes[key] = lane.scrollTop;
	return { group, left: board.scrollLeft, lanes, ...windows };
}

// Every key `laneKey` makes starts so, which also keeps `__proto__` out of a record.
const isLaneKey = (key: string) => key.startsWith('lane:');

/** A stored place, without the parts that do not hold up. */
export function readBoardPlace(stored: unknown): BoardPlace | null {
	if (!isRecord(stored) || typeof stored.group !== 'string') return null;
	const lanes: Record<string, number> = {};
	if (isRecord(stored.lanes))
		for (const [lane, top] of Object.entries(stored.lanes)) if (readOffset(top)) lanes[lane] = readOffset(top);
	const grown: Record<string, number> = {};
	if (isRecord(stored.grown))
		for (const [lane, count] of Object.entries(stored.grown)) if (isLaneKey(lane) && Number.isSafeInteger(count) && (count as number) > 0) grown[lane] = count as number;
	return { group: stored.group, left: readOffset(stored.left), lanes, expanded: readKeys(stored.expanded).filter(isLaneKey), grown };
}

const LIMIT_MS = 2500;
const STILL_FRAMES = 15;

/**
 * Puts the board at `place` and holds it there until its cards have settled or
 * a short limit passes, then calls `done`. A scroll, a touch or a key press by
 * the reader ends it at once. Returns a cancel, which does not call `done`.
 */
export function holdBoardPlace(find: () => HTMLElement | null, place: BoardPlace, done: () => void): () => void {
	const until = performance.now() + LIMIT_MS;
	const rendered = new Set<HTMLElement>();
	let board: HTMLElement | null = null;
	let frame = 0;
	let still = 0;
	let lastHeights = '';

	const stop = () => {
		cancelAnimationFrame(frame);
		window.removeEventListener('keydown', onKey, true);
		release();
		for (const card of rendered) card.style.removeProperty('content-visibility');
		rendered.clear();
	};
	const finish = () => {
		stop();
		done();
	};
	// A key pressed in an item over the board is not about the board.
	const onKey = (e: KeyboardEvent) => {
		if (!(e.target instanceof Element && e.target.closest('.item-pane'))) finish();
	};
	const GESTURES = ['wheel', 'touchstart', 'pointerdown'] as const;
	const release = () => {
		board?.style.removeProperty('scroll-snap-type');
		for (const type of GESTURES) board?.removeEventListener(type, finish);
		board = null;
	};
	const take = (found: HTMLElement) => {
		if (found === board) return;
		release();
		board = found;
		// On a phone the snap would pull a half-rendered board to another lane.
		board.style.setProperty('scroll-snap-type', 'none');
		for (const type of GESTURES) board.addEventListener(type, finish, { passive: true });
	};

	/**
	 * A card that has not been on screen has a placeholder height, so the same
	 * offset would show other cards. Render the cards down to the end of the view;
	 * the browser keeps their real height afterwards.
	 */
	const renderTo = (lane: HTMLElement, top: number) => {
		const end = lane.getBoundingClientRect().top - lane.scrollTop + top + lane.clientHeight;
		const above = ([...lane.children] as HTMLElement[]).filter((card) => !rendered.has(card) && card.getBoundingClientRect().top < end);
		for (const card of above) {
			card.style.setProperty('content-visibility', 'visible');
			rendered.add(card);
		}
	};

	const step = () => {
		const found = find();
		let there = false;
		if (found) {
			take(found);
			there = true;
			let heights = '';
			for (const { lane, key } of lanesOf(found)) {
				const top = place.lanes[key];
				if (!top) continue;
				renderTo(lane, top);
				if (Math.abs(lane.scrollTop - top) > 0.5) lane.scrollTop = top;
				if (Math.abs(lane.scrollTop - top) > 1) there = false;
				heights += `${lane.scrollHeight} `;
			}
			if (Math.abs(found.scrollLeft - place.left) > 0.5) found.scrollLeft = place.left;
			if (Math.abs(found.scrollLeft - place.left) > 1) there = false;
			still = heights === lastHeights ? still + 1 : 0;
			lastHeights = heights;
		}
		if ((there && still >= STILL_FRAMES) || performance.now() > until) finish();
		else frame = requestAnimationFrame(step);
	};
	window.addEventListener('keydown', onKey, true);
	step();
	return stop;
}

/**
 * Keeps the board's place on a page that can lose its board. Call it once, while
 * the page initializes. `windows` is what the board has to show for the place it
 * is being put at, or null.
 */
export function keepBoardPlace(opts: {
	board: () => HTMLElement | null;
	/** The board and its cards match the address and are rendered. Read in an effect. */
	ready: () => boolean;
	group: () => string;
	/** What the board shows now. */
	windows: () => LaneWindows | undefined;
}): { readonly windows: LaneWindows | null } {
	let wanted = $state.raw<BoardPlace | null>(null);
	// The page whose board was on screen at the last capture. SvelteKit captures
	// the entry being left right before a Back or Forward.
	let onScreen = '';
	userSnapshot<BoardPlace>({
		id: 'board-place',
		capture: () => {
			const board = opts.ready() ? opts.board() : null;
			onScreen = board ? page.url.pathname : '';
			// Until the wanted place is reached, the offsets are not the reader's.
			return wanted ?? (board && captureBoardPlace(board, opts.group(), opts.windows()));
		},
		read: readBoardPlace,
		restore: (place) => {
			// The board stayed on screen (an item opened or closed over it): leave it.
			if (onScreen !== page.url.pathname) wanted = place;
		},
		forget: () => {
			wanted = null;
		}
	});
	$effect(() => {
		const place = wanted;
		if (!place || !opts.ready()) return;
		if (opts.group() !== place.group) {
			untrack(() => {
				wanted = null;
			});
			return;
		}
		return untrack(() =>
			holdBoardPlace(opts.board, place, () => {
				wanted = null;
			})
		);
	});
	return {
		get windows() {
			return wanted?.group === opts.group() ? wanted : null;
		}
	};
}
