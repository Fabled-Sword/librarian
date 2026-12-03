// The vocabulary a weighted decision is explained in, shared by every surface
// that shows one.
//
// Grouping asks "are these files one book?" and answers with a set of named
// signals that agree, dissent or stay silent. Every page that shows that
// reasoning reads its words from here, so "Disagrees" means the same thing
// wherever it appears.

/** One named check in a weighted decision, as the engine reports it. */
export type Signal = {
	name: string;
	weight: number;
	/** agree | dissent | silent. Silent means the check had no data. */
	verdict: string;
	/** The engine's own sentence about what it saw. Shown verbatim. */
	observation: string;
	/**
	 * A veto settles the question alone, and its presence IS the message.
	 */
	veto?: boolean;
};

/**
 * A verdict in the reader's words.
 *
 * The engine's own value — "dissent" — is precise and is not English anyone
 * uses about their books. "Silent" is worse: it reads as a check that chose not
 * to speak rather than one with nothing to measure.
 */
const VERDICT_LABELS: Record<string, string> = {
	agree: 'Agrees',
	dissent: 'Disagrees',
	silent: 'No data'
};

export function verdictLabel(verdict: string): string {
	return VERDICT_LABELS[verdict] ?? humanise(verdict);
}

/**
 * A snake_case key as a sentence.
 *
 * The fallback for every lookup in this app, and the reason a signal nobody has
 * written a label for still appears on screen under a readable name rather than
 * vanishing from the explanation.
 */
export function humanise(key: string): string {
	const s = key.replace(/[_-]+/g, ' ').trim();
	return s.charAt(0).toUpperCase() + s.slice(1);
}
