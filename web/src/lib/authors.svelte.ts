// Authors as the shelf knows them: the people credited on a book this reader
// can open, and their books on the shelf. And the card a book is drawn as
// wherever it is met outside the shelf's own grid: an author's page, and Up
// next, where a series' next book may not be here.
//
// `.svelte.ts`, not `.ts`, and that is load-bearing: in a plain `.ts` the
// `$state` below compiles and never becomes reactive, and the symptom is a
// page that does not update with no error anywhere.

import { ApiError, api, messageFor, type Page } from './api';
import { Paged } from './paged.svelte';
import { groupBlocks, type BookBlock as SeriesBlock } from './seriesblocks';
import { mediumLabel } from './format';
import { workCover } from './stagger';

/** One author of the shelf. */
export type CatalogueAuthor = {
	id: string;
	name: string;
	sort_name: string;
	/**
	 * Where to serve this author's picture from, or absent for none. Our own
	 * origin: the picture is fetched and stored, never hotlinked.
	 */
	portrait?: string;
};

/** One author for the head of their page. */
export type CatalogueAuthorDetail = CatalogueAuthor & {
	/** How many of their books this reader can open. */
	books: number;
	/**
	 * Other spellings this person is found by: the names merges retired into
	 * this row. Absent rather than empty when there are none.
	 */
	aliases?: string[];
	/**
	 * The aliases the enrichment run joined by itself, because the author's
	 * Hardcover record lists that exact name. Unlike a merge a person made,
	 * each can be taken apart again. Absent when there are none.
	 */
	joined?: JoinedName[];
};

/** A pen name the enrichment run joined to an author by itself. */
export type JoinedName = {
	id: string;
	name: string;
	/** What the provider record that listed the name calls the author. */
	claimed_by: string;
	at: string;
};

/** One book as its card draws it. */
export type CatalogueBook = {
	/** The WORK id. Not an edition id: /api/books' id space is a different one. */
	id: string;
	title: string;
	subtitle?: string;
	released?: string;
	series?: string;
	/** The source's own string: '1-2' and '下' are real values here. */
	series_position?: string;
	series_id?: string;
	/** 'have' for a book on the shelf; 'not_here' for one that is not. */
	state: 'have' | 'not_here';
	/** The media the book exists in, as far as anything says. */
	has_audio: boolean;
	has_ebook: boolean;
	/** Formats this reader can open. Empty for a book that is not here. */
	formats: string[];
	/** The copy on the shelf this book opens, the audiobook first. */
	edition_id?: string;
	/**
	 * Whether a cover can be drawn. The card asks THIS instance at
	 * /api/works/{id}/cover, which serves the shelf's own picture or fetches
	 * the one the book's Hardcover record names; the provider's URL never
	 * reaches the browser.
	 */
	has_cover: boolean;
	/** A cover route of its own, which wins over has_cover. */
	cover?: string;
};

/** One series' worth of an author's books. */
export type BookBlock = SeriesBlock<CatalogueBook>;

/** An author's books grouped into their series, standalones last. */
export function blocksOf(books: CatalogueBook[]): BookBlock[] {
	return groupBlocks(books, (b) => ({ id: b.series_id ?? '', name: b.series ?? '' }));
}

/**
 * Where to ask THIS instance for a book's cover, or '' when there is none.
 *
 * Never the provider's own URL: an <img> pointing at Hardcover hands them
 * every viewer's IP and this instance's hostname on every page load, and
 * breaks silently the day they move the file.
 */
export function coverOf(b: CatalogueBook): string {
	if (b.cover) return b.cover;
	return b.has_cover ? workCover(b.id) : '';
}

/** The Authors grid: every author of the shelf, alphabetically, paged. */
export class CatalogueAuthors extends Paged<CatalogueAuthor> {
	total = $state<number | null>(null);

	protected failure = {
		first: 'Could not load the authors.',
		more: 'Could not load more authors.'
	};

	get authors(): CatalogueAuthor[] {
		return this.items;
	}

	protected url(page: string): string {
		return page ? `/api/authors?page=${encodeURIComponent(page)}` : '/api/authors';
	}

	protected took(page: Page<CatalogueAuthor>, first: boolean) {
		if (first) this.total = page.total ?? null;
	}

