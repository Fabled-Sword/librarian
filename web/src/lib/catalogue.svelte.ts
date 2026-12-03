import type { DataFlag } from '#lib/review.svelte.ts';
import type { MyRating } from '#lib/StarRating.svelte';
import { mediumLabel, runtime } from './format';
import { recall, remember } from './stored';

/** A book's Hardcover link, as the book page shows it. */
/** A book's sending to the reader's Hardcover. */
export type HardcoverSync = {
	/** The reader's own switch, account-wide. */
	sending: boolean;
	/** This book kept off their Hardcover. */
	skipped: boolean;
	/** The latest status queued for it: pending, sent, unchanged, skipped or failed. */
	last_state?: string;
	last_result?: string;
	/** Progress last sent: seconds for audio, pages for text. */
	progress_seconds?: number;
	/** Worked out from how far through the reader is — approximate. */
	progress_pages?: number;
	/** Why the last progress did not go, when it did not. */
	progress_result?: string;
	/** Where their own Hardcover has it, when they read their shelves back. */
	on_hardcover?: 'want_to_read' | 'reading' | 'read' | 'paused' | 'did_not_finish';
	/** A sentence when that disagrees with what they did here. Shown, never settled. */
	conflict?: string;
};

export type HardcoverLink = {
	/** linked | unmatched | ambiguous | unchecked */
	state: string;
	book_id?: number;
	edition_id?: number;
	/** asin | isbn | default | book | person */
	how?: string;
	reason?: string;
	url?: string;
};

/** What marking a book read, or taking it back, leaves behind (POST/DELETE …/finished). */
/** A Hardcover book as the link picker lists it (GET /api/hardcover/search). */
export type HardcoverHit = {
	provider: string;
	id: string;
	title: string;
	subtitle: string;
	year: number;
	authors: string[];
	series: string;
	series_position: string;
	readers: number;
	has_audio: boolean;
	has_ebook: boolean;
	compilation: boolean;
};

export type ReadingState = { finished: boolean; finished_at?: string; times_finished?: number };

export type Book = {
	id: string;
	library_id: string;
	/** The book this copy is of. Detail read only (the release search asks by work). */
	work_id?: string;
	title: string;
	/** 'audiobook' or 'ebook'. */
	format: string;
	runtime_seconds?: number;
	page_count?: number;
	abridged?: boolean;
	/**
	 * What distinguishes one printing from another — "GraphicAudio",
	 * "Dramatized Adaptation". Parsed out of the directory name rather than
	 * left fused to the title, so three editions of The Monster Men are all called
	 * "The Monster Men" and this is what tells them apart.
	 */
	edition?: string;
	/** "1 of 3" — one release split across folders. Not a series position. */
	part?: string;
	authors?: string[];
	/**
	 * The authors with the id each one's page opens by. Detail read only:
	 * a card's byline is not a link, the book page's is.
	 */
	author_links?: { id: string; name: string }[];
	narrators?: string[];
	/** narrators with each person's id, on the detail read only. */
	narrator_links?: { id: string; name: string }[];
	/** confirmed | needs_review | quarantined. Absent until a scan groups it. */
	status?: string;
	confidence?: number;
	/**
	 * Where to fetch the cover, absent when there is none. A URL and not an id,
	 * so nothing here ever builds a path.
	 */
	cover_url?: string;
	/** When the book first entered the library. */
	added_at?: string;
	/**
	 * How far through, 0-100. Present only on the shelves that are ABOUT
	 * progress — the catalogue omits it rather than rendering "0%" on every
	 * unstarted book.
	 */
	progress_pct?: number;
	/** Where in the book that is, in words — on the Continuing shelf. */
	progress_label?: string;
	/** Read at least once. On every card. */
	finished?: boolean;
	/**
	 * When it was last finished, and how many times. Detail read only —
	 * finished_records is a history rather than a flag, so a re-read is a
	 * second row and the page can say so.
	 */
	finished_at?: string;
	times_finished?: number;
	/**
	 * Which series this book is in, and where. Detail read only, and a LIST
	 * because a book can sit in more than one — an omnibus is in its own
	 * series and in each of its components'.
	 *
	 * Path-derived, so it is absent for the whole ebook library until a
	 * metadata provider exists: no sidecar in either library fills its own
	 * `series` field.
	 */
	series?: SeriesPlace[];
	/**
	 * The reader's other copies of this book, detail read only: the
	 * shelves show one card per book in each library, and this is where the
	 * rest are reached. Audiobooks first.
	 */
	copies?: Copy[];
	/** Detail read only. Every one of these was in the database already. */
	subtitle?: string;
	description?: string;
	publisher?: string;
	/** The source's own tag — "en", "eng", "en-GB" all occur. */
	language?: string;
	/**
	 * A YEAR, not a date. The sidecars state only a year, so rendering a day
	 * would invent one — see ingest.publicationYear.
	 */
	published_year?: number;
	/** Keyed by scheme: isbn13, isbn10, asin. */
	identifiers?: Record<string, string>;
	/**
	 * What the book is about, as its sources said it and unmapped. Kept apart
	 * because `tags` is Audible's own taxonomy and markedly cleaner than the
	 * genre values, which come from four vocabularies that disagree.
	 */
	genres?: string[];
	tags?: string[];
	/** Detail read only: whether this reader may correct the book. */
	can_edit?: boolean;
	/** The book's Hardcover book and edition, or why there is none. Detail read only. */
	hardcover?: HardcoverLink;
	/** Detail read only: the reader gave up on this book. */
	did_not_finish?: boolean;
	/**
	 * Detail read only: this book's sending to the reader's own Hardcover,
	 * present when they have linked one.
	 */
	hardcover_sync?: HardcoverSync;
	/** The reader's rating of the book. Detail read only. */
	my_rating?: MyRating;
	/**
	 * What a PERSON has marked as wrong on this book, if anything.
	 *
	 * Distinct from `status`, which is the grouping engine's own confidence:
	 * this is somebody saying "the data here is wrong" WITHOUT having to know
	 * what it should say. It is also why a flagged book is never filed into the
	 * standard tree — filing would write the bad value into a directory name.
	 */
	flags?: DataFlag[];
	/**
	 * Detail read only: where each correctable value came from, and whether a
	 * scan may still change it. Keyed by title | subtitle | authors |
	 * narrators | series.
	 */
	sources?: Record<string, FieldSource>;
	/**
	 * Detail read only: the provider whose record this book is matched to, as
	 * a scheme name ("hardcover"), absent when nothing is. Not derivable from
	 * `sources` — a match that found every field locked stamps nothing, and a
	 * stamp a person locked outlives the match — so the server reads the link
	 * itself.
	 */
	matched_to?: string;
};

