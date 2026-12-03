import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { session } from './session.svelte';

import {
	AuthorView,
	absenceLabel,
	CatalogueAuthors,
	blocksOf,
	coverOf,
	inSection,
	releaseYear,
	sectionsOf,
	seriesLabel,
	stateLabel,
	type CatalogueAuthor,
	type CatalogueAuthorDetail,
	type CatalogueBook
} from './authors.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';
import { admin } from '#lib/session.testsupport.ts';

function author(over: Partial<CatalogueAuthor> = {}): CatalogueAuthor {
	return { id: 'p1', name: 'Edgar Rice Burroughs', sort_name: 'Burroughs, Edgar Rice', ...over };
}

function detail(over: Partial<CatalogueAuthorDetail> = {}): CatalogueAuthorDetail {
	return { ...author(), books: 3, ...over };
}

function book(over: Partial<CatalogueBook> = {}): CatalogueBook {
	return {
		id: 'w1',
		title: 'The Monster Men',
		state: 'have',
		formats: [],
		has_audio: false,
		has_ebook: false,
		has_cover: false,
		...over
	};
}

beforeEach(() => {
	session.user = admin();
});

afterEach(() => {
	vi.unstubAllGlobals();
	session.user = null;
});

describe('the labels a book is read by', () => {
	it('names the formats you have, and says nothing about formats you do not', () => {
		expect(stateLabel(book({ state: 'have', formats: ['audiobook', 'ebook'] }))).toBe(
			'Have · audiobook, ebook'
		);
		// A book the shelf holds but whose formats this reader cannot see —
		// ACL-scoped in SQL — must still read as Have, not as "Have · ".
		expect(stateLabel(book({ state: 'have', formats: [] }))).toBe('Have');
	});

	// A book you do not have must not look like one you do: the words across
	// its cover say so.
	it('says across the cover that a book is not here', () => {
		expect(absenceLabel(book({ state: 'have', formats: ['ebook'] }))).toBe('');
		expect(absenceLabel(book({ state: 'not_here' }))).toBe('Not in your library');
		expect(stateLabel(book({ state: 'not_here' }))).toBe('Not in your library');
	});

	it('prints a series position exactly as the source gave it', () => {
		// The position is kept as text for these: parsing them to a number
		// would make '1-2' into 1 and '下' into nothing.
		expect(seriesLabel(book({ series: 'Barsoom', series_position: '1-2' }))).toBe('Barsoom 1-2');
		expect(seriesLabel(book({ series: 'The Time Machine', series_position: '下' }))).toBe(
			'The Time Machine 下'
		);
		expect(seriesLabel(book())).toBe('');
	});

	it('shows a release as its year alone', () => {
		expect(releaseYear(book({ released: '2005-04-21' }))).toBe('2005');
		expect(releaseYear(book())).toBe('');
	});
});

// SECTIONS, not a filter: a book is in every medium it is on the shelf in.
describe('which sections a book belongs in', () => {
	it('puts a book in each medium it is on the shelf in', () => {
		expect(sectionsOf(book({ formats: ['audiobook'] }))).toEqual(['audio']);
		expect(sectionsOf(book({ formats: ['ebook'] }))).toEqual(['ebook']);
		expect(sectionsOf(book({ formats: ['audiobook', 'ebook'] }))).toEqual(['audio', 'ebook']);
	});

	// A book whose medium nothing states must still have somewhere to be.
	it('keeps a book nothing says the medium of', () => {
		expect(sectionsOf(book())).toEqual(['unknown']);
	});

	// A book held as both showed the ebook's jacket among the audiobooks when
	// the card asked for the book's cover in no medium.
	it('asks for a cover in the section’s own medium', () => {
		const both = book({ id: 'w5', has_cover: true, formats: ['audiobook', 'ebook'] });
		expect(inSection(both, 'audio').cover).toBe('/api/works/w5/cover?medium=audiobook');
		expect(inSection(both, 'ebook').cover).toBe('/api/works/w5/cover?medium=ebook');
		expect(inSection(both, 'unknown').cover).toBeUndefined();
		// A cover route of its own is kept.
		const own = book({ cover: '/api/books/e9/cover', has_cover: true });
		expect(inSection(own, 'audio').cover).toBe('/api/books/e9/cover');
		expect(inSection(book({ has_cover: false }), 'audio').cover).toBeUndefined();
	});
});

