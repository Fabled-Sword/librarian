// THE EBOOK READER'S ENGINE: what the reader shell asks of whatever
// draws the book. foliate-js draws EPUB, MOBI and AZW3 (foliate.ts); PDF.js
// draws PDFs behind the same face (pdf.ts, step 9). The shell — place kept,
// keys, contents, and everything later — is written once against this, and
// its tests run against a fake.
import type { Track } from '#lib/player.svelte.ts';
import type { Ground } from './look';

/**
 * The book's file: as the server streams it, or as a host that has it
 * offline hands it over (bridge.ts) — at a URL of its own, or as the bytes.
 */
export type BookSource = { url: string; format: string; bytes?: ArrayBuffer };

/**
 * A reason an engine means the reader to see — the file would not come, or
 * is not one it can open. Anything else that goes wrong is worded by the
 * shell, which keeps raw errors off the page.
 */
export class Unreadable extends Error {}

/** One entry in a book's contents, nested as the book nests it. */
export type TocItem = { label: string; href: string; subitems?: TocItem[] };

/** Where the reader is, as the engine reports it after every move. */
export type Relocation = {
	/** The exact place, kept on the server: an EPUB CFI, or "12.35" for a PDF page. */
	kind: 'cfi' | 'page';
	value: string;
	/** 0..1 through the whole book. */
	fraction: number;
	/**
	 * "Location n of N": a count of the book's own text, the same on every
	 * device and window size, because it is measured on the file rather than
	 * on the page drawn.
	 */
	location?: { current: number; total: number };
	/** The book's real page here, where the file carries a page list. */
	page?: string;
	/** The contents entry this place is in, by its label and its href. */
	section?: string;
	sectionHref?: string;
	/** The first words on the page, for a bookmark to say where it is. */
	excerpt?: string;
	/** The last page of the book's text: nothing further to turn to. */
	atEnd?: boolean;
};

/** Where a place is, in words: its chapter, and its page where the book has pages. */
export function placeLabel(r: Relocation): string {
	return [r.section, r.page && `page ${r.page}`].filter(Boolean).join(' · ');
}

/**
 * How far through the book a place is, as the reader is told it: "42%".
 * Rounded down, not to the nearest, so 100% is the last page and not one
 * near it.
 */
export const through = (fraction: number): string => `${Math.floor(fraction * 100)}%`;

export type Opened = {
	title: string;
	toc: TocItem[];
	hasPages: boolean;
	/**
	 * The pages are drawn as they were printed (a PDF): type, spacing and
	 * alignment are the book's own, and only the theme and flow apply.
	 */
	fixed: boolean;
	/** Read right to left: the page on comes from the left. */
	rtl?: boolean;
};

/** Enough of a page's opening words to know it by. */
const EXCERPT_CHARS = 120;

/** Text as one reads it: each run of whitespace — a line break in the file, a tab — one space. */
export const oneLine = (text: string): string => text.replace(/\s+/g, ' ').trim();

/** A page's opening words, its whitespace as one reads it: what a bookmark says. */
export function excerptOf(text: string | undefined): string | undefined {
	const t = text && oneLine(text);
	if (!t) return undefined;
	return t.length > EXCERPT_CHARS ? t.slice(0, EXCERPT_CHARS).trimEnd() + '…' : t;
}

/** A highlight's colour, named; the reader's theme decides how it is drawn. */
export type HighlightColor = 'yellow' | 'green' | 'blue' | 'pink';

/**
 * How each highlight colour is drawn, on the page and in the lists beside it.
 * foliate lays it over the text at 30% opacity, so each reads as a wash on
 * the parchment and on the dark ground alike.
 */
export const HIGHLIGHT_FILL: Record<HighlightColor, string> = {
	yellow: '#f2c94c',
	green: '#6fcf97',
	blue: '#56a8f2',
	pink: '#f27ab0'
};

export const HIGHLIGHT_COLORS = Object.keys(HIGHLIGHT_FILL) as HighlightColor[];

/** A stretch of the book's text the reader has selected. */
export type Selected = {
	/**
	 * What a highlight of it is kept as: an EPUB CFI range, or a PDF page
	 * and the stretch of it covered (pdfplace.ts).
	 */
	kind: 'cfi' | 'page';
	value: string;
	text: string;
	section?: string;
	fraction?: number;
};

/**
 * How long a selection must hold still before it is offered: not every drag.
 * Both engines wait this long (foliate.ts, pdf.ts).
 */
export const SELECT_SETTLE_MS = 250;

/** What is selected, as one line; '' when nothing is, or only whitespace. */
export function selectedText(sel: Selection | null | undefined): string {
	if (!sel || sel.isCollapsed || !sel.rangeCount) return '';
	return oneLine(sel.toString());
}

/** A highlight to draw on the page. */
export type Mark = { value: string; color: HighlightColor };

/** See ReaderEngine.dragMode. */
export type DragMode = 'drag' | 'turn' | 'select';

