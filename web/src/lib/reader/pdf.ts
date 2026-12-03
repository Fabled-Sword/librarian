// PDF.js behind the reader's engine: loading by byte ranges, pages drawn only
// near the view and retried when a range fails, the selectable text layer, the
// outline as contents, and search over each page's text.
//
// Librarian's own: the face it sits behind (engine.ts), so the shell's
// place, bookmarks, highlights, contents and search are the EPUB reader's;
// a page — or a spread, when two fit as large as one — turned sideways at a
// time, as the EPUB reader turns; highlights kept as areas of a page
// (pdfplace.ts); and a dark ground the page is drawn into.
//
// Bundled by Vite, the worker with it, and PDF.js's data served from /pdfjs/
// (vite.config.ts): nothing is fetched from anywhere but the app.
import * as pdfjs from 'pdfjs-dist';
import type {
	PDFDocumentLoadingTask,
	PDFDocumentProxy,
	PDFPageProxy,
	RenderTask,
	TextLayer
} from 'pdfjs-dist';
import workerSrc from 'pdfjs-dist/build/pdf.worker.min.mjs?url';
import './pdf.css';
import {
	HIGHLIGHT_FILL,
	SELECT_SETTLE_MS,
	Unreadable,
	excerptOf,
	oneLine,
	selectedText,
	type EngineFactory,
	type Layout,
	type Mark,
	type Relocation,
	type SearchHit,
	type Selected,
	type TocItem
} from './engine';
import type { Ground } from './look';
import {
	around,
	markValue,
	mergeLines,
	pagePlace,
	parseMark,
	parsePlace,
	rowsOf,
	sectionAt,
	type Rect
} from './pdfplace';

pdfjs.GlobalWorkerOptions.workerSrc = workerSrc;

/** A PDF that has not opened in this long is not going to. */
const OPEN_WITHIN_MS = 120_000;
/** A failed page is tried again after each of these, then offered a Retry. */
const RETRY_AFTER_MS = [500, 1000, 2000, 4000];
/** Room around a page, and between the two of a spread (px). */
const PAD = 16;
const GAP = 8;
/** A canvas larger than this is drawn at less than the screen's density: memory, on a tablet. */
const MAX_CANVAS_PIXELS = 4096 * 4096;
const ZOOM_STEP = 1.2;
const ZOOM_MIN = 0.5;
const ZOOM_MAX = 4;
/** How long scrolling must pause before the place is reported. */
const SETTLE_MS = 120;
/** Matches listed for one page, before the list would drown the panel. */
const HITS_PER_PAGE = 50;

/** An entry of a PDF's outline, as PDF.js gives it. */
type OutlineNode = { title: string; dest: string | unknown[] | null; items: OutlineNode[] };

/** One page on the screen: its box, what is drawn in it, and the drawing under way. */
type PageView = {
	n: number;
	box: HTMLDivElement;
	canvas: HTMLCanvasElement;
	marks: HTMLDivElement;
	text: HTMLDivElement;
	note: HTMLDivElement;
	/** Near enough the view to be drawn. */
	near: boolean;
	/** Which drawing is current, so a superseded one stops. */
	token: number;
	task: RenderTask | null;
	layer: TextLayer | null;
	attempt: number;
	retry?: ReturnType<typeof setTimeout>;
	found: Range[];
};

/** The reason a PDF would not open, as the reader is told it. */
function unreadable(err: unknown): unknown {
	switch ((err as { name?: string })?.name) {
		case 'PasswordException':
			return new Unreadable('This PDF is locked with a password, which the reader cannot open.');
		case 'InvalidPDFException':
			return new Unreadable('This file is not a PDF the reader can open.');
		case 'ResponseException':
		case 'MissingPDFException':
		case 'UnexpectedResponseException':
			return new Unreadable("The book's file could not be fetched.");
	}
	return err;
}

const motion = (): ScrollBehavior =>
	matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth';

