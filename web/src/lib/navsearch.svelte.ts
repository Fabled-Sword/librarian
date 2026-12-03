// The navbar's search: the books on this reader's shelf (by their editions,
// so a collection's own title and a narrator find it too), the authors of
// those books, their narrators, and their series. Every one a local query, so the dropdown can
// follow the typing; Enter opens the chosen row, or the first.

import { api, type Page } from '#lib/api.ts';
import type { CatalogueAuthor } from '#lib/authors.svelte.ts';
import { authorHref, bookHref, narratorHref, seriesHref } from '#lib/links.ts';
import { count, mediumLabel } from './format';

/** One row of the dropdown: what it says, and where it goes. */
export type NavOption = {
	id: string;
	group: NavGroup;
	label: string;
	detail: string;
	href: string;
};

export type NavGroup = 'shelf' | 'authors' | 'narrators' | 'series';

export const GROUP_LABELS: Record<NavGroup, string> = {
	shelf: 'On your shelf',
	authors: 'Authors',
	narrators: 'Narrators',
	series: 'Series'
};

/** An edition on this reader's shelf (GET /api/search). */
export type ShelfHit = {
	edition_id: string;
	work_id: string;
	format: string;
	title: string;
	authors: string[];
	narrators: string[];
};

/** A series on this reader's shelf (GET /api/series?q=). */
export type SeriesHit = {
	id: string;
	name: string;
	books: number;
	/** The author most of its books are by: where the series is shown. */
	person_id?: string;
	author_name?: string;
};

/**
 * How long typing must pause before the search is asked. Long enough that a
 * word typed at speed is one request, short enough to feel like it follows.
 */
export const DEBOUNCE_MS = 250;

/** Whether text is worth asking about: two letters, as the server decides. */
export function askable(q: string): boolean {
	return q.replace(/[^\p{L}\p{N}]/gu, '').length >= 2;
}

const PER_GROUP = 5;

/**
 * A shelf edition's row. The narrator is named only when the words found them,
 * so a row reached by "reed" says why it is there.
 */
function shelfRow(hit: ShelfHit, q: string): NavOption {
	const words = q.toLowerCase().split(/\s+/).filter(Boolean);
	const readBy = hit.narrators.filter((n) => words.some((w) => n.toLowerCase().includes(w)));
	const detail = [
		mediumLabel(hit.format),
		hit.authors.join(', '),
		readBy.length ? `read by ${readBy.join(', ')}` : ''
	]
		.filter(Boolean)
		.join(' · ');
	return {
		id: `e-${hit.edition_id}`,
		group: 'shelf',
		label: hit.title,
		detail,
		href: bookHref(hit.edition_id)
	};
}

/** The dropdown's rows, in the order the keyboard walks them. */
export function navOptions(
	q: string,
	found: {
		shelf: ShelfHit[];
		authors: CatalogueAuthor[];
		series: SeriesHit[];
		narrators?: CatalogueAuthor[];
	}
): NavOption[] {
	const out: NavOption[] = found.shelf.slice(0, PER_GROUP).map((h) => shelfRow(h, q));
	for (const a of found.authors.slice(0, PER_GROUP)) {
		out.push({
			id: `a-${a.id}`,
			group: 'authors',
			label: a.name,
			detail: '',
			href: authorHref(a.id)
		});
	}
	for (const n of (found.narrators ?? []).slice(0, PER_GROUP)) {
		out.push({
			id: `n-${n.id}`,
			group: 'narrators',
			label: n.name,
			detail: '',
			href: narratorHref(n.id)
		});
	}
	for (const s of found.series.slice(0, PER_GROUP)) {
		out.push({
			id: `s-${s.id}`,
			group: 'series',
			label: s.name,
			detail: [s.author_name, count(s.books, 'book')].filter(Boolean).join(' · '),
			href: seriesHref(s.id)
		});
	}
	return out;
}

/** What the lookups found, each filling in its own part. */
type Found = Parameters<typeof navOptions>[1];

const NOTHING: Found = { shelf: [], authors: [], series: [], narrators: [] };

/**
 * The local lookup behind the dropdown, one ask per pause in the typing.
 *
 * EACH LOOKUP FILLS ITS OWN SECTION AS IT LANDS: waiting for all three would
 * hold every section to the slowest.
 *
 * AN ASK TYPED PAST IS CANCELLED, not merely ignored: its requests are
 * aborted, so the server stops working on an answer nobody will read.
 */
export class NavLookup {
	options = $state<NavOption[]>([]);
	/** Some of the lookups for the latest words have yet to answer. */
	loading = $state(false);
	/** The rows shown answer earlier words: none of the new lookups has landed. */
	stale = $state(false);
	error = $state('');

	#seq = 0;
	#timer: ReturnType<typeof setTimeout> | undefined;
	#asking: AbortController | undefined;

	type(q: string) {
		clearTimeout(this.#timer);
		if (!askable(q)) {
			this.clear();
			return;
		}
		// Typing past an ask ends it now, not when the pause comes: its late
		// answers would otherwise land as if they were this one's.
		this.#cancel();
		this.loading = true;
		this.stale = this.options.length > 0;
		this.#timer = setTimeout(() => this.#ask(q), DEBOUNCE_MS);
	}

	/** Forgets the ask in flight: its answers are dropped and its requests ended. */
	#cancel() {
		this.#seq++;
		this.#asking?.abort();
		this.#asking = undefined;
	}

	#ask(q: string) {
		this.#cancel();
		const seq = this.#seq;
		const asking = new AbortController();
		this.#asking = asking;
		const enc = encodeURIComponent(q.trim());

		// The first to land replaces the earlier words' rows outright; the
		// rest fill in beside it.
		let found: Found = NOTHING;
		let waiting = 0;
		let failed = 0;
		const land = (part: Partial<Found> | null) => {
			// An answer to a question the reader has typed past is dropped.
			if (seq !== this.#seq) return;
			if (part) found = { ...found, ...part };
			else failed++;
			this.options = navOptions(q, found);
			this.stale = false;
			if (--waiting > 0) return;
			this.loading = false;
			this.#asking = undefined;
			this.error = failed ? 'Could not search all of your library just now.' : '';
		};
		const ask = <T>(path: string, part: (answer: T) => Partial<Found>) => {
			waiting++;
			void api.get<T>(path, asking.signal).then(
				(answer) => land(part(answer)),
				() => land(null)
			);
		};

		ask<{ items: ShelfHit[] }>(`/api/search?q=${enc}`, (a) => ({ shelf: a.items }));
		ask<Page<CatalogueAuthor>>(`/api/authors?q=${enc}`, (a) => ({ authors: a.items }));
		ask<Page<CatalogueAuthor>>(`/api/narrators?q=${enc}`, (a) => ({ narrators: a.items }));
		ask<Page<SeriesHit>>(`/api/series?q=${enc}`, (a) => ({ series: a.items }));
	}

	clear() {
		clearTimeout(this.#timer);
		this.#cancel();
		this.options = [];
		this.loading = false;
		this.stale = false;
		this.error = '';
	}
}
