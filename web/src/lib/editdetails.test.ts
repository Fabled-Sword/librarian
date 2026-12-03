import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import type { Book } from './catalogue.svelte';
import EditDetails from './EditDetails.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

function serve(
	opts: { fails?: boolean; series?: unknown[]; rematch?: Record<string, unknown> } = {}
) {
	return fakeFetch(({ url, method }) => {
		if (url.startsWith('/api/series')) return json({ items: opts.series ?? [] });
		// The per-book lookup answers with a body, unlike every
		// other write in this dialog, because its whole point is to report
		// what it decided.
		if (method === 'POST' && url.endsWith('/match') && !opts.fails) {
			return json({
				title_restored: false,
				title: 'Tanar of Pellucidar',
				outcome: 'nothing',
				authors_due: 1,
				...(opts.rematch ?? {})
			});
		}
		if (opts.fails) {
			return json({ error: { code: 'validation_failed', message: 'a book needs a title' } }, 400);
		}
		return json(null, 204);
	});
}

const BOOK: Book = {
	id: 'b1',
	library_id: 'l1',
	title: 'Tanar of Pellucidar',
	format: 'audiobook',
	authors: ['Edgar Rice Burroughs'],
	narrators: ['Ramiro de Ávila'],
	series: [{ id: 's1', name: "At the Earth's Core", position: '6' }],
	can_edit: true,
	sources: {
		title: { source: 'derived', locked: false },
		subtitle: { source: 'derived', locked: false },
		authors: { source: 'filetag', locked: false },
		narrators: { source: 'filetag', locked: false },
		series: { source: 'provider', source_ref: 'hardcover', locked: false }
	}
};

async function openDialog(book = BOOK) {
	const onsaved = vi.fn();
	render(EditDetails, { book, onsaved });
	await fireEvent.click(screen.getByRole('button', { name: 'Edit details' }));
	return onsaved;
}

afterEach(() => vi.unstubAllGlobals());