/** Where one of a book's values came from. */
/**
 * What one book's "look it up again" did.
 *
 * `outcome` is the server's word, not a sentence: the dialog decides the
 * wording, because the same outcome reads differently depending on whether the
 * title was restored in the same press.
 */
export type Rematch = {
	title_restored: boolean;
	title: string;
	outcome: 'matched' | 'joined' | 'held' | 'nothing' | 'already_matched';
	why?: string;
	/** Which fields hold a `locked` hold up, so the message can name them. */
	locked_fields?: string[];
	authors_due: number;
	/** ISBNs and ASINs "Read it again" took off the copy because they named
	 * the record it left. */
	set_aside?: string[];
};

export type FieldSource = {
	/** human | filetag | provider | derived */
	source: string;
	/** The provider's code when source is "provider". */
	source_ref?: string;
	/** Locked values are never changed by a scan or a lookup. */
	locked: boolean;
};

/** One series a book belongs to, and where in it. */
/** One other copy of a book, as its page lists it. */
export type Copy = {
	id: string;
	format: 'audiobook' | 'ebook';
	edition?: string;
	part?: string;
	/** The omnibus's own title, when this copy is a collection the book is in. */
	collection?: string;
	/** How it is told from a sibling of the same format. */
	runtime_seconds?: number;
	abridged?: boolean;
	narrators?: string[];
};

/**
 * A copy as a reader tells it from its siblings: "Audiobook", "Ebook
 * (Edition 2)", "Barsoom Trilogy (Ebook)". The format first, because that
 * is the choice; a collection by its own name, because it is another book.
 */
export function copyLabel(c: Copy): string {
	const format = mediumLabel(c.format);
	if (c.collection) return `${c.collection} (${format})`;
	const marks = [c.edition, c.part ? `part ${c.part}` : ''].filter(Boolean);
	return marks.length ? `${format} (${marks.join(', ')})` : format;
}

export type SeriesPlace = {
	id: string;
	name?: string;
	/**
	 * The source's own string, never a number: "1-2" and "0.3; 3.4; 3.5" are
	 * real values and must render back unflattened.
	 */
	position?: string;
};

/**
 * How long to wait after a keystroke before searching.
 *
 * Each lookup is a real query, so firing one per keystroke would mean a
 * dozen queries to type one name and eleven wasted answers arriving out of
 * order.
 */
export const SEARCH_DEBOUNCE_MS = 250;

/** Where the chosen library is remembered, for this viewer (stored.ts). */
const LIBRARY_KEY = 'fl.library';

export function rememberLibrary(id: string) {
	remember(LIBRARY_KEY, id);
}

export function recallLibrary(): string {
	return recall(LIBRARY_KEY) ?? '';
}

/** What a book card says under its title. */
export function subtitle(b: Book): string {
	const parts: string[] = [];
	if (b.authors?.length) parts.push(b.authors.join(', '));
	// The EDITION, right after the author. Three editions of The Monster Men all carry
	// the title "The Monster Men" — the marker is the only thing on the card that
	// tells them apart, so it goes where it will be read rather than at the
	// end behind a runtime.
	if (b.edition) parts.push(b.edition);
	if (b.part) parts.push(`Part ${b.part}`);
	if (b.format === 'audiobook') {
		const r = runtime(b.runtime_seconds);
		if (r) parts.push(r);
		if (b.abridged) parts.push('Abridged');
	} else if (b.page_count) {
		parts.push(`${b.page_count} pages`);
	}
	// A runtime says "audiobook" and a page count says "ebook" without either
	// having to be spelled out — but a book with NEITHER says nothing at all,
	// and an ebook with no page count then renders as a blank line next to a
	// row of audiobooks. Naming the format is the honest filler.
	//
	// It matters most in SEARCH, which spans every library on purpose: that is
	// the one view where the format cannot be inferred from where you are.
	if (parts.length === 0) {
		return mediumLabel(b.format);
	}
	return parts.join(' · ');
}
