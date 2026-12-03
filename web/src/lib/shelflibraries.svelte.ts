// The libraries a Library tab chooses between, and which one it stands in:
// the one its address names, else the one open last, else the first. Each
// library is one medium, so choosing one is choosing audiobooks or ebooks.
//
// `.svelte.ts`, not `.ts`: in a plain `.ts` the `$state` below compiles and
// never becomes reactive.

import { api, messageFor, type Page } from '#lib/api.ts';
import { recallLibrary, rememberLibrary } from '#lib/catalogue.svelte.ts';
import type { Library } from '#lib/settings/types.ts';

export class ShelfLibraries {
	list = $state<Library[]>([]);
	loaded = $state(false);
	error = $state('');

	async load() {
		try {
			this.list = (await api.get<Page<Library>>('/api/libraries')).items;
		} catch (err) {
			this.error = messageFor(err, 'Could not load your libraries.');
		} finally {
			this.loaded = true;
		}
	}

	/** The library a view stands in, given the one its address asks for. */
	pick(asked: string): string {
		return (
			this.list.find((l) => l.id === asked)?.id ??
			this.list.find((l) => l.id === recallLibrary())?.id ??
			this.list[0]?.id ??
			''
		);
	}

	/** Remember a library chosen, so the next tab opened stands in it too. */
	choose(id: string) {
		if (id) rememberLibrary(id);
	}
}
