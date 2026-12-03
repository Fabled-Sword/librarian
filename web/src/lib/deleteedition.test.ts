import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import type { Book } from './catalogue.svelte';
import DeleteEdition from './DeleteEdition.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

// Deleting an edition a person does not want. Two presses: the first
// only says what will happen, and nothing is sent until the second.

const SAID = 'Deleted this edition and 1 file (5 bytes).';

const FILES = {
	items: [
		{
			path: '/media/books/Edgar Rice Burroughs/The Mad King/The Mad King.epub',
			root: '/media/books',
			size_bytes: 5 << 20
		}
	]
};

// The file list the question reads when it opens, and the DELETE.
function serve(opts: { fails?: boolean } = {}) {
	return fakeFetch((call) => {
		if (call.method === 'GET') return json(FILES);
		return opts.fails
			? json(
					{
						error: { code: 'conflict', message: 'Removed 0 of 1 files; one could not be removed.' }
					},
					409
				)
			: json({ said: SAID });
	});
}

const deletes = (calls: { method: string }[]) => calls.filter((c) => c.method === 'DELETE');

const BOOK: Book = {
	id: 'b1',
	library_id: 'l1',
	title: 'The Mad King',
	format: 'ebook',
	authors: ['Edgar Rice Burroughs'],
	narrators: [],
	series: [],
	can_edit: true,
	sources: {}
};

afterEach(() => vi.unstubAllGlobals());

describe('DeleteEdition', () => {
	it('asks first, then deletes and says what went', async () => {
		const calls = serve();
		const ondeleted = vi.fn();
		render(DeleteEdition, { book: BOOK, ondeleted });

		await fireEvent.click(screen.getByRole('button', { name: /Delete this edition/i }));
		expect(deletes(calls)).toHaveLength(0);
		expect(screen.getByText(/removes its files/i)).toBeTruthy();

		await fireEvent.click(screen.getByRole('button', { name: /Delete the files and the book/i }));
		await waitFor(() => expect(ondeleted).toHaveBeenCalledWith(SAID));
		expect(deletes(calls)).toEqual([{ url: '/api/books/b1', method: 'DELETE', body: null }]);
	});

	it('sends nothing when the person keeps it', async () => {
		const calls = serve();
		render(DeleteEdition, { book: BOOK, ondeleted: vi.fn() });

		await fireEvent.click(screen.getByRole('button', { name: /Delete this edition/i }));
		await fireEvent.click(screen.getByRole('button', { name: /Keep it/i }));
		expect(deletes(calls)).toHaveLength(0);
		expect(screen.getByRole('button', { name: /Delete this edition/i })).toBeTruthy();
	});

	it('shows the server’s reason when a file could not be removed', async () => {
		serve({ fails: true });
		const ondeleted = vi.fn();
		render(DeleteEdition, { book: BOOK, ondeleted });

		await fireEvent.click(screen.getByRole('button', { name: /Delete this edition/i }));
		await fireEvent.click(screen.getByRole('button', { name: /Delete the files and the book/i }));
		const alert = await screen.findByRole('alert');
		expect(alert.textContent).toMatch(/could not be removed/);
		expect(ondeleted).not.toHaveBeenCalled();
	});

	// WHICH COPY: two audiobooks of The Outlaw of Torn read alike by title, and
	// the complete one went. The question names the folder, the size, the
	// length, the reader, and whether another copy of the format stays.
	it('says exactly which copy goes', async () => {
		serve();
		const half: Book = {
			...BOOK,
			id: 'half',
			title: 'The Outlaw of Torn',
			format: 'audiobook',
			runtime_seconds: 8 * 3600 + 5 * 60,
			narrators: ['A Full Cast', 'Kit Morrow', 'Lee Navarro', 'Pat Okafor'],
			copies: [{ id: 'whole', format: 'audiobook' }]
		};
		render(DeleteEdition, { book: half, ondeleted: vi.fn() });
		await fireEvent.click(screen.getByRole('button', { name: /Delete this edition/i }));

		expect(await screen.findByText(/Edgar Rice Burroughs\/The Mad King/)).toBeTruthy();
		expect(
			screen.getByText(/1 file · 5 MB · 8h 05m · read by A Full Cast, Kit Morrow and 2 more/)
		).toBeTruthy();
		expect(screen.getByText(/Your other audiobook copy of this book stays/)).toBeTruthy();
	});

	// The operator after the The Outlaw of Torn deletes: "couldnt tell if i was
	// deleting the version you wanted me to or not". Every copy is listed side
	// by side, the one going marked, so a description can be checked.
	it('lists every copy beside the one that goes', async () => {
		serve();
		const half: Book = {
			...BOOK,
			id: 'half',
			title: 'The Outlaw of Torn',
			format: 'audiobook',
			part: '2 of 3',
			runtime_seconds: 8 * 3600 + 5 * 60,
			narrators: ['A Full Cast'],
			copies: [
				{
					id: 'whole',
					format: 'audiobook',
					runtime_seconds: 24 * 3600 + 15 * 60,
					narrators: ['Blair Fox']
				},
				{ id: 'book', format: 'ebook' }
			]
		};
		render(DeleteEdition, { book: half, ondeleted: vi.fn() });
		await fireEvent.click(screen.getByRole('button', { name: /Delete this edition/i }));

		const rows = (
			await screen.findByText(/Your copies of this book/)
		).nextElementSibling!.querySelectorAll('li');
		expect([...rows].map((r) => r.textContent?.replace(/\s+/g, ' ').trim())).toEqual([
			'Deleted Audiobook (part 2 of 3) · 8h 05m · read by A Full Cast',
			'Stays Audiobook · 24h 15m · read by Blair Fox',
			'Stays Ebook'
		]);
	});

	it('says when it is the only copy of its format', async () => {
		serve();
		// An omnibus holding it, and a part of it, are not another copy.
		const alone: Book = {
			...BOOK,
			copies: [
				{ id: 'omnibus', format: 'ebook', collection: 'Caspak Collection' },
				{ id: 'part', format: 'ebook', part: '1 of 2' }
			]
		};
		render(DeleteEdition, { book: alone, ondeleted: vi.fn() });
		await fireEvent.click(screen.getByRole('button', { name: /Delete this edition/i }));
		expect(await screen.findByText(/This is your only ebook copy of this book/)).toBeTruthy();
		expect(screen.queryByText(/stays\./)).toBeNull();
	});
});
