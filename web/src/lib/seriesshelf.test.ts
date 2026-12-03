import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { scrollToSentinel } from './autoload.testsupport';
import { player } from './player.svelte';
import SeriesCardView from './SeriesCard.svelte';
import SeriesShelf from './SeriesShelf.svelte';
import { booksLabel, nextBeyond, nextVerb, undrawn, type SeriesCard } from './seriesshelf.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

// The Series shelf: one card per series, newest arrival first, its
// books stacked. The ORDER is the server's — this strip must not re-sort what
// it is handed, because the server orders by an arrival time the cards do not
// carry in a form the client could sort on.

function card(over: Partial<SeriesCard> = {}): SeriesCard {
	return {
		id: 's1',
		name: 'Barsoom',
		author: { id: 'p1', name: 'Edgar Rice Burroughs' },
		books: 3,
		latest_at: '2026-09-29T00:00:00Z',
		stack: [
			{
				id: 'b1',
				library_id: 'l1',
				title: 'A Princess of Mars',
				format: 'ebook',
				cover_url: '/c/1'
			},
			{ id: 'b2', library_id: 'l1', title: 'The Gods of Mars', format: 'ebook' },
			{
				id: 'b3',
				library_id: 'l1',
				title: 'The Warlord of Mars',
				format: 'ebook',
				cover_url: '/c/3'
			}
		],
		...over
	};
}

function serve(pages: Record<string, { items: SeriesCard[]; next_page?: number }>) {
	return fakeFetch(({ url }) => {
		const page = new URL(url, 'http://x').searchParams.get('page') ?? '';
		return json(pages[page] ?? { items: [] });
	});
}

afterEach(() => {
	vi.unstubAllGlobals();
});

describe('the Series shelf', () => {
	it('shows the series in the order the server gave, each with its count and its stack', async () => {
		const calls = serve({
			'': { items: [card(), card({ id: 's2', name: 'Tarzan', books: 1, stack: [] })] }
		});
		render(SeriesShelf, { libraryID: 'l1' });

		await waitFor(() => expect(screen.getByRole('heading', { name: 'Series' })).toBeTruthy());
		// The library on screen is what was asked for.
		expect(calls[0].url).toContain('library_id=l1');

		// The whole card is one link, to the series' page.
		const names = screen.getAllByRole('link').map((a) => a.getAttribute('aria-label'));
		expect(names).toEqual(['Barsoom, 3 books', 'Tarzan, 1 book']);
		expect(screen.getAllByRole('link')[0].getAttribute('href')).toBe('/library/series/s1');
		// Every stacked book is drawn: a cover where there is one (twice — the
		// art and its blurred fill), the title on a spine where there is not.
		expect(screen.getByText('The Gods of Mars')).toBeTruthy();
		expect(document.querySelectorAll('img.art').length).toBe(2);
	});

	it('counts its books in words', () => {
		expect(booksLabel(1)).toBe('1 book');
		expect(booksLabel(12)).toBe('12 books');
	});

	// The series shelf is a way to start reading or listening to a series in
	// one press: the card opens the series, and its button plays the next book.
	it('is one link to the series, with one wordless button that plays the next book', async () => {
		const open = vi.spyOn(player, 'open').mockResolvedValue(undefined);
		const b1 = {
			id: 'b1',
			library_id: 'l1',
			title: 'A Princess of Mars',
			format: 'audiobook',
			finished: true
		};
		const b2 = { id: 'b2', library_id: 'l1', title: 'The Gods of Mars', format: 'audiobook' };
		render(SeriesCardView, { series: card({ stack: [b1, b2], books: 2, next: b2 }) });

		// No cover is a link of its own.
		const links = screen.getAllByRole('link');
		expect(links).toHaveLength(1);
		expect(links[0].getAttribute('href')).toBe('/library/series/s1');

		// The button carries no visible words; its name is for a screen reader.
		const play = screen.getByRole('button', { name: 'Next The Gods of Mars' });
		expect(play.textContent?.trim()).toBe('');
		// Beside the link, not inside it: pressing play must not also navigate.
		expect(links[0].contains(play)).toBe(false);
		await fireEvent.click(play);
		expect(open).toHaveBeenCalledWith(b2);
		open.mockRestore();
	});

	it("opens an ebook's page rather than a player it does not have", () => {
		const b1 = { id: 'b1', library_id: 'l1', title: 'A Princess of Mars', format: 'ebook' };
		render(SeriesCardView, { series: card({ stack: [b1], books: 1, next: b1 }) });
		expect(screen.queryByRole('button')).toBeNull();
		expect(
			screen.getByRole('link', { name: 'Start A Princess of Mars' }).getAttribute('href')
		).toBe('/books/b1');
	});

	it('says Start, Continue or Next, and shows a next book past the stack after the gap', () => {
		const book = (id: string, over = {}) => ({
			id,
			library_id: 'l1',
			title: id,
			format: 'ebook',
			...over
		});
		const fresh = card({ stack: [book('a'), book('b')], books: 2, next: book('a') });
		expect(nextVerb(fresh)).toBe('Start');
		expect(nextVerb(card({ ...fresh, next: book('a', { progress_pct: 40 }) }))).toBe('Continue');
		const onward = card({
			stack: [book('a', { finished: true }), book('b')],
			books: 2,
			next: book('b')
		});
		expect(nextVerb(onward)).toBe('Next');
		expect(nextVerb(card({ next: undefined }))).toBe('');

		// Eight books, six stacked, the eighth next: the seventh is the gap.
		const long = card({
			books: 8,
			stack: ['1', '2', '3', '4', '5', '6'].map((id) => book(id, { finished: true })),
			next: book('8')
		});
		expect(nextBeyond(long)?.id).toBe('8');
		expect(undrawn(long)).toBe(1);
		expect(nextBeyond(onward)).toBeUndefined();
		expect(undrawn(onward)).toBe(0);
	});

	it('draws nothing at all when there are no series, or when it could not load', async () => {
		serve({});
		const { unmount } = render(SeriesShelf, { libraryID: 'l1' });
		await new Promise((r) => setTimeout(r, 0));
		expect(screen.queryByRole('heading', { name: 'Series' })).toBeNull();
		unmount();

		fakeFetch(() => new Response('down', { status: 500 }));
		render(SeriesShelf, { libraryID: 'l1' });
		await new Promise((r) => setTimeout(r, 0));
		expect(screen.queryByRole('heading', { name: 'Series' })).toBeNull();
		expect(screen.queryByRole('alert')).toBeNull();
	});

	it('continues itself as the strip is scrolled, with no button to press', async () => {
		const calls = serve({
			'': { items: [card()], next_page: 1 },
			'1': { items: [card({ id: 's2', name: 'Tarzan' })] }
		});
		render(SeriesShelf, { libraryID: 'l1' });
		await waitFor(() => expect(screen.getByRole('heading', { name: 'Series' })).toBeTruthy());
		expect(screen.queryByRole('button')).toBeNull();

		scrollToSentinel();
		await waitFor(() => expect(screen.getByText('Tarzan')).toBeTruthy());
		expect(calls.some((c) => c.url.includes('page=1'))).toBe(true);
	});
});
