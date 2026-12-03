import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import Page from './ReviewQueues.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

// NOT named +page.test.ts — SvelteKit's route walker rejects an unrecognised
// `+`-prefixed file in a route directory, which breaks the BUILD rather than
// failing a test.

const PAIR = {
	id: 'p1',
	proposed: 'same',
	confidence: 0.8,
	left: {
		grouping_id: 'ga',
		edition_id: 'ea',
		title: 'A Princess of Mars (2 of 3)',
		library_id: 'l1',
		library_name: 'Audiobooks'
	},
	right: {
		grouping_id: 'gb',
		edition_id: 'eb',
		title: 'A Princess of Mars (3 of 3)',
		library_id: 'l1',
		library_name: 'Audiobooks'
	},
	evidence: { shared_asin: true, runtime: { left: 12, right: 11.5 } }
};

// The shape the engine actually writes (internal/ingest/convert.go), and a
// real row out of a real review queue: 416 files in one folder claiming 54.86h
// against a stated 8.49h. Five checks agree; the one that does not is the whole
// reason the card exists.
const GROUPING = {
	id: 'g1',
	edition_id: 'e1',
	library_id: 'l1',
	title: 'The Monster Men',
	format: 'audiobook',
	status: 'needs_review',
	confidence: 0.62,
	signals: {
		confidence: 0,
		evidence_weight: 0.95,
		file_count: 416,
		signals: [
			{
				name: 'album_consistency',
				weight: 0.3,
				verdict: 'agree',
				observation: 'one album across 416 files: "The Monster Men"'
			},
			{
				name: 'runtime_cross_check',
				weight: 0.25,
				verdict: 'dissent',
				observation:
					'416 files summing to 54.86h against a stated 8.49h (+546.0%) — 6.5x the stated runtime: either several books share this folder, or the chapter list covers only part of one'
			},
			{
				name: 'track_completeness',
				weight: 0.2,
				verdict: 'silent',
				observation: 'no track numbers'
			},
			{
				name: 'directory',
				weight: 0.1,
				verdict: 'agree',
				observation:
					'all files under "Edgar Rice Burroughs/The Monster Men/1 - The Monster Men (2012)"'
			}
		]
	}
};

function serve(queue: Record<string, unknown>, files: unknown[] = []) {
	return fakeFetch(({ url, method }) => {
		if (method !== 'GET') return json({ ok: true });
		if (url.includes('/files')) return json({ items: files });
		return json({ groupings: [], pairs: [], alerts: [], ...queue });
	});
}

afterEach(() => vi.unstubAllGlobals());

