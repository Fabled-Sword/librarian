// Up next: the place after the furthest one the reader has reached in each
// series they are reading through, in the medium of the library on screen. A
// next book that is not here, or a gap the series lists, is marked as such.

import { api, type Page } from './api';
import type { CatalogueBook } from './authors.svelte';
import type { Book } from './catalogue.svelte';

export type UpNextItem = {
	series: { id: string; name: string };
	position?: string;
	/** The WORK id: the next book need not be on the shelf. Empty for a gap. */
	work_id: string;
	title: string;
	last_read_at: string;
	/** The copy on the shelf in this library; absent when it is not here. */
	book?: Book;
	/** The cover of a place with no copy: the book's, or the gap's; absent when there is none. */
	cover_url?: string;
};

/**
 * A next book that is not here, as the book card draws one: the same card the
 * author page uses.
 */
export function asCatalogueBook(it: UpNextItem): CatalogueBook {
	return {
		id: it.work_id,
		title: it.title,
		// No position: the shelf names the series and place above the card,
		// and the card would say it a second time before the title.
		series: it.series.name,
		series_id: it.series.id,
		state: 'not_here',
		has_audio: false,
		has_ebook: false,
		formats: [],
		has_cover: !!it.cover_url,
		cover: it.cover_url
	};
}

export class UpNext {
	items = $state<UpNextItem[]>([]);

	async load(libraryID: string) {
		try {
			const res = await api.get<Page<UpNextItem>>(
				`/api/up-next?library_id=${encodeURIComponent(libraryID)}`
			);
			this.items = res.items;
		} catch {
			// A strip that could not load draws nothing, as every shelf above
			// the library does.
			this.items = [];
		}
	}
}
