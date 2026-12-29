// The option order to store after a view's groups are reordered.
//
// A view shows more groups than the field declares: values found on items, and
// '' for the ungrouped lane. Those are display only and never become options.
import { uniqueStrings } from '#lib/utils/unique.ts';

/**
 * The declared options in `newOrder`'s order, then any it lacks in declared
 * order. Null when there is nothing to write: no declared options, or the same
 * order as now.
 */
export function reorderedOptions(
	options: readonly string[] | undefined,
	newOrder: readonly string[],
): string[] | null {
	const declared = uniqueStrings((options ?? []).filter((o) => o !== ''));
	if (declared.length === 0) return null;
	const known = new Set(declared);
	const result = uniqueStrings([...newOrder.filter((o) => known.has(o)), ...declared]);
	return result.every((o, i) => o === declared[i]) ? null : result;
}
