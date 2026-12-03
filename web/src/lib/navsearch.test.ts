import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const stub = vi.hoisted(() => ({ goto: vi.fn() }));
vi.mock('$app/navigation', () => ({
	goto: (u: string) => stub.goto(u),
	afterNavigate: () => {}
}));

import NavSearch from './NavSearch.svelte';
import { navOptions, type SeriesHit, type ShelfHit } from './navsearch.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

// The navbar's search: the shelf's books, their authors and their series as
// you type, and Enter opens the chosen row or the first.

const shelf = (over: Partial<ShelfHit> = {}): ShelfHit => ({
	edition_id: 'e1',
	work_id: 'w1',
	format: 'audiobook',
	title: 'The Monster Men',
	authors: ['Edgar Rice Burroughs'],
	narrators: ['Jack Garrett'],
	...over
});

const series = (over: Partial<SeriesHit> = {}): SeriesHit => ({
	id: 's1',
	name: 'The Monster Men',
	books: 3,
	person_id: 'p1',
	author_name: 'Edgar Rice Burroughs',
	...over
});

beforeEach(() => {
	fakeFetch(({ url }) => {
		if (url.startsWith('/api/search')) return json({ items: [shelf()] });
		if (url.startsWith('/api/authors'))
			return json({ items: [{ id: 'p1', name: 'Edgar Rice Burroughs' }] });
		if (url.startsWith('/api/series')) return json({ items: [series()] });
		return json({});
	});
});

afterEach(() => {
	vi.unstubAllGlobals();
	stub.goto.mockReset();
});

describe('the dropdown rows', () => {
	it('send a book, an author, a narrator and a series each to its own page', () => {
		const opts = navOptions('the monster men', {
			shelf: [shelf()],
			authors: [{ id: 'p1', name: 'Edgar Rice Burroughs', sort_name: 'burroughs, edgar rice' }],
			narrators: [{ id: 'p2', name: 'Jack Garrett', sort_name: 'garrett, jack' }],
			series: [series(), series({ id: 's2', name: 'Unclaimed', person_id: '' })]
		});
		expect(opts.map((o) => [o.group, o.href])).toEqual([
			['shelf', '/books/e1'],
			['authors', '/library/authors/p1'],
			['narrators', '/library/narrators/p2'],
			['series', '/library/series/s1'],
			['series', '/library/series/s2']
		]);
	});

	// What a search of works cannot find: a collection by its own title, an
	// audiobook by who reads it.
	it('name the narrator only when the words found them', () => {
		const none = { authors: [], series: [] };
		const byNarrator = navOptions('garrett', { ...none, shelf: [shelf()] });
		expect(byNarrator[0]).toMatchObject({
			group: 'shelf',
			label: 'The Monster Men',
			href: '/books/e1',
			detail: 'Audiobook · Edgar Rice Burroughs · read by Jack Garrett'
		});
		const byTitle = navOptions('the monster men', { ...none, shelf: [shelf()] });
		expect(byTitle[0].detail).toBe('Audiobook · Edgar Rice Burroughs');
	});
});

