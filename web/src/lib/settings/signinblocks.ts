import { count, listOf, when } from '#lib/format.ts';

// An address blocked from signing in after repeated wrong passwords —
// GET /api/sign-in-blocks.
export type SignInBlock = {
	address: string;
	/** Failed sign-ins since its count began, including those while blocked. */
	failures: number;
	/** Accounts tried from it. Names that are no account are never kept. */
	usernames: string[];
	unknown_names: number;
	first_failed_at: string;
	last_failed_at: string;
	blocked_at?: string;
	blocked_until?: string;
	/** Blocked now, rather than within the last week. */
	active: boolean;
};

/**
 * What was tried from the address: "4 wrong passwords for alice and 2 other
 * names". The other names are counted, not shown — one of them may be a
 * password typed into the username box.
 */
export function triedLine(b: SignInBlock): string {
	const names = [...b.usernames];
	if (b.unknown_names > 0) names.push(count(b.unknown_names, 'other name'));
	const tried = count(b.failures, 'wrong password');
	return names.length > 0 ? `${tried} for ${listOf(names)}` : tried;
}

/** "Blocked until 4 Oct, 05:12" now, "Was blocked until …" once it has run out. */
export function blockLine(b: SignInBlock): string {
	const until = when(b.blocked_until);
	if (!until) return '';
	return b.active ? `Blocked until ${until}` : `Was blocked until ${until}`;
}
