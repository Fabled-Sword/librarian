// WHERE A READER IS, saved — one way, for the player and the ebook reader
// alike, since both write the same row (reading_positions) through the same
// route.

/** A saved place: seconds for audio, a CFI or a page for a book read. */
export type Position = {
	kind: 'seconds' | 'cfi' | 'page' | string;
	value: string;
	seconds: number;
	progress_pct: number;
	updated_at?: string;
};

/** What a save names. Seconds for the player; kind and value for the reader. */
export type PositionSave = {
	seconds?: number;
	kind?: 'cfi' | 'page';
	value?: string;
	progress_pct: number;
	/** Where that is, in words — "Chapter 3", "page 12 of 300" — for the Continuing shelf. */
	label?: string;
	/** A pause, the end, or the book closed — sent to Hardcover at once. */
	stopped?: boolean;
};

/**
 * Saves a place. `keepalive` is what makes the save made as the page goes
 * away land — an ordinary fetch is cancelled when the document unloads, and
 * that is the save that matters most. `at` is when the place was OBSERVED, so
 * last-writer-wins compares reading times rather than arrival times.
 *
 * Rejects when the place was not kept: the request never completed, or the
 * server answered that it could not take it now (it was restarting, the
 * session had lapsed, it was busy). The caller retries on its next save, since
 * a lost write costs a few seconds of re-reading, not the book. A place the
 * server refuses as malformed resolves: sending it again would be refused
 * again.
 */
export async function putPosition(bookID: string, save: PositionSave): Promise<Response> {
	const res = await fetch(`/api/books/${bookID}/position`, {
		method: 'PUT',
		headers: { 'Content-Type': 'application/json' },
		credentials: 'same-origin',
		keepalive: true,
		// A save that can fail to answer carries a deadline.
		signal: AbortSignal.timeout(15_000),
		body: JSON.stringify({
			...save,
			stopped: save.stopped || undefined,
			at: new Date().toISOString()
		})
	});
	if (!res.ok && (res.status >= 500 || RETRY_LATER.has(res.status))) {
		throw new Error(`The place was not saved (${res.status}).`);
	}
	return res;
}

/** Answers that say "not now" rather than "not this": signed out, timed out, too busy. */
const RETRY_LATER = new Set([401, 408, 429]);
