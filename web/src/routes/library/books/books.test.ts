import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

// Library → Books: the view is the address, the address is what is asked
// for, and pressing a chip writes the address. NOT named +page.test.ts: a
// `+` file in a route directory is a route file to SvelteKit.

vi.mock('$app/state', () => import('#lib/nav.testsupport.ts'));
vi.mock('$app/navigation', () => import('#lib/nav.testsupport.ts'));

import Page from './+page.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';
import { session } from '#lib/session.svelte.ts';
import { reader } from '#lib/session.testsupport.ts';
import { book as shelfBook } from '#lib/catalogue.testsupport.ts';
import type { Book } from '#lib/catalogue.svelte.ts';
import { shelfQueryFrom, shelfQueryString } from '#lib/shelfbooks.svelte.ts';
import { nav } from '#lib/nav.testsupport.ts';

nav.at('http://librarian.test/library/books');

const LIBRARIES = [
	{ id: 'l1', name: 'Audiobooks', format: 'audiobook' },
	{ id: 'l2', name: 'Books', format: 'ebook' }
];

function book(over: Partial<Book> = {}): Book {
	return shelfBook({ cover_url: '/api/assets/c1', ...over });
}

function serve(books: unknown[]) {
	return fakeFetch((call) =>
		call.url.startsWith('/api/libraries')
			? json({ items: LIBRARIES })
			: json({ items: books, total: books.length })
	);
}

afterEach(() => {
	vi.unstubAllGlobals();
	nav.at('http://librarian.test/library/books');
	session.user = null;
	localStorage.clear();
});

describe('the Books tab', () => {
	it('asks for the first library by title, and draws a card per book linked to its page', async () => {
		session.user = reader();
		const calls = serve([book(), book({ id: 'b2', title: 'The Outlaw of Torn' })]);
		render(Page);

		await screen.findByText('The Outlaw of Torn');
		expect(calls.map((c) => c.url)).toContain('/api/books?library_id=l1');
		expect(screen.getByText('2 books')).toBeTruthy();
		const links = screen.getAllByRole('link').map((a) => a.getAttribute('href'));
		expect(links).toContain('/books/b1');
		expect(links).toContain('/books/b2');
	});

	it('asks for the view the address names', async () => {
		session.user = reader();
		nav.url = new URL('http://librarian.test/library/books?library=l2&state=finished&sort=length');
		const calls = serve([book({ library_id: 'l2' })]);
		render(Page);

		await screen.findByText('The Monster Men');
		expect(calls.map((c) => c.url)).toContain(
			'/api/books?library_id=l2&state=finished&sort=length'
		);
		expect(screen.getByRole('button', { name: 'Finished' })).toHaveAttribute(
			'aria-pressed',
			'true'
		);
		expect(screen.getByRole('combobox')).toHaveValue('length');
	});

	it('writes a chip pressed into the address, replacing rather than adding a step to Back', async () => {
		session.user = reader();
		serve([book()]);
		render(Page);
		await screen.findByText('The Monster Men');

		await fireEvent.click(screen.getByRole('button', { name: 'In progress' }));
		expect(nav.goto).toHaveBeenCalledWith('/library/books?library=l1&state=in_progress', {
			replace: true,
			reset: false
		});
	});

	it('says a state holds nothing, rather than that the library is empty', async () => {
		session.user = reader();
		nav.url = new URL('http://librarian.test/library/books?state=gave_up');
		serve([]);
		render(Page);

		await waitFor(() => expect(screen.getByText('None here')).toBeTruthy());
		expect(screen.queryByText('No books yet')).not.toBeInTheDocument();
	});
});

describe('a Books view in the address', () => {
	it('reads what it knows and takes the default for what it does not', () => {
		const q = shelfQueryFrom(new URLSearchParams('library=l1&state=set_aside&sort=author'));
		expect(q).toEqual({ library: 'l1', state: '', sort: 'author' });
	});

	it('writes only what differs from the default', () => {
		expect(shelfQueryString({ library: '', state: '', sort: '' })).toBe('');
		expect(shelfQueryString({ library: 'l1', state: 'unread', sort: '' })).toBe(
			'?library=l1&state=unread'
		);
	});
});
