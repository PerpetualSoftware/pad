/**
 * A file name's ending, by the rule the server's rename uses: from the last dot
 * on, and a lone final dot is no ending (`notes.`, `...`).
 */
export function splitFileEnding(name: string): { stem: string; ending: string } {
	const dot = name.lastIndexOf('.');
	if (dot < 0 || dot === name.length - 1) return { stem: name, ending: '' };
	return { stem: name.slice(0, dot), ending: name.slice(dot) };
}

const endsWithFold = (text: string, ending: string) =>
	text.slice(-ending.length).toLowerCase() === ending.toLowerCase();

/**
 * The whole name for `typed`, the text of a field that shows the ending of
 * `current` beside it. An ending the person typed as well is not doubled, except
 * for a name that already had it twice (`a.pdf.pdf`): there the inner one was in
 * the field from the start.
 */
export function withFileEnding(typed: string, current: string): string {
	const { stem, ending } = splitFileEnding(current);
	if (!ending) return typed;
	if (typed === stem) return current;
	// A phone keyboard leaves a space after a word it completed.
	const trimmed = typed.trimEnd();
	const typedToo = endsWithFold(trimmed, ending) && !endsWithFold(stem, ending);
	return (typedToo ? trimmed.slice(0, -ending.length) : trimmed) + ending;
}
