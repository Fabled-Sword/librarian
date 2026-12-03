// Per-field problems for a page of cards, each saved on its own: a
// `fieldErrors` map keyed by card, errFor() to read it and a spread to write
// it, written once.

import { fieldsOf } from './api';

export class FieldErrors {
	#by = $state<Record<string, Record<string, string>>>({});

	/** What is wrong with one field of one card, or ''. */
	of(key: string, field: string): string {
		return this.#by[key]?.[field] ?? '';
	}

	/** True while any field of the card has something to fix. */
	any(key: string): boolean {
		return Object.keys(this.#by[key] ?? {}).length > 0;
	}

	/** A save is starting: the card's old problems go. */
	clear(key: string) {
		this.#by = { ...this.#by, [key]: {} };
	}

	/**
	 * Keep a failed save's per-field problems against its card. False when the
	 * failure named no field, and the caller says what went wrong instead.
	 */
	took(key: string, err: unknown): boolean {
		const fields = fieldsOf(err);
		if (!fields) return false;
		this.#by = { ...this.#by, [key]: fields };
		return true;
	}
}
