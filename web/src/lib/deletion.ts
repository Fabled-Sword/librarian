import { copyLabel, type Book, type Copy } from './catalogue.svelte';
import { listOf, runtime } from './format';
import { dirOf } from './paths';

/** A file of an edition, as /api/books/{id}/files lists it. */
export type DeletedFile = { path: string; root?: string; size_bytes: number };

/**
 * What deleting an edition takes off the disk, said so a person can tell it
 * from the book's other copies. Two The Outlaw of Torn audiobooks that both read
 * "This deletes The Outlaw of Torn (audiobook)" invite deleting the wrong one.
 *
 * The folder (one when every file shares it, else how many), the files and
 * their size, the length and who reads it, and whether another copy of the
 * same format stays.
 */
export type Deletion = {
	folder: string;
	root: string;
	folders: number;
	files: number;
	bytes: number;
	seconds: number;
	narrators: string[];
	/**
	 * Another whole copy of this book in the same format stays on the shelf —
	 * not a collection it is in, nor one part of it.
	 */
	anotherStays: boolean;
};

export function deletionOf(book: Book, files: DeletedFile[]): Deletion {
	const dirs = new Set(files.map((f) => dirOf(f.path)));
	const first = files[0];
	return {
		folder: dirs.size === 1 && first ? dirOf(first.path) : '',
		root: first?.root ?? '',
		folders: dirs.size,
		files: files.length,
		bytes: files.reduce((n, f) => n + (f.size_bytes || 0), 0),
		seconds: book.runtime_seconds ?? 0,
		narrators: book.narrators ?? [],
		anotherStays: (book.copies ?? []).some(
			(c) => c.id !== book.id && c.format === book.format && !c.collection && !c.part
		)
	};
}

/** Who reads it, shortened past three names. */
export function readersOf(names: string[] | undefined): string {
	const n = names ?? [];
	return n.length > 3 ? `${n.slice(0, 2).join(', ')} and ${n.length - 2} more` : listOf(n);
}

/** One copy of the book, as the delete dialog lists it beside the others. */
export type CopyLine = { id: string; label: string; detail: string; goes: boolean };

/**
 * Every copy of this book on the shelf, the one being deleted first and
 * marked, each with its length and reader, so a person can tell which copy
 * goes: a description of one copy cannot be checked against another that is
 * not on screen. Empty when this is the book's only copy.
 */
export function copiesBeside(book: Book): CopyLine[] {
	const others = book.copies ?? [];
	if (others.length === 0) return [];
	const line = (c: Copy, goes: boolean): CopyLine => {
		const parts: string[] = [];
		if (c.abridged) parts.push('abridged');
		if (c.runtime_seconds) parts.push(runtime(c.runtime_seconds));
		const readers = readersOf(c.narrators);
		if (readers) parts.push(`read by ${readers}`);
		return { id: c.id, label: copyLabel(c), detail: parts.join(' · '), goes };
	};
	const self: Copy = {
		id: book.id,
		format: book.format as Copy['format'],
		edition: book.edition,
		part: book.part,
		runtime_seconds: book.runtime_seconds,
		abridged: book.abridged,
		narrators: book.narrators
	};
	return [line(self, true), ...others.map((c) => line(c, false))];
}
