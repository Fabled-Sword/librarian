import { describe, expect, it } from 'vitest';
import { LIBRARY_TABS, libraryTab } from './tabs.ts';

describe('the Library tab an address is under', () => {
	it('is the first segment after /library, however deep the page', () => {
		expect(libraryTab('/library/authors')).toBe('authors');
		expect(libraryTab('/library/authors/p1')).toBe('authors');
	});

	it('is the first tab for /library itself, or a segment that names none', () => {
		expect(libraryTab('/library')).toBe(LIBRARY_TABS[0].id);
		expect(libraryTab('/library/nowhere')).toBe(LIBRARY_TABS[0].id);
	});

	it('names a page for every tab', () => {
		for (const t of LIBRARY_TABS) expect(t.href).toBe(`/library/${t.id}`);
	});
});