	protected lost() {
		this.total = null;
	}
}

/**
 * "Have · audiobook, ebook" or "Not in your library": the one line under a
 * book that says where it stands.
 */
export function stateLabel(book: CatalogueBook): string {
	if (book.state !== 'have') return 'Not in your library';
	return book.formats.length > 0 ? `Have · ${book.formats.join(', ')}` : 'Have';
}

/**
 * What a book NOT on the shelf says across its cover, or '' for one you have.
 * Absence is said in words on the art itself, so it cannot be mistaken for a
 * book you have at a glance.
 */
export function absenceLabel(book: CatalogueBook): string {
	return book.state === 'have' ? '' : 'Not in your library';
}

/**
 * "Barsoom 2" or "": where a book sits in its series. The position is printed
 * as the source gave it, never parsed, so '1-2' and '下' survive display.
 */
export function seriesLabel(book: CatalogueBook): string {
	if (!book.series) return '';
	return book.series_position ? `${book.series} ${book.series_position}` : book.series;
}

/** "2006": the year alone, which is what a list of an author's books is read by. */
export function releaseYear(book: CatalogueBook): string {
	return book.released ? book.released.slice(0, 4) : '';
}

/** What a merge or a rename answers: the spellings it could not keep as aliases. */
type Unrecorded = { unrecorded?: string[] };

/** One author's page: who they are, and their books on the shelf. */
export class AuthorView {
	author = $state<CatalogueAuthorDetail | null>(null);
	books = $state<CatalogueBook[]>([]);
	loading = $state(true);
	error = $state('');
	/** True when the id names nothing, so the page says so rather than "no books". */
	missing = $state(false);
	writeError = $state('');
	marking = $state<Record<string, boolean>>({});
	/**
	 * Spellings the last merge could NOT keep, because another author already
	 * answers to them. Not an error, since the merge landed, but the page has
	 * to say it, or the duplicate can come back and nothing warned anyone.
	 */
	unrecorded = $state<string[]>([]);

	/** Read the author and their books. */
	async load(id: string) {
		this.loading = true;
		this.error = '';
		this.missing = false;
		try {
			// Both at once: the header and the books are one screen, and
			// waterfalling them would show a name above a spinner.
			const [author, books] = await Promise.all([
				api.get<CatalogueAuthorDetail>(`/api/authors/${encodeURIComponent(id)}`),
				api.get<Page<CatalogueBook>>(`/api/authors/${encodeURIComponent(id)}/books`)
			]);
			this.author = author;
			this.books = books.items;
		} catch (err) {
			if (err instanceof ApiError && err.status === 404) {
				this.missing = true;
			} else {
				this.error = messageFor(err, 'Could not load this author.');
			}
			this.author = null;
			this.books = [];
		} finally {
			this.loading = false;
		}
	}

