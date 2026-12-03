import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import Reader from './Reader.svelte';
import {
	readableFile,
	type BookSource,
	type Layout,
	type Mark,
	type ReaderEngine,
	type Relocation,
	type Selected,
	type DragMode
} from './engine';
import { bookCSS, bookFontFaces, defaultLook, shade, textToken } from './look';
import { fakeFetch, json, type Call } from '#lib/fetch.testsupport.ts';
import { Bridge, readMessage, type PortLike } from './bridge';
import { SRC } from '#lib/sources.testsupport.ts';
import type { Track } from '#lib/player.svelte.ts';

const track = (format: string, id = format): Track => ({
	id,
	ordinal: 0,
	stream_url: `/api/media/${id}/stream`,
	start_seconds: 0,
	duration_seconds: 0,
	size_bytes: 10,
	format
});

/** The server: a book, its files, where the reader was, and their bookmarks. */
function serve(
	files: Track[],
	at = { kind: 'seconds', value: '0' },
	marks: unknown[] = [],
	highlights: unknown[] = []
) {
	// The highlights as the server holds them, so a save answers with the whole one.
	const live = [...highlights] as { id: string }[];
	const calls: Call[] = fakeFetch((call) => {
		const { url, method } = call;
		if (url === '/api/books/b1')
			return json({ id: 'b1', title: 'The Monster Men', format: 'ebook' });
		if (url === '/api/books/b1/tracks') return json({ tracks: files, chapters: [] });
		if (url === '/api/books/b1/position' && method === 'GET')
			return json({ ...at, seconds: 0, progress_pct: 0 });
		if (url === '/api/books/b1/position') return json({});
		if (url === '/api/account/reader')
			return json(method === 'PUT' ? call.body : { ...defaultLook, size: 110 });
		if (url === '/api/books/b1/bookmarks' && method === 'GET') return json({ bookmarks: marks });
		if (url === '/api/books/b1/bookmarks')
			return json({ id: `m${calls.length}`, created_at: 'now', ...(call.body as object) }, 201);
		if (url.startsWith('/api/books/b1/bookmarks/')) return json(null, 204);
		if (url === '/api/books/b1/highlights' && method === 'GET') return json({ highlights: live });
		if (url === '/api/books/b1/highlights') {
			const made = {
				id: `h${calls.length}`,
				mine: true,
				shared: false,
				...(call.body as object)
			};
			live.push(made);
			return json(made, 201);
		}
		if (url.startsWith('/api/books/b1/highlights/') && method === 'PUT') {
			const i = live.findIndex((x) => url.endsWith(`/${x.id}`));
			live[i] = { ...live[i], ...(call.body as object) };
			return json(live[i]);
		}
		if (url.startsWith('/api/books/b1/highlights/')) return json(null, 204);
		if (url === '/api/books/b1/finished') return json({ finished: method === 'POST' });
		if (url.endsWith('/stream')) return new Response(new Blob(['PK..']));
		return json({ error: { message: 'no' } }, 500);
	});
	return calls;
}

/**
 * An engine that draws nothing and moves when told. fixed: it draws a PDF —
 * its places are pages, and it zooms.
 */
