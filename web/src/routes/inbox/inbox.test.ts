import { render, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

// NOT named +page.test.ts: SvelteKit's route walker rejects an unrecognised
// `+`-prefixed file in a route directory and breaks the build.

vi.mock('$app/state', () => ({
	page: { url: new URL('http://librarian.test/inbox') }
}));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));

import { badge } from '#lib/review.svelte.ts';
import { session } from '#lib/session.svelte.ts';
import Page from './+page.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';
import { admin } from '#lib/session.testsupport.ts';

afterEach(() => {
	vi.unstubAllGlobals();
	session.user = null;
	badge.count = 0;
});

describe('the inbox', () => {
	it('is the review queues, and asks for nothing else', async () => {
		session.user = admin();
		const calls = fakeFetch(() =>
			json({ groupings: [], pairs: [], alerts: [], flags: [], totals: { all: 0 } })
		);
		render(Page);
		await waitFor(() => expect(calls.some((c) => c.url.includes('/api/review'))).toBe(true));
		expect(calls.every((c) => c.url.includes('/api/review'))).toBe(true);
	});
});
