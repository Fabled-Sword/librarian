import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import Integrity from './Integrity.svelte';
import { type Call, fakeFetch, inTurn, json } from '#lib/fetch.testsupport.ts';

let requests: Call[] = [];

/** Answers each GET with the next response in turn, repeating the last. */
function serve(...answers: { body: unknown; status?: number }[]) {
	requests = fakeFetch(inTurn(...answers.map((a) => () => json(a.body, a.status ?? 200))));
}

const SPANNING = {
	key: 'books_in_two_libraries',
	name: 'Books filed in two libraries',
	means: "A book whose files sit under another library's folder.",
	housekeeping: false,
	count: 0,
	findings: [],
	hidden: 0
};
const NO_WORK = {
	key: 'books_without_a_work',
	name: 'Books with no work',
	means: 'A book the scanner started creating and never finished.',
	housekeeping: false,
	count: 0,
	findings: [],
	hidden: 0
};
// A check whose subject is the DISK. Its findings are paths, it carries no
// books at all, and its number is a fact rather than a fault.
const FOLDERS = {
	key: 'contents_in_several_folders',
	name: 'One file under several folder names',
	means: 'The same bytes are filed in more than one folder.',
	housekeeping: true,
	count: 1,
	findings: [
		{
			books: [],
			paths: [
				'/media/books/Lewis Carroll/The Hunting of the Snark/The Hunting of the Snark.epub',
				'/media/books/Alexandre Dumas/Twenty Years After/Twenty Years After.epub'
			]
		}
	],
	hidden: 0
};

const DRIFTWOOD = { id: 'e1', title: 'Driftwood', library: 'Books', has_page: true };

afterEach(() => {
	vi.unstubAllGlobals();
});

/**
 * Opens one check's findings. Each check is one line until asked, so a finding
 * is there only after its Show.
 */
async function show(name: string) {
	await fireEvent.click(await screen.findByRole('button', { name: `Show what “${name}” found` }));
}

