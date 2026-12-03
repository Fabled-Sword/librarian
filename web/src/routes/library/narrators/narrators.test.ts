import { render, screen, within } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

// Library → Narrators and a narrator's own page. NOT named +page.test.ts: a
// `+` file in a route directory is a route file to SvelteKit.

const nav = vi.hoisted(() => ({ params: {} as Record<string, string> }));
vi.mock('$app/state', () => ({
	page: {
		url: new URL('http://librarian.test/library/narrators'),
		get params() {
			return nav.params;
		}
	}
}));

import Tab from './+page.svelte';
import NarratorPage from './[id]/+page.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

afterEach(() => {
	vi.unstubAllGlobals();
});

const book = (id: string, title: string, series = '', position = '') => ({
	id,
	title,
	series,
	series_id: series ? 's1' : undefined,
	series_position: position,
	state: 'have',
	formats: ['audiobook'],
	edition_id: `e-${id}`,
	has_audio: true,
	has_ebook: false,
	has_cover: false
});

describe('the Narrators tab', () => {
	it('lists the narrators, each card opening their page', async () => {
		const calls = fakeFetch(() =>
			json({
				items: [{ id: 'p1', name: 'Jamie Reed', sort_name: 'reed, michael' }],
				total: 1,
				next_page: 0
			})
		);
		render(Tab);
		expect(await screen.findByText('1 narrator')).toBeTruthy();
		expect(calls.map((c) => c.url)).toContain('/api/narrators');
		const links = screen.getAllByRole('link', { name: 'Jamie Reed' });
		expect(links[0]).toHaveAttribute('href', '/library/narrators/p1');
	});
});

describe("a narrator's page", () => {
	it('lists the books they read, by series, each linked', async () => {
		nav.params = { id: 'p1' };
		fakeFetch(({ url }) =>
			url.endsWith('/books')
				? json({
						items: [
							book('w1', 'A Princess of Mars', 'Barsoom', '1'),
							book('w2', 'The Gods of Mars', 'Barsoom', '2'),
							book('w3', 'The Monster Men')
						]
					})
				: json({ id: 'p1', name: 'Jamie Reed', sort_name: 'reed, michael', books: 3 })
		);
		render(NarratorPage);
		expect(await screen.findByRole('heading', { name: 'Jamie Reed' })).toBeTruthy();
		expect(screen.getByText('Read 3 books on your shelf')).toBeTruthy();
		expect(screen.getByRole('link', { name: 'Barsoom' })).toHaveAttribute(
			'href',
			'/library/series/s1'
		);
		const series = screen.getByRole('link', { name: 'Barsoom' }).closest('.group') as HTMLElement;
		expect(within(series).getByRole('link', { name: 'A Princess of Mars' })).toHaveAttribute(
			'href',
			'/books/e-w1'
		);
		expect(screen.getByText('In no series')).toBeTruthy();
	});

	it('says an id naming nobody is not there', async () => {
		nav.params = { id: 'nope' };
		fakeFetch(() => json({ error: { code: 'not_found', message: 'No such narrator.' } }, 404));
		render(NarratorPage);
		expect(await screen.findByText('No such narrator')).toBeTruthy();
	});
});
