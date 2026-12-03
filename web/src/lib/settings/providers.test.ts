import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { resetObservers, scrollAway, scrollToSentinel } from '#lib/autoload.testsupport.ts';

import Providers from './Providers.svelte';
import { byPath, fakeFetch, json } from '#lib/fetch.testsupport.ts';

const HARDCOVER = {
	code: 'hardcover',
	label: 'Hardcover',
	enabled: true,
	base_url: 'https://api.hardcover.app/v1/graphql',
	requires_api_key: true,
	has_api_key: true,
	rate_limit_per_min: 60,
	timeout_ms: 10000,
	ttl_days: 30,
	negative_ttl_hours: 24
};
const OPENLIBRARY = {
	...HARDCOVER,
	code: 'openlibrary',
	label: 'OpenLibrary',
	requires_api_key: false,
	has_api_key: false
};

const RANKING = [
	{
		field: 'title',
		sources: [
			{ kind: 'provider', code: 'hardcover', label: 'Hardcover', enabled: true },
			{ kind: 'provider', code: 'google_books', label: 'Google Books', enabled: false },
			{ kind: 'filetag', label: 'The files', enabled: true }
		]
	},
	{ field: 'language', sources: [{ kind: 'filetag', label: 'The files', enabled: true }] }
];

const posts: string[] = [];
const gets: string[] = [];

// Two pages, because the list is keyset-paged and the second page is what
// proves the cursor is sent back rather than the first page being re-fetched.
const UNMATCHED_PAGE_1 = {
	items: [
		{
			work_id: 'w1',
			edition_id: 'e1',
			title: 'The Sea-Wolf',
			authors: ['Morgan Blake'],
			reason: 'author_unknown'
		},
		{
			work_id: 'w2',
			title: 'Tarzan Series (Book 4 & 5)',
			authors: ['Edgar Rice Burroughs'],
			reason: 'collection'
		},
		{
			work_id: 'w3',
			edition_id: 'e3',
			title: 'A Princess of Mars',
			authors: ['Edgar Rice Burroughs'],
			reason: 'no_title_match'
		}
	],
	next_cursor: 'Y3Vyc29y',
	total: 4
};
const UNMATCHED_PAGE_2 = {
	items: [
		{ work_id: 'w4', edition_id: 'e4', title: 'Here We Stand', authors: [], reason: 'no_author' }
	],
	next_cursor: '',
	total: 4
};
let unmatchedFails = false;

function serve(status: unknown, afterPost: unknown = status) {
	posts.length = 0;
	fakeFetch(({ url, method }) => {
		if (url.includes('/api/providers/ranking')) {
			return json({ items: RANKING });
		}
		if (url.includes('/api/providers/unmatched')) {
			gets.push(url);
			if (unmatchedFails) return json({ error: { code: 'internal', message: 'nope' } }, 500);
			const cursored = url.includes('cursor=');
			return json(cursored ? UNMATCHED_PAGE_2 : UNMATCHED_PAGE_1);
		}
		if (url.includes('/api/providers/lookup')) {
			if (method === 'POST') {
				posts.push(url);
				return json(afterPost, 202);
			}
			return json(status);
		}
		return json({ items: [HARDCOVER, OPENLIBRARY] });
	});
}

const MINUTES_AGO = new Date(Date.now() - 5 * 60_000).toISOString();

afterEach(() => {
	vi.unstubAllGlobals();
	gets.length = 0;
	unmatchedFails = false;
	scrollAway();
	resetObservers();
});

describe('the trust ranking on the providers tab', () => {
	it('lists each field with its sources in order, and marks one that is not answering', async () => {
		serve({ running: false, last: null, providers: {} });
		render(Providers);
		await waitFor(() => expect(screen.getByText('Title')).toBeInTheDocument());
		const row = screen.getByText('Title').nextElementSibling as HTMLElement;
		expect(row.textContent?.replace(/\s+/g, ' ').trim()).toBe(
			'Hardcover › Google Books › The files'
		);
		// Scoped to the row: the provider cards below carry the same names.
		expect(within(row).getByText('Google Books')).toHaveClass('muted');
		expect(within(row).getByText('Hardcover')).not.toHaveClass('muted');
		expect(screen.getByText('Language')).toBeInTheDocument();
	});
});

