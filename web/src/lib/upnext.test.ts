import { render, screen } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { session } from './session.svelte';
import UpNextShelf from './UpNextShelf.svelte';
import { asCatalogueBook, type UpNextItem } from './upnext.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';
import { admin } from '#lib/session.testsupport.ts';

// Up next: the next book in each series being read through. On the shelf it
// is the ordinary card; not here, it is the catalogue's card, saying so.

function item(over: Partial<UpNextItem> = {}): UpNextItem {
	return {
		series: { id: 's1', name: 'Tarzan' },
		position: '3',
		work_id: 'w3',
		title: 'The Beasts of Tarzan',
		last_read_at: '2026-09-29T00:00:00Z',
		...over
	};
}

function serve(items: UpNextItem[]) {
	return fakeFetch(() => json({ items }));
}

beforeEach(() => {
	session.user = admin();
});

afterEach(() => {
	vi.unstubAllGlobals();
	session.user = null;
});

describe('Up next', () => {
	it('shows the next book of each series, with the series above it', async () => {
		const calls = serve([
			item(),
			item({
				series: { id: 's2', name: 'Barsoom' },
				position: '2',
				work_id: 'w2',
				title: 'The Gods of Mars',
				book: { id: 'e2', library_id: 'l1', title: 'The Gods of Mars', format: 'ebook' }
			})
		]);
		render(UpNextShelf, { libraryID: 'l1' });

		expect(await screen.findByRole('heading', { name: 'Up next' })).toBeTruthy();
		expect(calls[0].url).toContain('/api/up-next?library_id=l1');
		expect(screen.getByText(/^Tarzan/)).toBeTruthy();
		expect(screen.getByText(/Barsoom/)).toBeTruthy();
		// On the shelf: its own page. Not here: the card says so.
		const held = screen.getAllByRole('link').find((a) => a.getAttribute('href') === '/books/e2');
		expect(held).toBeTruthy();
		expect(screen.getByText('Not in your library')).toBeTruthy();
	});

	it('draws a book that is not here as not here, with no control on it', async () => {
		serve([item()]);
		render(UpNextShelf, { libraryID: 'l1' });
		await screen.findByRole('heading', { name: 'Up next' });
		expect(screen.getByText('Not in your library')).toBeTruthy();
		expect(screen.queryByRole('button')).toBeNull();
		expect(asCatalogueBook(item()).state).toBe('not_here');
	});

	it('draws a gap in the series as not here, with its own cover', async () => {
		serve([item({ work_id: '', cover_url: '/api/assets/a9' })]);
		render(UpNextShelf, { libraryID: 'l1' });
		await screen.findByRole('heading', { name: 'Up next' });
		expect(screen.getByText('Not in your library')).toBeTruthy();
		expect(screen.queryAllByRole('link')).toHaveLength(0);
		expect(asCatalogueBook(item({ work_id: '', cover_url: '/api/assets/a9' })).cover).toBe(
			'/api/assets/a9'
		);
	});

	it('draws nothing when no series is being read', async () => {
		serve([]);
		render(UpNextShelf, { libraryID: 'l1' });
		await new Promise((r) => setTimeout(r, 0));
		expect(screen.queryByRole('heading', { name: 'Up next' })).toBeNull();
	});
});