describe('CatalogueAuthors', () => {
	it('asks for the shelf’s authors, page by page', async () => {
		const calls = fakeFetch(() => json({ items: [author()], next_page: 1 }));
		const cat = new CatalogueAuthors();
		await cat.load();
		expect(calls[0].url).toBe('/api/authors');
		await cat.loadMore();
		expect(calls[1].url).toBe('/api/authors?page=1');
	});

	it('drops a superseded response instead of rendering it', async () => {
		let releaseFirst!: () => void;
		const first = new Promise<void>((r) => (releaseFirst = r));

		let call = 0;
		fakeFetch(async () => {
			call++;
			if (call === 1) {
				await first;
				return json({ items: [author({ id: 'stale', name: 'STALE' })] });
			}
			return json({ items: [author({ id: 'fresh', name: 'FRESH' })] });
		});

		const cat = new CatalogueAuthors();
		const slow = cat.load();
		await cat.load();
		expect(cat.authors[0].name).toBe('FRESH');

		releaseFirst();
		await slow;
		expect(cat.authors[0].name, 'the stale response overwrote the fresh one').toBe('FRESH');
		expect(cat.loading, 'a stale response must not clear the loading flag either').toBe(false);
	});

	it('appends when loading more, and stops when the server says there is no more', async () => {
		let call = 0;
		fakeFetch(() => {
			call++;
			if (call === 1) {
				return json({ items: [author({ id: 'a', name: 'A' })], next_page: 1 });
			}
			return json({ items: [author({ id: 'b', name: 'B' })] });
		});

		const cat = new CatalogueAuthors();
		await cat.load();
		expect(cat.hasMore).toBe(true);

		await cat.loadMore();
		expect(cat.authors.map((a) => a.name)).toEqual(['A', 'B']);
		expect(cat.hasMore).toBe(false);
	});

	// A next page that fails must not take the list with it: the page renders
	// `error` INSTEAD of the grid, so a failed loadMore writing there emptied
	// the screen of authors the reader was already looking at.
	it('keeps the authors it has when the next page fails', async () => {
		let call = 0;
		fakeFetch(() => {
			call++;
			if (call === 1) return json({ items: [author({ id: 'a', name: 'A' })], next_page: 1 });
			throw new TypeError('Failed to fetch');
		});

		const cat = new CatalogueAuthors();
		await cat.load();
		await cat.loadMore();

		expect(cat.authors.map((a) => a.name)).toEqual(['A']);
		expect(cat.error, 'a failed next page hid the whole grid behind a banner').toBe('');
		expect(cat.moreError).toMatch(/reach the server/i);
		expect(cat.hasMore).toBe(true);
	});

	it('reports a failure rather than showing a stale list', async () => {
		fakeFetch(() => Promise.reject(new TypeError('Failed to fetch')));
		const cat = new CatalogueAuthors();
		await cat.load();
		expect(cat.error).toMatch(/reach the server/i);
		expect(cat.authors).toEqual([]);
		expect(cat.loading).toBe(false);
	});
});