function fakeEngine({ fixed = false } = {}) {
	const state = {
		openedAt: undefined as string | undefined,
		file: null as BookSource | null,
		moves: [] as string[],
		styles: [] as { css: string; layout: Layout }[],
		relocate: (_r: Relocation) => {},
		marks: [] as Mark[],
		cleared: 0,
		select: (_s: Selected | null) => {},
		press: (_value: string) => {},
		tap: (_across: number) => {},
		/** What a drag across the book does, and the reader's turn for a swipe. */
		drag: { mode: 'drag' as DragMode, turn: undefined as ((dir: 1 | -1) => void) | undefined },
		selectable: true,
		/** Where the spine is while two pages lie side by side; null for one. */
		spine: null as number | null
	};
	const engine: ReaderEngine = {
		async open(book, at) {
			state.file = book;
			state.openedAt = at;
			state.relocate(
				fixed
					? { kind: 'page', value: at ?? '1', fraction: 0.1, page: '12 of 300' }
					: { kind: 'cfi', value: at ?? 'epubcfi(/6/4!/4)', fraction: 0.1 }
			);
			return {
				title: 'The Monster Men (from the file)',
				toc: [
					{
						label: 'Part One',
						href: 'p1.xhtml',
						subitems: [{ label: 'Chapter 1', href: 'c1.xhtml' }]
					},
					{ label: 'Chapter 3', href: 'c3.xhtml' }
				],
				hasPages: fixed,
				fixed
			};
		},
		async next(animate) {
			state.moves.push(animate === false ? 'next, still' : 'next');
			state.relocate({
				kind: 'cfi',
				value: 'epubcfi(/6/8!/4/2)',
				fraction: 0.25,
				location: { current: 411, total: 9340 },
				page: '120',
				section: 'Chapter 3',
				sectionHref: 'c3.xhtml',
				excerpt: 'Carter woke to find himself damned.'
			});
		},
		async prev() {
			state.moves.push('prev');
		},
		async goTo(target) {
			state.moves.push(`goTo ${target}`);
		},
		onRelocate(cb) {
			state.relocate = cb;
		},
		style(css, layout) {
			state.styles.push({ css, layout });
		},
		async *search(query) {
			state.moves.push(`search ${query}`);
			yield { progress: 0.5 };
			yield {
				section: 'Chapter 3',
				hits: [
					{ at: 'epubcfi(/6/8!/4/2/1:4)', before: 'the ', match: 'Change', after: ' took him' }
				]
			};
			yield { progress: 1 };
		},
		clearSearch() {
			state.moves.push('clear');
		},
		onSelect(cb) {
			state.select = cb;
		},
		clearSelection() {
			state.cleared++;
		},
		mark(list) {
			state.marks = list;
		},
		onMarkPress(cb) {
			state.press = cb;
		},
		onTap(cb) {
			state.tap = cb;
		},
		dragMode(mode, turn) {
			state.drag = { mode, turn };
		},
		selectable(on) {
			state.selectable = on;
		},
		spine: () => state.spine,
		zoom: fixed
			? (how) => {
					state.moves.push(`zoom ${how}`);
				}
			: undefined,
		destroy() {}
	};
	return { state, factory: async () => engine };
}

beforeEach(() => vi.useFakeTimers({ shouldAdvanceTime: true }));
afterEach(() => {
	vi.useRealTimers();
	vi.unstubAllGlobals();
});

describe('the ebook reader', () => {
	it('opens the EPUB where the reader left it, and saves the place after a page turn', async () => {
		const calls = serve([track('mobi'), track('epub')], {
			kind: 'cfi',
			value: 'epubcfi(/6/6!/4/10)'
		});
		const { state, factory } = fakeEngine();
		render(Reader, { bookID: 'b1', engine: factory });

		await waitFor(() => expect(state.openedAt).toBe('epubcfi(/6/6!/4/10)'));
		expect(state.file).toEqual({ url: '/api/media/epub/stream', format: 'epub' });
		expect(screen.getByRole('heading', { name: 'The Monster Men' })).toBeInTheDocument();

		// Opening is not a move: nothing saved for the place they were already at.
		await vi.advanceTimersByTimeAsync(3000);
		expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(0);

		await fireEvent.keyDown(window, { key: 'ArrowRight' });
		expect(state.moves).toEqual(['next']);
		await waitFor(() =>
			expect(screen.getByText(/Location 412 of 9,340 · page 120 · 25%/)).toBeInTheDocument()
		);
		expect(screen.getByText('Chapter 3')).toBeInTheDocument();

		await vi.advanceTimersByTimeAsync(2500);
		const put = calls.find((c) => c.method === 'PUT');
		expect(put?.body).toMatchObject({
			kind: 'cfi',
			value: 'epubcfi(/6/8!/4/2)',
			progress_pct: 25,
			// Where that is in words, for the Continuing shelf.
			label: 'Chapter 3 · page 120'
		});
	});

	it('says so when a book has nothing it can open', async () => {
		serve([track('mp3')]);
		const { factory } = fakeEngine();
		render(Reader, { bookID: 'b1', engine: factory });
		expect(await screen.findByRole('alert')).toHaveTextContent(
			'This book has no file the reader opens.'
		);
	});

	it("does not offer one kind of reader's place to another: a PDF page opens an EPUB at its start", async () => {
		serve([track('epub')], { kind: 'page', value: '12.35' });
		const { state, factory } = fakeEngine();
		render(Reader, { bookID: 'b1', engine: factory });
		await waitFor(() => expect(state.file).not.toBeNull());
		expect(state.openedAt).toBeUndefined();
	});
});

