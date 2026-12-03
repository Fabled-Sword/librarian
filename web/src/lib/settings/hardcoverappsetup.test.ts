import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import HardcoverAppSetup from './HardcoverAppSetup.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

afterEach(() => vi.unstubAllGlobals());

describe("setting up Librarian's app on Hardcover", () => {
	it('links straight to making the app, in a new tab', () => {
		fakeFetch();
		render(HardcoverAppSetup);
		const link = screen.getByRole('link', { name: 'Create an app on Hardcover' });
		expect(link).toHaveAttribute('href', 'https://hardcover.app/account/developer-apps/new');
		expect(link).toHaveAttribute('target', '_blank');
	});

	it('says the app works when Hardcover accepts it', async () => {
		const calls = fakeFetch(() => json({ ok: true, scopes: [] }));
		render(HardcoverAppSetup);
		await fireEvent.click(screen.getByRole('button', { name: 'Test the app' }));
		await waitFor(() =>
			expect(screen.getByRole('status')).toHaveTextContent('Hardcover accepts the app.')
		);
		expect(calls[0].url).toBe('/api/providers/hardcover/app-check');
	});

	it("names what to fix when it doesn't", async () => {
		fakeFetch(() =>
			json({
				ok: false,
				problem: 'Tick these under "Scopes this app may request": write:library.',
				refused_scopes: ['write:library'],
				scopes: []
			})
		);
		render(HardcoverAppSetup);
		await fireEvent.click(screen.getByRole('button', { name: 'Test the app' }));
		await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('write:library'));
	});

	it('asks for the client ID first when none is saved', async () => {
		fakeFetch(() =>
			json(
				{
					error: {
						code: 'validation_failed',
						message: 'Check the fields.',
						fields: { 'hardcover.client_id': "Paste the app's client ID and save it first." }
					}
				},
				422
			)
		);
		render(HardcoverAppSetup);
		await fireEvent.click(screen.getByRole('button', { name: 'Test the app' }));
		await waitFor(() =>
			expect(screen.getByRole('alert')).toHaveTextContent(
				"Paste the app's client ID and save it first."
			)
		);
	});
});