describe('AuthorView', () => {
	/** The view reads two endpoints; the stub tells them apart. */
	function serve(a: unknown | null, books: unknown[]) {
		return fakeFetch(({ url, method }) => {
			if (method !== 'GET') return json(null, 204);
			if (url.includes('/books')) return json({ items: books });
			if (a === null) {
				return json({ error: { code: 'not_found', message: 'No such author.' } }, 404);
			}
			return json(a);
		});
	}

	it('loads the author and their books together', async () => {
		const calls = serve(detail(), [book()]);
		const view = new AuthorView();
		await view.load('p1');

		expect(view.author?.name).toBe('Edgar Rice Burroughs');
		expect(view.books).toHaveLength(1);
		// Both at once: waterfalling them would show a name above a spinner.
		expect(calls.filter((c) => c.method === 'GET')).toHaveLength(2);
	});

	// An id that names nobody is NOT an author with no books.
	it('tells a missing author apart from an author with no books', async () => {
		serve(null, []);
		const view = new AuthorView();
		await view.load('nope');

		expect(view.missing).toBe(true);
		expect(view.error, 'a 404 was reported as a failure the reader can do nothing about').toBe('');
	});
});

describe('blocksOf', () => {
	function b(over: Partial<CatalogueBook> = {}): CatalogueBook {
		return {
			id: 'w1',
			title: 'A Book',
			state: 'have',
			formats: [],
			has_audio: false,
			has_ebook: false,
			has_cover: false,
			...over
		};
	}

	// The defect this function exists to make unrepresentable: a heading
	// printed on change can open a group and never close one, so a standalone
	// after a series belonged to it. Here it cannot — a book is in exactly one
	// block.
	it('keeps a standalone out of the series before it', () => {
		const blocks = blocksOf([
			b({
				id: 'w1',
				title: 'The War of the Worlds',
				series: 'The War of the Worlds',
				series_id: 's1'
			}),
			b({ id: 'w2', title: 'The Star' })
		]);
		expect(blocks).toHaveLength(2);
		expect(blocks[0].series).toBe('The War of the Worlds');
		expect(blocks[0].books.map((x) => x.title)).toEqual(['The War of the Worlds']);
		expect(blocks[1].series).toBe('');
		expect(blocks[1].books.map((x) => x.title)).toEqual(['The Star']);
	});

	// Standalones LAST even when they arrived first, so the page's shape does
	// not depend on the order the server happened to return.
	it('puts the standalones last', () => {
		const blocks = blocksOf([
			b({ id: 'w1', title: 'Loose' }),
			b({ id: 'w2', title: 'Vol 1', series: 'Barsoom', series_id: 's1' })
		]);
		expect(blocks.map((x) => x.series)).toEqual(['Barsoom', '']);
	});

	// Series keep the order the SERVER gave them: it sorts series blocks
	// alphabetically and volumes by position, and re-sorting here would put a
	// second answer beside that one.
	it('keeps every volume of a series in one block, in arrival order', () => {
		const blocks = blocksOf([
			b({ id: 'w1', title: 'One', series: 'Barsoom', series_id: 's1' }),
			b({ id: 'w2', title: 'Two', series: 'Barsoom', series_id: 's1' }),
			b({ id: 'w3', title: 'Alpha', series: 'Pellucidar', series_id: 's2' })
		]);
		expect(blocks.map((x) => x.series)).toEqual(['Barsoom', 'Pellucidar']);
		expect(blocks[0].books).toHaveLength(2);
	});

	// A series named without an id still GROUPS.
	it('groups a series that has no id', () => {
		const blocks = blocksOf([b({ series: 'Unidentified' })]);
		expect(blocks).toHaveLength(1);
		expect(blocks[0].seriesId).toBe('');
	});

	it('is empty for no books at all', () => {
		expect(blocksOf([])).toEqual([]);
	});
});

describe('coverOf', () => {
	function b(over: Partial<CatalogueBook> = {}): CatalogueBook {
		return { id: 'w7', has_cover: false, ...over } as CatalogueBook;
	}

	// OUR origin, never the provider's: an <img> at Hardcover hands them every
	// viewer's IP and this instance's hostname on every page load.
	it('points at this instance', () => {
		expect(coverOf(b({ has_cover: true }))).toBe('/api/works/w7/cover');
	});

	it('is empty when there is no cover to ask for', () => {
		expect(coverOf(b())).toBe('');
	});
});
