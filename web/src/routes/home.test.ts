import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { session } from '#lib/session.svelte.ts';
import Page from './+page.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';
import { admin, reader } from '#lib/session.testsupport.ts';
import { book as shelfBook } from '#lib/catalogue.testsupport.ts';
import type { Book } from '#lib/catalogue.svelte.ts';

// NOT named +page.test.ts. SvelteKit's route walker treats every `+`-prefixed
// file in a route directory as a route file and rejects one it does not
// recognise, so a test named that way breaks the BUILD rather than failing a
// test.

// The page reads several endpoints and they mean different things, so the
// stub has to tell them apart — a stub that answers all of them with the same
// payload would render libraries as books and still look green. `books` is
// the shelf, which the page asks only to tell an empty library from a full
// one; `suggested` is what the Suggestions grid draws.
function serve(libraries: unknown[], books: unknown[], suggested: unknown[] = []) {
	return fakeFetch(({ url }) => {
		if (url.includes('/api/libraries')) return json({ items: libraries });
		// Every shelf is its own endpoint, and one missing here falls
		// through to the books payload below and draws it — a book on two
		// shelves, or books taken as series cards.
		if (url.includes('/api/continuing')) return json({ items: [] });
		if (url.includes('/api/new-arrivals')) return json({ items: [] });
		if (url.includes('/api/series-shelf')) return json({ items: [] });
		if (url.includes('/api/up-next')) return json({ items: [] });
		if (url.includes('/api/suggestions')) return json({ items: suggested });
		return json({ items: books });
	});
}

const ADMIN = admin();
const READER = reader();

const AUDIOBOOKS = { id: 'l1', name: 'Audiobooks', format: 'audiobook' };
const EBOOKS = { id: 'l2', name: 'Books', format: 'ebook' };

// WITH a cover, deliberately. A card that has none draws the title on its
// placeholder spine as well as beneath it, so `getByText` below would find two
// of everything — and these tests are about the page, not about the
// placeholder. bookcard.test.ts owns that case.
function book(over: Partial<Book> = {}): Book {
	return shelfBook({ runtime_seconds: 43_500, cover_url: '/api/assets/cover-b1', ...over });
}

afterEach(() => {
	vi.unstubAllGlobals();
	session.user = null;
});

