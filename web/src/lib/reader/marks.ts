// The reader's marks in a book — bookmarks and highlights — as the server
// keeps them, and the one order every list of them
// runs in.
import type { HighlightColor } from './engine';

/** A highlight: a stretch of text, its colour, and the reader's note. */
export type Highlight = {
	id: string;
	kind: 'cfi' | 'page';
	value: string;
	color: HighlightColor;
	/** Shown to every reader who can see the book, under its reader's name. */
	shared: boolean;
	note?: string;
	/** The words highlighted, kept so a note reads even where its place does not. */
	excerpt?: string;
	section?: string;
	fraction?: number;
	/** Whether the reader asking wrote it; by names who did when not. */
	mine: boolean;
	by?: string;
	created_at: string;
	updated_at: string;
};

/** A place the reader marked, as the server keeps it. */
export type Bookmark = {
	id: string;
	kind: 'cfi' | 'page';
	value: string;
	/** Their name for it: by default, the section it is in. */
	label?: string;
	/** The first words on the page. */
	excerpt?: string;
	fraction?: number;
	created_at: string;
};

/** What a reader may change on their own highlight. */
export type HighlightChange = Pick<Highlight, 'color' | 'shared'> & { note: string };

/**
 * Whether a mark is at the reader's place: the same CFI, or for a PDF the
 * same page, wherever on it the reader has scrolled to.
 */
export function samePlace(
	mark: { kind: string; value: string },
	here: { kind: string; value: string }
): boolean {
	if (mark.kind !== here.kind) return false;
	if (mark.kind === 'page')
		return Math.floor(Number(mark.value)) === Math.floor(Number(here.value));
	return mark.value === here.value;
}

/** Book order, as the server lists them; one with no place in it last. */
export const inBookOrder = <T extends { fraction?: number }>(list: T[]): T[] =>
	[...list].sort((a, b) => (a.fraction ?? 2) - (b.fraction ?? 2));
