// foliate-js behind the reader's engine. Vendored, unchanged, under
// static/vendor (VENDORED.md says why there and how to update), and imported
// at run time from the app's own origin: no third party draws a
// book.
import {
	HIGHLIGHT_FILL,
	SELECT_SETTLE_MS,
	Unreadable,
	excerptOf,
	selectedText,
	type BookSource,
	type DragMode,
	type EngineFactory,
	type HighlightColor,
	type Layout,
	type Mark,
	type Relocation,
	type Selected,
	type TocItem
} from './engine';

const FOLIATE = '/vendor/foliate-js-78914ae';

/** What the reader touches on foliate's <foliate-view>. */
type FoliateView = HTMLElement & {
	open(book: File): Promise<void>;
	init(opts: { lastLocation?: string; showTextStart?: boolean }): Promise<void>;
	goTo(target: string): Promise<unknown>;
	next(): Promise<void>;
	prev(): Promise<void>;
	close(): void;
	search(opts: { query: string }): AsyncGenerator<FoliateSearch | 'done'>;
	clearSearch(): void;
	addAnnotation(a: { value: string; color?: string }): Promise<unknown>;
	deleteAnnotation(a: { value: string }): Promise<unknown>;
	getCFI(index: number, range: Range): string;
	lastLocation?: FoliateRelocate | null;
	/** The paginator, once a book is open. */
	renderer?: HTMLElement & {
		setStyles?(css: string): void;
		atEnd?: boolean;
		/** The sections laid out now, each its own document. */
		getContents?(): { doc: Document; index: number }[];
		/** One running head per column laid out: two for a spread (paginated reflow only). */
		heads?: HTMLElement[] | null;
	};
	book: {
		/** rtl for a book read right to left. */
		dir?: string;
		metadata?: { title?: string | Record<string, string> };
		toc?: TocItem[];
		pageList?: TocItem[];
	};
};

type FoliateRelocate = {
	cfi: string;
	fraction: number;
	location?: { current: number; total: number };
	pageItem?: { label: string } | null;
	tocItem?: { label: string; href: string } | null;
	/** What is on the page now. */
	range?: Range | null;
};

type FoliateSearch =
	| { progress: number }
	| {
			label: string;
			subitems: { cfi: string; excerpt: { pre: string; match: string; post: string } }[];
	  };

/** The file, whole: foliate reads a MOBI only from a Blob, and an EPUB is a few MB. */
async function fetchBook(book: BookSource): Promise<File> {
	if (book.bytes) return new File([book.bytes], `book.${book.format}`);
	const res = await fetch(book.url, {
		credentials: 'same-origin',
		// A deadline, sized for a large book on a slow link.
		signal: AbortSignal.timeout(120_000)
	});
	if (!res.ok) throw new Unreadable(`The book's file could not be fetched (${res.status}).`);
	return new File([await res.blob()], `book.${book.format}`);
}

/** How far a finger moves across before a swipe is a turn. */
const SWIPE_PX = 40;
/** How far a finger may wander and still be tapping, not dragging. */
const TAP_SLOP_PX = 10;
/** A highlight pressed this recently was pressed by the click being weighed. */
const SAME_CLICK_MS = 100;

/**
 * The touches on [target], caught on the way down (capture) before foliate's
 * own drag across hears them on the way up. What they do is [mode]'s:
 *
 * - `turn`: a swipe is a turn asked of the reader through [turn], and
 *   foliate hears none of it.
 * - `select`: foliate hears none of it either, and nothing is held still,
 *   so the browser's own text selection — a long press, its handles
 *   dragged — has the finger.
 * - `drag`: a finger that stays put is a tap, kept from foliate: its drag
 *   would nudge the page a pixel or two and its snap back would then race
 *   the turn a tap at the edge asks for. Once the finger has moved further
 *   than a tap, foliate drags as before, from where it went down, and
 *   [dragged] is told when it lets go.
 *
 * Moves held back in `turn` and `drag` are held still the way foliate holds
 * them, so the page does not scroll under the finger.
 */