describe('the catalogue checks', () => {
	it('says outright when nothing is wrong', async () => {
		serve({ body: { checks: [SPANNING, NO_WORK] } });
		render(Integrity);

		expect(await screen.findByText('Nothing wrong found.')).toBeInTheDocument();
		expect(requests.map((r) => r.url)).toEqual(['/api/maintenance/integrity']);
	});

	// The client keeps no list of checks, so a name it has never heard of must
	// render exactly like the ones it has.
	it("shows the checks the server sends, in the server's words", async () => {
		serve({
			body: {
				checks: [
					{ ...SPANNING, key: 'invented', name: 'A check added later', means: 'Its own words.' }
				]
			}
		});
		render(Integrity);

		expect(await screen.findByText('A check added later')).toBeInTheDocument();
		// What it means is behind its (?), in the server's words.
		expect(screen.queryByText('Its own words.')).not.toBeInTheDocument();
		await fireEvent.click(screen.getByRole('button', { name: 'About A check added later' }));
		expect(screen.getByText('Its own words.')).toBeInTheDocument();
	});

	// Each check is one line until asked.
	it('keeps a check to one line until its findings are asked for', async () => {
		serve({ body: { checks: [{ ...SPANNING, count: 1, findings: [{ books: [DRIFTWOOD] }] }] } });
		render(Integrity);

		const toggle = await screen.findByRole('button', {
			name: 'Show what “Books filed in two libraries” found'
		});
		expect(toggle).toHaveAttribute('aria-expanded', 'false');
		expect(screen.queryByRole('link', { name: 'Driftwood' })).not.toBeInTheDocument();

		await fireEvent.click(toggle);
		expect(screen.getByRole('link', { name: 'Driftwood' })).toBeInTheDocument();
		const hide = screen.getByRole('button', {
			name: 'Hide what “Books filed in two libraries” found'
		});
		expect(hide).toHaveAttribute('aria-expanded', 'true');
		await fireEvent.click(hide);
		expect(screen.queryByRole('link', { name: 'Driftwood' })).not.toBeInTheDocument();
	});

	it('offers no Show on a check that found nothing', async () => {
		serve({ body: { checks: [SPANNING] } });
		render(Integrity);
		await screen.findByText('Nothing wrong found.');
		expect(screen.queryByRole('button', { name: /^Show what/ })).not.toBeInTheDocument();
	});

	it('names a book it found and links to its page', async () => {
		serve({
			body: { checks: [{ ...SPANNING, count: 1, findings: [{ books: [DRIFTWOOD] }] }, NO_WORK] }
		});
		render(Integrity);
		await show('Books filed in two libraries');

		const link = await screen.findByRole('link', { name: 'Driftwood' });
		expect(link).toHaveAttribute('href', '/books/e1');
		expect(screen.getByText(/in Books/)).toBeInTheDocument();
		expect(screen.queryByText('Nothing wrong found.')).not.toBeInTheDocument();
	});

	// A book with no work has no page; a link would be a 404 dressed as help.
	it('does not link a book that has no page to open', async () => {
		serve({
			body: {
				checks: [
					SPANNING,
					{
						...NO_WORK,
						count: 1,
						findings: [{ books: [{ id: 'e2', title: '', library: 'Books', has_page: false }] }]
					}
				]
			}
		});
		render(Integrity);
		await show('Books with no work');

		expect(await screen.findByText('Untitled book')).toBeInTheDocument();
		expect(screen.queryByRole('link')).not.toBeInTheDocument();
	});

	it('names both books of a review pair', async () => {
		const phoenix = {
			id: 'e3',
			title: 'The Phoenix and the Carpet',
			library: 'Audiobooks',
			has_page: true
		};
		serve({
			body: {
				checks: [
					{
						key: 'one_grouping_claimed_across_two_libraries',
						name: 'Review questions across two libraries',
						means: 'The question itself is the mistake.',
						count: 1,
						findings: [{ books: [DRIFTWOOD, phoenix] }],
						hidden: 0
					}
				]
			}
		});
		render(Integrity);
		await show('Review questions across two libraries');

		expect(await screen.findByRole('link', { name: 'Driftwood' })).toBeInTheDocument();
		expect(screen.getByRole('link', { name: 'The Phoenix and the Carpet' })).toHaveAttribute(
			'href',
			'/books/e3'
		);
	});

	// Three found, one named, one in a library this admin cannot see — which
	// leaves one beyond the listed fifty. Each shortfall is said on its own.
	it('accounts for every finding it does not name', async () => {
		serve({
			body: { checks: [{ ...SPANNING, count: 3, hidden: 1, findings: [{ books: [DRIFTWOOD] }] }] }
		});
		render(Integrity);
		await show('Books filed in two libraries');

		expect(await screen.findByText(/1 is in a library you have no access to/)).toBeInTheDocument();
		expect(screen.getByText('1 more not listed.')).toBeInTheDocument();
	});

	it('says nothing about unnamed findings when every one is named', async () => {
		serve({ body: { checks: [{ ...SPANNING, count: 1, findings: [{ books: [DRIFTWOOD] }] }] } });
		render(Integrity);
		await show('Books filed in two libraries');

		await screen.findByRole('link', { name: 'Driftwood' });
		expect(screen.queryByText(/no access to/)).not.toBeInTheDocument();
		expect(screen.queryByText(/not listed/)).not.toBeInTheDocument();
	});

	// THE FAILURE THAT MATTERS: a check that could not run must not read as a
	// catalogue with nothing wrong in it.
	it('reports a failure instead of an all-clear', async () => {
		serve({
			body: { error: { code: 'internal', message: 'The checks could not run.' } },
			status: 500
		});
		render(Integrity);

		expect(await screen.findByRole('alert')).toBeInTheDocument();
		expect(screen.queryByText('Nothing wrong found.')).not.toBeInTheDocument();
		expect(screen.getByRole('button', { name: 'Check again' })).toBeEnabled();
	});

	it('runs the checks again on request', async () => {
		serve(
			{ body: { checks: [SPANNING] } },
			{ body: { checks: [{ ...SPANNING, count: 1, findings: [{ books: [DRIFTWOOD] }] }] } }
		);
		render(Integrity);
		await screen.findByText('Nothing wrong found.');

		await fireEvent.click(screen.getByRole('button', { name: 'Check again' }));
		await show('Books filed in two libraries');

		expect(await screen.findByRole('link', { name: 'Driftwood' })).toBeInTheDocument();
		await waitFor(() => expect(requests).toHaveLength(2));
	});
});

// A check whose subject is the disk rather than the catalogue. Its number is a
// FACT, so it must not read as a fault — a library's files are often filed
// under more than one folder name, and a permanently red number teaches the
// reader to stop looking at the page.
describe('housekeeping checks', () => {
	// THE ASSERTION THAT MATTERS. If housekeeping counted as a defect this
	// sentence would be unreachable for ever in a real library.
	it('still says nothing is wrong when only housekeeping has findings', async () => {
		serve({ body: { checks: [SPANNING, NO_WORK, FOLDERS] } });
		render(Integrity);

		expect(await screen.findByText('Nothing wrong found.')).toBeInTheDocument();
	});

	// Falsifies the test above: a real defect alongside housekeeping
	// must still break the all-clear, or the flag would have switched the whole
	// page off rather than one check.
	it('does not say nothing is wrong when a real defect has findings', async () => {
		serve({
			body: {
				checks: [{ ...SPANNING, count: 1, findings: [{ books: [DRIFTWOOD] }] }, FOLDERS]
			}
		});
		render(Integrity);
		await show('Books filed in two libraries');

		await screen.findByRole('link', { name: 'Driftwood' });
		expect(screen.queryByText('Nothing wrong found.')).not.toBeInTheDocument();
	});

	it('marks the check as housekeeping so its number is not read as a fault', async () => {
		serve({ body: { checks: [FOLDERS] } });
		render(Integrity);

		expect(await screen.findByText('housekeeping')).toBeInTheDocument();
	});

	// The paths ARE the finding. A title cannot say which two folders hold one
	// file, and going to look at them is the whole action available.
	it('names the paths one payload is filed under, and links nothing', async () => {
		serve({ body: { checks: [FOLDERS] } });
		render(Integrity);
		await show('One file under several folder names');

		expect(
			await screen.findByText(
				'/media/books/Lewis Carroll/The Hunting of the Snark/The Hunting of the Snark.epub'
			)
		).toBeInTheDocument();
		expect(
			screen.getByText('/media/books/Alexandre Dumas/Twenty Years After/Twenty Years After.epub')
		).toBeInTheDocument();
		// No book, so no page to open — a link here would be a 404 dressed as help.
		expect(screen.queryByRole('link')).not.toBeInTheDocument();
	});
});

