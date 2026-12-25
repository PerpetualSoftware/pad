import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { laneElement, laneOf } from './laneElements.ts';
import { captureBoardPlace, holdBoardPlace, readBoardPlace } from './boardPlace.svelte.ts';

/** jsdom has no layout: every lane can scroll to any offset, and nothing moves by itself. */
function boardOf(...lanes: string[]) {
	const board = document.createElement('div');
	for (const lane of lanes) {
		const el = document.createElement('div');
		el.className = 'column-cards';
		laneElement(`lane:${lane}`)(el);
		el.append(document.createElement('div'));
		board.append(el);
	}
	document.body.append(board);
	return { board, lane: (name: string) => ([...board.children] as HTMLElement[]).find((el) => laneOf(el) === `lane:${name}`)! };
}

let frames: FrameRequestCallback[] = [];
const run = (n: number) => {
	for (let i = 0; i < n; i++) frames.splice(0).forEach((f) => f(0));
};
let clock = 0;

beforeEach(() => {
	frames = [];
	clock = 0;
	vi.stubGlobal('requestAnimationFrame', (f: FrameRequestCallback) => frames.push(f));
	vi.stubGlobal('cancelAnimationFrame', () => { frames = []; });
	vi.spyOn(performance, 'now').mockImplementation(() => clock);
});
afterEach(() => {
	document.body.replaceChildren();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

const place = { group: 'status', left: 300, lanes: { 'lane:open': 900 }, expanded: [], grown: {} };

describe('a board place', () => {
	it('is read by lane, and leaves out lanes at the top', () => {
		const { board, lane } = boardOf('open', 'done');
		board.scrollLeft = 300;
		lane('open').scrollTop = 900;
		expect(captureBoardPlace(board, 'status')).toEqual(place);
	});

	it('drops what does not hold up in a stored value', () => {
		expect(readBoardPlace(place)).toEqual(place);
		expect(readBoardPlace({ group: 'status', left: '300', lanes: { 'lane:open': 900, 'lane:done': 'x', 'lane:new': -1 } })).toEqual({ ...place, left: 0 });
		expect(readBoardPlace({ group: 'status', lanes: [900] })).toEqual({ group: 'status', left: 0, lanes: {}, expanded: [], grown: {} });
		for (const bad of [null, 900, [], {}, { group: 4 }]) expect(readBoardPlace(bad)).toBeNull();
	});

	it('keeps the lanes shown whole and the windows a drop grew', () => {
		const { board } = boardOf('open');
		const windows = { expanded: ['lane:done', 'lane:__proto__'], grown: { 'lane:open': 51 } };
		const stored = JSON.parse(JSON.stringify(captureBoardPlace(board, 'status', windows)));
		expect(stored).toEqual({ group: 'status', left: 0, lanes: {}, ...windows });
		expect(readBoardPlace(stored)).toEqual(stored);
	});

	it('leaves out the windows that do not hold up', () => {
		const windows = (value: object) => {
			const { expanded, grown } = readBoardPlace({ group: 'status', ...value })!;
			return { expanded, grown };
		};
		const none = { expanded: [], grown: {} };
		expect(windows({}), 'stored before they were kept').toEqual(none);
		expect(windows({ expanded: 'lane:done', grown: [51] })).toEqual(none);
		expect(windows({ expanded: [1, null, 'done', '__proto__'], grown: JSON.parse('{"__proto__":{"polluted":1},"open":51,"lane:a":"51","lane:b":0,"lane:c":2.5,"lane:d":null}') })).toEqual(none);
		expect(windows({ expanded: ['lane:done', 4, 'lane:done'], grown: { 'lane:open': 51 } })).toEqual({ expanded: ['lane:done'], grown: { 'lane:open': 51 } });
	});

	it('follows its lane, not the position, and ignores a lane that is gone', () => {
		const { board, lane } = boardOf('done', 'open');
		holdBoardPlace(() => board, { ...place, lanes: { ...place.lanes, 'lane:blocked': 50 } }, vi.fn());
		expect([board.scrollLeft, lane('open').scrollTop, lane('done').scrollTop]).toEqual([300, 900, 0]);
	});

	it('waits for the board, holds until it is still, and puts the styles back', () => {
		const { board, lane } = boardOf('open');
		let shown: HTMLElement | null = null;
		const done = vi.fn();
		holdBoardPlace(() => shown, place, done);
		run(40);
		expect(done).not.toHaveBeenCalled();
		shown = board;
		run(3);
		expect(board.style.getPropertyValue('scroll-snap-type')).toBe('none');
		lane('open').scrollTop = 100; // a late height change moved it
		run(1);
		expect(lane('open').scrollTop).toBe(900);
		run(20);
		expect(done).toHaveBeenCalledOnce();
		expect(board.style.getPropertyValue('scroll-snap-type')).toBe('');
		expect(frames).toEqual([]);
	});

	it('gives up after a short limit', () => {
		const done = vi.fn();
		holdBoardPlace(() => null, place, done);
		clock = 3000;
		run(1);
		expect(done).toHaveBeenCalledOnce();
	});

	it.each(['wheel', 'touchstart', 'pointerdown', 'keydown'])('ends at once on a %s', (type) => {
		const { board, lane } = boardOf('open');
		const done = vi.fn();
		holdBoardPlace(() => board, place, done);
		board.dispatchEvent(new Event(type, { bubbles: true }));
		expect(done).toHaveBeenCalledOnce();
		lane('open').scrollTop = 40;
		run(3);
		expect(lane('open').scrollTop).toBe(40);
	});

	it('is not ended by a key pressed in the item over it', () => {
		const { board } = boardOf('open');
		const pane = document.body.appendChild(document.createElement('aside'));
		pane.className = 'item-pane';
		const done = vi.fn();
		holdBoardPlace(() => board, place, done);
		pane.dispatchEvent(new Event('keydown', { bubbles: true }));
		expect(done).not.toHaveBeenCalled();
	});
});
