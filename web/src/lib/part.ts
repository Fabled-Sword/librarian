/**
 * A copy's place in a book sold in parts. The server writes it as "2 of 3"
 * and takes it as { index, count }, with 0 and 0 for a whole book.
 */
export type Part = { index: number; count: number };

/** What a person is told when a part they typed is not whole numbers. */
export const PART_FORMAT = 'A part is written as whole numbers: part 2 of 3.';

/** The part a book reads as, or 0 of 0 for a whole book. */
export function partOf(part: string | undefined): Part {
	const m = /^(\d+) of (\d+)$/.exec(part ?? '');
	return m ? { index: Number(m[1]), count: Number(m[2]) } : { index: 0, count: 0 };
}

/**
 * The part as typed into a "Part _ of _" pair: blank is 0, and anything that
 * is not a whole number is null. Null is refused rather than sent, because the
 * server reads a missing number as 0 and a typo would quietly undo the part.
 */
export function typedPart(index: string, count: string): Part | null {
	const typed = [index.trim(), count.trim()];
	if (typed.some((v) => !/^\d*$/.test(v))) return null;
	return { index: Number(typed[0] || 0), count: Number(typed[1] || 0) };
}
