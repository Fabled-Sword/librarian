import { describe, expect, it } from 'vitest';
import { mediaOf, type CatalogueBook } from './authors.svelte';

// WHICH BOOK A CARD IS: the audiobook, the ebook, or both. The whole table:
// each medium held, listed by the provider only, or neither.
function book(formats: string[], has_audio: boolean, has_ebook: boolean): CatalogueBook {
	return {
		id: 'w',
		title: 'The Outlaw of Torn',
		state: formats.length ? 'have' : 'not_here',
		has_audio,
		has_ebook,
		formats,
		has_cover: false
	};
}

describe('mediaOf', () => {
	it.each([
		// formats, has_audio, has_ebook → what the card says
		[['audiobook', 'ebook'], false, false, 'Audiobook✓ Ebook✓'],
		[['ebook'], true, true, 'Audiobook Ebook✓'],
		[['audiobook'], false, true, 'Audiobook✓ Ebook'],
		[[], true, true, 'Audiobook Ebook'],
		[[], true, false, 'Audiobook'],
		[[], false, true, 'Ebook'],
		[[], false, false, '']
	])('%j audio=%s ebook=%s → %s', (formats, audio, ebook, want) => {
		const said = mediaOf(book(formats as string[], audio as boolean, ebook as boolean))
			.map((m) => m.label + (m.held ? '✓' : ''))
			.join(' ');
		expect(said).toBe(want);
	});
});
