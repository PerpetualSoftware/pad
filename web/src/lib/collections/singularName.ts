// Last words the suffix rules get wrong, lower case.
const EXCEPTIONS: Record<string, 'drop-s' | 'keep'> = {
	movies: 'drop-s',
	cookies: 'drop-s',
	caches: 'drop-s',
	menus: 'drop-s',
	news: 'keep',
	series: 'keep',
	species: 'keep'
};

/**
 * A collection's name for one of its items: "Groceries" gives "Grocery".
 * English plural rules on the last word; case, emoji and non-Latin text are kept.
 */
export function singularCollectionName(name: string): string {
	const word = name.match(/[\p{L}\p{M}]+$/u)?.[0].toLowerCase() ?? '';
	if (word.length < 2 || !word.endsWith('s')) return name;
	const exception = Object.hasOwn(EXCEPTIONS, word) ? EXCEPTIONS[word] : undefined;
	if (exception === 'keep') return name;
	if (exception === 'drop-s') return name.slice(0, -1);
	if (word.endsWith('ies')) return name.slice(0, -3) + (name.endsWith('S') ? 'Y' : 'y');
	if (/(?:ss|sh|ch|x)es$/.test(word)) return name.slice(0, -2);
	if (/(?:s|u|i)s$/.test(word)) return name;
	return name.slice(0, -1);
}
