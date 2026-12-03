import { afterEach } from 'vitest';

import '@testing-library/jest-dom/vitest';

import { installIntersectionObserver, resetObservers } from './src/lib/autoload.testsupport';

// jsdom has no IntersectionObserver, and AutoLoad.svelte constructs one at the
// end of every paged list. Installed here rather than per-file because the
// pages that render one are most of them, and a test about empty states should
// not have to know that a list watches its own bottom edge.
installIntersectionObserver();
afterEach(resetObservers);

// Node 25 ships a PARTIAL `localStorage` global, and because it is a global it
// shadows the complete one jsdom installs. The symptom is a test that fails on
// a method jsdom would have provided, in a file that never mentions storage.
//
// Installing a plain in-memory Storage removes the ambiguity entirely: the
// tests get one implementation and it is this one.
class MemoryStorage implements Storage {
	#items = new Map<string, string>();

	get length(): number {
		return this.#items.size;
	}
	clear(): void {
		this.#items.clear();
	}
	getItem(key: string): string | null {
		return this.#items.get(key) ?? null;
	}
	key(index: number): string | null {
		return [...this.#items.keys()][index] ?? null;
	}
	removeItem(key: string): void {
		this.#items.delete(key);
	}
	setItem(key: string, value: string): void {
		this.#items.set(key, String(value));
	}
}

Object.defineProperty(globalThis, 'localStorage', {
	value: new MemoryStorage(),
	writable: true,
	configurable: true
});
Object.defineProperty(globalThis, 'sessionStorage', {
	value: new MemoryStorage(),
	writable: true,
	configurable: true
});
