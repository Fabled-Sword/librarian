/**
 * What this browser remembers for one viewer: the library chosen on the shelf,
 * the player's speed and whether it skips silence. localStorage, and only for
 * conveniences that are pleasant to have and harmless to lose.
 *
 * Every read and write is guarded. A private window, cleared site data or a
 * browser set to block storage make localStorage throw rather than answer
 * nothing; a recall then answers null and a remember does nothing, and the
 * page works as it would for a first visit.
 */

/** The value remembered under key, or null when there is none or no storage. */
export function recall(key: string): string | null {
	try {
		return localStorage.getItem(key);
	} catch {
		return null;
	}
}

/** Remembers value under key, when this browser lets it. */
export function remember(key: string, value: string): void {
	try {
		localStorage.setItem(key, value);
	} catch {
		/* the page still works; it just forgets */
	}
}