// A file the last scan did not find. The path says where; only the note says
// whether it is actually gone — and a file still on disk reported as vanished
// reads as data loss without it.
describe('files the last scan did not find', () => {
	it("shows the server's note beside the path", async () => {
		const missed = {
			key: 'files_the_last_scan_did_not_find',
			name: 'Files the last scan did not find',
			means: 'Files the most recent completed scan did not come across.',
			housekeeping: true,
			count: 1,
			findings: [
				{
					books: [],
					paths: ['/media/audiobooks/Abraham Merritt/Tangents (2012)/cover.mp3'],
					note: 'Still on disk (not part of any book) — the scan passed over it without marking it seen.'
				}
			],
			hidden: 0
		};
		serve({ body: { checks: [SPANNING, missed] } });
		render(Integrity);
		await show('Files the last scan did not find');

		expect(
			await screen.findByText('/media/audiobooks/Abraham Merritt/Tangents (2012)/cover.mp3')
		).toBeInTheDocument();
		expect(screen.getByText(/Still on disk \(not part of any book\)/)).toBeInTheDocument();
		// Housekeeping: a fact about the disk, so the report is still clean.
		expect(screen.getByText('Nothing wrong found.')).toBeInTheDocument();
	});

	it('adds nothing to a path finding that carries no note', async () => {
		serve({ body: { checks: [FOLDERS] } });
		const { container } = render(Integrity);
		await show('One file under several folder names');

		await screen.findByText(/The Hunting of the Snark.epub/);
		expect(container.querySelector('.note')).toBeNull();
	});

	// A book whose folder was deleted outside the app stays on the shelf
	// until a person says otherwise, and this is where they say it.
	describe('forgetting books whose files are gone', () => {
		const GONE = {
			key: 'files_the_last_scan_did_not_find',
			name: 'Files the last scan did not find',
			means: 'Files the catalogue knows about that the last scan did not come across.',
			housekeeping: true,
			count: 2,
			findings: [
				{
					books: [],
					paths: ['/media/audiobooks/Gone/01.m4a'],
					note: 'No longer on disk (part of a book).'
				}
			],
			hidden: 0,
			action: {
				label: 'Forget books whose files are all gone',
				confirm: 'Every file of each book is checked on disk first.',
				endpoint: '/api/maintenance/forget-gone-books'
			}
		};

		function forgetServer(said = 'Let go of 1 book whose files are all gone.') {
			const posts: { url: string; body: unknown }[] = [];
			fakeFetch(({ url, method, body: sent }) => {
				if (method !== 'POST') return json({ checks: [GONE] });
				posts.push({ url, body: sent ?? {} });
				return json({ said });
			});
			return posts;
		}

		it('asks first, then forgets, and says what it did', async () => {
			const posts = forgetServer();
			render(Integrity);

			await fireEvent.click(
				await screen.findByRole('button', { name: 'Forget books whose files are all gone' })
			);
			// Nothing has gone yet: the press only opens the sentence.
			expect(posts).toEqual([]);
			expect(screen.getByText(/checked on disk first/)).toBeInTheDocument();

			await fireEvent.click(screen.getByRole('button', { name: 'Yes, forget them' }));
			await waitFor(() =>
				expect(posts).toEqual([{ url: '/api/maintenance/forget-gone-books', body: {} }])
			);
			expect(await screen.findByText(/Let go of 1 book/)).toBeInTheDocument();
		});

		it('keeps "Keep them" as a way out', async () => {
			const posts = forgetServer();
			render(Integrity);

			await fireEvent.click(
				await screen.findByRole('button', { name: 'Forget books whose files are all gone' })
			);
			await fireEvent.click(screen.getByRole('button', { name: 'Keep them' }));
			expect(posts).toEqual([]);
			expect(screen.queryByText(/checked on disk first/)).toBeNull();
		});

		// ONE PRESS. A reader's place in a copy that goes is set aside,
		// not a reason to keep the copy, so there is no second press to offer
		// even when the answer says some reading was kept.
		it('offers no second press when reading was set aside', async () => {
			const posts = forgetServer(
				'Let go of 1 book whose files are all gone. What people had in 1 book was kept.'
			);
			render(Integrity);

			await fireEvent.click(
				await screen.findByRole('button', { name: 'Forget books whose files are all gone' })
			);
			await fireEvent.click(screen.getByRole('button', { name: 'Yes, forget them' }));
			expect(await screen.findByText(/was kept/)).toBeInTheDocument();
			expect(posts).toHaveLength(1);
			expect(screen.queryByRole('button', { name: /Also forget/ })).toBeNull();
		});
	});
});
