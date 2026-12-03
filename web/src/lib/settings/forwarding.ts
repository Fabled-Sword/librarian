// What the server makes of the admin's own request by the trusted proxy hops —
// GET /api/settings/forwarding.
export type Forwarding = {
	/** The client, as sign-in limits and blocks will know it. */
	address: string;
	/** Whoever opened the connection: the nearest proxy, if there is one. */
	peer: string;
	/** X-Forwarded-For as it arrived, left to right. */
	forwarded_for: string[];
	hops: number;
	https: boolean;
};

/**
 * Why the number looks wrong for this request, or '' when nothing says so.
 *
 * Only the two mistakes the request itself can show. Too FEW hops shows as a
 * chain the server is not reading — everyone would share a proxy's address.
 * Too MANY shows as a chain shorter than the count. A count that is right for
 * the chain but names an address that is not yours (a proxy that does not
 * append) only you can see, which is why the address is shown at all.
 */
export function forwardingWarning(f: Forwarding): string {
	const chain = f.forwarded_for.length;
	if (f.hops === 0 && chain > 0) {
		return `This request came through a proxy, but none is trusted, so everyone signing in will share its address (${f.peer}).`;
	}
	if (chain < f.hops) {
		const passed = chain === 1 ? 'Only 1 proxy' : `Only ${chain} proxies`;
		return `${passed} passed this request on, fewer than ${f.hops}, so it is treated as coming from ${f.peer}.`;
	}
	return '';
}
