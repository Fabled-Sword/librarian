import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import Page from './[id]/+page.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

// NOT named +page.test.ts — SvelteKit's route walker rejects an unrecognised
// `+`-prefixed file in a route directory, which breaks the BUILD rather than
// failing a test. Same reason review/queue.test.ts is named as it is.

vi.mock('$app/state', () => ({ page: { params: { id: 'b1' } } }));

const BOOK = {
	id: 'b1',
	library_id: 'l1',
	title: 'The Monster Men',
	format: 'ebook',
	authors: ['Edgar Rice Burroughs']
};

/**
 * Serves the book, then whatever each write should answer with.
 *
 * `writes` is consumed in order, so a test can stage "the second undo leaves it
 * still finished" — the case a client that flipped a boolean would get wrong.
 */
function serve(
	book: Record<string, unknown>,
	writes: Record<string, unknown>[] = [],
	highlights: unknown[] = []
) {
	let n = 0;
	return fakeFetch(({ url, method }) => {
		if (method !== 'GET') return json(writes[n++] ?? { finished: false });
		if (url.includes('/covers')) return json({ items: [] });
		if (url.includes('/highlights')) return json({ highlights });
		// The series strip's own read: nothing else in the series.
		if (url.includes('/series/')) return json({ items: [] });
		return json(book);
	});
}

afterEach(() => vi.unstubAllGlobals());

