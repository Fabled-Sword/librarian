import { render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import FileList from './FileList.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

type BookFile = {
	id: string;
	path: string;
	name: string;
	ordinal: number;
	role: string;
	format?: string;
	readable?: boolean;
	duration_seconds?: number;
	size_bytes: number;
	paths?: string[];
	root?: string;
};

// Returns the record so a test asserting ABSENCE can first wait for the request
// to have happened. Without that, "no section is rendered" is satisfied by the
// component not having loaded yet, and the assertion passes for the wrong
// reason — a check that cannot fail.
function serve(items: BookFile[], status = 200) {
	return fakeFetch(() => (status === 200 ? json({ items }) : new Response('', { status })));
}

function file(n: number, over: Partial<BookFile> = {}): BookFile {
	const dir = '/media/audiobooks/Edgar Rice Burroughs/The Monster Men/1 - The Monster Men (2012)';
	return {
		id: `f${n}`,
		path: `${dir}/${n}.mp3`,
		name: `${n}.mp3`,
		ordinal: n - 1,
		role: 'content',
		duration_seconds: 240,
		size_bytes: 1982036,
		...over
	};
}

afterEach(() => vi.unstubAllGlobals());

describe('the file list', () => {
	it('summarises the grouping without being opened', async () => {
		serve([file(1), file(2), file(3)]);
		render(FileList, { props: { bookID: 'b1' } });

		// The count and the summed runtime are the summary — 3 x 240s = 12m.
		await waitFor(() =>
			expect(screen.getByRole('button', { name: /3 files/ })).toBeInTheDocument()
		);
		expect(screen.getByRole('button', { name: /12m/ })).toBeInTheDocument();
	});

	// Collapsed by default: hundreds of files is a real shape for one audiobook, and a
	// page that opens two screens below its own description has been
	// reorganised by its longest section.
	it('keeps the rows shut until asked', async () => {
		serve([file(1), file(2)]);
		render(FileList, { props: { bookID: 'b1' } });

		await waitFor(() =>
			expect(screen.getByRole('button', { name: /2 files/ })).toBeInTheDocument()
		);
		expect(screen.queryByText('1.mp3')).not.toBeInTheDocument();

		screen.getByRole('button', { name: /2 files/ }).click();
		await waitFor(() => expect(screen.getByText('1.mp3')).toBeInTheDocument());
		expect(screen.getByText('2.mp3')).toBeInTheDocument();
	});

	// The directory IS the evidence when the question is whether these files
	// belong together, so it is stated once above the list rather than repeated
	// on every row or trimmed away entirely.
	it('names the folder the files share', async () => {
		serve([file(1), file(2)]);
		render(FileList, { props: { bookID: 'b1' } });
		await waitFor(() =>
			expect(
				screen.getByText(
					'/media/audiobooks/Edgar Rice Burroughs/The Monster Men/1 - The Monster Men (2012)'
				)
			).toBeInTheDocument()
		);
	});

	// Under its library: the root is the same for every book in it, so
	// the folder is said from there, and the whole path is the tooltip.
	it('names the folder under its library when the root is known', async () => {
		const root = '/media/audiobooks';
		serve([file(1, { root }), file(2, { root })]);
		render(FileList, { props: { bookID: 'b1' } });
		const shown = await screen.findByText(
			'Edgar Rice Burroughs/The Monster Men/1 - The Monster Men (2012)'
		);
		expect(shown).toHaveAttribute(
			'title',
			'/media/audiobooks/Edgar Rice Burroughs/The Monster Men/1 - The Monster Men (2012)'
		);
	});

	// The single most useful thing this panel can say to someone looking at a
	// "Needs review" badge. A book assembled out of two directories is the
	// shape of a wrong merge, and noticing it must not require scrolling 400
	// rows and comparing paths by eye.
	it('says so when the files come from more than one directory', async () => {
		serve([file(1), file(2, { path: '/media/audiobooks/Elsewhere/2.mp3' })]);
		render(FileList, { props: { bookID: 'b1' } });
		await waitFor(() => expect(screen.getByText('Across 2 directories.')).toBeInTheDocument());
	});

	// The thing this panel exists to say out loud: files can sit under names
	// claiming different books while holding identical bytes. One file at four
	// paths is ONE book, and the other three names promise books that are not
	// there.
	it('says when one file is filed under several names', async () => {
		serve([
			file(1, {
				path: '/media/books/Edgar Rice Burroughs/The Monster Men (1 of 3)/e.epub',
				paths: [
					'/media/books/Edgar Rice Burroughs/The Monster Men (1 of 3)/e.epub',
					'/media/books/L. M. Montgomery/Anne of Avonlea/Anne of Avonlea.epub'
				]
			})
		]);
		render(FileList, { props: { bookID: 'b1' } });

		await waitFor(() =>
			expect(screen.getByText(/The same file is filed in 2 places/)).toBeInTheDocument()
		);
		expect(screen.getByText('/media/books/L. M. Montgomery/Anne of Avonlea')).toBeInTheDocument();
	});

	// The other fault, told apart from the one above. Several files drawn from
	// several folders is a wrong MERGE; one file at several paths is a
	// duplicate on DISK. Same panel, different sentence, different fix.
	it('does not call a wrong merge a duplicate file', async () => {
		serve([file(1), file(2, { path: '/media/audiobooks/Elsewhere/2.mp3' })]);
		render(FileList, { props: { bookID: 'b1' } });
		await waitFor(() => expect(screen.getByText('Across 2 directories.')).toBeInTheDocument());
		expect(screen.queryByText(/The same file is filed/)).not.toBeInTheDocument();
	});

	// The Monster Men, live: 832 members — 416 content and 416 from a second copy of
	// the same recording, kept as members with role 'duplicate' because that is
	// the identity model working. Summing all of them reported a 27.5h book as
	// 109.73h. The book's runtime counts only the files it plays, so a panel
	// that did not would disagree with the runtime printed above it.
	it('counts and sums only the files that are the book', async () => {
		serve([file(1), file(2), file(3, { role: 'duplicate' }), file(4, { role: 'duplicate' })]);
		render(FileList, { props: { bookID: 'b1' } });

		// 2 x 240s = 8m, not 4 x 240s = 16m.
		await waitFor(() =>
			expect(screen.getByRole('button', { name: /2 files/ })).toBeInTheDocument()
		);
		expect(screen.getByRole('button', { name: /8m/ })).toBeInTheDocument();
		// The duplicates are still SAID, because a book that exists twice on
		// disk is worth knowing about.
		expect(screen.getByRole('button', { name: /2 duplicate/ })).toBeInTheDocument();
	});

	// A role badge on every row of a 416-file book would be 416 repetitions of
	// "yes, this is the book". The exception carries the whole information.
	it('marks only the files that are not the book', async () => {
		serve([file(1), file(2, { role: 'bonus', name: 'interview.mp3' })]);
		render(FileList, { props: { bookID: 'b1' } });

		// ONE file is the book. The interview is named by its own role rather
		// than lumped in with duplicates — they are both "not the book" and
		// calling them the same thing would say something false about one.
		await waitFor(() => expect(screen.getByRole('button', { name: /1 file/ })).toBeInTheDocument());
		expect(screen.getByRole('button', { name: /1 bonus/ })).toBeInTheDocument();
		expect(screen.queryByRole('button', { name: /duplicate/ })).not.toBeInTheDocument();

		screen.getByRole('button', { name: /1 file/ }).click();
		await waitFor(() => expect(screen.getByText('bonus')).toBeInTheDocument());
		expect(screen.queryByText('content')).not.toBeInTheDocument();
	});

	// A book whose file list cannot be read still plays. An error bar over a
	// panel nobody opened reports a problem about something not being looked
	// at — the same call the cover picker makes.
	it('stays silent when the files cannot be loaded', async () => {
		const calls = serve([], 500);
		const { container } = render(FileList, { props: { bookID: 'b1' } });
		await waitFor(() => expect(calls).not.toHaveLength(0));
		expect(container.querySelector('section')).toBeNull();
	});

	// An edition the scanner has not reached yet is not an error, and a heading
	// reading "0 files" over nothing is worse than no panel.
	it('renders nothing for a book with no files', async () => {
		const calls = serve([]);
		const { container } = render(FileList, { props: { bookID: 'b1' } });
		await waitFor(() => expect(calls).not.toHaveLength(0));
		expect(container.querySelector('section')).toBeNull();
	});
});

// One book in several containers, a common ebook shape. `readable` comes from the SERVER — EPUB and PDF render, MOBI and
// AZW3 are converted and never rendered.
function ebook(ext: string, over: Partial<BookFile> = {}): BookFile {
	const dir = '/media/books/L. M. Montgomery/The Blue Castle';
	return {
		id: `f${ext}`,
		path: `${dir}/The Blue Castle.${ext}`,
		name: `The Blue Castle.${ext}`,
		ordinal: 0,
		role: 'content',
		format: ext.toUpperCase(),
		readable: ext === 'epub' || ext === 'pdf',
		size_bytes: 1 << 20,
		...over
	};
}

describe('one copy you read, the rest you download', () => {
	it('names the reading copy and offers the other formats', async () => {
		serve([
			ebook('epub'),
			ebook('mobi', { role: 'alternate_format', ordinal: 1 }),
			ebook('pdf', { role: 'alternate_format', ordinal: 2 })
		]);
		render(FileList, { props: { bookID: 'b1', format: 'ebook' } });

		await waitFor(() => expect(screen.getByText(/Reading copy:/)).toBeInTheDocument());
		expect(screen.getByText('EPUB')).toBeInTheDocument();

		// The other two, as REAL links to the download route — not paths printed
		// as text, which is what the review card shows and is the wrong
		// information for a book page.
		expect(screen.getByRole('link', { name: /Download MOBI/ })).toHaveAttribute(
			'href',
			'/api/media/fmobi/download'
		);
		expect(screen.getByRole('link', { name: /Download PDF/ })).toBeInTheDocument();
		// And the copy you read is not among them.
		expect(screen.queryByRole('link', { name: /Download EPUB/ })).not.toBeInTheDocument();
	});

	// Some books hold only MOBI or AZW3. That is a real state,
	// not an error, and the page has to say so rather than offer a reading
	// affordance that cannot work.
	it('says when there is no readable copy, and still hands the file over', async () => {
		serve([ebook('mobi')]);
		render(FileList, { props: { bookID: 'b1', format: 'ebook' } });

		await waitFor(() => expect(screen.getByText(/No readable copy/)).toBeInTheDocument());
		expect(screen.queryByText(/Reading copy:/)).not.toBeInTheDocument();
		// The download is the ONLY way this book leaves the app, so it is offered
		// even though nothing marked it an alternate — a book with no primary has
		// no alternates either.
		expect(screen.getByRole('link', { name: /Download MOBI/ })).toHaveAttribute(
			'href',
			'/api/media/fmobi/download'
		);
	});

	// FALSIFICATION. "Everything that is not the read copy is a
	// download" is right for three ebook containers and catastrophic for a
	// 416-file audiobook, which would render 415 download links for the parts of
	// one recording. The `format` gate is the only thing stopping that, so it is
	// tested rather than assumed.
	it('offers no download list for an audiobook', async () => {
		const calls = serve([file(1), file(2), file(3)]);
		render(FileList, { props: { bookID: 'b1', format: 'audiobook' } });

		// Waits for the load, so "nothing rendered" cannot pass because the
		// component had not fetched yet.
		await waitFor(() => expect(calls).not.toHaveLength(0));
		await waitFor(() => expect(screen.getByText(/3 files/)).toBeInTheDocument());
		expect(screen.queryByRole('link', { name: /Download/ })).not.toBeInTheDocument();
		expect(screen.queryByText(/Reading copy:/)).not.toBeInTheDocument();
	});
});
