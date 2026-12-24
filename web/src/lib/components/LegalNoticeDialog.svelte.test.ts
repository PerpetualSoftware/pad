import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import { tick } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { LegalNotice } from '#lib/types/index.ts';
import LegalNoticeDialog from './LegalNoticeDialog.svelte';

const notice: LegalNotice = {
	version: '2026-12',
	documents: ['privacy', 'terms'],
	summary: 'We changed <b>how we store data</b>.',
	effective_date: '2026-12-29',
	privacy_url: 'https://example.com/privacy',
	terms_url: 'https://example.com/terms'
};

function show(overrides: Partial<LegalNotice> = {}) {
	const ondismiss = vi.fn();
	render(LegalNoticeDialog, { props: { notice: { ...notice, ...overrides }, ondismiss } });
	return ondismiss;
}

afterEach(() => {
	cleanup();
	vi.restoreAllMocks();
	vi.useRealTimers();
	vi.unstubAllEnvs();
});

describe('LegalNoticeDialog', () => {
	it.each<[LegalNotice['documents'], string]>([
		[['privacy', 'terms'], 'privacy policy and terms'],
		[['terms', 'dpa', 'privacy'], 'privacy policy and terms'],
		[['privacy'], 'privacy policy'],
		[['terms'], 'terms'],
		[['dpa', 'subprocessors'], 'policies']
	])('names the dialog for %j', (documents, subject) => {
		show({ documents });
		const title = screen.getByRole('heading', { name: "We've updated our " + subject });
		const dialog = screen.getByRole('dialog');
		expect(dialog).toHaveAttribute('aria-labelledby', title.id);
		expect(dialog).toHaveAttribute('aria-modal', 'true');
	});

	it('shows the summary literally and focuses the heading on open', async () => {
		show();
		await tick();
		expect(screen.getByText(notice.summary)).toBeInTheDocument();
		expect(screen.getByRole('heading')).toHaveFocus();
		expect(screen.getByRole('button', { name: 'Got it' })).not.toHaveFocus();
	});

	it('ignores Enter and Space on the initially focused element', async () => {
		const ondismiss = show();
		await tick();
		for (const key of ['Enter', ' ']) {
			const target = document.activeElement!;
			await fireEvent.keyDown(target, { key });
			await fireEvent.keyUp(target, { key });
			// jsdom does not generate a native button click from keyboard events.
			if (target instanceof HTMLButtonElement) target.click();
		}
		expect(ondismiss).not.toHaveBeenCalled();
	});

	it.each([
		['2026-12-28T22:00:00Z', 'Takes'],
		// UTC is already the 30th, but it is still the 29th in Honolulu.
		['2026-12-30T09:59:59Z', 'Takes'],
		['2026-12-30T10:00:00Z', 'Took']
	])('uses the local calendar date in Honolulu at %s', (now, verb) => {
		vi.stubEnv('TZ', 'Pacific/Honolulu');
		vi.setSystemTime(new Date(now));
		expect(new Date().getTimezoneOffset()).toBe(600);
		show();
		expect(screen.getByText(verb + ' effect December 29, 2026.')).toBeInTheDocument();
	});

	it('only lists the required links when optional URLs are unset', () => {
		show();
		expect(screen.getAllByRole('link').map(a => a.textContent)).toEqual(['Privacy policy', 'Terms of service']);
	});

	const extra = {
		privacy_previous_url: 'https://example.com/old-privacy',
		terms_previous_url: 'https://example.com/old-terms',
		dpa_url: 'https://example.com/dpa',
		subprocessors_url: 'https://example.com/subprocessors'
	};

	it('only links to current and previous terms for a terms-only notice with all URLs set', () => {
		show({ ...extra, documents: ['terms'] });
		expect(screen.getAllByRole('link').map(a => a.textContent)).toEqual(['Terms of service', 'Previous terms']);
	});

	it('opens each supplied document in a separate tab without an opener or referrer', () => {
		show({ ...extra, documents: ['privacy', 'terms', 'dpa', 'subprocessors'] });
		for (const [name, url] of [
			['Privacy policy', notice.privacy_url],
			['Terms of service', notice.terms_url],
			['Previous privacy policy', extra.privacy_previous_url],
			['Previous terms', extra.terms_previous_url],
			['Data processing agreement', extra.dpa_url],
			['Sub-processors', extra.subprocessors_url]
		]) {
			const link = screen.getByRole('link', { name });
			expect(link).toHaveAttribute('href', url);
			expect(link).toHaveAttribute('target', '_blank');
			expect(link.relList.contains('noopener')).toBe(true);
			expect(link.relList.contains('noreferrer')).toBe(true);
		}
	});

	it.each(['Got it', 'Close'])('dismisses immediately via %s', async (name) => {
		const ondismiss = show();
		await fireEvent.click(screen.getByRole('button', { name }));
		expect(ondismiss).toHaveBeenCalledTimes(1);
	});

	it.each(['Escape', 'backdrop'])('ignores %s only during the first second', async (path) => {
		const now = vi.spyOn(performance, 'now').mockReturnValue(5000);
		const ondismiss = show();
		const dialog = screen.getByRole('dialog');
		async function requestClose() {
			if (path === 'Escape') {
				// Native modal dialogs receive a cancel event on Escape.
				dialog.dispatchEvent(new Event('cancel', { cancelable: true }));
			} else {
				await fireEvent.pointerDown(dialog);
				await fireEvent.pointerUp(dialog);
				await fireEvent.click(dialog);
			}
		}
		now.mockReturnValue(5999);
		await requestClose();
		expect(ondismiss).not.toHaveBeenCalled();
		now.mockReturnValue(6000);
		await requestClose();
		expect(ondismiss).toHaveBeenCalledTimes(1);
	});
});