function watchTouches(
	target: EventTarget,
	mode: () => DragMode,
	turn: () => ((dir: 1 | -1) => void) | null,
	rtl: () => boolean,
	dragged: () => void
) {
	let from: { x: number; y: number } | null = null;
	let dragging = false;
	const opts = { capture: true, passive: false };
	const moved = (t: Touch | undefined) =>
		from && t ? { dx: t.screenX - from.x, dy: t.screenY - from.y } : { dx: 0, dy: 0 };
	target.addEventListener(
		'touchstart',
		(e) => {
			const t = (e as TouchEvent).touches;
			from = t.length === 1 ? { x: t[0].screenX, y: t[0].screenY } : null;
			dragging = false;
		},
		opts
	);
	target.addEventListener(
		'touchmove',
		(e) => {
			const touch = e as TouchEvent;
			if (touch.touches.length !== 1) return;
			const { dx, dy } = moved(touch.changedTouches[0]);
			dragging ||= Math.hypot(dx, dy) > TAP_SLOP_PX;
			const how = mode();
			if (how === 'drag' && dragging) return;
			e.stopPropagation();
			if (how !== 'select') e.preventDefault();
		},
		opts
	);
	// The host took the drag for its page curl (bridge.ts, `gestures`): the
	// touch ends here as nothing.
	target.addEventListener(
		'touchcancel',
		(e) => {
			from = null;
			dragging = false;
			if (mode() !== 'drag') e.stopPropagation();
		},
		opts
	);
	target.addEventListener(
		'touchend',
		(e) => {
			const how = mode();
			const { dx, dy } = moved((e as TouchEvent).changedTouches[0]);
			from = null;
			if (how === 'drag') {
				if (dragging) dragged();
				else e.stopPropagation();
				return;
			}
			e.stopPropagation();
			const asked = turn();
			if (how !== 'turn' || !asked) return;
			if (Math.abs(dx) < SWIPE_PX || Math.abs(dx) < Math.abs(dy)) return;
			// A swipe to the left brings the page on the right: the next one,
			// unless the book is read right to left.
			const onward = dx < 0 !== rtl();
			asked(onward ? 1 : -1);
		},
		opts
	);
}

/** A title as foliate gives it: a string, or one per language. */
function titleOf(t: string | Record<string, string> | undefined): string {
	if (!t) return '';
	return typeof t === 'string' ? t : (Object.values(t)[0] ?? '');
}

