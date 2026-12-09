/**
 * The client-side reading of the "Acceptance criteria" heading rule
 * (TASK-5074). A port of scan() in internal/acceptance/acceptance.go, which is
 * the one rule the server applies: same fence handling, same ATX and setext
 * headings, same case-insensitive heading text. Keep the two in step; do not
 * loosen this one.
 */

const atxRe = /^ {0,3}(#{1,6})(?:[ \t]+(.*?))?[ \t]*$/;
const setextRe = /^ {0,3}(=+|-+)[ \t]*$/;
const bulletRe = /^ {0,3}[-*+](?:[ \t]|$)/;
const fenceOpenRe = /^ {0,3}(`{3,}|~{3,})(.*)$/;
const closeHashRe = /(?:^|[ \t]+)#+$/;

interface Heading {
	level: number;
	text: string;
}

function trimLeftSpaces(s: string): string {
	return s.replace(/^ +/, '');
}

/** The headings outside fenced code blocks, as Go's scan() lists them. */
function headings(body: string): Heading[] {
	const lines = body.replace(/\r\n/g, '\n').split('\n');
	const fenced: boolean[] = new Array(lines.length).fill(false);
	const heads: Heading[] = [];
	let fence = '';
	for (let i = 0; i < lines.length; i++) {
		const line = lines[i];
		if (fence !== '') {
			fenced[i] = true;
			const t = trimLeftSpaces(line).replace(/[ \t]+$/, '');
			const indent = line.length - trimLeftSpaces(line).length;
			if (indent <= 3 && t.length >= fence.length && t.split(fence[0]).join('') === '') fence = '';
			continue;
		}
		const fm = fenceOpenRe.exec(line);
		if (fm && !(fm[1][0] === '`' && fm[2].includes('`'))) {
			fence = fm[1];
			fenced[i] = true;
			continue;
		}
		const am = atxRe.exec(line);
		if (am) {
			heads.push({ level: am[1].length, text: (am[2] ?? '').replace(closeHashRe, '').trim() });
			continue;
		}
		const sm = setextRe.exec(line);
		if (sm && i > 0 && !fenced[i - 1]) {
			const prev = lines[i - 1];
			if (
				prev.trim() !== '' &&
				!atxRe.test(prev) &&
				!bulletRe.test(prev) &&
				!setextRe.test(prev) &&
				!prev.startsWith('  ') &&
				!prev.startsWith('\t')
			) {
				heads.push({ level: sm[1][0] === '=' ? 1 : 2, text: prev.trim() });
			}
		}
	}
	return heads;
}

/** Whether `body` has a heading named "Acceptance criteria" (any level). */
export function hasAcceptanceHeading(body: string | null | undefined): boolean {
	if (!body) return false;
	return headings(body).some((h) => h.text.toLowerCase() === 'acceptance criteria');
}
