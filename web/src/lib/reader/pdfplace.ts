// A PLACE IN A PDF, as the server keeps it — and kept apart
// from pdf.ts so it can be read, and tested, without PDF.js.
//
// A reading place is a page and how far down it the reader is, as one
// number: "12.35" is page 12, a little over a third of the way down. The
// server takes it as kind "page" (positionPlace).
//
// A highlight is a page and the stretch of it covered: rectangles, each a
// fraction of the page's width and height so they land the same at any
// zoom — "12:0.1000,0.2000,0.3000,0.0150;…".
import type { TocItem } from './engine';

export type Place = { page: number; within: number };

/** A box on a page, as fractions of its width and height. */
export type Rect = { x: number; y: number; w: number; h: number };

/** "12.35" for page 12, 35% down. Never the next page's number. */
export function pagePlace(page: number, within: number): string {
	const w = Math.min(0.99, Math.max(0, Math.round(within * 100) / 100));
	return String(Number((page + w).toFixed(2)));
}

/** Any place a PDF reader is sent to: a reading place, or a highlight's. */
export function parsePlace(value: string): Place | null {
	const mark = parseMark(value);
	if (mark) return { page: mark.page, within: mark.rects[0]?.y ?? 0 };
	const n = Number(value);
	if (!Number.isFinite(n) || n < 1) return null;
	const page = Math.floor(n);
	return { page, within: n - page };
}

/** Rects a highlight may carry: a long passage, still well short of the server's limit. */
export const MAX_MARK_RECTS = 60;

export function markValue(page: number, rects: Rect[]): string {
	const four = (n: number) => Math.min(1, Math.max(0, n)).toFixed(4);
	return `${page}:${rects
		.slice(0, MAX_MARK_RECTS)
		.map((r) => [r.x, r.y, r.w, r.h].map(four).join(','))
		.join(';')}`;
}

export function parseMark(value: string): { page: number; rects: Rect[] } | null {
	const m = /^(\d+):(.+)$/.exec(value);
	if (!m) return null;
	const rects: Rect[] = [];
	for (const part of m[2].split(';')) {
		const n = part.split(',').map(Number);
		if (n.length !== 4 || n.some((v) => !Number.isFinite(v))) return null;
		rects.push({ x: n[0], y: n[1], w: n[2], h: n[3] });
	}
	return { page: Number(m[1]), rects };
}

/**
 * A selection's boxes on one page, one per line: the text layer gives a box
 * per run of text, and the runs on a line are joined so a highlight is kept
 * as a few boxes rather than dozens.
 */
export function mergeLines(rects: Rect[]): Rect[] {
	const out: Rect[] = [];
	const sorted = rects.filter((r) => r.w > 0 && r.h > 0).sort((a, b) => a.y - b.y || a.x - b.x);
	for (const r of sorted) {
		const last = out[out.length - 1];
		// The same line: tops and heights near alike, and the boxes meet.
		const sameLine =
			last &&
			Math.abs(last.y - r.y) < last.h * 0.5 &&
			Math.abs(last.h - r.h) < last.h * 0.5 &&
			r.x <= last.x + last.w + last.h;
		if (sameLine) {
			const right = Math.max(last.x + last.w, r.x + r.w);
			const bottom = Math.max(last.y + last.h, r.y + r.h);
			last.x = Math.min(last.x, r.x);
			last.y = Math.min(last.y, r.y);
			last.w = right - last.x;
			last.h = bottom - last.y;
		} else out.push({ ...r });
	}
	return out;
}

/** The contents entry a page is in: the last one starting on it or before. */
export function sectionAt(toc: TocItem[], page: number): TocItem | undefined {
	let found: TocItem | undefined;
	const walk = (items: TocItem[]) => {
		for (const item of items) {
			const starts = Number(item.href);
			if (Number.isFinite(starts) && starts <= page && starts >= Number(found?.href ?? 0))
				found = item;
			if (item.subitems) walk(item.subitems);
		}
	};
	walk(toc);
	return found;
}

/** The words around a match, as many as a line of the search list holds. */
export function around(
	text: string,
	at: number,
	length: number,
	room = 40
): { before: string; match: string; after: string } {
	return {
		before: text.slice(Math.max(0, at - room), at),
		match: text.slice(at, at + length),
		after: text.slice(at + length, at + length + room)
	};
}

/** Which pages sit side by side: one alone, two as a spread with the cover on its own. */
export function rowsOf(pages: number, spread: boolean): number[][] {
	const rows: number[][] = [];
	if (!spread) {
		for (let n = 1; n <= pages; n++) rows.push([n]);
		return rows;
	}
	if (pages > 0) rows.push([1]);
	for (let n = 2; n <= pages; n += 2) rows.push(n + 1 <= pages ? [n, n + 1] : [n]);
	return rows;
}
