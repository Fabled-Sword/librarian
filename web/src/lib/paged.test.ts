import { describe, expect, it } from 'vitest';

import { continuation } from './paged.svelte';

describe('where a page says its list goes on', () => {
	it('is the next page number on a numbered list', () => {
		expect(continuation({ items: [], next_page: 3 })).toBe('3');
	});

	it('is the cursor on a keyset list', () => {
		expect(continuation({ items: [], next_cursor: 'Y3Vyc29y' })).toBe('Y3Vyc29y');
	});

	it('is nothing once the list has ended', () => {
		expect(continuation({ items: [] })).toBe('');
		expect(continuation({ items: [], next_cursor: '' })).toBe('');
	});
});