describe('the series lookup on the providers tab', () => {
	it('says what the last run filled', async () => {
		serve({
			running: false,
			last: {
				started: MINUTES_AGO,
				finished: MINUTES_AGO,
				considered: 164,
				filled: 3,
				replaced: 40,
				confirmed: 58,
				unanswered: 63,
				unreachable: 0,
				stopped: false
			},
			providers: {}
		});
		render(Providers);
		await waitFor(() =>
			expect(
				screen.getByText(/Looked up 164 books: 3 filled, 40 replaced, 58 already right/)
			).toBeInTheDocument()
		);
	});

	it("says what the last run stored of each author's books", async () => {
		serve({
			running: false,
			last: {
				started: MINUTES_AGO,
				finished: MINUTES_AGO,
				considered: 2,
				filled: 0,
				unanswered: 2,
				unreachable: 0,
				stopped: false
			},
			catalogue: {
				finished: MINUTES_AGO,
				authors: 42,
				matched: 39,
				unmatched: 3,
				unreachable: 0,
				books: 3739,
				linked: 289,
				detached: 2,
				strays: 45,
				empty: 142,
				joined: 4,
				kept: 3,
				unconfigured: false,
				stopped: false
			},
			adoption: { considered: 60, adopted: 41, joined: 2, held: 1, fragments: 4, applied: 330 },
			providers: {}
		});
		render(Providers);
		await waitFor(() =>
			expect(
				screen.getByText(
					/Authors' books: 39 of 42 authors found, 3739 books read, 289 matched to your shelf/
				)
			).toBeInTheDocument()
		);
		expect(screen.getByText(/3 not confirmed on Hardcover/)).toBeInTheDocument();
		// A repair the pass made on its own is accounted for, or a title
		// changing week to week has nothing in the app explaining it.
		expect(
			screen.getByText(/2 books were unmatched — the record was not in your language/)
		).toBeInTheDocument();
		// Hardcover's copies and empty records, and the shelf books on one.
		expect(
			screen.getByText(/187 Hardcover records left out as copies or empty/)
		).toBeInTheDocument();
		expect(
			screen.getByText(/4 books on a copy moved to the real book's record/)
		).toBeInTheDocument();
		expect(screen.getByText(/3 on a copy left as they are for you to check/)).toBeInTheDocument();
		expect(
			screen.getByText(/Your shelf: 41 books matched to Hardcover, 330 updated from their records/)
		).toBeInTheDocument();
		expect(screen.getByText(/2 joined another copy of the same book/)).toBeInTheDocument();
		expect(screen.getByText(/1 left separate for you to check/)).toBeInTheDocument();
		expect(screen.getByText(/4 hold only part of a book/)).toBeInTheDocument();
	});

	// The case this whole surface exists for: an instance with no network, or a
	// refused key, has to READ as a state rather than as a feature doing nothing.
	it('names a provider that could not be reached, in its own words', async () => {
		serve({
			running: false,
			last: {
				started: MINUTES_AGO,
				finished: MINUTES_AGO,
				considered: 164,
				filled: 0,
				unanswered: 0,
				unreachable: 5,
				stopped: true
			},
			providers: {
				hardcover: {
					at: MINUTES_AGO,
					ok: false,
					error: 'provider unreachable: hardcover: HTTP 401'
				},
				openlibrary: { at: MINUTES_AGO, ok: true }
			}
		});
		render(Providers);
		await waitFor(() => expect(screen.getByText(/Unreachable ·/)).toBeInTheDocument());
		expect(screen.getByText('provider unreachable: hardcover: HTTP 401')).toBeInTheDocument();
		expect(screen.getByText(/Answering ·/)).toBeInTheDocument();
		expect(screen.getByText(/Stopped: no provider could be reached/)).toBeInTheDocument();
	});

	// The audio pass. Narrator and chapters come from Audnexus and
	// nowhere else, so an operator who never sees this line has no way to know
	// whether the one source that has them was asked.
	it('says what the audio pass took from Audnexus', async () => {
		serve({
			running: false,
			last: {
				started: MINUTES_AGO,
				finished: MINUTES_AGO,
				considered: 0,
				filled: 0,
				unanswered: 0,
				unreachable: 0,
				stopped: false
			},
			audio: {
				finished: MINUTES_AGO,
				considered: 96,
				narrated: 61,
				chaptered: 58,
				chapters: 1477,
				unknown: 35,
				unreachable: 0,
				unconfigured: false,
				stopped: false
			},
			providers: {}
		});
		render(Providers);
		await waitFor(() =>
			expect(
				screen.getByText(/Audiobooks: 61 narrators and 1477 chapters across 58 of 96 recordings/)
			).toBeInTheDocument()
		);
		// NOT A FAILURE, and it has to read as one of the ordinary outcomes:
		// Audnexus is Audible's catalogue, and a library holds recordings that
		// were never sold there.
		expect(screen.getByText(/35 not in Audible's catalogue/)).toBeInTheDocument();
	});

	it('says when the audio source is switched off, rather than showing nothing', async () => {
		serve({
			running: false,
			last: {
				started: MINUTES_AGO,
				finished: MINUTES_AGO,
				considered: 0,
				filled: 0,
				unanswered: 0,
				unreachable: 0,
				stopped: false
			},
			audio: {
				finished: MINUTES_AGO,
				considered: 0,
				narrated: 0,
				chaptered: 0,
				chapters: 0,
				unknown: 0,
				unreachable: 0,
				unconfigured: true,
				stopped: false
			},
			providers: {}
		});
		render(Providers);
		await waitFor(() =>
			expect(
				screen.getByText(/Audnexus is off, so no narrators or chapters were looked up/)
			).toBeInTheDocument()
		);
	});

	it('says plainly when nothing has run yet', async () => {
		serve({ running: false, last: null, providers: {} });
		render(Providers);
		await waitFor(() =>
			expect(screen.getByText(/Not run since the server started/)).toBeInTheDocument()
		);
	});

	it('starts a lookup on request and shows it running', async () => {
		serve(
			{ running: false, last: null, providers: {} },
			{ running: true, last: null, providers: {} }
		);
		render(Providers);
		const button = await screen.findByRole('button', { name: 'Look up now' });
		await fireEvent.click(button);

		await waitFor(() => expect(posts).toHaveLength(1));
		await waitFor(() => expect(screen.getByText(/Looking up books now/)).toBeInTheDocument());
		expect(screen.getByRole('button', { name: 'Looking up…' })).toBeDisabled();
	});
});

// WHICH BOOKS the lookup found nothing for.
//
// The complaint this answers: the adoption summary printed "19 unmatched" and
// nothing anywhere could name the 19 — not even a sweep of /api/books, because
// a work inside a collection edition is not listed there, and that is one of
// the reasons a book lands in this list.
describe('the books with no provider record', () => {
	const STATUS = { running: false, last: null, providers: {} };

	it('is not fetched until somebody asks for it', async () => {
		serve(STATUS);
		render(Providers);
		await waitFor(() => expect(screen.getByText('Title')).toBeInTheDocument());
		// A diagnostic nobody opened must not cost a query on every visit to
		// the settings tab.
		expect(gets).toEqual([]);
	});

	it('lists each book with the reason, in plain words', async () => {
		serve(STATUS);
		render(Providers);
		await waitFor(() => expect(screen.getByText('Title')).toBeInTheDocument());

		await fireEvent.click(screen.getByText(/^The list/));

		await waitFor(() => expect(screen.getByText('The Sea-Wolf')).toBeInTheDocument());
		expect(gets).toHaveLength(1);
		// The reason is a SENTENCE, not the server's word: `author_unknown`
		// means nothing to a person looking at their own shelf.
		expect(screen.getByText(/narrator filed as the author/)).toBeInTheDocument();
		expect(screen.getByText(/joining it is your decision/)).toBeInTheDocument();
		expect(screen.getByText(/the title is what disagrees/)).toBeInTheDocument();
		expect(screen.queryByText('author_unknown')).toBeNull();
	});

	// A book with no edition is exactly the case that could not be found
	// before, so it must still be nameable here — just not linkable.
	it('links a book that has an edition and names one that does not', async () => {
		serve(STATUS);
		render(Providers);
		await waitFor(() => expect(screen.getByText('Title')).toBeInTheDocument());
		await fireEvent.click(screen.getByText(/^The list/));

		await waitFor(() => expect(screen.getByText('The Sea-Wolf')).toBeInTheDocument());
		expect(screen.getByRole('link', { name: 'The Sea-Wolf' })).toHaveAttribute('href', '/books/e1');
		expect(screen.getByText('Tarzan Series (Book 4 & 5)').closest('a')).toBeNull();
	});

	// The list continues itself. And the cursor has to travel
	// — a keyset list that re-sent no cursor would serve page one forever,
	// which looks identical to a list that has ended.
	it('keeps loading as the list scrolls, sending the cursor back', async () => {
		serve(STATUS);
		render(Providers);
		await waitFor(() => expect(screen.getByText('Title')).toBeInTheDocument());
		await fireEvent.click(screen.getByText(/^The list/));
		await waitFor(() => expect(screen.getByText('The Sea-Wolf')).toBeInTheDocument());

		await scrollToSentinel();

		await waitFor(() => expect(screen.getByText('Here We Stand')).toBeInTheDocument());
		expect(gets).toHaveLength(2);
		expect(gets[0]).not.toContain('cursor=');
		expect(gets[1]).toContain('cursor=Y3Vyc29y');
		// The first page's rows are still there: a next page APPENDS.
		expect(screen.getByText('The Sea-Wolf')).toBeInTheDocument();
	});

	it('does not refetch a list it has already loaded', async () => {
		serve(STATUS);
		render(Providers);
		await waitFor(() => expect(screen.getByText('Title')).toBeInTheDocument());
		await fireEvent.click(screen.getByText(/^The list/));
		await waitFor(() => expect(screen.getByText('The Sea-Wolf')).toBeInTheDocument());

		await fireEvent.click(screen.getByText(/^The list/));
		await fireEvent.click(screen.getByText(/^The list/));

		expect(gets).toHaveLength(1);
	});

	it('says so when the list cannot be read', async () => {
		serve(STATUS);
		unmatchedFails = true;
		render(Providers);
		await waitFor(() => expect(screen.getByText('Title')).toBeInTheDocument());
		await fireEvent.click(screen.getByText(/^The list/));
		await waitFor(() => expect(screen.getByRole('alert')).toBeInTheDocument());
	});
});

// TODAY'S CALLS. Hardcover's daily allowance is the account's, shared
// with every app; twice this server spent all of it and nothing said what on.
describe("today's calls on a provider card", () => {
	const SPENT = {
		...HARDCOVER,
		daily_reserve: 1000,
		usage: {
			calls: 4000,
			refused: 1,
			by_kind: [
				{ kind: 'books', calls: 3100, refused: 0 },
				{ kind: 'author/names', calls: 900, refused: 1 }
			],
			left: 1000,
			resets_at: '2026-10-07T00:00:00Z'
		}
	};

	function serveProviders(items: unknown[]) {
		return fakeFetch(
			byPath({
				'/api/providers/ranking': () => ({ items: [] }),
				'/api/providers/lookup': () => ({ running: false, last: null, providers: {} }),
				'/api/providers/hardcover': () => SPENT,
				'/api/providers': () => ({ items })
			})
		);
	}

	it('says how much was asked, what is left, and why it has stopped', async () => {
		serveProviders([SPENT, OPENLIBRARY]);
		render(Providers);
		await waitFor(() =>
			expect(
				screen.getByText(
					'Asked 4,000 times today · 1 refused · 1,000 left of the day · the last 1,000 are kept for your account'
				)
			).toBeInTheDocument()
		);
		expect(
			screen.getByText(/what is left of today is kept for your account's own use/)
		).toBeInTheDocument();
		// A provider nobody asked today shows nothing about it.
		expect(screen.queryByText('Not asked today')).not.toBeInTheDocument();

		await fireEvent.click(screen.getByText("Where today's calls went"));
		expect(screen.getByText("Authors' books and covers")).toBeInTheDocument();
		expect(screen.getByText('900 · 1 refused')).toBeInTheDocument();
	});

	// A provider that failed or did not answer is rested, and the card
	// says so rather than leaving the slowdown a mystery.
	it('says when a provider is resting, and why', async () => {
		const RESTING = {
			...HARDCOVER,
			usage: {
				calls: 12,
				refused: 0,
				by_kind: [],
				resting_until: '2026-10-19T22:30:00Z',
				resting_why: 'failed (HTTP 503)'
			}
		};
		serveProviders([RESTING]);
		render(Providers);
		await waitFor(() =>
			expect(
				screen.getByText(/Hardcover failed \(HTTP 503\), so it is given a moment/)
			).toBeInTheDocument()
		);
		expect(screen.getByText(/^Resting until /)).toBeInTheDocument();
	});

	it('saves the reserve with the rest of the tuning', async () => {
		const calls = serveProviders([SPENT]);
		render(Providers);
		await waitFor(() => expect(screen.getByLabelText('Leave unused each day')).toBeInTheDocument());
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));
		await waitFor(() => expect(calls.some((c) => c.method === 'PATCH')).toBe(true));
		const patch = calls.find((c) => c.method === 'PATCH')!;
		expect(patch.body).toMatchObject({ daily_reserve: 1000 });
	});

	it('leaves the reserve out of a save when the server sent none', async () => {
		const calls = serveProviders([HARDCOVER]);
		render(Providers);
		await waitFor(() => expect(screen.getByRole('button', { name: 'Save' })).toBeInTheDocument());
		expect(screen.queryByLabelText('Leave unused each day')).not.toBeInTheDocument();
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));
		await waitFor(() => expect(calls.some((c) => c.method === 'PATCH')).toBe(true));
		expect(calls.find((c) => c.method === 'PATCH')!.body).not.toHaveProperty('daily_reserve');
	});
});
