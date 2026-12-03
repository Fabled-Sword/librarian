// Narrators as the shelf knows them: the people whose voice is on an
// audiobook this reader can open, and the books they read. A narrator is
// drawn with an author's card and an author's book cards, because the server
// answers in the same shapes.
//
// `.svelte.ts`, not `.ts`: in a plain `.ts` the `$state` below compiles and
// never becomes reactive.

import { ApiError, api, messageFor, type Page } from './api';
import type { CatalogueAuthor, CatalogueBook } from './authors.svelte';
import { Paged } from './paged.svelte';

/** One narrator for the head of their page. */
export type NarratorDetail = CatalogueAuthor & {
	/** How many books this reader can open a recording of in their voice. */
	books: number;
};

/** The Narrators grid: every narrator of the shelf, alphabetically, paged. */
export class NarratorList extends Paged<CatalogueAuthor> {
	total = $state<number | null>(null);

	protected failure = {
		first: 'Could not load the narrators.',
		more: 'Could not load more narrators.'
	};

	protected url(page: string): string {
		return page ? `/api/narrators?page=${encodeURIComponent(page)}` : '/api/narrators';
	}

	protected took(page: Page<CatalogueAuthor>, first: boolean) {
		if (first) this.total = page.total ?? null;
	}

	protected lost() {
		this.total = null;
	}
}

/** One narrator's page: who they are, and the books they read. */
export class NarratorView {
	narrator = $state<NarratorDetail | null>(null);
	books = $state<CatalogueBook[]>([]);
	loading = $state(true);
	error = $state('');
	/** True when the id names nobody, so the page says so rather than "no books". */
	missing = $state(false);

	async load(id: string) {
		this.loading = true;
		this.error = '';
		this.missing = false;
		const at = encodeURIComponent(id);
		try {
			const [narrator, books] = await Promise.all([
				api.get<NarratorDetail>(`/api/narrators/${at}`),
				api.get<Page<CatalogueBook>>(`/api/narrators/${at}/books`)
			]);
			this.narrator = narrator;
			this.books = books.items;
		} catch (err) {
			if (err instanceof ApiError && err.status === 404) this.missing = true;
			else this.error = messageFor(err, 'Could not load this narrator.');
			this.narrator = null;
			this.books = [];
		} finally {
			this.loading = false;
		}
	}
}
