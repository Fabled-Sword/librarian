// One async list, with the three states every screen in this app needs to tell
// apart: still loading, failed, and loaded-but-empty.
//
// Written once because the alternative is the same twenty lines in every
// settings section, and the copy that gets pasted is the one that eventually
// forgets to clear `loading` in a `finally` — leaving a spinner that never
// stops when the request fails.

import { messageFor } from './api';

export class Resource<T> {
	items = $state<T[]>([]);
	loading = $state(true);
	/** A message written for a person, or '' when nothing is wrong. */
	error = $state('');

	#load: () => Promise<{ items: T[] }>;
	#failure: string;

	constructor(load: () => Promise<{ items: T[] }>, failure: string) {
		this.#load = load;
		this.#failure = failure;
	}

	/** True only once the fetch has come back and returned nothing. */
	get isEmpty(): boolean {
		return !this.loading && !this.error && this.items.length === 0;
	}

	/**
	 * Read the list again. QUIET is a refresh under a list already on screen —
	 * after a create or a delete — which must not blank it to ghosts and back.
	 */
	async reload(quiet = false): Promise<void> {
		if (!quiet) this.loading = true;
		this.error = '';
		try {
			const page = await this.#load();
			this.items = page.items ?? [];
		} catch (err) {
			this.error = messageFor(err, this.#failure);
		} finally {
			// Cleared in a finally, never after the work.
			// A failed load must leave a page that says what went wrong rather
			// than one that spins forever.
			this.loading = false;
		}
	}
}