describe('a PDF', () => {
	it('opens at its page, offers only the look that applies, and zooms when read scrolling', async () => {
		const calls = serve([track('pdf')], { kind: 'page', value: '12.35' }, [
			{ id: 'm1', kind: 'page', value: '12', label: '', fraction: 0.04, created_at: 'now' }
		]);
		const { state, factory } = fakeEngine({ fixed: true });
		render(Reader, { bookID: 'b1', engine: factory });

		await waitFor(() => expect(state.openedAt).toBe('12.35'));
		expect(state.file).toEqual({ url: '/api/media/pdf/stream', format: 'pdf' });
		expect(await screen.findByText(/page 12 of 300 · 10%/)).toBeInTheDocument();
		// Bookmarked at the top of page 12, and still on it lower down.
		await waitFor(() =>
			expect(screen.getByRole('button', { name: 'Bookmark this page' })).toHaveAttribute(
				'aria-pressed',
				'true'
			)
		);

		// A page at a time, the page fits the view: nothing to zoom.
		expect(screen.queryByRole('button', { name: 'Larger' })).not.toBeInTheDocument();
		await fireEvent.click(screen.getByRole('button', { name: 'Look' }));
		expect(screen.getByLabelText('Theme')).toBeInTheDocument();
		expect(screen.queryByLabelText('Typeface')).not.toBeInTheDocument();
		expect(screen.queryByLabelText('Line spacing')).not.toBeInTheDocument();
		expect(screen.getByText(/keeps the type and spacing it was printed with/)).toBeInTheDocument();
		// No host that can curl a page, so no such choice.
		expect(screen.queryByLabelText('Turning a page')).not.toBeInTheDocument();

		await fireEvent.change(screen.getByLabelText('Reading'), { target: { value: 'scrolled' } });
		await fireEvent.click(await screen.findByRole('button', { name: 'Larger' }));
		await fireEvent.click(screen.getByRole('button', { name: 'Fit the width' }));
		expect(state.moves).toEqual(expect.arrayContaining(['zoom in', 'zoom fit']));

		// A highlight on a PDF is kept as its page and the area covered.
		state.select({
			kind: 'page',
			value: '12:0.1000,0.2000,0.3000,0.0150',
			text: 'the sea',
			fraction: 0.04
		});
		await fireEvent.click(await screen.findByRole('button', { name: 'Highlight in yellow' }));
		await waitFor(() =>
			expect(
				calls.find((c) => c.url === '/api/books/b1/highlights' && c.method === 'POST')?.body
			).toMatchObject({ kind: 'page', value: '12:0.1000,0.2000,0.3000,0.0150', color: 'yellow' })
		);
	});
});

describe('the contents', () => {
	it("lists the book's contents, nested, marks where the reader is, and goes where picked", async () => {
		serve([track('epub')]);
		const { state, factory } = fakeEngine();
		render(Reader, { bookID: 'b1', engine: factory });
		await waitFor(() => expect(state.file).not.toBeNull());

		await fireEvent.keyDown(window, { key: 'ArrowRight' });
		await fireEvent.click(await screen.findByRole('button', { name: 'Contents' }));
		const contents = screen.getByRole('navigation', { name: 'Contents' });
		expect(contents.querySelectorAll('ol ol li')).toHaveLength(1);
		expect(screen.getByRole('button', { name: 'Chapter 3' })).toHaveAttribute(
			'aria-current',
			'location'
		);

		await fireEvent.click(screen.getByRole('button', { name: 'Chapter 1' }));
		expect(state.moves).toContain('goTo c1.xhtml');
	});
});

describe('searching the book', () => {
	it('lists each match with the words around it, by section, and goes to one', async () => {
		serve([track('epub')]);
		const { state, factory } = fakeEngine();
		render(Reader, { bookID: 'b1', engine: factory });
		await waitFor(() => expect(state.file).not.toBeNull());
		await fireEvent.keyDown(window, { key: 'ArrowRight' });

		await fireEvent.click(await screen.findByRole('button', { name: 'Search' }));
		await fireEvent.input(screen.getByLabelText('Search this book'), {
			target: { value: 'Change' }
		});
		await fireEvent.submit(screen.getByRole('search'));

		await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('1 match'));
		expect(state.moves).toEqual(expect.arrayContaining(['clear', 'search Change']));
		expect(screen.getByRole('heading', { name: 'Chapter 3' })).toBeInTheDocument();
		await fireEvent.click(screen.getByRole('button', { name: /the Change took him/ }));
		expect(state.moves).toContain('goTo epubcfi(/6/8!/4/2/1:4)');
	});
});

