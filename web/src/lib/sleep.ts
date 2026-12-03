// THE SLEEP TIMER, the web player's copy of the phone's
// (android player/SleepTimer.kt): the same three states, the same choices,
// and the same rule for when one has come.

/** When the player stops by itself. */
export type Sleep =
	| { kind: 'off' }
	/** At `endsAt` on the elapsed-time clock (performance.now), which a
	 *  change of the wall clock does not move. */
	| { kind: 'at'; endsAt: number }
	/** When the chapter that began at `chapterStart` gives way to the next. */
	| { kind: 'chapter'; chapterStart: number };

export const SLEEP_OFF: Sleep = { kind: 'off' };

/** The countdowns offered, as on the phone. */
export const SLEEP_MINUTES = [15, 30, 45, 60];

const MINUTE_MS = 60_000;

/** Whether `sleep` has come, given the clock and the chapter the book is in. */
export function sleepDue(sleep: Sleep, nowMs: number, chapterStart: number | null): boolean {
	if (sleep.kind === 'at') return nowMs >= sleep.endsAt;
	if (sleep.kind === 'chapter') return chapterStart !== null && chapterStart !== sleep.chapterStart;
	return false;
}

/** Minutes left, rounded up, for the player to show; null when it is not counting down. */
export function minutesLeft(sleep: Sleep, nowMs: number): number | null {
	if (sleep.kind !== 'at') return null;
	return Math.ceil(Math.max(0, sleep.endsAt - nowMs) / MINUTE_MS);
}

/** A countdown of `minutes` from `nowMs`; zero or less is off. */
export function sleepIn(minutes: number, nowMs: number): Sleep {
	return minutes > 0 ? { kind: 'at', endsAt: nowMs + minutes * MINUTE_MS } : SLEEP_OFF;
}