export interface ReaderEngine {
	/** Draws the book into the element, at the saved place or the start of its text. */
	open(book: BookSource, at?: string): Promise<Opened>;
	/**
	 * A page on, or back. animate false turns without the slide: a host
	 * drawing its own page curl over the reader asks for that (bridge.ts).
	 */
	next(animate?: boolean): Promise<void>;
	prev(animate?: boolean): Promise<void>;
	/**
	 * Resolves once what was turned to is drawn — a PDF's page is painted
	 * after it is turned to. Absent where turning to it draws it.
	 */
	settled?(): Promise<void>;
	/** A contents href or a saved place. */
	goTo(target: string): Promise<void>;
	onRelocate(cb: (r: Relocation) => void): void;
	/**
	 * Draws the book the reader's way: a stylesheet for its pages, the
	 * layout — paged or scrolled, and how wide a line may run — and the
	 * ground it is drawn on. Kept and re-applied, so it may be called before
	 * open.
	 */
	style(css: string, layout: Layout, ground: Ground): void;
	/**
	 * Every match in the book, a section at a time, with how far the search
	 * has got. Marks the matches on the page as it goes; clearSearch takes
	 * the marks away.
	 */
	search(query: string): AsyncIterable<SearchEvent>;
	clearSearch(): void;
	/** The reader's selection as it changes; null when there is none. */
	onSelect(cb: (s: Selected | null) => void): void;
	clearSelection(): void;
	/** Draws these highlights, and only these — a call replaces the last. */
	mark(list: Mark[]): void;
	/** A drawn highlight pressed, by its value. */
	onMarkPress(cb: (value: string) => void): void;
	/**
	 * Larger, smaller, or back to fitting the view — for pages drawn as
	 * printed, read scrolling. Absent where the text reflows to fit.
	 */
	zoom?(how: 'in' | 'out' | 'fit'): void;
	/**
	 * A tap on the book where the engine's own document swallows it (a page
	 * drawn in a frame), as how far across the page it landed, 0 to 1: the
	 * reader turns a page for a tap near either edge. Not for a tap on a
	 * link or a highlight, or one that only ends a selection.
	 */
	onTap?(cb: (across: number) => void): void;
	/**
	 * What a finger dragged across the book does: the engine's own drag,
	 * the page following it ('drag'); a turn asked of the reader, a page at
	 * a time, through [turn] ('turn', for a host that draws the turn
	 * itself); or nothing the engine does, left to the browser's text
	 * selection ('select', while highlighting).
	 */
	dragMode?(mode: DragMode, turn?: (dir: 1 | -1) => void): void;
	/** A drag across the engine took itself ('drag'), let go: the page may have turned under it. */
	onDragged?(cb: () => void): void;
	/** Whether the book's text can be selected: off while reading on a touch screen, so a long press competes with nothing. */
	selectable?(on: boolean): void;
	/**
	 * Where the spine is while two pages lie side by side, read left to
	 * right, as a share of the window's width; null for one page, a book
	 * read right to left, or scrolling. A host's page curl turns one page
	 * of the two, hinged here (bridge.ts, `spread`).
	 */
	spine?(): number | null;
	destroy(): void;
}

/** A match: where it is (a place goTo takes), and the words around it. */
export type SearchHit = { at: string; before: string; match: string; after: string };

/** How far a search has got (0..1), or a section's matches. */
export type SearchEvent = { progress: number } | { section: string; hits: SearchHit[] };

/** Paged or scrolled; how wide a line may run (px); the gap around columns (% of the page). */
export type Layout = { flow: 'paginated' | 'scrolled'; lineWidth: number; gap: number };

export type EngineFactory = (into: HTMLElement) => Promise<ReaderEngine>;

/**
 * The file the reader opens. EPUB first: it is the format the book's own
 * structure survives best in. AZW3 before MOBI, being Kindle's newer and
 * richer container. A PDF only when nothing else is there.
 */
const PREFERENCE = ['epub', 'azw3', 'mobi', 'pdf'];

/** A book's file the reader opens: its format known. */
export type ReadableFile = Track & { format: string };

export function readableFile(files: Track[]): ReadableFile | null {
	for (const format of PREFERENCE) {
		const f = files.find((x): x is ReadableFile => x.format === format);
		if (f) return f;
	}
	return null;
}

/**
 * The engine that draws a format. PDF.js is fetched only when a PDF is
 * opened: it is most of a megabyte that an EPUB never needs.
 */
export async function engineFor(format: string): Promise<EngineFactory> {
	if (format === 'pdf') return (await import('./pdf')).pdfEngine;
	return (await import('./foliate')).foliateEngine;
}

/** The kind of place an engine keeps for a format, so a saved one is only offered back to its own. */
export const placeKind = (format: string): 'cfi' | 'page' => (format === 'pdf' ? 'page' : 'cfi');
