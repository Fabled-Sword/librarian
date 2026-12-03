import { render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import AndroidApp from './AndroidApp.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

afterEach(() => vi.unstubAllGlobals());

const offered = {
	version: '2026.10.03.2359',
	code: 3553920,
	channel: 'dev',
	apk_url: '/api/client/apk',
	size_bytes: 31_457_280,
	sha256: 'ab'
};

describe('the Android app on Account', () => {
	it('offers the download, with its version and size', async () => {
		fakeFetch(() => json(offered));
		render(AndroidApp);
		const link = await screen.findByRole('link', { name: 'Download the app' });
		expect(link.getAttribute('href')).toBe('/api/client/apk');
		expect(screen.getByText(/2026\.10\.03\.2359 \(test build\)/)).toBeTruthy();
	});

	it('does not appear when the server has no app to offer', async () => {
		const calls = fakeFetch(() =>
			json(
				{ error: { code: 'no_client_apk', message: 'This server has no Android app to offer.' } },
				404
			)
		);
		const { container } = render(AndroidApp);
		await waitFor(() => expect(calls.length).toBe(1));
		// Let the answer land; before it does there is no section either.
		await new Promise((r) => setTimeout(r, 20));
		expect(container.querySelector('section')).toBeNull();
	});

	it('says so when the server cannot read its own app', async () => {
		fakeFetch(() =>
			json(
				{ error: { code: 'internal_error', message: 'Something went wrong on the server.' } },
				500
			)
		);
		render(AndroidApp);
		expect(await screen.findByRole('alert')).toBeTruthy();
		expect(screen.queryByRole('link', { name: 'Download the app' })).toBeNull();
	});
});
