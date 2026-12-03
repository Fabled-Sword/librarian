import { fireEvent, render } from '@testing-library/svelte';
import { describe, expect, it } from 'vitest';

import Cover from './Cover.svelte';
import { beat, bookCover, entityCover, workCover } from './stagger';

// Every list that names a book shows the book: the shelves, the series,
// the review queue. The picture comes from this instance's own
// cover routes, which answer 404 for "no cover" — so the placeholder is
// decided by the image failing, and a card never draws a broken image.
describe('Cover', () => {
	it('draws the cover twice, a blurred fill behind the whole jacket', () => {
		const { container } = render(Cover, { props: { src: '/api/books/e1/cover' } });
		const imgs = container.querySelectorAll('img');
		expect(imgs).toHaveLength(2);
		for (const img of imgs) expect(img.getAttribute('src')).toBe('/api/books/e1/cover');
		expect(container.querySelector('.spine')).toBeNull();
	});

	it('falls back to a spine when the route has no cover to give', async () => {
		const { container } = render(Cover, { props: { src: '/api/books/e1/cover' } });
		await fireEvent.error(container.querySelectorAll('img')[1]);
		expect(container.querySelector('img')).toBeNull();
		expect(container.querySelector('.spine')).not.toBeNull();
	});

	it('draws the spine straight away when there is nothing to ask for', () => {
		const { container } = render(Cover, { props: { src: '' } });
		expect(container.querySelector('img')).toBeNull();
		expect(container.querySelector('.spine')).not.toBeNull();
	});

	// The row beside it names the book. A cover that said the title again
	// would be read twice, and would make every getByText in a list
	// ambiguous.
	it('is decoration: hidden from assistive tech and carries no text', () => {
		const { container } = render(Cover, { props: { src: '' } });
		const root = container.querySelector('.cover');
		expect(root?.getAttribute('aria-hidden')).toBe('true');
		expect(root?.textContent?.trim()).toBe('');
	});
});

describe('cover routes', () => {
	it('asks the work route with the medium, so an audiobook want shows its own art', () => {
		expect(workCover('w1', 'audiobook')).toBe('/api/works/w1/cover?medium=audiobook');
		expect(workCover('w1')).toBe('/api/works/w1/cover');
		expect(workCover('')).toBe('');
	});

	it('asks the book route for one shelf edition', () => {
		expect(bookCover('e1')).toBe('/api/books/e1/cover');
		expect(bookCover('')).toBe('');
	});

	// A person or a series has many covers, and one picked from them would be
	// a guess — so the card draws none.
	it('draws a cover only for something that is a book', () => {
		expect(entityCover('edition', 'e1')).toBe('/api/books/e1/cover');
		expect(entityCover('work', 'w1')).toBe('/api/works/w1/cover');
		expect(entityCover('person', 'p1')).toBe('');
		expect(entityCover('series', 's1')).toBe('');
	});
});

describe('beat', () => {
	// Each page loaded deals from its own first card, and the wait stops
	// growing after a dozen so the last card is never left behind the first.
	it('counts from the top of each page and stops at a dozen', () => {
		expect(beat(0)).toBe(0);
		expect(beat(5)).toBe(5);
		expect(beat(30)).toBe(12);
		expect(beat(50)).toBe(0);
		expect(beat(53)).toBe(3);
	});
});
