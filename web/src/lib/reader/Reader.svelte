<script lang="ts">
	import { onMount, untrack } from 'svelte';
	import { api, messageFor } from '#lib/api.ts';
	import { painted, type Bridge, type HostMessage, type Transport } from './bridge';
	import type { Book, ReadingState } from '#lib/catalogue.svelte.ts';
	import type { Track } from '#lib/player.svelte.ts';
	import { putPosition, type Position } from '#lib/position.ts';
	import { copyText } from '#lib/clipboard.ts';
	import ProgressBar from '#lib/ProgressBar.svelte';
	import { bookHref } from '#lib/links.ts';
	import Icon, { type IconName } from '#lib/Icon.svelte';
	import Contents from './Contents.svelte';
	import Search from './Search.svelte';
	import Bookmarks from './Bookmarks.svelte';
	import HighlightBar from './HighlightBar.svelte';
	import Notes from './Notes.svelte';
	import {
		inBookOrder,
		samePlace,
		type Bookmark,
		type Highlight,
		type HighlightChange
	} from './marks';
	import LookPanel from './Look.svelte';
	import {
		LAYOUT,
		bookCSS,
		bookFontFaces,
		defaultLook,
		shade,
		textToken,
		type Ground,
		type Look
	} from './look';
	import {
		Unreadable,
		engineFor,
		type BookSource,
		placeKind,
		placeLabel,
		readableFile,
		through,
		type DragMode,
		type EngineFactory,
		type HighlightColor,
		type Selected,
		type ReaderEngine,
		type Relocation,
		type TocItem
	} from './engine';

	// THE EBOOK READER: the book, a page at a time, opened where the
	// reader left it and kept there. The engine draws — foliate-js an EPUB,
	// PDF.js a PDF (engineFor); this keeps the place, takes the keys, and says
	// where in the book they are. A test hands in its own engine.
	//
	// Hosted (bridge.ts, ?embed), every request goes to the host rather than
	// the server, and the host hears where the reader is and can turn the page.
	let {
		bookID,
		engine,
		bridge,
		source,
		curl
	}: {
		bookID: string;
		engine?: EngineFactory;
		/** The host this reader is embedded in, when it is. */
		bridge?: Bridge;
		/** The book's file as the host handed it over: its offline copy. */
		source?: BookSource;
		/** Whether the host curls the page; undefined when no host can. */
		curl?: boolean;
	} = $props();
	/**
	 * On a touch screen — hosted in the app, or a phone's browser — the
	 * reader has a reading mode and a highlighter mode, so
	 * a touch means one thing: the toolbar fades away, a tap at either edge
	 * or a swipe turns the page, a tap in the middle brings the toolbar
	 * back, and text is selected only once the highlighter is on. With a
	 * mouse the toolbar stays and the text can always be selected.
	 */
	const touch =
		!!untrack(() => bridge) || (window.matchMedia?.('(pointer: coarse)').matches ?? false);
	/** The toolbar, shown until it fades: three seconds after it was last wanted. */
	let chrome = $state(true);
	let chromeTimer: ReturnType<typeof setTimeout> | undefined;
	const CHROME_MS = 3000;
	function showChrome() {
		chrome = true;
		clearTimeout(chromeTimer);
		chromeTimer = setTimeout(() => (chrome = false), CHROME_MS);
	}
	function hideChrome() {
		clearTimeout(chromeTimer);
		chrome = false;
	}
	/** Selecting text to highlight: page turns are off until Done. */
	let highlighting = $state(false);
	function startHighlighting() {
		highlighting = true;
		panel = null;
		clearTimeout(chromeTimer);
	}
	function stopHighlighting() {
		highlighting = false;
		reader?.clearSelection();
		selected = null;
		showChrome();
	}
	/** What was copied, said for a moment. */
	let copied = $state(false);
	let copiedTimer: ReturnType<typeof setTimeout> | undefined;
	async function copySelection() {
		const text = selected?.text;
		if (!text) return;
		// Hosted, the app's clipboard; in a browser, its own, and where that
		// is refused the words stay selected to copy another way.
		if (bridge) bridge.send({ type: 'copy', text });
		else if (!(await copyText(text))) return;
		copied = true;
		clearTimeout(copiedTimer);
		copiedTimer = setTimeout(() => (copied = false), 2000);
	}

	/** The host's page curl as last chosen here; the host keeps it. */
	let curling = $state<boolean | undefined>(untrack(() => curl));
	/** The spine last told to the host; undefined before the first. Not state: nothing draws it. */
	let spineSent: number | null | undefined;
	function chooseCurl(on: boolean) {
		curling = on;
		bridge?.send({ type: 'curl', on });
	}
	/** Where the reader's requests go: the host when hosted, else the server. */
	const via: Transport = $derived(bridge ?? api);

	let page = $state<HTMLElement>();
	let title = $state('');
	let here = $state<Relocation | null>(null);
	let loading = $state(true);
	let error = $state('');
	let toc = $state<TocItem[]>([]);
	/**
	 * The panel beside the book, on the right under the buttons that open it:
	 * each button is its own panel's tab, so the panel carries no second set.
	 */
	type Panel = 'look' | 'contents' | 'bookmarks' | 'notes' | 'search';
	let panel = $state<Panel | null>(null);
	const PANELS: { id: Panel; label: string; icon: IconName }[] = [
		{ id: 'look', label: 'Look', icon: 'look' },
		{ id: 'contents', label: 'Contents', icon: 'contents' },
		{ id: 'bookmarks', label: 'Bookmarks', icon: 'bookmarks' },
		{ id: 'notes', label: 'Notes', icon: 'notes' },
		{ id: 'search', label: 'Search', icon: 'search' }
	];
	/** A PDF read scrolling is drawn larger or smaller; read a page at a time, it fits the page. */
	const ZOOMS: { how: 'out' | 'fit' | 'in'; label: string; icon: IconName }[] = [
		{ how: 'out', label: 'Smaller', icon: 'zoomOut' },
		{ how: 'fit', label: 'Fit the width', icon: 'fit' },
		{ how: 'in', label: 'Larger', icon: 'zoomIn' }
	];
	/** A button opens its panel, or closes it when it is the one showing. */
	function togglePanel(p: Panel) {
		panel = panel === p ? null : p;
		// Closed, the toolbar fades in its own time rather than at once.
		if (!panel && touch) showChrome();
	}
	let look = $state<Look>(defaultLook);
	let engineReady = $state(false);
	/** The pages are drawn as printed (a PDF): only the theme, width and flow apply. */
	let fixed = $state(false);
	/** Read right to left. */
	let rtl = $state(false);
	/** The device's own preference, which a look of "auto" follows. */
	const prefersDark = window.matchMedia?.('(prefers-color-scheme: dark)').matches ?? true;
	const lightOrDark = $derived(shade(look, prefersDark));

	let reader = $state.raw<ReaderEngine | null>(null);
	/** The place last sent, so an unmoved reader sends nothing. */
	let saved = '';
	let savedStop = false;
	let timer: ReturnType<typeof setTimeout> | undefined;

	/** How long a place waits before it is saved: a page turn, not every one. */
	const SAVE_AFTER_MS = 2000;

	/** pct overrides how far through: 100 when the book is marked read here. */
	async function save(stopped = false, pct?: number) {
		clearTimeout(timer);
		const r = here;
		if (!r) return;
		if (r.value === saved && pct === undefined && !(stopped && !savedStop)) return;
		saved = r.value;
		savedStop = stopped;
		try {
			const place = {
				kind: r.kind,
				value: r.value,
				progress_pct: pct ?? Math.round(r.fraction * 10000) / 100,
				label: placeLabel(r),
				stopped
			};
			// Hosted, the host keeps it — and queues it while offline — with
			// when it was read, as putPosition sends it.
			if (bridge)
				await bridge.put(`/api/books/${bookID}/position`, {
					...place,
					stopped: stopped || undefined,
					at: new Date().toISOString()
				});
			else await putPosition(bookID, place);
		} catch {
			// Lost: the next page turn saves again.
			saved = '';
			savedStop = false;
		}
	}

	onMount(() => {
		let gone = false;
		(async () => {
			try {
				const [book, tracks, at, mine] = await Promise.all([
					via.get<Book>(`/api/books/${bookID}`),
					via.get<{ tracks: Track[] }>(`/api/books/${bookID}/tracks`),
					via.get<Position>(`/api/books/${bookID}/position`),
					// Their look is a nicety: a failed read draws the book the
					// default way rather than not at all.
					via.get<Look>('/api/account/reader').catch(() => defaultLook)
				]);
				look = mine;
				title = book.title;
				finished = !!book.finished;
				const file = readableFile(tracks.tracks);
				const src = source ?? (file && { url: file.stream_url, format: file.format });
				if (!src) throw new Unreadable('This book has no file the reader opens.');
				const draws = engine ?? (await engineFor(src.format));
				if (gone || !page) return;
				reader = await draws(page);
				engineReady = true;
				// A place kept by this kind of reader: an audiobook's seconds,
				// or another copy's CFI, would open nowhere.
				const resume = at.kind === placeKind(src.format) ? at.value : undefined;
				// The place it opens at is where they already are: not a move,
				// so not a save.
				saved = resume ?? '';
				reader.onRelocate((r) => {
					bridge?.send({ type: 'relocate', relocation: r });
					// Laid out again after a turn, a resize or a change of
					// look: the host's curl turns one page of a spread.
					const spine = reader?.spine?.() ?? null;
					if (bridge && spine !== spineSent) {
						spineSent = spine;
						bridge.send({ type: 'spread', spine });
					}
					here = r;
					clearTimeout(timer);
					timer = setTimeout(() => void save(), SAVE_AFTER_MS);
				});
				reader.onSelect((s) => {
					bridge?.send({ type: 'select', selected: s });
					selected = s;
					if (s) editing = null;
				});
				reader.onMarkPress((value) => {
					editing = highlights.find((h) => h.value === value) ?? null;
				});
				reader.onTap?.(tapAt);
				reader.onDragged?.(() => {
					if (touch) hideChrome();
				});
				const opened = await reader.open(src, resume);
				title ||= opened.title;
				toc = opened.toc;
				fixed = opened.fixed;
				rtl = !!opened.rtl;
				bridge?.send({ type: 'opened', title, fixed, toc: $state.snapshot(toc) });
				if (touch) showChrome();
				bridge?.listen(fromHost);
				via
					.get<{ bookmarks: Bookmark[] }>(`/api/books/${bookID}/bookmarks`)
					.then((r) => (bookmarks = r.bookmarks))
					.catch((err) => {
						bookmarkError = messageFor(err, 'Your bookmarks could not be loaded.');
					});
				via
					.get<{ highlights: Highlight[] }>(`/api/books/${bookID}/highlights`)
					.then((r) => (highlights = r.highlights))
					.catch((err) => {
						highlightError = messageFor(err, 'Highlights could not be loaded.');
					});
			} catch (err) {
				error =
					err instanceof Unreadable ? err.message : messageFor(err, 'Could not open this book.');
				bridge?.send({ type: 'error', message: error });
			} finally {
				loading = false;
			}
		})();
		// Leaving, or the tab hidden, ends a stretch of reading: saved at once,
		// and it sends their progress to Hardcover.
		const hide = () => {
			if (document.visibilityState === 'hidden') void save(true);
		};
		const leave = () => void save(true);
		document.addEventListener('visibilitychange', hide);
		window.addEventListener('pagehide', leave);
		return () => {
			gone = true;
			document.removeEventListener('visibilitychange', hide);
			window.removeEventListener('pagehide', leave);
			void save(true);
			reader?.destroy();
		};
	});

	/**
	 * What the host asks: a turn — without the slide, for a page curl it draws
	 * itself — answered with `drawn` once the new page is on the screen, so it
	 * knows when to take its snapshot; or a place to go to.
	 */
	async function fromHost(m: HostMessage) {
		const r = reader;
		if (!r) return;
		if (m.type === 'turn') {
			if (touch) hideChrome();
			await (m.dir === 1 ? r.next(m.animate) : r.prev(m.animate));
			await r.settled?.();
			await painted();
			bridge?.send({ type: 'drawn' });
		} else if (m.type === 'goTo') await r.goTo(m.target);
	}

	/** The page and text colours a look is drawn in, read from the design system's tokens. */
	function groundOf(chosen: Look, which: 'light' | 'dark'): Ground {
		const probe = document.createElement('div');
		if (which === 'light') probe.dataset.theme = 'light';
		document.body.append(probe);
		const css = getComputedStyle(probe);
		const token = (name: string) => css.getPropertyValue(name).trim();
		const ground = {
			scheme: which,
			page: token('--fs-surface-page'),
			text: token(textToken(chosen, which)),
			link: token('--fs-accent-fg')
		};
		probe.remove();
		return ground;
	}

	// The look, on the page whenever it changes.
	$effect(() => {
		if (!engineReady || !reader) return;
		const ground = groundOf(look, lightOrDark);
		const css = bookCSS(look, ground, bookFontFaces(location.origin));
		reader.style(css, { flow: look.flow, ...LAYOUT[look.margins] }, ground);
	});

	let lookTimer: ReturnType<typeof setTimeout> | undefined;
	/** A new look: shown at once, saved once the reader stops changing it. */
	function choose(next: Look) {
		look = next;
		clearTimeout(lookTimer);
		lookTimer = setTimeout(() => {
			via.put('/api/account/reader', next).catch(() => {
				// Unsaved, the book is still drawn their way here; the next
				// change saves again.
			});
		}, 600);
	}

	// The end of the book: reaching the last page offers Mark
	// as read — the same finish the book's page records, which goes to
	// Hardcover as read — and, once taken, Undo. The way back to the
	// book is the header's.
	let finished = $state(false);
	let justFinished = $state(false);
	let finishing = $state(false);
	let finishError = $state('');

	/** A change to whether the book is read: busy while it runs, its failure said. */
	async function changeFinished(failure: string, change: () => Promise<void>) {
		finishing = true;
		finishError = '';
		try {
			await change();
		} catch (err) {
			finishError = messageFor(err, failure);
		} finally {
			finishing = false;
		}
	}

	const markRead = () =>
		changeFinished('Could not mark it read.', async () => {
			// The place saved as the whole book read, first: the Continuing
			// shelf leaves out a book read to 100%, whatever the clocks say.
			await save(true, 100);
			finished = (await via.post<ReadingState>(`/api/books/${bookID}/finished`)).finished;
			justFinished = finished;
		});

	const undoRead = () =>
		changeFinished('Could not undo that.', async () => {
			finished = (await via.del<ReadingState>(`/api/books/${bookID}/finished`)).finished;
			justFinished = false;
		});

	let bookmarks = $state<Bookmark[]>([]);
	/** Why the last change to a bookmark did not take, until the next one does. */
	let bookmarkError = $state('');
	/** The bookmark at the place the reader is, if there is one. */
	const marked = $derived(
		here ? bookmarks.find((b) => samePlace(b, here as Relocation)) : undefined
	);

	/** Marks the page the reader is on, or unmarks it. */
	async function toggleBookmark() {
		const r = here;
		if (!r) return;
		if (marked) return removeBookmark(marked);
		bookmarkError = '';
		try {
			const made = await via.post<Bookmark>(`/api/books/${bookID}/bookmarks`, {
				kind: r.kind,
				value: r.value,
				label: r.section ?? '',
				excerpt: r.excerpt ?? '',
				fraction: r.fraction
			});
			bookmarks = inBookOrder([...bookmarks.filter((b) => b.id !== made.id), made]);
		} catch (err) {
			bookmarkError = messageFor(err, 'The bookmark could not be saved.');
		}
	}

	async function removeBookmark(gone: Bookmark) {
		bookmarkError = '';
		try {
			await via.del(`/api/books/${bookID}/bookmarks/${gone.id}`);
			bookmarks = bookmarks.filter((b) => b.id !== gone.id);
		} catch (err) {
			bookmarkError = messageFor(err, 'The bookmark could not be removed.');
		}
	}

	// Highlights and notes: the reader's own and those shared in
	// this book, drawn on the page; what is selected now; and the one open
	// below the page.
	let highlights = $state<Highlight[]>([]);
	let selected = $state<Selected | null>(null);
	let editing = $state<Highlight | null>(null);
	let marking = $state(false);
	let highlightError = $state('');

	// Every highlight drawn, whenever the list changes.
	$effect(() => {
		if (!engineReady || !reader) return;
		reader.mark(highlights.map((h) => ({ value: h.value, color: h.color })));
	});

	/** A highlight's place in the list kept current, in book order. */
	const keep = (h: Highlight) =>
		(highlights = inBookOrder([...highlights.filter((x) => x.id !== h.id), h]));

	/** A change to the highlights: busy while it runs, its failure said. */
	async function changeHighlights(failure: string, change: () => Promise<void>) {
		marking = true;
		highlightError = '';
		try {
			await change();
		} catch (err) {
			highlightError = messageFor(err, failure);
		} finally {
			marking = false;
		}
	}

	function highlight(color: HighlightColor, withNote: boolean) {
		const s = selected;
		if (!s) return;
		return changeHighlights('The highlight could not be saved.', async () => {
			const made = await via.post<Highlight>(`/api/books/${bookID}/highlights`, {
				kind: s.kind,
				value: s.value,
				color,
				excerpt: s.text,
				section: s.section ?? '',
				fraction: s.fraction
			});
			keep(made);
			reader?.clearSelection();
			selected = null;
			if (withNote) editing = made;
		});
	}

	const saveHighlight = (h: Highlight, change: HighlightChange) =>
		changeHighlights('The highlight could not be saved.', async () => {
			keep(await via.put<Highlight>(`/api/books/${bookID}/highlights/${h.id}`, change));
			editing = null;
		});

	const removeHighlight = (h: Highlight) =>
		changeHighlights('The highlight could not be removed.', async () => {
			await via.del(`/api/books/${bookID}/highlights/${h.id}`);
			highlights = highlights.filter((x) => x.id !== h.id);
			editing = null;
		});

	function onKey(e: KeyboardEvent) {
		if (!reader || e.defaultPrevented) return;
		const t = e.target as HTMLElement | null;
		if (t?.closest?.('input, textarea, select')) return;
		// Turned here and nowhere else: the page under the keys is not also
		// scrolled by the browser.
		if (['ArrowRight', 'PageDown', ' '].includes(e.key)) {
			e.preventDefault();
			turnPage(1);
		} else if (['ArrowLeft', 'PageUp'].includes(e.key)) {
			e.preventDefault();
			turnPage(-1);
		}
	}

	/**
	 * A page on or back. Hosted with the page curl on, the host turns it, so
	 * the curl it draws over the page is the turn; read a page at a time only,
	 * since scrolling has no pages to curl. Otherwise the engine's own slide.
	 */
	function turnPage(dir: 1 | -1) {
		if (!reader) return;
		if (touch) hideChrome();
		if (bridge && curling && look.flow === 'paginated') bridge.send({ type: 'turn', dir });
		else void (dir === 1 ? reader.next() : reader.prev());
	}

	/**
	 * How much of the page's width, at either edge, turns a page when
	 * tapped. The middle brings the toolbar back.
	 */
	const TAP_EDGE = 0.25;

	/**
	 * A tap [across] the page, 0 to 1. While highlighting, or with text
	 * selected, it is the selection's. With the toolbar showing, it hides it
	 * and turns nothing. Otherwise an edge turns the page
	 * and the middle brings the toolbar back.
	 */
	function tapAt(across: number) {
		if (selected || highlighting) return;
		if (touch && chrome) return hideChrome();
		const edge = across < TAP_EDGE ? -1 : across > 1 - TAP_EDGE ? 1 : 0;
		if (edge && look.flow === 'paginated') turnPage(edge);
		else if (touch) showChrome();
	}

	/**
	 * A tap the engine does not swallow — a PDF's page is in this document —
	 * taken here. Touch only: a mouse has the arrows and the keys, and a
	 * click that turned the page would get in the way of selecting text.
	 */
	function tapPage(e: MouseEvent) {
		if (e.defaultPrevented || (e as PointerEvent).pointerType !== 'touch' || !page) return;
		if ((e.target as HTMLElement | null)?.closest?.('a, button')) return;
		const r = page.getBoundingClientRect();
		if (r.width > 0) tapAt((e.clientX - r.left) / r.width);
	}

	// Listened for here rather than as the page's onclick: it is a finger's
	// shortcut, not a control, and the keys already turn the page.
	$effect(() => {
		const el = page;
		if (!el) return;
		el.addEventListener('click', tapPage);
		return () => el.removeEventListener('click', tapPage);
	});

	// A finger on the toolbar wants it: it waits another three seconds.
	let header = $state<HTMLElement>();
	let bottom = $state<HTMLElement>();
	/** How much of the screen the toolbar above and the bar below cover: a panel opens between them. */
	let headerHeight = $state(0);
	let bottomHeight = $state(0);
	// Measured only where a panel lies over the page, and only where the
	// browser can (a test's document has no ResizeObserver).
	$effect(() => {
		const top = header;
		const below = bottom;
		if (!touch || !top || !below || typeof ResizeObserver === 'undefined') return;
		const measure = () => {
			headerHeight = top.offsetHeight;
			bottomHeight = below.offsetHeight;
		};
		const watch = new ResizeObserver(measure);
		watch.observe(top);
		watch.observe(below);
		return () => watch.disconnect();
	});
	$effect(() => {
		if (!touch) return;
		const els = [header, bottom].filter((el): el is HTMLElement => !!el);
		const stay = () => {
			if (chrome) showChrome();
		};
		for (const el of els) el.addEventListener('pointerdown', stay);
		return () => {
			for (const el of els) el.removeEventListener('pointerdown', stay);
		};
	});

	// What a finger dragged across the book does. Highlighting, it selects
	// text, and the page stays put. Hosted with the curl on, a swipe is a
	// turn the host draws, as a tap at the edge is. Otherwise it is the
	// engine's own drag across, the page following the finger. Text is
	// selectable on a touch screen only while highlighting.
	$effect(() => {
		if (!engineReady || !reader) return;
		const mode: DragMode = highlighting
			? 'select'
			: bridge && curling && look.flow === 'paginated'
				? 'turn'
				: 'drag';
		reader.dragMode?.(mode, turnPage);
		reader.selectable?.(!touch || highlighting);
	});

	// Whether the host may take a drag across the page for a curl that
	// follows the finger: reading, a page at a time, the curl
	// on, and nothing else wanting the finger. A book read right to left
	// keeps the reader's swipe, which asks the host for a turn: the curl
	// comes off the right-hand edge.
	$effect(() => {
		const host =
			engineReady &&
			touch &&
			!!curling &&
			look.flow === 'paginated' &&
			!rtl &&
			!highlighting &&
			!panel &&
			!selected &&
			!editing;
		bridge?.send({ type: 'gestures', host });
	});

	/**
	 * Whether the toolbar is on the screen: always with a mouse; on a touch
	 * screen while it is wanted, or while something in it needs seeing — a
	 * panel, the highlighter, a selection, a highlight open, a problem, or
	 * the end of the book.
	 */
	const shown = $derived(
		!touch ||
			chrome ||
			highlighting ||
			!!panel ||
			!!selected ||
			!!editing ||
			loading ||
			!!error ||
			!!highlightError ||
			!!bookmarkError ||
			!!finishError ||
			justFinished ||
			copied ||
			(!!here?.atEnd && !finished)
	);

	/** "Location 412 of 9,340 · page 120", whichever the book can say. */
	const whereLine = $derived.by(() => {
		if (!here) return '';
		const parts: string[] = [];
		if (here.location)
			parts.push(
				`Location ${(here.location.current + 1).toLocaleString()} of ${here.location.total.toLocaleString()}`
			);
		if (here.page) parts.push(`page ${here.page}`);
		parts.push(through(here.fraction));
		return parts.join(' · ');
	});