describe('bookmarks', () => {
	it('marks the page they are on, lists it in book order, goes there and takes it away', async () => {
		const calls = serve([track('epub')], undefined, [
			{
				id: 'late',
				kind: 'cfi',
				value: 'epubcfi(/6/30!/4)',
				label: 'Chapter 40',
				fraction: 0.8,
				created_at: 'then'
			}
		]);
		const { state, factory } = fakeEngine();
		render(Reader, { bookID: 'b1', engine: factory });
		const mark = await screen.findByRole('button', { name: 'Bookmark this page' });
		await waitFor(() => expect(mark).toBeEnabled());
		await fireEvent.keyDown(window, { key: 'ArrowRight' });
		await waitFor(() => expect(screen.getByText('Chapter 3')).toBeInTheDocument());
		expect(mark).toHaveAttribute('aria-pressed', 'false');
		await fireEvent.click(mark);
		await waitFor(() => expect(mark).toHaveAttribute('aria-pressed', 'true'));
		const made = calls.find((c) => c.url === '/api/books/b1/bookmarks' && c.method === 'POST');
		expect(made?.body).toEqual({
			kind: 'cfi',
			value: 'epubcfi(/6/8!/4/2)',
			label: 'Chapter 3',
			excerpt: 'Carter woke to find himself damned.',
			fraction: 0.25
		});

		await fireEvent.click(screen.getByRole('button', { name: 'Bookmarks' }));
		// In book order: the one just made, at 25%, before the one at 80%.
		const entries = screen.getAllByRole('button', { name: /^Chapter \d+/ });
		expect(entries).toHaveLength(2);
		expect(entries[0]).toHaveTextContent(/^Chapter 3\s*·\s*25%/);
		expect(entries[0]).toHaveTextContent('Carter woke to find himself damned.');
		expect(entries[1]).toHaveTextContent(/^Chapter 40\s*·\s*80%/);
		expect(entries[0]).toHaveAttribute('aria-current', 'location');

		await fireEvent.click(entries[1]);
		expect(state.moves).toContain('goTo epubcfi(/6/30!/4)');

		await fireEvent.click(
			screen.getByRole('button', { name: 'Remove the bookmark at Chapter 40' })
		);
		await waitFor(() => expect(screen.queryByRole('button', { name: /^Chapter 40/ })).toBeNull());
		expect(
			calls.some((c) => c.method === 'DELETE' && c.url === '/api/books/b1/bookmarks/late')
		).toBe(true);

		// Pressed again on a marked page, Bookmark takes it away.
		await fireEvent.click(mark);
		await waitFor(() => expect(mark).toHaveAttribute('aria-pressed', 'false'));
		expect(screen.getByText(/No bookmarks in this book yet/)).toBeInTheDocument();
	});
});

