import { fireEvent, render, screen, within } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

// Library → Series and a series' own page. NOT named +page.test.ts: a `+`
// file in a route directory is a route file to SvelteKit.

vi.mock('$app/state', () => import('#lib/nav.testsupport.ts'));
vi.mock('$app/navigation', () => import('#lib/nav.testsupport.ts'));

import Tab from './+page.svelte';
import SeriesPage from './[id]/+page.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';
import { seriesQueryFrom, seriesQueryString } from '#lib/seriesshelf.svelte.ts';
import { nav } from '#lib/nav.testsupport.ts';

nav.at('http://librarian.test/library/series');

const LIBRARIES = [
	{ id: 'l1', name: 'Audiobooks', format: 'audiobook' },
	{ id: 'l2', name: 'Books', format: 'ebook' }
];

function card(over: Record<string, unknown> = {}) {
	return {
		id: 's1',
		name: 'The Long Road',
		books: 2,
		latest_at: '2026-01-01T00:00:00Z',
		stack: [{ id: 'e1', library_id: 'l1', title: 'First Steps', format: 'audiobook' }],
		...over
	};
}

afterEach(() => {
	vi.unstubAllGlobals();
	nav.at('http://librarian.test/library/series');
	localStorage.clear();
});

describe('the Series tab', () => {
	it('asks for the first library by name, and each card opens its series', async () => {
		const calls = fakeFetch((call) =>
			call.url.startsWith('/api/libraries')
				? json({ items: LIBRARIES })
				: json({ items: [card()], next_page: 0 })
		);
		render(Tab);

		await screen.findByText('The Long Road');
		expect(calls.map((c) => c.url)).toContain('/api/series-shelf?library_id=l1&sort=name');
		expect(screen.getByRole('link', { name: 'The Long Road, 2 books' })).toHaveAttribute(
			'href',
			'/library/series/s1'
		);
	});

	it('writes a state pressed into the address', async () => {
		fakeFetch((call) =>
			call.url.startsWith('/api/libraries') ? json({ items: LIBRARIES }) : json({ items: [card()] })
		);
		render(Tab);
		await screen.findByText('The Long Road');

		await fireEvent.click(screen.getByRole('button', { name: 'Reading' }));
		expect(nav.goto).toHaveBeenCalledWith('/library/series?library=l1&state=reading', {
			replace: true,
			reset: false
		});
	});

	it('tells a reader with no library that nothing is shared with them, not that there are no series', async () => {
		fakeFetch((call) =>
			call.url.startsWith('/api/libraries') ? json({ items: [] }) : json({ items: [] })
		);
		render(Tab);

		expect(await screen.findByText('Nothing shared with you yet')).toBeTruthy();
		expect(screen.queryByText('No series yet')).not.toBeInTheDocument();
	});

	it('reads its view from the address, name first by default', () => {
		expect(seriesQueryFrom(new URLSearchParams('state=gave_up&sort=added'))).toEqual({
			library: '',
			state: '',
			sort: 'added'
		});
		expect(seriesQueryString({ library: '', state: '', sort: 'name' })).toBe('');
	});
});

const SERIES = {
	id: 's1',
	name: 'The Long Road',
	author: { id: 'p1', name: 'A. Writer' },
	books: 3,
	volumes: [
		{
			position: '1',
			work_id: 'w1',
			title: 'First Steps',
			finished: true,
			copies: [
				{ id: 'e1', library_id: 'l1', title: 'First Steps', format: 'audiobook', state: 'unread' },
				{ id: 'e2', library_id: 'l2', title: 'First Steps', format: 'ebook', state: 'finished' }
			]
		},
		{
			position: '2',
			work_id: 'w2',
			title: 'Second Wind',
			copies: [
				{
					id: 'e3',
					library_id: 'l2',
					title: 'Road Omnibus',
					format: 'ebook',
					holds_works: 2,
					state: 'in_progress',
					progress_pct: 40
				}
			]
		},
		{
			position: '3',
			work_id: 'w3',
			title: 'Third Turn',
			copies: [
				{
					id: 'e3',
					library_id: 'l2',
					title: 'Road Omnibus',
					format: 'ebook',
					holds_works: 2,
					state: 'in_progress'
				}
			]
		}
	],
	also_in: [{ id: 's9', name: 'The Wide World' }]
};

