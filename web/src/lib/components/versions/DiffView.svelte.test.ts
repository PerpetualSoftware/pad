import { afterEach, describe, expect, it } from 'vitest';
import { cleanup, render } from '@testing-library/svelte';
import { tick } from 'svelte';
import DiffView from './DiffView.svelte';

// TASK-5067: a version preview marks the viewer's own @mentions like a
// timeline comment does, and never inside code.
afterEach(() => cleanup());

const marks = (c: HTMLElement) => [...c.querySelectorAll('mark.mention-self')].map((m) => m.textContent);

describe('DiffView highlightSelf (TASK-5067)', () => {
	it('marks the viewer mention on an added line', () => {
		const r = render(DiffView, { props: { oldContent: 'one\n', newContent: 'one\nhi @alice\n', highlightSelf: 'alice' } });
		expect(marks(r.container)).toEqual(['@alice']);
		const added = r.container.querySelector('.diff-line.added .line-content');
		expect(added?.textContent).toBe('hi @alice');
		expect(added?.querySelector('mark.mention-self')?.textContent).toBe('@alice');
	});

	it('marks a mention on a removed line, by its old-side offsets', () => {
		const r = render(DiffView, { props: { oldContent: 'x\nbye @alice\n', newContent: 'x\n', highlightSelf: 'alice' } });
		const removed = r.container.querySelector('.diff-line.removed .line-content');
		expect(removed?.querySelector('mark.mention-self')?.textContent).toBe('@alice');
	});

	it('a line inside a fence opened on an earlier unchanged line is not marked', () => {
		const oldContent = 'intro\n```\ncode line\n```\n@alice outside\n';
		const newContent = 'intro\n```\ncode line\nping @alice\n```\n@alice outside\n';
		const r = render(DiffView, { props: { oldContent, newContent, highlightSelf: 'alice' } });
		const added = r.container.querySelector('.diff-line.added .line-content');
		expect(added?.textContent).toBe('ping @alice');
		expect(added?.querySelector('mark')).toBeNull();
		// Control: the unchanged line after the fence is marked, so the
		// highlighting is on.
		expect(marks(r.container)).toEqual(['@alice']);
	});

	it('without the prop nothing is marked', () => {
		const r = render(DiffView, { props: { oldContent: 'one\n', newContent: 'one\nhi @alice\n' } });
		expect(r.container.querySelector('mark')).toBeNull();
		expect(r.container.querySelector('.diff-line.added .line-content')?.textContent).toBe('hi @alice');
	});

	it('marks inside an expanded HTML block chunk too', async () => {
		// The old side wraps the line in an html fence; the new side drops the
		// fence, so the unchanged line (read on the new side) is prose there
		// but still lands in the chunk.
		const oldContent = '```html\nhi @alice\n```\n';
		const newContent = 'hi @alice\n';
		const r = render(DiffView, { props: { oldContent, newContent, highlightSelf: 'alice' } });
		const btn = r.container.querySelector('button.html-block-chunk-summary') as HTMLButtonElement;
		expect(btn).toBeTruthy();
		btn.click();
		await tick();
		const inner = r.container.querySelector('.html-block-chunk-lines .diff-line.unchanged .line-content');
		expect(inner?.querySelector('mark.mention-self')?.textContent).toBe('@alice');
	});
});