describe('highlights and notes', () => {
	const at = 'epubcfi(/6/8!/4/2,/1:0,/1:11)';

	it('highlights a selection, writes and shares its note, lists it, and takes it away', async () => {
		const calls = serve([track('epub')]);
		const { state, factory } = fakeEngine();
		render(Reader, { bookID: 'b1', engine: factory });
		const mark = await screen.findByRole('button', { name: 'Bookmark this page' });
		await waitFor(() => expect(mark).toBeEnabled());

		state.select({
			kind: 'cfi',
			value: at,
			text: 'Carter woke',
			section: 'Chapter 3',
			fraction: 0.25
		});
		await fireEvent.click(await screen.findByRole('button', { name: 'Highlight in green' }));
		await waitFor(() => expect(state.marks).toEqual([{ value: at, color: 'green' }]));
		const made = calls.find((c) => c.url === '/api/books/b1/highlights' && c.method === 'POST');
		expect(made?.body).toEqual({
			kind: 'cfi',
			value: at,
			color: 'green',
			excerpt: 'Carter woke',
			section: 'Chapter 3',
			fraction: 0.25
		});
		expect(state.cleared).toBe(1);
		expect(screen.queryByRole('button', { name: 'Highlight in green' })).toBeNull();

		// Pressed on the page, it opens below it for a note.
		state.press(at);
		await fireEvent.input(await screen.findByLabelText('Your note'), {
			target: { value: 'The Change.' }
		});
		await fireEvent.click(screen.getByLabelText('Share with other readers of this book'));
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));
		await waitFor(() => expect(screen.queryByLabelText('Your note')).toBeNull());
		const put = calls.find((c) => c.method === 'PUT' && c.url.includes('/highlights/'));
		expect(put?.body).toEqual({ note: 'The Change.', color: 'green', shared: true });

		await fireEvent.click(screen.getByRole('button', { name: 'Notes' }));
		const entry = screen.getByRole('button', { name: /Carter woke/ });
		expect(entry).toHaveTextContent('The Change.');
		expect(entry).toHaveTextContent('Shared');
		expect(screen.getByRole('link', { name: 'Download as Markdown' })).toHaveAttribute(
			'href',
			'/api/books/b1/notes.md'
		);

		await fireEvent.click(entry);
		expect(state.moves).toContain(`goTo ${at}`);
		await fireEvent.click(await screen.findByRole('button', { name: 'Remove highlight' }));
		await waitFor(() => expect(state.marks).toEqual([]));
		expect(calls.some((c) => c.method === 'DELETE' && c.url.includes('/highlights/'))).toBe(true);
		expect(screen.getByText(/No highlights in this book yet/)).toBeInTheDocument();
	});

	it("shows another reader's shared note without letting it be changed", async () => {
		serve([track('epub')], undefined, undefined, [
			{
				id: 'sam1',
				kind: 'cfi',
				value: at,
				color: 'pink',
				shared: true,
				mine: false,
				by: 'Sam',
				note: 'Book club: discuss this.',
				excerpt: 'Carter woke'
			}
		]);
		const { state, factory } = fakeEngine();
		render(Reader, { bookID: 'b1', engine: factory });
		await waitFor(() => expect(state.marks).toEqual([{ value: at, color: 'pink' }]));

		state.press(at);
		expect(await screen.findByText('Book club: discuss this.')).toBeInTheDocument();
		expect(screen.getByText('Shared by Sam')).toBeInTheDocument();
		expect(screen.queryByLabelText('Your note')).toBeNull();
		expect(screen.queryByRole('button', { name: 'Remove highlight' })).toBeNull();
	});
});

describe("the reader's look", () => {
	it('draws the book their saved way, and saves a new choice', async () => {
		const calls = serve([track('epub')]);
		const { state, factory } = fakeEngine();
		render(Reader, { bookID: 'b1', engine: factory });
		await waitFor(() => expect(state.styles.length).toBeGreaterThan(0));
		expect(state.styles.at(-1)?.css).toContain('font-size: 110%');
		expect(state.styles.at(-1)?.layout).toEqual({ flow: 'paginated', lineWidth: 800, gap: 4 });

		await fireEvent.keyDown(window, { key: 'ArrowRight' });
		await fireEvent.click(await screen.findByRole('button', { name: 'Look' }));
		await fireEvent.change(screen.getByLabelText('Typeface'), { target: { value: 'literata' } });
		await fireEvent.change(screen.getByLabelText('Reading'), { target: { value: 'scrolled' } });
		await waitFor(() => expect(state.styles.at(-1)?.css).toContain("'Literata'"));
		expect(state.styles.at(-1)?.layout.flow).toBe('scrolled');

		await vi.advanceTimersByTimeAsync(700);
		const saved = calls.filter((c) => c.url === '/api/account/reader' && c.method === 'PUT');
		expect(saved).toHaveLength(1);
		expect(saved[0].body).toMatchObject({ font: 'literata', flow: 'scrolled', size: 110 });
	});
});

