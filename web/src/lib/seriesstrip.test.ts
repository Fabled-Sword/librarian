import { render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import SeriesStrip from './SeriesStrip.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

function serve(items: unknown[]) {
	return fakeFetch(() => json({ items }));
}

afterEach(() => vi.unstubAllGlobals());

const ROMANSNATIONAUX = { id: 's1', name: 'Romans Nationaux' };

function book(id: string, title: string, position: string, over = {}) {
	return {
		id,
		library_id: 'l1',
		title,
		format: 'audiobook',
		series: [{ id: 's1', position }],
		...over
	};
}

describe('the series strip', () => {
	// The ebook and the audiobook of one title side by side read as a
	// duplicate. The strip asks for the format of the
	// book it sits under, and the server filters.
	it('asks only for the format of the book it sits under', async () => {
		const calls = serve([book('b1', 'The Valley of Fear', '13', { format: 'ebook' })]);
		render(SeriesStrip, { props: { place: ROMANSNATIONAUX, currentID: 'b0', format: 'ebook' } });
		await waitFor(() => expect(calls.length).toBe(1));
		expect(calls[0].url).toContain('/api/series/s1/books?format=ebook');
	});

	it('lists the series in order, with the source’s own positions', async () => {
		serve([
			book('b1', 'The Polish Jew', '7'),
			book('b2', 'The Invasion of France', '8'),
			book('b3', 'The Plebiscite’s Sequel', '9.5')
		]);
		render(SeriesStrip, {
			props: { place: ROMANSNATIONAUX, currentID: 'b1', format: 'audiobook' }
		});

		await waitFor(() => expect(screen.getByText('More in Romans Nationaux')).toBeInTheDocument());

		// By ROLE and by POSITION, never by bare title text: a coverless book
		// draws its title twice — once in the spine placeholder standing in for
		// the jacket, once in the label under it — so getByText matches two
		// nodes and refuses to choose. Same trap as the detail page's <h1>.
		expect(screen.getByRole('link', { name: /Invasion of France/ })).toBeInTheDocument();
		expect(screen.getByRole('link', { name: /Plebiscite’s Sequel/ })).toBeInTheDocument();
		// The positions are unique per row, so they pin the order.
		const numbers = screen.getAllByText(/^(7|8|9\.5)$/).map((n) => n.textContent);
		expect(numbers).toEqual(['7', '8', '9.5']);
	});

	// A range like "1-2" is one book occupying two slots, and it is a real
	// filing form. Rendering a number would say the wrong thing.
	it('renders a range position unflattened', async () => {
		serve([book('b1', 'Professor Challenger', '1-2'), book('b2', 'Another', '3')]);
		render(SeriesStrip, {
			props: { place: ROMANSNATIONAUX, currentID: 'b2', format: 'audiobook' }
		});
		await waitFor(() => expect(screen.getByText('1-2')).toBeInTheDocument());
	});

	// The book you are on stays in the run so the strip reads as "where this one
	// sits", but it is not a link — a link to the page you are already on is a
	// dead control.
	it('keeps the current book in place without linking to it', async () => {
		serve([book('b1', 'The Polish Jew', '7'), book('b2', 'The Invasion of France', '8')]);
		render(SeriesStrip, {
			props: { place: ROMANSNATIONAUX, currentID: 'b1', format: 'audiobook' }
		});

		await waitFor(() => expect(screen.getByText('More in Romans Nationaux')).toBeInTheDocument());
		expect(screen.getByRole('link', { name: /Invasion of France/ })).toBeInTheDocument();
		// Present, marked, and NOT a link.
		expect(screen.queryByRole('link', { name: /Polish Jew/ })).not.toBeInTheDocument();
		expect(screen.getAllByText('The Polish Jew').length).toBeGreaterThan(0);
	});

	// A strip of one is a heading over the card the reader is already looking
	// at, which is worse than no strip.
	it('renders nothing when the series holds only this book', async () => {
		serve([book('b1', 'The Monster Men', '1')]);
		const { container } = render(SeriesStrip, {
			props: { place: ROMANSNATIONAUX, currentID: 'b1', format: 'audiobook' }
		});
		await waitFor(() => expect(container.querySelector('section')).toBeNull());
	});

	it('carries the read mark across the strip', async () => {
		serve([book('b1', 'One', '1', { finished: true }), book('b2', 'Two', '2')]);
		render(SeriesStrip, {
			props: { place: ROMANSNATIONAUX, currentID: 'b2', format: 'audiobook' }
		});
		await waitFor(() => expect(screen.getByText('Read')).toBeInTheDocument());
		// Exactly one: the mark belongs to the book that carries it, not to the
		// strip.
		expect(screen.getAllByText('Read')).toHaveLength(1);
	});

	// Context beside a book that already rendered. An error banner here would
	// report a problem about something the reader did not ask for.
	it('stays silent when the series cannot be loaded', async () => {
		fakeFetch(() => new Response('', { status: 500 }));
		const { container } = render(SeriesStrip, {
			props: { place: ROMANSNATIONAUX, currentID: 'b1', format: 'audiobook' }
		});
		await waitFor(() => expect(container.querySelector('section')).toBeNull());
	});
});
