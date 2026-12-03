// A cursor-paged list: its first page, the pages after it, and the states a
// page needs to tell apart. Several lists wrote this out — the authors, the
// series shelf, the Log, resolved alerts, the Hardcover ledger and the
// unmatched books in Settings — and each carried the same two guards, which are
// the part worth having once:
//
// - A GENERATION per first page. A response to a superseded request (a filter
//   changed while it was out) is dropped rather than rendered: not wrong, just
//   answering a question nobody is asking any more. Only the newest request
//   may clear `loading`, or a late response says "done" while the current one
//   is still running.
// - TWO ERRORS. `error` replaces the list; `moreError` is a next page that
//   failed, and must not take the rows already on screen with it.
//
// The list itself is `items`; a store names it for its readers with a getter
// (`get rows()`). What a page carries beside its items — a total, the counts,
// a cycle — goes through took() and lost(). Scrolling for more is AutoLoad's.

import { api, messageFor, type Page } from './api';

/** What AutoLoad reads from a list that continues itself: a Paged has it all. */
export interface Continues {
	readonly hasMore: boolean;
	readonly loadingMore: boolean;
	readonly moreError: string;
	loadMore(): unknown;
}

/**
 * Where a page says its list goes on, or '' at the end. A keyset list sends
 * next_cursor, a numbered list next_page; a list sends one or neither.
 */
export function continuation(page: Page<unknown>): string {
	if (page.next_page) return String(page.next_page);
	return page.next_cursor ?? '';
}

export abstract class Paged<T, R extends Page<T> = Page<T>> {
	items = $state<T[]>([]);
	loading = $state(true);
	/** A message written for a person, or '' when nothing is wrong. */
	error = $state('');
	loadingMore = $state(false);
	/** Why the NEXT page failed, or ''; the rows already shown stay. */
	moreError = $state('');

	// $state and not a plain field: `hasMore` reads it and a page renders
	// hasMore, and a getter over an untracked field is never re-evaluated —
	// which is how a "Show more" once stayed on screen forever.
	#next = $state('');
	#generation = 0;

	/**
	 * The address of one page; '' asks for the first. Otherwise `cursor` is
	 * where the last page said to go on: a keyset list's cursor, or a numbered
	 * list's page number.
	 */
	protected abstract url(cursor: string): string;

	/** What to say when the first page, or a later one, could not be read. */
	protected abstract readonly failure: { first: string; more: string };

	/** What a page carries beside its items; `first` for a reload's page. */
	protected took(_page: R, _first: boolean): void {}

	/** A first page that failed: undo what took() set. */
	protected lost(): void {}

	/** A first page has been asked for, as generation `gen`. */
	protected started(_gen: number): void {}

	/** True while `gen` is the newest first page asked for. */
	protected isCurrent(gen: number): boolean {
		return gen === this.#generation;
	}

	get hasMore(): boolean {
		return this.#next !== '';
	}

	/** True only when the server genuinely returned nothing. */
	get isEmpty(): boolean {
		return !this.loading && this.error === '' && this.items.length === 0;
	}

	/**
	 * Read from the first page. Safe to call on every filter change. QUIET is
	 * a refresh under a list already on screen, which must not blank the page
	 * to ghosts and back.
	 */
	async load(quiet = false) {
		const gen = ++this.#generation;
		if (!quiet) this.loading = true;
		this.error = '';
		this.moreError = '';
		this.started(gen);
		try {
			const page = await api.get<R>(this.url(''));
			if (gen !== this.#generation) return;
			this.items = page.items ?? [];
			this.#next = continuation(page);
			this.took(page, true);
		} catch (err) {
			if (gen !== this.#generation) return;
			this.error = messageFor(err, this.failure.first);
			this.items = [];
			this.#next = '';
			this.lost();
		} finally {
			if (gen === this.#generation) this.loading = false;
		}
	}

	/** The next page, after the rows already shown. AutoLoad calls this. */
	async loadMore() {
		if (!this.hasMore || this.loadingMore) return;
		const gen = this.#generation;
		this.loadingMore = true;
		this.moreError = '';
		try {
			const page = await api.get<R>(this.url(this.#next));
			if (gen !== this.#generation) return;
			this.items = [...this.items, ...(page.items ?? [])];
			this.#next = continuation(page);
			this.took(page, false);
		} catch (err) {
			if (gen === this.#generation) this.moreError = messageFor(err, this.failure.more);
		} finally {
			this.loadingMore = false;
		}
	}
}
