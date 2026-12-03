import { render, screen, within } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import Log from './Log.svelte';
import { Log as LogStore, type LogEntry } from './log.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

// Settings → Log: every book earlier versions moved, newest first, each row linked to
// its book and saying from where to where, and why.

const FILED: LogEntry = {
	kind: 'filing',
	at: '2026-09-19T08:00:00Z',
	key: 'f1',
	name: 'The Outlaw of Torn',
	book: { work_id: 'w-war', edition_id: 'e-war', title: 'The Outlaw of Torn' },
	from: '/library/the outlaw of torn FINAL',
	to: '/library/Edgar Rice Burroughs/The Outlaw of Torn',
	occasion: 'arrival',
	author: 'Edgar Rice Burroughs',
	renamed: 1
};

const GONE: LogEntry = {
	kind: 'filing',
	at: '2026-09-18T08:00:00Z',
	key: 'f2',
	name: 'The Monster Men',
	book: null,
	from: '/library/The Monster Men',
	to: '/library/The Monster Men',
	occasion: 'book'
};

function page(items: LogEntry[]) {
	return json({ items, counts: { filing: items.length } });
}

/** The row a piece of text is in. */
function rowOf(found: string | RegExp | HTMLElement): HTMLElement {
	const el = found instanceof HTMLElement ? found : screen.getByText(found);
	return el.closest('li') as HTMLElement;
}

afterEach(() => {
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe('the log', () => {
	it('leads each row with its book, linked when the book is on the shelf', async () => {
		fakeFetch(() => page([FILED, GONE]));
		render(Log);

		expect(await screen.findByRole('link', { name: 'The Outlaw of Torn' })).toHaveAttribute(
			'href',
			'/books/e-war'
		);
		expect(screen.getByText('The Monster Men')).toBeInTheDocument();
		expect(screen.queryByRole('link', { name: 'The Monster Men' })).toBeNull();
	});

	it('says what each filing moved, from where to where, and why', async () => {
		fakeFetch(() => page([FILED, GONE]));
		render(Log);

		const moved = rowOf(await screen.findByText('Filed as it arrived'));
		expect(within(moved).getByText('1 file renamed')).toBeInTheDocument();
		expect(within(moved).getByText('From')).toBeInTheDocument();
		expect(within(moved).getByText('To')).toBeInTheDocument();
		// A filing that left the book where it was names the one folder.
		const stayed = rowOf(screen.getByText('Filed by you, on its own'));
		expect(within(stayed).getByText('In')).toBeInTheDocument();
		expect(within(stayed).queryByText('From')).toBeNull();
	});

	it('says the tidy cleared it when the last entries went while the page was open', async () => {
		fakeFetch(() => page([]));
		render(Log);
		expect(
			await screen.findByText('The daily tidy has cleared the last of these entries.')
		).toBeInTheDocument();
	});
});

describe('the store on its own', () => {
	it('pages by the cursor it was given, and keeps the rows when the next page fails', async () => {
		const calls = fakeFetch(({ url }) =>
			url.includes('cursor=')
				? json({ error: { code: 'internal', message: 'no' } }, 500)
				: json({ items: [FILED], next_cursor: 'abc', counts: { filing: 1 } })
		);

		const log = new LogStore();
		await log.load();
		expect(log.hasMore).toBe(true);
		expect(log.counts).toEqual({ filing: 1 });
		await log.loadMore();

		expect(calls[1].url).toBe('/api/log?cursor=abc');
		// THE ROWS SURVIVE a failed next page.
		expect(log.moreError).not.toBe('');
		expect(log.rows.length).toBe(1);
		expect(log.error).toBe('');
	});
});
