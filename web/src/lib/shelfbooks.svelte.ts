// The Library's Books tab: every book on the shelf in one library, narrowed
// by where the reader stands with it and ordered one of five ways. The view
// lives in the address (?library, ?state, ?sort), so it can be linked to and
// Back from a book returns to it. Loads as it scrolls.
//
// `.svelte.ts`, not `.ts`: in a plain `.ts` the `$state` below compiles and
// never becomes reactive.

import type { Page } from '#lib/api.ts';
import type { Book } from '#lib/catalogue.svelte.ts';
import { Paged } from '#lib/paged.svelte.ts';

export const READING_STATES = [
	{ id: '', label: 'All' },
	{ id: 'unread', label: 'Unread' },
	{ id: 'in_progress', label: 'In progress' },
	{ id: 'finished', label: 'Finished' },
	{ id: 'gave_up', label: 'Gave up' }
] as const;

export const SHELF_SORTS = [
	{ id: '', label: 'Title' },
	{ id: 'author', label: 'Author' },
	{ id: 'added', label: 'Recently added' },
	{ id: 'released', label: 'Release date' },
	{ id: 'length', label: 'Length' }
] as const;

export type ShelfState = (typeof READING_STATES)[number]['id'];
export type ShelfSort = (typeof SHELF_SORTS)[number]['id'];

export type ShelfQuery = { library: string; state: ShelfState; sort: ShelfSort };

/** The choice named `v`, or the first choice when `v` names none. */
export const oneOf = <T extends string>(v: string | null, ids: readonly { id: T }[]): T =>
	ids.find((x) => x.id === v)?.id ?? ids[0].id;

/** The view an address asks for. A value it does not know is the default. */
export function shelfQueryFrom(params: { get(name: string): string | null }): ShelfQuery {
	return {
		library: params.get('library') ?? '',
		state: oneOf(params.get('state'), READING_STATES),
		sort: oneOf(params.get('sort'), SHELF_SORTS)
	};
}

/** The address of a view: only what differs from the default is written. */
export function shelfQueryString(q: ShelfQuery): string {
	const p = new URLSearchParams();
	if (q.library) p.set('library', q.library);
	if (q.state) p.set('state', q.state);
	if (q.sort) p.set('sort', q.sort);
	const s = p.toString();
	return s ? `?${s}` : '';
}

export class ShelfBooks extends Paged<Book> {
	/** How many books the view holds; null until the first page says. */
	total = $state<number | null>(null);
	query: ShelfQuery = { library: '', state: '', sort: '' };

	protected failure = {
		first: 'Could not load the books.',
		more: 'Could not load more books.'
	};

	protected url(page: string): string {
		const p = new URLSearchParams();
		if (this.query.library) p.set('library_id', this.query.library);
		if (this.query.state) p.set('state', this.query.state);
		if (this.query.sort) p.set('sort', this.query.sort);
		if (page) p.set('page', page);
		const s = p.toString();
		return s ? `/api/books?${s}` : '/api/books';
	}

	protected took(page: Page<Book>, first: boolean) {
		if (first) this.total = page.total ?? null;
	}

	protected lost() {
		this.total = null;
	}
}
