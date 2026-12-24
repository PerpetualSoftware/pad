import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api, PadApiError } from '#lib/api/client.ts';
import ConfirmDialog from '#lib/components/ConfirmDialog.svelte';
import { confirmDialog } from '#lib/stores/confirmDialog.svelte.ts';
import type { AdminLegalNotice } from '#lib/types/index.ts';
import SettingsPage from './+page.svelte';

vi.mock('#lib/stores/admin.svelte.ts', () => ({
	adminFetch: vi.fn(async () => null),
	adminPatch: vi.fn(),
	adminPost: vi.fn(),
	getCSRFToken: () => '',
	adminStore: { stats: null }
}));

const published: AdminLegalNotice = {
	version: 'v1',
	documents: ['privacy', 'terms'],
	summary: 'Our privacy policy and terms have changed.',
	effective_date: '2026-12-29',
	privacy_url: 'https://example.com/privacy',
	terms_url: 'https://example.com/terms',
	privacy_previous_url: 'https://example.com/old-privacy',
	terms_previous_url: 'https://example.com/old-terms',
	published_at: '2026-12-01T17:15:00Z'
};

const notices = api.admin.legalNotice;
beforeEach(() => {
	vi.spyOn(api.admin, 'getDecisionSettings').mockReturnValue(new Promise(() => {}));
	vi.spyOn(api.admin, 'getMCPSettings').mockReturnValue(new Promise(() => {}));
	vi.spyOn(api.admin, 'getAppsSettings').mockReturnValue(new Promise(() => {}));
	vi.spyOn(notices, 'get').mockResolvedValue({ notice: published });
	vi.spyOn(notices, 'put').mockImplementation(async notice => ({
		notice: { ...notice, published_at: published.published_at }
	}));
	vi.spyOn(notices, 'delete').mockResolvedValue(undefined);
});

afterEach(() => {
	cleanup();
	confirmDialog.abandonAll();
	vi.restoreAllMocks();
});

async function openSettings() {
	render(SettingsPage);
	await screen.findByRole('heading', { name: 'Policy notice' });
	return screen.findByLabelText('Version');
}

describe('admin policy notice', () => {
	it('loads the published notice, its links and publication time', async () => {
		expect(await openSettings()).toHaveValue(published.version);
		expect(notices.get).toHaveBeenCalledTimes(1);
		expect(screen.getByLabelText('Privacy policy')).toBeChecked();
		expect(screen.getByLabelText('Terms of service')).toBeChecked();
		expect(screen.getByLabelText('Summary')).toHaveValue(published.summary);
		expect(screen.getByLabelText('Effective date')).toHaveValue(published.effective_date);
		expect(screen.getByLabelText('Privacy policy URL')).toHaveValue(published.privacy_url);
		expect(screen.getByLabelText('Terms URL')).toHaveValue(published.terms_url);
		expect(screen.getByLabelText('Previous privacy policy URL')).toHaveValue(published.privacy_previous_url);
		expect(screen.getByLabelText('Previous terms URL')).toHaveValue(published.terms_previous_url);
		expect(screen.getByText(/^Published /)).toHaveTextContent(new Date(published.published_at).toLocaleString());
	});

	it('publishes the edited fields and only includes URLs for selected extra documents', async () => {
		await fireEvent.input(await openSettings(), { target: { value: 'v2' } });
		const summary = screen.getByLabelText('Summary');
		await fireEvent.input(summary, { target: { value: 'New terms' } });
		expect(screen.getByText('9/400')).toBeInTheDocument();
		await fireEvent.click(screen.getByLabelText('Privacy policy'));
		await fireEvent.click(screen.getByLabelText('Sub-processors'));
		const url = screen.getByLabelText('Sub-processors URL');
		expect(url).toBeRequired();
		await fireEvent.input(url, { target: { value: 'https://example.com/list' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Publish' }));
		const { published_at, ...fields } = published;
		expect(notices.put).toHaveBeenCalledExactlyOnceWith({
			...fields, version: 'v2', summary: 'New terms', documents: ['terms', 'subprocessors'],
			subprocessors_url: 'https://example.com/list'
		});
	});

	it('prevents Enter from inserting a line break in the summary', async () => {
		await openSettings();
		const summary = screen.getByLabelText('Summary');
		expect(await fireEvent.keyDown(summary, { key: 'Enter' })).toBe(false);
	});

	it.each(['\n', '\r\n\r\n'])('replaces %j with one space in the published summary', async (breaks) => {
		await openSettings();
		const summary = screen.getByLabelText('Summary');
		await fireEvent.input(summary, { target: { value: 'first line' + breaks + 'second line' } });
		expect(summary).toHaveValue('first line second line');
		await fireEvent.click(screen.getByRole('button', { name: 'Publish' }));
		expect(notices.put).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
			summary: 'first line second line'
		}));
	});

	it('limits the summary to 400 characters counted like the server', async () => {
		await openSettings();
		const summary = screen.getByLabelText('Summary');
		const full = 'a'.repeat(399) + '🌎';
		await fireEvent.input(summary, { target: { value: full + '!' } });
		expect(summary).toHaveValue(full);
		expect(screen.getByText('400/400')).toBeInTheDocument();
	});

	it('starts empty and requires a DPA URL only while its document is selected', async () => {
		vi.mocked(notices.get).mockResolvedValue({ notice: null });
		expect(await openSettings()).toHaveValue('');
		expect(screen.queryByRole('button', { name: 'Remove' })).toBeNull();
		expect(screen.queryByLabelText('DPA URL')).toBeNull();
		const dpa = screen.getByLabelText('Data processing agreement');
		await fireEvent.click(dpa);
		expect(screen.getByLabelText('DPA URL')).toBeRequired();
		await fireEvent.click(dpa);
		expect(screen.queryByLabelText('DPA URL')).toBeNull();
	});

	it('shows the field message from a 400 validation error and keeps the draft', async () => {
		vi.mocked(notices.put).mockRejectedValue(new PadApiError({
			code: 'validation_error', message: 'Invalid version'
		}));
		const version = await openSettings();
		await fireEvent.input(version, { target: { value: 'bad version' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Publish' }));
		expect(await screen.findByText('Invalid version')).toBeInTheDocument();
		expect(version).toHaveValue('bad version');
	});

	it('only deletes after confirmation and clears the published state', async () => {
		render(ConfirmDialog);
		await openSettings();
		const remove = screen.getByRole('button', { name: 'Remove' });
		await fireEvent.click(remove);
		const dialog = screen.getByRole('dialog');
		expect(dialog).toHaveTextContent("Remove the policy notice? People who have not seen it yet won't see it. Records of who saw it are kept.");
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
		expect(notices.delete).not.toHaveBeenCalled();
		await fireEvent.click(remove);
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Remove' }));
		expect(notices.delete).toHaveBeenCalledTimes(1);
		expect(screen.queryByRole('button', { name: 'Remove' })).toBeNull();
		expect(screen.queryByText(/^Published /)).toBeNull();
	});
});