describe('the review queue', () => {
	// The steady state, and it must not read as a broken screen.
	it('says there is nothing to decide when the queue is empty', async () => {
		serve({});
		render(Page);
		await waitFor(() => expect(screen.getByText(/Nothing to decide/i)).toBeInTheDocument());
	});

	// The check that disagreed answers the question, so it leads the card in
	// words, rather than sitting among the checks that agreed.
	it('leads with the reason for doubt, in words, above the book', async () => {
		serve({ groupings: [GROUPING] });
		render(Page);

		// The finding is a heading over the card, not a phrase inside it.
		await waitFor(() =>
			expect(
				screen.getByRole('heading', { name: /The audio is longer than the metadata claims/ })
			).toBeInTheDocument()
		);
		expect(screen.getByText('The Monster Men')).toBeInTheDocument();
		// The measurement, on its own, where a reader looks first.
		expect(screen.getByText(/6\.5x the stated runtime/)).toBeInTheDocument();
		// Agreement is counted, never spelled out — that was the wall.
		expect(screen.getByText(/2 checks agree · 1 had nothing to say/)).toBeInTheDocument();
		expect(screen.queryByText(/album_consistency/)).not.toBeInTheDocument();
	});

	// The card asks a question whose real answer is a filing job, and nobody can
	// do one without being told which folder.
	it('says where on disk the folder is', async () => {
		serve({ groupings: [GROUPING] });
		render(Page);
		await waitFor(() =>
			expect(
				screen.getByText(/Edgar Rice Burroughs\/The Monster Men\/1 - The Monster Men \(2012\)/)
			).toBeInTheDocument()
		);
	});

	it('keeps every check, behind a disclosure, for when the finding looks wrong', async () => {
		serve({ groupings: [GROUPING] });
		render(Page);
		await waitFor(() => expect(screen.getByText('The Monster Men')).toBeInTheDocument());
		// Closed by default: the checks are for diagnosing the engine, not for
		// answering the question.
		expect(screen.queryByText('Total runtime')).not.toBeInTheDocument();

		await fireEvent.click(screen.getByRole('button', { name: /All checks/i }));

		await waitFor(() => expect(screen.getByText('Total runtime')).toBeInTheDocument());
		expect(screen.getByText('Album tag')).toBeInTheDocument();
		expect(screen.getByText('Track numbers')).toBeInTheDocument();
		// In the reader's words. The column printed the engine's own values —
		// "dissent" in the row a person opens the table to find, and "silent",
		// which reads as a check that declined to speak rather than one with
		// nothing to measure.
		expect(screen.getByText('Disagrees')).toBeInTheDocument();
		expect(screen.getByText('No data')).toBeInTheDocument();
		expect(screen.queryByText('dissent')).not.toBeInTheDocument();
	});

	it('loads the files only when the evidence is opened', async () => {
		const calls = serve({ groupings: [GROUPING] }, [
			{ id: 'f1', path: '/x/01.mp3', ordinal: 0, role: 'content', duration_seconds: 3600 }
		]);
		render(Page);
		await waitFor(() => expect(screen.getByText('The Monster Men')).toBeInTheDocument());
		expect(calls.some((c) => c.url.includes('/files'))).toBe(false);

		await fireEvent.click(screen.getByRole('button', { name: /Show files/i }));
		// The folder once, then the file by its name.
		await waitFor(() => expect(screen.getByText('01.mp3')).toBeInTheDocument());
		expect(screen.getByText('/x')).toBeInTheDocument();
		// The total is the decisive number for an audiobook.
		expect(screen.getByText(/1 files · 1h 00m in total/)).toBeInTheDocument();
	});

	// The Four Just Men's card: thirty-two files that each began
	// /media/audiobooks/Edgar Wallace-The Four Just Men/. The folder is said once,
	// under its library, and each file is its name.
	it('says the folder once, under its library, and each file by name', async () => {
		const root = '/media/audiobooks';
		const dir = `${root}/Edgar Wallace-The Four Just Men`;
		serve({ groupings: [GROUPING] }, [
			{ id: 'f1', path: `${dir}/Z00123_001_IN.mp3`, root, ordinal: 0, role: 'content' },
			{ id: 'f2', path: `${dir}/Z00123_004_C001.mp3`, root, ordinal: 1, role: 'content' }
		]);
		render(Page);
		await waitFor(() => expect(screen.getByText('The Monster Men')).toBeInTheDocument());
		await fireEvent.click(screen.getByRole('button', { name: /Show files/i }));

		const folder = await screen.findByText(/Edgar Wallace-The Four Just Men$/);
		expect(folder.textContent).not.toContain('/media');
		// The whole path is not lost: it is the tooltip.
		expect(folder.closest('code')).toHaveAttribute('title', dir);
		expect(screen.getByText('Z00123_001_IN.mp3')).toBeInTheDocument();
		expect(screen.getByText('Z00123_004_C001.mp3')).toHaveAttribute(
			'title',
			`${dir}/Z00123_004_C001.mp3`
		);
		expect(screen.queryByText(new RegExp(`${dir}/Z00123`))).not.toBeInTheDocument();
	});

	// Each file says how big it is and, for an ebook, which book it says
	// it is inside.
	it('shows each file’s size and the book it says it is', async () => {
		serve({ groupings: [{ ...GROUPING, title: 'A Dog of Flanders', format: 'ebook' }] }, [
			{
				id: 'f1',
				path: '/b/Jack London/A Dog of Flanders/South Sea Tales.mobi',
				ordinal: 1,
				role: 'content',
				size_bytes: 2_400_000,
				stated: { title: 'South Sea Tales', authors: ['Jack London'], language: 'en' }
			}
		]);
		render(Page);
		await waitFor(() => expect(screen.getByText('A Dog of Flanders')).toBeInTheDocument());
		await fireEvent.click(screen.getByRole('button', { name: /Show files/i }));
		await waitFor(() => expect(screen.getByText('South Sea Tales')).toBeInTheDocument());
		expect(screen.getByText('2 MB')).toBeInTheDocument();
		expect(screen.getByText(/by Jack London/)).toBeInTheDocument();
	});

	it('confirms a grouping', async () => {
		const calls = serve({ groupings: [GROUPING] });
		render(Page);
		await waitFor(() => expect(screen.getByText('The Monster Men')).toBeInTheDocument());

		await fireEvent.click(screen.getByRole('button', { name: /Yes, one book/i }));

		await waitFor(() => {
			const post = calls.find((c) => c.url.includes('/api/review/groupings/g1'));
			expect(post?.body).toEqual({ answer: 'one_book' });
		});
	});

	// The button that did not exist. Every card in a real review queue was
	// a folder holding several books, and the only answer offered was "yes".
	it('lets a reader say it is NOT one book', async () => {
		const calls = serve({ groupings: [GROUPING] });
		render(Page);
		await waitFor(() => expect(screen.getByText('The Monster Men')).toBeInTheDocument());

		await fireEvent.click(screen.getByRole('button', { name: /Not one book/i }));

		await waitFor(() => {
			const post = calls.find((c) => c.url.includes('/api/review/groupings/g1'));
			expect(post?.body).toEqual({ answer: 'not_one_book' });
		});
	});

	// Dozens of cards that each need reading individually is a transcript, not a queue.
	it('gathers the queue by finding, with a count', async () => {
		serve({
			groupings: [
				GROUPING,
				{ ...GROUPING, id: 'g2', title: 'Treasure Island' },
				{
					...GROUPING,
					id: 'g3',
					title: 'A Quiet One',
					signals: {
						file_count: 2,
						signals: [
							{
								name: 'album_consistency',
								weight: 0.3,
								verdict: 'silent',
								observation: 'no album tag'
							}
						]
					}
				}
			]
		});
		render(Page);

		await waitFor(() =>
			expect(
				screen.getByRole('heading', { name: /The audio is longer than the metadata claims/ })
			).toBeInTheDocument()
		);
		// One heading for the two that share a finding, carrying its count —
		// and a separate one for the book with a different problem.
		const shared = screen.getAllByRole('heading', {
			name: /The audio is longer than the metadata claims/
		});
		expect(shared).toHaveLength(1);
		// Asserted on the heading's own text rather than by searching the page
		// for "2": a card showing "416 files · 62% sure" has plenty of digits,
		// and a bare text match would pass on the wrong one.
		expect(shared[0].textContent).toContain('2');
		expect(screen.getByRole('heading', { name: /Not much to go on/ })).toBeInTheDocument();
		// All three books are still on screen — grouping is a heading, not a
		// filter.
		expect(screen.getByText('Treasure Island')).toBeInTheDocument();
		expect(screen.getByText('A Quiet One')).toBeInTheDocument();
	});

	// The reasons inside "Is this one book?" are easy to miss. The index names every
	// section and every reason, with its count, and each points at its place.
	it('indexes its sections and reasons, each with a count and a place to go', async () => {
		serve({ groupings: [GROUPING, { ...GROUPING, id: 'g2', title: 'Another' }], pairs: [PAIR] });
		render(Page);
		const index = await screen.findByRole('navigation', { name: 'Review sections' });
		const links = Array.from(index.querySelectorAll('a'));
		const text = links.map(
			(a) =>
				`${a.querySelector('.label')?.textContent?.trim()} ${a.querySelector('.n')?.textContent}`
		);
		expect(text).toEqual([
			'Is this one book? 2',
			'The audio is longer than the metadata claims 2',
			'Are these the same book? 1'
		]);
		for (const a of links) {
			const id = a.getAttribute('href')?.slice(1) ?? '';
			expect(document.getElementById(id), `#${id} has somewhere to land`).not.toBeNull();
		}
	});

	// Things to look at, gathered by what each says.
	// The generic scan_warning is split by its claim: nine "identifier already
	// names another edition" cards hid among unrelated ones under one heading.
	it('gathers things to look at by what each one says, and indexes them', async () => {
		const alert = (id: string, kind: string, field: string, title: string) => ({
			id,
			library_id: 'l1',
			entity_kind: 'edition',
			entity_id: 'e' + id,
			field_name: field,
			kind,
			severity: 'warning',
			raised_at: '2026-09-30T00:00:00Z',
			book_title: title
		});
		serve({
			alerts: [
				alert('1', 'scan_warning', 'identifier:isbn13', 'The Adventures of Sherlock Holmes'),
				alert('2', 'scan_warning', 'identifier:asin', 'Feeding the Mind, and Other Essays'),
				alert('3', 'scan_warning', 'unplayable', 'The Valley of the Moon'),
				alert('4', 'catalogue_mismatch', 'catalogue_file_title', 'The Lost Princess')
			]
		});
		render(Page);

		const index = await screen.findByRole('navigation', { name: 'Review sections' });
		const text = Array.from(index.querySelectorAll('a')).map(
			(a) =>
				`${a.querySelector('.label')?.textContent?.trim()} ${a.querySelector('.n')?.textContent}`
		);
		expect(text).toEqual([
			'Things to look at 4',
			'An identifier already names another book 2',
			'Files with no audio that can be read 1',
			'The file names a different book 1'
		]);
		for (const a of Array.from(index.querySelectorAll('a'))) {
			const id = a.getAttribute('href')?.slice(1) ?? '';
			expect(document.getElementById(id), `#${id} has somewhere to land`).not.toBeNull();
		}
		// One heading per claim, carrying its count, and the cards are the books.
		const ids = screen.getAllByRole('heading', {
			name: /An identifier already names another book/
		});
		expect(ids).toHaveLength(1);
		expect(ids[0].textContent).toContain('2');
		expect(screen.getByText('The Adventures of Sherlock Holmes')).toBeInTheDocument();
		expect(screen.getByText('The Valley of the Moon')).toBeInTheDocument();
		// The generic words are gone wherever a claim has its own.
		expect(screen.queryByText('Something to look at')).not.toBeInTheDocument();
	});

	it('offers the four answers as consequences rather than jargon', async () => {
		serve({ pairs: [PAIR] });
		render(Page);

		await waitFor(() =>
			expect(screen.getByRole('radio', { name: /One recording, filed twice/ })).toBeInTheDocument()
		);
		expect(screen.getByRole('radio', { name: /Halves of one release/ })).toBeInTheDocument();
		expect(
			screen.getByRole('radio', { name: /Different recordings of one book/ })
		).toBeInTheDocument();
		expect(screen.getByRole('radio', { name: /Unrelated/ })).toBeInTheDocument();
	});

	// A scan only takes back a stale card for the groupings that scan saw,
	// so "which library do I scan to clear this?" is a question the
	// card has to answer — and on a cross-format pair the library is also the
	// only thing telling the two identical titles apart.
	it('names the library each side of a pair lives in', async () => {
		const crossFormat = {
			...PAIR,
			proposed: 'variant',
			left: { ...PAIR.left, title: 'Sylvie and Bruno', library_name: 'Books' },
			right: { ...PAIR.right, title: 'Sylvie and Bruno', library_name: 'Audiobooks' }
		};
		serve({ pairs: [crossFormat] });
		render(Page);

		await waitFor(() => expect(screen.getByText('in Books')).toBeInTheDocument());
		expect(screen.getByText('in Audiobooks')).toBeInTheDocument();

		// And the survivor choice, where two bare titles would read as the same
		// option twice.
		const keep = screen.getByLabelText('Keep') as HTMLSelectElement;
		const options = [...keep.options].map((o) => o.textContent?.replace(/\s+/g, ' ').trim());
		expect(options).toEqual(['Sylvie and Bruno — Books', 'Sylvie and Bruno — Audiobooks']);
	});

	// Which side survives only means something when one is being absorbed, and
	// for part_of the order IS the meaning.
	it('asks which side survives, and hides the question when nothing is removed', async () => {
		serve({ pairs: [PAIR] });
		render(Page);
		await waitFor(() => expect(screen.getByLabelText('Keep')).toBeInTheDocument());

		await fireEvent.click(screen.getByRole('radio', { name: /Unrelated/ }));
		await waitFor(() => expect(screen.queryByLabelText('Keep')).not.toBeInTheDocument());

		await fireEvent.click(screen.getByRole('radio', { name: /Halves of one release/ }));
		await waitFor(() =>
			expect(screen.getByText(/the other is appended after it/i)).toBeInTheDocument()
		);
	});

	it('applies a pair with the chosen answer and survivor', async () => {
		const calls = serve({ pairs: [PAIR] });
		render(Page);
		await waitFor(() => expect(screen.getByLabelText('Keep')).toBeInTheDocument());

		await fireEvent.click(screen.getByRole('radio', { name: /Halves of one release/ }));
		await fireEvent.click(screen.getByRole('button', { name: /^Apply$/ }));

		await waitFor(() => {
			const post = calls.find((c) => c.url.includes('/api/review/pairs/p1'));
			expect(post?.body).toEqual({ resolution: 'part_of', keep: 'ga' });
		});
	});

	// The alert card led with `field_name || kind` over
	// "misfiled_format · warning · edition" — three pieces of schema vocabulary,
	// no statement of the problem, and no way to tell WHICH book it was about.
	it('says what an alert means and which book it is about', async () => {
		serve({
			alerts: [
				{
					id: 'a2',
					library_id: 'l1',
					entity_kind: 'edition',
					entity_id: 'e1',
					field_name: 'format',
					kind: 'misfiled_format',
					severity: 'warning',
					raised_at: '2026-09-06T00:00:00Z',
					book_title: 'Driftwood',
					detail: {
						message:
							'"E. Nesbit/Driftwood" holds 14 audiobook files but sits in a ebook library. It is catalogued as an audiobook — move the folder under an audiobook root to file it properly.',
						source: 'scanner'
					}
				}
			]
		});
		render(Page);

		// The kind heads its group, and the index names it too.
		await waitFor(() =>
			expect(
				screen.getByRole('heading', { name: /Filed in the wrong library/ })
			).toBeInTheDocument()
		);
		expect(screen.getByText('Driftwood')).toBeInTheDocument();
		// The sentence is written for a person; it is prose, not a table row.
		expect(screen.getByText(/move the folder under an audiobook root/)).toBeInTheDocument();
		// The engine's own words are gone from the card.
		expect(screen.queryByText(/misfiled_format/)).not.toBeInTheDocument();
		// "Source: scanner" is plumbing, and it was a row in the evidence table.
		expect(screen.queryByText('Source')).not.toBeInTheDocument();
	});

	// The intent is the route, and the client names no resolution at all: the
	// word is the server's, so a body carrying one would be a second source of
	// it.
	it("dismisses an alert without naming the server's resolution", async () => {
		const calls = serve({
			alerts: [
				{
					id: 'a1',
					library_id: 'l1',
					entity_kind: 'edition',
					entity_id: 'e1',
					field_name: 'narrator',
					kind: 'provider_disagreement',
					severity: 'warning',
					raised_at: '2026-09-05T00:00:00Z'
				}
			]
		});
		render(Page);
		// The kind, in words, heads the group, not the `field_name`.
		await waitFor(() =>
			expect(screen.getByRole('heading', { name: /Two sources disagree/ })).toBeInTheDocument()
		);

		await fireEvent.click(screen.getByRole('button', { name: /Dismiss/i }));

		await waitFor(() => {
			const post = calls.find((c) => c.url.includes('/api/review/alerts/a1/dismiss'));
			expect(post).toBeDefined();
			expect(post?.body ?? {}).not.toHaveProperty('resolution');
		});
	});

	// A file naming another book by the same author is settled on its card:
	// the book page's "This is a different book", two presses, and the
	// card leaves once the server has read the copy again. Only that kind of
	// card offers it.
	it('reads a copy again from its own files from the card that asks', async () => {
		const mismatch = {
			id: 'a3',
			library_id: 'l1',
			entity_kind: 'edition',
			entity_id: 'e3',
			field_name: 'catalogue_file_title',
			kind: 'catalogue_mismatch',
			severity: 'warning',
			raised_at: '2026-09-30T00:00:00Z',
			book_title: 'The Lost Princess',
			book_format: 'ebook',
			detail: { message: 'This book\'s own file says it is "The Oakdale Affair".' }
		};
		const other = {
			id: 'a4',
			library_id: 'l1',
			entity_kind: 'edition',
			entity_id: 'e4',
			field_name: 'narrator',
			kind: 'provider_disagreement',
			severity: 'warning',
			raised_at: '2026-09-30T00:00:00Z',
			book_title: 'The Monster Men'
		};
		const calls = serve({ alerts: [mismatch, other] });
		render(Page);

		await waitFor(() => expect(screen.getByText('The Lost Princess')).toBeInTheDocument());
		// One offer, on the card it belongs to.
		const offers = screen.getAllByRole('button', { name: 'This is a different book' });
		expect(offers).toHaveLength(1);

		await fireEvent.click(offers[0]);
		// The first press only asks; nothing is sent.
		expect(calls.some((c) => c.url.includes('/reread'))).toBe(false);
		await fireEvent.click(screen.getByRole('button', { name: 'Read it again' }));

		await waitFor(() =>
			expect(calls.some((c) => c.url.includes('/api/books/e3/reread'))).toBe(true)
		);
		await waitFor(() => expect(screen.queryByText('The Lost Princess')).not.toBeInTheDocument());
		expect(screen.getByText(/^The Lost Princess: It is/)).toBeInTheDocument();
		// The other card is untouched, and nothing was dismissed.
		expect(screen.getByText('The Monster Men')).toBeInTheDocument();
		expect(calls.some((c) => c.url.includes('/dismiss'))).toBe(false);
	});

	// A copy far shorter than its book is asked which part it is, and the
	// answer is taken on the card: the same save as Edit details' Part. Only
	// that card offers it, and an answer missing a number is refused here.
	it('takes which part a short copy is on the card that asks', async () => {
		const short = {
			id: 'a5',
			library_id: 'l1',
			entity_kind: 'edition',
			entity_id: 'e5',
			field_name: 'catalogue_runtime',
			kind: 'catalogue_short',
			severity: 'warning',
			raised_at: '2026-11-28T00:00:00Z',
			book_title: 'The Gods of Mars',
			detail: {
				message: 'This copy runs 6h 57m, and the catalogue says the audiobook runs 20h 50m.'
			}
		};
		const other = {
			id: 'a6',
			library_id: 'l1',
			entity_kind: 'edition',
			entity_id: 'e6',
			field_name: 'narrator',
			kind: 'provider_disagreement',
			severity: 'warning',
			raised_at: '2026-11-28T00:00:00Z',
			book_title: 'The Monster Men'
		};
		const calls = serve({ alerts: [short, other] });
		render(Page);

		await waitFor(() =>
			expect(screen.getByRole('heading', { name: /May be one part of a book/ })).toBeInTheDocument()
		);
		const saves = screen.getAllByRole('button', { name: 'Save part' });
		expect(saves).toHaveLength(1);

		await fireEvent.input(screen.getByRole('textbox', { name: 'Part number' }), {
			target: { value: '2' }
		});
		await fireEvent.click(saves[0]);
		expect(screen.getByRole('alert')).toHaveTextContent(/part 2 of 3/);
		expect(calls.some((c) => c.method === 'PUT')).toBe(false);

		await fireEvent.input(screen.getByRole('textbox', { name: 'Number of parts' }), {
			target: { value: '3' }
		});
		await fireEvent.click(saves[0]);
		await waitFor(() =>
			expect(calls.find((c) => c.method === 'PUT')).toMatchObject({
				url: expect.stringContaining('/api/books/e5/details'),
				body: { part: { index: 2, count: 3 } }
			})
		);
		await waitFor(() => expect(screen.queryByText('The Gods of Mars')).not.toBeInTheDocument());
		expect(screen.getByText('The Monster Men')).toBeInTheDocument();
		expect(calls.some((c) => c.url.includes('/dismiss'))).toBe(false);
	});

	// The one queue nobody's engine raised. Every other card here is a
	// finding — a thing the scanner or a provider noticed. A flag is a person
	// saying "this is wrong" without being able to say what is right, so the
	// section shows their words and leads to the book.
	it('shows what a person marked as wrong, in their own words', async () => {
		serve({
			flags: [
				{
					id: 'df1',
					library_id: 'l1',
					entity_kind: 'edition',
					entity_id: 'e9',
					field_name: '',
					note: 'The title is the series, not the book',
					raised_by: 'alex',
					raised_at: '2026-09-23T00:00:00Z',
					book_title: 'Five Children and It'
				}
			]
		});
		render(Page);

		await waitFor(() => expect(screen.getByText('Five Children and It')).toBeInTheDocument());
		expect(screen.getByText(/The title is the series, not the book/)).toBeInTheDocument();
		expect(screen.getByText(/marked by alex/)).toBeInTheDocument();
		// And a way to go look at the thing being complained about.
		expect(screen.getByRole('link', { name: /Open the book/i })).toHaveAttribute(
			'href',
			'/books/e9'
		);
	});

	// A flag is cleared on the BOOK, not on the flag: the row id is the
	// catalogue's, and the endpoint that takes the mark down is the same one
	// the book page uses. Asserted on the URL because a clear addressed to
	// /api/review/flags/df1 — the shape every other card in this queue uses —
	// would 404 in production and pass against a fake that answers everything.
	it('clears a flag through the book it was raised on', async () => {
		const calls = serve({
			flags: [
				{
					id: 'df1',
					library_id: 'l1',
					entity_kind: 'edition',
					entity_id: 'e9',
					field_name: '',
					raised_at: '2026-09-23T00:00:00Z',
					book_title: 'Five Children and It'
				}
			]
		});
		render(Page);
		await waitFor(() => expect(screen.getByText('Five Children and It')).toBeInTheDocument());

		await fireEvent.click(screen.getByRole('button', { name: /Clear the flag/i }));

		await waitFor(() => expect(calls.some((c) => c.url.endsWith('/api/books/e9/flag'))).toBe(true));
		// Gone from the queue without a reload.
		await waitFor(() => expect(screen.queryByText('Five Children and It')).not.toBeInTheDocument());
	});
});
