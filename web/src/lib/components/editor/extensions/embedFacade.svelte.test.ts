import { describe, it, expect, afterEach, vi } from 'vitest';
import { sanitizeHtmlBlock } from '#lib/utils/markdown.ts';
import { embedProviderName, renderWithEmbedFacades } from './embedFacade';

describe('embedFacade', () => {
	const containers: HTMLElement[] = [];

	function mount(fragment: DocumentFragment): HTMLDivElement {
		const container = document.createElement('div');
		container.appendChild(fragment);
		document.body.appendChild(container);
		containers.push(container);
		return container;
	}

	afterEach(() => {
		while (containers.length > 0) {
			containers.pop()?.remove();
		}
		vi.restoreAllMocks();
	});

	it('replaces an iframe with a facade without exposing the embed URL', () => {
		const html =
			'<p>hi</p><iframe src="https://www.youtube-nocookie.com/embed/abc" title="Demo" width="560" height="315"></iframe>';
		const fragment = renderWithEmbedFacades(html);

		expect(fragment.querySelectorAll('iframe').length).toBe(0);
		expect(fragment.querySelector('p')?.textContent).toBe('hi');

		const facades = fragment.querySelectorAll('.html-block-embed-facade');
		expect(facades.length).toBe(1);

		const facade = facades[0] as HTMLElement;
		expect(facade.outerHTML).not.toContain('embed/abc');
		expect(facade.outerHTML).not.toContain('youtube-nocookie.com');
	});

	it('sets accessible button label and provider caption', () => {
		const withTitle = renderWithEmbedFacades(
			'<iframe src="https://www.youtube-nocookie.com/embed/abc" title="Demo"></iframe>',
		);
		const btnWithTitle = withTitle.querySelector('button.html-block-embed-play');
		const caption = withTitle.querySelector('.html-block-embed-from');

		expect(btnWithTitle?.getAttribute('type')).toBe('button');
		expect(btnWithTitle?.getAttribute('aria-label')).toBe('Load embed from YouTube: Demo');
		expect(caption?.textContent).toBe('Loads from YouTube when you press play');

		const withoutTitle = renderWithEmbedFacades(
			'<iframe src="https://www.youtube-nocookie.com/embed/abc"></iframe>',
		);
		const btnWithoutTitle = withoutTitle.querySelector('button.html-block-embed-play');
		expect(btnWithoutTitle?.getAttribute('aria-label')).toBe('Load embed from YouTube');
	});

	it('mounts the original iframe and focuses it when play is clicked', () => {
		const html =
			'<p>hi</p><iframe src="https://www.youtube-nocookie.com/embed/abc" title="Demo" width="560" height="315"></iframe>';
		const container = mount(renderWithEmbedFacades(html));

		const parentClick = vi.fn();
		container.addEventListener('click', parentClick);

		const button = container.querySelector('button.html-block-embed-play') as HTMLButtonElement;
		expect(button).not.toBeNull();
		button.click();

		expect(parentClick).not.toHaveBeenCalled();
		expect(container.querySelector('.html-block-embed-facade')).toBeNull();

		const iframes = container.querySelectorAll('iframe');
		expect(iframes.length).toBe(1);

		const iframe = iframes[0];
		expect(iframe.getAttribute('src')).toBe('https://www.youtube-nocookie.com/embed/abc');
		expect(iframe.getAttribute('title')).toBe('Demo');
		expect(iframe.getAttribute('width')).toBe('560');
		expect(iframe.getAttribute('height')).toBe('315');
		expect(document.activeElement).toBe(iframe);
	});

	it('handles multiple iframes independently', () => {
		const html =
			'<iframe src="https://www.youtube-nocookie.com/embed/one" title="One"></iframe>' +
			'<iframe src="https://player.vimeo.com/video/2" title="Two"></iframe>';
		const container = mount(renderWithEmbedFacades(html));

		expect(container.querySelectorAll('.html-block-embed-facade').length).toBe(2);
		expect(container.querySelectorAll('iframe').length).toBe(0);

		const buttons = container.querySelectorAll('button.html-block-embed-play');
		(buttons[0] as HTMLButtonElement).click();

		const iframes = container.querySelectorAll('iframe');
		expect(iframes.length).toBe(1);
		expect(iframes[0].getAttribute('src')).toBe('https://www.youtube-nocookie.com/embed/one');

		const remainingFacades = container.querySelectorAll('.html-block-embed-facade');
		expect(remainingFacades.length).toBe(1);
		expect(remainingFacades[0].querySelector('.html-block-embed-from')?.textContent).toContain('Vimeo');
	});

	it('maps allowlisted provider hosts and falls back to hostname for unknown hosts', () => {
		expect(embedProviderName('https://youtube.com/embed/abc')).toBe('YouTube');
		expect(embedProviderName('https://www.youtube.com/embed/abc')).toBe('YouTube');
		expect(embedProviderName('https://youtube-nocookie.com/embed/abc')).toBe('YouTube');
		expect(embedProviderName('https://www.youtube-nocookie.com/embed/abc')).toBe('YouTube');
		expect(embedProviderName('https://player.vimeo.com/video/123')).toBe('Vimeo');
		expect(embedProviderName('https://loom.com/embed/abc')).toBe('Loom');
		expect(embedProviderName('https://www.loom.com/embed/abc')).toBe('Loom');
		expect(embedProviderName('https://codesandbox.io/embed/abc')).toBe('CodeSandbox');
		expect(embedProviderName('https://embeds.example.org/watch/1')).toBe('embeds.example.org');
	});

	it('applies sizing from width/height, 16/9 fallback, and preserves copied inline styles', () => {
		const sizedFrag = renderWithEmbedFacades(
			'<iframe src="https://www.youtube-nocookie.com/embed/abc" width="560" height="315"></iframe>',
		);
		const sizedStyle = sizedFrag.querySelector('.html-block-embed-facade')?.getAttribute('style') ?? '';
		expect(sizedStyle).toContain('aspect-ratio: 560 / 315');
		expect(sizedStyle).toContain('max-width: 100%');
		expect(sizedStyle).toContain('width: 560px');

		const defaultFrag = renderWithEmbedFacades(
			'<iframe src="https://www.youtube-nocookie.com/embed/abc"></iframe>',
		);
		const defaultStyle =
			defaultFrag.querySelector('.html-block-embed-facade')?.getAttribute('style') ?? '';
		expect(defaultStyle).toContain('aspect-ratio: 16 / 9');
		expect(defaultStyle).toContain('width: 100%');

		const responsiveFrag = renderWithEmbedFacades(
			'<iframe src="https://www.youtube-nocookie.com/embed/abc" style="position:absolute;top:0;left:0;width:100%;height:100%"></iframe>',
		);
		const responsiveStyle =
			responsiveFrag.querySelector('.html-block-embed-facade')?.getAttribute('style') ?? '';
		expect(responsiveStyle).toContain('position:absolute;top:0;left:0;width:100%;height:100%');
		const widthDecls = responsiveStyle
			.split(';')
			.map((d) => d.split(':')[0]?.trim().toLowerCase())
			.filter((prop) => prop === 'width');
		expect(widthDecls).toHaveLength(1);
	});

	it('integrates with sanitizeHtmlBlock so only allowlisted embeds become facades', () => {
		const sanitized = sanitizeHtmlBlock(
			'<iframe src="https://evil.example/x"></iframe><iframe src="https://player.vimeo.com/video/1"></iframe>',
		);
		const fragment = renderWithEmbedFacades(sanitized);

		expect(fragment.querySelectorAll('iframe').length).toBe(0);
		const facades = fragment.querySelectorAll('.html-block-embed-facade');
		expect(facades.length).toBe(1);
		expect(facades[0].querySelector('.html-block-embed-from')?.textContent).toContain('Vimeo');
		expect(facades[0].outerHTML).not.toContain('evil.example');
		expect(facades[0].outerHTML).not.toContain('player.vimeo.com');
	});

	it('never connects an iframe to the document before the viewer clicks play', async () => {
		const addedIframes: Node[] = [];
		const observer = new MutationObserver((records) => {
			for (const rec of records) {
				for (const node of rec.addedNodes) {
					if (node instanceof Element) {
						if (node.tagName === 'IFRAME') addedIframes.push(node);
						addedIframes.push(...Array.from(node.querySelectorAll('iframe')));
					}
				}
			}
		});
		observer.observe(document.body, { childList: true, subtree: true });

		try {
			const fragment = renderWithEmbedFacades(
				'<div class="wrap"><iframe src="https://www.youtube-nocookie.com/embed/abc"></iframe></div>',
			);
			const container = mount(fragment);
			await Promise.resolve();

			expect(document.querySelectorAll('iframe').length).toBe(0);
			expect(addedIframes.length).toBe(0);

			(container.querySelector('button.html-block-embed-play') as HTMLButtonElement).click();
			await Promise.resolve();

			expect(document.querySelectorAll('iframe').length).toBe(1);
			expect(addedIframes.length).toBe(1);
		} finally {
			observer.disconnect();
		}
	});
});
