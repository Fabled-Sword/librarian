/**
 * The beat a list item deals in on: its place counted from the top of
 * its own page, capped, so a page fetched while scrolling deals from its own
 * first card and the last card of a page is never left waiting on the first.
 * Pair with the .fs-deal class and `style="--beat: {beat(i)}"`.
 */
export const DEAL_PAGE = 50;
export const DEAL_CAP = 12;

export function beat(index: number, pageSize = DEAL_PAGE): number {
	return Math.min(index % pageSize, DEAL_CAP);
}

/**
 * The cover a card draws for a book by its work: the shelf's own picture
 * first, then the one its Hardcover record names. The medium prefers the
 * matching edition, so an audiobook shows the square art when there is one.
 */
export function workCover(workID: string, medium?: string): string {
	if (!workID) return '';
	const q = medium ? `?medium=${encodeURIComponent(medium)}` : '';
	return `/api/works/${workID}/cover${q}`;
}

/** The cover a card draws for one shelf book: its own, else its work's. */
export function bookCover(editionID: string): string {
	return editionID ? `/api/books/${editionID}/cover` : '';
}

/**
 * The cover for something a record names by kind — a review alert, a flag.
 * Only a book has one; a person or a series answers '' and the card draws
 * no cover rather than a guessed one.
 */
export function entityCover(kind: string, id: string): string {
	switch (kind) {
		case 'edition':
			return bookCover(id);
		case 'work':
			return workCover(id);
		default:
			return '';
	}
}
