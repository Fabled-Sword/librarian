import { render, screen } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { session } from '#lib/session.svelte.ts';
import Page from './+page.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';
import { admin, reader } from '#lib/session.testsupport.ts';

// NOT named +page.test.ts. SvelteKit's route walker treats every `+`-prefixed
// file in a route directory as a route file and rejects one it does not
// recognise, so a test named that way breaks the BUILD rather than failing a
// test.

function serve(authors: unknown[], total?: number) {
	return fakeFetch(() => json({ items: authors, ...(total !== undefined ? { total } : {}) }));
}

function author(over: Record<string, unknown> = {}) {
	return { id: 'p1', name: 'Edgar Rice Burroughs', sort_name: 'Burroughs, Edgar Rice', ...over };
}

afterEach(() => {
	vi.unstubAllGlobals();
	session.user = null;
});

describe('the Authors grid', () => {
	it('draws a card per author of the shelf, linked to their own page', async () => {
		session.user = admin();
		const calls = serve([author(), author({ id: 'p2', name: 'Jules Verne' })], 2);
		render(Page);

		await screen.findByText('Edgar Rice Burroughs');
		expect(calls[0].url).toBe('/api/authors');
		expect(screen.getByText('2 authors')).toBeTruthy();
		const links = screen
			.getAllByRole('link')
			.map((a) => a.getAttribute('href'))
			.filter((h) => h?.startsWith('/library/authors/'));
		expect(links).toContain('/library/authors/p1');
		expect(links).toContain('/library/authors/p2');
	});

	it('shows a portrait when there is one, and initials when there is not', async () => {
		session.user = admin();
		serve([
			author({ portrait: '/api/assets/a1' }),
			author({ id: 'p2', name: 'Jules Verne', sort_name: 'Verne, Jules' })
		]);
		render(Page);

		await screen.findByText('Edgar Rice Burroughs');
		// Served from OUR origin, never hotlinked from the provider.
		expect(document.querySelector('img')?.getAttribute('src')).toBe('/api/assets/a1');
		expect(screen.getByText('JV')).toBeTruthy();
	});

	it('tells an admin how authors arrive when there are none', async () => {
		session.user = admin();
		serve([]);
		render(Page);

		expect(await screen.findByText('No authors yet')).toBeTruthy();
		expect(screen.getByRole('link', { name: /Scan a library/ })).toBeTruthy();
	});

	it('tells a reader the shelf is empty, with nothing to press', async () => {
		session.user = reader();
		serve([]);
		render(Page);

		expect(await screen.findByText('No authors yet')).toBeTruthy();
		expect(screen.queryByRole('link', { name: /Scan a library/ })).toBeNull();
	});
});
