// Where a person is signed in — GET /api/sessions.
export type SignedIn = {
	id: string;
	user_agent: string;
	created_at: string;
	last_seen_at: string;
	expires_at: string;
	/** Where it began, and where it was last used from. */
	ip: string;
	last_ip: string;
	/** The session reading this. */
	current: boolean;
};

const BROWSERS: [RegExp, string][] = [
	[/Edg\//, 'Edge'],
	[/Firefox\//, 'Firefox'],
	[/Chrome\//, 'Chrome'],
	[/Safari\//, 'Safari']
];

const SYSTEMS: [RegExp, string][] = [
	[/Android/, 'Android'],
	[/iPhone|iPad/, 'iOS'],
	[/Windows/, 'Windows'],
	[/Mac OS X|Macintosh/, 'macOS'],
	[/Linux/, 'Linux']
];

/**
 * A session's device in words: "Firefox on Linux", "The Android app". Read
 * from its User-Agent, which the device chose to send — a name for telling
 * your own sessions apart, not proof of anything.
 */
export function deviceName(userAgent: string): string {
	if (/okhttp/i.test(userAgent)) return 'The Android app';
	const browser = BROWSERS.find(([re]) => re.test(userAgent))?.[1];
	const system = SYSTEMS.find(([re]) => re.test(userAgent))?.[1];
	if (browser && system) return `${browser} on ${system}`;
	return browser ?? system ?? 'An unknown device';
}

/** "From 203.0.113.7", or "From 203.0.113.7, began at 198.51.100.4" when it moved. */
export function whereLine(s: SignedIn): string {
	const last = s.last_ip || s.ip;
	if (!last) return '';
	return s.ip && s.ip !== last ? `From ${last}, began at ${s.ip}` : `From ${last}`;
}
