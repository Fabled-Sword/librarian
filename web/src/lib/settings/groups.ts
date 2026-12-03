import type { Setting } from './types';

// SETTINGS BY PURPOSE, MOST-REACHED-FOR FIRST. The server's registry says what
// a setting IS; this says where a person looks for it and in what order. A key
// no group names still shows, under "Other" at the end of Libraries, so a new
// setting can never go missing from the screen.
export type SettingGroup = {
	id: string;
	title: string;
	blurb: string;
	/** In the order they are shown. */
	keys: string[];
};

// EACH GROUP LIVES WITH WHAT IT TUNES. General was a tab of its own
// until the rail: the scan interval now sits under Libraries, the Hardcover
// sign-in under Metadata, and sign-in lifetimes under People — where somebody
// looking for them already is.
export const LIBRARY_GROUPS: SettingGroup[] = [
	{
		id: 'scanning',
		title: 'Scanning your library',
		blurb: 'How often your library folders are read for new and changed books.',
		keys: ['scan.interval', 'scan.max_concurrent']
	},
	{
		// Beside the books it sends: the ceiling on what streaming
		// and saving them for offline may take of the home connection.
		id: 'sending',
		title: 'Sending books',
		blurb:
			'How much of your internet connection listening, reading and saving books for offline may use, so everything else on your network keeps working.',
		keys: ['network.serve_mbps']
	}
];

export const METADATA_GROUPS: SettingGroup[] = [
	{
		id: 'hardcover',
		title: 'Hardcover sign-in',
		blurb:
			'Lets each reader connect their own Hardcover account, so what they read here reaches their Hardcover.',
		keys: ['hardcover.client_id']
	}
];

export const PEOPLE_GROUPS: SettingGroup[] = [
	{
		id: 'access',
		title: 'Sign-in and invites',
		blurb: 'How long people stay signed in, and how long an invite stays open.',
		keys: ['auth.session_ttl', 'auth.session_ttl_extended', 'auth.invite_ttl']
	},
	{
		// With the people it is about: where a request came from is
		// the address their sign-in limits are kept by.
		id: 'proxy',
		title: 'Behind a proxy',
		blurb:
			'How many proxies stand in front of this server, so it knows who is really signing in, and the address people reach it at.',
		keys: ['network.trusted_proxy_hops', 'network.public_url']
	},
	{
		// Kept by the address the proxy count above decides.
		id: 'blocking',
		title: 'Wrong passwords',
		blurb:
			'When an address that keeps getting the password wrong may not sign in for a while. Whoever is guessing is only ever told the password is wrong.',
		keys: ['auth.block_after', 'auth.block_window', 'auth.block_for']
	}
];

// Its own block in Maintenance, beside what the last tidy removed.
export const TIDY_GROUPS: SettingGroup[] = [
	{
		id: 'tidy',
		title: 'Keeping history tidy',
		blurb:
			'Once a day, history older than these is removed so the database does not grow for ever. Anything you decided yourself is kept whatever its age.',
		keys: [
			'tidy.scans',
			'tidy.settled',
			'tidy.history',
			'tidy.hardcover_sent',
			'tidy.provider_calls'
		]
	}
];

/** Every key some group places, in any section — the ones "Other" must not repeat. */
const PLACED = new Set(
	[...LIBRARY_GROUPS, ...METADATA_GROUPS, ...PEOPLE_GROUPS, ...TIDY_GROUPS].flatMap((g) => g.keys)
);

/** Keys that live on a tab of their own (Email has its test button beside them). */
const OWN_TAB = ['email.'];

/**
 * The groups filled from what the server sent, empty ones dropped. With
 * `other`, settings no group places and no tab of its own claims come last,
 * so nothing the server knows can be missing from the screen.
 */
export function fill(
	groups: SettingGroup[],
	items: Setting[],
	other = false
): { group: SettingGroup; settings: Setting[] }[] {
	const byKey = new Map(items.filter((s) => s.key).map((s) => [s.key, s]));
	const out = groups
		.map((group) => ({
			group,
			settings: group.keys.map((k) => byKey.get(k)).filter((s): s is Setting => !!s)
		}))
		.filter((g) => g.settings.length > 0);
	if (other) {
		const rest = items.filter(
			(s) => s.key && !PLACED.has(s.key) && !OWN_TAB.some((p) => s.key.startsWith(p))
		);
		if (rest.length > 0)
			out.push({
				group: { id: 'other', title: 'Other', blurb: '', keys: rest.map((s) => s.key) },
				settings: rest
			});
	}
	return out;
}
