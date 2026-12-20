// Node-project SOURCE pin for single-move undo/redo wiring on the collection
// page, following the style of `collectionIdentityFence.test.ts`.
import { describe, it, expect } from 'vitest';
import { readFenceSource } from '../../../../test/identityFenceSource';

const src = readFenceSource(new URL('./+page.svelte', import.meta.url));
const CODE = src.code;

describe('collection page move undo/redo wiring', () => {
	it('passes an Undo toast action from handleStatusChange', () => {
		const body = src.asyncFunctions().get('handleStatusChange');
		expect(body, 'handleStatusChange() was not found').toBeDefined();
		expect(body!).toMatch(/label:\s*['"]Undo['"]/);
	});

	it('clears moveHistory at entry in handleBulkMove', () => {
		const start = CODE.indexOf('function handleBulkMove(');
		expect(start, 'handleBulkMove() was not found').toBeGreaterThan(-1);
		const end = CODE.indexOf('\n\t}', start);
		const body = CODE.slice(start, end);
		expect(body).toMatch(/moveHistory\.clear\(\)/);
	});

	it('handles moveUndoChord after isBlockedByModal(null) in handlePageKeydown', () => {
		const start = CODE.indexOf('function handlePageKeydown(');
		expect(start, 'handlePageKeydown() was not found').toBeGreaterThan(-1);
		const end = CODE.indexOf('\n\t}', start);
		const body = CODE.slice(start, end);

		const modalGuardAt = body.indexOf('isBlockedByModal(null)');
		const chordAt = body.indexOf('moveUndoChord(');
		expect(modalGuardAt, 'isBlockedByModal(null) not found in handlePageKeydown').toBeGreaterThan(-1);
		expect(chordAt, 'moveUndoChord() not found in handlePageKeydown').toBeGreaterThan(-1);
		expect(chordAt).toBeGreaterThan(modalGuardAt);
	});

	it('declares moveHistory and pageAlive as plain values, not $state', () => {
		const stateNames = src.stateDeclarations();
		expect(stateNames).not.toContain('moveHistory');
		expect(stateNames).not.toContain('pageAlive');
		expect(CODE).toMatch(/\bconst\s+moveHistory\s*=\s*new\s+MoveHistory\(/);
		expect(CODE).toMatch(/\blet\s+pageAlive\s*=\s*true\b/);
	});
});
