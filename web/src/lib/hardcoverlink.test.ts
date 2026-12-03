import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import HardcoverLink from './HardcoverLink.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

// A book's Hardcover link: shown as the resolver left it, and named by
// a manager when it could not be — never offered to someone who cannot.

afterEach(() => vi.unstubAllGlobals());

describe('a book’s Hardcover link', () => {
	it('links to the book on Hardcover and says how it was matched', () => {
		render(HardcoverLink, {
			bookID: 'e1',
			title: 'The Prince and the Pauper',
			link: {
				state: 'linked',
				book_id: 467611,
				how: 'asin',
				url: 'https://hardcover.app/id/book/467611'
			},
			onchange: () => {}
		});
		expect(screen.getByRole('link', { name: 'On Hardcover' })).toHaveAttribute(
			'href',
			'https://hardcover.app/id/book/467611'
		);
		expect(screen.getByText(/matched by its ASIN/)).toBeInTheDocument();
		expect(screen.queryByRole('button')).not.toBeInTheDocument();
	});

	it('says why a book is unmatched, and lets a manager choose the book', async () => {
		const calls = fakeFetch(({ url }) =>
			url.startsWith('/api/hardcover/search')
				? json({
						books: [
							{
								provider: 'hardcover',
								id: '386446',
								title: 'The Monster Men',
								authors: ['Edgar Rice Burroughs'],
								year: 2005
							}
						],
						unavailable: ''
					})
				: json({ state: 'linked', book_id: 386446, how: 'person' })
		);
		const onchange = vi.fn();
		render(HardcoverLink, {
			bookID: 'e1',
			title: 'The Monster Men',
			link: { state: 'unmatched', reason: 'Hardcover holds none of its ISBNs or ASINs.' },
			canEdit: true,
			onchange
		});
		expect(screen.getByText(/Hardcover holds none of its ISBNs/)).toBeInTheDocument();

		await fireEvent.click(screen.getByRole('button', { name: 'Choose the Hardcover book' }));
		await fireEvent.click(await screen.findByRole('button', { name: 'This one' }));
		await waitFor(() => expect(onchange).toHaveBeenCalled());

		expect(calls[0].url).toBe('/api/hardcover/search?q=The%20Monster%20Men');
		const put = calls.find((c) => c.method === 'PUT');
		expect(put?.url).toBe('/api/books/e1/hardcover');
		expect(put?.body).toEqual({ book_id: 386446 });
	});

	it('offers nothing to change to a reader who does not manage the library', () => {
		render(HardcoverLink, {
			bookID: 'e1',
			title: 'The Monster Men',
			link: { state: 'ambiguous', reason: 'Its ISBN names two books.' },
			onchange: () => {}
		});
		expect(screen.getByText(/Unsure which book/)).toBeInTheDocument();
		expect(screen.queryByRole('button')).not.toBeInTheDocument();
	});
});
