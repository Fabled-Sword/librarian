// Numbers, moments and words as a person reads them.
//
// Here rather than inside a component because several surfaces show a file
// size, and a second copy is where they start disagreeing. A file listed as
// "0.4 GB" on one page and "410 MB" on another is the same book twice.

/**
 * A byte count in the largest unit that keeps it a small number.
 *
 * One decimal at GB and none below it: the question about an audiobook is
 * whether it is 0.4 GB or 4 GB, and "4096 MB" makes that a subtraction.
 */
export function fileSize(bytes: number): string {
	if (bytes >= 1 << 30) return `${(bytes / (1 << 30)).toFixed(1)} GB`;
	if (bytes >= 1 << 20) return `${Math.round(bytes / (1 << 20))} MB`;
	return `${Math.round(bytes / 1024)} kB`;
}

/**
 * A moment as the reader's locale writes it, or '' when there is none to
 * show. Nine pages each had their own copy of this, and two of them printed
 * "Invalid Date" for a missing one.
 *
 * Before 2000 is not a moment either: the server's "never" is Postgres's
 * '-infinity', which arrives as a date centuries out, and a row never searched
 * should say so in words rather than show a year nobody can read.
 */
export function when(stamp: string | null | undefined): string {
	if (!stamp) return '';
	const at = new Date(stamp);
	if (Number.isNaN(at.getTime()) || at.getFullYear() < 2000) return '';
	return at.toLocaleString();
}

/** The day alone, "1 Oct 2026", for a date where the hour says nothing: a token's. */
export function day(stamp: string | null | undefined): string {
	if (!when(stamp)) return '';
	return new Date(stamp!).toLocaleDateString(undefined, {
		year: 'numeric',
		month: 'short',
		day: 'numeric'
	});
}

/** How a medium reads on screen, one or MANY ("Audiobooks"). The two the schema allows. */
export function mediumLabel(medium: string, many = false): string {
	const s = many ? 's' : '';
	if (medium === 'audiobook') return `Audiobook${s}`;
	if (medium === 'ebook') return `Ebook${s}`;
	return medium;
}

/**
 * "12h 04m" — a runtime a person reads at a glance.
 *
 * Hours and minutes, never seconds: nobody chooses an audiobook on the
 * strength of 37 seconds, and the precision makes the number harder to scan.
 */
export function runtime(seconds?: number | null): string {
	if (!seconds || seconds <= 0) return '';
	const h = Math.floor(seconds / 3600);
	const m = Math.round((seconds % 3600) / 60);
	// 59m30s would otherwise render as "0h 60m".
	if (m === 60) return `${h + 1}h 00m`;
	if (h === 0) return `${m}m`;
	return `${h}h ${String(m).padStart(2, '0')}m`;
}

/**
 * "3 minutes ago", for a moment the reader is looking at now — a scan's age,
 * when the poll last looked. '' when there is none to show, so each caller
 * says its own "not yet". A date that has to be read as a date is when().
 */
export function ago(stamp: string | null | undefined, now = Date.now()): string {
	if (!stamp) return '';
	const then = new Date(stamp).getTime();
	if (Number.isNaN(then)) return '';

	const seconds = Math.max(0, Math.round((now - then) / 1000));
	if (seconds < 60) return 'just now';

	const units: [number, string][] = [
		[60, 'minute'],
		[24, 'hour'],
		[7, 'day']
	];
	let value = seconds / 60;
	let unit = 'minute';
	for (const [size, name] of units) {
		unit = name;
		if (value < size || name === 'day') break;
		value = value / size;
	}
	const n = Math.floor(value);
	return `${count(n, unit)} ago`;
}

/**
 * The word for n of something: `one` for exactly one, `many` otherwise —
 * "book"/"books", and the irregular ones by hand ("copy"/"copies",
 * "book is"/"books are", "it"/"they").
 */
export function plural(n: number, one: string, many = `${one}s`): string {
	return n === 1 ? one : many;
}

/** "1 book", "3 books": the number and its word. */
export function count(n: number, one: string, many?: string): string {
	return `${n} ${plural(n, one, many)}`;
}

/** A fraction (0–1) as a whole percent, held to 0–100: a download's 1.002 is 100. */
export function percent(fraction: number): number {
	return Math.max(0, Math.min(100, Math.round(fraction * 100)));
}

/** A confidence as a percentage, or nothing when the engine recorded none. */
export function confidence(v?: number): string {
	if (v === undefined || v === null || v <= 0) return '';
	return `${percent(v)}% sure`;
}

/** "a, b and c" — names said as a sentence says them. */
export function listOf(names: string[]): string {
	if (names.length <= 1) return names.join('');
	return `${names.slice(0, -1).join(', ')} and ${names[names.length - 1]}`;
}

/**
 * A person's initials for a face with no picture: the first letters of the
 * first and last word, so "Edgar Rice Burroughs" is BS and a one-word name still
 * says something. Array.from, so a letter outside the BMP is one character
 * rather than half a surrogate pair.
 */
export function initials(name: string): string {
	const words = name.trim().split(/\s+/).filter(Boolean);
	if (words.length === 0) return '?';
	const pick = words.length === 1 ? [words[0]] : [words[0], words[words.length - 1]];
	return pick.map((w) => Array.from(w)[0].toUpperCase()).join('');
}
