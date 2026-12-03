// The Series shelf: one card per series with a book in the library,
// newest arrival first, its books stacked.
//
// A paged strip, unlike Continuing and New arrivals, which are twenty at
// most: a library holds hundreds of series, and the shelf continues itself
// as the reader scrolls it sideways.

import { Paged } from './paged.svelte';
import type { Book } from './catalogue.svelte';
import { count } from '#lib/format.ts';
import { oneOf } from '#lib/shelfbooks.svelte.ts';

export type SeriesCard = {
	id: string;
	name: string;
	/** The author most of its books are by. */
	author?: { id: string; name: string };
	/** How many of the series' books are in the library on screen. */
	books: number;
	latest_at: string;
	/** The first few of them, in series order. */
	stack: Book[];
	/**
	 * The first book in series order the reader has not finished — where the
	 * card starts them. Also in `stack` when the stack reaches it.
	 * Absent when every book here is finished.
	 */
	next?: Book;
};

/** Where a reader stands with a series, as the Series tab filters it. */
export const SERIES_STATES = [
	{ id: '', label: 'All' },
	{ id: 'unstarted', label: 'Not started' },
	{ id: 'reading', label: 'Reading' },
	{ id: 'finished', label: 'Finished' }
] as const;

export const SERIES_SORTS = [
	{ id: 'name', label: 'Name' },
	{ id: 'added', label: 'Newest arrival' }
] as const;

export type SeriesState = (typeof SERIES_STATES)[number]['id'];
export type SeriesSort = (typeof SERIES_SORTS)[number]['id'];

/** A Series tab view: the library, where the reader stands, and the order. */
export type SeriesQuery = { library: string; state: SeriesState; sort: SeriesSort };

/** The view an address asks for. A value it does not know is the default. */
export function seriesQueryFrom(params: { get(name: string): string | null }): SeriesQuery {
	return {
		library: params.get('library') ?? '',
		state: oneOf(params.get('state'), SERIES_STATES),
		sort: oneOf(params.get('sort'), SERIES_SORTS)
	};
}

/** The address of a view: only what differs from the default is written. */
export function seriesQueryString(q: SeriesQuery): string {
	const p = new URLSearchParams();
	if (q.library) p.set('library', q.library);
	if (q.state) p.set('state', q.state);
	if (q.sort !== SERIES_SORTS[0].id) p.set('sort', q.sort);
	const s = p.toString();
	return s ? `?${s}` : '';
}

/** "3 books" — what the card says under its name. */
export function booksLabel(n: number): string {
	return count(n, 'book');
}

/**
 * What the card's one action says: "Start" a series not begun, "Continue" a
 * book part-way through, and "Next" the book after the ones finished.
 */
export function nextVerb(c: SeriesCard): string {
	if (!c.next) return '';
	if ((c.next.progress_pct ?? 0) > 0) return 'Continue';
	return c.stack.some((b) => b.finished) ? 'Next' : 'Start';
}

/** The next book when the stack's cut left it out, drawn after the rest. */
export function nextBeyond(c: SeriesCard): Book | undefined {
	if (!c.next || c.stack.some((b) => b.id === c.next?.id)) return undefined;
	return c.next;
}

/** How many of the series' books the card does not draw. */
export function undrawn(c: SeriesCard): number {
	return Math.max(0, c.books - c.stack.length - (nextBeyond(c) ? 1 : 0));
}

/**
 * The Series shelf: one card a series, paged (Paged). A shelf that could not
 * load draws nothing, as the other strips do: the library below is right
 * there and still works. The reason is kept in `error` for a test, not shown.
 */
export class SeriesShelf extends Paged<SeriesCard> {
	/** The library on screen, or '' for every library. */
	libraryID = $state('');
	/** Where the reader stands with the series: '' for all of them. */
	state: SeriesState = '';
	/** '' newest arrival first, as Home's shelf; the Series tab names one. */
	sort: SeriesSort | '' = '';

	protected failure = {
		first: 'Could not load the series shelf.',
		more: 'Could not load more series.'
	};

	get cards(): SeriesCard[] {
		return this.items;
	}

	protected url(page: string): string {
		const q = new URLSearchParams();
		if (this.libraryID) q.set('library_id', this.libraryID);
		if (this.state) q.set('state', this.state);
		if (this.sort) q.set('sort', this.sort);
		if (page) q.set('page', page);
		const s = q.toString();
		return s ? `/api/series-shelf?${s}` : '/api/series-shelf';
	}
}