export const foliateEngine: EngineFactory = async (into) => {
	await import(/* @vite-ignore */ `${FOLIATE}/view.js`);
	const view = document.createElement('foliate-view') as FoliateView;
	view.style.display = 'block';
	view.style.width = '100%';
	view.style.height = '100%';
	into.append(view);
	// Each page of the book is its own document in an iframe, and a key
	// pressed there never reaches the reader's window. Passed out, so the
	// arrow keys turn pages wherever the reader last clicked.
	let onSelected: ((s: Selected | null) => void) | null = null;
	let selectedIn: Document | null = null;
	let tapped: ((across: number) => void) | null = null;
	let dragging: DragMode = 'drag';
	let swiped: ((dir: 1 | -1) => void) | null = null;
	let onDragged: (() => void) | null = null;
	const dragged = () => onDragged?.();
	/** Whether the book's text can be selected; set on each section as it loads. */
	let selecting = true;
	const userSelect = (doc: Document) => {
		const style = doc.documentElement.style;
		style.setProperty('user-select', selecting ? '' : 'none');
		style.setProperty('-webkit-user-select', selecting ? '' : 'none');
	};
	/** When a highlight was last pressed: a tap on one opens it, and turns nothing. */
	let markPressedAt = -Infinity;
	view.addEventListener('show-annotation', () => (markPressedAt = performance.now()));
	/** How far across the book a point in the reader's window is. */
	const across = (x: number) => {
		const r = view.getBoundingClientRect();
		return r.width > 0 ? (x - r.left) / r.width : 0.5;
	};
	const rtl = () => view.book?.dir === 'rtl';
	watchTouches(
		view,
		() => dragging,
		() => swiped,
		rtl,
		dragged
	);
	view.addEventListener('load', (e) => {
		const { doc, index } = (e as CustomEvent<{ doc: Document; index: number }>).detail;
		doc.addEventListener('keydown', (k) =>
			into.dispatchEvent(new KeyboardEvent('keydown', { key: k.key, bubbles: true }))
		);
		watchTouches(
			doc,
			() => dragging,
			() => swiped,
			rtl,
			dragged
		);
		userSelect(doc);
		// A click inside the page's frame never reaches the reader's window:
		// a tap is passed out by where it landed. Foliate opens a link
		// (preventDefault) and a highlight (show-annotation) from its own
		// listeners, so the tap is weighed once those have had it.
		doc.addEventListener('click', (c) => {
			if (!tapped || c.defaultPrevented || (c as PointerEvent).pointerType !== 'touch') return;
			if (!(doc.getSelection()?.isCollapsed ?? true)) return;
			const frame = doc.defaultView?.frameElement;
			if (!frame) return;
			const x = frame.getBoundingClientRect().left + c.clientX;
			// Foliate's highlight listener may run before this one or after,
			// within the same click: either way it has run by the timeout.
			setTimeout(() => {
				if (performance.now() - markPressedAt > SAME_CLICK_MS) tapped?.(across(x));
			}, 0);
		});
		// A selection is offered once it settles, as the stretch of text a
		// highlight would keep — and taken back when it is gone.
		let settle: ReturnType<typeof setTimeout> | undefined;
		doc.addEventListener('selectionchange', () => {
			clearTimeout(settle);
			settle = setTimeout(() => {
				const sel = doc.getSelection();
				const text = selectedText(sel);
				if (!sel || !text) {
					if (selectedIn === doc) {
						selectedIn = null;
						onSelected?.(null);
					}
					return;
				}
				selectedIn = doc;
				const at = view.lastLocation;
				onSelected?.({
					kind: 'cfi',
					value: view.getCFI(index, sel.getRangeAt(0)),
					text,
					section: at?.tocItem?.label,
					fraction: at?.fraction
				});
			}, SELECT_SETTLE_MS);
		});
	});

	// Highlights: drawn by foliate from their CFIs, and drawn again whenever
	// a section is laid out anew (create-overlay), since its overlay starts
	// empty.
	const { Overlayer } = (await import(/* @vite-ignore */ `${FOLIATE}/overlayer.js`)) as {
		Overlayer: { highlight: unknown };
	};
	let marks = new Map<string, HighlightColor>();
	view.addEventListener('draw-annotation', (e) => {
		const { draw, annotation } = (
			e as CustomEvent<{
				draw: (f: unknown, o: { color: string }) => void;
				annotation: { value: string; color?: HighlightColor };
			}>
		).detail;
		draw(Overlayer.highlight, { color: HIGHLIGHT_FILL[annotation.color ?? 'yellow'] });
	});
	view.addEventListener('create-overlay', () => {
		for (const [value, color] of marks) void view.addAnnotation({ value, color });
	});
	// The reader's look, kept so it lands on a renderer made after it was set.
	let look: { css: string; layout: Layout } | null = null;
	const applyLook = () => {
		const r = view.renderer;
		if (!look || !r) return;
		r.setStyles?.(look.css);
		r.setAttribute('flow', look.layout.flow);
		r.setAttribute('max-inline-size', `${look.layout.lineWidth}px`);
		r.setAttribute('gap', `${look.layout.gap}%`);
		// Room above and below the text: a sliver, since the reader's own
		// header and footer already frame the page. Foliate's default is 48px; it was 32px.
		r.setAttribute('margin', '8px');
		// A page slides across rather than jumping, and follows a swipe to
		// where it lets go (foliate's own easing, 300ms). Not for a reader
		// who has asked their device for less motion.
		if (matchMedia('(prefers-reduced-motion: reduce)').matches) r.removeAttribute('animated');
		else r.setAttribute('animated', '');
	};
	/** A turn, without the slide when the host asks for none. */
	async function turn(go: () => Promise<void>, animate = true) {
		const r = view.renderer;
		const sliding = r?.hasAttribute('animated');
		if (!animate) r?.removeAttribute('animated');
		try {
			await go();
		} finally {
			if (!animate && sliding) r?.setAttribute('animated', '');
		}
	}

	return {
		async open(book, at) {
			await view.open(await fetchBook(book));
			applyLook();
			const b = view.book;
			// The saved place, or the start of the text proper — not the cover
			// and the copyright page a first opening would otherwise land on.
			await view.init(at ? { lastLocation: at } : { showTextStart: true });
			return {
				title: titleOf(b.metadata?.title),
				toc: b.toc ?? [],
				hasPages: (b.pageList?.length ?? 0) > 0,
				fixed: false,
				rtl: rtl()
			};
		},
		next: (animate) => turn(() => view.next(), animate),
		prev: (animate) => turn(() => view.prev(), animate),
		async goTo(target) {
			await view.goTo(target);
		},
		onRelocate(cb) {
			view.addEventListener('relocate', (e) => {
				const d = (e as CustomEvent<FoliateRelocate>).detail;
				const r: Relocation = {
					kind: 'cfi',
					value: d.cfi,
					fraction: d.fraction,
					location: d.location
						? { current: d.location.current, total: d.location.total }
						: undefined,
					page: d.pageItem?.label,
					section: d.tocItem?.label,
					sectionHref: d.tocItem?.href,
					excerpt: excerptOf(d.range?.toString()),
					atEnd: !!view.renderer?.atEnd
				};
				cb(r);
			});
		},
		style(css, layout) {
			look = { css, layout };
			applyLook();
		},
		onSelect(cb) {
			onSelected = cb;
		},
		clearSelection() {
			selectedIn?.getSelection()?.removeAllRanges();
		},
		mark(list: Mark[]) {
			const next = new Map(list.map((m) => [m.value, m.color]));
			for (const value of marks.keys()) if (!next.has(value)) void view.deleteAnnotation({ value });
			for (const [value, color] of next)
				if (marks.get(value) !== color) void view.addAnnotation({ value, color });
			marks = next;
		},
		onMarkPress(cb) {
			view.addEventListener('show-annotation', (e) =>
				cb((e as CustomEvent<{ value: string }>).detail.value)
			);
		},
		onTap(cb) {
			tapped = cb;
		},
		dragMode(mode, turn) {
			dragging = mode;
			swiped = turn ?? null;
		},
		onDragged(cb) {
			onDragged = cb;
		},
		selectable(on) {
			selecting = on;
			for (const { doc } of view.renderer?.getContents?.() ?? []) userSelect(doc);
		},
		spine() {
			// Two running heads is two columns: foliate lays out a spread
			// when the page is wide enough for two lines of its width. The
			// columns sit evenly either side of the paginator's middle.
			const r = view.renderer;
			if (!r || view.book.dir === 'rtl' || r.heads?.length !== 2) return null;
			const box = r.getBoundingClientRect();
			if (box.width <= 0 || window.innerWidth <= 0) return null;
			return (box.left + box.width / 2) / window.innerWidth;
		},
		async *search(query) {
			for await (const r of view.search({ query })) {
				if (r === 'done') return;
				if ('progress' in r) yield { progress: r.progress };
				else
					yield {
						section: r.label,
						hits: r.subitems.map(({ cfi, excerpt }) => ({
							at: cfi,
							before: excerpt.pre,
							match: excerpt.match,
							after: excerpt.post
						}))
					};
			}
		},
		clearSearch: () => view.clearSearch(),
		destroy() {
			view.close();
			view.remove();
		}
	};
};