</script>

<svelte:window onkeydown={onKey} />

<div
	class="reader"
	class:touch
	class:faded={!shown}
	style:--fl-reader-top="{headerHeight}px"
	style:--fl-reader-bottom="{bottomHeight}px"
	data-theme={lightOrDark === 'light' ? 'light' : undefined}
>
	<header bind:this={header}>
		{#if bridge}
			<!-- Hosted, the way back is the app's: the book's page lives there,
			     not in this WebView. -->
			<button
				class="fs-btn fs-btn--ghost fs-btn--compact tool"
				aria-label="Back to the book"
				title="Back to the book"
				onclick={() => bridge.send({ type: 'close' })}><Icon name="back" /></button
			>
		{:else}
			<a
				class="fs-btn fs-btn--ghost fs-btn--compact tool"
				href={bookHref(bookID)}
				aria-label="Back to the book"
				title="Back to the book"><Icon name="back" /></a
			>
		{/if}
		<h1>{title}</h1>
		<div class="tools" role="toolbar" aria-label="Reader tools">
			<button
				class="fs-btn fs-btn--ghost fs-btn--compact tool"
				aria-label="Bookmark this page"
				title={marked ? 'Bookmarked — press to remove' : 'Bookmark this page'}
				aria-pressed={!!marked}
				disabled={!here}
				onclick={toggleBookmark}><Icon name="bookmark" filled={!!marked} /></button
			>
			{#if fixed && look.flow === 'scrolled' && reader?.zoom}
				{#each ZOOMS as z (z.how)}
					<button
						class="fs-btn fs-btn--ghost fs-btn--compact tool"
						aria-label={z.label}
						title={z.label}
						onclick={() => reader?.zoom?.(z.how)}><Icon name={z.icon} /></button
					>
				{/each}
			{/if}
			{#if touch}
				<button
					class="fs-btn fs-btn--ghost fs-btn--compact tool"
					aria-label="Highlight"
					title={highlighting ? 'Highlighting — press Done to go back to reading' : 'Highlight'}
					aria-pressed={highlighting}
					disabled={!here}
					onclick={() => (highlighting ? stopHighlighting() : startHighlighting())}
					><Icon name="highlight" /></button
				>
			{/if}
			{#each PANELS as p (p.id)}
				<button
					class="fs-btn fs-btn--ghost fs-btn--compact tool"
					aria-label={p.label}
					title={p.label}
					aria-expanded={panel === p.id}
					aria-controls="reader-panel"
					disabled={!here}
					onclick={() => togglePanel(p.id)}><Icon name={p.icon} /></button
				>
			{/each}
		</div>
	</header>

	<div class="stage" class:with-panel={panel}>
		<!-- The arrows are for a mouse. Hosted in the app, or on a touch
		     screen, a swipe or a tap at the page's edge turns it, and the
		     arrows would only take room from the text. -->
		{#if !bridge}
			<button
				class="turn prev"
				aria-label="Previous page"
				disabled={!here}
				onclick={() => turnPage(-1)}>‹</button
			>
		{/if}
		<div class="page" class:still={touch && !highlighting} bind:this={page} aria-busy={loading}>
			{#if error}
				<p class="fs-form-error" role="alert">{error}</p>
			{:else if loading}
				<p class="muted">Opening the book…</p>
			{/if}
		</div>
		{#if !bridge}
			<button class="turn next" aria-label="Next page" disabled={!here} onclick={() => turnPage(1)}
				>›</button
			>
		{/if}
		{#if panel && reader}
			{@const open = reader}
			{@const shown = PANELS.find((p) => p.id === panel)}
			<aside id="reader-panel" class="panel" aria-label={shown?.label}>
				{#if panel === 'look'}
					<LookPanel {look} {fixed} onchange={choose} curl={curling} oncurl={chooseCurl} />
				{:else if panel === 'contents'}
					<Contents {toc} current={here?.sectionHref} onpick={(href) => open.goTo(href)} />
				{:else if panel === 'notes'}
					<Notes
						{bookID}
						{highlights}
						ongo={(h) => {
							void open.goTo(h.value);
							editing = h;
						}}
					/>
				{:else if panel === 'bookmarks'}
					<Bookmarks
						{bookmarks}
						current={here?.value}
						ongo={(value) => open.goTo(value)}
						onremove={removeBookmark}
					/>
				{:else}
					<Search engine={open} ongo={(cfi) => open.goTo(cfi)} />
				{/if}
			</aside>
		{/if}
	</div>

	<div class="bottom" bind:this={bottom}>
		<HighlightBar
			{selected}
			{editing}
			busy={marking}
			onhighlight={highlight}
			onsave={saveHighlight}
			onremove={removeHighlight}
			onclose={() => (editing = null)}
			oncopy={touch ? copySelection : undefined}
		/>

		<footer>
			{#if highlighting}
				<div class="end">
					<span>Press and hold a word, then drag to choose the words.</span>
					<button class="fs-btn fs-btn--compact" onclick={stopHighlighting}>Done</button>
				</div>
			{/if}
			{#if copied}
				<p role="status">Copied.</p>
			{/if}
			{#if highlightError}
				<p class="fs-form-error" role="alert">{highlightError}</p>
			{/if}
			{#if bookmarkError}
				<p class="fs-form-error" role="alert">{bookmarkError}</p>
			{/if}
			{#if finishError}
				<p class="fs-form-error" role="alert">{finishError}</p>
			{/if}
			<div class="end">
				{#if justFinished}
					<span role="status">Marked as read.</span>
					<button
						class="fs-btn fs-btn--ghost fs-btn--compact"
						disabled={finishing}
						onclick={undoRead}>Undo</button
					>
				{:else if here?.atEnd && !finished}
					<span>The end of the book.</span>
					<button class="fs-btn fs-btn--compact" disabled={finishing} onclick={markRead}
						>Mark as read</button
					>
				{/if}
			</div>
			{#if here}
				<p class="muted">
					{#if here.section}<span class="section">{here.section}</span> ·
					{/if}{whereLine}
				</p>
				<ProgressBar value={here.fraction * 100} label="Through the book" />
			{/if}
		</footer>
	</div>
</div>

<style>
	.reader {
		position: relative;
		height: calc(100dvh - var(--fl-player-height, 0px));
		display: flex;
		flex-direction: column;
		background: var(--fs-surface-page);
		/* Its own, so a light look lights the reader's chrome too. */
		color: var(--fs-text-primary);
	}
	header,
	footer {
		display: flex;
		align-items: center;
		gap: var(--fs-space-3);
		padding: var(--fs-space-2) var(--fs-space-4);
	}
	footer {
		flex-direction: column;
		align-items: stretch;
		gap: var(--fs-space-1);
		min-height: var(--fs-space-7);
	}
	h1 {
		margin: 0;
		font-family: var(--fs-font-display);
		font-size: var(--fs-size-h3);
		font-weight: var(--fs-weight-medium);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
		flex: 1;
		min-width: 0;
	}
	.tools {
		display: flex;
		gap: var(--fs-space-1);
	}
	.tool {
		display: inline-grid;
		place-items: center;
		padding: var(--fs-space-2);
	}
	/* The button whose panel is open reads as pressed in, the panel hanging
	   from it on the same side. */
	.tool[aria-expanded='true'],
	.tool[aria-pressed='true'] {
		color: var(--fs-accent-fg);
	}
	.tool[aria-expanded='true'] {
		background: var(--fs-surface-hover);
	}
	.stage {
		flex: 1;
		position: relative;
		display: grid;
		grid-template-columns: auto 1fr auto;
		min-height: 0;
	}
	.reader:not(.touch) .stage.with-panel {
		grid-template-columns: auto 1fr auto minmax(16rem, 22rem);
	}
	/* Placed by column, so the page keeps the middle with the arrows gone. */
	.prev {
		grid-column: 1;
	}
	.page {
		grid-column: 2;
	}
	.next {
		grid-column: 3;
	}
	.panel {
		grid-column: 4;
		min-height: 0;
		overflow-y: auto;
		border-left: 1px solid var(--fs-border-color);
		background: var(--fs-surface-page);
	}
	/* A phone has no room beside the page: the panel lies over it instead. */
	@media (max-width: 700px) {
		.reader:not(.touch) .stage.with-panel {
			grid-template-columns: auto 1fr auto;
		}
		.panel {
			grid-column: 1 / -1;
			position: absolute;
			inset: 0 0 0 auto;
			width: min(22rem, 100%);
			z-index: 2;
			box-shadow: var(--fs-shadow-3);
		}
	}
	.page {
		min-height: 0;
		position: relative;
		display: grid;
		place-items: center;
	}
	.page > :global(foliate-view) {
		position: absolute;
		inset: 0;
	}
	.turn {
		width: var(--fs-space-7);
		border: none;
		background: transparent;
		color: var(--fs-text-secondary);
		font-size: var(--fs-size-h2);
		cursor: pointer;
	}
	.turn:hover:not(:disabled) {
		color: var(--fs-text-primary);
		background: var(--fs-surface-hover);
	}
	.turn:disabled {
		cursor: default;
		opacity: 0.3;
	}
	@media (pointer: coarse) {
		.turn {
			display: none;
		}
	}
	.section {
		color: var(--fs-text-primary);
	}
	/* On a touch screen the toolbar lies over the page, so its coming and
	   going never lays the book out again; it fades out while reading. */
	.touch header,
	.touch .bottom {
		position: absolute;
		left: 0;
		right: 0;
		z-index: 3;
		background: var(--fs-surface-page);
		transition: opacity var(--fs-dur-base) var(--fs-ease);
	}
	.touch header {
		top: 0;
	}
	/* The panel lies over the page too, between the toolbar and the bar
	   below, whatever the screen's width. */
	.touch .panel {
		grid-column: 1 / -1;
		position: absolute;
		top: var(--fl-reader-top);
		bottom: var(--fl-reader-bottom);
		right: 0;
		width: min(22rem, 100%);
		z-index: 2;
		box-shadow: var(--fs-shadow-3);
	}
	.touch .bottom {
		bottom: 0;
	}
	.faded header,
	.faded .bottom {
		opacity: 0;
		pointer-events: none;
	}
	@media (prefers-reduced-motion: reduce) {
		.touch header,
		.touch .bottom {
			transition: none;
		}
	}
	/* Reading on a touch screen, a long press selects nothing (a PDF's text
	   is in this document; an EPUB's is the engine's to switch off). */
	.page.still {
		user-select: none;
		-webkit-user-select: none;
	}
	.end {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: var(--fs-space-2);
	}
	.end:empty {
		display: none;
	}
	p {
		margin: 0;
	}
</style>
