// One series' page: every place in it in reading order, the copies on the
// shelf at each, where the reader is, and the series its books are also in.
//
// `.svelte.ts`, not `.ts`: in a plain `.ts` the `$state` below compiles and
// never becomes reactive.

import { api, ApiError, messageFor } from '#lib/api.ts';
import type { Book } from '#lib/catalogue.svelte.ts';
import { count, mediumLabel } from '#lib/format.ts';

/** One copy at a place: an edition the reader can open. */
export type SeriesCopy = Book & {
	/** More than one for an omnibus, which stands at each place it holds. */
	holds_works?: number;
	state: 'unread' | 'in_progress' | 'finished' | 'gave_up';
};

/**
 * One place in the series: its position as the source wrote it, and its book.
 * An absent place is a gap: a book of the series that is not in the reader's
 * library, with no copies and nothing to open.
 */
export type SeriesVolume = {
	position?: string;
	work_id?: string;
	title: string;
	copies: SeriesCopy[];
	finished?: boolean;
	absent?: boolean;
	cover_url?: string;
};

export type SeriesDetail = {
	id: string;
	name: string;
	author?: { id: string; name: string };
	books: number;
	/** How many places in the series the reader has no book at. */
	gaps?: number;
	volumes: SeriesVolume[];
	/** The first place not finished; absent when every one is. */
	next?: SeriesVolume;
	also_in: { id: string; name: string }[];
};

/** "Book 3", "Book 0.5", or '' for a place the series gives no number. */
export function seriesPlace(v: SeriesVolume): string {
	return v.position ? `Book ${v.position}` : '';
}

/** What a copy is: "Audiobook", "Ebook", or "Ebook · omnibus of 3". */
export function seriesCopyLabel(c: SeriesCopy): string {
	const medium = mediumLabel(c.format);
	return (c.holds_works ?? 1) > 1 ? `${medium} · omnibus of ${c.holds_works}` : medium;
}

/**
 * The copy a place opens on: the one the reader is part-way through, else
 * one they finished, else the first.
 */
export function seriesLeadCopy(v: SeriesVolume): SeriesCopy | undefined {
	return (
		v.copies.find((c) => c.state === 'in_progress') ??
		v.copies.find((c) => c.state === 'finished') ??
		v.copies[0]
	);
}

/** "3 books", or "3 books · 2 not in your library" when the series has gaps. */
export function seriesCount(s: SeriesDetail): string {
	const books = count(s.books, 'book');
	return s.gaps ? `${books} · ${s.gaps} not in your library` : books;
}

/** What the page's one action says: start, carry on, or go on to the next. */
export function seriesNextVerb(s: SeriesDetail): string {
	if (!s.next) return '';
	if (s.next.copies.some((c) => c.state === 'in_progress')) return 'Continue';
	return s.volumes.some((v) => v.finished) ? 'Next' : 'Start';
}

export class SeriesView {
	series = $state<SeriesDetail | null>(null);
	loading = $state(true);
	error = $state('');
	/** True when the id names no series this reader has a book of. */
	missing = $state(false);

	async load(id: string) {
		this.loading = true;
		this.error = '';
		this.missing = false;
		try {
			this.series = await api.get<SeriesDetail>(`/api/series/${encodeURIComponent(id)}`);
		} catch (err) {
			this.series = null;
			if (err instanceof ApiError && err.status === 404) this.missing = true;
			else this.error = messageFor(err, 'Could not load this series.');
		} finally {
			this.loading = false;
		}
	}
}
