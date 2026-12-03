// Grouping books into their series, for any screen that shows more than one
// book at a time.
//
// WHY A SHARED FUNCTION AND NOT A HEADING. The author view first did this by
// emitting a series name whenever the value CHANGED, which can open a group
// and has no way to close one: every standalone after a series block rendered
// as though it belonged to that series. A real H. G. Wells page showed
// `THE WAR OF THE WORLDS` containing The Star, The Chef, Access, Meeting Sarah and The
// Real Deal, none of which are Martian books. That is a false claim
// about the data, not a layout complaint, and no amount of styling fixes a
// heading that cannot end.
//
// Grouping into blocks makes that bug unrepresentable — so there is one
// implementation, not one per screen. A second copy is how one screen gets a
// fix and the other keeps the bug.

/** One series' worth of books, or the block of books in no series. */
export type BookBlock<T> = {
	/** The series' id, or '' for the block of books in no series. */
	seriesId: string;
	/** The series' name, or '' for the standalones. */
	series: string;
	books: T[];
};

/** Where one book sits in a series, however its own type spells that. */
export type Placing = { id: string; name: string };

/**
 * Books grouped into their series, standalones last.
 *
 * Series keep the order the SERVER gave them — it sorts series blocks
 * alphabetically and volumes by position within them, and re-sorting here
 * would put a second answer next to that one. Order of first appearance is
 * enough to preserve it, and survives both the author view's format sections
 * splitting those runs and the shelf's paging arriving in instalments: a
 * series whose volumes straddle a page boundary lands in one block, because
 * the blocks are rebuilt from everything loaded so far.
 *
 * The standalone block is always last and always separate, even when it is the
 * only one: a lone group still needs its own container, or it inherits
 * whatever came before it.
 */
export function groupBlocks<T>(books: T[], placing: (b: T) => Placing): BookBlock<T>[] {
	const bySeries = new Map<string, BookBlock<T>>();
	const loose: T[] = [];
	for (const b of books) {
		const at = placing(b);
		if (at.name === '') {
			loose.push(b);
			continue;
		}
		// Keyed on the NAME rather than the id: a series the provider has not
		// given us an id for still groups.
		let block = bySeries.get(at.name);
		if (!block) {
			block = { seriesId: at.id, series: at.name, books: [] };
			bySeries.set(at.name, block);
		}
		block.books.push(b);
	}
	const out = [...bySeries.values()];
	if (loose.length > 0) {
		out.push({ seriesId: '', series: '', books: loose });
	}
	return out;
}
