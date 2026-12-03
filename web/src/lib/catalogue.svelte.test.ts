import { afterEach, describe, expect, it, vi } from 'vitest';

import { subtitle, type Book } from './catalogue.svelte';
import { runtime } from './format';

function book(over: Partial<Book> = {}): Book {
	return { id: 'b1', library_id: 'l1', title: 'The Monster Men', format: 'audiobook', ...over };
}

afterEach(() => {
	vi.unstubAllGlobals();
	vi.useRealTimers();
});

describe('runtime', () => {
	it('reads as hours and minutes', () => {
		expect(runtime(43_500)).toBe('12h 05m');
	});
	it('drops the hour when there is not one', () => {
		expect(runtime(1_800)).toBe('30m');
	});
	// 59m30s rounds to 60 minutes, which must not render as "0h 60m".
	it('carries the rounded minute into the hour', () => {
		expect(runtime(3_570)).toBe('1h 00m');
	});
	it('is empty rather than "0m" when unknown', () => {
		expect(runtime(undefined)).toBe('');
		expect(runtime(0)).toBe('');
	});
});

describe('subtitle', () => {
	it('leads with the author', () => {
		expect(subtitle(book({ authors: ['Edgar Rice Burroughs'], runtime_seconds: 43_500 }))).toBe(
			'Edgar Rice Burroughs · 12h 05m'
		);
	});
	it('says abridged, because that is the thing a listener wants to know', () => {
		expect(subtitle(book({ runtime_seconds: 3_600, abridged: true }))).toBe('1h 00m · Abridged');
	});
	it('counts pages for an ebook and never shows it a runtime', () => {
		expect(subtitle(book({ format: 'ebook', page_count: 512, runtime_seconds: 999 }))).toBe(
			'512 pages'
		);
	});
	// A runtime says "audiobook" and a page count says "ebook" on their own. A
	// book with neither names its format, so an ebook with no page count does
	// not read as an audiobook with no durations.
	it('names the format when there is nothing else to say', () => {
		expect(subtitle(book())).toBe('Audiobook');
		expect(subtitle(book({ format: 'ebook' }))).toBe('Ebook');
	});

	// And does NOT say it when the metadata already implies it: "512 pages" is
	// unambiguously an ebook and "12h 05m" unambiguously an audiobook, so
	// adding the word is noise on every well-described book in the library.
	it('stays quiet about the format once anything else is known', () => {
		expect(subtitle(book({ page_count: 512, format: 'ebook' }))).toBe('512 pages');
		expect(subtitle(book({ runtime_seconds: 43_500 }))).not.toContain('Audiobook');
	});
});

describe('remembering the chosen library', () => {
	// A per-viewer convenience, so localStorage — but every access is guarded,
	// because a private window or a browser set to block storage throws rather
	// than returning nothing, and a filter that cannot be remembered must still
	// work.
	it('round-trips the choice', async () => {
		const { rememberLibrary, recallLibrary } = await import('./catalogue.svelte');
		rememberLibrary('l2');
		expect(recallLibrary()).toBe('l2');
	});

	it('survives storage being unavailable', async () => {
		const { rememberLibrary, recallLibrary } = await import('./catalogue.svelte');
		vi.stubGlobal('localStorage', {
			getItem() {
				throw new Error('blocked');
			},
			setItem() {
				throw new Error('blocked');
			}
		});
		expect(() => rememberLibrary('l3')).not.toThrow();
		expect(recallLibrary()).toBe('');
	});
});
