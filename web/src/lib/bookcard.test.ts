import { render, screen } from '@testing-library/svelte';
import { describe, expect, it } from 'vitest';

import BookCard from './BookCard.svelte';
import type { Book } from './catalogue.svelte';

function book(over: Partial<Book> = {}): Book {
	return { id: 'b1', library_id: 'l1', title: 'The Monster Men', format: 'audiobook', ...over };
}

describe('BookCard', () => {
	it('shows the cover, and paints the letterbox with the art itself', () => {
		const { container } = render(BookCard, {
			props: { book: book({ cover_url: '/api/assets/abc' }) }
		});
		const imgs = container.querySelectorAll('img');
		// TWO copies of one url: a blurred `cover` fill behind, and the whole
		// jacket `contain`ed on top. One decode, painted twice.
		expect(imgs).toHaveLength(2);
		for (const img of imgs) expect(img.getAttribute('src')).toBe('/api/assets/abc');

		// The fill is decorative and must not be announced twice.
		expect(imgs[0].getAttribute('aria-hidden')).toBe('true');
		expect(imgs[1].getAttribute('aria-hidden')).toBeNull();
	});

	// "We looked and there is no cover" is a different fact from "still
	// loading", and a shelf of identical grey rectangles is unreadable.
	it('falls back to a spine carrying the title, not a broken image', () => {
		const { container } = render(BookCard, { props: { book: book() } });
		expect(container.querySelector('img')).toBeNull();
		// The title appears twice on a coverless card — on the spine and in the
		// block beneath it — which is the point of the placeholder.
		expect(screen.getAllByText('The Monster Men').length).toBeGreaterThan(1);
	});

	it('always renders a title and a byline line, so the grid cannot go ragged', () => {
		const { container } = render(BookCard, {
			props: { book: book({ cover_url: '/x', authors: undefined, runtime_seconds: undefined }) }
		});
		// The byline element exists even with nothing to say. Without it a book
		// with no author yet is one line shorter than its neighbour and every
		// row in the grid steps.
		expect(container.querySelector('.by')).not.toBeNull();
	});

	// An ebook has no runtime and gets no play button, so with no page count
	// either it rendered as a blank line and looked like a broken audiobook.
	// It looked broken enough to be misdiagnosed as one.
	it('says what an ebook is when nothing else does', () => {
		render(BookCard, {
			props: { book: book({ format: 'ebook', cover_url: '/x' }) }
		});
		expect(screen.getByText('Ebook')).toBeInTheDocument();
		expect(screen.queryByRole('button')).not.toBeInTheDocument();
	});

	it('says a book needs review in text, not only in a colour', () => {
		render(BookCard, { props: { book: book({ status: 'needs_review' }) } });
		expect(screen.getByText('Needs review')).toBeInTheDocument();
	});

	it('says nothing when the engine was sure', () => {
		render(BookCard, { props: { book: book({ status: 'confirmed' }) } });
		expect(screen.queryByText('Needs review')).not.toBeInTheDocument();
	});

	it('is a link to the book, so the whole card is one target', () => {
		render(BookCard, { props: { book: book({ id: 'b7' }) } });
		expect(screen.getByRole('link')).toHaveAttribute('href', '/books/b7');
	});
});

describe('the play button', () => {
	// The one real action a card has, and the reason it is a button rather
	// than the decorative chevron that stood here before playback existed.
	it('offers play on an audiobook', () => {
		render(BookCard, { props: { book: book({ title: 'The Monster Men' }) } });
		expect(screen.getByRole('button', { name: 'Play The Monster Men' })).toBeInTheDocument();
	});

	// An ebook's action is the reader, opened as a fresh page so its
	// script policy applies — not a play button, which would lie.
	it('offers the reader on an ebook', () => {
		render(BookCard, { props: { book: book({ format: 'ebook' }) } });
		expect(screen.queryByRole('button')).not.toBeInTheDocument();
		const read = screen.getByRole('link', { name: 'Read The Monster Men' });
		expect(read).toHaveAttribute('href', '/books/b1/read');
		expect(read).toHaveAttribute('data-sveltekit-reload');
	});

	it('is still a single link target, so the card opens the book', () => {
		render(BookCard, { props: { book: book({ id: 'b9' }) } });
		expect(screen.getByRole('link')).toHaveAttribute('href', '/books/b9');
	});
});

describe('the read mark', () => {
	it('is absent on a book that has not been read', () => {
		render(BookCard, { props: { book: book() } });
		expect(screen.queryByText('Read')).not.toBeInTheDocument();
	});

	// "Which of these have I read" is the question a shelf of 400 books is
	// being asked. Answering it only on the detail page makes the shelf a list
	// you have to open one book at a time to use.
	it('marks a book that has been read', () => {
		render(BookCard, { props: { book: book({ finished: true }) } });
		expect(screen.getByText('Read')).toBeInTheDocument();
	});

	// A book the engine was unsure about is still a book you have read, and the
	// two badges sit in opposite corners so neither hides the other.
	it('shows both marks at once', () => {
		render(BookCard, { props: { book: book({ finished: true, status: 'needs_review' }) } });
		expect(screen.getByText('Read')).toBeInTheDocument();
		expect(screen.getByText('Needs review')).toBeInTheDocument();
	});
});

// Three editions of The Monster Men all carry the title "The Monster Men". The marker is the
// only thing on a card that tells them apart, so a shelf without it shows three
// identical cards — which is why titleFor dropping the marker and the card
// showing it had to ship together.
describe('an edition that shares its title', () => {
	it('names the edition on the card', () => {
		render(BookCard, {
			props: { book: book({ authors: ['Edgar Rice Burroughs'], edition: 'GraphicAudio' }) }
		});
		expect(screen.getByText(/GraphicAudio/)).toBeInTheDocument();
	});

	// "1 of 3" is one release split across folders. Rendered as a PART so it
	// cannot be read as a place in a series — three parts of one audiobook are
	// not a trilogy.
	it('says which part it is, without calling it a series position', () => {
		render(BookCard, { props: { book: book({ part: '1 of 3' }) } });
		expect(screen.getByText(/Part 1 of 3/)).toBeInTheDocument();
	});
});

describe('where the reader is', () => {
	// On the Continuing shelf: a chapter or a page beside the bar, since a
	// percentage alone does not say where to pick up.
	it('says where in the book, under how far through', () => {
		render(BookCard, {
			props: { book: book({ format: 'ebook', progress_pct: 25, progress_label: 'Chapter 3' }) }
		});
		expect(screen.getByRole('progressbar', { name: '25% through' })).toBeInTheDocument();
		expect(screen.getByText('Chapter 3')).toBeInTheDocument();
	});

	it('says nothing where no place was named', () => {
		const { container } = render(BookCard, { props: { book: book({ progress_pct: 25 }) } });
		expect(container.querySelector('.where')).toBeNull();
	});
});