export const pdfEngine: EngineFactory = async (into) => {
	const scroller = document.createElement('div');
	scroller.className = 'pdf-scroller paged';
	const track = document.createElement('div');
	track.className = 'pdf-track';
	scroller.append(track);
	into.append(scroller);

	let loading: PDFDocumentLoadingTask | null = null;
	let doc: PDFDocumentProxy | null = null;
	let pages = 0;
	/** Page 1's size at scale 1, which every page is drawn at until its own is known. */
	let base = { w: 612, h: 792 };
	const sizes = new Map<number, { w: number; h: number }>();
	let layout: Layout = { flow: 'paginated', lineWidth: 800, gap: 4 };
	let zoom = 1;
	let scale = 1;
	let spread = false;
	let rows: number[][] = [];
	let toc: TocItem[] = [];
	const views = new Map<number, PageView>();
	/** Each page's text, as one line, once read: search, excerpts. */
	const texts = new Map<number, string>();
	let marks: Mark[] = [];
	let query = '';

	let relocated: ((r: Relocation) => void) | null = null;
	let selectedCb: ((s: Selected | null) => void) | null = null;
	let pressed: ((value: string) => void) | null = null;

	// Search matches lit on the page through the CSS Custom Highlight API:
	// the text layer stays as PDF.js drew it. Where a browser lacks it, a
	// match is still listed and gone to, only not lit.
	const lit = typeof Highlight === 'undefined' ? null : new Highlight();
	if (lit) CSS.highlights.set('fl-pdf-search', lit);

	const fraction = (page: number) => (pages > 1 ? (page - 1) / (pages - 1) : 1);
	const sizeOf = (n: number) => sizes.get(n) ?? base;

	async function pageText(n: number): Promise<string> {
		const known = texts.get(n);
		if (known !== undefined || !doc) return known ?? '';
		let text = '';
		try {
			const page = await doc.getPage(n);
			const content = await page.getTextContent();
			text = oneLine(
				content.items.map((it) => ('str' in it ? it.str + (it.hasEOL ? ' ' : '') : '')).join('')
			);
		} catch {
			// Unread, it is searched as empty — and asked again next time.
			return '';
		}
		texts.set(n, text);
		return text;
	}

	// ---------- laying the pages out ----------

	/** The scale the pages are drawn at, and whether two sit side by side. */
	function fit() {
		const W = scroller.clientWidth || 800;
		const H = scroller.clientHeight || 600;
		if (layout.flow === 'paginated') {
			const one = Math.min((W - 2 * PAD) / base.w, (H - 2 * PAD) / base.h);
			const two = Math.min((W - 2 * PAD - GAP) / (2 * base.w), (H - 2 * PAD) / base.h);
			// Two pages when they come out as large as one would: a landscape
			// screen, where one page is held to the height anyway.
			spread = pages > 2 && two >= one * 0.95;
			scale = spread ? two : one;
		} else {
			spread = false;
			scale = (Math.min(W - 2 * PAD, layout.lineWidth) / base.w) * zoom;
		}
		scale = Math.max(0.1, scale);
	}

	function sizeBox(v: PageView) {
		const s = sizeOf(v.n);
		v.box.style.width = `${Math.floor(s.w * scale)}px`;
		v.box.style.height = `${Math.floor(s.h * scale)}px`;
		v.box.style.setProperty('--total-scale-factor', String(scale));
	}

	const nearby = new IntersectionObserver(
		(entries) => {
			for (const e of entries) {
				const v = views.get(Number((e.target as HTMLElement).dataset.page));
				if (!v) continue;
				if (e.isIntersecting && !v.near) {
					v.near = true;
					void draw(v);
				} else if (!e.isIntersecting && v.near) {
					v.near = false;
					release(v);
				}
			}
		},
		// A screen ahead each way, so the next page is drawn before it is turned to.
		{ root: scroller, rootMargin: '100% 100% 100% 100%' }
	);

	function build() {
		for (const v of views.values()) release(v);
		views.clear();
		nearby.disconnect();
		track.replaceChildren();
		rows = rowsOf(pages, spread);
		for (const row of rows) {
			const rowEl = document.createElement('div');
			rowEl.className = 'pdf-row';
			for (const n of row) {
				const v = pageView(n);
				views.set(n, v);
				rowEl.append(v.box);
				nearby.observe(v.box);
			}
			track.append(rowEl);
		}
	}

	function pageView(n: number): PageView {
		const box = document.createElement('div');
		box.className = 'pdf-page';
		box.dataset.page = String(n);
		const canvas = document.createElement('canvas');
		const marksEl = document.createElement('div');
		marksEl.className = 'pdf-marks';
		const text = document.createElement('div');
		text.className = 'textLayer';
		const note = document.createElement('div');
		note.className = 'pdf-note';
		note.textContent = `Page ${n}…`;
		box.append(canvas, marksEl, text, note);
		const v: PageView = {
			n,
			box,
			canvas,
			marks: marksEl,
			text,
			note,
			near: false,
			token: 0,
			task: null,
			layer: null,
			attempt: 0,
			found: []
		};
		sizeBox(v);
		paintMarks(v);
		return v;
	}

	/** Lays the pages out afresh — a new size, flow or zoom — keeping the reader's place. */
	function relayout() {
		if (!doc) return;
		const at = where();
		fit();
		build();
		show(at.page, at.within, 'auto');
		report();
	}

	// ---------- drawing a page ----------

	async function draw(v: PageView) {
		if (!doc || !v.near) return;
		clearTimeout(v.retry);
		const mine = ++v.token;
		try {
			const page: PDFPageProxy = await doc.getPage(v.n);
			if (mine !== v.token) return;
			if (!sizes.has(v.n)) {
				const own = page.getViewport({ scale: 1 });
				sizes.set(v.n, { w: own.width, h: own.height });
				sizeBox(v);
			}
			const viewport = page.getViewport({ scale });
			const density = Math.min(
				devicePixelRatio || 1,
				Math.sqrt(MAX_CANVAS_PIXELS / (viewport.width * viewport.height))
			);
			const drawn = page.getViewport({ scale: scale * density });
			// A fresh canvas each time: PDF.js will not draw twice into one at once.
			const canvas = document.createElement('canvas');
			canvas.width = Math.floor(drawn.width);
			canvas.height = Math.floor(drawn.height);
			v.task?.cancel();
			v.task = page.render({ canvas, viewport: drawn });
			await v.task.promise;
			if (mine !== v.token) return;
			v.canvas.replaceWith(canvas);
			v.canvas = canvas;
			v.box.classList.add('drawn');
			v.attempt = 0;

			v.layer?.cancel();
			v.text.replaceChildren();
			v.layer = new pdfjs.TextLayer({
				textContentSource: page.streamTextContent(),
				container: v.text,
				viewport
			});
			await v.layer.render();
			if (mine === v.token) light(v);
		} catch (err) {
			if (mine !== v.token || (err as { name?: string })?.name === 'RenderingCancelledException')
				return;
			if (v.attempt < RETRY_AFTER_MS.length) {
				v.retry = setTimeout(() => void draw(v), RETRY_AFTER_MS[v.attempt++]);
				return;
			}
			v.note.replaceChildren(`Page ${v.n} could not be drawn. `);
			const again = document.createElement('button');
			again.className = 'fs-btn fs-btn--ghost fs-btn--compact';
			again.textContent = 'Try again';
			again.onclick = () => {
				v.attempt = 0;
				v.note.textContent = `Page ${v.n}…`;
				void draw(v);
			};
			v.note.append(again);
		}
	}

	/** A page gone far from view gives its canvas back: a long PDF is not held whole in memory. */
	function release(v: PageView) {
		v.token++;
		clearTimeout(v.retry);
		v.task?.cancel();
		v.task = null;
		v.layer?.cancel();
		v.layer = null;
		v.canvas.width = 0;
		v.canvas.height = 0;
		v.text.replaceChildren();
		for (const r of v.found) lit?.delete(r);
		v.found = [];
		v.box.classList.remove('drawn');
	}

	// ---------- where the reader is ----------

	/** The page at the top of the view (scrolled) or turned to (paged), and how far down it. */
	function where(): { page: number; within: number; fraction: number; atEnd: boolean } {
		if (!rows.length) return { page: 1, within: 0, fraction: 0, atEnd: false };
		if (layout.flow === 'paginated') {
			const i = Math.min(
				rows.length - 1,
				Math.max(0, Math.round(scroller.scrollLeft / (scroller.clientWidth || 1)))
			);
			return {
				page: rows[i][0],
				within: 0,
				fraction: rows.length > 1 ? i / (rows.length - 1) : 1,
				atEnd: i === rows.length - 1
			};
		}
		const top = scroller.getBoundingClientRect().top;
		const max = scroller.scrollHeight - scroller.clientHeight;
		const through = max > 0 ? scroller.scrollTop / max : 1;
		// Scrolled to the foot of the last page, give or take a pixel.
		const atEnd = max - scroller.scrollTop <= 2;
		for (const row of rows) {
			const box = views.get(row[0])?.box.getBoundingClientRect();
			if (!box || box.bottom <= top + 1) continue;
			const within = Math.min(1, Math.max(0, (top - box.top) / (box.height || 1)));
			return { page: row[0], within, fraction: through, atEnd };
		}
		return { page: pages, within: 0, fraction: through, atEnd };
	}

	let lastValue = '';
	function report() {
		const at = where();
		const value = pagePlace(at.page, at.within);
		if (value === lastValue) return;
		lastValue = value;
		const section = sectionAt(toc, at.page);
		const relocation = (excerpt?: string): Relocation => ({
			kind: 'page',
			value,
			fraction: at.fraction,
			page: `${at.page} of ${pages}`,
			section: section?.label,
			sectionHref: section?.href,
			excerpt,
			atEnd: at.atEnd
		});
		const text = texts.get(at.page);
		relocated?.(relocation(excerptOf(text)));
		// The page's words, for a bookmark here, once they have been read.
		if (text === undefined)
			void pageText(at.page).then((t) => {
				if (lastValue === value && t) relocated?.(relocation(excerptOf(t)));
			});
	}

	let settle: ReturnType<typeof setTimeout> | undefined;
	scroller.addEventListener(
		'scroll',
		() => {
			clearTimeout(settle);
			settle = setTimeout(report, SETTLE_MS);
		},
		{ passive: true }
	);

	/** Turns to a page, or scrolls to a place on it. */
	function show(page: number, within: number, behavior: ScrollBehavior) {
		const n = Math.min(pages, Math.max(1, page));
		if (layout.flow === 'paginated') {
			const i = rows.findIndex((r) => r.includes(n));
			scroller.scrollTo({ left: Math.max(0, i) * scroller.clientWidth, behavior });
			return;
		}
		const box = views.get(n)?.box;
		if (!box) return;
		const offset =
			box.getBoundingClientRect().top - scroller.getBoundingClientRect().top + scroller.scrollTop;
		scroller.scrollTo({ top: offset + within * box.offsetHeight, behavior });
	}

	function step(dir: 1 | -1, animate = true) {
		const behavior = animate ? motion() : 'auto';
		if (layout.flow === 'paginated') {
			const w = scroller.clientWidth;
			const i = Math.round(scroller.scrollLeft / (w || 1)) + dir;
			if (i >= 0 && i < rows.length) scroller.scrollTo({ left: i * w, behavior });
		} else scroller.scrollBy({ top: dir * scroller.clientHeight * 0.9, behavior });
	}

	/** A page that has not drawn in this long is not waited for. */
	const SETTLE_WITHIN_MS = 5000;

	/** Resolves once the pages in view are drawn, or have failed, or the wait runs out. */
	function settled(): Promise<void> {
		const started = performance.now();
		return new Promise((done) => {
			const check = () => {
				const at = where();
				const row = rows.find((r) => r.includes(at.page)) ?? [];
				const ready = row.every((n) => {
					const v = views.get(n);
					return !v || v.box.classList.contains('drawn') || v.attempt >= RETRY_AFTER_MS.length;
				});
				if (ready || performance.now() - started > SETTLE_WITHIN_MS) done();
				else requestAnimationFrame(check);
			};
			check();
		});
	}

	// ---------- highlights ----------

	function paintMarks(v: PageView) {
		v.marks.replaceChildren();
		for (const m of marks) {
			const at = parseMark(m.value);
			if (at?.page !== v.n) continue;
			for (const r of at.rects) {
				const el = document.createElement('div');
				el.style.left = `${r.x * 100}%`;
				el.style.top = `${r.y * 100}%`;
				el.style.width = `${r.w * 100}%`;
				el.style.height = `${r.h * 100}%`;
				el.style.background = HIGHLIGHT_FILL[m.color];
				v.marks.append(el);
			}
		}
	}

	// A selection, once it settles, as the page and the stretch of it covered.
	let selecting: ReturnType<typeof setTimeout> | undefined;
	let offered = false;
	function selectionNow() {
		const sel = document.getSelection();
		const text = selectedText(sel);
		const node = sel?.anchorNode;
		const el = node instanceof Element ? node : node?.parentElement;
		const box = el?.closest<HTMLElement>('.pdf-page');
		const none = () => {
			if (!offered) return;
			offered = false;
			selectedCb?.(null);
		};
		if (!sel || !text || !box || !scroller.contains(box)) return none();
		const page = Number(box.dataset.page);
		const b = box.getBoundingClientRect();
		const rects: Rect[] = [];
		for (let i = 0; i < sel.rangeCount; i++)
			for (const r of sel.getRangeAt(i).getClientRects()) {
				// Only what lies on the page the selection began on.
				const left = Math.max(r.left, b.left);
				const right = Math.min(r.right, b.right);
				const top = Math.max(r.top, b.top);
				const bottom = Math.min(r.bottom, b.bottom);
				if (right <= left || bottom <= top) continue;
				rects.push({
					x: (left - b.left) / b.width,
					y: (top - b.top) / b.height,
					w: (right - left) / b.width,
					h: (bottom - top) / b.height
				});
			}
		const lines = mergeLines(rects);
		if (!lines.length) return none();
		offered = true;
		selectedCb?.({
			kind: 'page',
			value: markValue(page, lines),
			text,
			section: sectionAt(toc, page)?.label,
			fraction: fraction(page)
		});
	}
	const onSelection = () => {
		clearTimeout(selecting);
		selecting = setTimeout(selectionNow, SELECT_SETTLE_MS);
	};
	document.addEventListener('selectionchange', onSelection);

	// A press on a highlight, with nothing being selected, opens it.
	scroller.addEventListener('click', (e) => {
		if (!pressed || !document.getSelection()?.isCollapsed) return;
		const box = (e.target as Element | null)?.closest?.<HTMLElement>('.pdf-page');
		if (!box) return;
		const b = box.getBoundingClientRect();
		const x = (e.clientX - b.left) / b.width;
		const y = (e.clientY - b.top) / b.height;
		const page = Number(box.dataset.page);
		for (const m of marks) {
			const at = parseMark(m.value);
			if (at?.page !== page) continue;
			if (at.rects.some((r) => x >= r.x && x <= r.x + r.w && y >= r.y && y <= r.y + r.h)) {
				pressed(m.value);
				return;
			}
		}
	});

	// ---------- search ----------

	/** Lights the current search's matches in a page's text layer. */
	function light(v: PageView) {
		for (const r of v.found) lit?.delete(r);
		v.found = [];
		if (!lit || !query) return;
		const walker = document.createTreeWalker(v.text, NodeFilter.SHOW_TEXT);
		for (let node = walker.nextNode(); node; node = walker.nextNode()) {
			const hay = (node.textContent ?? '').toLocaleLowerCase();
			for (let i = hay.indexOf(query); i >= 0; i = hay.indexOf(query, i + query.length)) {
				const r = document.createRange();
				r.setStart(node, i);
				r.setEnd(node, i + query.length);
				lit.add(r);
				v.found.push(r);
			}
		}
	}

	// ---------- the size of the view ----------

	let resizing: ReturnType<typeof setTimeout> | undefined;
	let seen = { w: 0, h: 0 };
	const resized = new ResizeObserver(() => {
		const now = { w: scroller.clientWidth, h: scroller.clientHeight };
		if (now.w === seen.w && now.h === seen.h) return;
		seen = now;
		clearTimeout(resizing);
		resizing = setTimeout(relayout, 150);
	});
	resized.observe(scroller);

	/**
	 * The outline as the reader's contents, each entry's href its page. An
	 * entry whose destination does not resolve goes where its first child
	 * does, or is left out.
	 */
	async function tocOf(nodes: OutlineNode[] | null): Promise<TocItem[]> {
		const out: TocItem[] = [];
		for (const node of nodes ?? []) {
			const subitems = node.items?.length ? await tocOf(node.items) : undefined;
			const page = (await pageOf(node.dest)) ?? Number(subitems?.[0]?.href);
			if (!Number.isFinite(page)) continue;
			out.push({ label: node.title, href: String(page), subitems });
		}
		return out;
	}

	/** The page an outline entry goes to, or null where its destination does not resolve. */
	async function pageOf(dest: string | unknown[] | null): Promise<number | null> {
		if (!doc || !dest) return null;
		try {
			const explicit = typeof dest === 'string' ? await doc.getDestination(dest) : dest;
			const ref = explicit?.[0];
			if (ref == null) return null;
			if (typeof ref === 'number') return ref + 1;
			return (await doc.getPageIndex(ref as Parameters<PDFDocumentProxy['getPageIndex']>[0])) + 1;
		} catch {
			return null;
		}
	}

	return {
		async open(book, at) {
			const task = pdfjs.getDocument({
				// The bytes, when a host hands over its offline copy; else the
				// URL, read by ranges.
				...(book.bytes ? { data: new Uint8Array(book.bytes) } : { url: book.url }),
				// Only the byte ranges of the pages drawn: a long PDF is not
				// fetched whole. PDF.js needs both — streaming would pull the
				// whole file alongside the ranges.
				withCredentials: true,
				disableAutoFetch: true,
				disableStream: true,
				cMapUrl: '/pdfjs/cmaps/',
				cMapPacked: true,
				standardFontDataUrl: '/pdfjs/standard_fonts/',
				wasmUrl: '/pdfjs/wasm/',
				iccUrl: '/pdfjs/iccs/',
				enableXfa: false
			});
			let timer: ReturnType<typeof setTimeout> | undefined;
			const deadline = new Promise<never>((_, reject) => {
				timer = setTimeout(
					() => reject(new Unreadable('The PDF took too long to open.')),
					OPEN_WITHIN_MS
				);
			});
			try {
				loading = task;
				doc = await Promise.race([task.promise, deadline]);
			} catch (err) {
				void task.destroy();
				throw unreadable(err);
			} finally {
				clearTimeout(timer);
			}
			pages = doc.numPages;
			const first = (await doc.getPage(1)).getViewport({ scale: 1 });
			base = { w: first.width, h: first.height };
			sizes.set(1, base);
			const [meta, outline] = await Promise.all([
				doc.getMetadata().catch(() => null),
				doc.getOutline().catch(() => null)
			]);
			toc = await tocOf(outline);
			fit();
			build();
			seen = { w: scroller.clientWidth, h: scroller.clientHeight };
			const start = at ? parsePlace(at) : null;
			show(start?.page ?? 1, start?.within ?? 0, 'auto');
			report();
			return {
				title: ((meta?.info as { Title?: string } | undefined)?.Title ?? '').trim(),
				toc,
				hasPages: true,
				fixed: true
			};
		},
		async next(animate) {
			step(1, animate);
		},
		async prev(animate) {
			step(-1, animate);
		},
		settled,
		async goTo(target) {
			const at = parsePlace(target);
			if (at) show(at.page, at.within, motion());
		},
		onRelocate(cb) {
			relocated = cb;
		},
		style(_css: string, next: Layout, ground: Ground) {
			const moved = next.flow !== layout.flow || next.lineWidth !== layout.lineWidth;
			layout = next;
			scroller.classList.toggle('paged', next.flow === 'paginated');
			scroller.classList.toggle('scrolled', next.flow !== 'paginated');
			// A dark ground, and the page drawn into it rather than left a
			// white sheet glaring out of it.
			scroller.classList.toggle('dark', ground.scheme === 'dark');
			scroller.style.background = ground.page;
			if (moved) relayout();
		},
		onSelect(cb) {
			selectedCb = cb;
		},
		clearSelection() {
			document.getSelection()?.removeAllRanges();
		},
		mark(list) {
			marks = list;
			for (const v of views.values()) paintMarks(v);
		},
		onMarkPress(cb) {
			pressed = cb;
		},
		zoom(how) {
			if (layout.flow === 'paginated') return;
			zoom =
				how === 'fit'
					? 1
					: Math.min(
							ZOOM_MAX,
							Math.max(ZOOM_MIN, zoom * (how === 'in' ? ZOOM_STEP : 1 / ZOOM_STEP))
						);
			relayout();
		},
		async *search(q) {
			query = q.toLocaleLowerCase();
			for (const v of views.values()) light(v);
			for (let n = 1; n <= pages; n++) {
				const text = await pageText(n);
				const hay = text.toLocaleLowerCase();
				const hits: SearchHit[] = [];
				for (
					let i = hay.indexOf(query);
					i >= 0 && hits.length < HITS_PER_PAGE;
					i = hay.indexOf(query, i + query.length)
				)
					hits.push({ at: String(n), ...around(text, i, query.length) });
				if (hits.length) {
					const section = sectionAt(toc, n)?.label;
					yield { section: section ? `Page ${n} · ${section}` : `Page ${n}`, hits };
				}
				yield { progress: n / pages };
			}
		},
		clearSearch() {
			query = '';
			lit?.clear();
			for (const v of views.values()) v.found = [];
		},
		destroy() {
			clearTimeout(settle);
			clearTimeout(selecting);
			clearTimeout(resizing);
			document.removeEventListener('selectionchange', onSelection);
			nearby.disconnect();
			resized.disconnect();
			for (const v of views.values()) release(v);
			if (lit) CSS.highlights.delete('fl-pdf-search');
			// The loading task ends the document with it: its requests and its worker.
			void loading?.destroy();
			scroller.remove();
		}
	};
};