describe('EditDetails', () => {
	// Says where each value came from, so a person knows which ones are the
	// engine's guess before deciding whether to touch them.
	it('names where each value came from', async () => {
		serve();
		await openDialog();
		expect(screen.getByText(/Hardcover/)).toBeInTheDocument();
		expect(screen.getAllByText(/From the files/).length).toBe(2);
	});

	// ONLY WHAT CHANGED. An untouched field sent back would be recorded as set
	// by hand and locked — a claim nobody made, and one that would stop the
	// scan ever improving it.
	it('sends only the fields that changed', async () => {
		const calls = serve();
		const onsaved = await openDialog();

		await fireEvent.input(screen.getByLabelText('Title'), {
			target: { value: 'Pellucidar' }
		});
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));

		await waitFor(() => expect(onsaved).toHaveBeenCalled());
		const put = calls.find((c) => c.method === 'PUT');
		expect(put?.url).toBe('/api/books/b1/details');
		expect(put?.body).toEqual({ title: 'Pellucidar' });
	});

	// A copy that is one part of a book sold in parts says so, so it is never
	// taken for the whole book. Blank both is a whole book again.
	it('saves a part, and blank as a whole book', async () => {
		const calls = serve();
		const onsaved = await openDialog();
		await fireEvent.input(screen.getByLabelText('Part number'), { target: { value: '2' } });
		await fireEvent.input(screen.getByLabelText('Number of parts'), { target: { value: '3' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));
		await waitFor(() => expect(onsaved).toHaveBeenCalled());
		expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ part: { index: 2, count: 3 } });
	});

	it('opens with the part it has, and sends 0 of 0 when it is cleared', async () => {
		const calls = serve();
		const onsaved = await openDialog({ ...BOOK, part: '2 of 3' });
		expect(screen.getByLabelText('Part number')).toHaveValue('2');
		await fireEvent.input(screen.getByLabelText('Part number'), { target: { value: '' } });
		await fireEvent.input(screen.getByLabelText('Number of parts'), { target: { value: '' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));
		await waitFor(() => expect(onsaved).toHaveBeenCalled());
		expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ part: { index: 0, count: 0 } });
	});

	// Not a number would reach the server as null, which reads as a whole book.
	it('refuses a part that is not a whole number, and sends nothing', async () => {
		const calls = serve();
		await openDialog();
		await fireEvent.input(screen.getByLabelText('Part number'), { target: { value: 'two' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));
		expect(await screen.findByRole('alert')).toHaveTextContent(/whole numbers/);
		expect(calls.find((c) => c.method === 'PUT')).toBeUndefined();
	});

	it('takes a book out of a series, and says so as an empty list', async () => {
		const calls = serve();
		await openDialog();
		await fireEvent.click(screen.getByRole('button', { name: "Remove from At the Earth's Core" }));
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));
		await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true));
		expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ series: [] });
	});

	// Confirming a guess: the value stays as it is, and is locked.
	it('locks an untouched field without rewriting it', async () => {
		const calls = serve();
		await openDialog();
		await fireEvent.click(screen.getByRole('button', { name: 'Lock series' }));
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));
		await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true));
		expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ confirm: ['series'] });
	});

	// Typing offers the series already on the shelf, debounced: one search for
	// a burst of keystrokes, not one per letter.
	it('offers existing series while typing a series name', async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		try {
			const calls = serve({ series: [{ id: 's9', name: 'Pellucidar', books: 5 }] });
			await openDialog({ ...BOOK, series: [] });
			await fireEvent.click(screen.getByRole('button', { name: 'Add a series' }));
			const input = screen.getByLabelText('Series name');
			await fireEvent.input(input, { target: { value: 'Al' } });
			await fireEvent.input(input, { target: { value: 'Alca' } });
			await vi.advanceTimersByTimeAsync(300);

			await waitFor(() =>
				expect(document.querySelector('datalist option[value="Pellucidar"]')).not.toBeNull()
			);
			const searches = calls.filter((c) => c.url.startsWith('/api/series'));
			expect(searches.map((c) => c.url)).toEqual(['/api/series?q=Alca']);
			expect(input.getAttribute('list')).toBe(document.querySelector('datalist')?.id);
		} finally {
			vi.useRealTimers();
		}
	});

	it('saves nothing when nothing changed', async () => {
		const calls = serve();
		await openDialog();
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));
		expect(calls.some((c) => c.method === 'PUT')).toBe(false);
	});

	it('keeps the dialog open and says why when the save is refused', async () => {
		serve({ fails: true });
		const onsaved = await openDialog();
		await fireEvent.input(screen.getByLabelText('Title'), { target: { value: 'x' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));
		await waitFor(() =>
			expect(screen.getByRole('alert')).toHaveTextContent('a book needs a title')
		);
		expect(onsaved).not.toHaveBeenCalled();
	});

	// TAKING THE MATCH BACK. Before this there was no way to undo an
	// adoption, so a book matched to the wrong record wore its title
	// permanently: the lookup skips a work that already holds a provider id,
	// and the provider's provenance outranks the folder name the next scan
	// would write.
	describe('the provider match', () => {
		const matched: Book = { ...BOOK, matched_to: 'hardcover' };

		// The FALSIFIER, and it is the reason the server grew a field for this
		// rather than the dialog inferring one: BOOK's series already says
		// "Hardcover", so a control keyed on a provider STAMP would appear on
		// every book a lookup has ever touched — including one whose match was
		// taken back a minute ago, whose locked stamps stay behind.
		it('is not offered on a book that holds no match', async () => {
			serve();
			await openDialog();
			expect(screen.getByText(/Hardcover/)).toBeInTheDocument();
			expect(screen.queryByRole('button', { name: 'Take the match back' })).toBeNull();
		});

		it('is taken back with one press, and the book is reloaded', async () => {
			const calls = serve();
			const onsaved = await openDialog(matched);

			await fireEvent.click(screen.getByRole('button', { name: 'Take the match back' }));

			await waitFor(() => expect(onsaved).toHaveBeenCalled());
			expect(calls.filter((c) => c.method === 'DELETE').map((c) => c.url)).toEqual([
				'/api/books/b1/match'
			]);
			// Nothing was saved alongside it: taking a match back is not a
			// correction, and it must not lock the values it leaves behind.
			expect(calls.some((c) => c.method === 'PUT')).toBe(false);
		});

		it('keeps the dialog open and says why when the take-back is refused', async () => {
			serve({ fails: true });
			const onsaved = await openDialog(matched);
			await fireEvent.click(screen.getByRole('button', { name: 'Take the match back' }));
			await waitFor(() => expect(screen.getByRole('alert')).toBeInTheDocument());
			expect(onsaved).not.toHaveBeenCalled();
		});

		// ASKING FOR A NEW ONE. Without it a person watches an unchanged
		// screen: the automatic repair is detach then scan then
		// lookup, each on its own schedule, and none of it reachable from the
		// book they were looking at.
		describe('looking it up again', () => {
			it('is offered on a book with no match, and reports what it decided', async () => {
				const calls = serve({ rematch: { outcome: 'matched', title_restored: false } });
				const onsaved = await openDialog();

				await fireEvent.click(screen.getByRole('button', { name: 'Look it up again' }));

				await waitFor(() => expect(onsaved).toHaveBeenCalled());
				expect(calls.filter((c) => c.method === 'POST').map((c) => c.url)).toEqual([
					'/api/books/b1/match'
				]);
				expect(screen.getByText(/Matched\./)).toBeInTheDocument();
			});

			// THE POINT OF THE ISSUE. The two halves are one action in a
			// person's head, so the button for the second must be reachable
			// without closing and reopening the dialog.
			it('is reachable straight after taking the match back', async () => {
				serve({ rematch: { outcome: 'matched' } });
				await openDialog(matched);

				await fireEvent.click(screen.getByRole('button', { name: 'Take the match back' }));

				await waitFor(() =>
					expect(screen.getByRole('button', { name: 'Look it up again' })).toBeInTheDocument()
				);
				expect(screen.queryByRole('button', { name: 'Take the match back' })).toBeNull();
			});

			it('says so when the folder name came back with it', async () => {
				serve({
					rematch: { outcome: 'matched', title_restored: true, title: 'The Time Machine' }
				});
				await openDialog();
				await fireEvent.click(screen.getByRole('button', { name: 'Look it up again' }));
				await waitFor(() => expect(screen.getByText(/The Time Machine/)).toBeInTheDocument());
			});

			// A record FOUND and deliberately not taken is not the same answer
			// as finding nothing, and reads as a bug if it is worded that way.
			it('explains a held record rather than calling it nothing', async () => {
				serve({ rematch: { outcome: 'held', why: 'fragment' } });
				await openDialog();
				await fireEvent.click(screen.getByRole('button', { name: 'Look it up again' }));
				await waitFor(() =>
					expect(screen.getByText(/only part of the whole book/)).toBeInTheDocument()
				);
			});

			it('says the author will be read again when nothing local matched', async () => {
				serve({ rematch: { outcome: 'nothing', authors_due: 1 } });
				await openDialog();
				await fireEvent.click(screen.getByRole('button', { name: 'Look it up again' }));
				await waitFor(() =>
					expect(screen.getByText(/read again on the next lookup/)).toBeInTheDocument()
				);
			});
		});
	});
});
