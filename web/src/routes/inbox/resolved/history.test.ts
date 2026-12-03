import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { scrollToSentinel } from '#lib/autoload.testsupport.ts';
import Page from './+page.svelte';
import { type Call, fakeFetch, inTurn, json } from '#lib/fetch.testsupport.ts';

// NOT named +page.test.ts — SvelteKit's route walker rejects an unrecognised
// `+`-prefixed file in a route directory, which breaks the BUILD.

let requests: Call[] = [];

/** Answers each request with the next response in turn, repeating the last. */
function serve(...answers: { body: unknown; status?: number }[]) {
	requests = fakeFetch(inTurn(...answers.map((a) => () => json(a.body, a.status ?? 200))));
}

function resolved(over: Record<string, unknown> = {}) {
	return {
		id: 'a1',
		library_id: 'l1',
		entity_kind: 'edition',
		entity_id: 'e1',
		field_name: 'scan',
		kind: 'scan_warning',
		severity: 'warning',
		detail: { message: 'Two files carry two different release names.', source: 'scanner' },
		raised_at: '2026-09-10T12:00:00Z',
		book_title: 'Driftwood',
		resolution: 'dismissed',
		resolved_at: '2026-09-11T15:00:00Z',
		resolved_by: 'Alex',
		...over
	};
}

afterEach(() => {
	vi.unstubAllGlobals();
});

describe('the resolved alerts page', () => {
	it('says who dismissed an alert, about which book, and when', async () => {
		serve({ body: { items: [resolved()] } });
		render(Page);

		expect(await screen.findByText(/Dismissed by Alex/)).toBeInTheDocument();
		expect(screen.getByText('Driftwood')).toBeInTheDocument();
		expect(screen.getByText('Two files carry two different release names.')).toBeInTheDocument();
		expect(screen.getByText(/2026/)).toBeInTheDocument();
		expect(requests.map((r) => r.url)).toEqual(['/api/review/alerts/resolved']);
	});

	// The distinction the history exists for: the scanner taking a claim back is
	// not somebody's decision with the name missing.
	it('names a withdrawal as the scanner’s rather than as nobody’s', async () => {
		serve({ body: { items: [resolved({ resolution: 'withdrawn', resolved_by: undefined })] } });
		render(Page);

		expect(await screen.findByText(/Withdrawn by the scanner/)).toBeInTheDocument();
		expect(screen.queryByText(/Dismissed/)).not.toBeInTheDocument();
		expect(screen.queryByText(/by undefined/)).not.toBeInTheDocument();
	});

	it('still says what was done when the resolver is not named', async () => {
		serve({ body: { items: [resolved({ resolved_by: undefined })] } });
		render(Page);

		const line = await screen.findByText(/^Dismissed/);
		expect(line).not.toHaveTextContent(/ by /);
	});

	it('fetches the next page when the reader reaches the end, with nothing to press', async () => {
		serve(
			{ body: { items: [resolved()], next_page: 1 } },
			{ body: { items: [resolved({ id: 'a2', book_title: 'The Outlaw of Torn' })] } }
		);
		render(Page);
		await screen.findByText('Driftwood');

		// No control, at any point: the list continues itself.
		expect(screen.queryByRole('button', { name: /more/i })).not.toBeInTheDocument();

		await scrollToSentinel();

		expect(await screen.findByText('The Outlaw of Torn')).toBeInTheDocument();
		expect(screen.getByText('Driftwood')).toBeInTheDocument();
		expect(requests[1].url).toBe('/api/review/alerts/resolved?page=1');

		// And it STOPS. The reader is still parked at the bottom, so an
		// observer that kept re-arming would page forever against an endpoint
		// with nothing left to give.
		await scrollToSentinel();
		await waitFor(() => expect(requests).toHaveLength(2));
	});

	it('says nothing has been resolved when the history is empty', async () => {
		serve({ body: { items: [] } });
		render(Page);
		expect(await screen.findByText('Nothing resolved yet')).toBeInTheDocument();
	});

	// A history that failed to load must not read as a history with nothing in it.
	it('reports a failure instead of an empty history', async () => {
		serve({
			body: { error: { code: 'internal', message: 'The history could not be read.' } },
			status: 500
		});
		render(Page);

		expect(await screen.findByRole('alert')).toBeInTheDocument();
		expect(screen.queryByText('Nothing resolved yet')).not.toBeInTheDocument();
	});
});