describe('a series page', () => {
	it('lists each place in order, with every copy held linked to its book', async () => {
		nav.params = { id: 's1' };
		const calls = fakeFetch(() => json({ ...SERIES, next: SERIES.volumes[1] }));
		render(SeriesPage);

		// The places, once loaded: the placeholders drawn while loading are list items too.
		const rows = (await screen.findAllByText(/^Book \d$/)).map((n) => n.textContent);
		expect(calls.map((c) => c.url)).toContain('/api/series/s1');
		expect(rows).toEqual(['Book 1', 'Book 2', 'Book 3']);

		const first = screen.getByText('First Steps', { selector: 'a.title' }).closest('li');
		const copies = within(first as HTMLElement).getByRole('list', { name: 'Copies held' });
		expect(
			within(copies)
				.getAllByRole('link')
				.map((a) => [a.textContent, a.getAttribute('href')])
		).toEqual([
			['Audiobook', '/books/e1'],
			['Ebook', '/books/e2']
		]);
		// Finished is any copy, and the place opens on the copy that was read.
		expect(within(first as HTMLElement).getByText('Finished')).toBeTruthy();
		expect(screen.getByText('First Steps', { selector: 'a.title' })).toHaveAttribute(
			'href',
			'/books/e2'
		);
		// The omnibus stands at both places it holds.
		expect(screen.getAllByText('Ebook · omnibus of 2')).toHaveLength(2);
	});

	it('carries the reader on, and links the author and the other series', async () => {
		nav.params = { id: 's1' };
		fakeFetch(() => json({ ...SERIES, next: SERIES.volumes[1] }));
		render(SeriesPage);

		const go = await screen.findByRole('link', { name: 'Continue: Second Wind' });
		expect(go).toHaveAttribute('href', '/books/e3');
		expect(screen.getByRole('link', { name: 'A. Writer' })).toHaveAttribute(
			'href',
			'/library/authors/p1'
		);
		expect(screen.getByRole('link', { name: 'The Wide World' })).toHaveAttribute(
			'href',
			'/library/series/s9'
		);
		expect(screen.getByText('40% through')).toBeTruthy();
	});

	it('shows the books it does not hold as gaps, with nothing to press', async () => {
		nav.params = { id: 's1' };
		const gap = {
			position: '1.5',
			title: 'Interlude',
			copies: [],
			absent: true,
			cover_url: '/api/assets/a9'
		};
		const volumes = [SERIES.volumes[0], gap, ...SERIES.volumes.slice(1)];
		fakeFetch(() => json({ ...SERIES, gaps: 1, volumes, next: SERIES.volumes[1] }));
		render(SeriesPage);

		const rows = (await screen.findAllByText(/^Book [\d.]+$/)).map((n) => n.textContent);
		expect(rows).toEqual(['Book 1', 'Book 1.5', 'Book 2', 'Book 3']);
		const place = screen.getByText('Interlude').closest('li') as HTMLElement;
		expect(within(place).getByText('Not in your library')).toBeTruthy();
		expect(within(place).queryAllByRole('link')).toHaveLength(0);
		expect(screen.getByText('3 books · 1 not in your library')).toBeTruthy();
		// The reader carries on at a book they have, never at a gap.
		expect(screen.getByRole('link', { name: 'Continue: Second Wind' })).toBeTruthy();
	});

	it('says a series it cannot show is not there, rather than empty', async () => {
		nav.params = { id: 'nope' };
		fakeFetch(() => json({ error: { code: 'not_found', message: 'No such series.' } }, 404));
		render(SeriesPage);
		expect(await screen.findByText('No such series')).toBeTruthy();
	});
});
