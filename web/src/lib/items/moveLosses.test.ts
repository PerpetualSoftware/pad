import { describe, it, expect } from 'vitest';
import type { FieldDef, ItemCopyPreflight, ItemCopyPreflightFields } from '#lib/types/index.ts';
import { moveLosses, moveLossSentence, type MoveLoss } from './moveLosses';

const schema: FieldDef[] = [
	{ key: 'estimate', label: 'Estimate', type: 'number', default: '5' },
	{ key: 'priority', label: 'Priority', type: 'select', options: ['medium', 'critical'] },
];

function preflight(fields: Partial<ItemCopyPreflightFields>): ItemCopyPreflight {
	return { fields: { carried: [], dropped: [], needs_value: [], ...fields } } as unknown as ItemCopyPreflight;
}

const droppedEstimate = preflight({
	dropped: [{ key: 'estimate', kind: 'field', reason: 'no_target_field' }],
});
const defaultedPriority = preflight({
	carried: [{ key: 'priority', label: 'Priority', value: 'medium', from: 'default' }],
});

describe('moveLosses', () => {
	const cases: [string, ItemCopyPreflight, Record<string, unknown>, MoveLoss[]][] = [
		['removed', droppedEstimate, { estimate: 0 }, [{ kind: 'removed', key: 'estimate', label: 'Estimate' }]],
		['an empty value is not a loss', droppedEstimate, { estimate: '' }, []],
		['the source default, stored as text, is not a loss', droppedEstimate, { estimate: 5 }, []],
		[
			'replaced by a destination default',
			defaultedPriority,
			{ priority: 'critical' },
			[{ kind: 'replaced', key: 'priority', label: 'Priority', from: 'critical', to: 'medium' }],
		],
		['a default equal to the value is not a loss', defaultedPriority, { priority: 'medium' }, []],
		[
			'an assignment row is ignored',
			preflight({ dropped: [{ key: 'agent_role', kind: 'assignment', reason: 'agent_role_not_portable' }] }),
			{ agent_role: 'builder' },
			[],
		],
	];
	it.each(cases)('%s', (_name, p, fields, want) => {
		expect(moveLosses(p, fields, schema)).toEqual(want);
	});
});

describe('moveLossSentence', () => {
	const removed = (label: string): MoveLoss => ({ kind: 'removed', key: label, label });
	const replaced: MoveLoss = {
		kind: 'replaced', key: 'priority', label: 'Priority', from: 'critical', to: 'medium',
	};
	it.each<[string, MoveLoss[]]>([
		['', []],
		['Moving to Notes will remove A, B and C.', [removed('A'), removed('B'), removed('C')]],
		['Moving to Notes will change Priority from critical to medium.', [replaced]],
		[
			'Moving to Notes will remove Estimate and Due date. It will also change Priority from critical to medium.',
			[removed('Estimate'), removed('Due date'), replaced],
		],
	])('%s', (want, losses) => {
		expect(moveLossSentence('Notes', losses)).toBe(want);
	});
});
