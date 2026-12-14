/**
 * Click-to-load facades for allowlisted embeds inside HTML blocks.
 *
 * Parses already-sanitized HTML inside an inert `<template>` so the browser
 * never requests subresources before the viewer explicitly presses play. Each
 * `<iframe>` is detached and replaced in place by a local placeholder carrying
 * only the provider name and sizing; the original iframe element stays in a
 * closure and is mounted unchanged when the play button is activated.
 */

const SVG_NS = 'http://www.w3.org/2000/svg';
const PLAY_ICON_PATH =
	'M8 5.14v13.72a1 1 0 0 0 1.52.85l10.93-6.86a1 1 0 0 0 0-1.7L9.52 4.29A1 1 0 0 0 8 5.14z';

const PROVIDER_BY_HOST: Readonly<Record<string, string>> = {
	'youtube.com': 'YouTube',
	'www.youtube.com': 'YouTube',
	'youtube-nocookie.com': 'YouTube',
	'www.youtube-nocookie.com': 'YouTube',
	'player.vimeo.com': 'Vimeo',
	'loom.com': 'Loom',
	'www.loom.com': 'Loom',
	'codesandbox.io': 'CodeSandbox',
};

/**
 * Return a human-readable embed provider name derived from an iframe `src` URL,
 * falling back to the URL's hostname for unrecognized hosts.
 */
export function embedProviderName(src: string): string {
	try {
		const host = new URL(src.trim()).hostname.toLowerCase();
		return PROVIDER_BY_HOST[host] ?? host;
	} catch {
		return '';
	}
}

function parsePositiveDimension(value: string | null): string | null {
	if (!value) return null;
	const trimmed = value.trim();
	if (!/^\d+(?:\.\d+)?$/.test(trimmed)) return null;
	const n = Number(trimmed);
	return Number.isFinite(n) && n > 0 ? trimmed : null;
}

function declaredStyleProperties(styleText: string): Set<string> {
	const props = new Set<string>();
	const stripped = styleText.replace(/\/\*[\s\S]*?\*\//g, '');
	for (const decl of stripped.split(';')) {
		const colon = decl.indexOf(':');
		if (colon <= 0) continue;
		const name = decl.slice(0, colon).trim().toLowerCase();
		if (name) props.add(name);
	}
	return props;
}

function buildFacadeStyle(iframe: HTMLIFrameElement): string {
	const rawStyle = iframe.getAttribute('style') ?? '';
	const existingProps = declaredStyleProperties(rawStyle);

	const w = parsePositiveDimension(iframe.getAttribute('width'));
	const h = parsePositiveDimension(iframe.getAttribute('height'));
	const fallbacks: readonly [string, string][] =
		w && h
			? [
					['width', `${w}px`],
					['max-width', '100%'],
					['aspect-ratio', `${w} / ${h}`],
				]
			: [
					['width', '100%'],
					['aspect-ratio', '16 / 9'],
				];

	const additions = fallbacks
		.filter(([prop]) => !existingProps.has(prop))
		.map(([prop, val]) => `${prop}: ${val}`)
		.join('; ');

	if (!rawStyle) return additions;
	if (!additions) return rawStyle;
	const sep = rawStyle.trimEnd().endsWith(';') ? ' ' : '; ';
	return `${rawStyle}${sep}${additions}`;
}

function buildPlayIcon(): SVGSVGElement {
	const svg = document.createElementNS(SVG_NS, 'svg');
	svg.setAttribute('viewBox', '0 0 24 24');
	svg.setAttribute('fill', 'currentColor');

	const path = document.createElementNS(SVG_NS, 'path');
	path.setAttribute('d', PLAY_ICON_PATH);
	svg.appendChild(path);

	return svg;
}

/**
 * Parse `sanitizedHtml` into an inert `DocumentFragment` and replace every
 * `<iframe>` with a click-to-load facade element. Clicking the play button
 * swaps the facade for the saved, unmodified iframe and focuses it.
 */
export function renderWithEmbedFacades(sanitizedHtml: string): DocumentFragment {
	const tpl = document.createElement('template');
	tpl.innerHTML = sanitizedHtml;

	const iframes = Array.from(tpl.content.querySelectorAll('iframe'));
	for (const iframe of iframes) {
		const provider = embedProviderName(iframe.getAttribute('src') ?? '');
		const title = (iframe.getAttribute('title') ?? '').trim();

		const facade = document.createElement('div');
		facade.className = 'html-block-embed-facade';
		const style = buildFacadeStyle(iframe);
		if (style) {
			facade.setAttribute('style', style);
		}

		const button = document.createElement('button');
		button.type = 'button';
		button.className = 'html-block-embed-play';
		button.setAttribute(
			'aria-label',
			title ? `Load embed from ${provider}: ${title}` : `Load embed from ${provider}`,
		);

		const disc = document.createElement('span');
		disc.className = 'html-block-embed-play-disc';
		disc.setAttribute('aria-hidden', 'true');
		disc.appendChild(buildPlayIcon());
		button.appendChild(disc);

		const caption = document.createElement('span');
		caption.className = 'html-block-embed-from';
		caption.textContent = `Loads from ${provider} when you press play`;

		button.addEventListener('click', (event) => {
			event.preventDefault();
			event.stopPropagation();
			facade.replaceWith(iframe);
			iframe.focus();
		});

		facade.append(button, caption);
		iframe.replaceWith(facade);
	}

	return tpl.content;
}