describe("a book's stylesheet", () => {
	const ground = { scheme: 'light' as const, page: '#f5f1e8', text: '#14171a', link: '#b76263' };

	it('reads in Atkinson Hyperlegible, a little spaced, from the left edge, unless chosen otherwise', () => {
		const css = bookCSS(defaultLook, ground, '@font-face{}');
		expect(css.startsWith('@namespace epub')).toBe(true);
		expect(css).toContain("font-family: 'Atkinson Hyperlegible Next'");
		expect(css).toContain('@font-face{}');
		expect(css).toContain('letter-spacing: 0.03em !important');
		expect(css).not.toContain('word-spacing');
		expect(css).toContain('text-align: start !important');
		expect(css).not.toContain('hyphens');
		expect(css).toContain('background: #f5f1e8');
		expect(css).toContain('color-scheme: light');
	});

	it("keeps the publisher's type, spacing and centred lines when asked to", () => {
		const css = bookCSS(
			{
				...defaultLook,
				font: 'book',
				letter_spacing: 'book',
				word_spacing: 'wider',
				align: 'justify'
			},
			ground,
			'@font-face{}'
		);
		expect(css).not.toContain('font-family');
		expect(css).not.toContain('@font-face');
		expect(css).not.toContain('letter-spacing');
		expect(css).toContain('word-spacing: 0.12em !important');
		expect(css).toContain('text-align: justify !important');
		expect(css).toContain('hyphens: auto !important');
		expect(css).toMatch(/:not\(\[align\], [^)]*center/);
	});

	it('draws dark in the softer text, and the brightest only for high contrast', () => {
		expect(textToken(defaultLook, 'dark')).toBe('--fs-text-secondary');
		expect(textToken({ ...defaultLook, theme: 'contrast' }, 'dark')).toBe('--fs-text-primary');
		expect(textToken(defaultLook, 'light')).toBe('--fs-text-primary');
		expect(shade({ ...defaultLook, theme: 'contrast' }, false)).toBe('dark');
		expect(shade(defaultLook, false)).toBe('light');
	});

	it("brings the app's and the reader's faces into the book with urls a blob page can reach", () => {
		const css = ['lib/fonts.css', 'lib/reader-fonts.css']
			.map((f) => readFileSync(join(SRC, f), 'utf8'))
			.join('\n');
		const faces = bookFontFaces('https://librarian.example', css);
		for (const family of ['Inter', 'Atkinson Hyperlegible Next', 'Lexend', 'Literata']) {
			expect(faces).toContain(`font-family: '${family}'`);
		}
		const urls = [...faces.matchAll(/url\('([^']+)'\)/g)].map((m) => m[1]);
		expect(urls.length).toBeGreaterThan(30);
		// A face whose file is missing would stay relative, and draw in the fallback.
		for (const u of urls) expect(u).toMatch(/^https:\/\/librarian\.example\//);
	});
});

describe('which file is read', () => {
	it('prefers EPUB, then AZW3, then MOBI, then PDF', () => {
		expect(readableFile([track('pdf'), track('mobi'), track('azw3')])?.format).toBe('azw3');
		expect(readableFile([track('pdf'), track('epub')])?.format).toBe('epub');
		expect(readableFile([track('pdf')])?.format).toBe('pdf');
		expect(readableFile([{ ...track(''), format: undefined }])).toBeNull();
	});
});

describe('the end of the book', () => {
	it('offers Mark as read on the last page, saves the book as read through, and takes it back', async () => {
		const calls = serve([track('epub')]);
		const { state, factory } = fakeEngine();
		render(Reader, { bookID: 'b1', engine: factory });
		await waitFor(() => expect(state.file).not.toBeNull());
		// Not before the end.
		expect(screen.queryByRole('button', { name: 'Mark as read' })).not.toBeInTheDocument();

		state.relocate({ kind: 'cfi', value: 'epubcfi(/6/40!/4)', fraction: 0.99, atEnd: true });
		await fireEvent.click(await screen.findByRole('button', { name: 'Mark as read' }));

		await waitFor(() => expect(screen.getByText('Marked as read.')).toBeInTheDocument());
		const put = calls.findLast((c) => c.method === 'PUT' && c.url === '/api/books/b1/position');
		const post = calls.findIndex((c) => c.method === 'POST' && c.url === '/api/books/b1/finished');
		// The place first, as the whole book read, so Continuing lets it go.
		expect(put?.body).toMatchObject({ value: 'epubcfi(/6/40!/4)', progress_pct: 100 });
		expect(calls.indexOf(put!)).toBeLessThan(post);

		await fireEvent.click(screen.getByRole('button', { name: 'Undo' }));
		await waitFor(() =>
			expect(calls.some((c) => c.method === 'DELETE' && c.url === '/api/books/b1/finished')).toBe(
				true
			)
		);
		expect(await screen.findByRole('button', { name: 'Mark as read' })).toBeInTheDocument();
		expect(screen.queryByText('Marked as read.')).not.toBeInTheDocument();
	});

	it('does not offer it on a book already read', async () => {
		serve([track('epub')]);
		vi.mocked(fetch).mockImplementationOnce(async () =>
			json({ id: 'b1', title: 'The Monster Men', format: 'ebook', finished: true })
		);
		const { state, factory } = fakeEngine();
		render(Reader, { bookID: 'b1', engine: factory });
		await waitFor(() => expect(state.file).not.toBeNull());
		state.relocate({ kind: 'cfi', value: 'epubcfi(/6/40!/4)', fraction: 0.99, atEnd: true });
		await waitFor(() => expect(screen.getByText(/99%/)).toBeInTheDocument());
		expect(screen.queryByRole('button', { name: 'Mark as read' })).not.toBeInTheDocument();
	});
});

describe('hosted by another app', () => {
	// The Android client's WebView: the reader asks the host, never the
	// server, tells it where it is, and turns when told — without the slide,
	// for a page curl the host draws, saying when the new page is drawn.
	it('reads through the host, reports where it is, and turns still when asked', async () => {
		const fetched = fakeFetch(() => json({ error: { message: 'no' } }, 500));
		const ch = new MessageChannel();
		const heard: { type: string; [k: string]: unknown }[] = [];
		// The host: the server's answers, from wherever it keeps them.
		const answers: Record<string, unknown> = {
			'GET /api/books/b1': { id: 'b1', title: 'The Monster Men', format: 'ebook' },
			'GET /api/books/b1/tracks': { tracks: [], chapters: [] },
			'GET /api/books/b1/position': { kind: 'cfi', value: 'epubcfi(/6/6!/4/10)' },
			'GET /api/account/reader': defaultLook,
			'GET /api/books/b1/bookmarks': { bookmarks: [] },
			'GET /api/books/b1/highlights': { highlights: [] },
			'PUT /api/books/b1/position': {}
		};
		ch.port1.onmessage = (e) => {
			// JSON text, as an Android host receives it (bridge.ts).
			const m = readMessage<{ type: string; [k: string]: unknown }>(e.data);
			if (!m) return;
			heard.push(m);
			if (m.type === 'request')
				ch.port1.postMessage({
					type: 'response',
					id: m.id,
					status: 200,
					body: answers[`${m.method} ${m.path}`]
				});
		};
		const bridge = new Bridge(ch.port2 as PortLike);
		const { state, factory } = fakeEngine();
		render(Reader, {
			bookID: 'b1',
			engine: factory,
			bridge,
			// The host's offline copy: there is no file on the server's list.
			source: { url: 'https://appassets.androidplatform.net/b1.epub', format: 'epub' },
			curl: true
		});

		await waitFor(() => expect(state.openedAt).toBe('epubcfi(/6/6!/4/10)'));
		expect(state.file?.url).toBe('https://appassets.androidplatform.net/b1.epub');
		await vi.waitFor(() => expect(heard.some((m) => m.type === 'opened')).toBe(true));
		expect(heard.find((m) => m.type === 'opened')).toMatchObject({
			title: 'The Monster Men',
			fixed: false
		});
		expect(heard.find((m) => m.type === 'relocate')).toMatchObject({
			relocation: { value: 'epubcfi(/6/6!/4/10)' }
		});

		// One page: the host is told there is no spine, once.
		const spreads = () => heard.filter((m) => m.type === 'spread');
		expect(spreads()).toEqual([{ type: 'spread', spine: null }]);
		// Laid out as a spread after the turn: where its spine is, so the
		// host's curl turns one page of the two.
		state.spine = 0.5;
		ch.port1.postMessage({ type: 'turn', dir: 1, animate: false });
		await vi.waitFor(() => expect(heard.some((m) => m.type === 'drawn')).toBe(true));
		expect(state.moves).toContain('next, still');
		expect(spreads()).toEqual([
			{ type: 'spread', spine: null },
			{ type: 'spread', spine: 0.5 }
		]);

		// The place is the host's to keep, and to queue while offline.
		await vi.advanceTimersByTimeAsync(2500);
		await vi.waitFor(() =>
			expect(heard.find((m) => m.type === 'request' && m.method === 'PUT')).toMatchObject({
				path: '/api/books/b1/position',
				body: { kind: 'cfi', value: 'epubcfi(/6/8!/4/2)', label: 'Chapter 3 · page 120' }
			})
		);
		expect(fetched).toHaveLength(0);

		// Hosted, there are no arrows: a swipe or a tap at the edge turns.
		expect(screen.queryByRole('button', { name: 'Next page' })).not.toBeInTheDocument();
		// Reading on a touch screen: nothing to select, and
		// with the curl on a swipe is the host's to draw.
		await vi.waitFor(() => expect(state.drag.mode).toBe('turn'));
		expect(state.selectable).toBe(false);
		// …and the host may take a drag across the page, for a curl that
		// follows the finger.
		const hostDrags = () => heard.filter((m) => m.type === 'gestures').at(-1);
		await vi.waitFor(() => expect(hostDrags()).toEqual({ type: 'gestures', host: true }));
		const root = document.querySelector('.reader') as HTMLElement;
		const faded = () => root.classList.contains('faded');
		// The toolbar fades by itself.
		await vi.advanceTimersByTimeAsync(3000);
		await vi.waitFor(() => expect(faded()).toBe(true));
		// Faded, a tap at the edge is the host's turn, and so is a swipe.
		const before = state.moves.length;
		const turns = () => heard.filter((m) => m.type === 'turn').length;
		state.tap(0.9);
		await vi.waitFor(() => expect(heard).toContainEqual({ type: 'turn', dir: 1 }));
		state.drag.turn?.(-1);
		await vi.waitFor(() => expect(heard).toContainEqual({ type: 'turn', dir: -1 }));
		expect(state.moves).toHaveLength(before);
		// A tap in the middle brings the toolbar back; showing, a tap hides
		// it and turns nothing.
		state.tap(0.5);
		await vi.waitFor(() => expect(faded()).toBe(false));
		const turned = turns();
		state.tap(0.9);
		await vi.waitFor(() => expect(faded()).toBe(true));
		expect(turns()).toBe(turned);

		// The highlighter: text can be selected, and nothing turns the page.
		await fireEvent.click(screen.getByRole('button', { name: 'Highlight' }));
		await vi.waitFor(() => expect(state.drag.mode).toBe('select'));
		expect(state.selectable).toBe(true);
		await vi.waitFor(() => expect(hostDrags()).toEqual({ type: 'gestures', host: false }));
		expect(faded()).toBe(false);
		state.tap(0.9);
		// Selected, the words are copied through the host, whose clipboard
		// a WebView's own may not be.
		state.select({ kind: 'cfi', value: 'epubcfi(/6/8!/4/2/1:0)', text: 'Carter woke' });
		await fireEvent.click(await screen.findByRole('button', { name: 'Copy' }));
		await vi.waitFor(() => expect(heard).toContainEqual({ type: 'copy', text: 'Carter woke' }));
		expect(turns()).toBe(turned);
		// Done: back to reading.
		await fireEvent.click(screen.getByRole('button', { name: 'Done' }));
		await vi.waitFor(() => expect(state.drag.mode).toBe('turn'));
		expect(state.selectable).toBe(false);
		await vi.waitFor(() => expect(hostDrags()).toEqual({ type: 'gestures', host: true }));

		// The page curl is the host's, chosen here with the rest of the look.
		await fireEvent.click(screen.getByRole('button', { name: 'Look' }));
		const turning = screen.getByLabelText('Turning a page') as HTMLSelectElement;
		expect(turning.value).toBe('curl');
		await fireEvent.change(turning, { target: { value: 'slide' } });
		await vi.waitFor(() => expect(heard).toContainEqual({ type: 'curl', on: false }));
		// …and with it off, the swipe is the engine's own drag again, and a
		// tap at the edge, once the toolbar has gone, turns with its slide.
		await vi.waitFor(() => expect(state.drag.mode).toBe('drag'));
		expect(hostDrags()).toEqual({ type: 'gestures', host: false });
		await fireEvent.click(screen.getByRole('button', { name: 'Look' }));
		state.tap(0.9);
		await vi.waitFor(() => expect(faded()).toBe(true));
		state.tap(0.9);
		await vi.waitFor(() => expect(state.moves).toHaveLength(before + 1));
		expect(state.moves.at(-1)).toBe('next');

		// The way back is the host's: the book's page is in the app, not here.
		await fireEvent.click(screen.getByRole('button', { name: 'Back to the book' }));
		await vi.waitFor(() => expect(heard).toContainEqual({ type: 'close' }));
		bridge.close();
		ch.port1.close();
	});
});