describe('the navbar search', () => {
	it('lists the shelf’s matches as you type, grouped', async () => {
		render(NavSearch);
		const box = screen.getByRole('combobox', { name: /Search/ });
		await fireEvent.input(box, { target: { value: 'the monster men' } });
		const list = await screen.findByRole('listbox');
		await waitFor(() => expect(within(list).getByText('Series')).toBeInTheDocument());
		expect(within(list).getByText('On your shelf')).toBeInTheDocument();
		expect(within(list).getByText('Authors')).toBeInTheDocument();
		expect(box).toHaveAttribute('aria-expanded', 'true');
	});

	it('shows the rows’ outline while the first answer is on its way', async () => {
		render(NavSearch);
		const box = screen.getByRole('combobox', { name: /Search/ });
		await fireEvent.input(box, { target: { value: 'the monster men' } });
		const waiting = screen.getByRole('list', { name: 'Searching your library' });
		expect(waiting).toHaveAttribute('aria-busy', 'true');
		await screen.findByRole('listbox');
		expect(screen.queryByRole('list', { name: 'Searching your library' })).not.toBeInTheDocument();
	});

	it('keeps the last answer, marked as busy, while a newer one is asked', async () => {
		render(NavSearch);
		const box = screen.getByRole('combobox', { name: /Search/ });
		await fireEvent.input(box, { target: { value: 'the monster men' } });
		const list = await screen.findByRole('listbox');
		await waitFor(() => expect(list).toHaveAttribute('aria-busy', 'false'));
		await fireEvent.input(box, { target: { value: 'the monster men h' } });
		expect(screen.getByRole('listbox')).toHaveAttribute('aria-busy', 'true');
		expect(screen.getByRole('status')).toHaveTextContent('Searching…');
		await waitFor(() => expect(screen.queryByRole('status')).not.toBeInTheDocument());
		expect(screen.getByRole('listbox')).toHaveAttribute('aria-busy', 'false');
	});

	it('shows each section as its lookup answers, without waiting for the slowest', async () => {
		let answerSeries: () => void = () => {};
		const slow = new Promise<void>((resolve) => (answerSeries = resolve));
		fakeFetch(async ({ url }) => {
			if (url.startsWith('/api/search')) return json({ items: [shelf()] });
			if (url.startsWith('/api/series')) {
				await slow;
				return json({ items: [series()] });
			}
			return json({ items: [] });
		});
		render(NavSearch);
		const box = screen.getByRole('combobox', { name: /Search/ });
		await fireEvent.input(box, { target: { value: 'the monster men' } });
		const list = await screen.findByRole('listbox');
		await waitFor(() => expect(within(list).getByText('On your shelf')).toBeInTheDocument());
		expect(within(list).queryByText('Series')).not.toBeInTheDocument();
		expect(list).toHaveAttribute('aria-busy', 'true');
		expect(list).not.toHaveClass('stale');
		expect(screen.getByRole('status')).toHaveTextContent('Searching…');

		answerSeries();
		await waitFor(() =>
			expect(within(screen.getByRole('listbox')).getByText('Series')).toBeInTheDocument()
		);
		expect(screen.queryByRole('status')).not.toBeInTheDocument();
		expect(screen.getByRole('listbox')).toHaveAttribute('aria-busy', 'false');
	});

	// An ask typed past is ended, so the server stops working on it.
	it('cancels the requests of words the reader has typed past', async () => {
		const asked: { url: string; signal: AbortSignal }[] = [];
		fakeFetch(({ url }, init) => {
			const signal = init!.signal!;
			asked.push({ url, signal });
			// Never answers on its own: only an abort ends it.
			return new Promise<Response>((_, reject) =>
				signal.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')))
			);
		});
		render(NavSearch);
		const box = screen.getByRole('combobox', { name: /Search/ });
		await fireEvent.input(box, { target: { value: 'the monster men' } });
		await waitFor(() => expect(asked).toHaveLength(4));
		expect(asked.some((a) => a.signal.aborted)).toBe(false);

		await fireEvent.input(box, { target: { value: 'the monster men h' } });
		expect(asked.slice(0, 4).every((a) => a.signal.aborted)).toBe(true);
		await waitFor(() => expect(asked).toHaveLength(8));
		expect(asked.slice(4).some((a) => a.signal.aborted)).toBe(false);
	});

	it('opens the first row on Enter when none is chosen', async () => {
		render(NavSearch);
		const box = screen.getByRole('combobox', { name: /Search/ });
		await fireEvent.input(box, { target: { value: 'the monster men' } });
		await screen.findByRole('listbox');
		await fireEvent.keyDown(box, { key: 'Enter' });
		expect(stub.goto).toHaveBeenCalledWith('/books/e1');
	});

	it('goes to the row the arrows chose on Enter, and closes on Escape', async () => {
		render(NavSearch);
		const box = screen.getByRole('combobox', { name: /Search/ });
		await fireEvent.input(box, { target: { value: 'the monster men' } });
		await screen.findByRole('listbox');
		await waitFor(() => expect(screen.getAllByRole('option').length).toBe(3));
		await fireEvent.keyDown(box, { key: 'ArrowDown' });
		await fireEvent.keyDown(box, { key: 'ArrowDown' });
		const second = screen.getAllByRole('option')[1];
		expect(second).toHaveAttribute('aria-selected', 'true');
		expect(box).toHaveAttribute('aria-activedescendant', second.id);
		await fireEvent.keyDown(box, { key: 'Enter' });
		expect(stub.goto).toHaveBeenCalledWith('/library/authors/p1');

		await fireEvent.input(box, { target: { value: 'the monster men' } });
		await screen.findByRole('listbox');
		await fireEvent.keyDown(box, { key: 'Escape' });
		expect(screen.queryByRole('listbox')).not.toBeInTheDocument();
	});
});
