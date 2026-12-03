// A controllable IntersectionObserver for the tests.
//
// jsdom ships none at all, so without this every test that renders a page with
// a paged list would throw on `new IntersectionObserver` — which is most of
// them, not just the ones about paging. It is installed globally in
// vitest.setup.ts for that reason, and the helpers here let a test drive it.
//
// It models the one behaviour AutoLoad depends on and a naive fake would miss:
// a real observer delivers an INITIAL callback when you observe() a target,
// reporting whether it is intersecting right now. AutoLoad rebuilds its
// observer around every fetch and relies on that initial callback to re-prime
// — so `scrollToSentinel` makes the viewport STICKY at the bottom, and any
// observer created afterwards is told it is intersecting. That is what a page
// shorter than the viewport actually looks like, and it is how the "list
// stalls after one page" bug would show up here.

/** Whether the reader is parked at the bottom of the list. */
let atBottom = false;

const live = new Set<Fake>();

function entryFor(target: Element, isIntersecting: boolean): IntersectionObserverEntry {
	const rect = target.getBoundingClientRect();
	return {
		target,
		isIntersecting,
		intersectionRatio: isIntersecting ? 1 : 0,
		boundingClientRect: rect,
		intersectionRect: rect,
		rootBounds: null,
		time: 0
	};
}

class Fake implements IntersectionObserver {
	readonly root: Element | Document | null = null;
	readonly rootMargin: string;
	readonly scrollMargin = '0px';
	readonly thresholds: readonly number[] = [0];

	#cb: IntersectionObserverCallback;
	#targets = new Set<Element>();

	constructor(cb: IntersectionObserverCallback, opts?: IntersectionObserverInit) {
		this.#cb = cb;
		this.rootMargin = opts?.rootMargin ?? '0px';
	}

	observe(el: Element): void {
		this.#targets.add(el);
		live.add(this);
		// The initial callback a real observer delivers. Asynchronous, as the
		// real one is, so an effect that observes during setup does not call
		// back into itself synchronously.
		if (atBottom) queueMicrotask(() => this.fire(true));
	}

	unobserve(el: Element): void {
		this.#targets.delete(el);
	}

	disconnect(): void {
		this.#targets.clear();
		live.delete(this);
	}

	takeRecords(): IntersectionObserverEntry[] {
		return [];
	}

	fire(isIntersecting: boolean): void {
		if (this.#targets.size === 0) return;
		const entries = [...this.#targets].map((t) => entryFor(t, isIntersecting));
		this.#cb(entries, this);
	}
}

/**
 * Install the fake. Called from vitest.setup.ts.
 *
 * Object.defineProperty rather than vi.stubGlobal, and for a reason worth
 * knowing: several test files call `vi.unstubAllGlobals()` in an afterEach to
 * clear their fetch stub, which would take a stubbed IntersectionObserver with
 * it — leaving every test after the first in those files to throw on
 * `new IntersectionObserver`. A defined property is not a stub and survives.
 * The same reasoning put localStorage in vitest.setup.ts this way.
 */
export function installIntersectionObserver(): void {
	Object.defineProperty(globalThis, 'IntersectionObserver', {
		value: Fake,
		writable: true,
		configurable: true
	});
}

/**
 * Scroll the reader to the end of the list and leave them there.
 *
 * Fires every live observer, and makes every observer created afterwards
 * report that it is intersecting — so a list whose next page is still not
 * enough to fill the viewport keeps going, exactly as it would in a browser.
 */
export async function scrollToSentinel(): Promise<void> {
	atBottom = true;
	for (const io of [...live]) io.fire(true);
	// Let the fetch, the state update and the effect's rebuild settle.
	await Promise.resolve();
	await Promise.resolve();
}

/** Scroll back up, so no newly-created observer fires. */
export function scrollAway(): void {
	atBottom = false;
}

/** Forget every observer and park the viewport back at the top. */
export function resetObservers(): void {
	live.clear();
	atBottom = false;
}

/** How many observers are currently watching something. */
export function liveObservers(): number {
	return live.size;
}