	/**
	 * Declare that two author rows are one person: `retireID` disappears into
	 * the author this page is showing.
	 *
	 * IRREVERSIBLE, and the page says so before asking. Nothing here softens
	 * that — there is no undo to offer, because the retired row is deleted once
	 * its credits have moved.
	 *
	 * `name` is what the survivor is called afterwards, and it has to be asked
	 * for rather than derived: before the merge there are two names to choose
	 * between and afterwards there is one row, so no rule is left that could
	 * pick. Empty keeps this page's name.
	 *
	 * Reloads on success: the list of books has just changed size and the
	 * header has a new name and a new alias.
	 */
	merge(keepID: string, retireID: string, name: string): Promise<boolean> {
		const url = `/api/authors/${encodeURIComponent(keepID)}/merge`;
		return this.#write(keepID, url, 'Could not merge those two authors.', true, () =>
			api.post<Unrecorded>(url, { retire: retireID, name })
		);
	}

	/**
	 * Correct how this author's name is written — "Guy De Maupassant" to "Aaron
	 * de Orive". The server locks it, so a provider's spelling never
	 * writes over it again, and keeps the old spelling as another name when
	 * the change is more than case. Reloads, since the header changes.
	 */
	rename(id: string, name: string): Promise<boolean> {
		const url = `/api/authors/${encodeURIComponent(id)}/name`;
		return this.#write(id, url, 'Could not rename this author.', true, () =>
			api.put<Unrecorded>(url, { name })
		);
	}

	/**
	 * Take apart a pen name the enrichment run joined to this author:
	 * the name becomes an author of its own again, with its books, and the
	 * run does not join the two again. Reloads, since the list of books shrinks.
	 */
	undoJoin(authorID: string, joinID: string): Promise<boolean> {
		const url = `/api/authors/${encodeURIComponent(authorID)}/joined/${encodeURIComponent(joinID)}/undo`;
		return this.#write(
			authorID,
			url,
			'Could not take that name apart from this author.',
			false,
			() => api.post(url, {})
		);
	}

	/**
	 * One write about author `id`: `url` is marked busy while it runs, and the
	 * page reloads once it has gone, since every write here changes its header
	 * or its books. False when it failed, with the reason in writeError.
	 *
	 * `reports` is a write that answers with the spellings it could not record
	 * (merge, rename): the list is cleared as it starts and replaced when it
	 * succeeds. Undoing a join reports none and leaves the list as it was.
	 */
	async #write(
		id: string,
		url: string,
		failure: string,
		reports: boolean,
		send: () => Promise<unknown>
	): Promise<boolean> {
		this.writeError = '';
		if (reports) this.unrecorded = [];
		this.marking = { ...this.marking, [url]: true };
		try {
			const done = (await send()) as Unrecorded | undefined;
			// KEPT AND SHOWN. The write succeeded, so this is not an error — but a
			// spelling another author already claims did not become an alias here,
			// which means a lookup using it will still miss. Reporting nothing
			// would make a merge that half-held look like one that held.
			if (reports) this.unrecorded = done?.unrecorded ?? [];
			await this.load(id);
			return true;
		} catch (err) {
			this.writeError = messageFor(err, failure);
			return false;
		} finally {
			const { [url]: _gone, ...rest } = this.marking;
			this.marking = rest;
		}
	}
}

/** Authors whose name, or whose retired spelling, contains `query`. */
export async function searchAuthors(query: string): Promise<CatalogueAuthor[]> {
	const q = query.trim();
	if (q === '') return [];
	const res = await api.get<Page<CatalogueAuthor>>(`/api/authors?q=${encodeURIComponent(q)}`);
	return res.items;
}

/**
 * Which sections of the author page a book belongs in: every medium it is on
 * the shelf in. 'unknown' is the home of a book whose medium nothing states,
 * so no book can drop out of the bottom of the page.
 */
export type BookSection = 'audio' | 'ebook' | 'unknown';

export function sectionsOf(book: CatalogueBook): BookSection[] {
	const out: BookSection[] = [];
	if (book.formats.includes('audiobook') || book.has_audio) out.push('audio');
	if (book.formats.includes('ebook') || book.has_ebook) out.push('ebook');
	return out.length > 0 ? out : ['unknown'];
}

/**
 * The book as its card in one section shows it: its cover asked for in that
 * medium, so a book held as both shows the audiobook's art among the
 * audiobooks and the ebook's jacket among the books, as each edition's own
 * page does.
 */
export function inSection(book: CatalogueBook, section: BookSection): CatalogueBook {
	const medium = section === 'audio' ? 'audiobook' : section === 'ebook' ? 'ebook' : '';
	if (!medium || book.cover || !book.has_cover) return book;
	return { ...book, cover: workCover(book.id, medium) };
}

/** One medium of a book as a card names it: which, and whether it is here. */
export type MediumMark = { medium: 'audiobook' | 'ebook'; label: string; held: boolean };

/**
 * The audiobook and the ebook of a book, each marked held or not. A medium is
 * named when it is on the shelf or the provider lists an edition of it; the
 * audiobook first, as the author page's sections run. Empty when nothing says
 * either: the provider's flags are missing for one book in seven, so silence
 * is not "there is none".
 */
export function mediaOf(book: CatalogueBook): MediumMark[] {
	const out: MediumMark[] = [];
	const audio = book.formats.includes('audiobook');
	const ebook = book.formats.includes('ebook');
	if (audio || book.has_audio)
		out.push({ medium: 'audiobook', label: mediumLabel('audiobook'), held: audio });
	if (ebook || book.has_ebook)
		out.push({ medium: 'ebook', label: mediumLabel('ebook'), held: ebook });
	return out;
}
