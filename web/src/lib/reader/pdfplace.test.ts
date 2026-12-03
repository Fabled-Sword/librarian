import { describe, expect, it } from 'vitest';

import {
	around,
	markValue,
	mergeLines,
	pagePlace,
	parseMark,
	parsePlace,
	rowsOf,
	sectionAt
} from './pdfplace';

describe('a place in a PDF', () => {
	it('is the page and how far down it, never the next page', () => {
		expect(pagePlace(12, 0.35)).toBe('12.35');
		expect(pagePlace(12, 0)).toBe('12');
		expect(pagePlace(12, 0.999)).toBe('12.99');
		expect(parsePlace('12.35')).toEqual({ page: 12, within: expect.closeTo(0.35) });
		expect(parsePlace('0')).toBeNull();
		expect(parsePlace('epubcfi(/6/4!/4)')).toBeNull();
	});

	it("keeps a highlight as its page and the areas covered, and goes to the first area's top", () => {
		const value = markValue(3, [
			{ x: 0.1, y: 0.2, w: 0.3, h: 0.015 },
			{ x: 0.1, y: 0.22, w: 1.4, h: 0.015 }
		]);
		expect(value).toBe('3:0.1000,0.2000,0.3000,0.0150;0.1000,0.2200,1.0000,0.0150');
		expect(parseMark(value)?.rects).toHaveLength(2);
		expect(parsePlace(value)).toEqual({ page: 3, within: 0.2 });
		expect(parseMark('3:0.1,0.2')).toBeNull();
		expect(parseMark('12.5')).toBeNull();
	});

	it("joins a line's runs of text into one area, and keeps lines apart", () => {
		const lines = mergeLines([
			{ x: 0.3, y: 0.1, w: 0.2, h: 0.02 },
			{ x: 0.1, y: 0.1, w: 0.2, h: 0.02 },
			{ x: 0.1, y: 0.13, w: 0.5, h: 0.02 },
			{ x: 0.5, y: 0.5, w: 0, h: 0.02 }
		]);
		expect(lines).toEqual([
			{ x: 0.1, y: 0.1, w: expect.closeTo(0.4), h: expect.closeTo(0.02) },
			{ x: 0.1, y: 0.13, w: 0.5, h: 0.02 }
		]);
	});
});

describe('a PDF laid out', () => {
	it('sits one page to a row, or the cover alone and then pairs', () => {
		expect(rowsOf(3, false)).toEqual([[1], [2], [3]]);
		expect(rowsOf(4, true)).toEqual([[1], [2, 3], [4]]);
		expect(rowsOf(5, true)).toEqual([[1], [2, 3], [4, 5]]);
	});

	it('names the contents entry a page is in: the last to start on it or before', () => {
		const toc = [
			{ label: 'Part One', href: '3', subitems: [{ label: 'Chapter 1', href: '5' }] },
			{ label: 'Part Two', href: '40' }
		];
		expect(sectionAt(toc, 1)).toBeUndefined();
		expect(sectionAt(toc, 4)?.label).toBe('Part One');
		expect(sectionAt(toc, 5)?.label).toBe('Chapter 1');
		expect(sectionAt(toc, 41)?.label).toBe('Part Two');
	});

	it('quotes the words around a search match', () => {
		expect(around('the long night of the Change', 22, 6, 9)).toEqual({
			before: 't of the ',
			match: 'Change',
			after: ''
		});
	});
});