describe('the library page', () => {
	// A shelf of suggestions, in place of an alphabetical grid at the foot of
	// the page.
	it('suggests books to start at the foot of the page', async () => {
		session.user = READER;
		const calls = serve(
			[EBOOKS],
			[book({ id: 'b1', title: 'A Princess of Mars' })],
			[book({ id: 's1', title: 'The Monster Men' })]
		);
		render(Page);
		expect(await screen.findByRole('heading', { name: 'Suggestions' })).toBeInTheDocument();
		expect(screen.getByText('The Monster Men')).toBeInTheDocument();
		// Runtime is rendered for a person, not in seconds.
		expect(screen.getByText(/12h 05m/)).toBeInTheDocument();
		expect(calls.some((c) => c.url.includes(`/api/suggestions?library_id=${EBOOKS.id}`))).toBe(
			true
		);
		// The shelf is asked only whether it holds anything: none of its books
		// are drawn, and it is not filed or counted here any more.
		expect(screen.queryByText('A Princess of Mars')).not.toBeInTheDocument();
		expect(screen.queryByRole('button', { name: 'By series' })).not.toBeInTheDocument();
	});

	// The three empty states are the point of this screen when it is empty:
	// each has a different next step, and only one of them is a problem.
	it('offers an admin with no libraries the setup path', async () => {
		session.user = ADMIN;
		serve([], []);

		render(Page);
		await waitFor(() => expect(screen.getByText(/Set up the server/i)).toBeInTheDocument());
	});

	it('tells an admin WITH a library that nothing has been scanned', async () => {
		session.user = ADMIN;
		serve([AUDIOBOOKS], []);

		render(Page);
		await waitFor(() => expect(screen.getByText(/Nothing scanned yet/i)).toBeInTheDocument());
		// Not the set-up prompt: the library exists, so offering to create one
		// sends the operator to the wrong screen.
		expect(screen.queryByText(/Set up the server/i)).not.toBeInTheDocument();
	});

	it('tells a reader with no access to ask for it, rather than offering setup', async () => {
		session.user = READER;
		serve([], []);

		render(Page);
		await waitFor(() => expect(screen.getByText(/shared with you/i)).toBeInTheDocument());
		expect(screen.queryByText(/Set up the server/i)).not.toBeInTheDocument();
	});

	// A reader who has begun every world has nothing suggested — and that is
	// not an empty library, so it must not say one.
	it('says nothing is missing when the library holds books but nothing is suggested', async () => {
		session.user = ADMIN;
		const calls = serve([AUDIOBOOKS], [book()], []);
		render(Page);
		await waitFor(() => expect(calls.some((c) => c.url.includes('/api/books'))).toBe(true));
		await waitFor(() =>
			expect(screen.queryByLabelText('Loading the library')).not.toBeInTheDocument()
		);
		expect(screen.queryByText(/Nothing scanned yet/i)).not.toBeInTheDocument();
		expect(screen.queryByRole('heading', { name: 'Suggestions' })).not.toBeInTheDocument();
	});

	it('offers the library filter only when there is more than one', async () => {
		session.user = ADMIN;
		serve([AUDIOBOOKS], [book()], [book()]);
		render(Page);
		await waitFor(() => expect(screen.getByText('The Monster Men')).toBeInTheDocument());
		expect(screen.queryByRole('button', { name: 'Audiobooks' })).not.toBeInTheDocument();
	});

	it('filters by library, and asks the server rather than filtering locally', async () => {
		session.user = ADMIN;
		localStorage.clear();
		const calls = serve([AUDIOBOOKS, EBOOKS], [book()]);

		render(Page);
		await waitFor(() => expect(screen.getByRole('button', { name: 'Books' })).toBeInTheDocument());
		await fireEvent.click(screen.getByRole('button', { name: 'Books' }));

		await waitFor(() =>
			expect(calls.some((c) => c.url.includes('/api/suggestions?library_id=l2'))).toBe(true)
		);
	});

	it('reports an unreachable server instead of spinning forever', async () => {
		session.user = ADMIN;
		fakeFetch(() => Promise.reject(new TypeError('Failed to fetch')));

		render(Page);
		await waitFor(() =>
			expect(screen.getAllByRole('alert')[0]).toHaveTextContent(/reach the server/i)
		);
	});

	it('shows what arrived in the open library, newest first', async () => {
		session.user = READER;
		const calls = fakeFetch(({ url }) => {
			if (url.includes('/api/libraries')) return json({ items: [EBOOKS] });
			if (url.includes('/api/continuing')) return json({ items: [] });
			if (url.includes('/api/new-arrivals'))
				return json({ items: [book({ id: 'n1', title: 'The Lost World' })] });
			if (url.includes('/api/series-shelf')) return json({ items: [] });
			if (url.includes('/api/up-next')) return json({ items: [] });
			if (url.includes('/api/suggestions')) return json({ items: [] });
			return json({ items: [book()] });
		});
		render(Page);
		expect(await screen.findByRole('heading', { name: 'New arrivals' })).toBeInTheDocument();
		expect(screen.getByText('The Lost World')).toBeInTheDocument();
		expect(calls.some((c) => c.url.includes(`/api/new-arrivals?library_id=${EBOOKS.id}`))).toBe(
			true
		);
	});

	it('asks Continuing for the library on screen, and again when it changes', async () => {
		session.user = ADMIN;
		// From no remembered choice, so the first library is the one on screen.
		// The page remembers a clicked library, and this test first ran red on
		// exactly that memory, asking for l2 where it expected l1.
		localStorage.clear();
		const calls = serve([AUDIOBOOKS, EBOOKS], [book()]);
		render(Page);
		await waitFor(() =>
			expect(calls.some((c) => c.url.includes('/api/continuing?library_id=l1'))).toBe(true)
		);
		// Never the unfiltered list first: that is every library's books on
		// screen for a moment before the strip snaps to one.
		expect(calls.some((c) => c.url.endsWith('/api/continuing'))).toBe(false);

		await fireEvent.click(await screen.findByRole('button', { name: 'Books' }));
		await waitFor(() =>
			expect(calls.some((c) => c.url.includes('/api/continuing?library_id=l2'))).toBe(true)
		);
	});
});