describe('the book detail page', () => {
	// One card per book on a shelf: the copies it folded, the other
	// format and the omnibus are reached from the page, each its own link.
	it('lists the other copies of the book, each opening that copy', async () => {
		serve({
			...BOOK,
			copies: [
				{ id: 'a1', format: 'audiobook' },
				{ id: 'e2', format: 'ebook', edition: 'Dramatized Adaptation' },
				{ id: 'o1', format: 'ebook', collection: 'The Mad King' }
			]
		});
		render(Page);

		await waitFor(() => expect(screen.getByText(/Also here/)).toBeInTheDocument());
		expect(screen.getByRole('link', { name: 'Audiobook' })).toHaveAttribute('href', '/books/a1');
		expect(screen.getByRole('link', { name: 'Ebook (Dramatized Adaptation)' })).toHaveAttribute(
			'href',
			'/books/e2'
		);
		expect(screen.getByRole('link', { name: 'The Mad King (Ebook)' })).toHaveAttribute(
			'href',
			'/books/o1'
		);
	});

	it('says nothing about other copies when there are none', async () => {
		serve(BOOK);
		render(Page);
		await waitFor(() =>
			expect(screen.getByRole('heading', { name: 'The Monster Men' })).toBeInTheDocument()
		);
		expect(screen.queryByText(/Also here/)).not.toBeInTheDocument();
	});

	// The ask was "is there a way to mark items as read". There was no button:
	// finished_records and its queries existed with no handler.
	it('offers to mark an unread book as read', async () => {
		const calls = serve(BOOK, [
			{ finished: true, finished_at: '2026-09-06T12:00:00Z', times_finished: 1 }
		]);
		render(Page);

		// By ROLE: a coverless book draws its title twice — once as the heading
		// and once inside the spine placeholder standing in for the jacket.
		await waitFor(() =>
			expect(screen.getByRole('heading', { name: 'The Monster Men' })).toBeInTheDocument()
		);
		await fireEvent.click(screen.getByRole('button', { name: 'Mark read' }));

		await waitFor(() => {
			const post = calls.find((c) => c.method === 'POST');
			expect(post?.url).toContain('/api/books/b1/finished');
		});
		// The button becomes its own undo, and the page says when.
		await waitFor(() =>
			expect(screen.getByRole('button', { name: 'Mark unread' })).toBeInTheDocument()
		);
		expect(screen.getByText(/Read on/)).toBeInTheDocument();
	});

	// Looking after a book is two menus, not six buttons, and only for
	// someone the server would let do it: a button that can only fail is
	// worse than none.
	it('offers Edit and Something wrong only to a manager of the library', async () => {
		serve(BOOK);
		const first = render(Page);
		await waitFor(() =>
			expect(screen.getByRole('button', { name: 'Mark read' })).toBeInTheDocument()
		);
		expect(screen.queryByRole('button', { name: /^Edit/ })).not.toBeInTheDocument();
		expect(screen.queryByRole('button', { name: /^Something wrong/ })).not.toBeInTheDocument();
		first.unmount();

		serve({ ...BOOK, can_edit: true });
		render(Page);
		const edit = await screen.findByRole('button', { name: /^Edit/ });
		await fireEvent.click(edit);
		expect(screen.getAllByRole('menuitem').map((i) => i.textContent?.trim())).toEqual([
			'Edit details'
		]);
		await fireEvent.click(screen.getByRole('menuitem', { name: 'Edit details' }));
		expect(screen.queryByRole('menu')).not.toBeInTheDocument();
		await waitFor(() => expect(screen.getByLabelText('Title')).toHaveValue('The Monster Men'));

		await fireEvent.click(screen.getByRole('button', { name: /^Something wrong/ }));
		expect(screen.getAllByRole('menuitem').map((i) => i.textContent?.trim())).toEqual([
			'The details are wrong',
			'This is a different book'
		]);
		await fireEvent.click(screen.getByRole('menuitem', { name: 'The details are wrong' }));
		expect(screen.getByLabelText(/What looks wrong/)).toBeInTheDocument();
	});

	// Highlights and notes made in the reader, on the book's
	// page: the reader's own and others' shared, and the lot to download.
	it("lists an ebook's notes, the shared ones under their reader's name", async () => {
		serve(
			BOOK,
			[],
			[
				{
					id: 'h1',
					color: 'green',
					mine: true,
					shared: true,
					excerpt: 'Carter woke',
					note: 'Opening.',
					section: 'Chapter 1'
				},
				{ id: 'h2', color: 'pink', mine: false, shared: true, by: 'Sam', note: 'Discuss at club.' }
			]
		);
		render(Page);
		expect(await screen.findByRole('heading', { name: 'Notes on this book' })).toBeInTheDocument();
		expect(screen.getByText('Carter woke')).toBeInTheDocument();
		expect(screen.getByText('Opening.')).toBeInTheDocument();
		expect(screen.getByText("Shared with this book's readers")).toBeInTheDocument();
		expect(screen.getByText('— Sam')).toBeInTheDocument();
		expect(screen.getByRole('link', { name: 'Download as Markdown' })).toHaveAttribute(
			'href',
			'/api/books/b1/notes.md'
		);
	});

	it('shows no notes section for a book with none', async () => {
		serve(BOOK);
		render(Page);
		await screen.findByRole('button', { name: 'Mark read' });
		expect(screen.queryByRole('heading', { name: 'Notes on this book' })).toBeNull();
	});

	// An EBOOK: read in the reader, and marked read the same way.
	it('offers an ebook to read, and to mark as read', async () => {
		serve(BOOK);
		render(Page);
		await waitFor(() =>
			expect(screen.getByRole('button', { name: 'Mark read' })).toBeInTheDocument()
		);
		expect(screen.getByRole('link', { name: 'Read' })).toHaveAttribute(
			'href',
			`/books/${BOOK.id}/read`
		);
		expect(screen.queryByText(/reader is not built yet/)).toBeNull();
	});

	// finished_records is a HISTORY. A re-read is a second row, and saying only
	// "Read" would throw away the one thing the history is for.
	it('says how many times a re-read book has been read', async () => {
		serve({ ...BOOK, finished: true, finished_at: '2026-09-06T12:00:00Z', times_finished: 3 });
		render(Page);
		await waitFor(() => expect(screen.getByText(/Read 3 times/)).toBeInTheDocument());
		expect(screen.getByText(/most recently on/)).toBeInTheDocument();
	});

	// THE CASE A GUESSED BOOLEAN GETS WRONG. Undo removes the most recent
	// record only, so a book finished twice is STILL FINISHED afterwards. A
	// client that flipped `finished` locally would clear the tick on a book the
	// reader has read.
	it('keeps the mark when undoing one of two readings', async () => {
		serve({ ...BOOK, finished: true, finished_at: '2026-09-06T12:00:00Z', times_finished: 2 }, [
			{ finished: true, finished_at: '2019-01-02T12:00:00Z', times_finished: 1 }
		]);
		render(Page);

		await waitFor(() => expect(screen.getByText(/Read 2 times/)).toBeInTheDocument());
		await fireEvent.click(screen.getByRole('button', { name: 'Mark unread' }));

		// Still read, and now showing the OLDER reading rather than nothing.
		await waitFor(() => expect(screen.getByText(/Read on/)).toBeInTheDocument());
		expect(screen.getByRole('button', { name: 'Mark unread' })).toBeInTheDocument();
		expect(screen.queryByRole('button', { name: 'Mark read' })).not.toBeInTheDocument();
	});

	// The page had a format, a runtime and nothing to read. Every field here was
	// already in the database — the blurb and the year were being discarded at
	// ingest, and the rest had nowhere to go in the payload.
	it('shows what the catalogue actually knows about the book', async () => {
		serve({
			...BOOK,
			subtitle: 'Voyages Extraordinaires',
			description: 'A first paragraph.\n\nA second one.',
			publisher: 'Tom Doherty Associates',
			language: 'en',
			published_year: 2017,
			identifiers: { isbn13: '9780000000255', asin: 'B0FAKE0017' }
		});
		render(Page);

		await waitFor(() => expect(screen.getByText('A first paragraph.')).toBeInTheDocument());
		// Paragraphs survive as paragraphs rather than collapsing into a wall.
		expect(screen.getByText('A second one.')).toBeInTheDocument();
		expect(screen.getByText('Voyages Extraordinaires')).toBeInTheDocument();
		expect(screen.getByText('Tom Doherty Associates')).toBeInTheDocument();
		// A YEAR. The sidecars state nothing finer, so a day would be invented.
		expect(screen.getByText('2017')).toBeInTheDocument();
		expect(screen.queryByText(/January/)).not.toBeInTheDocument();
		// Named for a reader, not by scheme code.
		expect(screen.getByText('ISBN')).toBeInTheDocument();
		expect(screen.getByText('9780000000255')).toBeInTheDocument();
		expect(screen.getByText('ASIN')).toBeInTheDocument();
		expect(screen.queryByText('isbn13')).not.toBeInTheDocument();
	});

	// LABELS, not filters. These come from four vocabularies that disagree, so
	// a facet built on them would give four filters for one idea. Tags are
	// Audible's own taxonomy and the cleaner half, and are marked as such.
	it('shows what the book is about, tags apart from genres', async () => {
		serve({
			...BOOK,
			genres: ['Science Fiction & Fantasy', 'Audiobook'],
			tags: ['A Voyage to Arcturus', 'First Contact']
		});
		render(Page);

		await waitFor(() => expect(screen.getByText('A Voyage to Arcturus')).toBeInTheDocument());
		expect(screen.getByText('First Contact')).toBeInTheDocument();
		expect(screen.getByText('Science Fiction & Fantasy')).toBeInTheDocument();
		// Not links: nothing to browse to, and a dead link is worse than a label.
		expect(screen.queryByRole('link', { name: 'A Voyage to Arcturus' })).not.toBeInTheDocument();
	});

	// "en" is a tag, not a word. Intl names it in the reader's own language and
	// hands back the tag for one it does not know, which is the right fallback:
	// showing "xx" is honest, showing nothing loses a fact.
	it('names the language rather than printing its tag', async () => {
		serve({ ...BOOK, language: 'en' });
		render(Page);
		await waitFor(() => expect(screen.getByText('Language')).toBeInTheDocument());
		expect(screen.queryByText('en')).not.toBeInTheDocument();
	});

	// Absent fields leave no empty rows. Many books have no blurb.
	it('leaves out what it does not know', async () => {
		serve(BOOK);
		render(Page);
		await waitFor(() =>
			expect(screen.getByRole('heading', { name: 'The Monster Men' })).toBeInTheDocument()
		);
		expect(screen.queryByText('Publisher')).not.toBeInTheDocument();
		expect(screen.queryByText('Published')).not.toBeInTheDocument();
		expect(screen.queryByText('ISBN')).not.toBeInTheDocument();
	});

	it('says so when the write is refused, and leaves the mark alone', async () => {
		fakeFetch(({ url, method }) => {
			if (method !== 'GET') {
				return json({ error: { message: 'No such book.' } }, 404);
			}
			if (url.includes('/covers')) return json({ items: [] });
			return json(BOOK);
		});
		render(Page);

		// By ROLE: a coverless book draws its title twice — once as the heading
		// and once inside the spine placeholder standing in for the jacket.
		await waitFor(() =>
			expect(screen.getByRole('heading', { name: 'The Monster Men' })).toBeInTheDocument()
		);
		await fireEvent.click(screen.getByRole('button', { name: 'Mark read' }));

		await waitFor(() => expect(screen.getByRole('alert')).toBeInTheDocument());
		// Unchanged: a failed write must not look like a successful one.
		expect(screen.getByRole('button', { name: 'Mark read' })).toBeInTheDocument();
	});

	// The reading controls sit near the top, and each author name is a link.
	it('links each author and puts the reading controls above the book facts', async () => {
		serve({
			...BOOK,
			author_links: [{ id: 'p1', name: 'Edgar Rice Burroughs' }],
			description: 'A city of gods, fallen.',
			publisher: 'Tor'
		});
		render(Page);
		const author = await screen.findByRole('link', { name: 'Edgar Rice Burroughs' });
		expect(author).toHaveAttribute('href', '/library/authors/p1');

		const mark = screen.getByRole('button', { name: 'Mark read' });
		const blurb = screen.getByText('A city of gods, fallen.');
		const publisher = screen.getByText('Tor');
		const before = (a: Node, b: Node) =>
			Boolean(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING);
		expect(before(mark, publisher)).toBe(true);
		expect(before(mark, blurb)).toBe(true);
		// What the book is about before the facts of this copy.
		expect(before(blurb, publisher)).toBe(true);
	});

	it('links the series name to the series page', async () => {
		serve({ ...BOOK, series: [{ id: 's1', name: 'Barsoom', position: '1' }] });
		render(Page);
		const series = await screen.findByRole('link', { name: 'Barsoom' });
		expect(series).toHaveAttribute('href', '/library/series/s1');
	});
});
