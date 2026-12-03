import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import StarRating, { starWords } from './StarRating.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

type Sent = { rating?: number | null; review?: string };

function serve(answer: (body: Sent) => unknown) {
	return fakeFetch((c) => json(answer(c.body as Sent)));
}

afterEach(() => vi.unstubAllGlobals());

// A reader rates a book in half stars.
describe('a rating', () => {
	it('says a rating in words', () => {
		expect(starWords(4.5)).toBe('4½ stars');
		expect(starWords(1)).toBe('1 star');
		expect(starWords(0.5)).toBe('½ star');
		expect(starWords(3)).toBe('3 stars');
	});

	it('rates in half stars, says it is going to Hardcover, and takes it back', async () => {
		const calls = serve((b) => ({
			rating: b.rating ?? 0,
			hardcover: b.rating ? 'pending' : undefined
		}));
		render(StarRating, { bookID: 'b1', mine: { rating: 0 } });

		expect(screen.getAllByRole('radio')).toHaveLength(10);
		expect(screen.queryByRole('button', { name: 'Clear' })).toBeNull();

		await fireEvent.click(screen.getByRole('radio', { name: '4½ stars' }));
		await waitFor(() =>
			expect(screen.getByText('Sending your rating to Hardcover…')).toBeInTheDocument()
		);
		expect(calls[0]).toMatchObject({
			url: '/api/books/b1/rating',
			method: 'PUT',
			body: { rating: 4.5 }
		});
		expect(screen.getByRole('radio', { name: '4½ stars' })).toBeChecked();

		await fireEvent.click(screen.getByRole('button', { name: 'Clear' }));
		await waitFor(() => expect(screen.queryByRole('button', { name: 'Clear' })).toBeNull());
		expect(calls[1].body).toEqual({ rating: null });
	});

	it("says their Hardcover's rating when it differs, and why one did not go", () => {
		render(StarRating, {
			bookID: 'b1',
			mine: {
				rating: 4,
				on_hardcover: 3,
				result: 'Your rating on Hardcover was changed there, so it was left as it is.'
			}
		});
		expect(screen.getByText('Your Hardcover has it at 3 stars.')).toBeInTheDocument();
		expect(screen.getByText(/changed there/)).toBeInTheDocument();
		expect(screen.getByRole('radio', { name: '4 stars' })).toBeChecked();
	});

	it('writes a review apart from the stars, and folds one that gives the book away', async () => {
		const calls = serve((b) => ({
			rating: 4,
			review: b.review,
			spoilers: (b as { spoilers?: boolean }).spoilers
		}));
		render(StarRating, { bookID: 'b1', mine: { rating: 4 } });

		await fireEvent.click(screen.getByRole('button', { name: 'Write a review' }));
		await fireEvent.input(screen.getByLabelText('Your review'), {
			target: { value: 'Vivenna steals it.' }
		});
		await fireEvent.click(screen.getByLabelText('It gives the book away'));
		await fireEvent.click(screen.getByRole('button', { name: 'Save review' }));

		await waitFor(() =>
			expect(screen.getByText('Your review — it gives the book away')).toBeInTheDocument()
		);
		expect(calls[0].body).toEqual({ review: 'Vivenna steals it.', spoilers: true });
		expect(screen.getByRole('radio', { name: '4 stars' })).toBeChecked();

		await fireEvent.click(screen.getByRole('button', { name: 'Remove review' }));
		await waitFor(() =>
			expect(screen.getByRole('button', { name: 'Write a review' })).toBeInTheDocument()
		);
		expect(calls[1].body).toEqual({ review: '', spoilers: false });
	});
});
