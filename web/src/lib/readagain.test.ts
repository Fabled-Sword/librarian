import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import type { Book, Rematch } from './catalogue.svelte';
import ReadAgain from './ReadAgain.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

// Reading a copy again from its own files: two The Outlaw of Torn audiobooks
// catalogued as Rilla of Ingleside. Two presses, and nothing is sent until the
// second; the first says that nothing on disk changes and nobody's place goes.

function serve(answer: { status: number; body: unknown }) {
	return fakeFetch(() => json(answer.body, answer.status));
}

const BOOK: Book = {
	id: 'b1',
	library_id: 'l1',
	title: 'Rilla of Ingleside',
	format: 'audiobook',
	authors: ['L. M. Montgomery'],
	narrators: [],
	series: [],
	can_edit: true,
	sources: {}
};

const MATCHED: Rematch = {
	title_restored: false,
	title: 'The Outlaw of Torn',
	outcome: 'matched',
	authors_due: 0
};

afterEach(() => vi.unstubAllGlobals());

describe('ReadAgain', () => {
	it('says what it will do first, then reads the copy again and says what it is now', async () => {
		const calls = serve({ status: 200, body: MATCHED });
		const onreread = vi.fn();
		render(ReadAgain, { book: BOOK, onreread });

		await fireEvent.click(screen.getByRole('button', { name: /This is a different book/i }));
		expect(calls).toHaveLength(0);
		expect(screen.getByText(/Nothing on disk changes/i)).toBeTruthy();

		await fireEvent.click(screen.getByRole('button', { name: /^Read it again$/i }));
		await waitFor(() => expect(onreread).toHaveBeenCalledOnce());
		expect(calls).toEqual([{ url: '/api/books/b1/reread', method: 'POST', body: null }]);
		expect(onreread.mock.calls[0][0]).toMatch(/“The Outlaw of Torn” now/);
	});

	it('changes nothing when left alone', async () => {
		const calls = serve({ status: 200, body: MATCHED });
		render(ReadAgain, { book: BOOK, onreread: vi.fn() });

		await fireEvent.click(screen.getByRole('button', { name: /This is a different book/i }));
		await fireEvent.click(screen.getByRole('button', { name: /Leave it/i }));
		expect(calls).toHaveLength(0);
		expect(screen.getByRole('button', { name: /This is a different book/i })).toBeTruthy();
	});

	it("shows the server's sentence when the files name nobody", async () => {
		serve({
			status: 409,
			body: {
				error: {
					code: 'conflict',
					message:
						"This book's own files don't say who wrote it, so there is nothing to read it again from. Nothing was changed."
				}
			}
		});
		const onreread = vi.fn();
		render(ReadAgain, { book: BOOK, onreread });

		await fireEvent.click(screen.getByRole('button', { name: /This is a different book/i }));
		await fireEvent.click(screen.getByRole('button', { name: /^Read it again$/i }));
		expect(await screen.findByRole('alert')).toHaveTextContent(/Nothing was changed/);
		expect(onreread).not.toHaveBeenCalled();
	});

	// Beyond Thirty (Prose Version) went straight back to Vol. 2 on its ISBN:
	// the press now takes that off, and says which it took.
	it('names the identifier it set aside because it pointed at the old record', async () => {
		serve({ status: 200, body: { ...MATCHED, outcome: 'nothing', set_aside: ['9780000000330'] } });
		const onreread = vi.fn();
		render(ReadAgain, { book: BOOK, onreread });

		await fireEvent.click(screen.getByRole('button', { name: /This is a different book/i }));
		await fireEvent.click(screen.getByRole('button', { name: /^Read it again$/i }));
		await waitFor(() => expect(onreread).toHaveBeenCalledOnce());
		expect(onreread.mock.calls[0][0]).toMatch(
			/An identifier pointing at the old record \(9780000000330\) was set aside\./
		);
	});

	it('says when nothing in the catalogue matches it yet, and that its author will be read', async () => {
		serve({ status: 200, body: { ...MATCHED, outcome: 'nothing', authors_due: 1 } });
		const onreread = vi.fn();
		render(ReadAgain, { book: BOOK, onreread });

		await fireEvent.click(screen.getByRole('button', { name: /This is a different book/i }));
		await fireEvent.click(screen.getByRole('button', { name: /^Read it again$/i }));
		await waitFor(() => expect(onreread).toHaveBeenCalledOnce());
		expect(onreread.mock.calls[0][0]).toMatch(/author will be read again/);
	});
});
