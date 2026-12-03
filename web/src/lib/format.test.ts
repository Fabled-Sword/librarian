import { describe, expect, it } from 'vitest';

import { confidence, count, day, fileSize, mediumLabel, percent, plural, when } from './format';

describe('a moment as the reader reads it', () => {
	it("is the locale's own words for it", () => {
		const stamp = '2026-10-01T20:30:00Z';
		expect(when(stamp)).toBe(new Date(stamp).toLocaleString());
		expect(day(stamp)).toBe(
			new Date(stamp).toLocaleDateString(undefined, {
				year: 'numeric',
				month: 'short',
				day: 'numeric'
			})
		);
	});

	it('is nothing when there is none, or it cannot be read, or it is "never"', () => {
		for (const nothing of [
			null,
			undefined,
			'',
			'not a date',
			'-infinity',
			'0001-01-01T00:00:00Z'
		]) {
			expect(when(nothing)).toBe('');
			expect(day(nothing)).toBe('');
		}
	});
});

describe('media read as words', () => {
	it('names the two the schema allows', () => {
		expect(mediumLabel('audiobook')).toBe('Audiobook');
		expect(mediumLabel('ebook')).toBe('Ebook');
	});

	it('shows anything else rather than hiding it', () => {
		expect(mediumLabel('comic')).toBe('comic');
	});
});

describe('a file size', () => {
	it('is the largest unit that keeps it small', () => {
		expect(fileSize(3 * (1 << 30))).toBe('3.0 GB');
		expect(fileSize(410 * (1 << 20))).toBe('410 MB');
		expect(fileSize(2048)).toBe('2 kB');
	});
});

describe('a count and its word', () => {
	it('says one of a thing, and adds an s to more or none', () => {
		expect(count(1, 'book')).toBe('1 book');
		expect(count(3, 'book')).toBe('3 books');
		// Zero is plural in English: "0 books", never "0 book".
		expect(count(0, 'book')).toBe('0 books');
	});

	it('takes an irregular plural by hand', () => {
		expect(plural(2, 'copy', 'copies')).toBe('copies');
		expect(plural(1, 'book is', 'books are')).toBe('book is');
		expect(count(4, 'match', 'matches')).toBe('4 matches');
	});
});

describe('a confidence, and a fraction as a percent', () => {
	it('reads as a percentage', () => {
		expect(confidence(0.62)).toBe('62% sure');
	});
	it('holds a fraction to 0–100', () => {
		expect(percent(0.4)).toBe(40);
		expect(percent(1.002)).toBe(100);
		expect(percent(-0.1)).toBe(0);
	});
	it('is empty when the engine recorded none', () => {
		expect(confidence(undefined)).toBe('');
		expect(confidence(0)).toBe('');
	});
});
