// The web tests' shelf book. Five tests built it by hand, each the same
// copy; a field the Book type gains is now one edit here. A page test that
// needs a cover passes one: a card without one draws its title twice.

import type { Book } from './catalogue.svelte';

/** An audiobook in library l1, with any field overridden. */
export function book(over: Partial<Book> = {}): Book {
	return { id: 'b1', library_id: 'l1', title: 'The Monster Men', format: 'audiobook', ...over };
}
