// Settings → Log: each book earlier versions of Librarian moved into their
// own layout, newest first: from where to where, and what set it off. Loads
// as it scrolls.
//
// `.svelte.ts`, not `.ts`: in a plain `.ts` the `$state` below compiles and
// never becomes reactive.

import { Paged } from '#lib/paged.svelte.ts';
import { bookHref } from '#lib/links.ts';

export type LogKind = 'filing';

/** The book a row is about: a copy on the shelf, or the title it moved under. */
export type LogBook = { work_id?: string; edition_id?: string; title: string };

export type LogEntry = {
	kind: LogKind;
	at: string;
	/** Unique within its kind: the row's id. */
	key: string;
	name: string;
	book: LogBook | null;
	/** The folder the book moved out of, and the one it moved into. */
	from?: string;
	to?: string;
	/** What set it off: 'arrival', 'corrected', 'shelf' or 'book'. */
	occasion?: string;
	author?: string;
	renamed?: number;
	gathered?: number;
};

export type LogCounts = Record<LogKind, number>;

type LogResponse = {
	items: LogEntry[];
	next_cursor?: string;
	counts?: LogCounts;
};

/** What set a filing off, as the row says it. */
export const OCCASION: Record<string, string> = {
	arrival: 'Filed as it arrived',
	corrected: 'Filed again after its record was corrected',
	shelf: 'Filed when you filed the whole shelf',
	book: 'Filed by you, on its own'
};

/** Where a row's book is: its copy on the shelf. Null when it has none. */
export function logBookHref(book: LogBook | null): string | null {
	if (!book) return null;
	if (book.edition_id) return bookHref(book.edition_id);
	return null;
}

export class Log extends Paged<LogEntry, LogResponse> {
	counts = $state<LogCounts | null>(null);

	protected failure = {
		first: 'Could not load the log.',
		more: 'Could not load more of the log.'
	};

	get rows(): LogEntry[] {
		return this.items;
	}

	protected url(cursor: string): string {
		return cursor ? `/api/log?cursor=${encodeURIComponent(cursor)}` : '/api/log';
	}

	/** What the first page carries beside the rows: the count. */
	protected took(page: LogResponse, first: boolean) {
		if (first && page.counts) this.counts = page.counts;
	}
}
