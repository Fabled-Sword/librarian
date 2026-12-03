import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import type { Book } from './catalogue.svelte';
import FlagBook from './FlagBook.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

// "Something here is wrong" — the control for a reader who can see the data is
// junk and has no idea what it should say.
//
// EditDetails, tested next door, asks the opposite question and needs an
// answer. What is worth asserting here is that this one never does: the note is
// optional, and a flag raised with nothing typed still carries the only fact
// that matters.

function serve(opts: { fails?: boolean } = {}) {
	return fakeFetch(() =>
		opts.fails
			? json({ error: { code: 'conflict', message: 'That flag has already been cleared.' } }, 409)
			: json(null, 204)
	);
}

const BOOK: Book = {
	id: 'b1',
	library_id: 'l1',
	title: 'Five Children and It',
	format: 'ebook',
	authors: ['E. Nesbit'],
	narrators: [],
	series: [],
	can_edit: true,
	sources: {}
};

const FLAGGED: Book = {
	...BOOK,
	flags: [
		{
			id: 'df1',
			library_id: 'l1',
			entity_kind: 'edition',
			entity_id: 'b1',
			field_name: '',
			note: 'The title is the series, not the book',
			raised_by: 'alex',
			raised_at: '2026-09-23T00:00:00Z'
		}
	]
};

afterEach(() => vi.unstubAllGlobals());

describe('FlagBook', () => {
	it('files a flag with no note at all', async () => {
		const calls = serve();
		const onchanged = vi.fn();
		render(FlagBook, { book: BOOK, onchanged });

		await fireEvent.click(screen.getByRole('button', { name: /Something here is wrong/i }));
		await fireEvent.click(screen.getByRole('button', { name: /Mark it wrong/i }));

		await waitFor(() => {
			const post = calls.find((c) => c.method === 'POST');
			expect(post?.url).toBe('/api/books/b1/flag');
			expect(post?.body).toEqual({ note: '' });
		});
		expect(onchanged).toHaveBeenCalled();
	});

	it('sends the note when one is typed', async () => {
		const calls = serve();
		render(FlagBook, { book: BOOK, onchanged: vi.fn() });

		await fireEvent.click(screen.getByRole('button', { name: /Something here is wrong/i }));
		await fireEvent.input(screen.getByLabelText(/What looks wrong/i), {
			target: { value: '  The title is the series, not the book  ' }
		});
		await fireEvent.click(screen.getByRole('button', { name: /Mark it wrong/i }));

		await waitFor(() => {
			const post = calls.find((c) => c.method === 'POST');
			expect(post?.body).toEqual({ note: 'The title is the series, not the book' });
		});
	});

	// An already-flagged book must not offer to flag it again — the server
	// raises once, and a second button would be a lie about what pressing it
	// does. What it offers instead is the way back out.
	it('shows the mark and the way to take it off, never a second Mark button', async () => {
		const calls = serve();
		const onchanged = vi.fn();
		render(FlagBook, { book: FLAGGED, onchanged });

		expect(screen.getByText(/Marked as wrong/i)).toBeInTheDocument();
		expect(screen.getByText(/The title is the series, not the book/)).toBeInTheDocument();
		expect(screen.getByText(/by alex/)).toBeInTheDocument();
		expect(
			screen.queryByRole('button', { name: /Something here is wrong/i })
		).not.toBeInTheDocument();

		await fireEvent.click(screen.getByRole('button', { name: /It is fine now/i }));

		await waitFor(() => {
			const del = calls.find((c) => c.method === 'DELETE');
			expect(del?.url).toBe('/api/books/b1/flag');
		});
		expect(onchanged).toHaveBeenCalled();
	});

	// A refused clear leaves a control you can press again, not one wedged
	// mid-request — which is what the `finally` in the component is for.
	it('reports a refusal and stays usable', async () => {
		serve({ fails: true });
		const onchanged = vi.fn();
		render(FlagBook, { book: FLAGGED, onchanged });

		await fireEvent.click(screen.getByRole('button', { name: /It is fine now/i }));

		await waitFor(() =>
			expect(screen.getByText(/That flag has already been cleared/i)).toBeInTheDocument()
		);
		expect(onchanged).not.toHaveBeenCalled();
		expect(screen.getByRole('button', { name: /It is fine now/i })).not.toBeDisabled();
	});
});
