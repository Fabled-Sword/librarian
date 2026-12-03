import { render, screen, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

// NOT named +page.test.ts — SvelteKit's route walker rejects an unrecognised
// `+`-prefixed file in a route directory, which breaks the BUILD.
//
// The id comes from the URL, because this page is DEEP-LINKABLE: that is the
// reason it is a route rather than a panel.
vi.mock('$app/state', () => ({ page: { params: { id: 'p1' } } }));

import { session } from '#lib/session.svelte.ts';
import Page from './[id]/+page.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';
import { admin } from '#lib/session.testsupport.ts';

function author(over: Record<string, unknown> = {}) {
	return {
		id: 'p1',
		name: 'Edgar Rice Burroughs',
		sort_name: 'Burroughs, Edgar Rice',
		books: 4,
		...over
	};
}

function book(over: Record<string, unknown> = {}) {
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

/** The page reads the author and their books; the stub tells them apart. */
function serve(a: unknown | null, books: unknown[]) {
	return fakeFetch(({ url, method }) => {
		if (method !== 'GET') return json(null, 204);
		if (url.includes('/books')) return json({ items: books });
		if (a === null) return json({ error: { code: 'not_found', message: 'No such author.' } }, 404);
		return json(a);
	});
}

/**
 * A book's name on its CARD CAPTION.
 *
 * Scoped to `.title` because a card draws the title twice: once as the spine
 * standing in for missing art, once as the caption. That is BookCard's shape
 * and deliberate, but it makes a bare getByText ambiguous — so the
 * tests name the one copy that is information rather than decoration.
 */
function card(title: string) {
	return screen.findByText(title, { selector: '.title' });
}

beforeEach(() => {
	session.user = admin();
});

afterEach(() => {
	vi.unstubAllGlobals();
	session.user = null;
});

describe('the author view', () => {
	it('shows who they are and how many of their books are on the shelf', async () => {
		const calls = serve(author(), [book()]);
		render(Page);

		expect(await screen.findByRole('heading', { name: 'Edgar Rice Burroughs' })).toBeTruthy();
		expect(screen.getByText('4 books on the shelf')).toBeTruthy();
		expect(calls.map((c) => c.url).sort()).toEqual(['/api/authors/p1', '/api/authors/p1/books']);
	});

	it('sorts the books into format sections with series inside them', async () => {
		serve(author(), [
			book({
				id: 'w1',
				title: 'A Princess of Mars',
				series: 'Barsoom',
				series_id: 's1',
				series_position: '1',
				formats: ['audiobook'],
				edition_id: 'e1'
			}),
			book({
				id: 'w2',
				title: 'The Gods of Mars',
				series: 'Barsoom',
				series_id: 's1',
				series_position: '2',
				formats: ['audiobook'],
				edition_id: 'e2'
			}),
			book({ id: 'w3', title: 'The Outlaw of Torn', formats: ['ebook'], edition_id: 'e3' })
		]);
		render(Page);

		await screen.findByRole('heading', { name: /Audiobooks/ });
		expect(screen.getByRole('heading', { name: /^Books/ })).toBeTruthy();
		// One series heading for the block, not one per volume.
		expect(screen.getAllByText('Barsoom')).toHaveLength(1);
	});

	// A book held in one medium is in that medium's section only: every book
	// here is on the shelf, so none reads as missing.
	it('puts a book held as an ebook under Books only, opening its copy', async () => {
		serve(author(), [
			book({
				id: 'w16',
				title: 'Aftermath',
				formats: ['ebook'],
				has_ebook: true,
				edition_id: 'e16'
			})
		]);
		render(Page);

		const books = (await screen.findByRole('heading', { name: /^Books/ })).closest('section');
		expect(screen.queryByRole('heading', { name: /Audiobooks/ })).toBeNull();
		expect(
			within(books as HTMLElement)
				.getByText('Aftermath', { selector: '.title' })
				.closest('a')
				?.getAttribute('href')
		).toBe('/books/e16');
		expect(screen.queryByText('Not in your library')).toBeNull();
	});

	// A book whose medium nothing states must not fall out of the bottom of
	// the page.
	it('keeps a book nothing says the medium of', async () => {
		serve(author(), [book({ id: 'w9', title: 'An Unlisted Book', edition_id: 'e9' })]);
		render(Page);

		expect(await card('An Unlisted Book')).toBeTruthy();
		expect(screen.getByRole('heading', { name: /Format not known/ })).toBeTruthy();
	});

	// A series heading opens a group, and the group closes before the next
	// standalone. Asserted on containment rather than on the heading being
	// present: a group that never closes still draws every heading.
	it('does not put a standalone inside the series block above it', async () => {
		serve(author(), [
			book({
				id: 'w1',
				title: 'The War of the Worlds',
				series: 'The War of the Worlds',
				series_id: 's1',
				formats: ['ebook'],
				edition_id: 'e1'
			}),
			book({ id: 'w2', title: 'The Star', formats: ['ebook'], edition_id: 'e2' })
		]);
		const { container } = render(Page);

		await card('The Star');
		const heading = screen.getByRole('heading', { name: 'The War of the Worlds' });
		const seriesBlock = heading.closest('.group');
		expect(seriesBlock).toBeTruthy();
		expect(seriesBlock!.textContent).toContain('The War of the Worlds');
		expect(seriesBlock!.textContent).not.toContain('The Star');
		// And there are two blocks, not one run of books.
		expect(container.querySelectorAll('.group').length).toBe(2);
	});

	// The provider's URL never reaches the browser: the card asks THIS
	// instance, so an <img> never hands Hardcover a viewer's IP.
	it('asks this instance for a cover, never the provider', async () => {
		serve(author(), [
			book({
				id: 'w7',
				title: 'The Monster Men',
				has_cover: true,
				formats: ['ebook'],
				edition_id: 'e7'
			})
		]);
		const { container } = render(Page);

		await card('The Monster Men');
		const srcs = [...container.querySelectorAll('img')].map((i) => i.getAttribute('src'));
		expect(srcs).toContain('/api/works/w7/cover?medium=ebook');
		expect(srcs.some((s) => s?.startsWith('http'))).toBe(false);
	});

	it('says when none of their books are on a shelf this reader can open', async () => {
		serve(author({ books: 0 }), []);
		render(Page);

		expect(await screen.findByText('No books on your shelf')).toBeTruthy();
	});

	// An id that names nobody is NOT an author with no books, and saying "no
	// books" for it sends the reader looking for books that were never the
	// problem.
	it('says no such author rather than showing an empty list', async () => {
		serve(null, []);
		render(Page);

		expect(await screen.findByText('No such author')).toBeTruthy();
		expect(screen.queryByText(/No books on your shelf/)).toBeNull();
	});
});
